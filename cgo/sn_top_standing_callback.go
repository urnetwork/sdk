package main

/*
#include "callbacks.h"
*/
import "C"

import (
	"unsafe"

	"github.com/urnetwork/sdk"
)

// The Standing adapter over the shared native listener lifetime.
type snTopStandingCallback retainedListener

// Admits one call before exposing its user data to foreign code.
func (self *snTopStandingCallback) StandingChanged() {
	(*retainedListener)(self).notify()
}

// Rejects new calls without joining a caller that can be inside its callback.
func (self *snTopStandingCallback) StandingListenerDetached() {
	(*retainedListener)(self).retire()
}

// Releasing a raw Standing subscription also retires the native registration.
type snTopStandingCallbackSub struct {
	sdk.Sub
	calls *listenerCalls
}

func (self *snTopStandingCallbackSub) releaseHandle() {
	self.Close()
}

// Runs done after the registration has given its user data back.
func (self *snTopStandingCallbackSub) closeThen(done func()) {
	self.Close()
	self.calls.retire(done)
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
	calls, release := releasedListenerCalls(release)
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
	return newHandle(&snTopStandingCallbackSub{Sub: controller.AddStandingListener(listener), calls: calls})
}
