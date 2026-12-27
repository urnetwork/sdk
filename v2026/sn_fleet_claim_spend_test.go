//go:build !ios_extension && !js

package sdk

// What a claim may spend, and when it may not: each test here fails on the claim as it
// was before the view controller, which runs a claim by itself while the app is open.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A claim tapped and authorized, and not registered.
func newTestingFleetTappedClaim(t *testing.T) *testingFleetClaim {
	t.Helper()
	fixture := newTestingFleetClaim(t)
	fixture.authorized(t)
	fixture.chain.registered, fixture.chain.uid = false, 0
	fixture.server.status.Registered, fixture.server.status.Uid = false, 0
	return fixture
}

func (self *testingFleetClaim) spent() bool {
	return self.chain.wrote() || 0 < self.server.topUps
}

// A UID lost before the server chose any devices is as lost as one with a device list:
// the chain says the hotkey was registered once, and another registration takes a tap.
func TestSnFleetClaimLostBeforeItsDevicesTakesATap(t *testing.T) {
	ctx := context.Background()
	lost := newTestingFleetTappedClaim(t)
	lost.chain.owned = true
	for name, pass := range map[string]func() *SnFleetClaimState{
		"advance": func() *SnFleetClaimState { return lost.claim.AdvanceSync(ctx) },
		"refresh": func() *SnFleetClaimState { return lost.claim.RefreshSync(ctx) },
		// a tap for a first claim, or for a new payout key, isn't one for a second burn
		"a first tap": func() *SnFleetClaimState {
			return lost.claim.passSync(ctx, snFleetClaimPass{mode: snFleetClaimModeTap, firstOnly: true})
		},
	} {
		state := pass()
		testingFleetExpectStage(t, state, SnFleetClaimStageNeedsTap)
		if state.TapReason != SnFleetClaimTapReasonAgain || lost.spent() {
			t.Fatalf("%s: %+v, spent %v", name, state, lost.spent())
		}
	}
	// a tap that stands while it waits for its window finishes without another
	testingFleetExpectStage(t, lost.claim.passSync(ctx, snFleetClaimPass{mode: snFleetClaimModeAdvanceTapped}), SnFleetClaimStageRegistering)
	if len(lost.chain.registers) != 1 {
		t.Fatalf("registered %d times", len(lost.chain.registers))
	}

	// what can't be read isn't a first claim
	unread := newTestingFleetTappedClaim(t)
	unread.claim.chain = &testingFleetOwnerUnread{testingFleetClaimChain: unread.chain}
	if state := unread.claim.AdvanceSync(ctx); state.ErrorCode != SnFleetClaimErrorChain || unread.spent() {
		t.Fatalf("%+v", state)
	}
}

type testingFleetOwnerUnread struct {
	*testingFleetClaimChain
}

func (self *testingFleetOwnerUnread) HotkeyOwned(context.Context, [32]byte) (bool, error) {
	return false, errors.New("the rpc is down")
}

// Every reason for a tap has its own name, since each costs something else.
func TestSnFleetClaimSaysWhyItTakesATap(t *testing.T) {
	ctx := context.Background()
	first := newTestingFleetClaim(t)
	if state := first.claim.AdvanceSync(ctx); state.TapReason != SnFleetClaimTapReasonFirst {
		t.Fatalf("%+v", state)
	}
	again := newTestingFleetTappedClaim(t)
	again.manifested(t, 3, true)
	if state := again.claim.AdvanceSync(ctx); state.TapReason != SnFleetClaimTapReasonAgain {
		t.Fatalf("%+v", state)
	}
	replaced := newTestingFleetClaim(t)
	replaced.authorized(t)
	replaced.server.status.AuthorizationMessage = testingFleetAuthorizationMessage(t, testingFleetOtherColdkeySeed, testingFleetPublic(t, testingFleetHotkeySeed), testingFleetNetworkId)
	if state := replaced.claim.AdvanceSync(ctx); state.TapReason != SnFleetClaimTapReasonNewKey {
		t.Fatalf("%+v", state)
	}
}

// A sale that would take all the SN25α on the key is made only by a tap that saw how
// much: before that, the one top-up comes first, and without one the claim asks.
func TestSnFleetClaimNeverSellsEverythingUnasked(t *testing.T) {
	ctx := context.Background()
	newClaim := func() *testingFleetClaim {
		fixture := newTestingFleetTappedClaim(t)
		fixture.chain.free = 0
		fixture.chain.canConvert, fixture.chain.takesAll, fixture.chain.alpha = true, true, 3_000_000_000
		return fixture
	}
	tap := func(fixture *testingFleetClaim, convertAllRao int64) *SnFleetClaimState {
		return fixture.claim.passSync(ctx, snFleetClaimPass{mode: snFleetClaimModeTap, convertAllRao: convertAllRao})
	}

	asks := newClaim()
	for name, state := range map[string]*SnFleetClaimState{
		"the first tap":            asks.claim.TapSync(ctx),
		"by itself":                asks.claim.AdvanceSync(ctx),
		"a tap that saw much less": tap(asks, 2_900_000_000),
	} {
		testingFleetExpectStage(t, state, SnFleetClaimStageNeedsTap)
		if state.TapReason != SnFleetClaimTapReasonConvertAll || state.ConvertAllAlphaRao != 3_000_000_000 || state.ConvertAllTaoRao != 30_000_000 || asks.spent() {
			t.Fatalf("%s: %+v, %d sales", name, state, asks.chain.converts)
		}
		// what sending TAO instead would take
		if state.FundsNeededRao != 500_000+2_000_000+500+500_000/3 {
			t.Fatalf("%s: short of %d", name, state.FundsNeededRao)
		}
	}
	// the tap that saw it, with what the key earned since
	testingFleetExpectStage(t, tap(asks, 2_980_000_000), SnFleetClaimStageConverting)
	if asks.chain.converts != 1 {
		t.Fatalf("%d sales", asks.chain.converts)
	}

	// a key without enough for a sale of its own gets the top-up instead
	toppedUp := newClaim()
	toppedUp.server.status.TopUp.Available = true
	testingFleetExpectStage(t, toppedUp.claim.TapSync(ctx), SnFleetClaimStageWaitingTopUp)
	if toppedUp.server.topUps != 1 || toppedUp.chain.converts != 0 {
		t.Fatalf("%d top-ups, %d sales", toppedUp.server.topUps, toppedUp.chain.converts)
	}
	// and is asked when the server has none for it
	refused := newClaim()
	refused.server.status.TopUp.Available = true
	refused.server.topUpResult = &snFleetTopUpResult{Error: &SnError{Message: "no funded key"}}
	if state := refused.claim.TapSync(ctx); state.TapReason != SnFleetClaimTapReasonConvertAll || refused.chain.converts != 0 {
		t.Fatalf("%+v", state)
	}

	// a sale that leaves the rest takes no second tap
	part := newClaim()
	part.chain.takesAll = false
	testingFleetExpectStage(t, part.claim.TapSync(ctx), SnFleetClaimStageConverting)
}

// Nothing is spent, sold or asked for before the server says a device of the network
// could fill the spot: the burn of a spot nobody fills is gone. The authorization is free
// and comes first, which is what gives the devices time.
func TestSnFleetClaimSpendsNothingWithoutADevice(t *testing.T) {
	ctx := context.Background()
	for name, set := range map[string]func(fixture *testingFleetClaim){
		"covered":             func(*testingFleetClaim) {},
		"with a sale to make": func(fixture *testingFleetClaim) { fixture.chain.free, fixture.chain.canConvert = 0, true },
		"with a top-up to ask for": func(fixture *testingFleetClaim) {
			fixture.chain.free, fixture.server.status.TopUp.Available = 0, true
		},
		"from a wallet": func(fixture *testingFleetClaim) { fixture.store.phrase = "" },
	} {
		fixture := newTestingFleetTappedClaim(t)
		fixture.server.status.AuthorizationMessage = ""
		fixture.server.status.Counts.Checked = 0
		set(fixture)
		state := fixture.claim.TapSync(ctx)
		if fixture.store.phrase == "" {
			testingFleetExpectStage(t, state, SnFleetClaimStageNeedsWalletAuthorization)
			state = fixture.claim.SubmitWalletAuthorizationSync(ctx, testingFleetWalletSign(t, testingFleetColdkeySeed, state.WalletMessage))
		}
		testingFleetExpectStage(t, state, SnFleetClaimStageNeedsDevice)
		if fixture.spent() || len(fixture.server.authorizations) != 1 {
			t.Fatalf("%s: spent %v, %d authorizations", name, fixture.spent(), len(fixture.server.authorizations))
		}
	}

	// it goes on by itself once a device asked
	fixture := newTestingFleetTappedClaim(t)
	fixture.server.status.Counts.Checked = 0
	testingFleetExpectStage(t, fixture.claim.AdvanceSync(ctx), SnFleetClaimStageNeedsDevice)
	fixture.server.status.Counts.Checked = 1
	testingFleetExpectStage(t, fixture.claim.AdvanceSync(ctx), SnFleetClaimStageRegistering)

	// the server can say it days before the window, which is when there's time to update
	early := newTestingFleetTappedClaim(t)
	early.chain.block = 999
	testingFleetExpectStage(t, early.claim.AdvanceSync(ctx), SnFleetClaimStageWaitingRegisterWindow)
	*early.server.status.NoDevice = true
	testingFleetExpectStage(t, early.claim.AdvanceSync(ctx), SnFleetClaimStageNeedsDevice)
}

// A top-up that landed and went elsewhere isn't waited for: only a burn that falls back
// to its floor can come down to what the key holds.
func TestSnFleetClaimDoesNotWaitForABurnThatCannotHelp(t *testing.T) {
	ctx := context.Background()
	fixture := newTestingFleetTappedClaim(t)
	fixture.server.status.TopUp = snFleetTopUp{Used: true, Landed: true}
	fixture.chain.burn = 630_000
	fixture.chain.free = 2_500_500
	testingFleetExpectStage(t, fixture.claim.AdvanceSync(ctx), SnFleetClaimStageWaitingBurn)
	fixture.chain.free = 2_000_000
	state := fixture.claim.AdvanceSync(ctx)
	testingFleetExpectStage(t, state, SnFleetClaimStageNeedsFunds)
	if state.FundsNeededRao != 630_500+630_000/3 {
		t.Fatalf("short of %d", state.FundsNeededRao)
	}
}

// Signing out, or another network signing in, stops a step before the next thing it
// would sign, send or spend, wherever in the step it happens.
func TestSnFleetClaimStopsWhenTheSessionChanges(t *testing.T) {
	ctx := context.Background()
	const other = "019b2e10-0000-4d3e-8f01-000000000002"
	expect := func(name string, fixture *testingFleetClaim, state *SnFleetClaimState) {
		t.Helper()
		if state.Stage != SnFleetClaimStageFailed || state.ErrorCode != SnFleetClaimErrorSessionChanged {
			t.Fatalf("%s: %+v", name, state)
		}
	}

	// while the claim is read
	read := newTestingFleetClaim(t)
	read.server.onStatus = func() { read.server.network = other }
	expect("while it's read", read, read.claim.TapSync(ctx))
	if read.store.saves != 0 || len(read.server.authorizations) != 0 || read.spent() {
		t.Fatal("another network's session signed or spent")
	}

	// while the chain is read for the registration, and for the sale
	for name, canConvert := range map[string]bool{"before the registration": false, "before the sale": true} {
		fixture := newTestingFleetTappedClaim(t)
		if canConvert {
			fixture.chain.free, fixture.chain.canConvert = 0, true
		}
		fixture.claim.chain = &testingFleetSwitchingChain{testingFleetClaimChain: fixture.chain, onPlan: func() { fixture.server.network = other }}
		expect(name, fixture, fixture.claim.AdvanceSync(ctx))
		if fixture.spent() {
			t.Fatalf("%s: it spent", name)
		}
	}

	// a claim kept for one network does nothing for another
	pinned := newTestingFleetTappedClaim(t)
	networkId, err := connect.ParseId(other)
	if err != nil {
		t.Fatal(err)
	}
	pinned.claim.networkId = &networkId
	expect("another network's claim", pinned, pinned.claim.TapSync(ctx))
	if pinned.server.statusReads != 0 || pinned.spent() {
		t.Fatal("it read or spent for another network")
	}

	// a step that was ended goes no further either
	ended := newTestingFleetTappedClaim(t)
	endedCtx, cancel := context.WithCancel(ctx)
	ended.claim.chain = &testingFleetSwitchingChain{testingFleetClaimChain: ended.chain, onPlan: cancel}
	expect("an ended step", ended, ended.claim.AdvanceSync(endedCtx))
	if ended.spent() {
		t.Fatal("an ended step spent")
	}
}

// The world changes while the burn's plan is read.
type testingFleetSwitchingChain struct {
	*testingFleetClaimChain
	onPlan func()
}

func (self *testingFleetSwitchingChain) BurnPlan(ctx context.Context, coldkey [32]byte) (*snFleetBurnPlan, error) {
	plan, err := self.testingFleetClaimChain.BurnPlan(ctx, coldkey)
	self.onPlan()
	return plan, err
}

// A transaction of the key that is still in the pool, as after the app was closed while
// it waited, is something to wait for and not a failure.
func TestSnFleetClaimWaitsForItsEarlierTransaction(t *testing.T) {
	ctx := context.Background()
	registering := newTestingFleetTappedClaim(t)
	registering.chain.registerErr = errSnFleetTransactionPending
	testingFleetExpectStage(t, registering.claim.AdvanceSync(ctx), SnFleetClaimStageRegistering)
	registering.chain.registerErr = errSnFleetRegisterRegistered
	testingFleetExpectStage(t, registering.claim.AdvanceSync(ctx), SnFleetClaimStageRegistering)

	converting := newTestingFleetTappedClaim(t)
	converting.chain.free, converting.chain.canConvert = 0, true
	converting.chain.writeErr = errSnFleetTransactionPending
	testingFleetExpectStage(t, converting.claim.AdvanceSync(ctx), SnFleetClaimStageConverting)
}

// A device that refused holds nobody up: the claim is done when each of the others is
// bound.
func TestSnFleetClaimIsDoneWithADeviceThatRefused(t *testing.T) {
	fixture := newTestingFleetClaim(t)
	fixture.authorized(t)
	fixture.manifested(t, 3, true)
	for _, row := range []struct {
		counts snFleetDeviceCounts
		want   string
	}{
		{snFleetDeviceCounts{Chosen: 3, Ready: 2, Bound: 2, Refused: 1}, SnFleetClaimStageBound},
		{snFleetDeviceCounts{Chosen: 3, Ready: 2, Bound: 1, Refused: 1}, SnFleetClaimStageWaitingDevices},
		// nobody is in the spot
		{snFleetDeviceCounts{Chosen: 1, Refused: 1}, SnFleetClaimStageWaitingDevices},
	} {
		fixture.server.status.Counts = row.counts
		testingFleetExpectStage(t, fixture.claim.AdvanceSync(context.Background()), row.want)
	}
}

// A device with no secret store says so before a tap that could only fail, and isn't
// told to try again.
func TestSnFleetClaimWithNoSecretStore(t *testing.T) {
	fixture := newTestingFleetClaim(t)
	fixture.store.unreadable = BittensorLocalKeyStoreAbsent
	fixture.store.phrase = BittensorLocalKeyStoreAbsent
	state := fixture.claim.AdvanceSync(context.Background())
	if state.ErrorCode != SnFleetClaimErrorSecretStoreAbsent || state.FundsDisclaimer != BittensorFundsDisclaimerFundsOnly {
		t.Fatalf("%+v", state)
	}
}

// What takes minutes says it began, with the notification for an app that is closed
// meanwhile.
func TestSnFleetClaimSaysWhatItStarts(t *testing.T) {
	ctx := context.Background()
	for _, row := range []struct {
		stage      string
		canConvert bool
	}{{SnFleetClaimStageRegistering, false}, {SnFleetClaimStageConverting, true}} {
		fixture := newTestingFleetTappedClaim(t)
		fixture.claim.now = func() time.Time { return testingFleetRemindNow }
		if row.canConvert {
			fixture.chain.free, fixture.chain.canConvert = 0, true
		}
		var started []*SnFleetClaimState
		fixture.claim.progress = func(state *SnFleetClaimState) {
			if fixture.spent() {
				t.Fatal("it said so after it was sent")
			}
			started = append(started, state)
		}
		fixture.claim.AdvanceSync(ctx)
		if len(started) != 1 || started[0].Stage != row.stage || started[0].RemindAtMillis <= testingFleetRemindNow.UnixMilli() || started[0].FundsDisclaimer == "" {
			t.Fatalf("%s: %+v", row.stage, started)
		}
	}
}

// Leaving doesn't wait for a step, which can hold its lock for the whole of a
// transaction.
func TestSnFleetClaimLeaveDoesNotWaitForAStep(t *testing.T) {
	fixture := newTestingFleetTappedClaim(t)
	device := newTestingFleetDevice(t, &testingFleetServer{}, newTestingFleetSigner(t), &testingFleetMemoryStore{})
	fixture.chain.onWrite = func() {
		// in the middle of the registration
		left := make(chan *SnFleetDeviceLeaveOutcome, 1)
		go func() {
			outcome, _ := fixture.claim.LeaveSync(context.Background(), device)
			left <- outcome
		}()
		select {
		case outcome := <-left:
			if outcome == nil || !outcome.Left {
				t.Errorf("%+v", outcome)
			}
		case <-time.After(10 * time.Second):
			t.Error("leaving waited for the registration")
		}
	}
	testingFleetExpectStage(t, fixture.claim.AdvanceSync(context.Background()), SnFleetClaimStageRegistering)
}

// needs_device has its notification: the devices ask within hours, and registering comes
// next, inside the window.
func TestSnFleetClaimRemindsWhileItNeedsADevice(t *testing.T) {
	ctx := context.Background()
	fixture := newTestingFleetTappedClaim(t)
	fixture.claim.now = func() time.Time { return testingFleetRemindNow }
	fixture.server.status.Counts.Checked = 0
	fixture.server.status.RegisterBeforeBlock = fixture.server.status.RegisterAfterBlock + 100_000
	now := testingFleetRemindNow.UnixMilli()
	testingFleetExpectRemindAt(t, "with days left", fixture.claim.AdvanceSync(ctx), now+(12*time.Hour).Milliseconds())
	fixture.server.status.RegisterBeforeBlock = int64(fixture.chain.block) + 3000
	testingFleetExpectRemindAt(t, "with ten hours left", fixture.claim.AdvanceSync(ctx), now+(4*time.Hour).Milliseconds())
}
