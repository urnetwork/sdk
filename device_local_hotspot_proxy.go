//go:build !sidecar_page

package sdk

// device_local_hotspot_proxy.go -- the hotspot proxy a device reaches
// (hotspot_proxy.go), and its devices (hotspot_proxy_devices.go). The proxy is
// the hotspot package's, a child of the sdk that the sdk cannot import, so the
// proxy attaches itself to its device as it is made and detaches as it closes.
// The device's listeners outlive any one proxy: they hear the attached proxy's
// changes, and the attach and the detach themselves.
//
// A device with no proxy attached answers an unavailable status and no
// devices, and drops the setters. The process that runs the device attaches
// its proxy right after it makes the device, before the device rpc starts, so
// a remote's queued choice replayed at its first sync finds the proxy. A
// device has one proxy: one attached later replaces and closes the one before,
// which frees its ports.

import (
	"sync"

	"github.com/urnetwork/connect"
)

// The proxy as a device reaches it: the hotspot package's HotspotProxy.
//
// An alias of an unnamed interface, which gobind has no name for, so it skips
// SetHotspotProxy and RemoveHotspotProxy, which are for that package only. As a
// named unexported type it bound them, with a name the binding cannot see, and
// neither the generated go nor the generated java compiled.
type deviceHotspotProxy = interface {
	SetEnabled(enabled bool)
	RegenerateCredentials()
	GetStatus() *HotspotProxyStatus
	AddStatusChangeListener(listener HotspotProxyStatusChangeListener) Sub
	GetDevices() *HotspotProxyDevices
	AddDevicesChangeListener(listener HotspotProxyDevicesChangeListener) Sub
	AddDeviceEventListener(listener HotspotProxyDeviceEventListener) Sub
	DisconnectDevice(deviceId string)
	AllowDevice(deviceId string)
	SetDeviceLabel(deviceId string, label string)
	SetNotifyOnJoin(notifyOnJoin bool)
	Close()
}

// The attached proxy and the device's listeners of its status and devices.
// Safe for concurrent use. The listeners are called outside its lock, and the
// proxy is called outside it too.
type deviceLocalHotspotProxy struct {
	stateLock sync.Mutex
	// nil while none is attached
	hotspotProxy deviceHotspotProxy
	// the subscriptions to the attached proxy's status, devices and events
	hotspotProxySubs []Sub

	statusChangeListeners  *connect.CallbackList[HotspotProxyStatusChangeListener]
	devicesChangeListeners *connect.CallbackList[HotspotProxyDevicesChangeListener]
	deviceEventListeners   *connect.CallbackList[HotspotProxyDeviceEventListener]
}

func newDeviceLocalHotspotProxy() *deviceLocalHotspotProxy {
	return &deviceLocalHotspotProxy{
		statusChangeListeners:  connect.NewCallbackList[HotspotProxyStatusChangeListener](),
		devicesChangeListeners: connect.NewCallbackList[HotspotProxyDevicesChangeListener](),
		deviceEventListeners:   connect.NewCallbackList[HotspotProxyDeviceEventListener](),
	}
}

// Attaches the proxy, replacing and closing one attached before, and tells
// the listeners.
func (self *deviceLocalHotspotProxy) attach(hotspotProxy deviceHotspotProxy) {
	// subscribed before it is published, so no change of the new proxy is
	// missed; a change in between is read again after the publish
	hotspotProxySubs := []Sub{
		hotspotProxy.AddStatusChangeListener(self),
		hotspotProxy.AddDevicesChangeListener(&deviceLocalHotspotProxyDevicesForward{
			deviceLocalHotspotProxy: self,
			hotspotProxy:            hotspotProxy,
		}),
		hotspotProxy.AddDeviceEventListener(&deviceLocalHotspotProxyEventForward{
			deviceLocalHotspotProxy: self,
			hotspotProxy:            hotspotProxy,
		}),
	}
	previous, previousSubs := func() (deviceHotspotProxy, []Sub) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		previous := self.hotspotProxy
		previousSubs := self.hotspotProxySubs
		self.hotspotProxy = hotspotProxy
		self.hotspotProxySubs = hotspotProxySubs
		return previous, previousSubs
	}()
	for _, previousSub := range previousSubs {
		previousSub.Close()
	}
	if previous != nil && previous != hotspotProxy {
		previous.Close()
	}
	self.notifyStatusChanged()
	self.notifyDevicesChanged(hotspotProxy.GetDevices())
}

// Detaches the proxy if it is still the attached one, and tells the
// listeners.
func (self *deviceLocalHotspotProxy) detach(hotspotProxy deviceHotspotProxy) {
	hotspotProxySubs, detached := func() ([]Sub, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.hotspotProxy == nil || self.hotspotProxy != hotspotProxy {
			return nil, false
		}
		hotspotProxySubs := self.hotspotProxySubs
		self.hotspotProxy = nil
		self.hotspotProxySubs = nil
		return hotspotProxySubs, true
	}()
	if !detached {
		return
	}
	for _, hotspotProxySub := range hotspotProxySubs {
		hotspotProxySub.Close()
	}
	self.notifyStatusChanged()
	self.notifyDevicesChanged(newEmptyHotspotProxyDevices())
}

func (self *deviceLocalHotspotProxy) attached() deviceHotspotProxy {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.hotspotProxy
}

// Whether the proxy is the attached one: a change of a proxy that was
// replaced or detached reaches no listener.
func (self *deviceLocalHotspotProxy) isAttached(hotspotProxy deviceHotspotProxy) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.hotspotProxy != nil && self.hotspotProxy == hotspotProxy
}

// The attached proxy's HotspotProxyStatusChangeListener.
func (self *deviceLocalHotspotProxy) HotspotProxyStatusChanged() {
	self.notifyStatusChanged()
}

func (self *deviceLocalHotspotProxy) notifyStatusChanged() {
	for _, listener := range self.statusChangeListeners.Get() {
		connect.HandleError(listener.HotspotProxyStatusChanged)
	}
}

// Tells each listener its own copy.
func (self *deviceLocalHotspotProxy) notifyDevicesChanged(devices *HotspotProxyDevices) {
	for _, listener := range self.devicesChangeListeners.Get() {
		connect.HandleError(func() {
			listener.HotspotProxyDevicesChanged(copyHotspotProxyDevices(devices))
		})
	}
}

// Tells each listener its own copy.
func (self *deviceLocalHotspotProxy) notifyDeviceEvent(event *HotspotProxyDeviceEvent) {
	for _, listener := range self.deviceEventListeners.Get() {
		connect.HandleError(func() {
			listener.HotspotProxyDeviceEvent(copyHotspotProxyDeviceEvent(event))
		})
	}
}

// Forwards one attached proxy's devices to the device's listeners.
type deviceLocalHotspotProxyDevicesForward struct {
	deviceLocalHotspotProxy *deviceLocalHotspotProxy
	hotspotProxy            deviceHotspotProxy
}

func (self *deviceLocalHotspotProxyDevicesForward) HotspotProxyDevicesChanged(devices *HotspotProxyDevices) {
	if self.deviceLocalHotspotProxy.isAttached(self.hotspotProxy) {
		self.deviceLocalHotspotProxy.notifyDevicesChanged(devices)
	}
}

// Forwards one attached proxy's events to the device's listeners.
type deviceLocalHotspotProxyEventForward struct {
	deviceLocalHotspotProxy *deviceLocalHotspotProxy
	hotspotProxy            deviceHotspotProxy
}

func (self *deviceLocalHotspotProxyEventForward) HotspotProxyDeviceEvent(event *HotspotProxyDeviceEvent) {
	if self.deviceLocalHotspotProxy.isAttached(self.hotspotProxy) {
		self.deviceLocalHotspotProxy.notifyDeviceEvent(event)
	}
}

// Attaches the device's hotspot proxy, replacing and closing one attached
// before. The hotspot package calls it as it makes the device's proxy.
func (self *DeviceLocal) SetHotspotProxy(hotspotProxy deviceHotspotProxy) {
	if hotspotProxy == nil {
		return
	}
	self.hotspotProxy.attach(hotspotProxy)
}

// Detaches the hotspot proxy if it is still the attached one. The hotspot
// package calls it as the proxy closes.
func (self *DeviceLocal) RemoveHotspotProxy(hotspotProxy deviceHotspotProxy) {
	if hotspotProxy == nil {
		return
	}
	self.hotspotProxy.detach(hotspotProxy)
}

// The attached proxy's status, or an unavailable one when none is attached.
func (self *DeviceLocal) GetHotspotProxyStatus() *HotspotProxyStatus {
	hotspotProxy := self.hotspotProxy.attached()
	if hotspotProxy == nil {
		return newUnavailableHotspotProxyStatus()
	}
	status := copyHotspotProxyStatus(hotspotProxy.GetStatus())
	status.Available = true
	return status
}

// Turns the attached proxy on or off; it keeps the choice in the space's
// local state. Dropped when no proxy is attached.
func (self *DeviceLocal) SetHotspotProxyEnabled(enabled bool) {
	if self.hostedIncompatibleGuarded("SetHotspotProxyEnabled") {
		return
	}
	hotspotProxy := self.hotspotProxy.attached()
	if hotspotProxy == nil {
		self.log.Infof("[device]no hotspot proxy: SetHotspotProxyEnabled dropped")
		return
	}
	hotspotProxy.SetEnabled(enabled)
}

// New credentials for the attached proxy, which disconnect the devices signed
// in with the old ones. Dropped when no proxy is attached.
func (self *DeviceLocal) RegenerateHotspotProxyCredentials() {
	if self.hostedIncompatibleGuarded("RegenerateHotspotProxyCredentials") {
		return
	}
	hotspotProxy := self.hotspotProxy.attached()
	if hotspotProxy == nil {
		self.log.Infof("[device]no hotspot proxy: RegenerateHotspotProxyCredentials dropped")
		return
	}
	hotspotProxy.RegenerateCredentials()
}

// Called on each change of the attached proxy's status, and when a proxy
// attaches or detaches. Read the status with GetHotspotProxyStatus.
func (self *DeviceLocal) AddHotspotProxyStatusChangeListener(listener HotspotProxyStatusChangeListener) Sub {
	callbackId := self.hotspotProxy.statusChangeListeners.Add(listener)
	return newSub(func() {
		self.hotspotProxy.statusChangeListeners.Remove(callbackId)
	})
}

// The attached proxy's devices, or none when no proxy is attached.
func (self *DeviceLocal) GetHotspotProxyDevices() *HotspotProxyDevices {
	hotspotProxy := self.hotspotProxy.attached()
	if hotspotProxy == nil {
		return newEmptyHotspotProxyDevices()
	}
	return copyHotspotProxyDevices(hotspotProxy.GetDevices())
}

// Called on each change of the attached proxy's devices, and when a proxy
// attaches or detaches, with the listener's own copy.
func (self *DeviceLocal) AddHotspotProxyDevicesChangeListener(listener HotspotProxyDevicesChangeListener) Sub {
	callbackId := self.hotspotProxy.devicesChangeListeners.Add(listener)
	return newSub(func() {
		self.hotspotProxy.devicesChangeListeners.Remove(callbackId)
	})
}

// Called for each join and leave on the attached proxy, in order, on the
// proxy's goroutine.
func (self *DeviceLocal) AddHotspotProxyDeviceEventListener(listener HotspotProxyDeviceEventListener) Sub {
	callbackId := self.hotspotProxy.deviceEventListeners.Add(listener)
	return newSub(func() {
		self.hotspotProxy.deviceEventListeners.Remove(callbackId)
	})
}

// Closes the device's connections and blocks its address until it is allowed
// again. Dropped when no proxy is attached.
func (self *DeviceLocal) DisconnectHotspotProxyDevice(deviceId string) {
	if self.hostedIncompatibleGuarded("DisconnectHotspotProxyDevice") {
		return
	}
	hotspotProxy := self.hotspotProxy.attached()
	if hotspotProxy == nil {
		self.log.Infof("[device]no hotspot proxy: DisconnectHotspotProxyDevice dropped")
		return
	}
	hotspotProxy.DisconnectDevice(deviceId)
}

// Lets a blocked address connect again. Dropped when no proxy is attached.
func (self *DeviceLocal) AllowHotspotProxyDevice(deviceId string) {
	if self.hostedIncompatibleGuarded("AllowHotspotProxyDevice") {
		return
	}
	hotspotProxy := self.hotspotProxy.attached()
	if hotspotProxy == nil {
		self.log.Infof("[device]no hotspot proxy: AllowHotspotProxyDevice dropped")
		return
	}
	hotspotProxy.AllowDevice(deviceId)
}

// Names the device at the address; an empty label removes the name. Dropped
// when no proxy is attached.
func (self *DeviceLocal) SetHotspotProxyDeviceLabel(deviceId string, label string) {
	if self.hostedIncompatibleGuarded("SetHotspotProxyDeviceLabel") {
		return
	}
	hotspotProxy := self.hotspotProxy.attached()
	if hotspotProxy == nil {
		self.log.Infof("[device]no hotspot proxy: SetHotspotProxyDeviceLabel dropped")
		return
	}
	hotspotProxy.SetDeviceLabel(deviceId, label)
}

// Turns the notify on join setting on or off; the proxy keeps it in the
// space's local state. Dropped when no proxy is attached.
func (self *DeviceLocal) SetHotspotProxyNotifyOnJoin(notifyOnJoin bool) {
	if self.hostedIncompatibleGuarded("SetHotspotProxyNotifyOnJoin") {
		return
	}
	hotspotProxy := self.hotspotProxy.attached()
	if hotspotProxy == nil {
		self.log.Infof("[device]no hotspot proxy: SetHotspotProxyNotifyOnJoin dropped")
		return
	}
	hotspotProxy.SetNotifyOnJoin(notifyOnJoin)
}
