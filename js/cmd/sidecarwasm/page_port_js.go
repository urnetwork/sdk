//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// This Worker's end of a message channel to a program that runs outside it: a Go app's web engine (go_apps_js.go) or a
// second program of ur.io's own (smtp_prover_js.go, tuning_program_js.go). worker.js makes the channel through a global function of its own,
// which the sidecar.ur.io frame serves.

package main

import (
	"sync"
	"syscall/js"
)

// Why a far end is gone, once: closed by this Worker, or lost, also where there is no page to hold one. worker.js gives
// other words for a second program whose file it couldn't get (offline) or wouldn't run (unverified).
const (
	pagePortClosed = "closed"
	pagePortLost   = "lost"
)

type pagePort struct {
	// {send(bytes), close()}, or null
	port     js.Value
	receive  js.Func
	messages *pageQueue
	// the far end is closed once, whoever asks: a mail's end and the program's may both
	closing sync.Once
}

// Asks worker.js's global function for a far end. It takes argument and a function for the far end's messages, each an
// ArrayBuffer or, once, a word for why it is gone.
func openPagePort(functionName string, argument any) *pagePort {
	port := &pagePort{messages: newPageQueue()}
	port.receive = js.FuncOf(func(_ js.Value, args []js.Value) any {
		// the port's own thread is this one: what blocks goes on from another goroutine
		if args[0].Type() == js.TypeString {
			port.messages.end(args[0].String())
			return nil
		}
		array := js.Global().Get("Uint8Array").New(args[0])
		message := make([]byte, array.Length())
		js.CopyBytesToGo(message, array)
		port.messages.add(message)
		return nil
	})
	open := js.Global().Get(functionName)
	if open.Type() == js.TypeFunction {
		port.port = open.Invoke(argument, port.receive)
	}
	if port.port.Type() != js.TypeObject {
		port.messages.end(pagePortLost)
	}
	return port
}

// Hands message to the far end, which gets the only copy that leaves this program's memory.
func (self *pagePort) send(message []byte) {
	if self.port.Type() != js.TypeObject {
		return
	}
	array := js.Global().Get("Uint8Array").New(len(message))
	js.CopyBytesToJS(array, message)
	self.port.Call("send", array.Get("buffer"))
}

// The next message, or nil and why the far end is gone, after which nothing may be asked again. For one goroutine.
func (self *pagePort) next() ([]byte, string) {
	message, reason := self.messages.next()
	if message == nil {
		self.receive.Release()
	}
	return message, reason
}

// Ends the far end. next then answers what had come before, and pagePortClosed.
func (self *pagePort) close() {
	self.closing.Do(func() {
		if self.port.Type() == js.TypeObject {
			self.port.Call("close")
		}
		self.messages.end(pagePortClosed)
	})
}

// Messages from this Worker's one thread to a goroutine that may take its time. Each far end bounds what it sends without
// an answer (a Go app's engine in goapp/bridge.mjs and worker.mjs, the mail's proof by answering one request at a time,
// the tuning by the few runs it plays at once),
// so this needs no bound of its own.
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
