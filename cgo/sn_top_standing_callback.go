package main

/*
#include "callbacks.h"
*/
import "C"

import (
	"sync"
	"unsafe"

	"github.com/urnetwork/sdk"
)

// Owns the native user's callback until registration ends and admitted calls return.
type snTopStandingCallback struct {
	stateLock     sync.Mutex
	changed       func()
	release       func()
	inFlightCount int
}

// Admits one call before exposing its user data to foreign code.
func (self *snTopStandingCallback) StandingChanged() {
	self.stateLock.Lock()
	changed := self.changed
	if changed == nil {
		self.stateLock.Unlock()
		return
	}
	self.inFlightCount++
	self.stateLock.Unlock()

	defer self.finish()
	changed()
}

// Rejects new calls without joining a caller that can be inside its callback.
func (self *snTopStandingCallback) StandingListenerDetached() {
	self.stateLock.Lock()
	self.changed = nil
	release := self.takeReleaseWithLock()
	self.stateLock.Unlock()
	if release != nil {
		release()
	}
}

// An admitted call has returned and no longer needs the native capture.
func (self *snTopStandingCallback) finish() {
	self.stateLock.Lock()
	self.inFlightCount--
	release := self.takeReleaseWithLock()
	self.stateLock.Unlock()
	if release != nil {
		release()
	}
}

// Takes ownership of the final cleanup once, after retirement and the last call.
func (self *snTopStandingCallback) takeReleaseWithLock() func() {
	if self.changed != nil || self.inFlightCount != 0 {
		return nil
	}
	release := self.release
	self.release = nil
	return release
}

// Releasing a raw Standing subscription also retires the native registration.
type snTopStandingCallbackSub struct {
	sdk.Sub
}

func (self *snTopStandingCallbackSub) releaseHandle() {
	self.Close()
}

// Transfers user data at the ABI entry, including when the handle refuses.
func cAddSnTopStandingListener(
	self C.uint64_t,
	callback C.urnet_sn_top_standing_cb,
	userData unsafe.Pointer,
	releaseUserData C.urnet_sn_top_standing_cb,
) C.uint64_t {
	var changed, release func()
	if callback != nil {
		changed = func() { C.urnet_invoke_sn_top_standing(callback, userData) }
	}
	if releaseUserData != nil {
		release = func() { C.urnet_invoke_sn_top_standing(releaseUserData, userData) }
	}
	return C.uint64_t(addSnTopStandingListener(uint64(self), changed, release))
}

// Installs the native listener's independent lifetime on the controller's subscription.
func addSnTopStandingListener(handle uint64, changed, release func()) (subscription uint64) {
	callback := &snTopStandingCallback{changed: changed, release: release}
	defer func() {
		if subscription == 0 {
			callback.StandingListenerDetached()
		}
	}()

	controller, ok := resolveHandle[*sdk.SnTopStandingViewController](handle, "urnet_sn_top_standing_view_controller_add_standing_listener")
	if !ok {
		return 0
	}
	var listener sdk.SnTopStandingListener
	if changed != nil {
		listener = callback
	} else {
		callback.StandingListenerDetached()
	}
	return newHandle(&snTopStandingCallbackSub{Sub: controller.AddStandingListener(listener)})
}
