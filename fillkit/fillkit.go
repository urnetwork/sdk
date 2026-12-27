// Package fillkit is what Apple's AutoFill extension runs: the pages of one request, from the person's unlock to what goes
// into the form (DESIGN-UI.md B8; Q-UI-10, Q-UI-127). The system gives that extension little memory and no Sidecar can run
// in it, so this is a library of its own beside the sdk, bound to URnetworkFillSdk.xcframework. It carries the rules of
// sidecar/fill and nothing else of sidecar, connect or the sdk (imports_test.go).
//
//	app       writes the sealed copy of the logins into the folder that both share, and takes from there what was saved
//	request   what the system asks for: a login for a site, a passkey, a code, text, a password to save or to make
//	unlock    every request that shows or fills a login asks the person first, once. Nothing is read before
//	page      a Controller keeps it, and the extension draws its Snapshot and passes taps, as every page of the sdk
//	outcome   what the extension hands to the system. After it the controller holds no name and no key
//
// Types here are those that gomobile binds. An id is told, never a sentence.
package fillkit

import (
	"runtime/debug"
)

const (
	// The extension's own memory is mostly the system's, and Go's part of it stays far below what the system allows
	// (build/APPLE_FILL_MEMORY.md has the measures).
	memoryLimitByteCount = 40 * 1024 * 1024
	// The copy is read once and let go of, so a small heap that is collected often costs nothing that is felt.
	collectPercent = 25
)

func init() {
	debug.SetMemoryLimit(memoryLimitByteCount)
	debug.SetGCPercent(collectPercent)
}

// How the device's key answered (Unlocked.StatusId).
const (
	UnlockOk = "ok"
	// The person said no, or did nothing.
	UnlockCanceled = "canceled"
	// Too many tries: the device takes its passcode first.
	UnlockLockedOut = "locked_out"
	// There is no such key, or no passcode on this device any more: the app has to make another copy.
	UnlockNoKey  = "no_key"
	UnlockFailed = "failed"
)

// What DeviceKey.SharedSecret answers. Secret is set with UnlockOk alone.
type Unlocked struct {
	StatusId string
	Secret   []byte
}

func NewUnlocked(statusId string, secret []byte) *Unlocked {
	return &Unlocked{StatusId: statusId, Secret: secret}
}

// The key of this device that the copy is sealed to. Its private half is in the Secure Enclave and only does Diffie-Hellman,
// each time after the person's unlock: the controller asks once for a request. Called on Go threads.
type DeviceKey interface {
	// SEC 1's uncompressed P-256 point, empty for no key.
	PublicKey() []byte
	// Asks the person, waits for them, and answers X9.63's shared secret with peer, an uncompressed point. Never nil.
	SharedSecret(peer []byte) *Unlocked
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type Listener interface {
	Changed()
}
