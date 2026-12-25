//go:build !ios_extension && !js

// The storage engines a phone's local Sidecar holds its own island with (§5.4's Storage paragraph, §18.4's storage row;
// D-SDK-34; owner decision 816): sidecar/storageengines, the ones ur daemon runs a held store on. Only the Android and
// iPhone app builds link them (sidecar_storage_engines_phone.go); the network extension, the macOS slices and the
// desktop libraries, whose apps run ur daemon, link none, and their Sidecars hold no store.

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// This build's engines for a phone's store, nil on a build that links none.
var sidecarPhoneStorageEngines func(settings *sidecar.SidecarStorageSettings) sidecar.SidecarStorageEngines

// Gives the core the engines where hostClass holds an island: newEngines, a test's, or else this build's.
func applySidecarStorageEngines(hostClass *sidecarHostClass, coreSettings *sidecar.SidecarSettings, newEngines func(settings *sidecar.SidecarStorageSettings) sidecar.SidecarStorageEngines) {
	if newEngines == nil {
		newEngines = sidecarPhoneStorageEngines
	}
	if !hostClass.appHostStorage || newEngines == nil || coreSettings.Connect == nil || coreSettings.Connect.StorageEngines != nil {
		return
	}
	coreSettings.Connect.StorageEngines = newEngines(coreSettings.Storage)
}
