//go:build js

package main

import (
	"syscall/js"

	"github.com/urnetwork/sdk"
)

// The view controllers of the sidecar's screens whose only source is the Api.
// Those over the member's data run in the page's Worker, beside the core, and
// are not in this build. They all have one shape, which jsSidecarViewController
// gives: start, stop, close, addListener(callback), and
//
//	const snapshot = vc.getSnapshotSince(heldVersion)   // 0 when none is held
//
// which copies out of wasm only the rows and texts that changed since the
// version held. A controller adds its actions, of plain values.

// What a sidecar controller has besides its actions. P is its snapshot.
type jsSidecarController[P any] interface {
	sdk.ViewController
	GetSnapshot() P
	GetSnapshotSince(version int64) P
}

// One action of a controller, from the arguments of its call.
type jsSidecarAction func(args []js.Value)

func jsSidecarViewController[P any](
	controller jsSidecarController[P],
	addListener func(changed func()) sdk.Sub,
	actions map[string]jsSidecarAction,
) js.Value {
	m := map[string]any{}
	lifecycle(m, controller.Start, controller.Stop, controller.Close)
	m["getSnapshot"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(controller.GetSnapshot())
	})
	m["getSnapshotSince"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		return jsJson(controller.GetSnapshotSince(int64Arg(args, 0)))
	})
	m["addListener"] = js.FuncOf(func(this js.Value, args []js.Value) any {
		callback, ok := funcArg(args)
		if !ok {
			return js.Null()
		}
		return jsSub(addListener(func() {
			jsInvokeAppCallback(callback, js.Undefined())
		}))
	})
	for name, action := range actions {
		m[name] = js.FuncOf(func(this js.Value, args []js.Value) any {
			action(args)
			return js.Null()
		})
	}
	return js.ValueOf(m)
}

type jsAccountRowsListener func()

func (self jsAccountRowsListener) AccountRowsChanged() {
	self()
}

// Account's list of the person signed in to api. No Sidecar is in this build to
// attach, so the rows have the values that the Api alone gives.
func jsAccountRowsViewController(api *sdk.Api) js.Value {
	controller := api.OpenSidecarAccountRowsViewController(sdk.SidecarAccountAppWeb)
	vc := jsSidecarViewController(controller, func(changed func()) sdk.Sub {
		return controller.AddListener(jsAccountRowsListener(changed))
	}, map[string]jsSidecarAction{
		"setPreview": func(args []js.Value) { controller.SetPreview(boolArg(args, 0)) },
		"setBeta":    func(args []js.Value) { controller.SetBeta(boolArg(args, 0)) },
	})
	// isCurrent(): false once another person signed in: close it and open another
	vc.Set("isCurrent", js.FuncOf(func(this js.Value, args []js.Value) any {
		return controller.ReadsApi(api)
	}))
	// rowForPage(pageId): the id of the row to mark while that page shows, or ""
	vc.Set("rowForPage", js.FuncOf(func(this js.Value, args []js.Value) any {
		return controller.RowForPage(stringArg(args, 0))
	}))
	return vc
}

type jsShellListener func()

func (self jsShellListener) ShellChanged() {
	self()
}

// The page's storage of the shell's one line: {get(): string, set(line)}.
type jsShellKeep struct {
	storage js.Value
}

func (self jsShellKeep) Get() string {
	if line := self.storage.Call("get"); line.Type() == js.TypeString {
		return line.String()
	}
	return ""
}

func (self jsShellKeep) Set(line string) {
	self.storage.Call("set", line)
}

// The shell of the person signed in to api. ur.io/app is an ordinary build, with
// neither the developer switch nor a test channel, so the server's answer alone
// opens it. No Sidecar is in this build to attach: no badge, area or bar.
func jsShellViewController(api *sdk.Api, storage js.Value) js.Value {
	controller := sdk.OpenSidecarShellViewControllerWithKeep(api, jsShellKeep{storage: storage})
	vc := jsSidecarViewController(controller, func(changed func()) sdk.Sub {
		return controller.AddListener(jsShellListener(changed))
	}, map[string]jsSidecarAction{
		"refreshAvailability": func(args []js.Value) { controller.RefreshAvailability() },
	})
	// isSettled(): the snapshot is the answer for the sign-in held now
	vc.Set("isSettled", js.FuncOf(func(this js.Value, args []js.Value) any {
		return controller.IsSettled()
	}))
	return vc
}
