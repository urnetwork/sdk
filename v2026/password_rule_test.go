package sdk

import (
	"strings"
	"testing"
)

// A new password needs 12 characters, counted as a person reads them. The
// desktop apps counted UTF-8 bytes, so "привет" (6 letters, 12 bytes) passed
// there and failed on the mobile apps.
func TestPasswordLongEnoughCountsCharacters(t *testing.T) {
	cases := []struct {
		password string
		want     bool
	}{
		{password: "", want: false},
		{password: strings.Repeat("a", 11), want: false},
		{password: strings.Repeat("a", 12), want: true},
		// 6 letters, 12 bytes
		{password: "привет", want: false},
		// 11 letters, 22 bytes
		{password: strings.Repeat("я", 11), want: false},
		{password: strings.Repeat("я", 12), want: true},
		// 12 code points, 48 bytes
		{password: strings.Repeat("👍", 12), want: true},
		{password: strings.Repeat("👍", 11), want: false},
	}
	for _, c := range cases {
		if got := PasswordLongEnough(c.password); got != c.want {
			t.Errorf("PasswordLongEnough(%q) = %t, want %t", c.password, got, c.want)
		}
	}
}

// Every password the rule passes has at least the server's byte minimum.
func TestPasswordLongEnoughPassesTheServersByteCount(t *testing.T) {
	for _, password := range []string{strings.Repeat("a", 12), strings.Repeat("я", 12), strings.Repeat("👍", 12)} {
		if PasswordLongEnough(password) && len(password) < PasswordMinLength {
			t.Errorf("%q passes with %d bytes", password, len(password))
		}
	}
}
