//go:build js

// The web's beta actions and plan snapshot through the account host.
package main

import (
	"syscall/js"
	"testing"

	"github.com/urnetwork/sdk"
)

// An unopened plan shows nothing. An empty program is rejected locally.
func TestEarlyAccessWasmSnapshotAndActions(t *testing.T) {
	host := NewAccountHost(js.Null(), []js.Value{
		js.ValueOf("http://127.0.0.1:9"),
		js.ValueOf("ws://127.0.0.1:9"),
		js.ValueOf(""),
	}).(js.Value)
	defer func() { awaitApiPromise(t, host.Call("close")) }()
	balance := host.Call("openSubscriptionBalanceViewController")
	defer func() { awaitApiPromise(t, balance.Call("close")) }()
	snapshot := balance.Call("getEarlyAccess", sdk.EarlyAccessProgramSidecar)
	if snapshot.Get("program").String() != sdk.EarlyAccessProgramSidecar ||
		snapshot.Get("view").String() != sdk.EarlyAccessViewHidden ||
		snapshot.Get("offered").Bool() || snapshot.Get("version").Int() < 1 {
		t.Fatal("unexpected snapshot before the first plan")
	}
	for _, action := range []string{"earlyAccessRequest", "earlyAccessLeave"} {
		_, rejection := awaitApiPromise(t, host.Call(action, " "))
		if rejection.IsUndefined() || rejection.Get("message").String() != sdk.ErrEarlyAccessProgramRequired.Error() {
			t.Errorf("%s returned %v for an empty program", action, rejection)
		}
	}
}
