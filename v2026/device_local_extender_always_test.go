package sdk

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Always use extenders, the sdk side (EXTENDER-ALWAYS.md): the device's
// catalog preference reaches the space's strategy, holds across a restart
// through the device's Load, never carries over to the next device built on
// the space, shows in the extender status the drawer reads, and a remote
// queues and keeps the app's record of it as it does the ad blocker's.

// The space's strategy, which the device dials through.
func testingAlwaysStrategy(fixture *testingAuthClientShape) *connect.ClientStrategy {
	return fixture.networkSpace.clientStrategy
}

// Set with autosave, the setting is on in the device and on the space's
// strategy, and saved. After a restart -- a cold manager over the same
// directory -- the new device starts with it on, and Load keeps it on.
func TestDeviceLocalAlwaysUseExtendersPersistsAcrossARestart(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	directory := t.TempDir()
	manager, fixture := testingPreferenceSpaceAt(t, directory)
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	if device.GetAlwaysUseExtenders() || testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("always use extenders is on in a new device, expected off")
	}
	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	device.SetAlwaysUseExtenders(true)
	if !device.GetAlwaysUseExtenders() || !testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the setting did not reach the device and its strategy")
	}
	data, err := os.ReadFile(filepath.Join(fixture.localState.localStorageDir, alwaysUseExtendersFileName))
	if err != nil || string(data) != "true" {
		t.Fatalf("saved %q (%v), expected the record true", data, err)
	}

	testingJoinPreferenceDevice(t, device)
	manager.Close()
	_, fresh := testingPreferenceSpaceAt(t, directory)
	restored := testingPreferenceDevice(t, fresh)
	if !restored.GetAlwaysUseExtenders() || !testingAlwaysStrategy(fresh).AlwaysUseExtenders() {
		t.Fatal("after a restart the new device did not start with the saved setting")
	}
	loaded, err := restored.Load()
	if err != nil || loaded == nil || !loaded.GetHasPreference(alwaysUseExtendersPreference) {
		t.Fatalf("load: %v", err)
	}
	if !restored.GetAlwaysUseExtenders() || !testingAlwaysStrategy(fresh).AlwaysUseExtenders() {
		t.Fatal("after a restart Load did not turn the setting on in the device and its strategy")
	}

	// off is saved too, and reaches the strategy
	if err := restored.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	restored.SetAlwaysUseExtenders(false)
	if restored.GetAlwaysUseExtenders() || testingAlwaysStrategy(fresh).AlwaysUseExtenders() {
		t.Fatal("turning the setting off did not reach the device and its strategy")
	}
	if data, err := os.ReadFile(filepath.Join(fresh.localState.localStorageDir, alwaysUseExtendersFileName)); err != nil || string(data) != "false" {
		t.Fatalf("saved %q (%v), expected the record false", data, err)
	}
}

// The space's strategy outlives a device. The next device built on the space
// takes the account's saved setting, not the last device's: a device that
// set it without saving it leaves the next one off.
func TestDeviceLocalAlwaysUseExtendersDoesNotCarryOverToTheNextDevice(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	device.SetAlwaysUseExtenders(true)
	if !testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the setting did not reach the strategy")
	}
	testingJoinPreferenceDevice(t, device)

	next := testingPreferenceDevice(t, fixture)
	if next.GetAlwaysUseExtenders() || testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the next device on the space inherited the last device's setting")
	}
}

// The switch before there is a device (owner, 2026-12-04, "Always
// available"): set on the account's local state, it starts the next device
// with it on -- before Load -- and a remote built next queues it for its
// device and reads it with the tunnel down.
func TestAlwaysUseExtendersSetBeforeTheDeviceStartsTheDeviceWithIt(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	if fixture.localState.GetAlwaysUseExtenders() {
		t.Fatal("on with nothing saved, expected off")
	}
	if err := fixture.localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	if !fixture.localState.GetAlwaysUseExtenders() {
		t.Fatal("the saved setting does not read back")
	}
	device := testingPreferenceDevice(t, fixture)
	if !device.GetAlwaysUseExtenders() || !testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the new device did not start with the setting saved before it")
	}
	if !device.GetExtenderStatus().AlwaysUseExtenders {
		t.Fatal("the new device's status does not show the setting")
	}

	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	if err := networkSpace.GetAsyncLocalState().GetLocalState().SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	if !deviceRemote.GetAlwaysUseExtenders() {
		t.Fatal("a new remote does not read the setting saved before it")
	}
	syncRequest := deviceRemote.takeSyncRequest()
	if !syncRequest.State.AlwaysUseExtenders.IsSet || !syncRequest.State.AlwaysUseExtenders.Value {
		t.Fatal("a new remote does not give its device the setting saved before it")
	}
}

// A sign-out removes the setting with the account's other settings, a write
// while signed out is dropped, and the next device, after the next sign-in,
// starts off.
func TestAlwaysUseExtendersLogoutClearsIt(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	if err := fixture.localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	if err := fixture.localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if fixture.localState.GetAlwaysUseExtenders() {
		t.Fatal("the setting outlived the sign-out")
	}
	if _, err := os.Stat(filepath.Join(fixture.localState.localStorageDir, alwaysUseExtendersFileName)); !os.IsNotExist(err) {
		t.Fatalf("the record outlived the sign-out (%v)", err)
	}
	if err := fixture.localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	if fixture.localState.GetAlwaysUseExtenders() {
		t.Fatal("a write while signed out was kept")
	}

	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	if device.GetAlwaysUseExtenders() || testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the first device after the sign-out did not start off")
	}
}

// A value set on the device after the account's wins, as the last write does:
// on the device, its strategy and the saved record, so the next device starts
// with it too; and through a remote, in what the remote reads, queues and
// keeps for the next remote.
func TestAlwaysUseExtendersSetLaterOnTheDeviceWins(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	if err := fixture.localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	device := testingPreferenceDevice(t, fixture)
	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	device.SetAlwaysUseExtenders(false)
	if device.GetAlwaysUseExtenders() || testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the device's later value did not win on the device and its strategy")
	}
	if fixture.localState.GetAlwaysUseExtenders() {
		t.Fatal("the device's later value was not saved over the account's")
	}
	testingJoinPreferenceDevice(t, device)
	if next := testingPreferenceDevice(t, fixture); next.GetAlwaysUseExtenders() {
		t.Fatal("the next device took the account's earlier value over the device's later one")
	}

	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	if err := localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	deviceRemote.SetAlwaysUseExtenders(false)
	if deviceRemote.GetAlwaysUseExtenders() {
		t.Fatal("the remote's later value does not read back")
	}
	syncRequest := deviceRemote.takeSyncRequest()
	if !syncRequest.State.AlwaysUseExtenders.IsSet || syncRequest.State.AlwaysUseExtenders.Value {
		t.Fatalf("the remote gives its device %+v, expected its later off", syncRequest.State.AlwaysUseExtenders)
	}
	waitForSavedSettingsTestSaves(t, networkSpace)
	if localState.GetAlwaysUseExtenders() {
		t.Fatal("the remote's later value was not kept over the account's")
	}
}

// The status the drawer reads carries the setting, and no extender reachable
// only while the setting is on, the strategy's last round reached none and no
// extender carries a live connection; it crosses the rpc as it is.
func TestExtenderStatusShowsAlwaysUseExtendersAndNoExtenderReachable(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	clientStrategy := testingAlwaysStrategy(fixture)

	status := device.GetExtenderStatus()
	if status.AlwaysUseExtenders || status.NoExtenderReachable {
		t.Fatalf("off: status %t %t, expected neither", status.AlwaysUseExtenders, status.NoExtenderReachable)
	}
	// a report while the setting is off is no report
	clientStrategy.ExtenderUnreachableMonitor().Set(true)
	if device.GetExtenderStatus().NoExtenderReachable {
		t.Fatal("off: no extender reachable shown with the setting off")
	}

	device.SetAlwaysUseExtenders(true)
	status = device.GetExtenderStatus()
	if !status.AlwaysUseExtenders || status.NoExtenderReachable {
		t.Fatalf("on, nothing tried yet: status %t %t, expected the setting alone", status.AlwaysUseExtenders, status.NoExtenderReachable)
	}
	clientStrategy.ExtenderUnreachableMonitor().Set(true)
	status = device.GetExtenderStatus()
	if !status.NoExtenderReachable || status.ActiveCount != 0 {
		t.Fatalf("on, a round reached no extender: no extender reachable %t with %d live, expected shown", status.NoExtenderReachable, status.ActiveCount)
	}
	crossed := newExtenderStatusRpc(status).toExtenderStatus()
	if !crossed.AlwaysUseExtenders || !crossed.NoExtenderReachable {
		t.Fatal("the rpc dropped the always use extenders fields")
	}
	clientStrategy.ExtenderUnreachableMonitor().Set(false)
	if device.GetExtenderStatus().NoExtenderReachable {
		t.Fatal("on, an extender reached: no extender reachable still shown")
	}
}

// A remote with the tunnel down queues the setting for its device and keeps
// the app's record, which the next remote queues in its first sync.
func TestDeviceRemoteQueuesAndSavesAlwaysUseExtenders(t *testing.T) {
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()

	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	if deviceRemote.GetAlwaysUseExtenders() {
		t.Fatal("on with nothing set, expected off")
	}
	deviceRemote.SetAlwaysUseExtenders(true)
	if !deviceRemote.GetAlwaysUseExtenders() {
		t.Fatal("the queued setting does not read back")
	}
	syncRequest := deviceRemote.takeSyncRequest()
	if !syncRequest.State.AlwaysUseExtenders.IsSet || !syncRequest.State.AlwaysUseExtenders.Value {
		t.Fatalf("the sync gives the device %+v, want on", syncRequest.State.AlwaysUseExtenders)
	}
	waitForSavedSettingsTestSaves(t, networkSpace)
	if alwaysUseExtenders, ok := localState.alwaysUseExtendersIfSet(); !ok || !alwaysUseExtenders {
		t.Fatal("the app's record was not saved")
	}

	next := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	if !next.GetAlwaysUseExtenders() {
		t.Fatal("the next remote does not read the saved setting with the tunnel down")
	}
	syncRequest = next.takeSyncRequest()
	if !syncRequest.State.AlwaysUseExtenders.IsSet || !syncRequest.State.AlwaysUseExtenders.Value {
		t.Fatal("the next device is not given the saved setting")
	}
}

// The window transports' policy while every dial goes through an extender:
// an h3 mode the user pinned, or an auto policy without h1, carries on h1; an
// auto policy with h1, and h1, are kept; off, every policy is the user's.
func TestWindowTransportPolicyWithAlwaysUseExtenders(t *testing.T) {
	auto := DefaultTransportSettings()
	autoWithoutH1 := DefaultTransportSettings()
	autoWithoutH1.AutoModePriorities = NewTransportModePriorityList()
	autoWithoutH1.AutoModePriorities.Add(&TransportModePriority{Mode: TransportModeH3, Priority: 1})
	cases := []struct {
		name     string
		mode     string
		settings *TransportSettings
		on       connect.TransportMode
	}{
		{name: "auto", settings: auto, on: connect.TransportModeAuto},
		{name: "h1", mode: TransportModeH1, on: connect.TransportModeH1},
		{name: "h3", mode: TransportModeH3, on: connect.TransportModeH1},
		{name: "dns", mode: TransportModeDns, on: connect.TransportModeH1},
		{name: "auto without h1", settings: autoWithoutH1, on: connect.TransportModeH1},
	}
	for _, c := range cases {
		settings := c.settings
		if settings == nil {
			settings = DefaultTransportSettings()
			settings.Mode = c.mode
		}
		offMode, offPreferences := windowTransportPolicy(settings, false)
		userMode, userPreferences := toConnectTransportPolicy(settings, false)
		if offMode != userMode || len(offPreferences) != len(userPreferences) {
			t.Errorf("%s off: %s, expected the user's %s", c.name, offMode, userMode)
		}
		onMode, onPreferences := windowTransportPolicy(settings, true)
		if onMode != c.on {
			t.Errorf("%s on: %s, expected %s", c.name, onMode, c.on)
		}
		if onMode == connect.TransportModeAuto {
			if _, ok := onPreferences[connect.TransportModeH1]; !ok {
				t.Errorf("%s on: an auto policy without h1", c.name)
			}
		}
	}
}

// Through the device rpc, the setter and getter reach the device and its
// strategy, and a sync applies the value a remote queued and reports the
// device's own back.
func TestDeviceLocalRpcCarriesAlwaysUseExtenders(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	_, client := testingPreferenceRpc(t, device)

	var void RpcVoid
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.SetAlwaysUseExtenders", true, &void); err != nil {
		t.Fatal(err)
	}
	if !device.GetAlwaysUseExtenders() || !testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the rpc setter did not reach the device and its strategy")
	}
	var alwaysUseExtenders bool
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.GetAlwaysUseExtenders", RpcNoArg(0), &alwaysUseExtenders); err != nil || !alwaysUseExtenders {
		t.Fatalf("the rpc getter read %t (%v), expected on", alwaysUseExtenders, err)
	}

	request := &DeviceRemoteSyncRequest{InstanceId: device.instanceId, RpcVersion: DeviceRpcVersion}
	// queued as a remote queues it (DeviceRemote.SetAlwaysUseExtenders)
	request.State.AlwaysUseExtenders.Set(false)
	response := &DeviceRemoteSyncResponse{}
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.Sync", request, response); err != nil || response.Error != "" {
		t.Fatalf("sync: %v %s", err, response.Error)
	}
	if device.GetAlwaysUseExtenders() || testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the sync did not apply the queued setting")
	}
	if !response.State.AlwaysUseExtenders.IsSet || response.State.AlwaysUseExtenders.Value {
		t.Fatalf("the sync reported %+v, expected the device's off", response.State.AlwaysUseExtenders)
	}
}

// The app process's own api calls follow the account's setting (owner,
// 2026-12-04): the space's strategy takes the account's setter with no device
// at all, and a sign-out turns it off; a write while signed out is dropped
// and changes nothing.
func TestAlwaysUseExtendersTheAppSpaceFollowsTheAccount(t *testing.T) {
	networkSpace, _ := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	if networkSpace.clientStrategy.AlwaysUseExtenders() {
		t.Fatal("the app space's strategy is on with nothing saved")
	}
	if err := localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	if !networkSpace.clientStrategy.AlwaysUseExtenders() {
		t.Fatal("the app space's strategy did not follow the account's setting")
	}
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if networkSpace.clientStrategy.AlwaysUseExtenders() {
		t.Fatal("the app space's strategy kept the setting past the sign-out")
	}
	if err := localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	if networkSpace.clientStrategy.AlwaysUseExtenders() {
		t.Fatal("a write while signed out reached the app space's strategy")
	}
}

// After an app restart -- a cold manager over the same directory, no device
// yet -- the space's strategy starts with the account's saved setting.
func TestAlwaysUseExtendersTheAppSpaceStartsWithTheSavedSetting(t *testing.T) {
	directory := t.TempDir()
	manager, fixture := testingPreferenceSpaceAt(t, directory)
	fixture.seedDistinctLogin(t)
	if err := fixture.localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	manager.Close()
	_, fresh := testingPreferenceSpaceAt(t, directory)
	if !testingAlwaysStrategy(fresh).AlwaysUseExtenders() {
		t.Fatal("after a restart the app space's strategy did not start with the saved setting")
	}
}

// What the app sets through a remote reaches the app process's own strategy
// too, on and off.
func TestAlwaysUseExtendersARemoteAppliesItToTheAppSpace(t *testing.T) {
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	deviceRemote.SetAlwaysUseExtenders(true)
	if !networkSpace.clientStrategy.AlwaysUseExtenders() {
		t.Fatal("the remote's setting did not reach the app space's strategy")
	}
	deviceRemote.SetAlwaysUseExtenders(false)
	if networkSpace.clientStrategy.AlwaysUseExtenders() {
		t.Fatal("the remote's off did not reach the app space's strategy")
	}
}

// A device running in the app's process takes a write of the account's
// setting, as its space's strategy does: the last write wins, the device's
// own or the account's.
func TestAlwaysUseExtendersARunningDeviceFollowsTheAccountsWrite(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	if err := fixture.localState.SetAlwaysUseExtenders(true); err != nil {
		t.Fatal(err)
	}
	if !device.GetAlwaysUseExtenders() || !testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the running device did not take the account's write")
	}
	device.SetAlwaysUseExtenders(false)
	if device.GetAlwaysUseExtenders() || testingAlwaysStrategy(fixture).AlwaysUseExtenders() {
		t.Fatal("the device's later value did not win")
	}
}

// A destination with no provider yet: discovery answers nothing until its
// request ends, so the window is built and mints no client.
type alwaysUseExtendersHeldDiscovery struct{}

func (*alwaysUseExtendersHeldDiscovery) FindProviders2(ctx context.Context, _ string, _ *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The mode the connected device's real window generator gives its transports.
// connect keeps a generator's policy to itself, so the mode is read by
// reflection, as TestDeviceLocalNetworkChangedRebasesMultiAndKicksExactlyOnce
// reads the multi client's liveness. Every write of it here runs on the
// test's goroutine before the read.
func testingWindowTransportMode(t *testing.T, device *DeviceLocal) connect.TransportMode {
	t.Helper()
	device.stateLock.Lock()
	generator := device.apiMultiClientGenerator
	device.stateLock.Unlock()
	if generator == nil {
		t.Fatal("the device built no api generator for its window")
	}
	mode := reflect.ValueOf(generator).Elem().FieldByName("platformTransportMode")
	if !mode.IsValid() || mode.Kind() != reflect.String {
		t.Fatal("the window generator no longer keeps platformTransportMode")
	}
	return connect.TransportMode(mode.String())
}

// With h3 pinned, the live window carries on h1 while every dial goes through
// an extender, since an h3 mode waits then (connect
// PlatformTransport.waitH3ExtenderPath): a destination built with the setting
// on gives its window h1, and turning the setting off and on again on the
// connected device moves the window to h3 and back to h1. Without the hand-off
// to the window (applyDestination, applyAlwaysUseExtenders) the window keeps
// h3, and its transports wait for good.
func TestAlwaysUseExtendersCarriesTheLiveWindowOnH1(t *testing.T) {
	testingPreserveCatalogGlobals(t)
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.ProviderDiscovery = &alwaysUseExtendersHeldDiscovery{}
	device := newSettingsOwnershipDevice(t, fixture, settings, false)
	upgradeMuxSettings := connect.DefaultUpgradeMuxSettings()
	upgradeMuxSettings.Dns = nil
	device.SetUpgradeMuxSettings(upgradeMuxSettings)
	device.SetTransportSettings(&TransportSettings{Mode: TransportModeH3})
	device.SetAlwaysUseExtenders(true)

	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	if mode := testingWindowTransportMode(t, device); mode != connect.TransportModeH1 {
		t.Fatalf("a window built with the setting on dials %s, expected h1 in place of the pinned h3", mode)
	}
	device.SetAlwaysUseExtenders(false)
	if mode := testingWindowTransportMode(t, device); mode != connect.TransportModeH3 {
		t.Fatalf("off: the live window dials %s, expected the pinned h3 again", mode)
	}
	device.SetAlwaysUseExtenders(true)
	if mode := testingWindowTransportMode(t, device); mode != connect.TransportModeH1 {
		t.Fatalf("on: the live window dials %s, expected h1 in place of the pinned h3", mode)
	}
}
