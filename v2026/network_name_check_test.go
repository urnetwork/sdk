//go:build !ios_extension

package sdk

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
)

// The create network form's name check, one rule for every app (owner
// 2026-12-08: "Fix now, through the SDK"). Each app ran its own copy over the
// latest-wins NetworkCheck queue, and they disagreed: Android held Continue
// disabled while it re-ran a failed check, the desktop apps never timed a
// check out, and the debounce and re-run spacing differed on every app.
//
// The timers are a manual clock and the online check a fake: each test fires
// the timers and answers the checks itself, so nothing waits on real time.

// testingNameCheckTimers is the check's afterFunc: it records each timer, and
// the test fires the live one.
type testingNameCheckTimers struct {
	stateLock sync.Mutex
	timers    []*testingNameCheckTimer
}

type testingNameCheckTimer struct {
	timeout   time.Duration
	action    func()
	cancelled bool
	fired     bool
}

func (self *testingNameCheckTimers) afterFunc(timeout time.Duration, action func()) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	timer := &testingNameCheckTimer{
		timeout: timeout,
		action:  action,
	}
	self.timers = append(self.timers, timer)
	return func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		timer.cancelled = true
	}
}

// the timeouts of the timers neither fired nor cancelled
func (self *testingNameCheckTimers) live() []time.Duration {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	timeouts := []time.Duration{}
	for _, timer := range self.timers {
		if !timer.cancelled && !timer.fired {
			timeouts = append(timeouts, timer.timeout)
		}
	}
	return timeouts
}

// fires the one live timer, which must have the timeout
func (self *testingNameCheckTimers) fire(t *testing.T, timeout time.Duration) {
	t.Helper()
	var live *testingNameCheckTimer
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		for _, timer := range self.timers {
			if timer.cancelled || timer.fired {
				continue
			}
			if live != nil {
				t.Fatalf("more than one live timer")
			}
			live = timer
		}
		if live != nil {
			live.fired = true
		}
	}()
	if live == nil {
		t.Fatalf("no live timer to fire (want %s)", timeout)
	}
	if live.timeout != timeout {
		t.Fatalf("the live timer is %s, want %s", live.timeout, timeout)
	}
	live.action()
}

// testingNameChecks is the online check: the test answers each one.
type testingNameChecks struct {
	stateLock sync.Mutex
	pending   []testingNameCheckRequest
	names     []string
}

type testingNameCheckRequest struct {
	networkName string
	done        func(available bool, ok bool)
}

func (self *testingNameChecks) check(networkName string, done func(available bool, ok bool)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pending = append(self.pending, testingNameCheckRequest{
		networkName: networkName,
		done:        done,
	})
	self.names = append(self.names, networkName)
}

// the names of every check asked for so far
func (self *testingNameChecks) asked() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.names)
}

// answers the oldest check still unanswered
func (self *testingNameChecks) answer(t *testing.T, available bool, ok bool) {
	t.Helper()
	var request testingNameCheckRequest
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if len(self.pending) == 0 {
			t.Fatalf("no check to answer")
		}
		request = self.pending[0]
		self.pending = self.pending[1:]
	}()
	request.done(available, ok)
}

func newTestingNameCheck(t *testing.T) (*networkNameCheck, *testingNameCheckTimers, *testingNameChecks) {
	timers := &testingNameCheckTimers{}
	checks := &testingNameChecks{}
	settings := defaultNetworkNameCheckSettings()
	settings.afterFunc = timers.afterFunc
	nameCheck := newNetworkNameCheck(context.Background(), settings, checks.check)
	t.Cleanup(nameCheck.close)
	return nameCheck, timers, checks
}

func testingExpectNameCheck(t *testing.T, nameCheck *networkNameCheck, state string, allowsCreate bool) {
	t.Helper()
	snapshot := nameCheck.getSnapshot()
	if snapshot.State != state || snapshot.AllowsCreate != allowsCreate {
		t.Fatalf("name check %q allows create %t, want %q allows create %t", snapshot.State, snapshot.AllowsCreate, state, allowsCreate)
	}
}

// The values most apps already shared: a 250 ms debounce, 3 re-runs of a
// failed check 3 s apart, a 15 s timeout, and 6 characters at least.
func TestNetworkNameCheckDefaultSettings(t *testing.T) {
	settings := defaultNetworkNameCheckSettings()
	if settings.debounceTimeout != 250*time.Millisecond {
		t.Errorf("debounce %s, want 250ms", settings.debounceTimeout)
	}
	if settings.retryCount != 3 || settings.retryTimeout != 3*time.Second {
		t.Errorf("%d re-runs %s apart, want 3 re-runs 3s apart", settings.retryCount, settings.retryTimeout)
	}
	if settings.checkTimeout != 15*time.Second {
		t.Errorf("check timeout %s, want 15s", settings.checkTimeout)
	}
	if settings.minNameLength != 6 {
		t.Errorf("min name length %d, want 6", settings.minNameLength)
	}
}

// A check that errored is no verdict on the name: it allows create (network
// create checks the name again), and is not shown as a taken name.
func TestNetworkNameCheckFailedCheckAllowsCreate(t *testing.T) {
	nameCheck, timers, checks := newTestingNameCheck(t)

	nameCheck.setNetworkName("mynetwork")
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateChecking, false)
	timers.fire(t, 250*time.Millisecond)
	if asked := checks.asked(); !slices.Equal(asked, []string{"mynetwork"}) {
		t.Fatalf("checks %v, want [mynetwork]", asked)
	}
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateChecking, false)

	checks.answer(t, false, false)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateFailed, true)
}

// Android showed checking while it re-ran a failed check, which disabled
// Continue for up to 45 s. A re-run keeps the state failed, so create stays
// allowed while it runs, and its answer then applies.
func TestNetworkNameCheckRetryKeepsCreateAllowed(t *testing.T) {
	nameCheck, timers, checks := newTestingNameCheck(t)

	nameCheck.setNetworkName("mynetwork")
	timers.fire(t, 250*time.Millisecond)
	checks.answer(t, false, false)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateFailed, true)

	timers.fire(t, 3*time.Second)
	if asked := checks.asked(); !slices.Equal(asked, []string{"mynetwork", "mynetwork"}) {
		t.Fatalf("checks %v, want the name re-checked", asked)
	}
	// the re-run is in flight
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateFailed, true)

	checks.answer(t, true, true)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateAvailable, true)
	if live := timers.live(); len(live) != 0 {
		t.Fatalf("timers %v live after an answer, want none", live)
	}
}

// A failed check is re-run 3 times, 3 s apart, and then left failed.
func TestNetworkNameCheckRetriesAreBounded(t *testing.T) {
	nameCheck, timers, checks := newTestingNameCheck(t)

	nameCheck.setNetworkName("mynetwork")
	timers.fire(t, 250*time.Millisecond)
	checks.answer(t, false, false)
	for range 3 {
		timers.fire(t, 3*time.Second)
		checks.answer(t, false, false)
	}
	if asked := checks.asked(); len(asked) != 4 {
		t.Fatalf("%d checks, want the first and 3 re-runs", len(asked))
	}
	if live := timers.live(); len(live) != 0 {
		t.Fatalf("timers %v live after the last re-run, want none", live)
	}
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateFailed, true)
}

// The desktop apps never timed a check out. A check with no answer after 15 s
// fails, is re-run, and its late answer does nothing.
func TestNetworkNameCheckTimeoutFails(t *testing.T) {
	nameCheck, timers, checks := newTestingNameCheck(t)

	nameCheck.setNetworkName("mynetwork")
	timers.fire(t, 250*time.Millisecond)
	timers.fire(t, 15*time.Second)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateFailed, true)
	if live := timers.live(); !slices.Equal(live, []time.Duration{3 * time.Second}) {
		t.Fatalf("timers %v live after the timeout, want the re-run's 3s", live)
	}

	// the timed out check answers late: taken, which must not apply
	checks.answer(t, false, true)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateFailed, true)
}

// A taken name blocks create, and is not re-run.
func TestNetworkNameCheckUnavailableBlocksCreate(t *testing.T) {
	nameCheck, timers, checks := newTestingNameCheck(t)

	nameCheck.setNetworkName("mynetwork")
	timers.fire(t, 250*time.Millisecond)
	checks.answer(t, false, true)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateUnavailable, false)
	if live := timers.live(); len(live) != 0 {
		t.Fatalf("timers %v live after a taken answer, want none", live)
	}
}

// An edit drops the check in flight and the pending re-run: an answer for the
// old name does nothing, and the new name is checked after its own debounce.
func TestNetworkNameCheckEditDropsTheEarlierCheck(t *testing.T) {
	nameCheck, timers, checks := newTestingNameCheck(t)

	nameCheck.setNetworkName("firstname")
	timers.fire(t, 250*time.Millisecond)
	checks.answer(t, false, false)
	// a re-run is pending; the edit cancels it
	nameCheck.setNetworkName("secondname")
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateChecking, false)
	if live := timers.live(); !slices.Equal(live, []time.Duration{250 * time.Millisecond}) {
		t.Fatalf("timers %v live after the edit, want only the debounce", live)
	}
	timers.fire(t, 250*time.Millisecond)

	nameCheck.setNetworkName("thirdname")
	// the answer for secondname arrives after the edit
	checks.answer(t, true, true)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateChecking, false)
	if snapshot := nameCheck.getSnapshot(); snapshot.NetworkName != "thirdname" {
		t.Fatalf("snapshot for %q, want thirdname", snapshot.NetworkName)
	}

	timers.fire(t, 250*time.Millisecond)
	checks.answer(t, true, true)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateAvailable, true)
	if asked := checks.asked(); !slices.Equal(asked, []string{"firstname", "secondname", "thirdname"}) {
		t.Fatalf("checks %v", asked)
	}
}

// Empty and too short names are judged without the server. The name is
// trimmed, and an edit that leaves the trimmed name unchanged keeps its check.
func TestNetworkNameCheckLocalStates(t *testing.T) {
	nameCheck, timers, checks := newTestingNameCheck(t)

	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateEmpty, false)
	nameCheck.setNetworkName("abc")
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateTooShort, false)
	nameCheck.setNetworkName("   ")
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateEmpty, false)
	if live := timers.live(); len(live) != 0 {
		t.Fatalf("timers %v live for a name not checked, want none", live)
	}

	nameCheck.setNetworkName("  mynetwork ")
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateChecking, false)
	timers.fire(t, 250*time.Millisecond)
	// the same name again, as a field reports a cursor move: no new check
	nameCheck.setNetworkName("mynetwork")
	if live := timers.live(); !slices.Equal(live, []time.Duration{15 * time.Second}) {
		t.Fatalf("timers %v live, want the check's timeout only", live)
	}
	checks.answer(t, true, true)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateAvailable, true)
	if snapshot := nameCheck.getSnapshot(); snapshot.NetworkName != "mynetwork" {
		t.Fatalf("snapshot for %q, want mynetwork", snapshot.NetworkName)
	}
	if asked := checks.asked(); !slices.Equal(asked, []string{"mynetwork"}) {
		t.Fatalf("checks %v, want [mynetwork]", asked)
	}
}

// No api is a failed check, so a form opened before the api is ready can
// still create, as with any other failed check.
func TestNetworkNameCheckNoApiFails(t *testing.T) {
	timers := &testingNameCheckTimers{}
	settings := defaultNetworkNameCheckSettings()
	settings.afterFunc = timers.afterFunc
	nameCheck := newNetworkNameCheck(context.Background(), settings, apiNetworkNameCheckFunc(nil))
	defer nameCheck.close()

	nameCheck.setNetworkName("mynetwork")
	timers.fire(t, 250*time.Millisecond)
	testingExpectNameCheck(t, nameCheck, NetworkNameCheckStateFailed, true)
}

// testingNameCheckListener records each snapshot the controller emits.
type testingNameCheckListener struct {
	snapshots chan *NetworkNameCheckSnapshot
}

func (self *testingNameCheckListener) NetworkNameCheckChanged(snapshot *NetworkNameCheckSnapshot) {
	self.snapshots <- snapshot
}

// waits for a snapshot in the state, or fails
func (self *testingNameCheckListener) until(t *testing.T, state string) *NetworkNameCheckSnapshot {
	t.Helper()
	for {
		select {
		case snapshot := <-self.snapshots:
			if snapshot.State == state {
				return snapshot
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("no snapshot in state %q", state)
			return nil
		}
	}
}

// The view controller the apps open draws the same check: its listener hears
// each change, and its snapshot is the latest state.
func TestNetworkNameValidationViewControllerNameCheck(t *testing.T) {
	timers := &testingNameCheckTimers{}
	checks := &testingNameChecks{}
	settings := defaultNetworkNameCheckSettings()
	settings.afterFunc = timers.afterFunc
	vc := newNetworkNameValidationViewControllerWithSettings(context.Background(), nil, settings, checks.check)
	defer vc.Close()

	listener := &testingNameCheckListener{
		snapshots: make(chan *NetworkNameCheckSnapshot, 64),
	}
	sub := vc.AddNetworkNameCheckListener(listener)
	defer sub.Close()

	vc.SetNetworkName("mynetwork")
	checking := listener.until(t, NetworkNameCheckStateChecking)
	if checking.NetworkName != "mynetwork" || checking.AllowsCreate {
		t.Fatalf("checking snapshot %+v", *checking)
	}
	timers.fire(t, 250*time.Millisecond)
	checks.answer(t, false, false)
	failed := listener.until(t, NetworkNameCheckStateFailed)
	if !failed.AllowsCreate {
		t.Fatalf("failed snapshot %+v does not allow create", *failed)
	}
	if snapshot := vc.GetNetworkNameCheck(); *snapshot != *failed {
		t.Fatalf("GetNetworkNameCheck %+v, want %+v", *snapshot, *failed)
	}

	// Close cancels the pending re-run, and later edits are ignored
	vc.Close()
	if live := timers.live(); len(live) != 0 {
		t.Fatalf("timers %v live after Close, want none", live)
	}
	vc.SetNetworkName("othername")
	if snapshot := vc.GetNetworkNameCheck(); *snapshot != *failed {
		t.Fatalf("GetNetworkNameCheck %+v after Close, want %+v", *snapshot, *failed)
	}
	if asked := checks.asked(); len(asked) != 1 {
		t.Fatalf("checks %v after Close, want the one before", asked)
	}
}
