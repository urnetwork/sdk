package sdk

// Each app seeds its device at launch with the preferences it just read, on
// the thread that starts the app, and with auto save on each seed is a saved
// write. A value the file already holds must not be written again: each write
// syncs the file and its directory, and Play Android vitals (28 days to 12-01)
// had the Android main thread inside these setters (setProvideMode,
// setDefaultLocation, setCanRefer, setRouteLocal, ...) in Application.onCreate
// when the system declared it not responding.

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestLocalStatePreferenceWriteSkipsTheValueTheFileHolds(t *testing.T) {
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	var commits atomic.Int64
	fixture.localState.testingBeforePreferenceCommit = func(string) error {
		commits.Add(1)
		return nil
	}

	device.SetCanRefer(true)
	if n := commits.Load(); n != 1 {
		t.Fatalf("the first save committed %d times, want 1", n)
	}
	file, _ := localPreferenceFile("can-refer")
	path := filepath.Join(fixture.localState.localStorageDir, file)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// the launch seed: the value the file already holds
	device.SetCanRefer(true)
	if n := commits.Load(); n != 1 {
		t.Fatalf("saving the value the file holds committed again: %d commits, want 1", n)
	}
	if result := device.GetLastLocalStateSaveResult(); result == nil || !result.GetSaved() || result.GetError() != "" {
		t.Fatal("saving the value the file holds did not report a save")
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(saved) {
		t.Fatal("saving the value the file holds changed the file")
	}

	// a change is written
	device.SetCanRefer(false)
	if n := commits.Load(); n != 2 {
		t.Fatalf("a changed value committed %d times in all, want 2", n)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) == string(saved) {
		t.Fatal("a changed value was not written")
	}
}
