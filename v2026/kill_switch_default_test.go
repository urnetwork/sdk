package sdk

// The kill switch stays off by default (product decision 2026-10-02; owner,
// 2026-12-07: "It should never default to on"). The kill switch is route
// local off, so each default here is route local on: the device settings every
// app's device and remote start from, a new app device, the remote before it
// hears from a device, and the local state on a first install, with a record
// it cannot read or one from before the 2025-04-23 reset, and after a sign-out,
// which wipes the settings back to their defaults. Only the user turns it on.

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestKillSwitchDefaultsOffInTheDeviceSettings(t *testing.T) {
	remoteSettings := defaultDeviceRpcSettings()
	for name, settings := range map[string]*DeviceLocalSettings{
		"DefaultDeviceLocalSettings":          DefaultDeviceLocalSettings(),
		"DefaultLowMemoryDeviceLocalSettings": DefaultLowMemoryDeviceLocalSettings(),
		"the device remote's settings":        &remoteSettings.DeviceLocalSettings,
	} {
		if !settings.DefaultRouteLocal {
			t.Errorf("%s: DefaultRouteLocal is false, the kill switch on by default", name)
		}
	}
}

// A device built with a provider, as every app builds its device (the desktop
// and the phone memory profiles), starts with the kill switch off: route local
// on, and a tunnel up only to provide takes none of the device's traffic.
func TestKillSwitchDefaultsOffOnANewAppDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cases := []struct {
		name     string
		settings *DeviceLocalSettings
		mobile   bool
	}{
		{name: "desktop", settings: DefaultDeviceLocalSettings(), mobile: false},
		{name: "phone", settings: DefaultLowMemoryDeviceLocalSettings(), mobile: true},
	}
	for _, c := range cases {
		name := c.name
		settings := c.settings
		settings.DisableLogging = true
		settings.EnableRpc = false
		settings.LocalDialContextSettings = &connect.DialContextSettings{
			DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
				return nil, fmt.Errorf("the test dials nothing, refused %s %s", network, address)
			},
		}
		networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
		if err != nil {
			t.Fatalf("%s: network space: %v", name, err)
		}
		device, err := newDeviceLocalWithOverridesForPlatform(
			networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId(), c.mobile,
		)
		if err != nil {
			t.Fatalf("%s: new device: %v", name, err)
		}
		if device.provider == nil {
			device.Close()
			t.Fatalf("%s: the device has no provider", name)
		}
		if !device.GetRouteLocal() {
			t.Errorf("%s: a new app device starts with the kill switch on", name)
		}
		if device.TunnelCapturesTraffic(false) {
			t.Errorf("%s: a new app device's tunnel takes the device's traffic with connect off", name)
		}
		device.Close()
	}
}

// A remote that has not heard from its device, with nothing saved in the
// app's local state, answers the kill switch off.
func TestKillSwitchDefaultsOffOnANewDeviceRemote(t *testing.T) {
	deviceRemote := testingConnectStateRemoteWithoutListeners(t)
	if !deviceRemote.GetRouteLocal() {
		t.Fatal("a new device remote answers the kill switch on")
	}
}

// The local state answers the kill switch off with nothing saved (a first
// install), with a record it cannot read, and with only the record from before
// the 2025-04-23 reset (an upgrade). It keeps the user's choice, and a
// sign-out wipes it back to off.
func TestKillSwitchDefaultsOffInTheLocalState(t *testing.T) {
	space := testingAuthClientShapeSpace(t)
	space.seedDistinctLogin(t)
	localState := space.localState
	assertDefault := func(when string) {
		t.Helper()
		if routeLocal, set := localState.routeLocalIfSet(); !routeLocal || set {
			t.Fatalf("%s: route local %t saved %t, want the default: on and not saved", when, routeLocal, set)
		}
		if !localState.GetRouteLocal() {
			t.Fatalf("%s: the local state answers the kill switch on", when)
		}
	}
	assertDefault("a first install")

	// the record from before the reset is never read
	legacyPath := filepath.Join(localState.localStorageDir, ".route_local")
	if err := os.WriteFile(legacyPath, []byte("false"), LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
	assertDefault("an upgrade with the old record")

	path := filepath.Join(localState.localStorageDir, ".route_local-2")
	if err := os.WriteFile(path, []byte("on"), LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
	assertDefault("an unreadable record")

	if err := localState.SetRouteLocal(false); err != nil {
		t.Fatal(err)
	}
	if localState.GetRouteLocal() {
		t.Fatal("the user's kill switch on was not kept")
	}

	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	assertDefault("after a sign-out")
}
