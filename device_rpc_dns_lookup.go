//go:build !sidecar_page

// The dns lookup window over the device rpc (dns_lookup.go). It mirrors like
// the block action window: the local device's window callback is forwarded
// over the reverse rpc, coalesced to the last value, as the full window or,
// to a remote that takes them, as deltas to the window it holds
// (device_rpc_dns_lookup_window.go), and re-emitted to the remote listeners
// as the full window, and the getter answers the last window, which a read in
// the background refreshes (device_remote_getter_read.go). Compatible
// both ways, like the dns resolver status: an app attached to a device process
// too old to know the window keeps its rpc session and reads an empty window.
// The window crosses only this local rpc, between the app and its own device
// process (on ios the packet tunnel extension), never the network.
package sdk

import (
	"reflect"

	"github.com/urnetwork/connect"
)

// GetDnsLookups answers the last window the local device, which holds it,
// answered or pushed, else an empty one.
func (self *DeviceRemote) GetDnsLookups() *DnsLookupWindow {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetDnsLookups",
		func(event *DeviceRemoteDnsLookupWindow) func() {
			if event == nil {
				return nil
			}
			window := event.DnsLookupWindow.toDnsLookupWindow()
			if window == nil {
				return nil
			}
			changed := !reflect.DeepEqual(self.lastDnsLookupWindow, window)
			self.lastDnsLookupWindow = window
			if !changed {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.dnsLookupWindowChangeListeners,
				self.dnsLookupsWithLock,
				DnsLookupWindowChangeListener.DnsLookupWindowChanged,
			)
		},
		nil,
	)
	return self.dnsLookupsWithLock()
}

// What GetDnsLookups answers: the last window read or pushed, else an empty
// one. A window and its lookups are never changed, so it is shared. Must be
// called with stateLock.
func (self *DeviceRemote) dnsLookupsWithLock() *DnsLookupWindow {
	if self.lastDnsLookupWindow != nil {
		return self.lastDnsLookupWindow
	}
	return &DnsLookupWindow{DnsLookups: NewDnsLookupList()}
}

func (self *DeviceRemote) AddDnsLookupWindowChangeListener(listener DnsLookupWindowChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.dnsLookupWindowChangeListeners,
		"DeviceLocalRpc.AddDnsLookupWindowChangeListener",
		"DeviceLocalRpc.RemoveDnsLookupWindowChangeListener",
	)
}

// The pushed window refreshes the cached last value, so the getter called
// right after a disconnect still answers it. The listeners share the window;
// a window and its lookups are never changed.
func (self *DeviceRemote) dnsLookupWindowChanged(window *DnsLookupWindow) {
	if window == nil {
		window = &DnsLookupWindow{DnsLookups: NewDnsLookupList()}
	}
	listeners := func() []DnsLookupWindowChangeListener {
		defer self.lockCommand()()
		self.lastDnsLookupWindow = window
		return listenerList(self.dnsLookupWindowChangeListeners)
	}()
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.DnsLookupWindowChanged(window)
		})
	}
}

// GetDnsLookups answers the device's dns lookup window.
func (self *DeviceLocalRpc) GetDnsLookups(_ RpcNoArg, window **DeviceRemoteDnsLookupWindow) error {
	*window = &DeviceRemoteDnsLookupWindow{
		DnsLookupWindow: newDnsLookupWindowRpc(self.deviceLocal.GetDnsLookups()),
	}
	return nil
}

// AddDnsLookupWindowChangeListener forwards the device's dns lookup window to
// the remote listener listenerId.
func (self *DeviceLocalRpc) AddDnsLookupWindowChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addDnsLookupWindowChangeListenerWithLock(listenerId)
	return nil
}

// addDnsLookupWindowChangeListenerWithLock subscribes to the device once, for
// the first remote listener.
func (self *DeviceLocalRpc) addDnsLookupWindowChangeListenerWithLock(listenerId connect.Id) {
	self.dnsLookupWindowChangeListenerIds[listenerId] = true
	if self.dnsLookupWindowChangeListenerSub == nil {
		self.dnsLookupWindowChangeListenerSub = self.deviceLocal.AddDnsLookupWindowChangeListener(self)
	}
}

// RemoveDnsLookupWindowChangeListener stops forwarding to the remote listener
// listenerId.
func (self *DeviceLocalRpc) RemoveDnsLookupWindowChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeDnsLookupWindowChangeListenerWithLock(listenerId)
	return nil
}

// removeDnsLookupWindowChangeListenerWithLock unsubscribes from the device with
// the last remote listener, so no window crosses the rpc while no screen
// watches.
func (self *DeviceLocalRpc) removeDnsLookupWindowChangeListenerWithLock(listenerId connect.Id) {
	delete(self.dnsLookupWindowChangeListenerIds, listenerId)
	if len(self.dnsLookupWindowChangeListenerIds) == 0 && self.dnsLookupWindowChangeListenerSub != nil {
		self.dnsLookupWindowChangeListenerSub.Close()
		self.dnsLookupWindowChangeListenerSub = nil
	}
}

// DnsLookupWindowChanged is the device's DnsLookupWindowChangeListener.
func (self *DeviceLocalRpc) DnsLookupWindowChanged(window *DnsLookupWindow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.dnsLookupWindowChangedWithLock(window)
}

// dnsLookupWindowChangedWithLock enqueues an async, coalescing reverse
// notification (see sendLoop). The payload is the full window, so last-value
// coalescing is safe. To a remote that takes deltas, sendLoop sends what
// changed since the window the remote last took instead
// (sendDnsLookupWindow), which coalescing to the last window keeps right.
func (self *DeviceLocalRpc) dnsLookupWindowChangedWithLock(window *DnsLookupWindow) {
	if self.dnsLookupWindowDeltas {
		self.enqueueReverse("DeviceRemoteRpc.DnsLookupWindowChanged", func() {
			self.sendDnsLookupWindow(window)
		})
		return
	}
	event := &DeviceRemoteDnsLookupWindow{
		DnsLookupWindow: newDnsLookupWindowRpc(window),
	}
	self.reverseNotify("DeviceRemoteRpc.DnsLookupWindowChanged", event)
}

// DnsLookupWindowChanged re-emits a window the device process pushed, and
// keeps it for the deltas that follow it.
func (self *DeviceRemoteRpc) DnsLookupWindowChanged(event *DeviceRemoteDnsLookupWindow, _ RpcVoid) error {
	self.tookDnsLookupWindow(event)
	self.dispatch(func() {
		var window *DnsLookupWindow
		if event != nil {
			window = event.DnsLookupWindow.toDnsLookupWindow()
		}
		self.deviceRemote.dnsLookupWindowChanged(window)
	})
	return nil
}

//gomobile:noexport
type DeviceRemoteDnsLookupWindow struct {
	DnsLookupWindow *DnsLookupWindowRpc
	// numbers the window for the deltas that follow it on this connection
	// (DeviceRemoteDnsLookupWindowDelta.BaseSequence); 0 from a device that
	// sends no deltas, and from the getter
	Sequence uint64
}

//gomobile:noexport
type DnsLookupWindowRpc struct {
	DnsLookups []*DnsLookupRpc
}

//gomobile:noexport
type DnsLookupRpc struct {
	DnsLookupId     connect.Id
	Time            int64
	Name            string
	Type            string
	Result          string
	Rcode           string
	Addrs           []string
	AnswerCount     int
	Source          string
	PresetId        string
	Server          string
	Cached          bool
	Stale           bool
	Blocked         bool
	BlockedByPreset bool
	LatencyMillis   int64
}

func newDnsLookupWindowRpc(window *DnsLookupWindow) *DnsLookupWindowRpc {
	if window == nil {
		return nil
	}
	windowRpc := &DnsLookupWindowRpc{}
	if window.DnsLookups != nil {
		windowRpc.DnsLookups = make([]*DnsLookupRpc, 0, window.DnsLookups.Len())
		for _, lookup := range window.DnsLookups.values {
			if lookup == nil {
				continue
			}
			windowRpc.DnsLookups = append(windowRpc.DnsLookups, newDnsLookupRpc(lookup))
		}
	}
	return windowRpc
}

func newDnsLookupRpc(lookup *DnsLookup) *DnsLookupRpc {
	lookupRpc := &DnsLookupRpc{
		Time:            lookup.Time,
		Name:            lookup.Name,
		Type:            lookup.Type,
		Result:          lookup.Result,
		Rcode:           lookup.Rcode,
		Addrs:           stringsFromStringList(lookup.Addrs),
		AnswerCount:     lookup.AnswerCount,
		Source:          lookup.Source,
		PresetId:        lookup.PresetId,
		Server:          lookup.Server,
		Cached:          lookup.Cached,
		Stale:           lookup.Stale,
		Blocked:         lookup.Blocked,
		BlockedByPreset: lookup.BlockedByPreset,
		LatencyMillis:   lookup.LatencyMillis,
	}
	if lookup.DnsLookupId != nil {
		lookupRpc.DnsLookupId = lookup.DnsLookupId.toConnectId()
	}
	return lookupRpc
}

func (self *DnsLookupWindowRpc) toDnsLookupWindow() *DnsLookupWindow {
	if self == nil {
		return nil
	}
	lookups := NewDnsLookupList()
	lookups.values = make([]*DnsLookup, 0, len(self.DnsLookups))
	for _, lookupRpc := range self.DnsLookups {
		if lookupRpc == nil {
			continue
		}
		lookups.values = append(lookups.values, &DnsLookup{
			DnsLookupId:     newId(lookupRpc.DnsLookupId),
			Time:            lookupRpc.Time,
			Name:            lookupRpc.Name,
			Type:            lookupRpc.Type,
			Result:          lookupRpc.Result,
			Rcode:           lookupRpc.Rcode,
			Addrs:           stringListFromStrings(lookupRpc.Addrs),
			AnswerCount:     lookupRpc.AnswerCount,
			Source:          lookupRpc.Source,
			PresetId:        lookupRpc.PresetId,
			Server:          lookupRpc.Server,
			Cached:          lookupRpc.Cached,
			Stale:           lookupRpc.Stale,
			Blocked:         lookupRpc.Blocked,
			BlockedByPreset: lookupRpc.BlockedByPreset,
			LatencyMillis:   lookupRpc.LatencyMillis,
		})
	}
	return &DnsLookupWindow{
		DnsLookups: lookups,
	}
}
