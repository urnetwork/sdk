//go:build js

package main

import (
	"syscall/js"

	"github.com/urnetwork/sdk/v2026"
)

// ── Optimize ─────────────────────────────────────────────────────────────────

// jsOptimizeStatus is what the device's Optimize does now (sdk
// OptimizeStatus), under the names of jsOptimizeSnapshot, with supported
// (false from a device that has no Optimize) and testRunId, the speed test run
// of the providers' rows.
func jsOptimizeStatus(status *sdk.OptimizeStatus) js.Value {
	if status == nil {
		return js.Null()
	}
	return js.ValueOf(map[string]any{
		"supported":    status.Supported,
		"state":        status.State,
		"canTap":       status.CanTap,
		"progress":     status.Progress,
		"automatic":    status.Automatic,
		"result":       status.Result,
		"removedCount": status.RemovedCount,
		"testRunId":    float64(status.TestRunId),
	})
}

type jsOptimizeStatusChangeListener struct{ cb js.Value }

func (self *jsOptimizeStatusChangeListener) OptimizeStatusChanged(status *sdk.OptimizeStatus) {
	self.cb.Invoke(jsOptimizeStatus(status))
}

// ── OptimizeViewController ───────────────────────────────────────────────────

// jsOptimizeSnapshot is what the connect screen's Optimize control draws (sdk
// OptimizeSnapshot): shown, state ("hidden" | "waiting" | "ready" | "running"
// | "done"), canTap, progress (0..1 over the whole run), automatic, result
// ("" | "removed" | "none" | "failed"), removedCount and textKey (the
// localization key of the control's text, "" for none).
func jsOptimizeSnapshot(snapshot *sdk.OptimizeSnapshot) js.Value {
	if snapshot == nil {
		return js.Null()
	}
	return js.ValueOf(map[string]any{
		"version":      float64(snapshot.Version),
		"shown":        snapshot.Shown,
		"state":        snapshot.State,
		"canTap":       snapshot.CanTap,
		"progress":     snapshot.Progress,
		"automatic":    snapshot.Automatic,
		"result":       snapshot.Result,
		"removedCount": snapshot.RemovedCount,
		"textKey":      snapshot.TextKey,
	})
}

// jsOptimizeViewController: getSnapshot (never null), optimize (the tap,
// which returns at once) and a listener that gets each changed snapshot, with
// start / stop / close. The run lives in the device: stop and close end none,
// and a hosted device starts a run by itself only while a page listens.
func jsOptimizeViewController(vc *sdk.OptimizeViewController, closeController func()) js.Value {
	if vc == nil {
		return js.Null()
	}
	m := map[string]any{}
	lifecycle(m, vc.Start, vc.Stop, closeController)
	m["getSnapshot"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsOptimizeSnapshot(vc.GetSnapshot())
	})
	m["optimize"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		vc.Optimize()
		return js.Null()
	})
	m["addListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		cb, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(vc.AddListener(&jsOptimizeListener{cb}))
	})
	return js.ValueOf(m)
}

type jsOptimizeListener struct{ cb js.Value }

func (self *jsOptimizeListener) OptimizeChanged(snapshot *sdk.OptimizeSnapshot) {
	self.cb.Invoke(jsOptimizeSnapshot(snapshot))
}
