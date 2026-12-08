package sdk

import (
	"testing"
)

// A deletion that failed is a kind the apps word themselves; Windows and Linux
// showed the call's own error under their line.
func TestDeleteAccountErrorKindFor(t *testing.T) {
	cases := []struct {
		callError string
		hasResult bool
		hasError  bool
		want      string
	}{
		{hasResult: true, want: ""},
		{hasResult: true, hasError: true, want: DeleteAccountErrorKindRefused},
		{callError: `Post "https://api.example/network/delete": dial tcp: lookup api.example: no such host`, want: DeleteAccountErrorKindFailed},
		{callError: "502 Bad Gateway: <html></html>", want: DeleteAccountErrorKindFailed},
		{hasResult: false, want: DeleteAccountErrorKindFailed},
	}
	for _, c := range cases {
		if got := DeleteAccountErrorKindFor(c.callError, c.hasResult, c.hasError); got != c.want {
			t.Errorf("DeleteAccountErrorKindFor(%q, %t, %t) = %q, want %q", c.callError, c.hasResult, c.hasError, got, c.want)
		}
	}
}
