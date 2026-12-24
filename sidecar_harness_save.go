//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_harness_save.go -- a save that every agent of the person's follows. The core asks for the browser's own key
// on ur.io's page (sidecar_harness_save_page.go); an app confirms such a save itself and is given neither reason.

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

// Why the browser's key didn't confirm a save, so that nothing was saved.
const (
	// this browser has no approval key yet, so nobody was asked
	SidecarSaveNoKey = "presence"
	// the person was asked, and didn't confirm it
	SidecarSaveNotConfirmed = "not_confirmed"
)

// Under it a save's context holds a *bool, set once the person is asked for the browser's key.
type sidecarSaveAskedKey struct{}

// A save the person confirmed on a screen of the app or the page.
func (self *Sidecar) harnessSaveArgs() *sidecar.MemberHarnessConfigUpdateArgs {
	return &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}
}

// One of the two, "" where the key was not the reason.
func sidecarSaveKeyReason(err error) string {
	switch {
	case errors.Is(err, errSidecarPresenceNoSigner):
		return SidecarSaveNoKey
	case errors.Is(err, sidecar.ErrSidecarActPresence):
		return SidecarSaveNotConfirmed
	}
	return ""
}
