//go:build !ios_extension

package sdk

import (
	"strings"
	"unicode"
)

// A name of others' on one line.
func sidecarShownName(name string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, sidecarShownText(name)))
}
