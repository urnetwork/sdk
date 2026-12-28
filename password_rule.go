//go:build !sidecar_page

package sdk

// One rule for a new password's length on every app (owner 2026-12-08: "Fix
// now, through the SDK"; count characters): at least PasswordMinLength
// characters, counted as Unicode code points, the characters a person reads.
// The apps counted three ways: Windows and Linux in UTF-8 bytes, so six
// Cyrillic letters passed, Android in UTF-16 units and Apple in grapheme
// clusters. The server counts bytes (model.MinPasswordLength), and any
// password of 12 characters has at least 12 bytes, so the server takes every
// password this rule passes.

import (
	"unicode/utf8"
)

// The fewest characters a new password has: the server's minimum, a fact the
// api enforces rather than a tunable.
const PasswordMinLength = 12

// Whether `password` is long enough to set: at least PasswordMinLength
// characters (Unicode code points).
// Exported to gomobile and the c abi.
func PasswordLongEnough(password string) bool {
	return PasswordMinLength <= utf8.RuneCountInString(password)
}
