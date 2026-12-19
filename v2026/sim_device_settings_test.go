//go:build !sdk_mobile_bind

package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestSimClientGeneratorSettingsPinsLocalWebSocket(t *testing.T) {
	settings := newSimClientGeneratorSettings()
	if settings.PlatformTransportMode != connect.TransportModeH1 {
		t.Fatalf("simulator platform mode = %q, want %q", settings.PlatformTransportMode, connect.TransportModeH1)
	}

	settings.PlatformTransportMode = connect.TransportModeH3
	if next := newSimClientGeneratorSettings(); next.PlatformTransportMode != connect.TransportModeH1 {
		t.Fatalf("new simulator platform mode = %q after prior mutation, want %q", next.PlatformTransportMode, connect.TransportModeH1)
	}
}

func TestSimClientGeneratorSettingsIsolatePlatformTransportBudget(t *testing.T) {
	first := newSimClientGeneratorSettings()
	second := newSimClientGeneratorSettings()
	if first.PlatformTransportSettingsGenerator == nil || second.PlatformTransportSettingsGenerator == nil {
		t.Fatal("simulator platform settings generator is nil")
	}

	firstWindow := first.PlatformTransportSettingsGenerator()
	firstNextWindow := first.PlatformTransportSettingsGenerator()
	secondWindow := second.PlatformTransportSettingsGenerator()
	if firstWindow.PlatformTransportBudget == nil || secondWindow.PlatformTransportBudget == nil {
		t.Fatal("simulator platform transport budget is nil")
	}
	if firstWindow.PlatformTransportBudget != firstNextWindow.PlatformTransportBudget {
		t.Fatal("windows from one simulated device do not share a transport budget")
	}
	if firstWindow.PlatformTransportBudget == secondWindow.PlatformTransportBudget {
		t.Fatal("independent simulated devices share a transport budget")
	}

	defaultStats := connect.DefaultPlatformTransportBudget().Stats()
	firstStats := firstWindow.PlatformTransportBudget.Stats()
	if firstStats.TotalByteCount != defaultStats.TotalByteCount ||
		firstStats.MaxTransportCount != defaultStats.MaxTransportCount {
		t.Fatalf(
			"simulator budget = (%d bytes, %d transports), want (%d bytes, %d transports)",
			firstStats.TotalByteCount,
			firstStats.MaxTransportCount,
			defaultStats.TotalByteCount,
			defaultStats.MaxTransportCount,
		)
	}
}

func TestSimProviderSettingsIsolatePlatformTransportBudget(t *testing.T) {
	first := newSimProviderPlatformTransportSettings(connect.NewNoopLogger())
	second := newSimProviderPlatformTransportSettings(connect.NewNoopLogger())
	if first.PlatformTransportBudget == nil || second.PlatformTransportBudget == nil {
		t.Fatal("simulator provider platform transport budget is nil")
	}
	if first.PlatformTransportBudget == second.PlatformTransportBudget {
		t.Fatal("independent simulated providers share a transport budget")
	}

	defaultStats := connect.DefaultPlatformTransportBudget().Stats()
	firstStats := first.PlatformTransportBudget.Stats()
	if firstStats.TotalByteCount != defaultStats.TotalByteCount ||
		firstStats.MaxTransportCount != defaultStats.MaxTransportCount {
		t.Fatalf(
			"simulator provider budget = (%d bytes, %d transports), want (%d bytes, %d transports)",
			firstStats.TotalByteCount,
			firstStats.MaxTransportCount,
			defaultStats.TotalByteCount,
			defaultStats.MaxTransportCount,
		)
	}
}

func TestCloneSimMultiClientSettingsOwnsWindowMap(t *testing.T) {
	source := connect.DefaultMultiClientSettings()
	cloned := cloneSimMultiClientSettings(source)
	quality := cloned.WindowSizes[connect.WindowTypeQuality]
	quality.WindowSizeMin = 9
	cloned.WindowSizes[connect.WindowTypeQuality] = quality

	if source.WindowSizes[connect.WindowTypeQuality].WindowSizeMin == 9 {
		t.Fatal("cloned simulator settings alias the caller's window map")
	}
	if cloned.SequenceBufferSize != source.SequenceBufferSize {
		t.Fatal("cloned simulator settings lost scalar fields")
	}
}

// A simulated device builds its multi client with the window carrier capacity
// its own budget holds, as a device does (device_local_window_carriers.go):
// the h1 claims of its windows' transports within the budget's slots, with no
// provider control carrier beside them, since its provider has a budget of
// its own. A capacity the simulation sets stands. Before, the simulator's
// windows were unbounded by carriers while devices' were bounded.
func TestSimClientTakesTheWindowCarrierCapacity(t *testing.T) {
	budget := newSimPlatformTransportBudget()
	stats := budget.Stats()
	claim := connect.DefaultPlatformTransportSettings().H1MemoryReservationByteCount()
	want := min(int(stats.TotalByteCount/claim), stats.MaxTransportCount)
	if got := simWindowCarrierCapacity(budget); got != want || got <= 0 {
		t.Fatalf("simulated window carriers %d, want %d: the budget's %d bytes in %d-byte claims within %d slots",
			got, want, stats.TotalByteCount, claim, stats.MaxTransportCount)
	}

	newClient := func(settings *connect.MultiClientSettings) *SimClient {
		client, err := NewSimClient(t.Context(), &SimClientConfig{
			// nothing listens: discovery fails in the background
			ApiUrl:              "http://127.0.0.1:1",
			PlatformUrl:         "ws://127.0.0.1:1",
			ClientId:            connect.NewId(),
			MultiClientSettings: settings,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		return client
	}
	if got := newClient(nil).MultiClient().WindowCarrierCapacity(); got != want {
		t.Fatalf("the simulated multi client's window carrier capacity is %d, want %d", got, want)
	}
	settings := connect.DefaultMultiClientSettings()
	settings.WindowCarrierCapacity = 5
	if got := newClient(settings).MultiClient().WindowCarrierCapacity(); got != 5 {
		t.Fatalf("a simulation's own capacity became %d, want its 5", got)
	}
}
