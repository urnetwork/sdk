package sdk

// The classifier of an api call's failure (api_error_kind.go) over errors
// built from connect's real values, and over the errors real keyed calls end
// with against a server that gives each of its answers; and the keyed calls'
// deadline (defaultApiIdempotentOperationSettings), which outlasts the
// strategy's request budget.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The server's answers to a keyed request (server router/idempotency.go),
// with synthetic messages.
func testingIdempotencyRefusal(statusCode int, code string, retryAfter time.Duration) *connect.HttpStatusError {
	return &connect.HttpStatusError{
		StatusCode: statusCode,
		Status:     fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode)),
		Body:       []byte(fmt.Sprintf(`{"error":"synthetic","code":%q}`, code)),
		RetryAfter: retryAfter,
	}
}

// An operation's failure as connect makes it (IdempotentOperation.fail).
func testingOperationFailed(cause error) error {
	return fmt.Errorf("%w: %w", connect.ErrIdempotentOperationFailed, cause)
}

// How a call answered with a 200 and body ends.
func testingApiAnswerError(body string) error {
	type answer struct {
		Id    *Id `json:"id"`
		Count int `json:"count"`
	}
	_, err := connect.HttpPostWithRawFunction(
		context.Background(),
		func(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
			return []byte(body), nil
		},
		"https://api.example/synthetic",
		nil,
		"",
		&answer{},
		connect.NewNoopApiCallback[*answer](),
	)
	return err
}

func TestApiErrorKindForEachFailure(t *testing.T) {
	inProgress := testingIdempotencyRefusal(http.StatusConflict, "idempotency_in_progress", time.Second)
	outcomeUnknown := testingIdempotencyRefusal(http.StatusConflict, "idempotency_outcome_unknown", 0)
	unavailable := testingIdempotencyRefusal(http.StatusServiceUnavailable, "idempotency_unavailable", time.Second)
	keyReused := testingIdempotencyRefusal(http.StatusUnprocessableEntity, "idempotency_key_reused", 0)
	sessionLimit := testingIdempotencyRefusal(http.StatusConflict, SessionErrorCodeLimitReached, 0)
	timedOut := &url.Error{Op: "Post", URL: "https://api.example/auth/email-change", Err: context.DeadlineExceeded}
	notSent := &connect.RequestNotSentError{Err: fmt.Errorf("%w: POST /auth/email-change", ErrNetworkCredentialRequired)}
	var nilStatus *connect.HttpStatusError
	var nilNotSent *connect.RequestNotSentError
	// the ends of calls answered with json of another shape
	otherShape := testingApiAnswerError(`{"count":"synthetic"}`)
	notAnId := testingApiAnswerError(`{"id":"synthetic"}`)
	// a decoder's error of the request's own arguments
	var arguments struct {
		Count int `json:"count"`
	}
	argumentError := json.Unmarshal([]byte(`{"count":"synthetic"}`), &arguments)

	cases := []struct {
		name string
		err  error
		kind string
	}{
		{name: "no failure", err: nil, kind: ""},
		{name: "the deadline passed between requests", err: connect.ErrIdempotentOperationFailed, kind: ApiErrorKindOutcomeUnknown},
		{name: "a copy ended without an answer", err: testingOperationFailed(outcomeUnknown), kind: ApiErrorKindOutcomeUnknown},
		{name: "another copy still in progress at the deadline", err: testingOperationFailed(inProgress), kind: ApiErrorKindInProgress},
		{name: "the last request timed out", err: testingOperationFailed(timedOut), kind: ApiErrorKindInProgress},
		{name: "the last request failed without an answer", err: testingOperationFailed(errors.New("synthetic connection reset")), kind: ApiErrorKindOutcomeUnknown},
		{name: "refused before sending after a request that was sent", err: testingOperationFailed(notSent), kind: ApiErrorKindOutcomeUnknown},
		{name: "refused before sending", err: notSent, kind: ApiErrorKindNotSent},
		{name: "refused before sending, wrapped", err: fmt.Errorf("synthetic call: %w", notSent), kind: ApiErrorKindNotSent},
		{name: "refused before sending beside a request that may have been sent", err: errors.Join(notSent, errors.New("synthetic")), kind: ApiErrorKindFailed},
		{name: "the store of keys is unavailable", err: unavailable, kind: ApiErrorKindRetryShortly},
		{name: "a 503 without a code", err: &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable"}, kind: ApiErrorKindRetryShortly},
		{name: "in progress when the caller ended the call", err: inProgress, kind: ApiErrorKindInProgress},
		{name: "a key reused", err: keyReused, kind: ApiErrorKindFailed},
		{name: "the session limit", err: sessionLimit, kind: ApiErrorKindFailed},
		{name: "a refused credential", err: &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "401 Unauthorized"}, kind: ApiErrorKindFailed},
		{name: "an act that asks for a recent sign-in", err: fmt.Errorf("synthetic call: %w", testingIdempotencyRefusal(http.StatusForbidden, "sign_in_again", 0)), kind: ApiErrorKindNotSent},
		{name: "a role that does not permit the act", err: &connect.HttpStatusError{StatusCode: http.StatusForbidden, Body: []byte(RolePermissionRefusedMessage)}, kind: ApiErrorKindFailed},
		{name: "a server error", err: &connect.HttpStatusError{StatusCode: http.StatusInternalServerError, Status: "500 Internal Server Error"}, kind: ApiErrorKindFailed},
		{name: "a call without a key timed out", err: timedOut, kind: ApiErrorKindFailed},
		{name: "an answer of another shape", err: otherShape, kind: ApiErrorKindOutcomeUnknown},
		{name: "an answer with an id that is not one", err: notAnId, kind: ApiErrorKindOutcomeUnknown},
		{name: "arguments that did not encode, so nothing was sent", err: &json.MarshalerError{Err: argumentError}, kind: ApiErrorKindFailed},
		{name: "a plain failure", err: errors.New("synthetic"), kind: ApiErrorKindFailed},
		{name: "a nil status", err: nilStatus, kind: ApiErrorKindFailed},
		{name: "a nil refusal before sending", err: nilNotSent, kind: ApiErrorKindFailed},
		{name: "an operation failure holding a nil status", err: testingOperationFailed(nilStatus), kind: ApiErrorKindFailed},
	}
	for _, c := range cases {
		if kind := ApiErrorKindFor(c.err); kind != c.kind {
			t.Errorf("%s: kind %q, want %q", c.name, kind, c.kind)
		}
	}
}

func TestApiErrorRetryAfterMillisForEachFailure(t *testing.T) {
	var nilStatus *connect.HttpStatusError
	cases := []struct {
		name   string
		err    error
		millis int64
	}{
		{name: "no failure", err: nil, millis: 0},
		{name: "the store of keys is unavailable", err: testingIdempotencyRefusal(http.StatusServiceUnavailable, "idempotency_unavailable", time.Second), millis: 1000},
		{name: "another copy in progress at the deadline", err: testingOperationFailed(testingIdempotencyRefusal(http.StatusConflict, "idempotency_in_progress", 2*time.Second)), millis: 2000},
		{name: "a copy ended without an answer", err: testingOperationFailed(testingIdempotencyRefusal(http.StatusConflict, "idempotency_outcome_unknown", 0)), millis: 0},
		{name: "a plain failure", err: errors.New("synthetic"), millis: 0},
		{name: "a nil status", err: nilStatus, millis: 0},
	}
	for _, c := range cases {
		if millis := ApiErrorRetryAfterMillisFor(c.err); millis != c.millis {
			t.Errorf("%s: %d ms, want %d", c.name, millis, c.millis)
		}
	}
}

// One server answer to a keyed call, and the kind and the wait the call's
// failure reads as.
type testingApiErrorKindAnswer struct {
	name   string
	answer func(w http.ResponseWriter, r *http.Request)
	// shortens the call's operation, for an answer that waits out its deadline
	timeout time.Duration
	// the api holds no network credential
	signedOut bool
	kind      string
	millis    int64
}

// Each of the server's answers, given to a real keyed call (an email change,
// a keyed route that administers the account), reads as its kind: the
// classifier is read on the error a call ends with, through the operation,
// the transport and the api, rather than on an error built for it.
func TestApiErrorKindForEachServerAnswer(t *testing.T) {
	// a request held for no answer ends when its client gives up on it, or
	// at the test's end, before its server closes
	held := make(chan struct{})
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() { close(held) })
	}
	refuse := func(statusCode int, code string, retryAfter string) func(w http.ResponseWriter, r *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(statusCode)
			fmt.Fprintf(w, `{"error":"synthetic","code":%q}`, code)
		}
	}
	answers := []*testingApiErrorKindAnswer{
		{
			name:   "a copy ended without an answer",
			answer: refuse(http.StatusConflict, "idempotency_outcome_unknown", ""),
			kind:   ApiErrorKindOutcomeUnknown,
		},
		{
			// the server asks for the retry past the call's deadline
			name:   "another copy in progress",
			answer: refuse(http.StatusConflict, "idempotency_in_progress", "3600"),
			kind:   ApiErrorKindInProgress,
			millis: time.Hour.Milliseconds(),
		},
		{
			name:   "the store of keys is unavailable",
			answer: refuse(http.StatusServiceUnavailable, "idempotency_unavailable", "1"),
			kind:   ApiErrorKindRetryShortly,
			millis: 1000,
		},
		{
			name:   "a key reused for another request",
			answer: refuse(http.StatusUnprocessableEntity, "idempotency_key_reused", ""),
			kind:   ApiErrorKindFailed,
		},
		{
			name:   "a refusal without a result",
			answer: refuse(http.StatusBadRequest, "synthetic_refusal", ""),
			kind:   ApiErrorKindFailed,
		},
		{
			// the server ran the request; only its answer can't be read
			name:   "an answer of another shape",
			answer: testingRecheckAnswer(`{"new_email":7}`),
			kind:   ApiErrorKindOutcomeUnknown,
		},
		{
			// every request is held until the client gives up on it
			name: "no answer before the deadline",
			answer: func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-held:
				}
			},
			timeout: 300 * time.Millisecond,
			kind:    ApiErrorKindInProgress,
		},
		{
			name: "the answer lost",
			answer: func(w http.ResponseWriter, r *http.Request) {
				connection, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					connection.Close()
				}
			},
			// the client strategy sends a request whose connection closed
			// again, on a new connection, until the call's deadline, so the
			// call's last request ends timed out: its copy may still run
			timeout: time.Second,
			kind:    ApiErrorKindInProgress,
		},
		{
			name:      "no network credential",
			answer:    refuse(http.StatusBadRequest, "synthetic_refusal", ""),
			signedOut: true,
			kind:      ApiErrorKindNotSent,
		},
	}
	for _, c := range answers {
		func() {
			ctx, api := newApiIdempotencyMessageTestApi(t, "/auth/email-change", c.answer)
			// registered after the server's close, so it runs before it
			t.Cleanup(release)
			if c.signedOut {
				api.SetByJwt("")
			}
			if 0 < c.timeout {
				api.idempotentOperationSettings.Timeout = c.timeout
				api.idempotentOperationSettings.RetryInterval = 2 * c.timeout
			}
			_, err := api.AuthEmailChangeSyncWithContext(ctx, &AuthEmailChangeArgs{NewEmail: "new@example.com"})
			if kind := ApiErrorKindFor(err); kind != c.kind {
				t.Errorf("%s: the call ended with %v, kind %q, want %q", c.name, err, kind, c.kind)
			}
			if millis := ApiErrorRetryAfterMillisFor(err); millis != c.millis {
				t.Errorf("%s: wait %d ms, want %d", c.name, millis, c.millis)
			}
		}()
	}
}

// The api's keyed calls last connect's default operation, a minute, which the
// server's claim of a key's first copy assumes, not the strategy's request
// budget (15 s), which each request keeps.
func TestApiKeyedOperationDeadlineIsAMinute(t *testing.T) {
	_, api := newTestApi(t, http.NotFoundHandler())
	if api.idempotentOperationSettings.Timeout != time.Minute {
		t.Errorf("a keyed call's deadline is %s, want a minute", api.idempotentOperationSettings.Timeout)
	}
	if requestTimeout := connect.DefaultClientStrategySettings().RequestTimeout; api.idempotentOperationSettings.Timeout <= requestTimeout {
		t.Errorf("a keyed call's deadline %s is within one request's budget %s", api.idempotentOperationSettings.Timeout, requestTimeout)
	}
}

// The root cause of SDK-5: a keyed call's operation ended with the strategy's
// request budget, so a first copy that took longer than one request reached
// the app as an unknown outcome while the server still ran it, and the
// person's natural retry ran beside it. Here one request's budget is 2 s,
// which the retry's answer has to itself on a loaded machine too; the server
// holds the first request until the client gives up on it, then
// keeps its answer under the key, as the server's record does; the call
// retries with its key and is answered. Before, the call failed with its
// outcome unknown when the first request's budget ran out.
func TestApiKeyedCallOutlastsOneRequestBudget(t *testing.T) {
	type served struct {
		stateLock sync.Mutex
		keys      []string
	}
	server := &served{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/email-change" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		first := func() bool {
			server.stateLock.Lock()
			defer server.stateLock.Unlock()
			server.keys = append(server.keys, r.Header.Get(apiIdempotencyTestKeyHeader))
			return len(server.keys) == 1
		}()
		if first {
			// the first copy outlives the client's request, then commits
			// under its key, so the key's next request gets its answer; the
			// test's end ends it too, before the server closes
			select {
			case <-r.Context().Done():
			case <-ctx.Done():
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"current_email":"c…@example.com","new_email":"new@example.com","expires_at_millis":1}`)
	})
	httpServer := httptest.NewServer(testApiHandler(handler))
	t.Cleanup(httpServer.Close)
	settings := connect.DefaultClientStrategySettings()
	settings.EnableNormal = true
	settings.EnableResilient = false
	settings.RequestTimeout = 2 * time.Second
	strategy := connect.NewClientStrategy(ctx, settings)
	api := NewApi(ctx, strategy, httpServer.URL)
	t.Cleanup(func() {
		api.Close()
		cancel()
		_ = api.CloseAndWait(context.Background())
		strategy.Close()
	})
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))

	result, err := api.AuthEmailChangeSyncWithContext(ctx, &AuthEmailChangeArgs{NewEmail: "new@example.com"})
	if err != nil || result == nil || result.NewEmail != "new@example.com" {
		t.Fatalf("the call whose first copy outlived a request ended with %v (%s), want the server's answer", err, ApiErrorKindFor(err))
	}
	server.stateLock.Lock()
	defer server.stateLock.Unlock()
	if len(server.keys) != 2 || server.keys[0] == "" || server.keys[1] != server.keys[0] {
		t.Errorf("keys %q, want the retry to carry the first request's key", server.keys)
	}
}

// The root cause of the owner's fix of 2026-12-15: two 409 answers by which
// the server says it cannot give a keyed request's answer read as failed,
// which tells an app to try again, and a new attempt runs the request a
// second time. 409 idempotency_answer_not_retained answers a repeat of a
// request that ran but whose answer was too large to keep; connect's
// operation hands it back as the key's answer, bare, so a keyed call ends
// with it as it is. 409 idempotency_outcome_unknown says a copy ended without
// an answer; connect's operation wraps it in ErrIdempotentOperationFailed,
// which already read as outcome_unknown (TestApiErrorKindForEachServerAnswer),
// so its case here is the bare answer, as a path without connect's operation
// meets it. Both now read as outcome_unknown: the app re-checks.
func TestApiErrorKindForAnAnswerTheServerCannotGiveIsOutcomeUnknown(t *testing.T) {
	for _, code := range []string{"idempotency_answer_not_retained", "idempotency_outcome_unknown"} {
		statusError := testingIdempotencyRefusal(http.StatusConflict, code, 0)
		for _, err := range []error{statusError, fmt.Errorf("POST /synthetic: %w", statusError)} {
			if kind := ApiErrorKindFor(err); kind != ApiErrorKindOutcomeUnknown {
				t.Errorf("the bare 409 %s (%v) reads as %q, want %q", code, err, kind, ApiErrorKindOutcomeUnknown)
			}
		}
	}

	// a keyed call whose repeat is answered not retained
	var requestsLock sync.Mutex
	requests := 0
	ctx, api := newApiIdempotencyMessageTestApi(t, "/auth/email-change", func(w http.ResponseWriter, r *http.Request) {
		requestsLock.Lock()
		requests += 1
		requestsLock.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"error":"synthetic","code":"idempotency_answer_not_retained"}`)
	})
	_, err := api.AuthEmailChangeSyncWithContext(ctx, &AuthEmailChangeArgs{NewEmail: "new@example.com"})
	if kind := ApiErrorKindFor(err); kind != ApiErrorKindOutcomeUnknown {
		t.Errorf("a keyed call answered not retained ended with %v, kind %q, want %q", err, kind, ApiErrorKindOutcomeUnknown)
	}
	requestsLock.Lock()
	defer requestsLock.Unlock()
	if requests != 1 {
		t.Errorf("the call sent %d requests, want 1: the answer ends the operation", requests)
	}
}
