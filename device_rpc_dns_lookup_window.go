//go:build !sidecar_page

// The dns lookup window over the device rpc as deltas, as the block action
// window crosses it (device_rpc_block_action_window.go). The device's window
// changes at each lookup epoch (at most one a second while apps resolve): the
// epoch's lookups enter at the newest end, and the ones past the window's age
// or count leave at the oldest end. A lookup never changes once it is in the
// window, and each has its own id. Sending the whole window each epoch cost
// the device process (on ios the packet tunnel extension) the window's rpc
// copy and its encoding, about 256 lookups, for one new lookup.
//
// A remote that says it takes deltas (DeviceRemoteSyncRequest
// .DnsLookupWindowDeltas) is sent, after the whole window once, only what
// changed since the window it last took: how many of its oldest lookups left,
// and the lookups that entered (DeviceRemoteDnsLookupWindowDelta). The remote
// applies them to the window it holds and gives its listeners the whole
// window, as before, so what the screens see is unchanged. A window that
// changed in any other way (a lookup handed over late that aged out behind a
// newer one), or whose lookups lack ids, is sent whole; a window that did not
// change is not sent.
//
// Each side keeps its state per connection. The device numbers every window
// it sends (Sequence), and a delta names the window it applies to
// (BaseSequence); a remote that holds another window answers that it did not
// apply the delta, and the device sends the whole window instead. Sends are
// serial on the device's sendLoop and each waits for the remote's answer, so
// the remote takes them in order. A new connection, or a new reverse service
// on one, starts with the whole window.
//
// Compatible both ways: a device that predates deltas ignores the request and
// sends the whole window, numbered 0, which the remote takes as before; a
// remote that predates them never asks, and is sent the whole window as before.
package sdk

import (
	"slices"

	"github.com/urnetwork/connect"
)

// A change to the dns lookup window the remote last took.
//
//gomobile:noexport
type DeviceRemoteDnsLookupWindowDelta struct {
	// the window the delta applies to (DeviceRemoteDnsLookupWindow.Sequence or
	// a previous delta's Sequence)
	BaseSequence uint64
	// numbers the window the delta makes
	Sequence uint64
	// how many of the base window's oldest lookups left the window
	DropCount int
	// the lookups that entered the window, oldest first, after the base
	// window's remaining lookups
	DnsLookups []*DnsLookupRpc
}

// What the remote of a connection last took of the dns lookup window: the
// reverse service it took it on, the sequence that numbers it, and its lookup
// ids, oldest first.
type dnsLookupWindowSent struct {
	service      *rpcClient
	sequence     uint64
	dnsLookupIds []connect.Id
}

// The change from the window the remote took to dnsLookups: dnsLookups is that
// window with its dropCount oldest lookups gone and appended added after the
// rest. ok is false for a window that changed in any other way, or that has a
// lookup without an id.
func (self *dnsLookupWindowSent) delta(dnsLookups []*DnsLookup) (dropCount int, appended []*DnsLookup, ok bool) {
	for _, dnsLookup := range dnsLookups {
		if dnsLookup.DnsLookupId == nil {
			return 0, nil, false
		}
	}
	dropCount = len(self.dnsLookupIds)
	if 0 < len(dnsLookups) {
		firstId := dnsLookups[0].DnsLookupId.toConnectId()
		for i, dnsLookupId := range self.dnsLookupIds {
			if dnsLookupId == firstId {
				dropCount = i
				break
			}
		}
	}
	keptCount := len(self.dnsLookupIds) - dropCount
	if len(dnsLookups) < keptCount {
		return 0, nil, false
	}
	for i := range keptCount {
		if dnsLookups[i].DnsLookupId.toConnectId() != self.dnsLookupIds[dropCount+i] {
			return 0, nil, false
		}
	}
	return dropCount, dnsLookups[keptCount:], true
}

// Takes the delta the remote applied: the ids are kept in place, so a window
// that keeps its size allocates nothing.
func (self *dnsLookupWindowSent) apply(sequence uint64, dropCount int, appended []*DnsLookup) {
	keptCount := copy(self.dnsLookupIds, self.dnsLookupIds[dropCount:])
	self.dnsLookupIds = self.dnsLookupIds[:keptCount]
	for _, dnsLookup := range appended {
		self.dnsLookupIds = append(self.dnsLookupIds, dnsLookup.DnsLookupId.toConnectId())
	}
	self.sequence = sequence
}

// The window's lookups, oldest first, without nils (as newDnsLookupWindowRpc
// sends them). A window and its lookups are never changed once the device
// emits them, so the list is read in place.
func dnsLookupWindowLookups(window *DnsLookupWindow) []*DnsLookup {
	if window == nil || window.DnsLookups == nil {
		return nil
	}
	dnsLookups := window.DnsLookups.values
	if !slices.Contains(dnsLookups, nil) {
		return dnsLookups
	}
	return slices.DeleteFunc(slices.Clone(dnsLookups), func(dnsLookup *DnsLookup) bool {
		return dnsLookup == nil
	})
}

// Sends the window to a remote that takes deltas: what changed since the
// window the remote last took on the live service, else the whole window.
// Runs on sendLoop, which is the only reader and writer of dnsLookupWindowSent
// and dnsLookupWindowSequence.
func (self *DeviceLocalRpc) sendDnsLookupWindow(window *DnsLookupWindow) {
	self.stateLock.Lock()
	service := self.service
	self.stateLock.Unlock()

	if service == nil {
		return
	}

	dnsLookups := dnsLookupWindowLookups(window)
	sent := self.dnsLookupWindowSent
	if sent != nil && sent.service == service {
		if dropCount, appended, ok := sent.delta(dnsLookups); ok {
			if dropCount == 0 && len(appended) == 0 {
				// the remote holds this window
				return
			}
			self.dnsLookupWindowSequence += 1
			delta := &DeviceRemoteDnsLookupWindowDelta{
				BaseSequence: sent.sequence,
				Sequence:     self.dnsLookupWindowSequence,
				DropCount:    dropCount,
				DnsLookups:   make([]*DnsLookupRpc, 0, len(appended)),
			}
			for _, dnsLookup := range appended {
				delta.DnsLookups = append(delta.DnsLookups, newDnsLookupRpc(dnsLookup))
			}
			applied := false
			if !self.reverseCallOn(service, "DeviceRemoteRpc.DnsLookupWindowDeltaChanged", delta, &applied) {
				self.dnsLookupWindowSent = nil
				return
			}
			if applied {
				sent.apply(delta.Sequence, dropCount, appended)
				return
			}
			// the remote holds another window than the one the delta names
		}
	}

	self.dnsLookupWindowSent = nil
	self.dnsLookupWindowSequence += 1
	event := &DeviceRemoteDnsLookupWindow{
		DnsLookupWindow: newDnsLookupWindowRpc(window),
		Sequence:        self.dnsLookupWindowSequence,
	}
	var void RpcVoid
	if !self.reverseCallOn(service, "DeviceRemoteRpc.DnsLookupWindowChanged", event, &void) {
		return
	}
	dnsLookupIds := make([]connect.Id, 0, len(dnsLookups))
	for _, dnsLookup := range dnsLookups {
		if dnsLookup.DnsLookupId == nil {
			// a window whose lookups cannot be told apart is sent whole
			return
		}
		dnsLookupIds = append(dnsLookupIds, dnsLookup.DnsLookupId.toConnectId())
	}
	self.dnsLookupWindowSent = &dnsLookupWindowSent{
		service:      service,
		sequence:     event.Sequence,
		dnsLookupIds: dnsLookupIds,
	}
}

// Keeps the whole window a device that sends deltas sent, for the deltas that
// follow it. A window numbered 0 is from a device that sends none, so nothing
// is kept.
func (self *DeviceRemoteRpc) tookDnsLookupWindow(event *DeviceRemoteDnsLookupWindow) {
	self.dnsLookupWindowLock.Lock()
	defer self.dnsLookupWindowLock.Unlock()
	self.dnsLookupWindow = nil
	self.dnsLookupWindowSequence = 0
	if event == nil || event.Sequence == 0 {
		return
	}
	if event.DnsLookupWindow != nil {
		self.dnsLookupWindow = event.DnsLookupWindow.DnsLookups
	}
	self.dnsLookupWindowSequence = event.Sequence
}

// DnsLookupWindowDeltaChanged applies a change to the window the device last
// sent and re-emits the whole window, as DnsLookupWindowChanged does. applied
// is false, and nothing changes, when the delta is not to the window held; the
// device then sends the whole window.
func (self *DeviceRemoteRpc) DnsLookupWindowDeltaChanged(delta *DeviceRemoteDnsLookupWindowDelta, applied *bool) error {
	self.deviceRemote.log.Infof("[drrpc]DnsLookupWindowDeltaChanged")
	window, ok := self.applyDnsLookupWindowDelta(delta)
	*applied = ok
	if !ok {
		return nil
	}
	self.dispatch(func() {
		self.deviceRemote.dnsLookupWindowChanged(window.toDnsLookupWindow())
	})
	return nil
}

// The window the delta makes, now held. The window held is never changed in
// place, so a window handed out stays as it was.
func (self *DeviceRemoteRpc) applyDnsLookupWindowDelta(delta *DeviceRemoteDnsLookupWindowDelta) (*DnsLookupWindowRpc, bool) {
	self.dnsLookupWindowLock.Lock()
	defer self.dnsLookupWindowLock.Unlock()
	if delta == nil ||
		self.dnsLookupWindowSequence == 0 ||
		delta.BaseSequence != self.dnsLookupWindowSequence ||
		delta.DropCount < 0 ||
		len(self.dnsLookupWindow) < delta.DropCount {
		return nil, false
	}
	kept := self.dnsLookupWindow[delta.DropCount:]
	dnsLookups := make([]*DnsLookupRpc, 0, len(kept)+len(delta.DnsLookups))
	dnsLookups = append(dnsLookups, kept...)
	for _, dnsLookupRpc := range delta.DnsLookups {
		if dnsLookupRpc != nil {
			dnsLookups = append(dnsLookups, dnsLookupRpc)
		}
	}
	self.dnsLookupWindow = dnsLookups
	self.dnsLookupWindowSequence = delta.Sequence
	return &DnsLookupWindowRpc{DnsLookups: dnsLookups}, true
}
