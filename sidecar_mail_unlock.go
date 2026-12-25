//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_unlock.go -- why nothing was unlocked where the vault is held
// outside the app, by a program that asks the person itself (DESIGN-UI.md B6,
// UI-90). They come as the ErrorId of what was asked for.

// Keep these untyped so gomobile exports them on every app platform.
const (
	// the person said no, or the prompt went without an answer
	SidecarUnlockDeclined = "UNLOCK_DECLINED"
	SidecarUnlockEnded    = "UNLOCK_ENDED"
	SidecarUnlockTimedOut = "UNLOCK_TIMED_OUT"

	// something else on this computer asked at the same moment, so nothing was
	// shown
	SidecarUnlockOtherAsked = "UNLOCK_OTHER_ASKED"
	// an earlier prompt is still on the screen
	SidecarUnlockStillOpen = "UNLOCK_STILL_OPEN"
	// a few minutes have to pass first
	SidecarUnlockTooMany = "UNLOCK_TOO_MANY"
	// the login changed meanwhile
	SidecarUnlockChanged = "UNLOCK_CHANGED"
	// the app's own network has lost its keys on this computer
	// (SidecarMail.LostNetwork has its name): nothing is shown until it is opened
	// again or started new
	SidecarUnlockKeysLost = "UNLOCK_KEYS_LOST"
	// another network on this computer has, whose name nobody can read any more:
	// SidecarMail.LostNetwork has its id, for the details
	SidecarUnlockKeysLostOther = "UNLOCK_KEYS_LOST_OTHER"
	// what is approved takes this computer's approval key, and that isn't there:
	// a security key that isn't plugged in, or that can't check the person
	SidecarUnlockNoKey = "UNLOCK_NO_KEY"
	// that key takes no more tries until it is unlocked itself, which no wait does
	SidecarUnlockKeyLocked = "UNLOCK_KEY_LOCKED"

	// this computer cannot ask
	SidecarUnlockNoDisplay    = "UNLOCK_NO_DISPLAY"
	SidecarUnlockNoAgent      = "UNLOCK_NO_AGENT"
	SidecarUnlockNotSetUp     = "UNLOCK_NOT_SET_UP"
	SidecarUnlockNotInstalled = "UNLOCK_NOT_INSTALLED"
	SidecarUnlockNeverAsks    = "UNLOCK_NEVER_ASKS"
	SidecarUnlockUnsupported  = "UNLOCK_UNSUPPORTED"
	SidecarUnlockFailed       = "UNLOCK_FAILED"
)

// What an app does with an ErrorId (SidecarUnlockKindOf). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// it is of no unlock
	SidecarUnlockKindNone = ""
	// the person knows: say nothing
	SidecarUnlockKindQuiet = "quiet"
	// say which it is
	SidecarUnlockKindSay = "say"
	// say that this computer cannot ask, and which it is
	SidecarUnlockKindCannotAsk = "cannot_ask"
)

// Which kind an ErrorId is, a SidecarUnlockKind* value.
func SidecarUnlockKindOf(errorId string) string {
	switch errorId {
	case SidecarUnlockDeclined, SidecarUnlockEnded, SidecarUnlockTimedOut:
		return SidecarUnlockKindQuiet
	case SidecarUnlockOtherAsked, SidecarUnlockStillOpen, SidecarUnlockTooMany, SidecarUnlockChanged,
		SidecarUnlockKeysLost, SidecarUnlockKeysLostOther, SidecarUnlockNoKey, SidecarUnlockKeyLocked:
		return SidecarUnlockKindSay
	case SidecarUnlockNoDisplay, SidecarUnlockNoAgent, SidecarUnlockNotSetUp, SidecarUnlockNotInstalled,
		SidecarUnlockNeverAsks, SidecarUnlockUnsupported, SidecarUnlockFailed:
		return SidecarUnlockKindCannotAsk
	}
	return SidecarUnlockKindNone
}
