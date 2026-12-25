//go:build !ios_extension

package sdk

import (
	"errors"
	"testing"
)

// Monitor alert 213: a balance fetch was in flight until its answer came back,
// and nothing else ended it. A fetch whose answer never came back kept every
// later fetch out, the background poll, Refresh and RefreshThen included: the
// apps' balance figures read "Loading" for the session and a RefreshThen
// caller (pull to refresh, Try again) waited for good. Now a fetch with no
// answer by settings.FetchDeadline fails as an error answer does, and the next
// fetch may launch. Step-driven on a fixed clock (subscription_balance_refresh_test.go).

// The root cause: the fetch that never answers fails at its deadline, is
// reported, and lets the next fetch launch.
func TestABalanceFetchWithNoAnswerFailsAtItsDeadline(t *testing.T) {
	vc, fetches, advance := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, false, false))
	deadline := vc.settings.FetchDeadline
	recorder := &balanceFetchEventRecorder{}
	vc.AddSubscriptionBalanceFetchErrorListener(recorder)

	vc.Start()
	delay, arm := vc.step()
	if len(fetches.callbacks) != 1 {
		t.Fatalf("Start launched %d fetches, want 1", len(fetches.callbacks))
	}
	// the run loop wakes by the fetch's deadline, with nothing else due
	if !arm || deadline < delay {
		t.Fatalf("with a fetch in flight the loop armed %t in %v, want a wake by its deadline %v", arm, delay, deadline)
	}

	// a caller that waits on a fresh read, asked while the fetch is out
	waiter := &refreshAnswers{}
	vc.RefreshThen(waiter)

	// short of the deadline the fetch is still in flight
	advance(deadline - 1)
	vc.step()
	if len(fetches.callbacks) != 1 {
		t.Fatalf("%d fetches before the deadline, want the 1 in flight", len(fetches.callbacks))
	}
	if errorMessages, _ := recorder.snapshot(); len(errorMessages) != 0 {
		t.Fatalf("reported %v before the deadline", errorMessages)
	}

	// at the deadline it fails, as an error answer does
	advance(1)
	vc.step()
	errorMessages, _ := recorder.snapshot()
	if len(errorMessages) != 1 || errorMessages[0] != errSubscriptionBalanceFetchTimeout.Error() {
		t.Fatalf("at the deadline reported %v, want one %q", errorMessages, errSubscriptionBalanceFetchTimeout.Error())
	}
	if got := vc.GetLastFetchError(); got != errSubscriptionBalanceFetchTimeout.Error() {
		t.Errorf("GetLastFetchError = %q, want the deadline's failure", got)
	}
	if vc.GetIsLoaded() {
		t.Error("a fetch that never answered loaded a snapshot")
	}
	if got := vc.GetShownPlan(); got != ShownPlanUnknown {
		t.Errorf("shown plan = %q, want unknown after the failure, never free", got)
	}

	// and the next fetch launched: the RefreshThen caller's
	if len(fetches.callbacks) != 2 {
		t.Fatalf("%d fetches after the deadline, want the next one launched", len(fetches.callbacks))
	}
	fetches.callbacks[1].Result(testBalanceResult(100, 40, 0, ""), nil)
	if len(waiter.oks) != 1 || !waiter.oks[0] {
		t.Fatalf("the RefreshThen caller was told %v, want one true", waiter.oks)
	}
	if !vc.GetIsLoaded() || vc.GetAvailableByteCount() != 40 || vc.GetLastFetchError() != "" {
		t.Errorf("after the next fetch: loaded %t available %d error %q, want 40 and no error",
			vc.GetIsLoaded(), vc.GetAvailableByteCount(), vc.GetLastFetchError())
	}
}

// A RefreshThen caller waiting on a fetch that never answers is told false at
// its deadline, not never.
func TestRefreshThenIsToldWhenItsFetchRunsPastTheDeadline(t *testing.T) {
	vc, fetches, advance := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, false, false))
	deadline := vc.settings.FetchDeadline

	vc.Start()
	waiter := &refreshAnswers{}
	vc.RefreshThen(waiter)
	vc.step()
	if len(fetches.callbacks) != 1 {
		t.Fatalf("%d fetches, want 1", len(fetches.callbacks))
	}
	advance(deadline)
	vc.step()
	if len(waiter.oks) != 1 || waiter.oks[0] {
		t.Fatalf("at the deadline the caller was told %v, want one false", waiter.oks)
	}
}

// The answer of a fetch given up at its deadline can still come back. A
// balance loads when it is newer than the snapshot, never over a newer one,
// and a failure is dropped: the deadline reported it already.
func TestALateBalanceAnswerLoadsOnlyWhenNewer(t *testing.T) {
	vc, fetches, advance := newSteppedSubscriptionBalanceVc(t, testSubscriptionJwt(t, false, false))
	deadline := vc.settings.FetchDeadline
	interval := vc.settings.BackgroundPollInterval
	if interval <= deadline {
		t.Fatalf("the test assumes the poll interval %v is longer than the deadline %v", interval, deadline)
	}
	recorder := &balanceFetchEventRecorder{}
	vc.AddSubscriptionBalanceFetchErrorListener(recorder)

	vc.Start()
	vc.step() // fetch 1
	advance(deadline)
	vc.step() // fetch 1 fails at its deadline
	advance(interval - deadline)
	vc.step() // fetch 2, the background poll's
	if len(fetches.callbacks) != 2 {
		t.Fatalf("%d fetches, want the poll's second after the first ran past its deadline", len(fetches.callbacks))
	}
	fetches.callbacks[1].Result(testBalanceResult(100, 40, 0, ""), nil)
	// fetch 1's late answer is older than the snapshot: dropped
	fetches.callbacks[0].Result(testBalanceResult(100, 70, 0, ""), nil)
	if got := vc.GetAvailableByteCount(); got != 40 {
		t.Fatalf("available = %d after a late older answer, want 40", got)
	}

	advance(interval)
	vc.step() // fetch 3
	advance(deadline)
	vc.step() // fetch 3 fails at its deadline
	if errorMessages, _ := recorder.snapshot(); len(errorMessages) != 2 {
		t.Fatalf("reported %v, want the two deadlines", errorMessages)
	}
	// fetch 3's late answer is newer than the snapshot: it loads
	fetches.callbacks[2].Result(testBalanceResult(100, 30, 0, ""), nil)
	if got := vc.GetAvailableByteCount(); got != 30 || vc.GetLastFetchError() != "" {
		t.Fatalf("available = %d error %q after a late newer answer, want 30 and no error", got, vc.GetLastFetchError())
	}

	advance(interval - deadline)
	vc.step() // fetch 4
	advance(deadline)
	vc.step() // fetch 4 fails at its deadline
	// its late failure is reported once, at the deadline
	fetches.callbacks[3].Result(nil, errors.New("503 Service Unavailable"))
	if errorMessages, _ := recorder.snapshot(); len(errorMessages) != 3 {
		t.Fatalf("reported %v, want three deadlines and no late failure", errorMessages)
	}
	if got := vc.GetAvailableByteCount(); got != 30 {
		t.Errorf("available = %d after a late failure, want the snapshot's 30", got)
	}
}
