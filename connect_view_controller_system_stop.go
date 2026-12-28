//go:build !ios_extension && !sidecar_page

package sdk

// The connect screen's notice after a system stop (owner decision 2026-12-17,
// "System stop always wins"; vpn_system_stop.go): the platform stopped the VPN
// from outside the app, and the app stays disconnected until the user connects
// again. The app keeps the stop (VpnSystemStop) and hands it to the controller
// (SetVpnSystemStopped); the controller applies SystemStopNoticeVisible to its
// own connection status, so an app follows one flag
// (GetSystemStopNoticeVisible, AddSystemStopNoticeListener) the way it follows
// the kill switch notice, which the stop hides.

import (
	"github.com/urnetwork/connect"
)

// fires on every change of `ConnectViewController.GetSystemStopNoticeVisible`.
// Signal only: re-read GetSystemStopNoticeVisible, which is always the latest
// value.
type SystemStopNoticeListener interface {
	SystemStopNoticeChanged()
}

// Whether the connect screen shows the system stop notice: a system stop holds
// and the connection status is Disconnected. While it shows, the kill switch
// notice does not: the kill switch holds nothing until the user connects.
func SystemStopNoticeVisible(systemStopped bool, connectionStatus ConnectionStatus) bool {
	return systemStopped && connectionStatus == Disconnected
}

// The app's system stop (VpnSystemStop.Stopped), at each change. It also
// decides the kill switch notice, which a stop hides.
func (self *ConnectViewController) SetVpnSystemStopped(systemStopped bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.systemStopped = systemStopped
	}()
	self.systemStopNoticeUpdated()
	self.killSwitchNoticeUpdated()
}

// Takes only the controller's own lock, never a device call, so an app reads
// it on its main thread.
func (self *ConnectViewController) GetSystemStopNoticeVisible() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return SystemStopNoticeVisible(self.systemStopped, self.connectionStatus)
}

func (self *ConnectViewController) AddSystemStopNoticeListener(listener SystemStopNoticeListener) Sub {
	callbackId := self.systemStopNoticeListeners.Add(listener)
	return newSub(func() {
		self.systemStopNoticeListeners.Remove(callbackId)
	})
}

// Notifies the listeners when GetSystemStopNoticeVisible answers otherwise than
// at the last notification. Called after every change it reads: the app's
// stop, and every connection status change (connectionStatusChanged).
func (self *ConnectViewController) systemStopNoticeUpdated() {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		visible := SystemStopNoticeVisible(self.systemStopped, self.connectionStatus)
		if visible == self.notifiedSystemStopNoticeVisible {
			return
		}
		self.notifiedSystemStopNoticeVisible = visible
		changed = true
	}()
	if changed {
		for _, listener := range self.systemStopNoticeListeners.Get() {
			connect.HandleError(func() {
				listener.SystemStopNoticeChanged()
			})
		}
	}
}
