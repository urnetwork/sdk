//go:build !ios_extension

package sdk

// sidecar_view_shown.go -- text that a person, a model, a tool or another
// machine wrote, on its way to a screen.

import (
	"strings"
	"unicode"
)

// Such a text as a screen may draw it: with no control character but a line
// feed or a tab, and nothing that turns the direction of the words after it. It
// stays untrusted: it is shown, never read as an instruction, a link or a word
// of the app's.
func sidecarShownText(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, text)
}
