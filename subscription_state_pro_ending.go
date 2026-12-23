//go:build !sidecar_page

package sdk

// The Pro-ending notice (SubscriptionState.ProEnding), one rule for every app
// (the monetize spec, 2026-12-15: D4, its addendum, the cross-app rules and
// parity P5 to P8, P15 and P21). Before it each app kept its own copy, and the
// copies disagreed on unknown renewals, monthly windows, several windows and
// the crypto floor.
//
// A year of Pro that will not renew on its own shows a banner with Renew from
// 14 days before it ends, and may post one local notification then:
//
//   - A window renews unless the store said it will not: auto_renew false, or
//     cancel_at_period_end. An unknown renewal (auto_renew null, a store
//     lookup that failed) renews, for every store, gamma included (P5); the
//     server answers false itself for gift, manual, coin and x402 windows. An
//     App Store family member's Pro (apple_family) renews with the
//     organizer's subscription.
//   - Several windows (P21): only the current ones count, those that end after
//     now. If any of them renews, Pro does not end. Otherwise Pro ends at the
//     latest end among them.
//   - Only a year (P6), as the words are "Your year of Pro ends {date}": a
//     window in a store's free trial keeps the notice away (the trial's status
//     line and reminder speak for it), and so does a window that ends last
//     but is not a year. A gift, manual, coin or other one-time window is a
//     year unless its cadence is monthly; a store subscription (stripe, apple,
//     google, gamma) only when its cadence is yearly. On a tie the year
//     decides, and among years the one not paid in a coin, which keeps its
//     notification.
//   - A year paid in a coin ends at the end of its grace, the window's
//     end_time, which is the balance's CryptoTerm.GraceEndTime (the D4
//     addendum; the date the server's pro_ending email names). It is never
//     prompted before its paid term ends (CryptoTerm.TermEndTime, P8), and
//     without the balance's crypto term for that window it is not prompted at
//     all.
//   - The notification (P7) posts for a gift, manual, google, apple, stripe or
//     gamma window only: never a coin's (the server emails at 14 and 2 days,
//     and the crypto renewal notice is never a system notification) nor
//     x402's.
//   - One renewal notice per screen (P15): the banner gives way only on a
//     screen where the crypto term's own notice (crypto_term_ended_notice) is
//     visible.
//
// The details not read yet, or a plan-less balance, is no end: a failed read
// never makes one. ProEnding itself does not move with the clock (the
// tracker's listener fires on changes of state only), so whether the banner
// and the notification are due now is ProEndingBannerShows and
// ProEndingNotificationDue. js/src/utils/subscription_state.ts is the
// TypeScript twin, and js/test/subscription_state_vectors.json holds the
// vectors both replay.

import (
	"strings"
	"time"
)

// The localizations keys of the Pro-ending banner and notification: the title
// with {date} (the end, in the platform's medium date style), and the body.
const (
	ProEndingTitle = "pro_ending_title"
	ProEndingBody  = "pro_ending_body"
)

// How long before Pro ends the banner and the notification start.
const proEndingLead = 14 * 24 * time.Hour

// The details' end_time of a coin's window and the balance's
// crypto_term.grace_end_time name the same moment when they are this close.
const proEndingCryptoTermMatch = time.Minute

// A year of Pro that will not renew on its own (SubscriptionState.ProEnding).
type ProEndingStatus struct {
	// the store (market) of the window whose end it is, as the server names
	// it: "gift", "manual", "solana", "zcash", "stripe", "apple", "google",
	// "gamma", ... The app's Renew goes by it.
	Store string
	// when Pro ends, unix milliseconds: the window's end_time, which for a
	// year paid in a coin is the end of its grace
	EndTimeMillis int64
	// when the banner and the notification may start, unix milliseconds: 14
	// days before the end, and for a year paid in a coin never before its
	// paid term ends (CryptoTerm.TermEndTime)
	NoticeTimeMillis int64
	// a year paid in a coin
	Crypto bool
	// the end may post the one local notification at NoticeTimeMillis, when
	// the app's "Data and plan alerts" switch is on and notifications are
	// already allowed: a gift, manual, google, apple, stripe or gamma window.
	// Never a coin's or x402's.
	NotificationAllowed bool
}

// The store of an App Store family member's Pro, which renews with the
// organizer's subscription (the server answers no renewal for it).
const proEndingStoreAppleFamily = "apple_family"

// A store's id as the rules compare it.
func proEndingStoreKey(store string) string {
	return strings.ToLower(strings.TrimSpace(store))
}

// The stores that bill again by default: their windows are a year only when
// the store says yearly.
func proEndingStoreSubscription(store string) bool {
	switch store {
	case "stripe", "apple", "google", "gamma":
		return true
	}
	return false
}

// A coin's market (CryptoTerm.Market): a year paid once in that coin.
func proEndingStoreCoin(store string) bool {
	return store != "" && CryptoPaidAsset(store, "") != ""
}

// The stores whose end may post the local notification (P7).
func proEndingStoreNotifies(store string) bool {
	switch store {
	case "gift", "manual", "google", "apple", "stripe", "gamma":
		return true
	}
	return false
}

// Whether the window renews: unknown renews, for every store (P5).
func proEndingWindowRenews(detail *SubscriptionDetail) bool {
	if proEndingStoreKey(detail.Store) == proEndingStoreAppleFamily {
		return true
	}
	if detail.CancelAtPeriodEnd {
		return false
	}
	return !detail.AutoRenewKnown || detail.AutoRenew
}

// Whether the window is a year of Pro (P6). The trial is checked apart.
func proEndingWindowIsYear(detail *SubscriptionDetail) bool {
	cadence := strings.ToLower(strings.TrimSpace(detail.Cadence))
	if proEndingStoreSubscription(proEndingStoreKey(detail.Store)) {
		return cadence == SubscriptionCadenceYearly
	}
	return cadence != SubscriptionCadenceMonthly
}

// The unix milliseconds of an RFC 3339 time, and false when it does not parse.
func proEndingMillis(value string) (int64, bool) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
	if err != nil {
		return 0, false
	}
	return t.UnixMilli(), true
}

// The Pro-ending notice the balance and the details call for at nowMillis,
// nil for none (the rules in the file comment).
func proEndingFor(balance *SubscriptionBalanceResult, details *SubscriptionDetailsResult, nowMillis int64) *ProEndingStatus {
	if balance == nil || balance.CurrentSubscription == nil || details == nil || details.Subscriptions == nil {
		return nil
	}
	// the window whose end is the end of Pro
	var last *SubscriptionDetail
	var lastEndMillis int64
	var lastYear bool
	for i := 0; i < details.Subscriptions.Len(); i += 1 {
		detail := details.Subscriptions.Get(i)
		if detail == nil {
			continue
		}
		endMillis, ok := proEndingMillis(detail.EndTime)
		if !ok {
			// a window whose end is not known: neither is the end of Pro
			return nil
		}
		if endMillis <= nowMillis {
			// ended: it holds nothing back, renewing or not
			continue
		}
		if proEndingWindowRenews(detail) || detail.Trial != nil {
			return nil
		}
		year := proEndingWindowIsYear(detail)
		switch {
		case last == nil, lastEndMillis < endMillis:
		case lastEndMillis == endMillis && year && !lastYear:
		case lastEndMillis == endMillis && year && proEndingStoreCoin(proEndingStoreKey(last.Store)) &&
			!proEndingStoreCoin(proEndingStoreKey(detail.Store)):
		default:
			continue
		}
		last = detail
		lastEndMillis = endMillis
		lastYear = year
	}
	if last == nil || !lastYear {
		return nil
	}

	store := proEndingStoreKey(last.Store)
	ending := &ProEndingStatus{
		Store:            last.Store,
		EndTimeMillis:    lastEndMillis,
		NoticeTimeMillis: lastEndMillis - proEndingLead.Milliseconds(),
	}
	if proEndingStoreCoin(store) {
		ending.Crypto = true
		// the window's crypto term, from the balance; without it there is no
		// crypto prompt (P8)
		term := balance.CryptoTerm
		if term == nil {
			return nil
		}
		graceEndMillis, ok := proEndingMillis(term.GraceEndTime)
		if !ok {
			return nil
		}
		termEndMillis, ok := proEndingMillis(term.TermEndTime)
		if !ok {
			return nil
		}
		if d := graceEndMillis - lastEndMillis; d <= -proEndingCryptoTermMatch.Milliseconds() || proEndingCryptoTermMatch.Milliseconds() <= d {
			// a term of another window
			return nil
		}
		ending.NoticeTimeMillis = max(ending.NoticeTimeMillis, termEndMillis)
	}
	ending.NotificationAllowed = !ending.Crypto && proEndingStoreNotifies(store)
	return ending
}

// ProEndingBannerShows is whether an app shows the Pro-ending banner now: from
// ending's NoticeTimeMillis until its end. cryptoTermNoticeOnScreen: the
// crypto term's own renewal notice (CryptoTermNoticeDue) is visible on the
// screen the banner would be on, which then shows that one alone (P15). The
// app's close for the rest of the UTC day is the app's. False for nil.
func ProEndingBannerShows(ending *ProEndingStatus, cryptoTermNoticeOnScreen bool, nowMillis int64) bool {
	if ending == nil || cryptoTermNoticeOnScreen {
		return false
	}
	return ending.NoticeTimeMillis <= nowMillis && nowMillis < ending.EndTimeMillis
}

// ProEndingNotificationDue is whether ending's one local notification is due
// now: allowed (NotificationAllowed), from NoticeTimeMillis until the end. An
// app that schedules ahead schedules it for NoticeTimeMillis instead. Either
// way it posts once per end (EndTimeMillis), only with the app's "Data and
// plan alerts" switch on and notifications already allowed, and is withdrawn
// when the end changes or goes. False for nil.
func ProEndingNotificationDue(ending *ProEndingStatus, nowMillis int64) bool {
	if ending == nil || !ending.NotificationAllowed {
		return false
	}
	return ending.NoticeTimeMillis <= nowMillis && nowMillis < ending.EndTimeMillis
}
