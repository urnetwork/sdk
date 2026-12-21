package sdk

import (
	"encoding/json"
	"testing"
)

// decodeTestBalance decodes a /subscription/balance body the way the api does.
func decodeTestBalance(t *testing.T, body string) *SubscriptionBalanceResult {
	t.Helper()
	var result SubscriptionBalanceResult
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	return &result
}

func TestSubscriptionBalanceResultDecodesGuest(t *testing.T) {
	if !decodeTestBalance(t, `{"guest": true}`).Guest {
		t.Fatal(`"guest": true did not decode`)
	}
	if decodeTestBalance(t, `{"balance_byte_count": 1}`).Guest {
		t.Fatal("an older server's balance (no guest) decoded as a guest")
	}
}
