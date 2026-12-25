//go:build !ios_extension && !js

package sdk

// The controller on a fake server, chain and stores, with the test's clock: a test takes
// the steps its goroutines would, so nothing here waits, and nothing depends on order.

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

var testingFleetViewStart = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

type testingFleetView struct {
	*testingFleetClaim
	t     *testing.T
	vc    *SnFleetClaimViewController
	clock time.Time
	owner bool
	dir   string

	signer      *testingFleetSigner
	deviceStore *testingFleetMemoryStore
	providing   bool
	listening   int
}

// Five minutes of blocks. Moments on the screen are rounded up to ten minutes, and one in
// the middle of them reads the same whichever block it was read at.
const testingFleetViewHalfStep = 25

// A controller over a claim nobody tapped, in its register window, with an epoch that
// starts in three days, and no screen showing.
func newTestingFleetView(t *testing.T, fixture *testingFleetClaim) *testingFleetView {
	t.Helper()
	self := &testingFleetView{
		testingFleetClaim: fixture,
		t:                 t,
		clock:             testingFleetViewStart,
		owner:             true,
		dir:               t.TempDir(),
		signer:            newTestingFleetSigner(t),
		deviceStore:       &testingFleetMemoryStore{},
		providing:         true,
	}
	fixture.server.status.RegisterBeforeBlock = int64(fixture.chain.block) + 3*7200
	fixture.server.status.NextEpochStartBlock = int64(fixture.chain.block) + 3*7200 - testingFleetViewHalfStep
	fixture.server.status.CurrentBlock = int64(fixture.chain.block)
	self.open()
	return self
}

// Opens the app: another controller on what the last one left behind.
func (self *testingFleetView) open() {
	if self.vc != nil {
		self.vc.Close()
	}
	claim := newSnFleetClaim(self.server, self.store, self.chain, self.coldkey)
	claim.random = self.claim.random
	claim.now = func() time.Time { return self.clock }
	self.claim = claim
	self.vc = newSnFleetClaimViewController(claim, func() bool { return self.owner }, &snFleetFile{dir: self.dir, name: snFleetClaimViewFileName}, self.deviceStore, defaultSnFleetClaimViewSettings())
	self.vc.now = func() time.Time { return self.clock }
	self.vc.random = func(n int64) int64 { return n / 2 }
	self.t.Cleanup(self.vc.Close)
}

func (self *testingFleetView) attach() {
	fleet := newTestingFleetDevice(self.t, self.server, self.signer, self.deviceStore)
	fleet.now = func() time.Time { return self.clock }
	self.vc.setDevice(&snFleetClaimViewDevice{
		fleet:     fleet,
		providing: func() bool { return self.providing },
		listen: func() Sub {
			self.listening += 1
			return newSub(func() { self.listening -= 1 })
		},
	})
}

func (self *testingFleetView) moveTo(clock time.Time) {
	blocksAt := func(at time.Time) int64 { return int64(at.Sub(testingFleetViewStart) / (snBlockSeconds * time.Second)) }
	blocks := blocksAt(clock) - blocksAt(self.clock)
	self.chain.block += uint64(blocks)
	self.server.status.CurrentBlock += blocks
	self.clock = clock
}

// Lets the controller go on by itself for that long.
func (self *testingFleetView) run(span time.Duration) {
	self.t.Helper()
	self.runUntil(span, func() bool { return false })
}

// And no longer than until the condition holds. It says whether it does.
func (self *testingFleetView) runUntil(span time.Duration, reached func() bool) bool {
	self.t.Helper()
	end := self.clock.Add(span)
	for i := 0; ; i += 1 {
		if 20_000 < i {
			self.t.Fatal("it never rests")
		}
		if reached() {
			return true
		}
		claimNext := self.vc.claimStep()
		if reached() {
			return true
		}
		deviceNext := self.vc.deviceStep()
		if self.vc.work.look || self.vc.work.tap != nil {
			continue
		}
		next := end
		for _, at := range []time.Time{claimNext, deviceNext} {
			if !at.IsZero() && at.Before(next) {
				next = at
			}
		}
		if self.clock.Before(next) {
			self.moveTo(next)
		}
		if !self.clock.Before(end) {
			return reached()
		}
	}
}

func (self *testingFleetView) expect(name string, screen string) *SnFleetClaimSnapshot {
	self.t.Helper()
	snapshot := self.vc.GetSnapshot()
	if snapshot.Screen != screen {
		self.t.Fatalf("%s: the screen is %s (%s, %s), want %s", name, snapshot.Screen, snapshot.Stage, snapshot.ErrorCode, screen)
	}
	return snapshot
}

func (self *testingFleetView) noteText() string {
	content, _ := os.ReadFile(filepath.Join(self.dir, snFleetClaimViewFileName))
	return string(content)
}

// The server hears the authorization and the registration.
func (self *testingFleetView) landed() {
	self.chain.registered, self.chain.uid, self.chain.owned = true, 42, true
	self.server.status.Registered, self.server.status.Uid = true, 42
	self.authorizedOnServer()
}

func (self *testingFleetView) authorizedOnServer() {
	if 0 < len(self.server.authorizations) {
		self.server.status.AuthorizationMessage = self.server.authorizations[len(self.server.authorizations)-1].Message
	}
}

// The whole claim with a key on this device: one tap, however often it's pressed, and
// everything after it happens by itself.
func TestSnFleetClaimViewOneTapClaimsTheSpot(t *testing.T) {
	view := newTestingFleetView(t, newTestingFleetClaim(t))
	loading := view.expect("before anything was read", SnFleetClaimScreenLoading)
	if loading.Loaded || loading.Action != "" || loading.TileTaps {
		t.Fatalf("%+v", loading)
	}
	view.vc.Tap()
	view.vc.SetScreenVisible(true)
	view.run(time.Minute)
	ready := view.expect("before the tap", SnFleetClaimScreenReady)
	if !ready.ActionEnabled || !ready.TileTaps || view.spent() || view.store.saves != 0 {
		t.Fatalf("%+v", ready)
	}

	view.vc.Tap()
	view.vc.Tap()
	if busy := view.vc.GetSnapshot(); !busy.Busy || busy.ActionEnabled || busy.Version <= ready.Version {
		t.Fatalf("%+v", busy)
	}
	view.vc.claimStep()
	view.vc.Tap()
	view.vc.claimStep()
	registering := view.expect("after the tap", SnFleetClaimScreenRegistering)
	if registering.Busy || len(view.chain.registers) != 1 || len(view.server.authorizations) != 1 || view.store.saves != 1 {
		t.Fatalf("%+v, %d registrations", registering, len(view.chain.registers))
	}

	view.landed()
	view.run(time.Minute)
	view.expect("registered", SnFleetClaimScreenChoosingDevices)
	manifest := view.manifested(t, 1, false)
	view.server.status.Counts = snFleetDeviceCounts{Chosen: 1, Checked: 1}
	view.run(time.Hour)
	if publishing := view.expect("the list", SnFleetClaimScreenPublishing); !publishing.ShowsProgress || len(view.chain.commitments) == 0 {
		t.Fatalf("%+v", publishing)
	}
	view.server.status.Manifest.Mirrored = true
	binding, err := manifest.Binding(manifest.Members[0], 5, 16)
	if err != nil {
		t.Fatal(err)
	}
	view.server.status.HotkeyWork = []*snFleetHotkeyWork{{BindingJson: testingFleetBindingJson(t, binding)}}
	view.run(10 * time.Minute)
	view.expect("its devices", SnFleetClaimScreenWaitingDevices)
	if len(view.server.hotkeySigned) == 0 {
		t.Fatal("the binding wasn't signed by itself")
	}
	view.server.status.HotkeyWork = nil
	view.server.status.Counts = snFleetDeviceCounts{Chosen: 1, Ready: 1, Bound: 1, Checked: 1}
	view.run(10 * time.Minute)
	claimed := view.expect("done", SnFleetClaimScreenClaimed)
	if claimed.Uid != 42 || !claimed.Registered || claimed.WarningId == "" || len(view.chain.registers) != 1 || view.chain.converts != 0 || view.server.topUps != 0 {
		t.Fatalf("%+v", claimed)
	}

	// renewing takes no tap and no screen, while the app is open
	view.vc.SetScreenVisible(false)
	view.server.hotkeySigned = nil
	view.server.status.HotkeyWork = []*snFleetHotkeyWork{{BindingJson: testingFleetBindingJson(t, binding)}}
	view.run(13 * time.Hour)
	if len(view.server.hotkeySigned) == 0 || len(view.chain.registers) != 1 {
		t.Fatal("it didn't renew by itself")
	}
}

// Everything that costs something waits for its own tap, however long the app runs and
// whatever it asks for meanwhile.
func TestSnFleetClaimViewNeverSpendsWithoutATap(t *testing.T) {
	for name, row := range map[string]struct {
		screen  string
		fixture func() *testingFleetClaim
	}{
		"the first claim": {SnFleetClaimScreenReady, func() *testingFleetClaim { return newTestingFleetClaim(t) }},
		"a lost spot": {SnFleetClaimScreenClaimAgain, func() *testingFleetClaim {
			fixture := newTestingFleetTappedClaim(t)
			fixture.chain.owned = true
			return fixture
		}},
		"a new payout key": {SnFleetClaimScreenApproveKey, func() *testingFleetClaim {
			fixture := newTestingFleetTappedClaim(t)
			fixture.server.status.AuthorizationMessage = testingFleetAuthorizationMessage(t, testingFleetOtherColdkeySeed, testingFleetPublic(t, testingFleetHotkeySeed), testingFleetNetworkId)
			return fixture
		}},
		"a sale of everything": {SnFleetClaimScreenConvertAll, func() *testingFleetClaim {
			fixture := newTestingFleetTappedClaim(t)
			fixture.chain.free, fixture.chain.canConvert, fixture.chain.takesAll, fixture.chain.alpha = 0, true, true, 3_000_000_000
			return fixture
		}},
		"no device": {SnFleetClaimScreenNeedsDevice, func() *testingFleetClaim {
			fixture := newTestingFleetTappedClaim(t)
			fixture.server.status.Counts.Checked = 0
			return fixture
		}},
	} {
		view := newTestingFleetView(t, row.fixture())
		view.attach()
		view.vc.SetScreenVisible(true)
		for range 20 {
			view.run(2 * time.Hour)
			view.vc.CheckNow()
			view.expect(name, row.screen)
		}
		view.open()
		view.attach()
		view.vc.SetScreenVisible(true)
		view.run(2 * time.Hour)
		view.expect(name+", in the next run", row.screen)
		if view.spent() || len(view.server.authorizations) != 0 || view.coldkey.signed != 0 {
			t.Fatalf("%s: it spent or signed", name)
		}
	}
}

// The ways a claim is paid for, each with what the claim does next once it may pay.
type testingFleetViewPayment struct {
	fixture func(t *testing.T) *testingFleetClaim
	// the screen the tap is on, and the free authorizations the claim sends
	screen         string
	authorizations int
	goesOn         func(view *testingFleetView) bool
}

func testingFleetViewPayments() map[string]*testingFleetViewPayment {
	claimWith := func(set func(fixture *testingFleetClaim)) func(t *testing.T) *testingFleetClaim {
		return func(t *testing.T) *testingFleetClaim {
			t.Helper()
			fixture := newTestingFleetClaim(t)
			set(fixture)
			return fixture
		}
	}
	registers := func(view *testingFleetView) bool { return 0 < len(view.chain.registers) }
	shows := func(screen string) func(view *testingFleetView) bool {
		return func(view *testingFleetView) bool { return view.vc.GetSnapshot().Screen == screen && !view.spent() }
	}
	return map[string]*testingFleetViewPayment{
		"with the TAO on the key": {claimWith(func(*testingFleetClaim) {}), SnFleetClaimScreenReady, 1, registers},
		"with a sale": {claimWith(func(fixture *testingFleetClaim) {
			fixture.chain.free, fixture.chain.canConvert, fixture.chain.alpha = 0, true, 9_000_000_000
		}), SnFleetClaimScreenReady, 1, func(view *testingFleetView) bool { return 0 < view.chain.converts }},
		"with a sale of everything": {claimWith(func(fixture *testingFleetClaim) {
			fixture.chain.free, fixture.chain.canConvert, fixture.chain.takesAll, fixture.chain.alpha = 0, true, true, 3_000_000_000
		}), SnFleetClaimScreenReady, 1, shows(SnFleetClaimScreenConvertAll)},
		"with the top-up": {claimWith(func(fixture *testingFleetClaim) {
			fixture.chain.free, fixture.server.status.TopUp.Available = 0, true
		}), SnFleetClaimScreenReady, 1, func(view *testingFleetView) bool { return 0 < view.server.topUps }},
		"from a wallet": {claimWith(func(fixture *testingFleetClaim) {
			fixture.store.phrase = ""
		}), SnFleetClaimScreenReady, 1, shows(SnFleetClaimScreenRegisterInWallet)},
		"again, for a lost spot": {func(t *testing.T) *testingFleetClaim {
			t.Helper()
			fixture := newTestingFleetTappedClaim(t)
			fixture.chain.owned = true
			return fixture
		}, SnFleetClaimScreenClaimAgain, 0, registers},
	}
}

// Taps the claim, and signs in the wallet when the key is in one.
func (self *testingFleetView) claimTapped(name string, screen string) {
	self.t.Helper()
	self.vc.SetScreenVisible(true)
	self.vc.claimStep()
	self.expect(name+", before the tap", screen)
	self.moveTo(self.clock.Add(defaultSnFleetClaimViewSettings().TapPause))
	self.vc.Tap()
	self.vc.claimStep()
	if self.store.phrase == "" {
		sign := self.expect(name+", the message", SnFleetClaimScreenSignInWallet)
		self.vc.SubmitWalletSignature(testingFleetWalletSign(self.t, testingFleetColdkeySeed, sign.WalletMessage))
		self.vc.claimStep()
	}
	self.authorizedOnServer()
}

// Until the window the server states, a tap sends the free authorization and nothing
// else, whatever would pay for the spot, for days, over restarts and with every button
// pressed again. The window can be the one after the next epoch's start.
func TestSnFleetClaimViewOnlyAuthorizesBeforeTheWindow(t *testing.T) {
	for name, payment := range testingFleetViewPayments() {
		view := newTestingFleetView(t, payment.fixture(t))
		const days = 7
		view.server.status.RegisterAfterBlock = int64(view.chain.block) + days*7200 - testingFleetViewHalfStep
		view.server.status.RegisterBeforeBlock = view.server.status.RegisterAfterBlock + 16_200
		opens := view.clock.Add(days * 24 * time.Hour)
		view.claimTapped(name, payment.screen)
		free := func(when string) {
			t.Helper()
			waiting := view.expect(name+", "+when, SnFleetClaimScreenWaitingToRegister)
			if waiting.TitleId != "top200_claim_window_title" || waiting.BodyId != "top200_claim_window_body" || waiting.DateMillis != opens.UnixMilli() || waiting.WalletCommand != "" || waiting.ActionEnabled {
				t.Fatalf("%s, %s: %+v", name, when, waiting)
			}
			if view.spent() || len(view.server.authorizations) != payment.authorizations || payment.authorizations < view.coldkey.signed {
				t.Fatalf("%s, %s: spent %v, %d authorizations, %d signed", name, when, view.spent(), len(view.server.authorizations), view.coldkey.signed)
			}
		}
		free("tapped")
		for range days - 1 {
			view.open()
			view.vc.SetScreenVisible(true)
			view.run(23 * time.Hour)
			view.vc.Tap()
			view.vc.CheckNow()
			view.run(time.Hour)
			free("a day later")
		}
		view.run(23 * time.Hour)
		free("an hour before")

		// it was the window that held it
		if !view.runUntil(2*time.Hour, func() bool { return payment.goesOn(view) }) {
			t.Fatalf("%s: it didn't go on in the window: %+v", name, view.vc.GetSnapshot())
		}
		if view.clock.Before(opens.Add(-5 * time.Minute)) {
			t.Fatalf("%s: it went on at %v, and the window opened at %v", name, view.clock, opens)
		}
	}
}

// In the window, and none of the network's devices can sign: a tap sends the free
// authorization and nothing else, whatever would pay for the spot, and the screen says
// what's missing.
func TestSnFleetClaimViewPaysNothingWithoutADevice(t *testing.T) {
	for name, payment := range testingFleetViewPayments() {
		view := newTestingFleetView(t, payment.fixture(t))
		view.server.status.Counts = snFleetDeviceCounts{}
		view.claimTapped(name, payment.screen)
		free := func(when string, bodyId string) {
			t.Helper()
			missing := view.expect(name+", "+when, SnFleetClaimScreenNeedsDevice)
			if missing.TitleId != "top200_claim_needs_device_title" || missing.BodyId != bodyId || missing.WalletCommand != "" || missing.ActionEnabled {
				t.Fatalf("%s, %s: %+v", name, when, missing)
			}
			if view.spent() || len(view.server.authorizations) != payment.authorizations || payment.authorizations < view.coldkey.signed {
				t.Fatalf("%s, %s: spent %v, %d authorizations, %d signed", name, when, view.spent(), len(view.server.authorizations), view.coldkey.signed)
			}
		}
		free("tapped", "top200_claim_needs_device_online")
		for range 3 {
			view.open()
			view.vc.SetScreenVisible(true)
			view.run(11 * time.Hour)
			view.vc.Tap()
			view.vc.CheckNow()
			view.run(time.Hour)
			free("half a day later", "top200_claim_needs_device_online")
		}
		view.server.status.Counts.StillToUpdate, *view.server.status.NoDevice = 2, true
		view.run(time.Hour)
		free("devices to update", "top200_claim_needs_device_update")

		// it was the device that held it
		view.server.status.Counts, *view.server.status.NoDevice = snFleetDeviceCounts{Checked: 1}, false
		if !view.runUntil(time.Hour, func() bool { return payment.goesOn(view) }) {
			t.Fatalf("%s: it didn't go on with a device: %+v", name, view.vc.GetSnapshot())
		}
	}
}

// The claim as the server of the release before answers it: it can't tell whether a device
// could fill the spot, and its window for registering is open. ready adds what the server
// says since, for a network with a device that can.
func testingFleetOldServerStatus(t *testing.T, status *snFleetClaimStatus, ready bool) *snFleetClaimStatus {
	t.Helper()
	text := func(value string) string {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	noDevice, checked := "", ""
	if ready {
		noDevice, checked = `"no_device":false,`, `,"checked":1`
	}
	answer := fmt.Sprintf(
		`{"binding_open":true,"claim_prompt":true,"consent_coldkey":%s,"chain_id":%d,"netuid":%d,"coordinator":%s,"authorization_message":%s,"registered":false,"uid":0,"current_epoch":%d,"current_block":%d,"next_epoch_start_block":%d,"register_after_block":%d,"register_before_block":%d,%s"counts":{"chosen":0,"ready":0,"bound":0,"refused":0,"still_to_update":0%s},"top_up":{"used":false,"available":%v,"landed":false}}`,
		text(status.ConsentColdkey), status.ChainId, status.Netuid, text(status.Coordinator), text(status.AuthorizationMessage),
		status.CurrentEpoch, status.CurrentBlock, status.NextEpochStartBlock, status.RegisterAfterBlock, status.RegisterBeforeBlock,
		noDevice, checked, status.TopUp.Available,
	)
	old := &snFleetClaimStatus{}
	if err := json.Unmarshal([]byte(answer), old); err != nil {
		t.Fatal(err)
	}
	return old
}

// Nothing is signed, sent or paid on the word of a server of the release before, whatever
// would pay for the spot and however often it's asked. The same answer with what the
// server says since goes on.
func TestSnFleetClaimViewWaitsForANewServer(t *testing.T) {
	for name, payment := range testingFleetViewPayments() {
		view := newTestingFleetView(t, payment.fixture(t))
		saves := view.store.saves
		view.server.status = testingFleetOldServerStatus(t, view.server.status, false)
		for range 4 {
			view.vc.SetScreenVisible(true)
			view.run(30 * time.Minute)
			view.vc.Tap()
			view.vc.CheckNow()
			view.run(30 * time.Minute)
			snapshot := view.vc.GetSnapshot()
			switch {
			case payment.authorizations == 0:
				// it was tapped before, so it's tried again
				if snapshot.Screen != SnFleetClaimScreenFailed || snapshot.BodyId != "top200_claim_error_server" {
					t.Fatalf("%s: %+v", name, snapshot)
				}
			case snapshot.Screen != SnFleetClaimScreenClosed || snapshot.TitleId != "earnings_top200_claiming_soon" || snapshot.Action != SnFleetClaimActionNone || snapshot.TileTaps:
				t.Fatalf("%s: %+v", name, snapshot)
			}
			view.open()
		}
		if view.spent() || len(view.server.authorizations) != 0 || view.coldkey.signed != 0 || view.store.saves != saves {
			t.Fatalf("%s: spent %v, %d authorizations, %d signed, %d saves", name, view.spent(), len(view.server.authorizations), view.coldkey.signed, view.store.saves-saves)
		}

		view.server.status = testingFleetOldServerStatus(t, view.server.status, true)
		view.claimTapped(name, payment.screen)
		if !view.runUntil(time.Hour, func() bool { return payment.goesOn(view) }) {
			t.Fatalf("%s: it didn't go on with the new server: %+v", name, view.vc.GetSnapshot())
		}
	}
}

// Old and new servers answer in turns while a release rolls out. A tap, and a wallet's
// signature, that an old one answers go on with the next new answer, and a claim that
// waits keeps its screen and its notification.
func TestSnFleetClaimViewOnServersInTurns(t *testing.T) {
	for name, phrase := range map[string]string{"a key on this device": testingFleetClaimPhrase, "a key in a wallet": ""} {
		fixture := newTestingFleetClaim(t)
		fixture.store.phrase = phrase
		view := newTestingFleetView(t, fixture)
		opens := int64(view.chain.block) + 7200 - testingFleetViewHalfStep
		answers := func(old bool) {
			// an old one's window is open already
			view.server.status.NoDevice, view.server.status.RegisterAfterBlock = new(bool), opens
			if old {
				view.server.status.NoDevice, view.server.status.RegisterAfterBlock = nil, 1000
			}
		}
		answers(false)
		view.vc.SetScreenVisible(true)
		view.vc.claimStep()
		view.expect(name, SnFleetClaimScreenReady)
		if phrase == "" {
			view.vc.Tap()
			view.vc.claimStep()
			sign := view.expect(name, SnFleetClaimScreenSignInWallet)
			answers(true)
			view.vc.SubmitWalletSignature(testingFleetWalletSign(t, testingFleetColdkeySeed, sign.WalletMessage))
		} else {
			answers(true)
			view.vc.Tap()
		}
		view.vc.claimStep()
		if failed := view.expect(name+", an old answer to the tap", SnFleetClaimScreenFailed); failed.BodyId != "top200_claim_error_server" || len(view.server.authorizations) != 0 {
			t.Fatalf("%s: %+v", name, failed)
		}
		answers(false)
		if !view.runUntil(10*time.Minute, func() bool { return len(view.server.authorizations) == 1 }) {
			t.Fatalf("%s: the tap was forgotten", name)
		}
		view.authorizedOnServer()
		waiting := view.expect(name+", a new answer", SnFleetClaimScreenWaitingToRegister)
		view.run(2 * time.Minute)
		answers(true)
		reads := view.server.statusReads
		view.vc.CheckNow()
		view.run(10 * time.Minute)
		if view.server.statusReads == reads {
			t.Fatalf("%s: no old server was asked", name)
		}
		if kept := view.expect(name+", an old answer while it waits", SnFleetClaimScreenWaitingToRegister); kept.DateMillis != waiting.DateMillis || kept.RemindAtMillis == 0 || kept.RemindAtMillis != waiting.RemindAtMillis {
			t.Fatalf("%s: %+v, and before %+v", name, kept, waiting)
		}
		if view.spent() || len(view.server.authorizations) != 1 {
			t.Fatalf("%s: spent %v, %d authorizations", name, view.spent(), len(view.server.authorizations))
		}
	}
}

// A second tap on "Claim your spot" can land on the button that sells everything, which
// takes none until it has been there for a moment. The tile's button never is that one.
func TestSnFleetClaimViewDoubleTapSellsNothing(t *testing.T) {
	fixture := newTestingFleetClaim(t)
	fixture.chain.free, fixture.chain.canConvert, fixture.chain.takesAll, fixture.chain.alpha = 0, true, true, 3_000_000_000
	view := newTestingFleetView(t, fixture)
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	view.vc.Tap()
	view.vc.claimStep()
	view.authorizedOnServer()
	asks := view.expect("after the tap", SnFleetClaimScreenConvertAll)
	if asks.TileTaps || !asks.ActionEnabled || asks.SoldText != "3.0000 SN25α" || asks.ReceivedText != "0.030000 TAO" {
		t.Fatalf("%+v", asks)
	}
	view.clock = view.clock.Add(300 * time.Millisecond)
	view.vc.Tap()
	view.vc.claimStep()
	if view.expect("the second tap", SnFleetClaimScreenConvertAll).Busy || view.chain.converts != 0 {
		t.Fatalf("%d sales", view.chain.converts)
	}

	// much more on the key than the screen said: it says so, and asks again
	view.clock = view.clock.Add(time.Second)
	view.chain.alpha = 4_000_000_000
	view.vc.Tap()
	view.vc.claimStep()
	if again := view.expect("a bigger sale", SnFleetClaimScreenConvertAll); again.SoldText != "4.0000 SN25α" || view.chain.converts != 0 {
		t.Fatalf("%+v, %d sales", again, view.chain.converts)
	}
	// and that takes a moment again
	view.vc.Tap()
	view.vc.claimStep()
	if view.chain.converts != 0 {
		t.Fatal("it sold on a tap for less")
	}
	view.clock = view.clock.Add(time.Second)
	view.vc.Tap()
	view.vc.claimStep()
	view.expect("the tap that saw it", SnFleetClaimScreenConverting)
	if view.chain.converts != 1 {
		t.Fatalf("%d sales", view.chain.converts)
	}
	// once: the next pass that needs all of it asks again
	view.run(10 * time.Minute)
	view.expect("not paid for yet", SnFleetClaimScreenConvertAll)
	if view.chain.converts != 1 {
		t.Fatalf("%d sales", view.chain.converts)
	}
}

// The app is closed at any point after the tap, and the next run finishes it, once.
func TestSnFleetClaimViewResumesInTheNextRun(t *testing.T) {
	// before the window: the authorization is on the server, and that is the tap
	fixture := newTestingFleetClaim(t)
	view := newTestingFleetView(t, fixture)
	fixture.server.status.RegisterAfterBlock = int64(fixture.chain.block) + 7200 - testingFleetViewHalfStep
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	view.vc.Tap()
	view.vc.claimStep()
	waiting := view.expect("a day early", SnFleetClaimScreenWaitingToRegister)
	opens := view.clock.Add(24*time.Hour - 5*time.Minute)
	if waiting.DateMillis != view.clock.Add(24*time.Hour).UnixMilli() || waiting.RemindAtMillis != opens.UnixMilli() || view.spent() {
		t.Fatalf("%+v", waiting)
	}
	view.authorizedOnServer()
	view.open()
	view.run(23 * time.Hour)
	if view.spent() {
		t.Fatal("before the window")
	}
	// it wakes when the window opens, with no screen showing
	if !view.runUntil(2*time.Hour, view.spent) || view.clock.Before(opens) || opens.Add(3*time.Minute).Before(view.clock) {
		t.Fatalf("registered %d times at %v, and the window opened at %v", len(view.chain.registers), view.clock, opens)
	}
	view.expect("in the window", SnFleetClaimScreenRegistering)

	// closed while the registration was in the pool: the pool has it, and it's waited for
	view.chain.registerErr = errSnFleetTransactionPending
	view.open()
	view.run(time.Minute)
	view.expect("in the pool", SnFleetClaimScreenRegistering)
	view.chain.registerErr = nil
	view.landed()
	sent := len(view.chain.registers)
	view.open()
	view.run(time.Hour)
	view.expect("landed", SnFleetClaimScreenChoosingDevices)
	if len(view.chain.registers) != sent {
		t.Fatalf("registered %d more times", len(view.chain.registers)-sent)
	}
}

// A tap for a lost spot stands while its registration waits for the window, days and app
// restarts included, and it pays for one registration.
func TestSnFleetClaimViewClaimAgainPaysOnce(t *testing.T) {
	fixture := newTestingFleetTappedClaim(t)
	fixture.chain.owned = true
	view := newTestingFleetView(t, fixture)
	fixture.server.status.RegisterAfterBlock = int64(fixture.chain.block) + 2*7200
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	view.expect("lost", SnFleetClaimScreenClaimAgain)
	view.clock = view.clock.Add(time.Second)
	view.vc.Tap()
	view.vc.claimStep()
	view.expect("tapped again", SnFleetClaimScreenWaitingToRegister)

	view.open()
	view.run(47 * time.Hour)
	if view.spent() {
		t.Fatal("before the window")
	}
	// the tap is used up before the registration is sent
	view.chain.onWrite = func() {
		if strings.Contains(view.noteText(), "claim_again") {
			t.Error("the tap still stands while its registration is sent")
		}
	}
	view.run(2 * time.Hour)
	if len(view.chain.registers) == 0 {
		t.Fatal("the tap was forgotten")
	}
	view.chain.onWrite = nil

	// and the app that was closed there doesn't pay again by itself
	registers := len(view.chain.registers)
	view.open()
	view.vc.SetScreenVisible(true)
	view.run(3 * time.Hour)
	view.expect("not landed", SnFleetClaimScreenClaimAgain)
	if registers != 1 || len(view.chain.registers) != 1 {
		t.Fatalf("registered %d times, then %d", registers, len(view.chain.registers))
	}

	// a disk that is full right when the tap is used up is written once it isn't
	view.clock = view.clock.Add(time.Minute)
	view.vc.Tap()
	view.vc.noteFile.dir = filepath.Join(view.dir, snFleetClaimViewFileName)
	view.vc.claimStep()
	if !strings.Contains(view.noteText(), "claim_again") || len(view.chain.registers) != 2 {
		t.Fatalf("CONTROL FAILED: note %s, registered %d times", view.noteText(), len(view.chain.registers))
	}
	view.vc.noteFile.dir = view.dir
	view.run(3 * time.Hour)
	view.expect("not landed again", SnFleetClaimScreenClaimAgain)
	if strings.Contains(view.noteText(), "claim_again") || len(view.chain.registers) != 2 {
		t.Fatalf("note %s, registered %d times", view.noteText(), len(view.chain.registers))
	}

	// one that landed uses the tap up too: losing the spot once more takes another
	view.clock = view.clock.Add(time.Minute)
	view.vc.Tap()
	view.vc.claimStep()
	view.landed()
	view.run(time.Hour)
	view.expect("landed", SnFleetClaimScreenChoosingDevices)
	view.chain.registered, view.server.status.Registered = false, false
	view.run(time.Hour)
	view.expect("lost once more", SnFleetClaimScreenClaimAgain)
	if len(view.chain.registers) != 3 {
		t.Fatalf("registered %d times", len(view.chain.registers))
	}
}

// A tap that couldn't reach something is tried again by itself for a while, with more
// time in between, and what it was allowed to do stays the same.
func TestSnFleetClaimViewRetriesATap(t *testing.T) {
	view := newTestingFleetView(t, newTestingFleetClaim(t))
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	view.server.statusErr = errors.New("down")
	view.vc.Tap()
	view.vc.claimStep()
	failed := view.expect("the server is down", SnFleetClaimScreenFailed)
	if failed.BodyId != "top200_claim_error_server" || failed.Action != SnFleetClaimActionTap || failed.ActionLabelId != "try_again" {
		t.Fatalf("%+v", failed)
	}
	reads := view.server.statusReads
	view.run(8 * time.Minute)
	if tries := view.server.statusReads - reads; tries < 2 || 4 < tries {
		t.Fatalf("%d tries in 8 minutes", tries)
	}
	view.server.statusErr = nil
	if !view.runUntil(10*time.Minute, view.spent) {
		t.Fatal("the tap was forgotten")
	}
	view.expect("the server is back", SnFleetClaimScreenRegistering)

	// much later a tap is asked for again
	late := newTestingFleetView(t, newTestingFleetClaim(t))
	late.vc.SetScreenVisible(true)
	late.vc.claimStep()
	late.server.statusErr = errors.New("down")
	late.vc.Tap()
	late.run(3 * time.Hour)
	late.server.statusErr = nil
	late.run(time.Hour)
	late.expect("hours later", SnFleetClaimScreenReady)
	if late.spent() || late.store.saves != 0 {
		t.Fatal("a tap was kept for hours")
	}
}

// A look nobody asked for that reaches nothing leaves the screen as it was, for an hour,
// and doesn't take the notification back.
func TestSnFleetClaimViewKeepsTheScreenWhileOffline(t *testing.T) {
	fixture := newTestingFleetTappedClaim(t)
	view := newTestingFleetView(t, fixture)
	fixture.server.status.RegisterAfterBlock = int64(fixture.chain.block) + 7200
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	before := view.expect("online", SnFleetClaimScreenWaitingToRegister)
	if !before.RemindKnown || before.RemindAtMillis == 0 {
		t.Fatalf("%+v", before)
	}
	view.server.statusErr = errors.New("offline")
	view.vc.CheckNow()
	view.moveTo(view.clock.Add(2 * time.Minute))
	view.vc.CheckNow()
	view.vc.claimStep()
	if after := view.expect("offline", SnFleetClaimScreenWaitingToRegister); after.RemindAtMillis != before.RemindAtMillis {
		t.Fatalf("%+v", after)
	}
	view.run(2 * time.Hour)
	failed := view.expect("offline for hours", SnFleetClaimScreenFailed)
	if !failed.RemindKnown || failed.RemindAtMillis != before.RemindAtMillis {
		t.Fatalf("%+v", failed)
	}
	view.server.statusErr = nil
	view.run(time.Hour)
	view.expect("online again", SnFleetClaimScreenWaitingToRegister)
}

// The network's coldkey is in a wallet: the message, its signature, and the command line
// that registers. Nothing is signed or spent here but by the hotkey.
func TestSnFleetClaimViewWalletPath(t *testing.T) {
	fixture := newTestingFleetClaim(t)
	fixture.store.phrase = ""
	view := newTestingFleetView(t, fixture)
	view.vc.SubmitWalletSignature("0x11")
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	if ready := view.expect("before the tap", SnFleetClaimScreenReady); ready.DetailId != "top200_claim_ready_cost_wallet" || view.store.saves != 0 {
		t.Fatalf("%+v", ready)
	}
	view.vc.Tap()
	view.vc.claimStep()
	sign := view.expect("the message", SnFleetClaimScreenSignInWallet)
	if sign.WalletMessage == "" || sign.WalletAddress == "" || sign.Action != SnFleetClaimActionSignInWallet {
		t.Fatalf("%+v", sign)
	}
	// the person is in the wallet, and comes back: the message stays
	view.run(10 * time.Minute)
	view.vc.SetScreenVisible(false)
	view.vc.SetScreenVisible(true)
	view.vc.CheckNow()
	view.vc.Tap()
	view.run(10 * time.Minute)
	if still := view.expect("back from the wallet", SnFleetClaimScreenSignInWallet); still.WalletMessage != sign.WalletMessage {
		t.Fatalf("%+v", still)
	}

	// a signature over something else, and trying again asks for one again
	view.vc.SubmitWalletSignature(testingFleetWalletSign(t, testingFleetColdkeySeed, "something else"))
	view.vc.claimStep()
	if wrong := view.expect("a wrong signature", SnFleetClaimScreenFailed); wrong.BodyId != "bittensor_error_message_mismatch" || len(view.server.authorizations) != 0 {
		t.Fatalf("%+v", wrong)
	}
	view.vc.Tap()
	view.vc.claimStep()
	view.expect("once more", SnFleetClaimScreenSignInWallet)

	view.vc.SubmitWalletSignature(" ")
	if view.vc.GetSnapshot().Busy {
		t.Fatal("an empty signature was taken")
	}
	signature := testingFleetWalletSign(t, testingFleetColdkeySeed, sign.WalletMessage)
	view.vc.SubmitWalletSignature(signature + "\n")
	view.vc.SubmitWalletSignature(signature)
	view.vc.claimStep()
	register := view.expect("signed", SnFleetClaimScreenRegisterInWallet)
	if register.WalletCommand == "" || len(view.server.authorizations) != 1 || view.spent() || view.coldkey.signed != 0 {
		t.Fatalf("%+v", register)
	}
	view.landed()
	view.run(10 * time.Minute)
	view.expect("registered by the wallet", SnFleetClaimScreenChoosingDevices)
	if view.spent() {
		t.Fatal("it spent")
	}
}

// Signing out, or another network signing in, stops everything: nothing is read, signed
// or spent for that network by a controller of this one.
func TestSnFleetClaimViewStopsWithItsSession(t *testing.T) {
	for name, network := range map[string]string{"another network": "019b2e10-0000-4d3e-8f01-000000000002", "signed out": "signed out"} {
		fixture := newTestingFleetTappedClaim(t)
		fixture.server.status.Counts.Checked = 0
		view := newTestingFleetView(t, fixture)
		view.attach()
		view.vc.SetScreenVisible(true)
		view.run(time.Hour)
		view.expect(name, SnFleetClaimScreenNeedsDevice)

		fixture.server.network = network
		fixture.server.status.Counts.Checked = 1
		reads, checks, saves := fixture.server.statusReads, len(fixture.server.workAsked), view.deviceStore.saves
		view.vc.Leave()
		view.run(26 * time.Hour)
		if view.spent() || fixture.server.statusReads != reads || len(fixture.server.workAsked) != checks || view.deviceStore.saves != saves || len(fixture.server.leaves) != 0 {
			t.Fatalf("%s: %d reads, %d checks, spent %v", name, fixture.server.statusReads-reads, len(fixture.server.workAsked)-checks, view.spent())
		}
		if failed := view.expect(name, SnFleetClaimScreenFailed); failed.DeviceBusy || failed.Busy {
			t.Fatalf("%s: %+v", name, failed)
		}

		// signed in again, it goes on
		fixture.server.network = ""
		view.run(time.Hour)
		view.expect(name+", and back", SnFleetClaimScreenRegistering)
	}
}

// The session changes in the middle of a step, between the chain's answers and what they
// lead to.
func TestSnFleetClaimViewSessionChangesMidStep(t *testing.T) {
	fixture := newTestingFleetTappedClaim(t)
	view := newTestingFleetView(t, fixture)
	view.claim.chain = &testingFleetSwitchingChain{testingFleetClaimChain: fixture.chain, onPlan: func() { fixture.server.network = "019b2e10-0000-4d3e-8f01-000000000002" }}
	view.vc.SetScreenVisible(true)
	view.run(time.Hour)
	view.expect("mid step", SnFleetClaimScreenFailed)
	if view.spent() || strings.Contains(view.noteText(), "019b2e10-0000-4d3e-8f01-000000000002") {
		t.Fatalf("spent %v, note %s", view.spent(), view.noteText())
	}
}

// The notification follows the claim: a moment while something waits for this device,
// none once nothing does, and the same moment read again is no change.
func TestSnFleetClaimViewReminder(t *testing.T) {
	fixture := newTestingFleetTappedClaim(t)
	view := newTestingFleetView(t, fixture)
	fixture.server.status.RegisterAfterBlock = int64(fixture.chain.block) + 7200
	opens := view.clock.Add(24 * time.Hour).UnixMilli()
	if view.vc.GetSnapshot().RemindKnown {
		t.Fatal("known before anything was read")
	}
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	if known := view.vc.GetSnapshot(); !known.RemindKnown || known.RemindAtMillis != opens {
		t.Fatalf("%+v", known)
	}
	// the chain's head moves in whole blocks, and the clock doesn't
	view.clock = view.clock.Add(6*time.Hour + 7*time.Second)
	view.chain.block += 6 * 300
	view.server.status.CurrentBlock += 6 * 300
	reads := view.server.statusReads
	view.vc.CheckNow()
	view.vc.claimStep()
	if view.server.statusReads == reads {
		t.Fatal("it didn't look")
	}
	if same := view.vc.GetSnapshot(); same.RemindAtMillis != opens {
		t.Fatalf("moved by %d ms", same.RemindAtMillis-opens)
	}

	view.run(19 * time.Hour)
	view.landed()
	view.manifested(t, 1, true)
	view.server.status.Counts = snFleetDeviceCounts{Chosen: 1, Ready: 1, Bound: 1, Checked: 1}
	view.run(time.Hour)
	if done := view.expect("done", SnFleetClaimScreenClaimed); !done.RemindKnown || done.RemindAtMillis != 0 {
		t.Fatalf("%+v", done)
	}

	// a session that can't move the claim says nothing about it
	other := newTestingFleetView(t, newTestingFleetTappedClaim(t))
	other.owner = false
	other.vc.SetScreenVisible(true)
	other.run(time.Hour)
	if snapshot := other.expect("not the owner", SnFleetClaimScreenOwnerOnly); snapshot.RemindKnown || other.spent() {
		t.Fatalf("%+v", snapshot)
	}
}

// With no spot key here and no screen showing, it asks nothing at all.
func TestSnFleetClaimViewIsQuietWithoutASpot(t *testing.T) {
	view := newTestingFleetView(t, newTestingFleetClaim(t))
	view.vc.CheckNow()
	view.run(48 * time.Hour)
	if view.server.statusReads != 0 {
		t.Fatalf("%d reads", view.server.statusReads)
	}
	view.vc.SetScreenVisible(true)
	view.run(time.Second)
	if view.server.statusReads != 1 {
		t.Fatalf("%d reads", view.server.statusReads)
	}
	// the same screen shown again and again is one look a minute
	for range 30 {
		view.vc.SetScreenVisible(false)
		view.vc.SetScreenVisible(true)
		view.vc.CheckNow()
		view.run(time.Second)
	}
	if view.server.statusReads != 1 {
		t.Fatalf("%d reads", view.server.statusReads)
	}
	view.vc.SetScreenVisible(false)
	view.run(48 * time.Hour)
	if view.server.statusReads != 1 {
		t.Fatalf("%d reads once the screen closed", view.server.statusReads)
	}
}

// This device asks for work while the app is open: soon after it opens when that is due,
// not before the server said when it isn't, and soon after a tap.
func TestSnFleetClaimViewChecksThisDevice(t *testing.T) {
	view := newTestingFleetView(t, newTestingFleetClaim(t))
	view.attach()
	view.run(20 * time.Second)
	if len(view.server.workAsked) != 0 {
		t.Fatal("it asked at once")
	}
	view.run(40 * time.Second)
	if len(view.server.workAsked) != 1 {
		t.Fatalf("asked %d times in the first minute", len(view.server.workAsked))
	}
	// opened again an hour later: the server said six
	view.run(time.Hour)
	view.open()
	view.attach()
	view.run(4 * time.Hour)
	if len(view.server.workAsked) != 1 {
		t.Fatalf("asked %d times", len(view.server.workAsked))
	}

	view.vc.SetScreenVisible(true)
	view.run(time.Second)
	view.vc.Tap()
	view.vc.claimStep()
	view.run(time.Minute)
	if len(view.server.workAsked) != 1 {
		t.Fatal("before the server's other processes know of the authorization")
	}
	view.run(2 * time.Minute)
	if len(view.server.workAsked) != 2 {
		t.Fatalf("asked %d times after the tap", len(view.server.workAsked))
	}

	// a device that isn't providing has nothing to ask for
	idle := newTestingFleetView(t, newTestingFleetClaim(t))
	idle.providing = false
	idle.attach()
	idle.run(24 * time.Hour)
	if len(idle.server.workAsked) != 0 {
		t.Fatalf("asked %d times", len(idle.server.workAsked))
	}
	idle.providing = true
	idle.vc.deviceMonitor.NotifyAll()
	idle.run(time.Minute)
	if len(idle.server.workAsked) != 1 {
		t.Fatal("providing started, and it didn't ask")
	}

	// a failure waits an hour, not a day
	failing := newTestingFleetView(t, newTestingFleetClaim(t))
	failing.server.workErr = &connect.HttpStatusError{StatusCode: 503}
	failing.attach()
	failing.run(3*time.Hour + time.Minute)
	if asked := len(failing.server.workAsked); asked != 4 {
		t.Fatalf("asked %d times", asked)
	}
	// and a server without the route is asked again after a week
	failing.server.workErr = &connect.HttpStatusError{StatusCode: 404}
	failing.run(6 * 24 * time.Hour)
	if asked := len(failing.server.workAsked); asked != 5 {
		t.Fatalf("asked %d times", asked)
	}
}

// While no device can fill the spot, this one asks every ten minutes, and the claim goes
// on as soon as the server counts one.
func TestSnFleetClaimViewGoesOnWithADevice(t *testing.T) {
	fixture := newTestingFleetTappedClaim(t)
	fixture.server.status.Counts.Checked = 0
	view := newTestingFleetView(t, fixture)
	view.vc.SetScreenVisible(true)
	view.attach()
	view.run(time.Hour)
	view.expect("no device", SnFleetClaimScreenNeedsDevice)
	if asked := len(fixture.server.workAsked); asked < 5 || 8 < asked {
		t.Fatalf("asked %d times in an hour", asked)
	}
	fixture.server.status.Counts.Checked = 1
	view.run(3 * time.Minute)
	view.expect("a device asked", SnFleetClaimScreenRegistering)
	if len(fixture.chain.registers) == 0 {
		t.Fatal("it didn't go on")
	}
}

func testingFleetViewBinding(from int64, to int64, current int64) *snFleetDeviceBinding {
	return &snFleetDeviceBinding{Bound: true, ChainId: 964, Netuid: 25, Coordinator: testingFleetCoordinatorHex(), Generation: 3, ValidFromEpoch: from, ValidToEpoch: to, CurrentEpoch: current}
}

// This device in the spot, taken out, and let in again, with the dates the row names.
func TestSnFleetClaimViewLeaveAndRejoin(t *testing.T) {
	fixture := newTestingFleetClaim(t)
	fixture.authorized(t)
	fixture.manifested(t, 1, true)
	fixture.server.status.CurrentEpoch = 7
	fixture.server.status.Counts = snFleetDeviceCounts{Chosen: 1, Ready: 1, Bound: 1, Checked: 1}
	work := testingFleetWork(t, testingFleetColdkeySeed, testingFleetHotkeySeed, 1)
	work.Consent = testingFleetConsent(t, testingFleetColdkeySeed, testingFleetNetworkId, 1)
	fixture.server.work = work
	view := newTestingFleetView(t, fixture)
	nextEpoch := view.clock.Add(3 * 24 * time.Hour)
	view.attach()
	view.vc.SetScreenVisible(true)
	view.run(5 * time.Minute)
	if view.signer.bindings != 1 {
		t.Fatalf("signed %d bindings", view.signer.bindings)
	}
	fixture.server.binding = testingFleetViewBinding(5, 16, 7)
	view.run(10 * time.Minute)
	in := view.expect("in the spot", SnFleetClaimScreenClaimed)
	if in.DeviceState != SnFleetClaimDeviceIn || in.DeviceAction != SnFleetClaimDeviceActionLeave || in.DeviceDateMillis != nextEpoch.UnixMilli() {
		t.Fatalf("%s %s %v", in.DeviceState, in.DeviceAction, time.UnixMilli(in.DeviceDateMillis))
	}

	// the server is down: the device stops signing at once, and the leave is tried again
	fixture.server.leaveErr = errors.New("down")
	view.vc.Rejoin()
	view.vc.Leave()
	view.vc.Leave()
	if !view.vc.GetSnapshot().DeviceBusy {
		t.Fatal("not busy")
	}
	view.run(time.Minute)
	failed := view.vc.GetSnapshot()
	if failed.DeviceState != SnFleetClaimDeviceLeaveFailed || failed.DeviceBusy || !view.deviceStore.state(t).Left || len(fixture.server.leaves) != 1 {
		t.Fatalf("%s, %d leaves", failed.DeviceState, len(fixture.server.leaves))
	}
	fixture.server.leaveErr = nil
	view.run(time.Hour)
	left := view.vc.GetSnapshot()
	if left.DeviceState != SnFleetClaimDeviceLeft || left.DeviceTextId != "top200_claim_device_left" || left.DeviceDateMillis != nextEpoch.UnixMilli() || left.DeviceAction != SnFleetClaimDeviceActionRejoin {
		t.Fatalf("%+v", left)
	}
	if leaves := fixture.server.leaves; len(leaves) != 2 || leaves[1].EffectiveEpoch != 8 {
		t.Fatalf("leaves %+v", leaves)
	}

	// the next run says the same, and signs nothing
	view.open()
	view.attach()
	view.vc.SetScreenVisible(true)
	view.run(time.Hour)
	if again := view.vc.GetSnapshot(); again.DeviceState != SnFleetClaimDeviceLeft || again.DeviceDateMillis != nextEpoch.UnixMilli() || len(fixture.server.leaves) != 2 || view.signer.bindings != 1 {
		t.Fatalf("%+v", again)
	}

	// after the epoch turned it's back in the pool
	fixture.server.binding.CurrentEpoch, fixture.server.status.CurrentEpoch = 8, 8
	fixture.server.status.NextEpochStartBlock += 50_400
	view.run(4 * 24 * time.Hour)
	if back := view.vc.GetSnapshot(); back.DeviceState != SnFleetClaimDeviceLeft || back.DeviceTextId != "top200_claim_device_left_now" {
		t.Fatalf("%+v", back)
	}

	// let back in, it asks for the consent again, which is how the server knows
	asked := len(fixture.server.workAsked)
	view.vc.Rejoin()
	view.run(time.Minute)
	if len(fixture.server.workAsked) == asked || !fixture.server.workAsked[asked] || view.deviceStore.state(t).Left {
		t.Fatalf("asked %v", fixture.server.workAsked[asked:])
	}
}

// Leaving doesn't wait for a registration that is running.
func TestSnFleetClaimViewLeavesDuringAStep(t *testing.T) {
	fixture := newTestingFleetTappedClaim(t)
	fixture.server.binding = testingFleetViewBinding(5, 16, 7)
	view := newTestingFleetView(t, fixture)
	view.attach()
	view.deviceStore.saved = ""
	fixture.chain.onWrite = func() {
		busy := view.expect("while it registers", SnFleetClaimScreenRegistering)
		if busy.Action != "" {
			t.Errorf("%+v", busy)
		}
		view.vc.askDevice(busy.DeviceAction, func(work *snFleetDeviceViewWork) { work.leave = true })
		view.vc.deviceStep()
	}
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	if len(fixture.chain.registers) != 1 || len(fixture.server.leaves) != 1 || !view.deviceStore.state(t).Left {
		t.Fatalf("%d registrations, %d leaves", len(fixture.chain.registers), len(fixture.server.leaves))
	}
}

// The server asks a device that left to do it once more, since the chain never saw it.
func TestSnFleetClaimViewLeavesAgain(t *testing.T) {
	fixture := newTestingFleetClaim(t)
	fixture.authorized(t)
	fixture.manifested(t, 1, true)
	fixture.server.status.CurrentEpoch = 7
	fixture.server.binding = testingFleetViewBinding(5, 16, 7)
	view := newTestingFleetView(t, fixture)
	view.attach()
	view.vc.SetScreenVisible(true)
	view.run(5 * time.Minute)
	view.vc.askDevice(view.vc.GetSnapshot().DeviceAction, func(work *snFleetDeviceViewWork) { work.leave = true })
	view.run(time.Minute)
	if view.vc.GetSnapshot().DeviceState != SnFleetClaimDeviceLeft {
		t.Fatalf("%+v", view.vc.GetSnapshot())
	}
	fixture.server.work = &snFleetDeviceWork{NextCheckSeconds: 21600, LeaveAgain: true}
	fixture.server.binding = testingFleetViewBinding(5, 16, 8)
	fixture.server.status.CurrentEpoch = 8
	fixture.server.status.NextEpochStartBlock += 50_400
	nextEpoch := view.clock.Add(time.Duration(fixture.server.status.NextEpochStartBlock-int64(fixture.chain.block)) * snBlockSeconds * time.Second)
	view.run(7 * time.Hour)
	left := view.vc.GetSnapshot()
	if left.DeviceTextId != "top200_claim_device_left" || left.DeviceDateMillis != snFleetClaimDate(nextEpoch.UnixMilli()) {
		t.Fatalf("%s %v, want %v", left.DeviceTextId, time.UnixMilli(left.DeviceDateMillis), nextEpoch)
	}
}

// A key this device trusted changed: it stops signing, says so in the next run too, and
// goes on once someone says that's right.
func TestSnFleetClaimViewStoppedDevice(t *testing.T) {
	fixture := newTestingFleetClaim(t)
	fixture.authorized(t)
	work := testingFleetWork(t, testingFleetColdkeySeed, testingFleetHotkeySeed, 1)
	work.Consent = testingFleetConsent(t, testingFleetColdkeySeed, testingFleetNetworkId, 1)
	fixture.server.work = work
	view := newTestingFleetView(t, fixture)
	view.attach()
	view.vc.SetScreenVisible(true)
	view.run(5 * time.Minute)
	fixture.server.work = &snFleetDeviceWork{NextCheckSeconds: 21600, Authorization: testingFleetAuthorization(t, testingFleetOtherColdkeySeed, testingFleetPublic(t, testingFleetHotkeySeed), testingFleetNetworkId)}
	view.run(7 * time.Hour)
	for range 2 {
		if stopped := view.vc.GetSnapshot(); stopped.DeviceState != SnFleetClaimDeviceStopped || stopped.DeviceAction != SnFleetClaimDeviceActionRejoin {
			t.Fatalf("%+v", stopped)
		}
		view.open()
		view.attach()
		view.vc.SetScreenVisible(true)
		view.run(time.Minute)
	}
	fixture.server.work = testingFleetWork(t, testingFleetOtherColdkeySeed, testingFleetHotkeySeed, 2)
	fixture.server.work.Consent = testingFleetConsent(t, testingFleetOtherColdkeySeed, testingFleetNetworkId, 2)
	view.vc.Rejoin()
	view.run(time.Minute)
	if again := view.vc.GetSnapshot(); again.DeviceState == SnFleetClaimDeviceStopped || view.signer.bindings != 2 {
		t.Fatalf("%+v, signed %d", again, view.signer.bindings)
	}
}

// The tunnel's device comes and goes, and with it what this device can do. The row stays.
func TestSnFleetClaimViewDeviceComesAndGoes(t *testing.T) {
	fixture := newTestingFleetClaim(t)
	fixture.authorized(t)
	fixture.server.status.CurrentEpoch = 7
	fixture.server.binding = testingFleetViewBinding(5, 16, 7)
	view := newTestingFleetView(t, fixture)
	view.vc.Leave()
	view.attach()
	view.vc.SetScreenVisible(true)
	work := testingFleetWork(t, testingFleetColdkeySeed, testingFleetHotkeySeed, 1)
	work.Consent = testingFleetConsent(t, testingFleetColdkeySeed, testingFleetNetworkId, 1)
	fixture.server.work = work
	view.run(5 * time.Minute)
	if view.listening != 1 || view.vc.GetSnapshot().DeviceAction != SnFleetClaimDeviceActionLeave {
		t.Fatalf("listening to %d, %+v", view.listening, view.vc.GetSnapshot())
	}
	view.vc.ClearDevice()
	view.run(time.Second)
	gone := view.vc.GetSnapshot()
	if view.listening != 0 || gone.DeviceAction != "" || gone.DeviceTextId == "" {
		t.Fatalf("listening to %d, %+v", view.listening, gone)
	}
	view.vc.Leave()
	view.run(time.Hour)
	if len(fixture.server.leaves) != 0 {
		t.Fatal("it left with no device")
	}
	view.attach()
	view.attach()
	view.run(time.Minute)
	if view.listening != 1 || view.vc.GetSnapshot().DeviceAction != SnFleetClaimDeviceActionLeave {
		t.Fatalf("listening to %d, %+v", view.listening, view.vc.GetSnapshot())
	}
}

// A device whose engine is in another process answers when it can. The app opens, hands
// over and closes the controller on its main thread, so none of those waits for it.
func TestSnFleetClaimViewNeverWaitsForTheDevice(t *testing.T) {
	view := newTestingFleetView(t, newTestingFleetClaim(t))
	view.vc.now = time.Now
	asked, answer, released := make(chan struct{}), make(chan struct{}), make(chan struct{})
	fleet := newTestingFleetDevice(t, view.server, view.signer, view.deviceStore)
	view.vc.run()
	view.vc.setDevice(&snFleetClaimViewDevice{
		fleet:     fleet,
		providing: func() bool { return false },
		listen: func() Sub {
			close(asked)
			<-answer
			return newSub(func() { close(released) })
		},
	})
	<-asked
	view.vc.ClearDevice()
	view.vc.SetScreenVisible(true)
	view.vc.Leave()
	view.vc.GetSnapshot()
	view.vc.Close()
	select {
	case <-released:
		t.Fatal("released before it answered")
	default:
	}
	close(answer)
	// what it took on is let go of once the device answers
	select {
	case <-released:
	case <-time.After(30 * time.Second):
		t.Fatal("it still listens to a device after it closed")
	}
}

type testingFleetViewListener func(snapshot *SnFleetClaimSnapshot)

func (self testingFleetViewListener) SnFleetClaimChanged(snapshot *SnFleetClaimSnapshot) {
	self(snapshot)
}

// The listener hears each state once, newest last, and nothing after it's closed.
func TestSnFleetClaimViewListener(t *testing.T) {
	view := newTestingFleetView(t, newTestingFleetClaim(t))
	view.vc.now = time.Now
	var lock sync.Mutex
	var versions []int64
	ready := make(chan *SnFleetClaimSnapshot, 1)
	sub := view.vc.AddListener(testingFleetViewListener(func(snapshot *SnFleetClaimSnapshot) {
		lock.Lock()
		defer lock.Unlock()
		versions = append(versions, snapshot.Version)
		if snapshot.Screen == SnFleetClaimScreenReady && len(ready) == 0 {
			ready <- snapshot
		}
	}))
	defer sub.Close()
	view.vc.run()
	view.vc.SetScreenVisible(true)
	select {
	case snapshot := <-ready:
		if snapshot.Version != view.vc.GetSnapshot().Version {
			t.Fatalf("heard %d, and it is %d", snapshot.Version, view.vc.GetSnapshot().Version)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("it heard nothing")
	}
	view.vc.Close()
	view.vc.Close()
	lock.Lock()
	defer lock.Unlock()
	for i := 1; i < len(versions); i += 1 {
		if versions[i] <= versions[i-1] {
			t.Fatalf("versions %v", versions)
		}
	}
}

// Nothing the controller keeps, says or shows holds a key.
func TestSnFleetClaimViewKeepsNoSecret(t *testing.T) {
	fixture := newTestingFleetTappedClaim(t)
	fixture.chain.owned = true
	view := newTestingFleetView(t, fixture)
	fixture.server.status.RegisterAfterBlock = int64(fixture.chain.block) + 7200
	view.vc.SetScreenVisible(true)
	view.vc.claimStep()
	view.clock = view.clock.Add(time.Minute)
	view.vc.Tap()
	view.vc.claimStep()
	texts := []string{view.noteText(), view.deviceStore.saved}
	if texts[0] == "" {
		t.Fatal("no note")
	}
	for _, text := range texts {
		if strings.Contains(text, testingFleetClaimPhrase) || strings.Contains(text, hex.EncodeToString(testingFleetHotkeySeed[:])) {
			t.Fatalf("%s", text)
		}
	}
	// another network's note isn't this one's
	fixture.server.network = "019b2e10-0000-4d3e-8f01-000000000002"
	view.open()
	if !view.vc.work.claimAgainUntil.IsZero() || view.vc.note.NetworkId != fixture.server.network {
		t.Fatalf("%+v", view.vc.note)
	}
}

// The files in the app's state directory: none yet is a new device, and one that can't be
// read isn't.
func TestSnFleetFile(t *testing.T) {
	file := &snFleetFile{dir: t.TempDir(), name: ".state"}
	if text := file.load(); text != "" {
		t.Fatalf("%q", text)
	}
	if !file.save(`{"a":1}`) || file.load() != `{"a":1}` || !file.save("two") || file.load() != "two" {
		t.Fatalf("%q", file.load())
	}
	if err := os.WriteFile(filepath.Join(file.dir, file.name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, unreadable := range map[string]*snFleetFile{
		"an empty file": file,
		"a directory":   {dir: filepath.Dir(file.dir), name: filepath.Base(file.dir)},
		"no directory":  {name: ".state"},
	} {
		text := unreadable.load()
		if _, err := snFleetLoadDeviceState(text, testingFleetId(t, testingFleetNetworkId), testingFleetId(t, testingFleetClientId)); text == "" || err == nil {
			t.Fatalf("%s: %q reads as a new device", name, text)
		}
	}
	if (&snFleetFile{name: ".state"}).save("x") {
		t.Fatal("saved nowhere")
	}
}
