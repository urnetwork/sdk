//go:build !sidecar_page

package sdk

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func testingRestoreRefusal(reason string, retryDay string) *VerifyStorePurchaseResult {
	return &VerifyStorePurchaseResult{
		Status:   PurchaseReportStatusWrongNetwork,
		Reason:   reason,
		RetryDay: retryDay,
	}
}

// Both stores' reports read the day the server names.
func TestARefusedRestoreReadsTheDayToTryAgain(t *testing.T) {
	api := newTestPaymentApi(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"wrong_network","reason":"account_used_lately","retry_day":"2031-01-24"}`)
	})
	want := time.Date(2031, 1, 24, 0, 0, 0, 0, time.UTC).UnixMilli()

	appleCallback, apple := connect.NewBlockingApiCallback[*VerifyStorePurchaseResult](context.Background())
	api.VerifyAppleTransaction(&VerifyAppleTransactionArgs{SignedTransaction: "header.payload.signature"}, appleCallback)
	playCallback, play := connect.NewBlockingApiCallback[*VerifyStorePurchaseResult](context.Background())
	api.VerifyPlayPurchase(&VerifyPlayPurchaseArgs{ProductId: "supporter", PurchaseToken: "token"}, playCallback)

	for name, c := range map[string]chan connect.ApiCallbackResult[*VerifyStorePurchaseResult]{"apple": apple, "play": play} {
		r := awaitApiResult(t, c, name+" never called back")
		if r.Error != nil {
			t.Fatal(r.Error)
		}
		if !IsPurchaseReportTerminal(r.Result.Status) {
			t.Fatalf("%s: status %q is not terminal", name, r.Result.Status)
		}
		connect.AssertEqual(t, want, PurchaseRestoreRetryDayMillis(r.Result))
	}
}

// The start of the day in UTC: a screen that formats it in UTC writes the
// server's day in every time zone.
func TestTheRetryDayIsTheServersCalendarDay(t *testing.T) {
	for _, day := range []string{"2031-01-01", "2031-12-31", "2032-02-29"} {
		millis := PurchaseRestoreRetryDayMillis(testingRestoreRefusal(PurchaseReportReasonAccountUsedLately, day))
		connect.AssertEqual(t, day+"T00:00:00Z", time.UnixMilli(millis).UTC().Format(time.RFC3339))
	}
}

// Every other answer keeps the line about a different account.
func TestOnlyARestoreThatCanSucceedLaterNamesADay(t *testing.T) {
	for _, result := range []*VerifyStorePurchaseResult{
		nil,
		{},
		// an older server, and an account that keeps its purchase
		testingRestoreRefusal("", ""),
		testingRestoreRefusal("", "2031-01-24"),
		// a reason this app does not know
		testingRestoreRefusal("another_reason", "2031-01-24"),
		// no day, or none that reads as one
		testingRestoreRefusal(PurchaseReportReasonAccountUsedLately, ""),
		testingRestoreRefusal(PurchaseReportReasonAccountUsedLately, "2031-02-30"),
		testingRestoreRefusal(PurchaseReportReasonAccountUsedLately, "2031-01-24T00:00:00Z"),
		testingRestoreRefusal(PurchaseReportReasonAccountUsedLately, "0001-01-01"),
		// answers that are no refusal
		{Status: PurchaseReportStatusCredited, Reason: PurchaseReportReasonAccountUsedLately, RetryDay: "2031-01-24"},
		{Status: PurchaseReportStatusInvalid, Reason: PurchaseReportReasonAccountUsedLately, RetryDay: "2031-01-24"},
	} {
		if millis := PurchaseRestoreRetryDayMillis(result); millis != 0 {
			t.Errorf("%+v names the day %d", result, millis)
		}
	}
}

func TestSeveralRefusedPurchasesNameTheEarliestDay(t *testing.T) {
	for _, test := range []struct {
		dayMillis      int64
		otherDayMillis int64
		want           int64
	}{
		{dayMillis: 0, otherDayMillis: 0, want: 0},
		{dayMillis: 1000, otherDayMillis: 0, want: 1000},
		{dayMillis: 0, otherDayMillis: 1000, want: 1000},
		{dayMillis: 1000, otherDayMillis: 2000, want: 1000},
		{dayMillis: 2000, otherDayMillis: 1000, want: 1000},
		{dayMillis: -1, otherDayMillis: -1, want: 0},
	} {
		if millis := PurchaseRestoreEarlierRetryDayMillis(test.dayMillis, test.otherDayMillis); millis != test.want {
			t.Errorf("%+v: got %d", test, millis)
		}
	}
}
