//go:build js

package main

// The connect screen's pill stack for the web app (sdk
// connect_pill_stack_view_controller.go). The page keeps no connect view
// controller of its own over its hosted device, so it applies the sdk's rule
// to what its connect screen shows, as the Windows and Linux connect pages do.

import (
	"encoding/json"
	"syscall/js"

	"github.com/urnetwork/sdk/v2026"
)

// URnetworkConnectPillStackFor(state): the pills in stack order, the hidden
// ones too (sdk.ConnectPillStackFor), for a state object whose keys are the
// sdk's field names in any case (platform, pro, windowType,
// postQuantumEncryption, connectionStatus, killSwitch, systemStopped). Each
// pill has the sdk's field names: Kind, Visible, LabelKey, TagKey, IconId,
// TrailingIconId, AccessibilityLabelKey, Tappable, Tone.
func jsConnectPillStackFor(this js.Value, args []js.Value) any {
	state := sdk.NewConnectPillStackState()
	if 0 < len(args) && args[0].Type() == js.TypeObject {
		raw := js.Global().Get("JSON").Call("stringify", args[0]).String()
		if err := json.Unmarshal([]byte(raw), state); err != nil {
			state = sdk.NewConnectPillStackState()
		}
	}
	return jsJson(sdk.ConnectPillStackFor(state))
}

func registerConnectPillStackExports() {
	js.Global().Set("URnetworkConnectPillStackFor", js.FuncOf(jsConnectPillStackFor))
	// ConnectPillNextWindowType(windowType): the window type a tap on the mode
	// pill switches to, "" for none
	js.Global().Set("URnetworkConnectPillNextWindowType", js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(sdk.ConnectPillNextWindowType(stringArg(args, 0)))
	}))
	// ConnectPillToastKeyFor(windowType): the localization key of the toast
	// after the mode switched to windowType
	js.Global().Set("URnetworkConnectPillToastKeyFor", js.FuncOf(func(this js.Value, args []js.Value) any {
		return js.ValueOf(sdk.ConnectPillToastKeyFor(stringArg(args, 0)))
	}))
	// how long the toast shows, in milliseconds
	js.Global().Set("URnetworkConnectPillToastMillis", js.ValueOf(sdk.ConnectPillToastMillis))
}
