//go:build js && wasm && (sidecar_http || sidecar_page)

// The page Worker's boundary with its script, worker.js (§18.8, SDK-M4-05): one global, urnetworkSidecar, whose calls
// take and answer JSON strings, so no Go value reaches script and every id crosses as a string, never a JS number
// that would round an int64 (§6.8). Each call answers a Promise, since a js.FuncOf callback never waits (async_js.go):
// the callback starts a goroutine and returns, and the goroutine settles the promise.
//
//	version              the release version, empty in a development build
//	open(configJson)     opens this Worker's network (main.go's pageOpenConfig), answering its state's JSON; worker.js
//	                     calls it only once it holds the network's Web Lock
//	handle(requestJson)  answers one request with its reply's JSON (sidecarworker): a request that does not parse or
//	                     check is answered, never thrown
//	close()              ends the Sidecar and closes the instance
//	conditions(json)     the frame's report of its browser (loader.js's browserConditions): unmetered, charging, low
//	                     power and whether a tab of the network's pages is visible, which the search reads (SDK-M10-04)
//
// A file may add calls of its own (registerPageCall), as remove_js.go adds remove, which takes the person's sidecar out of
// this browser and answers {listed}, and as the sidecar_page leg adds filePut and fileTake for the files that a page
// picks and saves (page_files_js.go).
//
// A rejected promise carries an Error whose message is fixed per call, never a Go error's text, which could name a
// path or a value (I-13). Nothing here holds a key or a token: those stay in the root, behind the Worker's views.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"syscall/js"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The calls a leg's own file adds to the global, beside the five every leg has, each registered from that file's init
// function (pagePublishedCalls); a call takes the Worker and its arguments and answers a Promise, as the others do.
type pagePublishedCall func(worker *pageWorker, args []js.Value) js.Value

// Every leg-registered call by name. Written only during the package's init, so read without a lock after it.
var pagePublishedCalls = map[string]pagePublishedCall{}

// Registers a call on the global, from an init function in its own file. An empty name, one of the five every leg
// has, or a name registered twice is a build error, which panics.
func registerPageCall(name string, call pagePublishedCall) {
	switch name {
	case "", "version", "open", "handle", "conditions", "close":
		panic(fmt.Sprintf("page call %q is reserved", name))
	}
	if _, registered := pagePublishedCalls[name]; registered || call == nil {
		panic(fmt.Sprintf("page call %q registered twice or without a function", name))
	}
	pagePublishedCalls[name] = call
}

// Publishes worker's calls as the global worker.js reads.
func publishPageWorker(worker *pageWorker) {
	calls := map[string]any{
		"version": sidecar.Version,
		"open": js.FuncOf(func(this js.Value, args []js.Value) any {
			configJson, ok := stringArgument(args)
			return newBrowserPromise(func() (js.Value, error) {
				if !ok {
					return js.Undefined(), errPageCall("open takes its config as a JSON string")
				}
				config := &pageOpenConfig{}
				if err := json.Unmarshal([]byte(configJson), config); err != nil {
					return js.Undefined(), errPageCall("open's config does not parse")
				}
				status, err := worker.open(config)
				if err != nil {
					return js.Undefined(), errPageCall("the network did not open")
				}
				encoded, err := json.Marshal(status)
				if err != nil {
					return js.Undefined(), errPageCall("the network did not open")
				}
				return js.ValueOf(string(encoded)), nil
			})
		}),
		"handle": js.FuncOf(func(this js.Value, args []js.Value) any {
			requestJson, ok := stringArgument(args)
			return newBrowserPromise(func() (js.Value, error) {
				if !ok {
					// answered as any request that does not parse
					requestJson = ""
				}
				return js.ValueOf(string(worker.handle(worker.ctx, []byte(requestJson)))), nil
			})
		}),
		"conditions": js.FuncOf(func(this js.Value, args []js.Value) any {
			conditionsJson, ok := stringArgument(args)
			return newBrowserPromise(func() (js.Value, error) {
				if !ok {
					return js.Undefined(), errPageCall("conditions takes its report as a JSON string")
				}
				conditions := &sidecarworker.WorkerConditions{}
				if err := json.Unmarshal([]byte(conditionsJson), conditions); err != nil {
					return js.Undefined(), errPageCall("the conditions do not parse")
				}
				worker.conditions(conditions)
				return js.Undefined(), nil
			})
		}),
		"close": js.FuncOf(func(this js.Value, args []js.Value) any {
			return newBrowserPromise(func() (js.Value, error) {
				if err := worker.close(context.Background()); err != nil {
					return js.Undefined(), errPageCall("the network did not close")
				}
				return js.Undefined(), nil
			})
		}),
	}
	for name, call := range pagePublishedCalls {
		calls[name] = js.FuncOf(func(this js.Value, args []js.Value) any {
			return call(worker, args)
		})
	}
	js.Global().Set(sidecarWasmGlobalName, js.ValueOf(calls))
}

// The first argument, when it is a string.
func stringArgument(args []js.Value) (string, bool) {
	if len(args) == 0 || args[0].Type() != js.TypeString {
		return "", false
	}
	return args[0].String(), true
}

// A rejection's fixed message.
type errPageCall string

func (self errPageCall) Error() string {
	return string(self)
}

// The rejection of a call whose failure has no message of its own.
const errPageCallFailed = errPageCall("the page Worker's call failed")

// A Promise that run settles from a goroutine: resolved with its value, or rejected with an Error carrying the fixed
// message of an errPageCall and a generic one for anything else, a panic too. The Promise constructor calls its executor
// at once, so the executor's callback is released as soon as the Promise exists.
func newBrowserPromise(run func() (js.Value, error)) js.Value {
	executor := js.FuncOf(func(this js.Value, args []js.Value) any {
		resolve, reject := args[0], args[1]
		go func() {
			value, err := js.Undefined(), error(errPageCallFailed)
			// a panic fails this call alone, where it would end the program every other call of the page needs
			connect.HandleError(func() {
				value, err = run()
			})
			if err != nil {
				call, ok := err.(errPageCall)
				if !ok {
					call = errPageCallFailed
				}
				reject.Invoke(js.Global().Get("Error").New(string(call)))
				return
			}
			resolve.Invoke(value)
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

// Hands the thread to the browser's event loop until a zero timeout fires: what an operation's yield does on this leg
// (§18.10's threads row). A goroutine that only computes keeps the one thread, and runtime.Gosched hands it to other
// goroutines but never back to the loop, so a fetch's answer and a page's request wait until something blocks; a
// timer's promise blocks this goroutine on the loop itself, which then runs whatever is queued. From a goroutine,
// never a callback.
func yieldToEventLoop(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	executor := js.FuncOf(func(this js.Value, args []js.Value) any {
		js.Global().Call("setTimeout", args[0], 0)
		return nil
	})
	promise := js.Global().Get("Promise").New(executor)
	executor.Release()
	if _, err := awaitPromise(promise); err != nil {
		return err
	}
	return ctx.Err()
}
