//go:build js && wasm && sidecar_page

// The storage service in the page Worker (DESIGN §5.4's Storage paragraph, §18.8's Islands row, D-SDK-36; owner
// decision 816): what a Community network's member device needs to hold its island in the browser. The storage
// component is the root's own, on every host; here it gets the engines every device runs (sidecar's storageengines)
// and this browser's disk (store_opfs.go). On Pro and Team it holds nothing, and a browser never holds the network
// store.
//
// Every other page Worker of a person gets the disk without the engines: it opens no store, and still knows of one that a
// member device left here. Without the disk a sign-out that removes this browser would find none and take it along
// unasked, as where ur.io is staged without its member pages for a while (owner decision 1187).

package main

import (
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/storageengines"
)

// What a full store leaves of the browser's quota: 64 MiB. The quota is one for all of the origin's data, so without
// it a full island would leave the keychain's own database (store_indexeddb.go) no room to write. A daemon's 1 GiB
// keeps a person's disk usable, which a browser does itself, and is more than a private window's whole quota.
const pageStoreReserveByteCount = 64 * 1024 * 1024

// Gives a person's Sidecar the disk of the stores in this browser, kept under instance, the person's in this network, and
// where it is a member device the engines of the one it holds. The connect and storage settings become copies, so those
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
	connectSettings.StorageEngines = storageengines.New(storageSettings)
}
