//go:build !ios_extension

package sdk

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
)

type testingAdvancedListener struct {
	count atomic.Int64
}

func (self *testingAdvancedListener) AdvancedProviderSettingsChanged() {
	self.count.Add(1)
}

func testingAdvancedLocalState(t *testing.T) *LocalState {
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)
	return localState
}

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

// Only Fixed IP makes a window of one exit: the most is at least 2 and the
// fewest at least 1; both stop at the bound; moving one past the other moves
// the other with it.
func TestAdvancedProviderBounds(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	upper := localState.GetMaxProvidersUpperBound()
	if localState.GetMinProvidersLowerBound() != 1 || localState.GetMaxProvidersLowerBound() != 2 ||
		localState.GetMinProvidersUpperBound() != upper || upper < 4 {
		t.Fatalf("bounds %d-%d, %d-%d", localState.GetMinProvidersLowerBound(), localState.GetMinProvidersUpperBound(),
			localState.GetMaxProvidersLowerBound(), upper)
	}
	steps := []struct {
		name    string
		set     func() error
		wantMin int
		wantMax int
	}{
		{name: "max to 1", set: func() error { return localState.SetMaxProviders(1) }, wantMin: 2, wantMax: 2},
		{name: "min to 0", set: func() error { return localState.SetMinProviders(0) }, wantMin: 1, wantMax: 2},
		{name: "min past max", set: func() error { return localState.SetMinProviders(5) }, wantMin: 5, wantMax: 5},
		{name: "max below min", set: func() error { return localState.SetMaxProviders(3) }, wantMin: 3, wantMax: 3},
		{name: "max past bound", set: func() error { return localState.SetMaxProviders(upper + 7) }, wantMin: 3, wantMax: upper},
		{name: "min past bound", set: func() error { return localState.SetMinProviders(upper + 1) }, wantMin: upper, wantMax: upper},
	}
	for _, step := range steps {
		if err := step.set(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		min, max := localState.GetMinProviders(), localState.GetMaxProviders()
		if min != step.wantMin || max != step.wantMax {
			t.Fatalf("%s: %d to %d, want %d to %d", step.name, min, max, step.wantMin, step.wantMax)
		}
		profile := localState.BuildPerformanceProfile(WindowTypeQuality, false, false, true)
		if IsFixedIpPerformanceProfile(profile) {
			t.Fatalf("%s: the advanced counts made a fixed ip window", step.name)
		}
		if err := validatePerformanceProfile(profile); err != nil {
			t.Fatalf("%s: the device refuses the built profile: %v", step.name, err)
		}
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

// A record an earlier sdk saved with the most back at its default reads as no
// choice of it, the counts read as before.
func TestAdvancedStoredMostAtItsDefaultReadsAsNone(t *testing.T) {
	settings := advancedProviderSettingsSettingsForPlatform("android")
	alone := advancedProviderSettings{MaxProviders: 4}.normal(settings)
	if alone.providersChosen() {
		t.Fatalf("a stored most of 4 reads as a choice: %+v", alone)
	}
	withFewest := advancedProviderSettings{MinProviders: 3, MaxProviders: 4}.normal(settings)
	if withFewest.MinProviders != 3 || withFewest.MaxProviders != 0 {
		t.Fatalf("normal %+v", withFewest)
	}
	if withFewest.minProviders(settings) != 3 || withFewest.maxProviders(settings) != 4 {
		t.Fatalf("effective %d to %d", withFewest.minProviders(settings), withFewest.maxProviders(settings))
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

// Best available cannot be a backup, and is refused without a change.
func TestAdvancedFixedIpBackupRefusesBestAvailable(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	listener := &testingAdvancedListener{}
	sub := localState.AddAdvancedProviderSettingsChangeListener(listener)
	defer sub.Close()
	bestAvailable := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	if err := localState.SetFixedIpBackup(bestAvailable); err == nil {
		t.Fatal("best available was accepted")
	}
	exit := &ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: NewId()}, Name: "an exit"}
	if err := localState.SetFixedIpBackup(exit); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetFixedIpBackup(nil); err != nil {
		t.Fatal(err)
	}
	if listener.count.Load() != 2 || localState.GetFixedIpBackup() != nil {
		t.Fatalf("heard %d changes, backup %+v", listener.count.Load(), localState.GetFixedIpBackup())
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

// A sign-out removes the settings with the account's others, and a write while
// signed out is dropped, as the profile's is.
func TestAdvancedSettingsGoWithTheAccount(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetMaxProviders(7); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetResidentialOnly(true); err != nil {
		t.Fatal(err)
	}
	if keptAcrossSignOut(advancedProviderSettingsFileName) {
		t.Fatal("a sign-out keeps the advanced settings")
	}
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if localState.GetMaxProviders() != 4 || localState.GetResidentialOnly() {
		t.Fatal("the settings outlived the sign-out")
	}
	if err := localState.SetUniqueIp(true); err != nil {
		t.Fatal(err)
	}
	if localState.GetUniqueIp() {
		t.Fatal("a write while signed out was kept")
	}
}

// iOS's packet tunnel device runs the 32 MiB policy (32/32, owner
// 2026-12-17): its bound is that policy's window (5). Every other platform
// offers up to the 64 MiB window (10).
func TestAdvancedProvidersUpperBoundPerPlatform(t *testing.T) {
	for goos, want := range map[string]int{"ios": 5, "android": 10, "darwin": 10, "windows": 10, "linux": 10} {
		if got := advancedProviderSettingsSettingsForPlatform(goos).MaxProvidersUpperBound; got != want {
			t.Errorf("%s: bound %d, want %d", goos, got, want)
		}
	}
}

// The iOS steppers offer exactly the window the iOS device keeps. The packet
// tunnel's device runs at the 32 MiB target the extension passes (apple
// TunnelDeviceMemoryTarget.iosByteCount; 32/32, owner 2026-12-17), where
// boundPerformanceProfileWindow holds a Web or Streaming window to 5. At the
// 28 MiB target of 2026-12-15 the device held 4, so the bound follows the
// extension's target: a bound above what the device keeps is a profile the
// device cuts without a word, and one below it hides exits the device keeps.
func TestAdvancedProvidersUpperBoundFollowsIosDeviceTarget(t *testing.T) {
	const iosDeviceTarget ByteCount = 32 * 1024 * 1024
	if iosPacketTunnelMemoryTargetByteCount != iosDeviceTarget {
		t.Fatalf("the sdk sizes the iOS bound from %d, want the packet tunnel's %d (32/32)",
			iosPacketTunnelMemoryTargetByteCount, iosDeviceTarget)
	}
	settings := advancedProviderSettingsSettingsForPlatform("ios")
	upper := settings.MaxProvidersUpperBound
	// both steppers at the top, as SetMinProviders and SetMaxProviders store them
	top := advancedProviderSettings{MinProviders: 10, MaxProviders: 10}.normal(settings)
	for _, windowType := range []string{WindowTypeQuality, WindowTypeSpeed} {
		built := buildPerformanceProfile(windowType, false, false, true, top, settings)
		held := boundPerformanceProfileWindow(built, iosDeviceTarget, true)
		if built.WindowSize.WindowSizeMax != upper || held != built {
			t.Fatalf("%s: the app built %d to %d at the bound %d, and the iOS device holds %d to %d",
				windowType, built.WindowSize.WindowSizeMin, built.WindowSize.WindowSizeMax, upper,
				held.WindowSize.WindowSizeMin, held.WindowSize.WindowSizeMax)
		}
	}
	// and the bound is no lower than what the device keeps: one more is cut to it
	over := &PerformanceProfile{
		WindowType: WindowTypeQuality,
		WindowSize: &WindowSizeSettings{WindowSizeMin: upper + 1, WindowSizeMax: upper + 1},
	}
	if held := boundPerformanceProfileWindow(over, iosDeviceTarget, true); held.WindowSize.WindowSizeMax != upper {
		t.Fatalf("the iOS device holds %d, not the bound %d", held.WindowSize.WindowSizeMax, upper)
	}
	if upper != 5 {
		t.Fatalf("the iOS bound is %d, want the 32 MiB quality window 5", upper)
	}
}

// A record written outside the bounds reads inside them.
func TestAdvancedStoredRecordIsNormalized(t *testing.T) {
	settings := advancedProviderSettingsSettingsForPlatform("android")
	stored := advancedProviderSettings{MinProviders: 40, MaxProviders: 1, CarrierName: "orphan"}.normal(settings)
	// the fewest moved to the most, 2, which is the default fewest: none
	if stored.MinProviders != 0 || stored.MaxProviders != 2 || stored.CarrierName != "" {
		t.Fatalf("normal %+v", stored)
	}
	if stored.minProviders(settings) != 2 || stored.maxProviders(settings) != 2 {
		t.Fatalf("effective %d to %d", stored.minProviders(settings), stored.maxProviders(settings))
	}
}
