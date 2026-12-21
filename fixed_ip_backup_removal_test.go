//go:build !ios_extension

package sdk

// A provider the user removed is never Fixed IP's backup, on the composed path
// with the real exclusions: the device's own generator
// (connect.ApiMultiClientGenerator) over a discovery that answers every
// provider it is asked for, as a platform that ignored the request's
// exclusions would, so only the connection's exclusions decide. The window
// asks for an exit backup by name (lookupClientId) and for a place backup
// through NextDestinationsForSpecs; these are the calls below.

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Answers a provider asked for by name, the providers of a place asked for by
// its id, and the destination's provider to discovery.
type testingFixedIpBackupDiscovery struct {
	stateLock        sync.Mutex
	destinationExit  connect.Id
	placeIdClientIds map[connect.Id][]connect.Id
}

func (self *testingFixedIpBackupDiscovery) FindProviders2(_ context.Context, _ string, args *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	providers := []*connect.FindProvidersProvider{}
	for _, spec := range args.Specs {
		switch {
		case spec.ClientId != nil:
			providers = append(providers, &connect.FindProvidersProvider{ClientId: *spec.ClientId})
		case spec.LocationId != nil && self.placeIdClientIds[*spec.LocationId] != nil:
			for _, clientId := range self.placeIdClientIds[*spec.LocationId] {
				providers = append(providers, &connect.FindProvidersProvider{ClientId: clientId})
			}
		default:
			providers = append(providers, &connect.FindProvidersProvider{ClientId: self.destinationExit})
		}
	}
	return &connect.FindProviders2Result{Providers: providers}, nil
}

// A device on Fixed IP with a backup, connected through its real generator,
// its automatic retry on the test's clock.
type testingFixedIpBackupRemovalDevice struct {
	device    *DeviceLocal
	retry     *testingDeviceNetworkRetry
	discovery *testingFixedIpBackupDiscovery
}

func newTestingFixedIpBackupRemovalDevice(t *testing.T, backup *ConnectLocation, discovery *testingFixedIpBackupDiscovery) *testingFixedIpBackupRemovalDevice {
	t.Helper()
	localState := testingAdvancedLocalState(t)
	if err := localState.SetFixedIpBackup(backup); err != nil {
		t.Fatal(err)
	}
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.ProviderDiscovery = discovery
	device := newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), settings, true)
	device.SetUpgradeMuxSettings(nil)
	device.SetPerformanceProfile(localState.BuildPerformanceProfile(WindowTypeQuality, true, false, false))
	fixture := &testingFixedIpBackupRemovalDevice{
		device:    device,
		retry:     newTestingDeviceNetworkRetry(t, device),
		discovery: discovery,
	}
	if err := device.SetConnectLocationChecked(fixture.retry.location); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func (self *testingFixedIpBackupRemovalDevice) generator(t *testing.T) *connect.ApiMultiClientGenerator {
	t.Helper()
	self.device.stateLock.Lock()
	defer self.device.stateLock.Unlock()
	if self.device.apiMultiClientGenerator == nil {
		t.Fatal("the connection has no generator")
	}
	return self.device.apiMultiClientGenerator
}

// Whether the connection's generator answers the exit backup, as the window
// asks for it by name, both with and without selectors.
func (self *testingFixedIpBackupRemovalDevice) answersExit(t *testing.T, clientId connect.Id) bool {
	t.Helper()
	generator := self.generator(t)
	destination := connect.RequireMultiHopId(clientId)
	destinations, err := generator.NextDestinationsForClientId(clientId, nil, "quality")
	if err != nil {
		t.Fatal(err)
	}
	_, named := destinations[destination]
	capabilityDestinations, _, err := generator.NextDestinationsForClientIdWithCapabilities(clientId, nil, "quality", connect.FindProvidersSelect{})
	if err != nil {
		t.Fatal(err)
	}
	_, selected := capabilityDestinations[destination]
	if named != selected {
		t.Fatalf("named %t and selected %t at once", named, selected)
	}
	return named
}

// The providers the connection's generator answers for the place backup.
func (self *testingFixedIpBackupRemovalDevice) placeExits(t *testing.T, placeId connect.Id) []connect.Id {
	t.Helper()
	destinations, err := self.generator(t).NextDestinationsForSpecs(
		[]*connect.ProviderSpec{{LocationId: &placeId}}, 1, nil, "quality",
	)
	if err != nil {
		t.Fatal(err)
	}
	clientIds := []connect.Id{}
	for destination := range destinations {
		clientIds = append(clientIds, destination.Tail())
	}
	slices.SortFunc(clientIds, func(a connect.Id, b connect.Id) int {
		return a.Cmp(b)
	})
	return clientIds
}

// The window gives up and the network changes: the automatic retry rebuilds
// the connection with a new generator.
func (self *testingFixedIpBackupRemovalDevice) networkRetry(t *testing.T) {
	t.Helper()
	self.retry.fail()
	self.retry.qualityChanged(t)
	self.retry.requireRetry(t, time.Minute, "the network change")
}

// An exit backup the user removed is never dialed: the connection's generator
// no longer answers it by name, in this connection and in the one the
// automatic retry rebuilds.
func TestRemovedProviderIsNeverTheBackupExit(t *testing.T) {
	backup := connect.NewId()
	fixture := newTestingFixedIpBackupRemovalDevice(t, testingFixedIpExitBackup(backup), &testingFixedIpBackupDiscovery{
		destinationExit: connect.NewId(),
	})
	if !fixture.answersExit(t, backup) {
		t.Fatal("the connection does not answer the backup before its removal")
	}
	fixture.device.RemoveConnectedProvider(newId(backup))
	if fixture.answersExit(t, backup) {
		t.Fatal("the connection answers the backup the user removed")
	}
	fixture.networkRetry(t)
	if fixture.answersExit(t, backup) {
		t.Fatal("the connection the retry rebuilt answers the backup the user removed")
	}
}

// A provider the user removed is never taken from the backup place: the
// connection's generator answers the place's other providers only, in this
// connection and in the one the automatic retry rebuilds.
func TestRemovedProviderIsNeverTakenFromTheBackupPlace(t *testing.T) {
	placeId := connect.NewId()
	removed := connect.NewId()
	kept := connect.NewId()
	discovery := &testingFixedIpBackupDiscovery{
		destinationExit:  connect.NewId(),
		placeIdClientIds: map[connect.Id][]connect.Id{placeId: {removed, kept}},
	}
	backupPlace := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{LocationId: newId(placeId)},
		Name:              "backup-place",
	}
	fixture := newTestingFixedIpBackupRemovalDevice(t, backupPlace, discovery)
	want := []connect.Id{removed, kept}
	slices.SortFunc(want, func(a connect.Id, b connect.Id) int {
		return a.Cmp(b)
	})
	if got := fixture.placeExits(t, placeId); !slices.Equal(got, want) {
		t.Fatalf("the place answers %v before the removal, want %v", got, want)
	}
	fixture.device.RemoveConnectedProvider(newId(removed))
	if got := fixture.placeExits(t, placeId); !slices.Equal(got, []connect.Id{kept}) {
		t.Fatalf("the place answers %v after the removal", got)
	}
	fixture.networkRetry(t)
	if got := fixture.placeExits(t, placeId); !slices.Equal(got, []connect.Id{kept}) {
		t.Fatalf("the place answers %v after the retry", got)
	}
}
