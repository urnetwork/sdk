package sdk

// The account changes that re-check the state when their answer was lost
// (api_recheck.go), against a server of fixed answers: what each answers when
// the server answered, when the call's failure changed nothing, and when the
// outcome is unknown and the state shows the change, shows none, or cannot be
// read.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A server of fixed answers by method and path; any other request is a 404.
func newTestingRecheckApi(t *testing.T, routes map[string]http.HandlerFunc) (context.Context, *Api) {
	t.Helper()
	ctx, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if route, ok := routes[r.Method+" "+r.URL.Path]; ok {
			route(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	return ctx, api
}

// Answers body.
func testingRecheckAnswer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}
}

// Refuses with statusCode and the server's code, with a Retry-After in
// seconds when it is not "".
func testingRecheckRefusal(statusCode int, code string, retryAfter string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(statusCode)
		fmt.Fprintf(w, `{"error":"synthetic","code":%q}`, code)
	}
}

// The server's answers to a key's copy: it ended without an answer, or another
// copy is in progress and the retry is due past the call's deadline.
var (
	testingRecheckOutcomeUnknown = testingRecheckRefusal(http.StatusConflict, "idempotency_outcome_unknown", "")
	testingRecheckInProgress     = testingRecheckRefusal(http.StatusConflict, "idempotency_in_progress", "3600")
	testingRecheckUnavailable    = testingRecheckRefusal(http.StatusServiceUnavailable, "idempotency_unavailable", "1")
	testingRecheckServerError    = testingRecheckRefusal(http.StatusInternalServerError, "synthetic", "")
	// the server ran the request, and its answer has another shape
	testingRecheckUnreadable = testingRecheckAnswer(`{"error":"synthetic"}`)
)

func TestAuthEmailChangeAndRecheckAnswersWhatTheRequestDid(t *testing.T) {
	const (
		answered  = `{"current_email":"c…@example.com","new_email":"new@example.com","expires_at_millis":1}`
		refused   = `{"error":{"code":"email_in_use","message":"synthetic"}}`
		waiting   = `{"pending":true,"current_email":"c…@example.com","new_email":"NEW@example.com","expires_at_millis":2}`
		elsewhere = `{"pending":true,"current_email":"c…@example.com","new_email":"other@example.com","expires_at_millis":2}`
		idle      = `{"pending":false}`
	)
	cases := []struct {
		name      string
		request   http.HandlerFunc
		status    http.HandlerFunc
		signedOut bool
		outcome   string
		errorKind string
		millis    int64
		// the result's new email, "" for no result
		newEmail string
	}{
		{name: "answered", request: testingRecheckAnswer(answered), outcome: RecheckOutcomeDone, newEmail: "new@example.com"},
		{name: "refused", request: testingRecheckAnswer(refused), outcome: RecheckOutcomeNotDone},
		{name: "lost, and the change waits", request: testingRecheckOutcomeUnknown, status: testingRecheckAnswer(waiting), outcome: RecheckOutcomeDone, errorKind: ApiErrorKindOutcomeUnknown, newEmail: "NEW@example.com"},
		{name: "lost, and nothing waits", request: testingRecheckOutcomeUnknown, status: testingRecheckAnswer(idle), outcome: RecheckOutcomeNotDone, errorKind: ApiErrorKindOutcomeUnknown},
		{name: "lost, and another address waits", request: testingRecheckOutcomeUnknown, status: testingRecheckAnswer(elsewhere), outcome: RecheckOutcomeNotDone, errorKind: ApiErrorKindOutcomeUnknown},
		{name: "in progress, and the change waits", request: testingRecheckInProgress, status: testingRecheckAnswer(waiting), outcome: RecheckOutcomeDone, errorKind: ApiErrorKindInProgress, millis: time.Hour.Milliseconds(), newEmail: "NEW@example.com"},
		{name: "in progress, and nothing waits yet", request: testingRecheckInProgress, status: testingRecheckAnswer(idle), outcome: RecheckOutcomeUnknown, errorKind: ApiErrorKindInProgress, millis: time.Hour.Milliseconds()},
		{name: "lost, and the status cannot be read", request: testingRecheckOutcomeUnknown, status: testingRecheckServerError, outcome: RecheckOutcomeUnknown, errorKind: ApiErrorKindOutcomeUnknown},
		{name: "unreadable, and the change waits", request: testingRecheckUnreadable, status: testingRecheckAnswer(waiting), outcome: RecheckOutcomeDone, errorKind: ApiErrorKindOutcomeUnknown, newEmail: "NEW@example.com"},
		{name: "unreadable, and nothing waits", request: testingRecheckUnreadable, status: testingRecheckAnswer(idle), outcome: RecheckOutcomeNotDone, errorKind: ApiErrorKindOutcomeUnknown},
		{name: "busy", request: testingRecheckUnavailable, outcome: RecheckOutcomeNotDone, errorKind: ApiErrorKindRetryShortly, millis: 1000},
		{name: "signed out", request: testingRecheckAnswer(answered), signedOut: true, outcome: RecheckOutcomeNotDone, errorKind: ApiErrorKindNotSent},
	}
	for _, c := range cases {
		routes := map[string]http.HandlerFunc{"POST /auth/email-change": c.request}
		if c.status != nil {
			routes["GET /auth/email-change"] = c.status
		}
		ctx, api := newTestingRecheckApi(t, routes)
		if c.signedOut {
			api.SetByJwt("")
		}
		recheck := api.authEmailChangeAndRecheck(ctx, &AuthEmailChangeArgs{NewEmail: " new@example.com "})
		newEmail := ""
		if recheck.Result != nil {
			newEmail = recheck.Result.NewEmail
		}
		if recheck.Outcome != c.outcome || recheck.ErrorKind != c.errorKind || recheck.RetryAfterMillis != c.millis || newEmail != c.newEmail {
			t.Errorf("%s: %s, kind %q, wait %d, new email %q; want %s, %q, %d, %q",
				c.name, recheck.Outcome, recheck.ErrorKind, recheck.RetryAfterMillis, newEmail, c.outcome, c.errorKind, c.millis, c.newEmail)
		}
	}
}

func TestAuthEmailChangeConfirmAndRecheckAnswersWhatTheConfirmationDid(t *testing.T) {
	const (
		complete = `{"current_confirmed":true,"new_confirmed":true,"complete":true,"email":"new@example.com","other_sessions_signed_out":true}`
		half     = `{"current_confirmed":true,"new_confirmed":false,"complete":false}`
		waiting  = `{"pending":true,"current_email":"c…@example.com","new_email":"new@example.com","current_confirmed":true}`
		idle     = `{"pending":false}`
		changed  = `{"network_user":{"user_name":"","verified":true,"auth_type":"email","network_name":"synthetic","user_auths":[{"user_auth":"new@example.com","auth_type":"email"}]}}`
		kept     = `{"network_user":{"user_name":"","verified":true,"auth_type":"email","network_name":"synthetic","user_auths":[{"user_auth":"old@example.com","auth_type":"email"}]}}`
	)
	cases := []struct {
		name     string
		confirm  http.HandlerFunc
		status   http.HandlerFunc
		user     http.HandlerFunc
		newEmail string
		outcome  string
		// what the result shows: "complete", "current" (the current code
		// confirmed, the new one to enter), "ended" (no_change), or "" for
		// no result
		shows string
	}{
		{name: "answered complete", confirm: testingRecheckAnswer(complete), newEmail: "new@example.com", outcome: RecheckOutcomeDone, shows: "complete"},
		{name: "answered with one code", confirm: testingRecheckAnswer(half), newEmail: "new@example.com", outcome: RecheckOutcomeNotDone, shows: "current"},
		{name: "lost, and the change waits", confirm: testingRecheckOutcomeUnknown, status: testingRecheckAnswer(waiting), newEmail: "new@example.com", outcome: RecheckOutcomeNotDone, shows: "current"},
		{name: "lost, and the change completed", confirm: testingRecheckOutcomeUnknown, status: testingRecheckAnswer(idle), user: testingRecheckAnswer(changed), newEmail: "New@Example.com", outcome: RecheckOutcomeDone, shows: "complete"},
		{name: "lost, and the change ended", confirm: testingRecheckOutcomeUnknown, status: testingRecheckAnswer(idle), user: testingRecheckAnswer(kept), newEmail: "new@example.com", outcome: RecheckOutcomeNotDone, shows: "ended"},
		{name: "in progress, and the change waits", confirm: testingRecheckInProgress, status: testingRecheckAnswer(waiting), newEmail: "new@example.com", outcome: RecheckOutcomeUnknown},
		{name: "in progress, and the change completed", confirm: testingRecheckInProgress, status: testingRecheckAnswer(idle), user: testingRecheckAnswer(changed), newEmail: "new@example.com", outcome: RecheckOutcomeDone, shows: "complete"},
		{name: "lost, without the new address", confirm: testingRecheckOutcomeUnknown, status: testingRecheckAnswer(idle), user: testingRecheckAnswer(changed), newEmail: "", outcome: RecheckOutcomeUnknown},
		{name: "lost, and the user cannot be read", confirm: testingRecheckOutcomeUnknown, status: testingRecheckAnswer(idle), user: testingRecheckServerError, newEmail: "new@example.com", outcome: RecheckOutcomeUnknown},
		{name: "unreadable, and the change completed", confirm: testingRecheckUnreadable, status: testingRecheckAnswer(idle), user: testingRecheckAnswer(changed), newEmail: "new@example.com", outcome: RecheckOutcomeDone, shows: "complete"},
		{name: "busy", confirm: testingRecheckUnavailable, newEmail: "new@example.com", outcome: RecheckOutcomeNotDone},
	}
	for _, c := range cases {
		routes := map[string]http.HandlerFunc{"POST /auth/email-change/confirm": c.confirm}
		if c.status != nil {
			routes["GET /auth/email-change"] = c.status
		}
		if c.user != nil {
			routes["GET /network/user"] = c.user
		}
		ctx, api := newTestingRecheckApi(t, routes)
		recheck := api.authEmailChangeConfirmAndRecheck(ctx, &AuthEmailChangeConfirmArgs{CurrentCode: "123456", NewCode: "654321"}, c.newEmail)
		shows := ""
		switch result := recheck.Result; {
		case result == nil:
		case result.Complete && result.Email != "":
			shows = "complete"
		case result.Error != nil && result.Error.EndsRequest():
			shows = "ended"
		case result.CurrentConfirmed && result.NeedsNewCode():
			shows = "current"
		default:
			shows = fmt.Sprintf("%+v", *result)
		}
		if recheck.Outcome != c.outcome || shows != c.shows {
			t.Errorf("%s: %s showing %q, want %s showing %q", c.name, recheck.Outcome, shows, c.outcome, c.shows)
		}
	}
}

// The helpers answer once, on an sdk goroutine, with a nil error, as the
// balance code redeem's does.
func TestAuthEmailChangeAndRecheckCallsBackOnce(t *testing.T) {
	ctx, api := newTestingRecheckApi(t, map[string]http.HandlerFunc{
		"POST /auth/email-change": testingRecheckOutcomeUnknown,
		"GET /auth/email-change":  testingRecheckAnswer(`{"pending":true,"new_email":"new@example.com"}`),
	})
	callback, results := connect.NewBlockingApiCallback[*AuthEmailChangeRecheck](ctx)
	api.AuthEmailChangeAndRecheck(&AuthEmailChangeArgs{NewEmail: "new@example.com"}, callback)
	select {
	case result := <-results:
		if result.Error != nil || result.Result == nil || result.Result.Outcome != RecheckOutcomeDone {
			t.Fatalf("called back with %+v, %v", result.Result, result.Error)
		}
	case <-time.After(time.Minute):
		t.Fatal("the helper never called back")
	}
}
