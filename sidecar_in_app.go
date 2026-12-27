//go:build !ios_extension && !js && !sidecar_http

// The ur services inside a desktop app (§18.4; owner decisions 1226 and 1227). A Windows or Linux app starts no ur: with
// SidecarDaemonSettings.InApp, where no daemon runs, its own process holds the instance's lock and serves its socket, and
// SidecarDaemon attaches to that as to any other. The person's own ur of the same release, and the agents that use it,
// reach the app over the same socket. Where their ur daemon runs first, the app attaches to it and runs none.
//
// The daemon is the process's, not a sign-in's: closing a SidecarDaemon leaves it running. A sign-out that takes this
// computer out of its network ends it for now (stop), and the next sign-in starts one again. An app that quits calls DrainSidecarInApp as soon as it knows, closes its SidecarDaemon, and then calls CloseSidecarInApp off its
// main thread. What a crash leaves is what a killed ur daemon leaves: the system frees the lock, and the next start opens
// the same state.
//
// Every function here is for the whole process, may be called on any thread, and does nothing in an app that runs none.

package sdk

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/glog"

	"github.com/urnetwork/sidecar"
)

// How long an app gives CloseSidecarInApp at Quit: within it the act under way ends, everything closes and the files are
// free. DrainSidecarInApp's part of it is the first three seconds.
const (
	SidecarInAppCloseMillis = 8000
	sidecarInAppDrainBound  = 3 * time.Second
)

var errSidecarInAppClosed = errors.New("the app is ending, so it starts no daemon")

// The process's daemon.
var sidecarInApp sidecarInAppHost

// The window for the system's own password prompt (SetSidecarInAppPromptWindow).
var sidecarInAppPromptWindow atomic.Int64

// Another program's window that asks through the app, for as long as its question is open; 0 for none.
var sidecarInAppAskingWindow atomic.Int64

// The window for a prompt that opens now.
func sidecarInAppPromptOver() uint64 {
	if handle := sidecarInAppAskingWindow.Load(); handle != 0 {
		return uint64(handle)
	}
	return uint64(sidecarInAppPromptWindow.Load())
}

// Has prompts open over the window handle, 0 for no other than the app's own, until end. What the app sets meanwhile holds
// after that.
func askSidecarInAppOver(handle int64) (end func()) {
	sidecarInAppAskingWindow.Store(handle)
	return func() { sidecarInAppAskingWindow.CompareAndSwap(handle, 0) }
}

// Holds the one daemon of a process.
type sidecarInAppHost struct {
	// a test's daemons, nil for this build's
	startDaemon sidecar.InAppDaemonStart

	stateLock sync.Mutex
	daemon    sidecar.InAppDaemon
	// closed once a start under way has answered, nil while none is, and what ends it
	starting    chan struct{}
	startCancel context.CancelFunc
	// what stop is ending: a start waits for it, since one process runs one daemon at a time
	stopping sidecar.InAppDaemon
	// closed once the drain has ended, nil before one was asked for
	drained chan struct{}
	// the app is ending: nothing starts any more
	closed bool
}

// Whether this app's process runs the daemon now. False too while the app uses the person's own ur daemon.
func IsSidecarInApp() bool {
	return sidecarInApp.running() != nil
}

// Whether ending this app now would cut work: an agent's turn, a model's download, a storage move or export. Mail that is
// on its way goes on by itself at the next start. No question comes of it: what stops says so at the next start.
func IsSidecarInAppBusy() bool {
	daemon := sidecarInApp.running()
	return daemon != nil && daemon.Busy()
}

// Whether quitting the app now loses an enclave that is being made in the person's own cloud: from its evidence until it
// is let in and set up, also while it waits for an Owner or Admin. The one thing a desktop app asks about before it quits
// (owner decision 1260), as SidecarAppHost.QuitLosesEnclave is on a Mac. False while the person's own ur daemon runs in
// the app's place, since that one goes on.
func QuitLosesEnclave() bool {
	daemon := sidecarInApp.running()
	return daemon != nil && daemon.LosesEnclave()
}

// Whether quitting the app now stops a mail that this computer itself is sending: it then waits until the app runs
// again. A desktop app says so in the question before it quits (owner decision 1319), as SidecarAppHost.QuitStopsMail
// is on a Mac. False while the person's own ur daemon runs in the app's place, since that one goes on.
func QuitStopsMail() bool {
	daemon := sidecarInApp.running()
	return daemon != nil && daemon.StopsMail()
}

// The app is about to end: takes on no new work, and brings what runs to a point it can go on from at the next start.
// Returns at once, and nothing starts any more. CloseSidecarInApp does the same where the app didn't.
func DrainSidecarInApp() {
	sidecarInApp.drain()
}

// Ends the daemon this process runs, for good, and waits for it for at most timeoutMillis: SidecarInAppCloseMillis is
// enough. True once it has ended and its files are free, and where none runs. False: something still ends, and the end of
// the process does the rest. It blocks, so never on the app's main thread.
func CloseSidecarInApp(timeoutMillis int64) bool {
	return sidecarInApp.close(time.Duration(timeoutMillis) * time.Millisecond)
}

// The window that the system's password prompt opens over, 0 for none, as while the app is hidden: Windows' HWND. The
// prompt opens without one too.
func SetSidecarInAppPromptWindow(handle int64) {
	sidecarInAppPromptWindow.Store(handle)
}

// The daemon while it runs, nil for none.
func (self *sidecarInAppHost) running() sidecar.InAppDaemon {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.runningWithLock()
}

func (self *sidecarInAppHost) runningWithLock() sidecar.InAppDaemon {
	if self.daemon == nil {
		return nil
	}
	select {
	case <-self.daemon.Done():
		return nil
	default:
		return self.daemon
	}
}

// Starts the daemon and answers once its socket serves, or once a start under way has answered. ctx bounds the start
// alone. Nil where one runs already. One that stop is ending has ended first.
func (self *sidecarInAppHost) start(ctx context.Context, args *sidecar.InAppDaemonArgs) error {
	if ending := self.stoppingNow(); ending != nil {
		select {
		case <-ending.Done():
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	startCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	answered := make(chan struct{})
	other, err := func() (chan struct{}, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		switch {
		case self.closed:
			return nil, errSidecarInAppClosed
		case self.starting != nil:
			return self.starting, nil
		case self.runningWithLock() != nil:
			return answered, nil
		}
		self.starting, self.startCancel = answered, cancel
		return nil, nil
	}()
	switch {
	case err != nil:
		return err
	case other == answered:
		return nil
	case other != nil:
		select {
		case <-other:
		case <-ctx.Done():
			return ctx.Err()
		}
		if self.running() == nil {
			return sidecar.ErrInAppDaemonHeld
		}
		return nil
	}
	putBackMemoryLimit := liftGoMemoryLimit()
	daemon, err := traceWithReturnError(func() (sidecar.InAppDaemon, error) {
		if self.startDaemon != nil {
			return self.startDaemon(startCtx, args)
		}
		return sidecar.StartInAppDaemon(startCtx, args)
	})
	if err != nil {
		putBackMemoryLimit()
	} else {
		go func() {
			<-daemon.Done()
			putBackMemoryLimit()
		}()
	}
	closed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.starting, self.startCancel = nil, nil
		if err == nil {
			self.daemon = daemon
		}
		close(answered)
		return self.closed
	}()
	if err == nil && closed {
		// the app ended meanwhile
		daemon.Close()
		return errSidecarInAppClosed
	}
	return err
}

// The daemon that stop is ending and that has not ended, nil for none.
func (self *sidecarInAppHost) stoppingNow() sidecar.InAppDaemon {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.stopping != nil && self.stopping == self.runningWithLock() {
		return self.stopping
	}
	return nil
}

// Ends the daemon for now, as an app that quits does, and waits for it within ctx: afterwards the host is as before its
// first start, and the next start runs one again. True once it has ended and its files are free, and where none runs.
// False: it still ends, and a start waits for that. A start under way is ended too, and its caller is told that it failed.
func (self *sidecarInAppHost) stop(ctx context.Context) bool {
	starting := func() chan struct{} {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.startCancel != nil {
			self.startCancel()
		}
		return self.starting
	}()
	if starting != nil {
		select {
		case <-starting:
		case <-ctx.Done():
			return false
		}
	}
	daemon := func() sidecar.InAppDaemon {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.stopping = self.runningWithLock()
		return self.stopping
	}()
	if daemon == nil {
		return true
	}
	func() {
		drainCtx, cancel := context.WithTimeout(ctx, sidecarInAppDrainBound)
		defer cancel()
		trace(func() { daemon.Drain(drainCtx) })
	}()
	daemon.Close()
	select {
	case <-daemon.Done():
		return true
	case <-ctx.Done():
		return false
	}
}

// Asks the daemon to come to a point where it can end, once, and answers what closes when it has.
func (self *sidecarInAppHost) drain() <-chan struct{} {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	if self.startCancel != nil {
		self.startCancel()
	}
	if self.drained != nil {
		return self.drained
	}
	drained := make(chan struct{})
	self.drained = drained
	daemon := self.runningWithLock()
	if daemon == nil {
		close(drained)
		return drained
	}
	go func() {
		defer close(drained)
		ctx, cancel := context.WithTimeout(context.Background(), sidecarInAppDrainBound)
		defer cancel()
		trace(func() { daemon.Drain(ctx) })
	}()
	return drained
}

func (self *sidecarInAppHost) close(timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	drained := self.drain()
	// a start under way ends first: its daemon is closed by who started it
	starting := func() chan struct{} {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.starting
	}()
	if starting != nil {
		select {
		case <-starting:
		case <-timer.C:
			return false
		}
	}
	timedOut := false
	select {
	case <-drained:
	case <-timer.C:
		timedOut = true
	}
	daemon := self.running()
	if daemon == nil {
		return true
	}
	daemon.Close()
	if timedOut {
		return false
	}
	select {
	case <-daemon.Done():
		return true
	case <-timer.C:
		return false
	}
}

// The in-app daemon's log: the app's own, since an app has no stderr that anybody reads.
type sidecarInAppLog struct{}

func (self sidecarInAppLog) Info(args ...any) {
	glog.Info(args...)
}

func (self sidecarInAppLog) Infof(format string, args ...any) {
	glog.Infof(format, args...)
}

func (self sidecarInAppLog) Warningf(format string, args ...any) {
	glog.Warningf(format, args...)
}

func (self sidecarInAppLog) Errorf(format string, args ...any) {
	glog.Errorf(format, args...)
}

func (self sidecarInAppLog) V(level int32) sidecar.Verbose {
	return sidecarInAppVerbose(glog.V(glog.Level(level)))
}

type sidecarInAppVerbose bool

func (self sidecarInAppVerbose) Enabled() bool {
	return bool(self)
}

func (self sidecarInAppVerbose) Info(args ...any) {
	if self {
		glog.Info(args...)
	}
}

func (self sidecarInAppVerbose) Infof(format string, args ...any) {
	if self {
		glog.Infof(format, args...)
	}
}
