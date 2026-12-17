package sdk

// System stop always wins (owner decision 2026-12-17; vpn_system_stop.go).
// The root cause on android (monitor alerts 221 and 209): the rule that keeps
// the VPN service up, provide or a connect or the kill switch, knew nothing of
// a system stop, so with the kill switch on, or providing, the app started the
// VPN again right after Android's VPN settings or another VPN app stopped it.
// These pin the rule every app now reads, and the stop the app keeps.

import (
	"sync"
	"testing"
)

// Every input that kept the VPN service up before still does without a stop,
// and none does while a stop holds: not the kill switch, not provide, not
// both, and not a connect the stop's own disconnect has yet to clear.
func TestVpnServiceRequiredSystemStopWinsOverProvideAndTheKillSwitch(t *testing.T) {
	for _, provideEnabled := range []bool{false, true} {
		for _, connectEnabled := range []bool{false, true} {
			for _, routeLocal := range []bool{false, true} {
				before := provideEnabled || connectEnabled || !routeLocal
				if required := VpnServiceRequired(provideEnabled, connectEnabled, routeLocal, false); required != before {
					t.Errorf("provide %t, connect %t, route local %t, no stop: required %t, want %t",
						provideEnabled, connectEnabled, routeLocal, required, before)
				}
				if VpnServiceRequired(provideEnabled, connectEnabled, routeLocal, true) {
					t.Errorf("provide %t, connect %t, route local %t: the VPN service runs after a system stop",
						provideEnabled, connectEnabled, routeLocal)
				}
			}
		}
	}
}

// The reported case, step by step as android runs it: the kill switch on and
// provide on, disconnected, then Android's VPN settings turn the VPN off. The
// service stays off through every reconcile until the user connects, and
// comes back with the kill switch and provide as they were.
func TestVpnSystemStopHoldsUntilTheUsersConnect(t *testing.T) {
	stop := NewVpnSystemStop(false)
	provideEnabled := true
	routeLocal := false
	if !VpnServiceRequired(provideEnabled, false, routeLocal, stop.Stopped()) {
		t.Fatal("kill switch and provide on: the VPN service does not run before the stop")
	}

	if !stop.Stop() {
		t.Fatal("the stop did not change the state")
	}
	// reconciles after the stop, disconnected
	for range 3 {
		stop.ConnectChanged(false)
		if VpnServiceRequired(provideEnabled, false, routeLocal, stop.Stopped()) {
			t.Fatal("a reconcile after the system stop starts the VPN service again")
		}
	}

	// the user's connect
	if !stop.ConnectChanged(true) {
		t.Fatal("the user's connect did not clear the stop")
	}
	if !VpnServiceRequired(provideEnabled, true, routeLocal, stop.Stopped()) {
		t.Fatal("the user's connect does not run the VPN service")
	}
	// and after the user's disconnect, the kill switch and provide hold it again
	stop.ConnectChanged(false)
	if !VpnServiceRequired(provideEnabled, false, routeLocal, stop.Stopped()) {
		t.Fatal("after the user's connect, the kill switch and provide do not hold the VPN service")
	}
}

// The connection the system stopped is still requested until the app's
// disconnect lands: a connect read in between is that connection, and does
// not clear the stop. The connect after the disconnect does.
func TestVpnSystemStopIgnoresTheStoppedConnection(t *testing.T) {
	stop := NewVpnSystemStop(false)
	stop.Stop()
	if stop.ConnectChanged(true) || !stop.Stopped() {
		t.Fatal("the connection the system stopped cleared the stop")
	}
	if stop.ConnectChanged(false) || !stop.Stopped() {
		t.Fatal("the stop's own disconnect cleared the stop")
	}
	if !stop.ConnectChanged(true) || stop.Stopped() {
		t.Fatal("a connect after the disconnect did not clear the stop")
	}
}

// A stop the app persisted holds across a process restart (a boot, the
// system killing the app), and the next connect clears it: the stop ended
// that connection before the restart.
func TestVpnSystemStopPersistsAcrossARestart(t *testing.T) {
	stop := NewVpnSystemStop(true)
	if !stop.Stopped() {
		t.Fatal("a persisted stop does not hold after a restart")
	}
	if VpnServiceRequired(true, false, false, stop.Stopped()) {
		t.Fatal("a restart after a system stop starts the VPN service")
	}
	if !stop.ConnectChanged(true) || stop.Stopped() {
		t.Fatal("the first connect after a restart did not clear the persisted stop")
	}

	never := NewVpnSystemStop(false)
	if never.ConnectChanged(true) || never.ConnectChanged(false) || never.Stopped() {
		t.Fatal("connect changes moved a stop that never happened")
	}
	if !never.Stop() || never.Stop() {
		t.Fatal("Stop reports a change only the first time")
	}
}

// Stops and connect changes from several threads leave one consistent state.
func TestVpnSystemStopConcurrent(t *testing.T) {
	stop := NewVpnSystemStop(false)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				if i%2 == 0 {
					stop.Stop()
				} else {
					stop.ConnectChanged(false)
				}
				stop.Stopped()
			}
		}()
	}
	wg.Wait()
	if !stop.Stopped() {
		t.Fatal("stops and disconnects alone cleared the stop")
	}
}
