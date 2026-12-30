//go:build !sidecar_page

package sdk

// When a refused "Restore purchases" is worth another try, and from which day.
//
// A plan bought on a guest account with no sign-in stays there while the
// account is in use. When its phone is lost, the server moves the plan with a
// restore once the account went unused for 30 days, and until then its
// wrong_network answer names the first day that can succeed. The screen draws
// that day in place of the line about a different account.

import "time"

// PurchaseReportReasonAccountUsedLately: the purchase is on a guest account
// with no sign-in that was used in the last 30 days
// (VerifyStorePurchaseResult.Reason).
const PurchaseReportReasonAccountUsedLately = "account_used_lately"

// PurchaseRestoreRetryDayMillis is the day a restore can succeed for a purchase
// it was refused, as the unix millis of the day's start in UTC, or 0 when the
// answer names none. It is a calendar day, the same one everywhere: a screen
// writes its month and day in the person's language with the time zone UTC.
func PurchaseRestoreRetryDayMillis(result *VerifyStorePurchaseResult) int64 {
	if result == nil ||
		result.Status != PurchaseReportStatusWrongNetwork ||
		result.Reason != PurchaseReportReasonAccountUsedLately {
		return 0
	}
	day, err := time.Parse(time.DateOnly, result.RetryDay)
	if err != nil {
		return 0
	}
	return max(0, day.UnixMilli())
}

// PurchaseRestoreEarlierRetryDayMillis is the day a restore of several
// purchases names: the earlier of two (PurchaseRestoreRetryDayMillis), where 0
// is none.
func PurchaseRestoreEarlierRetryDayMillis(dayMillis int64, otherDayMillis int64) int64 {
	switch {
	case dayMillis <= 0:
		return max(0, otherDayMillis)
	case otherDayMillis <= 0:
		return dayMillis
	default:
		return min(dayMillis, otherDayMillis)
	}
}
