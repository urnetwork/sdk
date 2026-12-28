package hotspot

// devices.go -- the devices on the proxy (sdk PROXY-DEVICES.md), kept where
// the proxy accepts and counts its connections. A device is the address its
// connections come from: every device signs in with the proxy's one user
// name, so the sign-in names no device. A device is tracked from its first
// admitted connection, joins at its first request with the credentials, and
// leaves when it has had no open connection for the idle timeout, when the
// owner disconnects it, or when the proxy stops.
//
// The data path only counts: each admitted connection adds its bytes to its
// device's counters with one atomic add per read or write, and takes no lock.
// The accept and the close of a connection take the state lock briefly, to
// find the device and to keep its connections for a disconnect. A sampler
// reads the counters about once a second while there are devices, for each
// device's rate and activity, and lets the idle ones leave.
//
// A restart of the proxy, or new credentials, ends every device's
// connections, and the devices reconnect at once. A device that was joined
// then and joins again within the rejoin window after the proxy started again
// is told as a rejoin, with no notification, so a restart does not notify once
// for each device; a device that was not joined then notifies as usual. The
// addresses of the joined devices are kept in the store as they change, so a
// proxy in a new process, even after the last one was killed, knows them.
//
// Counts only: never a destination or anything else a device sent. The usage
// lives in memory and is cleared when the proxy stops. The owner's blocks,
// labels and notify on join setting are the store's (the space's local
// state), written at each change, with the joined addresses.
//
// Every listener is told on the devices' own goroutine, outside the locks, in
// the order of the changes: the events first, then the devices. Safe for
// concurrent use.

import (
	"cmp"
	"context"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// One address on the proxy.
type hotspotProxyDevice struct {
	address netip.Addr
	// counted by the device's connections, without a lock
	bytesUp   atomic.Int64
	bytesDown atomic.Int64

	// the rest is guarded by the devices' stateLock

	// the order the devices were first seen in, for the list
	sequence       uint64
	hostName       string
	firstSeenTime  time.Time
	lastActiveTime time.Time
	// signed in with the credentials since it was first seen
	joined bool
	// the open connections, which a disconnect closes
	conns map[*hotspotProxyConn]bool
	// the counters at the last sample that measured a rate
	sampledBytesUp   int64
	sampledBytesDown int64
	// the counters at the last sample, for the activity
	seenBytesUp   int64
	seenBytesDown int64
	// bytes per second over the last sample
	rateUp   int64
	rateDown int64
}

type hotspotProxyDevices struct {
	ctx      context.Context
	settings *hotspotProxySettings
	store    hotspotProxyStore
	log      connect.Logger

	// Serializes the owner's changes and their store writes, in order. Never
	// taken by the data path, an accept or a getter.
	operationLock sync.Mutex

	stateLock sync.Mutex
	// the proxy is on; off, a connection is refused and nothing is tracked
	enabled      bool
	devices      map[netip.Addr]*hotspotProxyDevice
	nextSequence uint64
	blocked      map[netip.Addr]*sdk.HotspotProxyBlockedDevice
	labels       map[netip.Addr]*sdk.HotspotProxyDeviceLabel
	notifyOnJoin bool
	// the addresses of the devices joined now, or when the proxy last stopped
	// or made new credentials: a stop leaves them as they were. Kept in the
	// store.
	joinedAddresses map[netip.Addr]bool
	// the joined addresses changed since they were stored
	joinedAddressesChanged bool
	// the devices whose next join, until rejoinUntil, is a rejoin
	rejoinAddresses map[netip.Addr]bool
	rejoinUntil     time.Time
	// the usage of the devices that left since the proxy was turned on
	leftBytesUp   int64
	leftBytesDown int64
	// the start of the current sample
	lastSampleTime time.Time
	// the events not yet told, oldest first
	pendingEvents []*sdk.HotspotProxyDeviceEvent
	// what the devices listeners hear changed since they were last told
	changed bool

	// serializes the telling, so the listeners hear the changes in order
	tellLock sync.Mutex

	devicesChangeListeners *connect.CallbackList[sdk.HotspotProxyDevicesChangeListener]
	deviceEventListeners   *connect.CallbackList[sdk.HotspotProxyDeviceEventListener]

	// asks run to tell, and to sample while there are devices
	wake    chan struct{}
	runDone chan struct{}
}

// Reads the owner's blocks, labels and setting from the store and starts the
// sampler, which ends with ctx. Off until setEnabled.
func newHotspotProxyDevices(
	ctx context.Context,
	settings *hotspotProxySettings,
	store hotspotProxyStore,
	log connect.Logger,
) *hotspotProxyDevices {
	self := &hotspotProxyDevices{
		ctx:                    ctx,
		settings:               settings,
		store:                  store,
		log:                    log,
		devices:                map[netip.Addr]*hotspotProxyDevice{},
		blocked:                map[netip.Addr]*sdk.HotspotProxyBlockedDevice{},
		labels:                 map[netip.Addr]*sdk.HotspotProxyDeviceLabel{},
		joinedAddresses:        map[netip.Addr]bool{},
		rejoinAddresses:        map[netip.Addr]bool{},
		devicesChangeListeners: connect.NewCallbackList[sdk.HotspotProxyDevicesChangeListener](),
		deviceEventListeners:   connect.NewCallbackList[sdk.HotspotProxyDeviceEventListener](),
		wake:                   make(chan struct{}, 1),
		runDone:                make(chan struct{}),
	}
	if preferences := store.GetHotspotProxyDevicePreferences(); preferences != nil {
		self.notifyOnJoin = preferences.NotifyOnJoin
		if preferences.Labels != nil {
			for i := range preferences.Labels.Len() {
				label := preferences.Labels.Get(i)
				if label == nil {
					continue
				}
				if address, ok := parseHotspotProxyDeviceAddress(label.Address); ok && label.Label != "" {
					labelCopy := *label
					labelCopy.Address = address.String()
					self.labels[address] = &labelCopy
				}
			}
		}
		if preferences.Blocked != nil {
			for i := range preferences.Blocked.Len() {
				blockedDevice := preferences.Blocked.Get(i)
				if blockedDevice == nil {
					continue
				}
				if address, ok := parseHotspotProxyDeviceAddress(blockedDevice.Address); ok {
					self.blocked[address] = &sdk.HotspotProxyBlockedDevice{
						DeviceId:  hotspotProxyDeviceId(address),
						HostName:  blockedDevice.HostName,
						Address:   address.String(),
						BlockTime: blockedDevice.BlockTime,
					}
				}
			}
		}
		if preferences.JoinedAddresses != nil {
			for i := range preferences.JoinedAddresses.Len() {
				if address, ok := parseHotspotProxyDeviceAddress(preferences.JoinedAddresses.Get(i)); ok {
					self.joinedAddresses[address] = true
				}
			}
		}
	}
	go connect.HandleError(self.run)
	return self
}

// A device's id: today its address, which apps treat as opaque.
func hotspotProxyDeviceId(address netip.Addr) string {
	return address.String()
}

// The address of a device id, or of a stored address. Only an IPv4 address
// is a device: the proxy listens and admits on IPv4 only.
func parseHotspotProxyDeviceAddress(value string) (netip.Addr, bool) {
	address, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil {
		return netip.Addr{}, false
	}
	address = address.Unmap()
	if !address.Is4() {
		return netip.Addr{}, false
	}
	return address, true
}

// The address of a connection's "host:port" remote address, as the proxy
// servers report it.
func parseHotspotProxySourceAddress(remoteAddr string) (netip.Addr, bool) {
	if addrPort, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return addrPort.Addr().Unmap(), true
	}
	return parseHotspotProxyDeviceAddress(remoteAddr)
}

// The label, else the host name, else the address.
func hotspotProxyDisplayName(label string, hostName string, address string) string {
	switch {
	case label != "":
		return label
	case hostName != "":
		return hostName
	default:
		return address
	}
}

// Turns the tracking on or off with the proxy. On, the devices joined when
// the proxy last stopped rejoin for the rejoin window. Off, every joined
// device leaves with HotspotProxyDeviceLeftStopped, and the devices and the
// usage are cleared: the usage lives only while the proxy is on.
func (self *hotspotProxyDevices) setEnabled(enabled bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.enabled == enabled {
			return
		}
		self.enabled = enabled
		now := self.settings.now()
		if enabled {
			self.openRejoinWindowWithLock(now)
		} else {
			for _, device := range self.sortedDevicesWithLock() {
				self.leaveWithLock(device, sdk.HotspotProxyDeviceLeftStopped, now)
			}
			self.leftBytesUp = 0
			self.leftBytesDown = 0
			self.changed = true
		}
	}()
	self.wakeRun()
}

// The next join of each joined address, within the rejoin window from now, is
// a rejoin. Must be called with stateLock.
func (self *hotspotProxyDevices) openRejoinWindowWithLock(now time.Time) {
	self.expireRejoinWindowWithLock(now)
	if self.settings.rejoinWindow <= 0 {
		return
	}
	for address := range self.joinedAddresses {
		self.rejoinAddresses[address] = true
	}
	self.rejoinUntil = now.Add(self.settings.rejoinWindow)
}

// Ends a rejoin window that is over. Its addresses that did not join again in
// it are no longer joined, so their next join is new, and so is a new device's
// that gets one of their addresses. Must be called with stateLock.
func (self *hotspotProxyDevices) expireRejoinWindowWithLock(now time.Time) {
	if self.rejoinUntil.IsZero() || !now.After(self.rejoinUntil) {
		return
	}
	for address := range self.rejoinAddresses {
		if device, ok := self.devices[address]; ok && device.joined {
			continue
		}
		if self.joinedAddresses[address] {
			delete(self.joinedAddresses, address)
			self.joinedAddressesChanged = true
		}
	}
	clear(self.rejoinAddresses)
	self.rejoinUntil = time.Time{}
}

// Every joined device leaves with HotspotProxyDeviceLeftStopped, as new
// credentials closed their connections: each joins again at its first request
// with the new ones, a rejoin within the rejoin window. The usage since the
// proxy was turned on stays.
func (self *hotspotProxyDevices) leaveAll() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		now := self.settings.now()
		for _, device := range self.sortedDevicesWithLock() {
			self.leaveWithLock(device, sdk.HotspotProxyDeviceLeftStopped, now)
		}
		self.openRejoinWindowWithLock(now)
	}()
	self.wakeRun()
}

// Admits a connection from the address, as the screen accepts it and before
// the proxy reads a byte: refused while the proxy is off, from a blocked
// address, and from a new address past the device limit. An admitted
// connection counts into its device and is closed by a disconnect of it.
func (self *hotspotProxyDevices) admit(address netip.Addr, conn *hotspotProxyConn) bool {
	created := false
	admitted := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.enabled {
			return false
		}
		if _, blocked := self.blocked[address]; blocked {
			return false
		}
		now := self.settings.now()
		device, ok := self.devices[address]
		if !ok {
			if 0 < self.settings.maxDeviceCount && self.settings.maxDeviceCount <= len(self.devices) {
				return false
			}
			if len(self.devices) == 0 {
				// sampling starts with the first device
				self.lastSampleTime = now
			}
			self.nextSequence += 1
			device = &hotspotProxyDevice{
				address:       address,
				sequence:      self.nextSequence,
				firstSeenTime: now,
				conns:         map[*hotspotProxyConn]bool{},
			}
			self.devices[address] = device
			created = true
		}
		device.conns[conn] = true
		device.lastActiveTime = now
		conn.device = device
		if device.joined {
			// its connection count; told with the next sample
			self.changed = true
		}
		return true
	}()
	if created {
		// sampling starts
		self.wakeRun()
	}
	return admitted
}

// Forgets a closed connection of a device. The proxy closes each connection
// once (hotspotProxyConn).
func (self *hotspotProxyDevices) release(conn *hotspotProxyConn) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	device := conn.device
	if device == nil {
		return
	}
	if _, ok := device.conns[conn]; !ok {
		return
	}
	delete(device.conns, conn)
	device.lastActiveTime = self.settings.now()
	if device.joined {
		// its connection count; told with the next sample
		self.changed = true
	}
}

// The device at the address signed in with the credentials: it joins, if it
// has not since it was first seen. Its host name is read as it joins, from
// the hotspot's dhcp leases, where the system has them.
func (self *hotspotProxyDevices) signedIn(address netip.Addr) {
	// the common case, a device that joined, reads no leases
	joining := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		device, ok := self.devices[address]
		return ok && !device.joined
	}()
	if !joining {
		return
	}
	hostName := ""
	if self.settings.hostNames != nil {
		hostName = self.settings.hostNames()[address]
	}
	joined := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		device, ok := self.devices[address]
		if !ok || device.joined {
			return false
		}
		now := self.settings.now()
		device.joined = true
		device.hostName = hostName
		// joined when the proxy last stopped or made new credentials, and
		// back within the window
		self.expireRejoinWindowWithLock(now)
		rejoin := self.rejoinAddresses[address]
		delete(self.rejoinAddresses, address)
		if !self.joinedAddresses[address] {
			self.joinedAddresses[address] = true
			self.joinedAddressesChanged = true
		}
		joinedDevice := self.deviceWithLock(device)
		self.pendingEvents = append(self.pendingEvents, &sdk.HotspotProxyDeviceEvent{
			EventType:       sdk.HotspotProxyDeviceEventJoined,
			Device:          joinedDevice,
			Notify:          self.notifyOnJoin && !rejoin,
			Rejoin:          rejoin,
			Link:            sdk.HotspotProxyDeviceLink(joinedDevice.DeviceId),
			NotificationTag: sdk.HotspotProxyDeviceNotificationTag(joinedDevice.DeviceId),
			Time:            now.UnixMilli(),
		})
		self.trimPendingEventsWithLock()
		self.changed = true
		return true
	}()
	if joined {
		self.wakeRun()
	}
}

// Counts a SOCKS UDP flow into the device at the address: its datagrams to
// the destination are bytes up, and the replies bytes down. The flow's
// association ends with the device's SOCKS connection, so a disconnect of
// the device ends it too.
func (self *hotspotProxyDevices) countFlow(address netip.Addr, conn net.Conn) net.Conn {
	device := func() *hotspotProxyDevice {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.devices[address]
	}()
	if device == nil {
		return conn
	}
	return &hotspotProxyFlowConn{
		Conn:   conn,
		device: device,
	}
}

// Removes the device, and if it joined, adds its usage to the session's and
// tells that it left. Its connections stay open; a disconnect closes them.
// Must be called with stateLock.
func (self *hotspotProxyDevices) leaveWithLock(device *hotspotProxyDevice, reason string, now time.Time) {
	if self.devices[device.address] != device {
		return
	}
	delete(self.devices, device.address)
	if !device.joined {
		return
	}
	if reason != sdk.HotspotProxyDeviceLeftStopped && self.joinedAddresses[device.address] {
		// it left on its own or was disconnected: its next join is new. A stop
		// keeps it, so its next join after the stop is a rejoin
		delete(self.joinedAddresses, device.address)
		self.joinedAddressesChanged = true
	}
	left := self.deviceWithLock(device)
	self.leftBytesUp += left.BytesUp
	self.leftBytesDown += left.BytesDown
	self.pendingEvents = append(self.pendingEvents, &sdk.HotspotProxyDeviceEvent{
		EventType:       sdk.HotspotProxyDeviceEventLeft,
		Reason:          reason,
		Device:          left,
		Link:            sdk.HotspotProxyDeviceLink(left.DeviceId),
		NotificationTag: sdk.HotspotProxyDeviceNotificationTag(left.DeviceId),
		Time:            now.UnixMilli(),
	})
	self.trimPendingEventsWithLock()
	self.changed = true
}

// Keeps the newest maxPendingDeviceEventCount events. Listeners must not
// block, so this bounds only a listener that does. Must be called with
// stateLock.
func (self *hotspotProxyDevices) trimPendingEventsWithLock() {
	maxCount := self.settings.maxPendingDeviceEventCount
	if 0 < maxCount && maxCount < len(self.pendingEvents) {
		self.pendingEvents = slices.Clone(self.pendingEvents[len(self.pendingEvents)-maxCount:])
	}
}

// The devices in the order they were first seen. Must be called with
// stateLock.
func (self *hotspotProxyDevices) sortedDevicesWithLock() []*hotspotProxyDevice {
	devices := slices.Collect(maps.Values(self.devices))
	slices.SortFunc(devices, func(a *hotspotProxyDevice, b *hotspotProxyDevice) int {
		return cmp.Compare(a.sequence, b.sequence)
	})
	return devices
}

// The device as the apps see it, with its live counts. Must be called with
// stateLock.
func (self *hotspotProxyDevices) deviceWithLock(device *hotspotProxyDevice) *sdk.HotspotProxyDevice {
	label := ""
	if deviceLabel, ok := self.labels[device.address]; ok {
		label = deviceLabel.Label
	}
	address := device.address.String()
	return &sdk.HotspotProxyDevice{
		DeviceId:        hotspotProxyDeviceId(device.address),
		DisplayName:     hotspotProxyDisplayName(label, device.hostName, address),
		Label:           label,
		HostName:        device.hostName,
		Address:         address,
		FirstSeenTime:   device.firstSeenTime.UnixMilli(),
		LastActiveTime:  device.lastActiveTime.UnixMilli(),
		BytesUp:         device.bytesUp.Load(),
		BytesDown:       device.bytesDown.Load(),
		RateUp:          device.rateUp,
		RateDown:        device.rateDown,
		ConnectionCount: len(device.conns),
	}
}

// What the apps see: the joined devices in the order they joined, the blocked
// addresses oldest first, the usage since the proxy was turned on and the
// setting. Must be called with stateLock.
func (self *hotspotProxyDevices) devicesWithLock() *sdk.HotspotProxyDevices {
	devices := &sdk.HotspotProxyDevices{
		Connected:      sdk.NewHotspotProxyDeviceList(),
		Blocked:        sdk.NewHotspotProxyBlockedDeviceList(),
		TotalBytesUp:   self.leftBytesUp,
		TotalBytesDown: self.leftBytesDown,
		MaxDeviceCount: max(self.settings.maxDeviceCount, 0),
		NotifyOnJoin:   self.notifyOnJoin,
	}
	for _, device := range self.sortedDevicesWithLock() {
		if !device.joined {
			continue
		}
		connected := self.deviceWithLock(device)
		devices.Connected.Add(connected)
		devices.TotalBytesUp += connected.BytesUp
		devices.TotalBytesDown += connected.BytesDown
		devices.TotalRateUp += connected.RateUp
		devices.TotalRateDown += connected.RateDown
	}
	for _, blockedDevice := range self.sortedBlockedWithLock() {
		label := ""
		if deviceLabel, ok := self.labels[netip.MustParseAddr(blockedDevice.Address)]; ok {
			label = deviceLabel.Label
		}
		blockedDeviceCopy := *blockedDevice
		blockedDeviceCopy.Label = label
		blockedDeviceCopy.DisplayName = hotspotProxyDisplayName(label, blockedDevice.HostName, blockedDevice.Address)
		devices.Blocked.Add(&blockedDeviceCopy)
	}
	return devices
}

// The blocked addresses, oldest block first. Must be called with stateLock.
func (self *hotspotProxyDevices) sortedBlockedWithLock() []*sdk.HotspotProxyBlockedDevice {
	blocked := slices.Collect(maps.Values(self.blocked))
	slices.SortFunc(blocked, func(a *sdk.HotspotProxyBlockedDevice, b *sdk.HotspotProxyBlockedDevice) int {
		if c := cmp.Compare(a.BlockTime, b.BlockTime); c != 0 {
			return c
		}
		return netip.MustParseAddr(a.Address).Compare(netip.MustParseAddr(b.Address))
	})
	return blocked
}

// The document the store keeps: the setting, the labels and the blocked
// addresses, each in a stable order. Must be called with stateLock.
func (self *hotspotProxyDevices) preferencesWithLock() *sdk.HotspotProxyDevicePreferences {
	preferences := sdk.NewHotspotProxyDevicePreferences()
	preferences.NotifyOnJoin = self.notifyOnJoin
	labels := slices.Collect(maps.Values(self.labels))
	slices.SortFunc(labels, func(a *sdk.HotspotProxyDeviceLabel, b *sdk.HotspotProxyDeviceLabel) int {
		return netip.MustParseAddr(a.Address).Compare(netip.MustParseAddr(b.Address))
	})
	for _, label := range labels {
		labelCopy := *label
		preferences.Labels.Add(&labelCopy)
	}
	for _, blockedDevice := range self.sortedBlockedWithLock() {
		preferences.Blocked.Add(&sdk.HotspotProxyBlockedDevice{
			DeviceId:  blockedDevice.DeviceId,
			HostName:  blockedDevice.HostName,
			Address:   blockedDevice.Address,
			BlockTime: blockedDevice.BlockTime,
		})
	}
	joinedAddresses := slices.Collect(maps.Keys(self.joinedAddresses))
	slices.SortFunc(joinedAddresses, netip.Addr.Compare)
	for _, address := range joinedAddresses {
		preferences.JoinedAddresses.Add(address.String())
	}
	return preferences
}

// Stores the joined addresses when they changed since they were stored. Run
// by the devices' goroutine, so a join's store write never holds up the
// request that joined.
func (self *hotspotProxyDevices) storeJoinedAddresses() {
	self.operationLock.Lock()
	defer self.operationLock.Unlock()
	preferences := func() *sdk.HotspotProxyDevicePreferences {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.joinedAddressesChanged {
			return nil
		}
		self.joinedAddressesChanged = false
		return self.preferencesWithLock()
	}()
	if preferences != nil {
		self.storePreferencesWithLock(preferences)
	}
}

// A copy of what the apps see.
func (self *hotspotProxyDevices) getDevices() *sdk.HotspotProxyDevices {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.devicesWithLock()
}

// Writes the owner's change. A failed write is logged, and the change still
// applies while the proxy runs. Called with operationLock, so the writes land
// in the order of the changes.
func (self *hotspotProxyDevices) storePreferencesWithLock(preferences *sdk.HotspotProxyDevicePreferences) {
	if err := self.store.SetHotspotProxyDevicePreferences(preferences); err != nil {
		self.log.Warningf("[hotspot-proxy] the device settings could not be stored: %v", err)
	}
}

// Makes one change of the owner's: `change` runs with stateLock and returns
// whether anything changed; the document is then stored and the listeners
// told. Dropped once the proxy has closed.
func (self *hotspotProxyDevices) ownerChange(change func(now time.Time) bool) {
	if self.ctx.Err() != nil {
		return
	}
	self.operationLock.Lock()
	defer self.operationLock.Unlock()
	preferences := func() *sdk.HotspotProxyDevicePreferences {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !change(self.settings.now()) {
			return nil
		}
		self.changed = true
		return self.preferencesWithLock()
	}()
	if preferences == nil {
		return
	}
	self.storePreferencesWithLock(preferences)
	self.wakeRun()
}

// Closes every connection of the device at once and blocks its address
// until allow: a later connection from it is closed as it is accepted. The
// device leaves with HotspotProxyDeviceLeftDisconnected. An address that is
// not connected is blocked too.
func (self *hotspotProxyDevices) disconnect(deviceId string) {
	address, ok := parseHotspotProxyDeviceAddress(deviceId)
	if !ok {
		self.log.Infof("[hotspot-proxy] disconnect of a device that is no address dropped")
		return
	}
	var conns []*hotspotProxyConn
	self.ownerChange(func(now time.Time) bool {
		hostName := ""
		if device, ok := self.devices[address]; ok {
			hostName = device.hostName
			conns = slices.Collect(maps.Keys(device.conns))
			self.leaveWithLock(device, sdk.HotspotProxyDeviceLeftDisconnected, now)
		}
		if blockedDevice, ok := self.blocked[address]; ok {
			if hostName != "" {
				blockedDevice.HostName = hostName
			}
			return true
		}
		self.blocked[address] = &sdk.HotspotProxyBlockedDevice{
			DeviceId:  hotspotProxyDeviceId(address),
			HostName:  hostName,
			Address:   address.String(),
			BlockTime: now.UnixMilli(),
		}
		// the oldest blocks go past the limit
		if maxCount := self.settings.maxBlockedDeviceCount; 0 < maxCount {
			for _, blockedDevice := range self.sortedBlockedWithLock() {
				if len(self.blocked) <= maxCount {
					break
				}
				delete(self.blocked, netip.MustParseAddr(blockedDevice.Address))
			}
		}
		return true
	})
	// outside the locks: each close forgets the connection (release)
	for _, conn := range conns {
		conn.Close()
	}
}

// Lets a blocked address connect again.
func (self *hotspotProxyDevices) allow(deviceId string) {
	address, ok := parseHotspotProxyDeviceAddress(deviceId)
	if !ok {
		return
	}
	self.ownerChange(func(now time.Time) bool {
		if _, ok := self.blocked[address]; !ok {
			return false
		}
		delete(self.blocked, address)
		return true
	})
}

// Names the device at the address, trimmed and cut to maxDeviceLabelLength
// characters. An empty label removes the name.
func (self *hotspotProxyDevices) setLabel(deviceId string, label string) {
	address, ok := parseHotspotProxyDeviceAddress(deviceId)
	if !ok {
		return
	}
	label = strings.TrimSpace(label)
	if maxLength := self.settings.maxDeviceLabelLength; 0 < maxLength && maxLength < utf8.RuneCountInString(label) {
		label = strings.TrimSpace(string([]rune(label)[:maxLength]))
	}
	self.ownerChange(func(now time.Time) bool {
		previous, ok := self.labels[address]
		if label == "" {
			if !ok {
				return false
			}
			delete(self.labels, address)
			return true
		}
		if ok && previous.Label == label {
			return false
		}
		self.labels[address] = &sdk.HotspotProxyDeviceLabel{
			Address:    address.String(),
			Label:      label,
			UpdateTime: now.UnixMilli(),
		}
		// the least recently set labels go past the limit
		if maxCount := self.settings.maxDeviceLabelCount; 0 < maxCount && maxCount < len(self.labels) {
			labels := slices.Collect(maps.Values(self.labels))
			slices.SortFunc(labels, func(a *sdk.HotspotProxyDeviceLabel, b *sdk.HotspotProxyDeviceLabel) int {
				return cmp.Compare(a.UpdateTime, b.UpdateTime)
			})
			for _, oldLabel := range labels[:len(labels)-maxCount] {
				delete(self.labels, netip.MustParseAddr(oldLabel.Address))
			}
		}
		return true
	})
}

func (self *hotspotProxyDevices) setNotifyOnJoin(notifyOnJoin bool) {
	self.ownerChange(func(now time.Time) bool {
		if self.notifyOnJoin == notifyOnJoin {
			return false
		}
		self.notifyOnJoin = notifyOnJoin
		return true
	})
}

func (self *hotspotProxyDevices) addDevicesChangeListener(listener sdk.HotspotProxyDevicesChangeListener) sdk.Sub {
	callbackId := self.devicesChangeListeners.Add(listener)
	return &hotspotProxySub{
		close: func() {
			self.devicesChangeListeners.Remove(callbackId)
		},
	}
}

func (self *hotspotProxyDevices) addDeviceEventListener(listener sdk.HotspotProxyDeviceEventListener) sdk.Sub {
	callbackId := self.deviceEventListeners.Add(listener)
	return &hotspotProxySub{
		close: func() {
			self.deviceEventListeners.Remove(callbackId)
		},
	}
}

// Asks run to tell, and to sample while there are devices. Never blocks: a
// wake already asked for covers this one.
func (self *hotspotProxyDevices) wakeRun() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Samples about once a second while there are devices, and tells the
// listeners and stores the joined addresses after each wake and sample. When
// ctx ends, every joined device leaves with HotspotProxyDeviceLeftStopped,
// and the listeners hear it.
func (self *hotspotProxyDevices) run() {
	defer close(self.runDone)
	// nil while no sample is due
	var sampleDue <-chan time.Time
	for {
		if sampleDue == nil && self.hasDevices() {
			sampleDue = self.settings.deviceSampleAfter(self.settings.deviceSampleInterval)
		}
		select {
		case <-self.ctx.Done():
			self.setEnabled(false)
			self.tell()
			self.storeJoinedAddresses()
			return
		case <-self.wake:
		case <-sampleDue:
			sampleDue = nil
			self.sample()
		}
		self.tell()
		self.storeJoinedAddresses()
	}
}

func (self *hotspotProxyDevices) hasDevices() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return 0 < len(self.devices)
}

// Reads each device's counters for its rate and activity, forgets a device
// that never signed in once its connections closed, lets a joined device with
// no open connection leave once it has been idle for the idle timeout, and
// ends a rejoin window that is over.
func (self *hotspotProxyDevices) sample() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	now := self.settings.now()
	self.expireRejoinWindowWithLock(now)
	elapsed := now.Sub(self.lastSampleTime)
	// a sample with no time since the last one measures no rate; its bytes
	// count in the next
	measured := 0 < elapsed
	if measured {
		self.lastSampleTime = now
	}
	for _, device := range self.sortedDevicesWithLock() {
		bytesUp := device.bytesUp.Load()
		bytesDown := device.bytesDown.Load()
		if bytesUp != device.seenBytesUp || bytesDown != device.seenBytesDown {
			device.seenBytesUp = bytesUp
			device.seenBytesDown = bytesDown
			device.lastActiveTime = now
			if device.joined {
				self.changed = true
			}
		}
		if measured {
			deltaUp := bytesUp - device.sampledBytesUp
			deltaDown := bytesDown - device.sampledBytesDown
			device.sampledBytesUp = bytesUp
			device.sampledBytesDown = bytesDown
			// in floating point: a sample after a long stall would overflow
			// bytes times nanoseconds
			rateUp := int64(float64(deltaUp) / elapsed.Seconds())
			rateDown := int64(float64(deltaDown) / elapsed.Seconds())
			if rateUp != device.rateUp || rateDown != device.rateDown {
				device.rateUp = rateUp
				device.rateDown = rateDown
				if device.joined {
					self.changed = true
				}
			}
		}
		if len(device.conns) == 0 {
			if !device.joined || self.settings.deviceIdleTimeout <= now.Sub(device.lastActiveTime) {
				self.leaveWithLock(device, sdk.HotspotProxyDeviceLeftIdle, now)
			}
		}
	}
}

// Tells the events not yet told, in order, then the devices if they changed.
// Each listener gets its own copy.
func (self *hotspotProxyDevices) tell() {
	self.tellLock.Lock()
	defer self.tellLock.Unlock()
	eventListeners := self.deviceEventListeners.Get()
	devicesListeners := self.devicesChangeListeners.Get()
	events, listenerDevices := func() ([]*sdk.HotspotProxyDeviceEvent, []*sdk.HotspotProxyDevices) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		events := self.pendingEvents
		self.pendingEvents = nil
		var listenerDevices []*sdk.HotspotProxyDevices
		if self.changed {
			self.changed = false
			for range devicesListeners {
				listenerDevices = append(listenerDevices, self.devicesWithLock())
			}
		}
		return events, listenerDevices
	}()
	for _, event := range events {
		for _, listener := range eventListeners {
			eventCopy := copyHotspotProxyDeviceEvent(event)
			connect.HandleError(func() {
				listener.HotspotProxyDeviceEvent(eventCopy)
			})
		}
	}
	for i, devices := range listenerDevices {
		listener := devicesListeners[i]
		connect.HandleError(func() {
			listener.HotspotProxyDevicesChanged(devices)
		})
	}
}

func copyHotspotProxyDeviceEvent(event *sdk.HotspotProxyDeviceEvent) *sdk.HotspotProxyDeviceEvent {
	eventCopy := *event
	if event.Device != nil {
		deviceCopy := *event.Device
		eventCopy.Device = &deviceCopy
	}
	return &eventCopy
}

// A SOCKS UDP flow's tunnel connection, counted into its device: what the
// flow writes to the destination is the device's bytes up, and what it reads
// back its bytes down.
type hotspotProxyFlowConn struct {
	net.Conn
	device *hotspotProxyDevice
}

func (self *hotspotProxyFlowConn) Read(b []byte) (int, error) {
	n, err := self.Conn.Read(b)
	if 0 < n {
		self.device.bytesDown.Add(int64(n))
	}
	return n, err
}

func (self *hotspotProxyFlowConn) Write(b []byte) (int, error) {
	n, err := self.Conn.Write(b)
	if 0 < n {
		self.device.bytesUp.Add(int64(n))
	}
	return n, err
}
