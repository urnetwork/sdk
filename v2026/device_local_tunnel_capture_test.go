package sdk

import (
	"context"
	"fmt"
	"net"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A device on the ios memory profile with a provider, as the packet tunnel
// builds it. Its local route dials nothing off the machine.
func newTunnelCaptureTestDevice(
	t *testing.T,
	ctx context.Context,
	generatorFunc func(specs []*connect.ProviderSpec) connect.MultiClientGenerator,
) *DeviceLocal {
	t.Helper()
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.DisableLogging = true
	settings.LocalDialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			return nil, fmt.Errorf("the test dials nothing, refused %s %s", network, address)
		},
	}
	settings.GeneratorFunc = generatorFunc
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}
	device, err := newDeviceLocalWithOverridesForPlatform(
		networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId(), true,
	)
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	if device.provider == nil {
		t.Fatal("the device has no provider")
	}
	return device
}

// The ios state the owner reported (2026-11-30): connect off, provide mode
// network, and the tunnel up only to provide. A tunnel in that state takes
// none of the device's traffic, in every provide mode, so the traffic keeps
// its native path. The packet tunnel took it unconditionally before.
func TestTunnelCapturesNothingWhileOnlyProviding(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	device := newTunnelCaptureTestDevice(t, ctx, nil)
	defer device.Close()

	for _, provideMode := range []ProvideMode{ProvideModeNetwork, ProvideModePublic, ProvideModeNone} {
		device.SetProvideMode(provideMode)
		if device.GetProvideMode() != provideMode {
			t.Fatalf("provide mode %d did not apply", provideMode)
		}
		if !device.GetRouteLocal() || device.GetConnectEnabled() || device.GetConnectLocation() != nil {
			t.Fatalf("provide mode %d: not the provide-only state", provideMode)
		}
		if device.TunnelCapturesTraffic(false) {
			t.Errorf("provide mode %d, connect off, route local on: the tunnel takes the device's traffic", provideMode)
		}
	}
}

// The kill switch (route local off) and a connect intended still take the
// device's traffic with no destination, so it never leaves outside the tunnel
// in those states.
func TestTunnelCapturesWithKillSwitchOrConnectIntended(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	device := newTunnelCaptureTestDevice(t, ctx, nil)
	defer device.Close()
	device.SetProvideMode(ProvideModeNetwork)

	if !device.TunnelCapturesTraffic(true) {
		t.Errorf("a connect intended with no destination yet: the tunnel lets the device's traffic out")
	}

	device.SetRouteLocal(false)
	if device.GetRouteLocal() {
		t.Fatal("route local off did not apply")
	}
	for _, connectIntended := range []bool{false, true} {
		if !device.TunnelCapturesTraffic(connectIntended) {
			t.Errorf("kill switch on, connect intended %t: the tunnel lets the device's traffic out", connectIntended)
		}
	}

	device.SetRouteLocal(true)
	if device.TunnelCapturesTraffic(false) {
		t.Errorf("kill switch turned off again: the tunnel still takes the device's traffic")
	}
}

// A destination takes the device's traffic, and disconnecting while providing
// returns the tunnel to taking none of it.
func TestTunnelCapturesWhileConnectedAndNotAfterDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	providerClient, closeProvider := startEchoProviderClient(t, ctx)
	defer closeProvider()
	device := newTunnelCaptureTestDevice(t, ctx, func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
		return newMuxSecurityGenerator(providerClient)
	})
	defer device.Close()
	device.SetProvideMode(ProvideModeNetwork)

	device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})
	if !device.GetConnectEnabled() {
		t.Fatal("the destination did not apply")
	}
	if !device.TunnelCapturesTraffic(false) {
		t.Errorf("connected: the tunnel lets the device's traffic out")
	}

	device.SetConnectLocation(nil)
	if device.GetConnectEnabled() || device.GetConnectLocation() != nil {
		t.Fatal("the disconnect did not apply")
	}
	if device.TunnelCapturesTraffic(false) {
		t.Errorf("disconnected while providing: the tunnel takes the device's traffic")
	}
}
