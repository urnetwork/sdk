//go:build !ios_extension && js && sidecar_page

package sdk

// What Account > Storage says of an export in a browser.

import (
	"testing"

	"github.com/urnetwork/connect"
)

// A browser exports the store it holds, and no other device's.
func TestSidecarStoragePageExportsWhatThisBrowserHolds(t *testing.T) {
	held := sidecarStoragePageReadingOf(testStorageStatus(SidecarStorageStoreIsland, nil))
	connect.AssertEqual(t, held.canExport(), true)
	connect.AssertEqual(t, held.exportWaitsFor(), "")
	for _, mode := range []string{SidecarStorageStoreNetwork, SidecarStorageStoreHosted} {
		connect.AssertEqual(t, sidecarStoragePageReadingOf(testStorageStatus(mode, nil)).canExport(), false)
	}
	connect.AssertEqual(t, sidecarStoragePageReadingOf(nil).canExport(), false)
}
