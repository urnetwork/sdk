package sdk

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The header the server reads the key from (connect.UrIdempotencyKeyHeader),
// named here so the test also runs against an sdk without keys, where it
// fails.
const apiIdempotencyTestKeyHeader = "X-UR-Idempotency-Key"

// The idempotency keys a test server received for one path, in order.
type apiIdempotencyTestKeys struct {
	stateLock sync.Mutex
	keys      []string
}

func (self *apiIdempotencyTestKeys) add(key string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.keys = append(self.keys, key)
	return len(self.keys)
}

func (self *apiIdempotencyTestKeys) seen() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.keys...)
}

// A message, a mint and a redeem whose first request got no answer (another
// copy of it in progress) are retried inside the call with the call's key, so
// a server that deduplicates answers the retry with what the first request
// did; a call made again, as a user who tries again makes it, is a new
// operation with a new key.
func TestApiCallRetriesItsUnknownOutcomeWithItsKey(t *testing.T) {
	for _, c := range []struct {
		path   string
		answer string
		call   func(api *Api) error
	}{
		{
			path:   "/auth/verify-send",
			answer: `{"user_auth":"synthetic@example.com"}`,
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*AuthVerifySendResult](context.Background())
				api.AuthVerifySend(&AuthVerifySendArgs{UserAuth: "synthetic@example.com"}, callback)
				return awaitApiResult(t, results, "verify-send never answered").Error
			},
		},
		{
			path:   "/network/auth-client",
			answer: `{"by_client_jwt":"synthetic"}`,
			call: func(api *Api) error {
				_, err := api.AuthNetworkClientSync(&AuthNetworkClientArgs{DeviceDescription: "retry", DeviceSpec: "retry"})
				return err
			},
		},
		{
			path:   "/subscription/redeem-balance-code",
			answer: `{"transfer_balance":{"balance_byte_count":1000000000}}`,
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*RedeemBalanceCodeResult](context.Background())
				api.RedeemBalanceCode(&RedeemBalanceCodeArgs{Secret: "synthetic-code"}, callback)
				return awaitApiResult(t, results, "redeem never answered").Error
			},
		},
	} {
		keys := &apiIdempotencyTestKeys{}
		_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != c.path {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			io.Copy(io.Discard, r.Body)
			if keys.add(r.Header.Get(apiIdempotencyTestKeyHeader)) == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"error":"synthetic","code":"idempotency_in_progress"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, c.answer)
		}))
		if err := c.call(api); err != nil {
			t.Fatalf("%s: the call whose first request met a copy in progress failed: %v", c.path, err)
		}
		if err := c.call(api); err != nil {
			t.Fatalf("%s: the call made again failed: %v", c.path, err)
		}
		seen := keys.seen()
		if len(seen) != 3 || seen[0] == "" || seen[1] != seen[0] || seen[2] == "" || seen[2] == seen[0] {
			t.Fatalf("%s: keys %v, want the retry inside the call to repeat its key and the call made again to carry a new one", c.path, seen)
		}
	}
}
