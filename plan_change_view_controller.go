//go:build !ios_extension && !sidecar_page

package sdk

// The screen that changes a monthly card plan to yearly (owner, 2026-12-22: the
// customer pays the difference now). It reads what is to pay today, takes the
// payment, and follows a bank's confirmation in the browser until the plan is
// yearly. Each app renders GetState and calls the actions.
//
// The amounts are the server's: the screen sends the amount it showed, and the
// server charges that amount or nothing. When the amount no longer holds, the
// new one is read and shown, and the user pays again; it is never paid without
// having been shown.
//
// After a failure the screen says whether money moved, and Pay stays:
//   - the card was declined, or the payment was never sent: nothing was charged
//   - no answer, or one this version doesn't know: the details are read until
//     the plan is yearly, and if it doesn't become so, the screen says that it
//     couldn't tell. Pay again can't charge twice: once the plan is yearly the
//     server refuses.

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// PlanChangeState.Phase
const (
	// nothing is open
	PlanChangePhaseNone = "none"
	// the amounts are being read
	PlanChangePhaseLoading = "loading"
	// the amounts could not be read: MessageKey, and Open tries again
	PlanChangePhaseLoadFailed = "load_failed"
	// the amounts are shown, and Pay charges AmountDue. After a payment that
	// failed MessageKey says what happened.
	PlanChangePhaseReady = "ready"
	// the payment is on its way
	PlanChangePhasePaying = "paying"
	// the bank asks for a confirmation: the app opens ConfirmUrl in the browser
	// when the phase begins, and again when the user taps Pay
	PlanChangePhaseConfirm = "confirm"
	// the plan is yearly: the app closes the screen and reads the balance again
	PlanChangePhaseChanged = "changed"
	// the plan's last payment failed: the app closes the screen and reads the
	// balance again, whose payment failed notice has the ways to pay
	PlanChangePhasePastDue = "past_due"
	// there is no monthly card plan to change: the app opens the plans
	PlanChangePhaseUnavailable = "unavailable"
)

// PlanChangeState.MessageKey, localizations keys.
const (
	// nothing was charged
	PaymentFailedMessageNotCharged = "payment_failed_not_charged"
	// it isn't known whether the payment went through
	PaymentFailedMessageOutcomeUnknown = "payment_outcome_unknown"
	// the amounts could not be read, so nothing was charged
	PaymentFailedMessageNotStarted = "site_payment_error_outcome_unknown"
)

const (
	// how often the details are read for the plan to become yearly
	planChangePollInterval = 3 * time.Second
	// how long after a payment without an answer
	planChangeUnknownPollDuration = 30 * time.Second
	// how long for a bank's confirmation in the browser
	planChangeConfirmPollDuration = 15 * time.Minute
)

// Fires when GetState changes.
type PlanChangeListener interface {
	PlanChangeChanged()
}

// What the screen renders. The amounts and times are nil or 0 before the first
// PlanChangePhaseReady.
type PlanChangeState struct {
	// PlanChangePhase*
	Phase string `json:"phase"`
	// what is paid today
	AmountDue *SubscriptionPrice `json:"amount_due"`
	// what was taken off for the unused days of the month; nil for no line
	Credit *SubscriptionPrice `json:"credit"`
	// when the year ends and renews, unix milliseconds
	EndTimeMillis int64 `json:"end_time_millis"`
	// what the store charges then
	RenewPrice *SubscriptionPrice `json:"renew_price"`
	// the page of the bank's confirmation, in PlanChangePhaseConfirm
	ConfirmUrl string `json:"confirm_url"`
	// what happened to the last try, a localizations key; "" for nothing to say
	MessageKey string `json:"message_key"`
}

type PlanChangeViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	previewFunc func(args *SubscriptionPlanChangePreviewArgs, callback SubscriptionPlanChangePreviewCallback)
	changeFunc  func(args *SubscriptionPlanChangeArgs, callback SubscriptionPlanChangeCallback)
	detailsFunc func(callback SubscriptionDetailsCallback)
	nowFunc     func() time.Time
	afterFunc   func(d time.Duration, do func())

	listeners *connect.CallbackList[PlanChangeListener]

	stateLock sync.Mutex
	state     PlanChangeState
	// the preview's ProrationTime
	prorationTime string
	// a new start: an answer to an older one is dropped
	generation int
	// the details are read until then for the plan to become yearly
	pollUntil time.Time
}

// NewPlanChangeViewController is the controller on api. An app with a Device
// opens it with OpenPlanChangeViewController instead. The caller owns Close.
func NewPlanChangeViewController(api *Api) *PlanChangeViewController {
	return newPlanChangeViewController(api.ctx, api)
}

func newPlanChangeViewController(ctx context.Context, api *Api) *PlanChangeViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &PlanChangeViewController{
		ctx:       cancelCtx,
		cancel:    cancel,
		nowFunc:   time.Now,
		listeners: connect.NewCallbackList[PlanChangeListener](),
		state:     PlanChangeState{Phase: PlanChangePhaseNone},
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
		vc.previewFunc = api.SubscriptionPlanChangePreview
		vc.changeFunc = api.SubscriptionPlanChange
		vc.detailsFunc = api.SubscriptionDetails
	}
	return vc
}

func (self *PlanChangeViewController) Start() {}

func (self *PlanChangeViewController) Stop() {}

// Close ends the controller. An answer still in flight is dropped. A payment
// that was sent is not taken back.
func (self *PlanChangeViewController) Close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.cancel()
	self.generation += 1
}

func (self *PlanChangeViewController) GetState() *PlanChangeState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	state := self.state
	return &state
}

func (self *PlanChangeViewController) AddPlanChangeListener(listener PlanChangeListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Open reads what is to pay today, when the screen opens and when the user
// tries again. Ignored while a payment is on its way or waits for the bank.
func (self *PlanChangeViewController) Open() {
	self.update(func() func() {
		switch self.state.Phase {
		case PlanChangePhaseLoading, PlanChangePhasePaying, PlanChangePhaseConfirm:
			return nil
		}
		if self.state.MessageKey == PaymentFailedMessageOutcomeUnknown {
			// still true, and nothing may say that nothing was charged
			return self.previewLocked(self.state.MessageKey)
		}
		return self.previewLocked("")
	})
}

// Pay charges the amount shown. Ignored in every phase but
// PlanChangePhaseReady, so a double tap pays once.
func (self *PlanChangeViewController) Pay() {
	self.update(func() func() {
		if self.state.Phase != PlanChangePhaseReady {
			return nil
		}
		self.generation += 1
		generation := self.generation
		self.state.Phase = PlanChangePhasePaying
		self.state.MessageKey = ""
		args := &SubscriptionPlanChangeArgs{
			Plan:          PlanChangePlanYearly,
			ProrationTime: self.prorationTime,
			AmountDue:     self.state.AmountDue,
		}
		return func() {
			self.changeFunc(args, connect.NewApiCallback[*SubscriptionPlanChangeResult](
				func(result *SubscriptionPlanChangeResult, err error) {
					self.payDone(generation, result, err)
				},
			))
		}
	})
}

// Runs step under the lock, tells the listeners when the state changed, then
// runs what step returned (nil for nothing), a call that may answer at once.
func (self *PlanChangeViewController) update(step func() func()) {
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
				listener.PlanChangeChanged()
			})
		}
	}
	if call != nil {
		call()
	}
}

// Reads the amounts. messageKey says what happened to the payment before, ""
// for nothing: it shows meanwhile and stays beside them. Caller holds
// stateLock.
func (self *PlanChangeViewController) previewLocked(messageKey string) func() {
	self.generation += 1
	generation := self.generation
	self.prorationTime = ""
	self.state = PlanChangeState{Phase: PlanChangePhaseLoading, MessageKey: messageKey}
	return func() {
		self.previewFunc(
			&SubscriptionPlanChangePreviewArgs{Plan: PlanChangePlanYearly},
			connect.NewApiCallback[*SubscriptionPlanChangePreviewResult](
				func(result *SubscriptionPlanChangePreviewResult, err error) {
					self.previewDone(generation, messageKey, result, err)
				},
			),
		)
	}
}

func (self *PlanChangeViewController) previewDone(generation int, messageKey string, result *SubscriptionPlanChangePreviewResult, err error) {
	self.update(func() func() {
		if generation != self.generation {
			return nil
		}
		if err == nil && result != nil && result.Error != nil && self.refusedLocked(result.Error) {
			return nil
		}
		if err != nil || result == nil || result.Error != nil || result.AmountDue == nil || result.ProrationTime == "" {
			self.state.Phase = PlanChangePhaseLoadFailed
			if messageKey == "" {
				self.state.MessageKey = PaymentFailedMessageNotStarted
			}
			return nil
		}
		self.prorationTime = result.ProrationTime
		self.state = PlanChangeState{
			Phase:         PlanChangePhaseReady,
			AmountDue:     result.AmountDue,
			EndTimeMillis: subscriptionStateMillis(result.EndTime),
			RenewPrice:    result.RenewPrice,
			MessageKey:    messageKey,
		}
		if result.Credit != nil && 0 < result.Credit.AmountMicros {
			self.state.Credit = result.Credit
		}
		return nil
	})
}

// A refusal that ends the screen, in the preview or the payment. Caller holds
// stateLock.
func (self *PlanChangeViewController) refusedLocked(refusal *SubscriptionPlanChangeError) bool {
	switch refusal.Code {
	case SubscriptionPlanChangeErrorUnavailable:
		self.state.Phase = PlanChangePhaseUnavailable
	case SubscriptionPlanChangeErrorAlreadySubscribed:
		switch refusal.Reason {
		case SubscriptionPlanChangeReasonAlreadyYearly:
			self.state.Phase = PlanChangePhaseChanged
		case SubscriptionPlanChangeReasonPastDue:
			self.state.Phase = PlanChangePhasePastDue
		default:
			return false
		}
	default:
		return false
	}
	return true
}

func (self *PlanChangeViewController) payDone(generation int, result *SubscriptionPlanChangeResult, err error) {
	self.update(func() func() {
		if generation != self.generation {
			return nil
		}
		switch {
		case err != nil:
			if kind := ApiErrorKindFor(err); kind == ApiErrorKindNotSent || kind == ApiErrorKindRetryShortly {
				return self.notChargedLocked()
			}
			return self.pollLocked(planChangeUnknownPollDuration)
		case result == nil:
			return self.pollLocked(planChangeUnknownPollDuration)
		case result.Error != nil:
			if self.refusedLocked(result.Error) {
				return nil
			}
			switch result.Error.Code {
			case PurchaseErrorCodeCardDeclined:
				return self.notChargedLocked()
			case PurchaseErrorCodeQuoteExpired:
				// the amount changed, and nothing was charged: show the new one
				return self.previewLocked("")
			}
			return self.pollLocked(planChangeUnknownPollDuration)
		case result.Status == SubscriptionPlanChangeStatusChanged:
			self.state.Phase = PlanChangePhaseChanged
			return nil
		case result.Status == SubscriptionPlanChangeStatusConfirm && subscriptionStateUrl(result.ConfirmUrl) != "":
			self.state.Phase = PlanChangePhaseConfirm
			self.state.ConfirmUrl = subscriptionStateUrl(result.ConfirmUrl)
			return self.pollLocked(planChangeConfirmPollDuration)
		}
		return self.pollLocked(planChangeUnknownPollDuration)
	})
}

// Nothing was charged: the amounts are read again, since a declined payment
// may have used them up, and the message stays beside them. Caller holds
// stateLock.
func (self *PlanChangeViewController) notChargedLocked() func() {
	return self.previewLocked(PaymentFailedMessageNotCharged)
}

// Reads the details until the plan is yearly, for d. Caller holds stateLock.
func (self *PlanChangeViewController) pollLocked(d time.Duration) func() {
	self.pollUntil = self.nowFunc().Add(d)
	generation := self.generation
	return func() { self.poll(generation) }
}

func (self *PlanChangeViewController) poll(generation int) {
	current := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.ctx.Err() == nil && generation == self.generation
	}()
	if !current {
		return
	}
	self.detailsFunc(connect.NewApiCallback[*SubscriptionDetailsResult](
		func(result *SubscriptionDetailsResult, err error) {
			self.pollDone(generation, result, err)
		},
	))
}

func (self *PlanChangeViewController) pollDone(generation int, result *SubscriptionDetailsResult, err error) {
	self.update(func() func() {
		if generation != self.generation {
			return nil
		}
		if err == nil && planChangeYearly(result) {
			self.state.Phase = PlanChangePhaseChanged
			return nil
		}
		if self.nowFunc().Before(self.pollUntil) {
			return func() {
				self.afterFunc(planChangePollInterval, func() { self.poll(generation) })
			}
		}
		// the amounts may be used up: they are read again
		return self.previewLocked(PaymentFailedMessageOutcomeUnknown)
	})
}

// The details have a yearly card plan.
func planChangeYearly(details *SubscriptionDetailsResult) bool {
	if details == nil || details.Subscriptions == nil {
		return false
	}
	for i := 0; i < details.Subscriptions.Len(); i += 1 {
		detail := details.Subscriptions.Get(i)
		if detail != nil && proEndingStoreKey(detail.Store) == otherPlanStoreStripe &&
			strings.EqualFold(strings.TrimSpace(detail.Cadence), SubscriptionCadenceYearly) {
			return true
		}
	}
	return false
}
