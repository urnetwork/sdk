//go:build !sidecar_page

package sdk

// The words an app shows for a refused sign-in, on every app and every
// provider. The api says why it refused a sign-in in a sentence: an
// AuthLoginResult, NetworkCreateResult or AddAuthResult error message, or the
// browser sign-in's server callback (the `error` of a Microsoft or X return,
// for example X's "Your X account has no confirmed email address. Add one in
// X's settings and try again, or sign in another way."). The person needs
// those words to act on, so an app shows them, and its own generic line
// ("Error signing in with X") only when there are none (owner, 2026-12-06,
// Question 90: refuse with a clear message).
//
// A bare protocol code ("invalid_request", "server_error", "access_denied")
// is not a sentence for a person, nor is an empty message: both count as
// none. A leading HTTP status ("401 ") is not part of the words.
//
// A call that failed has no words for a person either. SignInErrorText gives
// the app's generic line for it on every sign-in path, so no screen shows
// Go's error or a raw response body.

import (
	"regexp"
	"strings"
	"sync"
)

// a single token: letters, digits and the punctuation of protocol codes.
// Compiled on first use, as signInRefusalStatusPattern, so neither is carried
// from init (the ios network extension's memory budget).
var signInRefusalCodePattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[A-Za-z0-9_.:/-]+$`)
})

// an HTTP status in front of the words
var signInRefusalStatusPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[1-5][0-9][0-9] +`)
})

// The words a sign-in screen shows for a failed sign-in call, on every app and
// every path: the email-first discovery, password, code, recovery phrase,
// wallet and Bittensor sign-ins, create network and verify (owner,
// 2026-12-08: "Fix now, through the SDK"). `callError` is the call's own error
// (its err), "" when the call returned a result. `refusal` is the result
// error's message, "" when there is none. "" means the app's generic line.
//
// The server's words for a refusal (SignInRefusalText). A call that failed
// has none: offline, a timeout, a dropped connection, a refusal by HTTP
// status, a response that is not the api's. Its text is Go's ("Post ...:
// dial tcp ...") or the response's raw body ("400 Bad Request:
// invalid_request"), so it is never shown. The apps showed it on these paths,
// and the server's words only on single sign-on.
func SignInErrorText(callError string, refusal string) string {
	if callError != "" {
		return ""
	}
	return SignInRefusalText(refusal)
}

// The server's words for a refused sign-in, "" when it sent none a person can
// read: the app then shows its own generic line.
func SignInRefusalText(message string) string {
	text := strings.TrimSpace(message)
	text = strings.TrimSpace(signInRefusalStatusPattern().ReplaceAllString(text, ""))
	if text == "" || signInRefusalCodePattern().MatchString(text) {
		return ""
	}
	return text
}

// The server's words for a browser sign-in return the server or the provider
// refused (an error of MicrosoftSignInAttempt.Finish or XSignInAttempt.Finish
// whose code is BrowserSignInErrorCodeFailed), "" for every other code, whose
// line each app words itself, and when the server sent no readable words.
func BrowserSignInRefusalText(errorMessage string) string {
	code, message, found := strings.Cut(errorMessage, ": ")
	if !found || code != BrowserSignInErrorCodeFailed {
		return ""
	}
	return SignInRefusalText(message)
}
