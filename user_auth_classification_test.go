package sdk

import (
	"testing"
)

// One rule for the login's email or phone field on every app. Windows and
// Linux took any text with an "@" (3 characters or more), or 7 ASCII digits,
// so they sent "(555) 123-4567" as typed and enabled Get started for "abc".
// Android and Apple each kept their own email pattern.
func TestClassifyUserAuthKinds(t *testing.T) {
	cases := []struct {
		userAuth string
		kind     string
	}{
		{userAuth: "", kind: UserAuthKindEmpty},
		{userAuth: " \t ", kind: UserAuthKindEmpty},

		{userAuth: "someone@example.com", kind: UserAuthKindEmail},
		{userAuth: " someone@example.com ", kind: UserAuthKindEmail},
		{userAuth: "Some.One+tag@Mail.Example.COM", kind: UserAuthKindEmail},
		{userAuth: "some_one%x-y@example.co", kind: UserAuthKindEmail},
		{userAuth: "someone@example-mail.com", kind: UserAuthKindEmail},
		{userAuth: "someone@example.xn--p1ai", kind: UserAuthKindEmail},
		{userAuth: "1234@example.com", kind: UserAuthKindEmail},

		{userAuth: "+15551234567", kind: UserAuthKindPhone},
		{userAuth: "+44 7911 123456", kind: UserAuthKindPhone},
		{userAuth: "1234567", kind: UserAuthKindPhone},

		// the desktop apps sent these as typed
		{userAuth: "(555) 123-4567", kind: UserAuthKindInvalidPhone},
		{userAuth: "555-123-4567", kind: UserAuthKindInvalidPhone},
		{userAuth: "07911123456", kind: UserAuthKindInvalidPhone},

		// the desktop apps enabled Get started for these
		{userAuth: "abc", kind: UserAuthKindInvalid},
		{userAuth: "abc@", kind: UserAuthKindInvalid},
		{userAuth: "@example.com", kind: UserAuthKindInvalid},
		{userAuth: "a@b", kind: UserAuthKindInvalid},
		{userAuth: "someone@example", kind: UserAuthKindInvalid},
		{userAuth: "555-CALL-NOW", kind: UserAuthKindInvalid},
		// a top-level domain of one letter, or of digits
		{userAuth: "someone@example.c", kind: UserAuthKindInvalid},
		{userAuth: "someone@example.123", kind: UserAuthKindInvalid},
		// net/mail, as the server reads it, refuses these local parts
		{userAuth: "some..one@example.com", kind: UserAuthKindInvalid},
		{userAuth: ".someone@example.com", kind: UserAuthKindInvalid},
		{userAuth: "someone.@example.com", kind: UserAuthKindInvalid},
		// not a bare address
		{userAuth: "Some One <someone@example.com>", kind: UserAuthKindInvalid},
		{userAuth: "some one@example.com", kind: UserAuthKindInvalid},
		{userAuth: "someone@@example.com", kind: UserAuthKindInvalid},
		{userAuth: "someone@example..com", kind: UserAuthKindInvalid},
		{userAuth: "someone@example.com.", kind: UserAuthKindInvalid},
		{userAuth: "someone@-example.com", kind: UserAuthKindInvalid},
		{userAuth: "someone@exa_mple.com", kind: UserAuthKindInvalid},
	}
	for _, c := range cases {
		if got := ClassifyUserAuth(c.userAuth).Kind; got != c.kind {
			t.Errorf("ClassifyUserAuth(%q).Kind = %q, want %q", c.userAuth, got, c.kind)
		}
	}
}

// Continue is enabled for an email address, a phone number, and a phone
// number in another format, for which it shows the format message and sends
// nothing. Empty or invalid text keeps it disabled, so "abc" can no longer
// enable a Get started that does nothing. Only an email address or a phone
// number is valid: a screen that sends the field (create, reset) needs that.
func TestClassifyUserAuthContinue(t *testing.T) {
	cases := []struct {
		userAuth                 string
		valid                    bool
		canContinue              bool
		continueShowsPhoneFormat bool
	}{
		{userAuth: "", valid: false, canContinue: false, continueShowsPhoneFormat: false},
		{userAuth: "someone@example.com", valid: true, canContinue: true, continueShowsPhoneFormat: false},
		{userAuth: "+15551234567", valid: true, canContinue: true, continueShowsPhoneFormat: false},
		{userAuth: "(555) 123-4567", valid: false, canContinue: true, continueShowsPhoneFormat: true},
		{userAuth: "abc", valid: false, canContinue: false, continueShowsPhoneFormat: false},
		{userAuth: "abc@", valid: false, canContinue: false, continueShowsPhoneFormat: false},
	}
	for _, c := range cases {
		classification := ClassifyUserAuth(c.userAuth)
		if classification.Valid != c.valid {
			t.Errorf("ClassifyUserAuth(%q).Valid = %t, want %t", c.userAuth, classification.Valid, c.valid)
		}
		if classification.CanContinue != c.canContinue {
			t.Errorf("ClassifyUserAuth(%q).CanContinue = %t, want %t", c.userAuth, classification.CanContinue, c.canContinue)
		}
		if classification.ContinueShowsPhoneFormat != c.continueShowsPhoneFormat {
			t.Errorf("ClassifyUserAuth(%q).ContinueShowsPhoneFormat = %t, want %t", c.userAuth, classification.ContinueShowsPhoneFormat, c.continueShowsPhoneFormat)
		}
	}
}

// The kinds agree with the phone rules they build on.
func TestClassifyUserAuthPhoneRules(t *testing.T) {
	for _, userAuth := range []string{"+15551234567", "(555) 123-4567", "1", "someone@example.com", "abc", ""} {
		kind := ClassifyUserAuth(userAuth).Kind
		if (kind == UserAuthKindPhone) != IsValidUserAuthPhone(userAuth) {
			t.Errorf("ClassifyUserAuth(%q).Kind = %q, IsValidUserAuthPhone = %t", userAuth, kind, IsValidUserAuthPhone(userAuth))
		}
		if (kind == UserAuthKindInvalidPhone) != IsInvalidUserAuthPhone(userAuth) {
			t.Errorf("ClassifyUserAuth(%q).Kind = %q, IsInvalidUserAuthPhone = %t", userAuth, kind, IsInvalidUserAuthPhone(userAuth))
		}
	}
}
