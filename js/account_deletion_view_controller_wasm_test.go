//go:build js

// The delete-account sheet's warning as ur.io's Settings opens it: through the
// account host, its snapshot and its actions. Nothing leaves the machine: the
// test never starts the controller, and its cancel page answers before any
// request, since no check has answered.
package main

import (
	"strings"
	"syscall/js"
	"testing"
)

func TestAccountDeletionWasmBindsTheSnapshotAndActions(t *testing.T) {
	// loopback urls: a request the test did not mean to send fails there
	host := NewAccountHost(js.Null(), []js.Value{js.ValueOf("http://127.0.0.1:9"), js.ValueOf("ws://127.0.0.1:9"), js.ValueOf("")}).(js.Value)
	defer awaitApiPromise(t, host.Call("close"))
	vc := host.Call("openAccountDeletionViewController")
	defer vc.Call("close")
	for _, method := range []string{"start", "stop", "close", "current", "getSnapshot", "addAccountDeletionListener", "refresh", "cancelPage"} {
		if vc.Get(method).Type() != js.TypeFunction {
			t.Fatalf("the account deletion controller has no %s", method)
		}
	}
	if vc.Call("current").Bool() {
		t.Fatal("an unsigned warning could confirm deletion")
	}

	// before its first check: checking, with nothing to warn about, and the
	// subscriptions an array
	snapshot := vc.Call("getSnapshot")
	if !snapshot.Get("checking").Bool() || snapshot.Get("check_failed").Bool() || snapshot.Get("show_warning").Bool() {
		t.Fatalf("an unchecked controller: checking %t, check_failed %t, show_warning %t",
			snapshot.Get("checking").Bool(), snapshot.Get("check_failed").Bool(), snapshot.Get("show_warning").Bool())
	}
	subscriptions := snapshot.Get("subscriptions")
	if !js.Global().Get("Array").Call("isArray", subscriptions).Bool() || subscriptions.Length() != 0 {
		t.Fatalf("the subscriptions of an unchecked controller are %s", js.Global().Get("JSON").Call("stringify", subscriptions).String())
	}

	// a listener's subscription is the function that ends it
	listener := js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
	defer listener.Release()
	unsubscribe := vc.Call("addAccountDeletionListener", listener)
	if unsubscribe.Type() != js.TypeFunction {
		t.Fatalf("a listener's subscription is a %s", unsubscribe.Type())
	}
	unsubscribe.Invoke()

	// no page before a check answered: the promise resolves with no url and
	// the failed id
	page, rejected := awaitApiPromise(t, vc.Call("cancelPage", "apple"))
	if !rejected.IsUndefined() {
		t.Fatalf("the cancel page was rejected: %s", js.Global().Get("String").Invoke(rejected).String())
	}
	if page.Get("url").String() != "" || page.Get("error_id").String() != "failed" {
		t.Fatalf("the cancel page before a check is %q with %q", page.Get("url").String(), page.Get("error_id").String())
	}
}

// Both actions are separately exposed on the web account host. No sign-in
// means neither one may dispatch, even with all three Team fields present.
func TestAccountHostDeletionRequiresNetworkSignIn(t *testing.T) {
	host := NewAccountHost(js.Null(), []js.Value{js.ValueOf("http://127.0.0.1:9"), js.ValueOf("ws://127.0.0.1:9"), js.ValueOf("")}).(js.Value)
	defer awaitApiPromise(t, host.Call("close"))
	for _, action := range []struct {
		method string
		path   string
		args   []any
	}{
		{method: "networkDelete", path: "/auth/network-delete"},
		{method: "teamDelete", path: "/network/team-delete", args: []any{"00000000-0000-0000-0000-00000000a001", "test-team", "00000000-0000-0000-0000-00000000b001"}},
	} {
		if host.Get(action.method).Type() != js.TypeFunction {
			t.Fatalf("the web account has no %s", action.method)
		}
		value, rejected := awaitApiPromise(t, host.Call(action.method, action.args...))
		if !value.IsUndefined() || rejected.IsUndefined() || !strings.Contains(rejected.Get("message").String(), action.path) {
			t.Fatalf("%s did not refuse the missing sign-in locally: %v %v", action.method, value, rejected)
		}
	}
}
