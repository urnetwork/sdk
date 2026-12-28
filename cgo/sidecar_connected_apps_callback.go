package main

/*
#include "callbacks.h"
*/
import "C"

import (
	"unsafe"

	"github.com/urnetwork/sdk"
)

// The Connected apps adapter over the shared native listener lifetime.
type sidecarConnectedAppsCallback retainedListener

// Delivers one change under the native admission guard.
func (self *sidecarConnectedAppsCallback) OnConnectedAppsChanged() {
	(*retainedListener)(self).notify()
}

// Ends callback admission when the controller retires this registration.
func (self *sidecarConnectedAppsCallback) ConnectedAppsListenerDetached() {
	(*retainedListener)(self).retire()
}

// Releasing the raw subscription retires its native registration.
type sidecarConnectedAppsCallbackSub struct {
	sdk.Sub
	calls *listenerCalls
}

// Unsubscribes when the raw handle is released.
func (self *sidecarConnectedAppsCallbackSub) releaseHandle() {
	self.Close()
}

// Runs done after the registration has given its user data back.
func (self *sidecarConnectedAppsCallbackSub) closeThen(done func()) {
	self.Close()
	self.calls.retire(done)
}

// Transfers user data at the native entry, including when registration is refused.
func cAddSidecarConnectedAppsListener(
	self C.uint64_t,
	callback C.urnet_sidecar_connected_apps_cb,
	userData unsafe.Pointer,
	releaseUserData C.urnet_sidecar_connected_apps_cb,
) C.uint64_t {
	var changed, release func()
	if callback != nil {
		changed = func() { C.urnet_invoke_sidecar_connected_apps(callback, userData) }
	}
	if releaseUserData != nil {
		release = func() { C.urnet_invoke_sidecar_connected_apps(releaseUserData, userData) }
	}
	return C.uint64_t(addSidecarConnectedAppsListener(uint64(self), changed, release))
}

// Gives the native listener the independent lifetime of its subscription.
func addSidecarConnectedAppsListener(handle uint64, changed, release func()) (subscription uint64) {
	calls, release := releasedListenerCalls(release)
	callback := &sidecarConnectedAppsCallback{changed: changed, release: release}
	defer func() {
		if subscription == 0 {
			callback.ConnectedAppsListenerDetached()
		}
	}()

	controller, ok := resolveHandle[*sdk.SidecarConnectedApps](handle, "urnet_sidecar_connected_apps_add_listener")
	if !ok {
		return 0
	}
	var listener sdk.SidecarConnectedAppsListener
	if changed != nil {
		listener = callback
	} else {
		callback.ConnectedAppsListenerDetached()
	}
	return newHandle(&sidecarConnectedAppsCallbackSub{Sub: controller.AddListener(listener), calls: calls})
}
