//go:build !ios_extension && !js

package sdk

// The plan sheets over a source that is not real: no request leaves, no store or
// browser opens, and nothing can be paid. Each test plays the app's part.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	testModelTiersNeed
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
	machinesErr error
	disclosed   bool
	launchErr   error
	// the state the enclaves show the start in, "" for one that isn't among them
	launchState string
	launched    any
	cloudRows   []sidecarComputeCloudOffer
	// a daemon's source, which compares clouds only when the person asks
	cloudsAskOnly bool

	// pay as you go's (sidecar_compute_paygo_test.go)
	paygoMeter   sidecarComputePaygoMeter
	paygoErr     error
	paygoSetErr  error
	paygoDelay   time.Duration
	paygoChanges []string

	// a change of the plan from its next renewal (sidecar_compute_change_test.go): what
	// comes of one that arrived, nil for made, and each that was made
	changeErr error
	changes   []string

	// this device holds no sign-in of the account's own
	noAccountSignIn bool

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
	if catalog.buysSignedIn && !self.holdsAccountSignIn() {
		return nil, errSidecarComputeAccountSignIn
	}
	return answer(plan)
}

func (self *testComputePlansSource) holdsAccountSignIn() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.noAccountSignIn
}

func (self *testComputePlansSource) buyCredits(ctx context.Context, shown *sidecarComputeCatalog, credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
	self.count("credits")
	if shown.buysSignedIn && !self.holdsAccountSignIn() {
		return nil, nil, errSidecarComputeAccountSignIn
	}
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
	// what its device keeps
	store *testKeptPurchases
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

// Opens it after a restart, with a copy of what the device kept of an earlier one (saved).
func reopenTestComputePlans(ctx context.Context, t *testing.T, distribution string, source *testComputePlansSource, saved string) *testComputePlansHolder {
	t.Helper()
	return openTestComputePlansOf(ctx, t, distribution, source, newTestKeptPurchases(t, saved), SidecarComputeGuestNo)
}

// Opens it on the device that keeps store. Two of one store are two windows of an app.
func openTestComputePlansOf(ctx context.Context, t *testing.T, distribution string, source *testComputePlansSource, store *testKeptPurchases, guest string) *testComputePlansHolder {
	t.Helper()
	holder := &testComputePlansHolder{t: t, source: source, calls: make(chan struct{}, 1), store: store}
	holder.vc = newSidecarComputePlansViewController(ctx, source, store.purchases(), defaultSidecarComputePlansSettings())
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
	holder.vc.SetGuest(guest)
	holder.vc.Start()
	return holder
}

// What the device keeps once the actions so far have run, "" for nothing.
func (self *testComputePlansHolder) saved() string {
	self.t.Helper()
	self.settle()
	return self.store.saved()
}

// Whether a payment is among it, also one that the sheets went on from.
func (self *testComputePlansHolder) keepsPayment() bool {
	self.t.Helper()
	return strings.Contains("\n"+self.saved(), "\n"+sidecarKeptComputePayment)
}

// The payment that waits for its end in saved, nil for none.
func testKeptPaymentIn(t *testing.T, saved string) *sidecarComputeKeptPayment {
	t.Helper()
	for line := range strings.Lines(saved) {
		_, text, _ := strings.Cut(line, "\t")
		kept := sidecarComputeKept{}
		connect.AssertEqual(t, json.Unmarshal([]byte(text), &kept), nil)
		if kept.Payment != nil {
			return kept.Payment
		}
	}
	return nil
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
		// what lies with URnetwork without credit; Community has none, and a plan the service says nothing of
		connect.AssertEqual(t, []int64{snapshot.Plans.Get(0).StorageByteCount, snapshot.Plans.Get(1).StorageByteCount, snapshot.Plans.Get(2).StorageByteCount, snapshot.Plans.Get(5).StorageByteCount},
			[]int64{0, 10_000_000_000, 0, 10_000_000_000})
		choices := []string{}
		for _, plan := range snapshot.Choices.getAll() {
			choices = append(choices, plan.Plan)
		}
		connect.AssertEqual(t, choices, []string{"mini", "pro", "ultra"})
		connect.AssertEqual(t, source.counted("tiers"), 1)
	})
}

// A link opens the plan it names, before the plans are read, and buys nothing.
// One that the network has, or has a larger one of, stays chosen and says why. A
// member who may not buy asks for it, and a plan that is none opens nothing.
func TestSidecarComputeOpenPlanChoosesTheNamedOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		member := testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false })
		for _, test := range []struct {
			catalog *sidecarComputeCatalog
			plan    string
			sheet   string
			act     string
			reason  string
		}{
			{catalog: testComputeCatalog(), plan: "ultra", sheet: SidecarComputeSheetPlans, act: SidecarComputeActPlan},
			{catalog: testComputeCatalog(), plan: "mini", sheet: SidecarComputeSheetPlans, act: SidecarComputeActPlan},
			{
				catalog: testComputeCatalog().testPaid("pro", "stripe"), plan: "pro", sheet: SidecarComputeSheetPlans,
				act: SidecarComputeActPlan, reason: SidecarComputeReasonCurrentPlan,
			},
			{
				catalog: testComputeCatalog().testPaid("pro", "stripe"), plan: "mini", sheet: SidecarComputeSheetPlans,
				act: SidecarComputeActPlan, reason: SidecarComputeReasonSmallerPlan,
			},
			{catalog: member, plan: "ultra", sheet: SidecarComputeSheetRequest, act: SidecarComputeActRequest},
			{
				// a plan whose price the service did not say has no button
				catalog: testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.plans[3].monthNanoUsd = 0 }), plan: "pro",
				sheet: SidecarComputeSheetPlans, reason: SidecarComputeReasonNoPrice,
			},
		} {
			source := newTestComputePlansSource(test.catalog)
			acts := source.acts()
			source.tiersGate = make(chan struct{})
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.vc.OpenPlan(test.plan)
			holder.settle()
			snapshot := holder.vc.GetSnapshot()
			connect.AssertEqual(t, []string{snapshot.Sheet, snapshot.ChosenPlan}, []string{SidecarComputeSheetPlans, test.plan})
			close(source.tiersGate)
			sidecarViewSettle()
			snapshot = holder.vc.GetSnapshot()
			connect.AssertEqual(t, []string{snapshot.Sheet, snapshot.ChosenPlan}, []string{test.sheet, test.plan})
			connect.AssertEqual(t, []string{snapshot.Button.Act, snapshot.Button.Reason}, []string{test.act, test.reason})
			connect.AssertEqual(t, source.acts(), acts)
		}

		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, newTestComputePlansSource(testComputeCatalog()))
		for _, plan := range []string{"", "team", "network_pro", "community", "mega"} {
			holder.vc.OpenPlan(plan)
			sidecarViewSettle()
			connect.AssertEqual(t, holder.vc.GetSnapshot().Sheet, SidecarComputeSheetNone)
		}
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
		// credits came, whoever bought them, and the balance is what it is now
		purchase := holder.purchase(SidecarComputePurchaseDone).Purchase
		connect.AssertEqual(t, []any{purchase.MoneyMoved, purchase.HasBalance, purchase.BalanceNanoUsd},
			[]any{SidecarComputeMoneyUnknown, true, int64(1_500_000_000)})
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
				connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseDone).Purchase.MoneyMoved, SidecarComputeMoneyUnknown)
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
		}{
			{state: SidecarComputePurchaseCrediting, money: SidecarComputeMoneyYes},
			{state: SidecarComputePurchaseCrediting, money: SidecarComputeMoneyYes, credits: 25},
			{state: SidecarComputePurchaseStorePending, money: SidecarComputeMoneyUnknown},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyYes},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyYes, credits: 25},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyUnknown},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyUnknown, credits: 25},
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
			// one check never leads to a second payment
			connect.AssertEqual(t, []string{snapshot.Button.Act, snapshot.Button.State}, []string{SidecarComputeActCheck, SidecarComputeButtonReady})
		}
	})
}

// A payment that is being added, or that no one can tell of yet, is all that the
// sheets tell of: no other plan, amount or method can be chosen, and whatever
// opens a sheet opens that payment, as it was made. Nothing is bought meanwhile.
// Once it went through the open sheet still tells of it alone, and the next one
// sells again.
func TestSidecarComputeNothingIsChosenWhileAPaymentIsAdded(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &sidecarComputePage{url: "https://checkout.example/other"}
		for _, test := range []struct {
			state   string
			money   string
			credits int64
			expired bool
			// what the button does, a check where it isn't said
			act string
		}{
			{state: SidecarComputePurchaseBrowser, money: SidecarComputeMoneyNo, act: SidecarComputeActPage},
			{state: SidecarComputePurchaseBrowser, money: SidecarComputeMoneyNo, credits: 25, act: SidecarComputeActPage},
			{state: SidecarComputePurchaseCrediting, money: SidecarComputeMoneyYes},
			{state: SidecarComputePurchaseCrediting, money: SidecarComputeMoneyYes, credits: 25},
			{state: SidecarComputePurchaseStorePending, money: SidecarComputeMoneyUnknown},
			{state: SidecarComputePurchaseBrowser, money: SidecarComputeMoneyNo, expired: true},
			{state: SidecarComputePurchaseBrowser, money: SidecarComputeMoneyNo, credits: 25, expired: true},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyUnknown},
			{state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyYes, credits: 25},
		} {
			source := newTestComputePlansSource(testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
				catalog.requests = []sidecarComputeRequest{{memberId: "member", action: "model", plan: "ultra", memberName: "Lee", requestedMillis: 1}}
			}))
			source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) { return page, nil }
			source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
				return page, nil, nil
			}
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			sheet, act, purchase := SidecarComputeSheetPlans, SidecarComputeActPlan, sidecarComputePurchase{plan: "pro"}
			if test.credits != 0 {
				sheet, act = SidecarComputeSheetCredits, SidecarComputeActCredits
				purchase = sidecarComputePurchase{credits: test.credits, method: sidecarComputeMethodCard}
			}
			holder.vc.Open(sheet, "enclave")
			holder.ready(act)
			connect.AssertEqual(t, holder.vc.GetSnapshot().PaymentOnly, false)
			// an offer as an app could still have it from before the payment
			holder.vc.Choose("ultra")
			holder.vc.SetCredits(50)
			holder.settle()
			offerId := holder.ready(act).Button.OfferId
			holder.vc.Choose("pro")
			holder.vc.SetCredits(25)
			holder.settle()

			holder.vc.do(func() {
				purchaseId := holder.vc.beginPurchase(purchase)
				holder.vc.change(func(state *sidecarComputePlansState) {
					state.before = &sidecarComputeAmounts{balanceNanoUsd: 1_000_000_000}
				})
				holder.vc.finishPurchase(purchaseId, test.state, test.money, SidecarComputeErrorNone)
				holder.vc.change(func(state *sidecarComputePlansState) { state.expired = test.expired })
			})
			synctest.Wait()
			acts := source.acts()
			// the payment's own sheet, with its plan or its amount, and only a check
			alone := func(after string) {
				t.Helper()
				synctest.Wait()
				snapshot := holder.vc.GetSnapshot()
				connect.AssertEqual(t, []any{after, snapshot.PaymentOnly, snapshot.Sheet, snapshot.Button.Act}, []any{after, true, sheet, cmp.Or(test.act, SidecarComputeActCheck)})
				connect.AssertEqual(t, []any{after, snapshot.Purchase.State, snapshot.Purchase.MoneyMoved}, []any{after, test.state, test.money})
				if test.credits == 0 {
					connect.AssertEqual(t, []string{after, snapshot.ChosenPlan}, []string{after, "pro"})
				} else {
					connect.AssertEqual(t, []any{after, snapshot.Credits, snapshot.CreditsMethod}, []any{after, test.credits, sidecarComputeMethodCard})
				}
				connect.AssertEqual(t, source.acts(), acts)
				connect.AssertEqual(t, snapshot.Handoffs.Len(), 0)
			}
			alone("the payment")
			version := holder.vc.GetSnapshot().Version
			holder.vc.Choose("ultra")
			holder.vc.Choose("mini")
			holder.vc.SetCredits(100)
			holder.vc.SetMethod(CryptoAssetBtc)
			holder.vc.Proceed(offerId)
			holder.vc.PayAgain(0)
			alone("a choice")
			connect.AssertEqual(t, holder.vc.GetSnapshot().Version, version)

			// a page that ended is only read for here, which would settle it
			if !test.expired {
				key := holder.vc.GetSnapshot().Requests.Get(0).Key
				for name, open := range map[string]func(){
					"the plans":         func() { holder.vc.Open(SidecarComputeSheetPlans, "model") },
					"the credits":       func() { holder.vc.Open(SidecarComputeSheetCredits, "model") },
					"what is needed":    func() { holder.vc.Open(SidecarComputeSheetNone, "search") },
					"a link to a plan":  func() { holder.vc.OpenPlan("ultra") },
					"a member's wish":   func() { holder.vc.OpenRequest(key) },
					"a refusal":         func() { source.needed("model") },
					"a refused storage": func() { source.kept(40_000_000_000); holder.settle(); source.needed("storage") },
				} {
					holder.vc.Dismiss()
					holder.settle()
					connect.AssertEqual(t, holder.vc.GetSnapshot().PaymentOnly, false)
					open()
					alone(name)
				}
				// closing it is no answer to the refusal that opened it
				holder.vc.Dismiss()
				holder.settle()
				connect.AssertEqual(t, source.counted("not_now:model")+source.counted("not_now:storage"), 0)
				holder.vc.Open(sheet, "enclave")
			}

			source.set(func(source *testComputePlansSource) {
				if test.credits != 0 {
					source.testAddCredits(test.credits)
				} else {
					source.catalog = testComputeCatalog().testPaid("pro", "stripe")
				}
			})
			holder.vc.Refresh()
			snapshot := holder.purchase(SidecarComputePurchaseDone)
			connect.AssertEqual(t, []any{snapshot.PaymentOnly, snapshot.Sheet, snapshot.Button.Act}, []any{true, sheet, ""})
			holder.vc.Choose("ultra")
			holder.settle()
			connect.AssertEqual(t, source.acts(), acts)
			holder.vc.Dismiss()
			holder.vc.Open(SidecarComputeSheetPlans, "enclave")
			holder.vc.Choose("ultra")
			snapshot = holder.await("the next choice", func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.ChosenPlan == "ultra" && snapshot.Button.Act == SidecarComputeActPlan
			})
			connect.AssertEqual(t, snapshot.PaymentOnly, false)
			holder.vc.Close()
		}
	})
}

// Begins a payment and leaves it with no one able to tell whether it charged.
func (self *testComputePlansHolder) loseAnswer(purchase sidecarComputePurchase) {
	self.t.Helper()
	self.vc.do(func() {
		purchaseId := self.vc.beginPurchase(purchase)
		self.vc.change(func(state *sidecarComputePlansState) {
			state.before = &sidecarComputeAmounts{balanceNanoUsd: 1_000_000_000}
		})
		self.vc.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyUnknown, SidecarComputeErrorUnanswered)
	})
	synctest.Wait()
}

// From when a payment whose answer was lost then can be paid again: ten minutes
// later, as a full minute.
func testComputeAgainMillis(lostTime time.Time) int64 {
	return lostTime.Add(10*time.Minute + time.Minute - time.Millisecond).Truncate(time.Minute).UnixMilli()
}

// The sheet only checks the payment: AgainMillis and CanPayAgain are as said.
func (self *testComputePlansHolder) onlyChecks(againMillis int64, canPayAgain bool) *SidecarComputePlansSnapshot {
	self.t.Helper()
	synctest.Wait()
	snapshot := self.ready(SidecarComputeActCheck)
	connect.AssertEqual(self.t, snapshot.Purchase.State, SidecarComputePurchaseFailed)
	connect.AssertEqual(self.t, []any{snapshot.Purchase.AgainMillis, snapshot.Purchase.CanPayAgain}, []any{againMillis, canPayAgain})
	return snapshot
}

// A payment that took money and did not go through is never sold again by itself:
// not by closing the sheet, choosing another plan or checking it, and not after a
// restart, however late. The person says to pay again, or a read shows it is on.
func TestSidecarComputePaidAndRefusedStaysUntilPayAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			status  string
			errorId string
		}{
			{status: PurchaseReportStatusWrongNetwork, errorId: SidecarComputeErrorPaidOtherNetwork},
			{status: PurchaseReportStatusInvalid, errorId: SidecarComputeErrorPaidNotAccepted},
		} {
			source := newTestComputePlansSource(testComputeCatalog())
			source.reportAnswer = func(report int) (status string, finalize string, err error) {
				return test.status, "none", nil
			}
			refused := func(holder *testComputePlansHolder) *SidecarComputePlansSnapshot {
				t.Helper()
				snapshot := holder.onlyChecks(0, true)
				connect.AssertEqual(t, []string{snapshot.Purchase.MoneyMoved, snapshot.Purchase.ErrorId}, []string{SidecarComputeMoneyYes, test.errorId})
				return snapshot
			}
			first := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
			first.vc.Open(SidecarComputeSheetPlans, "enclave")
			first.answerStore()
			first.ready(SidecarComputeActPlan)
			first.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.mini.monthly", "{}")
			first.take(SidecarComputeHandoffForget)
			refused(first)
			first.vc.Dismiss()
			first.vc.Open(SidecarComputeSheetPlans, "model")
			refused(first)
			first.vc.Choose("pro")
			refused(first)
			first.vc.Proceed("")
			refused(first)
			saved := first.saved()
			first.vc.Close()

			time.Sleep(40 * 24 * time.Hour)
			second := reopenTestComputePlans(ownerCtx, t, ClientDistributionPlay, source, saved)
			synctest.Wait()
			connect.AssertEqual(t, second.vc.GetSnapshot().Sheet, SidecarComputeSheetNone)
			second.vc.Open(SidecarComputeSheetPlans, "enclave")
			second.answerStore()
			purchaseId := refused(second).Purchase.PurchaseId
			acts := source.acts()
			second.vc.PayAgain(purchaseId + 1)
			refused(second)
			second.vc.PayAgain(purchaseId)
			snapshot := second.ready(SidecarComputeActPlan)
			connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Button.StorePrice}, []string{SidecarComputePurchaseNone, "mini 9,99 €"})
			connect.AssertEqual(t, source.acts(), acts)
			connect.AssertEqual(t, second.savedPayment(), (*sidecarComputeKeptPayment)(nil))

			// support put it right meanwhile
			source.set(func(source *testComputePlansSource) {
				source.catalog = testComputeCatalog().testPaid("mini", "google_play")
			})
			third := reopenTestComputePlans(ownerCtx, t, ClientDistributionPlay, source, saved)
			connect.AssertEqual(t, third.purchase(SidecarComputePurchaseDone).Purchase.ErrorId, SidecarComputeErrorNone)
		}
	})
}

// A store or a bank can take minutes to send a charge, so a payment that no one
// can tell of is held for ten of them, over any check, any closed sheet and a
// restart. A clock set back starts them again and never cuts them short.
func TestSidecarComputeUnknownPaymentIsHeldTenMinutes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.ready(SidecarComputeActPlan)
		time.Sleep(20 * time.Second)
		lostTime := time.Now()
		holder.loseAnswer(sidecarComputePurchase{plan: "mini"})
		againMillis := testComputeAgainMillis(lostTime)
		acts := source.acts()
		purchaseId := holder.onlyChecks(againMillis, false).Purchase.PurchaseId
		for range 3 {
			holder.vc.Proceed("")
			holder.vc.PayAgain(purchaseId)
			holder.onlyChecks(againMillis, false)
			holder.vc.Dismiss()
			holder.vc.Open(SidecarComputeSheetPlans, "model")
			holder.onlyChecks(againMillis, false)
			time.Sleep(3 * time.Minute)
		}

		saved := holder.saved()
		restarted := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
		restarted.onlyChecks(againMillis, false)
		lostMillis := fmt.Sprintf(`"start_millis":%d`, lostTime.UnixMilli())
		connect.AssertEqual(t, strings.Contains(saved, lostMillis), true)
		setBack := strings.Replace(saved, lostMillis, fmt.Sprintf(`"start_millis":%d`, lostTime.Add(48*time.Hour).UnixMilli()), 1)
		backTime := time.Now()
		back := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, setBack)
		back.vc.Open(SidecarComputeSheetPlans, "enclave")
		back.onlyChecks(testComputeAgainMillis(backTime), false)

		// the ten minutes are over: it is read, and then the person may
		time.Sleep(time.Minute)
		connect.AssertEqual(t, holder.onlyChecks(0, true).Purchase.MoneyMoved, SidecarComputeMoneyUnknown)
		restarted.onlyChecks(0, true)
		back.onlyChecks(testComputeAgainMillis(backTime), false)
		connect.AssertEqual(t, source.acts(), acts)
		holder.vc.PayAgain(purchaseId)
		connect.AssertEqual(t, holder.ready(SidecarComputeActPlan).Purchase.State, SidecarComputePurchaseNone)
		time.Sleep(9 * time.Minute)
		back.onlyChecks(0, true)

		// a day later it is not waited for any more
		restarted.vc.Dismiss()
		time.Sleep(24 * time.Hour)
		restarted.vc.Open(SidecarComputeSheetPlans, "enclave")
		restarted.ready(SidecarComputeActPlan)
		connect.AssertEqual(t, restarted.saved(), "")
	})
}

// The ten minutes alone release nothing: a read must answer after them, for
// credits the balance's too.
func TestSidecarComputeUnknownPaymentNeedsAnAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			sheet    string
			act      string
			purchase sidecarComputePurchase
			fail     func(source *testComputePlansSource)
			errorId  string
		}{
			{
				sheet: SidecarComputeSheetPlans, act: SidecarComputeActPlan, purchase: sidecarComputePurchase{plan: "mini"},
				fail:    func(source *testComputePlansSource) { source.tiersErr = &sidecarReadError{offline: true} },
				errorId: SidecarComputeErrorOffline,
			},
			{
				sheet: SidecarComputeSheetCredits, act: SidecarComputeActCredits, purchase: sidecarComputePurchase{credits: 25, method: sidecarComputeMethodCard},
				fail:    func(source *testComputePlansSource) { source.amounts = nil },
				errorId: SidecarComputeErrorFailed,
			},
		} {
			source := newTestComputePlansSource(testComputeCatalog())
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.vc.Open(test.sheet, "enclave")
			holder.ready(test.act)
			holder.loseAnswer(test.purchase)
			amounts := source.amounts
			source.set(test.fail)
			time.Sleep(11 * time.Minute)
			holder.onlyChecks(0, false)
			holder.vc.Proceed("")
			connect.AssertEqual(t, holder.onlyChecks(0, false).Purchase.CheckErrorId, test.errorId)
			source.set(func(source *testComputePlansSource) { source.tiersErr, source.amounts = nil, amounts })
			holder.vc.Proceed("")
			connect.AssertEqual(t, holder.onlyChecks(0, true).Purchase.CheckErrorId, SidecarComputeErrorNone)
		}
	})
}

// A read that was asked within the ten minutes releases nothing, however late its
// answer comes: it does not say what the service has heard since.
func TestSidecarComputeSlowAnswerReleasesNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.ready(SidecarComputeActPlan)
		holder.loseAnswer(sidecarComputePurchase{plan: "mini"})
		slow, next := make(chan struct{}), make(chan struct{})
		source.set(func(source *testComputePlansSource) { source.tiersGate = slow })
		time.Sleep(9*time.Minute + 59*time.Second)
		holder.vc.Proceed("")
		time.Sleep(2 * time.Second)
		source.set(func(source *testComputePlansSource) { source.tiersGate = next })
		close(slow)
		holder.onlyChecks(0, false)
		// it is read once more by itself, as the ten minutes ended meanwhile
		close(next)
		holder.onlyChecks(0, true)
	})
}

// A store's sheet can stand open for longer than the ten minutes and charge at
// its end, so they count from when its answer was lost.
func TestSidecarComputeUnknownPaymentCountsFromTheLostAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, newTestComputePlansSource(testComputeCatalog()))
		handoff := holder.openStoreSheet()
		time.Sleep(15 * time.Minute)
		holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffBuyInStore, SidecarComputeOutcomeUnknown)
		holder.onlyChecks(testComputeAgainMillis(time.Now()), false)
		time.Sleep(9*time.Minute + 59*time.Second)
		holder.vc.Proceed("")
		synctest.Wait()
		connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.CanPayAgain, false)
		time.Sleep(2 * time.Second)
		holder.onlyChecks(0, true)
	})
}

// An app that closed while the store's sheet was open can't know when the store
// charged, so the ten minutes count from when it first finds the payment open.
// Another restart does not start them again, and a clock set back by an hour
// makes them no shorter.
func TestSidecarComputeUnknownPaymentCountsFromTheFirstRestart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		acts := source.acts()
		startOf := func(saved string) int64 {
			t.Helper()
			return testKeptPaymentIn(t, saved).StartMillis
		}
		// the same, as a device has it whose clock was set back by an hour since
		setBack := func(saved string) string {
			t.Helper()
			startMillis := startOf(saved)
			shifted := strings.Replace(
				saved, fmt.Sprintf(`"start_millis":%d`, startMillis), fmt.Sprintf(`"start_millis":%d`, startMillis+time.Hour.Milliseconds()), 1,
			)
			connect.AssertEqual(t, startOf(shifted), startMillis+time.Hour.Milliseconds())
			return shifted
		}
		reopen := func(saved string) *testComputePlansHolder {
			t.Helper()
			holder := reopenTestComputePlans(ownerCtx, t, ClientDistributionPlay, source, saved)
			holder.vc.Open(SidecarComputeSheetPlans, "enclave")
			holder.answerStore()
			return holder
		}
		for _, test := range []struct {
			// when the clock is set back: before the first restart, or the second
			first  bool
			second bool
		}{
			{},
			{first: true},
			{second: true},
		} {
			killed := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
			killed.openStoreSheet()
			time.Sleep(15 * time.Minute)
			saved := killed.saved()
			killed.vc.Close()
			if test.first {
				saved = setBack(saved)
			}

			time.Sleep(20 * time.Second)
			foundTime := time.Now()
			first := reopen(saved)
			first.onlyChecks(testComputeAgainMillis(foundTime), false)
			saved = first.saved()
			connect.AssertEqual(t, startOf(saved), foundTime.UnixMilli())
			first.vc.Close()
			if test.second {
				saved = setBack(saved)
			}

			time.Sleep(4 * time.Minute)
			if test.second {
				foundTime = time.Now()
			}
			second := reopen(saved)
			second.onlyChecks(testComputeAgainMillis(foundTime), false)
			connect.AssertEqual(t, startOf(second.saved()), foundTime.UnixMilli())
			time.Sleep(time.Until(foundTime.Add(10*time.Minute - time.Second)))
			second.vc.Proceed("")
			synctest.Wait()
			connect.AssertEqual(t, second.vc.GetSnapshot().Purchase.CanPayAgain, false)
			time.Sleep(2 * time.Second)
			second.onlyChecks(0, true)
			second.vc.Close()
		}
		connect.AssertEqual(t, source.acts(), acts)
	})
}

// Lets each checkout from now on open a page that the service calls good until
// age from now, by this device's clock.
func (self *testComputePlansHolder) setPage(age time.Duration) (expireTime time.Time) {
	expireTime = time.Now().Add(age).Truncate(time.Millisecond)
	page := &sidecarComputePage{url: "https://checkout.example/page", expiresMillis: expireTime.UnixMilli()}
	self.source.set(func(source *testComputePlansSource) {
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
			return page, nil
		}
		source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
			return page, nil, nil
		}
	})
	return expireTime
}

// Buys a plan or credits on a checkout page that is open for a day, and answers
// when it expires and what the sheet's button does while it sells.
func (self *testComputePlansHolder) openCheckout(sheet string) (expireTime time.Time, act string) {
	self.t.Helper()
	expireTime = self.setPage(24 * time.Hour)
	act = SidecarComputeActPlan
	if sheet == SidecarComputeSheetCredits {
		act = SidecarComputeActCredits
	}
	self.vc.Open(sheet, "enclave")
	self.vc.Proceed(self.ready(act).Button.OfferId)
	self.purchase(SidecarComputePurchaseBrowser)
	return expireTime, act
}

// A device's clock can be ahead of the service's, by minutes or by days: its
// person set it by hand to another time zone. The page still takes money for its
// hour, so the sheet neither says that nothing was charged nor sells again
// before that hour and the ten minutes after it, also over a restart.
func TestSidecarComputePageOutlastsAClockAhead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, sheet := range []string{SidecarComputeSheetPlans, SidecarComputeSheetCredits} {
			for _, age := range []time.Duration{40 * time.Minute, -10 * time.Minute, -11 * time.Hour} {
				source := newTestComputePlansSource(testComputeCatalog())
				holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
				act := SidecarComputeActPlan
				if sheet == SidecarComputeSheetCredits {
					act = SidecarComputeActCredits
				}
				holder.setPage(age)
				holder.vc.Open(sheet, "enclave")
				holder.vc.Proceed(holder.ready(act).Button.OfferId)
				holder.purchase(SidecarComputePurchaseBrowser)
				pageTime, acts := time.Now(), source.acts()
				time.Sleep(20 * time.Minute)
				saved := holder.saved()
				holder.vc.Close()
				holder = reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
				// it settles for a minute, so the page is looked at after 59
				time.Sleep(38 * time.Minute)
				holder.vc.Refresh()
				sidecarViewSettle()
				snapshot := holder.vc.GetSnapshot()
				connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Button.Act},
					[]string{SidecarComputePurchaseBrowser, SidecarComputeActPage})

				time.Sleep(time.Until(pageTime.Add(time.Hour + time.Minute)))
				holder.await("the ten minutes after the page", func(snapshot *SidecarComputePlansSnapshot) bool {
					return snapshot.Purchase.MoneyMoved == SidecarComputeMoneyUnknown && 0 < snapshot.Purchase.AgainMillis
				})
				connect.AssertEqual(t, source.acts(), acts)
				time.Sleep(time.Until(pageTime.Add(time.Hour + 11*time.Minute)))
				connect.AssertEqual(t, holder.ready(act).Purchase.MoneyMoved, SidecarComputeMoneyNo)
				holder.vc.Close()
			}
		}
	})
}

// A page can be paid in its last seconds, and the service can take minutes to
// hear of it. So one that no read shows is held for ten minutes from when it
// expired, over a check, a closed sheet and a restart. A read that answers after
// them says that it was not paid, and the sheet sells again by itself, since the
// page takes nothing any more.
func TestSidecarComputeExpiredPageIsHeldTenMinutes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, sheet := range []string{SidecarComputeSheetPlans, SidecarComputeSheetCredits} {
			source := newTestComputePlansSource(testComputeCatalog())
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			expireTime, act := holder.openCheckout(sheet)
			acts, againMillis := source.acts(), testComputeAgainMillis(expireTime)
			time.Sleep(time.Until(expireTime.Add(time.Second)))
			connect.AssertEqual(t, holder.onlyChecks(againMillis, false).Purchase.MoneyMoved, SidecarComputeMoneyUnknown)
			holder.vc.Dismiss()
			holder.vc.Open(sheet, "enclave")
			holder.onlyChecks(againMillis, false)

			time.Sleep(4 * time.Minute)
			restarted := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, holder.saved())
			restarted.vc.Open(sheet, "enclave")
			holders := []*testComputePlansHolder{holder, restarted}
			time.Sleep(time.Until(expireTime.Add(10*time.Minute - time.Second)))
			for _, holder := range holders {
				holder.vc.Proceed("")
				holder.onlyChecks(againMillis, false)
			}

			// the time alone says nothing
			source.set(func(source *testComputePlansSource) { source.tiersErr = &sidecarReadError{offline: true} })
			time.Sleep(2 * time.Second)
			for _, holder := range holders {
				connect.AssertEqual(t, holder.onlyChecks(0, false).Purchase.MoneyMoved, SidecarComputeMoneyUnknown)
			}
			source.set(func(source *testComputePlansSource) { source.tiersErr = nil })
			for _, holder := range holders {
				holder.vc.Proceed("")
				purchase := holder.ready(act).Purchase
				connect.AssertEqual(t, []any{purchase.State, purchase.MoneyMoved, purchase.CanPayAgain}, []any{SidecarComputePurchaseNotPaid, SidecarComputeMoneyNo, false})
				connect.AssertEqual(t, holder.savedPayment(), (*sidecarComputeKeptPayment)(nil))
			}
			connect.AssertEqual(t, source.acts(), acts)
		}
	})
}

// One paid in the page's last seconds is on as soon as a read shows it, and
// nothing says before that that nothing was charged.
func TestSidecarComputePageIsPaidAtItsLastMoment(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			sheet string
			paid  func(source *testComputePlansSource)
		}{
			{
				sheet: SidecarComputeSheetPlans,
				paid:  func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid("mini", "stripe") },
			},
			{
				sheet: SidecarComputeSheetCredits,
				paid: func(source *testComputePlansSource) {
					source.amounts = &sidecarComputeAmounts{balanceNanoUsd: source.amounts.balanceNanoUsd + sidecarComputeCreditsNanoUsd(500)}
				},
			},
		} {
			source := newTestComputePlansSource(testComputeCatalog())
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.openCheckout(test.sheet)
			time.Sleep(24*time.Hour + 5*time.Minute)
			connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.MoneyMoved, SidecarComputeMoneyUnknown)
			source.set(test.paid)
			// it is read by itself at the end of the ten minutes
			time.Sleep(6 * time.Minute)
			connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseDone).Purchase.MoneyMoved, SidecarComputeMoneyUnknown)
		}
	})
}

// Credits whose balance could not be read before they were bought can't be seen
// to come. Once they can be paid again the balance stands beside it, also when it
// is nothing, and the person judges.
func TestSidecarComputeUnseenCreditsShowTheBalance(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, balanceNanoUsd := range []int64{12_340_000_000, 0} {
			source := newTestComputePlansSource(testComputeCatalog())
			source.amounts = nil
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			_, act := holder.openCheckout(SidecarComputeSheetCredits)
			time.Sleep(24*time.Hour + 11*time.Minute)
			connect.AssertEqual(t, holder.onlyChecks(0, false).Purchase.HasBalance, false)
			source.set(func(source *testComputePlansSource) {
				source.amounts = &sidecarComputeAmounts{balanceNanoUsd: balanceNanoUsd}
			})
			holder.vc.Proceed("")
			purchase := holder.onlyChecks(0, true).Purchase
			connect.AssertEqual(t, []any{purchase.MoneyMoved, purchase.HasBalance, purchase.BalanceNanoUsd}, []any{SidecarComputeMoneyUnknown, true, balanceNanoUsd})
			holder.vc.PayAgain(purchase.PurchaseId)
			connect.AssertEqual(t, holder.ready(act).Purchase.HasBalance, false)
		}
	})
}

// No store sells credits today, so none are paid and refused. Were they, the
// balance is read for them as for any other.
func TestSidecarComputeRefusedCreditsAreReadFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetCredits, "enclave")
		holder.ready(SidecarComputeActCredits)
		holder.vc.do(func() {
			purchaseId := holder.vc.beginPurchase(sidecarComputePurchase{credits: 25, method: sidecarComputeMethodCard})
			holder.vc.change(func(state *sidecarComputePlansState) {
				state.before = &sidecarComputeAmounts{balanceNanoUsd: 1_000_000_000}
			})
			holder.vc.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyYes, SidecarComputeErrorPaidNotAccepted)
		})
		holder.onlyChecks(0, true)
		source.set(func(source *testComputePlansSource) {
			source.amounts = &sidecarComputeAmounts{balanceNanoUsd: 1_000_000_000 + sidecarComputeCreditsNanoUsd(25)}
		})
		holder.vc.Proceed("")
		connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseDone).Purchase.Credits, int64(25))
	})
}

// A purchase that was paid and refused is told even when another payment was on
// the sheets as the answer came: the app keeps its proof for the next start.
func TestSidecarComputeRefusedProofIsNotForgottenUntold(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.reportAnswer = func(report int) (status string, finalize string, err error) {
			return PurchaseReportStatusInvalid, "none", nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
		handoff := holder.openStoreSheet()
		holder.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.pro.monthly", "{}")
		synctest.Wait()
		snapshot := holder.vc.GetSnapshot()
		connect.AssertEqual(t, []any{len(source.reported), snapshot.Handoffs.Len(), snapshot.Purchase.State}, []any{1, 0, SidecarComputePurchaseStore})

		holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffBuyInStore, SidecarComputeOutcomeCancelled)
		holder.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.pro.monthly", "{}")
		connect.AssertEqual(t, holder.take(SidecarComputeHandoffForget).ProofId, "proof-1")
		snapshot = holder.purchase(SidecarComputePurchaseFailed)
		connect.AssertEqual(t, []string{snapshot.Purchase.Plan, snapshot.Purchase.ErrorId}, []string{"pro", SidecarComputeErrorPaidNotAccepted})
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
			[]string{SidecarComputeMoneyUnknown, SidecarComputeErrorNone, "mini"})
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

// A purchase of another network is told at once and stays open in the store, reported
// again in this run and at the next start, until the server holds it for that network.
// Only then does the app finish it: finished before, the credit would hang on the
// store's own notice alone.
func TestSidecarComputeAnotherNetworksPurchaseStaysOpenUntilHeld(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		held := false
		source.reportAnswer = func(report int) (status string, finalize string, err error) {
			if held {
				return PurchaseReportStatusWrongNetwork, SidecarComputeFinalizeFinish, nil
			}
			return PurchaseReportStatusWrongNetwork, SidecarComputeFinalizeKeep, nil
		}
		told := func(holder *testComputePlansHolder) *SidecarComputePlansSnapshot {
			t.Helper()
			snapshot := holder.purchase(SidecarComputePurchaseFailed)
			connect.AssertEqual(t, []string{snapshot.Purchase.MoneyMoved, snapshot.Purchase.ErrorId}, []string{SidecarComputeMoneyYes, SidecarComputeErrorPaidOtherNetwork})
			return snapshot
		}
		first := openTestComputePlans(ownerCtx, t, ClientDistributionAppStore, source)
		first.vc.ReportPurchase(nil, "app_store", "proof-1", "compute.pro.monthly", "{}")
		connect.AssertEqual(t, told(first).Handoffs.Len(), 0)
		purchaseId := first.vc.GetSnapshot().Purchase.PurchaseId
		// at once, then after 1 s, 5 s, 30 s, 5, 10, 20 and 40 min, and from there each hour
		for _, step := range []struct {
			wait     time.Duration
			reported int
		}{{wait: 37 * time.Second, reported: 4}, {wait: 36 * time.Minute, reported: 7}, {wait: 40 * time.Minute, reported: 8}, {wait: 10 * time.Hour, reported: 18}} {
			time.Sleep(step.wait)
			synctest.Wait()
			if reported := len(source.reported); reported != step.reported {
				t.Fatalf("%s later: reported %d times, want %d", step.wait, reported, step.reported)
			}
		}
		// told once, and still open
		snapshot := told(first)
		connect.AssertEqual(t, []any{snapshot.Handoffs.Len(), snapshot.Purchase.PurchaseId}, []any{0, purchaseId})
		first.vc.Close()

		second := openTestComputePlans(ownerCtx, t, ClientDistributionAppStore, source)
		second.vc.ReportPurchase(nil, "app_store", "proof-1", "compute.pro.monthly", "{}")
		connect.AssertEqual(t, told(second).Handoffs.Len(), 0)
		source.set(func(source *testComputePlansSource) { held = true })
		time.Sleep(time.Minute)
		connect.AssertEqual(t, second.take(SidecarComputeHandoffFinish).ProofId, "proof-1")
		told(second)
		reported := len(source.reported)
		time.Sleep(time.Hour)
		synctest.Wait()
		connect.AssertEqual(t, len(source.reported), reported)
	})
}

// The store's own sheet can stop the screen. A proof that comes meanwhile, and one
// whose report was on its way, are reported at the next start without the app
// handing them over once more.
func TestSidecarComputeProofIsReportedAfterAStop(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, stopsFirst := range []bool{true, false} {
			source := newTestComputePlansSource(testComputeCatalog())
			source.reportAnswer = func(report int) (status string, finalize string, err error) {
				return PurchaseReportStatusPending, "keep", nil
			}
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
			handoff := holder.openStoreSheet()
			if stopsFirst {
				holder.vc.Stop()
			}
			holder.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.mini.monthly", "{}")
			holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffBuyInStore, SidecarComputeOutcomeDone)
			synctest.Wait()
			holder.vc.Stop()
			synctest.Wait()
			source.set(func(source *testComputePlansSource) {
				source.reportAnswer = func(report int) (status string, finalize string, err error) {
					return PurchaseReportStatusCredited, "acknowledge", nil
				}
			})
			holder.vc.Start()
			connect.AssertEqual(t, holder.take(SidecarComputeHandoffAcknowledge).ProofId, "proof-1")
			connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseDone).Purchase.Plan, "mini")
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

// A store's build opens no page for what a card pays for: neither the card company's
// nor ur.io's, since one can pay on both.
func TestSidecarComputeManageRenewalOfACardByBuild(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for distribution, direct := range testComputeBuilds {
			source := newTestComputePlansSource(testComputeCatalog().testPaid("mini", sidecarComputeMarketStripe))
			holder := openTestComputePlans(ownerCtx, t, distribution, source)
			holder.vc.ManageRenewal(sidecarComputeMarketStripe)
			holder.vc.ManageRenewal(SidecarComputeMarketElsewhere)
			sidecarViewSettle()
			if direct {
				connect.AssertEqual(t, []any{distribution, holder.take(SidecarComputeHandoffOpenUrl).Url, source.counted("manage")},
					[]any{distribution, "https://billing.example/subscriptions", 1})
			} else {
				snapshot := holder.vc.GetSnapshot()
				connect.AssertEqual(t, []any{distribution, snapshot.Handoffs.Len(), snapshot.ManageState, source.counted("manage")},
					[]any{distribution, 0, SidecarComputeActionNone, 0})
			}
		}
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

// A plan that was cancelled on Stripe says that it ends, and one press has it
// renew again, which takes no money now. A press that no answer came to can be
// made again at once.
func TestSidecarComputeCancelledPlanRenewsAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog().testPaid("pro", "stripe").testWith(func(catalog *sidecarComputeCatalog) {
			catalog.period.state = sidecarComputePeriodEnding
		}))
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) { return nil, errors.New("no answer") }
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionLinux, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		connect.AssertEqual(t, holder.ready(SidecarComputeActPlan).Button.ChargesNow, true)
		holder.vc.Choose("pro")
		holder.settle()
		snapshot := holder.ready(SidecarComputeActPlan)
		connect.AssertEqual(t, []any{snapshot.CurrentPlan, snapshot.ChosenPlan, snapshot.PaidEnding, snapshot.Button.ChargesNow, snapshot.ChangeNanoUsd},
			[]any{"pro", "pro", true, false, int64(0)})

		holder.vc.Proceed(snapshot.Button.OfferId)
		connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseFailed).Purchase.MoneyMoved, SidecarComputeMoneyNo)
		snapshot = holder.ready(SidecarComputeActPlan)

		source.set(func(source *testComputePlansSource) {
			source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
				source.set(func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid("pro", "stripe") })
				return &sidecarComputePage{}, nil
			}
		})
		holder.vc.Proceed(snapshot.Button.OfferId)
		connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseDone).Purchase.MoneyMoved, SidecarComputeMoneyNo)
		snapshot = holder.await("renews", func(snapshot *SidecarComputePlansSnapshot) bool { return !snapshot.PaidEnding })
		connect.AssertEqual(t, snapshot.CurrentPlan, "pro")
		connect.AssertEqual(t, source.counted("subscribe"), 2)
	})
}

// The last suggestion is used once it has shown the plans, not by a press that
// led to an error.
func TestSidecarComputeLastSuggestionCountsWhenThePlansShow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.tiersErr = errors.New("no plans")
		holder := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source,
			fmt.Sprintf("suggestion\t{\"suggestion\":%q}\n", SidecarComputeSuggestionCompute))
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
		testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.salesOpen = false }),
		testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
			catalog.salesOpen, catalog.creditOpen, catalog.credits = false, false, nil
		}),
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
	connect.AssertEqual(t, count, 7*5*4*11*3)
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
