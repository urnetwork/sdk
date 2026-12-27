package sdk

import (
	"context"
	"os"
	"path/filepath"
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

// Post-quantum encryption is one field of the saved profile: a change of it
// keeps the rest and the choice's stamp, an older sdk's record included, tells
// the listener once and never of the same value, and the profile the apps build
// has it.
func TestAdvancedPostQuantumChangesOneFieldOfTheSavedProfile(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	listener := &testingAdvancedListener{}
	sub := localState.AddAdvancedProviderSettingsChangeListener(listener)
	defer sub.Close()
	path := filepath.Join(localState.localStorageDir, performanceProfileFileName)

	set := func(postQuantumEncryption bool, changes int64, description string) {
		t.Helper()
		before := listener.count.Load()
		if err := localState.SetPostQuantumEncryption(postQuantumEncryption); err != nil {
			t.Fatalf("%s: %v", description, err)
		}
		if heard := listener.count.Load() - before; heard != changes {
			t.Fatalf("%s: heard %d changes, want %d", description, heard, changes)
		}
		if localState.GetPostQuantumEncryption() != postQuantumEncryption {
			t.Fatalf("%s: reads %t", description, localState.GetPostQuantumEncryption())
		}
		built, err := testingAdvancedLocalStateCopy(t, localState).SaveConnectOptionsPerformanceProfile(WindowTypeQuality, false, true)
		if err != nil {
			t.Fatalf("%s: %v", description, err)
		}
		assertPostQuantumEncryption(t, built, postQuantumEncryption, description)
		if want := localState.BuildPerformanceProfile(WindowTypeQuality, false, true, postQuantumEncryption); !performanceProfileValuesEqual(built, want) {
			t.Fatalf("%s: built %+v, want %+v", description, built, want)
		}
	}

	set(true, 0, "on with nothing saved")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the same value was saved: %v", err)
	}
	set(false, 1, "off with nothing saved")
	assertVersionedPerformanceProfileRecord(t, path)
	set(false, 0, "off again")

	// an older sdk's record reads as on, and its other options stay
	if err := os.WriteFile(path, []byte(testingLegacyPerformanceProfileRecord), LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
	set(true, 0, "on over an older record")
	set(false, 1, "off over an older record")
	assertVersionedPerformanceProfileRecord(t, path)
	saved := localState.GetPerformanceProfile()
	if saved.WindowType != WindowTypeQuality || !saved.AllowDirect || !IsFixedIpPerformanceProfile(saved) {
		t.Fatalf("the older record's options: %+v", saved)
	}
	set(true, 1, "on again")
}

// A local state over a copy of the saved settings, to save to without a change
// of the original.
func testingAdvancedLocalStateCopy(t *testing.T, localState *LocalState) *LocalState {
	t.Helper()
	copied := testingAdvancedLocalState(t)
	for _, name := range []string{performanceProfileFileName, advancedProviderSettingsFileName} {
		data, err := os.ReadFile(filepath.Join(localState.localStorageDir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(copied.localStorageDir, name), data, LocalStorageFilePermissions); err != nil {
			t.Fatal(err)
		}
	}
	return copied
}

// The profile of the connect drawer's options is built from the saved settings
// and saved in one step: post-quantum encryption changed between the two is
// not undone by the save, off or on, and the options are saved.
func TestSaveConnectOptionsKeepsAChangeMadeMeanwhile(t *testing.T) {
	for _, postQuantumEncryption := range []bool{false, true} {
		localState := testingAdvancedLocalState(t)
		if err := localState.SetPostQuantumEncryption(!postQuantumEncryption); err != nil {
			t.Fatal(err)
		}
		if err := localState.SetResidentialOnly(true); err != nil {
			t.Fatal(err)
		}
		changed := make(chan error, 1)
		localState.testingAfterConnectOptionsBuild = func() {
			change := func() {
				changed <- localState.SetPostQuantumEncryption(postQuantumEncryption)
			}
			if localState.authStateLock.TryLock() {
				// nothing holds the change back until the save
				localState.authStateLock.Unlock()
				change()
			} else {
				go change()
			}
		}
		built, err := localState.SaveConnectOptionsPerformanceProfile(WindowTypeSpeed, true, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := <-changed; err != nil {
			t.Fatal(err)
		}
		if built.PostQuantumEncryption == postQuantumEncryption || !built.ResidentialOnly {
			t.Fatalf("the profile built before the change: %+v", built)
		}
		saved := localState.GetPerformanceProfile()
		if saved.PostQuantumEncryption != postQuantumEncryption {
			t.Fatalf("the save undid post-quantum %t", postQuantumEncryption)
		}
		if saved.WindowType != WindowTypeSpeed || !saved.AllowDirect || !IsFixedIpPerformanceProfile(saved) || !saved.ResidentialOnly {
			t.Fatalf("the saved options: %+v", saved)
		}
	}
}

// Signed out, the profile is built and nothing is saved.
func TestSaveConnectOptionsWhileSignedOut(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	built, err := localState.SaveConnectOptionsPerformanceProfile(WindowTypeQuality, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if built == nil || built.WindowType != WindowTypeQuality || !built.PostQuantumEncryption {
		t.Fatalf("the built profile: %+v", built)
	}
	if _, err := os.Stat(filepath.Join(localState.localStorageDir, performanceProfileFileName)); !os.IsNotExist(err) {
		t.Fatalf("a profile was saved while signed out: %v", err)
	}
}

// "Reset to defaults" turns post-quantum encryption on with the other settings
// in one change, and alone when it is the only one that differs. It goes with
// the account, and a write while signed out is dropped.
func TestAdvancedResetTurnsPostQuantumOn(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	listener := &testingAdvancedListener{}
	sub := localState.AddAdvancedProviderSettingsChangeListener(listener)
	defer sub.Close()
	reset := func(description string) {
		t.Helper()
		before := listener.count.Load()
		if err := localState.ResetAdvancedToDefaults(); err != nil {
			t.Fatal(err)
		}
		if heard := listener.count.Load() - before; heard != 1 {
			t.Fatalf("%s: heard %d changes", description, heard)
		}
		if !localState.GetPostQuantumEncryption() || localState.GetUniqueIp() {
			t.Fatalf("%s: post-quantum %t, unique ip %t", description, localState.GetPostQuantumEncryption(), localState.GetUniqueIp())
		}
	}
	if err := localState.SetPostQuantumEncryption(false); err != nil {
		t.Fatal(err)
	}
	reset("post-quantum alone")
	if err := localState.SetPostQuantumEncryption(false); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetUniqueIp(true); err != nil {
		t.Fatal(err)
	}
	reset("post-quantum and unique ip")

	if err := localState.SetPostQuantumEncryption(false); err != nil {
		t.Fatal(err)
	}
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetPostQuantumEncryption(false); err != nil {
		t.Fatal(err)
	}
	if !localState.GetPostQuantumEncryption() {
		t.Fatal("the choice outlived the sign-out")
	}
}
