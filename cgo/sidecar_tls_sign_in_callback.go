package main

/*
#include "callbacks.h"
*/
import "C"

import (
	"unsafe"

	"github.com/urnetwork/sdk"
)

// The public names' sign-in adapter over the shared native listener lifetime.
type sidecarTlsSignInCallback retainedListener

// Delivers one change under the native admission guard.
func (self *sidecarTlsSignInCallback) OnTlsSignInChanged() {
	(*retainedListener)(self).notify()
}

// Ends callback admission when the controller retires this registration.
func (self *sidecarTlsSignInCallback) TlsSignInListenerDetached() {
	(*retainedListener)(self).retire()
}

// Releasing the raw subscription retires its native registration.
type sidecarTlsSignInCallbackSub struct {
	sdk.Sub
	calls *listenerCalls
}

// Unsubscribes when the raw handle is released.
func (self *sidecarTlsSignInCallbackSub) releaseHandle() {
	self.Close()
}

// Runs done after the registration has given its user data back.
func (self *sidecarTlsSignInCallbackSub) closeThen(done func()) {
	self.Close()
	self.calls.retire(done)
}

// Transfers user data at the native entry, including when registration is refused.
func cAddSidecarTlsSignInListener(
	self C.uint64_t,
	callback C.urnet_sidecar_tls_sign_in_cb,
	userData unsafe.Pointer,
	releaseUserData C.urnet_sidecar_tls_sign_in_cb,
) C.uint64_t {
	var changed, release func()
	if callback != nil {
		changed = func() { C.urnet_invoke_sidecar_tls_sign_in(callback, userData) }
	}
	if releaseUserData != nil {
		release = func() { C.urnet_invoke_sidecar_tls_sign_in(releaseUserData, userData) }
	}
	return C.uint64_t(addSidecarTlsSignInListener(uint64(self), changed, release))
}

// Gives the native listener the independent lifetime of its subscription.
func addSidecarTlsSignInListener(handle uint64, changed, release func()) (subscription uint64) {
	calls, release := releasedListenerCalls(release)
	callback := &sidecarTlsSignInCallback{changed: changed, release: release}
	defer func() {
		if subscription == 0 {
			callback.TlsSignInListenerDetached()
		}
	}()

	controller, ok := resolveHandle[*sdk.SidecarTlsSignIn](handle, "urnet_sidecar_tls_sign_in_add_listener")
	if !ok {
		return 0
	}
	var listener sdk.SidecarTlsSignInListener
	if changed != nil {
		listener = callback
	} else {
		callback.TlsSignInListenerDetached()
	}
	return newHandle(&sidecarTlsSignInCallbackSub{Sub: controller.AddListener(listener), calls: calls})
}
