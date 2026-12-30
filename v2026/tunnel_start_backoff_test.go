//go:build !js && !ios_extension

package sdk

import (
	"testing"
	"time"
)

// An app's tunnel restarts on a synthetic clock: every time is a unix
// millisecond the test passes in.

const testingTunnelStartTime int64 = 1_800_000_000_000

// Starts made in `window` by an app that starts its tunnel again whenever the
// backoff lets it, for a tunnel that stops `runMillis` after each start
// without ever connecting: the 2026-12-15 iOS loop, where the packet tunnel
// went over its memory limit at every startup.
func testingTunnelStartsInWindow(backoff *TunnelStartBackoff, runMillis int64, window time.Duration) (starts int, delayMillis []int64) {
	nowUnixMilli := testingTunnelStartTime
	endUnixMilli := testingTunnelStartTime + window.Milliseconds()
	for nowUnixMilli < endUnixMilli {
		backoff.Started(nowUnixMilli)
		starts += 1
		nowUnixMilli += runMillis
		backoff.Stopped(nowUnixMilli)
		delay := backoff.StartDelayMillis(nowUnixMilli)
		delayMillis = append(delayMillis, delay)
		nowUnixMilli += delay
	}
	return
}

// The loop of 2026-12-15: a start every 5 s or so, 88 in 12 minutes. With
// the backoff the waits double from 5 s up to 5 minutes, and the app makes
// 8 starts in the same 12 minutes.
func TestTunnelStartBackoffTunnelThatStopsAsItStartsIsStartedLessOften(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	starts, delayMillis := testingTunnelStartsInWindow(backoff, 2*1000, 12*time.Minute)
	if starts != 8 {
		t.Fatalf("a tunnel that stops as it starts was started %d times in 12 minutes, want 8 (waits %v)", starts, delayMillis)
	}
	expectedDelayMillis := []int64{5_000, 10_000, 20_000, 40_000, 80_000, 160_000, 300_000, 300_000}
	for i, expected := range expectedDelayMillis {
		if delayMillis[i] != expected {
			t.Fatalf("the wait after failure %d is %d ms, want %d ms (waits %v)", i+1, delayMillis[i], expected, delayMillis)
		}
	}
}

// Android reset its retry count whenever the system accepted a start, so a
// tunnel that connected and stopped again within the minute was retried at
// the first step forever. A start that connects but stops before the stable
// uptime is still a failure in a row.
func TestTunnelStartBackoffConnectAloneDoesNotStartOver(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	nowUnixMilli := testingTunnelStartTime
	expectedDelayMillis := []int64{5_000, 10_000, 20_000, 40_000}
	for i, expected := range expectedDelayMillis {
		backoff.Started(nowUnixMilli)
		nowUnixMilli += 1_000
		backoff.Connected(nowUnixMilli)
		nowUnixMilli += time.Minute.Milliseconds()
		backoff.Stopped(nowUnixMilli)
		if delay := backoff.StartDelayMillis(nowUnixMilli); delay != expected {
			t.Fatalf("after %d runs that connected for a minute, the wait is %d ms, want %d ms", i+1, delay, expected)
		}
		nowUnixMilli += expected
	}
}

// A run that stays connected for the stable uptime ends the failures in a
// row: when it stops, the next start is at once, and a quick failure after
// it waits the first step again.
func TestTunnelStartBackoffStableRunStartsOver(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	starts, _ := testingTunnelStartsInWindow(backoff, 2*1000, 3*time.Minute)
	if backoff.FailureCount(testingTunnelStartTime) == 0 {
		t.Fatalf("%d quick stops left no failures", starts)
	}

	nowUnixMilli := testingTunnelStartTime + (10 * time.Minute).Milliseconds()
	backoff.Started(nowUnixMilli)
	backoff.Connected(nowUnixMilli + 1_000)
	// still connected at the stable uptime: the failures are over already
	stableUnixMilli := nowUnixMilli + 1_000 + (5 * time.Minute).Milliseconds()
	if count := backoff.FailureCount(stableUnixMilli); count != 0 {
		t.Fatalf("a run connected for the stable uptime left %d failures", count)
	}
	stopUnixMilli := stableUnixMilli + time.Hour.Milliseconds()
	backoff.Stopped(stopUnixMilli)
	if delay := backoff.StartDelayMillis(stopUnixMilli); delay != 0 {
		t.Fatalf("after a stable run stopped, the next start waits %d ms, want 0", delay)
	}
	backoff.Started(stopUnixMilli)
	backoff.Stopped(stopUnixMilli + 2_000)
	if delay := backoff.StartDelayMillis(stopUnixMilli + 2_000); delay != 5_000 {
		t.Fatalf("a quick stop after a stable run waits %d ms, want the first step, 5000 ms", delay)
	}
}

// A run is 4 min 59 s short of stable, then exactly stable.
func TestTunnelStartBackoffStableUptimeBoundary(t *testing.T) {
	stableMillis := (5 * time.Minute).Milliseconds()
	for _, c := range []struct {
		connectedMillis int64
		expectedDelay   int64
	}{
		{connectedMillis: stableMillis - 1, expectedDelay: 5_000},
		{connectedMillis: stableMillis, expectedDelay: 0},
	} {
		backoff := NewTunnelStartBackoffWithDefaults()
		backoff.SetWanted(true)
		backoff.Started(testingTunnelStartTime)
		backoff.Connected(testingTunnelStartTime)
		stopUnixMilli := testingTunnelStartTime + c.connectedMillis
		backoff.Stopped(stopUnixMilli)
		if delay := backoff.StartDelayMillis(stopUnixMilli); delay != c.expectedDelay {
			t.Errorf("a run connected for %d ms waits %d ms, want %d ms", c.connectedMillis, delay, c.expectedDelay)
		}
	}
}

// The status repeats: every connection object reports each stop, and a
// connected tunnel reports connected again. One run is one failure, and its
// connect time is its first connected report.
func TestTunnelStartBackoffRepeatedReportsCountOnce(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	backoff.Started(testingTunnelStartTime)
	backoff.Connected(testingTunnelStartTime + 1_000)
	// later connected reports do not move the connect time
	for i := range 1000 {
		backoff.Connected(testingTunnelStartTime + 1_000 + int64(i)*1_000)
	}
	stopUnixMilli := testingTunnelStartTime + 1_000 + (5 * time.Minute).Milliseconds()
	for range 1000 {
		backoff.Stopped(stopUnixMilli)
	}
	if count := backoff.FailureCount(stopUnixMilli); count != 0 {
		t.Fatalf("a stable run reported stopped 1000 times left %d failures, want 0", count)
	}

	backoff.Started(stopUnixMilli)
	for range 1000 {
		backoff.Stopped(stopUnixMilli + 2_000)
	}
	if count := backoff.FailureCount(stopUnixMilli + 2_000); count != 1 {
		t.Fatalf("one quick run reported stopped 1000 times counted %d failures, want 1", count)
	}
	// a stop with no start since, such as a tunnel the app did not start,
	// counts nothing
	backoff.Stopped(stopUnixMilli + 3_000)
	if count := backoff.FailureCount(stopUnixMilli + 3_000); count != 1 {
		t.Fatalf("a stop with no start counted: %d failures, want 1", count)
	}
}

// A start over a run that never reported its stop ends that run first: the
// app restarting a tunnel that is not healthy counts as a failure too.
func TestTunnelStartBackoffStartOverAnOpenRunEndsIt(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	backoff.Started(testingTunnelStartTime)
	backoff.Started(testingTunnelStartTime + 10_000)
	if delay := backoff.StartDelayMillis(testingTunnelStartTime + 10_000); delay != 5_000 {
		t.Fatalf("a start over an open run waits %d ms after it, want 5000 ms", delay)
	}
}

// The user's own connect, disconnect or Reconnect starts over: the user's
// start is never held back. The backoff never changes what the user wants.
func TestTunnelStartBackoffUserStartsOver(t *testing.T) {
	for _, userAction := range []func(*TunnelStartBackoff){
		func(backoff *TunnelStartBackoff) { backoff.Reset() },
		func(backoff *TunnelStartBackoff) { backoff.SetWanted(false); backoff.SetWanted(true) },
	} {
		backoff := NewTunnelStartBackoffWithDefaults()
		backoff.SetWanted(true)
		testingTunnelStartsInWindow(backoff, 2*1000, 12*time.Minute)
		nowUnixMilli := testingTunnelStartTime + (12 * time.Minute).Milliseconds()
		if backoff.StartDelayMillis(nowUnixMilli) == 0 {
			t.Fatal("the loop left no wait")
		}
		userAction(backoff)
		if delay := backoff.StartDelayMillis(nowUnixMilli); delay != 0 {
			t.Errorf("after the user's own start the next start waits %d ms, want 0", delay)
		}
		if count := backoff.FailureCount(nowUnixMilli); count != 0 {
			t.Errorf("after the user's own start %d failures remain, want 0", count)
		}
	}
	// a report that repeats the intent changes nothing
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	backoff.Started(testingTunnelStartTime)
	backoff.Stopped(testingTunnelStartTime + 2_000)
	backoff.SetWanted(true)
	if count := backoff.FailureCount(testingTunnelStartTime + 2_000); count != 1 {
		t.Fatalf("the same intent reported again started over: %d failures, want 1", count)
	}
}

// After three failures in a row the app tells the user, with the time of the
// next start. A connect ends the notice, a quick stop brings it back, and a
// disconnect ends it.
func TestTunnelStartBackoffFailingAfterFailingCount(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	nowUnixMilli := testingTunnelStartTime
	for i := range 3 {
		if backoff.Failing(nowUnixMilli) {
			t.Fatalf("failing after %d failures, want only from 3", i)
		}
		backoff.Started(nowUnixMilli)
		nowUnixMilli += 2_000
		backoff.Stopped(nowUnixMilli)
		nowUnixMilli += backoff.StartDelayMillis(nowUnixMilli) / 2
	}
	if !backoff.Failing(nowUnixMilli) {
		t.Fatal("not failing after 3 failures in a row")
	}
	// the third failure waits 20 s from its stop, half of which has passed
	failureUnixMilli := nowUnixMilli - 10_000
	if next := backoff.NextStartTimeUnixMilli(nowUnixMilli); next != failureUnixMilli+20_000 {
		t.Fatalf("the next start is at %d, want %d", next, failureUnixMilli+20_000)
	}
	if next := backoff.NextStartTimeUnixMilli(failureUnixMilli + 20_000); next != 0 {
		t.Fatalf("once the wait is over the next start is at %d, want 0 (now)", next)
	}

	nowUnixMilli = failureUnixMilli + 20_000
	backoff.Started(nowUnixMilli)
	if !backoff.Failing(nowUnixMilli) {
		t.Fatal("a start that has not connected yet ended the notice")
	}
	backoff.Connected(nowUnixMilli + 1_000)
	if backoff.Failing(nowUnixMilli + 1_000) {
		t.Fatal("a connected run still shows the notice")
	}
	backoff.Stopped(nowUnixMilli + 30_000)
	if !backoff.Failing(nowUnixMilli + 30_000) {
		t.Fatal("a stop before the stable uptime did not bring the notice back")
	}
	backoff.SetWanted(false)
	if backoff.Failing(nowUnixMilli + 30_000) {
		t.Fatal("the notice shows while the VPN is not wanted")
	}
}

// The wait stays at the bound however long the failures go on, and with no
// bound it does not overflow.
func TestTunnelStartBackoffWaitIsBounded(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	nowUnixMilli := testingTunnelStartTime
	for range 10_000 {
		backoff.Started(nowUnixMilli)
		nowUnixMilli += 1_000
		backoff.Stopped(nowUnixMilli)
		nowUnixMilli += backoff.StartDelayMillis(nowUnixMilli)
	}
	backoff.Started(nowUnixMilli)
	backoff.Stopped(nowUnixMilli + 1_000)
	if delay := backoff.StartDelayMillis(nowUnixMilli + 1_000); delay != (5 * time.Minute).Milliseconds() {
		t.Fatalf("after 10001 failures the wait is %d ms, want the 5 minute bound", delay)
	}

	settings := DefaultTunnelStartBackoffSettings()
	settings.MaxDelayMillis = 0
	unbounded := NewTunnelStartBackoff(settings)
	unbounded.SetWanted(true)
	for i := range 200 {
		unbounded.Started(testingTunnelStartTime + int64(i))
	}
	unbounded.Stopped(testingTunnelStartTime + 200)
	if delay := unbounded.StartDelayMillis(testingTunnelStartTime + 200); delay <= 0 {
		t.Fatalf("200 failures with no bound wait %d ms, want a positive wait", delay)
	}
}

// Settings the caller changes after the backoff is made do not change it.
func TestTunnelStartBackoffKeepsItsOwnSettings(t *testing.T) {
	settings := DefaultTunnelStartBackoffSettings()
	backoff := NewTunnelStartBackoff(settings)
	settings.InitialDelayMillis = 0
	backoff.SetWanted(true)
	backoff.Started(testingTunnelStartTime)
	backoff.Stopped(testingTunnelStartTime + 2_000)
	if delay := backoff.StartDelayMillis(testingTunnelStartTime + 2_000); delay != 5_000 {
		t.Fatalf("the wait is %d ms after the caller changed its settings, want 5000 ms", delay)
	}
	if DefaultTunnelStartBackoffSettings() == DefaultTunnelStartBackoffSettings() {
		t.Fatal("the defaults are one shared instance")
	}
}

// The schedule apart from any run is the wait a run's failures lead to: the
// numbers the desktop service managers carry (the Windows service's failure
// actions, the systemd unit's restart steps).
func TestTunnelStartBackoffDelayAfterFailuresIsTheSchedule(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	expectedDelayMillis := []int64{0, 5_000, 10_000, 20_000, 40_000, 80_000, 160_000, 300_000, 300_000}
	for failureCount, expected := range expectedDelayMillis {
		if delay := backoff.DelayMillisAfterFailures(failureCount); delay != expected {
			t.Fatalf("the wait after %d failures is %d ms, want %d ms", failureCount, delay, expected)
		}
	}

	backoff.SetWanted(true)
	nowUnixMilli := testingTunnelStartTime
	for failureCount := 1; failureCount <= 9; failureCount += 1 {
		backoff.Started(nowUnixMilli)
		nowUnixMilli += 1_000
		backoff.Stopped(nowUnixMilli)
		if delay, expected := backoff.StartDelayMillis(nowUnixMilli), backoff.DelayMillisAfterFailures(failureCount); delay != expected {
			t.Fatalf("after %d failures a run waits %d ms, the schedule says %d ms", failureCount, delay, expected)
		}
		nowUnixMilli += backoff.StartDelayMillis(nowUnixMilli)
	}
}

// A desktop app reports its service's runs: a run starts and connects when
// the app reaches the service, and stops when the service goes away. The
// service manager, not the app, starts the next run. After three runs that
// went away within the stable uptime, Failing says so while the service is
// gone, not while a run is up, and a run that stays up ends it.
func TestTunnelStartBackoffServiceRunsFailingWhileDown(t *testing.T) {
	backoff := NewTunnelStartBackoffWithDefaults()
	backoff.SetWanted(true)
	nowUnixMilli := testingTunnelStartTime
	serviceRun := func(upMillis int64) {
		backoff.Started(nowUnixMilli)
		backoff.Connected(nowUnixMilli)
		nowUnixMilli += upMillis
		backoff.Stopped(nowUnixMilli)
	}
	for i := range 2 {
		serviceRun(30_000)
		if backoff.Failing(nowUnixMilli) {
			t.Fatalf("Failing after %d quick service stops, want only after 3", i+1)
		}
		nowUnixMilli += backoff.StartDelayMillis(nowUnixMilli)
	}
	serviceRun(30_000)
	if !backoff.Failing(nowUnixMilli) {
		t.Fatal("not Failing while the service is gone after 3 quick stops in a row")
	}

	nowUnixMilli += backoff.StartDelayMillis(nowUnixMilli)
	backoff.Started(nowUnixMilli)
	backoff.Connected(nowUnixMilli)
	if backoff.Failing(nowUnixMilli + 1_000) {
		t.Fatal("Failing while a service run is up")
	}
	nowUnixMilli += 30_000
	backoff.Stopped(nowUnixMilli)
	if !backoff.Failing(nowUnixMilli) {
		t.Fatal("not Failing after a 4th quick stop")
	}

	nowUnixMilli += backoff.StartDelayMillis(nowUnixMilli)
	serviceRun((5 * time.Minute).Milliseconds())
	if backoff.Failing(nowUnixMilli) {
		t.Fatal("Failing after a service run that stayed up for the stable uptime")
	}
	if delay := backoff.StartDelayMillis(nowUnixMilli); delay != 0 {
		t.Fatalf("after a stable service run the next one waits %d ms, want 0", delay)
	}
}
