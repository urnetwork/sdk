//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The page Worker's end of a web engine for Go apps, with this test for worker.js and the frame.

package main

import (
	"syscall/js"
	"testing"
	"time"
)

type testGoAppListener struct {
	messages chan string
	ended    chan string
}

func newTestGoAppListener() *testGoAppListener {
	return &testGoAppListener{messages: make(chan string, 8), ended: make(chan string, 8)}
}

func (self *testGoAppListener) Received(message []byte) {
	self.messages <- string(message)
}

func (self *testGoAppListener) Ended(reason string) {
	self.ended <- reason
}

func testGoAppNext(t *testing.T, values <-chan string) string {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(10 * time.Second):
		t.Fatal("nothing came")
		return ""
	}
}

// worker.js's function until the test ends: a port that answers each message with the same bytes.
func testGoAppPort(t *testing.T, open func(toolchain bool, receive js.Value) any) {
	t.Helper()
	function := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return open(args[0].Bool(), args[1])
	})
	js.Global().Set(pageGoAppEngineFunctionName, function)
	t.Cleanup(func() {
		js.Global().Delete(pageGoAppEngineFunctionName)
		function.Release()
	})
}

func TestPageGoAppEnginePassesMessages(t *testing.T) {
	closed := make(chan struct{}, 2)
	testGoAppPort(t, func(toolchain bool, receive js.Value) any {
		if !toolchain {
			t.Error("the engine wasn't opened to build")
		}
		send := js.FuncOf(func(_ js.Value, args []js.Value) any {
			receive.Invoke(args[0])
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
	listener := newTestGoAppListener()
	engine := pageGoAppEngineHost{}.OpenGoAppEngine(nil, true, listener)
	for _, message := range []string{"one", "", "two"} {
		engine.Send([]byte(message))
	}
	for _, want := range []string{"one", "", "two"} {
		if got := testGoAppNext(t, listener.messages); got != want {
			t.Errorf("the engine gave %q, not %q", got, want)
		}
	}
	engine.Close()
	engine.Close()
	<-closed
	if got := testGoAppNext(t, listener.ended); got != "closed" {
		t.Errorf("the engine ended with %q", got)
	}
	select {
	case got := <-listener.ended:
		t.Errorf("the engine ended a second time, with %q", got)
	case <-time.After(50 * time.Millisecond):
	}
}

// No page to hold a frame, or a browser that can't: the listener is told, once, and nothing waits.
func TestPageGoAppEngineWithoutAPage(t *testing.T) {
	listener := newTestGoAppListener()
	engine := pageGoAppEngineHost{}.OpenGoAppEngine(nil, false, listener)
	engine.Send([]byte("one"))
	if got := testGoAppNext(t, listener.ended); got != "lost" {
		t.Errorf("without worker.js's function the engine ended with %q", got)
	}
	testGoAppPort(t, func(bool, js.Value) any { return nil })
	listener = newTestGoAppListener()
	pageGoAppEngineHost{}.OpenGoAppEngine(nil, false, listener)
	if got := testGoAppNext(t, listener.ended); got != "lost" {
		t.Errorf("without a page the engine ended with %q", got)
	}
	testGoAppPort(t, func(_ bool, receive js.Value) any {
		receive.Invoke("unsupported")
		return map[string]any{}
	})
	listener = newTestGoAppListener()
	pageGoAppEngineHost{}.OpenGoAppEngine(nil, false, listener)
	if got := testGoAppNext(t, listener.ended); got != "unsupported" {
		t.Errorf("in a browser that can't the engine ended with %q", got)
	}
}
