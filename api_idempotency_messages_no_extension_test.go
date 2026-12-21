//go:build !ios_extension

// The tests of api_idempotency_messages_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_idempotency_messages_test.go
// builds there.
package sdk

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/urnetwork/connect"
)

// The sign-in, password reset, email change, disconnect code, auth code and
// feedback calls.
func apiIdempotencyMessageTestCalls(t *testing.T) []*apiIdempotencyMessageTestCall {
	return append([]*apiIdempotencyMessageTestCall{
		{
			name:   "sign-in",
			path:   "/auth/login-with-password",
			answer: `{"network":{"by_jwt":"synthetic"}}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*AuthLoginWithPasswordResult](ctx)
				api.AuthLoginWithPassword(&AuthLoginWithPasswordArgs{UserAuth: "synthetic@example.com", Password: "synthetic"}, callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
		{
			name:   "sign-in with a context",
			path:   "/auth/login-with-password",
			answer: `{"network":{"by_jwt":"synthetic"}}`,
			call: func(ctx context.Context, api *Api) error {
				_, err := api.AuthLoginWithPasswordSyncWithContext(ctx, &AuthLoginWithPasswordArgs{UserAuth: "synthetic@example.com", Password: "synthetic"})
				return err
			},
		},
		{
			name:   "password reset",
			path:   "/auth/password-reset",
			answer: `{"user_auth":"synthetic@example.com"}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*AuthPasswordResetResult](ctx)
				api.AuthPasswordReset(&AuthPasswordResetArgs{UserAuth: "synthetic@example.com", ResultErrors: true}, callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
		{
			name:   "email change",
			path:   "/auth/email-change",
			answer: `{"current_email":"s…@example.com","new_email":"new@example.com","expires_at_millis":1791244800000}`,
			call: func(ctx context.Context, api *Api) error {
				_, err := api.AuthEmailChangeSyncWithContext(ctx, &AuthEmailChangeArgs{NewEmail: "new@example.com"})
				return err
			},
		},
		{
			name:   "auth code",
			path:   "/auth/code-create",
			answer: `{"auth_code":"synthetic","duration_minutes":5,"uses":1}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*AuthCodeCreateResult](ctx)
				api.AuthCodeCreate(&AuthCodeCreateArgs{DurationMinutes: 5, Uses: 1}, callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
		{
			name:   "feedback",
			path:   "/feedback/send-feedback",
			answer: `{"feedback_id":"00000000-0000-0000-0000-00000000f001"}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*FeedbackSendResult](ctx)
				api.SendFeedback(&FeedbackSendArgs{Uses: &FeedbackSendUses{Personal: true}, Needs: &FeedbackSendNeeds{Other: "synthetic"}, StarCount: 5}, callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
	}, apiIdempotencyMessageNoExtensionTestCalls()...)
}

// The calls of apiIdempotencyMessageTestCalls that the iOS network extension's
// binding (ios_extension) leaves out: the disconnect code.
func apiIdempotencyMessageNoExtensionTestCalls() []*apiIdempotencyMessageTestCall {
	return []*apiIdempotencyMessageTestCall{
		{
			name:   "disconnect code",
			path:   "/sn/wallet/disconnect-code",
			answer: `{"sent_to":["s…@example.com"],"expires_at_millis":1791244800000}`,
			call: func(ctx context.Context, api *Api) error {
				_, err := api.SnWalletDisconnectCodeSyncWithContext(ctx)
				return err
			},
		},
	}
}

// One call of a sign-in, a password reset, an email change, a disconnect
// code, an auth code or a feedback is one operation. Its first request is
// read and its answer lost (the server closes the connection), and its resend
// meets another copy in progress; the call retries with its key until the
// server answers, so a server that deduplicates answers it with what the
// first request did: one session, code, pair of codes or feedback. The call
// made again, as a user who tries again makes it, is a new operation with a
// new key.
func TestApiMessageAndCodeCallsRetryTheirUnknownOutcomeWithTheirKey(t *testing.T) {
	for _, c := range apiIdempotencyMessageTestCalls(t) {
		func() {
			keys := &apiIdempotencyTestKeys{}
			ctx, api := newApiIdempotencyMessageTestApi(t, c.path, func(w http.ResponseWriter, r *http.Request) {
				switch keys.add(r.Header.Get(apiIdempotencyTestKeyHeader)) {
				case 1:
					// read and run, then the answer is lost
					connection, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					connection.Close()
				case 2:
					apiIdempotencyMessageTestInProgress(w)
				default:
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, c.answer)
				}
			})

			if err := c.call(ctx, api); err != nil {
				t.Errorf("%s: the call whose answer was lost failed: %v", c.name, err)
				return
			}
			if err := c.call(ctx, api); err != nil {
				t.Errorf("%s: the call made again failed: %v", c.name, err)
				return
			}
			seen := keys.seen()
			if len(seen) != 4 || seen[0] == "" || seen[1] != seen[0] || seen[2] != seen[0] || seen[3] == "" || seen[3] == seen[0] {
				t.Errorf("%s: keys %q, want the retries inside the call to repeat its key and the call made again to carry a new one", c.name, seen)
			}
		}()
	}
}
