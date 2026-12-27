//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Only a device that reads from another's storage keeps a repository offline, and only one that it can open. The row shows
// the choice at once, also while the list can't be read, and a refusal leaves it.
func TestSidecarStorageKeepsARepositoryOffline(t *testing.T) {
	testStoragePageShown(t, testNetworkReading(nil), func(t *testing.T, page *testStoragePage) {
		row := func(name string) *SidecarStorageRepository {
			t.Helper()
			for _, row := range page.settled().Repositories.Rows.getAll() {
				if row.Name == name {
					return row
				}
			}
			t.Fatalf("no row %s", name)
			return nil
		}
		page.source.setRepositories(func() {
			page.source.listed = &sidecarStorageRepositoriesReading{rows: []*SidecarStorageRepository{
				testRepository("notes", nil),
				testRepository("closed", func(repository *SidecarStorageRepository) { repository.AccessId = SidecarStorageRepositoryClosed }),
				testRepository("begun", func(repository *SidecarStorageRepository) { repository.Unfinished = true }),
			}}
		})
		page.Refresh()
		connect.AssertEqual(t, row("notes").CanKeepOffline && !row("notes").KeepsOffline, true)
		connect.AssertEqual(t, row("closed").CanKeepOffline || row("begun").CanKeepOffline, false)
		for _, key := range []string{"id-closed", "id-begun", "no such"} {
			page.SetRepositoryKeptOffline(key, true)
		}
		page.SetRepositoryKeptOffline("id-notes", false)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		// the storage's device went away: the list is an old one, and the choice shows all the same
		page.source.setRepositories(func() { page.source.listErr = &sidecarReadError{offline: true} })
		page.source.set(func() {
			page.source.then = func() { page.source.keeps.offline = map[string]bool{"id-notes": true} }
		})
		page.SetRepositoryKeptOffline("id-notes", true)
		page.SetRepositoryKeptOffline("id-notes", true)
		connect.AssertEqual(t, row("notes").KeepsOffline, true)
		connect.AssertEqual(t, page.source.acts, []string{"offline id-notes true"})

		page.source.set(func() {
			page.source.result, page.source.then = &SidecarResult{Code: "STORAGE_REFUSED", Message: "why"}, nil
		})
		page.SetRepositoryKeptOffline("id-notes", false)
		connect.AssertEqual(t, row("notes").KeepsOffline, true)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.NoticeActId, SidecarStorageActOffline)
		connect.AssertEqual(t, snapshot.NoticeId, SidecarStorageNoticeRefused)

		// this device holds the storage itself now, and may still end what it kept
		page.source.set(func() { page.source.result = &SidecarResult{Ok: true} })
		page.source.show(testIslandReading(), nil)
		connect.AssertEqual(t, row("notes").CanKeepOffline, true)
		page.source.set(func() { page.source.then = func() { page.source.keeps.offline = nil } })
		page.SetRepositoryKeptOffline("id-notes", false)
		connect.AssertEqual(t, row("notes").CanKeepOffline || row("notes").KeepsOffline, false)
	})
}

// Why the storage isn't open is read again as the storage tells of a change, one read at a time.
func TestSidecarStorageSaysWhyItIsNotOpen(t *testing.T) {
	testStoragePageShown(t, testIslandReading(), func(t *testing.T, page *testStoragePage) {
		connect.AssertEqual(t, page.settled().NotOpenId, SidecarStorageNotOpenNone)
		asks := page.source.keepAsks
		page.source.set(func() { page.source.keeps.notOpenId = SidecarStorageNotOpenHeld })
		for range 20 {
			page.source.show(testIslandReading(), nil)
		}
		connect.AssertEqual(t, page.settled().NotOpenId, SidecarStorageNotOpenHeld)
		if asked := page.source.keepAsks - asks; asked < 1 || 21 < asked {
			t.Fatalf("it was asked %d times", asked)
		}
		page.source.set(func() { page.source.keeps.notOpenId = "" })
		page.source.show(testIslandReading(), nil)
		connect.AssertEqual(t, page.settled().NotOpenId, SidecarStorageNotOpenNone)
	})
}

func TestSidecarStorageNotOpenOf(t *testing.T) {
	for want, err := range map[string]error{
		SidecarStorageNotOpenNone: nil, SidecarStorageNotOpenUnsupported: sidecar.ErrStorageUnsupported, SidecarStorageNotOpenHeld: sidecar.ErrStorageHeld,
		SidecarStorageNotOpenDiskFull: fmt.Errorf("a path: %w", sidecar.ErrStorageDiskFull), SidecarStorageNotOpenUnreachable: sidecar.ErrStorageStoreUnreachable,
		SidecarStorageNotOpenFailed: errors.New("any other"),
	} {
		connect.AssertEqual(t, sidecarStorageNotOpenOf(err), want)
		connect.AssertEqual(t, sidecarStorageNotOpenOfCode(want), want)
	}
	connect.AssertEqual(t, sidecarStorageNotOpenOfCode("newer"), SidecarStorageNotOpenFailed)
}
