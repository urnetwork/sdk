//go:build !ios

package sdk

import (
	"maps"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// testingCarrierEligibility is what connect admits of the policy's Auto modes
// for one carrier built with settings.
func testingCarrierEligibility(settings *connect.PlatformTransportSettings, policy *TransportSettings, provider bool) map[connect.TransportMode]bool {
	carrier := *settings
	carrier.ModePreferences = toConnectAutoModePreferences(policy, provider)
	return connect.PlatformTransportAutoEligibility(&carrier)
}

func testingEligibleModes(status *TransportStatus) map[connect.TransportMode]bool {
	modes := map[connect.TransportMode]bool{}
	for _, mode := range status.AutoEligibleModes.getAll() {
		modes[toConnectTransportMode(mode)] = true
	}
	return modes
}

// A device's transport statuses must say what its own carriers can do. The
// status took one h3 carrier's claim from the process budget and held it
// against the device's carrier budget, while the carriers take both from the
// device's target. With a process budget well above the device's target, the
// claim (an eighth of the process budget) was larger than the whole carrier
// budget (a quarter of the target), and Auto read as degraded by memory though
// h1 and h3 fit together.
func TestDeviceTransportStatusReadsTheClaimsOfTheDevicesCarriers(t *testing.T) {
	const mib = 1024 * 1024
	everyMode := []string{TransportModeH1, TransportModeH3, TransportModeDns, TransportModeDnsPump}
	cases := []struct {
		name         string
		process      ByteCount
		target       ByteCount
		mobile       bool
		wantDegraded bool
		wantModes    []string
	}{
		{"desktop base", 384 * mib, 128 * mib, false, false, everyMode},
		{"desktop large host", 768 * mib, 256 * mib, false, false, everyMode},
		{"desktop default target", 0, 20 * mib, false, false, everyMode},
		{"ios", 32 * mib, 32 * mib, true, false, everyMode},
		{"android", 64 * mib, 64 * mib, true, false, everyMode},
		{"low memory", 8 * mib, 8 * mib, true, false, everyMode},
		// an owner that really cannot hold both keeps its notice, whatever the
		// process has
		{"target below both claims", 384 * mib, 1 * mib, false, true, []string{TransportModeH1}},
	}
	fixture := testingAuthClientShapeSpace(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			connect.SetMemoryBudget(c.process)
			t.Cleanup(func() { connect.SetMemoryBudget(0) })
			device, provider := newWindowCarrierTierDevice(t, fixture, c.target, c.mobile)
			device.SetTransportSettings(DefaultTransportSettings())
			device.SetProviderTransportSettings(DefaultProviderTransportSettings())

			window := device.windowPlatformTransportSettings()
			t.Logf("window claims h1 %d and h3 %d, provider claims h1 %d and h3 %d, budget %d",
				window.H1MemoryReservationByteCount(), window.H3BudgetByteCount,
				provider.platformTransportSettings.H1MemoryReservationByteCount(),
				provider.platformTransportSettings.H3BudgetByteCount,
				device.platformTransportBudget.Stats().TotalByteCount)

			status := device.GetTransportStatus()
			assertTransportStatus(t, status, c.wantDegraded, c.wantModes)
			if got, want := testingEligibleModes(status), testingCarrierEligibility(window, device.GetTransportSettings(), false); !maps.Equal(got, want) {
				t.Fatalf("the status admits %v, the window carriers' own settings %v", got, want)
			}
			providerStatus := device.GetProviderTransportStatus()
			assertTransportStatus(t, providerStatus, c.wantDegraded, c.wantModes)
			if got, want := testingEligibleModes(providerStatus), testingCarrierEligibility(
				provider.platformTransportSettings, device.GetProviderTransportSettings(), true); !maps.Equal(got, want) {
				t.Fatalf("the status admits %v, the provider carriers' own settings %v", got, want)
			}
		})
	}
}
