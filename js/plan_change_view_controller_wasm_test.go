//go:build js

// The change to yearly screen as ur.io opens it: through the account host, its
// state and its actions. Nothing leaves the machine: a request fails at
// loopback, and nothing is paid without amounts that were shown.
package main

import (
	"syscall/js"
	"testing"
	"time"
)

func TestPlanChangeWasmBindsTheStateAndActions(t *testing.T) {
	host := NewAccountHost(js.Null(), []js.Value{js.ValueOf("http://127.0.0.1:9"), js.ValueOf("ws://127.0.0.1:9"), js.ValueOf("")}).(js.Value)
	// called at the end: a closed host's controller changes nothing
	defer func() { awaitApiPromise(t, host.Call("close")) }()
	vc := host.Call("openPlanChangeViewController")
	defer vc.Call("close")
	for _, method := range []string{"start", "stop", "close", "getState", "addPlanChangeListener", "open", "pay"} {
		if vc.Get(method).Type() != js.TypeFunction {
			t.Fatalf("the plan change controller has no %s", method)
		}
	}

	// before open: nothing, with every field of the type
	check := func(state js.Value, phase string) {
		t.Helper()
		if got := state.Get("phase").String(); got != phase {
			t.Fatalf("the phase is %q, want %q", got, phase)
		}
		for _, field := range []string{"amount_due", "credit", "renew_price"} {
			if !state.Get(field).IsNull() {
				t.Fatalf("%s is not null", field)
			}
		}
		if state.Get("end_time_millis").Int() != 0 || state.Get("confirm_url").String() != "" || state.Get("message_key").String() != "" {
			t.Fatalf("a state without amounts is %s", js.Global().Get("JSON").Call("stringify", state).String())
		}
	}
	check(vc.Call("getState"), "none")

	// nothing was shown, so nothing is paid
	vc.Call("pay")
	check(vc.Call("getState"), "none")

	// a listener gets the state, and its subscription is the function that ends it
	phases := make(chan js.Value, 4)
	listener := js.FuncOf(func(this js.Value, args []js.Value) any {
		phases <- args[0]
		return nil
	})
	defer listener.Release()
	unsubscribe := vc.Call("addPlanChangeListener", listener)
	if unsubscribe.Type() != js.TypeFunction {
		t.Fatalf("a listener's subscription is a %s", unsubscribe.Type())
	}
	vc.Call("open")
	select {
	case state := <-phases:
		check(state, "loading")
	case <-time.After(2 * time.Second):
		t.Fatal("the listener got no state")
	}
	unsubscribe.Invoke()
}
