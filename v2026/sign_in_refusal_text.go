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

import (
	"regexp"
	"strings"
)

// a single token: letters, digits and the punctuation of protocol codes
var signInRefusalCodePattern = regexp.MustCompile(`^[A-Za-z0-9_.:/-]+$`)

// an HTTP status in front of the words
var signInRefusalStatusPattern = regexp.MustCompile(`^[1-5][0-9][0-9] +`)

// The server's words for a refused sign-in, "" when it sent none a person can
// read: the app then shows its own generic line.
func SignInRefusalText(message string) string {
	text := strings.TrimSpace(message)
	text = strings.TrimSpace(signInRefusalStatusPattern.ReplaceAllString(text, ""))
	if text == "" || signInRefusalCodePattern.MatchString(text) {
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
