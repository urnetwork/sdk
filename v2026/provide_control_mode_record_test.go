package sdk

// The apps do not provide by default (owner, 2026-12-10). These pin the
// one-time migration of a provide control mode an older sdk saved on the
// apple platforms: an auto that may be the pre-2026-07 default the apple apps
// saved at every start reads as never, in the app's local state and on the
// device's load, while a choice saved after the update is kept, auto
// included. The modes that were never a default, and an auto the android,
// windows and linux apps saved, which only a user's pick wrote, are kept.

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// What the apple apps saved before 2026-07 at every start, the mode the device
// reported, auto by default (apple f4511e58 to 81815d74): the bare record,
// with no default version beside it.
const testingLegacyAutoProvideControlModeRecord = `"auto"`

// A local state of the apps of a platform (a GOOS), whatever this test runs on.
func testingLocalStateOnPlatform(t *testing.T, directory string, goos string) *LocalState {
	t.Helper()
	localState := newLocalState(t.Context(), directory)
	localState.provideControlModeAutoCarried = provideControlModeAutoCarriedOnPlatform(goos)
	return localState
}

// Writes a record as an older sdk left it: no default version beside it.
func testingWriteLegacyProvideControlModeRecord(t *testing.T, localStorageDir string, record string) string {
	t.Helper()
	path := filepath.Join(localStorageDir, provideControlModeFileName)
	if err := os.WriteFile(path, []byte(record), LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(localStorageDir, provideControlModeDefaultVersionFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a legacy record has a default version beside it")
	}
	return path
}

// Fails unless the store holds the record at the current default version.
func assertVersionedProvideControlModeRecord(t *testing.T, localStorageDir string, want ProvideControlMode) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(localStorageDir, provideControlModeFileName))
	if err != nil {
		t.Fatal(err)
	}
	wantData, _ := encodeProvideControlModeRecord(want)
	if !bytes.Equal(data, wantData) {
		t.Fatalf("the saved record is %s, want %s", data, wantData)
	}
	versionData, err := os.ReadFile(filepath.Join(localStorageDir, provideControlModeDefaultVersionFileName))
	if err != nil {
		t.Fatal("the saved record has no default version beside it")
	}
	if version := decodeProvideControlModeDefaultVersion(versionData, true); version != provideControlModeDefaultVersion {
		t.Fatalf("the saved record has default version %d, want %d", version, provideControlModeDefaultVersion)
	}
}

// On ios and macos an auto an older sdk saved reads from the app's local
// state as never, the default, so the app seeds its device with never.
// Reading writes nothing. Before, it read auto, and the device provided to the
// network's peers while disconnected and publicly while connected, with no
// choice by the user.
func TestLegacyAutoProvideControlModeReadsAsNever(t *testing.T) {
	for _, goos := range []string{"ios", "darwin"} {
		directory := t.TempDir()
		localStorageDir := testingLocalStateOnPlatform(t, directory, goos).localStorageDir
		path := testingWriteLegacyProvideControlModeRecord(t, localStorageDir, testingLegacyAutoProvideControlModeRecord)
		for range 2 {
			if provideControlMode := testingLocalStateOnPlatform(t, directory, goos).GetProvideControlMode(); provideControlMode != ProvideControlModeNever {
				t.Fatalf("%s: an older sdk's saved auto reads as %q, want %q", goos, provideControlMode, ProvideControlModeNever)
			}
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, []byte(testingLegacyAutoProvideControlModeRecord)) {
				t.Fatalf("%s: reading an older sdk's saved mode rewrote it", goos)
			}
			if _, err := os.Stat(filepath.Join(localStorageDir, provideControlModeDefaultVersionFileName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s: reading an older sdk's saved mode stamped its version", goos)
			}
		}
	}
}

// On ios a user who chooses auto after the update keeps it, every time it is
// read: the save stamps the default version.
func TestExplicitAutoProvideControlModeIsKept(t *testing.T) {
	directory := t.TempDir()
	localState := testingLocalStateOnPlatform(t, directory, "ios")
	testingWriteLegacyProvideControlModeRecord(t, localState.localStorageDir, testingLegacyAutoProvideControlModeRecord)
	if err := localState.SetProvideControlMode(ProvideControlModeAuto); err != nil {
		t.Fatal(err)
	}
	assertVersionedProvideControlModeRecord(t, localState.localStorageDir, ProvideControlModeAuto)
	for range 2 {
		if provideControlMode := testingLocalStateOnPlatform(t, directory, "ios").GetProvideControlMode(); provideControlMode != ProvideControlModeAuto {
			t.Fatalf("a choice of auto saved after the update reads as %q", provideControlMode)
		}
	}
}

// Always, network and never were never a default, so a record an older sdk
// saved with one of them is the user's choice and reads as saved, on every
// platform.
func TestLegacyProvideControlModeChoicesAreKept(t *testing.T) {
	for _, goos := range []string{"ios", "darwin", "android", "windows", "linux"} {
		for _, provideControlMode := range []ProvideControlMode{
			ProvideControlModeAlways,
			ProvideControlModeNetwork,
			ProvideControlModeNever,
		} {
			directory := t.TempDir()
			record, _ := encodeProvideControlModeRecord(provideControlMode)
			testingWriteLegacyProvideControlModeRecord(t, testingLocalStateOnPlatform(t, directory, goos).localStorageDir, string(record))
			if read := testingLocalStateOnPlatform(t, directory, goos).GetProvideControlMode(); read != provideControlMode {
				t.Errorf("%s: an older sdk's saved %q reads as %q", goos, provideControlMode, read)
			}
		}
	}
}

// The android, windows and linux apps save a mode only when the user picks
// one, so an auto an older sdk saved there is the user's and reads as auto.
func TestLegacyAutoProvideControlModeIsKeptOffApple(t *testing.T) {
	for _, goos := range []string{"android", "windows", "linux"} {
		directory := t.TempDir()
		testingWriteLegacyProvideControlModeRecord(t, testingLocalStateOnPlatform(t, directory, goos).localStorageDir, testingLegacyAutoProvideControlModeRecord)
		if read := testingLocalStateOnPlatform(t, directory, goos).GetProvideControlMode(); read != ProvideControlModeAuto {
			t.Errorf("%s: a user's saved auto reads as %q", goos, read)
		}
	}
}

// An ios extension's device whose store holds an auto an older sdk saved, with
// the public mode the app mirrored while it was connected, loads with
// providing off: no provider egress, no provide mode, no change reported.
// Before, the load applied auto, and the device provided to the network's
// peers before any app connected. Loading writes nothing. A choice of auto the
// device saves after the update is kept on the next load.
func TestDeviceLoadOfLegacyAutoProvideControlModeDoesNotProvide(t *testing.T) {
	directory := t.TempDir()
	manager, fixture := testingPreferenceSpaceAt(t, directory)
	fixture.seedDistinctLogin(t)
	fixture.localState.provideControlModeAutoCarried = provideControlModeAutoCarriedOnPlatform("ios")
	if err := fixture.localState.SetProvideMode(ProvideModePublic); err != nil {
		t.Fatal(err)
	}
	testingWriteLegacyProvideControlModeRecord(t, fixture.localState.localStorageDir, testingLegacyAutoProvideControlModeRecord)
	var stateLock sync.Mutex
	var writes []string
	var modes []ProvideMode
	fixture.localState.testingBeforePreferenceCommit = func(name string) error {
		stateLock.Lock()
		defer stateLock.Unlock()
		writes = append(writes, name)
		return nil
	}

	settings := DefaultDeviceLocalSettings()
	settings.EnableRpc = false
	settings.DisableLogging = true
	settings.AllowProvider = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator { return &testingDnsOwnerGenerator{} }
	device, err := newDeviceLocalWithOverrides(fixture.networkSpace, fixture.initialJwt, "provide-control", "test", "0", fixture.instanceId, settings, connect.NewId())
	if err != nil {
		t.Fatal("actual provider device construction failed")
	}
	t.Cleanup(func() { testingJoinPreferenceDevice(t, device) })
	sub := device.AddProvideModeChangeListener(testingCatalogProvideModeListener(func(mode ProvideMode) {
		stateLock.Lock()
		defer stateLock.Unlock()
		modes = append(modes, mode)
	}))
	defer sub.Close()
	if result, err := device.Load(); err != nil || result == nil {
		t.Fatal("checked load failed")
	}
	if provideControlMode := device.GetProvideControlMode(); provideControlMode != ProvideControlModeNever {
		t.Fatalf("the device loaded an older sdk's saved auto as %q, want %q", provideControlMode, ProvideControlModeNever)
	}
	loadedModes, loadWrites := func() ([]ProvideMode, []string) {
		stateLock.Lock()
		defer stateLock.Unlock()
		return slices.Clone(modes), slices.Clone(writes)
	}()
	if device.GetProvideEnabled() || device.GetProvideMode() != ProvideModeNone || len(loadedModes) != 0 {
		t.Fatalf("the device provides after loading an older sdk's saved auto: mode %d, changes %v", device.GetProvideMode(), loadedModes)
	}
	if len(loadWrites) != 0 {
		t.Fatalf("the load wrote %v", loadWrites)
	}

	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	device.SetProvideControlMode(ProvideControlModeAuto)
	if !device.GetProvideEnabled() || device.GetProvideMode() != ProvideModeNetwork {
		t.Fatal("a choice of auto does not provide to the network's peers while idle")
	}
	assertVersionedProvideControlModeRecord(t, fixture.localState.localStorageDir, ProvideControlModeAuto)
	testingJoinPreferenceDevice(t, device)
	manager.Close()

	_, fresh := testingPreferenceSpaceAt(t, directory)
	fresh.localState.provideControlModeAutoCarried = provideControlModeAutoCarriedOnPlatform("ios")
	restored := testingPreferenceDevice(t, fresh)
	if _, err := restored.Load(); err != nil {
		t.Fatal(err)
	}
	if provideControlMode := restored.GetProvideControlMode(); provideControlMode != ProvideControlModeAuto {
		t.Fatalf("the device's choice of auto saved after the update loads as %q", provideControlMode)
	}
}
