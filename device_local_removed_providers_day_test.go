//go:build !ios_extension

package sdk

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A device whose host process restarts: its network space at a directory with
// a stored login, a real generator over the discovery, its connect location
// saved, and the clock of its removals set by the test.
type testingRemovalRestart struct {
	directory string
	manager   *NetworkSpaceManager
	fixture   *testingAuthClientShape
	device    *DeviceLocal
	discovery *testingRemovalDiscovery
	location  *ConnectLocation
	removed   *Id
	// the removals' clock, in Unix milliseconds
	nowMillis atomic.Int64
}

func newTestingRemovalRestart(t *testing.T) *testingRemovalRestart {
	t.Helper()
	restart := &testingRemovalRestart{
		directory: t.TempDir(),
		discovery: &testingRemovalDiscovery{removed: connect.NewId(), kept: connect.NewId()},
		location:  testingSpecificPreferenceLocation(),
	}
	restart.removed = newId(restart.discovery.removed)
	restart.nowMillis.Store(time.UnixMilli(1_700_000_000_000).UnixMilli())
	restart.manager, restart.fixture = testingPreferenceSpaceAt(t, restart.directory)
	restart.fixture.seedDistinctLogin(t)
	restart.device = restart.open(t)
	if err := restart.device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	if err := restart.device.SetConnectLocationChecked(restart.location); err != nil {
		t.Fatal(err)
	}
	return restart
}

// A device on the network space, as the host process starts one.
func (self *testingRemovalRestart) open(t *testing.T) *DeviceLocal {
	t.Helper()
	auth, err := self.fixture.networkSpace.GetAuthStateSnapshot()
	if err != nil || auth.GetByClientJwt() == "" || auth.GetInstanceId() == nil {
		t.Fatal("the stored login is unavailable")
	}
	settings := DefaultDeviceLocalSettings()
	settings.AllowProvider = false
	settings.EnableRpc = false
	settings.DisableLogging = true
	settings.ProviderDiscovery = self.discovery
	device, err := newDeviceLocalWithOverrides(self.fixture.networkSpace, auth.GetByClientJwt(),
		"removal-restart", "test", "0", auth.GetInstanceId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	device.SetUpgradeMuxSettings(nil)
	device.removedProvidersNow = func() time.Time {
		return time.UnixMilli(self.nowMillis.Load())
	}
	t.Cleanup(func() { testingJoinPreferenceDevice(t, device) })
	return device
}

// The host process restarts: the device closes, the network space opens
// again from its directory, and the new device loads its saved state, which
// connects again to the saved location.
func (self *testingRemovalRestart) restart(t *testing.T) {
	t.Helper()
	testingJoinPreferenceDevice(t, self.device)
	self.manager.Close()
	self.manager, self.fixture = testingPreferenceSpaceAt(t, self.directory)
	self.device = self.open(t)
	if _, err := self.device.Load(); err != nil {
		t.Fatal(err)
	}
	if !connectLocationValuesEqual(self.device.GetConnectLocation(), self.location) {
		t.Fatal("the restarted device did not connect again to the saved location")
	}
}

func (self *testingRemovalRestart) advance(duration time.Duration) {
	self.nowMillis.Add(duration.Milliseconds())
}

// Whether the connection selects the removed provider (testingRemovalDevice).
func (self *testingRemovalRestart) selectsRemoved(t *testing.T) bool {
	t.Helper()
	fixture := &testingRemovalDevice{device: self.device, discovery: self.discovery, removed: self.removed}
	return fixture.selectsRemoved(t)
}

func (self *testingRemovalRestart) remove(t *testing.T) {
	t.Helper()
	fixture := &testingRemovalDevice{device: self.device, discovery: self.discovery, removed: self.removed}
	fixture.remove(t)
}

// Owner, 2026-12-08: "Remember for the day". A provider the user removed
// stays out when the host process restarts and the device connects again to
// the same destination. Before, the removal lived in the process only, and
// the restarted connection selected the provider again.
func TestRemovedProviderStaysOutAfterAHostRestart(t *testing.T) {
	restart := newTestingRemovalRestart(t)
	restart.remove(t)
	restart.restart(t)
	if restart.selectsRemoved(t) {
		t.Fatal("the connection after the restart selected the provider the user removed")
	}
}

// A day later the removal no longer holds: the connection after a restart
// selects the provider.
func TestRemovedProviderSelectableADayLater(t *testing.T) {
	restart := newTestingRemovalRestart(t)
	restart.remove(t)
	restart.advance(restart.device.removedProvidersSettings.MaxAge)
	restart.restart(t)
	if !restart.selectsRemoved(t) {
		t.Fatal("the removal held past its day")
	}
}

// The user's own reconnect forgets the removal, kept one too.
func TestRemovedProviderForgottenByTheUsersReconnect(t *testing.T) {
	restart := newTestingRemovalRestart(t)
	restart.remove(t)
	if err := restart.device.ReconnectChecked(restart.location); err != nil {
		t.Fatal(err)
	}
	restart.restart(t)
	if !restart.selectsRemoved(t) {
		t.Fatal("the removal held past the user's reconnect")
	}
}

// A disconnect forgets the removal, kept one too.
func TestRemovedProviderForgottenByADisconnect(t *testing.T) {
	restart := newTestingRemovalRestart(t)
	restart.remove(t)
	if err := restart.device.SetConnectLocationChecked(nil); err != nil {
		t.Fatal(err)
	}
	if err := restart.device.SetConnectLocationChecked(restart.location); err != nil {
		t.Fatal(err)
	}
	restart.restart(t)
	if !restart.selectsRemoved(t) {
		t.Fatal("the removal held past a disconnect")
	}
}

// Another destination forgets the removal, kept one too.
func TestRemovedProviderForgottenAtAnotherDestination(t *testing.T) {
	restart := newTestingRemovalRestart(t)
	restart.remove(t)
	other := &ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, Name: "another-place"}
	if err := restart.device.SetConnectLocationChecked(other); err != nil {
		t.Fatal(err)
	}
	if err := restart.device.SetConnectLocationChecked(restart.location); err != nil {
		t.Fatal(err)
	}
	restart.restart(t)
	if !restart.selectsRemoved(t) {
		t.Fatal("the removal held past another destination")
	}
}

// The kept removals are bounded: past the most kept, the oldest no longer
// holds after a restart.
func TestRemovedProvidersKeptAreBounded(t *testing.T) {
	restart := newTestingRemovalRestart(t)
	restart.device.removedProvidersSettings.MaxCount = 1
	restart.remove(t)
	restart.advance(time.Second)
	newer := NewId()
	restart.device.RemoveConnectedProvider(newer)
	restart.restart(t)
	fixture := &testingRemovalDevice{device: restart.device, discovery: restart.discovery, removed: restart.removed}
	if !slices.Contains(fixture.generator(t).ExcludeClientIds(), newer.toConnectId()) {
		t.Fatal("the newest removal was not kept")
	}
	if !restart.selectsRemoved(t) {
		t.Fatal("the oldest removal held past the most kept")
	}
}

// A fixed destination, a provider the user chose by name, is never excluded
// after a restart either.
func TestFixedDestinationNeverExcludedAfterAHostRestart(t *testing.T) {
	restart := newTestingRemovalRestart(t)
	peer := &ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: restart.removed}, Name: "chosen-peer"}
	if err := restart.device.SetConnectLocationChecked(peer); err != nil {
		t.Fatal(err)
	}
	restart.location = peer
	restart.device.RemoveConnectedProvider(restart.removed)
	restart.restart(t)
	restart.device.stateLock.Lock()
	generator := restart.device.apiMultiClientGenerator
	restart.device.stateLock.Unlock()
	if slices.Contains(generator.ExcludeClientIds(), restart.discovery.removed) {
		t.Fatal("the chosen peer was excluded after the restart")
	}
	destinations, err := generator.NextDestinationsContext(context.Background(), 1, nil, "quality")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := destinations[connect.RequireMultiHopId(restart.discovery.removed)]; !ok {
		t.Fatalf("the chosen peer is not its destination after the restart: %v", destinations)
	}
}
