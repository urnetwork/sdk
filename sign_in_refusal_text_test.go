// The words an app shows for a refused sign-in (sign_in_refusal_text.go): the
// server's sentence when it sent one, else none and the app's generic line.
// On 2026-12-06 Windows, Linux and ur.io showed "Error signing in with X" for
// X's refusal of an account without a confirmed email, which says what to do.
package sdk

import (
	"net/url"
	"testing"
)

const signInRefusalTestNoEmail = "Your X account has no confirmed email address. Add one in X's settings and try again, or sign in another way."

func TestSignInRefusalTextIsTheServersSentence(t *testing.T) {
	for message, want := range map[string]string{
		signInRefusalTestNoEmail:                                           signInRefusalTestNoEmail,
		"  Could not verify your sign in. Please try again.  ":             "Could not verify your sign in. Please try again.",
		"401 Could not verify your sign in. Please try again.":             "Could not verify your sign in. Please try again.",
		"X rejected the sign-in: invalid_grant.":                           "X rejected the sign-in: invalid_grant.",
		"user_auth person@example.com already exists for a different user": "user_auth person@example.com already exists for a different user",
	} {
		if got := SignInRefusalText(message); got != want {
			t.Errorf("%q: %q, want %q", message, got, want)
		}
	}
}

// A protocol code or nothing is no words for a person: the app's own line.
func TestSignInRefusalTextOfACodeIsNone(t *testing.T) {
	for _, message := range []string{"", "   ", "invalid_request", "server_error", "access_denied", "401", "400 invalid_scope", "AADSTS50011"} {
		if got := SignInRefusalText(message); got != "" {
			t.Errorf("%q: %q, want none", message, got)
		}
	}
}

// X's refusal of an account without a confirmed email reaches the app as the
// server's sentence; a refusal by code, a back-out and an unconfigured api
// keep the app's own lines.
func TestBrowserSignInRefusalTextOfAReturn(t *testing.T) {
	attempt, _ := newXTestAttempt(t, "ios")
	finish := func(errorText string) string {
		_, err := attempt.Finish(xTestReturnUrl("urnetwork", url.Values{"state": {attempt.GetState()}, "error": {errorText}}))
		if err == nil {
			t.Fatalf("%q: finished", errorText)
		}
		return BrowserSignInRefusalText(err.Error())
	}
	if got := finish(signInRefusalTestNoEmail); got != signInRefusalTestNoEmail {
		t.Fatalf("no email: %q", got)
	}
	for _, errorText := range []string{"invalid_request", "access_denied", "not_configured", "server_error"} {
		if got := finish(errorText); got != "" {
			t.Errorf("%q: %q, want none", errorText, got)
		}
	}
	// a stale attempt and another attempt's return are the app's to word
	if got := BrowserSignInRefusalText("expired: the sign-in took too long; try again"); got != "" {
		t.Errorf("expired: %q", got)
	}
	if got := BrowserSignInRefusalText("not_this_attempt: the return is for another attempt"); got != "" {
		t.Errorf("not this attempt: %q", got)
	}
}

// A failed call shows the app's generic line, never Go's error or a raw
// response body, whatever the result would have said. Before, the password,
// code, recovery phrase, create network and verify paths showed the call's
// error as Go wrote it on Android, Windows and Linux: offline, "Post ...:
// dial tcp ...: no such host"; a refusal by HTTP status, "400 Bad Request:
// invalid_request".
func TestSignInErrorTextOfAFailedCallIsNone(t *testing.T) {
	for _, callError := range []string{
		`Post "https://api.example/auth/login-with-password": dial tcp: lookup api.example: no such host`,
		"context deadline exceeded",
		"400 Bad Request: invalid_request",
		"401 Unauthorized: credential_rejected",
		"500 Internal Server Error: Error. Please email support@example.com for help.",
		"502 Bad Gateway: <html><body>Bad gateway</body></html>",
		"unexpected end of JSON input",
	} {
		if got := SignInErrorText(callError, ""); got != "" {
			t.Errorf("%q: %q, want none", callError, got)
		}
		if got := SignInErrorText(callError, signInRefusalTestNoEmail); got != "" {
			t.Errorf("%q with a refusal: %q, want none", callError, got)
		}
	}
}

// A refusal shows the server's sentence, as single sign-on does, and the
// app's generic line for a bare code or none. Apple dropped the sentence on
// a wrong password, and Android, Windows and Linux showed "invalid_request"
// as it came.
func TestSignInErrorTextOfARefusalIsTheServersSentence(t *testing.T) {
	cases := []struct {
		refusal string
		want    string
	}{
		{refusal: "Invalid user or password.", want: "Invalid user or password."},
		{refusal: signInRefusalTestNoEmail, want: signInRefusalTestNoEmail},
		{refusal: "401 Could not verify your sign in. Please try again.", want: "Could not verify your sign in. Please try again."},
		{refusal: "invalid_request", want: ""},
		{refusal: "  ", want: ""},
		{refusal: "", want: ""},
	}
	for _, c := range cases {
		if got := SignInErrorText("", c.refusal); got != c.want {
			t.Errorf("%q: %q, want %q", c.refusal, got, c.want)
		}
		if got := SignInErrorText("", c.refusal); got != SignInRefusalText(c.refusal) {
			t.Errorf("%q: %q, SignInRefusalText %q", c.refusal, got, SignInRefusalText(c.refusal))
		}
	}
}
