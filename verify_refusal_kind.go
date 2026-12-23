//go:build !sidecar_page

package sdk

// What the verify step says when a code does not sign in, on every app: a kind
// each app words in its own translated line, never the server's English (owner
// 2026-12-08). The verify step alone sets SignInErrorText's server words aside:
// the server's verify refusals ("Invalid code.", a spent code's line) are
// English sentences about the code, and every app has its own translated line
// for a refused code.

import (
	"strings"
)

// The kinds of a failed verify (VerifyRefusalKindFor).
const (
	// the server refused the code: wrong, expired or spent
	VerifyRefusalKindCode = "code"
	// the account's cap of active sessions refused the sign-in the code was for
	VerifyRefusalKindSessionLimit = "session_limit"
	// the call failed: offline, a timeout, a refusal by HTTP status, or an
	// answer with no result
	VerifyRefusalKindFailed = "failed"
)

// The kind of a failed AuthVerify call, "" when it did not fail. `callError` is
// the call's own error, "" when it answered; `hasResult` whether the answer
// carried a result; `refusalCode` and `refusalMessage` its result error's code
// and message, "" for none.
// Exported to gomobile and the c abi.
func VerifyRefusalKindFor(callError string, hasResult bool, refusalCode string, refusalMessage string) string {
	switch {
	case callError != "" || !hasResult:
		return VerifyRefusalKindFailed
	case refusalCode == SessionErrorCodeLimitReached:
		return VerifyRefusalKindSessionLimit
	case refusalCode != "" || strings.TrimSpace(refusalMessage) != "":
		return VerifyRefusalKindCode
	default:
		return ""
	}
}
