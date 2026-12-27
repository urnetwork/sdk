//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_paygo.go -- pay as you go (DESIGN-COMPUTE 48.9, DESIGN-UI T7):
// whether credit is added by itself, with which limits, and what a person may do
// about it here. OpenPaygo reads it, AskPaygo asks to turn it on, with the limits,
// or off, and SendPaygo does what was asked. On opens the card company's page, and
// it is on once the service says so, never before. Off holds with the answer.
//
// An app draws what CanTurnOn, CanTurnOff, WebId and CanOpenBilling allow and
// nothing else. The change takes the account's own sign-in, which a press asks for
// where none is held here (sidecar_compute_account_sign_in.go). What each build may do
// is in sidecarComputeBuild.paygo alone.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// SidecarComputePaygo.State. Keep these untyped so gomobile exports them on every
// app platform.
const (
	SidecarComputePaygoOn  = "on"
	SidecarComputePaygoOff = "off"
	// an invoice wasn't paid, and nothing is added until it is
	SidecarComputePaygoSuspended = "suspended"
)

// The limits (SetPaygoLimit, SidecarComputePaygoAsk.LimitId).
const (
	// credit is added below this balance
	SidecarComputePaygoThreshold = "threshold"
	// the card is billed once this much was added, and at the month's end
	SidecarComputePaygoBillAt = "bill_at"
	// the most that is added in a month
	SidecarComputePaygoCap = "cap"
)

// Why a limit isn't taken (SidecarComputePaygoAsk.LimitReasonId).
const (
	// it is no amount above $0
	SidecarComputePaygoLimitAmount = "amount"
	// it is above LimitNanoUsd
	SidecarComputePaygoLimitMax = "max"
	// it is no multiple of LimitNanoUsd
	SidecarComputePaygoLimitStep = "step"
	// it is less than LimitNanoUsd, which was added this month
	SidecarComputePaygoLimitAdded = "added"
	// it is above LimitNanoUsd, the most until a first invoice is paid
	SidecarComputePaygoLimitFirst = "first_invoice"
)

// Why the setup finished last on the card company's page isn't used
// (SidecarComputePaygo.SetupRefusedId, SidecarComputePaygoAsk.ErrorId).
const (
	// the settings or the plan changed after its page was opened
	SidecarComputePaygoSetupChanged = "paygo_setup_changed"
	// its card can't be billed
	SidecarComputePaygoSetupCard = "paygo_setup_card"
)

// Where else pay as you go is set (SidecarComputePaygo.WebId): ur.io's page of the
// compute balance, which OpenPaygoWeb opens.
const (
	SidecarComputeWebCompute    = "compute"
	SidecarComputeWebComputeUrl = "https://ur.io/app/account/compute"
)

// SidecarComputePaygoAsk.State, beside SidecarComputeAction*: the card company's
// page opened, and what is done there counts once the service says so.
const SidecarComputeActionOpened = "opened"

// What waits for the account's sign-in, beside SidecarComputePaygoOn and
// SidecarComputePaygoOff: the card company's page.
const sidecarComputePaygoBilling = "billing"

// Pay as you go as an app shows it. Money is in nano-USD.
type SidecarComputePaygo struct {
	// T7's row opens it while it is off too. A store's build has nothing to say or
	// do there then, and shows no row
	ShowsOff bool `json:"shows_off"`
	// how it works, what a block costs and the three limits may show. In a store's
	// build they don't: what was added this month, and its most, are all it says
	ShowsTerms bool `json:"shows_terms"`
	// from OpenPaygo to ClosePaygo
	Open bool              `json:"open"`
	Read *SidecarReadState `json:"read"`
	// SidecarComputePaygo*, "" until it was read
	State string `json:"state"`
	// what is added at once, 0 where that isn't said (a store's build), and what was
	// added this month
	BlockNanoUsd     int64 `json:"block_nano_usd"`
	AddedNanoUsd     int64 `json:"added_nano_usd"`
	ThresholdNanoUsd int64 `json:"threshold_nano_usd"`
	BillAtNanoUsd    int64 `json:"bill_at_nano_usd"`
	CapNanoUsd       int64 `json:"cap_nano_usd"`

	// AskPaygo("on") works: to turn it on, or to change the limits while it is on
	CanTurnOn bool `json:"can_turn_on"`
	// AskPaygo("off") works
	CanTurnOff bool `json:"can_turn_off"`
	// Only the account's own sign-in changes it, and none is held here, or a newer one
	// is wanted. AskPaygo and OpenBilling then ask for it first
	// (SidecarComputeHandoffAccountSignIn), and what was asked opens after it: say why
	// before the press. Whether the person may is known only then
	AccountSignInFirst bool `json:"account_sign_in_first"`
	// where else it is set (SidecarComputeWeb*), "" for nowhere to name
	WebId string `json:"web_id"`
	// why nothing can be changed, SidecarComputeErrorMayNotBuy or
	// SidecarComputeErrorSalesClosed, "" for no such reason
	ReasonId string `json:"reason_id"`
	// the setup finished last on the card company's page isn't used, and never
	// will be: SidecarComputePaygoSetup*, "" for no such setup. Said only where it
	// can be set up again, here or on ur.io
	SetupRefusedId string `json:"setup_refused_id"`
	// OpenBilling works: the card company's page of the invoices, the card and the
	// plans it pays
	CanOpenBilling bool `json:"can_open_billing"`
	// how opening that page or ur.io's went, SidecarComputeAction*
	PageState   string `json:"page_state"`
	PageErrorId string `json:"page_error_id"`

	// never nil
	Ask *SidecarComputePaygoAsk `json:"ask"`
}

// The question to turn it on or off, and what came of it.
type SidecarComputePaygoAsk struct {
	// SidecarComputePaygoOn or SidecarComputePaygoOff, "" for no question, with
	// nothing else said
	Kind string `json:"kind"`
	// SendPaygo's, "" while there is nothing to send: a limit isn't taken, or
	// nothing would change
	Revision string `json:"revision"`
	// the limits in dollars as the person typed them last (SetPaygoLimit), at first
	// as they are. An app fills its fields from them once, whenever it makes them
	// anew, and not while the person types: so what a form shows is always what
	// SendPaygo sends
	ThresholdText string `json:"threshold_text"`
	BillAtText    string `json:"bill_at_text"`
	CapText       string `json:"cap_text"`
	// the limits as they were understood, 0 for none
	ThresholdNanoUsd int64 `json:"threshold_nano_usd"`
	BillAtNanoUsd    int64 `json:"bill_at_nano_usd"`
	CapNanoUsd       int64 `json:"cap_nano_usd"`
	// the first limit that isn't taken, why, and the amount that the reason is about
	LimitId       string `json:"limit_id"`
	LimitReasonId string `json:"limit_reason_id"`
	LimitNanoUsd  int64  `json:"limit_nano_usd"`
	// SidecarComputeAction*, SidecarComputeActionOpened after "on" and
	// SidecarComputeActionUnknown after "off", and why it failed
	State   string `json:"state"`
	ErrorId string `json:"error_id"`
}

// What a build may do about pay as you go: turn it on, turn it off, and where else
// it is set. The one place that says it.
//
// The service takes the change from ur.io's page, and from an app where
// paygoInApps is set; an app of ours names that page where it isn't. No setting
// lets a store's build turn it on or name a place for it. Off sells nothing.
func (self sidecarComputeBuild) paygo() (turnsOn bool, turnsOff bool, webId string) {
	switch {
	case self.page:
		return true, true, ""
	case self.direct && self.paygoInApps:
		return true, true, ""
	case self.direct:
		return false, false, SidecarComputeWebCompute
	case self.store():
		return false, self.paygoInApps && self.storePaygo == sidecarComputeStorePaygoStateAndOff, ""
	}
	return false, false, ""
}

type sidecarComputePaygoLimits struct {
	thresholdNanoUsd int64
	billAtNanoUsd    int64
	capNanoUsd       int64
}

func (self sidecarComputePaygoLimits) texts() sidecarComputePaygoTexts {
	return sidecarComputePaygoTexts{
		threshold: sidecarComputeDollarText(self.thresholdNanoUsd),
		billAt:    sidecarComputeDollarText(self.billAtNanoUsd),
		cap:       sidecarComputeDollarText(self.capNanoUsd),
	}
}

// The limits as a form has them.
type sidecarComputePaygoTexts struct {
	threshold string
	billAt    string
	cap       string
}

// GET /compute/paygo's answer to a person. Immutable.
type sidecarComputePaygoMeter struct {
	state              string
	limits             sidecarComputePaygoLimits
	blockNanoUsd       int64
	addedNanoUsd       int64
	firstPaid          bool
	mayManage          bool
	salesOpen          bool
	firstBillAtNanoUsd int64
	// 0 for none
	thresholdMaxNanoUsd int64
	// SidecarComputePaygoSetup*, "" for none
	setupRefusedId string
	// the account's own sign-in, which alone is told whether it may manage this, was
	// not held here when it was read
	accountFirst bool
}

// The first of limits that the service would refuse, by its own rules, "" when it
// takes them.
func (self *sidecarComputePaygoMeter) refuses(limits sidecarComputePaygoLimits) (limitId string, reasonId string, nanoUsd int64) {
	block := self.blockNanoUsd
	switch {
	case limits.thresholdNanoUsd <= 0:
		return SidecarComputePaygoThreshold, SidecarComputePaygoLimitAmount, 0
	case 0 < self.thresholdMaxNanoUsd && self.thresholdMaxNanoUsd < limits.thresholdNanoUsd:
		return SidecarComputePaygoThreshold, SidecarComputePaygoLimitMax, self.thresholdMaxNanoUsd
	case limits.billAtNanoUsd <= 0:
		return SidecarComputePaygoBillAt, SidecarComputePaygoLimitAmount, 0
	case limits.billAtNanoUsd%block != 0:
		return SidecarComputePaygoBillAt, SidecarComputePaygoLimitStep, block
	case !self.firstPaid && self.firstBillAtNanoUsd < limits.billAtNanoUsd:
		return SidecarComputePaygoBillAt, SidecarComputePaygoLimitFirst, self.firstBillAtNanoUsd
	case limits.capNanoUsd <= 0:
		return SidecarComputePaygoCap, SidecarComputePaygoLimitAmount, 0
	case limits.capNanoUsd%block != 0:
		return SidecarComputePaygoCap, SidecarComputePaygoLimitStep, block
	case limits.capNanoUsd < self.addedNanoUsd:
		return SidecarComputePaygoCap, SidecarComputePaygoLimitAdded, self.addedNanoUsd
	}
	return "", "", 0
}

// Pay as you go, as the snapshot is made from.
type sidecarComputePaygoState struct {
	// counts the questions, so that an answer finds its own
	askId int64
	open  bool
	read  sidecarRead
	meter *sidecarComputePaygoMeter

	pageState   string
	pageErrorId string

	// what was pressed and waits for the account's sign-in: a kind, or
	// sidecarComputePaygoBilling, "" for nothing
	wants string
	// the service wants a newer sign-in than the one held here
	signInAgain bool

	// the question
	kind   string
	begun  sidecarComputePaygoLimits
	limits sidecarComputePaygoLimits
	// limits as they were typed
	texts sidecarComputePaygoTexts
	state string
	// the question as it was sent, while its answer is awaited
	sent    SidecarComputePaygoAsk
	errorId string
}

func (self *sidecarComputePaygoState) clearAsk() {
	self.askId += 1
	self.wants = ""
	self.kind, self.state, self.errorId = "", SidecarComputeActionNone, ""
	self.begun, self.limits, self.sent = sidecarComputePaygoLimits{}, sidecarComputePaygoLimits{}, SidecarComputePaygoAsk{}
	self.texts = sidecarComputePaygoTexts{}
}

// As an app shows it, never nil.
func (self *sidecarComputePlansState) paygoShown() *SidecarComputePaygo {
	paygo := &self.paygo
	shown := &SidecarComputePaygo{
		ShowsOff: self.build.direct, ShowsTerms: self.build.direct, Open: paygo.open, Read: paygo.read.snapshot(), PageState: paygo.pageState, PageErrorId: paygo.pageErrorId, Ask: &SidecarComputePaygoAsk{},
	}
	meter := paygo.meter
	if meter == nil || !self.build.showsPaygo() {
		return shown
	}
	shown.State, shown.BlockNanoUsd, shown.AddedNanoUsd = meter.state, meter.blockNanoUsd, meter.addedNanoUsd
	shown.ThresholdNanoUsd, shown.BillAtNanoUsd, shown.CapNanoUsd = meter.limits.thresholdNanoUsd, meter.limits.billAtNanoUsd, meter.limits.capNanoUsd
	if !self.build.namesPaygoBlock() {
		shown.BlockNanoUsd = 0
	}
	turnsOn, turnsOff, webId := self.build.paygo()
	// turning it off takes the sign-in from a store's build too
	shown.AccountSignInFirst = !self.build.page && (turnsOn || turnsOff) && (meter.accountFirst || paygo.signInAgain)
	if shown.AccountSignInFirst && meter.accountFirst {
		shown.CanTurnOn = turnsOn && meter.state != SidecarComputePaygoSuspended
		shown.CanTurnOff = turnsOff && meter.state != SidecarComputePaygoOff
		shown.CanOpenBilling = self.build.opensCardPage()
		return shown
	}
	// off is for one who pays already, so it doesn't ask whether anything is sold
	turnsOn = turnsOn || webId != ""
	switch {
	case !turnsOn && !turnsOff:
	case !meter.mayManage:
		shown.ReasonId = SidecarComputeErrorMayNotBuy
	case turnsOn && !meter.salesOpen && meter.state != SidecarComputePaygoSuspended:
		shown.ReasonId = SidecarComputeErrorSalesClosed
	}
	if meter.mayManage {
		on, off := meter.salesOpen && meter.state != SidecarComputePaygoSuspended, meter.state != SidecarComputePaygoOff
		if webId == "" {
			shown.CanTurnOn, shown.CanTurnOff = turnsOn && on, turnsOff && off
		} else if on || off {
			shown.WebId = webId
		}
		if shown.CanTurnOn || shown.WebId != "" {
			shown.SetupRefusedId = meter.setupRefusedId
		}
		shown.CanOpenBilling = self.build.opensCardPage()
	}
	if paygo.kind != "" {
		shown.Ask = paygo.ask(meter)
	}
	return shown
}

func (self *sidecarComputePaygoState) ask(meter *sidecarComputePaygoMeter) *SidecarComputePaygoAsk {
	if self.state == SidecarComputeActionSending {
		// what is read meanwhile may have the change in it already, and only the
		// answer says what came of it
		sent := self.sent
		return &sent
	}
	ask := &SidecarComputePaygoAsk{Kind: self.kind, State: self.state, ErrorId: self.errorId}
	if self.kind == SidecarComputePaygoOff {
		if self.state != SidecarComputeActionDone && meter.state != SidecarComputePaygoOff {
			ask.Revision = sidecarDigestOf("paygo", self.kind)
		}
		return ask
	}
	ask.ThresholdText, ask.BillAtText, ask.CapText = self.texts.threshold, self.texts.billAt, self.texts.cap
	ask.ThresholdNanoUsd, ask.BillAtNanoUsd, ask.CapNanoUsd = self.limits.thresholdNanoUsd, self.limits.billAtNanoUsd, self.limits.capNanoUsd
	if self.state == SidecarComputeActionDone {
		return ask
	}
	ask.LimitId, ask.LimitReasonId, ask.LimitNanoUsd = meter.refuses(self.limits)
	same := meter.state == SidecarComputePaygoOn && meter.limits == self.limits
	if ask.LimitId == "" && !same && meter.salesOpen && meter.state != SidecarComputePaygoSuspended {
		ask.Revision = sidecarDigestOf("paygo", self.kind, self.limits.thresholdNanoUsd, self.limits.billAtNanoUsd, self.limits.capNanoUsd, meter.blockNanoUsd)
	}
	return ask
}

// Shows pay as you go and reads it, for the person who opened it.
func (self *SidecarComputePlansViewController) OpenPaygo() {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			state.paygo.open = true
			state.paygo.clearAsk()
			state.paygo.pageState, state.paygo.pageErrorId = SidecarComputeActionNone, ""
		})
		self.paygo.ask(true)
	})
}

// Takes it off the screen. What was sent goes on.
func (self *SidecarComputePlansViewController) ClosePaygo() {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			state.paygo.open = false
			state.paygo.clearAsk()
			state.paygo.pageState, state.paygo.pageErrorId = SidecarComputeActionNone, ""
		})
	})
}

// Asks to turn it on or to change its limits (SidecarComputePaygoOn), or to turn
// it off (SidecarComputePaygoOff), and with "" takes the question back. Nothing
// where the snapshot says that it can't be.
func (self *SidecarComputePlansViewController) AskPaygo(kind string) {
	self.do(func() { self.askPaygo(kind) })
}

func (self *SidecarComputePlansViewController) askPaygo(kind string) {
	shown := self.current().paygoShown()
	if !shown.Open || shown.Ask.State == SidecarComputeActionSending ||
		kind != "" && (kind != SidecarComputePaygoOn || !shown.CanTurnOn) && (kind != SidecarComputePaygoOff || !shown.CanTurnOff) {
		return
	}
	if kind != "" && shown.AccountSignInFirst {
		self.askPaygoAccount(kind)
		return
	}
	self.change(func(state *sidecarComputePlansState) {
		state.paygo.clearAsk()
		if kind == "" {
			return
		}
		state.paygo.kind = kind
		if kind == SidecarComputePaygoOn {
			state.paygo.begun = state.paygo.meter.limits
			state.paygo.limits = state.paygo.begun
			state.paygo.texts = state.paygo.begun.texts()
		}
	})
}

// A limit (SidecarComputePaygoThreshold and the others) as the person typed it, in
// dollars.
func (self *SidecarComputePlansViewController) SetPaygoLimit(limitId string, text string) {
	self.do(func() {
		paygo := &self.current().paygo
		if paygo.kind != SidecarComputePaygoOn || paygo.state == SidecarComputeActionSending || paygo.state == SidecarComputeActionDone {
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			paygo := &state.paygo
			var begun int64
			var limit *int64
			var typed *string
			switch limitId {
			case SidecarComputePaygoThreshold:
				begun, limit, typed = paygo.begun.thresholdNanoUsd, &paygo.limits.thresholdNanoUsd, &paygo.texts.threshold
			case SidecarComputePaygoBillAt:
				begun, limit, typed = paygo.begun.billAtNanoUsd, &paygo.limits.billAtNanoUsd, &paygo.texts.billAt
			case SidecarComputePaygoCap:
				begun, limit, typed = paygo.begun.capNanoUsd, &paygo.limits.capNanoUsd, &paygo.texts.cap
			default:
				return
			}
			*typed = text
			nanoUsd := sidecarComputeDollarsOf(text)
			if text == sidecarComputeDollarText(begun) {
				// with all the digits it had
				nanoUsd = begun
			}
			if *limit != nanoUsd {
				*limit = nanoUsd
				// what came of the limits of before
				paygo.state, paygo.errorId = SidecarComputeActionNone, ""
			}
		})
	})
}

// Does what the open question asks, once the person confirmed what they saw
// (SidecarComputePaygoAsk.Revision). On opens the card company's page.
func (self *SidecarComputePlansViewController) SendPaygo(revision string) {
	self.do(func() {
		shown := self.current().paygoShown()
		ask := shown.Ask
		if ask.Kind == "" || ask.State == SidecarComputeActionSending || ask.State == SidecarComputeActionDone {
			return
		}
		askId := self.current().paygo.askId
		on := ask.Kind == SidecarComputePaygoOn
		switch {
		case on && !shown.CanTurnOn || !on && !shown.CanTurnOff || ask.Revision == "" || ask.Revision != revision:
			// the question has what holds now
			self.paygoAsked(askId, SidecarComputeActionFailed, SidecarComputeErrorOfferChanged)
			return
		case on && self.current().guest == SidecarComputeGuestYes:
			// the service refuses it: nothing could sign back in to what was set up
			self.paygoAsked(askId, SidecarComputeActionFailed, SidecarComputeErrorGuest)
			return
		}
		var limits *sidecarComputePaygoLimits
		if on {
			sent := self.current().paygo.limits
			limits = &sent
		}
		self.change(func(state *sidecarComputePlansState) {
			state.paygo.sent = *ask
			state.paygo.sent.State, state.paygo.sent.ErrorId = SidecarComputeActionSending, ""
			state.paygo.state, state.paygo.errorId = SidecarComputeActionSending, ""
		})
		sidecarViewSend(self.sidecarView, &self.otherSends, func(ctx context.Context) (string, error) {
			return self.source.setPaygo(ctx, limits)
		}, func(checkoutUrl string, err error) {
			errorId, refused := "", false
			if err != nil {
				errorId, refused = sidecarComputeActErrorOf(err)
			}
			switch {
			case err == nil && on:
				if self.current().paygo.askId != askId {
					// the person left the question, so no page opens over what they do now
					return
				}
				self.paygoAsked(askId, SidecarComputeActionOpened, "")
				self.paygoHandoffId = self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffOpenUrl, url: checkoutUrl})
				return
			case err == nil:
				self.paygoAsked(askId, SidecarComputeActionDone, "")
				self.source.paygoMoved()
			case on || refused:
				// with no page nothing was set up
				self.paygoAsked(askId, SidecarComputeActionFailed, errorId)
				if errorId == SidecarComputeErrorSignInAgain {
					// the next AskPaygo asks for one
					self.change(func(state *sidecarComputePlansState) {
						state.paygo.signInAgain = true
					})
				}
			default:
				self.paygoAsked(askId, SidecarComputeActionUnknown, SidecarComputeErrorUnanswered)
			}
			self.paygo.ask(false)
		})
	})
}

func (self *SidecarComputePlansViewController) paygoAsked(askId int64, askState string, errorId string) {
	self.change(func(state *sidecarComputePlansState) {
		if state.paygo.askId == askId {
			state.paygo.state, state.paygo.errorId = askState, errorId
		}
	})
}

// What is read says whether the page that opened, or an answer that was lost, did
// what was asked.
func (self *SidecarComputePlansViewController) paygoRead(err error) {
	self.paygoSignedIn(err)
	paygo := &self.current().paygo
	if err != nil || paygo.meter == nil {
		return
	}
	on := paygo.kind == SidecarComputePaygoOn && paygo.state == SidecarComputeActionOpened &&
		paygo.meter.state == SidecarComputePaygoOn && paygo.meter.limits == paygo.limits
	off := paygo.kind == SidecarComputePaygoOff && paygo.state != SidecarComputeActionSending && paygo.state != SidecarComputeActionDone &&
		paygo.meter.state == SidecarComputePaygoOff
	switch {
	case on || off:
		self.paygoAsked(paygo.askId, SidecarComputeActionDone, "")
		self.source.paygoMoved()
	case paygo.kind == SidecarComputePaygoOn && paygo.state == SidecarComputeActionOpened && paygo.meter.setupRefusedId != "":
		// opening the page took back what was said of an earlier setup, so this is
		// about one that was finished since
		self.paygoAsked(paygo.askId, SidecarComputeActionFailed, paygo.meter.setupRefusedId)
	}
}

// Opens ur.io's page where pay as you go is set (SidecarComputePaygo.WebId).
func (self *SidecarComputePlansViewController) OpenPaygoWeb() {
	self.do(func() {
		if self.current().paygoShown().WebId == SidecarComputeWebCompute {
			self.openPaygoPage(SidecarComputeWebComputeUrl)
		}
	})
}

// Opens the card company's page of the network's invoices, card and plans
// (SidecarComputePaygo.CanOpenBilling), where an unpaid invoice is paid.
func (self *SidecarComputePlansViewController) OpenBilling() {
	self.do(self.openBilling)
}

func (self *SidecarComputePlansViewController) openBilling() {
	shown := self.current().paygoShown()
	if !shown.CanOpenBilling || shown.PageState == SidecarComputeActionSending {
		return
	}
	if shown.AccountSignInFirst {
		self.askPaygoAccount(sidecarComputePaygoBilling)
		return
	}
	self.paygoPage(SidecarComputeActionSending, "")
	sidecarViewSend(self.sidecarView, &self.otherSends, self.source.managePage, func(url string, err error) {
		switch {
		case err != nil:
			errorId, _ := sidecarComputeActErrorOf(err)
			self.paygoPage(SidecarComputeActionFailed, errorId)
		case !sidecarComputeUrlOpens(url):
			self.paygoPage(SidecarComputeActionFailed, SidecarComputeErrorFailed)
		default:
			self.openPaygoPage(url)
		}
	})
}

func (self *SidecarComputePlansViewController) openPaygoPage(url string) {
	self.paygoPage(SidecarComputeActionNone, "")
	self.paygoPageHandoffId = self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffOpenUrl, url: url})
}

func (self *SidecarComputePlansViewController) paygoPage(pageState string, errorId string) {
	self.change(func(state *sidecarComputePlansState) {
		state.paygo.pageState, state.paygo.pageErrorId = pageState, errorId
	})
}

// Whether the page that didn't open was one of pay as you go's, which then says so.
func (self *SidecarComputePlansViewController) paygoNoBrowser(handoffId int64) bool {
	switch {
	case handoffId == 0:
		return false
	case handoffId == self.paygoHandoffId:
		if self.current().paygo.state == SidecarComputeActionOpened {
			self.paygoAsked(self.current().paygo.askId, SidecarComputeActionFailed, SidecarComputeErrorNoBrowser)
		}
		return true
	case handoffId == self.paygoPageHandoffId:
		self.paygoPage(SidecarComputeActionFailed, SidecarComputeErrorNoBrowser)
		return true
	}
	return false
}

// -- the service

type sidecarComputePaygoAnswer struct {
	State                 string `json:"state"`
	ThresholdNanoUsd      int64  `json:"threshold_nano_usd"`
	BlockNanoUsd          int64  `json:"block_nano_usd"`
	BillAtNanoUsd         int64  `json:"bill_at_nano_usd"`
	CapNanoUsd            int64  `json:"cap_nano_usd"`
	PeriodBlocksNanoUsd   int64  `json:"period_blocks_nano_usd"`
	FirstPaid             bool   `json:"first_paid"`
	MayManage             bool   `json:"may_manage"`
	SalesOpen             bool   `json:"sales_open"`
	FirstBillAtMaxNanoUsd int64  `json:"first_bill_at_max_nano_usd"`
	ThresholdMaxNanoUsd   int64  `json:"threshold_max_nano_usd"`
	SetupRefused          string `json:"setup_refused"`
	CheckoutUrl           string `json:"checkout_url"`
}

// SetupRefused as an app has it. A reason this build doesn't know reads as the
// general one, which asks to set it up again.
func (self *sidecarComputePaygoAnswer) setupRefusedId() string {
	switch self.SetupRefused {
	case "":
		return ""
	case "card":
		return SidecarComputePaygoSetupCard
	}
	return SidecarComputePaygoSetupChanged
}

func (self *sidecarComputePlansApiSource) paygo(ctx context.Context) (*sidecarComputePaygoMeter, error) {
	answer := &sidecarComputePaygoAnswer{}
	if err := self.get(ctx, "/compute/paygo", answer); err != nil {
		return nil, sidecarComputeApiReadError(err)
	}
	switch answer.State {
	case SidecarComputePaygoOn, SidecarComputePaygoOff, SidecarComputePaygoSuspended:
	default:
		return nil, errSidecarComputeAnswer
	}
	if answer.BlockNanoUsd <= 0 || answer.PeriodBlocksNanoUsd < 0 {
		return nil, errSidecarComputeAnswer
	}
	return &sidecarComputePaygoMeter{
		state:        answer.State,
		limits:       sidecarComputePaygoLimits{thresholdNanoUsd: answer.ThresholdNanoUsd, billAtNanoUsd: answer.BillAtNanoUsd, capNanoUsd: answer.CapNanoUsd},
		blockNanoUsd: answer.BlockNanoUsd, addedNanoUsd: answer.PeriodBlocksNanoUsd, firstPaid: answer.FirstPaid,
		mayManage: answer.MayManage, salesOpen: answer.SalesOpen,
		firstBillAtNanoUsd: answer.FirstBillAtMaxNanoUsd, thresholdMaxNanoUsd: answer.ThresholdMaxNanoUsd,
		setupRefusedId: answer.setupRefusedId(),
		accountFirst:   !self.holdsAccountSignIn(),
	}, nil
}

// Asks for the card company's page to turn it on with limits, whose address it
// answers, or with nil turns it off. An error that is not refused leaves it open
// whether it is off.
func (self *sidecarComputePlansApiSource) setPaygo(ctx context.Context, limits *sidecarComputePaygoLimits) (string, error) {
	body := map[string]any{"on": false}
	if limits != nil {
		body = map[string]any{
			"on": true, "threshold_nano_usd": limits.thresholdNanoUsd, "bill_at_nano_usd": limits.billAtNanoUsd, "cap_nano_usd": limits.capNanoUsd,
		}
	}
	byJwt := self.api.computeAccountSignIn()
	if byJwt == "" {
		return "", errSidecarComputeAccountSignIn
	}
	answer := &sidecarComputePaygoAnswer{}
	if err := self.postAs(ctx, byJwt, "/compute/paygo", body, answer); err != nil {
		return "", sidecarComputePaygoError(err)
	}
	if limits == nil {
		if answer.State != SidecarComputePaygoOff || answer.CheckoutUrl != "" {
			return "", errSidecarComputeAnswer
		}
		return "", nil
	}
	page, err := url.Parse(answer.CheckoutUrl)
	if err != nil || answer.CheckoutUrl == "" || sidecarComputeCheckoutUrlMaxByteCount < len(answer.CheckoutUrl) || page.Scheme != "https" ||
		page.User != nil || page.Host != sidecarComputeCheckoutHost {
		return "", errSidecarComputeAnswer
	}
	return answer.CheckoutUrl, nil
}

// Nothing here reads the balance's page.
func (self *sidecarComputePlansApiSource) paygoMoved() {
}

func sidecarComputePaygoError(err error) error {
	var refusal *ComputeApiError
	if !errors.As(err, &refusal) {
		return sidecarComputeApiActError(err, true)
	}
	return &sidecarComputeActError{id: sidecarComputeErrorIdOf(refusal.Code), refused: refusal.changedNothing(), retryMillis: refusal.RetryAfterMs}
}

// Whether the service refused before it changed anything. Any other failure may
// have come after it did.
func (self *ComputeApiError) changedNothing() bool {
	return http.StatusBadRequest <= self.StatusCode && self.StatusCode < http.StatusInternalServerError && self.StatusCode != http.StatusRequestTimeout ||
		self.StatusCode == http.StatusNotImplemented ||
		self.StatusCode == http.StatusServiceUnavailable && self.Code == "unavailable"
}

// -- dollars as a person types them

const sidecarComputeNanoUsdPerDollar = int64(1_000_000_000)

// An amount without its sign and with no zeros at its end: 5, 2.5.
func sidecarComputeDollarText(nanoUsd int64) string {
	if nanoUsd <= 0 {
		return ""
	}
	text := strconv.FormatInt(nanoUsd/sidecarComputeNanoUsdPerDollar, 10)
	if rest := nanoUsd % sidecarComputeNanoUsdPerDollar; rest != 0 {
		digits := strconv.FormatInt(rest, 10)
		text += "." + strings.TrimRight(strings.Repeat("0", 9-len(digits))+digits, "0")
	}
	return text
}

// The zeros of the digits that a keyboard types: Latin, Arabic, Persian,
// Devanagari, Bengali and the wide ones of East Asia.
var sidecarComputeZeros = []rune{'0', '\u0660', '\u06f0', '\u0966', '\u09e6', '\uff10'}

// Dollars with at most two decimals after a point or a comma, 0 for no amount.
// 1,000 is none, so that it is never taken for $1.
func sidecarComputeDollarsOf(text string) int64 {
	cents, decimals := int64(0), -1
	digits := 0
	for _, r := range strings.TrimSpace(text) {
		zero := slices.IndexFunc(sidecarComputeZeros, func(zero rune) bool { return zero <= r && r <= zero+9 })
		switch {
		case 0 <= zero:
			digits += 1
			if 9 < digits || decimals == 2 {
				return 0
			}
			cents = 10*cents + int64(r-sidecarComputeZeros[zero])
			if 0 <= decimals {
				decimals += 1
			}
		case (r == '.' || r == ',' || r == '\u066b') && decimals < 0 && 0 < digits:
			decimals = 0
		default:
			return 0
		}
	}
	if decimals == 0 {
		return 0
	}
	for ; decimals < 2; decimals = max(0, decimals) + 1 {
		cents *= 10
	}
	return cents * (sidecarComputeNanoUsdPerDollar / 100)
}
