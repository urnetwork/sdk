//go:build js && wasm && sidecar_page && sidecar_page_whole

// ur.io's page program that has the storage service in it, for a browser whose storage moves to a plan's hosted storage:
// the core's mover holds the store open (sidecar's sidecar_page_whole_leg.go), so the two are in one program. The page
// Worker runs it in the place of the smaller one, on the same disk, and for nothing else.

package main

import (
	"context"
	"sync/atomic"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/storageengines"

	"github.com/urnetwork/sdk"
)

// What keeps the stores of the person whose disk is instance's: this program, on the disk that applyPageStore gave.
func applyPageStoreKeeper(connectSettings *sidecar.SidecarConnectSettings, storageSettings *sidecar.SidecarStorageSettings, _ string) {
	connectSettings.StorageEngines = storageengines.New(storageSettings)
}

// Has the next start run the smaller program, once nothing of the storage or its move is left in this browser.
func watchPageWhole(ctx context.Context, core *sidecar.Sidecar, whole sdk.SidecarPageWhole) {
	left := atomic.Bool{}
	look := func() {
		// it reads the records, which no callback may wait for
		if !left.Load() && core.StorageMoves().MoverDone() && left.CompareAndSwap(false, true) {
			whole.Leave()
		}
	}
	remove := core.AddEventCallback(func(event sidecar.SidecarEvent) {
		if event.Storage != nil {
			go look()
		}
	})
	context.AfterFunc(ctx, remove)
	go look()
}
