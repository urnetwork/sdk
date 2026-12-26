//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
	"syscall/js"
	"testing"

	"github.com/urnetwork/connect"
)

// The extension, whose daemon answers over the browser's port, hears that it starts as every
// other app does.
func TestSidecarPortTellsItsDaemonsStart(t *testing.T) {
	object := js.Global().Get("Object")
	port, events := object.New(), object.New()
	var listener js.Value
	listen := js.FuncOf(func(this js.Value, args []js.Value) any {
		if listener.IsUndefined() {
			// the messages' own, which is the first
			listener = args[0]
		}
		return nil
	})
	defer listen.Release()
	post := js.FuncOf(func(this js.Value, args []js.Value) any {
		answer := js.Global().Get("JSON").Call("parse",
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"mail: not bound","data":{"reason":"","start":"runs"}}}`)
		js.Global().Call("setTimeout", listener, 0, answer)
		return nil
	})
	defer post.Release()
	events.Set("addListener", listen)
	port.Set("onMessage", events)
	port.Set("onDisconnect", events)
	port.Set("postMessage", post)

	channel := newSidecarPortChannel(port, defaultSidecarRemoteSettings())
	err := channel.call(context.Background(), "mail.book", nil, false, nil)
	connect.AssertEqual(t, sidecarStartRuns, sidecarStartOfRefusal(err))
}
