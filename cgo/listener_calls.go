package main

/*
#include "callbacks.h"

static inline void sub_done(urnet_sub_done_cb done, void* user_data) {
	if (done != 0) {
		done(user_data);
	}
}
*/
import "C"

import (
	"sync"
	"unsafe"

	"github.com/urnetwork/sdk"
)

// The calls of one registered listener, counted so that its user data can go once none is running. A nil one counts
// nothing: a callback that is no subscription's.
type listenerCalls struct {
	stateLock sync.Mutex
	// no call starts once set
	retired bool
	running int
	dones   []func()
}

// Starts a call, which leave ends. False once the listener is retired: the call is dropped.
func (self *listenerCalls) enter() bool {
	if self == nil {
		return true
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.retired {
		return false
	}
	self.running += 1
	return true
}

func (self *listenerCalls) leave() {
	if self == nil {
		return
	}
	for _, done := range func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.running -= 1
		return self.takeDonesWithLock()
	}() {
		done()
	}
}

// Lets no further call start, and runs done once every call that did has returned: before this returns where none is
// running, else on the thread of the last. It never waits, so a listener can end its own subscription.
func (self *listenerCalls) retire(done func()) {
	if self == nil {
		done()
		return
	}
	for _, each := range func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.retired = true
		self.dones = append(self.dones, done)
		return self.takeDonesWithLock()
	}() {
		each()
	}
}

func (self *listenerCalls) takeDonesWithLock() []func() {
	if !self.retired || self.running != 0 {
		return nil
	}
	dones := self.dones
	self.dones = nil
	return dones
}

// A subscription with the calls of its listener.
type listenerSub struct {
	sdk.Sub
	calls *listenerCalls
}

func (self *listenerSub) closeThen(done func()) {
	self.Close()
	self.calls.retire(done)
}

// The end of a listener whose registration takes a release function of its own: a call that runs from here until that
// release has run.
func releasedListenerCalls(release func()) (*listenerCalls, func()) {
	calls := &listenerCalls{running: 1}
	return calls, sync.OnceFunc(func() {
		defer calls.leave()
		if release != nil {
			release()
		}
	})
}

// The handle of a subscription made for a listener, 0 for none.
func newListenerHandle(sub sdk.Sub, calls *listenerCalls) uint64 {
	if sub == nil {
		return 0
	}
	return newHandle(&listenerSub{Sub: sub, calls: calls})
}

// Closes the subscription of handle and runs done once, after the last call of its listener. A handle that is no
// subscription has no listener, so done runs at once.
func closeSubThen(handle uint64, done func()) {
	sub, ok := resolveHandle[sdk.Sub](handle, "urnet_sub_close_then")
	if !ok || sub == nil {
		done()
		return
	}
	if listener, ok := sub.(interface{ closeThen(done func()) }); ok {
		listener.closeThen(done)
		return
	}
	sub.Close()
	done()
}

func cCloseSubThen(self C.uint64_t, done C.urnet_sub_done_cb, userData unsafe.Pointer) {
	closeSubThen(uint64(self), func() { C.sub_done(done, userData) })
}
