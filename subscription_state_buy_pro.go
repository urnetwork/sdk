//go:build !ios_extension && !sidecar_page

package sdk

// The button that sells Pro beside the plan (SubscriptionStateTracker.GetBuyProOffer),
// one rule for every app and ur.io (owner, 2026-12-22: a user is never kept
// from paying; people who have Pro can buy more, on the Account screen only).
//
//   - The network is a Team: no button. The Team's own plan takes the place of
//     Pro, and the server refuses to start a payment for it. A store's sheet
//     takes the money before the server hears of it, so an app also asks
//     CanBuyPro right before it opens one, wherever the tap came from.
//   - The plan is Free, or not known (its read is on its way, or failed): Get
//     Pro, the button there always was. A read that failed never hides it.
//   - The plan is Pro: one quiet button on the Account screen, and nowhere
//     else. The connect screen and the data notices stay free of offers for
//     people with Pro.
//     A monthly card plan changes to yearly, for the difference now. A month
//     bought beside other paid time (paid_ahead) keeps its days: the year costs
//     its full price and starts after them.
//     Any other plan gets one more year. It reads Renew when Pro ends by
//     itself, and Add a year when a store renews it.
//   - The line under the button says that the new year starts when the current
//     time ends, only while the server says so (paid_time_end). With only a
//     trial, a grant or a grace period left the year starts now, and there is
//     no line.
//   - A yearly card plan that renews gets its extra year in a coin alone
//     (CryptoOnly): the server refuses a second card year, so a double tap
//     can't charge twice. While the store has not said whether it renews, the
//     plans open and the server decides.
//   - No button when nothing could be sold: a coin alone while no coin is
//     offered; and while a payment is failing, as the payment failed notice
//     has the ways to pay.
//   - No button for someone with Pro against an older server, which doesn't say
//     store_overlap_added: there a new year starts at once, so the days already
//     paid for would be paid twice, and the change to yearly has no route.
//
// An App Store or Google Play build sells its own store's plan alone, and a
// store counts its year from the day of the purchase. So its button never says
// when a new year starts, and:
//
//   - This store's yearly plan that renews: no button, the store can't sell it
//     twice. One the user turned off: Renew, which turns it on again.
//   - This store's monthly plan: Change to yearly, by the store, which shows
//     what it charges itself. The change of a card plan has nothing to do with it.
//   - Pro from anywhere else: the server adds the days that run beside the time
//     already paid for (store_overlap_added), so nobody loses paid time. It
//     reads Renew or Add a year by the same rule as everywhere else.
//
// js/src/utils/subscription_state.ts is the TypeScript twin, and
// js/test/buy_pro_offer_vectors.json holds the vectors both replay.

import (
	"runtime"
	"slices"
)

// What the button does (BuyProOffer.Kind).
const (
	// opens the plans, for someone without Pro or whose plan is not known
	BuyProKindGetPro = "get_pro"
	// opens the plans, for someone with Pro: one more year
	BuyProKindAddYear = "add_year"
	// opens the change of a monthly plan to yearly
	BuyProKindChangeToYearly = "change_to_yearly"
)

// The localizations keys of the button and the line under it.
const (
	BuyProLabelGetPro         = "get_pro"
	BuyProLabelRenew          = "crypto_term_renew"
	BuyProLabelAddYear        = "buy_pro_add_year"
	BuyProLabelChangeToYearly = "buy_pro_change_to_yearly"
	BuyProNoteNewYear         = "buy_pro_new_year_note"
	BuyProNoteDifference      = "buy_pro_difference_note"
	BuyProNoteNewPlan         = "buy_pro_new_plan_note"
)

// The button that sells Pro beside the plan.
type BuyProOffer struct {
	// BuyProKind*
	Kind string
	// the button's localizations key
	LabelKey string
	// the localizations key of the line under it, "" for none
	NoteKey string
	// only a coin can pay for it: the button opens the crypto payment, not the
	// plans
	CryptoOnly bool
}

// BuyProOfferFor is the button for the shown plan (ShownPlan*) with the balance
// and the details at nowMillis, either of them nil while not yet read. nil for
// no button. cryptoPaySupported: this app sells crypto (no App Store or Google
// Play build does).
func BuyProOfferFor(
	shownPlan string,
	balance *SubscriptionBalanceResult,
	details *SubscriptionDetailsResult,
	cryptoPaySupported bool,
	nowMillis int64,
) *BuyProOffer {
	appStore := subscriptionStateAppStore(cryptoPaySupported, runtime.GOOS)
	return buyProOfferFor(shownPlan, balance, details, cryptoPaySupported, appStore, nowMillis)
}

// BuyProOfferFor in a build of appStore (subscriptionStateAppStore).
func buyProOfferFor(
	shownPlan string,
	balance *SubscriptionBalanceResult,
	details *SubscriptionDetailsResult,
	cryptoPaySupported bool,
	appStore string,
	nowMillis int64,
) *BuyProOffer {
	if balance != nil && balance.Team {
		return nil
	}
	if shownPlan != ShownPlanPro {
		return &BuyProOffer{Kind: BuyProKindGetPro, LabelKey: BuyProLabelGetPro}
	}
	if balance == nil || !balance.StoreOverlapAdded || balance.PaymentPastDue != nil {
		return nil
	}
	windows := buyProWindows(details, nowMillis)
	if appStore != "" {
		return buyProStoreOffer(balance, windows, appStore)
	}

	cardRenews := false
	for _, window := range windows {
		if !proEndingWindowRenews(window) {
			continue
		}
		if proEndingStoreKey(window.Store) != otherPlanStoreStripe {
			continue
		}
		if window.AutoRenewKnown {
			cardRenews = true
		}
		if buyProCadence(window) == SubscriptionCadenceMonthly && !buyProCardPlanEnds(balance) {
			offer := &BuyProOffer{
				Kind:     BuyProKindChangeToYearly,
				LabelKey: BuyProLabelChangeToYearly,
				NoteKey:  BuyProNoteDifference,
			}
			if window.PaidAhead {
				offer.NoteKey = BuyProNoteNewYear
			}
			return offer
		}
	}
	if cardRenews && !buyProCoinOffered(balance, cryptoPaySupported) {
		return nil
	}
	offer := &BuyProOffer{
		Kind:       BuyProKindAddYear,
		LabelKey:   buyProYearLabel(windows),
		CryptoOnly: cardRenews,
	}
	if nowMillis < subscriptionStateMillis(balance.PaidTimeEnd) {
		offer.NoteKey = BuyProNoteNewYear
	}
	return offer
}

// BuyProPlanNoteFor is the localizations key of the line under the button that
// buys a plan on the plans, "" for none: the plan starts when the time already
// paid for ends, while the server says that there is some (paid_time_end). A
// year says so however it is paid for. A month says so for a card, the only way
// to pay for one. An App Store or Google Play build never says it: its store
// starts a plan on the day of the purchase.
func BuyProPlanNoteFor(
	balance *SubscriptionBalanceResult,
	yearly bool,
	card bool,
	cryptoPaySupported bool,
	nowMillis int64,
) string {
	return buyProPlanNoteFor(balance, yearly, card, subscriptionStateAppStore(cryptoPaySupported, runtime.GOOS), nowMillis)
}

// BuyProPlanNoteFor in a build of appStore (subscriptionStateAppStore).
func buyProPlanNoteFor(balance *SubscriptionBalanceResult, yearly bool, card bool, appStore string, nowMillis int64) string {
	if appStore != "" || balance == nil || subscriptionStateMillis(balance.PaidTimeEnd) <= nowMillis {
		return ""
	}
	switch {
	case yearly:
		return BuyProNoteNewYear
	case card:
		return BuyProNoteNewPlan
	}
	return ""
}

// The button in an App Store or Google Play build for someone with Pro (the
// rules in the file comment).
func buyProStoreOffer(balance *SubscriptionBalanceResult, windows []*SubscriptionDetail, appStore string) *BuyProOffer {
	for _, window := range windows {
		if proEndingStoreKey(window.Store) != appStore {
			continue
		}
		switch {
		case !proEndingWindowRenews(window):
			return &BuyProOffer{Kind: BuyProKindAddYear, LabelKey: BuyProLabelRenew}
		case buyProCadence(window) == SubscriptionCadenceMonthly:
			return &BuyProOffer{Kind: BuyProKindChangeToYearly, LabelKey: BuyProLabelChangeToYearly}
		}
		return nil
	}
	if buyProStoreBills(balance, appStore) {
		return nil
	}
	return &BuyProOffer{Kind: BuyProKindAddYear, LabelKey: buyProYearLabel(windows)}
}

// The label of the button that buys one more year: Renew when Pro ends by
// itself, Add a year when a store renews it, or when it is not known whether
// one does.
func buyProYearLabel(windows []*SubscriptionDetail) string {
	if len(windows) == 0 || slices.ContainsFunc(windows, proEndingWindowRenews) {
		return BuyProLabelAddYear
	}
	return BuyProLabelRenew
}

// The details' entries whose time has not ended.
func buyProWindows(details *SubscriptionDetailsResult, nowMillis int64) []*SubscriptionDetail {
	windows := []*SubscriptionDetail{}
	if details == nil || details.Subscriptions == nil {
		return windows
	}
	for i := 0; i < details.Subscriptions.Len(); i += 1 {
		detail := details.Subscriptions.Get(i)
		if detail == nil {
			continue
		}
		if endMillis, ok := proEndingMillis(detail.EndTime); ok && endMillis <= nowMillis {
			continue
		}
		windows = append(windows, detail)
	}
	return windows
}

func buyProCadence(detail *SubscriptionDetail) string {
	return proEndingStoreKey(detail.Cadence)
}

func buyProCoinOffered(balance *SubscriptionBalanceResult, cryptoPaySupported bool) bool {
	return cryptoPaySupported && balance != nil && balance.CryptoAssets != nil && 0 < balance.CryptoAssets.Len()
}

// The other-plan notice after a crypto payment is about the card plan: it asks
// the user to cancel it, or says that we turned its renewal off, so nothing may
// ask to keep it. After a card payment the card plan of the details is the later
// of the two, which goes on.
func buyProCardPlanEnds(balance *SubscriptionBalanceResult) bool {
	if balance == nil {
		return false
	}
	notice := otherPlanNoticeFor(balance.CryptoOtherPlan, OtherPlanMessageRenewalOff, otherPlanRenewsMessage, "")
	return notice != nil && notice.Store == otherPlanStoreStripe
}

// The store bills this network now, by the balance.
func buyProStoreBills(balance *SubscriptionBalanceResult, store string) bool {
	if balance == nil || balance.Subscriptions == nil {
		return false
	}
	for i := 0; i < balance.Subscriptions.Len(); i += 1 {
		if subscription := balance.Subscriptions.Get(i); subscription != nil && proEndingStoreKey(subscription.Store) == store {
			return true
		}
	}
	return false
}
