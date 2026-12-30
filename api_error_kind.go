//go:build !sidecar_page

package sdk

// The kind of an api call's failure: the sdk's one classifier of the error an
// api call ends with (owner decision, 2026-12-14), so no app reads connect's
// or the server's English to tell what happened.
//
// A keyed call (connect api_idempotency.go) is one operation: its requests
// carry one idempotency key, and while the outcome is unknown the operation
// retries with that key until its deadline. The error it ends with is one of:
//   - ApiErrorKindOutcomeUnknown: the operation ended without a definitive
//     answer (connect.ErrIdempotentOperationFailed): the server answered that
//     a copy of the request ended without an answer, or the deadline passed
//     with no answer. Or the server answered that it cannot give the
//     request's answer, met as it is (a bare connect.HttpStatusError, owner
//     2026-12-15): 409 idempotency_answer_not_retained answers a repeat of a
//     request that ran but whose answer was too large to keep, and that does
//     not run again under the key, and connect's operation hands it back as
//     the key's answer; 409 idempotency_outcome_unknown met without an
//     operation says a copy of the request ended without an answer (server
//     router/idempotency.go). The request may or may not have taken effect:
//     re-check the state before saying it failed, and say "couldn't
//     confirm" when the state cannot tell. Never offer "try again" at once,
//     which would run it a second time. A call, keyed or not, whose answer
//     arrived and could not be read is one too
//     (connect.HttpAnswerUnreadableError): the server answered, so the request
//     most likely ran, and no copy of it still does.
//   - ApiErrorKindInProgress: the same, while the first copy may still be
//     running: the server's last answer was that the key's request is in
//     progress (409 idempotency_in_progress), or the last request timed out.
//     Wait, then re-check.
//   - ApiErrorKindNotSent: the call was refused before any of it was sent
//     (connect.RequestNotSentError), such as a call that administers the
//     account made without the network credential
//     (ErrNetworkCredentialRequired). Or the server refused it for a recent
//     sign-in, 403 sign_in_again (server session/limited_sign_in.go), before
//     any of it ran. Nothing ran: the person signs in again. They are not
//     signed out by it. A call that only waited too long for its turn to be
//     sent, such as under a rate limit, is not one: signing in again would
//     not help it.
//   - ApiErrorKindRetryShortly: the server could not take the request now
//     (HTTP 503, such as the server's 503 idempotency_unavailable when its
//     store of keys is unavailable). Nothing ran: back off for
//     ApiErrorRetryAfterMillisFor, then make a new attempt.
//   - ApiErrorKindListTooLong: a list the sdk reads a page at a time
//     (api_list_page.go: the network's devices, its points) is longer than
//     the sdk keeps in one list, so the read refused the whole list rather
//     than hand on part of it as all of it (errListTooLong). Nothing failed
//     to send or answer, and reading again refuses the same while the list is
//     that long: say the list is too long to show here, not "try again".
//   - ApiErrorKindFailed: any other failure, such as a refusal without a
//     result, or a call without a key that got no answer. So is a 200 answer
//     whose body is not json, here and in the TypeScript twin
//     (js/src/api_error_kind.ts; both replay its vector). Go and the c abi's
//     hosts decode an answer into a type, so only they meet an unreadable
//     one.
//
// "" is no failure. A result's error code (result.error.code, with
// ResultErrors) is a refusal the server answered, never one of these.
//
// The classifier reads Go's typed errors with errors.Is and errors.As, never
// their text. How each binding keeps the typed error:
//   - gomobile: an error reaches Kotlin or Swift as an exception (NSError)
//     that holds the Go error itself. Pass that exception back as it is, and
//     the classifier reads the Go error.
//   - c abi: an error crosses as its text, and an error parameter takes that
//     text back: the bridge resolves it to the Go error it handed out under
//     that text (cgo errors.go). A host that cannot decode an answer has the
//     bridge hand out its error (urnet_unreadable_answer_error), as the c++
//     wrapper does.
//   - js/wasm: the Error an api promise rejects with carries the kind and
//     the wait, read from the Go error when it was made (js api_error.go).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/urnetwork/connect"
)

// The kinds of an api call's failure (ApiErrorKindFor). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// the request may or may not have taken effect: re-check
	ApiErrorKindOutcomeUnknown = "outcome_unknown"
	// the request may or may not have taken effect, and its first copy may
	// still be running: wait, then re-check
	ApiErrorKindInProgress = "in_progress"
	// refused before it was sent, or by the server until the person signs in
	// again: nothing ran
	ApiErrorKindNotSent = "not_sent"
	// the server could not take it now: nothing ran; wait, then try again
	ApiErrorKindRetryShortly = "retry_shortly"
	// a list longer than the sdk keeps, refused whole: reading again refuses
	// the same while it is that long
	ApiErrorKindListTooLong = "list_too_long"
	// any other failure
	ApiErrorKindFailed = "failed"
)

// The codes of the server's 409 answers about a keyed request (server
// router/idempotency.go). Protocol values.
const (
	// another copy holds the key (IdempotencyErrorCodeInProgress)
	apiIdempotencyErrorCodeInProgress = "idempotency_in_progress"
	// a repeat of a request that ran, whose answer was too large to keep
	// (IdempotencyErrorCodeNotRetained)
	apiIdempotencyErrorCodeAnswerNotRetained = "idempotency_answer_not_retained"
	// a copy ended without an answer (IdempotencyErrorCodeOutcomeUnknown)
	apiIdempotencyErrorCodeOutcomeUnknown = "idempotency_outcome_unknown"
)

// The kind of err, an api call's failure (see the file comment): "" for nil,
// else one of ApiErrorKind*.
func ApiErrorKindFor(err error) string {
	if err == nil {
		return ""
	}
	if apiErrorHoldsNilPointer(err) {
		// malformed, so evidence of nothing; reading it would dereference nil
		return ApiErrorKindFailed
	}
	if errors.Is(err, errListTooLong) {
		return ApiErrorKindListTooLong
	}
	if errors.Is(err, connect.ErrIdempotentOperationFailed) {
		if apiErrorLastRequestInProgress(err) {
			return ApiErrorKindInProgress
		}
		return ApiErrorKindOutcomeUnknown
	}
	if apiErrorNotSent(err) {
		return ApiErrorKindNotSent
	}
	var statusError *connect.HttpStatusError
	if errors.As(err, &statusError) && statusError != nil {
		switch {
		case statusError.StatusCode == http.StatusServiceUnavailable:
			return ApiErrorKindRetryShortly
		case sidecarTeamAsksSignIn(statusError):
			return ApiErrorKindNotSent
		case apiStatusErrorInProgress(statusError):
			// a call whose caller ended it while another copy ran: the key's
			// first copy may still be running
			return ApiErrorKindInProgress
		case apiStatusErrorOutcomeUnknown(statusError):
			// the server cannot give the answer: the request may have run
			return ApiErrorKindOutcomeUnknown
		}
	}
	var unreadableError *connect.HttpAnswerUnreadableError
	if errors.As(err, &unreadableError) {
		// the server answered, and what the request did can't be read
		return ApiErrorKindOutcomeUnknown
	}
	return ApiErrorKindFailed
}

// The wait the server asked for before the next attempt (Retry-After), in
// milliseconds: the server's answer that a key's request is in progress, or a
// 503 or a 429 that names one. 0 for nil and for a failure without one.
func ApiErrorRetryAfterMillisFor(err error) int64 {
	if err == nil || apiErrorHoldsNilPointer(err) {
		return 0
	}
	var statusError *connect.HttpStatusError
	if !errors.As(err, &statusError) || statusError == nil || statusError.RetryAfter <= 0 {
		return 0
	}
	return statusError.RetryAfter.Milliseconds()
}

// Whether the last request of an operation that failed may still be running:
// the server answered that another copy holds the key, or the request timed
// out with no answer.
func apiErrorLastRequestInProgress(err error) bool {
	var statusError *connect.HttpStatusError
	if errors.As(err, &statusError) && statusError != nil {
		return apiStatusErrorInProgress(statusError)
	}
	return apiErrorTimedOut(err)
}

// Whether err is a request that timed out with no answer.
func apiErrorTimedOut(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// url.Error, net.Error and os.ErrDeadlineExceeded report Timeout()
	var timeoutError interface{ Timeout() bool }
	return errors.As(err, &timeoutError) && timeoutError.Timeout()
}

// Whether statusError is the server's answer that another copy of the keyed
// request holds its key.
func apiStatusErrorInProgress(statusError *connect.HttpStatusError) bool {
	return apiIdempotencyConflictCode(statusError) == apiIdempotencyErrorCodeInProgress
}

// Whether statusError is the server's answer that it cannot give the keyed
// request's answer, which may have run: its answer was not kept, or a copy
// ended without one.
func apiStatusErrorOutcomeUnknown(statusError *connect.HttpStatusError) bool {
	switch apiIdempotencyConflictCode(statusError) {
	case apiIdempotencyErrorCodeAnswerNotRetained, apiIdempotencyErrorCodeOutcomeUnknown:
		return true
	default:
		return false
	}
}

// The code of a 409 answer's json body, "" for another status or a body
// without one.
func apiIdempotencyConflictCode(statusError *connect.HttpStatusError) string {
	if statusError.StatusCode != http.StatusConflict {
		return ""
	}
	var refusal struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(statusError.Body, &refusal) != nil {
		return ""
	}
	return refusal.Code
}

// Whether err was refused before any of its request was sent: a
// connect.RequestNotSentError on err's own chain. As connect reads it
// (idempotencyRequestNotSent), the parts of a join are not searched, since
// another part may have reached the server. connect marks a request that ended
// while it waited for its turn the same way: that is a wait, not a refusal, so
// it reads as the rate limit, the timeout or the cancel that ended it.
func apiErrorNotSent(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if _, ok := err.(*connect.RequestNotSentError); ok {
			var limited *connect.HttpRateLimitedError
			return !errors.As(err, &limited) &&
				!errors.Is(err, context.DeadlineExceeded) &&
				!errors.Is(err, context.Canceled)
		}
	}
	return false
}

// Whether err's tree, its chain and the parts of its joins, holds a nil
// pointer (or another nil reference) in a non-nil error interface: a
// malformed error, as connect's idempotencyHoldsNilPointer reads it. The tree
// is read without unwrapping a nil pointer, whose Unwrap may dereference nil.
func apiErrorHoldsNilPointer(err error) bool {
	if err == nil {
		return false
	}
	if clientControlErrorIsNil(err) {
		return true
	}
	switch wrapper := err.(type) {
	case interface{ Unwrap() error }:
		return apiErrorHoldsNilPointer(wrapper.Unwrap())
	case interface{ Unwrap() []error }:
		for _, part := range wrapper.Unwrap() {
			if apiErrorHoldsNilPointer(part) {
				return true
			}
		}
	}
	return false
}
