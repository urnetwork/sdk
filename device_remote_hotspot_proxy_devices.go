//go:build !sidecar_page

package sdk

// device_remote_hotspot_proxy_devices.go -- the hotspot proxy's devices
// (hotspot_proxy_devices.go) through the device rpc. The device process runs
// the proxy; the app reads, follows and changes its devices on the remote.
//
//   - The devices mirror as the hotspot proxy status does: the device's
//     callback is forwarded over the reverse rpc whole, coalesced to the last
//     value, re-emitted here and cached, and the getter answers the last
//     devices pushed or read, which a read in the background refreshes. Only
//     while a remote listener follows them does the device push them, so a
//     hidden screen costs no pushes.
//   - The events are not a value, so they are not coalesced away: the device
//     process queues them, at most HotspotProxyDeviceEventQueueSize, and sends
//     every one still queued in one reverse rpc, in order. Events from while
//     the app was away are not replayed.
//   - The notify on join setting is queued while the device process cannot be
//     reached and replayed at the next sync, as the proxy's choice is. A
//     disconnect, an allow and a label are not: only a running proxy can
//     apply them, and they are dropped while it cannot be reached.
//   - While the device process cannot be reached (on apple, the vpn is off,
//     so the packet tunnel extension that runs the proxy is not running), the
//     getter answers no connected device and no usage, with the blocked
//     addresses and the setting it last knew.
//
// Compatible both ways: an app attached to a device process from before the
// devices keeps its session, reads no devices, and its writes are dropped.

import (
	"errors"
	"reflect"

	"github.com/urnetwork/connect"
)

// What GetHotspotProxyDevices answers: the devices the device process last
// answered or pushed while it can be reached, else notRunning. A queued
// setting is in either. Must be called with stateLock.
func (self *DeviceRemote) hotspotProxyDevicesWithLock() *HotspotProxyDevices {
	var devices *HotspotProxyDevices
	if self.service != nil && self.lastHotspotProxyDevices != nil {
		devices = copyHotspotProxyDevices(self.lastHotspotProxyDevices)
	} else {
		devices = self.notRunningHotspotProxyDevicesWithLock()
	}
	// a pending write is the device's state once delivered
	if self.state.HotspotProxyNotifyOnJoin.IsSet {
		devices.NotifyOnJoin = self.state.HotspotProxyNotifyOnJoin.Value
	}
	return devices
}

// The devices of a proxy whose process cannot be reached: no connected
// device and no usage, with the blocked addresses, the limit and the setting
// last known. Must be called with stateLock.
func (self *DeviceRemote) notRunningHotspotProxyDevicesWithLock() *HotspotProxyDevices {
	devices := newEmptyHotspotProxyDevices()
	if last := self.lastHotspotProxyDevices; last != nil {
		devices.Blocked = copyHotspotProxyDevices(last).Blocked
		devices.MaxDeviceCount = last.MaxDeviceCount
		devices.NotifyOnJoin = last.NotifyOnJoin
	}
	return devices
}

// Answers the devices the device process last answered or pushed, which a
// read in the background refreshes (device_remote_getter_read.go). A device
// process from before the devices answers none.
func (self *DeviceRemote) GetHotspotProxyDevices() *HotspotProxyDevices {
	if self.settings.DisableHostedIncompatible {
		// a hosted device runs no hotspot proxy
		return newEmptyHotspotProxyDevices()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetHotspotProxyDevices",
		func(devicesRpc *HotspotProxyDevicesRpc) func() {
			if devicesRpc == nil {
				return nil
			}
			return self.learnHotspotProxyDevicesWithLock(devicesRpc.toHotspotProxyDevices())
		},
		func() func() {
			return self.learnHotspotProxyDevicesWithLock(newEmptyHotspotProxyDevices())
		},
	)
	return self.hotspotProxyDevicesWithLock()
}

// Keeps the devices a read answered, and returns the tell of the listeners
// when they changed, or nil. Must be called with stateLock.
func (self *DeviceRemote) learnHotspotProxyDevicesWithLock(devices *HotspotProxyDevices) func() {
	changed := !reflect.DeepEqual(self.lastHotspotProxyDevices, devices)
	self.lastHotspotProxyDevices = devices
	if !changed {
		return nil
	}
	return deviceRemoteTellWithLock(
		self,
		self.hotspotProxyDevicesChangeListeners,
		self.hotspotProxyDevicesWithLock,
		func(listener HotspotProxyDevicesChangeListener, devices *HotspotProxyDevices) {
			listener.HotspotProxyDevicesChanged(copyHotspotProxyDevices(devices))
		},
	)
}

// The devices mirror as the hotspot proxy status does: the device's callback
// is forwarded over the reverse rpc and re-emitted here. Compatible, so an app
// attached to a device process that does not have the listener keeps its
// session and degrades to the getter.
func (self *DeviceRemote) AddHotspotProxyDevicesChangeListener(listener HotspotProxyDevicesChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.hotspotProxyDevicesChangeListeners,
		"DeviceLocalRpc.AddHotspotProxyDevicesChangeListener",
		"DeviceLocalRpc.RemoveHotspotProxyDevicesChangeListener",
	)
}

// Each join and leave the device process sends, in order. Compatible, as the
// devices listener is.
func (self *DeviceRemote) AddHotspotProxyDeviceEventListener(listener HotspotProxyDeviceEventListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.hotspotProxyDeviceEventListeners,
		"DeviceLocalRpc.AddHotspotProxyDeviceEventListener",
		"DeviceLocalRpc.RemoveHotspotProxyDeviceEventListener",
	)
}

// The pushed devices refresh the cached last value, so a getter called right
// after a disconnect answers what the device process last published. Each
// listener gets its own copy.
func (self *DeviceRemote) hotspotProxyDevicesChanged(devicesRpc *HotspotProxyDevicesRpc) {
	devices, listeners := func() (*HotspotProxyDevices, []HotspotProxyDevicesChangeListener) {
		defer self.lockCommand()()
		if devicesRpc != nil {
			self.lastHotspotProxyDevices = devicesRpc.toHotspotProxyDevices()
		}
		return self.hotspotProxyDevicesWithLock(), listenerList(self.hotspotProxyDevicesChangeListeners)
	}()
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.HotspotProxyDevicesChanged(copyHotspotProxyDevices(devices))
		})
	}
}

// Tells the listeners what GetHotspotProxyDevices answers now: the device
// process came or went, or a setting was queued.
func (self *DeviceRemote) notifyHotspotProxyDevicesChanged() {
	devices, listeners := func() (*HotspotProxyDevices, []HotspotProxyDevicesChangeListener) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.hotspotProxyDevicesWithLock(), listenerList(self.hotspotProxyDevicesChangeListeners)
	}()
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.HotspotProxyDevicesChanged(copyHotspotProxyDevices(devices))
		})
	}
}

// Re-emits the events the device process sent, in order, each listener its
// own copy.
func (self *DeviceRemote) hotspotProxyDeviceEvents(events []*HotspotProxyDeviceEvent) {
	listeners := func() []HotspotProxyDeviceEventListener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return listenerList(self.hotspotProxyDeviceEventListeners)
	}()
	for _, event := range events {
		if event == nil {
			continue
		}
		for _, listener := range listeners {
			connect.HandleError(func() {
				listener.HotspotProxyDeviceEvent(copyHotspotProxyDeviceEvent(event))
			})
		}
	}
}

// A write that only a running proxy can apply: sent in the background in call
// order (device_remote_write_queue.go), and dropped while the device process
// cannot be reached or has no such method.
func (self *DeviceRemote) hotspotProxyDeviceWrite(method string, arg any) {
	deviceRemoteWrite(
		self,
		"",
		nil,
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, method, arg, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case errors.Is(err, errDeviceRemoteNoService):
				self.log.Infof("[dr]%s dropped: the device process cannot be reached", method)
			case err != nil && rpcMissingMethodError(err):
				self.log.Infof("[dr]%s dropped: the device process has no hotspot proxy devices", method)
			}
			return nil
		},
	)
}

// Asks the device process's proxy to close the device's connections and
// block its address. Not queued.
func (self *DeviceRemote) DisconnectHotspotProxyDevice(deviceId string) {
	if self.hostedIncompatibleGuarded("DisconnectHotspotProxyDevice") {
		return
	}
	self.hotspotProxyDeviceWrite("DeviceLocalRpc.DisconnectHotspotProxyDevice", deviceId)
}

// Asks the device process's proxy to let a blocked address connect again.
// Not queued.
func (self *DeviceRemote) AllowHotspotProxyDevice(deviceId string) {
	if self.hostedIncompatibleGuarded("AllowHotspotProxyDevice") {
		return
	}
	self.hotspotProxyDeviceWrite("DeviceLocalRpc.AllowHotspotProxyDevice", deviceId)
}

// Asks the device process's proxy to name the device. Not queued.
func (self *DeviceRemote) SetHotspotProxyDeviceLabel(deviceId string, label string) {
	if self.hostedIncompatibleGuarded("SetHotspotProxyDeviceLabel") {
		return
	}
	self.hotspotProxyDeviceWrite("DeviceLocalRpc.SetHotspotProxyDeviceLabel", &HotspotProxyDeviceLabelRpc{
		DeviceId: deviceId,
		Label:    label,
	})
}

// Writes the setting through to the device process, which keeps it in the
// space's local state. While the device process cannot be reached it is
// queued and replayed at the next sync, and the listeners hear the queued
// setting; a device process too old to have the setter drops it.
func (self *DeviceRemote) SetHotspotProxyNotifyOnJoin(notifyOnJoin bool) {
	if self.hostedIncompatibleGuarded("SetHotspotProxyNotifyOnJoin") {
		return
	}
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"HotspotProxyNotifyOnJoin",
		func() bool {
			self.state.HotspotProxyNotifyOnJoin.Set(notifyOnJoin)
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetHotspotProxyNotifyOnJoin", notifyOnJoin, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case err == nil:
				// the device process pushes the devices it changed to
				self.state.HotspotProxyNotifyOnJoin.Unset()
				return nil
			case rpcMissingMethodError(err):
				self.state.HotspotProxyNotifyOnJoin.Unset()
				self.log.Infof("[dr]hotspot proxy notify on join dropped: the device process has no setter")
				return nil
			default:
				// queued: the listeners hear the queued setting
				return self.notifyHotspotProxyDevicesChanged
			}
		},
	)
}

func (self *DeviceLocalRpc) GetHotspotProxyDevices(_ RpcNoArg, devices **HotspotProxyDevicesRpc) error {
	*devices = newHotspotProxyDevicesRpc(self.deviceLocal.GetHotspotProxyDevices())
	return nil
}

func (self *DeviceLocalRpc) DisconnectHotspotProxyDevice(deviceId string, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("DisconnectHotspotProxyDevice") {
		return nil
	}
	self.deviceLocal.DisconnectHotspotProxyDevice(deviceId)
	return nil
}

func (self *DeviceLocalRpc) AllowHotspotProxyDevice(deviceId string, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("AllowHotspotProxyDevice") {
		return nil
	}
	self.deviceLocal.AllowHotspotProxyDevice(deviceId)
	return nil
}

func (self *DeviceLocalRpc) SetHotspotProxyDeviceLabel(label *HotspotProxyDeviceLabelRpc, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetHotspotProxyDeviceLabel") || label == nil {
		return nil
	}
	self.deviceLocal.SetHotspotProxyDeviceLabel(label.DeviceId, label.Label)
	return nil
}

func (self *DeviceLocalRpc) SetHotspotProxyNotifyOnJoin(notifyOnJoin bool, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetHotspotProxyNotifyOnJoin") {
		return nil
	}
	self.deviceLocal.SetHotspotProxyNotifyOnJoin(notifyOnJoin)
	return nil
}

// Forwards the device's hotspot proxy devices to the remote listener
// listenerId.
func (self *DeviceLocalRpc) AddHotspotProxyDevicesChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addHotspotProxyDevicesChangeListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addHotspotProxyDevicesChangeListenerWithLock(listenerId connect.Id) {
	self.hotspotProxyDevicesChangeListenerIds[listenerId] = true
	if self.hotspotProxyDevicesChangeListenerSub == nil {
		self.hotspotProxyDevicesChangeListenerSub = self.deviceLocal.AddHotspotProxyDevicesChangeListener(self)
	}
}

// Stops forwarding the devices to the remote listener listenerId.
func (self *DeviceLocalRpc) RemoveHotspotProxyDevicesChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeHotspotProxyDevicesChangeListenerWithLock(listenerId)
	return nil
}

// Unsubscribes from the device with the last remote listener, so no devices
// cross the rpc while no screen follows them.
func (self *DeviceLocalRpc) removeHotspotProxyDevicesChangeListenerWithLock(listenerId connect.Id) {
	delete(self.hotspotProxyDevicesChangeListenerIds, listenerId)
	if len(self.hotspotProxyDevicesChangeListenerIds) == 0 && self.hotspotProxyDevicesChangeListenerSub != nil {
		self.hotspotProxyDevicesChangeListenerSub.Close()
		self.hotspotProxyDevicesChangeListenerSub = nil
	}
}

// The device's devices listener.
func (self *DeviceLocalRpc) HotspotProxyDevicesChanged(devices *HotspotProxyDevices) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.hotspotProxyDevicesChangedWithLock(devices)
}

// Enqueues an async, coalescing reverse notification (see sendLoop) that
// carries the devices whole, so last-value coalescing is safe.
func (self *DeviceLocalRpc) hotspotProxyDevicesChangedWithLock(devices *HotspotProxyDevices) {
	self.reverseNotify("DeviceRemoteRpc.HotspotProxyDevicesChanged", newHotspotProxyDevicesRpc(devices))
}

// Forwards the device's hotspot proxy device events to the remote listener
// listenerId.
func (self *DeviceLocalRpc) AddHotspotProxyDeviceEventListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addHotspotProxyDeviceEventListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addHotspotProxyDeviceEventListenerWithLock(listenerId connect.Id) {
	self.hotspotProxyDeviceEventListenerIds[listenerId] = true
	if self.hotspotProxyDeviceEventListenerSub == nil {
		self.hotspotProxyDeviceEventListenerSub = self.deviceLocal.AddHotspotProxyDeviceEventListener(self)
	}
}

// Stops forwarding the events to the remote listener listenerId.
func (self *DeviceLocalRpc) RemoveHotspotProxyDeviceEventListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeHotspotProxyDeviceEventListenerWithLock(listenerId)
	return nil
}

// Unsubscribes from the device with the last remote listener, and drops the
// events no listener will hear.
func (self *DeviceLocalRpc) removeHotspotProxyDeviceEventListenerWithLock(listenerId connect.Id) {
	delete(self.hotspotProxyDeviceEventListenerIds, listenerId)
	if len(self.hotspotProxyDeviceEventListenerIds) == 0 && self.hotspotProxyDeviceEventListenerSub != nil {
		self.hotspotProxyDeviceEventListenerSub.Close()
		self.hotspotProxyDeviceEventListenerSub = nil
		self.pendingHotspotProxyDeviceEvents = nil
	}
}

// The device's event listener. The event is queued, at most
// HotspotProxyDeviceEventQueueSize with the oldest dropped past it, and every
// queued event is sent in one reverse rpc: the key coalesces the sends, never
// the events.
func (self *DeviceLocalRpc) HotspotProxyDeviceEvent(event *HotspotProxyDeviceEvent) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if event == nil || self.hotspotProxyDeviceEventListenerSub == nil {
		return
	}
	self.pendingHotspotProxyDeviceEvents = append(self.pendingHotspotProxyDeviceEvents, event)
	if queueSize := self.settings.HotspotProxyDeviceEventQueueSize; 0 < queueSize && queueSize < len(self.pendingHotspotProxyDeviceEvents) {
		self.pendingHotspotProxyDeviceEvents = append(
			[]*HotspotProxyDeviceEvent{},
			self.pendingHotspotProxyDeviceEvents[len(self.pendingHotspotProxyDeviceEvents)-queueSize:]...,
		)
	}
	const name = "DeviceRemoteRpc.HotspotProxyDeviceEvents"
	self.enqueueReverse(name, func() {
		events := func() []*HotspotProxyDeviceEvent {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			events := self.pendingHotspotProxyDeviceEvents
			self.pendingHotspotProxyDeviceEvents = nil
			return events
		}()
		if 0 < len(events) {
			self.reverseCall(name, &HotspotProxyDeviceEventsRpc{Events: events})
		}
	})
}

// Re-emits devices the device process pushed.
func (self *DeviceRemoteRpc) HotspotProxyDevicesChanged(devices *HotspotProxyDevicesRpc, _ RpcVoid) error {
	self.dispatch(func() {
		self.deviceRemote.hotspotProxyDevicesChanged(devices)
	})
	return nil
}

// Re-emits the events the device process sent, in order.
func (self *DeviceRemoteRpc) HotspotProxyDeviceEvents(events *HotspotProxyDeviceEventsRpc, _ RpcVoid) error {
	if events == nil {
		return nil
	}
	self.dispatch(func() {
		self.deviceRemote.hotspotProxyDeviceEvents(events.Events)
	})
	return nil
}
