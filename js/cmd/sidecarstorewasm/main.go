//go:build js && wasm && sidecar_page

// ur.io's program that keeps a person's own storage in their browser (sidecar DESIGN §18.8's Islands row; owner decision
// 816): the storage service with the engines every device runs, on the browser's disk. It runs in the page Worker beside the
// page's program (cmd/sidecarwasm), which has the keys and everything else, and does what that one asks (sidecar's
// storage_program.go). worker.js starts it the first time a browser needs a store (sidecar-store.wasm).
//
// It has no keys and no network of its own. What the rest of the Sidecar registers at its start is left out of the build
// (cmd/packwasm's -inits, which the Makefile names), since the store needs none of it and it is most of the core.
package main

import (
	"syscall/js"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/storageengines"

	"github.com/urnetwork/sdk/js/pageworker"
)

func main() {
	link := pageworker.NewLink(pageworker.PageFunctionName)
	store := sidecar.NewStorageProgramStore(&sidecar.StorageProgramStoreArgs{
		Dial:    link.Dial,
		Engines: storageengines.New,
		Disk: func(instance string) sidecar.StorageFs {
			return pageworker.NewDisk(instance, pageworker.DefaultDiskSettings())
		},
	})
	link.Serve(pageworker.StoreFunctionName, store.ServeConn)
	js.Global().Call("urnetworkSidecarProgramReady", "store")
	select {}
}
