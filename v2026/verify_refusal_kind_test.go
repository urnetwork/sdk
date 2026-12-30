package sdk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A failed verify is a kind the apps word in their own translated line. The
// sign-in words rule (SignInErrorText) showed the server's English sentence
// for a refused code ("Invalid code.") on every app. The text form names no
// kind for a failed call.
func TestVerifyRefusalKindFor(t *testing.T) {
	cases := []struct {
		callError      string
		hasResult      bool
		refusalCode    string
		refusalMessage string
		want           string
	}{
		{callError: "", hasResult: true, want: ""},
		{callError: "", hasResult: true, refusalMessage: "Invalid code.", want: VerifyRefusalKindCode},
		{callError: "", hasResult: true, refusalCode: "code_spent", refusalMessage: "This code was already used.", want: VerifyRefusalKindCode},
		{callError: "", hasResult: true, refusalCode: SessionErrorCodeLimitReached, refusalMessage: "Too many sessions.", want: VerifyRefusalKindSessionLimit},
		{callError: `Post "https://api.example/auth/verify": dial tcp: lookup api.example: no such host`, want: VerifyRefusalKindFailed},
		{callError: "400 Bad Request: invalid_request", want: VerifyRefusalKindFailed},
		{callError: "", hasResult: false, want: VerifyRefusalKindFailed},
	}
	for _, c := range cases {
		if got := VerifyRefusalKindFor(c.callError, c.hasResult, c.refusalCode, c.refusalMessage); got != c.want {
			t.Errorf("VerifyRefusalKindFor(%q, %t, %q, %q) = %q, want %q", c.callError, c.hasResult, c.refusalCode, c.refusalMessage, got, c.want)
		}
	}
}

// Each failure of a verify call, as connect's real values make it, reads as
// its kind, by its type: a 429 is too many tries, a 503 busy, a call that got
// no answer unreachable, any other failure failed.
func TestVerifyRefusalKindForErrorReadsTheErrorsType(t *testing.T) {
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
		name           string
		callError      error
		hasResult      bool
		refusalCode    string
		refusalMessage string
		want           string
	}{
		{name: "signed in", hasResult: true, want: ""},
		{name: "a wrong code", hasResult: true, refusalMessage: "Invalid code.", want: VerifyRefusalKindCode},
		{name: "the session cap", hasResult: true, refusalCode: SessionErrorCodeLimitReached, refusalMessage: "Too many sessions.", want: VerifyRefusalKindSessionLimit},
		{name: "no result", hasResult: false, want: VerifyRefusalKindFailed},
		{name: "the api's limit on tries", callError: status(http.StatusTooManyRequests, `{"error":"synthetic"}`), want: VerifyRefusalKindTooManyTries},
		{name: "the edge's own limit", callError: status(http.StatusTooManyRequests, "<html>synthetic</html>"), want: VerifyRefusalKindTooManyTries},
		{name: "a 429 an exhausted request kept", callError: fmt.Errorf("synthetic: %w", errors.Join(refused, status(http.StatusTooManyRequests, ""))), want: VerifyRefusalKindTooManyTries},
		{name: "busy", callError: status(http.StatusServiceUnavailable, ""), want: VerifyRefusalKindBusy},
		{name: "a server error", callError: status(http.StatusInternalServerError, ""), want: VerifyRefusalKindFailed},
		{name: "a bad request", callError: status(http.StatusBadRequest, "invalid_request"), want: VerifyRefusalKindFailed},
		{name: "every attempt failed", callError: &connect.HttpRequestExhaustedError{}, want: VerifyRefusalKindUnreachable},
		{name: "the connection refused", callError: &url.Error{Op: "Post", URL: "https://api.example/auth/verify", Err: refused}, want: VerifyRefusalKindUnreachable},
		{name: "the name not resolved", callError: &net.DNSError{Err: "no such host", Name: "api.example", IsNotFound: true}, want: VerifyRefusalKindUnreachable},
		{name: "a timeout", callError: fmt.Errorf("synthetic: %w", context.DeadlineExceeded), want: VerifyRefusalKindUnreachable},
		{name: "the answer cut", callError: fmt.Errorf("synthetic: %w", io.ErrUnexpectedEOF), want: VerifyRefusalKindUnreachable},
		{name: "an answer that could not be read", callError: errors.New("synthetic invalid character"), want: VerifyRefusalKindFailed},
		{name: "an answer a host could not decode", callError: &connect.HttpAnswerUnreadableError{Err: errors.New("synthetic")}, want: VerifyRefusalKindFailed},
		{name: "a nil status", callError: nilStatus, want: VerifyRefusalKindFailed},
	}
	for _, c := range cases {
		if got := VerifyRefusalKindForError(c.callError, c.hasResult, c.refusalCode, c.refusalMessage); got != c.want {
			t.Errorf("%s: VerifyRefusalKindForError(%v, %t, %q, %q) = %q, want %q", c.name, c.callError, c.hasResult, c.refusalCode, c.refusalMessage, got, c.want)
		}
	}
}

// One answer of the server to a verify call, and the kind the call reads as.
type testingVerifyAnswer struct {
	name string
	// nil: the call goes to an address where nothing listens
	answer func(w http.ResponseWriter, r *http.Request)
	kind   string
}

// Root cause of monitor alert 202 (support inbox 10649): the apps' verify step
// showed one generic line for a 429 (too many tries, the api's or the edge's),
// a call that got no answer and a 503, because the verify kind lumped every
// failed call into "failed". A real AuthVerify against a server that gives each
// answer now reads as the kind each app words: too many tries, could not
// connect, busy, a refused code, the session cap.
func TestVerifyRefusalKindForErrorTellsEachVerifyFailureApart(t *testing.T) {
	answerWith := func(statusCode int, contentType string, retryAfter string, body string) func(w http.ResponseWriter, r *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", contentType)
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(statusCode)
			io.WriteString(w, body)
		}
	}
	answers := []*testingVerifyAnswer{
		{
			name:   "signed in",
			answer: answerWith(http.StatusOK, "application/json", "", `{"network":{"by_jwt":"synthetic.jwt"}}`),
			kind:   "",
		},
		{
			name:   "a wrong code",
			answer: answerWith(http.StatusOK, "application/json", "", `{"error":{"message":"Invalid code."}}`),
			kind:   VerifyRefusalKindCode,
		},
		{
			name:   "the session cap",
			answer: answerWith(http.StatusConflict, "application/json", "", fmt.Sprintf(`{"error":"synthetic","code":%q}`, SessionErrorCodeLimitReached)),
			kind:   VerifyRefusalKindSessionLimit,
		},
		{
			name:   "the api's limit on tries",
			answer: answerWith(http.StatusTooManyRequests, "application/json", "60", `{"error":"synthetic"}`),
			kind:   VerifyRefusalKindTooManyTries,
		},
		{
			name:   "the edge's own limit, no json and no wait",
			answer: answerWith(http.StatusTooManyRequests, "text/html", "", "<html>synthetic</html>"),
			kind:   VerifyRefusalKindTooManyTries,
		},
		{
			name:   "busy",
			answer: answerWith(http.StatusServiceUnavailable, "application/json", "", `{"error":"synthetic"}`),
			kind:   VerifyRefusalKindBusy,
		},
		{
			name:   "a server error",
			answer: answerWith(http.StatusInternalServerError, "text/plain", "", "synthetic"),
			kind:   VerifyRefusalKindFailed,
		},
		{
			name: "no answer",
			kind: VerifyRefusalKindUnreachable,
		},
	}
	for _, c := range answers {
		func() {
			var api *Api
			if c.answer != nil {
				_, api = newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/auth/verify" {
						http.NotFound(w, r)
						return
					}
					c.answer(w, r)
				}))
			} else {
				// an address that was listening and no longer is, which the
				// strategy stops trying after a short request budget, not
				// its usual 15 s
				server := httptest.NewServer(http.NotFoundHandler())
				serverUrl := server.URL
				server.Close()
				ctx, cancel := context.WithCancel(context.Background())
				settings := connect.DefaultClientStrategySettings()
				settings.EnableNormal = true
				settings.EnableResilient = false
				settings.RequestTimeout = 500 * time.Millisecond
				clientStrategy := connect.NewClientStrategy(ctx, settings)
				api = NewApi(ctx, clientStrategy, serverUrl)
				t.Cleanup(func() {
					api.Close()
					cancel()
					_ = api.CloseAndWait(context.Background())
					clientStrategy.Close()
				})
			}
			type verifyAnswer struct {
				result *AuthVerifyResult
				err    error
			}
			done := make(chan verifyAnswer, 1)
			api.AuthVerify(&AuthVerifyArgs{UserAuth: "person@example.com", VerifyCode: "123456"}, connect.NewApiCallback(func(result *AuthVerifyResult, err error) {
				done <- verifyAnswer{result: result, err: err}
			}))
			var a verifyAnswer
			select {
			case a = <-done:
			case <-time.After(30 * time.Second):
				t.Fatalf("%s: the verify call did not complete", c.name)
			}
			refusalCode, refusalMessage := "", ""
			if a.result != nil && a.result.Error != nil {
				refusalCode, refusalMessage = a.result.Error.Code, a.result.Error.Message
			}
			if kind := VerifyRefusalKindForError(a.err, a.result != nil, refusalCode, refusalMessage); kind != c.kind {
				t.Errorf("%s: the call ended with (%+v, %v), kind %q, want %q", c.name, a.result, a.err, kind, c.kind)
			}
		}()
	}
}
