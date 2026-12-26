//go:build js && wasm && sidecar_page

// ur.io's program that finds a model's best settings for a person (sidecar's DESIGN-COMPUTE 55.17, tuning/program.go). It has
// the tasks, the search, the verdicts and the limit, and keeps each tuning. The page's program (cmd/sidecarwasm) has the
// person's credentials and the Harness, and plays each run this one asks for. worker.js starts it in a Worker of its own once
// the page needs it (sidecar-tuning.wasm).
//
// It has no key and no network. What the core's root registers at its start is left out of the build (cmd/packwasm's -inits,
// which the Makefile names).
package main

import (
	"context"
	"sync"
	"syscall/js"

	"github.com/urnetwork/sidecar/tuning"
)

// A MessagePort that the page's worker.js sets before it runs this program.
const portName = "urnetworkSidecarPort"

// See tuning.ProgramPort. The page ends this Worker, so Next waits for as long as it runs.
type workerPort struct {
	port    js.Value
	changed chan struct{}

	stateLock sync.Mutex
	messages  [][]byte
}

func newWorkerPort(port js.Value) *workerPort {
	self := &workerPort{port: port, changed: make(chan struct{}, 1)}
	// setting onmessage also starts the port
	port.Set("onmessage", js.FuncOf(func(_ js.Value, args []js.Value) any {
		data := js.Global().Get("Uint8Array").New(args[0].Get("data"))
		message := make([]byte, data.Length())
		js.CopyBytesToGo(message, data)
		self.stateLock.Lock()
		self.messages = append(self.messages, message)
		self.stateLock.Unlock()
		select {
		case self.changed <- struct{}{}:
		default:
		}
		return nil
	}))
	return self
}

func (self *workerPort) Send(message []byte) {
	array := js.Global().Get("Uint8Array").New(len(message))
	js.CopyBytesToJS(array, message)
	buffer := array.Get("buffer")
	self.port.Call("postMessage", buffer, []any{buffer})
}

func (self *workerPort) Next() ([]byte, error) {
	for {
		self.stateLock.Lock()
		if 0 < len(self.messages) {
			message := self.messages[0]
			self.messages = self.messages[1:]
			self.stateLock.Unlock()
			return message, nil
		}
		self.stateLock.Unlock()
		<-self.changed
	}
}

func (self *workerPort) Close() {
	self.port.Call("close")
}

func main() {
	tuning.ServeProgram(context.Background(), newWorkerPort(js.Global().Get(portName)), nil)
}
