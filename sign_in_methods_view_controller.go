//go:build !ios_extension && !sidecar_page

package sdk

// sign_in_methods_view_controller.go -- the sign-in buttons of an app's
// sign-in screen, which follow the server (owner, 2026-12-25: "Yes, all apps
// follow the server"), so that a service with a security problem can be
// switched off for everyone at once. The "Add sign-in method" sheet of an app
// that is signed in asks nothing: it draws SignInStack with no api list, and
// shows the server's refusal of a service that is off.
//
// The rules, all here:
//   - The buttons are there at once. The first draw is the last answer the
//     server gave this device, kept in the network space's storage, else every
//     service the build can run. No screen waits for the server.
//   - Start asks the server, once, in the background. Only the sign-in screen
//     opens this controller, so an app that is signed in asks nothing.
//   - No button moves, comes or goes while the screen shows. A service the
//     server switched off is greyed in its place, then and on the next
//     opening, and a tap on it tells the person what to do instead of starting
//     a sign-in that is refused. A service the server just does not have (its
//     configuration is missing) is left out from the next opening on.
//   - The server cannot be reached: nothing is greyed, since nothing is known
//     to be off, and the server itself refuses a service that is.
//
// Safe for concurrent use. Listeners hear each change once, on a goroutine of
// the sdk's, with no lock held.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/urnetwork/connect"
)

// One button of the stack.
type SignInMethodRow struct {
	// a SignInMethod* value
	Method string
	// the server switched it off for now: greyed, and a tap says so
	Off bool
}

type SignInMethodRowList struct {
	exportedList[*SignInMethodRow]
}

func NewSignInMethodRowList() *SignInMethodRowList {
	return &SignInMethodRowList{
		exportedList: *newExportedList[*SignInMethodRow](),
	}
}

// SignInMethodsSnapshot is one readout of the buttons, in the stack's order.
type SignInMethodsSnapshot struct {
	// a later one for each change (see AdvancedSettingsSnapshot.Version)
	Version int64
	Rows    *SignInMethodRowList
}

// SignInMethodsListener receives every change of the snapshot.
type SignInMethodsListener interface {
	SignInMethodsChanged(snapshot *SignInMethodsSnapshot)
}

// The server's last answer, as the device keeps it.
type signInMethodsAnswered struct {
	Methods []string `json:"methods"`
	Off     []string `json:"off,omitempty"`
}

// An answer that names no service is none: it would leave the sign-in screen
// without a button.
func (self *signInMethodsAnswered) empty() bool {
	return len(self.Methods) == 0 && len(self.Off) == 0
}

// Where the last answer is kept. It names services only, nothing of a person,
// so signing out leaves it.
type signInMethodsStore interface {
	getSignInMethods() *signInMethodsAnswered
	setSignInMethods(answered *signInMethodsAnswered)
}

type SignInMethodsViewController struct {
	ask       func(callback GetSignInMethodsCallback)
	store     signInMethodsStore
	listeners *connect.CallbackList[SignInMethodsListener]

	stateLock sync.Mutex
	started   bool
	closed    bool
	version   int64
	rows      []SignInMethodRow
}

// OpenSignInMethodsViewController opens the buttons of one sign-in surface.
// buildMethods are the services the build can run, nil for every one. The
// snapshot is complete when this returns.
func (self *NetworkSpace) OpenSignInMethodsViewController(buildMethods *StringList) *SignInMethodsViewController {
	var ask func(callback GetSignInMethodsCallback)
	if self.api != nil {
		ask = self.api.GetSignInMethods
	}
	var store signInMethodsStore
	if self.storagePath != "" {
		store = signInMethodsFileStore(filepath.Join(self.storagePath, signInMethodsFileName))
	}
	return newSignInMethodsViewController(buildMethods, ask, store)
}

func newSignInMethodsViewController(
	buildMethods *StringList,
	ask func(callback GetSignInMethodsCallback),
	store signInMethodsStore,
) *SignInMethodsViewController {
	var answered *signInMethodsAnswered
	if store != nil {
		answered = store.getSignInMethods()
	}
	listed := DefaultSignInMethods()
	off := []string{}
	if answered != nil {
		listed = NewStringList()
		listed.addAll(answered.Methods...)
		listed.addAll(answered.Off...)
		off = answered.Off
	}
	rows := []SignInMethodRow{}
	for _, method := range SignInStack(listed, buildMethods).getAll() {
		rows = append(rows, SignInMethodRow{Method: method, Off: slices.Contains(off, method)})
	}
	return &SignInMethodsViewController{
		ask:       ask,
		store:     store,
		listeners: connect.NewCallbackList[SignInMethodsListener](),
		rows:      rows,
	}
}

// Asks the server for the list, once. Call it when the surface shows.
func (self *SignInMethodsViewController) Start() {
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.started || self.closed {
			return false
		}
		self.started = true
		return true
	}()
	if start && self.ask != nil {
		self.ask(connect.NewApiCallback(self.answered))
	}
}

func (self *SignInMethodsViewController) Stop() {}

// Ends the controller: its listeners hear nothing more. An answer that comes
// later is still kept for the next opening.
func (self *SignInMethodsViewController) Close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
}

func (self *SignInMethodsViewController) AddSignInMethodsListener(listener SignInMethodsListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// The buttons as they are now. Never nil.
func (self *SignInMethodsViewController) GetSnapshot() *SignInMethodsSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshotWithLock()
}

func (self *SignInMethodsViewController) snapshotWithLock() *SignInMethodsSnapshot {
	snapshot := &SignInMethodsSnapshot{Version: self.version, Rows: NewSignInMethodRowList()}
	for _, row := range self.rows {
		copied := row
		snapshot.Rows.Add(&copied)
	}
	return snapshot
}

// The server's answer, or why there is none.
func (self *SignInMethodsViewController) answered(result *SignInMethodsResult, err error) {
	off := []string{}
	if err == nil && result != nil {
		answered := &signInMethodsAnswered{}
		if result.Methods != nil {
			answered.Methods = result.Methods.getAll()
		}
		if result.Off != nil {
			answered.Off = result.Off.getAll()
		}
		off = answered.Off
		if self.store != nil && !answered.empty() {
			self.store.setSignInMethods(answered)
		}
	}
	snapshot := func() *SignInMethodsSnapshot {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		changed := false
		for i := range self.rows {
			isOff := slices.Contains(off, self.rows[i].Method)
			if self.rows[i].Off != isOff {
				self.rows[i].Off = isOff
				changed = true
			}
		}
		if !changed || self.closed {
			return nil
		}
		self.version += 1
		return self.snapshotWithLock()
	}()
	if snapshot == nil {
		return
	}
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			listener.SignInMethodsChanged(snapshot)
		})
	}
}

// ---- the store

const signInMethodsFileName = "sign-in-methods.json"

// the file holds a few names
const signInMethodsFileMaxByteCount = 4 * 1024

type signInMethodsFileStore string

// The last answer, nil when there is none or it cannot be read.
func (self signInMethodsFileStore) getSignInMethods() *signInMethodsAnswered {
	info, err := os.Lstat(string(self))
	if err != nil || !info.Mode().IsRegular() || signInMethodsFileMaxByteCount < info.Size() {
		return nil
	}
	content, err := os.ReadFile(string(self))
	if err != nil {
		return nil
	}
	var answered signInMethodsAnswered
	if err := json.Unmarshal(content, &answered); err != nil || answered.empty() {
		return nil
	}
	return &answered
}

// Best effort: without it the next opening draws every service first.
func (self signInMethodsFileStore) setSignInMethods(answered *signInMethodsAnswered) {
	content, err := json.Marshal(answered)
	if err != nil {
		return
	}
	_ = writeLocalStateFile(string(self), content)
}
