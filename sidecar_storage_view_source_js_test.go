//go:build !ios_extension && js && sidecar_page

package sdk

// What Account > Storage says of an export in a browser, and how it caps what
// the browser holds.

import (
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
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

type testStorageCapCore struct {
	told []string
	err  error
}

func (self *testStorageCapCore) SetStorageCap(choice string, byteCount int64, origin sidecar.SidecarActOrigin) error {
	self.told = append(self.told, fmt.Sprint("store ", choice, " ", byteCount, " ", origin == sidecar.SidecarActConfirmed))
	return self.err
}

func (self *testStorageCapCore) SetStorageCache(choice string, byteCount int64) error {
	self.told = append(self.told, fmt.Sprint("cache ", choice, " ", byteCount))
	return self.err
}

// A cap goes to the part it was chosen for, 0 is none, and what the core
// refuses is told in its words, while a lost answer is no refusal.
func TestSidecarStoragePageCapsWhatThisBrowserHolds(t *testing.T) {
	core := &testStorageCapCore{}
	for _, change := range []struct {
		partId    string
		byteCount int64
	}{{SidecarStoragePartStore, 1_000_000_000}, {SidecarStoragePartStore, 0}, {SidecarStoragePartCache, 5}, {SidecarStoragePartCache, 0}} {
		result, err := sidecarStoragePageCap(core, change.partId, change.byteCount)
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, result.Ok, true)
	}
	connect.AssertEqual(t, core.told, []string{"store bytes 1000000000 true", "store none 0 true", "cache bytes 5", "cache none 0"})

	core.err = &sidecar.StorageRefusalError{Code: sidecar.StorageRefusalNotDriver, Message: "only the device that holds the store sets its cap"}
	result, err := sidecarStoragePageCap(core, SidecarStoragePartStore, 5)
	connect.AssertEqual(t, err, nil)
	noticeId, text := sidecarStorageNoticeOf(result, err)
	connect.AssertEqual(t, noticeId, SidecarStorageNoticeRefused)
	connect.AssertEqual(t, text, "only the device that holds the store sets its cap")

	core.err = errors.New("lost")
	result, err = sidecarStoragePageCap(core, SidecarStoragePartStore, 5)
	noticeId, _ = sidecarStorageNoticeOf(result, err)
	connect.AssertEqual(t, noticeId, SidecarStorageNoticeCheck)
}
