package main

import (
	"reflect"
	"testing"
	"testing/synctest"
	"unsafe"

	"github.com/urnetwork/sdk/cgo/abitest"
)

type testListenerSub func()

func (self testListenerSub) Close() {
	self()
}

// A C function pointer as the parameter of an export.
func testListenerFunction(export any, parameter int, function unsafe.Pointer) reflect.Value {
	return reflect.NewAt(reflect.TypeOf(export).In(parameter).Elem(), function)
}

// A subscription ended during a call closes at once and tells its end after that call has returned. No call starts
// after the end.
func TestSubCloseThenWaitsForARunningCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := &listenerCalls{}
		closed, done := 0, 0
		handle := newListenerHandle(testListenerSub(func() { closed += 1 }), calls)
		defer handleRelease(handle)
		entered, resume := make(chan struct{}), make(chan struct{})
		go func() {
			if !calls.enter() {
				t.Error("a call of an open listener was dropped")
			}
			defer calls.leave()
			close(entered)
			<-resume
		}()
		<-entered
		closeSubThen(handle, func() { done += 1 })
		if closed != 1 || done != 0 || calls.enter() {
			t.Fatalf("during a call: %d closes and %d ends", closed, done)
		}
		close(resume)
		synctest.Wait()
		if done != 1 {
			t.Fatalf("after the call: %d ends", done)
		}
		closeSubThen(handle, func() { done += 1 })
		if done != 2 {
			t.Fatal("a subscription that ended did not answer another end")
		}
	})
}

// A listener ends its own subscription without waiting for itself.
func TestSubCloseThenInsideTheListener(t *testing.T) {
	calls := &listenerCalls{}
	handle := newListenerHandle(testListenerSub(func() {}), calls)
	defer handleRelease(handle)
	done := false
	if !calls.enter() {
		t.Fatal("a call of an open listener was dropped")
	}
	closeSubThen(handle, func() { done = true })
	if done {
		t.Fatal("the end came inside the call")
	}
	calls.leave()
	if !done {
		t.Fatal("the end did not follow the call")
	}
}

// The export answers its C callback once for a listener that runs no call, for a listener that has its own release,
// whose user data goes first, and for a handle that is no subscription.
func TestSubCloseThenExportAnswersOnce(t *testing.T) {
	released := 0
	calls, release := releasedListenerCalls(func() { released += 1 })
	unknown := newHandle(&struct{}{})
	handleRelease(unknown)
	for name, handle := range map[string]uint64{
		"a listener":           newListenerHandle(testListenerSub(func() {}), &listenerCalls{}),
		"no listener":          newListenerHandle(testListenerSub(func() {}), nil),
		"its own release":      newHandle(&snTopStandingCallbackSub{Sub: testListenerSub(release), calls: calls}),
		"an unknown handle":    unknown,
		"no handle":            0,
		"not a subscription's": newHandle(&struct{}{}),
	} {
		counter := abitest.NewCounter()
		socketABICall(urnet_sub_close_then, handle, testListenerFunction(urnet_sub_close_then, 1, counter.Function()), counter.UserData())
		if counter.Count() != 1 {
			t.Errorf("%s: %d ends", name, counter.Count())
		}
		counter.Free()
		handleRelease(handle)
	}
	if released != 1 {
		t.Errorf("%d releases of the registration's own", released)
	}
}

// A generated listener counts its calls, and one that ended calls no C function again.
func TestGeneratedListenerEndsWithItsSubscription(t *testing.T) {
	counter := abitest.NewCounter()
	defer counter.Free()
	calls := &listenerCalls{}
	listener := testingAbiAdapter(t, &cAdapterSidecarMailBookListener{calls: calls}, counter.UserData(), map[string]unsafe.Pointer{
		"cbOnBookChanged": counter.Function(),
	})
	listener.OnBookChanged()
	handle := newListenerHandle(testListenerSub(func() {}), calls)
	defer handleRelease(handle)
	ended := false
	closeSubThen(handle, func() { ended = true })
	listener.OnBookChanged()
	if counter.Count() != 1 || !ended {
		t.Fatalf("%d calls, ended %t", counter.Count(), ended)
	}
}
