//go:build !sidecar_page

package sdk

// What the delete-account sheet says when the account was not deleted, on
// every app (owner 2026-12-08: "Fix now, through the SDK"): a kind each app
// words in its own translated line. Windows and Linux put the call's own error
// under their line: Go's words offline ("Post ...: dial tcp ...").
//
// The server refuses a deletion in the result with a sentence for the person
// (a Stripe or Google Play cancellation that failed, an App Store subscription
// that still renews), which the apps show under their line. A call that failed
// has no words for a person.

// The kinds of a NetworkDelete call that did not delete the account
// (DeleteAccountErrorKindFor).
const (
	// the server refused: the app shows its line, and the result error's words
	DeleteAccountErrorKindRefused = "refused"
	// the call failed, or answered with no result: the app shows its line
	// only, never the call's error
	DeleteAccountErrorKindFailed = "failed"
)

// The kind of a NetworkDelete call, "" when it deleted the account. `callError`
// is the call's own error, "" when it answered; `hasResult` whether the answer
// carried a result; `hasError` whether that result carried an error.
// Exported to gomobile and the c abi.
func DeleteAccountErrorKindFor(callError string, hasResult bool, hasError bool) string {
	switch {
	case callError != "" || !hasResult:
		return DeleteAccountErrorKindFailed
	case hasError:
		return DeleteAccountErrorKindRefused
	default:
		return ""
	}
}
