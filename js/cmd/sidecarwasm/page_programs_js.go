//go:build js && wasm && sidecar_page

// The programs that run beside this one in the page Worker, each loaded by worker.js the first time it is needed: a
// person's store (leg_page_store_js.go) and the setup of machines in their own cloud (leg_page_cloud_js.go).

package main

import (
	"context"
	"sync"
	"syscall/js"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/pageworker"
)

// worker.js's functions: one that starts a program or answers that it runs, and one that it calls when a program ended.
const (
	pageProgramStartFunctionName = "urnetworkSidecarProgram"
	pageProgramEndFunctionName   = "urnetworkSidecarProgramEnded"
)

// Safe for concurrent use.
type pageSideProgramSet struct {
	stateLock sync.Mutex
	ends      map[string]func()
}

var pageSidePrograms = &pageSideProgramSet{ends: map[string]func(){}}

// Has ended called each time the program name ended.
func (self *pageSideProgramSet) whenEnded(name string, ended func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.ends) == 0 {
		js.Global().Set(pageProgramEndFunctionName, js.FuncOf(self.ended))
	}
	self.ends[name] = ended
}

func (self *pageSideProgramSet) ended(_ js.Value, args []js.Value) any {
	self.stateLock.Lock()
	ended := self.ends[args[0].String()]
	self.stateLock.Unlock()
	if ended != nil {
		ended()
	}
	return nil
}

// Waits until worker.js has the program running. The word says why it doesn't, "" where it does.
func (self *pageSideProgramSet) run(ctx context.Context, name string) (string, error) {
	run := js.Global().Get(pageProgramStartFunctionName)
	if run.Type() != js.TypeFunction {
		return "", sidecar.ErrStorageUnsupported
	}
	words := make(chan string, 1)
	go func() {
		// to its end, also past ctx: the promise needs its callbacks until then
		words <- pageworker.AwaitWord(run.Invoke(name))
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case word := <-words:
		return word, nil
	}
}
