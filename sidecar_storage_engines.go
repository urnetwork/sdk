//go:build !ios_extension && !js

// The storage engines that an app's local Sidecar holds its own island with (§5.4's Storage paragraph, §18.4's storage row;
// D-SDK-34; owner decision 816): sidecar/storageengines, the ones ur daemon runs a held store on. The Android, iPhone and Mac
// app builds link them (sidecar_storage_engines_app.go): a Mac app has a Sidecar of its own where no ur runs, and a person
// with that app alone uses all of it (owner decisions 1218 and 1423). The network extension and the desktop libraries, whose
// apps run ur daemon, link none, and their Sidecars hold no store.

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// This build's engines for an app's store, nil on a build that links none.
var sidecarAppStorageEngines func(settings *sidecar.SidecarStorageSettings) sidecar.SidecarStorageEngines

// Gives the core the engines to hold an island with: newEngines, a test's, or else this build's.
func applySidecarStorageEngines(coreSettings *sidecar.SidecarSettings, newEngines func(settings *sidecar.SidecarStorageSettings) sidecar.SidecarStorageEngines) {
	if newEngines == nil {
		newEngines = sidecarAppStorageEngines
	}
	if newEngines == nil || coreSettings.Connect == nil || coreSettings.Connect.StorageEngines != nil {
		return
	}
	coreSettings.Connect.StorageEngines = newEngines(coreSettings.Storage)
}
