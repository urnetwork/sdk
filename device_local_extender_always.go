//go:build !sidecar_page

package sdk

// device_local_extender_always.go -- always use extenders, the device side
// (EXTENDER-ALWAYS.md; connect EXTENDER.md E9).
//
// The setting is one of the device's catalog preferences
// (device_local_preference_catalog.go): saved with the others once the host
// turned on autosave, and applied by Load at the device's start, so it holds
// across restarts and with the app closed. The device keeps the value it
// applied and hands it to the client strategy of its network space, which
// every api call and platform transport of the device dials through; the
// strategy does the rest (connect ClientStrategy.SetAlwaysUseExtenders). The
// window transports follow through their policy: an h3 mode the user pinned
// has no extender path, so h1 stands in for it while the setting is on
// (windowTransportPolicy).
//
// The switch is always available (owner, 2026-12-04): an app may set it before
// there is a device, and before the first connect, through the account's
// local state (LocalState.SetAlwaysUseExtenders), into the same record the
// device saves. A device takes the account's record when it is built, else
// off (applyStoredAlwaysUseExtenders), so it is in force before anything of the
// device dials -- the one catalog preference a constructor applies, since it
// only ever narrows where the device dials. Load applies the same record
// again, and a value set on the device later wins, as the last write does. A
// sign-out removes the record with the account's other settings, so the next
// device starts off, and the space's strategy, which outlives a device, never
// carries a signed-out account's value into it. A hosted device refuses the
// setting, since its strategy is its host's.
//
// The app's own api calls follow it too (owner, 2026-12-04): a space puts the
// account's saved setting on its strategy when it is built and follows every
// write of it in its process -- the account's setter, a sign-out -- so the
// app process's strategy, which a remote device's process does not share,
// takes it as the device's does (followAlwaysUseExtenders). A remote applies a
// value it is given to its own space as well, and a device running in the
// process follows a write of the account's record, the last write winning.
//
// The device's value is an atomic, read with no lock; the strategy is applied
// after every lock is released, from the value at that moment, so concurrent
// changes converge on the last one.

import (
	"context"
	"os"
	"path/filepath"

	"github.com/urnetwork/connect"
)

const (
	// the preference catalog name and file of the setting
	alwaysUseExtendersPreference = "always-use-extenders"
	alwaysUseExtendersFileName   = ".always_use_extenders"
)

// SetAlwaysUseExtenders turns always use extenders on or off, saves it when
// autosave is on, and applies it at once (Device.SetAlwaysUseExtenders).
func (self *DeviceLocal) SetAlwaysUseExtenders(alwaysUseExtenders bool) {
	_ = self.setLocalCatalogPreference(alwaysUseExtendersPreference, alwaysUseExtenders)
}

// GetAlwaysUseExtenders is the setting this device applied, off by default.
// It never waits on a lock.
func (self *DeviceLocal) GetAlwaysUseExtenders() bool {
	return self.alwaysUseExtenders.Load()
}

// Applies without saving; its owning operation runs the returned work once
// every lock is released.
func (self *DeviceLocal) applyAlwaysUseExtendersWithLock(alwaysUseExtenders bool) (func(), error) {
	if self.hostedIncompatibleGuarded("SetAlwaysUseExtenders") {
		return nil, nil
	}
	// applied even when the device holds the value already: the space's
	// strategy may have been set since, by the account's record
	self.alwaysUseExtenders.Store(alwaysUseExtenders)
	return self.applyAlwaysUseExtenders, nil
}

// Puts the account's saved setting, else off, on the space's strategy as the
// device is built. A read of the one record, as a remote reads it for its
// device (queueSavedSettings): a sign-out removed it with the account, so
// what is there is the signed-in account's.
func (self *DeviceLocal) applyStoredAlwaysUseExtenders(localState *LocalState) {
	if self.settings.HostedIncompatible || self.clientStrategy == nil {
		return
	}
	alwaysUseExtenders := false
	if localState != nil {
		alwaysUseExtenders, _ = localState.alwaysUseExtendersIfSet()
	}
	self.alwaysUseExtenders.Store(alwaysUseExtenders)
	self.clientStrategy.SetAlwaysUseExtenders(alwaysUseExtenders)
	if localState != nil {
		// until the device closes
		context.AfterFunc(self.ctx, localState.addAlwaysUseExtendersListener(self.alwaysUseExtendersStored))
	}
}

// The account's saved setting changed by a write in this process: the device
// takes it, as its space's strategy does. Called with no lock held, but by a
// writer that may hold locks of its own -- a sign-out -- so the device's work
// runs on a goroutine, which reads the value it runs with and so converges on
// the last one.
func (self *DeviceLocal) alwaysUseExtendersStored(alwaysUseExtenders bool) {
	self.alwaysUseExtenders.Store(alwaysUseExtenders)
	go connect.HandleError(func() {
		if self.ctx.Err() != nil {
			return
		}
		self.applyAlwaysUseExtenders()
	})
}

// Puts the account's saved setting on the space's strategy and follows every
// write of it in this process, for as long as the space lives. A space with no
// local state, and a hosted one, whose strategy dials for others, keep their
// strategies as built.
func (self *NetworkSpace) followAlwaysUseExtenders() {
	if self.asyncLocalState == nil || self.clientStrategy == nil || self.hostedIncompatible {
		return
	}
	localState := self.asyncLocalState.GetLocalState()
	// subscribed before the read, so a write in between is not missed
	context.AfterFunc(self.ctx, localState.addAlwaysUseExtendersListener(self.clientStrategy.SetAlwaysUseExtenders))
	alwaysUseExtenders, _ := localState.alwaysUseExtendersIfSet()
	self.clientStrategy.SetAlwaysUseExtenders(alwaysUseExtenders)
}

// Calls `listener` with the account's saved setting each time a write in this
// process may have changed it, with no lock held (alwaysUseExtendersStored).
// Returns the unsubscribe, which may be called more than once.
func (self *LocalState) addAlwaysUseExtendersListener(listener func(bool)) func() {
	if self.alwaysUseExtendersListeners == nil {
		return func() {}
	}
	callbackId := self.alwaysUseExtendersListeners.Add(listener)
	return func() {
		self.alwaysUseExtendersListeners.Remove(callbackId)
	}
}

// Tells the listeners the account's setting as saved now, off when none is.
// Called with no lock held, after a write that may have changed it.
func (self *LocalState) alwaysUseExtendersStored() {
	if self.alwaysUseExtendersListeners == nil {
		return
	}
	alwaysUseExtenders, _ := self.alwaysUseExtendersIfSet()
	for _, listener := range self.alwaysUseExtendersListeners.Get() {
		connect.HandleError(func() {
			listener(alwaysUseExtenders)
		})
	}
}

// Hands the device's value at this moment to its strategy and its window
// transports, and publishes the extender status the drawer reads. Called with
// no lock held.
func (self *DeviceLocal) applyAlwaysUseExtenders() {
	alwaysUseExtenders := self.alwaysUseExtenders.Load()
	if self.log != nil {
		self.log.Infof("[device]always use extenders = %t\n", alwaysUseExtenders)
	}
	self.clientStrategy.SetAlwaysUseExtenders(alwaysUseExtenders)
	var apiGenerator *connect.ApiMultiClientGenerator
	var transportSettings *TransportSettings
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		apiGenerator = self.apiMultiClientGenerator
		transportSettings = cloneTransportSettings(self.transportSettings)
	}()
	if apiGenerator != nil {
		// an h3 mode the user pinned gives way to h1 while the setting is on,
		// and comes back when it is off; an unchanged policy is a no-op
		mode, preferences := windowTransportPolicy(transportSettings, alwaysUseExtenders)
		apiGenerator.SetPlatformTransportPolicy(mode, preferences)
	}
	if self.networkSpace != nil {
		self.networkSpace.extenderStatusChanged()
	}
}

// The policy of the window transports: the user's, and while every dial goes
// through an extender, one whose transports can dial. The h3 modes have no
// extender path and wait (connect PlatformTransport.waitH3ExtenderPath), so an
// h3 mode the user pinned, or an auto policy without h1, carries on h1 instead.
// An auto policy with h1 is kept: its h1 carries the transports while its h3
// modes wait.
func windowTransportPolicy(
	transportSettings *TransportSettings,
	alwaysUseExtenders bool,
) (connect.TransportMode, map[connect.TransportMode]int) {
	mode, preferences := toConnectTransportPolicy(transportSettings, false)
	if !alwaysUseExtenders || mode == connect.TransportModeH1 {
		return mode, preferences
	}
	if mode == connect.TransportModeAuto {
		if _, ok := preferences[connect.TransportModeH1]; ok {
			return mode, preferences
		}
	}
	return connect.TransportModeH1, nil
}

// SetAlwaysUseExtenders saves the always use extenders setting with the
// signed-in account's settings (EXTENDER-ALWAYS.md), for an app to set before
// there is a device or before the first connect: the device built next starts
// with it, and a remote built next queues it for its device. It is the record
// the device itself saves, and a sign-out removes it with the rest of the
// account. Dropped while the space is signed out, as the other account
// settings are (local_state_sign_in.go). The space's strategy, and a device
// running in this process, follow it; a device in another process does not:
// set that one on the device.
func (self *LocalState) SetAlwaysUseExtenders(alwaysUseExtenders bool) error {
	err := self.writeSignedIn(func() error {
		return self.saveCatalogPreferenceWithLock(alwaysUseExtendersPreference, alwaysUseExtenders)
	})
	self.alwaysUseExtendersStored()
	return err
}

// GetAlwaysUseExtenders is the setting saved with the account, off when none
// is.
func (self *LocalState) GetAlwaysUseExtenders() bool {
	alwaysUseExtenders, _ := self.alwaysUseExtendersIfSet()
	return alwaysUseExtenders
}

// The saved setting and whether there is one; an unreadable record is none.
// A plain read of the one file, as blockerEnabledIfSet's, under no lock.
func (self *LocalState) alwaysUseExtendersIfSet() (bool, bool) {
	path := filepath.Join(self.localStorageDir, alwaysUseExtendersFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}
	value, err := decodeLocalPreference(alwaysUseExtendersPreference, data)
	if err != nil {
		return false, false
	}
	return value.(bool), true
}
