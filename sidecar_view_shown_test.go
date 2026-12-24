//go:build !ios_extension

package sdk

import "testing"

// Text from outside keeps its words, lines and script, and loses what would act
// on the screen around it.
func TestSidecarShownText(t *testing.T) {
	for text, want := range map[string]string{
		"two\nlines\tand a tab":               "two\nlines\tand a tab",
		"\u05e9\u05dc\u05d5\u05dd \U0001f642": "\u05e9\u05dc\u05d5\u05dd \U0001f642",
		"pay\u202egnihton":                    "paygnihton",
		"a\u2066b\u2069c\u200ed":              "abcd",
		"bell\x07 escape\x1b[31m \u0085":      "bell escape[31m ",
		"":                                    "",
	} {
		if got := sidecarShownText(text); got != want {
			t.Errorf("%q is shown as %q, want %q", text, got, want)
		}
	}
}

// A line stays one line, whatever stands in it for a break, and is never two
// words run together by one.
func TestSidecarViewLineIsOneLine(t *testing.T) {
	for text, want := range map[string]string{
		"nas":                         "nas",
		"nas\nAllowed by you":         "nas Allowed by you",
		"nas\r\nAllowed by you":       "nas Allowed by you",
		"a\u2028b\u2029c":             "a b c",
		"a\tb\u00a0c":                 "a b c",
		"\n\t nas \u2029\n":           "nas",
		"\n\n":                        "",
		"nas\u202egnp.\x07":           "nasgnp.",
		"\u05e9\u05dc \u05d5\n\u05dd": "\u05e9\u05dc \u05d5 \u05dd",
	} {
		if got := sidecarViewLine(text); got != want {
			t.Errorf("%q is the line %q, want %q", text, got, want)
		}
	}
}
