//go:build !ios_extension && !js && !sidecar_http

package main

/*
#include <stdint.h>

typedef void (*urnet_sidecar_harness_work_cb)(void* user_data, const char* state_json);
typedef void (*urnet_sidecar_harness_work_release_cb)(void* user_data);

static inline void harness_work_state(urnet_sidecar_harness_work_cb callback, void* user_data, const char* state_json) {
	callback(user_data, state_json);
}

static inline void harness_work_release(urnet_sidecar_harness_work_release_cb callback, void* user_data) {
	callback(user_data);
}
*/
import "C"

import (
	"unsafe"

	"github.com/urnetwork/sdk"
)

// The SDK's subscription worker owns calls to this listener and retires it
// after its last admitted callback returns.
type sidecarHarnessWorkCallback struct {
	onState func(string)
	release func()
}

func (self *sidecarHarnessWorkCallback) OnWorkState(stateJson string) {
	self.onState(stateJson)
}

func (self *sidecarHarnessWorkCallback) HarnessWorkListenerDetached() {
	if self.release != nil {
		self.release()
	}
}

// The raw handle releases the same subscription as an explicit Sub.Close.
type sidecarHarnessWorkCallbackSub struct {
	sdk.Sub
	calls *listenerCalls
}

func (self *sidecarHarnessWorkCallbackSub) releaseHandle() {
	self.Close()
}

// Runs done after the registration has given its user data back.
func (self *sidecarHarnessWorkCallbackSub) closeThen(done func()) {
	self.Close()
	self.calls.retire(done)
}

// The ABI entry transfers userdata, including when registration is refused.
func cSubscribeSidecarHarnessWork(
	self C.uint64_t,
	callback C.urnet_sidecar_harness_work_cb,
	userData unsafe.Pointer,
	releaseUserData C.urnet_sidecar_harness_work_release_cb,
	outError **C.char,
) C.uint64_t {
	var onState func(string)
	var release func()
	if callback != nil {
		onState = func(stateJson string) {
			state := cString(stateJson)
			defer cStringFree(state)
			C.harness_work_state(callback, userData, state)
		}
	}
	if releaseUserData != nil {
		release = func() { C.harness_work_release(releaseUserData, userData) }
	}
	handle, err := addSidecarHarnessWorkListener(uint64(self), onState, release)
	setErrorOut(outError, err)
	return C.uint64_t(handle)
}

func addSidecarHarnessWorkListener(handle uint64, onState func(string), release func()) (uint64, error) {
	return registerSidecarHarnessWorkCallback(func(listener sdk.SidecarHarnessWorkListener) (sdk.Sub, error) {
		work, ok := resolveHandle[*sdk.SidecarHarnessWork](handle, "urnet_sidecar_harness_work_subscribe")
		if !ok {
			return nil, nil
		}
		return work.Subscribe(listener)
	}, onState, release)
}

// A rejected registration never starts a worker and releases its capture here.
func registerSidecarHarnessWorkCallback(
	subscribe func(sdk.SidecarHarnessWorkListener) (sdk.Sub, error),
	onState func(string),
	release func(),
) (handle uint64, err error) {
	calls, release := releasedListenerCalls(release)
	callback := &sidecarHarnessWorkCallback{onState: onState, release: release}
	defer func() {
		if handle == 0 {
			callback.HarnessWorkListenerDetached()
		}
	}()
	var listener sdk.SidecarHarnessWorkListener
	if onState != nil {
		listener = callback
	}
	sub, err := subscribe(listener)
	if err != nil || sub == nil {
		return 0, err
	}
	return newHandle(&sidecarHarnessWorkCallbackSub{Sub: sub, calls: calls}), nil
}
