package sdk

// The other-plan notice (SubscriptionState.OtherPlan), one rule for every app
// (owner, 2026-12-22: a crypto payment is never refused because of another
// plan; once it is credited, the other plan is canceled for the user where we
// can, and a banner says so or asks the user to cancel it).
//
// The server decides that there is something to say and sends it on the balance
// as crypto_other_plan, only after the crypto payment is credited:
//
//   - renewal_off true: we turned the other plan's renewal off. The notice says
//     so, has no action, and the user can close it. A closed one stays closed
//     on this device (SubscriptionStateTracker.CloseOtherPlanNotice), named by
//     the plan's store and the payment's credit time, so a later payment's
//     notice shows again.
//   - renewal_off false: the other plan still renews, and only the user can stop
//     it. The notice names its store and opens the page where the plan is
//     canceled. It can't be closed; the server leaves it out once the plan no
//     longer renews. When the server turns that renewal off after all, the
//     other form shows, closed or not before.
//
// While it shows for a store, the payment failed notice of the same store does
// not: one would ask the user to keep the plan the other asks to cancel.
//
// An App Store or Google Play build links to its own store's subscription page
// alone. For a plan of any other store its notice is the words, with no action
// (as the payment failed notice is on Google Play).
//
// js/src/utils/subscription_state.ts is the TypeScript twin, and
// js/test/subscription_state_vectors.json holds the vectors both replay.

import (
	"fmt"
)

// The localizations keys of the other-plan notice. Each is a whole sentence:
// the ones that name a store are one key per store, since an article and a case
// around a store's name can't be right in every language.
const (
	// we turned the other plan's renewal off
	OtherPlanMessageRenewalOff = "other_plan_renewal_off"
	// it still renews, by the store that bills it
	OtherPlanMessageRenewsApple  = "other_plan_renews_apple"
	OtherPlanMessageRenewsGoogle = "other_plan_renews_google"
	OtherPlanMessageRenewsCard   = "other_plan_renews_card"
	OtherPlanMessageRenewsGamma  = "other_plan_renews_gamma"
	// the action, while it still renews
	OtherPlanActionCancel = "other_plan_cancel"
)

// The stores as the server names them (CryptoOtherPlan.Store).
const (
	otherPlanStoreStripe = "stripe"
	otherPlanStoreApple  = "apple"
	otherPlanStoreGoogle = "google"
	otherPlanStoreGamma  = "gamma"
)

// The other-plan notice (SubscriptionState.OtherPlan).
type OtherPlanNotice struct {
	// names the plan's store and the crypto payment. An app never has to read
	// it: the tracker keeps the closed one.
	Id string
	// the store that bills the other plan: stripe | apple | google | gamma
	Store string
	// we turned its renewal off: the notice can be closed and has no action.
	// Otherwise it still renews, and the notice can't be closed.
	RenewalOff bool
	// the sentence's localizations key (OtherPlanMessage*)
	MessageKey string
	// what the action (OtherPlanActionCancel) opens, https only: the page where
	// the plan is canceled. "" for no action.
	CancelUrl string
	// CancelUrl is ur.io's Manage subscription, which each app opens signed in,
	// as the payment failed notice's Update payment method does
	CancelOnUrIo bool
}

// The store this build is sold in, whose subscription page is the only one it
// may link to; "" for a build that is sold in none, which may link to any. The
// App Store and Google Play builds are the ones that sell no crypto.
func subscriptionStateAppStore(cryptoPaySupported bool, goos string) string {
	if cryptoPaySupported {
		return ""
	}
	switch goos {
	case "ios", "darwin":
		return otherPlanStoreApple
	case "android":
		return otherPlanStoreGoogle
	}
	return ""
}

// The sentence that asks to cancel a store's plan, "" for a store there is none
// for.
func otherPlanRenewsMessage(store string) string {
	switch store {
	case otherPlanStoreStripe:
		return OtherPlanMessageRenewsCard
	case otherPlanStoreApple:
		return OtherPlanMessageRenewsApple
	case otherPlanStoreGoogle:
		return OtherPlanMessageRenewsGoogle
	case otherPlanStoreGamma:
		return OtherPlanMessageRenewsGamma
	}
	return ""
}

// The other-plan notice the balance calls for in a build of appStore
// (subscriptionStateAppStore), nil for none (the rules in the file comment). A
// closed one is still returned: OtherPlanNoticeShows.
func otherPlanFor(balance *SubscriptionBalanceResult, appStore string) *OtherPlanNotice {
	if balance == nil || balance.CryptoOtherPlan == nil {
		return nil
	}
	plan := balance.CryptoOtherPlan
	creditTimeMillis := subscriptionStateMillis(plan.CreditTime)
	if creditTimeMillis <= 0 {
		// no payment is credited
		return nil
	}
	store := proEndingStoreKey(plan.Store)
	notice := &OtherPlanNotice{
		Id:         fmt.Sprintf("%s@%d", store, creditTimeMillis),
		Store:      store,
		RenewalOff: plan.RenewalOff,
		MessageKey: OtherPlanMessageRenewalOff,
	}
	if notice.RenewalOff {
		return notice
	}
	notice.MessageKey = otherPlanRenewsMessage(store)
	if notice.MessageKey == "" {
		return nil
	}
	if appStore == "" || appStore == store {
		notice.CancelUrl = subscriptionStateUrl(plan.ManageUrl)
		notice.CancelOnUrIo = notice.CancelUrl != "" && store == otherPlanStoreStripe
	}
	return notice
}

// OtherPlanNoticeShows is whether an app shows the notice: always while the
// other plan still renews, and until the user closes it once we turned the
// renewal off. closedId is the Id of the notice closed last, "" for none. False
// for nil. SubscriptionStateTracker applies it, so the OtherPlan it hands out
// is the one to show.
func OtherPlanNoticeShows(notice *OtherPlanNotice, closedId string) bool {
	if notice == nil {
		return false
	}
	return !notice.RenewalOff || notice.Id != closedId
}
