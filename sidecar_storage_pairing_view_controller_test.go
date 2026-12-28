//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Paired devices over pairings that stand in, ported from Android's
// StoragePairActionTest and StorageScreenModelTest.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

const testPairingNumber = "11111 22222 33333 44444\n55555 66666 77777 88888\n99999 00000 12345 67890"

type testPairingSource struct {
	stateLock sync.Mutex
	changed   func()
	value     *sidecarPairingReading
	err       error
	readCount int
	acts      []string
	result    *SidecarResult
	actErr    error
	then      func()
}

func (self *testPairingSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testPairingSource) show(reading *sidecarPairingReading, err error) {
	var changed func()
	self.set(func() {
		self.value, self.err = reading, err
		changed = self.changed
	})
	changed()
}

func (self *testPairingSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
	changed()
}

func (self *testPairingSource) reading() (reading *sidecarPairingReading, err error) {
	self.set(func() {
		self.readCount += 1
		reading, err = self.value, self.err
		if reading != nil && !time.Now().Before(time.UnixMilli(reading.openUntilMillis)) {
			closed := *reading
			closed.openUntilMillis = 0
			reading = &closed
		}
	})
	return
}

func (self *testPairingSource) refresh(ctx context.Context) error {
	return sidecarViewWait(ctx, time.Second)
}

func (self *testPairingSource) act(ctx context.Context, act string) (result *SidecarResult, err error) {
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

func (self *testPairingSource) open(ctx context.Context) (*SidecarResult, error) {
	return self.act(ctx, "open")
}

func (self *testPairingSource) offer(ctx context.Context, row *SidecarStoragePairingRow) (*SidecarResult, error) {
	return self.act(ctx, "offer "+row.peerId)
}

func (self *testPairingSource) confirm(ctx context.Context, row *SidecarStoragePairingRow, matches bool) (*SidecarResult, error) {
	return self.act(ctx, fmt.Sprintf("confirm %s %t", row.Key, matches))
}

func (self *testPairingSource) unpair(ctx context.Context, row *SidecarStoragePairingRow) (*SidecarResult, error) {
	return self.act(ctx, "unpair "+row.peerId)
}

func testPairingReading(rows ...*SidecarStoragePairingRow) *sidecarPairingReading {
	reading := &sidecarPairingReading{canPair: true, rows: rows, keyNumbers: map[string]string{}}
	for i, row := range rows {
		row.place = i
		if row.ActionId == SidecarPairingActionCompare {
			reading.keyNumbers[row.Key] = testPairingNumber
		}
	}
	return reading
}

func testPairingRow(groupId string, peerId string, actionId string) *SidecarStoragePairingRow {
	return &SidecarStoragePairingRow{Key: groupId + "/" + peerId, GroupId: groupId, DeviceName: "the " + peerId, ActionId: actionId, peerId: peerId}
}

type testPairingPage struct {
	*SidecarStoragePairingViewController
	source *testPairingSource
	member *testShownMember
	app    *sidecarTestApp[SidecarStoragePairingSnapshot]
	rows   sidecarTestHolder[SidecarStoragePairingRow]
}

func (self *testPairingPage) StoragePairingViewChanged() {
	self.app.changed()
}

func (self *testPairingPage) settled() *SidecarStoragePairingSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

func testPairingPageShown(t *testing.T, test func(t *testing.T, page *testPairingPage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testPairingPage{
			source: &testPairingSource{value: testPairingReading(), result: &SidecarResult{Ok: true}},
			member: &testShownMember{},
		}
		page.SidecarStoragePairingViewController = newSidecarStoragePairingViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings(), defaultSidecarListSettings())
		page.app = &sidecarTestApp[SidecarStoragePairingSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarStoragePairingSnapshot) int64 { return snapshot.Version },
			apply: func(snapshot *SidecarStoragePairingSnapshot) {
				page.rows.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
			},
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

// From an open window to a pairing: the number shows as it comes, and is
// confirmed once, for the number that was shown.
func TestSidecarStoragePairingPairs(t *testing.T) {
	testPairingPageShown(t, func(t *testing.T, page *testPairingPage) {
		connect.AssertEqual(t, page.app.read().Read.State, SidecarReadEmpty)
		candidate := testPairingRow(SidecarPairingGroupCandidate, "laptop", SidecarPairingActionOffer)
		page.source.set(func() {
			page.source.then = func() {
				page.source.value = testPairingReading(candidate)
				page.source.value.openUntilMillis = time.Now().Add(time.Hour).UnixMilli()
			}
		})
		page.OpenPairing()
		page.OpenPairing()
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Opening, true)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		snapshot := page.app.read()
		connect.AssertEqual(t, snapshot.Open, true)
		connect.AssertEqual(t, snapshot.Opening, false)
		connect.AssertEqual(t, len(page.rows.rows), 1)

		// nothing but what a row offers is done to it
		page.Unpair(candidate.Key)
		page.Compare(candidate.Key)
		page.source.set(func() {
			page.source.then = func() {
				page.source.value = testPairingReading(testPairingRow(SidecarPairingGroupWaiting, "laptop", SidecarPairingActionCompare))
				page.source.value.openUntilMillis = time.Now().Add(time.Hour).UnixMilli()
			}
		})
		page.Offer(candidate.Key)
		page.Offer(candidate.Key)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		number := page.app.read().Number
		connect.AssertEqual(t, number.NumberText, testPairingNumber)
		connect.AssertEqual(t, number.DeviceName, "the laptop")

		page.source.set(func() {
			page.source.then = func() {
				page.source.value = testPairingReading(testPairingRow(SidecarPairingGroupPaired, "laptop", SidecarPairingActionUnpair))
			}
		})
		page.Confirm(number.Version+1, true)
		page.Confirm(number.Version, true)
		page.Confirm(number.Version, true)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Number == nil, true)
		connect.AssertEqual(t, page.rows.rows[0].GroupId, SidecarPairingGroupPaired)
		page.Unpair(page.rows.rows[0].Key)
		page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"open", "offer laptop", "confirm waiting/laptop true", "unpair laptop"})
	})
}

// A number that is not the one shown any more is confirmed by no one.
func TestSidecarStoragePairingNumberMoves(t *testing.T) {
	testPairingPageShown(t, func(t *testing.T, page *testPairingPage) {
		row := testPairingRow(SidecarPairingGroupWaiting, "laptop", SidecarPairingActionCompare)
		page.source.show(testPairingReading(row), nil)
		// it is not shown to someone who did not ask for it
		connect.AssertEqual(t, page.settled().Number == nil, true)
		page.Compare(row.Key)
		version := page.settled().Number.Version

		moved := testPairingReading(testPairingRow(SidecarPairingGroupWaiting, "laptop", SidecarPairingActionCompare))
		moved.keyNumbers[row.Key] = strings.Replace(testPairingNumber, "1", "2", 1)
		page.source.set(func() { page.source.value = moved })
		page.Confirm(version, true)
		connect.AssertEqual(t, page.settled().Number == nil, true)
		connect.AssertEqual(t, len(page.source.acts), 0)

		page.Compare(row.Key)
		connect.AssertEqual(t, page.settled().Number.Version, version+1)
		page.Confirm(version, true)
		page.CloseNumber()
		page.Confirm(version+1, true)
		connect.AssertEqual(t, page.settled().Number == nil, true)
		connect.AssertEqual(t, len(page.source.acts), 0)

		// the number does not outlive the page
		page.Compare(row.Key)
		connect.AssertEqual(t, page.settled().Number != nil, true)
		page.Stop()
		connect.AssertEqual(t, page.GetSnapshot().Number == nil, true)
	})
}

// The window ends by itself, with no word from the storage.
func TestSidecarStoragePairingWindowEnds(t *testing.T) {
	testPairingPageShown(t, func(t *testing.T, page *testPairingPage) {
		reading := testPairingReading()
		reading.openUntilMillis = time.Now().Add(time.Minute).UnixMilli()
		page.source.show(reading, nil)
		time.Sleep(time.Second)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Open, true)
		time.Sleep(time.Minute)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Open, false)
	})
}

func TestSidecarStoragePairingRefusals(t *testing.T) {
	testPairingPageShown(t, func(t *testing.T, page *testPairingPage) {
		row := testPairingRow(SidecarPairingGroupPaired, "laptop", SidecarPairingActionUnpair)
		page.source.show(testPairingReading(row), nil)
		page.settled()
		page.source.set(func() {
			page.source.result = &SidecarResult{Code: "STORAGE_PAIR_OFFLINE", Message: "the laptop is away"}
		})
		page.Unpair(row.Key)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarStorageNoticeRefused)
		connect.AssertEqual(t, snapshot.NoticeText, "the laptop is away")
		connect.AssertEqual(t, len(page.rows.rows), 1)
		page.DismissNotice()
		connect.AssertEqual(t, page.settled().NoticeId, "")

		page.source.set(func() { page.source.result, page.source.actErr = nil, errors.New("no answer") })
		page.Unpair(row.Key)
		connect.AssertEqual(t, page.settled().NoticeId, SidecarStorageNoticeCheck)

		// with an old answer the rows stay, and nothing is done to them
		page.source.show(testPairingReading(row), errors.New("no answer"))
		connect.AssertEqual(t, page.settled().Read.Stale, SidecarStaleRefreshFailed)
		connect.AssertEqual(t, len(page.rows.rows), 1)
		page.Unpair(row.Key)
		page.OpenPairing()
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 2)
	})
}

// With a store indexer the page says why there are none, and once the person
// left it shows nothing.
func TestSidecarStoragePairingElsewhere(t *testing.T) {
	testPairingPageShown(t, func(t *testing.T, page *testPairingPage) {
		page.source.show(&sidecarPairingReading{reasonId: SidecarPairingReasonIndexer}, nil)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.CanPair, false)
		connect.AssertEqual(t, snapshot.ReasonId, SidecarPairingReasonIndexer)
		page.OpenPairing()
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		row := testPairingRow(SidecarPairingGroupPaired, "laptop", SidecarPairingActionUnpair)
		page.source.show(testPairingReading(row), nil)
		page.settled()
		page.member.left.Store(true)
		page.Unpair(row.Key)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, len(page.rows.rows), 0)
		connect.AssertEqual(t, len(page.source.acts), 0)
	})
}

// The number is whole or not shown.
func TestSidecarPairingNumberText(t *testing.T) {
	connect.AssertEqual(t, sidecarPairingNumberText(strings.ReplaceAll(testPairingNumber, "\n", " ")), testPairingNumber)
	for _, number := range []string{"", "11111", strings.Repeat("1", 59), strings.Repeat("1", 61), strings.Repeat("a", 60)} {
		connect.AssertEqual(t, sidecarPairingNumberText(number), "")
	}
}

// 5,000 devices are given a window at a time, and a change of one as one row.
func TestSidecarStoragePairingViewPerf(t *testing.T) {
	testPairingPageShown(t, func(t *testing.T, page *testPairingPage) {
		reading := func(name string) *sidecarPairingReading {
			rows := make([]*SidecarStoragePairingRow, 5000)
			for i := range rows {
				rows[i] = testPairingRow(SidecarPairingGroupPaired, fmt.Sprintf("device %04d", i), SidecarPairingActionUnpair)
			}
			rows[3].DeviceName = name
			return testPairingReading(rows...)
		}
		page.source.show(reading("one"), nil)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.List.TotalCount, 5000)
		testWindowGrown(func() int { return len(page.rows.rows) }, func() {
			page.source.show(reading("one"), nil)
			page.settled()
		})
		connect.AssertEqual(t, len(page.rows.rows), defaultSidecarListSettings().RowLimit)
		added := page.rows.addedRowCount
		page.source.show(reading("two"), nil)
		page.settled()
		connect.AssertEqual(t, page.rows.addedRowCount-added, 1)
		connect.AssertEqual(t, page.rows.rows[3].DeviceName, "two")
	})
}
