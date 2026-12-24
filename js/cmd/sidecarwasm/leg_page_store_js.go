//go:build js && wasm && sidecar_page

// The storage service in the page Worker (DESIGN §5.4's Storage paragraph, §18.8's Islands row, D-SDK-36; owner
// decision 816): what a Community network's member device needs to hold its island in the browser. The storage
// component is the root's own, on every host; here it gets the engines every device runs (sidecar's storageengines)
// and this browser's disk (store_opfs.go). On Pro and Team it holds nothing, and a browser never holds the network
// store.

package main

import (
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/storageengines"
)

// What a full store leaves of the browser's quota: 64 MiB. The quota is one for all of the origin's data, so without
// it a full island would leave the keychain's own database (store_indexeddb.go) no room to write. A daemon's 1 GiB
// keeps a person's disk usable, which a browser does itself, and is more than a private window's whole quota.
const pageStoreReserveByteCount = 64 * 1024 * 1024

// Gives a member device's Sidecar the engines and the disk of the store it holds, kept under instance, the person's in
// this network. The connect and storage settings become copies, so those they named are left as they were.
func applyPageStore(settings *sidecar.SidecarSettings, instance string) {
	storageSettings := sidecar.DefaultSidecarStorageSettings()
	if settings.Storage != nil {
		copied := *settings.Storage
		storageSettings = &copied
	}
	storageSettings.ReserveByteCount = pageStoreReserveByteCount
	settings.Storage = storageSettings
	connectSettings := *settings.Connect
	connectSettings.StorageEngines = storageengines.New(storageSettings)
	connectSettings.StorageFs = newOpfsFs(instance, defaultOpfsSettings())
	settings.Connect = &connectSettings
}
