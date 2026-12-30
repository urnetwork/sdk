//go:build !ios_extension && !js && !sidecar_http && (!ios || macos) && !android

// The one daemon of an app's process (sidecar_in_app.go) over a stand-in for ur's: its start, its end for now as at a
// sign-out, and its end for good at Quit. ur's own is sidecar's cli/in_app_e2e_test.go.

package sdk

import (
	"context"
	"errors"
	"os"
	"regexp"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A daemon that notes what it is asked, and ends endAfter after its Close.
type testingInAppDaemon struct {
	endAfter  time.Duration
	stateLock sync.Mutex
	calls     []string
	closeOnce sync.Once
	done      chan struct{}
}

func (self *testingInAppDaemon) note(call string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, call)
}

func (self *testingInAppDaemon) noted() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.calls...)
}

func (self *testingInAppDaemon) Busy() bool { return false }

func (self *testingInAppDaemon) LosesEnclave() bool { return true }

func (self *testingInAppDaemon) StopsMail() bool { return true }

func (self *testingInAppDaemon) Drain(ctx context.Context) { self.note("drain") }

func (self *testingInAppDaemon) Close() {
	self.note("close")
	self.closeOnce.Do(func() {
		time.AfterFunc(self.endAfter, func() { close(self.done) })
	})
}

func (self *testingInAppDaemon) Done() <-chan struct{} { return self.done }

func (self *testingInAppDaemon) Err() error { return nil }

// A host whose daemons end endAfter after their Close, and those it has started.
func newTestingInAppHost(endAfter time.Duration) (*sidecarInAppHost, func() []*testingInAppDaemon) {
	var stateLock sync.Mutex
	started := []*testingInAppDaemon{}
	host := &sidecarInAppHost{startDaemon: func(ctx context.Context, args *sidecar.InAppDaemonArgs) (sidecar.InAppDaemon, error) {
		stateLock.Lock()
		defer stateLock.Unlock()
		daemon := &testingInAppDaemon{endAfter: endAfter, done: make(chan struct{})}
		started = append(started, daemon)
		return daemon, nil
	}}
	return host, func() []*testingInAppDaemon {
		stateLock.Lock()
		defer stateLock.Unlock()
		return append([]*testingInAppDaemon{}, started...)
	}
}

// A sign-out ends the daemon in order, and the next sign-in runs another.
func TestSidecarInAppStopsAndStartsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host, started := newTestingInAppHost(time.Second)
		if !host.stop(t.Context()) {
			t.Fatal("where none runs there is nothing to wait for")
		}
		for i := range 2 {
			if err := host.start(t.Context(), &sidecar.InAppDaemonArgs{}); err != nil || host.running() == nil {
				t.Fatalf("start %d: %v", i, err)
			}
			if !host.stop(t.Context()) || host.running() != nil {
				t.Fatalf("stop %d did not end it", i)
			}
			connect.AssertEqual(t, started()[i].noted(), []string{"drain", "close"})
		}
		if count := len(started()); count != 2 {
			t.Fatalf("%d daemons", count)
		}
		// Quit is for good
		if !host.close(time.Second) {
			t.Fatal("close with none running")
		}
		if err := host.start(t.Context(), &sidecar.InAppDaemonArgs{}); !errors.Is(err, errSidecarInAppClosed) {
			t.Fatalf("a start after Quit: %v", err)
		}
	})
}

// A stop that ran out of time says so, and the next start waits for the old daemon rather than finding it in its way.
func TestSidecarInAppStartWaitsForTheOneThatEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host, started := newTestingInAppHost(10 * time.Second)
		if err := host.start(t.Context(), &sidecar.InAppDaemonArgs{}); err != nil {
			t.Fatal(err)
		}
		stopCtx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		if host.stop(stopCtx) {
			t.Fatal("it had not ended")
		}
		short, cancelShort := context.WithTimeout(t.Context(), time.Second)
		defer cancelShort()
		if err := host.start(short, &sidecar.InAppDaemonArgs{}); !errors.Is(err, context.DeadlineExceeded) || len(started()) != 1 {
			t.Fatalf("a start within the old one's end: %v, %d daemons", err, len(started()))
		}
		from := time.Now()
		if err := host.start(t.Context(), &sidecar.InAppDaemonArgs{}); err != nil || len(started()) != 2 {
			t.Fatalf("a start once it had ended: %v, %d daemons", err, len(started()))
		}
		if waited := time.Since(from); waited != 5*time.Second {
			t.Fatalf("waited %s for the old one", waited)
		}
		host.close(time.Minute)
	})
}

// A start under way when the person signs out ends, and its caller hears that; the next one runs.
func TestSidecarInAppStopEndsAStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host, started := newTestingInAppHost(0)
		starts := host.startDaemon
		host.startDaemon = func(ctx context.Context, args *sidecar.InAppDaemonArgs) (sidecar.InAppDaemon, error) {
			<-ctx.Done()
			time.Sleep(time.Second)
			return nil, ctx.Err()
		}
		answered := make(chan error, 1)
		go func() { answered <- host.start(t.Context(), &sidecar.InAppDaemonArgs{}) }()
		synctest.Wait()
		if !host.stop(t.Context()) {
			t.Fatal("the start had not ended")
		}
		if err := <-answered; !errors.Is(err, context.Canceled) {
			t.Fatalf("the start: %v", err)
		}
		host.startDaemon = starts
		if err := host.start(t.Context(), &sidecar.InAppDaemonArgs{}); err != nil || len(started()) != 1 {
			t.Fatalf("the next one: %v, %d daemons", err, len(started()))
		}
		host.close(time.Minute)
	})
}

// The question before Quit is the process's own daemon's, and none's where it runs none, as beside the person's own ur.
func TestSidecarInAppQuitAsksTheOwnDaemon(t *testing.T) {
	if QuitLosesEnclave() || QuitStopsMail() {
		t.Fatal("nothing runs in this process")
	}
	daemon := &testingInAppDaemon{done: make(chan struct{})}
	set := func(running sidecar.InAppDaemon) {
		sidecarInApp.stateLock.Lock()
		defer sidecarInApp.stateLock.Unlock()
		sidecarInApp.daemon = running
	}
	set(daemon)
	defer set(nil)
	if !QuitLosesEnclave() || !QuitStopsMail() {
		t.Fatal("its own daemon would lose one, and a mail would wait")
	}
	daemon.Close()
	<-daemon.Done()
	if QuitLosesEnclave() || QuitStopsMail() {
		t.Fatal("it has ended")
	}
}

// Quit gives the drain three seconds of its time, waits for the end, and says when that did not come.
func TestSidecarInAppCloseIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host, started := newTestingInAppHost(time.Hour)
		if err := host.start(t.Context(), &sidecar.InAppDaemonArgs{}); err != nil {
			t.Fatal(err)
		}
		from := time.Now()
		if host.close(SidecarInAppCloseMillis * time.Millisecond) {
			t.Fatal("it had not ended")
		}
		if waited := time.Since(from); waited != SidecarInAppCloseMillis*time.Millisecond {
			t.Fatalf("Quit waited %s", waited)
		}
		connect.AssertEqual(t, started()[0].noted(), []string{"drain", "close"})
		<-started()[0].Done()
	})
}

// Linux' service tells the app by its cgroup, so what the app's process starts leaves outside the VPN as the app's own calls
// do, and the daemon in it has to know. Windows' tells it by its program file.
func TestSidecarInAppSaysWhetherItsProgramsLeaveTheVpn(t *testing.T) {
	for goos, leaves := range map[string]bool{"linux": true, "windows": false, "darwin": false} {
		if sidecarInAppProgramsLeaveVpn(goos) != leaves {
			t.Errorf("on %s the app's programs leave outside the VPN: %t", goos, !leaves)
		}
	}
	source, err := os.ReadFile("sidecar_daemon_host.go")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`ProgramsLeaveVpn:\s+sidecarInAppProgramsLeaveVpn\(runtime\.GOOS\),`).Match(source) {
		t.Error("the daemon in the app isn't told")
	}
}
