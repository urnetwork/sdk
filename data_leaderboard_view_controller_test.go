//go:build !ios_extension

package sdk

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// Holds the Data tab's reads so the test answers each one.
type dataLeaderboardTestApi struct {
	stateLock sync.Mutex
	callbacks []GetLeaderboardCallback
}

func (self *dataLeaderboardTestApi) take(t *testing.T) GetLeaderboardCallback {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.callbacks) == 0 {
		t.Fatal("no read is out")
	}
	callback := self.callbacks[0]
	self.callbacks = self.callbacks[1:]
	return callback
}

func (self *dataLeaderboardTestApi) out() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.callbacks)
}

func newDataLeaderboardTest(t *testing.T) (*DataLeaderboardViewController, *dataLeaderboardTestApi) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	vc := newDataLeaderboardViewController(ctx, nil)
	t.Cleanup(vc.Close)
	testApi := &dataLeaderboardTestApi{}
	vc.leaderboardRequest = func(callback GetLeaderboardCallback) {
		testApi.stateLock.Lock()
		defer testApi.stateLock.Unlock()
		testApi.callbacks = append(testApi.callbacks, callback)
	}
	return vc, testApi
}

func dataLeaderboardResult(names ...string) *LeaderboardResult {
	earners := &LeaderboardEarnersList{exportedList: *newExportedList[*LeaderboardEarner]()}
	for _, name := range names {
		earners.addAll(&LeaderboardEarner{NetworkName: name, NetMiBCount: 1024, IsPublic: true})
	}
	return &LeaderboardResult{Earners: earners}
}

// The root cause on Android and Apple: a failed read of the Data tab left the
// list empty, which drew as an empty leaderboard with no failure and no Try
// again. A failed read with nothing shown is failed; a failed refresh keeps the
// rows shown.
func TestDataLeaderboardFailedReadIsNotAnEmptyList(t *testing.T) {
	vc, testApi := newDataLeaderboardTest(t)
	if vc.GetLoad() != DataLeaderboardLoadLoading {
		t.Fatalf("before the read: %s", vc.GetLoad())
	}

	vc.Start()
	// a read already out answers a second start or refresh
	vc.Start()
	vc.Refresh()
	if out := testApi.out(); out != 1 {
		t.Fatalf("reads out: %d", out)
	}
	testApi.take(t).Result(nil, errors.New("503 Service Unavailable"))
	if load := vc.GetLoad(); load != DataLeaderboardLoadFailed {
		t.Fatalf("a failed first read must be failed, not an empty list: %s", load)
	}

	// Try again shows loading while its read is out
	vc.Refresh()
	if load := vc.GetLoad(); load != DataLeaderboardLoadLoading || !vc.IsRefreshing() {
		t.Fatalf("Try again: %s refreshing %v", load, vc.IsRefreshing())
	}
	testApi.take(t).Result(dataLeaderboardResult("alpha", "beta"), nil)
	if load := vc.GetLoad(); load != DataLeaderboardLoadLoaded || vc.GetEarners().Len() != 2 || vc.IsRefreshing() {
		t.Fatalf("after the read: %s earners %d", load, vc.GetEarners().Len())
	}

	// a failed refresh keeps the rows shown
	vc.Refresh()
	testApi.take(t).Result(&LeaderboardResult{Error: &LeaderboardError{Message: "timeout"}}, nil)
	if load := vc.GetLoad(); load != DataLeaderboardLoadLoaded || vc.GetEarners().Len() != 2 {
		t.Fatalf("a failed refresh: %s earners %d", load, vc.GetEarners().Len())
	}

	// no earners is an empty leaderboard, not a failure
	vc.Refresh()
	testApi.take(t).Result(&LeaderboardResult{}, nil)
	if load := vc.GetLoad(); load != DataLeaderboardLoadLoaded || vc.GetEarners().Len() != 0 {
		t.Fatalf("an empty leaderboard: %s earners %d", load, vc.GetEarners().Len())
	}

	// Start does not read a loaded list again
	vc.Start()
	if out := testApi.out(); out != 0 {
		t.Fatalf("Start read a loaded list again: %d", out)
	}
}
