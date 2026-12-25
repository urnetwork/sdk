//go:build !sidecar_page

package sdk

// What the verify step says when a code does not sign in, on every app: a kind
// each app words in its own translated line, never the server's English (owner
// 2026-12-08). The verify step alone sets SignInErrorText's server words aside:
// the server's verify refusals ("Invalid code.", a spent code's line) are
// English sentences about the code, and every app has its own translated line
// for a refused code.
//
// A call that failed before the server checked the code says why (monitor
// alert 202): a person who made too many tries is told to wait, a person whose
// call got no answer to check the connection, and a busy server to try again
// in a moment. One line for all of them ("Something went wrong") left a person
// who was rate limited retyping codes, each try refused again. ur.io's verify
// screen words the same kinds (mmm 3a1e57ca5), and so does every other
// sign-in step (SignInFailureKindForError).

import (
	"strings"
)

// The kinds of a failed verify (VerifyRefusalKindForError).
const (
	// the server refused the code: wrong, expired or spent
	VerifyRefusalKindCode = "code"
	// the account's cap of active sessions refused the sign-in the code was for
	VerifyRefusalKindSessionLimit = "session_limit"
	// the code was not checked, too many tries (HTTP 429): the api's limits on
	// attempts and wrong codes for the account or the address, or the edge's
	// own limit, whose 429 carries no json
	VerifyRefusalKindTooManyTries = "too_many_tries"
	// the code was not checked, the server could not take the call now (HTTP
	// 503)
	VerifyRefusalKindBusy = "busy"
	// the code was not checked, the call got no answer: offline, blocked, the
	// name not resolved, the connection refused or cut, or a timeout
	VerifyRefusalKindUnreachable = "unreachable"
	// any other failure: another refusal by HTTP status, an answer that could
	// not be read, or an answer with no result
	VerifyRefusalKindFailed = "failed"
)

// The kind of a failed AuthVerify call, "" when it did not fail. `callError` is
// the call's own error as the call handed it over, nil when it answered
// (api_error_kind.go says how each binding keeps the typed error: gomobile
// takes the exception back as it is, the c abi the error's text); `hasResult`
// whether the answer carried a result; `refusalCode` and `refusalMessage` its
// result error's code and message, "" for none. The call's error is read by
// its type, never its text.
// Exported to gomobile and the c abi.
func VerifyRefusalKindForError(callError error, hasResult bool, refusalCode string, refusalMessage string) string {
	switch {
	case callError != nil:
		return verifyCallErrorKind(callError)
	case !hasResult:
		return VerifyRefusalKindFailed
	case refusalCode == SessionErrorCodeLimitReached:
		return VerifyRefusalKindSessionLimit
	case refusalCode != "" || strings.TrimSpace(refusalMessage) != "":
		return VerifyRefusalKindCode
	default:
		return ""
	}
}

// The kind of a failed AuthVerify call by its error's text, which names no
// kind: every failed call is VerifyRefusalKindFailed. Kept for the app builds
// that still pass the text until every app's main calls
// VerifyRefusalKindForError, which tells too many tries, no answer and a busy
// server apart.
//
// Deprecated: use VerifyRefusalKindForError.
// Exported to gomobile and the c abi.
func VerifyRefusalKindFor(callError string, hasResult bool, refusalCode string, refusalMessage string) string {
	if callError != "" {
		return VerifyRefusalKindFailed
	}
	return VerifyRefusalKindForError(nil, hasResult, refusalCode, refusalMessage)
}

// The kind of a verify call's own error, not nil: a failed sign-in call's
// (SignInFailureKindForError), whose kinds have the same values.
func verifyCallErrorKind(err error) string {
	return SignInFailureKindForError(err)
}
