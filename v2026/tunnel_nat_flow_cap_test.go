package sdk

// The tunnel nat's flow cap follows the device's memory: what its tunnel nat
// share holds (deviceTunnelNatSettings).

import (
	"context"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A device with a memory target charges its tunnel nat's flows to its share,
// a sixty-fourth of the target, at 448 bytes a flow with 576 bytes left for an
// open (connect DefaultTunnelNatSettings): 1,169 flows at the iOS extension's
// and the hosted proxies' 32 MiB, 2,339 at Android's 64 MiB. The desktop,
// off the low-memory policy, has no share and keeps connect's count cap of
// 16,384.
func TestDeviceLocalTunnelNatFlowCapFollowsTheMemoryProfile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, test := range []struct {
		what     string
		settings func() *DeviceLocalSettings
		want     int
	}{
		{"the low-memory tier", DefaultLowMemoryDeviceLocalSettings, 1169},
		{"a low profile at Android's 64 MiB", func() *DeviceLocalSettings {
			return defaultDeviceLocalSettingsWithProfile(64*1024*1024, true)
		}, 2339},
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
