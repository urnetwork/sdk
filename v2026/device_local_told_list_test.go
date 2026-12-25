package sdk

import (
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// Counts the events of the provider identities and locations.
type testingToldCounter struct {
	count atomic.Int64
}

func (self *testingToldCounter) ConnectedProviderLocationsChanged() {
	self.count.Add(1)
}

func (self *testingToldCounter) ProviderIdentitiesChanged() {
	self.count.Add(1)
}

func (self *testingToldCounter) NetworkPeersChanged(networkPeers *NetworkPeers) {
	self.count.Add(1)
}

func (self *testingToldCounter) requireCount(t *testing.T, count int64, after string) {
	t.Helper()
	if told := self.count.Load(); told != count {
		t.Fatalf("told %d times after %s, want %d", told, after, count)
	}
}

// A window tries many candidates, and each one's evaluation, failure and drop
// is an event of its monitor. The listeners of the connected providers, each of
// which reads the whole list, hear only of the events that change it.
func TestDeviceLocalTellsOnlyChangedProviderLocations(t *testing.T) {
	device := newTestingBlockActionWindowPair(t).device
	now := time.Now()
	monitor := newTestingGridWindowMonitor()
	// the monitor of the device while it has no destination
	func() {
		device.windowMonitorCacheLock.Lock()
		defer device.windowMonitorCacheLock.Unlock()
		device.windowMonitorCache = monitor
		device.windowMonitorCacheClient = nil
	}()
	retain := func(providerEvents ...*connect.ProviderEvent) {
		retained := map[connect.Id]*connect.ProviderEvent{}
		for _, providerEvent := range providerEvents {
			retained[providerEvent.ClientId] = providerEvent
		}
		monitor.setRetained(retained)
	}
	counter := &testingToldCounter{}
	sub := device.AddConnectedProviderLocationChangeListener(counter)
	defer sub.Close()

	provider1 := testingProviderEvent(connect.NewId(), connect.ProviderStateAdded, now.Add(-2*time.Minute))
	provider2 := testingProviderEvent(connect.NewId(), connect.ProviderStateAdded, now)
	retain(provider1)
	device.connectedProviderLocationsChanged()
	counter.requireCount(t, 1, "the first event")

	// each candidate enters evaluation and leaves the window
	for range 20 {
		retain(provider1, testingProviderEvent(connect.NewId(), connect.ProviderStateInEvaluation, now))
		device.connectedProviderLocationsChanged()
		retain(provider1)
		device.connectedProviderLocationsChanged()
	}
	counter.requireCount(t, 1, "20 candidates that joined nothing")

	// every change of the list is told: one more, its extender, one fewer, and
	// the same provider back
	retain(provider1, provider2)
	device.connectedProviderLocationsChanged()
	counter.requireCount(t, 2, "a provider joined")
	extended2 := *provider2
	extended2.ExtenderIps = []netip.Addr{netip.MustParseAddr("192.0.2.10")}
	retain(provider1, &extended2)
	device.connectedProviderLocationsChanged()
	counter.requireCount(t, 3, "a provider moved to an extender")
	retain(provider1)
	device.connectedProviderLocationsChanged()
	counter.requireCount(t, 4, "a provider left")
	retain(provider1, &extended2)
	device.connectedProviderLocationsChanged()
	counter.requireCount(t, 5, "the provider came back")

	// a reader that saw the list between two events, as it was when no event
	// had announced it yet, hears the next event even though the list is back
	// at the last one told
	retain(provider1)
	if locations := device.GetConnectedProviderLocations(); locations.Len() != 1 {
		t.Fatalf("%d providers listed, want 1", locations.Len())
	}
	retain(provider1, &extended2)
	device.connectedProviderLocationsChanged()
	counter.requireCount(t, 6, "a list that moved and moved back around a read")
}

// Every session that ends and every window client that closes reports that the
// verified peers may have changed, the candidates that proved no identity
// among them. The listeners hear of the first report, which says what there is,
// and not of the ones after it that leave the set as it was.
func TestDeviceLocalTellsOnlyChangedProviderIdentities(t *testing.T) {
	device := newTestingBlockActionWindowPair(t).device
	counter := &testingToldCounter{}
	sub := device.AddProviderIdentityChangeListener(counter)
	defer sub.Close()
	for range 20 {
		device.providerIdentitiesChanged()
	}
	counter.requireCount(t, 1, "20 reports of an unchanged set")

	// the listeners know another set than the device's: the next report is a
	// change
	device.toldProviderIdentities.tell([]*ProviderIdentity{{ClientId: NewId(), PublicKey: []byte{1}}})
	device.providerIdentitiesChanged()
	counter.requireCount(t, 2, "a changed set")
	device.providerIdentitiesChanged()
	counter.requireCount(t, 2, "a report of the same set")
}

// With no listener there is nobody to know the list, so the first event a later
// listener is there for is told whatever the list was before.
func TestToldListForgetsWithoutListeners(t *testing.T) {
	device := newTestingBlockActionWindowPair(t).device
	first := &testingToldCounter{}
	firstSub := device.AddProviderIdentityChangeListener(first)
	device.providerIdentitiesChanged()
	first.requireCount(t, 1, "the first event")
	firstSub.Close()
	device.providerIdentitiesChanged()

	second := &testingToldCounter{}
	secondSub := device.AddProviderIdentityChangeListener(second)
	defer secondSub.Close()
	device.providerIdentitiesChanged()
	second.requireCount(t, 1, "the first event of a later listener")
}

// The platform announces every peer again when the provider's connection to it
// comes back. The listeners hear of an announcement that changes the peers.
func TestDeviceLocalTellsOnlyChangedNetworkPeers(t *testing.T) {
	device := newTestingBlockActionWindowPair(t).device
	counter := &testingToldCounter{}
	sub := device.AddNetworkPeersChangeListener(counter)
	defer sub.Close()
	announce := func(deviceName string, clientIds ...connect.Id) {
		update := &protocol.NetworkPeersUpdate{}
		for _, clientId := range clientIds {
			update.Peers = append(update.Peers, &protocol.NetworkPeer{
				ClientId:     clientId.Bytes(),
				ProvideModes: []protocol.ProvideMode{protocol.ProvideMode_Network},
				DeviceName:   deviceName,
			})
		}
		device.providerClientSnapshot().PeerManager().Receive(
			connect.SourceId(connect.ControlId),
			[]*protocol.Frame{
				connect.RequireToFrameWithDefaultProtocolVersion(&protocol.NetworkPeersReset{}),
				connect.RequireToFrameWithDefaultProtocolVersion(update),
			},
			connect.Peer{ProvideMode: protocol.ProvideMode_Network},
		)
		// the watch's emit at the end of its epoch, which may be first
		device.networkPeersChanged(device.networkPeers())
	}

	peer1 := connect.NewId()
	peer2 := connect.NewId()
	announce("device a", peer1, peer2)
	counter.requireCount(t, 1, "the first announcement")
	for range 20 {
		announce("device a", peer2, peer1)
	}
	counter.requireCount(t, 1, "20 announcements of the same peers")
	announce("device b", peer1, peer2)
	counter.requireCount(t, 2, "a renamed device")
	announce("device b", peer1)
	counter.requireCount(t, 3, "a peer that left")
}

// The extender status is built for its listeners alone. The directory changes up
// to once a second while extenders are dialed, with no panel open most of the
// time.
func TestExtenderStatusBuiltOnlyForListeners(t *testing.T) {
	device := newTestingBlockActionWindowPair(t).device
	if allocations := testing.AllocsPerRun(10, device.networkSpace.extenderStatusChanged); allocations != 0 {
		t.Fatalf("an extender status nobody listens to allocated %.0f objects", allocations)
	}
	if allocations := testing.AllocsPerRun(10, device.extenderProvideStatusChanged); allocations != 0 {
		t.Fatalf("an extender provide status nobody listens to allocated %.0f objects", allocations)
	}
}
