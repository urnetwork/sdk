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
