//go:build !sidecar_page

package sdk

// Why a sign-in call failed, on every sign-in step and every app: a kind each
// app words in its own translated line. The steps are the email-first
// discovery (AuthLogin), the password (AuthLoginWithPassword), the code,
// recovery phrase and wallet sign-ins, a network create, and a password set.
// SignInErrorText gives a failed call no words, so before this every app
// showed its generic line ("Something went wrong") for all of them: a person
// the api's attempt limit refused (a 429, also the edge's own limit) was never
// told to wait, tried again on every device, and each try was refused and
// counted again (support inbox 10236, monitor alert 229). The verify step
// reads the same kinds (VerifyRefusalKindForError).
//
// No kind tells whether an account exists: the api counts and refuses
// attempts by the address a person typed whether or not it has an account,
// and the other kinds are the transport's.
//
// A refusal the server answered with a result (an error message or code) is
// not a failed call: SignInErrorText words it, and the session cap keeps its
// own line. A keyed call that may have signed in (ApiErrorKindFor
// outcome_unknown or in_progress) is worded so where an app does.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"

	"github.com/urnetwork/connect"
)

// The kinds of a failed sign-in call (SignInFailureKindForError). The values
// are the verify step's (VerifyRefusalKind*).
const (
	// too many tries (HTTP 429): the api's limits on attempts for the address
	// typed or for the caller's address, or the edge's own limit, whose 429
	// carries no json. A try before the wait ends is refused and counted
	// again.
	SignInFailureKindTooManyTries = "too_many_tries"
	// the server could not take the call now (HTTP 503)
	SignInFailureKindBusy = "busy"
	// the call got no answer: offline, blocked, the name not resolved, the
	// connection refused or cut, or a timeout
	SignInFailureKindUnreachable = "unreachable"
	// any other failure: another refusal by HTTP status, or an answer that
	// could not be read
	SignInFailureKindFailed = "failed"
)

// The kind of a failed sign-in call, "" for nil. `callError` is the call's
// own error as the call handed it over (api_error_kind.go says how each
// binding keeps the typed error: gomobile takes the exception back as it is,
// the c abi the error's text). Read by its type, never its text.
// Exported to gomobile and the c abi.
func SignInFailureKindForError(callError error) string {
	if callError == nil {
		return ""
	}
	if apiErrorHoldsNilPointer(callError) {
		// malformed, so evidence of nothing; reading it would dereference nil
		return SignInFailureKindFailed
	}
	// an answer by HTTP status, also as a cause an exhausted request kept:
	// the server, or the edge in front of it, answered
	var statusError *connect.HttpStatusError
	if errors.As(callError, &statusError) && statusError != nil {
		switch statusError.StatusCode {
		case http.StatusTooManyRequests:
			return SignInFailureKindTooManyTries
		case http.StatusServiceUnavailable:
			return SignInFailureKindBusy
		default:
			return SignInFailureKindFailed
		}
	}
	if signInCallGotNoAnswer(callError) {
		return SignInFailureKindUnreachable
	}
	return SignInFailureKindFailed
}

// Whether err, with no answer by HTTP status in it, is a call that got no
// answer: every attempt of the strategy failed
// (connect.HttpRequestExhaustedError), or the transport failed (the url.Error
// the http client wraps around every transport failure, a net.Error, a
// connection cut before the answer ended) or timed out.
//
// A call that an app's remote relays gets no answer when its session ends. It
// counts here only when the device process never got it, so its proof, such as
// a mailed code, is unspent and the same call can be made again. One that may
// have run keeps the words of any other failure: a call under a key already
// repeated itself for as long as that is safe, and ended with an unknown
// outcome (ApiErrorKindFor), and a verify has no key.
func signInCallGotNoAnswer(err error) bool {
	var sessionError *deviceRemoteHttpSessionError
	if errors.As(err, &sessionError) {
		return !sessionError.forwarded && !errors.Is(err, connect.ErrIdempotentOperationFailed)
	}
	var exhaustedError *connect.HttpRequestExhaustedError
	if errors.As(err, &exhaustedError) {
		return true
	}
	var urlError *url.Error
	if errors.As(err, &urlError) {
		return true
	}
	var netError net.Error
	if errors.As(err, &netError) {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF)
}
