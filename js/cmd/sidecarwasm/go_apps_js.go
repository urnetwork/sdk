//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// ur.io's web engines for Go apps, as the sdk's GoAppEngineHost (sidecar DESIGN-COMPUTE.md section 58, CO-194). Nothing of a
// Go app or of the compiler runs in this Worker, whose origin holds the member's keys: each engine is a frame of the
// page's that belongs to no origin, and this holds one end of a message channel to it. The page passes the other end on
// and sees nothing of what crosses. It gives the toolchain's files itself, checked by hash.
package main

import (
	"sync"
	"syscall/js"

	"github.com/urnetwork/sdk"
)

// The global function worker.js sets: it takes whether the engine builds, and a function for the engine's messages, each an
// ArrayBuffer or, once, a word for why there is no engine, and answers {send(bytes), close()}, or null where there is no page
// to hold a frame.
const pageGoAppEngineFunctionName = "urnetworkSidecarGoAppEngine"

// The sdk's words for an engine that is gone (GoAppEngineListener.Ended).
const (
	pageGoAppEngineClosed = "closed"
	pageGoAppEngineLost   = "lost"
)

type pageGoAppEngineHost struct{}

// See sdk.GoAppEngineHost. Whether the site has it, each engine says as it opens.
func (pageGoAppEngineHost) HasGoToolchain() bool {
	return true
}

// See sdk.GoAppEngineHost. The site serves the page itself.
func (pageGoAppEngineHost) OpenGoAppEngine(_ []byte, toolchain bool, listener sdk.GoAppEngineListener) sdk.GoAppEngine {
	engine := &pageGoAppEngine{messages: newPageQueue()}
	engine.receive = js.FuncOf(func(_ js.Value, args []js.Value) any {
		// the port's own thread is this one: what blocks goes on from another goroutine
		if args[0].Type() == js.TypeString {
			engine.messages.end(args[0].String())
			return nil
		}
		array := js.Global().Get("Uint8Array").New(args[0])
		message := make([]byte, array.Length())
		js.CopyBytesToGo(message, array)
		engine.messages.add(message)
		return nil
	})
	open := js.Global().Get(pageGoAppEngineFunctionName)
	if open.Type() == js.TypeFunction {
		engine.port = open.Invoke(toolchain, engine.receive)
	}
	if engine.port.Type() != js.TypeObject {
		engine.messages.end(pageGoAppEngineLost)
	}
	go func() {
		defer engine.receive.Release()
		for {
			message, reason := engine.messages.next()
			if message == nil {
				listener.Ended(reason)
				return
			}
			listener.Received(message)
		}
	}()
	return engine
}

type pageGoAppEngine struct {
	port     js.Value
	receive  js.Func
	messages *pageQueue
}

func (self *pageGoAppEngine) Send(message []byte) {
	if self.port.Type() != js.TypeObject {
		return
	}
	array := js.Global().Get("Uint8Array").New(len(message))
	js.CopyBytesToJS(array, message)
	self.port.Call("send", array.Get("buffer"))
}

func (self *pageGoAppEngine) Close() {
	if self.port.Type() == js.TypeObject {
		self.port.Call("close")
	}
	self.messages.end(pageGoAppEngineClosed)
}

// Messages from the page's thread to a goroutine that may take its time. The engine bounds what it sends without an answer
// (goapp/bridge.mjs and worker.mjs), so this needs no bound of its own.
type pageQueue struct {
	changed chan struct{}

	stateLock sync.Mutex
	messages  [][]byte
	reason    string
}

func newPageQueue() *pageQueue {
	return &pageQueue{changed: make(chan struct{}, 1)}
}

func (self *pageQueue) add(message []byte) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.reason == "" {
		self.messages = append(self.messages, message)
		self.signal()
	}
}

func (self *pageQueue) end(reason string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.reason == "" {
		self.reason = reason
		self.signal()
	}
}

func (self *pageQueue) signal() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// The next message, or nil and why there is none any more. What came before the end is still given.
func (self *pageQueue) next() ([]byte, string) {
	for {
		message, reason := func() ([]byte, string) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if len(self.messages) == 0 {
				return nil, self.reason
			}
			message := self.messages[0]
			self.messages = self.messages[1:]
			return message, ""
		}()
		if message != nil || reason != "" {
			return message, reason
		}
		<-self.changed
	}
}
