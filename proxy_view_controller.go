//go:build !ios_extension && !sidecar_page

// proxy_view_controller.go -- the hotspot proxy screen's controller
// (PROXY-DEVICES.md), common to every app: the proxy's switch, endpoints and
// credentials (hotspot_proxy.go), its connected devices with their usage, the
// blocked addresses, the notify on join setting, and the joins and leaves as
// they happen (hotspot_proxy_devices.go). The apps draw the screen; this holds
// its state and runs its actions.
//
// Nothing the app calls blocks: the getters answer the controller's own copy,
// and the actions are queued and run in call order on the controller's
// goroutine, which is also where it subscribes to the device, since a remote's
// listener add waits for its rpc. A change the device makes shows a moment
// later with ProxyDevicesChanged. The status and the events are followed from
// open to Close; the usage only between Start and Stop, so a hidden screen
// costs no pushes across the device rpc.
//
// A join notification opens the screen through its link (OpenLink), which
// names the device to show first and mark (GetFocusDeviceId). The mark lasts
// the showing in which the screen showed the device: Stop, the screen hiding,
// clears a focus it showed while started, and a focus it never showed waits
// for a showing. The app reports whether the system lets it post
// notifications (SetSystemNotificationsAllowed), and the screen warns while
// the setting is on and they are blocked (GetNotificationsBlocked).
//
// Safe for concurrent use. Listeners are called outside the controller's lock,
// on the device's goroutine or the controller's; they may call the getters.
package sdk

import (
	"context"
	"reflect"
	"sync"

	"github.com/urnetwork/connect"
)

// Called when what any getter answers changed: the status, the devices, their
// usage, the blocked addresses, the setting, the device in focus or whether
// notifications are blocked. Re-read the getters.
type ProxyDevicesListener interface {
	ProxyDevicesChanged()
}

// Called for each join and leave while the controller is open, with the
// listener's own copy.
type ProxyDeviceEventListener interface {
	ProxyDeviceEvent(event *HotspotProxyDeviceEvent)
}

type ProxyViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device

	stateLock sync.Mutex
	// between Start and Stop: the usage is followed
	started bool
	status  *HotspotProxyStatus
	devices *HotspotProxyDevices
	// the reads of the two, the devices the listener hears among them
	statusReads  numberedReads
	devicesReads numberedReads
	// the device a link named, which the screen shows first; "" for none
	focusDeviceId string
	// the screen showed the focus device while started (in GetDevices or
	// GetBlockedDevices), so the next Stop clears the focus
	focusSeen bool
	// the system lets the app post notifications, as the app last reported;
	// allowed until it reports otherwise
	systemNotificationsAllowed bool
	// the actions not yet run, oldest first
	actions []func()

	// asks run to follow started and to run the actions
	wake chan struct{}

	devicesListeners     *connect.CallbackList[ProxyDevicesListener]
	deviceEventListeners *connect.CallbackList[ProxyDeviceEventListener]
}

func newProxyViewController(ctx context.Context, device Device) *ProxyViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &ProxyViewController{
		ctx:                        cancelCtx,
		cancel:                     cancel,
		device:                     device,
		status:                     newUnavailableHotspotProxyStatus(),
		devices:                    newEmptyHotspotProxyDevices(),
		systemNotificationsAllowed: true,
		wake:                       make(chan struct{}, 1),
		devicesListeners:           connect.NewCallbackList[ProxyDevicesListener](),
		deviceEventListeners:       connect.NewCallbackList[ProxyDeviceEventListener](),
	}
	go connect.HandleError(vc.run, cancel)
	return vc
}

// Follows the device until Close: the status and the events throughout, the
// devices between Start and Stop, and runs the queued actions in order.
func (self *ProxyViewController) run() {
	defer self.cancel()

	statusSub := self.device.AddHotspotProxyStatusChangeListener(&proxyViewControllerStatusListener{
		vc: self,
	})
	defer statusSub.Close()
	eventSub := self.device.AddHotspotProxyDeviceEventListener(&proxyViewControllerEventListener{
		vc: self,
	})
	defer eventSub.Close()
	// seeded after the subscribes, so a change in between is not missed
	self.statusChanged()
	self.readDevices()

	var devicesSub Sub
	defer func() {
		if devicesSub != nil {
			devicesSub.Close()
		}
	}()
	for {
		started, actions := func() (bool, []func()) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			actions := self.actions
			self.actions = nil
			return self.started, actions
		}()
		switch {
		case started && devicesSub == nil:
			devicesSub = self.device.AddHotspotProxyDevicesChangeListener(&proxyViewControllerDevicesListener{
				vc: self,
			})
			// seeded after the subscribe; a change heard during the read stays
			self.readDevices()
		case !started && devicesSub != nil:
			devicesSub.Close()
			devicesSub = nil
		}
		for _, action := range actions {
			connect.HandleError(action)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		}
	}
}

// Asks run to follow started and to run the actions. Never blocks: a wake
// already asked for covers this one.
func (self *ProxyViewController) wakeRun() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Queues an action for run, in call order.
func (self *ProxyViewController) queueAction(action func()) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.actions = append(self.actions, action)
	}()
	self.wakeRun()
}

// Follows the usage: the device pushes it about once a second while a device
// moves data.
func (self *ProxyViewController) Start() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.started = true
		self.markFocusSeenWithLock()
	}()
	self.wakeRun()
}

// Stops following the usage; the getters keep the last answer. The screen hid,
// so a focus it showed is seen and clears (GetFocusDeviceId).
func (self *ProxyViewController) Stop() {
	focusCleared := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.started = false
		if !self.focusSeen {
			return false
		}
		self.focusDeviceId = ""
		self.focusSeen = false
		return true
	}()
	self.wakeRun()
	if focusCleared {
		self.devicesChanged()
	}
}

// Must be called with `stateLock`. The screen shows the focus device while
// started and the device is in one of the lists: one that left before the
// screen showed it is not seen.
func (self *ProxyViewController) markFocusSeenWithLock() {
	if !self.started || self.focusDeviceId == "" || self.focusSeen {
		return
	}
	for _, device := range self.devices.Connected.getAll() {
		if device.DeviceId == self.focusDeviceId {
			self.focusSeen = true
			return
		}
	}
	for _, device := range self.devices.Blocked.getAll() {
		if device.DeviceId == self.focusDeviceId {
			self.focusSeen = true
			return
		}
	}
}

// Ends the controller and its subscriptions to the device.
func (self *ProxyViewController) Close() {
	self.cancel()
}

func (self *ProxyViewController) AddProxyDevicesListener(listener ProxyDevicesListener) Sub {
	callbackId := self.devicesListeners.Add(listener)
	return newSub(func() {
		self.devicesListeners.Remove(callbackId)
	})
}

func (self *ProxyViewController) AddProxyDeviceEventListener(listener ProxyDeviceEventListener) Sub {
	callbackId := self.deviceEventListeners.Add(listener)
	return newSub(func() {
		self.deviceEventListeners.Remove(callbackId)
	})
}

// Reads the device's status and tells the listeners when it changed.
func (self *ProxyViewController) statusChanged() {
	read := func() uint64 {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.statusReads.begin()
	}()
	status := self.device.GetHotspotProxyStatus()
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.statusReads.stores(read) {
			return false
		}
		if reflect.DeepEqual(self.status, status) {
			return false
		}
		self.status = status
		return true
	}()
	if changed {
		self.devicesChanged()
	}
}

func (self *ProxyViewController) beginDevicesRead() uint64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devicesReads.begin()
}

// Asks the device for its devices.
func (self *ProxyViewController) readDevices() {
	read := self.beginDevicesRead()
	self.setReadDevices(read, self.device.GetHotspotProxyDevices())
}

// Keeps the devices the listener heard.
func (self *ProxyViewController) setDevices(devices *HotspotProxyDevices) {
	self.setReadDevices(self.beginDevicesRead(), devices)
}

// Keeps the devices, unless a later read's are kept, and tells the listeners
// when they changed.
func (self *ProxyViewController) setReadDevices(read uint64, devices *HotspotProxyDevices) {
	devices = copyHotspotProxyDevices(devices)
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.devicesReads.stores(read) {
			return false
		}
		if reflect.DeepEqual(self.devices, devices) {
			return false
		}
		self.devices = devices
		self.markFocusSeenWithLock()
		return true
	}()
	if changed {
		self.devicesChanged()
	}
}

func (self *ProxyViewController) devicesChanged() {
	for _, listener := range self.devicesListeners.Get() {
		connect.HandleError(listener.ProxyDevicesChanged)
	}
}

func (self *ProxyViewController) deviceEvent(event *HotspotProxyDeviceEvent) {
	for _, listener := range self.deviceEventListeners.Get() {
		connect.HandleError(func() {
			listener.ProxyDeviceEvent(copyHotspotProxyDeviceEvent(event))
		})
	}
}

// The proxy's switch, endpoints and credentials. A new copy.
func (self *ProxyViewController) GetStatus() *HotspotProxyStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return copyHotspotProxyStatus(self.status)
}

// The connected devices, in the order they joined. A new copy.
func (self *ProxyViewController) GetDevices() *HotspotProxyDeviceList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return copyHotspotProxyDevices(self.devices).Connected
}

// The blocked addresses, oldest block first. A new copy.
func (self *ProxyViewController) GetBlockedDevices() *HotspotProxyBlockedDeviceList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return copyHotspotProxyDevices(self.devices).Blocked
}

func (self *ProxyViewController) GetDeviceCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devices.Connected.Len()
}

// The most devices at once; 0 for no limit.
func (self *ProxyViewController) GetMaxDeviceCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devices.MaxDeviceCount
}

// Since the proxy was turned on, the devices that left included.
func (self *ProxyViewController) GetTotalBytesUp() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devices.TotalBytesUp
}

// Since the proxy was turned on, the devices that left included.
func (self *ProxyViewController) GetTotalBytesDown() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devices.TotalBytesDown
}

// Bytes per second, the connected devices' rates added up.
func (self *ProxyViewController) GetTotalRateUp() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devices.TotalRateUp
}

// Bytes per second, the connected devices' rates added up.
func (self *ProxyViewController) GetTotalRateDown() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devices.TotalRateDown
}

func (self *ProxyViewController) GetNotifyOnJoin() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devices.NotifyOnJoin
}

// Opens what a link opens: the devices screen's link (a join notification's,
// HotspotProxyDeviceLink) makes the device it names the focus. Answers whether
// the link is the devices screen's, so the app can route other links
// elsewhere. A link only shows a device; it never acts on one.
func (self *ProxyViewController) OpenLink(link string) bool {
	target := ParseHotspotProxyDevicesLink(link)
	if target == nil {
		return false
	}
	self.SetFocusDeviceId(target.DeviceId)
	return true
}

// The device the screen shows first and marks, as a link named it: one of
// GetDevices or GetBlockedDevices, or none of them once it has left. It
// clears at the Stop after a showing in which the screen showed it, so the
// mark lasts that showing; a focus never shown stays for the next. "" for
// none.
func (self *ProxyViewController) GetFocusDeviceId() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.focusDeviceId
}

// Sets the device in focus, not yet seen; "" clears it at once.
func (self *ProxyViewController) SetFocusDeviceId(deviceId string) {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.focusDeviceId == deviceId {
			return false
		}
		self.focusDeviceId = deviceId
		self.focusSeen = false
		self.markFocusSeenWithLock()
		return true
	}()
	if changed {
		self.devicesChanged()
	}
}

// The app's report of whether the system lets it post notifications: android
// NotificationManagerCompat.areNotificationsEnabled, apple the
// UNUserNotificationCenter authorization, windows the toast setting, linux
// whether a notification server answers. Report it as the screen opens and
// comes back to the front, and after asking for the permission.
func (self *ProxyViewController) SetSystemNotificationsAllowed(allowed bool) {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.systemNotificationsAllowed == allowed {
			return false
		}
		self.systemNotificationsAllowed = allowed
		return true
	}()
	if changed {
		self.devicesChanged()
	}
}

// The notify on join setting is on and the system blocks the app's
// notifications: the screen shows hotspot_proxy_notifications_blocked with a
// way to the system's settings.
func (self *ProxyViewController) GetNotificationsBlocked() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devices.NotifyOnJoin && !self.systemNotificationsAllowed
}

// Turns the proxy on or off (Device.SetHotspotProxyEnabled).
func (self *ProxyViewController) SetEnabled(enabled bool) {
	self.queueAction(func() {
		self.device.SetHotspotProxyEnabled(enabled)
	})
}

// New credentials, which disconnect every device
// (Device.RegenerateHotspotProxyCredentials).
func (self *ProxyViewController) RegenerateCredentials() {
	self.queueAction(func() {
		self.device.RegenerateHotspotProxyCredentials()
	})
}

// Closes the device's connections and blocks its address until AllowDevice
// (Device.DisconnectHotspotProxyDevice).
func (self *ProxyViewController) DisconnectDevice(deviceId string) {
	self.queueAction(func() {
		self.device.DisconnectHotspotProxyDevice(deviceId)
	})
}

// Lets a blocked address connect again (Device.AllowHotspotProxyDevice).
func (self *ProxyViewController) AllowDevice(deviceId string) {
	self.queueAction(func() {
		self.device.AllowHotspotProxyDevice(deviceId)
	})
}

// Names the device; an empty label removes the name
// (Device.SetHotspotProxyDeviceLabel).
func (self *ProxyViewController) SetDeviceLabel(deviceId string, label string) {
	self.queueAction(func() {
		self.device.SetHotspotProxyDeviceLabel(deviceId, label)
	})
}

// Turns the notify on join setting on or off
// (Device.SetHotspotProxyNotifyOnJoin). Default off.
func (self *ProxyViewController) SetNotifyOnJoin(notifyOnJoin bool) {
	self.queueAction(func() {
		self.device.SetHotspotProxyNotifyOnJoin(notifyOnJoin)
	})
}

// The controller's listener of the device's status.
type proxyViewControllerStatusListener struct {
	vc *ProxyViewController
}

func (self *proxyViewControllerStatusListener) HotspotProxyStatusChanged() {
	self.vc.statusChanged()
}

// The controller's listener of the device's devices.
type proxyViewControllerDevicesListener struct {
	vc *ProxyViewController
}

func (self *proxyViewControllerDevicesListener) HotspotProxyDevicesChanged(devices *HotspotProxyDevices) {
	self.vc.setDevices(devices)
}

// The controller's listener of the device's events.
type proxyViewControllerEventListener struct {
	vc *ProxyViewController
}

func (self *proxyViewControllerEventListener) HotspotProxyDeviceEvent(event *HotspotProxyDeviceEvent) {
	self.vc.deviceEvent(event)
}
