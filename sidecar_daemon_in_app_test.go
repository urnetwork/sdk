//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

// SidecarDaemon in an app that runs the daemon itself (SidecarDaemonSettings.InApp), over the fake daemon's real socket:
// the app starts it only where none runs, says whose it is in every state, and never looks for or starts a ur. The real
// daemon in an app's process is sidecar's cli/in_app_e2e_test.go.

package sdk

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The desktop's host whose process can hold the daemon.
type testingInAppHost struct {
	*testingSidecarDaemonHost
	run     func() error
	without bool
	inApp   atomic.Bool
	starts  chan []string
}

func (self *testingInAppHost) hasInApp() bool { return !self.without }

func (self *testingInAppHost) isInApp() bool { return self.inApp.Load() }

func (self *testingInAppHost) startInApp(ctx context.Context, instance string, helperDirectory string, urPath func() string) error {
	self.starts <- []string{instance, helperDirectory, urPath()}
	return self.run()
}

func newTestingInApp(t *testing.T, run func(test *testingSidecarDaemon, host *testingInAppHost) error) (*testingSidecarDaemon, *testingInAppHost) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), &SidecarDaemonSettings{InApp: true, HelperDirectory: "/test/helpers"})
	test.daemon.set("online", "", 1)
	test.daemon.answer = testingEmptyEvents
	host := &testingInAppHost{testingSidecarDaemonHost: test.host, starts: make(chan []string, 64)}
	host.run = func() error { return run(test, host) }
	test.hold.host = host
	// the person has a ur, which no app of this kind runs
	test.host.install(nil)
	return test, host
}

// The daemon in the test's own process, as far as the hold can tell.
func (self *testingInAppHost) serve(daemon *testRemoteDaemon) error {
	daemon.start()
	self.inApp.Store(true)
	return nil
}

func TestSidecarDaemonRunsInTheApp(t *testing.T) {
	during := make(chan *SidecarDaemonSnapshot, 64)
	test, host := newTestingInApp(t, func(test *testingSidecarDaemon, host *testingInAppHost) error {
		during <- test.hold.GetSnapshot()
		return host.serve(test.daemon)
	})
	defer test.close()
	test.hold.start()
	ready := test.untilState(SidecarDaemonStateReady)
	if !ready.InApp {
		t.Fatalf("the app's own daemon reads as another's: %+v", ready)
	}
	connect.AssertEqual(t, <-host.starts, []string{test.hold.instance(), "/test/helpers", "/test/ur"})
	if starting := <-during; !starting.InApp || starting.Busy != SidecarDaemonActionStart || starting.State != SidecarDaemonStateStarting {
		t.Fatalf("while it starts: %+v", starting)
	}

	// it ended, as at a fault of its own: the app runs it again, under the same hold
	test.daemon.stop()
	host.inApp.Store(false)
	test.until("runs again", func(snapshot *SidecarDaemonSnapshot) bool {
		return len(during) != 0 && snapshot.State == SidecarDaemonStateReady && snapshot.InApp
	})
	if again := <-during; !again.InApp || again.State == SidecarDaemonStateStarting {
		t.Fatalf("while it starts again: %+v", again)
	}
	if ran := test.host.ran(); len(ran) != 0 {
		t.Fatalf("the app ran ur: %v", ran)
	}
}

// A daemon that ends before its events session came up tells nobody. The app finds out, and runs it again.
func TestSidecarDaemonInAppEndsBeforeItsEvents(t *testing.T) {
	test, host := newTestingInApp(t, func(test *testingSidecarDaemon, host *testingInAppHost) error {
		return host.serve(test.daemon)
	})
	defer test.close()
	// this one refuses the events
	test.daemon.answer = nil
	test.hold.start()
	test.untilState(SidecarDaemonStateReady)
	<-host.starts
	test.daemon.stop()
	host.inApp.Store(false)
	select {
	case <-host.starts:
	case <-time.After(testSidecarTimeout):
		t.Fatalf("nothing starts it again: %+v", test.hold.GetSnapshot())
	}
	if ran := test.host.ran(); len(ran) != 0 {
		t.Fatalf("the app ran ur: %v", ran)
	}
}

// Where the person's own ur daemon runs, the app uses it and starts nothing. Once it ends, the app runs its own.
func TestSidecarDaemonInAppUsesTheirs(t *testing.T) {
	test, host := newTestingInApp(t, func(test *testingSidecarDaemon, host *testingInAppHost) error {
		return host.serve(test.daemon)
	})
	defer test.close()
	test.daemon.start()
	test.hold.start()
	if ready := test.untilState(SidecarDaemonStateReady); ready.InApp || len(host.starts) != 0 {
		t.Fatalf("their daemon reads as the app's, or %d starts beside it: %+v", len(host.starts), ready)
	}
	test.daemon.stop()
	test.until("the app's own", func(snapshot *SidecarDaemonSnapshot) bool {
		return snapshot.State == SidecarDaemonStateReady && snapshot.InApp
	})
	if starts := len(host.starts); starts != 1 {
		t.Fatalf("%d starts once theirs ended", starts)
	}
}

// A page that offers git or Claude Code asks whether ur is here. Whose daemon runs says nothing of it.
func TestSidecarDaemonUrInstalled(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), &SidecarDaemonSettings{InApp: true})
	// never started: there is no loop to wait for
	defer test.hold.Close()
	if test.hold.UrInstalled() {
		t.Fatal("no ur is here")
	}
	test.host.install(nil)
	if !test.hold.UrInstalled() {
		t.Fatal("ur is here")
	}
	test.host.sandboxed = true
	if test.hold.UrInstalled() {
		t.Fatal("a sandboxed app can't see it")
	}
	if ran := test.host.ran(); len(ran) != 0 {
		t.Fatalf("asking ran ur: %v", ran)
	}
}

func TestSidecarDaemonInAppFailures(t *testing.T) {
	for _, c := range []struct {
		name    string
		without bool
		err     error
		reason  string
		action  string
		inApp   bool
	}{
		{"fails", false, errors.New("no disk"), SidecarDaemonReasonStartFailed, SidecarDaemonActionRetry, true},
		// a newer release has had this computer's state: the app is the one to update
		{"newer state", false, &sidecar.InAppDaemonNewerState{Version: "2099.1.1+1"}, SidecarDaemonReasonOtherVersion, SidecarDaemonActionUpdateApp, false},
		{"library without it", true, nil, SidecarDaemonReasonUnsupported, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			test, host := newTestingInApp(t, func(test *testingSidecarDaemon, host *testingInAppHost) error { return c.err })
			defer test.close()
			host.without = c.without
			test.hold.start()
			if snapshot := test.untilReason(c.reason, c.action); snapshot.InApp != c.inApp {
				t.Fatalf("whose daemon it would be: %+v", snapshot)
			}
			if ran := test.host.ran(); len(ran) != 0 {
				t.Fatalf("the app ran ur: %v", ran)
			}
			if c.err == nil && len(host.starts) != 0 {
				t.Fatalf("%d starts without a daemon in the library", len(host.starts))
			}
		})
	}
	if reasons := []string{SidecarDaemonReasonRefused, SidecarDaemonReasonFailed, ""}; slices.ContainsFunc(reasons, func(reason string) bool {
		return (&sidecarDaemonLook{reason: reason}).noneRuns()
	}) {
		t.Fatalf("a daemon that answered nothing usable reads as none: %v", reasons)
	}
}
