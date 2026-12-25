//go:build !sidecar_page

package sdk

import (
	"fmt"

	"github.com/urnetwork/connect"
)

// The change of a monthly card plan to yearly
// (/subscription/stripe/plan-change): what is to pay today, and the change.
// PlanChangeViewController runs both for a screen.

// The plan a change moves to.
const PlanChangePlanYearly = "yearly"

// What the change answers (SubscriptionPlanChangeResult.Status).
const (
	// the plan is yearly: read the balance again
	SubscriptionPlanChangeStatusChanged = "changed"
	// the bank asks for a confirmation on ConfirmUrl; the plan is monthly
	// until then
	SubscriptionPlanChangeStatusConfirm = "confirm"
)

// The server's refusals (SubscriptionPlanChangeError.Code), beside
// PurchaseErrorCodeCardDeclined and PurchaseErrorCodeQuoteExpired.
const (
	SubscriptionPlanChangeErrorUnavailable       = "plan_change_unavailable"
	SubscriptionPlanChangeErrorAlreadySubscribed = "already_subscribed"
	// a payment was started, and the server doesn't know how it ended
	SubscriptionPlanChangeErrorPaymentUnknown = "payment_unknown"

	// SubscriptionPlanChangeError.Reason, beside already_subscribed
	SubscriptionPlanChangeReasonAlreadyYearly = "already_yearly"
	SubscriptionPlanChangeReasonPastDue       = "past_due"
)

type SubscriptionPlanChangeError struct {
	Code string `json:"code,omitempty"`
	// which case of the code it is, "" for none
	Reason string `json:"reason,omitempty"`
	// for a log, never for display
	Message string `json:"message"`
}

type SubscriptionPlanChangePreviewArgs struct {
	// PlanChangePlanYearly
	Plan string `json:"plan"`
}

type SubscriptionPlanChangePreviewResult struct {
	// what is paid today: Price less Credit
	AmountDue *SubscriptionPrice `json:"amount_due,omitempty"`
	// the year's price
	Price *SubscriptionPrice `json:"price,omitempty"`
	// what is taken off for the unused days of the month; nil for nothing
	Credit *SubscriptionPrice `json:"credit,omitempty"`
	// the end of the month whose unused days are taken off, RFC 3339
	CreditEndTime string `json:"credit_end_time,omitempty"`
	// when the year ends and renews, RFC 3339
	EndTime string `json:"end_time,omitempty"`
	// what the store charges then
	RenewPrice *SubscriptionPrice `json:"renew_price,omitempty"`
	// the moment the amounts hold for, sent back unchanged with the change
	ProrationTime string                       `json:"proration_time,omitempty"`
	Error         *SubscriptionPlanChangeError `json:"error,omitempty"`
}

type SubscriptionPlanChangePreviewCallback connect.ApiCallback[*SubscriptionPlanChangePreviewResult]

// SubscriptionPlanChangePreview answers what the change to args.Plan costs
// today. It changes nothing.
func (self *Api) SubscriptionPlanChangePreview(args *SubscriptionPlanChangePreviewArgs, callback SubscriptionPlanChangePreviewCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/subscription/stripe/plan-change/preview", self.apiUrl),
			args,
			self.GetByJwt(),
			&SubscriptionPlanChangePreviewResult{},
			callback,
		)
	})
}

type SubscriptionPlanChangeArgs struct {
	// PlanChangePlanYearly
	Plan string `json:"plan"`
	// the preview's ProrationTime and AmountDue, unchanged: the server charges
	// that amount or answers PurchaseErrorCodeQuoteExpired
	ProrationTime string             `json:"proration_time"`
	AmountDue     *SubscriptionPrice `json:"amount_due"`
}

type SubscriptionPlanChangeResult struct {
	// SubscriptionPlanChangeStatus*
	Status string `json:"status,omitempty"`
	// the page the bank's confirmation is given on, beside
	// SubscriptionPlanChangeStatusConfirm
	ConfirmUrl string                       `json:"confirm_url,omitempty"`
	Error      *SubscriptionPlanChangeError `json:"error,omitempty"`
}

type SubscriptionPlanChangeCallback connect.ApiCallback[*SubscriptionPlanChangeResult]

// SubscriptionPlanChange charges the plan's card and changes the plan.
func (self *Api) SubscriptionPlanChange(args *SubscriptionPlanChangeArgs, callback SubscriptionPlanChangeCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/subscription/stripe/plan-change", self.apiUrl),
			args,
			self.GetByJwt(),
			&SubscriptionPlanChangeResult{},
			callback,
		)
	})
}
