//go:build !ios_extension && !js

package sdk

// sidecar_app_host_front.go -- a phone's app that leaves the front and comes back, and how long it works in the background. The
// systems grant the time; the numbers of it, and what is done in it, are the same for each app.

import "time"

const (
	// The longest that a mail goes on after its sender left the app, and that a wake and a search take. A system that gives
	// less gives less: SidecarAppWindowBudgetMillis
	SidecarAppSendWindowMillis   = 170 * 1000
	SidecarAppWakeWindowMillis   = 25 * 1000
	SidecarAppSearchWindowMillis = 8 * 60 * 1000
	// a search's window: how long the Sidecar has to open in it, how long its answer may still take at the end, and how
	// often the app asks its system for one, so that a phone that charges overnight gets one or two
	SidecarAppSearchOpenMillis     = 60 * 1000
	SidecarAppSearchGraceMillis    = 30 * 1000
	SidecarAppSearchIntervalMillis = 6 * 60 * 60 * 1000
	// how often a phone looks by itself for what waits: one that pushes reach, one that none do, and an iPhone, whose
	// system runs the look when it likes and so is asked twice for each day that one is due in
	SidecarAppLookPushedMillis   = 24 * 60 * 60 * 1000
	SidecarAppLookUnpushedMillis = 60 * 60 * 1000
	SidecarAppLookIphoneMillis   = 12 * 60 * 60 * 1000

	// kept back of the system's time, to stop in
	sidecarAppWindowMargin = 2 * time.Second
)

// SidecarAppWindowBudgetMillis is what SetWindow and Wake take for a SidecarAppWindow* kind where the system says how long it
// still leaves the app running, in ms: 0 for too little to begin. A negative remainingMillis is a system that doesn't say.
func SidecarAppWindowBudgetMillis(kindId string, remainingMillis int64) int64 {
	longest := int64(0)
	switch kindId {
	case SidecarAppWindowSend:
		longest = SidecarAppSendWindowMillis
	case SidecarAppWindowWake, SidecarAppWindowFill:
		longest = SidecarAppWakeWindowMillis
	case SidecarAppWindowSearch:
		longest = SidecarAppSearchWindowMillis
	}
	if remainingMillis < 0 {
		return longest
	}
	return max(0, min(longest, remainingMillis-sidecarAppWindowMargin.Milliseconds()))
}

// LeaveForeground is SetForeground(false), and whether the app asks its system for time now: a mail to an address outside the
// network is being proven and sent, which would begin again the next time. With the time it got the app calls
// SetWindow(SidecarAppWindowSend, ...) at once, and it lets go of it as soon as SendingMail is false, or the app is in
// front again. The host ends the window itself in both cases.
func (self *SidecarAppHost) LeaveForeground() bool {
	sending := self.GetSnapshot().SendingMail
	self.SetForeground(false)
	return sending && !self.keepRunning
}

// A mail that went on in the background is out, or waits for the next time, or has the app itself again. stateLock is held.
func (self *SidecarAppHost) endSendWindowWithLock() {
	if session := self.session; self.foreground && !self.keepRunning || session != nil && session.core != nil && !session.core.sendingMail {
		delete(self.windows, SidecarAppWindowSend)
	}
}
