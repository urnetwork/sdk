package sdk

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

type testingAppearanceListener struct {
	stateLock   sync.Mutex
	appearances []string
}

func (self *testingAppearanceListener) AppearanceChanged(appearance string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.appearances = append(self.appearances, appearance)
}

func (self *testingAppearanceListener) heard() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.appearances)
}

func testingAppearanceLocalState(t *testing.T) *LocalState {
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)
	return localState
}

// A new install, a record nobody can read and a record that names no
// appearance all read dark, the default (owner, 2026-12-07: "The default app
// should be dark mode"); before, they read auto. A saved auto still reads
// auto, and a choice of dark is saved.
func TestAppearanceDefaultsToDark(t *testing.T) {
	localState := testingAppearanceLocalState(t)
	if appearance := localState.GetAppearance(); appearance != AppearanceDark {
		t.Fatalf("a new install reads %q", appearance)
	}
	path := filepath.Join(localState.localStorageDir, appearanceFileName)
	if err := os.WriteFile(path, []byte("sepia"), LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
	if appearance := localState.GetAppearance(); appearance != AppearanceDark {
		t.Fatalf("a record naming no appearance reads %q", appearance)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, LocalStorageDirectoryPermissions); err != nil {
		t.Fatal(err)
	}
	if appearance := localState.GetAppearance(); appearance != AppearanceDark {
		t.Fatalf("an unreadable record reads %q", appearance)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	// a saved auto reads auto
	if err := localState.SetAppearance(AppearanceAuto); err != nil {
		t.Fatal(err)
	}
	if appearance := localState.GetAppearance(); appearance != AppearanceAuto {
		t.Fatalf("a saved auto reads %q", appearance)
	}
	// a choice of dark is saved, though it is the default
	fresh := testingAppearanceLocalState(t)
	if err := fresh.SetAppearance(AppearanceDark); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(fresh.localStorageDir, appearanceFileName)); err != nil || string(data) != AppearanceDark {
		t.Fatalf("a choice of dark saved %q, %v", data, err)
	}
}

// Each change is saved and heard once, with its value; setting the saved
// value again and a value that is not an appearance are neither.
func TestAppearanceSetSavesAndNotifiesEachChange(t *testing.T) {
	localState := testingAppearanceLocalState(t)
	listener := &testingAppearanceListener{}
	sub := localState.AddAppearanceChangeListener(listener)
	defer sub.Close()

	for _, appearance := range []string{AppearanceDark, AppearanceDark, AppearanceLight, " Auto "} {
		if err := localState.SetAppearance(appearance); err != nil {
			t.Fatalf("set %q: %v", appearance, err)
		}
	}
	if err := localState.SetAppearance("sepia"); err == nil {
		t.Fatal("an unknown appearance was accepted")
	}
	if appearance := localState.GetAppearance(); appearance != AppearanceAuto {
		t.Fatalf("reads %q after the last change to auto", appearance)
	}
	// dark is what a new install reads: choosing it changes nothing heard
	if heard := listener.heard(); !slices.Equal(heard, []string{AppearanceLight, AppearanceAuto}) {
		t.Fatalf("heard %v", heard)
	}

	// a new local state on the same directory reads the saved value
	if err := localState.SetAppearance(AppearanceLight); err != nil {
		t.Fatal(err)
	}
	reopened := newLocalState(context.Background(), filepath.Dir(localState.localStorageDir))
	defer reopened.Close()
	if appearance := reopened.GetAppearance(); appearance != AppearanceLight {
		t.Fatalf("a reopened local state reads %q", appearance)
	}

	sub.Close()
	if err := localState.SetAppearance(AppearanceDark); err != nil {
		t.Fatal(err)
	}
	if heard := listener.heard(); len(heard) != 3 {
		t.Fatalf("a closed subscription still heard: %v", heard)
	}
}

// The appearance is a device-level display preference: a sign-out keeps it,
// as every way of signing out keeps the files keptAcrossSignOut names, and it
// can be changed while signed out, on the sign-in screens.
func TestAppearanceSurvivesSignOutAndIsSetWhileSignedOut(t *testing.T) {
	if !keptAcrossSignOut(appearanceFileName) {
		t.Fatal("a sign-out removes the appearance")
	}
	localState := testingAppearanceLocalState(t)
	if err := localState.SetAppearance(AppearanceLight); err != nil {
		t.Fatal(err)
	}
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if appearance := localState.GetAppearance(); appearance != AppearanceLight {
		t.Fatalf("after a sign-out it reads %q", appearance)
	}
	if err := localState.SetAppearance(AppearanceDark); err != nil {
		t.Fatal(err)
	}
	if appearance := localState.GetAppearance(); appearance != AppearanceDark {
		t.Fatalf("a change while signed out reads %q", appearance)
	}
	// a saved auto survives a sign-out as auto, not the dark default
	if err := localState.SetAppearance(AppearanceAuto); err != nil {
		t.Fatal(err)
	}
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if appearance := localState.GetAppearance(); appearance != AppearanceAuto {
		t.Fatalf("a saved auto after a sign-out reads %q", appearance)
	}
}
