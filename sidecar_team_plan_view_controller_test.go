//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_plan_view_controller_test.go -- buying a Team and its seats over
// calls a test answers: what is for sale where, what the page says before a
// payment, that a press buys what it was drawn with and once, and what a change of
// the seats asks and does.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
)

const testTeamPlanMonthProduct = "test.team.monthly"
const testTeamPlanYearProduct = "test.team.yearly"

// A service a test sets, and what was asked of it. Safe for concurrent use.
type testTeamPlanSource struct {
	stateLock sync.Mutex
	now       *sidecarTeamBilling
	calls     []string

	readErr     error
	createErr   error
	createStays bool
	byJwt       string
	checkoutErr error
	quoteNow    *sidecarTeamSeatQuote
	quoteErr    error
	seatsErr    error
	status      string
	finalize    string
	reportErr   error
}

// A personal network, with the plan for sale on ur.io and in a store.
func newTestTeamPlanSource() *testTeamPlanSource {
	return &testTeamPlanSource{now: &sidecarTeamBilling{
		firstSeats: 3, seatStorageByteCount: 10_000_000_000,
		web: []sidecarTeamWebOffer{
			{term: SidecarTeamTermMonth, firstSeatCents: 1000, seatCents: 1000, transferTibCents: 300},
			{term: SidecarTeamTermYear, firstSeatCents: 8000, seatCents: 8000},
		},
		store: []sidecarTeamStoreOffer{
			{term: SidecarTeamTermMonth, productId: testTeamPlanMonthProduct, seats: 3},
			{term: SidecarTeamTermYear, productId: testTeamPlanYearProduct, seats: 3},
		},
	}}
}

// Changes what the service answers from now on.
func (self *testTeamPlanSource) set(change func(billing *sidecarTeamBilling)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	next := *self.now
	change(&next)
	self.now = &next
}

// The calls made since the last time, but the reads.
func (self *testTeamPlanSource) made() (calls []string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls, self.calls = self.calls, nil
	return
}

func (self *testTeamPlanSource) call(format string, args ...any) {
	self.calls = append(self.calls, fmt.Sprintf(format, args...))
}

func (self *testTeamPlanSource) billing(ctx context.Context) (*sidecarTeamBilling, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.now, self.readErr
}

func (self *testTeamPlanSource) create(ctx context.Context) (*sidecarTeamSecret, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.call("create")
	if self.createErr != nil {
		return nil, self.createErr
	}
	if !self.createStays {
		next := *self.now
		next.team, next.seats = true, &sidecarTeamPlanSeats{used: 1, most: 1000}
		self.now = &next
	}
	return newSidecarTeamSecret([]byte(self.byJwt)), nil
}

func (self *testTeamPlanSource) checkout(ctx context.Context, term string, seats int64) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.call("checkout %s %d", term, seats)
	return fmt.Sprintf("https://pay.example/%s-%d", term, seats), self.checkoutErr
}

func (self *testTeamPlanSource) quote(ctx context.Context, seats int64) (*sidecarTeamSeatQuote, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.call("quote %d", seats)
	return self.quoteNow, self.quoteErr
}

func (self *testTeamPlanSource) setSeats(ctx context.Context, quote *sidecarTeamSeatQuote) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.call("seats %d for %d %s", quote.Seats, quote.AmountNow, quote.Currency)
	return self.seatsErr
}

func (self *testTeamPlanSource) report(ctx context.Context, api *Api, market string, purchaseJson string) (string, string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.call("report %s %s", market, purchaseJson)
	return self.status, self.finalize, self.reportErr
}

func (self *testTeamPlanSource) managePage(ctx context.Context) (string, error) {
	return "https://pay.example/manage", nil
}

func (self *testTeamPlanSource) networkId() string {
	return testTeamNetworkId
}

type testTeamPlanListener func()

func (self testTeamPlanListener) TeamPlanChanged() {
	self()
}

type testTeamPlanView struct {
	*SidecarTeamPlanViewController
	t      *testing.T
	member *testTeamMember
	// what its device keeps
	store *testKeptPurchases
}

// The page of an app that came by distribution, for a person who can sign in again.
func openTestTeamPlanView(t *testing.T, ownerCtx context.Context, source *testTeamPlanSource, distribution string) *testTeamPlanView {
	t.Helper()
	return reopenTestTeamPlanView(t, ownerCtx, source, distribution, newTestKeptPurchases(t, ""))
}

// The same on the device that keeps store: after a restart, or as another window.
func reopenTestTeamPlanView(t *testing.T, ownerCtx context.Context, source *testTeamPlanSource, distribution string, store *testKeptPurchases) *testTeamPlanView {
	t.Helper()
	self := &testTeamPlanView{t: t, member: &testTeamMember{}, store: store}
	self.SidecarTeamPlanViewController = newSidecarTeamPlanViewController(ownerCtx, source, self.member, store.purchases(), defaultSidecarTeamPlanSettings())
	self.AddListener(testTeamPlanListener(func() {
		self.GetSnapshot()
	}))
	self.SetBuild(distribution, false)
	self.SetGuest(SidecarComputeGuestNo)
	self.Start()
	return self
}

func (self *testTeamPlanView) shown() *SidecarTeamPlanSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

// Takes the one handoff of kind that waits.
func (self *testTeamPlanView) take(kind string) *SidecarComputeHandoff {
	self.t.Helper()
	// no settling here: the store's read ends by itself within a minute
	self.wait()
	for _, handoff := range self.GetSnapshot().Handoffs.getAll() {
		if handoff.Kind == kind {
			if !self.TakeHandoff(handoff.HandoffId) || self.TakeHandoff(handoff.HandoffId) {
				self.t.Fatalf("%s is not taken once", kind)
			}
			return handoff
		}
	}
	self.t.Fatalf("no %s waits", kind)
	return nil
}

// Waits until all that was asked of the view so far is done.
func (self *testTeamPlanView) wait() {
	for range 4 {
		done := make(chan struct{})
		self.do(func() { close(done) })
		<-done
		_ = sidecarViewWait(context.Background(), 1)
	}
}

// Answers the store's read with the prices.
func (self *testTeamPlanView) answerStore(prices map[string]string) {
	self.t.Helper()
	handoff := self.take(SidecarComputeHandoffReadStore)
	for productId, price := range prices {
		self.StoreProduct(handoff.HandoffId, productId, price)
	}
	self.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeDone)
}

func testTeamPlanNotes(snapshot *SidecarTeamPlanSnapshot) (notes []string) {
	for _, note := range snapshot.Notes.getAll() {
		notes = append(notes, strings.TrimSpace(fmt.Sprintf("%s %d %s", note.NoteId, note.NanoUsd/10_000_000, note.Market)))
	}
	return
}

func testTeamPlanIs(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}

// A person with a network of their own buys the Team on ur.io: the page says what
// it costs and what happens to the network first, one press makes the team and opens
// the checkout, and the plan shows as soon as it is on.
func TestSidecarTeamPlanBuysOnTheWeb(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux)
		defer view.Close()
		page := view.shown()
		connect.AssertEqual(t, page.Terms.Len(), 2)
		connect.AssertEqual(t, page.Terms.Get(0).NanoUsd, int64(10_000_000_000))
		connect.AssertEqual(t, page.Terms.Get(1).NanoUsd, int64(80_000_000_000))
		connect.AssertEqual(t, page.BuySeats, int64(3))
		connect.AssertEqual(t, []int64{page.SeatStorageByteCount, page.StorageByteCount}, []int64{10_000_000_000, 30_000_000_000})
		testTeamPlanIs(t, testTeamPlanNotes(page), "becomes_team 0", "transfer_billed 300")

		// five seats by the year
		view.ChooseTerm(SidecarTeamTermYear)
		view.SetSeats(5)
		page = view.shown()
		connect.AssertEqual(t, page.Button.Act, SidecarComputeActPlan)
		connect.AssertEqual(t, page.Button.State, SidecarComputeButtonReady)
		connect.AssertEqual(t, page.Button.NanoUsd, int64(240_000_000_000))
		connect.AssertEqual(t, page.StorageByteCount, int64(50_000_000_000))
		testTeamPlanIs(t, testTeamPlanNotes(page), "becomes_team 0", "transfer_stops 300")
		testTeamPlanIs(t, source.made())

		view.Proceed(page.Button.OfferId)
		view.Proceed(page.Button.OfferId)
		handoff := view.take(SidecarComputeHandoffOpenUrl)
		connect.AssertEqual(t, handoff.Url, "https://pay.example/year-5")
		testTeamPlanIs(t, source.made(), "create", "checkout year 5")
		page = view.GetSnapshot()
		connect.AssertEqual(t, page.Team, true)
		connect.AssertEqual(t, page.PlanOn, false)
		connect.AssertEqual(t, page.Purchase.StateId, SidecarComputePurchaseBrowser)
		connect.AssertEqual(t, page.Purchase.MoneyMoved, SidecarComputeMoneyNo)
		connect.AssertEqual(t, page.Button.Act, SidecarComputeActPage)

		// paid in the browser: the page hears of it by itself
		source.set(func(billing *sidecarTeamBilling) {
			billing.subscriptions = []sidecarTeamSubscription{{market: "stripe", term: SidecarTeamTermYear, seats: 5, nextSeats: 5, renews: true}}
			billing.seats = &sidecarTeamPlanSeats{paid: 5, used: 1, next: 5, least: 3, most: 1000}
		})
		page = view.shown()
		connect.AssertEqual(t, page.PlanOn, true)
		connect.AssertEqual(t, page.Purchase.StateId, SidecarComputePurchaseDone)
		connect.AssertEqual(t, page.Button.Act, "")
		connect.AssertEqual(t, page.Button.Reason, SidecarTeamReasonOn)
		connect.AssertEqual(t, page.Terms.Len(), 0)
		connect.AssertEqual(t, page.Notes.Len(), 0)
	})
}

// Until the plan is for sale there is no price and no button, in every app.
func TestSidecarTeamPlanIsComingSoon(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		soon := func(page *SidecarTeamPlanSnapshot) {
			t.Helper()
			connect.AssertEqual(t, page.Button.Act, "")
			connect.AssertEqual(t, page.Button.OfferId, "")
			connect.AssertEqual(t, page.Button.Reason, SidecarTeamReasonComingSoon)
			connect.AssertEqual(t, page.Terms.Len(), 0)
			connect.AssertEqual(t, page.Notes.Len(), 0)
		}
		closed := newTestTeamPlanSource()
		closed.now = &sidecarTeamBilling{}
		for _, distribution := range []string{ClientDistributionLinux, ClientDistributionWeb, ClientDistributionPlay, ClientDistributionAppStore} {
			view := openTestTeamPlanView(t, ownerCtx, closed, distribution)
			soon(view.shown())
			view.Close()
		}
		// the service sells it, and the store doesn't have it yet
		source := newTestTeamPlanSource()
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionAppStore)
		view.answerStore(nil)
		soon(view.shown())
		view.Proceed("")
		view.shown()
		testTeamPlanIs(t, source.made())
		view.Close()
		// a test build's purchase buys nothing
		view = openTestTeamPlanView(t, ownerCtx, source, ClientDistributionAppStore)
		view.SetBuild(ClientDistributionAppStore, true)
		view.answerStore(map[string]string{testTeamPlanMonthProduct: "9,99 €"})
		page := view.shown()
		connect.AssertEqual(t, page.Button.Reason, SidecarComputeReasonBetaBuild)
		connect.AssertEqual(t, page.Terms.Len(), 0)
		view.Close()
	})
}

// A network whose own devices hold its settings and files buys no Team, and the page
// says why before it is one, in every app. Found after the press, nothing is made.
func TestSidecarTeamPlanIsNotSoldToAnOwnStorage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.now = &sidecarTeamBilling{notForSale: "own_storage"}
		for _, distribution := range []string{ClientDistributionLinux, ClientDistributionWeb, ClientDistributionPlay, ClientDistributionAppStore} {
			view := openTestTeamPlanView(t, ownerCtx, source, distribution)
			page := view.shown()
			connect.AssertEqual(t, page.Button.Act, "")
			connect.AssertEqual(t, page.Button.OfferId, "")
			connect.AssertEqual(t, page.Button.Reason, SidecarComputeReasonOwnStorage)
			connect.AssertEqual(t, page.Terms.Len(), 0)
			connect.AssertEqual(t, page.Notes.Len(), 0)
			view.Proceed("")
			view.shown()
			testTeamPlanIs(t, source.made())
			view.Close()
		}

		source = newTestTeamPlanSource()
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionWeb)
		offerId := view.shown().Button.OfferId
		source.set(func(billing *sidecarTeamBilling) {
			billing.web, billing.store, billing.notForSale = nil, nil, "own_storage"
		})
		view.Proceed(offerId)
		page := view.shown()
		connect.AssertEqual(t, page.Purchase.ErrorId, SidecarComputeErrorOwnStorage)
		connect.AssertEqual(t, page.Purchase.MoneyMoved, SidecarComputeMoneyNo)
		testTeamPlanIs(t, source.made())
		view.Close()
	})
}

// Where the storage can be moved, the page shows what a Team costs and its button leads
// to the move, which takes no money. Once the log is with URnetwork the plan is bought
// as ever, and what isn't for sale moves nobody's storage.
func TestSidecarTeamPlanMovesTheStorageFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.set(func(billing *sidecarTeamBilling) {
			billing.notForSale, billing.move = "own_storage", true
		})
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionWeb)
		page := view.shown()
		connect.AssertEqual(t, page.Button.Act, SidecarTeamActMove)
		connect.AssertEqual(t, page.Button.Reason, SidecarComputeReasonOwnStorage)
		connect.AssertEqual(t, page.Button.OfferId, "")
		connect.AssertEqual(t, page.Terms.Len(), 2)
		view.Proceed("")
		view.shown()
		view.take(SidecarTeamHandoffOpenMove)
		testTeamPlanIs(t, source.made())

		source.set(func(billing *sidecarTeamBilling) {
			billing.notForSale, billing.move = "", false
		})
		view.Refresh()
		page = view.shown()
		connect.AssertEqual(t, page.Button.Act, SidecarComputeActPlan)
		view.Proceed(page.Button.OfferId)
		view.shown()
		testTeamPlanIs(t, source.made(), "create", "checkout month 3")
		view.Close()

		// a guest adds a way to sign in first, as before any Team
		source = newTestTeamPlanSource()
		source.set(func(billing *sidecarTeamBilling) {
			billing.notForSale, billing.move = "own_storage", true
		})
		view = openTestTeamPlanView(t, ownerCtx, source, ClientDistributionWeb)
		view.SetGuest(SidecarComputeGuestYes)
		connect.AssertEqual(t, view.shown().Button.Act, SidecarComputeActSignIn)
		view.Close()

		// the store doesn't have the plan yet
		view = openTestTeamPlanView(t, ownerCtx, source, ClientDistributionAppStore)
		view.answerStore(nil)
		page = view.shown()
		connect.AssertEqual(t, page.Button.Act, "")
		connect.AssertEqual(t, page.Button.Reason, SidecarTeamReasonComingSoon)
		view.Close()
	})
}

// What the page says of a UR Pro that runs, by where it is billed and where the Team
// is bought.
func TestSidecarTeamPlanSaysWhatBecomesOfPro(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.set(func(billing *sidecarTeamBilling) {
			billing.pros = []sidecarTeamPlanPro{
				{market: "stripe"}, {market: "google", creditKnown: true, creditCents: 250}, {market: "apple", creditKnown: true, creditCents: 175, personEnds: true},
			}
		})
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionWindows)
		testTeamPlanIs(t, testTeamPlanNotes(view.shown()),
			"becomes_team 0", "transfer_billed 300", "pro_ends 0 stripe", "pro_ends 250 google", "pro_goes_on 175 apple")
		// the way to end it, from the page
		view.ManageRenewal("apple")
		connect.AssertEqual(t, view.take(SidecarComputeHandoffOpenUrl).Url, accountDeletionAppStoreSubscriptionsUrl)
		view.ManageRenewal("stripe")
		connect.AssertEqual(t, view.take(SidecarComputeHandoffOpenUrl).Url, "https://pay.example/manage")
		view.Close()

		// in a store no UR Pro ends by itself, the same store's included: the Team is in
		// a subscription group of its own (owner decision 1205)
		for _, distribution := range []string{ClientDistributionPlay, ClientDistributionAppStore} {
			view = openTestTeamPlanView(t, ownerCtx, source, distribution)
			view.answerStore(map[string]string{testTeamPlanMonthProduct: "9,99 €"})
			testTeamPlanIs(t, testTeamPlanNotes(view.shown()),
				"becomes_team 0", "transfer_stops 0", "pro_beside 0 elsewhere", "pro_beside 0 google", "pro_beside 0 apple")
			// nothing opens for what a card pays: one can pay on such a page
			view.ManageRenewal("stripe")
			view.ManageRenewal(SidecarComputeMarketElsewhere)
			connect.AssertEqual(t, view.shown().Handoffs.Len(), 0)
			view.Close()
		}
	})
}

// What the page showed is what is bought: a price that moved is shown and not
// bought, and a refusal says why and leaves the person where they were.
func TestSidecarTeamPlanBuysOnlyWhatItShowed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionWeb)
		defer view.Close()
		offerId := view.shown().Button.OfferId
		source.set(func(billing *sidecarTeamBilling) {
			billing.web = slices.Clone(billing.web)
			billing.web[0].firstSeatCents = 1200
		})
		view.Proceed(offerId)
		page := view.shown()
		connect.AssertEqual(t, page.Purchase.StateId, SidecarComputePurchaseFailed)
		connect.AssertEqual(t, page.Purchase.ErrorId, SidecarComputeErrorOfferChanged)
		connect.AssertEqual(t, page.Purchase.MoneyMoved, SidecarComputeMoneyNo)
		connect.AssertEqual(t, page.Button.NanoUsd, int64(12_000_000_000))
		view.Proceed(offerId)
		connect.AssertEqual(t, view.shown().Purchase.ErrorId, SidecarComputeErrorOfferChanged)
		testTeamPlanIs(t, source.made())

		// the person is first Owner of another team already, and this network stays
		source.stateLock.Lock()
		source.createStays = true
		source.stateLock.Unlock()
		view.Proceed(page.Button.OfferId)
		page = view.shown()
		connect.AssertEqual(t, page.Purchase.ErrorId, SidecarTeamPlanErrorOtherTeam)
		connect.AssertEqual(t, page.Team, false)
		testTeamPlanIs(t, source.made(), "create")

		// the checkout is refused after the network became a team: the next press asks
		// for the checkout alone
		source.stateLock.Lock()
		source.createStays, source.checkoutErr = false, &sidecarTeamError{code: "checkout_unavailable", message: "not open"}
		source.stateLock.Unlock()
		view.Proceed(page.Button.OfferId)
		page = view.shown()
		connect.AssertEqual(t, page.Purchase.ErrorId, SidecarTeamErrorUnavailable)
		connect.AssertEqual(t, page.Purchase.ErrorMessage, "not open")
		connect.AssertEqual(t, page.Team, true)
		view.Proceed(page.Button.OfferId)
		view.shown()
		testTeamPlanIs(t, source.made(), "create", "checkout month 3", "checkout month 3")
	})
}

// A guest adds a sign-in before they pay, and until the app says whether the person
// is one nothing is sold.
func TestSidecarTeamPlanAsksAGuestToSignInFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux)
		defer view.Close()
		view.SetGuest(SidecarComputeGuestUnknown)
		connect.AssertEqual(t, view.shown().Button.State, SidecarComputeButtonOff)
		view.SetGuest(SidecarComputeGuestYes)
		page := view.shown()
		connect.AssertEqual(t, page.Button.Act, SidecarComputeActSignIn)
		connect.AssertEqual(t, page.Button.SignInFirst, true)
		view.Proceed(page.Button.OfferId)
		view.take(SidecarComputeHandoffAddSignIn)
		testTeamPlanIs(t, source.made())
	})
}

func testTeamPlanOn(market string, seats sidecarTeamPlanSeats) func(billing *sidecarTeamBilling) {
	return func(billing *sidecarTeamBilling) {
		billing.team = true
		billing.subscriptions = []sidecarTeamSubscription{{market: market, term: SidecarTeamTermMonth, seats: seats.paid, nextSeats: seats.next, renews: true}}
		billing.seats = &seats
	}
}

// A seat for somebody who waits: the page says who waits and how many seats it takes,
// asks what that costs, and charges what it showed, once.
func TestSidecarTeamPlanAddsASeat(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.set(testTeamPlanOn("stripe", sidecarTeamPlanSeats{
			paid: 3, used: 3, waiting: 1, next: 3, least: 3, most: 1000, storageByteCount: 30_000_000_000,
			members: []sidecarTeamWaitingMember{{memberId: testTeamNetworkId, email: "new@team-test.example", waitMillis: 7}},
		}))
		source.quoteNow = &sidecarTeamSeatQuote{FromSeats: 3, FromNextSeats: 3, Seats: 4, AmountNow: 512, Currency: "usd", ProrationTime: 9, Term: SidecarTeamTermMonth}
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux)
		defer view.Close()
		page := view.shown()
		connect.AssertEqual(t, page.Seats.Waiting.Get(0).Email, "new@team-test.example")
		connect.AssertEqual(t, page.Seats.NeededSeats, int64(4))
		connect.AssertEqual(t, page.Seats.AddReasonId, "")
		connect.AssertEqual(t, page.Seats.RemoveReasonId, SidecarTeamReasonLeast)
		// fewer than are held, and more than can be bought, are never asked for
		view.AskSeats(2)
		view.AskSeats(3)
		view.AskSeats(1001)
		view.AskSeats(page.Seats.NeededSeats)
		page = view.shown()
		testTeamPlanIs(t, source.made(), "quote 4")
		connect.AssertEqual(t, page.Change.StateId, SidecarTeamStepConfirm)
		connect.AssertEqual(t, page.Change.AmountNow, int64(512))
		connect.AssertEqual(t, []int64{page.Seats.StorageByteCount, page.Change.StorageByteCount}, []int64{30_000_000_000, 40_000_000_000})
		view.ConfirmSeats("another")
		view.shown()
		testTeamPlanIs(t, source.made())
		view.ConfirmSeats(page.Change.QuoteId)
		view.ConfirmSeats(page.Change.QuoteId)
		connect.AssertEqual(t, view.shown().Change.StateId, SidecarTeamStepDone)
		testTeamPlanIs(t, source.made(), "seats 4 for 512 usd")

		// a card that is refused changes nothing, and says so
		source.stateLock.Lock()
		source.seatsErr = &sidecarTeamPlanError{sidecarTeamError: &sidecarTeamError{code: SidecarTeamPlanErrorPayment}}
		source.stateLock.Unlock()
		view.CancelSeats()
		view.AskSeats(4)
		view.ConfirmSeats(view.shown().Change.QuoteId)
		page = view.shown()
		connect.AssertEqual(t, page.Change.StateId, SidecarTeamStepFailed)
		connect.AssertEqual(t, page.Change.ErrorId, SidecarTeamPlanErrorPayment)
		view.CancelSeats()
		connect.AssertEqual(t, view.shown().Change.StateId, SidecarTeamStepEdit)
	})
}

// Why a seat can't be added or removed here.
func TestSidecarTeamPlanSaysWhySeatsStay(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		seats := sidecarTeamPlanSeats{paid: 5, used: 3, next: 5, least: 3, most: 1000}
		for _, each := range []struct {
			name         string
			distribution string
			change       func(billing *sidecarTeamBilling)
			add          string
			remove       string
		}{
			{"billed on ur.io", ClientDistributionLinux, testTeamPlanOn("stripe", seats), "", ""},
			// a store's app sells three seats, and what ur.io bills can still be lowered
			{"billed on ur.io, in a store's app", ClientDistributionPlay, testTeamPlanOn("stripe", seats), SidecarTeamReasonElsewhere, ""},
			{"billed by a store", ClientDistributionWindows, testTeamPlanOn("google", sidecarTeamPlanSeats{paid: 3, used: 3, next: 3, least: 3, most: 1000}),
				SidecarTeamReasonCheckout, SidecarTeamReasonInStore},
			// one reason alone, which an app then says once
			{"billed by a store, in its app", ClientDistributionPlay, testTeamPlanOn("google", sidecarTeamPlanSeats{paid: 3, used: 3, next: 3, least: 3, most: 1000}),
				SidecarTeamReasonInStore, SidecarTeamReasonInStore},
			{"billed by the other store", ClientDistributionPlay, testTeamPlanOn("apple", sidecarTeamPlanSeats{paid: 3, used: 3, next: 3, least: 3, most: 1000}),
				SidecarTeamReasonInStore, SidecarTeamReasonInStore},
			{"billed by neither", ClientDistributionAppStore, testTeamPlanOn("x402", sidecarTeamPlanSeats{paid: 3, used: 3, next: 3, least: 3, most: 1000}),
				SidecarTeamReasonElsewhere, SidecarTeamReasonElsewhere},
			{"from before seats", ClientDistributionLinux, testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 5, used: 7, next: 5, least: 5, most: 1000, fixed: true}),
				SidecarTeamReasonFixed, SidecarTeamReasonFixed},
			{"a payment is open", ClientDistributionLinux, func(billing *sidecarTeamBilling) {
				testTeamPlanOn("stripe", seats)(billing)
				billing.paymentDue = true
			}, SidecarTeamReasonPaymentDue, ""},
		} {
			source := newTestTeamPlanSource()
			source.set(each.change)
			view := openTestTeamPlanView(t, ownerCtx, source, each.distribution)
			page := view.shown()
			if page.Seats.AddReasonId != each.add || page.Seats.RemoveReasonId != each.remove {
				t.Fatalf("%s: %q and %q", each.name, page.Seats.AddReasonId, page.Seats.RemoveReasonId)
			}
			// the page's button never says another reason than its seats
			if reason := page.Button.Reason; each.remove != "" && each.add == each.remove && each.add != SidecarTeamReasonFixed && reason != each.add {
				t.Fatalf("%s: the button says %q", each.name, reason)
			}
			view.Close()
		}
	})
}

// A store bills the first three seats, and ur.io sells the fourth alone.
func TestSidecarTeamPlanBuysFurtherSeatsBesideAStore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.set(testTeamPlanOn("apple", sidecarTeamPlanSeats{paid: 3, used: 3, waiting: 2, next: 3, least: 3, most: 1000}))
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux)
		defer view.Close()
		page := view.shown()
		connect.AssertEqual(t, page.Button.Act, SidecarTeamActSeats)
		connect.AssertEqual(t, page.BuySeatsLeast, int64(4))
		connect.AssertEqual(t, page.BuySeats, int64(5))
		connect.AssertEqual(t, page.Button.NanoUsd, int64(20_000_000_000))
		connect.AssertEqual(t, page.Notes.Len(), 0)
		// it names no price of seats that the store sold
		connect.AssertEqual(t, []int64{page.Terms.Get(0).FirstSeats, page.Terms.Get(0).FirstSeatsNanoUsd}, []int64{0, 0})
		view.Proceed(page.Button.OfferId)
		view.take(SidecarComputeHandoffOpenUrl)
		testTeamPlanIs(t, source.made(), "checkout month 5")
		// the store's three seats don't show the payment
		connect.AssertEqual(t, view.shown().Purchase.StateId, SidecarComputePurchaseBrowser)
		source.set(testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 5, used: 5, next: 5, least: 5, most: 1000}))
		connect.AssertEqual(t, view.shown().Purchase.StateId, SidecarComputePurchaseDone)
	})
}

// A plan that the service ended gives its seats to the end of the paid time. It is sold
// again meanwhile, whole, and the seats that run out don't show the new payment. One that
// was only turned off is not: ur.io still bills it.
func TestSidecarTeamPlanBuysAnEndedPlanAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		runsOut := func(ended bool) func(billing *sidecarTeamBilling) {
			return func(billing *sidecarTeamBilling) {
				testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 4, used: 4, next: 0, least: 4, most: 1000})(billing)
				billing.subscriptions[0].renews, billing.subscriptions[0].ended = false, ended
			}
		}
		source.set(runsOut(false))
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionLinux)
		defer view.Close()
		page := view.shown()
		connect.AssertEqual(t, []string{page.Button.Act, page.Button.Reason}, []string{"", SidecarTeamReasonOn})
		connect.AssertEqual(t, []int{page.Terms.Len(), page.Notes.Len()}, []int{0, 0})

		source.set(runsOut(true))
		view.Refresh()
		page = view.shown()
		connect.AssertEqual(t, page.PlanOn, true)
		connect.AssertEqual(t, page.Subscriptions.Get(0).Renews, false)
		connect.AssertEqual(t, page.Button.Act, SidecarComputeActPlan)
		connect.AssertEqual(t, page.Button.State, SidecarComputeButtonReady)
		connect.AssertEqual(t, []int64{page.BuySeatsLeast, page.BuySeats}, []int64{4, 4})
		connect.AssertEqual(t, page.Terms.Get(0).FirstSeats, int64(3))
		connect.AssertEqual(t, page.Button.NanoUsd, page.Terms.Get(0).FirstSeatsNanoUsd+page.Terms.Get(0).SeatNanoUsd)
		connect.AssertEqual(t, page.Notes.Get(0).NoteId, SidecarTeamNoteTransferBilled)
		connect.AssertEqual(t, []string{page.Seats.AddReasonId, page.Seats.RemoveReasonId}, []string{SidecarTeamReasonCheckout, SidecarTeamReasonCheckout})
		view.Proceed(page.Button.OfferId)
		view.take(SidecarComputeHandoffOpenUrl)
		testTeamPlanIs(t, source.made(), "checkout month 4")
		view.Refresh()
		connect.AssertEqual(t, view.shown().Purchase.StateId, SidecarComputePurchaseBrowser)
		source.set(func(billing *sidecarTeamBilling) {
			billing.subscriptions = append(billing.subscriptions, sidecarTeamSubscription{market: "stripe", term: SidecarTeamTermMonth, seats: 4, nextSeats: 4, renews: true})
			billing.seats = &sidecarTeamPlanSeats{paid: 8, used: 4, next: 4, least: 4, most: 1000}
		})
		view.Refresh()
		page = view.shown()
		connect.AssertEqual(t, page.Purchase.StateId, SidecarComputePurchaseDone)
		connect.AssertEqual(t, []string{page.Button.Act, page.Button.Reason}, []string{"", SidecarTeamReasonOn})
	})
}

// A store's payment that the service refused for good stays told as one that took
// money, on a network whose plan is on by another payment. One that only waited goes
// through with the read that shows the plan.
func TestSidecarTeamPlanKeepsARefusedPaymentWhileThePlanIsOn(t *testing.T) {
	refusals := map[string]string{
		PurchaseReportStatusWrongNetwork: SidecarComputeErrorPaidOtherNetwork,
		PurchaseReportStatusInvalid:      SidecarComputeErrorPaidNotAccepted,
	}
	for status, errorId := range refusals {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamPlanSource()
			source.set(testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 3, used: 1, next: 3, least: 3, most: 1000}))
			source.status = status
			view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionWeb)
			defer view.Close()
			view.shown()
			view.ReportPurchase(nil, "apple", "a-proof", testTeamPlanMonthProduct, "{}")
			for range 2 {
				purchase := view.shown().Purchase
				connect.AssertEqual(t, purchase.StateId, SidecarComputePurchaseFailed)
				connect.AssertEqual(t, purchase.MoneyMoved, SidecarComputeMoneyYes)
				connect.AssertEqual(t, purchase.ErrorId, errorId)
				view.Refresh()
			}
		})
	}
}

// A role that has no billing sees none, a page's new sign-in is gone with the page,
// and another person's sign-in ends it.
func TestSidecarTeamPlanShowsItToThoseWhoMay(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.byJwt = "the owner's new sign-in"
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionWeb)
		view.Proceed(view.shown().Button.OfferId)
		connect.AssertEqual(t, view.shown().ByJwt, "the owner's new sign-in")
		source.stateLock.Lock()
		source.readErr = sidecarTeamErrorOf(&sidecarTeamError{code: SidecarTeamErrorRole})
		source.stateLock.Unlock()
		view.Refresh()
		page := view.shown()
		connect.AssertEqual(t, page.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, page.Terms.Len(), 0)
		view.Close()
		connect.AssertEqual(t, view.GetSnapshot().ByJwt, "")

		source.stateLock.Lock()
		source.readErr = nil
		source.stateLock.Unlock()
		view = openTestTeamPlanView(t, ownerCtx, source, ClientDistributionWeb)
		view.shown()
		view.member.leave()
		page = view.shown()
		connect.AssertEqual(t, page.Terms.Len(), 0)
		connect.AssertEqual(t, page.Team, false)
		view.Close()
	})
}
