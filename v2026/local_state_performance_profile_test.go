package sdk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalStateEquivalentPerformanceProfileSkipsFilesystemWrite(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	profile := &PerformanceProfile{
		WindowType: WindowTypeSpeed,
		WindowSize: &WindowSizeSettings{
			WindowSizeMin: 2,
			WindowSizeMax: 4,
		},
	}
	if err := localState.SetPerformanceProfile(profile); err != nil {
		t.Fatalf("initial profile write: %v", err)
	}
	path := filepath.Join(localState.localStorageDir, ".performance_profile")
	knownTime := time.Unix(123456789, 0)
	if err := os.Chtimes(path, knownTime, knownTime); err != nil {
		t.Fatalf("set known profile time: %v", err)
	}

	if err := localState.SetPerformanceProfile(clonePerformanceProfile(profile)); err != nil {
		t.Fatalf("identical profile write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat profile: %v", err)
	}
	if !info.ModTime().Equal(knownTime) {
		t.Fatalf("identical profile rewrote file: modtime = %s", info.ModTime())
	}
}

func TestLocalStateChangedPerformanceProfileWritesFilesystem(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	profile := &PerformanceProfile{WindowType: WindowTypeSpeed}
	if err := localState.SetPerformanceProfile(profile); err != nil {
		t.Fatalf("initial profile write: %v", err)
	}
	path := filepath.Join(localState.localStorageDir, ".performance_profile")
	knownTime := time.Unix(123456789, 0)
	if err := os.Chtimes(path, knownTime, knownTime); err != nil {
		t.Fatalf("set known profile time: %v", err)
	}

	changed := &PerformanceProfile{WindowType: WindowTypeQuality}
	if err := localState.SetPerformanceProfile(changed); err != nil {
		t.Fatalf("changed profile write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat profile: %v", err)
	}
	if info.ModTime().Equal(knownTime) {
		t.Fatalf("changed profile did not rewrite file")
	}
}

// The saved profile is replaced whole: until the new record is complete the
// file holds the one before, and a save that ends there changes nothing and
// tells nobody.
func TestLocalStatePerformanceProfileIsReplacedWhole(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	if err := localState.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeSpeed}); err != nil {
		t.Fatal(err)
	}
	heard := 0
	localState.performanceProfileListeners.Add(func() { heard += 1 })
	staged := 0
	localState.testingBeforePreferenceCommit = func(name string) error {
		staged += 1
		if saved := localState.GetPerformanceProfile(); name != performanceProfileFileName ||
			saved.WindowType != WindowTypeSpeed || saved.PostQuantumEncryption {
			t.Errorf("%s holds %+v before the commit", name, saved)
		}
		return errors.New("the process ends here")
	}
	if err := localState.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeQuality, PostQuantumEncryption: true}); err == nil {
		t.Fatal("a save that did not commit reports none")
	}
	if _, err := localState.SaveConnectOptionsPerformanceProfile(WindowTypeQuality, false, true); err == nil {
		t.Fatal("a save of the connect options that did not commit reports none")
	}
	if staged != 2 || heard != 0 {
		t.Fatalf("staged %d, heard %d, want 2 and 0", staged, heard)
	}
	if saved := localState.GetPerformanceProfile(); saved.WindowType != WindowTypeSpeed || saved.PostQuantumEncryption || saved.AllowDirect {
		t.Fatalf("the profile after the saves that did not commit: %+v", saved)
	}

	localState.testingBeforePreferenceCommit = nil
	if err := localState.SetPerformanceProfile(nil); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetPerformanceProfile(nil); err != nil {
		t.Fatal(err)
	}
	if heard != 1 {
		t.Fatalf("heard %d changes of a profile removed twice, want 1", heard)
	}
}
