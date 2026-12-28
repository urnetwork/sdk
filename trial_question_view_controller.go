//go:build !ios_extension && !sidecar_page

package sdk

// The screen after a free trial that didn't start: "Do you want to subscribe
// now?" (owner, 2026-12-22). Each card and each account gets one free trial, and
// any number of paid plans. Each app hands the purchase report to Open, renders
// GetState and calls the actions.
//
// Only a yes charges, and it charges the amount that was shown or nothing. An
// amount that no longer holds is read again and shown, and the user answers
// again. A yes sent again charges nothing more, so Subscribe stays after a
// failure, and the text says whether money moved.
//
// Beside that there is another way to the plan, a new purchase by card (OtherWayKey,
// TakeOtherWay): the free trial with a card, for a person whose way to pay was none,
// and, after a payment that Stripe could not take, paying with something else. Not
// while a yes may have been charged: that would pay twice.
//
// A payment without an answer, or one the bank wants confirmed, is followed
// through the balance. The purchase is reported once more at the end, not in
// between: the server takes only so many reports an hour.

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// TrialQuestionState.Phase
const (
	// there is no question
	TrialQuestionPhaseNone = "none"
	// the question is shown, with the ways to answer: Subscribe ("Pay
	// {amount}") and NotNow
	TrialQuestionPhaseAsking = "asking"
	// the answer is on its way
	TrialQuestionPhaseAnswering = "answering"
	// the bank asks for a confirmation: the app opens ConfirmUrl in the browser
	// when the phase begins, and again when the user taps the pay button. NotNow
	// takes the yes back.
	TrialQuestionPhaseConfirm = "confirm"
	// the plan is paid for: the app closes the screen and shows a purchase that
	// went through
	TrialQuestionPhaseSubscribed = "subscribed"
	// another plan already bills the account, and nothing was charged: the app
	// closes the screen and reads the balance again
	TrialQuestionPhaseOtherPlan = "other_plan"
	// there is no plan: the app closes the screen and shows TextKey as a notice
	TrialQuestionPhaseClosed = "closed"
	// the user took the other way: the app closes the screen and starts the yearly
	// plan's purchase by card, with SkipTrial as the state has it
	TrialQuestionPhaseCheckout = "checkout"
)

// TrialQuestionState.OtherWayKey
const (
	trialQuestionStartTrialKey = "trial_start_with_card"
	trialQuestionPayAnotherKey = "crypto_invoice_pay_another_way"
)

const (
	// how often the balance is read for the plan
	trialQuestionPollInterval = 3 * time.Second
	// how long after a payment without an answer
	trialQuestionUnknownPollDuration = 30 * time.Second
	// how long for a bank's confirmation in the browser
	trialQuestionConfirmPollDuration = 15 * time.Minute
)

// Fires when GetState changes.
type TrialQuestionListener interface {
	TrialQuestionChanged()
}

// What the screen renders. The keys are localizations keys, "" for no text.
type TrialQuestionState struct {
	// TrialQuestionPhase*
	Phase    string `json:"phase"`
	TitleKey string `json:"title_key"`
	// the question, or what happened to the last try
	TextKey string `json:"text_key"`
	// what is paid when: {first_year_price} is AmountDue and {yearly_price} is
	// RenewPrice
	TermsKey string `json:"terms_key"`
	// what a yes charges now, the pay button's {amount}
	AmountDue *SubscriptionPrice `json:"amount_due"`
	// what each later year costs
	RenewPrice *SubscriptionPrice `json:"renew_price"`
	// in TrialQuestionPhaseAsking, the button between Subscribe and NotNow that calls
	// TakeOtherWay; "" for no button
	OtherWayKey string `json:"other_way_key"`
	// the page of the bank's confirmation, in TrialQuestionPhaseConfirm
	ConfirmUrl string `json:"confirm_url"`
	// in TrialQuestionPhaseCheckout: the purchase is paid at once, without the free
	// trial (StripePaymentSheetArgs.SkipTrial)
	SkipTrial bool `json:"skip_trial"`
}

type TrialQuestionViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	answerFunc  func(args *StripeTrialAnswerArgs, callback StripeTrialAnswerCallback)
	balanceFunc func(callback SubscriptionBalanceCallback)
	reportFunc  func(args *VerifyStripeCheckoutArgs, callback VerifyStripeCheckoutCallback)
	nowFunc     func() time.Time
	afterFunc   func(d time.Duration, do func())

	listeners *connect.CallbackList[TrialQuestionListener]

	stateLock sync.Mutex
	state     TrialQuestionState
	question  *StripeTrialQuestion
	// a yes was sent and may be charged: nothing may say that nothing was
	outcomeUnknown bool
	// a new start: an answer to an older one is dropped
	generation int
	// the balance is read until then for the plan
	pollUntil time.Time
}

// NewTrialQuestionViewController is the controller on api. An app with a Device
// opens it with OpenTrialQuestionViewController instead. The caller owns Close.
func NewTrialQuestionViewController(api *Api) *TrialQuestionViewController {
	return newTrialQuestionViewController(api.ctx, api)
}

func newTrialQuestionViewController(ctx context.Context, api *Api) *TrialQuestionViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &TrialQuestionViewController{
		ctx:       cancelCtx,
		cancel:    cancel,
		nowFunc:   time.Now,
		listeners: connect.NewCallbackList[TrialQuestionListener](),
		state:     TrialQuestionState{Phase: TrialQuestionPhaseNone},
	}
	vc.afterFunc = func(d time.Duration, do func()) {
		go connect.HandleError(func() {
			select {
			case <-cancelCtx.Done():
			case <-time.After(d):
				do()
			}
		})
	}
	if api != nil {
		vc.answerFunc = api.StripeTrialAnswer
		vc.balanceFunc = api.SubscriptionBalance
		vc.reportFunc = api.VerifyStripeCheckout
	}
	return vc
}

func (self *TrialQuestionViewController) Start() {}

func (self *TrialQuestionViewController) Stop() {}

// Close ends the controller. An answer that was sent stays sent, and what comes
// back is dropped. An app whose screen is dismissed without a button calls
// NotNow first.
func (self *TrialQuestionViewController) Close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.cancel()
	self.generation += 1
}

func (self *TrialQuestionViewController) GetState() *TrialQuestionState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	state := self.state
	return &state
}

func (self *TrialQuestionViewController) AddTrialQuestionListener(listener TrialQuestionListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Open asks the question of a purchase report, and is false when the report has
// none this version can ask: the app then shows the report's refusal
// (StripeTrialRefusalKey, else Error.Message). It is also false while an answer
// is on its way or waits for the bank.
func (self *TrialQuestionViewController) Open(report *VerifyStorePurchaseResult) bool {
	if report == nil || trialQuestionTextKey(report.TrialQuestion) == "" {
		return false
	}
	opened := false
	self.update(func() func() {
		switch self.state.Phase {
		case TrialQuestionPhaseAnswering, TrialQuestionPhaseConfirm:
			return nil
		}
		opened = true
		self.generation += 1
		self.outcomeUnknown = false
		self.askLocked(report.TrialQuestion, "")
		return nil
	})
	return opened
}

// Subscribe charges the amount shown. Ignored in every phase but
// TrialQuestionPhaseAsking, so a double tap pays once.
func (self *TrialQuestionViewController) Subscribe() {
	self.update(func() func() {
		if self.state.Phase != TrialQuestionPhaseAsking {
			return nil
		}
		return self.answerLocked(true, self.subscribeDone)
	})
}

// TakeOtherWay leaves the question for a new purchase by card
// (TrialQuestionPhaseCheckout). The server is told that this one is over, and the
// user doesn't wait for it. Ignored where the state names no OtherWayKey.
func (self *TrialQuestionViewController) TakeOtherWay() {
	self.update(func() func() {
		if self.state.Phase != TrialQuestionPhaseAsking || self.state.OtherWayKey == "" {
			return nil
		}
		skipTrial := self.state.OtherWayKey == trialQuestionPayAnotherKey
		call := self.answerLocked(false, self.notNowDone)
		self.state = TrialQuestionState{Phase: TrialQuestionPhaseCheckout, SkipTrial: skipTrial}
		return call
	})
}

// NotNow leaves the account without a plan. Ignored in every phase but
// TrialQuestionPhaseAsking and TrialQuestionPhaseConfirm.
func (self *TrialQuestionViewController) NotNow() {
	self.update(func() func() {
		switch self.state.Phase {
		case TrialQuestionPhaseAsking, TrialQuestionPhaseConfirm:
		default:
			return nil
		}
		call := self.answerLocked(false, self.notNowDone)
		if !self.outcomeUnknown {
			// nothing was charged, so the user doesn't wait for the answer
			self.closedLocked("trial_question_not_now_notice")
		}
		return call
	})
}

// The text that asks the question, "" for a question this version can't ask.
func trialQuestionTextKey(question *StripeTrialQuestion) string {
	if question == nil || question.SubscriptionId == "" ||
		question.AmountDue == nil || question.AmountDue.AmountMicros <= 0 ||
		question.RenewPrice == nil || question.RenewPrice.AmountMicros <= 0 {
		return ""
	}
	switch question.Reason {
	case StripeTrialQuestionReasonCard:
		return "trial_used_card_body"
	case StripeTrialQuestionReasonAccount:
		return "trial_used_account_body"
	case StripeTrialQuestionReasonNoCard:
		return "trial_needs_card_body"
	}
	return ""
}

// Shows the question. messageKey says what happened to the last try, "" for
// nothing: it stands in place of the question's text, which says that nothing was
// charged. Caller holds stateLock.
func (self *TrialQuestionViewController) askLocked(question *StripeTrialQuestion, messageKey string) {
	self.question = question
	self.state = TrialQuestionState{
		Phase:      TrialQuestionPhaseAsking,
		TitleKey:   "trial_used_title",
		TextKey:    trialQuestionTextKey(question),
		TermsKey:   "plan_terms_yearly_billed_today",
		AmountDue:  question.AmountDue,
		RenewPrice: question.RenewPrice,
	}
	if question.Reason == StripeTrialQuestionReasonNoCard {
		self.state.TitleKey = "trial_needs_card_title"
	}
	if *question.AmountDue != *question.RenewPrice {
		self.state.TermsKey = "plan_terms_first_year_billed_today"
	}
	switch {
	case messageKey == PaymentFailedMessageNotCharged:
		self.state.OtherWayKey = trialQuestionPayAnotherKey
	case messageKey == "" && question.Reason == StripeTrialQuestionReasonNoCard:
		self.state.OtherWayKey = trialQuestionStartTrialKey
	}
	if messageKey != "" {
		self.state.TextKey = messageKey
	}
}

// Caller holds stateLock.
func (self *TrialQuestionViewController) closedLocked(noticeKey string) {
	self.state = TrialQuestionState{Phase: TrialQuestionPhaseClosed, TextKey: noticeKey}
}

// Runs step under the lock, tells the listeners when the state changed, then
// runs what step returned (nil for nothing), a call that may answer at once.
func (self *TrialQuestionViewController) update(step func() func()) {
	changed := false
	var call func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil {
			return
		}
		before := self.state
		call = step()
		changed = before != self.state
	}()
	if changed {
		for _, listener := range self.listeners.Get() {
			connect.HandleError(func() {
				listener.TrialQuestionChanged()
			})
		}
	}
	if call != nil {
		call()
	}
}

// Caller holds stateLock.
func (self *TrialQuestionViewController) answerLocked(subscribe bool, done func(generation int, result *StripeTrialAnswerResult, err error)) func() {
	self.generation += 1
	generation := self.generation
	self.state.Phase = TrialQuestionPhaseAnswering
	self.state.OtherWayKey = ""
	self.state.ConfirmUrl = ""
	args := &StripeTrialAnswerArgs{SubscriptionId: self.question.SubscriptionId, Subscribe: subscribe}
	if subscribe {
		args.AmountDue = self.question.AmountDue
	}
	return func() {
		self.answerFunc(args, connect.NewApiCallback[*StripeTrialAnswerResult](
			func(result *StripeTrialAnswerResult, err error) {
				done(generation, result, err)
			},
		))
	}
}

func (self *TrialQuestionViewController) subscribeDone(generation int, result *StripeTrialAnswerResult, err error) {
	self.update(func() func() {
		if generation != self.generation {
			return nil
		}
		if err != nil {
			if kind := ApiErrorKindFor(err); kind == ApiErrorKindNotSent || kind == ApiErrorKindRetryShortly {
				return self.notChargedLocked()
			}
			return self.unknownLocked()
		}
		if result == nil {
			return self.unknownLocked()
		}
		if result.Error != nil {
			switch result.Error.Code {
			case PurchaseErrorCodePaymentUnknown:
				return self.unknownLocked()
			case PurchaseErrorCodeAlreadySubscribed:
				self.state = TrialQuestionState{Phase: TrialQuestionPhaseOtherPlan}
				return nil
			case PurchaseErrorCodeCardDeclined:
				// also what became of a yes before this one
				self.outcomeUnknown = false
			case PurchaseErrorCodeQuoteExpired:
				// the amount changed, and nothing was charged: show the new one
				self.outcomeUnknown = false
				return self.reportLocked()
			}
			return self.notChargedLocked()
		}
		switch result.Status {
		case StripeTrialAnswerStatusSubscribed:
			self.subscribedLocked()
			return nil
		case StripeTrialAnswerStatusConfirm:
			if confirmUrl := subscriptionStateUrl(result.ConfirmUrl); confirmUrl != "" {
				self.outcomeUnknown = true
				self.state.Phase = TrialQuestionPhaseConfirm
				self.state.ConfirmUrl = confirmUrl
				return self.pollLocked(trialQuestionConfirmPollDuration)
			}
		}
		return self.unknownLocked()
	})
}

func (self *TrialQuestionViewController) notNowDone(generation int, result *StripeTrialAnswerResult, err error) {
	self.update(func() func() {
		if generation != self.generation {
			return nil
		}
		if err != nil || result == nil {
			result = &StripeTrialAnswerResult{}
		}
		switch {
		case result.Status == StripeTrialAnswerStatusSubscribed:
			// a yes came first, and its answer was lost
			self.subscribedLocked()
		case self.state.Phase == TrialQuestionPhaseClosed, self.state.Phase == TrialQuestionPhaseCheckout:
			// a no that got lost needs no other: the server lets the question
			// run out
		case result.Status == StripeTrialAnswerStatusClosed,
			result.Error != nil && result.Error.Code == PurchaseErrorCodeCardDeclined:
			self.closedLocked("trial_question_not_now_notice")
		default:
			self.closedLocked(PaymentFailedMessageOutcomeUnknown)
		}
		return nil
	})
}

// Caller holds stateLock.
func (self *TrialQuestionViewController) subscribedLocked() {
	self.state = TrialQuestionState{Phase: TrialQuestionPhaseSubscribed}
}

// The last try charged nothing. Caller holds stateLock.
func (self *TrialQuestionViewController) notChargedLocked() func() {
	self.askLocked(self.question, self.messageKeyLocked(PaymentFailedMessageNotCharged))
	return nil
}

// messageKey, unless a yes may have been charged. Caller holds stateLock.
func (self *TrialQuestionViewController) messageKeyLocked(messageKey string) string {
	if self.outcomeUnknown {
		return PaymentFailedMessageOutcomeUnknown
	}
	return messageKey
}

// It isn't known whether the yes was charged: the plan is looked for. Caller holds
// stateLock.
func (self *TrialQuestionViewController) unknownLocked() func() {
	self.outcomeUnknown = true
	return self.pollLocked(trialQuestionUnknownPollDuration)
}

// Reads the balance until it has the plan, for d, then the purchase report. Caller
// holds stateLock.
func (self *TrialQuestionViewController) pollLocked(d time.Duration) func() {
	self.pollUntil = self.nowFunc().Add(d)
	generation := self.generation
	return func() { self.poll(generation) }
}

func (self *TrialQuestionViewController) poll(generation int) {
	current := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.ctx.Err() == nil && generation == self.generation
	}()
	if !current {
		return
	}
	self.balanceFunc(connect.NewApiCallback[*SubscriptionBalanceResult](
		func(result *SubscriptionBalanceResult, err error) {
			self.pollDone(generation, result, err)
		},
	))
}

func (self *TrialQuestionViewController) pollDone(generation int, result *SubscriptionBalanceResult, err error) {
	self.update(func() func() {
		if generation != self.generation {
			return nil
		}
		if err == nil && trialQuestionCardPlan(result) {
			self.subscribedLocked()
			return nil
		}
		if self.nowFunc().Before(self.pollUntil) {
			return func() {
				self.afterFunc(trialQuestionPollInterval, func() { self.poll(generation) })
			}
		}
		return self.reportLocked()
	})
}

// The balance has a plan paid by card. A trial that didn't start is none.
func trialQuestionCardPlan(balance *SubscriptionBalanceResult) bool {
	if balance == nil {
		return false
	}
	if balance.CurrentSubscription != nil && proEndingStoreKey(balance.CurrentSubscription.Store) == otherPlanStoreStripe {
		return true
	}
	if balance.Subscriptions == nil {
		return false
	}
	for i := 0; i < balance.Subscriptions.Len(); i += 1 {
		if subscription := balance.Subscriptions.Get(i); subscription != nil && proEndingStoreKey(subscription.Store) == otherPlanStoreStripe {
			return true
		}
	}
	return false
}

// Reports the purchase again: the plan when it is paid for, else the question with
// the amount of now. Caller holds stateLock.
func (self *TrialQuestionViewController) reportLocked() func() {
	self.state.Phase = TrialQuestionPhaseAnswering
	self.state.ConfirmUrl = ""
	generation := self.generation
	args := &VerifyStripeCheckoutArgs{SubscriptionId: self.question.SubscriptionId}
	return func() {
		self.reportFunc(args, connect.NewApiCallback[*VerifyStorePurchaseResult](
			func(result *VerifyStorePurchaseResult, err error) {
				self.reportDone(generation, result, err)
			},
		))
	}
}

func (self *TrialQuestionViewController) reportDone(generation int, result *VerifyStorePurchaseResult, err error) {
	self.update(func() func() {
		if generation != self.generation {
			return nil
		}
		if err != nil || result == nil {
			return self.notChargedLocked()
		}
		switch {
		case result.Status == PurchaseReportStatusCredited, result.Status == PurchaseReportStatusAlreadyCredited:
			self.subscribedLocked()
		case trialQuestionTextKey(result.TrialQuestion) != "":
			self.askLocked(result.TrialQuestion, self.messageKeyLocked(""))
		case result.Error != nil:
			// it can't be answered anymore
			self.closedLocked(self.messageKeyLocked(PaymentFailedMessageNotCharged))
		default:
			return self.notChargedLocked()
		}
		return nil
	})
}
