//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// ur.io's local models (sidecar's DESIGN-COMPUTE §6.5's In the browser block, CO-47; infer_host_worker.go): this part
// carries the messages between the network's Sidecar and the Workers that run LiteRT-LM's web engine and keep the model
// files. worker.js asks the sidecar.ur.io frame for such a Worker through a global function, and the frame starts it and
// ends it with its port. Those Workers hold no key; what crosses is a request's text and a model file's pins.

package main

import (
	"context"
	"sync"

	"github.com/urnetwork/sidecar"
)

const (
	// The part's name in the network's status.
	pageLocalEngineComponentName = "local-engine"
	// The global function worker.js sets (page_port_js.go), asked for a Worker by its InferWorkerKind.
	pageLocalEngineFunctionName = "urnetworkSidecarLocalEngine"
)

// Registers the part, which every opened network on this leg then takes.
func init() {
	registerPageComponent(&pageComponentRegistration{name: pageLocalEngineComponentName, start: startPageLocalEngine})
}

// The network's local engine, looked for once.
type pageLocalEngine struct {
	cancel context.CancelFunc
	// closed once the look has ended
	looked chan struct{}
}

// Asks a Worker what this browser can run, and gives the network's Sidecar the engine once it answered. The network opens
// meanwhile, with no local model.
func startPageLocalEngine(network *pageNetwork) (pageComponent, error) {
	ctx, cancel := context.WithCancel(network.ctx)
	part := &pageLocalEngine{cancel: cancel, looked: make(chan struct{})}
	go func() {
		defer close(part.looked)
		host, err := sidecar.NewInferWorkerHost(ctx, &sidecar.InferWorkerHostArgs{
			Open:     openPageLocalEngineWorker,
			ApiUrl:   network.local.InferApiUrl(),
			Settings: network.settings.Infer,
		})
		if err != nil {
			// the page says what it says without an engine: that the model runs on the person's computers
			return
		}
		// refused once the network's Sidecar has closed
		_ = network.local.SetLocalInferenceHost(host)
	}()
	return part, nil
}

// Ends the look. The Sidecar lets the engine and its Workers go as it closes.
func (self *pageLocalEngine) Close() {
	self.cancel()
	<-self.looked
}

// A sidecar.InferWorkerPort over a pagePort.
type pageLocalEngineWorker struct {
	port      *pagePort
	closeOnce sync.Once

	// held while a message is waited for
	nextLock sync.Mutex
	gone     string
}

// See sidecar.InferWorkerHostArgs.Open.
func openPageLocalEngineWorker(kind sidecar.InferWorkerKind) sidecar.InferWorkerPort {
	return &pageLocalEngineWorker{port: openPagePort(pageLocalEngineFunctionName, string(kind))}
}

// See sidecar.InferWorkerPort.
func (self *pageLocalEngineWorker) Send(message []byte) {
	self.port.send(message)
}

// See sidecar.InferWorkerPort.
func (self *pageLocalEngineWorker) Next() ([]byte, string) {
	self.nextLock.Lock()
	defer self.nextLock.Unlock()
	if self.gone != "" {
		return nil, self.gone
	}
	message, reason := self.port.next()
	if message == nil {
		self.gone = reason
	}
	return message, reason
}

// See sidecar.InferWorkerPort. The port's function is let go only once its end was read, which its reader may not do any
// more, so that is done here.
func (self *pageLocalEngineWorker) Close() {
	self.closeOnce.Do(func() {
		self.port.close()
		go func() {
			for {
				if message, _ := self.Next(); message == nil {
					return
				}
			}
		}()
	})
}
