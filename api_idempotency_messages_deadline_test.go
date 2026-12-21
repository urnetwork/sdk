//go:build !ios_extension

// The deadline of the api's message and code calls (the server's group A
// routes). The test shortens the call's operation (idempotentOperationSettings),
// so it builds only against an sdk with operations (connect api_idempotency.go).
package sdk

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A call whose outcome is still unknown at its deadline (every request meets
// another copy in progress) fails as its operation's failure, after requests
// that all carried its key, and nothing is sent under that key after it; the
// call made after it carries a new key.
func TestApiMessageAndCodeCallsFailAtTheirDeadline(t *testing.T) {
	for _, c := range apiIdempotencyMessageTestCalls(t) {
		func() {
			keys := &apiIdempotencyTestKeys{}
			ctx, api := newApiIdempotencyMessageTestApi(t, c.path, func(w http.ResponseWriter, r *http.Request) {
				keys.add(r.Header.Get(apiIdempotencyTestKeyHeader))
				apiIdempotencyMessageTestInProgress(w)
			})
			// a short operation, which retries a few times
			api.idempotentOperationSettings.Timeout = 500 * time.Millisecond
			api.idempotentOperationSettings.RetryInterval = 50 * time.Millisecond

			if err := c.call(ctx, api); !errors.Is(err, connect.ErrIdempotentOperationFailed) {
				t.Errorf("%s: the call whose outcome stayed unknown ended with %v", c.name, err)
				return
			}
			failed := keys.seen()
			if len(failed) < 2 || failed[0] == "" {
				t.Errorf("%s: keys %q, want the call to retry with its key", c.name, failed)
				return
			}
			for _, key := range failed {
				if key != failed[0] {
					t.Errorf("%s: keys %q, want every request of the call to carry its key", c.name, failed)
					return
				}
			}
			if err := c.call(ctx, api); !errors.Is(err, connect.ErrIdempotentOperationFailed) {
				t.Errorf("%s: the call made again ended with %v", c.name, err)
				return
			}
			again := keys.seen()[len(failed):]
			if len(again) == 0 {
				t.Errorf("%s: the call made again sent nothing", c.name)
				return
			}
			for _, key := range again {
				if key == "" || key == failed[0] {
					t.Errorf("%s: the call made again carried keys %q after the failed call's %q, want a new one", c.name, again, failed[0])
					return
				}
			}
		}()
	}
}
