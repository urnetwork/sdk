//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// ur.io's web engines for Go apps, as the sdk's GoAppEngineHost (sidecar DESIGN-COMPUTE.md section 58, CO-194). Nothing of a
// Go app or of the compiler runs in this Worker, whose origin holds the member's keys: each engine is a frame of the
// page's that belongs to no origin, and this holds one end of a message channel to it. The page passes the other end on
// and sees nothing of what crosses. It gives the toolchain's files itself, checked by hash.
package main

import (
	"github.com/urnetwork/sdk"
)

// The global function worker.js sets: it takes whether the engine builds, and a function for the engine's messages, each an
// ArrayBuffer or, once, a word for why there is no engine, and answers {send(bytes), close()}, or null where there is no page
// to hold a frame.
const pageGoAppEngineFunctionName = "urnetworkSidecarGoAppEngine"

type pageGoAppEngineHost struct{}

// See sdk.GoAppEngineHost. Whether the site has it, each engine says as it opens.
func (pageGoAppEngineHost) HasGoToolchain() bool {
	return true
}

// See sdk.GoAppEngineHost. The site serves the page itself.
func (pageGoAppEngineHost) OpenGoAppEngine(_ []byte, toolchain bool, listener sdk.GoAppEngineListener) sdk.GoAppEngine {
	engine := &pageGoAppEngine{port: openPagePort(pageGoAppEngineFunctionName, toolchain)}
	go func() {
		for {
			message, reason := engine.port.next()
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
	port *pagePort
}

func (self *pageGoAppEngine) Send(message []byte) {
	self.port.send(message)
}

func (self *pageGoAppEngine) Close() {
	self.port.close()
}
