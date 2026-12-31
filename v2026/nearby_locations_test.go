//go:build !ios

package sdk

// Nearby locations (owner, 2026-12-29): on by default, while the chosen city or
// region has no provider available the connection may use one in the same
// region, then the same country. The opt-out is stored, rides the performance
// profile to the device, and makes every find-providers2 request strict.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// On for a new account, and off until the user turns it on again: after a
// restart of the app too, and in the profile of every mode. The reset and a
// sign-out put it back on.
func TestNearbyLocationsAreOnUntilTurnedOff(t *testing.T) {
	directory := t.TempDir()
	open := func() *LocalState {
		localState := newLocalState(context.Background(), directory)
		t.Cleanup(localState.Close)
		return localState
	}
	profiles := func(localState *LocalState) []*PerformanceProfile {
		return []*PerformanceProfile{
			localState.BuildPerformanceProfile(WindowTypeAuto, false, false, true),
			localState.BuildPerformanceProfile(WindowTypeAuto, true, false, true),
			localState.BuildPerformanceProfile(WindowTypeQuality, false, false, false),
			localState.BuildPerformanceProfile(WindowTypeSpeed, true, true, true),
		}
	}
	requireNearby := func(localState *LocalState, want bool, when string) {
		t.Helper()
		if got := localState.GetUseNearbyLocations(); got != want {
			t.Fatalf("%s: nearby locations %t, want %t", when, got, want)
		}
		for i, profile := range profiles(localState) {
			if profile.StrictLocation == want {
				t.Fatalf("%s: profile %d strict %t", when, i, profile.StrictLocation)
			}
			profileJson, err := json.Marshal(profile)
			if err != nil {
				t.Fatal(err)
			}
			// on, a profile is what an sdk before the option built
			if sent := strings.Contains(string(profileJson), `"strict_location"`); sent == want {
				t.Fatalf("%s: profile %d is %s", when, i, profileJson)
			}
		}
	}

	localState := open()
	requireNearby(localState, true, "a new account")
	if err := localState.SetUseNearbyLocations(false); err != nil {
		t.Fatal(err)
	}
	requireNearby(localState, false, "turned off")
	saved, err := localState.SaveConnectOptionsPerformanceProfile(WindowTypeAuto, false, false)
	if err != nil || !saved.StrictLocation {
		t.Fatalf("the saved profile %+v, %v", saved, err)
	}

	localState.Close()
	localState = open()
	requireNearby(localState, false, "after a restart")
	// what the device itself starts with
	if profile := localState.GetPerformanceProfile(); !profile.StrictLocation {
		t.Fatalf("the profile after a restart %+v", profile)
	}

	if err := localState.SetUseNearbyLocations(true); err != nil {
		t.Fatal(err)
	}
	requireNearby(localState, true, "turned on again")

	for _, back := range []struct {
		name string
		run  func() error
	}{
		{name: "the reset", run: localState.ResetAdvancedToDefaults},
		{name: "a sign-out", run: localState.Logout},
	} {
		if err := localState.SetUseNearbyLocations(false); err != nil {
			t.Fatal(err)
		}
		requireNearby(localState, false, "before "+back.name)
		if err := back.run(); err != nil {
			t.Fatal(err)
		}
		requireNearby(localState, true, "after "+back.name)
	}
}

// The records an sdk before the option saved name no such value: they read as
// on, with the user's other settings as they were.
func TestRecordsFromBeforeNearbyLocationsReadAsOn(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	defer localState.Close()
	for name, record := range map[string]string{
		advancedProviderSettingsFileName: `{"max_providers":7,"residential_only":true}`,
		performanceProfileFileName:       `{"window_type":"speed","window_size":null,"allow_direct":true,"post_quantum_encryption":false,"residential_only":true,"PostQuantumDefaultVersion":1}`,
	} {
		if err := os.WriteFile(filepath.Join(localState.localStorageDir, name), []byte(record), LocalStorageFilePermissions); err != nil {
			t.Fatal(err)
		}
	}
	if !localState.GetUseNearbyLocations() {
		t.Fatal("a record from before the option turned nearby locations off")
	}
	if localState.GetMaxProviders() != 7 || !localState.GetResidentialOnly() {
		t.Fatalf("the other settings read %d, %t", localState.GetMaxProviders(), localState.GetResidentialOnly())
	}
	profile := localState.GetPerformanceProfile()
	if profile.StrictLocation || profile.WindowType != WindowTypeSpeed || !profile.AllowDirect || profile.PostQuantumEncryption || !profile.ResidentialOnly {
		t.Fatalf("the profile from before the option reads %+v", profile)
	}

	// a saved window the device refuses reads back in auto, with the opt-out
	refused := &PerformanceProfile{
		WindowType:     WindowTypeSpeed,
		WindowSize:     &WindowSizeSettings{WindowSizeMin: 4, WindowSizeMax: 1},
		StrictLocation: true,
	}
	if normal := normalizeSavedPerformanceProfile(refused); normal.WindowType != WindowTypeAuto || !normal.StrictLocation {
		t.Fatalf("a refused window reads back as %+v", normal)
	}
}

// A connected device follows the switch with the connection it has. With nearby
// locations no request is strict. Turned off, its next request is, at once,
// also while a search waits for candidates; turned on again, the next is not.
// Residential exits and a carrier ride beside it.
func TestDeviceAsksForTheChosenPlaceAloneWithoutNearbyLocations(t *testing.T) {
	requests := make(chan connect.FindProviders2Args, 1024)
	discovery := connectLocalDiscovery(func(args *connect.FindProviders2Args) *connect.FindProviders2Result {
		select {
		case requests <- *args:
		default:
		}
		return &connect.FindProviders2Result{Providers: []*connect.FindProvidersProvider{}, Carrier: args.Carrier}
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

	next := func(what string) connect.FindProviders2Args {
		t.Helper()
		select {
		case request := <-requests:
			return request
		case <-time.After(15 * time.Second):
			t.Fatalf("no request %s", what)
			return connect.FindProviders2Args{}
		}
	}
	// the requests that were out or already answered as the profile changed
	// come first
	nextStrict := func(strict bool, what string) {
		t.Helper()
		for next(what).Strict != strict {
		}
	}

	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, LocationType: LocationTypeCity}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	if next("for the location").Strict {
		t.Fatal("a device with the default profile asked strictly")
	}
	device.stateLock.Lock()
	generator := device.apiMultiClientGenerator
	device.stateLock.Unlock()
	generation := device.GetWindowStatus().ConnectionGeneration
	_, placeWithNearby := device.optimizePlace(device.GetPerformanceProfile())

	device.SetPerformanceProfile(&PerformanceProfile{
		WindowType: WindowTypeAuto, PostQuantumEncryption: true, StrictLocation: true,
	})
	if generator.ExitFilter() != (connect.ExitFilter{Strict: true}) {
		t.Fatalf("the live connection asks with %+v", generator.ExitFilter())
	}
	nextStrict(true, "after nearby locations were turned off")
	if _, place := device.optimizePlace(device.GetPerformanceProfile()); place == placeWithNearby {
		t.Fatal("an optimize result with nearby locations counts without them")
	}

	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto, PostQuantumEncryption: true})
	if generator.ExitFilter() != (connect.ExitFilter{}) {
		t.Fatalf("the live connection asks with %+v", generator.ExitFilter())
	}
	nextStrict(false, "after nearby locations were turned on again")

	device.SetPerformanceProfile(&PerformanceProfile{
		WindowType: WindowTypeAuto, PostQuantumEncryption: true, StrictLocation: true, ResidentialOnly: true, CarrierId: "carrier-a",
	})
	if want := (connect.ExitFilter{ExitClass: connect.ExitClassResidential, Carrier: "carrier-a", Strict: true}); generator.ExitFilter() != want {
		t.Fatalf("the live connection asks with %+v, want %+v", generator.ExitFilter(), want)
	}
	request := next("with residential exits")
	for request.ExitClass != connect.ExitClassResidential {
		request = next("with residential exits")
	}
	if !request.Strict || request.Carrier != "carrier-a" {
		t.Fatalf("the request with residential exits is strict %t, for the carrier %q", request.Strict, request.Carrier)
	}
	device.stateLock.Lock()
	live := device.apiMultiClientGenerator
	device.stateLock.Unlock()
	if live != generator || device.GetWindowStatus().ConnectionGeneration != generation {
		t.Fatal("the switch rebuilt the connection")
	}
}

// Unique IP carries the exit class and the carrier itself, so its filter has
// neither. The opt-out holds beside it.
func TestDeviceExitFilterWithoutNearbyLocations(t *testing.T) {
	cases := []struct {
		profile *PerformanceProfile
		want    connect.ExitFilter
	}{
		{profile: nil, want: connect.ExitFilter{}},
		{profile: DefaultPerformanceProfile(), want: connect.ExitFilter{}},
		{profile: &PerformanceProfile{StrictLocation: true}, want: connect.ExitFilter{Strict: true}},
		{
			profile: &PerformanceProfile{StrictLocation: true, UniqueIp: true, ResidentialOnly: true, CarrierId: "carrier-a"},
			want:    connect.ExitFilter{Strict: true},
		},
		{
			profile: &PerformanceProfile{UniqueIp: true, ResidentialOnly: true, CarrierId: "carrier-a"},
			want:    connect.ExitFilter{},
		},
	}
	for _, c := range cases {
		if got := deviceExitFilter(c.profile); got != c.want {
			t.Errorf("%+v: %+v, want %+v", c.profile, got, c.want)
		}
	}
}

// The opt-out crosses the device rpc with the profile: an app whose tunnel is
// another process, and ur.io with a hosted device, turn it off and on there.
func TestDeviceRemoteCarriesTheNearbyLocationsSwitch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, _, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(t, networkSpace, nil)
	for _, strict := range []bool{true, false} {
		profile := DefaultPerformanceProfile()
		profile.StrictLocation = strict
		deviceRemote.SetPerformanceProfile(profile)
		testingDeviceRemoteWritesDelivered(t, deviceRemote)
		if got := deviceLocal.GetPerformanceProfile(); got == nil || got.StrictLocation != strict {
			t.Fatalf("the device has %+v, want strict %t", got, strict)
		}
		if got := deviceRemote.GetPerformanceProfile(); got == nil || got.StrictLocation != strict {
			t.Fatalf("the remote reads %+v, want strict %t", got, strict)
		}
	}
}

// A hosted proxy made with the opt-out names it beside its location, and one
// made without it sends the request it sent before the field. Reads the sdk's
// pinned copy of the connect spec for the names.
func TestProxyDeviceStateStrictLocationWireName(t *testing.T) {
	spec := testSpecMap(
		t, readConnectSpecPin(t),
		"components", "schemas", "AuthNetworkClientArgs", "properties", "proxy_config", "properties", "initial_device_state", "properties",
	)
	if !slices.Contains(testSpecKeys(spec), "strict_location") {
		t.Fatal("the pinned connect spec has no strict_location")
	}
	for _, strict := range []bool{false, true} {
		stateJson, err := json.Marshal(&ProxyDeviceState{StrictLocation: strict})
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(stateJson, &fields); err != nil {
			t.Fatal(err)
		}
		if value, sent := fields["strict_location"]; sent != strict || strict && value != true {
			t.Fatalf("strict=%t: %s", strict, stateJson)
		}
	}
}
