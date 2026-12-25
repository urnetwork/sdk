//go:build !sidecar_page

package sdk

// One rule for the login's email or phone field, read the same way by every
// app's Continue (Get started) (owner, 2026-12-08: "Fix now, through the
// SDK"). Each app kept its own rule before:
//   - Android took its platform's email pattern or the sdk phone rule;
//   - Apple took a regex that needs a top-level domain of 2 letters or more,
//     or the sdk phone rule;
//   - Windows and Linux took any text with an "@" (3 characters or more), or
//     7 ASCII digits anywhere in it. So they sent "(555) 123-4567" as typed,
//     and enabled Get started for "abc", which then did nothing.
//
// Continue is enabled for an email address, for a phone number, and for a
// phone number in a format the login does not send. For the last it shows
// the phone format message (user_auth_phone_format) and sends nothing.
// Anything else keeps it disabled.
//
// An email address is one the server reads as an email address (the server's
// NormalUserAuth parses with net/mail), written bare, with no display name.
// Its local part is letters, digits and "._%+-", the characters both mobile
// apps' rules took. Its domain has two labels or more, and the last one is 2
// letters or more, or an internationalized ("xn--") label. The server also
// takes "someone@example" and "Name <someone@example.com>". Both mobile apps
// refused those as typos, and so does this rule.
//
// A phone number is IsValidUserAuthPhone's. A phone number in another format
// is IsInvalidUserAuthPhone's.
//
// The sign-in flow can own this rule as it is (a later SignInViewController's
// field state).

import (
	"net/mail"
	"regexp"
	"strings"
	"sync"
)

// What the login's email or phone field holds (UserAuthClassification.Kind).
const (
	// nothing, or only whitespace
	UserAuthKindEmpty = "empty"
	// an email address the login sends
	UserAuthKindEmail = "email"
	// a phone number the login sends (IsValidUserAuthPhone)
	UserAuthKindPhone = "phone"
	// a phone number in a format the login does not send
	// (IsInvalidUserAuthPhone)
	UserAuthKindInvalidPhone = "invalid_phone"
	// neither an email address nor a phone number
	UserAuthKindInvalid = "invalid"
)

// The shape of an email address the login sends. Each domain label starts and
// ends with a letter or digit, and the last is 2 letters or more, or an
// internationalized label. Compiled on first use, so it is not carried from
// init (the ios network extension's memory budget).
var userAuthEmailPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(
		`^[A-Za-z0-9._%+-]+@` +
			`([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+` +
			`([A-Za-z]{2,}|[Xx][Nn]--[A-Za-z0-9-]*[A-Za-z0-9])$`,
	)
})

// The login's email or phone field, as Continue reads it.
type UserAuthClassification struct {
	// one of the UserAuthKind values
	Kind string `json:"kind"`
	// an email address or a phone number the login sends
	Valid bool `json:"valid"`
	// Continue is enabled: an email address, a phone number, or a phone number
	// in a format the login does not send
	CanContinue bool `json:"can_continue"`
	// Continue shows the phone format message (user_auth_phone_format) and
	// sends nothing. When false, an enabled Continue sends the field, trimmed.
	ContinueShowsPhoneFormat bool `json:"continue_shows_phone_format"`
}

// The login's email or phone field `userAuth`, as typed. Whitespace around it
// is ignored; whitespace inside it is ignored for a phone number only.
// Exported to gomobile and the c abi.
func ClassifyUserAuth(userAuth string) *UserAuthClassification {
	kind := userAuthKindFor(userAuth)
	valid := kind == UserAuthKindEmail || kind == UserAuthKindPhone
	return &UserAuthClassification{
		Kind:                     kind,
		Valid:                    valid,
		CanContinue:              valid || kind == UserAuthKindInvalidPhone,
		ContinueShowsPhoneFormat: kind == UserAuthKindInvalidPhone,
	}
}

// The UserAuthKind of the login's email or phone field `userAuth`.
func userAuthKindFor(userAuth string) string {
	switch {
	case strings.TrimSpace(userAuth) == "":
		return UserAuthKindEmpty
	case isUserAuthEmail(userAuth):
		return UserAuthKindEmail
	case IsValidUserAuthPhone(userAuth):
		return UserAuthKindPhone
	case IsInvalidUserAuthPhone(userAuth):
		return UserAuthKindInvalidPhone
	default:
		return UserAuthKindInvalid
	}
}

// Whether `userAuth`, trimmed, is an email address the login sends.
func isUserAuthEmail(userAuth string) bool {
	email := strings.TrimSpace(userAuth)
	if !userAuthEmailPattern().MatchString(email) {
		return false
	}
	// as the server reads it: net/mail refuses a local part with a dot at
	// either end or two dots in a row, which the shape above allows
	address, err := mail.ParseAddress(email)
	return err == nil && address.Name == "" && address.Address == email
}
