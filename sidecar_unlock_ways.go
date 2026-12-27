//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_unlock_ways.go -- what a person can do where their computer couldn't
// ask for its unlock: a Linux app without URnetwork's package, a Windows account
// with no password, a computer with nobody at its screen. The rule is the core's
// (person_unlock_ways.go), so that every app and `ur` offer the same.

import (
	"github.com/urnetwork/sidecar"
)

// One way each, with its line's key in the localizations. Keep these untyped so
// gomobile exports them on every app platform.
const (
	// another device of the person's: unlock_way_device
	SidecarUnlockWayDevice = "device"
	// Linux: install URnetwork's package: unlock_way_package
	SidecarUnlockWayPackage = "package"
	// a password for the account on this computer: unlock_way_password
	SidecarUnlockWayPassword = "password"
	// Linux: `ur approve` in a terminal: unlock_way_terminal
	SidecarUnlockWayTerminal = "terminal"
	// at this computer's own screen: unlock_way_here
	SidecarUnlockWayHere = "here"
	// an approval key of this device; the app opens its page Approval key:
	// unlock_way_key
	SidecarUnlockWayKey = "key"
	// ur.io in this computer's browser; the app opens it: unlock_way_browser
	SidecarUnlockWayBrowser = "browser"
)

// The ways that are open after a SidecarUnlock* value, the nearest first, empty
// for one that the person's next try answers and for "". otherDevice says that
// they have another device that can approve.
func SidecarUnlockWays(errorId string, otherDevice bool) *StringList {
	ways := NewStringList()
	reason, ok := sidecarUnlockReasons[errorId]
	if !ok {
		return ways
	}
	for _, way := range reason.Ways(otherDevice) {
		ways.Add(string(way))
	}
	return ways
}

// The values that a way goes with, as the core names them.
var sidecarUnlockReasons = map[string]sidecar.PersonUnlockReason{
	SidecarUnlockNoDisplay:    sidecar.PersonUnlockNoDisplay,
	SidecarUnlockNoAgent:      sidecar.PersonUnlockNoAgent,
	SidecarUnlockNotSetUp:     sidecar.PersonUnlockNotSetUp,
	SidecarUnlockNotInstalled: sidecar.PersonUnlockNotInstalled,
	SidecarUnlockNeverAsks:    sidecar.PersonUnlockNeverAsks,
	SidecarUnlockUnsupported:  sidecar.PersonUnlockUnsupported,
	SidecarUnlockFailed:       sidecar.PersonUnlockFailed,
}
