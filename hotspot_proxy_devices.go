//go:build !sidecar_page

package sdk

// hotspot_proxy_devices.go -- the devices on the hotspot proxy (sdk/hotspot)
// as every app sees them (PROXY-DEVICES.md): who is connected, what each one
// moved, the join and leave events, the blocked addresses and the notify on
// join setting. The hotspot package keeps them where the proxy accepts and
// counts its connections; the device api carries them to the apps
// (device_local_hotspot_proxy.go, device_remote_hotspot_proxy_devices.go), and
// ProxyViewController is the screen's model.
//
// A device is the address its connections come from: every device signs in
// with the proxy's one user name, so the sign-in names no device. Counts only,
// never a destination or any other record of what a device visited. The usage
// lives in the memory of the process that runs the proxy and is cleared when
// the proxy stops; the blocks, the labels and the setting are the space's local
// state (local_state_hotspot_proxy.go).
//
// A join notification opens the devices screen through HotspotProxyDevicesLink,
// with the device it names (HotspotProxyDeviceLink, which the join event
// carries); every app routes the link to the screen it opens with
// ParseHotspotProxyDevicesLink.

import (
	"net/url"
)

// The link that opens the hotspot proxy's devices screen in every app. A join
// notification opens it with the device it names.
const HotspotProxyDevicesLink = "urnetwork://hotspot-proxy/devices"

// The prefix of a device's notification tag: a device's notification
// replaces the one before it rather than stacking.
const hotspotProxyDeviceNotificationTagPrefix = "hotspot-proxy-device:"

// The event types of a HotspotProxyDeviceEvent.
const (
	HotspotProxyDeviceEventJoined = "joined"
	HotspotProxyDeviceEventLeft   = "left"
)

// Why a device left.
const (
	// no open connection to the proxy for the idle timeout
	HotspotProxyDeviceLeftIdle = "idle"
	// the owner disconnected it, which blocked its address
	HotspotProxyDeviceLeftDisconnected = "disconnected"
	// the proxy was turned off or closed, or made new credentials
	HotspotProxyDeviceLeftStopped = "stopped"
)

// One device on the proxy. Times are unix milliseconds; bytes are counted on
// the device's connections to the proxy since it joined. The json names are
// the c abi's (sdk/cgo).
type HotspotProxyDevice struct {
	// the same while the device's address is; pass it to the actions
	DeviceId string `json:"device_id"`
	// the label, else the host name, else the address
	DisplayName string `json:"display_name"`
	// the owner's name for the device, "" for none
	Label string `json:"label"`
	// the host name the hotspot's dhcp leases give, "" when not known
	HostName string `json:"host_name"`
	// the device's address on the hotspot, e.g. 192.168.43.20
	Address string `json:"address"`
	// the first connection of its current join
	FirstSeenTime int64 `json:"first_seen_time"`
	// its last byte, or its last connection opened or closed, to the sample
	LastActiveTime int64 `json:"last_active_time"`
	// from the device
	BytesUp int64 `json:"bytes_up"`
	// to the device
	BytesDown int64 `json:"bytes_down"`
	// bytes per second over the last sample
	RateUp   int64 `json:"rate_up"`
	RateDown int64 `json:"rate_down"`
	// its open connections to the proxy
	ConnectionCount int `json:"connection_count"`
}

type HotspotProxyDeviceList struct {
	exportedList[*HotspotProxyDevice]
}

func NewHotspotProxyDeviceList() *HotspotProxyDeviceList {
	return &HotspotProxyDeviceList{
		exportedList: *newExportedList[*HotspotProxyDevice](),
	}
}

// A blocked address: a connection from it is closed as it is accepted, until
// the owner allows it again. The json names are the c abi's (sdk/cgo).
type HotspotProxyBlockedDevice struct {
	// pass it to AllowHotspotProxyDevice
	DeviceId string `json:"device_id"`
	// the label, else the host name, else the address
	DisplayName string `json:"display_name"`
	Label       string `json:"label"`
	// the host name the device had when it was blocked, "" when not known
	HostName  string `json:"host_name"`
	Address   string `json:"address"`
	BlockTime int64  `json:"block_time"`
}

type HotspotProxyBlockedDeviceList struct {
	exportedList[*HotspotProxyBlockedDevice]
}

func NewHotspotProxyBlockedDeviceList() *HotspotProxyBlockedDeviceList {
	return &HotspotProxyBlockedDeviceList{
		exportedList: *newExportedList[*HotspotProxyBlockedDevice](),
	}
}

// Everything the proxy screen shows of the devices. Each read is a new copy.
// The json names are the c abi's (sdk/cgo).
type HotspotProxyDevices struct {
	// the devices that joined and have not left, in the order they joined
	Connected *HotspotProxyDeviceList `json:"connected"`
	// the blocked addresses, oldest block first
	Blocked *HotspotProxyBlockedDeviceList `json:"blocked"`
	// since the proxy was turned on, the devices that left included
	TotalBytesUp   int64 `json:"total_bytes_up"`
	TotalBytesDown int64 `json:"total_bytes_down"`
	// the connected devices' rates added up
	TotalRateUp   int64 `json:"total_rate_up"`
	TotalRateDown int64 `json:"total_rate_down"`
	// the most devices at once; 0 for no limit
	MaxDeviceCount int `json:"max_device_count"`
	// the owner wants a notification when a device joins
	NotifyOnJoin bool `json:"notify_on_join"`
}

// No devices, nothing blocked and the setting off: what a device without a
// proxy answers.
func newEmptyHotspotProxyDevices() *HotspotProxyDevices {
	return &HotspotProxyDevices{
		Connected: NewHotspotProxyDeviceList(),
		Blocked:   NewHotspotProxyBlockedDeviceList(),
	}
}

// A deep copy that shares nothing with the original. Nil lists become empty
// ones, and nil becomes newEmptyHotspotProxyDevices.
func copyHotspotProxyDevices(devices *HotspotProxyDevices) *HotspotProxyDevices {
	if devices == nil {
		return newEmptyHotspotProxyDevices()
	}
	devicesCopy := *devices
	devicesCopy.Connected = NewHotspotProxyDeviceList()
	if devices.Connected != nil {
		for _, device := range devices.Connected.values {
			if device != nil {
				deviceCopy := *device
				devicesCopy.Connected.Add(&deviceCopy)
			}
		}
	}
	devicesCopy.Blocked = NewHotspotProxyBlockedDeviceList()
	if devices.Blocked != nil {
		for _, blockedDevice := range devices.Blocked.values {
			if blockedDevice != nil {
				blockedDeviceCopy := *blockedDevice
				devicesCopy.Blocked.Add(&blockedDeviceCopy)
			}
		}
	}
	return &devicesCopy
}

// A device joined or left. The json names are the c abi's (sdk/cgo).
type HotspotProxyDeviceEvent struct {
	// HotspotProxyDeviceEventJoined or HotspotProxyDeviceEventLeft
	EventType string `json:"event_type"`
	// for a leave, one of the HotspotProxyDeviceLeft reasons; "" for a join
	Reason string `json:"reason"`
	// the device as it joined, or as it left with its final usage
	Device *HotspotProxyDevice `json:"device"`
	// post the notification: a join while the notify on join setting is on,
	// and not a rejoin
	Notify bool `json:"notify"`
	// a join of a device that was joined when the proxy last stopped, or made
	// new credentials, within the rejoin window after it started again: no
	// notification
	Rejoin bool `json:"rejoin"`
	// what tapping the notification opens: the devices screen, showing the
	// device (HotspotProxyDeviceLink)
	Link string `json:"link"`
	// the notification's tag, the same for every event of the device, so a
	// later notification of the device replaces the earlier one
	NotificationTag string `json:"notification_tag"`
	// unix milliseconds
	Time int64 `json:"time"`
}

// The link of a device's notification: the devices screen, showing the
// device. With no device, the devices screen.
func HotspotProxyDeviceLink(deviceId string) string {
	if deviceId == "" {
		return HotspotProxyDevicesLink
	}
	query := url.Values{}
	query.Set("device_id", deviceId)
	return HotspotProxyDevicesLink + "?" + query.Encode()
}

// The tag of a device's notifications.
func HotspotProxyDeviceNotificationTag(deviceId string) string {
	return hotspotProxyDeviceNotificationTagPrefix + deviceId
}

// What a link to the devices screen opens. The json names are the c abi's
// (sdk/cgo).
type HotspotProxyDevicesLinkTarget struct {
	// the device to show first, "" for none
	DeviceId string `json:"device_id"`
}

// The devices screen a link opens, or nil when the link is not the devices
// screen's. A link can come from any app, so it only opens the screen and
// names a device to show; it never acts on a device.
func ParseHotspotProxyDevicesLink(link string) *HotspotProxyDevicesLinkTarget {
	linkUrl, err := url.Parse(link)
	if err != nil {
		return nil
	}
	devicesUrl, err := url.Parse(HotspotProxyDevicesLink)
	if err != nil {
		return nil
	}
	if linkUrl.Scheme != devicesUrl.Scheme || linkUrl.Host != devicesUrl.Host ||
		(linkUrl.Path != devicesUrl.Path && linkUrl.Path != devicesUrl.Path+"/") {
		return nil
	}
	return &HotspotProxyDevicesLinkTarget{
		DeviceId: linkUrl.Query().Get("device_id"),
	}
}

func copyHotspotProxyDeviceEvent(event *HotspotProxyDeviceEvent) *HotspotProxyDeviceEvent {
	if event == nil {
		return nil
	}
	eventCopy := *event
	if event.Device != nil {
		deviceCopy := *event.Device
		eventCopy.Device = &deviceCopy
	}
	return &eventCopy
}

// Called on each change of the devices: a join, a leave, a block, a label,
// the setting, and the usage about once a second while a device moves data.
// The devices are the listener's own copy. Must not block.
type HotspotProxyDevicesChangeListener interface {
	HotspotProxyDevicesChanged(devices *HotspotProxyDevices)
}

// Called for each join and leave, in order. The event is the listener's own
// copy. Must not block.
type HotspotProxyDeviceEventListener interface {
	HotspotProxyDeviceEvent(event *HotspotProxyDeviceEvent)
}

// The devices as they cross the device rpc: gob carries no gomobile list, so
// the lists are slices.
//
//gomobile:noexport
type HotspotProxyDevicesRpc struct {
	Connected      []*HotspotProxyDevice
	Blocked        []*HotspotProxyBlockedDevice
	TotalBytesUp   int64
	TotalBytesDown int64
	TotalRateUp    int64
	TotalRateDown  int64
	MaxDeviceCount int
	NotifyOnJoin   bool
}

func newHotspotProxyDevicesRpc(devices *HotspotProxyDevices) *HotspotProxyDevicesRpc {
	devicesCopy := copyHotspotProxyDevices(devices)
	return &HotspotProxyDevicesRpc{
		Connected:      devicesCopy.Connected.getAll(),
		Blocked:        devicesCopy.Blocked.getAll(),
		TotalBytesUp:   devicesCopy.TotalBytesUp,
		TotalBytesDown: devicesCopy.TotalBytesDown,
		TotalRateUp:    devicesCopy.TotalRateUp,
		TotalRateDown:  devicesCopy.TotalRateDown,
		MaxDeviceCount: devicesCopy.MaxDeviceCount,
		NotifyOnJoin:   devicesCopy.NotifyOnJoin,
	}
}

func (self *HotspotProxyDevicesRpc) toHotspotProxyDevices() *HotspotProxyDevices {
	if self == nil {
		return newEmptyHotspotProxyDevices()
	}
	devices := &HotspotProxyDevices{
		Connected:      NewHotspotProxyDeviceList(),
		Blocked:        NewHotspotProxyBlockedDeviceList(),
		TotalBytesUp:   self.TotalBytesUp,
		TotalBytesDown: self.TotalBytesDown,
		TotalRateUp:    self.TotalRateUp,
		TotalRateDown:  self.TotalRateDown,
		MaxDeviceCount: self.MaxDeviceCount,
		NotifyOnJoin:   self.NotifyOnJoin,
	}
	for _, device := range self.Connected {
		if device != nil {
			deviceCopy := *device
			devices.Connected.Add(&deviceCopy)
		}
	}
	for _, blockedDevice := range self.Blocked {
		if blockedDevice != nil {
			blockedDeviceCopy := *blockedDevice
			devices.Blocked.Add(&blockedDeviceCopy)
		}
	}
	return devices
}

// The events as they cross the device rpc, in order.
//
//gomobile:noexport
type HotspotProxyDeviceEventsRpc struct {
	Events []*HotspotProxyDeviceEvent
}

// The arguments of SetHotspotProxyDeviceLabel across the device rpc.
//
//gomobile:noexport
type HotspotProxyDeviceLabelRpc struct {
	DeviceId string
	Label    string
}
