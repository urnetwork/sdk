// The idempotency keys of the api's message and code calls (the server's
// group A routes), seen from the server's side of the wire. The tests name the
// header themselves (api_idempotency_test.go), so they also run against an sdk
// without keys, and against one that infers an operation from a request's url
// and body, where they fail.
package sdk

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A call of the api, with the path it posts to and an answer of its route.
type apiIdempotencyMessageTestCall struct {
	name   string
	path   string
	answer string
	call   func(ctx context.Context, api *Api) error
	// a sign-up, whose key the call made again resumes while its outcome is
	// unknown (api_sign_up_resume.go)
	resumesItsKey bool
}

// The sign-in, password reset, email change, disconnect code, auth code and
// feedback calls.
func apiIdempotencyMessageTestCalls(t *testing.T) []*apiIdempotencyMessageTestCall {
	return []*apiIdempotencyMessageTestCall{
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
			name:   "disconnect code",
			path:   "/sn/wallet/disconnect-code",
			answer: `{"sent_to":["s…@example.com"],"expires_at_millis":1791244800000}`,
			call: func(ctx context.Context, api *Api) error {
				_, err := api.SnWalletDisconnectCodeSyncWithContext(ctx)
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
	}
}

// A test api whose server answers the call's path with answer, and every
// other path 404; the account routes send the network credential, which the
// api holds once signed in.
func newApiIdempotencyMessageTestApi(t *testing.T, path string, answer func(w http.ResponseWriter, r *http.Request)) (context.Context, *Api) {
	ctx, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.Copy(io.Discard, r.Body)
		answer(w, r)
	}))
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	return ctx, api
}

// Answers that another copy of the request is in progress.
func apiIdempotencyMessageTestInProgress(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	fmt.Fprint(w, `{"error":"synthetic","code":"idempotency_in_progress"}`)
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

// The error of an asynchronous api call's callback. A minute bounds a call to
// a local server, whose retries inside the call wait a second each
// (connect.DefaultIdempotentOperationSettings).
func apiIdempotencyMessageTestAwait[R any](t *testing.T, results chan connect.ApiCallbackResult[R]) error {
	t.Helper()
	select {
	case result := <-results:
		return result.Error
	case <-time.After(time.Minute):
		t.Fatal("the api call never called back")
		return nil
	}
}
