//go:build !ios_extension && !js

package sdk

import (
	"context"
	"sync"
	"time"
)

// How long a look at a restore may take.
const sidecarAppRestoreLookTimeout = 10 * time.Second

// Where a restore from an export stands, for the app host: read from the store, which takes a while, so it is looked at beside
// the host and kept. Safe for concurrent use; a nil watch knows of none.
type sidecarAppRestoreWatch struct {
	source  sidecarStorageRestoreSource
	changed func()
	ctx     context.Context
	cancel  context.CancelFunc
	// asks for a look
	asks chan struct{}

	stateLock sync.Mutex
	held      string
}

// Calls changed when waitId changes, from start until close.
func newSidecarAppRestoreWatch(owner *Sidecar, changed func()) *sidecarAppRestoreWatch {
	return newSidecarAppRestoreWatchOf(owner.ctx, &sidecarStorageRestoreCoreSource{owner: owner}, changed)
}

func newSidecarAppRestoreWatchOf(ownerCtx context.Context, source sidecarStorageRestoreSource, changed func()) *sidecarAppRestoreWatch {
	ctx, cancel := context.WithCancel(ownerCtx)
	return &sidecarAppRestoreWatch{source: source, changed: changed, ctx: ctx, cancel: cancel, asks: make(chan struct{}, 1)}
}

// Once whoever hears changed can ask waitId.
func (self *sidecarAppRestoreWatch) start() {
	self.source.follow(self.ctx, self.ask)
	go self.run()
}

func (self *sidecarAppRestoreWatch) close() {
	if self != nil {
		self.cancel()
	}
}

func (self *sidecarAppRestoreWatch) ask() {
	select {
	case self.asks <- struct{}{}:
	default:
		// one is on its way, which sees what this one is about
	}
}

// SidecarWaitingRestore, SidecarWaitingRestoreWords, or "" where none has begun.
func (self *sidecarAppRestoreWatch) waitId() string {
	if self == nil {
		return ""
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.held
}

func (self *sidecarAppRestoreWatch) run() {
	for {
		isChanged, again := self.look(self.ctx)
		if isChanged {
			self.changed()
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.asks:
		case <-again:
		}
	}
}

// Whether waitId changed, and when to look again without being asked, nil for never. A store that can't be read now
// changes nothing.
func (self *sidecarAppRestoreWatch) look(ctx context.Context) (isChanged bool, again <-chan time.Time) {
	ctx, cancel := context.WithTimeout(ctx, sidecarAppRestoreLookTimeout)
	defer cancel()
	reading, err := self.source.reading(ctx)
	if err != nil {
		return false, time.After(time.Minute)
	}
	if wait, isSet := reading.nextLook(time.Now()); isSet {
		again = time.After(wait)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	before := self.held
	self.held = sidecarStorageRestoreWaitOf(reading)
	return self.held != before, again
}
