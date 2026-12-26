//go:build js && wasm && sidecar_page

// The storage service in the page Worker (DESIGN §5.4's Storage paragraph, §18.8's Islands row, D-SDK-36; owner
// decision 816): what a Community network's member device needs to hold its island in the browser. The storage
// component is the root's own, on every host. The store itself, with its engines, its log and an export's write, check and
// restore, is a program of its own in this Worker (cmd/sidecarstorewasm), since this one is too large with it: the
// component reaches it by the core's storage_program.go, over package pageworker's streams. worker.js loads that program
// the first time a store is asked for, so a page on Pro or Team never does, and a browser never holds the network store.
//
// Every other page Worker of a person gets the disk without the program: it opens no store, and still knows of one that a
// member device left here. Without the disk a sign-out that removes this browser would find none and take it along
// unasked, as where ur.io is staged without its member pages for a while (owner decision 1187).

package main

import (
	"context"
	"fmt"
	"net"
	"sync"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/pageworker"
)

const (
	// What a full store leaves of the browser's quota: 64 MiB. The quota is one for all of the origin's data, so without
	// it a full island would leave the keychain's own database (store_indexeddb.go) no room to write. A daemon's 1 GiB
	// keeps a person's disk usable, which a browser does itself, and is more than a private window's whole quota.
	pageStoreReserveByteCount = 64 * 1024 * 1024
	// The store's program as worker.js knows it.
	pageStoreProgramName = "store"
)

// Gives a person's Sidecar the disk of the stores in this browser, kept under instance, the person's in this network, and
// where it is a member device what keeps the one it holds. The connect and storage settings become copies, so those
// they named are left as they were.
func applyPageStore(settings *sidecar.SidecarSettings, instance string, memberDevice bool) {
	connectSettings := *settings.Connect
	connectSettings.StorageFs = newOpfsFs(instance, defaultOpfsSettings())
	settings.Connect = &connectSettings
	if !memberDevice {
		return
	}
	storageSettings := sidecar.DefaultSidecarStorageSettings()
	if settings.Storage != nil {
		copied := *settings.Storage
		storageSettings = &copied
	}
	storageSettings.ReserveByteCount = pageStoreReserveByteCount
	settings.Storage = storageSettings
	connectSettings.StorageKeeper = pageStoreProgram().Keeper(instance)
}

// The store's program, as every network of this Worker reaches it. It starts with the first store.
var pageStoreProgram = sync.OnceValue(func() *sidecar.StorageProgramPage {
	link := pageworker.NewLink(pageworker.StoreFunctionName)
	program := sidecar.NewStorageProgramPage(func(ctx context.Context) (net.Conn, error) {
		if err := runPageStoreProgram(ctx); err != nil {
			return nil, err
		}
		return link.Dial(ctx)
	}, nil, nil)
	link.Serve(pageworker.PageFunctionName, program.ServeConn)
	pageSidePrograms.whenEnded(pageStoreProgramName, link.Ended)
	return program
})

// Waits until the store's program runs, and names why it doesn't.
func runPageStoreProgram(ctx context.Context) error {
	word, err := pageSidePrograms.run(ctx, pageStoreProgramName)
	if err != nil {
		return err
	}
	switch word {
	case "":
		return nil
	case "offline":
		return sidecar.ErrStorageProgramOffline
	case "unverified":
		return sidecar.ErrStorageProgramOutdated
	}
	return fmt.Errorf("%w: the storage's program %s", sidecar.ErrStorageStoreUnreachable, word)
}
