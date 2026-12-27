//go:build js

// The Optimize control as a page reads it through the binding: the sdk's
// snapshot under the page's names, handed to its listener as it is.
package main

import (
	"syscall/js"
	"testing"

	"github.com/urnetwork/sdk/v2026"
)

func TestOptimizeWasmSnapshotCarriesTheSdksState(t *testing.T) {
	done := &sdk.OptimizeSnapshot{
		Version:      7,
		Shown:        true,
		State:        sdk.OptimizeStateDone,
		Automatic:    true,
		Result:       sdk.OptimizeResultRemoved,
		RemovedCount: 2,
		TextKey:      "connect_optimize_removed",
	}
	running := &sdk.OptimizeSnapshot{
		Version:  6,
		Shown:    true,
		State:    sdk.OptimizeStateRunning,
		Progress: 0.25,
		TextKey:  "connect_optimizing",
	}
	stringify := func(value js.Value) string {
		return js.Global().Get("JSON").Call("stringify", value).String()
	}

	value := jsOptimizeSnapshot(running)
	if value.Get("state").String() != "running" || value.Get("progress").Float() != 0.25 ||
		!value.Get("shown").Bool() || value.Get("canTap").Bool() || value.Get("result").String() != "" {
		t.Fatalf("the running snapshot reads %s", stringify(value))
	}
	if !jsOptimizeSnapshot(nil).IsNull() {
		t.Fatal("no snapshot is not null")
	}

	var heard js.Value
	callback := js.FuncOf(func(this js.Value, args []js.Value) any {
		heard = args[0]
		return nil
	})
	defer callback.Release()
	(&jsOptimizeListener{callback.Value}).OptimizeChanged(done)
	if heard.Get("state").String() != "done" || heard.Get("result").String() != "removed" ||
		heard.Get("removedCount").Int() != 2 || heard.Get("version").Int() != 7 ||
		!heard.Get("automatic").Bool() || heard.Get("textKey").String() != "connect_optimize_removed" {
		t.Fatalf("the listener heard %s", stringify(heard))
	}
}

// A page opens the controller as soon as it has its hosted device, before the
// device answered: it reads no control, a tap starts nothing, and it closes.
func TestOptimizeWasmOpensBeforeTheDeviceAnswers(t *testing.T) {
	_, device := newUnopenedExtensionDeviceRemote(t)
	controller := device.Call("openOptimizeViewController")
	snapshot := controller.Call("getSnapshot")
	if snapshot.Get("shown").Bool() || snapshot.Get("canTap").Bool() || snapshot.Get("state").String() != sdk.OptimizeStateHidden {
		t.Fatalf("before the device answered the page reads %s", js.Global().Get("JSON").Call("stringify", snapshot).String())
	}
	if !controller.Call("addListener", "not a function").IsNull() {
		t.Fatal("a non-function listener was accepted")
	}
	callback := js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
	defer callback.Release()
	unsubscribe := controller.Call("addListener", callback)
	if unsubscribe.Type() != js.TypeFunction {
		t.Fatal("addListener did not return an unsubscribe function")
	}
	controller.Call("start")
	controller.Call("optimize")
	controller.Call("stop")
	unsubscribe.Invoke()
	if closing := controller.Call("close"); closing.Get("then").Type() != js.TypeFunction {
		t.Fatal("close did not return a promise")
	}
}

// The device's own Optimize, for a page with no control: the same reads before
// the device answered, a tap that returns although no answer can come, and the
// switch of the automatic runs, which only a boolean moves.
func TestOptimizeWasmDeviceCallsBeforeTheDeviceAnswers(t *testing.T) {
	_, device := newUnopenedExtensionDeviceRemote(t)
	status := device.Call("getOptimizeStatus")
	if status.Get("supported").Bool() || status.Get("canTap").Bool() || status.Get("state").String() != sdk.OptimizeStateHidden {
		t.Fatalf("before the device answered the page reads %s", js.Global().Get("JSON").Call("stringify", status).String())
	}
	var heard js.Value
	callback := js.FuncOf(func(this js.Value, args []js.Value) any {
		heard = args[0]
		return nil
	})
	defer callback.Release()
	(&jsOptimizeStatusChangeListener{callback.Value}).OptimizeStatusChanged(&sdk.OptimizeStatus{
		Supported: true, State: sdk.OptimizeStateRunning, Progress: 0.5, Automatic: true, TestRunId: 3,
	})
	if !heard.Get("supported").Bool() || heard.Get("state").String() != "running" || heard.Get("progress").Float() != 0.5 ||
		!heard.Get("automatic").Bool() || heard.Get("testRunId").Int() != 3 {
		t.Fatalf("the listener heard %s", js.Global().Get("JSON").Call("stringify", heard).String())
	}
	unsubscribe := device.Call("addOptimizeStatusChangeListener", callback)
	if unsubscribe.Type() != js.TypeFunction {
		t.Fatal("addOptimizeStatusChangeListener did not return an unsubscribe function")
	}
	unsubscribe.Invoke()
	device.Call("optimize")

	if !device.Call("getAutomaticOptimize").Bool() {
		t.Fatal("the automatic runs are off before anybody set them")
	}
	device.Call("setAutomaticOptimize", "no")
	if !device.Call("getAutomaticOptimize").Bool() {
		t.Fatal("a value that is no boolean turned the automatic runs off")
	}
	device.Call("setAutomaticOptimize", false)
	if device.Call("getAutomaticOptimize").Bool() {
		t.Fatal("the automatic runs stayed on")
	}
}
