package sdk

// The app's appearance (owner, 2026-12-07): dark, light, or auto, which
// follows the device's own light or dark setting. Auto is the default, so a
// new install and a missing or unreadable record read auto.
//
// It is a device-level display preference, kept across a sign-out
// (keptAcrossSignOut), as the apps keep their other device-level interface
// choices (the macOS menu bar item, the Android quick connect tile) outside the
// account's state. A sign-out wipes the account's settings because they can
// identify the user to the next account on a shared device (split tunnel
// rules, a personal DoH address); the appearance identifies nobody, and the
// sign-in screens draw with it before any account exists. So it is also
// written while signed out, unlike the account's settings (writeSignedIn).
//
// Every app reads it from its local state at start, draws with it, and follows
// AddAppearanceChangeListener, which this process's writes notify with no lock
// held.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/urnetwork/connect"
)

type Appearance = string

// The constants spell string, not Appearance: gobind skips a constant whose
// type is an alias, and the android build's export check then fails
// (build/cmd/mobileexports, TestMobileApiAvoidsAliasesGobindMishandles).
const (
	// follows the device's light or dark setting; the default
	AppearanceAuto  string = "auto"
	AppearanceDark  string = "dark"
	AppearanceLight string = "light"
)

const appearanceFileName = ".appearance"

// fires on each change of the appearance saved in this process, with the new
// value. Called with no lock held, on the writer's goroutine.
type AppearanceChangeListener interface {
	AppearanceChanged(appearance string)
}

// One of AppearanceAuto, AppearanceDark or AppearanceLight; anything else is
// not an appearance.
func normalAppearance(appearance string) (Appearance, bool) {
	switch strings.ToLower(strings.TrimSpace(appearance)) {
	case AppearanceAuto:
		return AppearanceAuto, true
	case AppearanceDark:
		return AppearanceDark, true
	case AppearanceLight:
		return AppearanceLight, true
	default:
		return "", false
	}
}

// The saved appearance. AppearanceAuto when none is saved, and when the
// record is unreadable or names no appearance. Never empty.
func (self *LocalState) GetAppearance() string {
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, appearanceFileName))
	if err != nil {
		return AppearanceAuto
	}
	if appearance, ok := normalAppearance(string(data)); ok {
		return appearance
	}
	return AppearanceAuto
}

// Saves the appearance, signed in or not, and notifies the listeners when it
// changed. A value that is not an appearance is refused and changes nothing.
func (self *LocalState) SetAppearance(appearance string) error {
	normal, ok := normalAppearance(appearance)
	if !ok {
		return errors.New("unknown appearance")
	}
	changed := false
	err := func() error {
		self.authStateLock.Lock()
		defer self.authStateLock.Unlock()
		if self.GetAppearance() == normal {
			return nil
		}
		if err := self.writePreferenceBytesWithLock(appearanceFileName, []byte(normal)); err != nil {
			return err
		}
		changed = true
		return nil
	}()
	if changed {
		self.appearanceChanged(normal)
	}
	return err
}

func (self *LocalState) AddAppearanceChangeListener(listener AppearanceChangeListener) Sub {
	if self.appearanceListeners == nil {
		return newSub(func() {})
	}
	callbackId := self.appearanceListeners.Add(listener)
	return newSub(func() {
		self.appearanceListeners.Remove(callbackId)
	})
}

// Called with no lock held.
func (self *LocalState) appearanceChanged(appearance string) {
	if self.appearanceListeners == nil {
		return
	}
	for _, listener := range self.appearanceListeners.Get() {
		connect.HandleError(func() {
			listener.AppearanceChanged(appearance)
		})
	}
}
