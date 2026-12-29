//go:build !ios

package sdk

import (
	"context"
	"net"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A device of the tier with a provider whose producers are joined, given the
// three control paths of a provider with v4 and v6 platform urls, for the
// pure accounting the capacity reads.
func newWindowCarrierTierDevice(t *testing.T, fixture *testingAuthClientShape, target ByteCount, mobile bool) (*DeviceLocal, *deviceLocalProvider) {
	t.Helper()
	settings := DefaultDeviceLocalSettings()
	if mobile {
		settings = DefaultLowMemoryDeviceLocalSettings()
	} else {
		settings.LowMemoryProfile = false
	}
	settings.MemoryTargetByteCount = target
	settings.DisableLogging = true
	settings.ProviderDiscovery = &heldH3PolicyDiscovery{}
	settings.ProviderDialContextSettings = &connect.DialContextSettings{
		DialContext:       func(context.Context, string, string) (net.Conn, error) { return nil, context.Canceled },
		PacketConnFactory: func(context.Context) (net.PacketConn, error) { return nil, context.Canceled },
	}
	device := newSettingsOwnershipDevice(t, fixture, settings, mobile)
	device.SetProvideMode(ProvideModeNone)
	provider := device.provider
	if provider == nil {
		t.Fatal("real constructor omitted the provider control owner")
	}
	if err := provider.CloseAndWait(t.Context()); err != nil {
		t.Fatal(err)
	}
	provider.platformUrlV4 = "wss://control-v4.example"
	provider.platformUrlV6 = "wss://control-v6.example"
	return device, provider
}

// The window carrier capacity at each tier's real carrier budget, and the
// windows each tier configures: the carriers its budget holds in window
// transport claims beside the provider's three control paths (its standby,
// v4 and v6), within its slots. Every tier's windows ask for more than that,
// or leave one carrier at most for a candidate:
//
//	tier              carriers  provider  windows   configured (quality, speed, limited)
//	desktop 20 MiB    9         3         6         6, 1, 6
//	macOS 128 MiB     16        3         13        6, 1, 6 (no candidate)
//	28 MiB            11        3         8         4, 1, 2 (one candidate)
//	iOS, low 32 MiB   12        3         9         5, 1, 2 (one candidate)
//	phone 48 MiB      15        3         12        8, 2, 8
//	Android 64 MiB    16        3         13        10, 2, 10 (the S21)
//
// The desktop's carriers are bytes (a quarter of its target in claims) and
// its 16 slots; a phone's slots never bind before its bytes.
func TestDeviceWindowCarrierCapacityAtEachTier(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	for _, c := range []struct {
		name   string
		target ByteCount
		mobile bool
		// capacities with window transports on Auto: with no provider, with
		// the provider's paths on Auto (h1 control); with window transports
		// on h3 and the provider's paths on Auto
		none, auto, h3 int
	}{
		{"desktop", 20 * 1024 * 1024, false, 9, 6, 3},
		// a desktop's h3 claim at a large target is 16 MiB: one fits
		{"macOS", 128 * 1024 * 1024, false, 16, 13, 1},
		// the iOS packet tunnel's target from 2026-12-15 to 2026-12-17 (28/32)
		{"28 MiB", 28 * 1024 * 1024, true, 11, 8, 5},
		// the iOS packet tunnel's (32/32, owner 2026-12-17) and the hosted proxies'
		{"iOS and low 32 MiB", 32 * 1024 * 1024, true, 12, 9, 7},
		{"phone 48 MiB", 48 * 1024 * 1024, true, 15, 12, 10},
		{"Android", 64 * 1024 * 1024, true, 16, 13, 14},
	} {
		t.Run(c.name, func(t *testing.T) {
			device, provider := newWindowCarrierTierDevice(t, fixture, c.target, c.mobile)
			stats := device.platformTransportBudget.Stats()
			window := newDeviceLocalPlatformTransportSettingsForProfile(c.target, nil, nil, "", "", device.settings.LowMemoryProfile, nil)
			h1 := window.H1MemoryReservationByteCount()
			h3 := window.H3MemoryReservationByteCount(connect.TransportModeH3, device.clientStrategy)
			providerTransport := newDeviceLocalPlatformTransportSettingsForProfile(c.target, nil, nil, "", "",
				mobileRuntime() || device.transferMemory != nil, nil)
			control := 3 * providerTransport.H1MemoryReservationByteCount()
			// the arithmetic the capacity must agree with
			fit := func(claim connect.ByteCount, controlBytes connect.ByteCount, controlSlots int) int {
				capacity := int(max(0, stats.TotalByteCount-controlBytes) / claim)
				return max(1, min(capacity, stats.MaxTransportCount-controlSlots))
			}
			if fit(h1, 0, 0) != c.none || fit(h1, control, 3) != c.auto || fit(h3, control, 3) != c.h3 {
				t.Fatalf("claims fit %d/%d/%d, want %d/%d/%d (budget %d, %d slots, h1 %d, h3 %d, control %d)",
					fit(h1, 0, 0), fit(h1, control, 3), fit(h3, control, 3), c.none, c.auto, c.h3,
					stats.TotalByteCount, stats.MaxTransportCount, h1, h3, control)
			}
			capacity := func(mode TransportMode, withProvider bool) int {
				device.preferenceMutationLock.Lock()
				defer device.preferenceMutationLock.Unlock()
				func() {
					device.stateLock.Lock()
					defer device.stateLock.Unlock()
					device.transportSettings = normalizeTransportSettings(&TransportSettings{Mode: mode}, false)
					device.providerTransportSettings = normalizeTransportSettings(&TransportSettings{Mode: TransportModeAuto}, true)
					device.provider = nil
					if withProvider {
						device.provider = provider
					}
				}()
				return device.windowCarrierCapacityWithLock()
			}
			none := capacity(TransportModeAuto, false)
			auto := capacity(TransportModeAuto, true)
			h1Mode := capacity(TransportModeH1, true)
			h3Mode := capacity(TransportModeH3, true)
			if none != c.none || auto != c.auto || h1Mode != c.auto || h3Mode != c.h3 {
				t.Fatalf("capacities none %d, auto %d, h1 %d, h3 %d, want %d, %d, %d, %d",
					none, auto, h1Mode, h3Mode, c.none, c.auto, c.auto, c.h3)
			}

			multiClientSettings := connect.DefaultMultiClientSettings()
			applyMobileLowMemoryMultiClientSettingsForPlatform(multiClientSettings, c.target, c.mobile)
			applyMobileLimitedWindowSettingsForPlatform(multiClientSettings,
				device.settings.lowMemoryLimitedWindowSizeMax, device.settings.lowMemoryLimitedWindowSizeFraction,
				c.target, c.mobile)
			quality := multiClientSettings.WindowSizes[connect.WindowTypeQuality]
			speed := multiClientSettings.WindowSizes[connect.WindowTypeSpeed]
			limited := int(multiClientSettings.LimitedWindowSizeFraction * float64(max(quality.WindowSizeMax, speed.WindowSizeMax)))
			t.Logf("budget %d with %d slots; h1 claim %d, h3 claim %d, control %d; window carriers %d with the provider, %d without; configured quality %d, speed %d, limited %d",
				stats.TotalByteCount, stats.MaxTransportCount, h1, h3, control, auto, none,
				quality.WindowSizeMin, speed.WindowSizeMin, limited)
		})
	}
}

// The device builds its multi client with the window carrier capacity, and a
// change of the window transport mode, which changes the window claim,
// reaches the live multi client. Before, the device never told its multi
// client how many carriers its windows could hold, and the windows took more
// than the budget left them.
func TestDeviceMultiClientTakesTheWindowCarrierCapacity(t *testing.T) {
	const target = 64 * 1024 * 1024
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.MemoryTargetByteCount = target
	settings.DisableLogging = true
	settings.ProviderDiscovery = &heldH3PolicyDiscovery{}
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	upgrade := connect.DefaultUpgradeMuxSettings()
	upgrade.Dns = nil
	device.SetUpgradeMuxSettings(upgrade)
	device.SetTransportSettings(&TransportSettings{Mode: TransportModeH1})
	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	device.stateLock.Lock()
	multi, ok := device.remoteUserNatClient.(*connect.RemoteUserNatMultiClient)
	provider := device.provider
	device.stateLock.Unlock()
	if !ok {
		t.Fatal("real SDK destination did not construct a multi-client")
	}
	if provider == nil {
		t.Fatal("real constructor omitted the provider control owner")
	}
	expected := func() int {
		device.preferenceMutationLock.Lock()
		defer device.preferenceMutationLock.Unlock()
		return device.windowCarrierCapacityWithLock()
	}
	// h1: the budget's 16 MiB in h1 claims beside the provider's control path
	h1Capacity := expected()
	stats := device.platformTransportBudget.Stats()
	window := newDeviceLocalPlatformTransportSettingsForProfile(target, nil, nil, "", "", true, nil)
	if want := int(stats.TotalByteCount/window.H1MemoryReservationByteCount()) - 1; h1Capacity != want {
		t.Fatalf("h1 capacity %d, want %d: the budget's h1 claims beside the provider's one control path", h1Capacity, want)
	}
	if multi.WindowCarrierCapacity() != h1Capacity {
		t.Fatalf("the multi client was built with a window carrier capacity of %d, want %d", multi.WindowCarrierCapacity(), h1Capacity)
	}

	device.SetTransportSettings(&TransportSettings{Mode: TransportModeH3})
	h3Capacity := expected()
	if h3Capacity == h1Capacity {
		t.Fatalf("h3 claims fit as many carriers as h1 claims (%d): the mode change proves nothing", h3Capacity)
	}
	device.stateLock.Lock()
	same := device.remoteUserNatClient == connect.UserNatClient(multi)
	device.stateLock.Unlock()
	if !same {
		t.Fatal("the mode change replaced the multi client")
	}
	if multi.WindowCarrierCapacity() != h3Capacity {
		t.Fatalf("after the change to h3 the multi client's capacity is %d, want %d", multi.WindowCarrierCapacity(), h3Capacity)
	}
}
