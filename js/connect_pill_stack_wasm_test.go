//go:build js

package main

// The web app's pill stack reads the page's state object with the sdk's field
// names in the page's camel case, and answers the sdk's pills.

import (
	"syscall/js"
	"testing"

	"github.com/urnetwork/sdk/v2026"
)

func TestConnectPillStackForReadsThePageState(t *testing.T) {
	state := js.Global().Get("Object").New()
	state.Set("pro", true)
	state.Set("windowType", sdk.WindowTypeSpeed)
	state.Set("connectionStatus", sdk.Connected)
	pills := jsConnectPillStackFor(js.Undefined(), []js.Value{state}).(js.Value)
	if pills.Length() != 4 {
		t.Fatalf("%d pills, want 4", pills.Length())
	}
	mode := pills.Index(0)
	if mode.Get("Kind").String() != sdk.ConnectPillKindMode || !mode.Get("Visible").Bool() ||
		mode.Get("LabelKey").String() != "connect_pill_speed" {
		t.Fatalf("mode pill %s", js.Global().Get("JSON").Call("stringify", mode).String())
	}

	// no state: the Free plan, disconnected, no pill shows
	pills = jsConnectPillStackFor(js.Undefined(), nil).(js.Value)
	for i := 0; i < pills.Length(); i += 1 {
		if pills.Index(i).Get("Visible").Bool() {
			t.Fatalf("no state: pill %d shows", i)
		}
	}
}
