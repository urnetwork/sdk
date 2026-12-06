package sdk

// device_local_hotspot_proxy.go -- the hotspot proxy a device reaches
// (hotspot_proxy.go). The proxy is the hotspot package's, a child of the sdk
// that the sdk cannot import, so the proxy attaches itself to its device as it
// is made and detaches as it closes. The device's status listeners outlive
// any one proxy: they hear the attached proxy's changes, and the attach and
// the detach themselves.
//
// A device with no proxy attached answers an unavailable status and drops the
// setters. The process that runs the device attaches its proxy right after it
// makes the device, before the device rpc starts, so a remote's queued choice
// replayed at its first sync finds the proxy. A device has one proxy: one
// attached later replaces and closes the one before, which frees its ports.

import (
	"sync"

	"github.com/urnetwork/connect/v2026"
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
	Close()
}

// The attached proxy and the device's listeners of its status. Safe for
// concurrent use. The listeners are called outside its lock, and the proxy is
// called outside it too.
type deviceLocalHotspotProxy struct {
	stateLock sync.Mutex
	// nil while none is attached
	hotspotProxy deviceHotspotProxy
	// the subscription to the attached proxy's changes
	hotspotProxySub Sub

	statusChangeListeners *connect.CallbackList[HotspotProxyStatusChangeListener]
}

func newDeviceLocalHotspotProxy() *deviceLocalHotspotProxy {
	return &deviceLocalHotspotProxy{
		statusChangeListeners: connect.NewCallbackList[HotspotProxyStatusChangeListener](),
	}
}

// Attaches the proxy, replacing and closing one attached before, and tells
// the listeners.
func (self *deviceLocalHotspotProxy) attach(hotspotProxy deviceHotspotProxy) {
	// subscribed before it is published, so no change of the new proxy is
	// missed; a change in between is read again after the publish
	hotspotProxySub := hotspotProxy.AddStatusChangeListener(self)
	previous, previousSub := func() (deviceHotspotProxy, Sub) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		previous := self.hotspotProxy
		previousSub := self.hotspotProxySub
		self.hotspotProxy = hotspotProxy
		self.hotspotProxySub = hotspotProxySub
		return previous, previousSub
	}()
	if previousSub != nil {
		previousSub.Close()
	}
	if previous != nil && previous != hotspotProxy {
		previous.Close()
	}
	self.notifyStatusChanged()
}

// Detaches the proxy if it is still the attached one, and tells the
// listeners.
func (self *deviceLocalHotspotProxy) detach(hotspotProxy deviceHotspotProxy) {
	hotspotProxySub, detached := func() (Sub, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.hotspotProxy == nil || self.hotspotProxy != hotspotProxy {
			return nil, false
		}
		hotspotProxySub := self.hotspotProxySub
		self.hotspotProxy = nil
		self.hotspotProxySub = nil
		return hotspotProxySub, true
	}()
	if !detached {
		return
	}
	if hotspotProxySub != nil {
		hotspotProxySub.Close()
	}
	self.notifyStatusChanged()
}

func (self *deviceLocalHotspotProxy) attached() deviceHotspotProxy {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.hotspotProxy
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
