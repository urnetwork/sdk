package sdk

// The tunnel nat's flow cap follows the device's memory profile
// (tunnelNatMaxFlowCountForProfile).

import (
	"context"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A device in the low-memory tier, at or below LowMemoryDeviceTargetByteCount
// as the iOS extension and the hosted proxies are, holds up to 4,096 flows in
// its tunnel nat; a low profile above the tier, Android's 64 MiB, and the
// desktop keep connect's 16,384.
func TestDeviceLocalTunnelNatFlowCapFollowsTheMemoryProfile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, test := range []struct {
		what     string
		settings func() *DeviceLocalSettings
		want     int
	}{
		{"the low-memory tier", DefaultLowMemoryDeviceLocalSettings, 4 * 1024},
		{"a low profile at Android's 64 MiB", func() *DeviceLocalSettings {
			return defaultDeviceLocalSettingsWithProfile(64*1024*1024, true)
		}, connect.TunnelNatMaxFlowCount},
		{"the desktop", func() *DeviceLocalSettings {
			return defaultDeviceLocalSettingsForPlatform("darwin")
		}, connect.TunnelNatMaxFlowCount},
	} {
		networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
		if err != nil {
			t.Fatalf("%s: network space: %v", test.what, err)
		}
		settings := test.settings()
		settings.DisableLogging = true
		device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
		if err != nil {
			t.Fatalf("%s: device: %v", test.what, err)
		}
		got := device.tunnelNat.MaxFlowCount()
		device.Close()
		if got != test.want {
			t.Errorf("%s: the tunnel nat holds up to %d flows, want %d", test.what, got, test.want)
		}
	}
}
