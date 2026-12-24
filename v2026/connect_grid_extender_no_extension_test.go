//go:build !ios_extension

// The tests of connect_grid_extender_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of connect_grid_extender_test.go
// builds there.
package sdk

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A provider reached through an extender carries that address and its color on
// its grid point, in the same order, and a migration that changes the set
// updates the live point rather than leaving a stale ring (K1).
func TestConnectGridPointsCarryExtenderIps(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vc := newTestingConnectViewController(ctx)
	grid := newConnectGridWithDefaults(ctx, vc)
	defer grid.close()
	grid.generation = vc.generation

	monitor := newTestingGridWindowMonitor()
	grid.listenToWindow(monitor)

	throughExtender := connect.NewId()
	migrating := connect.NewId()
	direct := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		throughExtender: {
			ClientId:    throughExtender,
			State:       connect.ProviderStateAdded,
			ExtenderIps: []netip.Addr{netip.MustParseAddr("192.0.2.1")},
		},
		migrating: {
			ClientId: migrating,
			State:    connect.ProviderStateAdded,
			ExtenderIps: []netip.Addr{
				netip.MustParseAddr("192.0.2.1"),
				netip.MustParseAddr("2001:db8::1"),
			},
		},
		direct: {ClientId: direct, State: connect.ProviderStateAdded},
	})

	point := func(clientId connect.Id) *ProviderGridPoint {
		p := grid.GetProviderGridPointByClientId(newId(clientId))
		if p == nil {
			t.Fatalf("missing grid point for %s", clientId)
		}
		return p
	}
	connect.AssertEqual(t, point(throughExtender).ExtenderIps, "192.0.2.1")
	connect.AssertEqual(t, point(throughExtender).ExtenderColorHexes, testExtenderColorHexes["192.0.2.1"])
	// two addresses across a migration, paired by index
	connect.AssertEqual(t, point(migrating).ExtenderIps, "192.0.2.1,2001:db8::1")
	connect.AssertEqual(
		t,
		point(migrating).ExtenderColorHexes,
		testExtenderColorHexes["192.0.2.1"]+","+testExtenderColorHexes["2001:db8::1"],
	)
	// a direct or p2p route carries none, which is the common case
	connect.AssertEqual(t, point(direct).ExtenderIps, "")
	connect.AssertEqual(t, point(direct).ExtenderColorHexes, "")

	// the list copies carry the fields too
	list := grid.GetProviderGridPointList()
	connect.AssertEqual(t, list.Len(), 3)
	for i := range list.Len() {
		p := list.Get(i)
		if p.ClientId.Cmp(newId(migrating)) == 0 {
			connect.AssertEqual(t, p.ExtenderIps, "192.0.2.1,2001:db8::1")
		}
	}

	// the migration completes on the second address, and the dot follows
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		migrating: {
			ClientId:    migrating,
			State:       connect.ProviderStateAdded,
			ExtenderIps: []netip.Addr{netip.MustParseAddr("2001:db8::1")},
		},
	})
	connect.AssertEqual(t, point(migrating).ExtenderIps, "2001:db8::1")
	connect.AssertEqual(t, point(migrating).ExtenderColorHexes, testExtenderColorHexes["2001:db8::1"])

	// the route drops back to direct and the rings go with it
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		migrating: {ClientId: migrating, State: connect.ProviderStateAdded},
	})
	connect.AssertEqual(t, point(migrating).ExtenderIps, "")
	connect.AssertEqual(t, point(migrating).ExtenderColorHexes, "")
}

// Over a local device: DeviceLocal.windowMonitor hands the grid connect's own
// multi client monitor, so a provider event raised there carries the addresses
// onto the dot with no translation in between (K1).
func TestConnectGridExtenderIpsOverALocalDeviceMonitor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vc := newTestingConnectViewController(ctx)
	grid := newConnectGridWithDefaults(ctx, vc)
	defer grid.close()
	grid.generation = vc.generation

	// the exact monitor DeviceLocal.windowMonitor returns for a multi client
	monitor := connect.NewRemoteUserNatMultiClientMonitorWithDefaults()
	grid.listenToWindow(monitor)

	clientId := connect.NewId()
	// subscribe before the event, so the wait below cannot miss the dispatch
	changed := grid.providerGridPointsMonitor.NotifyChannel()
	monitor.AddProviderEventWithExtenderIps(
		clientId,
		connect.ProviderStateAdded,
		connect.NewId(),
		nil,
		connect.IpFamilyV4Only,
		[]netip.Addr{netip.MustParseAddr("192.0.2.1")},
	)
	select {
	case <-changed:
	case <-time.After(30 * time.Second):
		t.Fatal("the provider event never reached the grid")
	}

	point := grid.GetProviderGridPointByClientId(newId(clientId))
	if point == nil {
		t.Fatal("missing grid point")
	}
	connect.AssertEqual(t, point.ExtenderIps, "192.0.2.1")
	connect.AssertEqual(t, point.ExtenderColorHexes, testExtenderColorHexes["192.0.2.1"])

	// a transport that moves to another extender rewrites the live dot
	changed = grid.providerGridPointsMonitor.NotifyChannel()
	if !monitor.SetProviderExtenderIps(clientId, []netip.Addr{netip.MustParseAddr("2001:db8::1")}) {
		t.Fatal("the extender change was not published")
	}
	select {
	case <-changed:
	case <-time.After(30 * time.Second):
		t.Fatal("the extender change never reached the grid")
	}
	point = grid.GetProviderGridPointByClientId(newId(clientId))
	connect.AssertEqual(t, point.ExtenderIps, "2001:db8::1")
	connect.AssertEqual(t, point.ExtenderColorHexes, testExtenderColorHexes["2001:db8::1"])
}

// The same fields over a DeviceRemote. Provider events cross the device rpc
// as `connect.ProviderEvent` itself, so the guard that matters is that the gob
// wire carries `ExtenderIps` (netip.Addr has no exported fields) and that the
// grid a remote device drives reads them identically (K1).
func TestConnectGridExtenderIpsCrossTheDeviceRpc(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clientId := connect.NewId()
	sent := &DeviceRemoteWindowMonitorEvent{
		WindowIds:         map[connect.Id]bool{connect.NewId(): true},
		WindowExpandEvent: &connect.WindowExpandEvent{TargetSize: 1, MinSatisfied: true},
		ProviderEvents: map[connect.Id]*connect.ProviderEvent{
			clientId: {
				ClientId: clientId,
				State:    connect.ProviderStateAdded,
				IpFamily: connect.IpFamilyDualstack,
				ExtenderIps: []netip.Addr{
					netip.MustParseAddr("192.0.2.1"),
					netip.MustParseAddr("2001:db8::1"),
				},
			},
		},
		Reset: true,
	}
	received := gobRoundTrip(t, sent)
	wired := received.ProviderEvents[clientId]
	if wired == nil {
		t.Fatal("the provider event did not cross the rpc")
	}
	if len(wired.ExtenderIps) != 2 {
		t.Fatalf("extender ips = %v, expected two", wired.ExtenderIps)
	}

	// the decoded event is delivered the way the reverse rpc delivers it: to
	// the window monitors this remote holds, and out to the grid listening on
	// one of them
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	vc := newTestingConnectViewController(ctx)
	grid := newConnectGridWithDefaults(ctx, vc)
	defer grid.close()
	grid.generation = vc.generation

	windowMonitor := deviceRemote.windowMonitor()
	remoteWindowMonitor, ok := windowMonitor.(*deviceRemoteWindowMonitor)
	if !ok {
		t.Fatalf("window monitor = %T, expected the remote one", windowMonitor)
	}
	grid.listenToWindow(windowMonitor)
	deviceRemote.windowMonitorEvent(
		map[connect.Id]bool{remoteWindowMonitor.windowId: true},
		received.WindowExpandEvent,
		received.ProviderEvents,
		received.Reset,
	)

	point := grid.GetProviderGridPointByClientId(newId(clientId))
	if point == nil {
		t.Fatal("missing grid point after the rpc mirror")
	}
	connect.AssertEqual(t, point.ExtenderIps, "192.0.2.1,2001:db8::1")
	connect.AssertEqual(
		t,
		point.ExtenderColorHexes,
		testExtenderColorHexes["192.0.2.1"]+","+testExtenderColorHexes["2001:db8::1"],
	)
	// the family still crosses beside it
	connect.AssertEqual(t, point.IpFamily, IpFamilyDualstack)
}
