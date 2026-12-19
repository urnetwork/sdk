// The idempotency keys of the sign-up and of account changes, seen from
// the server's side of the wire: an email change's confirmation, the payout
// wallet's disconnect and a preferences change (the server's routes that no
// route group covered, decision 12). Without a key, a repeat of each runs
// again: a seedphrase sign-up makes a second network, and the others are
// answered no_change, code_expired or rate_limited. The tests use the message
// calls' server and helpers (api_idempotency_messages_test.go) and name the
// header themselves (api_idempotency_test.go), so they also run against an
// sdk that sends these calls without keys, where they fail.
package sdk

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The sign-up (with and without coded refusals, which read the transport
// differently), the email change confirmation and the wallet disconnect (both
// entry points each), and the preferences change that mails a confirmation, and each deletion.
func apiIdempotencyAccountChangeTestCalls(t *testing.T) []*apiIdempotencyMessageTestCall {
	confirmed := `{"current_confirmed":true,"new_confirmed":true,"complete":true,"email":"new@example.com","other_sessions_signed_out":true}`
	return []*apiIdempotencyMessageTestCall{
		{
			name:   "self-account removal",
			path:   "/auth/network-delete",
			answer: "{}",
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*NetworkDeleteResult](ctx)
				api.NetworkDelete(callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
		{
			name:   "confirmed Team removal",
			path:   "/network/team-delete",
			answer: "{}",
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*NetworkDeleteResult](ctx)
				api.TeamDelete(credentialTestNetworkId, "credential-test", credentialTestUserId, callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
		{
			name:   "sign-up",
			path:   "/auth/network-create",
			answer: `{"network":{"by_jwt":"synthetic","network_name":"synthetic"}}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*NetworkCreateResult](ctx)
				api.NetworkCreate(&NetworkCreateArgs{UserAuth: "synthetic@example.com", Password: "synthetic", NetworkName: "synthetic", Terms: true}, callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
			resumesItsKey: true,
		},
		{
			name:   "sign-up with coded refusals",
			path:   "/auth/network-create",
			answer: `{"network":{"by_jwt":"synthetic","network_name":"synthetic"}}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*NetworkCreateResult](ctx)
				api.NetworkCreate(&NetworkCreateArgs{UserAuth: "synthetic@example.com", Password: "synthetic", NetworkName: "synthetic", Terms: true, ResultErrors: true}, callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
			resumesItsKey: true,
		},
		{
			name:   "email change confirmation",
			path:   "/auth/email-change/confirm",
			answer: confirmed,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*AuthEmailChangeConfirmResult](ctx)
				api.AuthEmailChangeConfirm(&AuthEmailChangeConfirmArgs{CurrentCode: "123456", NewCode: "654321"}, callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
		{
			name:   "email change confirmation with a context",
			path:   "/auth/email-change/confirm",
			answer: confirmed,
			call: func(ctx context.Context, api *Api) error {
				_, err := api.AuthEmailChangeConfirmSyncWithContext(ctx, &AuthEmailChangeConfirmArgs{CurrentCode: "123456", NewCode: "654321"})
				return err
			},
		},
		{
			name:   "wallet disconnect",
			path:   "/sn/wallet/disconnect",
			answer: `{"disconnected":true}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*SnWalletDisconnectResult](ctx)
				api.SnWalletDisconnect("123456", callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
		{
			name:   "wallet disconnect with a context",
			path:   "/sn/wallet/disconnect",
			answer: `{"disconnected":true}`,
			call: func(ctx context.Context, api *Api) error {
				_, err := api.SnWalletDisconnectSyncWithContext(ctx, "123456")
				return err
			},
		},
		{
			name:   "preferences change",
			path:   "/preferences/set-preferences",
			answer: `{"preferences":{"product_updates":true,"product_updates_email":{"email":"synthetic@example.com"}}}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*AccountPreferencesSetResult](ctx)
				api.AccountPreferencesUpdate(NewProductUpdatesSetArgs(true, "synthetic@example.com", ProductUpdatesSurfaceSettings, EventPlatformAndroid, "synthetic", "en-US"), callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
	}
}

// One call of a sign-up, an email change confirmation, a wallet disconnect or
// a preferences change is one operation, and each route gets its
// key. The call's first request is read and its answer lost (the server
// closes the connection), and its resend meets another copy in progress; the
// call retries with its key until the server answers, so a server that
// deduplicates answers it with what the first request did. The call made
// again, as a user who tries again makes it, is a new operation with a new
// key. Before, the call sent no key, and the lost answer was its error.
func TestApiSignUpAndAccountChangeCallsRetryTheirUnknownOutcomeWithTheirKey(t *testing.T) {
	for _, c := range apiIdempotencyAccountChangeTestCalls(t) {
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

// A call whose outcome is still unknown when its deadline allows no retry
// fails as its operation's failure, and sends nothing more under its key:
// another copy is in progress, and the server asks for the retry an hour
// later, past the call's deadline, so the order is the server's answer, not
// a timing. The user who tries again makes a new operation, with a new key,
// but for a sign-up, which keeps its key until a definitive answer and
// resumes with it (api_sign_up_resume.go, owner decision 2026-12-14). Before,
// the call sent no key, and the in-progress answer was its error.
func TestApiSignUpAndAccountChangeCallsReportAnUnknownOutcomeAsFailed(t *testing.T) {
	for _, c := range apiIdempotencyAccountChangeTestCalls(t) {
		func() {
			keys := &apiIdempotencyTestKeys{}
			ctx, api := newApiIdempotencyMessageTestApi(t, c.path, func(w http.ResponseWriter, r *http.Request) {
				if keys.add(r.Header.Get(apiIdempotencyTestKeyHeader)) == 1 {
					w.Header().Set("Retry-After", "3600")
					apiIdempotencyMessageTestInProgress(w)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, c.answer)
			})
			if time.Hour <= api.idempotentOperationSettings.Timeout {
				t.Fatalf("the call's deadline is %s from its start, want it before the server's retry", api.idempotentOperationSettings.Timeout)
			}

			if err := c.call(ctx, api); !errors.Is(err, connect.ErrIdempotentOperationFailed) {
				t.Errorf("%s: the call whose outcome stayed unknown ended with %v", c.name, err)
				return
			}
			if err := c.call(ctx, api); err != nil {
				t.Errorf("%s: the call made again failed: %v", c.name, err)
				return
			}
			seen := keys.seen()
			if len(seen) != 2 || seen[0] == "" || seen[1] == "" {
				t.Errorf("%s: keys %q, want one request with the failed call's key and one with the call made again's", c.name, seen)
				return
			}
			if c.resumesItsKey && seen[1] != seen[0] {
				t.Errorf("%s: keys %q, want the sign-up made again to resume with its key", c.name, seen)
			}
			if !c.resumesItsKey && seen[1] == seen[0] {
				t.Errorf("%s: keys %q, want a new key on the call made again", c.name, seen)
			}
		}()
	}
}
