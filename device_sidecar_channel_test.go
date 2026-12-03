package sdk

import (
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	sidecardevice "github.com/urnetwork/sidecar/device"
)

// LSTN-M13-14: the sidecar role's listed set reaches the device client's network's bridge, in process and over the
// device RPC, a removal taking its ports out and a set older than the one in force refused; a legacy device role has
// no bridge to take one.
func TestDeviceLocalTakesTheListedSet(t *testing.T) {
	role := newTestingDeviceRole(t)
	device := role.device(t, nil)
	if err := device.setBridgeListedPorts([]sidecardevice.BridgeListedPort{{Protocol: 6, Port: 8000}}, 1); !errors.Is(err, errDeviceBridgeListedNone) {
		t.Fatalf("a legacy role took a listed set: %v", err)
	}
	role.enforce(t, device, testingBridgeRules())
	if err := device.setBridgeListedPorts([]sidecardevice.BridgeListedPort{{Protocol: 17, Port: 53}, {Protocol: 6, Port: 8000}}, 5); err != nil {
		t.Fatal(err)
	}
	bridge, ok := device.bridgeOwner.bridge.(*sidecardevice.Bridge)
	if !ok {
		t.Fatalf("the held bridge is a %T", device.bridgeOwner.bridge)
	}
	ports, generation := bridge.ListedPorts()
	if generation != 5 || !slices.Equal(ports, []sidecardevice.BridgeListedPort{{Protocol: 6, Port: 8000}, {Protocol: 17, Port: 53}}) {
		t.Fatalf("the bridge holds %v at %d", ports, generation)
	}
	rpc := &DeviceLocalRpc{deviceLocal: device}
	if err := rpc.RemoveBridgeListedPorts(&DeviceRemoteBridgeListedPorts{Ports: []DeviceRemoteBridgeListedPort{{Protocol: 17, Port: 53}}}, nil); err != nil {
		t.Fatal(err)
	}
	if ports, _ := bridge.ListedPorts(); !slices.Equal(ports, []sidecardevice.BridgeListedPort{{Protocol: 6, Port: 8000}}) {
		t.Fatalf("after the removal the bridge holds %v", ports)
	}
	if err := rpc.SetBridgeListedPorts(&DeviceRemoteBridgeListedPorts{Ports: []DeviceRemoteBridgeListedPort{{Protocol: 6, Port: 9000}}, Generation: 4}, nil); !errors.Is(err, sidecardevice.ErrBridgeListedRefused) {
		t.Fatalf("an older set: %v", err)
	}
	if err := rpc.SetBridgeListedPorts(&DeviceRemoteBridgeListedPorts{Ports: []DeviceRemoteBridgeListedPort{{Protocol: 6, Port: 9000}}, Generation: 6}, nil); err != nil {
		t.Fatal(err)
	}
	if ports, generation := bridge.ListedPorts(); generation != 6 || !slices.Equal(ports, []sidecardevice.BridgeListedPort{{Protocol: 6, Port: 9000}}) {
		t.Fatalf("over the rpc the bridge holds %v at %d", ports, generation)
	}
	if err := rpc.SetBridgeListedPorts(nil, nil); err == nil {
		t.Fatal("no set was taken")
	}
}

// The device role's maps reach the status the sidecar role lists from, one row a range, an ICMP or every-port map as
// ports 0 and 0, and a map whose protocol has no word left out.
func TestBridgeStatusCarriesTheMapsToTheSidecarRole(t *testing.T) {
	expires := time.UnixMilli(1_800_000_000_000)
	status := bridgeStatusOf(sidecardevice.BridgeStatus{State: sidecardevice.PostureEnforcingDocument, Maps: []sidecardevice.BridgeMapStatus{
		{Protocol: 6, Ports: []sidecardevice.BridgeMapPortRange{{First: 8000, Last: 8010}, {First: 9000, Last: 9000}},
			Target: netip.MustParseAddr("192.0.2.20"), TargetPort: 9000, Expires: expires},
		{Protocol: 1, Target: netip.MustParseAddr("192.0.2.21")},
		{Protocol: 47, Ports: []sidecardevice.BridgeMapPortRange{{First: 1, Last: 1}}, Target: netip.MustParseAddr("192.0.2.22")},
	}}, nil)
	rows := status.Maps.getAll()
	if len(rows) != 3 || *rows[0] != (BridgeMapStatus{Protocol: "tcp", FirstPort: 8000, LastPort: 8010, Target: "192.0.2.20", TargetPort: 9000,
		ExpiresMillis: expires.UnixMilli()}) || rows[1].FirstPort != 9000 || *rows[2] != (BridgeMapStatus{Protocol: "icmp", Target: "192.0.2.21"}) {
		t.Fatalf("the maps %+v", rows)
	}
	if status.Forwards == nil || status.Forwards.Len() != 0 {
		t.Fatalf("a component that runs no forward reports %+v", status.Forwards)
	}
}

// The listed set's generation the device role's bridge holds reaches the status the sidecar role reads (LSTN-M13-14):
// none from a role that runs no bridge, and the bridge's own from one that does.
func TestBridgeStatusCarriesTheListedGeneration(t *testing.T) {
	if status := bridgeStatusOf(sidecardevice.BridgeStatus{State: sidecardevice.PostureLegacy}, nil); status.listedGeneration != 0 {
		t.Fatalf("a legacy role reads %d", status.listedGeneration)
	}
	role := newTestingDeviceRole(t)
	device := role.device(t, nil)
	role.enforce(t, device, testingBridgeRules())
	if generation := device.GetBridgeStatus().listedGeneration; generation != 0 {
		t.Fatalf("a bridge that took no set reads %d", generation)
	}
	if err := device.setBridgeListedPorts([]sidecardevice.BridgeListedPort{{Protocol: 6, Port: 8000}}, 5); err != nil {
		t.Fatal(err)
	}
	if generation := device.GetBridgeStatus().listedGeneration; generation != 5 {
		t.Fatalf("after a set at 5 the status reads %d", generation)
	}
}

// The RPC's copy of the bridge status carries every field through gob both ways. The bound status holds StringLists
// and a bound list, which gob cannot encode, so a status sent as itself never crossed: a mirror that forgets a field
// drops it silently, which device_rpc_mirror_test.go exists for.
func TestRpcMirrorBridgeStatusComplete(t *testing.T) {
	seed := 0
	status := &BridgeStatus{}
	fillNonZero(t, reflect.ValueOf(status), &seed)
	// the bound lists' backing slices and the listed set's generation are unexported, so fillNonZero cannot fill them;
	// they are filled here
	status.listedGeneration = 1_800_000_000_123
	status.Addresses = stringListFromStrings([]string{"10.1.0.2", "fd00::2"})
	status.Networks = NewBridgeNetworkStatusList()
	for range 2 {
		network := &BridgeNetworkStatus{}
		fillNonZero(t, reflect.ValueOf(network), &seed)
		network.Alarms = stringListFromStrings([]string{"compile_deferred", "narrowing_overdue"})
		status.Networks.Add(network)
	}
	status.Maps = NewBridgeMapStatusList()
	status.Forwards = NewBridgeForwardStatusList()
	for range 2 {
		bridgeMap := &BridgeMapStatus{}
		fillNonZero(t, reflect.ValueOf(bridgeMap), &seed)
		status.Maps.Add(bridgeMap)
		forward := &BridgeForwardStatus{}
		fillNonZero(t, reflect.ValueOf(forward), &seed)
		forward.Binds = stringListFromStrings([]string{"0.0.0.0", "::"})
		status.Forwards.Add(forward)
	}

	wired := gobRoundTrip(t, newDeviceRemoteBridgeStatus(status))
	connect.AssertEqual(t, wired.toBridgeStatus(), status)
}

// A remote's bridge status listener keeps hearing the VPN component's process across a reconnect: each connection's
// rpc starts with no listener, so the sync re-adds the ids the remote holds, and the reverse sync sends the current
// status. Over a real device RPC pair, each end on its own port.
func TestBridgeStatusMirrorFollowsAResync(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	address, err := parseDeviceRemoteAddress(testing_freeHostPort())
	if err != nil {
		t.Fatal(err)
	}
	settings.Address = address
	if err := device.SetRpcServer("", "", settings.Address.HostPort()); err != nil {
		t.Fatal(err)
	}
	remoteSpace, remoteState := testingLogoutCauseSpace(t, "http://127.0.0.1:1")
	_, remoteClientJwt := testingLogoutCauseLogin(t, remoteState, forward.role.instanceId)
	remote, err := newDeviceRemoteWithOverrides(remoteSpace, remoteClientJwt, forward.role.instanceId, settings, connect.NewId(), testing_deviceRpcDialer(settings))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "remote", remote) })
	remote.Sync()
	if !remote.waitForSync(testSidecarTimeout) {
		t.Fatal("the remote did not sync with the device")
	}
	changed := make(chan *BridgeStatus, 64)
	sub := remote.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()

	testingForceDeviceRpcResync(remote)
	if !remote.waitForSync(testSidecarTimeout) {
		t.Fatal("the remote did not sync again")
	}
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	deadline := time.After(testSidecarTimeout)
	for {
		select {
		case status := <-changed:
			if status.Networks != nil && status.Networks.Len() == 1 && status.Networks.Get(0).Posture == "pending" {
				return
			}
		case <-deadline:
			t.Fatal("the remote's listener heard no status after the reconnect")
		}
	}
}

// Closing a connection's service drops that rpc's subscription on the device, so a reconnect leaves no rpc of a dead
// connection subscribed.
func TestBridgeStatusListenerLeavesWithItsConnection(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	rpc := &DeviceLocalRpc{deviceLocal: device}
	if err := rpc.AddBridgeStatusChangeListener(connect.NewId(), nil); err != nil {
		t.Fatal(err)
	}
	if count := len(device.bridgeStatusListeners().Get()); count != 1 {
		t.Fatalf("%d status listeners on the device, want 1", count)
	}
	func() {
		rpc.stateLock.Lock()
		defer rpc.stateLock.Unlock()
		rpc.closeService()
	}()
	if count := len(device.bridgeStatusListeners().Get()); count != 0 {
		t.Errorf("%d status listeners on the device after its connection closed", count)
	}
	if len(rpc.bridgeStatusChangeListenerIds) != 0 || rpc.bridgeStatusChangeListenerSub != nil {
		t.Error("the closed rpc still holds a listener")
	}
}

// Collects status changes.
type testingBridgeStatusListener struct {
	changed chan *BridgeStatus
}

func (self *testingBridgeStatusListener) BridgeStatusChanged(status *BridgeStatus) {
	select {
	case self.changed <- status:
	default:
	}
}
