//go:build !ios_extension

// How a person's presence key stands on a device, or what became of a check with it: an app's own key and ur.io's page
// say it with the same values.

package sdk

// Why a presence check of the person's did not pass, or stands (SidecarApprovalsSnapshot.OutcomePresenceId and its like).
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarPresenceKeyOk = "ok"
	// this device holds no presence key: add one, or another device approves
	SidecarPresenceKeyNone = "none"
	// the person cancelled, or was not recognised
	SidecarPresenceKeyRefused = "refused"
	// the device has no passcode, so it can check nobody
	SidecarPresenceKeyNoPasscode = "no_passcode"
	// too many tries failed: the device wants its passcode first
	SidecarPresenceKeyLockedOut = "locked_out"
	// the network counts on a key that this device no longer has: another device removes it
	SidecarPresenceKeyLost = "lost"
	// it can't be read or used now
	SidecarPresenceKeyFailed = "failed"
	// this device can keep no such key
	SidecarPresenceKeyUnsupported = "unsupported"
)
