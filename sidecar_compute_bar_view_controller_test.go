//go:build !ios_extension && !js

package sdk

// The compute balance bar: its widths, what it shows in each state, whose it is,
// and how seldom it asks.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

type testComputeBarSource struct {
	stateLock sync.Mutex
	left      bool
	reads     int
	delay     time.Duration
	answer    sidecarComputeBarAmounts
	err       error
	polled    func()
	moved     func(version int64)
}

func newTestComputeBarSource() *testComputeBarSource {
	return &testComputeBarSource{answer: sidecarComputeBarAmounts{
		version: 1, state: "active", startMillis: time.Date(2026, time.November, 27, 0, 0, 0, 0, time.UTC).UnixMilli(),
		usedNanoUsd: 3_100_000_000, setAsideNanoUsd: 4_320_000_000, availableNanoUsd: 12_400_000_000, updateMillis: 1_798_000_000_000,
	}}
}

func (self *testComputeBarSource) set(change func(source *testComputeBarSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testComputeBarSource) readCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.reads
}

func (self *testComputeBarSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testComputeBarSource) amounts(ctx context.Context) (*sidecarComputeBarAmounts, error) {
	self.stateLock.Lock()
	self.reads += 1
	delay := self.delay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.err != nil {
		return nil, self.err
	}
	answer := self.answer
	return &answer, nil
}

func (self *testComputeBarSource) listen(polled func(), moved func(version int64)) Sub {
	self.set(func(source *testComputeBarSource) { source.polled, source.moved = polled, moved })
	return newSub(func() {
		self.set(func(source *testComputeBarSource) { source.polled, source.moved = nil, nil })
	})
}

// The transfer balance was read, as it is every 30 seconds.
func (self *testComputeBarSource) poll() {
	self.stateLock.Lock()
	polled := self.polled
	self.stateLock.Unlock()
	if polled != nil {
		polled()
	}
	testComputeBarSettle()
}

func (self *testComputeBarSource) move(version int64) {
	self.stateLock.Lock()
	moved := self.moved
	self.stateLock.Unlock()
	moved(version)
}

type testComputeBarApp struct {
	changes atomic.Int64
}

func (self *testComputeBarApp) ComputeBarChanged() {
	self.changes.Add(1)
}

// Waits until the view has nothing left to do now. No time passes, since when it asks is what is tested.
func testComputeBarSettle() {
	synctest.Wait()
}

func openTestComputeBar(ctx context.Context, t *testing.T, source *testComputeBarSource) *SidecarComputeBarViewController {
	bar := newSidecarComputeBarViewController(ctx, source, defaultSidecarComputeBarSettings())
	t.Cleanup(bar.Close)
	bar.SetOn(true)
	bar.Start()
	return bar
}

// The three widths are the whole bar for any amounts, each part that is there can be seen, and more money is never the
// narrower part.
func TestSidecarComputeBarWidthsAddUp(t *testing.T) {
	const most = sidecarComputeBarMaxNanoUsd
	cases := [][3]int64{
		{0, 0, 1}, {1, 0, 0}, {1, 1, 1}, {1, 1, 1_000_000_000_000}, {most, 1, 1}, {most, most, most}, {most, 0, most}, {0, 1, most},
		{3_100_000_000, 4_320_000_000, 12_400_000_000}, {9_999, 1, 0}, {1, 9_998, 1},
		// what the smallest part is given comes from both others, or the larger one were the narrower
		{3_620, 724_477_173_815_577, 732_019_231_583_416},
	}
	seed := uint64(time.Now().UnixNano())
	random := rand.New(rand.NewPCG(seed, 1))
	for range 20_000 {
		parts := [3]int64{}
		for i := range parts {
			parts[i] = random.Int64N(most) >> random.IntN(63)
		}
		cases = append(cases, parts)
	}
	for _, parts := range cases {
		points := sidecarComputeBarShares(10_000, parts[0], parts[1], parts[2])
		whole := int64(0)
		if parts != ([3]int64{}) {
			whole = 10_000
		}
		if points[0]+points[1]+points[2] != whole {
			t.Fatalf("%v is %v wide (seed %d)", parts, points, seed)
		}
		for i := range parts {
			if (parts[i] == 0) != (points[i] == 0) || 0 < parts[i] && points[i] < 150 {
				t.Fatalf("part %d of %v is %v wide (seed %d)", i, parts, points, seed)
			}
			for j := range parts {
				if parts[i] < parts[j] && points[j] < points[i] {
					t.Fatalf("the order of %v in %v (seed %d)", parts, points, seed)
				}
			}
		}
	}
	connect.AssertEqual(t, sidecarComputeBarShares(10_000, 0, 0, 0), []int64{0, 0, 0})
	connect.AssertEqual(t, sidecarComputeBarShares(10_000, 1, 1, 2), []int64{2_500, 2_500, 5_000})
}

// The bar begins with the included storage: as wide as its worth beside the money within its bounds, all of the bar where
// there is no money, and none of it without a plan or from a service of before it.
func TestSidecarComputeBarBeginsWithTheIncludedStorage(t *testing.T) {
	const gb = int64(1_000_000_000)
	const usd = int64(1_000_000_000)
	const most = int64(sidecarComputeBarMaxNanoUsd)
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			name                      string
			held, included, month     int64
			used, setAside, available int64
			state                     string
			// storage used, storage left, used, set aside, available
			points []int64
		}{
			{name: "no plan", available: 5 * usd, state: SidecarReadContent, points: []int64{0, 0, 0, 0, 10_000}},
			{name: "no plan and no money", state: SidecarReadEmpty, points: []int64{0, 0, 0, 0, 0}},
			{name: "Pro at 0", included: 10 * gb, month: usd / 2, available: 5 * usd, state: SidecarReadContent, points: []int64{0, 1_200, 0, 0, 8_800}},
			{name: "Pro at 3.2 of 10 GB", held: 32 * gb / 10, included: 10 * gb, month: usd / 2, available: 5 * usd, state: SidecarReadContent, points: []int64{384, 816, 0, 0, 8_800}},
			{name: "Pro at 10 of 10 GB", held: 10 * gb, included: 10 * gb, month: usd / 2, available: 5 * usd, state: SidecarReadContent, points: []int64{1_200, 0, 0, 0, 8_800}},
			{name: "above it, which the balance pays", held: 12 * gb, included: 10 * gb, month: usd / 2, used: usd, setAside: usd, available: 2 * usd, state: SidecarReadContent, points: []int64{1_200, 0, 2_200, 2_200, 4_400}},
			{name: "a Team's pool", held: 15 * gb, included: 30 * gb, month: 3 * usd / 2, available: 9 * usd / 2, state: SidecarReadContent, points: []int64{1_250, 1_250, 0, 0, 7_500}},
			{name: "a large pool beside little money", held: gb, included: 1_000 * gb, month: 50 * usd, used: usd, state: SidecarReadContent, points: []int64{150, 4_850, 5_000, 0, 0}},
			{name: "no money at all", held: 32 * gb / 10, included: 10 * gb, month: usd / 2, state: SidecarReadContent, points: []int64{3_200, 6_800, 0, 0, 0}},
			{name: "nothing of either used", included: 10 * gb, month: usd / 2, state: SidecarReadContent, points: []int64{0, 10_000, 0, 0, 0}},
			{name: "suspended with nothing used", held: 10 * gb, included: 10 * gb, month: usd / 2, available: -usd, state: SidecarReadContent, points: []int64{10_000, 0, 0, 0, 0}},
			{name: "much money", held: 1, included: 10 * gb, month: usd / 2, used: 1, available: most, state: SidecarReadContent, points: []int64{150, 1_050, 150, 0, 8_650}},
			{name: "storage that costs nothing", held: 5 * gb, included: 10 * gb, available: 1, state: SidecarReadContent, points: []int64{600, 600, 0, 0, 8_800}},
			{name: "0 of 0", held: 5 * gb, month: 1, available: 1, state: SidecarReadContent, points: []int64{0, 0, 0, 0, 10_000}},
		} {
			source := newTestComputeBarSource()
			source.answer.usedNanoUsd, source.answer.setAsideNanoUsd, source.answer.availableNanoUsd = test.used, test.setAside, test.available
			source.answer.storageUsedByteCount, source.answer.storageIncludedByteCount, source.answer.storageMonthNanoUsd = test.held, test.included, test.month
			bar := openTestComputeBar(ownerCtx, t, source)
			testComputeBarSettle()
			snapshot := bar.GetSnapshot()
			points := []int64{snapshot.StorageUsedPoints, snapshot.StorageLeftPoints, snapshot.UsedPoints, snapshot.SetAsidePoints, snapshot.AvailablePoints}
			if snapshot.Read.State != test.state || snapshot.StorageShown != (0 < test.included) || !slices.Equal(points, test.points) {
				t.Errorf("%s: %s, storage shown %t, %v wide, want %v", test.name, snapshot.Read.State, snapshot.StorageShown, points, test.points)
			}
			bytes := []int64{test.held, test.included}
			if test.included == 0 {
				bytes = []int64{0, 0}
			}
			connect.AssertEqual(t, []int64{snapshot.StorageUsedByteCount, snapshot.StorageIncludedByteCount}, bytes)
			// it is never money
			connect.AssertEqual(t, snapshot.TotalNanoUsd, test.used+test.setAside+max(0, test.available))
			bar.Close()
		}
	})

	// all five are the whole bar whatever the figures are, and each that is there can be seen
	seed := uint64(time.Now().UnixNano())
	random := rand.New(rand.NewPCG(seed, 2))
	figure := func(most int64) int64 {
		return random.Int64N(most) >> random.IntN(63)
	}
	for range 20_000 {
		amounts := &sidecarComputeBarAmounts{
			startMillis: 1, usedNanoUsd: figure(most), setAsideNanoUsd: figure(most), availableNanoUsd: figure(most) - figure(most),
			storageIncludedByteCount: figure(math.MaxInt64), storageUsedByteCount: figure(math.MaxInt64), storageMonthNanoUsd: figure(math.MaxInt64),
		}
		checked, err := amounts.checked()
		if err != nil {
			t.Fatalf("%+v: %v (seed %d)", amounts, err, seed)
		}
		storage, money := checked.points()
		whole := int64(0)
		for _, points := range slices.Concat(storage, money) {
			whole += points
			if points != 0 && points < 150 {
				t.Fatalf("%+v is %v and %v wide (seed %d)", amounts, storage, money, seed)
			}
		}
		empty := checked.storageIncludedByteCount == 0 && checked.usedNanoUsd == 0 && checked.setAsideNanoUsd == 0 && checked.availableNanoUsd <= 0
		hasMoney := 0 < checked.usedNanoUsd || 0 < checked.setAsideNanoUsd || 0 < checked.availableNanoUsd
		wide := storage[0] + storage[1]
		if whole != 10_000 && !empty || whole != 0 && empty ||
			(0 < checked.storageIncludedByteCount) != (0 < wide) || 0 < wide && hasMoney && (wide < 1_200 || 5_000 < wide) {
			t.Fatalf("%+v is %v and %v wide (seed %d)", amounts, storage, money, seed)
		}
	}
	for _, broken := range []sidecarComputeBarAmounts{
		{startMillis: 1, storageIncludedByteCount: -1}, {startMillis: 1, storageIncludedByteCount: 1, storageUsedByteCount: -1},
		{startMillis: 1, storageIncludedByteCount: 1, storageMonthNanoUsd: -1},
	} {
		if _, err := broken.checked(); err == nil {
			t.Errorf("%+v is an answer", broken)
		}
	}
}

// Included storage alone is no money: an account with no credit is asked about as seldom with it as without.
func TestSidecarComputeBarOfStorageAloneAsksSeldom(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeBarSource()
		source.answer = sidecarComputeBarAmounts{version: 1, startMillis: 1, storageIncludedByteCount: 10_000_000_000, storageMonthNanoUsd: 500_000_000}
		bar := openTestComputeBar(ownerCtx, t, source)
		testComputeBarSettle()
		connect.AssertEqual(t, bar.GetSnapshot().Read.State, SidecarReadContent)
		for range 19 {
			time.Sleep(30 * time.Second)
			source.poll()
		}
		connect.AssertEqual(t, source.readCount(), 1)
		time.Sleep(30 * time.Second)
		source.poll()
		connect.AssertEqual(t, source.readCount(), 2)
	})
}

// Whatever the amounts are, the parts of the snapshot are its total, with an available below 0 as none.
func TestSidecarComputeBarAmounts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		const most = int64(sidecarComputeBarMaxNanoUsd)
		for _, test := range []struct {
			used, setAside, available int64
			total                     int64
			state                     string
			points                    []int64
		}{
			{state: SidecarReadEmpty, points: []int64{0, 0, 0}},
			{used: 5_000_000_000, total: 5_000_000_000, state: SidecarReadContent, points: []int64{10_000, 0, 0}},
			{available: 1, total: 1, state: SidecarReadContent, points: []int64{0, 0, 10_000}},
			// suspended: what it ran under is written and not drawn
			{used: 6_200_000_000, available: -1_200_000_000, total: 6_200_000_000, state: SidecarReadContent, points: []int64{10_000, 0, 0}},
			{available: -1, state: SidecarReadContent, points: []int64{0, 0, 0}},
			{used: 1_000_000_000, setAside: 1_000_000_000, available: 2_000_000_000, total: 4_000_000_000, state: SidecarReadContent, points: []int64{2_500, 2_500, 5_000}},
			{used: most, setAside: most, available: most, total: 3 * most, state: SidecarReadContent, points: []int64{3_334, 3_333, 3_333}},
		} {
			source := newTestComputeBarSource()
			source.answer.usedNanoUsd, source.answer.setAsideNanoUsd, source.answer.availableNanoUsd = test.used, test.setAside, test.available
			bar := openTestComputeBar(ownerCtx, t, source)
			testComputeBarSettle()
			snapshot := bar.GetSnapshot()
			connect.AssertEqual(t, snapshot.Shown, true)
			connect.AssertEqual(t, snapshot.Read.State, test.state)
			connect.AssertEqual(t, []int64{snapshot.UsedNanoUsd, snapshot.SetAsideNanoUsd, snapshot.AvailableNanoUsd, snapshot.TotalNanoUsd},
				[]int64{test.used, test.setAside, test.available, test.total})
			connect.AssertEqual(t, snapshot.UsedNanoUsd+snapshot.SetAsideNanoUsd+max(0, snapshot.AvailableNanoUsd), snapshot.TotalNanoUsd)
			connect.AssertEqual(t, []int64{snapshot.UsedPoints, snapshot.SetAsidePoints, snapshot.AvailablePoints}, test.points)
			bar.Close()
		}
		// past what three parts can hold they still add up, and a part below 0 is no answer
		source := newTestComputeBarSource()
		source.answer.usedNanoUsd, source.answer.setAsideNanoUsd, source.answer.availableNanoUsd = math.MaxInt64, math.MaxInt64, math.MaxInt64
		bar := openTestComputeBar(ownerCtx, t, source)
		testComputeBarSettle()
		snapshot := bar.GetSnapshot()
		connect.AssertEqual(t, snapshot.UsedNanoUsd+snapshot.SetAsideNanoUsd+snapshot.AvailableNanoUsd, snapshot.TotalNanoUsd)
		connect.AssertEqual(t, 0 < snapshot.TotalNanoUsd, true)
		source.set(func(source *testComputeBarSource) { source.answer.usedNanoUsd = -1 })
		bar.Refresh()
		testComputeBarSettle()
		connect.AssertEqual(t, bar.GetSnapshot().Read.Stale, SidecarStaleRefreshFailed)
		connect.AssertEqual(t, bar.GetSnapshot().UsedNanoUsd, snapshot.UsedNanoUsd)
	})
}

// Loading, failed and offline: no amount is ever made up, and what was read stays over a failure.
func TestSidecarComputeBarStates(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeBarSource()
		source.delay = time.Second
		bar := openTestComputeBar(ownerCtx, t, source)
		snapshot := bar.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadLoading)
		connect.AssertEqual(t, []any{snapshot.Shown, snapshot.TotalNanoUsd, snapshot.PeriodStartDay, snapshot.Period}, []any{true, int64(0), "", ""})
		time.Sleep(source.delay)
		testComputeBarSettle()
		connect.AssertEqual(t, bar.GetSnapshot().Read.State, SidecarReadContent)
		bar.Close()

		offline := &sidecarReadError{offline: true}
		source = newTestComputeBarSource()
		source.err = offline
		bar = openTestComputeBar(ownerCtx, t, source)
		testComputeBarSettle()
		snapshot = bar.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Shown, snapshot.Read.State, snapshot.Read.Stale, snapshot.Read.CanRetry}, []any{true, SidecarReadFailed, SidecarStaleOffline, true})

		source.set(func(source *testComputeBarSource) { source.err = nil })
		bar.Refresh()
		testComputeBarSettle()
		held := bar.GetSnapshot()
		connect.AssertEqual(t, held.Read.State, SidecarReadContent)
		for _, test := range []struct {
			err   error
			stale string
		}{
			{err: offline, stale: SidecarStaleOffline},
			{err: errors.New("503"), stale: SidecarStaleRefreshFailed},
			// it had a balance, so a service that has none for a moment takes nothing away
			{err: errSidecarComputeBarNone, stale: SidecarStaleRefreshFailed},
		} {
			source.set(func(source *testComputeBarSource) { source.err = test.err })
			bar.Refresh()
			testComputeBarSettle()
			snapshot = bar.GetSnapshot()
			connect.AssertEqual(t, []any{snapshot.Shown, snapshot.Read.State, snapshot.Read.Stale}, []any{true, SidecarReadContent, test.stale})
			connect.AssertEqual(t, []int64{snapshot.UsedNanoUsd, snapshot.AvailableNanoUsd, snapshot.UsedPoints}, []int64{held.UsedNanoUsd, held.AvailableNanoUsd, held.UsedPoints})
		}
	})
}

// No bar where the service has no compute, or the person's role may not see it; and it is there once that changes.
func TestSidecarComputeBarIsNotShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			err  error
			wait time.Duration
		}{
			{err: errSidecarComputeBarNone, wait: time.Minute},
			{err: errSidecarComputeBarNotAllowed, wait: 10 * time.Minute},
		} {
			source := newTestComputeBarSource()
			source.err = test.err
			bar := openTestComputeBar(ownerCtx, t, source)
			testComputeBarSettle()
			snapshot := bar.GetSnapshot()
			connect.AssertEqual(t, []any{snapshot.Shown, snapshot.TotalNanoUsd, snapshot.UsedPoints}, []any{false, int64(0), int64(0)})
			source.set(func(source *testComputeBarSource) { source.err = nil })
			source.poll()
			connect.AssertEqual(t, bar.GetSnapshot().Shown, false)
			time.Sleep(test.wait)
			source.poll()
			connect.AssertEqual(t, bar.GetSnapshot().Shown, true)
			// a role that may not see it any more takes away what it saw
			source.set(func(source *testComputeBarSource) { source.err = errSidecarComputeBarNotAllowed })
			bar.Refresh()
			testComputeBarSettle()
			snapshot = bar.GetSnapshot()
			connect.AssertEqual(t, []any{snapshot.Shown, snapshot.AvailableNanoUsd, snapshot.State}, []any{false, int64(0), ""})
			bar.Close()
		}
	})
}

// The bar is there only while the app says so, which it doesn't at first: off, nothing is shown and nothing is asked,
// whatever would make it read, and it comes and goes at once.
func TestSidecarComputeBarIsOnlyThereWhileOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeBarSource()
		source.answer.storageIncludedByteCount, source.answer.storageMonthNanoUsd = 10_000_000_000, 500_000_000
		bar := newSidecarComputeBarViewController(ownerCtx, source, defaultSidecarComputeBarSettings())
		defer bar.Close()
		app := &testComputeBarApp{}
		sub := bar.AddListener(app)
		defer sub.Close()
		off := func() {
			t.Helper()
			snapshot := bar.GetSnapshot()
			connect.AssertEqual(t, *snapshot, SidecarComputeBarSnapshot{Version: snapshot.Version, Read: &SidecarReadState{State: SidecarReadUnavailable, Stale: SidecarStaleNone}})
		}
		// everything that makes a bar read
		tries := func(reads int) {
			t.Helper()
			for range 3 {
				time.Sleep(11 * time.Minute)
				source.poll()
				source.move(0)
				source.move(99)
				bar.Refresh()
				testComputeBarSettle()
				time.Sleep(time.Minute)
			}
			connect.AssertEqual(t, source.readCount(), reads)
		}
		off()
		bar.Refresh()
		bar.Start()
		bar.SetOn(false)
		testComputeBarSettle()
		off()
		tries(0)
		connect.AssertEqual(t, app.changes.Load(), int64(0))

		// on while it runs: loading, then what it read, at once
		source.set(func(source *testComputeBarSource) { source.delay = time.Second })
		bar.SetOn(true)
		connect.AssertEqual(t, []any{bar.GetSnapshot().Shown, bar.GetSnapshot().Read.State}, []any{true, SidecarReadLoading})
		testComputeBarSettle()
		time.Sleep(time.Second)
		testComputeBarSettle()
		snapshot := bar.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Shown, snapshot.Read.State, snapshot.StorageShown, snapshot.AvailableNanoUsd}, []any{true, SidecarReadContent, true, int64(12_400_000_000)})
		// said again, it is no change
		bar.SetOn(true)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 1)
		connect.AssertEqual(t, bar.GetSnapshot().Version, snapshot.Version)

		// off while it is drawn, with a read on its way and another that waits: the call has not returned before it is gone
		changes := app.changes.Load()
		bar.Refresh()
		testComputeBarSettle()
		source.move(2)
		connect.AssertEqual(t, source.readCount(), 2)
		bar.SetOn(false)
		off()
		time.Sleep(time.Minute)
		testComputeBarSettle()
		off()
		connect.AssertEqual(t, changes < app.changes.Load(), true)
		tries(2)
		off()

		// off and on in one breath reads anew, and shows nothing of before
		bar.SetOn(true)
		testComputeBarSettle()
		time.Sleep(time.Second)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 3)
		bar.SetOn(false)
		bar.SetOn(true)
		testComputeBarSettle()
		connect.AssertEqual(t, bar.GetSnapshot().Read.State, SidecarReadLoading)
		time.Sleep(time.Second)
		testComputeBarSettle()
		connect.AssertEqual(t, bar.GetSnapshot().Read.State, SidecarReadContent)
		connect.AssertEqual(t, source.readCount(), 4)

		// on while the app is behind: it reads as it is in front again
		bar.Stop()
		bar.SetOn(false)
		bar.SetOn(true)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 4)
		bar.Start()
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 5)
	})
}

// The app turns it on where the shell is open, and each kind of preview is not that.
func TestSidecarComputeBarFollowsTheShell(t *testing.T) {
	for name, test := range map[string]struct {
		gate sidecarShellGate
		on   bool
	}{
		"signed out, a guest, or not open":              {},
		"may ask, waits, or is paused":                  {gate: sidecarShellGate{testChannel: true, beta: SidecarShellBetaOffered}},
		"admitted before the server opens":              {gate: sidecarShellGate{testChannel: true, beta: SidecarShellBetaMember}},
		"not in, on an open server":                     {gate: sidecarShellGate{testChannel: true, available: true}},
		"the developer switch in a build that has none": {gate: sidecarShellGate{developer: true}},
		"admitted":             {gate: sidecarShellGate{testChannel: true, beta: SidecarShellBetaMember, available: true}, on: true},
		"open to everybody":    {gate: sidecarShellGate{available: true}, on: true},
		"the developer switch": {gate: sidecarShellGate{developerAllowed: true, developer: true}, on: true},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestComputeBarSource()
			bar := newSidecarComputeBarViewController(ownerCtx, source, defaultSidecarComputeBarSettings())
			defer bar.Close()
			bar.Start()
			bar.SetOn(test.gate.open())
			testComputeBarSettle()
			reads := 0
			if test.on {
				reads = 1
			}
			if bar.GetSnapshot().Shown != test.on || source.readCount() != reads {
				t.Errorf("%s: shown %t after %d reads", name, bar.GetSnapshot().Shown, source.readCount())
			}
		})
	}
}

// A period that begins today, and a renewal while the bar is shown.
func TestSidecarComputeBarPeriod(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeBarSource()
		bar := openTestComputeBar(ownerCtx, t, source)
		testComputeBarSettle()
		snapshot := bar.GetSnapshot()
		connect.AssertEqual(t, []string{snapshot.Period, snapshot.PeriodStartDay}, []string{SidecarComputeBarPeriodRecent, "2026-11-27"})
		// the plan renewed: used starts again at 0 and the month's credit is there
		source.set(func(source *testComputeBarSource) {
			source.answer.version, source.answer.plan = 2, true
			source.answer.startMillis = time.Date(2026, time.December, 26, 0, 0, 0, 0, time.UTC).UnixMilli()
			source.answer.usedNanoUsd, source.answer.availableNanoUsd = 0, 27_400_000_000
		})
		time.Sleep(time.Minute)
		source.poll()
		snapshot = bar.GetSnapshot()
		connect.AssertEqual(t, []string{snapshot.Period, snapshot.PeriodStartDay}, []string{SidecarComputeBarPeriodPlan, "2026-12-26"})
		connect.AssertEqual(t, []int64{snapshot.UsedNanoUsd, snapshot.UsedPoints, snapshot.TotalNanoUsd}, []int64{0, 0, 31_720_000_000})
		connect.AssertEqual(t, snapshot.SetAsidePoints+snapshot.AvailablePoints, int64(10_000))
	})
}

// It asks with the transfer balance once a minute, seldom for an account with no credit, soon after a failure, and once
// for all that moved the balance meanwhile. Many bars are one controller, and one read.
func TestSidecarComputeBarAsksSeldom(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeBarSource()
		bar := newSidecarComputeBarViewController(ownerCtx, source, defaultSidecarComputeBarSettings())
		t.Cleanup(bar.Close)
		// all listen before anything changes, so that each hears all of it
		apps := []*testComputeBarApp{{}, {}, {}}
		for _, app := range apps {
			sub := bar.AddListener(app)
			defer sub.Close()
		}
		bar.SetOn(true)
		for range apps {
			bar.Start()
		}
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 1)
		// that it is on and the first answer, told together or one after the other
		time.Sleep(time.Second)
		testComputeBarSettle()
		told := []int64{}
		for i, app := range apps {
			told = append(told, app.changes.Load())
			if told[i] < 1 || 2 < told[i] {
				t.Errorf("app %d heard %d changes as the bar opened", i, told[i])
			}
		}
		for range 20 {
			time.Sleep(30 * time.Second)
			source.poll()
		}
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 11)
		// an answer that is the same wakes no bar
		for i, app := range apps {
			connect.AssertEqual(t, app.changes.Load(), told[i])
		}

		source.set(func(source *testComputeBarSource) {
			source.answer.version, source.answer.usedNanoUsd = 2, 3_200_000_000
		})
		// another page read this version
		source.move(1)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 11)
		for range 5 {
			source.move(2)
			source.move(0)
			time.Sleep(time.Second)
		}
		time.Sleep(10 * time.Second)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 12)
		connect.AssertEqual(t, bar.GetSnapshot().UsedNanoUsd, int64(3_200_000_000))

		source.set(func(source *testComputeBarSource) { source.err = &sidecarReadError{offline: true} })
		time.Sleep(time.Minute)
		source.poll()
		source.set(func(source *testComputeBarSource) {
			source.err = nil
			source.answer.usedNanoUsd, source.answer.setAsideNanoUsd, source.answer.availableNanoUsd = 0, 0, 0
		})
		time.Sleep(10 * time.Second)
		source.poll()
		connect.AssertEqual(t, source.readCount(), 14)
		connect.AssertEqual(t, bar.GetSnapshot().Read.State, SidecarReadEmpty)
		for range 18 {
			time.Sleep(30 * time.Second)
			source.poll()
		}
		connect.AssertEqual(t, source.readCount(), 14)
		// but at once when credit is added
		source.move(3)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 15)

		// a hidden app asks for nothing, and reads as it is back
		bar.Stop()
		testComputeBarSettle()
		time.Sleep(time.Hour)
		source.poll()
		connect.AssertEqual(t, source.readCount(), 15)
		bar.Start()
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 16)
	})
}

// A Sidecar that is attached tells of its own acts, until another takes its place or none does.
func TestSidecarComputeBarAttachedSidecar(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeBarSource()
		bar := openTestComputeBar(ownerCtx, t, source)
		testComputeBarSettle()
		compute := newSidecarCompute(&sidecarComputeArgs{})
		bar.attach(compute.listenMoved)
		testComputeBarSettle()
		time.Sleep(10 * time.Second)
		compute.beginChange()(false)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 1)
		compute.beginChange()(true)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 2)
		// it never makes the Sidecar read by itself
		connect.AssertEqual(t, compute.watch == nil, true)
		bar.attach(nil)
		testComputeBarSettle()
		time.Sleep(10 * time.Second)
		compute.beginChange()(true)
		testComputeBarSettle()
		connect.AssertEqual(t, source.readCount(), 2)
		connect.AssertEqual(t, len(compute.movedListeners.Get()), 0)
	})
}

// Another person's bar is empty and stays so.
func TestSidecarComputeBarLeavesWithThePerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeBarSource()
		bar := openTestComputeBar(ownerCtx, t, source)
		testComputeBarSettle()
		source.set(func(source *testComputeBarSource) { source.left = true })
		snapshot := bar.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Shown, snapshot.AvailableNanoUsd, snapshot.UsedPoints}, []any{false, int64(0), int64(0)})
		bar.Refresh()
		// nor does the app's own word on another person turn it on
		bar.SetOn(false)
		bar.SetOn(true)
		testComputeBarSettle()
		connect.AssertEqual(t, bar.GetSnapshot().Shown, false)
		connect.AssertEqual(t, source.readCount(), 1)
	})
}

const testComputeBarPeriod = `{"available_nano_usd":12400000000,"held_nano_usd":0,"balance_nano_usd":16720000000,"state":"active","version":7,` +
	`"update_time_ms":1798000000000,"period":{"start_time_ms":1797206400000,"plan":true,"used_nano_usd":3100000000,"set_aside_nano_usd":4320000000}}`

func readTestComputeBar(api *Api) (*sidecarComputeBarAmounts, error) {
	source := &sidecarComputeBarApiSource{sidecarComputePlansApiSource: newSidecarComputePlansApiSource(context.Background(), api)}
	return source.amounts(context.Background())
}

// Over the Api: one request of the balance with its period, with the person's own sign-in where the device has a token
// of its own beside it, and what each answer of the service means.
func TestSidecarComputeBarOverTheApi(t *testing.T) {
	service, api := newTestComputeApi(t)
	service.set("GET /compute/balance", 0, testComputeBarPeriod)
	personJwt := api.GetByJwt()
	clientJwt := credentialTestJwt(t, gojwt.MapClaims{"network_id": testComputeNetworkId, "user_id": credentialTestUserId, "client_id": connect.NewId().String()})
	func() {
		api.mutex.Lock()
		defer api.mutex.Unlock()
		api.byJwt, api.networkByJwt = clientJwt, personJwt
	}()
	amounts, err := readTestComputeBar(api)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, *amounts, sidecarComputeBarAmounts{
		version: 7, state: "active", plan: true, startMillis: 1_797_206_400_000, usedNanoUsd: 3_100_000_000, setAsideNanoUsd: 4_320_000_000,
		availableNanoUsd: 12_400_000_000, updateMillis: 1_798_000_000_000,
	})
	func() {
		service.stateLock.Lock()
		defer service.stateLock.Unlock()
		connect.AssertEqual(t, service.uris, []string{"/compute/balance?with=period"})
		connect.AssertEqual(t, service.byJwts, map[string]bool{"Bearer " + personJwt: true})
	}()

	// with the storage that the plan includes
	service.set("GET /compute/balance", 0, strings.TrimSuffix(testComputeBarPeriod, "}")+
		`,"storage":{"included_byte_count":10000000000,"held_byte_count":3200000000,"month_nano_usd":500000000}}`)
	amounts, err = readTestComputeBar(api)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []int64{amounts.storageUsedByteCount, amounts.storageIncludedByteCount, amounts.storageMonthNanoUsd, amounts.availableNanoUsd},
		[]int64{3_200_000_000, 10_000_000_000, 500_000_000, 12_400_000_000})

	for _, test := range []struct {
		status int
		body   string
		want   error
	}{
		{body: strings.TrimSuffix(testComputeBarPeriod, "}") + `,"storage":{"included_byte_count":10000000000}}`, want: errSidecarComputeAnswer},
		// a Member of a Team, whose answer has no period
		{body: `{"available_nano_usd":1,"state":"active","version":7}`, want: errSidecarComputeBarNotAllowed},
		{status: http.StatusForbidden, body: `{"code":"may_not_see"}`, want: errSidecarComputeBarNotAllowed},
		{status: http.StatusForbidden, body: `{"code":"credential_refused"}`, want: errSidecarComputeBarNotAllowed},
		// a service of before the bar, and those with no compute
		{status: http.StatusBadRequest, body: `{"code":"bad_request"}`, want: errSidecarComputeBarNone},
		{status: http.StatusServiceUnavailable, body: `{"code":"unavailable","retry_after_ms":60000}`, want: errSidecarComputeBarNone},
		{status: http.StatusNotImplemented, body: `{"code":"not_built"}`, want: errSidecarComputeBarNone},
		{status: http.StatusNotFound, body: `no such page`, want: errSidecarComputeBarNone},
		{body: `{"available_nano_usd":1,"period":{"start_time_ms":1797206400000}}`, want: errSidecarComputeAnswer},
		{body: `{"period":{"start_time_ms":1797206400000,"used_nano_usd":1,"set_aside_nano_usd":1}}`, want: errSidecarComputeAnswer},
	} {
		service.set("GET /compute/balance", test.status, test.body)
		if _, err := readTestComputeBar(api); !errors.Is(err, test.want) {
			t.Errorf("%d %s: %v, want %v", test.status, test.body, err, test.want)
		}
	}
	// an error of the service is a failure that can be tried again
	service.set("GET /compute/balance", http.StatusInternalServerError, "")
	_, err = readTestComputeBar(api)
	var readError *sidecarReadError
	if err == nil || errors.As(err, &readError) && readError.state != "" {
		t.Errorf("an error of the service: %v", err)
	}
}

// A guest has $0, and nothing is asked: the service takes no guest's question.
func TestSidecarComputeBarOfAGuest(t *testing.T) {
	service, api := newTestComputeApi(t)
	for _, claim := range []string{"guest_mode", "lag_guest"} {
		api.SetByJwt(credentialTestJwt(t, gojwt.MapClaims{"network_id": testComputeNetworkId, "user_id": credentialTestUserId, claim: true}))
		amounts, err := readTestComputeBar(api)
		connect.AssertEqual(t, err, nil)
		if amounts.usedNanoUsd != 0 || amounts.setAsideNanoUsd != 0 || amounts.availableNanoUsd != 0 || amounts.startMillis <= 0 {
			t.Errorf("%s: %+v", claim, amounts)
		}
	}
	service.stateLock.Lock()
	defer service.stateLock.Unlock()
	if slices.ContainsFunc(service.uris, func(uri string) bool { return strings.HasPrefix(uri, "/compute/") }) {
		t.Errorf("asked %q", service.uris)
	}
}

// The first of the days that are counted without a plan, over a month's and a year's end.
func TestSidecarComputeRecentStart(t *testing.T) {
	for now, want := range map[string]string{"2026-12-26T23:59:59+14:00": "2026-11-27", "2027-01-10T00:00:00Z": "2026-12-12", "2028-03-01T05:00:00Z": "2028-02-01"} {
		at, err := time.Parse(time.RFC3339, now)
		if err != nil {
			t.Fatal(err)
		}
		if start := sidecarComputeRecentStart(at).Format(time.RFC3339); start != want+"T00:00:00Z" {
			t.Errorf("%s: %s, want %s", now, start, want)
		}
	}
}

// The transfer balance and the compute routes of the Api tell the bar when to read, and only those.
func TestApiTellsOfTheBalances(t *testing.T) {
	service, api := newTestComputeApi(t)
	service.set("GET /subscription/balance", 0, `{}`)
	service.set("POST /compute/promo/redeem", 0, `{"credit_nano_usd":1,"expire_time_ms":1}`)
	service.set("GET /compute/balance", 0, testComputeBarPeriod)
	service.set("GET /compute/reserve", 0, `{"reserves":[]}`)
	told := []string{}
	sub := api.balanceNews.listen(func() { told = append(told, "transfer") }, func(version int64) { told = append(told, fmt.Sprintf("compute %d", version)) })
	ctx := context.Background()
	if _, err := api.subscriptionBalanceWithContext(ctx); err != nil {
		t.Fatal(err)
	}
	source := newSidecarComputeViewApiSource(ctx, api)
	if _, err := source.redeem(ctx, "A-CODE"); err != nil {
		t.Fatal(err)
	}
	if _, err := source.account(ctx); err != nil {
		t.Fatal(err)
	}
	// nothing is told of a request that failed, nor after the listener is gone
	service.set("GET /subscription/balance", http.StatusInternalServerError, "")
	api.subscriptionBalanceWithContext(ctx)
	sub.Close()
	service.set("GET /subscription/balance", 0, `{}`)
	api.subscriptionBalanceWithContext(ctx)
	connect.AssertEqual(t, told, []string{"transfer", "compute 0", "compute 7"})
}

// The person's bar is theirs alone: another sign-in on the same Api opens another.
func TestSidecarComputeBarReadsItsApi(t *testing.T) {
	service, api := newTestComputeApi(t)
	service.set("GET /compute/balance", 0, testComputeBarPeriod)
	bar := api.OpenSidecarComputeBarViewController()
	defer bar.Close()
	bar.SetOn(true)
	connect.AssertEqual(t, bar.GetSnapshot().Shown, true)
	_, other := newTestComputeApi(t)
	connect.AssertEqual(t, []bool{bar.ReadsApi(api), bar.ReadsApi(other), bar.ReadsApi(nil)}, []bool{true, false, false})
	api.SetByJwt(testComputeApiJwt(t, testComputeNetworkId, connect.NewId().String()))
	connect.AssertEqual(t, bar.ReadsApi(api), false)
	connect.AssertEqual(t, bar.GetSnapshot().Shown, false)
}
