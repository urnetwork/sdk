//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Account > Storage over a storage that stands in, ported from Android's
// StorageScreenModelTest.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testStoragePageSource struct {
	stateLock sync.Mutex
	changed   func()
	value     *sidecarStorageReading
	err       error
	owner     bool
	readCount int
	refreshes int
	refreshed error
	// what was asked, and its answer after a second
	acts   []string
	result *SidecarResult
	actErr error
	// what the act leaves
	then func()
	testStorageRepositorySource
	// what this device keeps, and how often it was asked
	keeps    sidecarStorageKept
	keepAsks int
}

func (self *testStoragePageSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// Shows reading, as a storage that changed does.
func (self *testStoragePageSource) show(reading *sidecarStorageReading, err error) {
	var changed func()
	self.set(func() {
		self.value, self.err = reading, err
		changed = self.changed
	})
	changed()
}

func (self *testStoragePageSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
	context.AfterFunc(ctx, func() {
		self.set(func() { self.changed = func() {} })
	})
	changed()
}

func (self *testStoragePageSource) reading() (reading *sidecarStorageReading, err error) {
	self.set(func() {
		self.readCount += 1
		reading, err = self.value, self.err
	})
	return
}

func (self *testStoragePageSource) refresh(ctx context.Context) (err error) {
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return err
	}
	self.set(func() {
		self.refreshes += 1
		err = self.refreshed
	})
	return
}

func (self *testStoragePageSource) owns(ctx context.Context) (owner bool, err error) {
	self.set(func() { owner = self.owner })
	return
}

func (self *testStoragePageSource) act(ctx context.Context, act string) (result *SidecarResult, err error) {
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	self.set(func() {
		self.acts = append(self.acts, act)
		result, err = self.result, self.actErr
		if self.then != nil {
			self.then()
		}
	})
	return
}

func (self *testStoragePageSource) setCap(ctx context.Context, partId string, byteCount int64) (*SidecarResult, error) {
	return self.act(ctx, fmt.Sprintf("cap %s %d", partId, byteCount))
}

func (self *testStoragePageSource) setBackup(ctx context.Context, on bool) (*SidecarResult, error) {
	return self.act(ctx, fmt.Sprintf("backup %t", on))
}

func (self *testStoragePageSource) kept(ctx context.Context) (kept *sidecarStorageKept, err error) {
	self.set(func() {
		self.keepAsks += 1
		now := self.keeps
		kept = &now
	})
	return
}

func (self *testStoragePageSource) keepOffline(ctx context.Context, key string, keep bool) (*SidecarResult, error) {
	return self.act(ctx, fmt.Sprintf("offline %s %t", key, keep))
}

func (self *testStoragePageSource) export(dir string) {
	self.set(func() {
		self.acts = append(self.acts, "export "+dir)
		next := *self.value
		next.export = &SidecarStorageExport{StateId: SidecarStorageExportRunning}
		next.exportDir = dir
		self.value = &next
	})
}

type testStoragePage struct {
	*SidecarStorageViewController
	source *testStoragePageSource
	member *testShownMember
	app    *sidecarTestApp[SidecarStorageSnapshot]
}

func (self *testStoragePage) StorageViewChanged() {
	self.app.changed()
}

func (self *testStoragePage) settled() *SidecarStorageSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

// Waits until the page has just read by itself (readWhileShown): it does again only after most of sidecarStorageReadInterval, so what
// a test counts up to soon is the test's own.
func (self *testStoragePage) afterOwnRead() {
	refreshes := func() (count int) {
		self.source.set(func() { count = self.source.refreshes })
		return
	}
	for before := refreshes(); refreshes() == before; {
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
	}
}

// settled, but before the page reads by itself again.
func (self *testStoragePage) soon() *SidecarStorageSnapshot {
	time.Sleep(sidecarStorageReadInterval / 2)
	synctest.Wait()
	return self.app.read()
}

func testStoragePageShown(t *testing.T, reading *sidecarStorageReading, test func(t *testing.T, page *testStoragePage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testStoragePage{
			source: &testStoragePageSource{value: reading, owner: true, result: &SidecarResult{Ok: true}},
			member: &testShownMember{},
		}
		page.SidecarStorageViewController = newSidecarStorageViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings())
		page.app = &sidecarTestApp[SidecarStorageSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarStorageSnapshot) int64 { return snapshot.Version },
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

func testIslandReading() *sidecarStorageReading {
	return &sidecarStorageReading{
		status: testStorageStatus(SidecarStorageStoreIsland, func(status *SidecarStorageStatus) {
			status.StoreByteCount, status.PairedCount = 10, 2
		}),
		canPair: true,
		backup:  &SidecarStorageBackup{},
	}
}

func testNetworkReading(change func(status *SidecarStorageStatus)) *sidecarStorageReading {
	return &sidecarStorageReading{status: testNetworkStatus(change)}
}

// "This phone's storage came back from its backup, but its keys didn't" shows where the core
// says so, and never on a phone in place whose recovery code opens its backup.
func TestSidecarStorageViewSaysThatTheKeysAreMissing(t *testing.T) {
	testStoragePageShown(t, nil, func(t *testing.T, page *testStoragePage) {
		inPlace := testIslandReading()
		inPlace.status.BackupRecovery = true
		page.source.show(inPlace, nil)
		connect.AssertEqual(t, page.settled().KeysMissing, false)

		restored := testIslandReading()
		restored.keysMissing = true
		page.source.show(restored, nil)
		connect.AssertEqual(t, page.settled().KeysMissing, true)
	})
}

func TestSidecarStorageViewShows(t *testing.T) {
	testStoragePageShown(t, nil, func(t *testing.T, page *testStoragePage) {
		connect.AssertEqual(t, page.settled().Read.State, SidecarReadLoading)

		page.source.show(testIslandReading(), nil)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Where.Id, SidecarStorageWhereIsland)
		connect.AssertEqual(t, snapshot.Part.Id, SidecarStoragePartStore)
		connect.AssertEqual(t, snapshot.CanPair, true)
		connect.AssertEqual(t, snapshot.PairedCount, int64(2))
		connect.AssertEqual(t, snapshot.CanChooseIndexer, true)
		connect.AssertEqual(t, snapshot.CanExport, true)
		connect.AssertEqual(t, snapshot.ExportWaitsForName, "")
		connect.AssertEqual(t, snapshot.Sync == nil, true)
		connect.AssertEqual(t, *snapshot.Backup, SidecarStorageBackup{})

		page.source.show(testNetworkReading(func(status *SidecarStorageStatus) { status.QueuedCount, status.Full = 3, true }), nil)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Sync.StateId, SidecarStorageSyncOffline)
		connect.AssertEqual(t, snapshot.FullHolderName, "fixture-store")
		connect.AssertEqual(t, snapshot.ExportWaitsForName, "fixture-store")
		connect.AssertEqual(t, snapshot.Backup == nil, true)

		// while this device moves to that store the page says that, and no lost connection or changes that wait
		connect.AssertEqual(t, snapshot.Moving == nil, true)
		for _, reachable := range []bool{false, true} {
			page.source.show(testNetworkReading(func(status *SidecarStorageStatus) {
				status.QueuedCount, status.Switching, status.HolderReachable = 3, true, reachable
			}), nil)
			snapshot = page.settled()
			connect.AssertEqual(t, *snapshot.Moving, SidecarStorageMoving{StateId: SidecarStorageMovingNow})
			connect.AssertEqual(t, snapshot.Sync == nil, true)
		}
		page.source.show(testNetworkReading(nil), nil)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Moving == nil, true)
		connect.AssertEqual(t, snapshot.Sync.StateId, SidecarStorageSyncOffline)

		// a device whose own files can't move to that store yet says so
		connect.AssertEqual(t, snapshot.ApartId, "")
		page.source.show(testNetworkReading(func(status *SidecarStorageStatus) { status.Apart = "keeps_own" }), nil)
		connect.AssertEqual(t, page.settled().ApartId, SidecarStorageApartKeeps)
		// one that read more than the device which goes on with the storage, and a holder that was signed out, which can export
		for core, shown := range map[string]string{
			"further": SidecarStorageApartFurther, "signed_out": SidecarStorageApartSignedOut,
		} {
			page.source.show(testNetworkReading(func(status *SidecarStorageStatus) { status.Apart, status.HolderThis = core, true }), nil)
			snapshot = page.settled()
			connect.AssertEqual(t, snapshot.ApartId, shown)
			connect.AssertEqual(t, snapshot.CanExport, true)
			connect.AssertEqual(t, snapshot.ApartNames.Len(), 0)
		}
		// what this device couldn't add to the storage is named, and only then
		page.source.show(testNetworkReading(func(status *SidecarStorageStatus) {
			status.Apart, status.ApartRepos, status.ApartMoreCount = "some_left", "taxes\nnotes", 2
		}), nil)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.ApartId, SidecarStorageApartSomeLeft)
		connect.AssertEqual(t, snapshot.ApartNames.Len(), 2)
		connect.AssertEqual(t, snapshot.ApartNames.Get(1), "notes")
		connect.AssertEqual(t, snapshot.ApartMoreCount, int64(2))
		// one that nobody gave a name is counted, also where there is no other
		page.source.show(testNetworkReading(func(status *SidecarStorageStatus) { status.Apart = "some_left" }), nil)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.ApartNames.Len(), 0)
		connect.AssertEqual(t, snapshot.ApartMoreCount, int64(1))
		page.source.show(testNetworkReading(nil), nil)
		snapshot = page.settled()

		// it started over and joined the storage of another device, which the page names; none is named where it's here
		connect.AssertEqual(t, snapshot.JoinedAfterStartOver, false)
		for _, c := range []struct {
			reading *sidecarStorageReading
			joined  bool
		}{{testNetworkReading(nil), true}, {testIslandReading(), false}} {
			c.reading.joined = true
			page.source.show(c.reading, nil)
			connect.AssertEqual(t, page.settled().JoinedAfterStartOver, c.joined)
		}
		page.source.show(testNetworkReading(nil), nil)
		snapshot = page.settled()

		// before the plan is known the page says so, and offers nothing that rests on it
		connect.AssertEqual(t, snapshot.WhereNotKnown, false)
		page.source.show(&sidecarStorageReading{status: testStorageStatus("", nil)}, nil)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Where == nil, true)
		connect.AssertEqual(t, snapshot.WhereNotKnown, true)
		connect.AssertEqual(t, snapshot.Part == nil, true)
		connect.AssertEqual(t, snapshot.CanChooseIndexer, false)
		connect.AssertEqual(t, snapshot.CanExport, false)

		// hosted storage has no cap of this device's, and no indexer to choose
		page.source.show(&sidecarStorageReading{status: testStorageStatus(SidecarStorageStoreHosted, nil)}, nil)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.WhereNotKnown, false)
		connect.AssertEqual(t, snapshot.Part == nil, true)
		connect.AssertEqual(t, snapshot.CanChooseIndexer, false)
		connect.AssertEqual(t, snapshot.CanExport, false)
	})
}

// A storage that is not here says so, and offers nothing. One that did not
// answer offers Retry; what was read stays under a later failure.
func TestSidecarStorageViewReads(t *testing.T) {
	testStoragePageShown(t, nil, func(t *testing.T, page *testStoragePage) {
		page.source.show(nil, errSidecarViewUnavailable)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadUnavailable)
		connect.AssertEqual(t, snapshot.Where == nil, true)
		connect.AssertEqual(t, snapshot.CanChooseIndexer, false)

		page.source.show(nil, errors.New("no answer"))
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadFailed)
		connect.AssertEqual(t, snapshot.Read.CanRetry, true)

		page.source.show(testIslandReading(), nil)
		connect.AssertEqual(t, page.settled().Read.State, SidecarReadContent)

		page.source.set(func() { page.source.refreshed = &sidecarReadError{offline: true} })
		page.Refresh()
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Read.Refreshing, true)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Read.Refreshing, false)
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Where.Id, SidecarStorageWhereIsland)
		connect.AssertEqual(t, snapshot.WhereNotKnown, false)
		connect.AssertEqual(t, snapshot.Read.Stale, SidecarStaleOffline)

		// an old status is shown, and nothing is done with it. The page reads again meanwhile, and what it's told is the same
		page.source.set(func() { page.source.refreshed = nil })
		page.source.show(testIslandReading(), &sidecarReadError{id: "FAILED"})
		connect.AssertEqual(t, page.settled().Read.Stale, SidecarStaleRefreshFailed)
		page.SaveCap(SidecarStoragePartStore, 100)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)
	})
}

// A cache's cap may be left to the device's own default, which is no count below 0 of any other kind.
func TestSidecarStorageViewSavesTheDefaultCap(t *testing.T) {
	testStoragePageShown(t, testNetworkReading(nil), func(t *testing.T, page *testStoragePage) {
		page.settled()
		page.SaveCap(SidecarStoragePartCache, -2)
		page.SaveCap(SidecarStoragePartStore, SidecarStorageCapUsual)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)
		page.SaveCap(SidecarStoragePartCache, SidecarStorageCapUsual)
		page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"cap cache -1"})
	})
}

// Each cap is saved only where this device has that part, once.
func TestSidecarStorageViewSavesACap(t *testing.T) {
	testStoragePageShown(t, testIslandReading(), func(t *testing.T, page *testStoragePage) {
		page.settled()
		connect.AssertEqual(t, page.GetCapEffect(10), SidecarStorageCapRefuses)
		page.SaveCap(SidecarStoragePartCache, 100)
		page.SaveCap(SidecarStoragePartStore, -1)
		page.SaveCap(SidecarStoragePartStore, 0)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		page.SaveCap(SidecarStoragePartStore, 100)
		page.SaveCap(SidecarStoragePartStore, 200)
		page.SetBackupOn(true)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().ActId, SidecarStorageActCap)
		snapshot := page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"cap store 100"})
		connect.AssertEqual(t, snapshot.ActId, "")
		connect.AssertEqual(t, snapshot.NoticeId, "")

		// a refusal says why until it is seen
		page.source.set(func() { page.source.result = &SidecarResult{Code: "STORAGE_CAP", Message: "too \u202esmall"} })
		page.SaveCap(SidecarStoragePartStore, 1)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarStorageNoticeRefused)
		connect.AssertEqual(t, snapshot.NoticeActId, SidecarStorageActCap)
		connect.AssertEqual(t, snapshot.NoticeText, "too small")
		page.DismissNotice()
		connect.AssertEqual(t, page.settled().NoticeId, "")
	})
}

// The switch shows what the storage says, not what was tapped, and an act whose
// answer was lost is not made again.
func TestSidecarStorageViewBackup(t *testing.T) {
	testStoragePageShown(t, testIslandReading(), func(t *testing.T, page *testStoragePage) {
		page.settled()
		page.source.set(func() {
			page.source.then = func() {
				next := *page.source.value
				next.backup = &SidecarStorageBackup{On: true, Applied: true}
				page.source.value = &next
			}
		})
		page.SetBackupOn(false)
		page.SetBackupOn(true)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Backup.On, false)
		connect.AssertEqual(t, *page.settled().Backup, SidecarStorageBackup{On: true, Applied: true})

		page.afterOwnRead()
		page.source.set(func() {
			page.source.then = nil
			page.source.actErr = errors.New("no answer")
			page.source.refreshes = 0
		})
		page.SetBackupOn(false)
		snapshot := page.soon()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarStorageNoticeCheck)
		connect.AssertEqual(t, snapshot.Backup.On, true)
		connect.AssertEqual(t, page.source.acts, []string{"backup true", "backup false"})
		connect.AssertEqual(t, page.source.refreshes, 1)
	})
}

func TestSidecarStorageViewExport(t *testing.T) {
	testStoragePageShown(t, testNetworkReading(nil), func(t *testing.T, page *testStoragePage) {
		// it waits for the holder
		page.settled()
		page.StartExport("folder")
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		page.source.show(testNetworkReading(func(status *SidecarStorageStatus) { status.HolderReachable = true }), nil)
		page.settled()
		page.StartExport("")
		page.StartExport("folder")
		page.StartExport("other")
		connect.AssertEqual(t, page.settled().Export.StateId, SidecarStorageExportRunning)
		connect.AssertEqual(t, page.source.acts, []string{"export folder"})

		page.source.set(func() {
			next := *page.source.value
			next.export = &SidecarStorageExport{StateId: SidecarStorageExportFailed, ErrorId: "STORAGE_NO_ROOM"}
			page.source.value = &next
		})
		page.Refresh()
		page.settled()
		page.ResumeExport()
		connect.AssertEqual(t, page.settled().Export.StateId, SidecarStorageExportRunning)
		connect.AssertEqual(t, page.source.acts, []string{"export folder", "export folder"})
	})
}

// A browser has no folder to export into, whatever the store is.
func TestSidecarStorageViewWithoutExport(t *testing.T) {
	reading := testNetworkReading(func(status *SidecarStorageStatus) { status.HolderReachable = true })
	reading.noExport = true
	testStoragePageShown(t, reading, func(t *testing.T, page *testStoragePage) {
		connect.AssertEqual(t, page.settled().CanExport, false)
		page.StartExport("folder")
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)
	})
}

// Hidden, the page reads nothing. Once the person left, it shows nothing and
// acts on nothing.
func TestSidecarStorageViewStopsAndLeaves(t *testing.T) {
	testStoragePageShown(t, testIslandReading(), func(t *testing.T, page *testStoragePage) {
		page.settled()
		page.Stop()
		sidecarViewSettle()
		readCount := page.source.readCount
		page.source.show(testNetworkReading(nil), nil)
		connect.AssertEqual(t, page.settled().Where.Id, SidecarStorageWhereIsland)
		connect.AssertEqual(t, page.source.readCount, readCount)
		page.Start()
		connect.AssertEqual(t, page.settled().Where.Id, SidecarStorageWhereIndexer)

		page.member.left.Store(true)
		page.SaveCap(SidecarStoragePartCache, 100)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.Where == nil, true)
		connect.AssertEqual(t, len(page.source.acts), 0)
	})
}

// A store that says "changed" a thousand times while the page is busy, as in a
// move, is read once and drawn once. What the page reads by itself while it shows
// finds nothing new then, and draws nothing.
func TestSidecarStorageViewPerf(t *testing.T) {
	testStoragePageShown(t, testIslandReading(), func(t *testing.T, page *testStoragePage) {
		page.afterOwnRead()
		readCount, callCount := page.source.readCount, page.app.calls()
		busy := make(chan struct{})
		page.do(func() { <-busy })
		for i := range 1000 {
			page.source.show(testNetworkReading(func(status *SidecarStorageStatus) {
				status.HolderReachable, status.QueuedCount = true, int32(1000-i)
			}), nil)
		}
		close(busy)
		connect.AssertEqual(t, page.soon().Sync.QueuedCount, int64(1))
		connect.AssertEqual(t, page.source.readCount-readCount, 1)
		connect.AssertEqual(t, page.app.calls()-callCount, 1)
		page.settled()
		connect.AssertEqual(t, page.source.readCount-readCount, 1+int(time.Minute/sidecarStorageReadInterval))
		connect.AssertEqual(t, page.app.calls()-callCount, 1)
	})
}
