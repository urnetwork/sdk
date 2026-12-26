//go:build js && wasm && sidecar_page

// The disk of the stores in the page Worker, in both of ur.io's page programs. What keeps the store that a member device
// holds is the program's own (applyPageStoreKeeper): the store's program (leg_page_store_js.go), or this one where it has
// the storage service itself (leg_page_whole_js.go).

package main

import (
	"github.com/urnetwork/sidecar"
)

// What a full store leaves of the browser's quota: 64 MiB. The quota is one for all of the origin's data, so without it a
// full island would leave the keychain's own database (store_indexeddb.go) no room to write. A daemon's 1 GiB keeps a
// person's disk usable, which a browser does itself, and is more than a private window's whole quota.
const pageStoreReserveByteCount = 64 * 1024 * 1024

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
	applyPageStoreKeeper(&connectSettings, storageSettings, instance)
}

// Tells the core whether the connection costs by the byte, which a move of the storage waits for.
func setPageMetered(core *sidecar.Sidecar, metered bool) {
	core.SetMetered(metered)
}
