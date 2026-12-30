# Hotspot proxy devices: the sdk interface for the proxy screen

Owner request, 2026-12-05, after a customer asked "just wondering if there's a
way to add a feature to the hotspot proxy to let us know when a device has
connected to the proxy?": "can we make the device proxy show connected
devices, data usage per device, and have an optional notification when a
device joins? The device list should also let the user disconnect a device. It
should look similar to a mobile hotspot screen. Use a common
proxy_view_controller.go"

Branch `feat/proxy-devices-1205` in sdk (from origin/main). The logic is all in
the sdk: the hotspot package (`sdk/hotspot`) keeps the devices where the proxy
accepts and counts its connections (`hotspot/listener.go`), the device api
carries them to every app, across the device rpc where the app runs in another
process, and `ProxyViewController` (`proxy_view_controller.go`) is the screen's
model. An app draws the screen and posts the notification; nothing else. There
is no connect change: the proxy accepts and counts connections in
`sdk/hotspot`, and its HTTP and SOCKS servers (the proxy repo's) are unchanged.

## What a device is

- **Key.** A device is the IPv4 address its connections to the proxy come
  from. The proxy listens only on private hotspot addresses and admits only
  their subnets, so every device has one such address. Every device signs in
  with the proxy's one user name and password, so the sign-in names no device
  and is not part of the key. (If per-device credentials come later, the key
  becomes the address and the user name.)
- **Id.** `DeviceId`, a string that stays the same while the key does: today
  the address itself. Treat it as opaque and pass it back to the actions.
- **Joins.** A device joins at its first request with the proxy's credentials:
  an HTTP request or CONNECT with the Proxy-Authorization, or a SOCKS5 sign-in.
  A device that connects and never signs in is never listed.
- **Leaves.** A joined device leaves when it has had no open connection to the
  proxy for 5 minutes (the proxy also closes a connection left idle for 5
  minutes), when the owner disconnects it, or when the proxy stops: turned off,
  or closed with its device. New credentials close every connection, so every
  device leaves then too (reason `stopped`) and joins again at its first
  request with the new ones, as a rejoin (below).
- **Rejoins.** A restart of the proxy (turned off and on, or a new proxy after
  its process restarted, even after the last one was killed) and new
  credentials end every connection, and the devices reconnect at once. A
  device that was joined when the proxy stopped or made new credentials, and
  joins again within 5 minutes of the proxy starting again, joins as a
  rejoin: `Rejoin` is true and `Notify` is false, so a restart notifies no one.
  A device that was not joined then (a new device, or one that had left on its
  own or was disconnected before the restart) notifies as usual, and so does a
  device that comes back after the 5 minutes. A device that does not come back
  within the 5 minutes is forgotten as they end, so a later join at its
  address, which may be another device's, notifies too.
- **Display name.** The owner's label for the device; else its host name, when
  the hotspot's DHCP leases name it cheaply (linux: NetworkManager's dnsmasq
  leases; macOS: Internet Sharing's bootpd leases, where the process can read
  them; never on android, ios or windows); else the address.
- **Limit.** At most 64 devices at once (`MaxDeviceCount`). A connection from
  a 65th address is closed as it is accepted, as a connection over the proxy's
  connection cap is (256 connections, 32 in the ios extension). No plan limit
  applies: the plans limit the network's clients, and the devices on the
  hotspot all use this device's one client.

## Usage, and the no-logs commitment

Counts only: bytes up (from the device), bytes down (to the device) and the
rate. Never a destination, a name the device looked up, or any other record of
what it visited. The counts live in the memory of the process that runs the
proxy and are cleared when the proxy stops (turned off or closed). For the
rejoins, the addresses of the devices joined now (addresses only: no usage, no
time, nothing a device sent) are kept in local state as they change, beside
the blocks and labels.

- Per device: since it joined. A device that leaves and comes back starts
  again from zero.
- Total: since the proxy was turned on, every device that joined, the ones
  that left included.
- Rate: bytes per second over the last second.
- Where it is counted: on the device's connections to the proxy (TCP, so the
  HTTP and SOCKS framing is in it) and on its SOCKS UDP flows (their
  datagrams). Each connection adds its bytes to its device's counters with one
  atomic add per read or write; the data path takes no lock and does no
  lookup.

## Disconnect and block

- **Disconnect** closes every connection of the device at once and blocks its
  address: a later connection from it is closed as it is accepted, before the
  proxy reads a byte. The device leaves (reason `disconnected`) and appears in
  the blocked list.
- **The block lasts until Allow.** It is kept in the space's local state, so it
  holds across proxy and app restarts. **Allow** removes it; the device can
  connect again and joins as new.
- **The limit, stated for the screen:** the block is on the address. A device
  that comes back with a new address (DHCP gave it another one, or it changed
  its MAC address) is not blocked, and a different device that is given a
  blocked address is blocked until it is allowed. A disconnect also does not
  change the credentials: to keep every device out, turn the proxy off or make
  new credentials (`RegenerateHotspotProxyCredentials`).
- At most 64 blocked addresses are kept; a block past that drops the oldest.

## The notification setting

- Name: notify when a device joins. Type: bool. Default: **off**.
- Kept in the space's local state with the blocks and labels (below).
- The sdk only emits the join event; it carries `Notify`: the setting at the
  moment of the join, and false for a rejoin. Post the notification exactly for
  a join event whose `Notify` is true (never decide from `Rejoin` or the
  setting yourself), from exactly one process:
  - android: the app process, which runs the device (a listener on the
    `DeviceLocal`, e.g. in `DeviceManager`);
  - ios: the packet tunnel extension, which runs the device and the proxy and
    keeps running while the app is suspended (a listener on its
    `DeviceLocal`); the app process must not post a second one;
  - macOS: the app, not the tunnel: its `DeviceRemote` event listener, which
    the app keeps while its window is closed (the menu bar app). The tunnel
    (the packet tunnel or the system extension of the direct download) never
    posts; a system extension has no user session to post into;
  - windows and linux: the app, through its `DeviceRemote` (the service and
    the daemon have no screen).

  On macOS, windows and linux a join while the app is not running is not
  notified.
- Tag the notification with the event's `NotificationTag` (one per device), so
  a device that joins again replaces its notification rather than stacking a
  second one.

## Tapping a join notification

Tapping a join notification opens the hotspot devices screen on every
platform, on the device it names.

- The event carries the link: `Link`,
  `urnetwork://hotspot-proxy/devices?device_id=<id>`
  (`HotspotProxyDeviceLink(deviceId)`; the screen alone is
  `HotspotProxyDevicesLink`, `urnetwork://hotspot-proxy/devices`). Attach it to
  the notification:
  - android: a `PendingIntent` for the app's activity with an `ACTION_VIEW`
    intent whose data is the link;
  - ios: the extension puts the link in the notification's `userInfo["link"]`;
    the app's `UNUserNotificationCenterDelegate` opens it on the tap;
  - macOS: the app posts with `userInfo["link"]` and opens it on the tap;
  - windows: the toast's launch argument is the link (protocol activation, as
    `urnetwork://top200/sign` is handled);
  - linux: the notification's default action opens the link.
- Every app routes the link the same way: `ParseHotspotProxyDevicesLink(link)`
  answers nil for any other link, else the target with its `DeviceId`; open
  the devices screen and call `vc.OpenLink(link)`, which sets
  `GetFocusDeviceId()`: show that device first and mark it. The controller
  clears it: the mark lasts the showing in which the screen showed the device
  (started, with the device in one of its lists), and `vc.Stop()` at the end of
  that showing clears it. A focus the screen never showed waits for a showing,
  and the screen does not clear it itself. A link can come from any app, so it
  only opens the screen and names a device; it never acts on one.
- c abi: `urnet_hotspot_proxy_device_link(device_id)`,
  `urnet_parse_hotspot_proxy_devices_link(link)` (the target's json or null),
  `URNET_HOTSPOT_PROXY_DEVICES_LINK`,
  `urnet_hotspot_proxy_device_notification_tag(device_id)`,
  `urnet_proxy_view_controller_open_link(self, link)`.

## When the system blocks notifications

- The app reports whether the system lets it post notifications to the
  controller, `vc.SetSystemNotificationsAllowed(allowed)`, as the screen opens,
  as it comes back to the front, and after asking for the permission: android
  `NotificationManagerCompat.areNotificationsEnabled()`, apple
  `UNUserNotificationCenter` authorization (on ios the app asks; the
  extension's notifications follow the app's permission), windows the toast
  setting, linux whether a notification server answers.
- `vc.GetNotificationsBlocked()` is true while the notify setting is on and the
  system blocks them; `ProxyDevicesChanged` tells each change. Show
  `hotspot_proxy_notifications_blocked` under the switch, with
  `hotspot_proxy_open_notification_settings` opening the system's settings for
  the app.
- When the user turns the setting on, ask for the permission first where the
  system has one (android 13 and up `POST_NOTIFICATIONS`, apple
  `requestAuthorization`), then report the answer.

## Labels

- `SetHotspotProxyDeviceLabel(deviceId, label)` names a device; an empty label
  removes the name. A label is trimmed and cut to 64 characters.
- Kept in the space's local state by address, so it has the address limit of a
  block: a device on a new address shows its host name or address again.
- At most 64 labels are kept; a label past that drops the least recently set.

## Where it persists

- The proxy's choice and credentials stay where they are (`.hotspot_proxy`).
- New: `.hotspot_proxy_devices` in the signed-in account's local state
  directory, a json document: the notify setting, the labels, the blocked
  addresses and the joined addresses for the rejoins
  (`LocalState.GetHotspotProxyDevicePreferences` and
  `SetHotspotProxyDevicePreferences`; the proxy reads and writes it, an app
  never needs to). Account state: a write while signed out is dropped and a
  sign-out removes it, like the rest of the proxy's state.
- Usage is never written anywhere.

## Data types (sdk package)

gomobile binds them as `SdkHotspotProxyDevice` and so on (lists with `len()`
and `get(i)`); the c abi passes them as json with the keys shown. Times are
unix milliseconds, 0 for none; bytes and rates are int64.

```go
type HotspotProxyDevice struct {
	DeviceId    string `json:"device_id"`
	// the label, else the host name, else the address
	DisplayName string `json:"display_name"`
	// "" for none
	Label    string `json:"label"`
	// "" when not cheaply known
	HostName string `json:"host_name"`
	// e.g. 192.168.43.20
	Address  string `json:"address"`
	// when it joined: the first connection of its current join
	FirstSeenTime  int64 `json:"first_seen_time"`
	// its last byte, or its last connection opened or closed, to the second
	LastActiveTime int64 `json:"last_active_time"`
	// since it joined
	BytesUp   int64 `json:"bytes_up"`
	BytesDown int64 `json:"bytes_down"`
	// bytes per second over the last second
	RateUp   int64 `json:"rate_up"`
	RateDown int64 `json:"rate_down"`
	// its open connections to the proxy
	ConnectionCount int `json:"connection_count"`
}

type HotspotProxyBlockedDevice struct {
	// pass to AllowHotspotProxyDevice
	DeviceId    string `json:"device_id"`
	DisplayName string `json:"display_name"`
	Label       string `json:"label"`
	HostName    string `json:"host_name"`
	Address     string `json:"address"`
	BlockTime   int64  `json:"block_time"`
}

// HotspotProxyDeviceList and HotspotProxyBlockedDeviceList are lists of these.

// Everything the screen shows of the devices. Each read is a new copy.
type HotspotProxyDevices struct {
	// the devices that joined and have not left, in the order they joined
	Connected *HotspotProxyDeviceList `json:"connected"`
	// the blocked addresses, oldest block first
	Blocked *HotspotProxyBlockedDeviceList `json:"blocked"`
	// since the proxy was turned on
	TotalBytesUp   int64 `json:"total_bytes_up"`
	TotalBytesDown int64 `json:"total_bytes_down"`
	// the connected devices' rates added up
	TotalRateUp   int64 `json:"total_rate_up"`
	TotalRateDown int64 `json:"total_rate_down"`
	// 64
	MaxDeviceCount int  `json:"max_device_count"`
	NotifyOnJoin   bool `json:"notify_on_join"`
}

const (
	HotspotProxyDeviceEventJoined = "joined"
	HotspotProxyDeviceEventLeft   = "left"
)

// why a device left
const (
	HotspotProxyDeviceLeftIdle         = "idle"
	HotspotProxyDeviceLeftDisconnected = "disconnected"
	HotspotProxyDeviceLeftStopped      = "stopped"
)

type HotspotProxyDeviceEvent struct {
	// HotspotProxyDeviceEventJoined or HotspotProxyDeviceEventLeft
	EventType string `json:"event_type"`
	// for a left event, a HotspotProxyDeviceLeft* reason; "" for a join
	Reason string `json:"reason"`
	// the device as it joined, or as it left with its final usage
	Device *HotspotProxyDevice `json:"device"`
	// post the notification: a join with the notify setting on, not a rejoin
	Notify bool `json:"notify"`
	// a rejoin after a restart or new credentials: no notification
	Rejoin bool `json:"rejoin"`
	// what tapping the notification opens
	Link string `json:"link"`
	// the notification's tag, one per device
	NotificationTag string `json:"notification_tag"`
	Time            int64  `json:"time"`
}

type HotspotProxyDevicesChangeListener interface {
	HotspotProxyDevicesChanged(devices *HotspotProxyDevices)
}

type HotspotProxyDeviceEventListener interface {
	HotspotProxyDeviceEvent(event *HotspotProxyDeviceEvent)
}
```

## The device api

On the `Device` interface, so on `DeviceLocal` and `DeviceRemote`, beside
`GetHotspotProxyStatus`:

```go
// Never nil. A device whose process attached no proxy answers no devices.
GetHotspotProxyDevices() *HotspotProxyDevices

// On every change: a join, a leave, a block, a label, the setting, and the
// usage about once a second while a device moves data.
AddHotspotProxyDevicesChangeListener(listener HotspotProxyDevicesChangeListener) Sub

// Each join and leave, in order.
AddHotspotProxyDeviceEventListener(listener HotspotProxyDeviceEventListener) Sub

DisconnectHotspotProxyDevice(deviceId string)
AllowHotspotProxyDevice(deviceId string)
SetHotspotProxyDeviceLabel(deviceId string, label string)
SetHotspotProxyNotifyOnJoin(notifyOnJoin bool)
```

- gomobile: Swift `device.getHotspotProxyDevices()`,
  `device.disconnectHotspotProxyDevice(deviceId)`,
  `device.setHotspotProxyNotifyOnJoin(true)`,
  `device.addHotspotProxyDeviceEventListener(listener)`; Kotlin
  `device.hotspotProxyDevices`, `device.disconnectHotspotProxyDevice(deviceId)`
  and so on.
- c abi (`cgo/include/urnetwork_sdk.h`, generated):

  ```c
  typedef void (*urnet_hotspot_proxy_devices_change_cb)(void* user_data, const char* devices_json);
  typedef void (*urnet_hotspot_proxy_device_event_cb)(void* user_data, const char* event_json);
  char* urnet_device_get_hotspot_proxy_devices(uint64_t self);
  uint64_t urnet_device_add_hotspot_proxy_devices_change_listener(uint64_t self, urnet_hotspot_proxy_devices_change_cb listener_hotspot_proxy_devices_changed, void* listener_user_data);
  uint64_t urnet_device_add_hotspot_proxy_device_event_listener(uint64_t self, urnet_hotspot_proxy_device_event_cb listener_hotspot_proxy_device_event, void* listener_user_data);
  void urnet_device_disconnect_hotspot_proxy_device(uint64_t self, const char* device_id);
  void urnet_device_allow_hotspot_proxy_device(uint64_t self, const char* device_id);
  void urnet_device_set_hotspot_proxy_device_label(uint64_t self, const char* device_id, const char* label);
  void urnet_device_set_hotspot_proxy_notify_on_join(uint64_t self, bool notify_on_join);
  ```

- C++ (`urnetwork_sdk.hpp`, generated): the same names in camel case on
  `urnet::Device`, `urnet::DeviceLocal` and `urnet::DeviceRemote`, with
  `urnet::HotspotProxyDevices` and the other structs. The csharp, java,
  python, ruby and rust raw bindings are regenerated from the header.

Every call returns without a network wait:

- `DeviceLocal` calls the proxy its process attached, which applies an action
  before the call returns (a disconnect closes the connections and writes the
  block to local state); without a proxy, the getter answers no devices and
  the actions are dropped.
- `DeviceRemote` answers the last devices the device process pushed or
  answered, and delivers the actions in the background, in call order
  (`device_remote_write_queue.go`). While the device process cannot be reached
  (on apple, the vpn is off), it answers no connected devices and zero usage,
  with the blocked list and the setting it last knew; the setting is queued and
  replayed at the next sync, and Disconnect, Allow and a label are dropped,
  since only a running proxy can apply them. The screen shows that state with
  `HotspotProxyErrorNotRunning` from `GetHotspotProxyStatus`.
- Listeners are called outside the sdk's locks: in the device process on the
  proxy's own goroutine, the events before the devices of the same change; in
  an app on the remote's report dispatcher. They must not block. Across the
  rpc the events arrive in order; while the app is slow at most the 32 newest
  wait, and events from while the app was away are not replayed.

## The screen's controller: `ProxyViewController`

`proxy_view_controller.go`, opened like the other controllers:
`device.openProxyViewController()` (c abi
`urnet_device_local_open_proxy_view_controller` and
`urnet_device_remote_open_proxy_view_controller`), closed with
`closeProxyViewController(vc)` (`urnet_device_local_close_proxy_view_controller`,
`urnet_device_remote_close_proxy_view_controller`). In the c abi its methods
are `urnet_proxy_view_controller_<name>` (`..._get_devices` answers the
`HotspotProxyDeviceList` json, `..._disconnect_device(self, device_id)`), with
the listener types `urnet_proxy_devices_cb(void* user_data)` and
`urnet_proxy_device_event_cb(void* user_data, const char* event_json)`; in C++
`urnet::ProxyViewController`.

```go
type ProxyDevicesListener interface {
	// what any getter answers changed: re-read the getters
	ProxyDevicesChanged()
}

type ProxyDeviceEventListener interface {
	ProxyDeviceEvent(event *HotspotProxyDeviceEvent)
}

// lifecycle
Start()  // live usage: the device pushes it about once a second
Stop()   // no usage pushes; the getters keep the last answer
Close()

AddProxyDevicesListener(listener ProxyDevicesListener) Sub
AddProxyDeviceEventListener(listener ProxyDeviceEventListener) Sub

// getters: the controller's copy, never a call into the device
GetStatus() *HotspotProxyStatus // the switch, the endpoints, the credentials
GetDevices() *HotspotProxyDeviceList // connected, in join order
GetBlockedDevices() *HotspotProxyBlockedDeviceList
GetDeviceCount() int
GetMaxDeviceCount() int
GetTotalBytesUp() int64
GetTotalBytesDown() int64
GetTotalRateUp() int64
GetTotalRateDown() int64
GetNotifyOnJoin() bool

// a join notification's link opened the screen (true for its link): its
// device comes first
OpenLink(link string) bool
GetFocusDeviceId() string
SetFocusDeviceId(deviceId string)

// the app's report of the system's notification permission, and the warning
SetSystemNotificationsAllowed(allowed bool)
GetNotificationsBlocked() bool

// actions: queued, run in call order on the controller's goroutine
SetEnabled(enabled bool)
RegenerateCredentials()
DisconnectDevice(deviceId string)
AllowDevice(deviceId string)
SetDeviceLabel(deviceId string, label string)
SetNotifyOnJoin(notifyOnJoin bool)
```

- Thread-safe, and nothing blocks the caller: getters read the controller's
  copy, actions return at once and the result shows a moment later with
  `ProxyDevicesChanged`. Listeners are called outside the controller's lock.
- The status and the events follow from open to Close; the usage only between
  Start and Stop, so a hidden screen costs no pushes across the rpc.
- The controller is not in the ios extension's binding, like every
  controller: the extension posts its notification from the device api.

## What the UI shows (like a phone's hotspot screen)

1. The proxy switch and how to connect, as today, from `GetStatus()`.
2. "Connected devices" with the count (and "N of 64" when it is full). One row
   per device: the display name; under it the address, how long it has been
   connected (from `FirstSeenTime`), and ↑ `BytesUp` ↓ `BytesDown`; the current
   rate on the right while it moves data. An empty list says "No devices
   connected".
3. A tap on a row: rename (the label) and Disconnect. Disconnect confirms
   first: "Disconnect {name}? It can't reconnect until you allow it."
4. "Data usage": the session total, ↑ `TotalBytesUp` ↓ `TotalBytesDown`.
5. "Blocked devices", shown when not empty: display name, address, and an
   Allow button. A muted note under the section: "A blocked device that gets a
   new address can connect again."
6. A switch: "Notify when a device joins", off by default, with the help line
   "Get a notification when a device starts using your proxy." While
   `GetNotificationsBlocked()`, a warning line under it with an "Open
   Settings" button.
7. The notification: title "Device joined your proxy", body "{name} is using
   your hotspot proxy." Tapping it opens this screen on the device.

## New strings (28 languages)

| key | English |
| --- | --- |
| `hotspot_proxy_connected_devices` | Connected devices |
| `hotspot_proxy_no_devices` | No devices connected |
| `hotspot_proxy_device_count_full` | %1$d of %2$d devices |
| `hotspot_proxy_data_usage` | Data usage |
| `hotspot_proxy_blocked_devices` | Blocked devices |
| `hotspot_proxy_disconnect` | Disconnect |
| `hotspot_proxy_disconnect_confirm` | Disconnect %1$s? It can't reconnect until you allow it. |
| `hotspot_proxy_allow` | Allow |
| `hotspot_proxy_blocked_note` | A blocked device that gets a new address can connect again. |
| `hotspot_proxy_rename_device` | Rename |
| `hotspot_proxy_notify_on_join` | Notify when a device joins |
| `hotspot_proxy_notify_on_join_help` | Get a notification when a device starts using your proxy. |
| `hotspot_proxy_device_joined_title` | Device joined your proxy |
| `hotspot_proxy_device_joined_body` | %1$s is using your hotspot proxy. |
| `hotspot_proxy_notifications_blocked` | Notifications are off for URnetwork. Turn them on in Settings to be told when a device joins. |
| `hotspot_proxy_open_notification_settings` | Open Settings |

## Decisions (2026-12-05)

1. Identity: the source address; the one shared sign-in names no device.
2. A device joins at its first signed-in request, and leaves after 5 minutes
   with no open connection, at a disconnect, or when the proxy stops or makes
   new credentials.
3. Disconnect closes the device's connections and blocks its address, kept
   until Allow; a new address is not blocked (stated on the screen).
4. Notify on join: default off; the event carries it; one process per platform
   posts (on macOS the app, not the tunnel). A rejoin within 5 minutes of a
   restart or new credentials never notifies; a new device always does (owner,
   2026-12-05, "Next nightly, polished").
5. Tapping a join notification opens the devices screen on its device, on every
   platform; the screen warns while the system blocks notifications.
6. 64 devices at once; no plan limit applies to hotspot devices.
7. Labels, blocks and the joined addresses by address, in local state; usage
   in memory only.
