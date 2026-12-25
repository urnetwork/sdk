package sdk

// Fixed IP's backup as a setting and on the profile (advanced_provider_settings.go):
// what LocalState keeps, refuses, reloads, resets and removes at a sign-out,
// and when the profile the apps build and the device installs carries it.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The record the setting is kept in, as stored.
func testingAdvancedRecordBytes(t *testing.T, localState *LocalState) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(localState.localStorageDir, advancedProviderSettingsFileName))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return data
}

// The backup a Fixed IP profile on Web carries to the connection, as connect's
// spec, nil for none.
func testingInstalledFixedIpBackup(localState *LocalState) *connect.ProviderSpec {
	profile := localState.BuildPerformanceProfile(WindowTypeQuality, true, false, true)
	return toConnectPerformanceProfile(profile).FixedIpBackup
}

// Whether two connect specs name the same target.
func providerSpecsMatch(a *connect.ProviderSpec, b *connect.ProviderSpec) bool {
	if a == nil || b == nil {
		return a == b
	}
	idsMatch := func(a *connect.Id, b *connect.Id) bool {
		if a == nil || b == nil {
			return a == b
		}
		return *a == *b
	}
	return idsMatch(a.ClientId, b.ClientId) &&
		idsMatch(a.LocationId, b.LocationId) &&
		idsMatch(a.LocationGroupId, b.LocationGroupId) &&
		a.BestAvailable == b.BestAvailable
}

// A pointer to a copy of value. Untagged, as its users are: the fixed ip tests
// and the advanced settings tests (device_local_advanced_test.go).
func ptr[T any](value T) *T {
	return &value
}

// An exit, a place (a country, region or city) and a collection can each be
// the backup: each is kept as chosen, and reaches the Fixed IP profile and the
// connection as the same kind.
func TestFixedIpBackupTakesAnExitAPlaceOrACollection(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	places := testingNewExitPlaces()
	exitId := NewId()
	collectionId := NewId()
	cases := []struct {
		name     string
		location *ConnectLocation
		want     *connect.ProviderSpec
	}{
		{
			name:     "exit",
			location: &ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: exitId}, Name: "exit-a"},
			want:     &connect.ProviderSpec{ClientId: ptr(exitId.toConnectId())},
		},
		{
			name:     "country",
			location: places.country,
			want:     &connect.ProviderSpec{LocationId: ptr(places.country.ConnectLocationId.LocationId.toConnectId())},
		},
		{
			name:     "region",
			location: places.region,
			want:     &connect.ProviderSpec{LocationId: ptr(places.region.ConnectLocationId.LocationId.toConnectId())},
		},
		{
			name:     "city",
			location: places.city,
			want:     &connect.ProviderSpec{LocationId: ptr(places.city.ConnectLocationId.LocationId.toConnectId())},
		},
		{
			name: "collection",
			location: &ConnectLocation{
				ConnectLocationId: &ConnectLocationId{LocationGroupId: collectionId},
				Name:              "collection-a",
			},
			want: &connect.ProviderSpec{LocationGroupId: ptr(collectionId.toConnectId())},
		},
	}
	for _, c := range cases {
		if !CanBeFixedIpBackup(c.location) {
			t.Fatalf("%s: cannot be a backup", c.name)
		}
		if err := localState.SetFixedIpBackup(c.location); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		backup := localState.GetFixedIpBackup()
		if backup == nil || backup.ConnectLocationId.Cmp(c.location.ConnectLocationId) != 0 || backup.Name != c.location.Name {
			t.Fatalf("%s: kept as %+v", c.name, backup)
		}
		if got := testingInstalledFixedIpBackup(localState); !providerSpecsMatch(got, c.want) {
			t.Fatalf("%s: the connection gets %+v, want %+v", c.name, got, c.want)
		}
	}
}

// Best available, and anything else that names no exit, place or collection,
// is refused with an error. The backup already chosen stays as it was: the
// record is not written and the listeners hear nothing.
func TestFixedIpBackupRefusalKeepsTheStoredBackup(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	exit := &ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: NewId()}, Name: "exit-a"}
	if err := localState.SetFixedIpBackup(exit); err != nil {
		t.Fatal(err)
	}
	listener := &testingAdvancedListener{}
	sub := localState.AddAdvancedProviderSettingsChangeListener(listener)
	defer sub.Close()
	stored := testingAdvancedRecordBytes(t, localState)

	refused := []*ConnectLocation{
		{ConnectLocationId: &ConnectLocationId{BestAvailable: true}, Name: "best-available"},
		// best available wins over an id that rides along
		{ConnectLocationId: &ConnectLocationId{BestAvailable: true, ClientId: NewId()}, Name: "best-available-exit"},
		{ConnectLocationId: &ConnectLocationId{}, Name: "no-id"},
		{Name: "no-location-id"},
	}
	for _, location := range refused {
		if CanBeFixedIpBackup(location) {
			t.Fatalf("%s can be a backup", location.Name)
		}
		if err := localState.SetFixedIpBackup(location); err == nil {
			t.Fatalf("%s was accepted", location.Name)
		}
	}
	if backup := localState.GetFixedIpBackup(); backup == nil || backup.ConnectLocationId.Cmp(exit.ConnectLocationId) != 0 {
		t.Fatalf("the backup became %+v", backup)
	}
	if !bytes.Equal(testingAdvancedRecordBytes(t, localState), stored) {
		t.Fatal("a refused backup rewrote the record")
	}
	if count := listener.count.Load(); count != 0 {
		t.Fatalf("a refused backup was heard %d times", count)
	}
	if got := testingInstalledFixedIpBackup(localState); got == nil || got.ClientId == nil ||
		*got.ClientId != exit.ConnectLocationId.ClientId.toConnectId() {
		t.Fatalf("the connection gets %+v", got)
	}
}

// The backup is kept in the network space's local state: a new LocalState on
// the same storage, as after an app restart, reads it and builds the same
// Fixed IP profile.
func TestFixedIpBackupSurvivesALocalStateReload(t *testing.T) {
	home := t.TempDir()
	localState := newLocalState(context.Background(), home)
	backup := testingNewExitPlaces().region
	if err := localState.SetFixedIpBackup(backup); err != nil {
		t.Fatal(err)
	}
	before := localState.BuildPerformanceProfile(WindowTypeSpeed, true, false, true)
	localState.Close()

	reloaded := newLocalState(context.Background(), home)
	t.Cleanup(reloaded.Close)
	got := reloaded.GetFixedIpBackup()
	if got == nil || got.ConnectLocationId.Cmp(backup.ConnectLocationId) != 0 || got.Name != backup.Name {
		t.Fatalf("reloaded as %+v", got)
	}
	// kept without a list's live count
	if got.ProviderCount != 0 {
		t.Fatalf("reloaded with a provider count of %d", got.ProviderCount)
	}
	after := reloaded.BuildPerformanceProfile(WindowTypeSpeed, true, false, true)
	if !performanceProfileValuesEqual(after, before) {
		t.Fatalf("the reloaded profile %+v differs from %+v", after.FixedIpBackup, before.FixedIpBackup)
	}
}

// Reset to defaults clears the backup with the other advanced settings: the
// Fixed IP profile then carries none.
func TestFixedIpBackupClearedByResetToDefaults(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetFixedIpBackup(testingNewExitPlaces().country); err != nil {
		t.Fatal(err)
	}
	if testingInstalledFixedIpBackup(localState) == nil {
		t.Fatal("the backup did not reach the profile")
	}
	if err := localState.ResetAdvancedToDefaults(); err != nil {
		t.Fatal(err)
	}
	if backup := localState.GetFixedIpBackup(); backup != nil {
		t.Fatalf("the reset kept %+v", backup)
	}
	if profile := localState.BuildPerformanceProfile(WindowTypeQuality, true, false, true); profile.FixedIpBackup != nil {
		t.Fatalf("the profile after the reset carries %+v", profile.FixedIpBackup)
	}
}

// A sign-out removes the backup with the account's other settings (Logout's
// whole-store removal, keptAcrossSignOut), the listeners hear it, and a backup
// chosen while signed out is dropped.
func TestFixedIpBackupGoesWithTheAccount(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetFixedIpBackup(testingNewExitPlaces().city); err != nil {
		t.Fatal(err)
	}
	if keptAcrossSignOut(advancedProviderSettingsFileName) {
		t.Fatal("a sign-out keeps the backup")
	}
	listener := &testingAdvancedListener{}
	sub := localState.AddAdvancedProviderSettingsChangeListener(listener)
	defer sub.Close()
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if listener.count.Load() != 1 {
		t.Fatalf("the sign-out was heard %d times", listener.count.Load())
	}
	if backup := localState.GetFixedIpBackup(); backup != nil {
		t.Fatalf("the sign-out kept %+v", backup)
	}
	exit := &ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: NewId()}, Name: "exit-a"}
	if err := localState.SetFixedIpBackup(exit); err != nil {
		t.Fatal(err)
	}
	if backup := localState.GetFixedIpBackup(); backup != nil {
		t.Fatalf("a backup chosen while signed out was kept: %+v", backup)
	}
	if testingInstalledFixedIpBackup(localState) != nil {
		t.Fatal("the profile carries a backup chosen while signed out")
	}
}

// A record whose backup cannot be one, as an older build or a hand edit could
// leave it, reads as no backup and builds none, and the record's other
// settings still apply.
func TestStoredFixedIpBackupThatCannotBeOneReadsAsNone(t *testing.T) {
	cases := []struct {
		name   string
		backup *ConnectLocation
	}{
		{name: "best available", backup: &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}},
		{name: "no id", backup: &ConnectLocation{ConnectLocationId: &ConnectLocationId{}, Name: "no-id"}},
		{name: "no location id", backup: &ConnectLocation{Name: "no-location-id"}},
	}
	for _, c := range cases {
		localState := testingAdvancedLocalState(t)
		data, err := json.Marshal(advancedProviderSettings{
			ResidentialOnly: true,
			FixedIpBackup:   c.backup,
		})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(localState.localStorageDir, advancedProviderSettingsFileName)
		if err := os.WriteFile(path, data, LocalStorageFilePermissions); err != nil {
			t.Fatal(err)
		}
		if backup := localState.GetFixedIpBackup(); backup != nil {
			t.Fatalf("%s: read as %+v", c.name, backup)
		}
		profile := localState.BuildPerformanceProfile(WindowTypeSpeed, true, false, true)
		if profile.FixedIpBackup != nil || toConnectPerformanceProfile(profile).FixedIpBackup != nil {
			t.Fatalf("%s: the profile carries %+v", c.name, profile.FixedIpBackup)
		}
		if !profile.ResidentialOnly {
			t.Fatalf("%s: the record's other settings were lost", c.name)
		}
	}
}

// The backup applies only to Fixed IP: of every profile the connect drawer
// builds, only those with Fixed IP carry it, in Auto, Web and Streaming alike,
// and the device installs it on the connection only for those. A profile that carries a
// backup without Fixed IP, from a caller that builds its own, installs none:
// connect would ignore it, and a change of it would read as a change of the
// connection.
func TestFixedIpBackupInstalledOnlyWithFixedIp(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetFixedIpBackup(testingNewExitPlaces().region); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		windowType string
		fixedIp    bool
		want       bool
	}{
		{windowType: WindowTypeAuto, fixedIp: false, want: false},
		{windowType: WindowTypeAuto, fixedIp: true, want: true},
		{windowType: WindowTypeQuality, fixedIp: false, want: false},
		{windowType: WindowTypeQuality, fixedIp: true, want: true},
		{windowType: WindowTypeSpeed, fixedIp: false, want: false},
		{windowType: WindowTypeSpeed, fixedIp: true, want: true},
	}
	for _, c := range cases {
		profile := localState.BuildPerformanceProfile(c.windowType, c.fixedIp, false, true)
		if got := profile.FixedIpBackup != nil; got != c.want {
			t.Errorf("%s fixed ip %t: built with a backup %t", c.windowType, c.fixedIp, got)
		}
		if got := toConnectPerformanceProfile(profile).FixedIpBackup != nil; got != c.want {
			t.Errorf("%s fixed ip %t: installed a backup %t", c.windowType, c.fixedIp, got)
		}
	}

	backup := &FixedIpBackupSpec{LocationId: NewId().String()}
	otherBackup := &FixedIpBackupSpec{LocationId: NewId().String()}
	for _, windowType := range []string{WindowTypeQuality, WindowTypeSpeed} {
		web := &PerformanceProfile{
			WindowType:    windowType,
			WindowSize:    &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 4},
			FixedIpBackup: backup,
		}
		if IsFixedIpPerformanceProfile(web) {
			t.Fatal("a window of 2 to 4 is Fixed IP")
		}
		if installed := toConnectPerformanceProfile(web).FixedIpBackup; installed != nil {
			t.Errorf("%s without Fixed IP installed the backup %+v", windowType, installed)
		}
		changed := clonePerformanceProfile(web)
		changed.FixedIpBackup = otherBackup
		if !performanceProfilesEqual(web, changed) {
			t.Errorf("%s without Fixed IP: another backup is a change for the connection", windowType)
		}
	}
}

// Unique IP has no backup: the profile the drawer builds keeps the user's
// backup, but the device installs none, and a new backup is no change for the
// connection while Unique IP is on.
func TestUniqueIpInstallsNoFixedIpBackup(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetFixedIpBackup(testingNewExitPlaces().country); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetUniqueIp(true); err != nil {
		t.Fatal(err)
	}
	profile := localState.BuildPerformanceProfile(WindowTypeSpeed, true, false, true)
	if !profile.UniqueIp || profile.FixedIpBackup == nil || !IsFixedIpPerformanceProfile(profile) {
		t.Fatalf("built %+v", profile)
	}
	if installed := toConnectPerformanceProfile(profile).FixedIpBackup; installed != nil {
		t.Fatalf("Unique IP installed the backup %+v", installed)
	}
	if err := localState.SetFixedIpBackup(testingNewExitPlaces().city); err != nil {
		t.Fatal(err)
	}
	changed := localState.BuildPerformanceProfile(WindowTypeSpeed, true, false, true)
	if !performanceProfilesEqual(profile, changed) {
		t.Fatal("a new backup is a change for the connection under Unique IP")
	}
	// Unique IP off installs the backup again
	if err := localState.SetUniqueIp(false); err != nil {
		t.Fatal(err)
	}
	if testingInstalledFixedIpBackup(localState) == nil {
		t.Fatal("the backup did not return with Unique IP off")
	}
}
