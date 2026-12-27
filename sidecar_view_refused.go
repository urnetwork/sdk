//go:build !ios_extension

package sdk

// sidecar_view_refused.go -- why a screen has nothing to show in this build or
// for this person, beside the ids of the screen's own.

import (
	"strings"
	"unicode"
)

const (
	// this device has no sidecar of the network of the person who is signed in
	SidecarViewNotReady = "not_ready"
	// this build has no such part
	SidecarViewNotBuilt = "not_built"
	// the URnetwork program that this app works with is from before this, so a newer
	// version is needed: the words of the line over the pages say it
	// (sidecar_update_required), never that it is still to come
	SidecarViewUpdateRequired = "update_required"
)

func errSidecarViewNotBuilt() error {
	return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotBuilt}
}

// The program that this app works with, as ur's daemon, doesn't know what the page
// asks: it is older.
func errSidecarViewUpdateRequired() error {
	return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewUpdateRequired}
}

// One line of another's words, as sidecarShownText has them, with a space for
// each line break and tab. A name with a line break would else put a line of its
// own into the card or the row that shows it.
func sidecarViewLine(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, sidecarShownText(text)))
}
