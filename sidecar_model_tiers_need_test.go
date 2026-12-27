//go:build !ios_extension && !js

package sdk

// The acts that wait for the page of the privacy tiers: each keeps what the person
// asked for, says NeedsTiers, and goes on once by itself when the page is accepted,
// wherever that was.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The page's part of a test's source, which needs no page until needTiers. Safe for
// concurrent use.
type testModelTiersNeed struct {
	tiersLock sync.Mutex
	// open while the page waits for the person, nil for a page that is accepted
	accepted chan struct{}
}

func (self *testModelTiersNeed) needTiers() {
	self.tiersLock.Lock()
	defer self.tiersLock.Unlock()
	self.accepted = make(chan struct{})
}

func (self *testModelTiersNeed) acceptTiers() {
	self.tiersLock.Lock()
	defer self.tiersLock.Unlock()
	close(self.accepted)
	self.accepted = nil
}

func (self *testModelTiersNeed) waitsForTiers() chan struct{} {
	self.tiersLock.Lock()
	defer self.tiersLock.Unlock()
	return self.accepted
}

func (self *testModelTiersNeed) askModelTiers(ctx context.Context) error {
	if self.waitsForTiers() != nil {
		return errSidecarModelTiersNeeded
	}
	return nil
}

func (self *testModelTiersNeed) waitModelTiers(ctx context.Context) (bool, error) {
	accepted := self.waitsForTiers()
	if accepted == nil {
		return true, nil
	}
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-accepted:
		return true, nil
	}
}

// News of the page is heard at once, and an acceptance that came with none at the
// next look. A look that fails is made again, and only leaving ends the wait.
func TestSidecarModelTiersWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		news := make(chan struct{}, 1)
		answers := []func() (bool, error){
			func() (bool, error) { return false, errors.New("the daemon is starting") },
			func() (bool, error) { return false, nil },
			func() (bool, error) { return true, nil },
		}
		looks := 0
		look := func(ctx context.Context) (bool, error) {
			looks += 1
			return answers[looks-1]()
		}
		go func() {
			time.Sleep(time.Second)
			news <- struct{}{}
		}()
		connect.AssertEqual(t, sidecarModelTiersWaitWith(t.Context(), news, 5*time.Second, look), nil)
		connect.AssertEqual(t, looks, 3)
		connect.AssertEqual(t, time.Since(start), 6*time.Second)

		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			time.Sleep(12 * time.Second)
			cancel()
		}()
		err := sidecarModelTiersWaitWith(ctx, news, 5*time.Second, func(ctx context.Context) (bool, error) { return false, nil })
		connect.AssertEqual(t, errors.Is(err, context.Canceled), true)
	})
}

// Only the page's own refusal shows the page: another disclosure is not it.
func TestSidecarModelTiersRefusal(t *testing.T) {
	connect.AssertEqual(t, sidecarNeedsModelTiers(errSidecarModelTiersNeeded), true)
	connect.AssertEqual(t, sidecarNeedsModelTiers(&sidecar.DisclosureRequiredError{Id: sidecar.ComputeDisclosureIdModelTiers, Version: 1}), true)
	connect.AssertEqual(t, sidecarNeedsModelTiers(&sidecar.DisclosureRequiredError{Id: "plan:chatgpt", Version: 1}), false)
	connect.AssertEqual(t, sidecarNeedsModelTiers(errors.New("models:tiers")), false)
	connect.AssertEqual(t, sidecarNeedsModelTiers(nil), false)

	// the same from a daemon, by its reason and never by its words
	daemon := func(reason string, id string) error {
		return &sidecarControlError{Code: -32002, Message: "disclosure_required: models:tiers", Reason: reason, DisclosureId: id}
	}
	connect.AssertEqual(t, sidecarNeedsModelTiers(daemon("disclosure_required", "models:tiers")), true)
	connect.AssertEqual(t, sidecarNeedsModelTiers(daemon("disclosure_required", "plan:chatgpt")), false)
	connect.AssertEqual(t, sidecarNeedsModelTiers(daemon("", "models:tiers")), false)
}

// A tier that is off is known by its rule here and by its reason from a daemon. No
// other limit is taken for it.
func TestSidecarModelTierOffRefusal(t *testing.T) {
	connect.AssertEqual(t, sidecarModelTierOffRefused(&sidecar.ComputeModelRefusedError{Rule: sidecar.ComputeModelRuleTier}), true)
	connect.AssertEqual(t, sidecarModelTierOffRefused(&sidecar.ComputeModelRefusedError{Rule: sidecar.ComputeModelRuleFloor}), false)
	connect.AssertEqual(t, sidecarModelTierOffRefused(&sidecarControlError{Reason: "tier_off", Message: "your network turned it off"}), true)
	connect.AssertEqual(t, sidecarModelTierOffRefused(&sidecarControlError{Message: "tier_off"}), false)
	connect.AssertEqual(t, sidecarModelTierOffRefused(nil), false)
}

// A send waits with its text, is sent once after the page, and is taken back by
// Cancel, whatever is accepted later.
func TestSidecarAttachedSendWaitsForTheTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource()
		// the core says of its text that the page asks for it, and doesn't have it accepted
		offer := testAttachedOffer("high", "laptop", "high")
		offer.notice.acknowledged, offer.notice.onPage = false, true
		source.sessions = []*sidecarAttachedOffer{offer}
		source.needTiers()
		screen := openTestAttached(t, ownerCtx, source)
		screen.settled()
		source.take()
		screen.Send("", "small", "", "", "Read it")
		send := screen.settled().Send
		connect.AssertEqual(t, []any{send.Step, send.NeedsTiers, send.Task}, []any{SidecarAttachedSendTiers, true, "Read it"})
		connect.AssertEqual(t, testCallsOf(source.take(), "start"), 0)
		source.acceptTiers()
		send = screen.settled().Send
		connect.AssertEqual(t, []any{send.Step, send.NeedsTiers}, []any{SidecarAttachedSendNone, false})
		connect.AssertEqual(t, testCallsOf(source.take(), "start"), 1)

		source.needTiers()
		screen.Send("", "small", "", "", "Another")
		connect.AssertEqual(t, screen.settled().Send.NeedsTiers, true)
		screen.CancelSend()
		connect.AssertEqual(t, screen.settled().Send.Step, SidecarAttachedSendNone)
		source.acceptTiers()
		screen.settled()
		connect.AssertEqual(t, testCallsOf(source.take(), "start"), 0)
	})
}

// The review of an enclave waits for the page, and then shows the terms: accepting
// the page starts nothing.
func TestSidecarComputeReviewWaitsForTheTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.needTiers()
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openTask()
		holder.vc.ChooseSeller("tee-a")
		holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
		needsTiers := func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Launch.NeedsTiers }
		snapshot := holder.await("the page", needsTiers)
		connect.AssertEqual(t, []any{snapshot.Launch.State, snapshot.Launch.Terms == nil, snapshot.Launch.ErrorId}, []any{SidecarComputeLaunchChoosing, true, ""})
		connect.AssertEqual(t, []string{snapshot.Button.Act, snapshot.Button.State}, []string{SidecarComputeActReview, SidecarComputeButtonBusy})
		connect.AssertEqual(t, source.counted("plan"), 0)

		holder.vc.CancelStart()
		offerId := holder.ready(SidecarComputeActReview).Button.OfferId
		connect.AssertEqual(t, holder.vc.GetSnapshot().Launch.Provider, "tee-a")
		holder.vc.Proceed(offerId)
		holder.await("the page again", needsTiers)
		source.acceptTiers()
		holder.ready(SidecarComputeActStart)
		connect.AssertEqual(t, holder.vc.GetSnapshot().Launch.Terms.Name, "studio")
		sidecarViewSettle()
		connect.AssertEqual(t, []int{source.counted("launch"), source.counted("plan")}, []int{0, 1})
	})
}

// An enclave starts with exactly the terms that were reviewed, once, after the
// page, where that changed since. Not now leaves them to be started or not.
func TestSidecarComputeStartWaitsForTheTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openTask()
		holder.vc.ChooseSeller("tee-a")
		holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
		reviewed := holder.ready(SidecarComputeActStart).Button.OfferId
		source.needTiers()
		holder.vc.Proceed(reviewed)
		needsTiers := func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Launch.NeedsTiers }
		snapshot := holder.await("the page", needsTiers)
		connect.AssertEqual(t, snapshot.Launch.State, SidecarComputeLaunchReview)
		connect.AssertEqual(t, snapshot.Launch.Terms.Name, "studio")
		connect.AssertEqual(t, snapshot.Button.State, SidecarComputeButtonBusy)
		connect.AssertEqual(t, source.counted("launch"), 0)

		holder.vc.CancelStart()
		offerId := holder.ready(SidecarComputeActStart).Button.OfferId
		connect.AssertEqual(t, holder.vc.GetSnapshot().Launch.NeedsTiers, false)
		holder.vc.Proceed(offerId)
		holder.await("the page again", needsTiers)
		source.acceptTiers()
		holder.await("started", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Launch.State == SidecarComputeLaunchStarted
		})
		connect.AssertEqual(t, []int{source.counted("launch"), source.counted("plan")}, []int{1, 1})
	})
}

// Another choice made while the page is up takes the start back.
func TestSidecarComputeChangedChoiceStartsNothingAfterTheTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.needTiers()
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openTask()
		holder.vc.ChooseSeller("tee-a")
		holder.vc.Proceed(holder.ready(SidecarComputeActReview).Button.OfferId)
		holder.await("the page", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Launch.NeedsTiers })
		holder.vc.ChooseSeller("tee-b")
		source.acceptTiers()
		sidecarViewSettle()
		connect.AssertEqual(t, holder.vc.GetSnapshot().Launch.NeedsTiers, false)
		connect.AssertEqual(t, []int{source.counted("launch"), source.counted("plan")}, []int{0, 0})
	})
}

// A seller has the tier that the page has it in. One whose tier is off is shown and
// can't be chosen, and one that the page doesn't have has no pill.
func TestSidecarComputeSellersHaveTheirTiers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeEnclaveSource()
		source.catalog.tierIds = sidecarModelTierIds{"enclave:tee-b": {tierId: SidecarModelTierLight, off: true}}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openTask()
		rows := holder.vc.GetSnapshot().Sellers
		connect.AssertEqual(t, []any{rows.Get(0).TierId, rows.Get(0).TierOff}, []any{"", false})
		connect.AssertEqual(t, []any{rows.Get(1).TierId, rows.Get(1).TierOff}, []any{SidecarModelTierLight, true})
		holder.vc.ChooseSeller("tee-b")
		sidecarViewSettle()
		connect.AssertEqual(t, holder.vc.GetSnapshot().Launch.Provider, "")
	})
}

// An enclave in the person's own cloud waits for the page before anything of it is
// made; a plain machine there, which no company reads for a model, waits for none.
func TestSidecarCloudSetupWaitsForTheTiers(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		page.source.needTiers()
		page.settled()
		page.ChooseCloud(SidecarCloudAmazon)
		page.ChooseKind(SidecarCloudKindIndexerEnclave)
		page.Next()
		page.settled()
		page.ChooseRegion("us-east-2")
		page.Create(page.settled().Price.Version)
		snapshot := page.settled()
		connect.AssertEqual(t, []any{snapshot.NeedsTiers, snapshot.ActId, snapshot.NoticeId}, []any{true, "", ""})
		connect.AssertEqual(t, len(page.source.called("create")), 0)
		page.CancelCreate()
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NeedsTiers, snapshot.StepId, snapshot.Price != nil}, []any{false, SidecarCloudSetupPlace, true})

		page.Create(snapshot.Price.Version)
		connect.AssertEqual(t, page.settled().NeedsTiers, true)
		page.source.acceptTiers()
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NeedsTiers, snapshot.ActId}, []any{false, SidecarCloudSetupActCreate})
		connect.AssertEqual(t, len(page.source.called("create")), 1)
	})
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		page.source.needTiers()
		page.Create(testCloudPlace(page).Price.Version)
		connect.AssertEqual(t, page.settled().NeedsTiers, false)
		connect.AssertEqual(t, len(page.source.called("create")), 1)
	})
}

// A stopped enclave in the person's own cloud starts after the page, once. One whose
// tier is off says so and asks the cloud nothing.
func TestSidecarCloudMachineStartWaitsForTheTiers(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		const key = "m2"
		page.source.needTiers()
		page.Open(key)
		page.settled()
		page.StartMachine(key)
		snapshot := page.settled()
		connect.AssertEqual(t, []any{snapshot.NeedsTiers, snapshot.ActId, snapshot.NoticeId}, []any{true, "", ""})
		connect.AssertEqual(t, len(page.source.called("start")), 0)
		page.CancelStart()
		page.source.acceptTiers()
		connect.AssertEqual(t, page.settled().NeedsTiers, false)
		connect.AssertEqual(t, len(page.source.called("start")), 0)

		page.source.needTiers()
		page.StartMachine(key)
		connect.AssertEqual(t, page.settled().NeedsTiers, true)
		page.source.acceptTiers()
		connect.AssertEqual(t, page.settled().NeedsTiers, false)
		connect.AssertEqual(t, len(page.source.called("start")), 1)
	})
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		const key = "m2"
		page.source.set(func() {
			machine := *page.source.held[1]
			machine.TierId, machine.TierOff = SidecarModelTierLight, true
			page.source.held[1] = &machine
		})
		page.Open(key)
		page.settled()
		page.StartMachine(key)
		snapshot := page.settled()
		connect.AssertEqual(t, []string{snapshot.NoticeId, snapshot.NoticeErrorId}, []string{SidecarCloudMachineNoticeRefused, SidecarCloudErrorTierOff})
		connect.AssertEqual(t, len(page.source.called("start")), 0)
	})
}

// How many of the calls a source took are of a name.
func testCallsOf(calls string, name string) int {
	return strings.Count(calls, name)
}
