package sdk

// SYSTEM STOP ALWAYS WINS (owner decision, 2026-12-17; monitor alerts 221,
// 209 and 243).
//
// A system stop is the platform stopping the app's VPN from outside the app:
// on android, Android's VPN settings or another VPN app taking the VPN slot
// (VpnService.onRevoke); on apple, the Settings app or Control Center turning
// the VPN off. It ends the VPN service, and the service stays stopped until
// the user connects again: until then neither the kill switch nor provide
// holds the VPN service, and the app never establishes it again on its own (a
// reconcile, a process restart, a boot). The user's settings keep their
// values: the kill switch and provide mode apply again from the user's next
// connect. The app shows why it is disconnected (SystemStopNoticeVisible,
// connect_view_controller_system_stop.go).
//
// The root cause before: the rule that keeps the VPN service up (provide, a
// connect, or the kill switch) knew nothing of the stop, and a revoke only
// cleared the connect. With the kill switch on, or providing, the app started
// the service again at once: it undid Android's own off switch, kept other
// VPN apps from taking the slot, and kept wireless Android Auto from
// connecting while a VPN network stood.
//
// Android's Always-on VPN is the system too: a start Android makes as
// Always-on runs whatever this rule says (the platform's own start policy),
// and its connect clears the stop like the user's.

import (
	"sync"
)

// Whether the app runs its VPN service: providing, a connect requested, or the
// kill switch on (route local off), and in every case only while no system
// stop holds (VpnSystemStop). The one rule every app uses, so a system stop
// wins over provide and the kill switch on every platform.
func VpnServiceRequired(provideEnabled bool, connectEnabled bool, routeLocal bool, systemStopped bool) bool {
	if systemStopped {
		return false
	}
	return provideEnabled || connectEnabled || !routeLocal
}

// The system stop, as the app keeps it: set when the platform stops the VPN,
// and cleared by the next connect, the user's or Always-on's. The app persists
// Stopped() across process restarts (NewVpnSystemStop takes it back), so a boot
// or a restart never establishes the VPN after a stop either.
//
// A connect clears the stop only once a disconnect has been seen after it. The
// app disconnects as its answer to the stop, and that disconnect lands after
// the stop: a connect change the app reads in between is the connection the
// system stopped, not a new connect. A stop taken back at a restart counts the
// disconnect as seen, since the stop ended that connection before the restart.
//
// Safe from any thread.
type VpnSystemStop struct {
	stateLock      sync.Mutex
	stopped        bool
	disconnectSeen bool
}

// The stop as the app persisted it (Stopped).
func NewVpnSystemStop(stopped bool) *VpnSystemStop {
	return &VpnSystemStop{
		stopped:        stopped,
		disconnectSeen: true,
	}
}

// The platform stopped the VPN: the stop holds until a connect after the next
// disconnect. True when this changed Stopped.
func (self *VpnSystemStop) Stop() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	changed := !self.stopped
	self.stopped = true
	self.disconnectSeen = false
	return changed
}

// The device's connect request, at each change the app hears and at each
// reconcile: a disconnect arms the clear, and a connect after it clears the
// stop. True when this changed Stopped.
func (self *VpnSystemStop) ConnectChanged(connectEnabled bool) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.stopped {
		return false
	}
	if !connectEnabled {
		self.disconnectSeen = true
		return false
	}
	if !self.disconnectSeen {
		return false
	}
	self.stopped = false
	return true
}

// Whether a system stop holds.
func (self *VpnSystemStop) Stopped() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stopped
}
