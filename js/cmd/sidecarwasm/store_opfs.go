//go:build js && wasm && sidecar_page

// The browser's disk (package pageworker's disk.go) by the names used here. The store itself is the other program's
// (leg_page_store_js.go). This one keeps an export's parts on the disk, says what other people left there, and removes a
// person's stores at a sign-out.

package main

import (
	"errors"

	"github.com/urnetwork/sdk/js/pageworker"
)

type (
	opfsFs           = pageworker.Disk
	opfsRoot         = pageworker.DiskRoot
	pageLeftStorage  = pageworker.LeftStorage
	pageLeftStorages = pageworker.LeftStorageList
)

const opfsStoreDirectoryName = pageworker.DiskDirectoryName

var (
	errOpfsCleared      = pageworker.ErrDiskCleared
	newOpfsFs           = pageworker.NewDisk
	defaultOpfsSettings = pageworker.DefaultDiskSettings
	browserHoldsNoStore = pageworker.HoldsNoDisk
)

// Removes every store that this browser holds for the instance, none of them open. One that another tab still has open keeps
// none of the others here.
func removePageStores(instance string) error {
	stores := newOpfsFs(instance, defaultOpfsSettings())
	names, err := stores.StorageRoots()
	if err != nil {
		return err
	}
	var refused error
	for _, name := range names {
		refused = errors.Join(refused, stores.RemoveStorageRoot(name))
	}
	return refused
}
