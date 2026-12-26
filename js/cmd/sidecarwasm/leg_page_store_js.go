//go:build js && wasm && sidecar_page && !sidecar_page_whole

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

	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sdk/js/pageworker"
)

const (
	// The store's program as worker.js knows it, and worker.js's functions: one that starts a program or answers that it
	// runs, and one that it calls when a program ended.
	pageStoreProgramName         = "store"
	pageProgramStartFunctionName = "urnetworkSidecarProgram"
	pageProgramEndFunctionName   = "urnetworkSidecarProgramEnded"
)

// What keeps the stores of the person whose disk is instance's: the store's program.
func applyPageStoreKeeper(connectSettings *sidecar.SidecarConnectSettings, _ *sidecar.SidecarStorageSettings, instance string) {
	connectSettings.StorageKeeper = pageStoreProgram().Keeper(instance)
}

// This is the smaller program: nothing is to be left.
func watchPageWhole(context.Context, *sidecar.Sidecar, sdk.SidecarPageWhole) {}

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
