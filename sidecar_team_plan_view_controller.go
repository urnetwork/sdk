//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_plan_view_controller.go -- buying a Team and its seats
// (DESIGN-UI.md's A4, and the seats of TM1 to TM3): what is for sale here and at
// what price, the network made a team in place, the payment, and more or fewer
// seats of a Team that has its plan.
//
//   - It opens from the Api, since a network has no Sidecar before its first
//     device, and a page has none.
//   - A price comes from the service, for ur.io's checkout, or from the store the
//     app was installed from. Where neither names one, nothing is for sale: the
//     page says "Coming soon", or why this network alone can't buy it, with no price
//     and no button (Button.Reason).
//   - What the person should know before they pay comes as Notes: that the network
//     becomes the team for good, that transfer stops at the pool or what more of it
//     costs, and what becomes of a UR Pro that runs.
//   - The one button (Button, Proceed) is made as a compute plan's is, with the same
//     ids, and a press hands back the offer it was drawn with. What only the app can
//     do comes as a handoff, also with a compute plan's ids. An app has one way to
//     draw and do both.
//   - A Team's seats are changed with a quote first: AskSeats reads what the change
//     costs, and ConfirmSeats makes the change that was shown, or none.
//   - A payment is never made twice by the sdk. One whose answer was lost is read
//     for, and the person decides. This device keeps it before anything opens
//     (sidecar_team_plan_kept.go), so it is found again when the app ended.
//
// The network's new sign-in as its first Owner is kept by the Api. Only a page
// keeps its own: ByJwt has it, for the page to store. The one it signed in with
// works until then.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Buys further seats for a Team whose first seats a store bills
// (SidecarComputeButton.Act), beside SidecarComputeActPlan for the plan.
const SidecarTeamActSeats = "buy_seats"

// Moves the settings of a network whose own devices hold them to URnetwork, which a
// Team needs before it is paid (SidecarComputeButton.Act, with the reason
// SidecarComputeReasonOwnStorage). It takes no money. The app opens the storage's move
// page for SidecarTeamHandoffOpenMove, and calls Refresh when the person comes back.
const SidecarTeamActMove = "move_storage"
const SidecarTeamHandoffOpenMove = "open_move"

// Why nothing can be bought, or no seat changed, beside SidecarComputeReason*. Of
// those, SidecarComputeReasonOwnStorage stands in the place of "Coming soon" for a
// network whose own devices hold its settings and files, with SidecarTeamActMove as
// the button where they can be moved.
// Keep these untyped so gomobile exports them on every app platform.
const (
	// not for sale here yet: "Coming soon", with no price and no button
	SidecarTeamReasonComingSoon = "coming_soon"
	// the plan is on: its seats are changed with AskSeats
	SidecarTeamReasonOn = "on"
	// in a store's app: no store bills the seats, and it says no more than that
	SidecarTeamReasonElsewhere = "elsewhere"
	// they are bought with the button, as ur.io bills none yet, or none any more
	SidecarTeamReasonCheckout = "checkout"
	// the plan is from before seats were sold, and they follow its members
	SidecarTeamReasonFixed = "fixed"
	// the last payment failed: it is made first
	SidecarTeamReasonPaymentDue = "payment_due"
	// a store bills all the seats, and they end with its subscription
	SidecarTeamReasonInStore = "in_store"
	// every seat that can be removed is
	SidecarTeamReasonLeast = "least"
	// nothing is known of the plan yet
	SidecarTeamReasonUnread = "unread"
)

// What the person should know before they pay (SidecarTeamPlanNote.NoteId).
const (
	// this network becomes the team, for good. Its devices, addresses, mail and
	// storage stay, and the person is its first Owner
	SidecarTeamNoteBecomesTeam = "becomes_team"
	// transfer stops at the seats' pool until the next month. NanoUsd is what a TiB
	// past it costs with the plan paid by the month on ur.io, 0 for not sold
	SidecarTeamNoteTransferStops = "transfer_stops"
	// transfer past the pool is billed: NanoUsd a TiB
	SidecarTeamNoteTransferBilled = "transfer_billed"
	// a UR Pro ends, and its unused time comes off the Team's next bill: NanoUsd, 0
	// where only the end of it says how much
	SidecarTeamNoteProEnds = "pro_ends"
	// the same, and it goes on until the person ends it in the
	// store's settings (ManageRenewal)
	SidecarTeamNoteProGoesOn = "pro_goes_on"
	// it goes on and nothing is credited, as where the Team is bought in this app's
	// store, whose own UR Pro included, since the Team is in a subscription group of
	// its own (owner decision 1205): both are paid until the person ends it
	// (ManageRenewal)
	SidecarTeamNoteProBeside = "pro_beside"
)

// Why a payment or a change of the seats did not go through, beside
// SidecarComputeError* and SidecarTeamError*.
const (
	// the person made another network a team already, and is one's first Owner alone
	SidecarTeamPlanErrorOtherTeam = "other_team"
	// members hold the seats: MinSeats says how many must stay
	SidecarTeamPlanErrorInUse = "seats_in_use"
	// fewer than the plan has, or than members take: MinSeats
	SidecarTeamPlanErrorTooFew  = "seats_too_few"
	SidecarTeamPlanErrorTooMany = "seats_too_many"
	// another change of the seats runs
	SidecarTeamPlanErrorBusy = "seats_busy"
	// the seats, or what they cost, moved since they were shown
	SidecarTeamPlanErrorSeatsMoved = "seats_changed"
	SidecarTeamPlanErrorQuoteOld   = "quote_expired"
	// the card was refused, and nothing changed
	SidecarTeamPlanErrorPayment = "payment_failed"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamPlanViewListener interface {
	TeamPlanChanged()
}

// One way to pay for the plan here.
type SidecarTeamPlanTerm struct {
	// SidecarTeamTermMonth or SidecarTeamTermYear
	TermId string `json:"term_id"`
	Chosen bool   `json:"chosen"`
	// the seats the first price is for, together. 0 where a store bills the first
	// seats, and only further ones are bought here
	FirstSeats int64 `json:"first_seats"`
	// the store's own words for its price, "" where no store sells it here. Shown as
	// they are, with no other price beside them
	StorePrice string `json:"store_price"`
	// ur.io's prices, as they are charged, 0 where a store sells it: the first seats together,
	// each further one, and the seats chosen with SetSeats
	FirstSeatsNanoUsd int64 `json:"first_seats_nano_usd"`
	SeatNanoUsd       int64 `json:"seat_nano_usd"`
	NanoUsd           int64 `json:"nano_usd"`
}

type SidecarTeamPlanTermList struct {
	exportedList[*SidecarTeamPlanTerm]
}

func NewSidecarTeamPlanTermList() *SidecarTeamPlanTermList {
	return &SidecarTeamPlanTermList{exportedList: *newExportedList[*SidecarTeamPlanTerm]()}
}

type SidecarTeamPlanNote struct {
	// SidecarTeamNote*
	NoteId  string `json:"note_id"`
	NanoUsd int64  `json:"nano_usd"`
	// who bills the UR Pro it is about: stripe, apple or google, or
	// SidecarComputeMarketElsewhere
	Market string `json:"market"`
}

type SidecarTeamPlanNoteList struct {
	exportedList[*SidecarTeamPlanNote]
}

func NewSidecarTeamPlanNoteList() *SidecarTeamPlanNoteList {
	return &SidecarTeamPlanNoteList{exportedList: *newExportedList[*SidecarTeamPlanNote]()}
}

type SidecarTeamPlanPurchase struct {
	// which payment it is, 0 for none
	PurchaseId int64 `json:"purchase_id"`
	// SidecarComputePurchase*
	StateId string `json:"state_id"`
	// whether it took money (SidecarComputeMoney*): what is said first
	MoneyMoved string `json:"money_moved"`
	// SidecarComputeError*, SidecarTeamError* or SidecarTeamPlanError*, and the
	// service's own words, "" for none
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
	TermId       string `json:"term_id"`
	Seats        int64  `json:"seats"`
	// the checkout page while it is open, to copy when no browser opened
	Url string `json:"url"`
}

// What bills the Team now.
type SidecarTeamPlanSubscription struct {
	// stripe, apple, google or x402, or SidecarComputeMarketElsewhere
	Market string `json:"market"`
	TermId string `json:"term_id"`
	Seats  int64  `json:"seats"`
	// the seats of the next period, 0 when it does not renew
	NextSeats int64 `json:"next_seats"`
	Renews    bool  `json:"renews"`
	EndMillis int64 `json:"end_millis"`
}

type SidecarTeamPlanSubscriptionList struct {
	exportedList[*SidecarTeamPlanSubscription]
}

func NewSidecarTeamPlanSubscriptionList() *SidecarTeamPlanSubscriptionList {
	return &SidecarTeamPlanSubscriptionList{exportedList: *newExportedList[*SidecarTeamPlanSubscription]()}
}

// A person who joined while every seat was taken, and has no access until one is
// free or bought.
type SidecarTeamSeatWaiting struct {
	MemberId string `json:"member_id"`
	// "" for a person the service has no address of
	Email      string `json:"email"`
	WaitMillis int64  `json:"wait_millis"`
}

type SidecarTeamSeatWaitingList struct {
	exportedList[*SidecarTeamSeatWaiting]
}

func NewSidecarTeamSeatWaitingList() *SidecarTeamSeatWaitingList {
	return &SidecarTeamSeatWaitingList{exportedList: *newExportedList[*SidecarTeamSeatWaiting]()}
}

type SidecarTeamPlanSeats struct {
	Paid int64 `json:"paid"`
	Used int64 `json:"used"`
	// the seats of the next period
	Next         int64 `json:"next"`
	WaitingCount int64 `json:"waiting_count"`
	// who waits, the longest first
	Waiting *SidecarTeamSeatWaitingList `json:"waiting"`
	// the seats with which everybody who waits has one: AskSeats's, or SetSeats's
	NeededSeats int64 `json:"needed_seats"`
	// why none can be added, or removed, "" where one can (SidecarTeamReason*)
	AddReasonId    string `json:"add_reason_id"`
	RemoveReasonId string `json:"remove_reason_id"`
	// the fewest and the most that AskSeats takes
	Least int64 `json:"least"`
	Most  int64 `json:"most"`
	// the storage with URnetwork that is included now without credit, all paid seats
	// together, 0 for none
	StorageByteCount int64 `json:"storage_byte_count"`
}

// A change of the seats, from the question what it costs to its end.
type SidecarTeamSeatChange struct {
	// SidecarTeamStepEdit for none, then SidecarTeamStepChecking,
	// SidecarTeamStepConfirm, SidecarTeamStepSending, SidecarTeamStepDone or
	// SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// the seats asked for in all
	Seats int64 `json:"seats"`
	// at SidecarTeamStepConfirm: ConfirmSeats's, and the seats the Team pays for from
	// the next period on
	QuoteId   string `json:"quote_id"`
	FromSeats int64  `json:"from_seats"`
	// charged at once, in all, in the currency's smallest unit. 0 for a seat
	// removed, which stays until the period ends, and for one paid for already
	AmountNow   int64  `json:"amount_now"`
	Currency    string `json:"currency"`
	RenewMillis int64  `json:"renew_millis"`
	TermId      string `json:"term_id"`
	// the storage that is included with Seats: at once for a seat added, and from
	// RenewMillis on for one removed. 0 when seats add none
	StorageByteCount int64 `json:"storage_byte_count"`
	// SidecarTeamPlanError* or SidecarTeamError*
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
	MinSeats     int64  `json:"min_seats"`
}

// The page as it is now.
type SidecarTeamPlanSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the network is a team, and something bills its seats
	Team   bool `json:"team"`
	PlanOn bool `json:"plan_on"`
	// the last payment failed
	PaymentDue    bool                             `json:"payment_due"`
	Subscriptions *SidecarTeamPlanSubscriptionList `json:"subscriptions"`
	// nil for a network that is no team
	Seats *SidecarTeamPlanSeats `json:"seats"`

	// what can be bought here, none for nothing
	Terms *SidecarTeamPlanTermList `json:"terms"`
	Notes *SidecarTeamPlanNoteList `json:"notes"`
	// the seats to buy in all, and between what they can be set. A store sells the
	// first ones alone
	BuySeats      int64 `json:"buy_seats"`
	BuySeatsLeast int64 `json:"buy_seats_least"`
	BuySeatsMost  int64 `json:"buy_seats_most"`
	// the storage with URnetwork that is included without credit, for each seat and
	// with BuySeats together, 0 when seats add none
	SeatStorageByteCount int64                    `json:"seat_storage_byte_count"`
	StorageByteCount     int64                    `json:"storage_byte_count"`
	Button               *SidecarComputeButton    `json:"button"`
	Purchase             *SidecarTeamPlanPurchase `json:"purchase"`

	Change *SidecarTeamSeatChange `json:"change"`

	// a page's new sign-in once the network became a team, "" for none: it keeps it
	// in the place of its own, and needs no other sign-in for this page
	ByJwt string `json:"by_jwt"`
	// opening the page where a subscription is ended (SidecarComputeAction*)
	ManageState string                     `json:"manage_state"`
	Handoffs    *SidecarComputeHandoffList `json:"handoffs"`
}

// The tunables of the page.
type sidecarTeamPlanSettings struct {
	view *sidecarViewSettings
	// how long the store has to answer a read. Its answer comes over the network, so
	// this is a request's timeout
	HandoffTimeout time.Duration
	// while a payment is waited for, how often the plan is read for it, and for how
	// long. Later it is read when the person asks, or comes back to the page
	FollowInterval time.Duration
	FollowTimeout  time.Duration
	// how long a payment is waited for after a restart. One finished later shows in the
	// plan by itself
	KeptPaymentAge time.Duration
}

func defaultSidecarTeamPlanSettings() *sidecarTeamPlanSettings {
	return &sidecarTeamPlanSettings{
		view:           defaultSidecarViewSettings(),
		HandoffTimeout: 30 * time.Second,
		FollowInterval: 5 * time.Second,
		FollowTimeout:  15 * time.Minute,
		KeptPaymentAge: 24 * time.Hour,
	}
}

// A payment as the page tells it. Compared by value.
type sidecarTeamPlanPurchase struct {
	purchaseId int64
	// its name on this device, the same after a restart (sidecar_kept_purchases.go)
	keptName  string
	state     string
	money     string
	err       *sidecarTeamError
	term      string
	seats     int64
	url       string
	startTime time.Time
}

func (self *sidecarTeamPlanPurchase) running() bool {
	return self.state == SidecarComputePurchaseChecking || self.state == SidecarComputePurchaseStore
}

// Whether money moved, or may have, for a payment that did not go through.
func (self *sidecarTeamPlanPurchase) unsettled() bool {
	return self.state == SidecarComputePurchaseFailed && self.money != SidecarComputeMoneyNo
}

// Whether the service can still say that the payment went through.
func (self *sidecarTeamPlanPurchase) waits() bool {
	switch self.state {
	case SidecarComputePurchaseBrowser, SidecarComputePurchaseStorePending, SidecarComputePurchaseCrediting:
		return true
	}
	return self.unsettled()
}

// Whether the service refused the store's proof for good. That the plan is on says
// nothing of this payment then: another one paid for it.
func (self *sidecarTeamPlanPurchase) refused() bool {
	if self.state != SidecarComputePurchaseFailed || self.err == nil {
		return false
	}
	return self.err.code == SidecarComputeErrorPaidOtherNetwork || self.err.code == SidecarComputeErrorPaidNotAccepted
}

type sidecarTeamSeatChange struct {
	step  string
	seats int64
	quote *sidecarTeamSeatQuote
	err   *sidecarTeamError
	least int64
	// it was sent before the app closed, and the next read says what became of it
	found bool
}

// What the page is, as the snapshot is made from. Immutable once set.
type sidecarTeamPlanState struct {
	build sidecarComputeBuild
	guest string

	read    sidecarRead
	billing *sidecarTeamBilling

	term string
	// the seats the person chose, 0 for as many as are needed
	seats int64

	// the store's own price of each product, nil until it answered
	storePrices map[string]string
	storeFailed bool

	purchase sidecarTeamPlanPurchase
	change   sidecarTeamSeatChange

	byJwt       *sidecarTeamSecret
	manageState string
	handoffs    []sidecarComputeHandoff
}

// The controller. Safe for concurrent use.
type SidecarTeamPlanViewController struct {
	*sidecarView[sidecarTeamPlanState]
	settings *sidecarTeamPlanSettings
	source   sidecarTeamPlanSource
	// for the view's goroutine
	purchases *sidecarKeptPurchases

	// the handoffs no app has taken yet
	handoffLock sync.Mutex
	untaken     map[int64]bool

	// the rest is for the view's goroutine
	reader     *sidecarReader[sidecarTeamPlanState, *sidecarTeamBilling]
	followAsks sidecarViewAsks
	quoteAsks  sidecarViewAsks
	sends      sidecarViewSends
	otherSends sidecarViewSends
	handoffId  int64
	purchaseId int64

	storeAsks sidecarViewAsks
	// the store's read that is out, 0 for none, and its prices so far
	storeReadId int64
	storeRead   map[string]string

	proofs map[string]*sidecarComputeProof
}

// Buying a Team, and its seats, as the person signed in to this Api. Close it with
// the page.
func (self *Api) OpenSidecarTeamPlanViewController() *SidecarTeamPlanViewController {
	return newSidecarTeamPlanViewController(self.ctx, newSidecarTeamPlanApiSource(self), newSidecarAccountRowsMember(self), newSidecarKeptPurchases(self), defaultSidecarTeamPlanSettings())
}

func newSidecarTeamPlanViewController(
	ctx context.Context,
	source sidecarTeamPlanSource,
	member sidecarViewMember,
	purchases *sidecarKeptPurchases,
	settings *sidecarTeamPlanSettings,
) *SidecarTeamPlanViewController {
	self := &SidecarTeamPlanViewController{
		settings:  settings,
		source:    source,
		purchases: purchases,
		untaken:   map[int64]bool{},
		proofs:    map[string]*sidecarComputeProof{},
	}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarTeamPlanState{
		term: SidecarTeamTermMonth, change: sidecarTeamSeatChange{step: SidecarTeamStepEdit},
	}, sidecarViewHooks[sidecarTeamPlanState]{
		member: member,
		left: func(state *sidecarTeamPlanState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() {
			// another window may have begun a payment while this one was hidden
			self.findKept()
			self.reader.ask(false)
			self.readStore(false)
			// a store's sheet over the app stops the screen, and its proof can come
			// before the next start
			for proofId, proof := range self.proofs {
				self.report(proofId, proof)
			}
		},
		stop: func() {
			self.storeReadId, self.storeRead = 0, nil
			self.change(func(state *sidecarTeamPlanState) {
				if state.change.step == SidecarTeamStepChecking {
					state.change = sidecarTeamSeatChange{step: SidecarTeamStepEdit}
				}
			})
		},
		forget: func(state *sidecarTeamPlanState) {
			state.byJwt.clear()
			state.byJwt = nil
			if state.read.hidden != "" {
				state.billing = nil
			}
		},
		acted: func(state *sidecarTeamPlanState) {
			self.purchases.keep(self.keptOf(state))
		},
	})
	self.reader = &sidecarReader[sidecarTeamPlanState, *sidecarTeamBilling]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamPlanState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarTeamBilling, error) {
			billing, err := source.billing(ctx)
			if err != nil {
				return nil, sidecarTeamReadError(err, false)
			}
			return billing, nil
		},
		set: func(state *sidecarTeamPlanState, billing *sidecarTeamBilling) bool {
			state.setBilling(billing)
			state.settleFoundSeats()
			return false
		},
		done: func(err error) {
			self.follow()
		},
	}
	self.do(self.findKept)
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamPlanViewController) AddListener(listener SidecarTeamPlanViewListener) Sub {
	return self.listen(listener.TeamPlanChanged)
}

// How this build reached the device (ClientDistribution*), and whether it is a
// store's test build. Called once, before Start.
func (self *SidecarTeamPlanViewController) SetBuild(distribution string, beta bool) {
	self.do(func() {
		self.change(func(state *sidecarTeamPlanState) {
			state.build = sidecarComputeBuildOf(distribution, beta)
		})
	})
}

// Whether the network is a guest's (SidecarComputeGuest*), before Start and at each
// change. Until it is known nothing can be bought: a guest has no way to sign back
// in to what they pay for.
func (self *SidecarTeamPlanViewController) SetGuest(guest string) {
	self.do(func() {
		self.change(func(state *sidecarTeamPlanState) {
			state.guest = guest
		})
	})
}

// Reads again, as the person asked or as they come back from the browser.
func (self *SidecarTeamPlanViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
		self.readStore(self.current().storeFailed)
	})
}

// -- what is bought

// Chooses a term of the page (SidecarTeamPlanTerm.TermId).
func (self *SidecarTeamPlanViewController) ChooseTerm(termId string) {
	self.do(func() {
		self.change(func(state *sidecarTeamPlanState) {
			if (termId == SidecarTeamTermMonth || termId == SidecarTeamTermYear) && state.term != termId && state.leavePurchase() {
				state.term = termId
			}
		})
	})
}

// Sets how many seats to buy in all, brought within what can be bought.
func (self *SidecarTeamPlanViewController) SetSeats(seats int64) {
	self.do(func() {
		self.change(func(state *sidecarTeamPlanState) {
			if state.seats != seats && state.leavePurchase() {
				state.seats = max(seats, 0)
			}
		})
	})
}

// Leaves a page that is open in the browser or a payment that did not take money,
// for another choice. Whether it could: not while one runs, or where money may have
// moved. A checkout page that is left can't be paid beside the next one, which
// closes it.
func (self *sidecarTeamPlanState) leavePurchase() bool {
	switch {
	case self.purchase.running(), self.purchase.unsettled():
		return false
	case self.purchase.state == SidecarComputePurchaseCrediting, self.purchase.state == SidecarComputePurchaseStorePending:
		return false
	}
	self.purchase = sidecarTeamPlanPurchase{}
	return true
}

// Goes back from a checkout page to the offers.
func (self *SidecarTeamPlanViewController) CancelPurchase() {
	self.do(func() {
		self.change(func(state *sidecarTeamPlanState) {
			state.leavePurchase()
		})
	})
}

func (self *sidecarTeamPlanState) setBilling(billing *sidecarTeamBilling) {
	self.billing = billing
	if self.purchase.waits() && !self.purchase.refused() && billing.has(self.purchase.seats) {
		if self.purchase.money != SidecarComputeMoneyYes {
			// it is on, which does not say who paid
			self.purchase.money = SidecarComputeMoneyUnknown
		}
		self.purchase.state, self.purchase.err, self.purchase.url = SidecarComputePurchaseDone, nil, ""
	}
}

// Whether the plan is on with at least seats of them, not counting those that run out.
func (self *sidecarTeamBilling) has(seats int64) bool {
	return self.billed() && self.seats != nil && (self.seats.fixed || seats <= self.billedSeats())
}

// Whether ur.io would sell further seats alone: the first are billed elsewhere.
func (self *sidecarTeamBilling) sellsFurther() bool {
	return self.billed() && self.seats != nil && !self.seats.fixed && self.billedBy("stripe") == nil
}

// Why seats that ur.io's checkout doesn't bill stay as they are. A store's build says
// of what no store bills only that it is billed elsewhere.
func (self *sidecarTeamPlanState) billedReason() string {
	inStore := self.billing.billedBy("stripe") == nil && (self.billing.billedBy("apple") != nil || self.billing.billedBy("google") != nil)
	if self.build.store() && !inStore {
		return SidecarTeamReasonElsewhere
	}
	return SidecarTeamReasonInStore
}

func (self *sidecarTeamPlanState) storeOffer(term string) *sidecarTeamStoreOffer {
	for i := range self.billing.store {
		if self.billing.store[i].term == term {
			return &self.billing.store[i]
		}
	}
	return nil
}

// The fewest and the most seats that can be bought here, 0 for none.
func (self *sidecarTeamPlanState) buyRange() (least int64, most int64) {
	billing := self.billing
	switch {
	case billing == nil || billing.firstSeats == 0:
		return 0, 0
	case self.build.store():
		// a store sells the first seats alone
		return billing.firstSeats, billing.firstSeats
	}
	least, most = billing.firstSeats, billing.firstSeats
	if seats := billing.seats; seats != nil {
		least, most = max(least, seats.used), max(seats.most, least)
		if billing.sellsFurther() {
			least = max(least, billing.billedSeats()+1)
		}
	} else {
		// a network that is no team yet: the person alone
		most = sidecarTeamPlanFirstMostSeats
	}
	return least, max(least, most)
}

// The most seats that are offered before the service says how many a team can buy,
// which it does once the network is one.
const sidecarTeamPlanFirstMostSeats = 100

// The seats bought in all: the person's choice, or enough for all who wait.
func (self *sidecarTeamPlanState) buySeats() int64 {
	least, most := self.buyRange()
	seats := self.seats
	if seats == 0 && self.billing != nil && self.billing.seats != nil {
		seats = self.billing.seats.needed()
	}
	return min(max(seats, least), most)
}

// The seats with which everybody who is in the team or waits has one.
func (self *sidecarTeamPlanSeats) needed() int64 {
	return self.used + self.waiting
}

// What seats in all cost a term on ur.io.
func (self *sidecarTeamPlanState) webNanoUsd(offer *sidecarTeamWebOffer, seats int64) int64 {
	first, further := offer.firstSeatCents, max(0, seats-self.billing.firstSeats)
	if self.billing.sellsFurther() {
		first, further = 0, max(0, seats-self.billing.billedSeats())
	}
	return sidecarTeamNanoUsd(first + further*offer.seatCents)
}

func sidecarTeamNanoUsd(cents int64) int64 {
	return cents * (sidecarComputeNanoUsd / 100)
}

// The button: what it does, or why there is none.
func (self *sidecarTeamPlanState) button() sidecarComputeButton {
	none := func(reason string) sidecarComputeButton {
		return sidecarComputeButton{reason: reason}
	}
	off := func(act string, reason string) sidecarComputeButton {
		return sidecarComputeButton{act: act, state: SidecarComputeButtonOff, reason: reason}
	}
	act := SidecarComputeActPlan
	billing := self.billing
	if billing != nil && billing.billed() {
		act = SidecarTeamActSeats
	}
	// what is being paid comes before what could be bought
	switch purchase := &self.purchase; {
	case purchase.running():
		return sidecarComputeButton{act: act, state: SidecarComputeButtonBusy}
	case purchase.state == SidecarComputePurchaseBrowser:
		return sidecarComputeButton{act: SidecarComputeActPage, state: SidecarComputeButtonReady}
	case purchase.waits():
		if self.read.refreshing {
			return sidecarComputeButton{act: SidecarComputeActCheck, state: SidecarComputeButtonBusy}
		}
		return sidecarComputeButton{act: SidecarComputeActCheck, state: SidecarComputeButtonReady}
	}
	switch {
	case billing == nil && (self.read.failed || self.read.offline || self.read.hidden != ""):
		return sidecarComputeButton{act: SidecarComputeActRetry, state: SidecarComputeButtonReady}
	case billing == nil:
		return off(act, SidecarComputeReasonLoading)
	case billing.billed() && !billing.sellsFurther():
		return none(SidecarTeamReasonOn)
	case billing.billed() && self.build.store():
		return none(self.billedReason())
	case billing.notForSale == SidecarComputeReasonOwnStorage && !billing.move:
		return none(SidecarComputeReasonOwnStorage)
	case self.build.market == "":
		return none(SidecarComputeReasonNotSoldHere)
	case self.build.beta && self.build.store():
		// a test build's purchase is charged to nobody, and buys nothing
		return none(SidecarComputeReasonBetaBuild)
	}
	button := sidecarComputeButton{act: act, state: SidecarComputeButtonReady}
	seats := self.buySeats()
	if self.build.store() {
		offer := self.storeOffer(self.term)
		if offer == nil {
			return none(SidecarTeamReasonComingSoon)
		}
		switch price := self.storePrices[offer.productId]; {
		case self.storeFailed:
			return sidecarComputeButton{act: SidecarComputeActRetry, state: SidecarComputeButtonReady}
		case self.storePrices == nil:
			return off(act, SidecarComputeReasonLoading)
		case price == "":
			// the store doesn't have it yet
			return none(SidecarTeamReasonComingSoon)
		default:
			button.storePrice = price
			button.offerId = fmt.Sprintf("%s|%s|%s", offer.productId, price, billing.offerNote())
		}
	} else {
		offer := billing.webOffer(self.term)
		if offer == nil {
			return none(SidecarTeamReasonComingSoon)
		}
		button.nanoUsd = self.webNanoUsd(offer, seats)
		button.offerId = fmt.Sprintf("%s|%d|%d|%d|%s", offer.term, seats, button.nanoUsd, offer.transferTibCents, billing.offerNote())
	}
	if billing.notForSale == SidecarComputeReasonOwnStorage {
		// what it costs is known, and nothing is paid before the move
		button = sidecarComputeButton{act: SidecarTeamActMove, state: SidecarComputeButtonReady, reason: SidecarComputeReasonOwnStorage}
	}
	switch self.guest {
	case SidecarComputeGuestNo:
	case SidecarComputeGuestYes:
		button.act, button.signInFirst = SidecarComputeActSignIn, true
	default:
		return off(act, SidecarComputeReasonLoading)
	}
	return button
}

// What the notes said of a Pro, in short: the person agreed to that too. What is
// left of its time falls each day, so the amount isn't in it.
func (self *sidecarTeamBilling) offerNote() string {
	text := ""
	for _, pro := range self.pros {
		text += pro.market + ","
	}
	return text
}

func (self *sidecarTeamPlanState) notes() (notes []*SidecarTeamPlanNote) {
	billing := self.billing
	if billing == nil || billing.billed() {
		return nil
	}
	if button := self.button(); button.offerId == "" && self.purchase.state == SidecarComputePurchaseNone {
		return nil
	}
	if !billing.team {
		notes = append(notes, &SidecarTeamPlanNote{NoteId: SidecarTeamNoteBecomesTeam})
	}
	monthTibCents := int64(0)
	if offer := billing.webOffer(SidecarTeamTermMonth); offer != nil {
		monthTibCents = offer.transferTibCents
	}
	if self.build.store() || self.term == SidecarTeamTermYear || monthTibCents == 0 {
		if self.build.store() {
			// a store's app names no other place's price
			monthTibCents = 0
		}
		notes = append(notes, &SidecarTeamPlanNote{NoteId: SidecarTeamNoteTransferStops, NanoUsd: sidecarTeamNanoUsd(monthTibCents)})
	} else {
		notes = append(notes, &SidecarTeamPlanNote{NoteId: SidecarTeamNoteTransferBilled, NanoUsd: sidecarTeamNanoUsd(monthTibCents)})
	}
	for _, pro := range billing.pros {
		note := &SidecarTeamPlanNote{Market: self.build.marketShown(pro.market)}
		switch {
		case self.build.store():
			note.NoteId = SidecarTeamNoteProBeside
		case pro.personEnds && pro.creditCents <= 0:
			note.NoteId = SidecarTeamNoteProBeside
		case pro.personEnds:
			note.NoteId, note.NanoUsd = SidecarTeamNoteProGoesOn, sidecarTeamNanoUsd(pro.creditCents)
		default:
			note.NoteId, note.NanoUsd = SidecarTeamNoteProEnds, sidecarTeamNanoUsd(pro.creditCents)
		}
		notes = append(notes, note)
	}
	return notes
}

// -- a payment

// Does what the button says. offerId is the button's own as it was shown: when what
// it stands for moved since, nothing is bought and the new offer is shown.
func (self *SidecarTeamPlanViewController) Proceed(offerId string) {
	self.do(func() {
		state := self.current()
		button := state.button()
		if button.state != SidecarComputeButtonReady {
			return
		}
		switch button.act {
		case SidecarComputeActRetry:
			if state.billing == nil {
				self.reader.ask(true)
			}
			self.readStore(true)
		case SidecarComputeActCheck:
			self.reader.ask(true)
		case SidecarComputeActPage:
			self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffOpenUrl, url: state.purchase.url})
		case SidecarComputeActSignIn:
			self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffAddSignIn})
		case SidecarTeamActMove:
			self.handOff(sidecarComputeHandoff{kind: SidecarTeamHandoffOpenMove})
		case SidecarComputeActPlan, SidecarTeamActSeats:
			if button.offerId != offerId {
				if offerId != "" {
					self.beginPurchase(state.term, state.buySeats())
					self.endPurchase(self.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, &sidecarTeamError{code: SidecarComputeErrorOfferChanged})
				}
				return
			}
			self.buy(offerId)
		}
	})
}

func (self *SidecarTeamPlanViewController) beginPurchase(term string, seats int64) int64 {
	self.purchaseId += 1
	self.followAsks.drop()
	self.change(func(state *sidecarTeamPlanState) {
		state.purchase = sidecarTeamPlanPurchase{
			purchaseId: self.purchaseId, keptName: newSidecarKeptName(sidecarKeptTeamPayment), state: SidecarComputePurchaseChecking, money: SidecarComputeMoneyNo, term: term, seats: seats, startTime: time.Now(),
		}
	})
	return self.purchaseId
}

// Moves the payment on, when it is still the one shown and has not gone through.
func (self *SidecarTeamPlanViewController) endPurchase(purchaseId int64, purchaseState string, money string, err *sidecarTeamError) {
	self.change(func(state *sidecarTeamPlanState) {
		if purchaseId == 0 || state.purchase.purchaseId != purchaseId || state.purchase.state == SidecarComputePurchaseDone {
			return
		}
		state.purchase.state, state.purchase.money, state.purchase.err, state.purchase.url = purchaseState, money, err, ""
	})
}

var errSidecarTeamOfferMoved = &sidecarTeamError{code: SidecarComputeErrorOfferChanged}

// Buys what the person agreed to: reads it once more, makes the network a team, and
// opens the checkout page or the store's sheet. Nothing here takes money.
func (self *SidecarTeamPlanViewController) buy(offerId string) {
	state := self.current()
	term, seats, store := state.term, state.buySeats(), state.build.store()
	purchaseId := self.beginPurchase(term, seats)
	type answer struct {
		billing   *sidecarTeamBilling
		byJwt     *sidecarTeamSecret
		url       string
		productId string
		networkId string
	}
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (answer, error) {
		bought := answer{}
		read := func() (err error) {
			billing, err := self.source.billing(ctx)
			if err == nil {
				bought.billing = billing
			}
			return err
		}
		if err := read(); err != nil {
			return bought, err
		}
		fresh := *state
		fresh.billing = bought.billing
		switch button := fresh.button(); {
		case button.reason == SidecarComputeReasonOwnStorage:
			return bought, &sidecarTeamError{code: SidecarComputeErrorOwnStorage}
		case button.offerId != offerId:
			return bought, errSidecarTeamOfferMoved
		}
		if !bought.billing.team {
			byJwt, err := self.source.create(ctx)
			bought.byJwt = byJwt
			if err != nil {
				return bought, err
			}
			if err := read(); err != nil {
				return bought, err
			}
			if !bought.billing.team {
				return bought, &sidecarTeamError{code: SidecarTeamPlanErrorOtherTeam}
			}
		}
		var err error
		if store {
			fresh.billing = bought.billing
			offer := fresh.storeOffer(term)
			bought.networkId = self.source.networkId()
			if offer == nil || bought.networkId == "" {
				return bought, errSidecarTeamOfferMoved
			}
			bought.productId = offer.productId
			return bought, nil
		}
		bought.url, err = self.source.checkout(ctx, term, seats)
		return bought, err
	}, func(bought answer, err error) {
		self.change(func(state *sidecarTeamPlanState) {
			if bought.byJwt != nil {
				state.byJwt.clear()
				state.byJwt = bought.byJwt
			}
			if bought.billing != nil {
				state.setBilling(bought.billing)
			}
		})
		purchase := self.current().purchase
		if purchase.purchaseId != purchaseId || purchase.state != SidecarComputePurchaseChecking {
			return
		}
		switch {
		case err != nil:
			self.endPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, sidecarTeamPlanErrorOf(err))
			self.reader.ask(false)
		case store:
			if self.openPurchase(purchaseId, func(purchase *sidecarTeamPlanPurchase) {
				purchase.state = SidecarComputePurchaseStore
			}) {
				self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffBuyInStore, productId: bought.productId, accountId: bought.networkId})
			}
		default:
			if self.openPurchase(purchaseId, func(purchase *sidecarTeamPlanPurchase) {
				purchase.state, purchase.url = SidecarComputePurchaseBrowser, bought.url
			}) {
				self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffOpenUrl, url: bought.url})
				self.follow()
			}
		}
	})
}

// What a refusal of a payment or a change says. One whose answer was lost is only a
// failure here where nothing had been charged.
func sidecarTeamPlanErrorOf(err error) *sidecarTeamError {
	refusal := sidecarTeamErrorOf(err)
	switch refusal.code {
	case "already_subscribed":
		// someone else bought it meanwhile, and the read after this shows it
		return &sidecarTeamError{code: SidecarComputeErrorOfferChanged}
	case "plan_unavailable", "checkout_unavailable":
		return &sidecarTeamError{code: SidecarTeamErrorUnavailable, message: refusal.message}
	case "not_owner":
		return &sidecarTeamError{code: SidecarTeamErrorRole, message: refusal.message}
	}
	return refusal
}

// Reads the plan every few seconds while a payment is waited for, as nothing tells
// the page of it.
func (self *SidecarTeamPlanViewController) follow() {
	purchase := self.current().purchase
	if !purchase.waits() || self.settings.FollowTimeout <= sidecarComputeElapsed(purchase.startTime, time.Now()) {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.followAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.FollowInterval)
	}, func(bool, error) {
		self.reader.ask(false)
	})
}

// The person says to pay again after a payment that may have taken money
// (SidecarComputeMoneyUnknown) and that no read shows. It buys nothing: the page
// then sells again, with its own button.
func (self *SidecarTeamPlanViewController) PayAgain(purchaseId int64) {
	self.do(func() {
		self.change(func(state *sidecarTeamPlanState) {
			if state.purchase.purchaseId == purchaseId && state.purchase.unsettled() {
				state.purchase = sidecarTeamPlanPurchase{}
			}
		})
	})
}

// -- the store

// Asks the app for the store's price of each product the service sells there.
func (self *SidecarTeamPlanViewController) readStore(again bool) {
	state := self.current()
	if !state.build.store() || !again && (state.storePrices != nil || self.storeReadId != 0) {
		return
	}
	self.change(func(state *sidecarTeamPlanState) {
		state.storeFailed = false
	})
	readId := self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffReadStore})
	self.storeReadId, self.storeRead = readId, map[string]string{}
	sidecarViewAsk(self.sidecarView, &self.storeAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.HandoffTimeout)
	}, func(bool, error) {
		self.storeAnswered(readId, false)
	})
}

// A product the store sells (SidecarTeamStoreProductIds has the ids), with its price
// in the store's own words.
func (self *SidecarTeamPlanViewController) StoreProduct(handoffId int64, productId string, price string) {
	self.do(func() {
		if self.storeReadId == handoffId && self.storeRead != nil && price != "" {
			self.storeRead[productId] = price
		}
	})
}

func (self *SidecarTeamPlanViewController) storeAnswered(readId int64, read bool) {
	if self.storeReadId != readId || readId == 0 {
		return
	}
	prices := self.storeRead
	self.storeReadId, self.storeRead = 0, nil
	self.storeAsks.drop()
	self.change(func(state *sidecarTeamPlanState) {
		state.storeFailed = !read
		if read {
			state.storePrices = prices
		}
	})
}

// A store's proof of a Team's purchase, kept by the app until a handoff says to
// forget it: once the store has it, and each one again after a start. purchaseJson
// is a compute plan's (SidecarComputePlansViewController.ReportPurchase). It is
// reported until the service's answer is final.
func (self *SidecarTeamPlanViewController) ReportPurchase(api *Api, market string, proofId string, productId string, purchaseJson string) {
	self.do(func() {
		if proofId == "" || self.proofs[proofId] != nil {
			return
		}
		proof := &sidecarComputeProof{api: api, market: market, purchaseJson: purchaseJson}
		self.proofs[proofId] = proof
		purchase := self.current().purchase
		switch purchase.state {
		case SidecarComputePurchaseStore, SidecarComputePurchaseStorePending, SidecarComputePurchaseCrediting:
			proof.purchaseId = purchase.purchaseId
		case SidecarComputePurchaseNone, SidecarComputePurchaseNotPaid, SidecarComputePurchaseFailed, SidecarComputePurchaseDone:
			// one of an earlier run, or one the store finished by itself
			proof.purchaseId = self.beginPurchase("", 0)
		}
		self.endPurchase(proof.purchaseId, SidecarComputePurchaseCrediting, SidecarComputeMoneyYes, nil)
		self.report(proofId, proof)
	})
}

func (self *SidecarTeamPlanViewController) report(proofId string, proof *sidecarComputeProof) {
	type answer struct {
		status   string
		finalize string
	}
	attempt, delay := proof.attempt, proof.delay()
	sidecarViewAsk(self.sidecarView, &proof.asks, func(ctx context.Context) (answer, error) {
		if 0 < attempt {
			if err := sidecarViewWait(ctx, delay); err != nil {
				return answer{}, err
			}
		}
		status, finalize, err := self.source.report(ctx, proof.api, proof.market, proof.purchaseJson)
		return answer{status: status, finalize: finalize}, err
	}, func(reported answer, err error) {
		if err != nil || !IsPurchaseReportTerminal(reported.status) {
			// the store charged, so this is never a failure: it is paid and being added
			proof.attempt += 1
			self.report(proofId, proof)
			return
		}
		if reported.finalize == SidecarComputeFinalizeKeep && proof.purchaseId != 0 {
			// another network's, which the server was not told of yet: said once,
			// and the store's transaction stays open and is reported again until
			// the server holds it, as a compute plan's is
			if !proof.told {
				proof.told = true
				self.endPurchase(proof.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyYes, &sidecarTeamError{code: SidecarComputeErrorPaidOtherNetwork})
				self.reader.ask(false)
			}
			proof.attempt += 1
			self.report(proofId, proof)
			return
		}
		delete(self.proofs, proofId)
		switch reported.status {
		case PurchaseReportStatusCredited, PurchaseReportStatusAlreadyCredited:
			self.endPurchase(proof.purchaseId, SidecarComputePurchaseDone, SidecarComputeMoneyYes, nil)
		default:
			if proof.purchaseId == 0 {
				// another payment is shown. The app keeps the proof, and the next start
				// tells of it: paid for nothing is never kept quiet
				return
			}
			code := SidecarComputeErrorPaidNotAccepted
			if reported.status == PurchaseReportStatusWrongNetwork {
				code = SidecarComputeErrorPaidOtherNetwork
			}
			if !proof.told || code != SidecarComputeErrorPaidOtherNetwork {
				self.endPurchase(proof.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyYes, &sidecarTeamError{code: code})
			}
		}
		kind := SidecarComputeHandoffForget
		switch reported.finalize {
		case SidecarComputeHandoffFinish, SidecarComputeHandoffAcknowledge:
			kind = reported.finalize
		}
		self.handOff(sidecarComputeHandoff{kind: kind, proofId: proofId})
		self.reader.ask(false)
	})
}

// -- what only the app can do

func (self *SidecarTeamPlanViewController) handOff(handoff sidecarComputeHandoff) int64 {
	self.handoffId += 1
	handoff.handoffId = self.handoffId
	// one of a kind waits at a time, but each proof has its own
	handoffs := []sidecarComputeHandoff{}
	func() {
		self.handoffLock.Lock()
		defer self.handoffLock.Unlock()
		for _, other := range self.current().handoffs {
			if other.kind != handoff.kind || other.proofId != handoff.proofId {
				handoffs = append(handoffs, other)
			} else {
				delete(self.untaken, other.handoffId)
			}
		}
		self.untaken[handoff.handoffId] = true
	}()
	self.change(func(state *sidecarTeamPlanState) {
		state.handoffs = append(handoffs, handoff)
	})
	return handoff.handoffId
}

// Whether the caller is the one to do the handoff: true once, for the first that
// asks, so two windows never open two sheets.
func (self *SidecarTeamPlanViewController) TakeHandoff(handoffId int64) bool {
	taken := func() bool {
		self.handoffLock.Lock()
		defer self.handoffLock.Unlock()
		defer delete(self.untaken, handoffId)
		return self.untaken[handoffId]
	}()
	if taken {
		self.do(func() {
			self.change(func(state *sidecarTeamPlanState) {
				state.handoffs = slices.DeleteFunc(slices.Clone(state.handoffs), func(handoff sidecarComputeHandoff) bool {
					return handoff.handoffId == handoffId
				})
			})
		})
	}
	return taken
}

// How a handoff the app took went (SidecarComputeOutcome*). A purchase the store
// finished is told with ReportPurchase first, and then here.
func (self *SidecarTeamPlanViewController) HandoffDone(handoffId int64, kind string, outcome string) {
	self.do(func() {
		purchase := self.current().purchase
		switch kind {
		case SidecarComputeHandoffReadStore:
			self.storeAnswered(handoffId, outcome == SidecarComputeOutcomeDone)
		case SidecarComputeHandoffOpenUrl:
			if outcome != SidecarComputeOutcomeFailed {
				return
			}
			self.change(func(state *sidecarTeamPlanState) {
				if state.purchase.state == SidecarComputePurchaseBrowser {
					// the page's address is there to copy
					state.purchase.err = &sidecarTeamError{code: SidecarComputeErrorNoBrowser}
				} else {
					state.manageState = SidecarComputeActionFailed
				}
			})
		case SidecarComputeHandoffBuyInStore:
			if purchase.state != SidecarComputePurchaseStore {
				// its proof came first
				return
			}
			switch outcome {
			case SidecarComputeOutcomeCancelled:
				self.endPurchase(purchase.purchaseId, SidecarComputePurchaseNotPaid, SidecarComputeMoneyNo, nil)
			case SidecarComputeOutcomePending:
				self.endPurchase(purchase.purchaseId, SidecarComputePurchaseStorePending, SidecarComputeMoneyUnknown, nil)
			case SidecarComputeOutcomeDone:
				// paid with no proof yet: the store or the next start brings it
				self.endPurchase(purchase.purchaseId, SidecarComputePurchaseCrediting, SidecarComputeMoneyYes, nil)
			case SidecarComputeOutcomeFailed:
				self.endPurchase(purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, &sidecarTeamError{code: SidecarComputeErrorStore})
			default:
				self.endPurchase(purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyUnknown, &sidecarTeamError{code: SidecarComputeErrorUnanswered})
			}
			self.follow()
		}
	})
}

// Opens the page where a subscription is ended, by who bills it: stripe, apple or
// google. It ends nothing by itself. A store's build opens nothing for stripe's.
func (self *SidecarTeamPlanViewController) ManageRenewal(market string) {
	setState := func(manageState string) {
		self.change(func(state *sidecarTeamPlanState) {
			state.manageState = manageState
		})
	}
	open := func(url string) {
		setState(SidecarComputeActionNone)
		self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffOpenUrl, url: url})
	}
	self.do(func() {
		switch market {
		case "apple":
			open(accountDeletionAppStoreSubscriptionsUrl)
		case "google":
			open(accountDeletionGooglePlaySubscriptionsUrl)
		case "stripe":
			if !self.current().build.opensCardPage() || self.current().manageState == SidecarComputeActionSending {
				return
			}
			setState(SidecarComputeActionSending)
			sidecarViewSend(self.sidecarView, &self.otherSends, self.source.managePage, func(url string, err error) {
				if err != nil || !sidecarComputeUrlOpens(url) {
					setState(SidecarComputeActionFailed)
					return
				}
				open(url)
			})
		}
	})
}

// -- the seats of a Team that has its plan

// Why no seat can be added, "" where one can.
func (self *sidecarTeamPlanState) addReason() string {
	billing := self.billing
	switch {
	case billing == nil || billing.seats == nil:
		return SidecarTeamReasonUnread
	case !billing.billed():
		return SidecarTeamReasonCheckout
	case billing.seats.fixed:
		return SidecarTeamReasonFixed
	case self.build.store():
		return self.billedReason()
	case billing.paymentDue:
		return SidecarTeamReasonPaymentDue
	case billing.sellsFurther():
		switch button := self.button(); {
		case button.reason == SidecarComputeReasonOwnStorage:
			return button.reason
		case button.offerId == "":
			return SidecarTeamReasonComingSoon
		}
		return SidecarTeamReasonCheckout
	}
	return ""
}

// Why no seat can be removed, "" where one can.
func (self *sidecarTeamPlanState) removeReason() string {
	billing := self.billing
	switch {
	case billing == nil || billing.seats == nil || !billing.on():
		return SidecarTeamReasonUnread
	case !billing.billed():
		return SidecarTeamReasonCheckout
	case billing.seats.fixed:
		return SidecarTeamReasonFixed
	case billing.sellsFurther():
		return self.billedReason()
	case billing.seats.next <= billing.seats.least:
		return SidecarTeamReasonLeast
	}
	return ""
}

// Asks what the team having seats in all would cost, which Change then has. It
// changes nothing. Seats must be between Seats.Least and Seats.Most.
func (self *SidecarTeamPlanViewController) AskSeats(seats int64) {
	self.do(func() {
		state := self.current()
		if state.change.step == SidecarTeamStepSending || state.billing == nil || state.billing.seats == nil {
			return
		}
		held := state.billing.seats
		reason := state.addReason()
		if seats < held.next {
			reason = state.removeReason()
		}
		if reason != "" || seats == held.next || seats < held.least || held.most < seats {
			return
		}
		self.setChange(sidecarTeamSeatChange{step: SidecarTeamStepChecking, seats: seats})
		sidecarViewAsk(self.sidecarView, &self.quoteAsks, func(ctx context.Context) (*sidecarTeamSeatQuote, error) {
			return self.source.quote(ctx, seats)
		}, func(quote *sidecarTeamSeatQuote, err error) {
			if err != nil {
				self.changeFailed(seats, err)
				return
			}
			self.setChange(sidecarTeamSeatChange{step: SidecarTeamStepConfirm, seats: seats, quote: quote})
		})
	})
}

func (self *SidecarTeamPlanViewController) setChange(change sidecarTeamSeatChange) {
	self.change(func(state *sidecarTeamPlanState) {
		state.change = change
	})
}

func (self *SidecarTeamPlanViewController) changeFailed(seats int64, err error) {
	change := sidecarTeamSeatChange{step: SidecarTeamStepFailed, seats: seats, err: sidecarTeamPlanErrorOf(err)}
	var refusal *sidecarTeamPlanError
	if errors.As(err, &refusal) {
		change.least = refusal.minSeats
	}
	self.setChange(change)
	// what is true now, before the next question
	self.reader.ask(false)
}

func (self *sidecarTeamSeatQuote) id() string {
	if self == nil {
		return ""
	}
	return fmt.Sprintf("%d|%d|%d|%d|%s|%d", self.FromSeats, self.FromNextSeats, self.Seats, self.AmountNow, self.Currency, self.ProrationTime)
}

// Makes the change that Change shows, with its QuoteId. For seats added it charges
// the card on file at once.
func (self *SidecarTeamPlanViewController) ConfirmSeats(quoteId string) {
	self.do(func() {
		change := self.current().change
		if change.step != SidecarTeamStepConfirm || change.quote.id() != quoteId {
			return
		}
		quote := change.quote
		if !self.holdSeats(quote) {
			return
		}
		self.setChange(sidecarTeamSeatChange{step: SidecarTeamStepSending, seats: quote.Seats, quote: quote})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.setSeats(ctx, quote)
		}, func(_ bool, err error) {
			if err != nil {
				self.changeFailed(quote.Seats, err)
				return
			}
			self.setChange(sidecarTeamSeatChange{step: SidecarTeamStepDone, seats: quote.Seats, quote: quote})
			self.reader.ask(false)
		})
	})
}

// Leaves a question or its result. A change that was sent goes on.
func (self *SidecarTeamPlanViewController) CancelSeats() {
	self.do(func() {
		if self.current().change.step == SidecarTeamStepSending {
			return
		}
		self.quoteAsks.drop()
		self.setChange(sidecarTeamSeatChange{step: SidecarTeamStepEdit})
	})
}

// -- the snapshot

// The snapshot now. Nothing here is long, so it is always whole.
func (self *SidecarTeamPlanViewController) GetSnapshot() *SidecarTeamPlanSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version)
}

func (self *sidecarTeamPlanState) snapshot(version int64) *SidecarTeamPlanSnapshot {
	button, purchase, change := self.button(), &self.purchase, &self.change
	snapshot := &SidecarTeamPlanSnapshot{
		Version:       version,
		Read:          self.read.snapshot(),
		Subscriptions: NewSidecarTeamPlanSubscriptionList(),
		Terms:         NewSidecarTeamPlanTermList(),
		Notes:         NewSidecarTeamPlanNoteList(),
		Button: &SidecarComputeButton{
			Act: button.act, State: button.state, Reason: button.reason, OfferId: button.offerId, NanoUsd: button.nanoUsd,
			StorePrice: button.storePrice, SignInFirst: button.signInFirst,
		},
		Purchase: &SidecarTeamPlanPurchase{
			PurchaseId: purchase.purchaseId, StateId: purchase.state, MoneyMoved: purchase.money, TermId: purchase.term, Seats: purchase.seats, Url: purchase.url,
		},
		Change:      &SidecarTeamSeatChange{StateId: change.step, Seats: change.seats, MinSeats: change.least},
		ByJwt:       self.byJwt.text(),
		ManageState: self.manageState,
		Handoffs:    NewSidecarComputeHandoffList(),
	}
	snapshot.Purchase.ErrorId, snapshot.Purchase.ErrorMessage = purchase.err.snapshot()
	snapshot.Change.ErrorId, snapshot.Change.ErrorMessage = change.err.snapshot()
	if quote := change.quote; quote != nil {
		snapshot.Change.QuoteId, snapshot.Change.FromSeats = quote.id(), quote.FromNextSeats
		snapshot.Change.AmountNow, snapshot.Change.Currency = quote.AmountNow, quote.Currency
		snapshot.Change.RenewMillis, snapshot.Change.TermId = quote.RenewTime.UnixMilli(), quote.Term
		snapshot.Change.StorageByteCount = self.billing.storageByteCount(quote.Seats)
	}
	for _, handoff := range self.handoffs {
		snapshot.Handoffs.Add(&SidecarComputeHandoff{
			HandoffId: handoff.handoffId, Kind: handoff.kind, ProductId: handoff.productId, AccountId: handoff.accountId, Url: handoff.url, ProofId: handoff.proofId,
		})
	}
	snapshot.BuySeats = self.buySeats()
	snapshot.BuySeatsLeast, snapshot.BuySeatsMost = self.buyRange()
	snapshot.Notes.addAll(self.notes()...)
	billing := self.billing
	if billing == nil {
		return snapshot
	}
	snapshot.Team, snapshot.PlanOn, snapshot.PaymentDue = billing.team, billing.on(), billing.paymentDue
	snapshot.SeatStorageByteCount, snapshot.StorageByteCount = billing.storageByteCount(1), billing.storageByteCount(snapshot.BuySeats)
	for _, subscription := range billing.subscriptions {
		snapshot.Subscriptions.Add(&SidecarTeamPlanSubscription{
			Market: self.build.marketShown(subscription.market), TermId: subscription.term, Seats: subscription.seats, NextSeats: subscription.nextSeats, Renews: subscription.renews,
			EndMillis: subscription.endMillis,
		})
	}
	self.addTerms(snapshot)
	if seats := billing.seats; seats != nil {
		snapshot.Seats = &SidecarTeamPlanSeats{
			Paid: seats.paid, Used: seats.used, Next: seats.next, WaitingCount: seats.waiting, Waiting: NewSidecarTeamSeatWaitingList(),
			NeededSeats: seats.needed(), AddReasonId: self.addReason(), RemoveReasonId: self.removeReason(), Least: seats.least, Most: seats.most,
			StorageByteCount: seats.storageByteCount,
		}
		for _, member := range seats.members {
			snapshot.Seats.Waiting.Add(&SidecarTeamSeatWaiting{MemberId: member.memberId, Email: member.email, WaitMillis: member.waitMillis})
		}
	}
	return snapshot
}

// The terms that can be bought here now, in the order they are shown.
func (self *sidecarTeamPlanState) addTerms(snapshot *SidecarTeamPlanSnapshot) {
	billing := self.billing
	further := billing.sellsFurther()
	if billing.billed() && (!further || self.build.store()) || self.build.market == "" || self.build.beta && self.build.store() {
		return
	}
	for _, term := range []string{SidecarTeamTermMonth, SidecarTeamTermYear} {
		row := &SidecarTeamPlanTerm{TermId: term, Chosen: term == self.term, FirstSeats: billing.firstSeats}
		if self.build.store() {
			offer := self.storeOffer(term)
			if offer == nil || self.storePrices[offer.productId] == "" {
				continue
			}
			row.StorePrice = self.storePrices[offer.productId]
		} else {
			offer := billing.webOffer(term)
			if offer == nil {
				continue
			}
			row.FirstSeatsNanoUsd, row.SeatNanoUsd = sidecarTeamNanoUsd(offer.firstSeatCents), sidecarTeamNanoUsd(offer.seatCents)
			if further {
				row.FirstSeats, row.FirstSeatsNanoUsd = 0, 0
			}
			row.NanoUsd = self.webNanoUsd(offer, self.buySeats())
		}
		snapshot.Terms.Add(row)
	}
}
