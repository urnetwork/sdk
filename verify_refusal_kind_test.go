package sdk

import (
	"testing"
)

// A failed verify is a kind the apps word in their own translated line. The
// sign-in words rule (SignInErrorText) showed the server's English sentence
// for a refused code ("Invalid code.") on every app.
func TestVerifyRefusalKindFor(t *testing.T) {
	cases := []struct {
		callError      string
		hasResult      bool
		refusalCode    string
		refusalMessage string
		want           string
	}{
		{callError: "", hasResult: true, want: ""},
		{callError: "", hasResult: true, refusalMessage: "Invalid code.", want: VerifyRefusalKindCode},
		{callError: "", hasResult: true, refusalCode: "code_spent", refusalMessage: "This code was already used.", want: VerifyRefusalKindCode},
		{callError: "", hasResult: true, refusalCode: SessionErrorCodeLimitReached, refusalMessage: "Too many sessions.", want: VerifyRefusalKindSessionLimit},
		{callError: `Post "https://api.example/auth/verify": dial tcp: lookup api.example: no such host`, want: VerifyRefusalKindFailed},
		{callError: "400 Bad Request: invalid_request", want: VerifyRefusalKindFailed},
		{callError: "", hasResult: false, want: VerifyRefusalKindFailed},
	}
	for _, c := range cases {
		if got := VerifyRefusalKindFor(c.callError, c.hasResult, c.refusalCode, c.refusalMessage); got != c.want {
			t.Errorf("VerifyRefusalKindFor(%q, %t, %q, %q) = %q, want %q", c.callError, c.hasResult, c.refusalCode, c.refusalMessage, got, c.want)
		}
	}
}
