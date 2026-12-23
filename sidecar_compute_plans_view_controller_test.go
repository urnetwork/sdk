//go:build !ios_extension && !js

package sdk

// The plan sheets over a source that is not real: no request leaves, no store or
// browser opens, and nothing can be paid. Each test plays the app's part.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// A source whose answers a test sets, and which counts what is asked of it.
type testComputePlansSource struct {
	stateLock sync.Mutex
	catalog   *sidecarComputeCatalog
	tiersErr  error
	amounts   *sidecarComputeAmounts
	left      bool
	counts    map[string]int
	reported  []string

	subscribeAnswer func(plan string) (*sidecarComputePage, error)
	creditsAnswer   func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error)
	requestErr      error
	manageErr       error
	reportAnswer    func(report int) (status string, finalize string, err error)

	// T67's (sidecar_compute_plans_launch_test.go)
	enclaveRows []sidecarComputeEnclave
	machineRows []sidecarComputeMachine
	disclosed   bool
	launchErr   error
	launchRuns  bool
	launched    any
	cloudRows   []sidecarComputeCloudOffer
	// a daemon's source, which compares clouds only when the person asks
	cloudsAskOnly bool

	// when set, each read of the plans waits for one value
	tiersGate chan struct{}

	changed func()
	needed  func(action string)
	kept    func(byteCount int64)
}

func newTestComputePlansSource(catalog *sidecarComputeCatalog) *testComputePlansSource {
	return &testComputePlansSource{
		catalog: catalog, amounts: &sidecarComputeAmounts{balanceNanoUsd: 1_000_000_000}, counts: map[string]int{},
	}
}

func (self *testComputePlansSource) count(name string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts[name] += 1
}

func (self *testComputePlansSource) counted(name string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.counts[name]
}

// How often each thing but a read was asked for: what a payment, a proof, a
// request or a launch would add to.
func (self *testComputePlansSource) acts() map[string]int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	acts := maps.Clone(self.counts)
	delete(acts, "tiers")
	delete(acts, "balance")
	acts["report"] = len(self.reported)
	return acts
}

func (self *testComputePlansSource) set(change func(source *testComputePlansSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testComputePlansSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testComputePlansSource) tiers(ctx context.Context) (*sidecarComputeCatalog, error) {
	self.stateLock.Lock()
	gate := self.tiersGate
	self.counts["tiers"] += 1
	self.stateLock.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.tiersErr != nil {
		return nil, self.tiersErr
	}
	return self.catalog, nil
}

func (self *testComputePlansSource) balance(ctx context.Context) (*sidecarComputeAmounts, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["balance"] += 1
	if self.amounts == nil {
		return nil, errors.New("no balance")
	}
	return self.amounts, nil
}

func (self *testComputePlansSource) prompt(catalog *sidecarComputeCatalog, build sidecarComputeBuild, action string, asked bool) sidecarComputePrompt {
	return sidecarComputeCorePrompt(catalog, build, action, asked)
}

func (self *testComputePlansSource) subscribe(ctx context.Context, shown *sidecarComputeCatalog, plan string) (*sidecarComputePage, error) {
	self.count("subscribe")
	self.stateLock.Lock()
	catalog, answer := self.catalog, self.subscribeAnswer
	self.stateLock.Unlock()
	if !catalog.matchesReview(shown, plan) {
		return nil, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	}
	return answer(plan)
}

func (self *testComputePlansSource) buyCredits(ctx context.Context, credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
	self.count("credits")
	return self.creditsAnswer(credits, method)
}

func (self *testComputePlansSource) request(ctx context.Context, action string) error {
	self.count("request:" + action)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.requestErr
}

func (self *testComputePlansSource) managePage(ctx context.Context) (string, error) {
	self.count("manage")
	return "https://billing.example/subscriptions", self.manageErr
}

func (self *testComputePlansSource) notNow(ctx context.Context, action string) error {
	self.count("not_now:" + action)
	return nil
}

func (self *testComputePlansSource) storage(byteCount int64) *sidecarComputeStorageCost {
	if byteCount < 1000 {
		return nil
	}
	return &sidecarComputeStorageCost{byteCount: byteCount, retentionNanoUsd: 3, monthNanoUsd: 1}
}

func (self *testComputePlansSource) report(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error) {
	self.stateLock.Lock()
	self.reported = append(self.reported, purchaseJson)
	report, answer := len(self.reported), self.reportAnswer
	self.stateLock.Unlock()
	return answer(report)
}

func (self *testComputePlansSource) listen(changed func(), needed func(action string), kept func(byteCount int64)) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changed, self.needed, self.kept = changed, needed, kept
	return newSub(func() {})
}

// A holder of the controller, as an app is one: it reads the snapshot when told.
type testComputePlansHolder struct {
	t      *testing.T
	vc     *SidecarComputePlansViewController
	source *testComputePlansSource
	app    *sidecarTestApp[SidecarComputePlansSnapshot]
	calls  chan struct{}
}

func (self *testComputePlansHolder) ComputePlansChanged() {
	self.app.changed()
	select {
	case self.calls <- struct{}{}:
	default:
	}
}

func openTestComputePlans(ctx context.Context, t *testing.T, distribution string, source *testComputePlansSource) *testComputePlansHolder {
	t.Helper()
	return reopenTestComputePlans(ctx, t, distribution, source, "")
}

// Opens it with what the app kept of an earlier one.
func reopenTestComputePlans(ctx context.Context, t *testing.T, distribution string, source *testComputePlansSource, saved string) *testComputePlansHolder {
	t.Helper()
	holder := &testComputePlansHolder{t: t, source: source, calls: make(chan struct{}, 1)}
	holder.vc = newSidecarComputePlansViewController(ctx, source, defaultSidecarComputePlansSettings())
	holder.app = &sidecarTestApp[SidecarComputePlansSnapshot]{
		t: t, since: holder.vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarComputePlansSnapshot) int64 { return snapshot.Version },
	}
	sub := holder.vc.AddListener(holder)
	t.Cleanup(func() {
		sub.Close()
		holder.vc.Close()
		holder.app.checkGiven()
	})
	holder.vc.SetBuild(distribution, false)
	holder.vc.SetGuest(SidecarComputeGuestNo)
	if saved != "" {
		holder.vc.RestoreState(saved)
	}
	holder.vc.Start()
	return holder
}

// Waits for a snapshot that is as wanted, and answers it.
func (self *testComputePlansHolder) await(what string, wanted func(snapshot *SidecarComputePlansSnapshot) bool) *SidecarComputePlansSnapshot {
	self.t.Helper()
	// of the bubble's clock, so it is past every wait of the controller
	timeout := time.After(time.Hour)
	for {
		snapshot := self.vc.GetSnapshot()
		if wanted(snapshot) {
			return snapshot
		}
		select {
		case <-self.calls:
		case <-timeout:
			encoded, _ := json.MarshalIndent(snapshot, "", " ")
			self.t.Fatalf("never %s: %s", what, encoded)
		}
	}
}

// The actions queued so far have run once this returns.
func (self *testComputePlansHolder) settle() {
	self.t.Helper()
	ran := make(chan struct{})
	self.vc.do(func() { close(ran) })
	<-ran
}

func (self *testComputePlansHolder) ready(act string) *SidecarComputePlansSnapshot {
	self.t.Helper()
	return self.await("ready to "+act, func(snapshot *SidecarComputePlansSnapshot) bool {
		return snapshot.Button.Act == act && snapshot.Button.State == SidecarComputeButtonReady
	})
}

func (self *testComputePlansHolder) purchase(purchaseState string) *SidecarComputePlansSnapshot {
	self.t.Helper()
	return self.await("a payment that is "+purchaseState, func(snapshot *SidecarComputePlansSnapshot) bool {
		return snapshot.Purchase.State == purchaseState
	})
}

// Takes the handoff of the kind, as the app that does it.
func (self *testComputePlansHolder) take(kinds ...string) *SidecarComputeHandoff {
	self.t.Helper()
	var taken *SidecarComputeHandoff
	self.await("a handoff to "+strings.Join(kinds, " or "), func(snapshot *SidecarComputePlansSnapshot) bool {
		for _, handoff := range snapshot.Handoffs.getAll() {
			if slices.Contains(kinds, handoff.Kind) && self.vc.TakeHandoff(handoff.HandoffId) {
				taken = handoff
			}
		}
		return taken != nil
	})
	return taken
}

// Answers the app's read of its store: the three plans, each at a price in euro,
// and the subscriptions the account holds.
func (self *testComputePlansHolder) answerStore(owned ...sidecarComputeStoreOwned) {
	self.t.Helper()
	self.answerStoreRead(self.take(SidecarComputeHandoffReadStore), owned...)
}

func (self *testComputePlansHolder) answerStoreRead(handoff *SidecarComputeHandoff, owned ...sidecarComputeStoreOwned) {
	for _, tier := range sidecarComputeTiers {
		self.vc.StoreProduct(handoff.HandoffId, "compute."+tier+".monthly", tier+" 9,99 €")
	}
	for _, subscription := range owned {
		self.vc.StoreSubscription(handoff.HandoffId, subscription.productId, subscription.accountId, subscription.pending)
	}
	self.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffReadStore, SidecarComputeOutcomeDone)
}

// Answers each read of the store until its sheet is asked for.
func (self *testComputePlansHolder) sellInStore() *SidecarComputeHandoff {
	self.t.Helper()
	for {
		handoff := self.take(SidecarComputeHandoffReadStore, SidecarComputeHandoffBuyInStore)
		if handoff.Kind == SidecarComputeHandoffBuyInStore {
			return handoff
		}
		self.answerStoreRead(handoff)
	}
}

// Presses Mini in a store build up to the store's sheet.
func (self *testComputePlansHolder) openStoreSheet() *SidecarComputeHandoff {
	self.t.Helper()
	self.vc.Open(SidecarComputeSheetPlans, "enclave")
	self.answerStore()
	self.vc.Proceed(self.ready(SidecarComputeActPlan).Button.OfferId)
	self.answerStore()
	return self.take(SidecarComputeHandoffBuyInStore)
}

// A tap shows its sheet before anything is read, and the plans fill it in.
func TestSidecarComputePlansOpenAtOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.tiersGate = make(chan struct{})
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.settle()
		snapshot := holder.vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Sheet, SidecarComputeSheetPlans)
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadLoading)
		connect.AssertEqual(t, snapshot.Button.State, SidecarComputeButtonOff)
		connect.AssertEqual(t, snapshot.Button.Reason, SidecarComputeReasonLoading)
		close(source.tiersGate)
		snapshot = holder.ready(SidecarComputeActPlan)
		connect.AssertEqual(t, snapshot.ChosenPlan, "mini")
		connect.AssertEqual(t, snapshot.Button.NanoUsd, int64(14_990_000_000))
		connect.AssertEqual(t, snapshot.Plans.Len(), 6)
		choices := []string{}
		for _, plan := range snapshot.Choices.getAll() {
			choices = append(choices, plan.Plan)
		}
		connect.AssertEqual(t, choices, []string{"mini", "pro", "ultra"})
		connect.AssertEqual(t, source.counted("tiers"), 1)
	})
}

// A balance that can't be read hides no plan and stops no purchase: a card
// checkout for credits opens without it.
func TestSidecarComputeFailedBalanceDoesNotHideBuying(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.amounts = nil
		source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
			return &sidecarComputePage{url: "https://checkout.example/credits"}, nil, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetCredits, "model")
		holder.vc.SetCredits(23)
		snapshot := holder.await("20 credits", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Button.NanoUsd == 20_000_000_000 && snapshot.Button.State == SidecarComputeButtonReady
		})
		holder.vc.Proceed(snapshot.Button.OfferId)
		connect.AssertEqual(t, holder.take(SidecarComputeHandoffOpenUrl).Url, "https://checkout.example/credits")
		snapshot = holder.purchase(SidecarComputePurchaseBrowser)
		connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, SidecarComputeMoneyNo)
		connect.AssertEqual(t, snapshot.Purchase.Credits, int64(20))
		connect.AssertEqual(t, 0 < source.counted("balance"), true)
	})
}

// The credits are said to be there once the balance shows them, on the return
// from the browser.
func TestSidecarComputeCreditsArriveAfterTheBrowser(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
			return &sidecarComputePage{url: "https://checkout.example/credits"}, nil, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetCredits, "model")
		holder.vc.Proceed(holder.ready(SidecarComputeActCredits).Button.OfferId)
		holder.vc.HandoffDone(holder.take(SidecarComputeHandoffOpenUrl).HandoffId, SidecarComputeHandoffOpenUrl, SidecarComputeOutcomeDone)

		// back without paying: the page can be opened again
		reads := source.counted("balance")
		holder.vc.Refresh()
		holder.await("read again", func(snapshot *SidecarComputePlansSnapshot) bool {
			return reads < source.counted("balance") && !snapshot.Read.Refreshing
		})
		connect.AssertEqual(t, holder.ready(SidecarComputeActPage).Purchase.State, SidecarComputePurchaseBrowser)

		source.set(func(source *testComputePlansSource) {
			source.amounts = &sidecarComputeAmounts{balanceNanoUsd: 1_500_000_000, creditExpireMillis: 9}
		})
		holder.vc.Refresh()
		connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseDone).Purchase.MoneyMoved, SidecarComputeMoneyYes)
	})
}

// A price that moved between the sheet and the press buys nothing. The sheet has
// the new price, says that it changed, and the next press takes it.
func TestSidecarComputeMovedOfferIsShownAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		bought := make(chan string, 4)
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
			bought <- plan
			return &sidecarComputePage{url: "https://checkout.example/" + plan}, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		shown := holder.ready(SidecarComputeActPlan)
		source.set(func(source *testComputePlansSource) {
			source.catalog = testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.plans[2].monthNanoUsd = 15_990_000_000 })
		})
		holder.vc.Proceed(shown.Button.OfferId)
		moved := holder.await("the new price", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Purchase.State == SidecarComputePurchaseFailed && snapshot.Button.NanoUsd == 15_990_000_000
		})
		connect.AssertEqual(t, moved.Purchase.ErrorId, SidecarComputeErrorOfferChanged)
		connect.AssertEqual(t, moved.Purchase.MoneyMoved, SidecarComputeMoneyNo)
		connect.AssertEqual(t, moved.Button.State, SidecarComputeButtonReady)
		connect.AssertEqual(t, len(bought), 0)

		// a press drawn before the new price is refused by its offer alone
		holder.vc.Proceed(shown.Button.OfferId)
		holder.settle()
		connect.AssertEqual(t, source.counted("subscribe"), 1)
		holder.vc.Proceed(moved.Button.OfferId)
		holder.purchase(SidecarComputePurchaseBrowser)
		connect.AssertEqual(t, <-bought, "mini")
	})
}

// Two quick presses are one purchase, and a refresh in between disturbs nothing.
func TestSidecarComputeTwoPressesAreOnePurchase(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		release := make(chan struct{})
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
			<-release
			return &sidecarComputePage{url: "https://checkout.example/" + plan}, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		offerId := holder.ready(SidecarComputeActPlan).Button.OfferId
		holder.vc.Proceed(offerId)
		holder.vc.Proceed(offerId)
		holder.vc.Refresh()
		holder.vc.Dismiss()
		holder.settle()
		snapshot := holder.vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Sheet, SidecarComputeSheetPlans)
		connect.AssertEqual(t, snapshot.CanDismiss, false)
		connect.AssertEqual(t, snapshot.Button.State, SidecarComputeButtonBusy)
		close(release)
		holder.purchase(SidecarComputePurchaseBrowser)
		connect.AssertEqual(t, source.counted("subscribe"), 1)
	})
}

// A change in place whose answer was lost may have charged. The plans are read,
// and say it is on; when they don't, the sheet says it does not know.
func TestSidecarComputeLostAnswerOfAChangeInPlace(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, on := range []bool{true, false} {
			mini := testComputeCatalog().testPaid("mini", "stripe")
			source := newTestComputePlansSource(mini)
			source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
				if on {
					source.set(func(source *testComputePlansSource) { source.catalog = mini.testPaid(plan, "stripe") })
				}
				return nil, errors.New("connection reset")
			}
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.vc.Open(SidecarComputeSheetNone, "enclave")
			snapshot := holder.ready(SidecarComputeActPlan)
			connect.AssertEqual(t, snapshot.Sheet, SidecarComputeSheetUpgrade)
			connect.AssertEqual(t, snapshot.Button.ChargesNow, true)
			connect.AssertEqual(t, snapshot.ChangeNanoUsd, int64(15_000_000_000))
			reads := source.counted("tiers")
			holder.vc.Proceed(snapshot.Button.OfferId)
			if on {
				connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseDone).Purchase.MoneyMoved, SidecarComputeMoneyYes)
				continue
			}
			snapshot = holder.await("read again", func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.Purchase.State == SidecarComputePurchaseFailed && reads < source.counted("tiers")
			})
			connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, SidecarComputeMoneyUnknown)
			connect.AssertEqual(t, snapshot.Purchase.ErrorId, SidecarComputeErrorUnanswered)
			connect.AssertEqual(t, source.counted("subscribe"), 1)
			connect.AssertEqual(t, snapshot.Button.Act, SidecarComputeActCheck)
		}
	})
}

// "You won't be charged again" beside "Check again" is true: whatever the payment
// is, the press reads the plans and the balance, and nothing else. No purchase is
// sent, no proof is reported once more, and no page and no store sheet opens.
func TestSidecarComputeCheckAgainOnlyReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			state   string
			money   string
			credits int64
			// it is still not known after the check, and can be paid again
			buys bool
		}{
			{state: SidecarComputePurchaseCrediting, money: SidecarComputeMoneyYes},
			{state: SidecarComputePurchaseCrediting, money: SidecarComputeMoneyYes, credits: 25},
			{state: SidecarComputePurchaseStorePending, money: SidecarComputeMoneyUnknown},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyYes},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyUnknown, buys: true},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyUnknown, credits: 25, buys: true},
		} {
			source := newTestComputePlansSource(testComputeCatalog())
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			sheet, act, purchase := SidecarComputeSheetPlans, SidecarComputeActPlan, sidecarComputePurchase{plan: "mini"}
			if test.credits != 0 {
				sheet, act = SidecarComputeSheetCredits, SidecarComputeActCredits
				purchase = sidecarComputePurchase{credits: test.credits, method: sidecarComputeMethodCard}
			}
			holder.vc.Open(sheet, "enclave")
			holder.ready(act)
			holder.vc.do(func() {
				purchaseId := holder.vc.beginPurchase(purchase)
				holder.vc.change(func(state *sidecarComputePlansState) {
					state.before = &sidecarComputeAmounts{balanceNanoUsd: 1_000_000_000}
				})
				holder.vc.finishPurchase(purchaseId, test.state, test.money, SidecarComputeErrorNone)
			})
			// what the payment itself reads is over
			synctest.Wait()
			acts, reads := source.acts(), source.counted("tiers")
			snapshot := holder.ready(SidecarComputeActCheck)
			connect.AssertEqual(t, snapshot.Button.OfferId, "")
			connect.AssertEqual(t, snapshot.Button.NanoUsd, int64(0))
			connect.AssertEqual(t, snapshot.Button.ChargesNow, false)
			// a second press before the first is answered is nothing
			holder.vc.Proceed("")
			holder.vc.Proceed("")
			synctest.Wait()
			connect.AssertEqual(t, source.counted("tiers"), reads+1)
			connect.AssertEqual(t, source.acts(), acts)
			snapshot = holder.vc.GetSnapshot()
			connect.AssertEqual(t, snapshot.Handoffs.Len(), 0)
			connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Purchase.MoneyMoved}, []string{test.state, test.money})
			if !test.buys {
				act = SidecarComputeActCheck
			}
			connect.AssertEqual(t, []string{snapshot.Button.Act, snapshot.Button.State}, []string{act, SidecarComputeButtonReady})
		}
	})
}

// A check that does not answer says why, leaves the payment as it stands, and can
// be pressed again. One that finds the plan says it is on.
func TestSidecarComputeCheckThatFailsCanBePressedAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.ready(SidecarComputeActPlan)
		holder.vc.do(func() {
			purchaseId := holder.vc.beginPurchase(sidecarComputePurchase{plan: "mini"})
			holder.vc.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyUnknown, SidecarComputeErrorUnanswered)
		})
		holder.ready(SidecarComputeActCheck)
		source.set(func(source *testComputePlansSource) { source.tiersErr = &sidecarReadError{offline: true} })
		holder.vc.Proceed("")
		snapshot := holder.await("why not", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Purchase.CheckErrorId != "" })
		connect.AssertEqual(t, snapshot.Purchase.CheckErrorId, SidecarComputeErrorOffline)
		connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Button.Act, snapshot.Button.State},
			[]string{SidecarComputePurchaseFailed, SidecarComputeActCheck, SidecarComputeButtonReady})

		// closing the sheet does not forget it: the next one can't sell it again
		// before it was checked
		holder.vc.Dismiss()
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.ready(SidecarComputeActCheck)

		source.set(func(source *testComputePlansSource) {
			source.tiersErr = nil
			source.catalog = testComputeCatalog().testPaid("mini", "stripe")
		})
		holder.vc.Proceed("")
		snapshot = holder.purchase(SidecarComputePurchaseDone)
		connect.AssertEqual(t, []string{snapshot.Purchase.MoneyMoved, snapshot.Purchase.CheckErrorId, snapshot.CurrentPlan},
			[]string{SidecarComputeMoneyYes, SidecarComputeErrorNone, "mini"})
	})
}

// A first plan opens a page, so a lost answer took no money, and the press can be
// made again.
func TestSidecarComputeLostAnswerOfAFirstPlanTookNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
			return nil, &sidecarReadError{offline: true}
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.vc.Proceed(holder.ready(SidecarComputeActPlan).Button.OfferId)
		snapshot := holder.purchase(SidecarComputePurchaseFailed)
		connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, SidecarComputeMoneyNo)
		connect.AssertEqual(t, snapshot.Purchase.ErrorId, SidecarComputeErrorOffline)
		connect.AssertEqual(t, snapshot.Button.State, SidecarComputeButtonReady)
	})
}

// After the store charged, a plan read that fails, a report that fails and a
// server that is not ready are all the same to the person: paid, and being
// added. The proof is finished only once the server's answer is final.
func TestSidecarComputePaidPlanIsNeverAFailedRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		reports := make(chan int, 8)
		source.reportAnswer = func(report int) (status string, finalize string, err error) {
			reports <- report
			switch report {
			case 1:
				return "", "", &sidecarReadError{offline: true}
			case 2:
				return PurchaseReportStatusPending, "keep", nil
			}
			return PurchaseReportStatusCredited, "acknowledge", nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
		handoff := holder.openStoreSheet()
		connect.AssertEqual(t, handoff.ProductId, "compute.mini.monthly")
		connect.AssertEqual(t, handoff.AccountId, testComputeNetworkId)
		connect.AssertEqual(t, handoff.ReplaceProductId, "")

		source.set(func(source *testComputePlansSource) { source.tiersErr = errors.New("no plans") })
		proof := `{"product_id":"compute.mini.monthly","purchase_token":"secret-token"}`
		holder.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.mini.monthly", proof)
		holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffBuyInStore, SidecarComputeOutcomeDone)
		holder.vc.Refresh()
		connect.AssertEqual(t, <-reports, 1)
		snapshot := holder.await("crediting offline", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Purchase.State == SidecarComputePurchaseCrediting && snapshot.Purchase.ErrorId == SidecarComputeErrorOffline
		})
		connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, SidecarComputeMoneyYes)
		connect.AssertEqual(t, snapshot.Button.Act, SidecarComputeActCheck)
		for _, handoff := range snapshot.Handoffs.getAll() {
			connect.AssertEqual(t, handoff.Kind == SidecarComputeHandoffAcknowledge, false)
		}
		encoded, err := json.Marshal(snapshot)
		if err != nil || strings.Contains(string(encoded), "secret-token") {
			t.Fatalf("the snapshot holds the store's proof: %s %v", encoded, err)
		}
		connect.AssertEqual(t, holder.take(SidecarComputeHandoffAcknowledge).ProofId, "proof-1")
		snapshot = holder.purchase(SidecarComputePurchaseDone)
		connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, SidecarComputeMoneyYes)
		connect.AssertEqual(t, snapshot.Purchase.Plan, "mini")
		// Your plan is the one that was paid for, before the plans are read again
		connect.AssertEqual(t, snapshot.CurrentPlan, "mini")
		connect.AssertEqual(t, len(source.reported), 3)
	})
}

// A proof the app kept over a restart is reported again, and says so with no
// sheet open. What the server refuses is told as paid, with where it went.
func TestSidecarComputeProofIsReportedAgainAfterARestart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			status  string
			state   string
			errorId string
		}{
			{status: PurchaseReportStatusAlreadyCredited, state: SidecarComputePurchaseDone},
			{status: PurchaseReportStatusWrongNetwork, state: SidecarComputePurchaseFailed, errorId: SidecarComputeErrorPaidOtherNetwork},
			{status: PurchaseReportStatusInvalid, state: SidecarComputePurchaseFailed, errorId: SidecarComputeErrorPaidNotAccepted},
		} {
			source := newTestComputePlansSource(testComputeCatalog())
			source.reportAnswer = func(report int) (status string, finalize string, err error) {
				return test.status, "none", nil
			}
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
			holder.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.pro.monthly", "{}")
			holder.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.pro.monthly", "{}")
			connect.AssertEqual(t, holder.take(SidecarComputeHandoffForget).ProofId, "proof-1")
			snapshot := holder.purchase(test.state)
			connect.AssertEqual(t, snapshot.Purchase.Plan, "pro")
			connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, SidecarComputeMoneyYes)
			connect.AssertEqual(t, snapshot.Purchase.ErrorId, test.errorId)
			connect.AssertEqual(t, len(source.reported), 1)
		}
	})
}

// What the store's sheet answers without a proof.
func TestSidecarComputeStoreSheetOutcomes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			outcome string
			state   string
			money   string
			errorId string
		}{
			{outcome: SidecarComputeOutcomeCancelled, state: SidecarComputePurchaseNotPaid, money: SidecarComputeMoneyNo},
			{outcome: SidecarComputeOutcomePending, state: SidecarComputePurchaseStorePending, money: SidecarComputeMoneyUnknown},
			{outcome: SidecarComputeOutcomeDone, state: SidecarComputePurchaseCrediting, money: SidecarComputeMoneyYes},
			{outcome: SidecarComputeOutcomeFailed, state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyNo, errorId: SidecarComputeErrorStore},
			{outcome: SidecarComputeOutcomeUnknown, state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyUnknown, errorId: SidecarComputeErrorUnanswered},
		} {
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, newTestComputePlansSource(testComputeCatalog()))
			handoff := holder.openStoreSheet()
			holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffBuyInStore, test.outcome)
			snapshot := holder.purchase(test.state)
			connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, test.money)
			connect.AssertEqual(t, snapshot.Purchase.ErrorId, test.errorId)
		}
	})
}

// The store's own price, in its own currency, is what is shown and agreed to.
// Android compared it with the catalog's dollars before, and so refused every
// buyer whose account is not in dollars.
func TestSidecarComputeStorePriceIsTheStoresOwn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, newTestComputePlansSource(testComputeCatalog()))
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.answerStore()
		snapshot := holder.ready(SidecarComputeActPlan)
		connect.AssertEqual(t, snapshot.Button.StorePrice, "mini 9,99 €")
		connect.AssertEqual(t, snapshot.Button.ChargesNow, false)

		// at the press the store has another price: nothing opens
		holder.vc.Proceed(snapshot.Button.OfferId)
		handoff := holder.take(SidecarComputeHandoffReadStore)
		holder.vc.StoreProduct(handoff.HandoffId, "compute.mini.monthly", "mini 12,99 €")
		holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffReadStore, SidecarComputeOutcomeDone)
		snapshot = holder.purchase(SidecarComputePurchaseFailed)
		connect.AssertEqual(t, snapshot.Purchase.ErrorId, SidecarComputeErrorOfferChanged)
		connect.AssertEqual(t, snapshot.Button.StorePrice, "mini 12,99 €")
		connect.AssertEqual(t, snapshot.Button.State, SidecarComputeButtonReady)
	})
}

// UR Pro that goes on renewing beside a compute plan is told once the plan is
// paid for, never before ("Paying is always easy"), to those who may buy.
func TestSidecarComputeProRenewalsAreTold(t *testing.T) {
	pro := testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.networkPlan = sidecarComputePlanPro })
	for _, test := range []struct {
		catalog *sidecarComputeCatalog
		markets []string
	}{
		{catalog: pro.testPaid("mini", sidecarComputeMarketGoogle), markets: []string{sidecarComputeMarketApple, sidecarComputeMarketStripe}},
		{catalog: pro.testPaid("mini", sidecarComputeMarketApple), markets: []string{sidecarComputeMarketGoogle, sidecarComputeMarketStripe}},
		{catalog: testComputeCatalog().testPaid("mini", sidecarComputeMarketStripe), markets: []string{sidecarComputeMarketGoogle, sidecarComputeMarketApple}},
		// before a compute plan is paid for, after one ended, and to a person who
		// can end nothing
		{catalog: pro},
		{catalog: testComputeCatalog()},
		{catalog: pro.testPaid("mini", sidecarComputeMarketStripe).testWith(func(catalog *sidecarComputeCatalog) {
			catalog.period.state = sidecarComputePeriodEnded
		})},
		{catalog: pro.testPaid("mini", sidecarComputeMarketStripe).testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false })},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionLinux, newTestComputePlansSource(test.catalog))
			holder.vc.SetProRenewal("stripe", 5_000)
			holder.vc.SetProRenewal("apple", 9_000)
			holder.vc.SetProRenewal("google", 2_000)
			holder.vc.SetProRenewal("apple", 3_000)
			holder.vc.SetProRenewal("manual", 1_000)
			holder.vc.Open(SidecarComputeSheetPlans, "enclave")
			sidecarViewSettle()
			markets := []string{}
			for _, renewal := range holder.vc.GetSnapshot().ProRenewals.getAll() {
				markets = append(markets, renewal.Market)
			}
			connect.AssertEqual(t, markets, append([]string{}, test.markets...))

			// one that was ended is not told
			for _, store := range []string{"stripe", "apple", "google"} {
				holder.vc.SetProRenewal(store, 0)
			}
			holder.settle()
			connect.AssertEqual(t, holder.vc.GetSnapshot().ProRenewals.Len(), 0)
		})
	}
}

// Each renewal has the page where it is ended: the store's own, or one Stripe
// makes at the press. One that can't be opened says so, and can be pressed again.
func TestSidecarComputeManageRenewal(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog().testPaid("mini", sidecarComputeMarketStripe))
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionLinux, source)
		sidecarViewSettle()
		for _, test := range []struct {
			market string
			url    string
		}{
			{market: sidecarComputeMarketApple, url: "https://apps.apple.com/account/subscriptions"},
			{market: sidecarComputeMarketGoogle, url: "https://play.google.com/store/account/subscriptions"},
			{market: sidecarComputeMarketStripe, url: "https://billing.example/subscriptions"},
		} {
			holder.vc.ManageRenewal(test.market)
			sidecarViewSettle()
			connect.AssertEqual(t, holder.take(SidecarComputeHandoffOpenUrl).Url, test.url)
			connect.AssertEqual(t, holder.vc.GetSnapshot().ManageState, SidecarComputeActionNone)
		}
		connect.AssertEqual(t, source.counts["manage"], 1)
		holder.vc.ManageRenewal("manual")
		sidecarViewSettle()
		connect.AssertEqual(t, holder.vc.GetSnapshot().Handoffs.Len(), 0)

		// Stripe makes no page
		source.manageErr = errors.New("no page")
		holder.vc.ManageRenewal(sidecarComputeMarketStripe)
		sidecarViewSettle()
		connect.AssertEqual(t, holder.vc.GetSnapshot().ManageState, SidecarComputeActionFailed)
		connect.AssertEqual(t, holder.vc.GetSnapshot().Handoffs.Len(), 0)

		// and nothing here opens one
		holder.vc.ManageRenewal(sidecarComputeMarketApple)
		holder.vc.HandoffDone(holder.take(SidecarComputeHandoffOpenUrl).HandoffId, SidecarComputeHandoffOpenUrl, SidecarComputeOutcomeFailed)
		holder.settle()
		connect.AssertEqual(t, holder.vc.GetSnapshot().ManageState, SidecarComputeActionFailed)
		connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseNone)
	})
}

// A store that does not answer says so on the button, which reads it again.
func TestSidecarComputeStoreThatFailsCanBeReadAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, newTestComputePlansSource(testComputeCatalog()))
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		handoff := holder.take(SidecarComputeHandoffReadStore)
		holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffReadStore, SidecarComputeOutcomeFailed)
		holder.vc.Proceed(holder.ready(SidecarComputeActRetry).Button.OfferId)
		holder.answerStore()
		holder.ready(SidecarComputeActPlan)
	})
}

// A press while it is not known whether the network is a guest's asks for that.
// A guest is told why a sign-in comes first, the next press opens it, and the
// purchase goes on after it. Android dropped such a press with no word before.
func TestSidecarComputeGuestAddsASignInFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, newTestComputePlansSource(testComputeCatalog()))
		holder.vc.SetGuest(SidecarComputeGuestUnknown)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.answerStore()
		holder.vc.Proceed(holder.ready(SidecarComputeActPlan).Button.OfferId)
		holder.take(SidecarComputeHandoffCheckGuest)
		connect.AssertEqual(t, holder.vc.GetSnapshot().Button.State, SidecarComputeButtonBusy)
		holder.vc.SetGuest(SidecarComputeGuestYes)
		snapshot := holder.purchase(SidecarComputePurchaseSignIn)
		connect.AssertEqual(t, snapshot.Handoffs.Len(), 0)
		connect.AssertEqual(t, []string{snapshot.Button.Act, snapshot.Button.State}, []string{SidecarComputeActSignIn, SidecarComputeButtonReady})
		holder.vc.Proceed(snapshot.Button.OfferId)
		holder.take(SidecarComputeHandoffAddSignIn)
		holder.vc.SetGuest(SidecarComputeGuestNo)
		holder.answerStore()
		connect.AssertEqual(t, holder.take(SidecarComputeHandoffBuyInStore).ProductId, "compute.mini.monthly")
	})
}

func TestSidecarComputeGuestThatStaysUnknownIsSaid(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
		holder.vc.SetGuest(SidecarComputeGuestUnknown)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.answerStore()
		holder.vc.Proceed(holder.ready(SidecarComputeActPlan).Button.OfferId)
		snapshot := holder.purchase(SidecarComputePurchaseFailed)
		connect.AssertEqual(t, snapshot.Purchase.ErrorId, SidecarComputeErrorGuestUnknown)
		connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, SidecarComputeMoneyNo)
		connect.AssertEqual(t, snapshot.Button.State, SidecarComputeButtonReady)
	})
}

// A coin's invoice stays until it expires. Then the button asks for a new one,
// and choosing another way to pay keeps the amount.
func TestSidecarComputeInvoiceExpiresAndKeepsTheAmount(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
			return nil, &sidecarComputeInvoiceAnswer{
				intentId: "test", asset: method, quantity: credits / 5, network: "test", networkWarning: "test",
				amount: "0.2", address: "fixture", expiresMillis: time.Now().Add(20 * time.Millisecond).UnixMilli(),
			}, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetCredits, "model")
		holder.await("the plans", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.CreditsMax != 0 })
		holder.vc.SetCredits(250)
		holder.vc.SetMethod(CryptoAssetBtc)
		snapshot := holder.await("an amount a coin sells", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Credits == 100 })
		connect.AssertEqual(t, snapshot.CreditsLowered, true)
		holder.vc.Proceed(snapshot.Button.OfferId)
		snapshot = holder.await("an expired invoice", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Invoice != nil && snapshot.Invoice.Expired
		})
		connect.AssertEqual(t, snapshot.Button.Act, SidecarComputeActQuote)
		connect.AssertEqual(t, snapshot.Button.State, SidecarComputeButtonReady)
		connect.AssertEqual(t, snapshot.Purchase.MoneyMoved, SidecarComputeMoneyNo)
		holder.vc.SetMethod("card")
		snapshot = holder.await("the card", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.CreditsMethod == "card" })
		connect.AssertEqual(t, snapshot.Credits, int64(100))
		connect.AssertEqual(t, snapshot.Invoice, (*SidecarComputeInvoice)(nil))
	})
}

// One who may not buy asks those who may, once, and sees that it was sent. One
// who was allowed meanwhile sees the plans.
func TestSidecarComputeMemberAsksThoseWhoMayBuy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		member := testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false })
		source := newTestComputePlansSource(member)
		source.requestErr = &sidecarReadError{offline: true}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "search")
		holder.await("the request", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Sheet == SidecarComputeSheetRequest })
		holder.vc.Proceed("")
		snapshot := holder.await("a request that failed", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.RequestState == SidecarComputeRequestFailed
		})
		connect.AssertEqual(t, snapshot.RequestErrorId, SidecarComputeErrorOffline)
		source.set(func(source *testComputePlansSource) { source.requestErr = nil })
		holder.vc.Proceed("")
		snapshot = holder.await("sent", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.RequestState == SidecarComputeRequestSent
		})
		connect.AssertEqual(t, snapshot.Button.Reason, SidecarComputeReasonSent)
		connect.AssertEqual(t, source.counted("request:search"), 2)

		holder.vc.Open(SidecarComputeSheetPlans, "search")
		source.set(func(source *testComputePlansSource) { source.catalog = testComputeCatalog() })
		holder.await("the request again", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.RequestState == SidecarComputeRequestNone
		})
		holder.vc.Proceed("")
		holder.await("the plans", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Sheet == SidecarComputeSheetPlans })
		connect.AssertEqual(t, source.counted("request:search"), 2)
	})
}

// A refusal opens a sheet only over nothing, or over its own estimate, and only
// the sheets it opened are silenced by closing them.
func TestSidecarComputeRefusalOpensOverItsOwnEstimateAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.settle()
		source.kept(10)
		source.needed("work")
		holder.settle()
		connect.AssertEqual(t, holder.vc.GetSnapshot().Sheet, SidecarComputeSheetNone)

		source.kept(40_000_000_000)
		holder.settle()
		source.needed("model")
		holder.settle()
		snapshot := holder.vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Sheet, SidecarComputeSheetStorage)
		connect.AssertEqual(t, snapshot.StorageByteCount, int64(40_000_000_000))
		source.needed("storage")
		snapshot = holder.await("the plans", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Sheet == SidecarComputeSheetPlans })
		connect.AssertEqual(t, snapshot.StorageByteCount, int64(40_000_000_000))
		holder.vc.Dismiss()
		holder.settle()

		holder.vc.Open(SidecarComputeSheetPlans, "model")
		holder.settle()
		source.needed("storage")
		holder.vc.Dismiss()
		holder.settle()
		sent := make(chan struct{})
		holder.vc.do(func() { holder.vc.otherSends.add(func() { close(sent) }) })
		<-sent
		connect.AssertEqual(t, source.counted("not_now:storage"), 1)
		connect.AssertEqual(t, source.counted("not_now:model"), 0)
	})
}

// Pay as you go that still covers the work asks for nothing. A person who asks
// for the plans sees them all the same.
func TestSidecarComputePaygoSilencesARefusalAndNotAPerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		covered := testComputeCatalog().testPaid("ultra", "stripe").testWith(func(catalog *sidecarComputeCatalog) {
			catalog.paygo = &sidecarComputePaygo{state: "on", blockNanoUsd: 5, capNanoUsd: 15}
		})
		source := newTestComputePlansSource(covered)
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.settle()
		source.needed("model")
		holder.await("read", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.CurrentPlan == "ultra" })
		connect.AssertEqual(t, holder.vc.GetSnapshot().Sheet, SidecarComputeSheetNone)
		holder.vc.Open(SidecarComputeSheetNone, "model")
		holder.await("the credits", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Sheet == SidecarComputeSheetCredits })
	})
}

// The last suggestion is used once it has shown the plans, not by a press that
// led to an error.
func TestSidecarComputeLastSuggestionCountsWhenThePlansShow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.tiersErr = errors.New("no plans")
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.SetSuggestion(SidecarComputeSuggestionCompute)
		holder.vc.AdvanceSuggestion(SidecarComputeSuggestionCompute, true)
		snapshot := holder.ready(SidecarComputeActRetry)
		connect.AssertEqual(t, snapshot.Suggestion, SidecarComputeSuggestionCompute)
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadFailed)
		source.set(func(source *testComputePlansSource) { source.tiersErr = nil })
		holder.vc.Proceed(snapshot.Button.OfferId)
		connect.AssertEqual(t, holder.ready(SidecarComputeActPlan).Suggestion, SidecarComputeSuggestionDone)
	})
}

// Another member signed in: the sheet, the payment and the plans are gone, and
// no press reaches the source.
func TestSidecarComputeLeavesWithTheMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		offerId := holder.ready(SidecarComputeActPlan).Button.OfferId
		source.set(func(source *testComputePlansSource) { source.left = true })
		snapshot := holder.vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Sheet, SidecarComputeSheetNone)
		connect.AssertEqual(t, snapshot.Plans.Len(), 0)
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		holder.vc.Proceed(offerId)
		holder.settle()
		connect.AssertEqual(t, source.counted("subscribe"), 0)
	})
}

// A press that is on its way is never the button's last word: every state of the
// button that can't be pressed says why, over every purchase state and build.
func TestSidecarComputeButtonIsNeverOffWithoutAReason(t *testing.T) {
	catalogs := []*sidecarComputeCatalog{
		nil, testComputeCatalog(), testComputeCatalog().testPaid("mini", "stripe"), testComputeCatalog().testPaid("ultra", "google_play"),
		testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false }),
		testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.salesOpen = false; catalog.credits = nil }),
	}
	builds := []sidecarComputeBuild{testComputeDirect, testComputePlay, testComputeApple, {}, sidecarComputeBuildOf(ClientDistributionPlay, true)}
	purchases := []string{
		SidecarComputePurchaseNone, SidecarComputePurchaseChecking, SidecarComputePurchaseStore, SidecarComputePurchaseSignIn,
		SidecarComputePurchaseBrowser, SidecarComputePurchaseInvoice, SidecarComputePurchaseStorePending, SidecarComputePurchaseCrediting,
		SidecarComputePurchaseDone, SidecarComputePurchaseNotPaid, SidecarComputePurchaseFailed,
	}
	count := 0
	for _, catalog := range catalogs {
		for _, build := range builds {
			for _, sheet := range []string{SidecarComputeSheetPlans, SidecarComputeSheetUpgrade, SidecarComputeSheetCredits, SidecarComputeSheetRequest} {
				for _, purchase := range purchases {
					for _, chosen := range []string{"", "mini", "ultra"} {
						state := &sidecarComputePlansState{catalog: catalog, build: build, sheet: sheet, chosen: chosen, method: "card"}
						state.purchase.state = purchase
						button := state.button()
						if button.state == SidecarComputeButtonOff && button.reason == "" {
							t.Errorf("%s %s %q off with no reason", sheet, purchase, chosen)
						}
						if button.act == "" && purchase != SidecarComputePurchaseDone && purchase != SidecarComputePurchaseInvoice {
							t.Errorf("%s %s has no button", sheet, purchase)
						}
						count += 1
					}
				}
			}
		}
	}
	connect.AssertEqual(t, count, 6*5*4*11*3)
}

// A handoff that a newer one of its kind replaced is no one's to do: two store
// sheets would open, or an answer would go to no one.
func TestSidecarComputePlansReplacedHandoff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, newTestComputePlansSource(testComputeCatalog()))
		handoffIds := []int64{}
		holder.vc.do(func() {
			for range 2 {
				handoffIds = append(handoffIds, holder.vc.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffBuyInStore}))
			}
		})
		holder.settle()
		connect.AssertEqual(t, holder.vc.TakeHandoff(handoffIds[0]), false)
		connect.AssertEqual(t, holder.vc.TakeHandoff(handoffIds[1]), true)
		connect.AssertEqual(t, holder.vc.TakeHandoff(handoffIds[1]), false)
	})
}
