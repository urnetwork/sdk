package main

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
)

type snTopStandingTestSubscription func()

func (self snTopStandingTestSubscription) Close() {
	self()
}

// Concurrent raw handle release leaves the admitted call alive and refuses another call.
func TestSnTopStandingCallbackReleasesAfterConcurrentClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{})
		allowReturn := make(chan struct{})
		closed := make(chan struct{})
		var calls, released atomic.Int32
		callback := &snTopStandingCallback{
			changed: func() {
				if calls.Add(1) == 1 {
					close(entered)
					<-allowReturn
				}
			},
			release: func() { released.Add(1) },
		}
		handle := newHandle(&snTopStandingCallbackSub{
			Sub: snTopStandingTestSubscription(callback.StandingListenerDetached),
		})
		defer handleRelease(handle)
		go callback.StandingChanged()
		<-entered
		func() {
			defer close(allowReturn)
			go func() {
				if !handleRelease(handle) {
					t.Error("releasing the subscription did not resolve its handle")
				}
				close(closed)
			}()
			synctest.Wait()
			select {
			case <-closed:
			default:
				t.Fatal("concurrent close waited for an admitted callback")
			}
			callback.StandingChanged()
			if calls.Load() != 1 || released.Load() != 0 {
				t.Fatalf("held callback saw %d invocations and %d releases", calls.Load(), released.Load())
			}
		}()
		synctest.Wait()
		callback.StandingListenerDetached()
		if released.Load() != 1 {
			t.Fatalf("retirement released the capture %d times", released.Load())
		}
	})
}

// Unsubscribing from inside the callback must finish before its data is released.
func TestSnTopStandingCallbackCanCloseItself(t *testing.T) {
	var released int
	callback := &snTopStandingCallback{release: func() { released++ }}
	callback.changed = func() {
		callback.StandingListenerDetached()
		if released != 0 {
			t.Error("self-close released a capture before its callback returned")
		}
	}
	callback.StandingChanged()
	callback.StandingListenerDetached()
	if released != 1 {
		t.Fatalf("self-close released the capture %d times", released)
	}
}

// The ABI transfers user data at entry, even when no subscription can be made.
func TestSnTopStandingCallbackReleasesRejectedRegistration(t *testing.T) {
	var released int
	handle := addSnTopStandingListener(0, func() {
		t.Error("a rejected handle invoked its standing callback")
	}, func() { released++ })
	if handle != 0 || released != 1 {
		t.Fatalf("rejected registration returned handle %d after %d releases", handle, released)
	}
}
