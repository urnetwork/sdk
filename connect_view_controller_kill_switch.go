//go:build !ios_extension && !sidecar_page

package sdk

// The connect screen's notice that the kill switch is on while the network is
// disconnected (owner, 2026-12-07). The kill switch is route local off
// (Device.SetRouteLocal), and it stays off by default (product decision
// 2026-10-02): DefaultDeviceLocalSettings, LocalState.GetRouteLocal and a
// sign-out all answer route local on.
//
// The rule is KillSwitchNoticeVisible, the one every app uses. The controller
// mirrors the device's route local and applies the rule to its own connection
// status, so an app that keeps a controller follows one flag
// (GetKillSwitchNoticeVisible, AddKillSwitchNoticeListener), the way it
// follows the connection status. A host that keeps no controller while it is
// disconnected (the windows service and the linux daemon end the session on a
// disconnect) applies the rule to its stored kill switch and the status its
// connect screen shows.
//
// Only Disconnected shows it: Connecting, DestinationSet, ConnectFailed and
// Connected are a connection the user asked for, which the notice does not
// describe. On android and apple the kill switch blocks the device's traffic
// while disconnected; on windows and linux it blocks only after an unexpected
// drop, so the notice says only that the switch is on.

import (
	"github.com/urnetwork/connect"
)

// fires on every change of `ConnectViewController.GetKillSwitchNoticeVisible`.
// Signal only: re-read GetKillSwitchNoticeVisible, which is always the latest
// value.
type KillSwitchNoticeListener interface {
	KillSwitchNoticeChanged()
}

// Whether the connect screen shows the kill switch notice: the kill switch is
// on (route local off) and the connection status is Disconnected. Any other
// status, including a status this build does not know, hides it.
func KillSwitchNoticeVisible(killSwitch bool, connectionStatus ConnectionStatus) bool {
	return killSwitch && connectionStatus == Disconnected
}

// Keeps the controller's route local with the device's.
type connectViewControllerRouteLocalListener struct {
	vc *ConnectViewController
}

func (self *connectViewControllerRouteLocalListener) RouteLocalChanged(routeLocal bool) {
	self.vc.setRouteLocal(routeLocal, true)
}

// Subscribes to the device's route local, then reads it. A change that lands
// during the read arrives through the listener, and a listener's value wins
// over a read made before it.
func (self *ConnectViewController) listenToKillSwitch() {
	self.routeLocalChangedSub = self.device.AddRouteLocalChangeListener(
		&connectViewControllerRouteLocalListener{vc: self},
	)
	self.setRouteLocal(self.device.GetRouteLocal(), false)
}

// Takes only the controller's own lock, never a device call, so an app reads
// it on its main thread.
func (self *ConnectViewController) GetKillSwitchNoticeVisible() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.killSwitchNoticeVisibleWithLock()
}

// A system stop hides it: the kill switch holds nothing until the user
// connects again, and the system stop notice says why the VPN is off
// (connect_view_controller_system_stop.go).
func (self *ConnectViewController) killSwitchNoticeVisibleWithLock() bool {
	return KillSwitchNoticeVisible(self.killSwitch && !self.systemStopped, self.connectionStatus)
}

func (self *ConnectViewController) AddKillSwitchNoticeListener(listener KillSwitchNoticeListener) Sub {
	callbackId := self.killSwitchNoticeListeners.Add(listener)
	return newSub(func() {
		self.killSwitchNoticeListeners.Remove(callbackId)
	})
}

// Notifies the listeners when GetKillSwitchNoticeVisible answers otherwise than
// at the last notification. Called after every change it reads: the device's
// route local, and every connection status change (connectionStatusChanged).
func (self *ConnectViewController) killSwitchNoticeUpdated() {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		visible := self.killSwitchNoticeVisibleWithLock()
		if visible == self.notifiedKillSwitchNoticeVisible {
			return
		}
		self.notifiedKillSwitchNoticeVisible = visible
		changed = true
	}()
	if changed {
		for _, listener := range self.killSwitchNoticeListeners.Get() {
			connect.HandleError(func() {
				listener.KillSwitchNoticeChanged()
			})
		}
	}
}

// Takes the device's route local. A read the controller made before a listener
// call landed never replaces the listener's newer value.
func (self *ConnectViewController) setRouteLocal(routeLocal bool, fromListener bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !fromListener && self.routeLocalHeard {
			return
		}
		if fromListener {
			self.routeLocalHeard = true
		}
		self.killSwitch = !routeLocal
	}()
	self.killSwitchNoticeUpdated()
}
