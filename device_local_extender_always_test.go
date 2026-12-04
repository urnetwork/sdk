package sdk

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/urnetwork/connect"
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
// directory -- the constructor leaves it off, as it leaves every catalog
// preference, and Load turns it on again, in the device and the strategy.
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
	if restored.GetAlwaysUseExtenders() || testingAlwaysStrategy(fresh).AlwaysUseExtenders() {
		t.Fatal("the constructor restored the setting, which is Load's to apply")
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
// -- after a sign-out, whose wipe removes the record -- starts with the
// setting off, and does not inherit the last device's on.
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
