//go:build !ios_extension

package sdk

// sidecar_view_refused.go -- why a screen has nothing to show in this build or
// for this person, beside the ids of the screen's own.

import (
	"strings"
)

const (
	// this device has no sidecar of the network of the person who is signed in
	SidecarViewNotReady = "not_ready"
	// this build, or the server, has no such part yet
	SidecarViewNotBuilt = "not_built"
)

func errSidecarViewNotBuilt() error {
	return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotBuilt}
}

// One line of another's words, as sidecarShownText has them.
func sidecarViewLine(text string) string {
	return strings.TrimSpace(sidecarShownText(text))
}
