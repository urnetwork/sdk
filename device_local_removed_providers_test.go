package sdk

import (
	"slices"
	"testing"

	"github.com/urnetwork/connect"
)

// A provider the user removed stays out of selection for the rest of the
// connection: its generator excludes it, and so does the generator of the
// connection the automatic network retry rebuilds for the same destination,
// which before knew nothing of it. The user's own reconnect, a disconnect and
// another destination start a new connection, which forgets it.
func TestRemovedProviderStaysOutOfARebuiltConnection(t *testing.T) {
	discovery := connectLocalDiscovery(func(args *connect.FindProviders2Args) *connect.FindProviders2Result {
		return &connect.FindProviders2Result{Providers: []*connect.FindProvidersProvider{}}
	})
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.ProviderDiscovery = discovery
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	upgrade := connect.DefaultUpgradeMuxSettings()
	upgrade.Dns = nil
	device.SetUpgradeMuxSettings(upgrade)

	excluded := func() []connect.Id {
		device.stateLock.Lock()
		generator := device.apiMultiClientGenerator
		device.stateLock.Unlock()
		if generator == nil {
			t.Fatal("no generator")
		}
		return generator.ExcludeClientIds()
	}
	generation := func() int64 {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return device.connectionGeneration
	}
	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	removed := NewId()
	device.RemoveConnectedProvider(removed)
	if !slices.Contains(excluded(), removed.toConnectId()) {
		t.Fatal("the connection did not exclude the removed provider")
	}

	// the automatic retry rebuilds the same connection
	before := generation()
	if !device.networkRetryConnect(before) || generation() == before {
		t.Fatal("the retry did not rebuild the connection")
	}
	if !slices.Contains(excluded(), removed.toConnectId()) {
		t.Fatal("the rebuilt connection forgot the removed provider")
	}

	// the user's own reconnect is a new connection
	if err := device.ReconnectChecked(location); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(excluded(), removed.toConnectId()) {
		t.Fatal("a reconnect kept the removed provider out")
	}

	// as are a disconnect and a connect, and another destination
	device.RemoveConnectedProvider(removed)
	if err := device.SetConnectLocationChecked(nil); err != nil {
		t.Fatal(err)
	}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(excluded(), removed.toConnectId()) {
		t.Fatal("a new connection after a disconnect kept the removed provider out")
	}
	device.RemoveConnectedProvider(removed)
	other := &ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}}
	if err := device.SetConnectLocationChecked(other); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(excluded(), removed.toConnectId()) {
		t.Fatal("another destination kept the removed provider out")
	}
}
