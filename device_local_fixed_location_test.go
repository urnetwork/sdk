//go:build !sidecar_page

package sdk

// Hosted device: it keeps the location it was created with.

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A hosted device at a location its host fixes, served over the hosted rpc.
type testingFixedLocationDevice struct {
	device *DeviceLocal
	server *DeviceLocalRpc
	client *deviceRpcClient
	fixed  atomic.Pointer[ConnectLocation]
}

func newTestingFixedLocationDevice(t *testing.T, location *ConnectLocation, isFixed bool) *testingFixedLocationDevice {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace := NewNetworkSpaceWithUrls(ctx, "https://127.0.0.1:1", "wss://127.0.0.1:1", nil)
	t.Cleanup(networkSpace.close)

	hosted := &testingFixedLocationDevice{}
	hosted.fixed.Store(location)
	settings := DefaultDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.HostedIncompatible = true
	if isFixed {
		settings.FixedConnectLocation = hosted.fixed.Load
	}
	device, err := newDeviceLocalWithOverrides(networkSpace, "", "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	hosted.device = device
	device.SetConnectLocation(location)

	serverConn, clientConn := net.Pipe()
	serverReverseConn, clientReverseConn := net.Pipe()
	rpcSettings := defaultDeviceRpcSettings()
	rpcSettings.DisableLogging = true
	rpcSettings.DisableHostedIncompatible = true
	hosted.server = newDeviceLocalRpc(ctx, serverConn, serverReverseConn, device, rpcSettings)
	hosted.client = newDeviceRpcClient(clientConn)
	t.Cleanup(func() {
		hosted.client.Close()
		clientReverseConn.Close()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		if err := hosted.server.CloseAndWait(closeCtx); err != nil {
			t.Error("the hosted rpc did not join")
		}
	})
	return hosted
}

func (self *testingFixedLocationDevice) call(t *testing.T, method string, request any) {
	t.Helper()
	var response RpcVoid
	if err := testingPreferenceRpcCall(t, self.client, "DeviceLocalRpc."+method, request, &response); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

// Called without the wire, which does not carry the ids of a destination's
// specs.
func (self *testingFixedLocationDevice) setDestination(t *testing.T, destination *DeviceRemoteDestination) {
	t.Helper()
	var response RpcVoid
	if err := self.server.SetDestination(destination, response); err != nil {
		t.Fatalf("SetDestination: %v", err)
	}
}

func (self *testingFixedLocationDevice) sync(t *testing.T, setState func(state *DeviceRemoteState)) {
	t.Helper()
	request := &DeviceRemoteSyncRequest{InstanceId: self.device.instanceId, RpcVersion: DeviceRpcVersion}
	setState(&request.State)
	var response *DeviceRemoteSyncResponse
	if err := self.server.Sync(request, &response); err != nil {
		t.Fatalf("sync: %v", err)
	}
}

// What the device is connected to: the fingerprint of its installed specs,
// empty while it is disconnected, and the connection's generation.
func (self *testingFixedLocationDevice) installed() (fingerprint string, generation int64) {
	self.device.stateLock.Lock()
	defer self.device.stateLock.Unlock()
	return self.device.destinationSpecsFingerprint, int64(self.device.connectionGeneration)
}

func testingLocationFingerprint(location *ConnectLocation) string {
	return providerSpecsFingerprint(toConnectProviderSpecs(locationProviderSpecs(location)))
}

func testingLocationOf(connectLocationId *ConnectLocationId) *ConnectLocation {
	return &ConnectLocation{ConnectLocationId: connectLocationId}
}

func testingRemoteDestination(location *ConnectLocation, specsLocation *ConnectLocation) *DeviceRemoteDestination {
	return &DeviceRemoteDestination{
		Location: newDeviceRemoteConnectLocation(location),
		Specs:    locationProviderSpecs(specsLocation).getAll(),
	}
}

type testingLocationChange struct {
	name  string
	other *ConnectLocation
	apply func(t *testing.T, hosted *testingFixedLocationDevice)
}

// Every way a remote names another destination: each call and each part of a
// sync, for each kind of place.
func testingLocationChanges(fixedLocation *ConnectLocation) []*testingLocationChange {
	changes := []*testingLocationChange{}
	for _, place := range []struct {
		name     string
		location *ConnectLocation
	}{
		{name: "location", location: testingLocationOf(&ConnectLocationId{LocationId: NewId()})},
		{name: "group", location: testingLocationOf(&ConnectLocationId{LocationGroupId: NewId()})},
		{name: "device", location: testingLocationOf(&ConnectLocationId{ClientId: NewId()})},
		{name: "best available", location: testingLocationOf(&ConnectLocationId{BestAvailable: true})},
		{name: "device beside the location", location: testingLocationOf(&ConnectLocationId{
			LocationId: fixedLocation.ConnectLocationId.LocationId,
			ClientId:   NewId(),
		})},
	} {
		other := place.location
		add := func(name string, apply func(t *testing.T, hosted *testingFixedLocationDevice)) {
			changes = append(changes, &testingLocationChange{name: name + ": " + place.name, other: other, apply: apply})
		}
		add("SetConnectLocation", func(t *testing.T, hosted *testingFixedLocationDevice) {
			hosted.call(t, "SetConnectLocation", newDeviceRemoteConnectLocation(other))
		})
		add("Reconnect", func(t *testing.T, hosted *testingFixedLocationDevice) {
			hosted.call(t, "Reconnect", newDeviceRemoteConnectLocation(other))
		})
		add("SetDestination", func(t *testing.T, hosted *testingFixedLocationDevice) {
			hosted.setDestination(t, testingRemoteDestination(other, other))
		})
		add("SetDestination without a location", func(t *testing.T, hosted *testingFixedLocationDevice) {
			hosted.setDestination(t, testingRemoteDestination(nil, other))
		})
		add("SetDestination under the location's name", func(t *testing.T, hosted *testingFixedLocationDevice) {
			hosted.setDestination(t, testingRemoteDestination(fixedLocation, other))
		})
		add("sync location", func(t *testing.T, hosted *testingFixedLocationDevice) {
			hosted.sync(t, func(state *DeviceRemoteState) {
				state.Location.Set(newDeviceRemoteConnectLocation(other))
			})
		})
		add("sync destination", func(t *testing.T, hosted *testingFixedLocationDevice) {
			hosted.sync(t, func(state *DeviceRemoteState) {
				state.Destination.Set(testingRemoteDestination(other, other))
			})
		})
	}
	return changes
}

func TestHostedDeviceKeepsTheLocationItWasCreatedWith(t *testing.T) {
	location := testingLocationOf(&ConnectLocationId{LocationId: NewId()})
	hosted := newTestingFixedLocationDevice(t, location, true)
	want, _ := hosted.installed()
	if want != testingLocationFingerprint(location) {
		t.Fatalf("created at %q", want)
	}
	for _, change := range testingLocationChanges(location) {
		change.apply(t, hosted)
		if got, _ := hosted.installed(); got != want {
			t.Errorf("%s: moved to %q", change.name, got)
			hosted.device.SetConnectLocation(location)
		}
		if got := hosted.device.GetConnectLocation(); !connectLocationValuesEqual(got, location) {
			t.Errorf("%s: the location reads %+v", change.name, got)
			hosted.device.SetConnectLocation(location)
		}

		// nor from a disconnected device
		hosted.call(t, "SetConnectLocation", newDeviceRemoteConnectLocation(nil))
		change.apply(t, hosted)
		if got, _ := hosted.installed(); got != "" {
			t.Errorf("%s: a disconnected device connected to %q", change.name, got)
		}
		hosted.device.SetConnectLocation(location)
	}
}

// A device whose host fixes no location goes where its remote sends it.
func TestHostedDeviceWithoutAFixedLocationFollowsItsRemote(t *testing.T) {
	location := testingLocationOf(&ConnectLocationId{LocationId: NewId()})
	hosted := newTestingFixedLocationDevice(t, location, false)
	for _, change := range testingLocationChanges(location) {
		change.apply(t, hosted)
		if got, _ := hosted.installed(); got != testingLocationFingerprint(change.other) {
			t.Errorf("%s: connected to %q", change.name, got)
		}
		hosted.call(t, "SetConnectLocation", newDeviceRemoteConnectLocation(location))
	}
	backup := &FixedIpBackupSpec{LocationId: NewId().String()}
	hosted.call(t, "SetPerformanceProfile", &DevicePerformanceProfile{PerformanceProfile: &PerformanceProfile{FixedIpBackup: backup}})
	if got := hosted.device.GetPerformanceProfile().FixedIpBackup; got == nil || *got != *backup {
		t.Errorf("the backup reads %+v", got)
	}
}

// A remote disconnects the device, connects it again to its location, and
// rebuilds the connection. What it says beside the place is not taken.
func TestHostedDeviceReconnectsToItsFixedLocation(t *testing.T) {
	location := testingLocationOf(&ConnectLocationId{LocationId: NewId()})
	location.Name = "created"
	hosted := newTestingFixedLocationDevice(t, location, true)
	want, _ := hosted.installed()

	renamed := testingLocationOf(location.ConnectLocationId)
	renamed.Name = "renamed"
	renamed.NetworkPeer = true
	request := newDeviceRemoteConnectLocation(renamed)
	connects := []func(){
		func() { hosted.call(t, "SetConnectLocation", request) },
		func() { hosted.call(t, "Reconnect", request) },
		func() { hosted.setDestination(t, testingRemoteDestination(renamed, renamed)) },
		func() {
			hosted.sync(t, func(state *DeviceRemoteState) { state.Location.Set(request) })
		},
	}
	disconnects := []func(){
		func() { hosted.call(t, "RemoveDestination", RpcNoArg(0)) },
		func() { hosted.call(t, "SetConnectLocation", newDeviceRemoteConnectLocation(nil)) },
		func() {
			hosted.sync(t, func(state *DeviceRemoteState) { state.RemoveDestination.Set(true) })
		},
	}
	for i, connectAgain := range connects {
		disconnects[i%len(disconnects)]()
		if got, _ := hosted.installed(); got != "" || hosted.device.GetConnectLocation() != nil {
			t.Fatalf("%d: a disconnected device is connected to %q", i, got)
		}
		connectAgain()
		if got, _ := hosted.installed(); got != want {
			t.Fatalf("%d: connected again to %q", i, got)
		}
		if got := hosted.device.GetConnectLocation(); !connectLocationValuesEqual(got, location) {
			t.Fatalf("%d: the location reads %+v", i, got)
		}
	}

	_, generation := hosted.installed()
	hosted.call(t, "SetConnectLocation", request)
	if _, got := hosted.installed(); got != generation {
		t.Fatal("the same location again rebuilt the connection")
	}
	hosted.call(t, "Reconnect", request)
	if _, got := hosted.installed(); got == generation {
		t.Fatal("a reconnect did not rebuild the connection")
	}
}

// The host moves the device, as when a proxy's exit is replaced. A remote then
// connects it to the new location only.
func TestHostedDeviceFollowsItsHostsLocation(t *testing.T) {
	first := testingLocationOf(&ConnectLocationId{ClientId: NewId()})
	hosted := newTestingFixedLocationDevice(t, first, true)
	second := testingLocationOf(&ConnectLocationId{ClientId: NewId()})
	hosted.fixed.Store(second)
	hosted.device.SetConnectLocation(second)

	for _, location := range []*ConnectLocation{first, second} {
		hosted.call(t, "SetConnectLocation", newDeviceRemoteConnectLocation(location))
		if got, _ := hosted.installed(); got != testingLocationFingerprint(second) {
			t.Fatalf("connected to %q", got)
		}
	}

	// the host holds the device without a location
	hosted.fixed.Store(nil)
	hosted.device.SetConnectLocation(nil)
	hosted.call(t, "SetConnectLocation", newDeviceRemoteConnectLocation(second))
	if got, _ := hosted.installed(); got != "" {
		t.Fatalf("a held device connected to %q", got)
	}
}

// A fixed IP's backup is a location too. A remote removes it and names no
// other; the rest of its profile applies.
func TestHostedDeviceKeepsTheFixedIpBackupItWasCreatedWith(t *testing.T) {
	created := &FixedIpBackupSpec{LocationId: NewId().String()}
	others := []*FixedIpBackupSpec{
		{LocationId: NewId().String()},
		{LocationGroupId: NewId().String()},
		{ClientId: NewId().String()},
	}
	hosted := newTestingFixedLocationDevice(t, testingLocationOf(&ConnectLocationId{LocationId: NewId()}), true)
	setProfiles := []func(profile *PerformanceProfile){
		func(profile *PerformanceProfile) {
			hosted.call(t, "SetPerformanceProfile", &DevicePerformanceProfile{PerformanceProfile: profile})
		},
		func(profile *PerformanceProfile) {
			hosted.sync(t, func(state *DeviceRemoteState) { state.PerformanceProfile.Set(profile) })
		},
	}
	for _, setProfile := range setProfiles {
		for _, backup := range []*FixedIpBackupSpec{created, nil} {
			hosted.device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeQuality, FixedIpBackup: backup})
			for _, other := range others {
				setProfile(&PerformanceProfile{WindowType: WindowTypeSpeed, FixedIpBackup: other})
				got := hosted.device.GetPerformanceProfile()
				if got.WindowType != WindowTypeSpeed {
					t.Fatalf("the profile reads %+v", got)
				}
				if (got.FixedIpBackup == nil) != (backup == nil) || backup != nil && *got.FixedIpBackup != *backup {
					t.Errorf("the backup reads %+v, want %+v", got.FixedIpBackup, backup)
				}
			}
		}
		hosted.device.SetPerformanceProfile(&PerformanceProfile{FixedIpBackup: created})
		setProfile(&PerformanceProfile{FixedIpBackup: &FixedIpBackupSpec{LocationId: created.LocationId}})
		if got := hosted.device.GetPerformanceProfile().FixedIpBackup; got == nil || *got != *created {
			t.Errorf("the backup reads %+v", got)
		}
		setProfile(&PerformanceProfile{})
		if got := hosted.device.GetPerformanceProfile().FixedIpBackup; got != nil {
			t.Errorf("a removed backup reads %+v", got)
		}
	}
}

type testingHeardLocations chan *ConnectLocation

func (self testingHeardLocations) ConnectLocationChanged(location *ConnectLocation) {
	self <- location
}

// An ignored destination tells the listeners the location in force, so a
// remote that showed the one it asked for shows it again.
func TestHostedDeviceTellsItsFixedLocationAgain(t *testing.T) {
	location := testingLocationOf(&ConnectLocationId{LocationId: NewId()})
	hosted := newTestingFixedLocationDevice(t, location, true)
	heard := make(testingHeardLocations, 1)
	sub := hosted.device.AddConnectLocationChangeListener(heard)
	defer sub.Close()
	hosted.call(t, "SetConnectLocation", newDeviceRemoteConnectLocation(testingLocationOf(&ConnectLocationId{LocationId: NewId()})))
	select {
	case got := <-heard:
		if !connectLocationValuesEqual(got, location) {
			t.Fatalf("heard %+v", got)
		}
	default:
		t.Fatal("heard nothing")
	}
}

// A hosted device loads no saved preferences, a location among them, and saves
// none.
func TestHostedDeviceLoadsNoStoredLocation(t *testing.T) {
	created := testingLocationOf(&ConnectLocationId{LocationId: NewId()})
	hosted := newTestingFixedLocationDevice(t, created, true)
	if _, err := hosted.device.Load(); err == nil {
		t.Fatal("loaded a store")
	}
	if err := hosted.device.SetAutoSave(true); err == nil {
		t.Fatal("saves to a store")
	}
	if fingerprint, _ := hosted.installed(); fingerprint != testingLocationFingerprint(created) {
		t.Fatal("moved")
	}
}
