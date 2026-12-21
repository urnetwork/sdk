//go:build !ios_extension

package sdk

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A discovery that answers the same two providers to every request, as a
// platform that ignored the request's exclusions would: the connection's own
// exclusions decide.
type testingRemovalDiscovery struct {
	removed connect.Id
	kept    connect.Id
}

func (self *testingRemovalDiscovery) FindProviders2(_ context.Context, _ string, args *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
	return &connect.FindProviders2Result{Providers: []*connect.FindProvidersProvider{
		{ClientId: self.removed},
		{ClientId: self.kept},
	}}, nil
}

// A connected device with a real generator over the discovery, its automatic
// retry on the test's clock and its window's give-up set by the test.
type testingRemovalDevice struct {
	device    *DeviceLocal
	retry     *testingDeviceNetworkRetry
	discovery *testingRemovalDiscovery
	removed   *Id
}

func newTestingRemovalDevice(t *testing.T) *testingRemovalDevice {
	t.Helper()
	discovery := &testingRemovalDiscovery{removed: connect.NewId(), kept: connect.NewId()}
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.ProviderDiscovery = discovery
	device := newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), settings, true)
	device.SetUpgradeMuxSettings(nil)
	fixture := &testingRemovalDevice{
		device:    device,
		retry:     newTestingDeviceNetworkRetry(t, device),
		discovery: discovery,
		removed:   newId(discovery.removed),
	}
	if err := device.SetConnectLocationChecked(fixture.retry.location); err != nil {
		t.Fatal(err)
	}
	return fixture
}

// The connection's generator.
func (self *testingRemovalDevice) generator(t *testing.T) *connect.ApiMultiClientGenerator {
	t.Helper()
	self.device.stateLock.Lock()
	defer self.device.stateLock.Unlock()
	if self.device.apiMultiClientGenerator == nil {
		t.Fatal("the connection has no generator")
	}
	return self.device.apiMultiClientGenerator
}

// Whether the connection selects the removed provider: its generator's
// destinations from the discovery, which answers both providers, agreeing
// with the exclusions every request of the generator names.
func (self *testingRemovalDevice) selectsRemoved(t *testing.T) bool {
	t.Helper()
	generator := self.generator(t)
	destinations, err := generator.NextDestinationsContext(context.Background(), 2, nil, "quality")
	if err != nil {
		t.Fatal(err)
	}
	keptDestination := connect.RequireMultiHopId(self.discovery.kept)
	if _, ok := destinations[keptDestination]; !ok {
		t.Fatalf("the kept provider was not selected: %v", destinations)
	}
	_, selected := destinations[connect.RequireMultiHopId(self.discovery.removed)]
	excluded := slices.Contains(generator.ExcludeClientIds(), self.discovery.removed)
	if selected == excluded {
		t.Fatalf("selected %t and excluded %t at once", selected, excluded)
	}
	return selected
}

// The user removes the provider, which the connection then never selects.
func (self *testingRemovalDevice) remove(t *testing.T) {
	t.Helper()
	self.device.RemoveConnectedProvider(self.removed)
	if self.selectsRemoved(t) {
		t.Fatal("the connection selected the provider the user removed")
	}
}

// The window gives up and the network changes: the automatic retry rebuilds
// the connection to the same destination.
func (self *testingRemovalDevice) networkRetry(t *testing.T) {
	t.Helper()
	self.retry.fail()
	self.retry.qualityChanged(t)
	self.retry.requireRetry(t, time.Minute, "the network change")
}

// The root cause of 584fca9f: the automatic network retry rebuilt the
// connection with a new generator, which knew nothing of the user's removal,
// and selected the removed provider again within the same connection.
func TestRemovedProviderStaysOutAfterTheNetworkRetry(t *testing.T) {
	fixture := newTestingRemovalDevice(t)
	fixture.remove(t)
	fixture.networkRetry(t)
	if fixture.selectsRemoved(t) {
		t.Fatal("the connection the retry rebuilt selected the provider the user removed")
	}
}

// Unique IP turned on and off rebuilds the connection twice, each time with
// another pin, and the user's removal still holds: the destination is the
// user's own.
func TestRemovedProviderStaysOutAcrossUniqueIp(t *testing.T) {
	fixture := newTestingRemovalDevice(t)
	// the platform never answers: the device stays held while Unique IP is on
	fixture.device.uniqueExit.api = newTestingUniqueExitApi()
	fixture.remove(t)
	held := fixture.generator(t)
	fixture.device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto, UniqueIp: true})
	fixture.device.reapplyUniqueExitPin()
	if fixture.generator(t) == held || !fixture.generator(t).DestinationHold() {
		t.Fatal("Unique IP did not hold a new connection")
	}
	fixture.device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto})
	fixture.device.reapplyUniqueExitPin()
	if fixture.generator(t).DestinationHold() {
		t.Fatal("the connection stayed held after Unique IP went off")
	}
	if fixture.selectsRemoved(t) {
		t.Fatal("the connection after Unique IP selected the provider the user removed")
	}
}

// The user's own reconnect is a new connection, which selects any provider.
func TestRemovedProviderSelectableAfterTheUsersReconnect(t *testing.T) {
	fixture := newTestingRemovalDevice(t)
	fixture.remove(t)
	if err := fixture.device.ReconnectChecked(fixture.retry.location); err != nil {
		t.Fatal(err)
	}
	if !fixture.selectsRemoved(t) {
		t.Fatal("the user's reconnect kept the removed provider out")
	}
}

// A disconnect and a connect are a new connection, which selects any
// provider.
func TestRemovedProviderSelectableAfterADisconnect(t *testing.T) {
	fixture := newTestingRemovalDevice(t)
	fixture.remove(t)
	if err := fixture.device.SetConnectLocationChecked(nil); err != nil {
		t.Fatal(err)
	}
	if err := fixture.device.SetConnectLocationChecked(fixture.retry.location); err != nil {
		t.Fatal(err)
	}
	if !fixture.selectsRemoved(t) {
		t.Fatal("a connect after a disconnect kept the removed provider out")
	}
}

// Another destination is a new connection, which selects any provider.
func TestRemovedProviderSelectableAtAnotherDestination(t *testing.T) {
	fixture := newTestingRemovalDevice(t)
	fixture.remove(t)
	other := &ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, Name: "another-place"}
	if err := fixture.device.SetConnectLocationChecked(other); err != nil {
		t.Fatal(err)
	}
	if !fixture.selectsRemoved(t) {
		t.Fatal("another destination kept the removed provider out")
	}
}

// A fixed destination, a provider the user chose by name, is never excluded,
// before or after the retry: there is nothing to replace it with.
func TestFixedDestinationIsNeverExcludedByARemoval(t *testing.T) {
	fixture := newTestingRemovalDevice(t)
	peer := &ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: newId(fixture.discovery.removed)}, Name: "chosen-peer"}
	if err := fixture.device.SetConnectLocationChecked(peer); err != nil {
		t.Fatal(err)
	}
	fixture.retry.location = peer
	fixture.device.RemoveConnectedProvider(fixture.removed)
	fixture.networkRetry(t)
	if slices.Contains(fixture.generator(t).ExcludeClientIds(), fixture.discovery.removed) {
		t.Fatal("the chosen peer was excluded")
	}
	destinations, err := fixture.generator(t).NextDestinationsContext(context.Background(), 1, nil, "quality")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := destinations[connect.RequireMultiHopId(fixture.discovery.removed)]; !ok {
		t.Fatalf("the chosen peer is not its destination: %v", destinations)
	}
}
