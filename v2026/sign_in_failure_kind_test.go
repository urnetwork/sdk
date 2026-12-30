package sdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Each failure of a sign-in call, as connect's real values make it, reads as
// its kind, by its type: a 429 is too many tries, a 503 busy, a call that got
// no answer unreachable, any other failure failed.
func TestSignInFailureKindForErrorReadsTheErrorsType(t *testing.T) {
	status := func(statusCode int, body string) *connect.HttpStatusError {
		return &connect.HttpStatusError{
			StatusCode: statusCode,
			Status:     fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode)),
			Body:       []byte(body),
		}
	}
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("synthetic connection refused")}
	var nilStatus *connect.HttpStatusError
	cases := []struct {
		name      string
		callError error
		want      string
	}{
		{name: "no failure", callError: nil, want: ""},
		{name: "the api's limit on tries", callError: status(http.StatusTooManyRequests, "429 synthetic attempt limit"), want: SignInFailureKindTooManyTries},
		{name: "the edge's own limit", callError: status(http.StatusTooManyRequests, "<html>synthetic</html>"), want: SignInFailureKindTooManyTries},
		{name: "a 429 an exhausted request kept", callError: fmt.Errorf("synthetic: %w", errors.Join(refused, status(http.StatusTooManyRequests, ""))), want: SignInFailureKindTooManyTries},
		{name: "busy", callError: status(http.StatusServiceUnavailable, ""), want: SignInFailureKindBusy},
		{name: "a server error", callError: status(http.StatusInternalServerError, ""), want: SignInFailureKindFailed},
		{name: "a bad request", callError: status(http.StatusBadRequest, "invalid_request"), want: SignInFailureKindFailed},
		{name: "every attempt failed", callError: &connect.HttpRequestExhaustedError{}, want: SignInFailureKindUnreachable},
		{name: "the connection refused", callError: &url.Error{Op: "Post", URL: "https://api.example/auth/login", Err: refused}, want: SignInFailureKindUnreachable},
		{name: "the name not resolved", callError: &net.DNSError{Err: "no such host", Name: "api.example", IsNotFound: true}, want: SignInFailureKindUnreachable},
		{name: "a timeout", callError: fmt.Errorf("synthetic: %w", context.DeadlineExceeded), want: SignInFailureKindUnreachable},
		{name: "the answer cut", callError: fmt.Errorf("synthetic: %w", io.ErrUnexpectedEOF), want: SignInFailureKindUnreachable},
		{name: "an answer that could not be read", callError: errors.New("synthetic invalid character"), want: SignInFailureKindFailed},
		{name: "an answer a host could not decode", callError: &connect.HttpAnswerUnreadableError{Err: errors.New("synthetic")}, want: SignInFailureKindFailed},
		{name: "a nil status", callError: nilStatus, want: SignInFailureKindFailed},
	}
	for _, c := range cases {
		if got := SignInFailureKindForError(c.callError); got != c.want {
			t.Errorf("%s: SignInFailureKindForError(%v) = %q, want %q", c.name, c.callError, got, c.want)
		}
	}
}

// The verify step's kinds are the sign-in kinds: apps word them with the same
// lines.
func TestSignInFailureKindsAreTheVerifyKinds(t *testing.T) {
	pairs := [][2]string{
		{SignInFailureKindTooManyTries, VerifyRefusalKindTooManyTries},
		{SignInFailureKindBusy, VerifyRefusalKindBusy},
		{SignInFailureKindUnreachable, VerifyRefusalKindUnreachable},
		{SignInFailureKindFailed, VerifyRefusalKindFailed},
	}
	for _, pair := range pairs {
		if pair[0] != pair[1] {
			t.Errorf("sign-in kind %q, verify kind %q", pair[0], pair[1])
		}
	}
}

// One answer of the server to a sign-in call, and the kind the call reads as.
type testingSignInAnswer struct {
	name       string
	statusCode int
	// the answer's Content-Type, Retry-After and body
	contentType string
	retryAfter  string
	body        string
	kind        string
}

// Root cause of support inbox 10236 (monitor alert 229): the server answered
// a person's password sign-in with its attempt limit (a 429 with Retry-After,
// shared by the email step, the password step and the reset), and every app
// showed it as its generic line ("Something went wrong"), since a failed
// sign-in call had no words (SignInErrorText) and no kind. The person tried
// again on each device, and each try was refused and counted again. A real
// AuthLogin and AuthLoginWithPassword against a server that gives each answer
// now read as the kind each app words: too many tries for the api's limit and
// the edge's, busy for a 503, failed for any other refusal by status.
func TestSignInFailureKindForErrorTellsTheAttemptLimitApart(t *testing.T) {
	answers := []*testingSignInAnswer{
		{
			name:        "the api's attempt limit",
			statusCode:  http.StatusTooManyRequests,
			contentType: "text/plain",
			retryAfter:  "300",
			body:        "429 Too many recent sign-in attempts for this account from your network address. Please try again in 5 minutes.",
			kind:        SignInFailureKindTooManyTries,
		},
		{
			name:        "the edge's own limit, no json and no wait",
			statusCode:  http.StatusTooManyRequests,
			contentType: "text/html",
			body:        "<html>synthetic</html>",
			kind:        SignInFailureKindTooManyTries,
		},
		{
			name:        "busy",
			statusCode:  http.StatusServiceUnavailable,
			contentType: "application/json",
			body:        `{"error":"synthetic"}`,
			kind:        SignInFailureKindBusy,
		},
		{
			name:        "a server error",
			statusCode:  http.StatusInternalServerError,
			contentType: "text/plain",
			body:        "synthetic",
			kind:        SignInFailureKindFailed,
		},
	}
	for _, c := range answers {
		func() {
			_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/auth/login", "/auth/login-with-password":
				default:
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", c.contentType)
				if c.retryAfter != "" {
					w.Header().Set("Retry-After", c.retryAfter)
				}
				w.WriteHeader(c.statusCode)
				io.WriteString(w, c.body)
			}))

			loginDone := make(chan error, 1)
			api.AuthLogin(&AuthLoginArgs{UserAuth: "person@example.com"}, connect.NewApiCallback(func(result *AuthLoginResult, err error) {
				loginDone <- err
			}))
			passwordDone := make(chan error, 1)
			api.AuthLoginWithPassword(&AuthLoginWithPasswordArgs{UserAuth: "person@example.com", Password: "synthetic-password"}, connect.NewApiCallback(func(result *AuthLoginWithPasswordResult, err error) {
				passwordDone <- err
			}))
			for _, step := range []struct {
				name string
				done chan error
			}{
				{name: "the email step", done: loginDone},
				{name: "the password step", done: passwordDone},
			} {
				var err error
				select {
				case err = <-step.done:
				case <-time.After(30 * time.Second):
					t.Fatalf("%s: %s did not complete", c.name, step.name)
				}
				if err == nil {
					t.Fatalf("%s: %s did not fail", c.name, step.name)
				}
				if kind := SignInFailureKindForError(err); kind != c.kind {
					t.Errorf("%s: %s ended with %v, kind %q, want %q", c.name, step.name, err, kind, c.kind)
				}
				// a failed call still has no words of its own: no screen shows
				// the server's English or Go's text for it
				if text := SignInErrorText(err.Error(), ""); text != "" {
					t.Errorf("%s: %s has words %q, want none", c.name, step.name, text)
				}
			}
		}()
	}
}
