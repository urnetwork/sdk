//go:build !ios_extension

package sdk

// sidecar_compute_errors.go -- why something that costs money could not be done, as
// the plan sheets and the providers' page tell it.

import (
	"context"
	"errors"
)

// Why a payment, a request or a launch did not go through (ErrorId). An app has
// one line of words for each, and SidecarComputeErrorFailed's for one it does
// not know.
const (
	SidecarComputeErrorNone = ""
	// the price, the plan or the period is not what was shown. The sheet has the
	// new one, and the next press takes it
	SidecarComputeErrorOfferChanged = "offer_changed"
	SidecarComputeErrorOffline      = "offline"
	// the service answered with nothing usable
	SidecarComputeErrorFailed = "failed"
	SidecarComputeErrorBusy   = "rate_limited"
	// the answer to a change that may have charged was lost. The plan shown is
	// the one read after it
	SidecarComputeErrorUnanswered = "unanswered"

	SidecarComputeErrorMayNotBuy   = "may_not_buy"
	SidecarComputeErrorSalesClosed = "sales_closed"
	// as SidecarComputeReasonPlansClosed, found after the press
	SidecarComputeErrorPlansClosed = "plans_closed"
	// as SidecarComputeReasonOwnStorage, found after the press
	SidecarComputeErrorOwnStorage  = "own_storage"
	SidecarComputeErrorOtherStore  = "other_store"
	SidecarComputeErrorCurrentPlan = "current_plan"
	// a plan was just paid for on another page, another device's or another member's,
	// so this one was not sold. It shows once its payment is recorded
	SidecarComputeErrorPlanPaid = "plan_paid"
	// the network may hold no more credits, or buy no more today
	SidecarComputeErrorBalanceCap = "balance_cap"
	SidecarComputeErrorDailyLimit = "daily_limit"
	// a guest network, which nothing can sign back in to. It is asked to
	// (SidecarComputePurchaseSignIn), so this is for a request alone
	SidecarComputeErrorGuest = "guest_sign_in_required"
	// whether the network is a guest's could not be read
	SidecarComputeErrorGuestUnknown = "guest_unknown"

	// this device couldn't write the payment down, so nothing opened and nothing was
	// charged: its storage is full, or can't be written
	SidecarComputeErrorNotKept = "not_kept"

	// no browser opened. The page's address is there to copy
	SidecarComputeErrorNoBrowser = "no_browser"

	// the store did not answer, or refused to open the purchase
	SidecarComputeErrorStore = "store_failed"
	// the store has no such plan for this account
	SidecarComputeErrorStoreMissing = "store_missing"
	// the store is still finishing an earlier purchase
	SidecarComputeErrorStorePending = "store_purchase_pending"
	// the store's account pays for another network's plan
	SidecarComputeErrorStoreOtherNetwork = "store_other_network"
	// the plan in force was bought with another account of the store
	SidecarComputeErrorStoreOtherAccount = "store_other_account"
	// the store's account pays for two plans of this network, and one must end
	// in the store first
	SidecarComputeErrorStoreTwoPlans = "store_two_plans"

	// after a charge: the purchase belongs to another network, which gets it
	SidecarComputeErrorPaidOtherNetwork = "paid_other_network"
	// after a charge: the store's proof was not accepted. Support can look it up
	SidecarComputeErrorPaidNotAccepted = "paid_not_accepted"

	// nothing of the credit goes back to a card: it was spent, or its days to ask
	// are over
	SidecarComputeErrorNotRefundable = "not_refundable"
	// only an Owner or a Billing admin gives a credit back
	SidecarComputeErrorMayNotRefund = "may_not_refund"

	// pay as you go is not turned on while an invoice of it is unpaid
	SidecarComputeErrorInvoiceUnpaid = "invoice_unpaid"
	// the service takes this from a recent sign-in alone: signing in again helps
	SidecarComputeErrorSignInAgain = "sign_in_again"
	// another member's card pays for the plan, who alone changes it
	SidecarComputeErrorPlanPayer = "plan_payer"
	// no card paid for anything yet, so the card company has no page for it
	SidecarComputeErrorNoCustomer = "no_customer"

	// T67: the enclave's terms are not the ones chosen
	SidecarComputeErrorTermsChanged = "terms_changed"
	// the enclave's privacy tier is off, by the person or their network
	SidecarComputeErrorTierOff = "tier_off"
	// the network's compute is paused, and nothing that costs starts. The service
	// never says why: support helps
	SidecarComputeErrorHold = "hold"
	// the balance doesn't cover the 30 days that the mail indexer sets aside. Nothing
	// was started: add credit, or start without them
	SidecarComputeErrorCreditFirst = "credit_first"
	// a cloud computer counts as a device, and as many as the plan allows at once
	// (SidecarComputeLaunch.DeviceLimit) are in use. Nothing was started or paid
	SidecarComputeErrorDeviceLimit = "device_limit"
)

// A refusal's code as the sdk or the server names it, as the id an app has
// words for.
func sidecarComputeErrorIdOf(code string) string {
	switch code {
	case "manage_in_store", "store_tier":
		// a daemon or a service of before the rule that a payment is taken here
		return SidecarComputeErrorOtherStore
	case "plan_in_store":
		return SidecarComputeErrorOtherStore
	case "plan_moved":
		return SidecarComputeErrorOfferChanged
	case "monthly_on":
		return SidecarComputeErrorCurrentPlan
	case "may_not_buy", "role_required", "credential_refused":
		return SidecarComputeErrorMayNotBuy
	case SidecarComputeErrorSalesClosed, SidecarComputeErrorPlansClosed, SidecarComputeErrorPlanPaid, SidecarComputeErrorOwnStorage, SidecarComputeErrorBalanceCap, SidecarComputeErrorDailyLimit,
		SidecarComputeErrorBusy, SidecarComputeErrorGuest, SidecarComputeErrorInvoiceUnpaid,
		SidecarComputeErrorSignInAgain, SidecarComputeErrorPlanPayer:
		return code
	}
	return SidecarComputeErrorFailed
}

// Why a source of the plan sheets could not do what was asked. A source
// returns it for what a sheet tells apart; any other error is a failure whose
// request may have arrived.
type sidecarComputeActError struct {
	// a SidecarComputeError* value
	id string
	// the request was refused, or never left, so nothing was done
	refused bool
	// past a limit (SidecarComputeErrorBalanceCap, SidecarComputeErrorDailyLimit):
	// the most that can be bought now, or how long until something can. 0 when
	// it was not said
	maxNanoUsd  int64
	retryMillis int64
	// all of the plan's devices are in use (SidecarComputeErrorDeviceLimit): how many it
	// lets connect at once
	deviceLimit int64
}

func (self *sidecarComputeActError) Error() string {
	return "compute: " + self.id
}

// What an error of a source tells: its id, and whether nothing was done.
func sidecarComputeActErrorOf(err error) (id string, refused bool) {
	var actError *sidecarComputeActError
	if errors.As(err, &actError) {
		return actError.id, actError.refused
	}
	var readError *sidecarReadError
	if errors.As(err, &readError) {
		switch {
		case readError.offline:
			return SidecarComputeErrorOffline, false
		case readError.id != "":
			return readError.id, false
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return SidecarComputeErrorOffline, false
	}
	return SidecarComputeErrorFailed, false
}
