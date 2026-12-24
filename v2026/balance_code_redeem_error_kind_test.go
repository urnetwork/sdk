package sdk

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A redeem whose call failed carries the call's kind and wait in its
// classification (B-6), as js's transport_error does, so an app words a busy
// server or a refusal before sending rather than "check your balance"; a
// redeem the server answered carries none.
func TestRedeemBalanceCodeAndClassifyCarriesTheCallsKind(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		retryAfter string
		body       string
		outcome    string
		kind       string
		millis     int64
	}{
		{name: "credited", status: http.StatusOK, body: `{"transfer_balance":{"balance_byte_count":1000000000}}`, outcome: BalanceCodeRedeemOutcomeRedeemed},
		{name: "busy", status: http.StatusServiceUnavailable, retryAfter: "1", body: `{"error":"synthetic","code":"idempotency_unavailable"}`, outcome: BalanceCodeRedeemOutcomeUnknown, kind: ApiErrorKindRetryShortly, millis: 1000},
		{name: "lost", status: http.StatusConflict, body: `{"error":"synthetic","code":"idempotency_outcome_unknown"}`, outcome: BalanceCodeRedeemOutcomeUnknown, kind: ApiErrorKindOutcomeUnknown},
	}
	for _, c := range cases {
		api := newTestPaymentApi(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/subscription/redeem-balance-code":
				w.Header().Set("Content-Type", "application/json")
				if c.retryAfter != "" {
					w.Header().Set("Retry-After", c.retryAfter)
				}
				w.WriteHeader(c.status)
				fmt.Fprint(w, c.body)
			case "/account/balance-codes":
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, balanceCodeRedeemTestNoList)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		callback, results := connect.NewBlockingApiCallback[*BalanceCodeRedeemClassification](context.Background())
		api.RedeemBalanceCodeAndClassify(balanceCodeRedeemTestTyped, callback)
		r := awaitApiResult(t, results, c.name+": never answered")
		if r.Error != nil || r.Result == nil {
			t.Fatalf("%s: error %v, result %v", c.name, r.Error, r.Result)
		}
		if r.Result.Outcome != c.outcome || r.Result.ErrorKind != c.kind || r.Result.RetryAfterMillis != c.millis {
			t.Errorf("%s: %s with kind %q and wait %d, want %s with %q and %d", c.name, r.Result.Outcome, r.Result.ErrorKind, r.Result.RetryAfterMillis, c.outcome, c.kind, c.millis)
		}
	}
}
