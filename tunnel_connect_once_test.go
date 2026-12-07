//go:build !js && !ios_extension

package sdk

import (
	"sync"
	"testing"
)

// The reports a running tunnel makes in an apple app: every connection object
// of the session reports connected again, and the app acted on each one, one
// provider message per report, until 2026.12.3.

const (
	testingTunnelConnectTime      int64 = 1_800_000_000_000
	testingTunnelConnectTimeLater int64 = 1_800_000_600_000
)

// Counts the reports that act.
func testingTunnelConnectOnceActions(once *TunnelConnectOnce, count int, tunnelStatus string, connectTimeUnixMilli int64) int {
	actions := 0
	for range count {
		if once.Report(tunnelStatus, connectTimeUnixMilli) {
			actions += 1
		}
	}
	return actions
}

func TestTunnelConnectOnceActsOncePerConnectTime(t *testing.T) {
	once := NewTunnelConnectOnce()
	if actions := testingTunnelConnectOnceActions(once, 1000, AppProviderTunnelStatusConnected, testingTunnelConnectTime); actions != 1 {
		t.Fatalf("1000 connected reports of one connect acted %d times, want 1", actions)
	}
	// a reasserting tunnel reports connected again for the same connect
	for _, tunnelStatus := range []string{AppProviderTunnelStatusReasserting, AppProviderTunnelStatusConnected} {
		if once.Report(tunnelStatus, testingTunnelConnectTime) {
			t.Fatalf("a %s report of the connect acted again", tunnelStatus)
		}
	}
	if actions := testingTunnelConnectOnceActions(once, 1000, AppProviderTunnelStatusConnected, testingTunnelConnectTimeLater); actions != 1 {
		t.Fatalf("a new connect time acted %d times, want 1", actions)
	}
}

// After a reload, the new connection objects of the running session report
// before they have read the status, then report it: the same connect.
func TestTunnelConnectOnceSameConnectAfterADisconnectedReport(t *testing.T) {
	once := NewTunnelConnectOnce()
	if !once.Report(AppProviderTunnelStatusConnected, testingTunnelConnectTime) {
		t.Fatal("the first connected report did not act")
	}
	for _, tunnelStatus := range []string{AppProviderTunnelStatusDisconnected, AppProviderTunnelStatusInvalid} {
		once.Report(tunnelStatus, 0)
		if once.Report(AppProviderTunnelStatusConnected, testingTunnelConnectTime) {
			t.Fatalf("the connect acted again after a %s report", tunnelStatus)
		}
	}
	// the user disconnects and connects again: a new connect time
	once.Report(AppProviderTunnelStatusDisconnected, 0)
	if actions := testingTunnelConnectOnceActions(once, 1000, AppProviderTunnelStatusConnected, testingTunnelConnectTimeLater); actions != 1 {
		t.Fatalf("a reconnect acted %d times, want 1", actions)
	}
}

func TestTunnelConnectOnceWithoutAConnectTime(t *testing.T) {
	once := NewTunnelConnectOnce()
	if actions := testingTunnelConnectOnceActions(once, 1000, AppProviderTunnelStatusConnected, 0); actions != 1 {
		t.Fatalf("1000 connected reports without a connect time acted %d times, want 1", actions)
	}
	// the time read later in the same connect is adopted, and the connect does
	// not act again for it
	if once.Report(AppProviderTunnelStatusConnected, testingTunnelConnectTime) {
		t.Fatal("the connect acted again once its connect time was read")
	}
	once.Report(AppProviderTunnelStatusDisconnected, 0)
	if once.Report(AppProviderTunnelStatusConnected, testingTunnelConnectTime) {
		t.Fatal("the adopted connect acted again after a disconnected report")
	}
	// a disconnected or invalid report resets a connect without a time
	for _, tunnelStatus := range []string{AppProviderTunnelStatusDisconnected, AppProviderTunnelStatusInvalid} {
		once.Report(tunnelStatus, 0)
		if actions := testingTunnelConnectOnceActions(once, 1000, AppProviderTunnelStatusConnected, 0); actions != 1 {
			t.Fatalf("after a %s report, connected reports without a time acted %d times, want 1", tunnelStatus, actions)
		}
	}
}

func TestTunnelConnectOnceOtherStatusesChangeNothing(t *testing.T) {
	once := NewTunnelConnectOnce()
	for _, tunnelStatus := range []string{
		AppProviderTunnelStatusUnknown,
		AppProviderTunnelStatusConnecting,
		AppProviderTunnelStatusReasserting,
		AppProviderTunnelStatusDisconnecting,
		"other",
	} {
		if once.Report(tunnelStatus, testingTunnelConnectTime) {
			t.Fatalf("a %s report acted", tunnelStatus)
		}
	}
	if !once.Report(AppProviderTunnelStatusConnected, 0) {
		t.Fatal("the first connected report did not act")
	}
	// none of them resets a connect without a time
	for _, tunnelStatus := range []string{
		AppProviderTunnelStatusUnknown,
		AppProviderTunnelStatusConnecting,
		AppProviderTunnelStatusReasserting,
		AppProviderTunnelStatusDisconnecting,
		"other",
	} {
		once.Report(tunnelStatus, 0)
		if once.Report(AppProviderTunnelStatusConnected, 0) {
			t.Fatalf("the connect acted again after a %s report", tunnelStatus)
		}
	}
}

// Reports from many goroutines at once: exactly one acts.
func TestTunnelConnectOnceConcurrentReportsActOnce(t *testing.T) {
	once := NewTunnelConnectOnce()
	start := make(chan struct{})
	var actionsLock sync.Mutex
	actions := 0
	var reporters sync.WaitGroup
	for range 64 {
		reporters.Add(1)
		go func() {
			defer reporters.Done()
			<-start
			n := testingTunnelConnectOnceActions(once, 100, AppProviderTunnelStatusConnected, testingTunnelConnectTime)
			actionsLock.Lock()
			defer actionsLock.Unlock()
			actions += n
		}()
	}
	close(start)
	reporters.Wait()
	if actions != 1 {
		t.Fatalf("6400 concurrent connected reports of one connect acted %d times, want 1", actions)
	}
}
