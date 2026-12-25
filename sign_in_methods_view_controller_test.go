//go:build !ios_extension

package sdk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The sign-in buttons (sign_in_methods_view_controller.go): there at once,
// none of them moves while the surface shows, and a service the server
// switched off is greyed.

// The api's list, which the test answers when it likes.
type testingSignInMethodsApi struct {
	callbacks []GetSignInMethodsCallback
}

func (self *testingSignInMethodsApi) ask(callback GetSignInMethodsCallback) {
	self.callbacks = append(self.callbacks, callback)
}

func (self *testingSignInMethodsApi) answer(t *testing.T, methods []string, off []string) {
	t.Helper()
	self.take(t).Result(&SignInMethodsResult{Methods: signInTestList(methods...), Off: signInTestList(off...)}, nil)
}

func (self *testingSignInMethodsApi) take(t *testing.T) GetSignInMethodsCallback {
	t.Helper()
	if len(self.callbacks) != 1 {
		t.Fatalf("%d asks", len(self.callbacks))
	}
	callback := self.callbacks[0]
	self.callbacks = nil
	return callback
}

type testingSignInMethodsListener struct {
	snapshots []*SignInMethodsSnapshot
}

func (self *testingSignInMethodsListener) SignInMethodsChanged(snapshot *SignInMethodsSnapshot) {
	self.snapshots = append(self.snapshots, snapshot)
}

// The buttons as text, a greyed one in brackets.
func testingSignInRows(snapshot *SignInMethodsSnapshot) []string {
	rows := []string{}
	for _, row := range snapshot.Rows.getAll() {
		if row.Off {
			rows = append(rows, fmt.Sprintf("[%s]", row.Method))
		} else {
			rows = append(rows, row.Method)
		}
	}
	return rows
}

func requireTestingSignInRows(t *testing.T, what string, snapshot *SignInMethodsSnapshot, rows ...string) {
	t.Helper()
	if got := testingSignInRows(snapshot); !slices.Equal(got, rows) {
		t.Fatalf("%s: %v, want %v", what, got, rows)
	}
}

// The first draw waits for nothing, a service that is off is greyed where it
// stands, and the next opening has it greyed from its first draw on.
func TestSignInMethodsStandStillWhileTheSurfaceShows(t *testing.T) {
	api := &testingSignInMethodsApi{}
	store := signInMethodsFileStore(filepath.Join(t.TempDir(), "space", signInMethodsFileName))
	if err := os.MkdirAll(filepath.Dir(string(store)), 0700); err != nil {
		t.Fatal(err)
	}
	build := signInTestList("x", "google", "apple", "microsoft")

	vc := newSignInMethodsViewController(build, api.ask, store)
	listener := &testingSignInMethodsListener{}
	vc.AddSignInMethodsListener(listener)
	requireTestingSignInRows(t, "before the server was asked", vc.GetSnapshot(), "google", "apple", "microsoft", "x")
	if len(api.callbacks) != 0 {
		t.Fatal("asked before the surface showed")
	}
	vc.Start()
	vc.Start()
	// google is off, and the server has no microsoft
	api.answer(t, []string{"apple", "x"}, []string{"google"})
	requireTestingSignInRows(t, "answered", vc.GetSnapshot(), "[google]", "apple", "microsoft", "x")
	if len(listener.snapshots) != 1 || listener.snapshots[0].Version != 1 {
		t.Fatalf("heard %d changes", len(listener.snapshots))
	}
	vc.Close()

	vc = newSignInMethodsViewController(build, api.ask, store)
	requireTestingSignInRows(t, "the next opening", vc.GetSnapshot(), "[google]", "apple", "x")
	listener = &testingSignInMethodsListener{}
	vc.AddSignInMethodsListener(listener)
	vc.Start()
	api.answer(t, []string{"apple", "x"}, []string{"google"})
	if len(listener.snapshots) != 0 {
		t.Fatal("the same answer is a change")
	}
	vc.Close()

	// on again, and microsoft with it: no button comes in while it shows
	vc = newSignInMethodsViewController(build, api.ask, store)
	vc.Start()
	api.answer(t, []string{"google", "apple", "microsoft", "x"}, nil)
	requireTestingSignInRows(t, "on again", vc.GetSnapshot(), "google", "apple", "x")
	requireTestingSignInRows(t, "the opening after", newSignInMethodsViewController(build, api.ask, store).GetSnapshot(), "google", "apple", "microsoft", "x")
}

// Without the server nothing is known to be off: every button works, and what
// the device knew stays for the next opening.
func TestSignInMethodsWithoutTheServer(t *testing.T) {
	api := &testingSignInMethodsApi{}
	store := signInMethodsFileStore(filepath.Join(t.TempDir(), signInMethodsFileName))
	vc := newSignInMethodsViewController(signInTestList("google", "x"), api.ask, store)
	vc.Start()
	api.take(t).Result(nil, errors.New("network down"))
	requireTestingSignInRows(t, "never answered", vc.GetSnapshot(), "google", "x")
	if _, err := os.Stat(string(store)); !os.IsNotExist(err) {
		t.Fatalf("a failure was kept: %v", err)
	}

	store.setSignInMethods(&signInMethodsAnswered{Methods: []string{"x"}, Off: []string{"google"}})
	vc = newSignInMethodsViewController(nil, api.ask, store)
	requireTestingSignInRows(t, "the last answer", vc.GetSnapshot(), "[google]", "x")
	vc.Start()
	api.take(t).Result(nil, errors.New("network down"))
	requireTestingSignInRows(t, "not reached", vc.GetSnapshot(), "google", "x")

	// an answer that names no service is none, and is not kept
	vc = newSignInMethodsViewController(nil, api.ask, store)
	vc.Start()
	api.answer(t, nil, nil)
	requireTestingSignInRows(t, "no service named", vc.GetSnapshot(), "google", "x")
	requireTestingSignInRows(t, "the opening after", newSignInMethodsViewController(nil, api.ask, store).GetSnapshot(), "[google]", "x")
	// nor is a file that is not one, or that names none
	for _, content := range []string{"{", "{}"} {
		if err := os.WriteFile(string(store), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		requireTestingSignInRows(t, content, newSignInMethodsViewController(nil, api.ask, store).GetSnapshot(), "google", "apple", "microsoft", "x")
	}
	// no storage and no api
	requireTestingSignInRows(t, "no storage", newSignInMethodsViewController(nil, nil, nil).GetSnapshot(), "google", "apple", "microsoft", "x")
}

// A closed surface hears nothing more, and the answer is still kept.
func TestSignInMethodsAnswerAfterTheSurfaceClosed(t *testing.T) {
	api := &testingSignInMethodsApi{}
	store := signInMethodsFileStore(filepath.Join(t.TempDir(), signInMethodsFileName))
	vc := newSignInMethodsViewController(nil, api.ask, store)
	listener := &testingSignInMethodsListener{}
	vc.AddSignInMethodsListener(listener)
	vc.Start()
	vc.Close()
	api.answer(t, []string{"google"}, []string{"x"})
	if len(listener.snapshots) != 0 {
		t.Fatal("a closed surface heard a change")
	}
	requireTestingSignInRows(t, "the next opening", newSignInMethodsViewController(nil, api.ask, store).GetSnapshot(), "google", "[x]")
}

// The answer's off list is read in the stack's order, only the services the
// sdk knows; an api that has none names none.
func TestSignInMethodsAnswerNamesTheOnesOff(t *testing.T) {
	result, err := signInMethodsAnswer(&SignInMethodsResult{Methods: signInTestList("apple"), Off: signInTestList("x", "passkey", "Google")}, nil)
	if err != nil || !slices.Equal(signInTestValues(result.Off), []string{"google", "x"}) {
		t.Fatalf("off: %v, %v", signInTestValues(result.Off), err)
	}
	result, err = signInMethodsAnswer(&SignInMethodsResult{Methods: signInTestList("apple")}, nil)
	if err != nil || len(signInTestValues(result.Off)) != 0 {
		t.Fatalf("an older api: %v, %v", signInTestValues(result.Off), err)
	}
}
