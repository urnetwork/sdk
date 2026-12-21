//go:build !ios_extension

// The tests of provider_status_view_controller_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of provider_status_view_controller_test.go
// builds there.
package sdk

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// A controller without its loop, on a clock that moves only by the returned
// advance function. Its polls go to the returned fake api and the returned
// listener counts its changes.
func newProviderStatusTestController(t *testing.T) (*ProviderStatusViewController, *providerStatusTestFetches, *providerStatusTestListener, func(time.Duration)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	clientId := mustParseTestId(t, providerStatusTestOwnClientId)
	vc := newProviderStatusViewControllerWithoutRun(ctx, nil, clientId)
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	vc.nowFunc = func() time.Time { return now }
	fetches := &providerStatusTestFetches{}
	vc.fetchFunc = fetches.fetch
	listener := &providerStatusTestListener{}
	vc.AddProviderStatusListener(listener)
	advance := func(d time.Duration) { now = now.Add(d) }
	return vc, fetches, listener, advance
}

// Nothing polls until Start; Start polls at once, then once per interval,
// never two at a time, and Refresh polls early.
func TestProviderStatusViewControllerPolls(t *testing.T) {
	vc, fetches, listener, advance := newProviderStatusTestController(t)

	if _, arm := vc.step(); arm || fetches.count() != 0 {
		t.Fatal("polled before Start")
	}
	vc.Start()
	if _, arm := vc.step(); arm || fetches.count() != 1 || !vc.GetIsLoading() {
		t.Fatalf("start: arm %t, %d fetches, loading %t", arm, fetches.count(), vc.GetIsLoading())
	}
	// in flight: no second poll, even once the next one is due
	advance(defaultProviderStatusPollInterval)
	if vc.step(); fetches.count() != 1 {
		t.Fatal("a second poll overlapped the first")
	}
	advance(-defaultProviderStatusPollInterval + 10*time.Second)

	fetches.callback(0).Result(newProviderStatusTestResult(t, ProviderStatusReasonReliabilityWarmingUp, 7), nil)
	if listener.changes.Load() != 1 || !vc.GetIsLoaded() || vc.GetIsLoading() || vc.GetLastFetchError() != "" {
		t.Fatalf("changes %d loaded %t loading %t err %q", listener.changes.Load(), vc.GetIsLoaded(), vc.GetIsLoading(), vc.GetLastFetchError())
	}
	status := vc.GetProviderStatus()
	if status == nil || status.ClientId.String() != providerStatusTestOwnClientId {
		t.Fatalf("status = %+v", status)
	}
	if vc.GetReason() != ProviderStatusReasonReliabilityWarmingUp || vc.GetReasonText() != "Building reliability." || vc.GetAdmission() == nil || !vc.GetTruncated() {
		t.Fatal("this device's reason, admission or truncation")
	}
	if vc.GetRankingNumbers().Len() != 3 || vc.GetProviderStatuses().Len() != 2 {
		t.Fatal("numbers or statuses")
	}
	if vc.GetAppearancesPerMinute().Len() != 60 || vc.GetAppearanceTotal() != 11 || vc.GetAppearanceMaxCount() != 7 || vc.GetAppearances().StartMinute != 29851140 {
		t.Fatalf("histogram total %d max %d", vc.GetAppearanceTotal(), vc.GetAppearanceMaxCount())
	}

	// the next poll is due one interval after the last one started
	delay, arm := vc.step()
	if !arm || delay != defaultProviderStatusPollInterval-10*time.Second || fetches.count() != 1 {
		t.Fatalf("delay %s arm %t", delay, arm)
	}
	advance(delay - time.Second)
	if vc.step(); fetches.count() != 1 {
		t.Fatal("polled before the interval")
	}
	advance(time.Second)
	if vc.step(); fetches.count() != 2 {
		t.Fatalf("%d fetches after an interval", fetches.count())
	}
	fetches.callback(1).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 9), nil)
	if vc.GetReason() != ProviderStatusReasonNone || vc.GetAppearanceMaxCount() != 9 || listener.changes.Load() != 2 {
		t.Fatal("the second poll was not published")
	}

	vc.Refresh()
	if vc.step(); fetches.count() != 3 {
		t.Fatal("Refresh did not poll early")
	}
}

// Stop pauses polling and drops the poll in flight; its late answer is
// ignored and the last snapshot stays published; Start polls again at once.
func TestProviderStatusViewControllerStop(t *testing.T) {
	vc, fetches, listener, advance := newProviderStatusTestController(t)
	vc.Start()
	vc.step()
	fetches.callback(0).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 3), nil)
	advance(defaultProviderStatusPollInterval)
	vc.step()
	if fetches.count() != 2 || !vc.GetIsLoading() {
		t.Fatal("no second poll in flight")
	}

	vc.Stop()
	changes := listener.changes.Load()
	if vc.GetIsLoading() || changes != 2 {
		t.Fatalf("loading %t changes %d", vc.GetIsLoading(), changes)
	}
	fetches.callback(1).Result(newProviderStatusTestResult(t, ProviderStatusReasonSlow, 1), nil)
	if vc.GetReason() != ProviderStatusReasonNone || listener.changes.Load() != changes {
		t.Fatal("a poll answered after Stop was published")
	}
	advance(10 * defaultProviderStatusPollInterval)
	if _, arm := vc.step(); arm || fetches.count() != 2 {
		t.Fatal("polled while stopped")
	}
	if vc.GetProviderStatus() == nil || vc.GetAppearanceTotal() != 7 {
		t.Fatal("Stop dropped the last snapshot")
	}

	vc.Start()
	if vc.step(); fetches.count() != 3 {
		t.Fatal("Start did not poll at once")
	}
}

// A failed poll keeps the last snapshot, records the error and notifies; the
// next success clears the error.
func TestProviderStatusViewControllerFailedPoll(t *testing.T) {
	vc, fetches, listener, advance := newProviderStatusTestController(t)
	vc.Start()
	vc.step()
	fetches.callback(0).Result(nil, errors.New("503 Cached response is temporarily unavailable."))
	if vc.GetIsLoaded() || vc.GetLastFetchError() == "" || listener.changes.Load() != 1 || vc.GetProviderStatus() != nil {
		t.Fatal("a first failed poll")
	}
	if vc.GetAppearancesPerMinute().Len() != 0 || vc.GetRankingNumbers().Len() != 0 || vc.GetReason() != "" {
		t.Fatal("empty getters before a load")
	}

	advance(defaultProviderStatusPollInterval)
	vc.step()
	fetches.callback(1).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 2), nil)
	if !vc.GetIsLoaded() || vc.GetLastFetchError() != "" {
		t.Fatal("a success did not clear the error")
	}

	advance(defaultProviderStatusPollInterval)
	vc.step()
	fetches.callback(2).Result(nil, errors.New("timeout"))
	if vc.GetLastFetchError() != "timeout" || vc.GetReason() != ProviderStatusReasonNone || listener.changes.Load() != 3 {
		t.Fatal("a failed poll dropped the snapshot")
	}
	// it retries at the next interval
	advance(defaultProviderStatusPollInterval)
	if vc.step(); fetches.count() != 4 {
		t.Fatal("no retry after a failed poll")
	}
}

// A device that is not one of the network's providers has no status of its
// own; the others are still listed.
func TestProviderStatusViewControllerWithoutOwnStatus(t *testing.T) {
	vc, fetches, _, _ := newProviderStatusTestController(t)
	vc.clientId = mustParseTestId(t, "00000000-0000-0000-0000-0000000000ff")
	vc.Start()
	vc.step()
	fetches.callback(0).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 2), nil)
	if vc.GetProviderStatus() != nil || vc.GetReason() != "" || vc.GetAdmission() != nil || vc.GetAppearances() != nil || vc.GetProviderStatuses().Len() != 2 {
		t.Fatal("a non-provider device was given a status")
	}
}

// The real loop, with its clock, polls and waits in the test's hands: Start
// wakes it into a poll, the answer arms a wait of one interval, the wait polls
// again once the interval has passed, a stopped controller arms no wait, and
// Close ends the loop. Each step is awaited on the loop's own poll or wait,
// never on a sleep; the tests above cover each decision step makes.
func TestProviderStatusViewControllerRunLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderStatusViewControllerWithoutRun(ctx, nil, mustParseTestId(t, providerStatusTestOwnClientId))
	var nowUnixNano atomic.Int64
	nowUnixNano.Store(time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC).UnixNano())
	vc.nowFunc = func() time.Time {
		return time.Unix(0, nowUnixNano.Load())
	}
	fetchCallbacks := make(chan GetProviderStatusCallback, 8)
	vc.fetchFunc = func(callback GetProviderStatusCallback) {
		fetchCallbacks <- callback
	}
	waits := make(chan providerStatusTestWait, 8)
	vc.afterFunc = func(delay time.Duration) <-chan time.Time {
		wait := providerStatusTestWait{
			delay: delay,
			fire:  make(chan time.Time, 1),
		}
		waits <- wait
		return wait.fire
	}
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		vc.run()
	}()

	nextFetch := func(message string) GetProviderStatusCallback {
		t.Helper()
		select {
		case callback := <-fetchCallbacks:
			return callback
		case <-time.After(10 * time.Second):
			t.Fatal(message)
			return nil
		}
	}
	nextWait := func(message string) providerStatusTestWait {
		t.Helper()
		select {
		case wait := <-waits:
			return wait
		case <-time.After(10 * time.Second):
			t.Fatal(message)
			return providerStatusTestWait{}
		}
	}

	vc.Start()
	nextFetch("Start did not poll").Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 5), nil)
	if vc.GetAppearanceTotal() != 9 {
		t.Fatalf("the answer was not published: total %d", vc.GetAppearanceTotal())
	}
	wait := nextWait("the answer armed no wait for the next poll")
	if wait.delay != defaultProviderStatusPollInterval {
		t.Fatalf("the next poll waits %s, want %s", wait.delay, defaultProviderStatusPollInterval)
	}

	nowUnixNano.Add(int64(defaultProviderStatusPollInterval))
	wait.fire <- time.Unix(0, nowUnixNano.Load())
	inFlight := nextFetch("the due wait did not poll")

	// stopped, the late answer is dropped and nothing waits; Start polls at
	// once, and a wait armed while stopped would be queued ahead of that poll
	vc.Stop()
	inFlight.Result(newProviderStatusTestResult(t, ProviderStatusReasonSlow, 1), nil)
	vc.Start()
	nextFetch("Start after Stop did not poll")
	select {
	case wait := <-waits:
		t.Fatalf("a wait of %s was armed while stopped", wait.delay)
	default:
	}
	if vc.GetReason() != ProviderStatusReasonNone {
		t.Fatal("the answer to a dropped poll was published")
	}

	vc.Close()
	select {
	case <-loopDone:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not end the loop")
	}
}

// Closing the controller through the device releases the device's ownership
// of it.
func TestCloseConcreteProviderStatusViewControllerReleasesOwnership(t *testing.T) {
	device := newViewControllerCloseTestDevice(t)

	device.CloseProviderStatusViewController(device.OpenProviderStatusViewController())

	requireNoOwnedViewControllers(t, device)
}

// A first poll that failed leaves the demand chart and its Why? with nothing to
// show, and the next try was a full minute away. It asks again sooner, a bounded
// number of times and never before the 5 s the server's 503 asks for, then falls
// back to the interval, so a failing server sees at most three extra requests
// from an open screen.
func TestProviderStatusViewControllerRetriesFailedFirstPoll(t *testing.T) {
	vc, fetches, _, advance := newProviderStatusTestController(t)
	vc.Start()
	vc.step()
	failed := errors.New("503 Cached response is temporarily unavailable.")
	for i, wait := range []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second} {
		fetches.callback(i).Result(nil, failed)
		delay, arm := vc.step()
		if !arm || delay != wait {
			t.Fatalf("after failure %d the next poll is in %s (armed %t), want %s", i+1, delay, arm, wait)
		}
		advance(wait - time.Millisecond)
		if vc.step(); fetches.count() != i+1 {
			t.Fatalf("polled before the %s wait ended", wait)
		}
		advance(time.Millisecond)
		if vc.step(); fetches.count() != i+2 {
			t.Fatalf("no poll %s after failure %d", wait, i+1)
		}
	}
	// spent: the next try is the regular interval from the last poll
	fetches.callback(3).Result(nil, failed)
	if delay, arm := vc.step(); !arm || delay != defaultProviderStatusPollInterval {
		t.Fatalf("after the retries the next poll is in %s (armed %t), want the interval", delay, arm)
	}
	advance(defaultProviderStatusPollInterval)
	if vc.step(); fetches.count() != 5 {
		t.Fatal("no poll at the interval after the retries")
	}
	fetches.callback(4).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 2), nil)
	if !vc.GetIsLoaded() {
		t.Fatal("a success after the retries did not load")
	}
}

// With a snapshot on screen a failed poll has nothing to hurry for: the last
// snapshot stays and the next poll is at the interval.
func TestProviderStatusViewControllerFailedPollWithSnapshotWaitsForInterval(t *testing.T) {
	vc, fetches, _, advance := newProviderStatusTestController(t)
	vc.Start()
	vc.step()
	fetches.callback(0).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 2), nil)
	advance(defaultProviderStatusPollInterval)
	vc.step()
	fetches.callback(1).Result(nil, errors.New("timeout"))
	if delay, arm := vc.step(); !arm || delay != defaultProviderStatusPollInterval {
		t.Fatalf("the next poll is in %s (armed %t), want the interval", delay, arm)
	}
}

// The screen coming back starts a new budget, and Refresh neither spends it nor
// waits for it.
func TestProviderStatusViewControllerRetryBudgetPerStart(t *testing.T) {
	vc, fetches, _, advance := newProviderStatusTestController(t)
	vc.Start()
	vc.step()
	failed := errors.New("503 Cached response is temporarily unavailable.")
	for i, wait := range []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second} {
		fetches.callback(i).Result(nil, failed)
		advance(wait)
		vc.step()
	}
	fetches.callback(3).Result(nil, failed)
	vc.Stop()
	vc.Start()
	vc.step()
	if fetches.count() != 5 {
		t.Fatalf("%d polls after a restart, want 5", fetches.count())
	}
	fetches.callback(4).Result(nil, failed)
	if delay, arm := vc.step(); !arm || delay != 5*time.Second {
		t.Fatalf("after a restart the next poll is in %s (armed %t), want the first retry", delay, arm)
	}
	vc.Refresh()
	if vc.step(); fetches.count() != 6 {
		t.Fatal("Refresh waited for the retry")
	}
	fetches.callback(5).Result(nil, failed)
	if delay, arm := vc.step(); !arm || delay != 10*time.Second {
		t.Fatalf("the next poll is in %s (armed %t), want the second retry", delay, arm)
	}
}
