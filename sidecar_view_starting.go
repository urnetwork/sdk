//go:build !ios_extension

package sdk

// sidecar_view_starting.go -- a read while the device still starts. After an unlock, a
// page's load or a set-up the core checks the network's log and opens the person's store,
// and until then no mail, vault or rule is there to read. That is no failure: the screen
// goes on loading, and what it asked for is read again as soon as the device is further.
// It is decided here for every controller (sidecarViewAsk), by where the device is and not
// by what an error says, on this device's own core and as a daemon answers it
// (sidecar/sidecar_starting.go).
//
// A start that doesn't get on, as with no connection, is a failure like any other, with
// Retry. What a screen shows as long as it is open is read again by itself once the start
// is through (sidecarViewAskShown).

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

const (
	// How long after a read the same one is made again while the device starts, where
	// nothing tells earlier that it is further, as a daemon doesn't: 1 s, a pause that a
	// person who waits hardly sees.
	sidecarViewStartInterval = 1 * time.Second
	// The same while the start doesn't get on: 10 s, since it may take long.
	sidecarViewStartWaitsInterval = 10 * time.Second
)

// Where a device is with its start, as a read's failure tells it. Keep these with
// sidecar.DaemonStartRuns and sidecar.DaemonStartWaits.
const (
	sidecarStartNone  = ""
	sidecarStartRuns  = "runs"
	sidecarStartWaits = "waits"
)

// In the ctx of an owner with a core of its own, what takes that core's start for a read
// that begins: a func() *sidecarViewCoreStart.
type sidecarViewCoreStartKey struct{}

// A core's start as a read that begins finds it.
type sidecarViewCoreStart struct {
	// closes once the start may be further
	changed <-chan struct{}
	// where the start is, by a failure of the read
	of func(err error) string
}

// In the ctx of a read, its *sidecarViewStart.
type sidecarViewStartKey struct{}

// What a read met of a device's start. For one read. Safe for concurrent use, since a
// source may ask several things at once.
type sidecarViewStart struct {
	core *sidecarViewCoreStart

	stateLock sync.Mutex
	// a sidecarStart* value, runs before waits
	met string
}

// Taken before a read begins, so that a failure which comes as the start ends is still
// known for one of the start.
func newSidecarViewStart(ctx context.Context) *sidecarViewStart {
	start := &sidecarViewStart{}
	if take, ok := ctx.Value(sidecarViewCoreStartKey{}).(func() *sidecarViewCoreStart); ok {
		start.core = take()
	}
	return start
}

func sidecarViewStartOf(ctx context.Context) *sidecarViewStart {
	start, _ := ctx.Value(sidecarViewStartKey{}).(*sidecarViewStart)
	return start
}

func (self *sidecarViewStart) in(ctx context.Context) context.Context {
	return context.WithValue(ctx, sidecarViewStartKey{}, self)
}

// Notes what a failure of the read, or of a part of it, says of the start.
func (self *sidecarViewStart) note(err error) {
	if self == nil || err == nil {
		return
	}
	met := sidecarStartOfRefusal(err)
	if met == sidecarStartNone && self.core != nil && !sidecarStartAnswered(err) {
		met = self.core.of(err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if met == sidecarStartRuns || self.met == sidecarStartNone {
		self.met = met
	}
}

// Where a daemon that refused with err is with its start.
func sidecarStartOfRefusal(err error) string {
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		return refusal.Start
	}
	return sidecarStartNone
}

// A server's own refusal, which is no part of every leg.
type sidecarServerAnswer interface {
	error
	serverAnswered()
}

// Whether err is an answer that the device's start changes nothing of: the network's own
// refusal, a locked vault, or no daemon.
func sidecarStartAnswered(err error) bool {
	var readError *sidecarReadError
	var status *connect.HttpStatusError
	var answer sidecarServerAnswer
	return sidecarIsOffline(err) || errors.As(err, &status) || errors.As(err, &answer) ||
		errors.As(err, &readError) && readError.state == SidecarReadLocked
}

func (self *sidecarViewStart) state() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.met
}

// Whether the read is to be made again before anything is shown of it: waits until the
// device may be further. False once ctx ended.
func (self *sidecarViewStart) again(ctx context.Context) bool {
	return self.state() == sidecarStartRuns && self.wait(ctx, sidecarViewStartInterval)
}

// Whether what is shown of the read is to be read again once the device started.
func (self *sidecarViewStart) waits() bool {
	return self.state() == sidecarStartWaits
}

func (self *sidecarViewStart) wait(ctx context.Context, interval time.Duration) bool {
	var changed <-chan struct{}
	if self.core != nil {
		changed = self.core.changed
	}
	select {
	case <-ctx.Done():
		return false
	case <-changed:
	case <-time.After(interval):
	}
	return ctx.Err() == nil
}

// For a read of no controller: makes it until the device started, or its failure is one to
// tell. read answers what it failed with, nil for nothing.
func sidecarReadStarted(ctx context.Context, read func(ctx context.Context) error) *sidecarViewStart {
	for {
		start := newSidecarViewStart(ctx)
		start.note(read(start.in(ctx)))
		if !start.again(ctx) {
			return start
		}
	}
}

// Closes once a read that failed since the start doesn't get on is to be made again, nil
// for any other.
func (self *sidecarViewStart) through(ctx context.Context) <-chan struct{} {
	if !self.waits() {
		return nil
	}
	through := make(chan struct{})
	go func() {
		if self.wait(ctx, sidecarViewStartWaitsInterval) {
			close(through)
		}
	}()
	return through
}

// Listens with listen, whose error is one of a device that doesn't tell of it, and makes it
// again while the device still starts. changed runs for one that listens late, since what
// came before was not heard. The Sub ends it.
func sidecarListenStarted(ctx context.Context, listen func() (Sub, error), changed func()) Sub {
	try := func() (Sub, *sidecarViewStart) {
		start := newSidecarViewStart(ctx)
		sub, err := listen()
		start.note(err)
		return sub, start
	}
	sub, start := try()
	if start.state() == sidecarStartNone {
		if sub == nil {
			sub = newSub(func() {})
		}
		return sub
	}
	listenCtx, cancel := context.WithCancel(ctx)
	go connect.HandleError(func() {
		for start.again(listenCtx) || start.waits() && start.wait(listenCtx, sidecarViewStartWaitsInterval) {
			sub, start = try()
			if sub != nil {
				context.AfterFunc(listenCtx, sub.Close)
				changed()
				return
			}
		}
	})
	return newSub(cancel)
}
