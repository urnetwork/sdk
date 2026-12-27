//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// A secret that a person typed or picked in the key origin's own sheet, on its way to the controller that keeps it:
//
//	viewFrameBytes(requestJson, bytes)  a view_frame with bytes beside it, {name: Uint8Array}, for the action's params of
//	                                    those names. Answers as handle does
//
//   - The bytes are in no JSON, which would leave copies of them as text in both languages. Go's copy is cleared as the
//     action returns, and the browser's is overwritten here, whatever the answer. What the controller keeps is its own.
//   - The frame's own actions alone take bytes (js/gen_views.go), so nothing of ur.io's page can ask with any.

package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

const (
	// a key's file is read whole or not at all
	pageFrameBytesMaxByteCount = 64 * 1024
	// an SSH key and its passphrase
	pageFrameBytesMaxCount = 2
)

func init() {
	registerPageCall("viewFrameBytes", func(worker *pageWorker, args []js.Value) js.Value {
		requestJson, ok := stringArgument(args)
		// taken while the caller waits, so that nothing else can change them
		beside, taken := map[string][]byte{}, false
		if ok && len(args) == 2 {
			beside, taken = takePageFrameBytes(args[1])
		}
		return newBrowserPromise(func() (js.Value, error) {
			defer clearPageFrameBytes(beside)
			if !ok {
				return js.Undefined(), errPageCall("viewFrameBytes takes its request as a JSON string")
			}
			controllers := worker.controllers()
			if !taken || controllers == nil {
				encoded, _ := json.Marshal(&pageViewReply{Code: sidecarworker.CodeInvalid})
				return js.ValueOf(string(encoded)), nil
			}
			return js.ValueOf(string(controllers.handleJson([]byte(requestJson), beside))), nil
		})
	})
}

func clearPageFrameBytes(beside map[string][]byte) {
	for _, value := range beside {
		clear(value)
	}
}

// Copies each of given's Uint8Arrays and overwrites it there. False, with nothing kept, for anything else, or for too
// many or too long ones.
func takePageFrameBytes(given js.Value) (map[string][]byte, bool) {
	if given.Type() != js.TypeObject {
		return nil, false
	}
	names := js.Global().Get("Object").Call("keys", given)
	array, taken, ok := js.Global().Get("Uint8Array"), map[string][]byte{}, true
	for i := range names.Length() {
		name := names.Index(i).String()
		value := given.Get(name)
		if value.Type() != js.TypeObject || !value.InstanceOf(array) {
			ok = false
			continue
		}
		if ok = ok && i < pageFrameBytesMaxCount && value.Length() <= pageFrameBytesMaxByteCount; ok {
			taken[name] = make([]byte, value.Length())
			js.CopyBytesToGo(taken[name], value)
		}
		value.Call("fill", 0)
	}
	if !ok || len(taken) == 0 {
		clearPageFrameBytes(taken)
		return nil, false
	}
	return taken, true
}
