//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_change.go -- another monthly compute plan (DESIGN-COMPUTE 48.6,
// DESIGN-UI T7): the plan in force, the one that waits for the renewal, and what a
// person may do about both here. OpenChange reads it. AskChange asks for a plan from
// the next renewal, SendChange does what was asked, and nothing is charged by it. A
// plan that starts now, whose difference is charged at once, is T64's (OpenPlan).
//
// Until the renewal a change can be made again, or taken back by asking for the plan
// in force. Of two changes at once the service refuses one, since each says what the
// person saw the plan renew as.
//
// Each store changes its own plans, by its own rules:
//   - Google Play takes a change from the renewal from the app that it sold the plan
//     in: ReplacementMode.DEFERRED, and WITHOUT_PRORATION to take it back
//     (developer.android.com/google/play/billing/subscriptions).
//   - The App Store starts a larger plan at once and a smaller one at the renewal
//     (developer.apple.com/app-store/subscriptions). Its own page of the person's
//     subscriptions chooses the smaller one and takes it back.
//
// An app draws what the rows allow, has one line of words for each LineId, and
// decides nothing.

import (
	"context"
	"time"
)

// SidecarComputeChange.State. Keep these untyped so gomobile exports them on every
// app platform.
const (
	// the plan in force renews as itself
	SidecarComputeChangeRenews = "renews"
	// another plan starts at the renewal
	SidecarComputeChangeWaits = "waits"
	// nothing renews
	SidecarComputeChangeEnds = "ends"
)

// Where the plan is changed (SidecarComputeChange.WhereId).
const (
	SidecarComputeChangeHere = "here"
	// in the person's Apple subscriptions, which ManageRenewal opens. A larger plan can
	// be bought here too in the App Store's build (CanNow)
	SidecarComputeChangeInAppStore = "app_store"
	// in the app that Google Play sold it in
	SidecarComputeChangeInPlay = "google_play"
	// at its renewal's page in Google Play, since it renews no more: ManageRenewal
	SidecarComputeChangeInPlayPage = "google_play_page"
	// somewhere that a store's build doesn't name
	SidecarComputeChangeElsewhere = "elsewhere"
)

// What a change from the next renewal does (SidecarComputeChangeRow.AtRenewalId,
// SidecarComputeChangeAsk.Kind).
const (
	// another plan starts then
	SidecarComputeChangeToOther = "change"
	// the plan in force stays, and the change that waited is taken back
	SidecarComputeChangeKeep = "keep"
	// the plan in force was to end, and renews after all
	SidecarComputeChangeRenew = "renew"
)

// The one line of words of a question or of its answer (SidecarComputeChangeAsk.LineId).
// The first three are asked before the person sends it. The rest say what holds, and
// each has a _later form for a renewal that was already under way: it is still the old
// plan's, and the change holds from the one after it.
const (
	SidecarComputeChangeLineChange          = "change"
	SidecarComputeChangeLineChangeInstead   = "change_instead"
	SidecarComputeChangeLineKeep            = "keep"
	SidecarComputeChangeLineRenew           = "renew"
	SidecarComputeChangeLineChanged         = "changed"
	SidecarComputeChangeLineChangedLater    = "changed_later"
	SidecarComputeChangeLineKept            = "kept"
	SidecarComputeChangeLineKeptLater       = "kept_later"
	SidecarComputeChangeLineStoreHasIt      = "store_has_it"
	SidecarComputeChangeLineStoreAsksOthers = "store_asks_others"
)

// How a store charges for a change from the renewal (SidecarComputeHandoff.ReplaceMode),
// beside the modes of a plan that starts now. Neither charges anything at once.
const (
	// Play's DEFERRED: the plan in force stays until the renewal
	SidecarComputeReplaceAtRenewal = "at_renewal"
	// Play's WITHOUT_PRORATION: the plan in force stays, and so does its billing date
	SidecarComputeReplaceKeepDate = "keep_date"
)

// A plan as the page names it. Money is in nano-USD, except StorePrice, which is the
// store's own text and is shown in its place where it isn't "".
type SidecarComputeChangePlan struct {
	Plan           string `json:"plan"`
	Name           string `json:"name"`
	MonthNanoUsd   int64  `json:"month_nano_usd"`
	StorePrice     string `json:"store_price"`
	ComputeCredits int64  `json:"compute_credits"`
}

// One plan to choose. The buttons are CanNow and AtRenewalId, and with neither ReasonId
// says why.
type SidecarComputeChangeRow struct {
	Plan *SidecarComputeChangePlan `json:"plan"`
	// it is in force, or starts at the renewal
	Current bool `json:"current"`
	Next    bool `json:"next"`
	// OpenPlan works: it starts today, and at most NowNanoUsd is charged for what is
	// left of the month
	CanNow     bool  `json:"can_now"`
	NowNanoUsd int64 `json:"now_nano_usd"`
	// AskChange works, and what it does: SidecarComputeChangeToOther, Keep or Renew, ""
	// where it doesn't
	AtRenewalId string `json:"at_renewal_id"`
	// SidecarComputeReason*
	ReasonId string `json:"reason_id"`
}

type SidecarComputeChangeRowList struct {
	exportedList[*SidecarComputeChangeRow]
}

func NewSidecarComputeChangeRowList() *SidecarComputeChangeRowList {
	return &SidecarComputeChangeRowList{exportedList: *newExportedList[*SidecarComputeChangeRow]()}
}

// The change of the monthly plan as an app shows it. Never nil in a snapshot.
type SidecarComputeChange struct {
	// a compute plan is paid for, so T7 has the row that opens this
	Shows bool `json:"shows"`
	// from OpenChange to CloseChange
	Open bool `json:"open"`
	// SidecarComputeChange*, "" until it was read
	State string `json:"state"`
	// The plan in force, and when the month that was paid for ends. nil before it was
	// read
	Plan      *SidecarComputeChangePlan `json:"plan"`
	EndMillis int64                     `json:"end_millis"`
	// the plan that starts at the renewal, and when, nil and 0 for none
	Next       *SidecarComputeChangePlan `json:"next"`
	NextMillis int64                     `json:"next_millis"`
	// where it is changed (SidecarComputeChangeHere and the others)
	WhereId string `json:"where_id"`
	// ManageRenewal(ManageMarket) opens that place, "" for nothing to open
	ManageMarket string `json:"manage_market"`
	// Only the account's own sign-in changes it, and none is held here. AskChange asks
	// for it first (SidecarComputeHandoffAccountSignIn), and the question opens after
	// it: say why before the press
	AccountSignInFirst bool                         `json:"account_sign_in_first"`
	Rows               *SidecarComputeChangeRowList `json:"rows"`
	// never nil
	Ask *SidecarComputeChangeAsk `json:"ask"`
}

// The question to change the plan from the next renewal, and what came of it.
type SidecarComputeChangeAsk struct {
	// SidecarComputeChangeToOther, Keep or Renew, "" for no question, with nothing else
	// said
	Kind string `json:"kind"`
	// SendChange's, "" while there is nothing to send
	Revision string `json:"revision"`
	// what to say, with the plans and the time below
	LineId string `json:"line_id"`
	// the plan in force, the one that renews once this is sent, and the one that waited
	// and starts no more, nil for none
	From   *SidecarComputeChangePlan `json:"from"`
	To     *SidecarComputeChangePlan `json:"to"`
	Leaves *SidecarComputeChangePlan `json:"leaves"`
	// from when it holds: as it is expected before it is sent, and as the service said
	// after
	StartMillis int64 `json:"start_millis"`
	// SidecarComputeAction*, and why it failed (SidecarComputeError*).
	// SidecarComputeActionUnknown is an answer that was lost, or a change that a store has
	// and the service doesn't show: it turns into SidecarComputeActionDone by itself once
	// the service does
	State   string `json:"state"`
	ErrorId string `json:"error_id"`
}

// The change, as the snapshot is made from.
type sidecarComputeChangeState struct {
	// counts the questions, so that an answer finds its own
	askId int64
	open  bool
	// the plan asked for, "" for no question
	plan  string
	state string
	// the question as it was sent, with nothing said of what came of it
	sent      SidecarComputeChangeAsk
	errorId   string
	networkId string
	// from when it holds, once it was made
	startMillis int64
	store       sidecarComputeChangeStore

	// what was pressed and waits for the account's sign-in, "" for nothing
	wants string
	// the service wants a newer sign-in than the one held here
	signInAgain bool
}

// The change that a store was handed last, until it was heard of: a proof that comes
// meanwhile is the change's, and no payment's. plan is "" for none.
type sidecarComputeChangeStore struct {
	plan      string
	networkId string
	startTime time.Time
}

// A new question, or none.
func (self *sidecarComputeChangeState) clearAsk() {
	*self = sidecarComputeChangeState{open: self.open, askId: self.askId + 1, store: self.store, signInAgain: self.signInAgain}
}

// -- what the catalog says of it

// The plan that the next renewal is for, "" where nothing renews.
func (self *sidecarComputePeriod) renewsTier() string {
	switch {
	case self == nil || self.state == sidecarComputePeriodEnding || self.state == sidecarComputePeriodEnded:
		return ""
	case self.nextTier != "":
		return self.nextTier
	}
	return self.tier
}

// From when the plan that renews next holds.
func (self *sidecarComputePeriod) renewMillis() int64 {
	if self.nextTier != "" && 0 < self.nextStartMillis {
		return self.nextStartMillis
	}
	return self.endMillis
}

// Where the plan in force is changed, and what ManageRenewal opens for it.
func (self *sidecarComputeCatalog) changedWhere(build sidecarComputeBuild) (whereId string, manageMarket string) {
	paid := self.paid()
	switch market := sidecarComputeMarketOf(paid.market); {
	case market == sidecarComputeMarketApple:
		return SidecarComputeChangeInAppStore, market
	case market == sidecarComputeMarketGoogle && build.market != market:
		return SidecarComputeChangeInPlay, ""
	case market == sidecarComputeMarketGoogle && paid.state == sidecarComputePeriodEnding:
		return SidecarComputeChangeInPlayPage, market
	case build.sells(market):
		return SidecarComputeChangeHere, ""
	}
	return SidecarComputeChangeElsewhere, ""
}

// What a change to planId from the next renewal does here, "" and why where none can be
// made. A smaller plan, and the one in force, can be chosen also while none is sold.
func (self *sidecarComputeCatalog) atRenewal(build sidecarComputeBuild, planId string) (kind string, reason string) {
	plan, paid := self.plan(planId), self.paid()
	if plan == nil || plan.tier == "" || paid == nil {
		return "", SidecarComputeReasonNoPlan
	}
	current := self.plan(paid.tier)
	whereId, _ := self.changedWhere(build)
	switch {
	case !self.mayBuy:
		return "", SidecarComputeReasonMayNotBuy
	case plan.tier == paid.renewsTier():
		return "", SidecarComputeReasonCurrentPlan
	case build.beta:
		return "", SidecarComputeReasonBetaBuild
	case whereId != SidecarComputeChangeHere || build.store() && paid.state != "active":
		return "", SidecarComputeReasonNotSoldHere
	case current == nil || plan.monthNanoUsd == 0 || current.monthNanoUsd == 0:
		return "", SidecarComputeReasonNoPrice
	case current.monthNanoUsd < plan.monthNanoUsd && !self.salesOpen && self.notForSale == SidecarComputeReasonOwnStorage:
		return "", SidecarComputeReasonOwnStorage
	case current.monthNanoUsd < plan.monthNanoUsd && !self.salesOpen:
		return "", SidecarComputeReasonPlansClosed
	case build.store() && build.productId(self, plan) == "":
		return "", SidecarComputeReasonStoreMissing
	case plan.tier != paid.tier:
		return SidecarComputeChangeToOther, SidecarComputeReasonNone
	case paid.renewsTier() == "":
		return SidecarComputeChangeRenew, SidecarComputeReasonNone
	}
	return SidecarComputeChangeKeep, SidecarComputeReasonNone
}

// Everything the person agrees to with one press, as one value: the plan and its price,
// the plan in force, its month and what it renews as, and the network it is for.
func (self *sidecarComputeCatalog) changeOfferId(planId string, storePrice string) string {
	plan, paid := self.plan(planId), self.paid()
	if plan == nil || paid == nil {
		return ""
	}
	return sidecarDigestOf("change", self.networkId, self.networkPlan, self.mayBuy, *plan, *paid, storePrice)
}

// Which subscription of the store's account the change is made to, and how it is charged
// for, or why it can't be told.
func (self *sidecarComputeCatalog) changeReplacement(build sidecarComputeBuild, owned []sidecarComputeStoreOwned, planId string) (productId string, mode string, errorId string) {
	productId, _, errorId = self.replacement(build, owned, false)
	switch {
	case errorId != SidecarComputeErrorNone:
		return "", "", errorId
	case productId == "":
		return "", "", SidecarComputeErrorStoreOtherAccount
	case planId == self.paid().tier:
		// the plan in force itself, for which Play takes no DEFERRED
		return productId, SidecarComputeReplaceKeepDate, SidecarComputeErrorNone
	}
	return productId, SidecarComputeReplaceAtRenewal, SidecarComputeErrorNone
}

// -- what an app is shown

func (self *sidecarComputePlansState) changePlan(planId string) *SidecarComputeChangePlan {
	plan := self.catalog.plan(planId)
	if plan == nil {
		return nil
	}
	return &SidecarComputeChangePlan{
		Plan: plan.plan, Name: plan.name, MonthNanoUsd: plan.monthNanoUsd, StorePrice: self.changePrice(plan), ComputeCredits: plan.computeCredits,
	}
}

// The store's own price of plan where this build buys in one, "" where it isn't known.
func (self *sidecarComputePlansState) changePrice(plan *sidecarComputePlan) string {
	if productId := self.build.productId(self.catalog, plan); productId != "" {
		return self.storePrices[productId]
	}
	return ""
}

// As an app shows it, never nil.
func (self *sidecarComputePlansState) changeShown() *SidecarComputeChange {
	shown := &SidecarComputeChange{Open: self.planChange.open, Rows: NewSidecarComputeChangeRowList(), Ask: &SidecarComputeChangeAsk{}}
	if self.catalog == nil || self.catalog.paid() == nil {
		return shown
	}
	paid := self.catalog.paid()
	shown.Shows = true
	shown.Plan, shown.EndMillis = self.changePlan(paid.tier), paid.endMillis
	shown.WhereId, shown.ManageMarket = self.catalog.changedWhere(self.build)
	switch renews := paid.renewsTier(); renews {
	case "":
		shown.State = SidecarComputeChangeEnds
	case paid.tier:
		shown.State = SidecarComputeChangeRenews
	default:
		shown.State = SidecarComputeChangeWaits
		shown.Next, shown.NextMillis = self.changePlan(renews), paid.renewMillis()
	}
	shown.AccountSignInFirst = shown.WhereId == SidecarComputeChangeHere && (self.accountFirst() || self.planChange.signInAgain)
	for _, tier := range sidecarComputeTiers {
		row := &SidecarComputeChangeRow{Plan: self.changePlan(tier), Current: tier == paid.tier, Next: tier != paid.tier && tier == paid.renewsTier()}
		if row.Plan == nil {
			continue
		}
		if self.catalog.paidHere(self.build) != nil {
			row.CanNow = self.catalog.planReason(self.build, tier) == SidecarComputeReasonNone
		}
		if row.CanNow {
			row.NowNanoUsd = self.catalog.changeNanoUsd(self.build, tier)
		}
		if row.AtRenewalId, row.ReasonId = self.catalog.atRenewal(self.build, tier); row.CanNow {
			row.ReasonId = SidecarComputeReasonNone
		}
		shown.Rows.Add(row)
	}
	if self.planChange.plan != "" {
		shown.Ask = self.changeAsk()
	}
	return shown
}

func (self *sidecarComputePlansState) changeAsk() *SidecarComputeChangeAsk {
	change := &self.planChange
	if change.state == SidecarComputeActionSending || change.state == SidecarComputeActionDone || change.state == SidecarComputeActionUnknown {
		// what is read meanwhile may have the change in it already, and only the answer
		// says what came of it
		ask := change.sent
		ask.Revision, ask.State, ask.ErrorId = "", change.state, change.errorId
		if change.state == SidecarComputeActionSending {
			return &ask
		}
		ask.LineId = change.answerLine()
		if 0 < change.startMillis {
			ask.StartMillis = change.startMillis
		}
		return &ask
	}
	paid := self.catalog.paid()
	ask := &SidecarComputeChangeAsk{
		From: self.changePlan(paid.tier), To: self.changePlan(change.plan), StartMillis: paid.renewMillis(), State: change.state, ErrorId: change.errorId,
	}
	if waits := paid.renewsTier(); waits != "" && waits != paid.tier {
		ask.Leaves = self.changePlan(waits)
	}
	if ask.Kind, _ = self.catalog.atRenewal(self.build, change.plan); ask.Kind == "" {
		// it can't be asked for any more: why is said, or its row says it
		ask.Kind = SidecarComputeChangeToOther
		if ask.ErrorId == "" {
			ask.ErrorId = SidecarComputeErrorOfferChanged
		}
		ask.LineId = SidecarComputeChangeLineChange
		return ask
	}
	switch {
	case ask.Kind == SidecarComputeChangeKeep:
		ask.LineId = SidecarComputeChangeLineKeep
	case ask.Kind == SidecarComputeChangeRenew:
		ask.LineId = SidecarComputeChangeLineRenew
	case ask.Leaves != nil:
		ask.LineId = SidecarComputeChangeLineChangeInstead
	default:
		ask.LineId = SidecarComputeChangeLineChange
	}
	storePrice := self.changePrice(self.catalog.plan(change.plan))
	if self.purchase.running() || self.build.store() && storePrice == "" {
		// one sheet of a store opens at a time, and nothing is agreed to without its price
		return ask
	}
	ask.Revision = self.catalog.changeOfferId(change.plan, storePrice)
	return ask
}

// A renewal that was read before the change and one that it holds from are one, though a
// store may move its hour, or a month apart.
const sidecarComputeRenewalGapMillis = 7 * 24 * int64(time.Hour/time.Millisecond)

func (self *sidecarComputeChangeState) answerLine() string {
	kept := self.sent.Kind != SidecarComputeChangeToOther
	later := self.sent.StartMillis+sidecarComputeRenewalGapMillis < self.startMillis
	switch {
	case self.state == SidecarComputeActionUnknown && self.errorId == SidecarComputeErrorStorePending:
		return SidecarComputeChangeLineStoreAsksOthers
	case self.state == SidecarComputeActionUnknown && self.errorId == SidecarComputeErrorNone:
		return SidecarComputeChangeLineStoreHasIt
	case self.state == SidecarComputeActionUnknown:
		return self.sent.LineId
	case kept && later:
		return SidecarComputeChangeLineKeptLater
	case kept:
		return SidecarComputeChangeLineKept
	case later:
		return SidecarComputeChangeLineChangedLater
	}
	return SidecarComputeChangeLineChanged
}

// -- what a person does

// Shows the change of the monthly plan and reads the plans, for the person who opened it.
func (self *SidecarComputePlansViewController) OpenChange() {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			state.planChange.open = true
			if state.planChange.state != SidecarComputeActionSending {
				state.planChange.clearAsk()
			}
		})
		self.readStore(false)
		self.refresh(true)
	})
}

// Takes it off the screen. What was sent goes on.
func (self *SidecarComputePlansViewController) CloseChange() {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			state.planChange.open = false
			if state.planChange.state != SidecarComputeActionSending {
				state.planChange.clearAsk()
			}
		})
	})
}

// Asks to have plan (a SidecarComputeChangePlan's) from the next renewal, and with "" takes
// the question back. Nothing where its row says that it can't be.
func (self *SidecarComputePlansViewController) AskChange(plan string) {
	self.do(func() { self.askChange(plan) })
}

func (self *SidecarComputePlansViewController) askChange(plan string) {
	state := self.current()
	if !state.planChange.open || state.planChange.state == SidecarComputeActionSending || state.catalog == nil {
		return
	}
	if plan != "" {
		if kind, _ := state.catalog.atRenewal(state.build, plan); kind == "" {
			return
		}
		if state.changeShown().AccountSignInFirst && (state.planChange.signInAgain || !self.source.holdsAccountSignIn()) {
			self.change(func(state *sidecarComputePlansState) {
				state.planChange.clearAsk()
				state.planChange.wants = plan
				// one sign-in is for one thing
				state.paygo.wants = ""
				if state.purchase.state == SidecarComputePurchaseAccountSignIn {
					state.clearPurchase()
				}
			})
			self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffAccountSignIn})
			return
		}
	}
	self.change(func(state *sidecarComputePlansState) {
		state.planChange.clearAsk()
		state.planChange.plan = plan
		state.planChange.networkId = state.catalog.networkId
	})
}

// How the account's sign-in went that AskChange asked for: the question opens after it.
func (self *SidecarComputePlansViewController) changeAccountDone(done bool) {
	wants := self.current().planChange.wants
	if wants == "" {
		return
	}
	self.change(func(state *sidecarComputePlansState) {
		state.planChange.wants = ""
		if done {
			state.planChange.signInAgain = false
		}
	})
	if done {
		self.askChange(wants)
		// as the account now, which may say more
		self.refresh(false)
	}
}

// Does what the open question asks, once the person confirmed what they saw
// (SidecarComputeChangeAsk.Revision). It charges nothing.
func (self *SidecarComputePlansViewController) SendChange(revision string) {
	self.do(func() {
		state := self.current()
		if state.catalog == nil || state.catalog.paid() == nil || state.planChange.plan == "" {
			return
		}
		ask := state.changeAsk()
		if ask.State == SidecarComputeActionSending || ask.State == SidecarComputeActionDone || ask.State == SidecarComputeActionUnknown {
			return
		}
		askId, plan, shown := state.planChange.askId, state.planChange.plan, state.catalog
		switch {
		case ask.Revision == "" || ask.Revision != revision:
			// the question has what holds now
			self.changeAnswered(askId, SidecarComputeActionFailed, SidecarComputeErrorOfferChanged)
			return
		case state.guest == SidecarComputeGuestYes:
			self.changeAnswered(askId, SidecarComputeActionFailed, SidecarComputeErrorGuest)
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			state.planChange.sent = *ask
			state.planChange.state, state.planChange.errorId = SidecarComputeActionSending, ""
		})
		if state.build.store() {
			self.changeWaits = askId
			self.readStore(true)
			return
		}
		sidecarViewSend(self.sidecarView, &self.otherSends, func(ctx context.Context) (int64, error) {
			return self.source.changeAtRenewal(ctx, shown, plan)
		}, func(startMillis int64, err error) {
			switch errorId, refused := sidecarComputeActErrorOf(err); {
			case err == nil:
				self.change(func(state *sidecarComputePlansState) {
					if state.planChange.askId == askId {
						state.planChange.startMillis = startMillis
					}
				})
				self.changeAnswered(askId, SidecarComputeActionDone, "")
			case refused:
				self.changeAnswered(askId, SidecarComputeActionFailed, errorId)
				if errorId == SidecarComputeErrorSignInAgain {
					// the next AskChange asks for one
					self.change(func(state *sidecarComputePlansState) {
						state.planChange.signInAgain = true
					})
				}
			default:
				// what is read next says whether it was made
				self.changeAnswered(askId, SidecarComputeActionUnknown, SidecarComputeErrorUnanswered)
			}
			self.refresh(false)
		})
	})
}

func (self *SidecarComputePlansViewController) changeAnswered(askId int64, askState string, errorId string) {
	self.change(func(state *sidecarComputePlansState) {
		if state.planChange.askId == askId {
			state.planChange.state, state.planChange.errorId = askState, errorId
			if askState != SidecarComputeActionUnknown {
				state.planChange.store = sidecarComputeChangeStore{}
			}
		}
	})
}

// What was read may show a change whose answer was lost, or that a store has.
func (self *SidecarComputePlansViewController) changeRead() {
	state := self.current()
	change := &state.planChange
	if change.plan == "" || state.catalog == nil {
		return
	}
	if change.networkId != state.catalog.networkId {
		// one kept from another network's sign-in
		self.change(func(state *sidecarComputePlansState) {
			state.planChange.clearAsk()
		})
		return
	}
	paid := state.catalog.paid()
	handed := change.state == SidecarComputeActionSending && change.store.plan == change.plan
	if change.state != SidecarComputeActionUnknown && !handed || paid.renewsTier() != change.plan {
		return
	}
	startMillis := paid.renewMillis()
	self.change(func(state *sidecarComputePlansState) {
		state.planChange.startMillis = startMillis
	})
	self.changeAnswered(change.askId, SidecarComputeActionDone, "")
}

// -- a change that Google Play makes

// The store answered what it sells and what the account has: the service's answer is
// read once more, the last thing before the store's sheet opens.
func (self *SidecarComputePlansViewController) changeStoreRead(store *sidecarComputeStoreRead, read bool) {
	askId, state := self.changeWaits, self.current()
	self.changeWaits = 0
	if askId == 0 || state.planChange.askId != askId || state.planChange.state != SidecarComputeActionSending {
		return
	}
	if !read {
		self.changeAnswered(askId, SidecarComputeActionFailed, SidecarComputeErrorStore)
		return
	}
	plan, revision := state.planChange.plan, state.planChange.sent.Revision
	sidecarViewAsk(self.sidecarView, &self.changeAsks, self.source.tiers, func(catalog *sidecarComputeCatalog, err error) {
		if self.current().planChange.askId != askId {
			return
		}
		if err != nil {
			errorId, _ := sidecarComputeActErrorOf(err)
			self.changeAnswered(askId, SidecarComputeActionFailed, errorId)
			return
		}
		self.setCatalog(catalog.readable())
		state := self.current()
		if state.planChange.askId != askId {
			return
		}
		kind, _ := state.catalog.atRenewal(state.build, plan)
		if kind == "" || state.catalog.changeOfferId(plan, state.changePrice(state.catalog.plan(plan))) != revision {
			self.changeAnswered(askId, SidecarComputeActionFailed, SidecarComputeErrorOfferChanged)
			return
		}
		replaceProductId, replaceMode, errorId := state.catalog.changeReplacement(state.build, store.owned, plan)
		if errorId != SidecarComputeErrorNone {
			self.changeAnswered(askId, SidecarComputeActionFailed, errorId)
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			state.planChange.store = sidecarComputeChangeStore{plan: plan, networkId: state.catalog.networkId, startTime: time.Now()}
		})
		self.changeHandoffId = self.handOff(sidecarComputeHandoff{
			kind: SidecarComputeHandoffBuyInStore, productId: state.build.productId(state.catalog, state.catalog.plan(plan)), accountId: state.catalog.networkId,
			replaceProductId: replaceProductId, replaceMode: replaceMode,
		})
	})
}

// Whether the store's sheet was the change's, and how it went.
func (self *SidecarComputePlansViewController) changeStoreDone(handoffId int64, outcome string) bool {
	if handoffId == 0 || handoffId != self.changeHandoffId {
		return false
	}
	change := self.current().planChange
	if change.state != SidecarComputeActionSending || change.store.plan == "" {
		// its proof came first
		return true
	}
	switch outcome {
	case SidecarComputeOutcomeCancelled:
		self.changeAnswered(change.askId, SidecarComputeActionNone, "")
	case SidecarComputeOutcomeFailed:
		self.changeAnswered(change.askId, SidecarComputeActionFailed, SidecarComputeErrorStore)
	case SidecarComputeOutcomePending:
		self.changeAnswered(change.askId, SidecarComputeActionUnknown, SidecarComputeErrorStorePending)
	case SidecarComputeOutcomeDone:
		self.changeAnswered(change.askId, SidecarComputeActionUnknown, "")
		self.changeLook(0)
	default:
		self.changeAnswered(change.askId, SidecarComputeActionUnknown, SidecarComputeErrorUnanswered)
		self.changeLook(0)
	}
	return true
}

// Whether a proof that the app hands over is the change's, which a store has or had last.
func (self *sidecarComputePlansState) changeProof(settings *sidecarComputePlansSettings) bool {
	return self.planChange.store.plan != "" && !self.purchase.running() && time.Since(self.planChange.store.startTime) < settings.SavedPaymentAge
}

// The change's proof was reported, which the service has now, or refused.
func (self *SidecarComputePlansViewController) changeReported(errorId string) {
	change := self.current().planChange
	switch asked := change.plan != "" && change.plan == change.store.plan; {
	case asked && errorId != SidecarComputeErrorNone:
		self.changeAnswered(change.askId, SidecarComputeActionFailed, errorId)
		return
	case asked && change.state == SidecarComputeActionSending:
		self.changeAnswered(change.askId, SidecarComputeActionUnknown, "")
	}
	self.change(func(state *sidecarComputePlansState) {
		state.planChange.store = sidecarComputeChangeStore{}
	})
	self.changeLook(0)
}

// How often the service is asked for a change that a store has. After that it shows with
// the next read.
const sidecarComputeChangeLookMaxCount = 8

func (self *SidecarComputePlansViewController) changeLook(attempt int) {
	if self.current().planChange.state != SidecarComputeActionUnknown || sidecarComputeChangeLookMaxCount <= attempt {
		return
	}
	self.refresh(false)
	sidecarViewAsk(self.sidecarView, &self.changeAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Duration(PurchaseReportBackoffMillis(int32(attempt)))*time.Millisecond)
	}, func(waited bool, err error) {
		if err == nil {
			self.changeLook(attempt + 1)
		}
	})
}

// -- what is kept over a restart

// A change that a store has, so its proof isn't taken for a payment after a restart.
type sidecarComputeSavedChange struct {
	NetworkId   string `json:"network_id"`
	StoreMillis int64  `json:"store_millis"`
	Plan        string `json:"plan"`
}

func (self *sidecarComputePlansState) savedChange() *sidecarComputeSavedChange {
	store := &self.planChange.store
	if store.plan == "" {
		return nil
	}
	return &sidecarComputeSavedChange{NetworkId: store.networkId, StoreMillis: store.startTime.UnixMilli(), Plan: store.plan}
}

func (self *SidecarComputePlansViewController) restoreChange(saved *sidecarComputeSavedChange) {
	if saved == nil || saved.Plan == "" || self.current().planChange.store.plan != "" {
		return
	}
	now := time.Now()
	// a clock set back counts from now
	age := max(0, now.Sub(time.UnixMilli(saved.StoreMillis)))
	self.change(func(state *sidecarComputePlansState) {
		state.planChange.store = sidecarComputeChangeStore{plan: saved.Plan, networkId: saved.NetworkId, startTime: now.Add(-age)}
	})
}

// -- the service

// POST /compute/checkout for a plan from the next renewal: it opens no page and charges
// nothing.
type sidecarComputeChangeAnswer struct {
	Changed bool   `json:"changed"`
	Url     string `json:"url"`
	StartMs int64  `json:"start_ms"`
}

func (self *sidecarComputePlansApiSource) changeAtRenewal(ctx context.Context, shown *sidecarComputeCatalog, plan string) (int64, error) {
	// what is true now, against what the person saw
	now, err := self.tiers(ctx)
	if err != nil {
		return 0, sidecarComputeApiActError(err, false)
	}
	if !now.mayBuy {
		return 0, &sidecarComputeActError{id: SidecarComputeErrorMayNotBuy, refused: true}
	}
	body := map[string]any{"at_renewal": true}
	for i, tier := range sidecarComputeTiers {
		if tier == plan {
			body["tier"] = i + 1
		}
		if tier == now.paid().renewsTier() {
			body["renews_tier"] = i + 1
		}
	}
	if offerId := now.changeOfferId(plan, ""); offerId == "" || offerId != shown.changeOfferId(plan, "") || body["tier"] == nil {
		return 0, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	}
	byJwt := self.buyer(now)
	if byJwt == "" {
		return 0, errSidecarComputeAccountSignIn
	}
	answer := &sidecarComputeChangeAnswer{}
	if err := self.postAs(ctx, byJwt, "/compute/checkout", body, answer); err != nil {
		return 0, sidecarComputeApiActError(err, true)
	}
	if !answer.Changed || answer.Url != "" || answer.StartMs <= 0 {
		return 0, sidecarComputeApiActError(errSidecarComputeAnswer, true)
	}
	return answer.StartMs, nil
}
