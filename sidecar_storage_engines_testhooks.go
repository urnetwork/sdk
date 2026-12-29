//go:build sidecar_testhooks && linux && !android && !sdk_mobile_bind && !ios_extension && !sidecar_http

package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar/storageengines"
)

// LinkAppStorageEnginesForTest gives each native app that a test binary opens the storage engines, as the Android, iPhone
// and Mac builds link them (sidecar_storage_engines_app.go): a test binary is none of those builds, and its phones stand for
// theirs. Called before the first app opens.
func LinkAppStorageEnginesForTest() {
	if !testing.Testing() {
		panic("LinkAppStorageEnginesForTest runs only in a test binary")
	}
	sidecarAppStorageEngines = storageengines.New
}
