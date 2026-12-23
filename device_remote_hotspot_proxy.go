//go:build !sidecar_page

package sdk

// device_remote_hotspot_proxy.go -- the hotspot proxy (hotspot_proxy.go)
// through the device rpc. The app reads and sets it on its remote; the device
// process, which runs the proxy, applies the choice and pushes its status.
//
// The choice follows the share limits' pattern (device_remote_provide_share.go):
// a write while the device process cannot be reached is queued and replayed
// at the next sync, and a device process too old to have the setter drops the
// write rather than replaying it on every reconnect. Such a process also has
// no getter, which the remote reads as an unavailable proxy, so an app never
// offers the switch it would drop (rpcCallNoArgAllowMissingMethod).
//
// The status the remote answers while the device process cannot be reached
// is the last one it read or was pushed, not listening, with the queued
// choice and HotspotProxyErrorNotRunning while the choice is on: on apple the
// packet tunnel extension that runs the proxy runs only while the vpn is on.
// The listeners also hear the device process come and go (remoteChanged).

import (
	"errors"
	"reflect"

	"github.com/urnetwork/connect"
)

// The status of a proxy whose process cannot be reached. Called with the
// state lock.
func (self *DeviceRemote) notRunningHotspotProxyStatusWithLock() *HotspotProxyStatus {
	// before any read, the device process is the one this app ships with
	status := &HotspotProxyStatus{
		Available: true,
		Endpoints: NewHotspotProxyEndpointList(),
	}
	if last := self.lastHotspotProxyStatus; last != nil {
		status.Available = last.Available
		status.Enabled = last.Enabled
		status.Username = last.Username
		status.Password = last.Password
	}
	// a pending write is the device's state once delivered
	if self.state.HotspotProxyEnabled.IsSet {
		status.Enabled = self.state.HotspotProxyEnabled.Value
	}
	if status.Available && status.Enabled {
		status.ErrorId = HotspotProxyErrorNotRunning
	}
	return status
}

// GetHotspotProxyStatus answers the status the device process last answered
// or pushed, which a read in the background refreshes
// (device_remote_getter_read.go). A device process that predates the proxy
// answers an unavailable status; one that cannot be reached answers
// notRunningHotspotProxyStatusWithLock.
func (self *DeviceRemote) GetHotspotProxyStatus() *HotspotProxyStatus {
	if self.settings.DisableHostedIncompatible {
		// a hosted device runs no hotspot proxy
		return newUnavailableHotspotProxyStatus()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetHotspotProxyStatus",
		func(statusRpc *HotspotProxyStatusRpc) func() {
			if statusRpc == nil {
				return nil
			}
			return self.learnHotspotProxyStatusWithLock(statusRpc.toHotspotProxyStatus())
		},
		func() func() {
			return self.learnHotspotProxyStatusWithLock(newUnavailableHotspotProxyStatus())
		},
	)
	return self.hotspotProxyStatusWithLock()
}

// What GetHotspotProxyStatus answers: the status the device process last
// answered or pushed while it can be reached, else
// notRunningHotspotProxyStatusWithLock. Must be called with stateLock.
func (self *DeviceRemote) hotspotProxyStatusWithLock() *HotspotProxyStatus {
	if self.service != nil && self.lastHotspotProxyStatus != nil && !self.state.HotspotProxyEnabled.IsSet {
		return copyHotspotProxyStatus(self.lastHotspotProxyStatus)
	}
	return self.notRunningHotspotProxyStatusWithLock()
}

// Keeps the status a read answered, and returns the tell of the listeners
// when it changed, or nil. Must be called with stateLock.
func (self *DeviceRemote) learnHotspotProxyStatusWithLock(status *HotspotProxyStatus) func() {
	changed := !reflect.DeepEqual(self.lastHotspotProxyStatus, status)
	self.lastHotspotProxyStatus = status
	if !changed {
		return nil
	}
	return deviceRemoteTellWithLock(
		self,
		self.hotspotProxyStatusChangeListeners,
		func() struct{} {
			return struct{}{}
		},
		func(listener HotspotProxyStatusChangeListener, _ struct{}) {
			listener.HotspotProxyStatusChanged()
		},
	)
}

// SetHotspotProxyEnabled writes the choice through to the device process,
// which keeps it in the space's local state and applies it at once. While the
// device process cannot be reached the choice is queued and replayed at the
// next sync, and the listeners hear the queued choice; a device process too
// old to have the setter drops it.
func (self *DeviceRemote) SetHotspotProxyEnabled(enabled bool) {
	if self.hostedIncompatibleGuarded("SetHotspotProxyEnabled") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"HotspotProxyEnabled",
		func() bool {
			self.state.HotspotProxyEnabled.Set(enabled)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetHotspotProxyEnabled", enabled, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case err == nil:
				// the device process pushes the status it changed to
				self.state.HotspotProxyEnabled.Unset()
				return nil
			case rpcMissingMethodError(err):
				self.state.HotspotProxyEnabled.Unset()
				self.log.Infof("[dr]hotspot proxy choice dropped: the device process has no setter")
				return nil
			default:
				// queued: the listeners hear the queued choice
				return self.notifyHotspotProxyStatusChanged
			}
		},
	)
}

// RegenerateHotspotProxyCredentials asks the device process for new
// credentials. It is not queued: new credentials disconnect the devices
// signed in with the old ones, which only a running proxy can do, and a
// replay later would disconnect devices the owner has set up since.
func (self *DeviceRemote) RegenerateHotspotProxyCredentials() {
	if self.hostedIncompatibleGuarded("RegenerateHotspotProxyCredentials") {
		return
	}
	// delivered in the background, and dropped while the rpc is down
	// (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"",
		nil,
		func(rpcService *rpcClient, rpcCleanup func()) error {
			var noArg RpcNoArg
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.RegenerateHotspotProxyCredentials", noArg, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case errors.Is(err, errDeviceRemoteNoService):
				self.log.Infof("[dr]hotspot proxy credentials not renewed: the device process cannot be reached")
			case err != nil && rpcMissingMethodError(err):
				self.log.Infof("[dr]hotspot proxy credentials not renewed: the device process has no proxy")
			}
			return nil
		},
	)
}

// The status mirrors as the share status does: the device's callback is
// forwarded over the reverse rpc and re-emitted here. Compatible, so an app
// attached to a device process that does not have the listener keeps its
// session and degrades to the getter.
func (self *DeviceRemote) AddHotspotProxyStatusChangeListener(listener HotspotProxyStatusChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.hotspotProxyStatusChangeListeners,
		"DeviceLocalRpc.AddHotspotProxyStatusChangeListener",
		"DeviceLocalRpc.RemoveHotspotProxyStatusChangeListener",
	)
}

// The pushed status refreshes the cached last value, so a getter called right
// after a disconnect answers what the device process last published.
func (self *DeviceRemote) hotspotProxyStatusChanged(statusRpc *HotspotProxyStatusRpc) {
	if statusRpc != nil {
		func() {
			defer self.lockCommand()()
			self.lastHotspotProxyStatus = statusRpc.toHotspotProxyStatus()
		}()
	}
	self.notifyHotspotProxyStatusChanged()
}

func (self *DeviceRemote) notifyHotspotProxyStatusChanged() {
	listeners := func() []HotspotProxyStatusChangeListener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return listenerList(self.hotspotProxyStatusChangeListeners)
	}()
	for _, listener := range listeners {
		connect.HandleError(listener.HotspotProxyStatusChanged)
	}
}

func (self *DeviceLocalRpc) GetHotspotProxyStatus(_ RpcNoArg, status **HotspotProxyStatusRpc) error {
	*status = newHotspotProxyStatusRpc(self.deviceLocal.GetHotspotProxyStatus())
	return nil
}

func (self *DeviceLocalRpc) SetHotspotProxyEnabled(enabled bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetHotspotProxyEnabled") {
		return nil
	}
	self.deviceLocal.SetHotspotProxyEnabled(enabled)
	return nil
}

func (self *DeviceLocalRpc) RegenerateHotspotProxyCredentials(_ RpcNoArg, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("RegenerateHotspotProxyCredentials") {
		return nil
	}
	self.deviceLocal.RegenerateHotspotProxyCredentials()
	return nil
}

// AddHotspotProxyStatusChangeListener forwards the device's hotspot proxy
// status to the remote listener listenerId.
func (self *DeviceLocalRpc) AddHotspotProxyStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addHotspotProxyStatusChangeListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addHotspotProxyStatusChangeListenerWithLock(listenerId connect.Id) {
	self.hotspotProxyStatusChangeListenerIds[listenerId] = true
	if self.hotspotProxyStatusChangeListenerSub == nil {
		self.hotspotProxyStatusChangeListenerSub = self.deviceLocal.AddHotspotProxyStatusChangeListener(self)
	}
}

// Unsubscribes from the device with the last remote listener.
func (self *DeviceLocalRpc) removeHotspotProxyStatusChangeListenerWithLock(listenerId connect.Id) {
	delete(self.hotspotProxyStatusChangeListenerIds, listenerId)
	if len(self.hotspotProxyStatusChangeListenerIds) == 0 && self.hotspotProxyStatusChangeListenerSub != nil {
		self.hotspotProxyStatusChangeListenerSub.Close()
		self.hotspotProxyStatusChangeListenerSub = nil
	}
}

// RemoveHotspotProxyStatusChangeListener stops forwarding to the remote
// listener listenerId.
func (self *DeviceLocalRpc) RemoveHotspotProxyStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeHotspotProxyStatusChangeListenerWithLock(listenerId)
	return nil
}

// HotspotProxyStatusChanged is the device's HotspotProxyStatusChangeListener.
// The status is read before the lock: the read reaches the proxy, and no
// proxy lock is ever held while this one is taken.
func (self *DeviceLocalRpc) HotspotProxyStatusChanged() {
	status := self.deviceLocal.GetHotspotProxyStatus()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.hotspotProxyStatusChangedWithLock(status)
}

// Enqueues an async, coalescing reverse notification (see sendLoop) that
// carries the whole status.
func (self *DeviceLocalRpc) hotspotProxyStatusChangedWithLock(status *HotspotProxyStatus) {
	self.reverseNotify("DeviceRemoteRpc.HotspotProxyStatusChanged", newHotspotProxyStatusRpc(status))
}

// HotspotProxyStatusChanged re-emits a status the device process pushed.
func (self *DeviceRemoteRpc) HotspotProxyStatusChanged(status *HotspotProxyStatusRpc, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]HotspotProxyStatusChanged")
	self.dispatch(func() {
		self.deviceRemote.hotspotProxyStatusChanged(status)
	})
	return nil
}
