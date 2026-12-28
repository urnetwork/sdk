//go:build !sidecar_page

package sdk

import (
	"fmt"

	"github.com/urnetwork/connect"
)

// The question after a free trial that didn't start: each card and each account
// gets one free trial, and a trial needs a card (owner, 2026-12-22). Nothing was
// charged, and the customer is asked whether to subscribe now. The purchase
// report (ReportStripePurchase) names the question, and
// TrialQuestionViewController runs it for a screen.

// StripeTrialQuestion.Reason
const (
	StripeTrialQuestionReasonCard    = "card"
	StripeTrialQuestionReasonAccount = "account"
	// the way to pay is not a card
	StripeTrialQuestionReasonNoCard = "no_card"
)

// What became of an answer (StripeTrialAnswerResult.Status).
const (
	// the plan is paid for: read the balance again
	StripeTrialAnswerStatusSubscribed = "subscribed"
	// the bank asks for a confirmation on ConfirmUrl
	StripeTrialAnswerStatusConfirm = "confirm"
	// no plan, and nothing was charged
	StripeTrialAnswerStatusClosed = "closed"
)

type StripeTrialQuestion struct {
	// goes back with the answer
	SubscriptionId string `json:"subscription_id"`
	// StripeTrialQuestionReason*
	Reason string `json:"reason"`
	Plan   string `json:"plan"`
	// what a yes charges now, and what each later period costs
	AmountDue  *SubscriptionPrice `json:"amount_due"`
	RenewPrice *SubscriptionPrice `json:"renew_price"`
	// until when it can be answered, RFC 3339
	AnswerBefore string `json:"answer_before"`
}

type StripeTrialAnswerArgs struct {
	// the question's
	SubscriptionId string `json:"subscription_id"`
	// true: subscribe, and pay AmountDue now
	Subscribe bool `json:"subscribe"`
	// the question's, unchanged: the server charges that amount or answers
	// PurchaseErrorCodeQuoteExpired. nil with a no
	AmountDue *SubscriptionPrice `json:"amount_due,omitempty"`
}

type StripeTrialAnswerResult struct {
	// StripeTrialAnswerStatus*
	Status string `json:"status,omitempty"`
	// Stripe's page for the plan's invoice, beside StripeTrialAnswerStatusConfirm
	ConfirmUrl string `json:"confirm_url,omitempty"`
	// nothing was charged, except with PurchaseErrorCodePaymentUnknown
	Error *OnboardingError `json:"error,omitempty"`
}

type StripeTrialAnswerCallback connect.ApiCallback[*StripeTrialAnswerResult]

// StripeTrialAnswer answers the question. A yes sent again charges nothing more.
func (self *Api) StripeTrialAnswer(args *StripeTrialAnswerArgs, callback StripeTrialAnswerCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/subscription/stripe/trial-answer", self.apiUrl),
			args,
			self.GetByJwt(),
			&StripeTrialAnswerResult{},
			callback,
		)
	})
}

// StripeTrialRefusalKey is the localizations key of why a trial didn't start, for
// a screen that can't ask the question. "" when the report names no such reason:
// the screen shows the report's Error.Message.
func StripeTrialRefusalKey(report *VerifyStorePurchaseResult) string {
	if PurchaseReportErrorCode(report) != PurchaseErrorCodeTrialUsed || report.TrialQuestion == nil {
		return ""
	}
	switch report.TrialQuestion.Reason {
	case StripeTrialQuestionReasonCard:
		return "checkout_error_trial_used_card"
	case StripeTrialQuestionReasonAccount:
		return "checkout_error_trial_used_account"
	}
	return ""
}

// StripeTrialNoteKey is the localizations key of the small line about the free
// trial on a plan screen that Stripe bills: the rules under a trial (it needs a
// card, one per account and per card), or that the account already had its trial. ""
// for no line.
func StripeTrialNoteKey(prices *StripePricesResult) string {
	switch {
	case 0 < StripeYearlyTrialDays(prices):
		return "trial_rule_note"
	case prices != nil && prices.Error == nil && prices.YearlyTrialUsed:
		return "trial_used_account_note"
	}
	return ""
}
