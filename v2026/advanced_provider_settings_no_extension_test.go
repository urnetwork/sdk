//go:build !ios_extension

// The tests of advanced_provider_settings_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of advanced_provider_settings_test.go
// builds there.
package sdk

import (
	"reflect"
	"testing"
)

func testingSummaryKinds(items *AdvancedSummaryItemList) []string {
	kinds := []string{}
	for _, item := range items.getAll() {
		kinds = append(kinds, item.Kind)
	}
	return kinds
}

// With nothing chosen the profile is exactly the one every app built before the
// setting existed: Auto with no window, Web and Streaming 2 to 4, Fixed IP one
// exit. And nothing is summarized. Fixed IP in Auto (owner, 2026-12-08: "Allow
// it in Auto") is one exit too, with the window type left Auto.
func TestAdvancedDefaultsBuildTodaysProfiles(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if min, max := localState.GetMinProviders(), localState.GetMaxProviders(); min != 2 || max != 4 {
		t.Fatalf("defaults %d to %d", min, max)
	}
	if summary := localState.GetAdvancedSummary(); summary.Len() != 0 {
		t.Fatalf("defaults summarized as %v", testingSummaryKinds(summary))
	}
	cases := []struct {
		windowType string
		fixedIp    bool
		want       *PerformanceProfile
	}{
		{windowType: WindowTypeAuto, want: &PerformanceProfile{WindowType: WindowTypeAuto, PostQuantumEncryption: true}},
		{windowType: WindowTypeAuto, fixedIp: true, want: &PerformanceProfile{
			WindowType: WindowTypeAuto, PostQuantumEncryption: true,
			WindowSize: &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 1},
		}},
		{windowType: "", want: &PerformanceProfile{WindowType: WindowTypeAuto, PostQuantumEncryption: true}},
		{windowType: WindowTypeQuality, want: &PerformanceProfile{
			WindowType: WindowTypeQuality, PostQuantumEncryption: true,
			WindowSize: &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 4},
		}},
		{windowType: WindowTypeSpeed, want: &PerformanceProfile{
			WindowType: WindowTypeSpeed, PostQuantumEncryption: true,
			WindowSize: &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 4},
		}},
		{windowType: WindowTypeQuality, fixedIp: true, want: &PerformanceProfile{
			WindowType: WindowTypeQuality, PostQuantumEncryption: true,
			WindowSize: &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 1},
		}},
		{windowType: WindowTypeSpeed, fixedIp: true, want: &PerformanceProfile{
			WindowType: WindowTypeSpeed, PostQuantumEncryption: true,
			WindowSize: &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 1},
		}},
	}
	for _, c := range cases {
		got := localState.BuildPerformanceProfile(c.windowType, c.fixedIp, false, true)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q fixed=%t: built %+v %+v, want %+v %+v", c.windowType, c.fixedIp, got, got.WindowSize, c.want, c.want.WindowSize)
		}
		if err := validatePerformanceProfile(got); err != nil {
			t.Errorf("%q fixed=%t: the device refuses the built profile: %v", c.windowType, c.fixedIp, err)
		}
		if IsFixedIpPerformanceProfile(got) != c.fixedIp {
			t.Errorf("%q fixed=%t: reads back as fixed ip %t", c.windowType, c.fixedIp, IsFixedIpPerformanceProfile(got))
		}
	}
	allowDirect := localState.BuildPerformanceProfile(WindowTypeAuto, false, true, false)
	if !allowDirect.AllowDirect || allowDirect.PostQuantumEncryption {
		t.Fatalf("the orthogonal options did not carry: %+v", allowDirect)
	}
}

// The chosen counts make Web and Streaming's window, and are summarized.
func TestAdvancedProvidersMakeTheWebAndStreamingWindow(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetMinProviders(3); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetMaxProviders(6); err != nil {
		t.Fatal(err)
	}
	profile := localState.BuildPerformanceProfile(WindowTypeQuality, false, false, true)
	if profile.WindowSize.WindowSizeMin != 3 || profile.WindowSize.WindowSizeMax != 6 {
		t.Fatalf("web window %+v", profile.WindowSize)
	}
	// Fixed IP is one exit whatever the counts
	if fixed := localState.BuildPerformanceProfile(WindowTypeSpeed, true, false, true); !IsFixedIpPerformanceProfile(fixed) {
		t.Fatalf("fixed ip window %+v", fixed.WindowSize)
	}
	summary := localState.GetAdvancedSummary()
	if summary.Len() != 1 {
		t.Fatalf("summary %v", testingSummaryKinds(summary))
	}
	if item := summary.Get(0); item.Kind != AdvancedSummaryKindProviders || item.MinProviders != 3 || item.MaxProviders != 6 {
		t.Fatalf("summary item %+v", item)
	}
}

// A count back at its default is no choice, the fewest and the most alike
// (owner, 2026-12-08: the chip must clear when the values return to their
// defaults): stored as none, it summarizes nothing, and Auto keeps its own
// window sizes. A most stepped up and back to 4 had stayed a choice, the chip
// "2–4 providers" over the editor's defaults, and Auto held to 4.
func TestAdvancedCountsBackAtTheirDefaultsAreNoChoice(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	steps := []func() error{
		func() error { return localState.SetMinProviders(3) },
		func() error { return localState.SetMinProviders(2) },
		func() error { return localState.SetMaxProviders(5) },
		func() error { return localState.SetMaxProviders(4) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if summary := localState.GetAdvancedSummary(); summary.Len() != 0 {
		t.Fatalf("the default counts summarized as %v", testingSummaryKinds(summary))
	}
	if profile := localState.BuildPerformanceProfile(WindowTypeAuto, false, false, true); profile.AutoWindowSizeLimit != 0 {
		t.Fatalf("the default most limits auto to %d", profile.AutoWindowSizeLimit)
	}
	if localState.GetMinProviders() != 2 || localState.GetMaxProviders() != 4 {
		t.Fatalf("the counts read %d to %d", localState.GetMinProviders(), localState.GetMaxProviders())
	}
}

// Every setting is summarized in the editor's order, the excluded exit
// locations by their count; the reset puts every advanced setting back and
// leaves the excluded list alone.
func TestAdvancedSummaryAndReset(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	places := testingNewExitPlaces()
	backup := testingNewExitPlaces().region
	steps := []func() error{
		func() error { return localState.SetPostQuantumEncryption(false) },
		func() error { return localState.SetUseNearbyLocations(false) },
		func() error { return localState.SetFixedIpBackup(backup) },
		func() error { return localState.AddExcludedExitLocation(places.region) },
		func() error { return localState.AddExcludedExitLocation(places.otherCountry) },
		func() error { return localState.SetCarrier("carrier-a", "Carrier A") },
		func() error { return localState.SetUniqueIp(true) },
		func() error { return localState.SetResidentialOnly(true) },
		func() error { return localState.SetMaxProviders(6) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	summary := localState.GetAdvancedSummary()
	want := []string{
		AdvancedSummaryKindProviders,
		AdvancedSummaryKindResidentialOnly,
		AdvancedSummaryKindUniqueIp,
		AdvancedSummaryKindCarrier,
		AdvancedSummaryKindExcludedLocations,
		AdvancedSummaryKindFixedIpBackup,
		AdvancedSummaryKindNearbyLocationsOff,
		AdvancedSummaryKindPostQuantumOff,
	}
	if kinds := testingSummaryKinds(summary); !reflect.DeepEqual(kinds, want) {
		t.Fatalf("summary %v, want %v", kinds, want)
	}
	if item := summary.Get(3); item.CarrierId != "carrier-a" || item.CarrierName != "Carrier A" {
		t.Fatalf("carrier item %+v", item)
	}
	if item := summary.Get(4); item.Count != 2 {
		t.Fatalf("excluded item %+v", item)
	}
	if item := summary.Get(5); item.FixedIpBackup == nil || item.FixedIpBackup.ConnectLocationId.Cmp(backup.ConnectLocationId) != 0 {
		t.Fatalf("backup item %+v", item)
	}
	if backup := localState.GetFixedIpBackup(); backup.ProviderCount != 0 || backup.Name != "Region B" {
		t.Fatalf("the backup is stored as %+v", backup)
	}

	if err := localState.ResetAdvancedToDefaults(); err != nil {
		t.Fatal(err)
	}
	if kinds := testingSummaryKinds(localState.GetAdvancedSummary()); !reflect.DeepEqual(kinds, []string{AdvancedSummaryKindExcludedLocations}) {
		t.Fatalf("after the reset the summary is %v", kinds)
	}
	if localState.GetResidentialOnly() || localState.GetUniqueIp() || localState.GetCarrierId() != "" ||
		localState.GetCarrierName() != "" || localState.GetFixedIpBackup() != nil ||
		localState.GetMinProviders() != 2 || localState.GetMaxProviders() != 4 {
		t.Fatal("the reset left a setting")
	}
}

// The listener hears each change, of the settings and of the excluded list
// their summary counts, and a sign-out; never an unchanged write.
func TestAdvancedListenerHearsEachChange(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	listener := &testingAdvancedListener{}
	sub := localState.AddAdvancedProviderSettingsChangeListener(listener)
	defer sub.Close()
	places := testingNewExitPlaces()
	steps := []struct {
		name    string
		step    func() error
		changes int64
	}{
		{name: "residential on", step: func() error { return localState.SetResidentialOnly(true) }, changes: 1},
		{name: "residential on again", step: func() error { return localState.SetResidentialOnly(true) }, changes: 0},
		{name: "default fewest", step: func() error { return localState.SetMinProviders(2) }, changes: 0},
		{name: "exclude", step: func() error { return localState.AddExcludedExitLocation(places.country) }, changes: 1},
		{name: "exclude again", step: func() error { return localState.AddExcludedExitLocation(places.country) }, changes: 0},
		{name: "include", step: func() error { return localState.RemoveExcludedExitLocation(places.country) }, changes: 1},
		{name: "favorite", step: func() error { return localState.AddFavoriteLocation(places.city) }, changes: 0},
		{name: "reset", step: localState.ResetAdvancedToDefaults, changes: 1},
		{name: "reset again", step: localState.ResetAdvancedToDefaults, changes: 0},
		{name: "unique on", step: func() error { return localState.SetUniqueIp(true) }, changes: 1},
		{name: "sign out", step: localState.Logout, changes: 1},
	}
	for _, step := range steps {
		before := listener.count.Load()
		if err := step.step(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if changes := listener.count.Load() - before; changes != step.changes {
			t.Fatalf("%s: heard %d changes, want %d", step.name, changes, step.changes)
		}
	}
}
