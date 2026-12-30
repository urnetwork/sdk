//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The page Worker's end of a local engine's Worker, with this test for worker.js and the frame.

package main

import (
	"context"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sidecar"
)

// worker.js's function until the test ends: a port that hands each message, as text, to answer, whose words are sent back.
// It says each kind asked for and each close.
func testLocalEnginePort(t *testing.T, answer func(message string) string) (kinds chan string, closed chan struct{}) {
	t.Helper()
	kinds, closed = make(chan string, 8), make(chan struct{}, 8)
	function := js.FuncOf(func(_ js.Value, args []js.Value) any {
		kinds <- args[0].String()
		receive := args[1]
		send := js.FuncOf(func(_ js.Value, args []js.Value) any {
			text := js.Global().Get("TextDecoder").New().Call("decode", args[0]).String()
			if words := answer(text); words != "" {
				receive.Invoke(js.Global().Get("TextEncoder").New().Call("encode", words).Get("buffer"))
			}
			return nil
		})
		end := js.FuncOf(func(js.Value, []js.Value) any {
			closed <- struct{}{}
			return nil
		})
		t.Cleanup(send.Release)
		t.Cleanup(end.Release)
		return map[string]any{"send": send, "close": end}
	})
	js.Global().Set(pageLocalEngineFunctionName, function)
	t.Cleanup(func() {
		js.Global().Delete(pageLocalEngineFunctionName)
		function.Release()
	})
	return kinds, closed
}

// A Worker is asked for by its kind, and its messages come back in order. Its end is told once, whoever asks, and the far
// end is closed once.
func TestPageLocalEngineWorkerPassesMessages(t *testing.T) {
	kinds, closed := testLocalEnginePort(t, func(message string) string { return "back " + message })
	worker := openPageLocalEngineWorker(sidecar.InferWorkerKindEngine)
	if kind := <-kinds; kind != "engine" {
		t.Errorf("a Worker of kind %q was asked for", kind)
	}
	worker.Send([]byte("one"))
	worker.Send([]byte("two"))
	for _, want := range []string{"back one", "back two"} {
		if message, gone := worker.Next(); string(message) != want {
			t.Errorf("the Worker gave %q (%s), not %q", message, gone, want)
		}
	}
	worker.Close()
	worker.Close()
	for range 2 {
		if message, gone := worker.Next(); message != nil || gone != pagePortClosed {
			t.Errorf("a closed Worker gave %q (%s)", message, gone)
		}
	}
	<-closed
	if len(closed) != 0 {
		t.Error("the Worker was closed twice")
	}
}

// The host looks through a files Worker, which it ends, and without worker.js's function there is no host.
func TestPageLocalEngineLooks(t *testing.T) {
	kinds, closed := testLocalEnginePort(t, func(message string) string {
		if message != `{"op":"look"}` {
			t.Errorf("the look asked %s", message)
		}
		return `{"end":{"capabilities":{"platform":"js/wasm"}},"storage":{"files":[]}}`
	})
	host, err := sidecar.NewInferWorkerHost(context.Background(), &sidecar.InferWorkerHostArgs{Open: openPageLocalEngineWorker})
	if err != nil {
		t.Fatal(err)
	}
	if host.Capabilities() != `{"platform":"js/wasm"}` {
		t.Errorf("the browser can run %s", host.Capabilities())
	}
	if kind := <-kinds; kind != "files" {
		t.Errorf("the look went to a Worker of kind %q", kind)
	}
	<-closed
	js.Global().Delete(pageLocalEngineFunctionName)
	if _, err := sidecar.NewInferWorkerHost(context.Background(), &sidecar.InferWorkerHostArgs{Open: openPageLocalEngineWorker}); sidecar.InferErrorCodeOf(err) != sidecar.InferErrorEngineFailed {
		t.Errorf("a look with no page: %v", err)
	}
}
