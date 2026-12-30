//go:build !sidecar_page

package sdk

// A card purchase that the server refused to start because one of its limits was
// reached, and the free trial above all (owner, 2026-12-29). A person whose trial
// can't start right now finds "Skip the trial and pay now" (stripe_skip_trial.go)
// right beside it. That button stays, and after such a refusal it asks first, with the
// price that is charged today: a refused trial never turns into a purchase by itself.
//
// The Api keeps the refused trial of its network, whichever screen started it, until a
// trial start goes through. A screen asks Api.StripePayNowQuestion when the button is
// pressed, shows what it answers, and starts the purchase at once when that is nil.

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// Which limit refused a purchase start (StripeCreateCheckoutSessionError.Limit,
// OnboardingError.Limit); empty for any other refusal and from an older server.
const (
	// the free trial was started too often. The plan can be paid without it
	StripeStartLimitTrial = "trial"
	// one that every card purchase meets, with a trial or without
	StripeStartLimitGeneral = "general"
)

// StripeRefusedStart.Line
const (
	// the screen's own line for a purchase that didn't start
	StripeRefusedStartLineOther = ""
	// localizations trial_refused_try_after, with RetryTimeUnixMillis
	StripeRefusedStartLineTrial = "trial"
	// localizations purchase_refused_try_after, with RetryTimeUnixMillis: every card
	// purchase is refused until then
	StripeRefusedStartLineGeneral = "general"
)

// The codes of a refusal by a limit, for a server that doesn't say which.
const (
	purchaseErrorCodeTooManyAttempts = "too_many_attempts"
	purchaseErrorCodeRateLimited     = "rate_limited"
)

// What a plan screen does after a limit refused to start a purchase. Nothing was
// charged, and the account keeps its trial.
type StripeRefusedStart struct {
	// StripeRefusedStartLine*
	Line string `json:"line"`
	// when it can be started again, on a full minute; 0 when the server didn't say
	RetryTimeUnixMillis int64 `json:"retry_time_unix_millis"`
	// the purchase was the free trial's, so paying without it asks first
	Trial bool `json:"trial"`
}

// The question before a purchase without the free trial, once the trial was refused:
// trial_refused_pay_title, with trial_refused_wait and trial_refused_pay_now.
type StripePayNowQuestion struct {
	// what is charged today: in the title, the text and the button
	PriceUsd float64 `json:"price_usd"`
	// what every later year costs
	RenewalUsd float64 `json:"renewal_usd"`
	// PriceUsd is the first year's alone, so the text names both prices
	// (trial_refused_pay_charge_offer in place of trial_refused_pay_charge)
	FirstYear bool `json:"first_year"`
	// when the free trial can be started again (trial_refused_pay_time); 0 when it
	// isn't known or has come, and the text then has no such line
	RetryTimeUnixMillis int64 `json:"retry_time_unix_millis"`
}

// StripeCheckoutRefusedStart is the refusal of a Checkout session by a limit, nil for
// any other. `withTrial` is whether the session was the yearly plan's with its trial.
func StripeCheckoutRefusedStart(refusal *StripeCreateCheckoutSessionError, withTrial bool) *StripeRefusedStart {
	if refusal == nil {
		return nil
	}
	return stripeRefusedStart(refusal.Code, refusal.Limit, refusal.RetryAt, withTrial)
}

// StripePaymentSheetRefusedStart is StripeCheckoutRefusedStart for a payment sheet.
func StripePaymentSheetRefusedStart(refusal *OnboardingError, withTrial bool) *StripeRefusedStart {
	if refusal == nil {
		return nil
	}
	return stripeRefusedStart(refusal.Code, refusal.Limit, refusal.RetryAt, withTrial)
}

func stripeRefusedStart(code string, limit string, retryAt *Time, withTrial bool) *StripeRefusedStart {
	if limit == "" && code != purchaseErrorCodeTooManyAttempts && code != purchaseErrorCodeRateLimited {
		return nil
	}
	refused := &StripeRefusedStart{Trial: withTrial}
	if retryAt != nil {
		refused.RetryTimeUnixMillis = retryAt.UnixMilli()
		switch limit {
		case StripeStartLimitTrial:
			refused.Line = StripeRefusedStartLineTrial
		case StripeStartLimitGeneral:
			refused.Line = StripeRefusedStartLineGeneral
		}
	}
	return refused
}

// stripePayNowQuestion is the question that a purchase without the trial asks after
// `refused`, at the time `now`; nil when no trial was refused.
func stripePayNowQuestion(refused *StripeRefusedStart, priceUsd float64, renewalUsd float64, now time.Time) *StripePayNowQuestion {
	if refused == nil || !refused.Trial {
		return nil
	}
	question := &StripePayNowQuestion{
		PriceUsd:   priceUsd,
		RenewalUsd: renewalUsd,
		FirstYear:  stripeCentUsd/2 < renewalUsd-priceUsd,
	}
	if now.UnixMilli() < refused.RetryTimeUnixMillis {
		question.RetryTimeUnixMillis = refused.RetryTimeUnixMillis
	}
	return question
}

const stripeCentUsd = 0.01

// The free trial that a limit refused, for one network. Safe for concurrent use.
type stripeRefusedTrial struct {
	stateLock sync.Mutex
	networkId connect.Id
	refused   *StripeRefusedStart
}

// Keeps how a trial start of the network ended: what refused it, or nil once one went
// through.
func (self *stripeRefusedTrial) set(networkId connect.Id, refused *StripeRefusedStart) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.networkId = networkId
	self.refused = refused
}

func (self *stripeRefusedTrial) get(networkId connect.Id) *StripeRefusedStart {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.networkId != networkId {
		return nil
	}
	return self.refused
}

// Keeps the outcome of a trial start by the credential byJwt: its refusal by a limit,
// or that it went through. Any other failure leaves what is known.
func (self *Api) noteStripeTrialStart(byJwt string, refused *StripeRefusedStart, started bool, err error) {
	if refused == nil && stripeStartRateLimited(err) {
		refused = &StripeRefusedStart{Trial: true}
	}
	if refused == nil && !started {
		return
	}
	networkId, _ := credentialNetworkId(byJwt)
	self.stripeRefusedTrial.set(networkId, refused)
}

// Whether the request itself was refused for too many of them (a 429).
func stripeStartRateLimited(err error) bool {
	if err == nil || apiErrorHoldsNilPointer(err) {
		return false
	}
	var statusError *connect.HttpStatusError
	return errors.As(err, &statusError) && statusError != nil && statusError.StatusCode == http.StatusTooManyRequests
}

// StripePayNowQuestion is asked when "Skip the trial and pay now" is pressed: the
// question to show before the purchase, or nil when it starts at once, because the
// server refused no free trial of this network. `priceUsd` is what the screen says is
// charged today, and `renewalUsd` what every later year costs.
func (self *Api) StripePayNowQuestion(priceUsd float64, renewalUsd float64) *StripePayNowQuestion {
	networkId, _ := credentialNetworkId(self.GetByJwt())
	return stripePayNowQuestion(self.stripeRefusedTrial.get(networkId), priceUsd, renewalUsd, time.Now())
}
