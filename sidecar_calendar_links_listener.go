//go:build !ios_extension && !js

// AN-7's native Calendar listener. A single refresh follows the original verified member and client generation
// while a listener is held. The local Calendar methods wake it after their successful mutations. A bounded refresh
// also reads changes that have reached this device from elsewhere. Each listener gets an invalidation on its first
// authorized read so the screen can catch up with changes during registration. Callbacks carry no link fields.

package sdk

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// Receives a link change or its initial catch-up on a Go thread. The screen can reread LinksForMember for its
// current member. A call already admitted can finish during Close.
type SidecarCalendarListener interface {
	OnLinksChanged()
}

// Refresh timing for the Calendar links while an app screen is observing them.
type sidecarCalendarLinksSettings struct {
	// The bound of each read of the native store, including verification.
	ReadTimeout time.Duration
	// How often the store is read for changes from another device. Non-positive uses local mutation wakes alone.
	RefreshInterval time.Duration
}

// The same cadence and read budget as the address book's refresh.
func defaultSidecarCalendarLinksSettings() *sidecarCalendarLinksSettings {
	return &sidecarCalendarLinksSettings{
		ReadTimeout:     30 * time.Second,
		RefreshInterval: 30 * time.Second,
	}
}

// The Core's native bound observation, or a source fixture.
type sidecarCalendarLinksObservation interface {
	Done() <-chan struct{}
	Read(ctx context.Context) (*sidecar.CalendarLinksSnapshot, error)
}

// Checks current native authority without scanning the store.
type sidecarCalendarLinksOpen func() (sidecarCalendarLinksObservation, error)

// The listener lifecycle owned by a single Calendar.
type sidecarCalendarLinksListeners struct {
	settings  *sidecarCalendarLinksSettings
	after     func(time.Duration) <-chan time.Time
	stateLock sync.Mutex
	closed    bool
	watch     *sidecarCalendarLinksWatch
	// A periodic read skips in-flight local writes of its own scope.
	localWrites map[sidecarCalendarLinksScope]int
}

// One attachment, which can be removed even after the watch is replaced.
type sidecarCalendarLinksListen struct {
	listener       SidecarCalendarListener
	pendingCatchUp bool
}

// The expected member and the Core's unique signal for its live client.
type sidecarCalendarLinksScope struct {
	memberId   sidecar.Id
	generation <-chan struct{}
}

// The shared native refresh for a member and client generation.
type sidecarCalendarLinksWatch struct {
	ctx         context.Context
	cancel      context.CancelFunc
	scope       sidecarCalendarLinksScope
	open        sidecarCalendarLinksOpen
	observation sidecarCalendarLinksObservation
	wake        chan struct{}
	// Checked under the Calendar's state lock.
	listeners     map[*sidecarCalendarLinksListen]struct{}
	completed     uint64
	writeSequence uint64
	// Owned by the refresh goroutine.
	revision     [32]byte
	haveRevision bool
}

// Builds the native listener state without starting a refresh.
func newSidecarCalendarLinksListeners() *sidecarCalendarLinksListeners {
	return &sidecarCalendarLinksListeners{
		settings: defaultSidecarCalendarLinksSettings(), after: time.After,
		localWrites: map[sidecarCalendarLinksScope]int{},
	}
}

// Adds a native listener for the verified member and running generation. Its first verified read lets the listener
// catch up. The Sub removes the listener, and the last removal ends the refresh. Reattach after a generation change.
func (self *SidecarCalendar) AddListener(expectedMemberId string, listener SidecarCalendarListener) (Sub, error) {
	return traceWithReturnError(func() (Sub, error) {
		memberId, err := sidecar.ParseId(expectedMemberId)
		if err != nil || memberId == (sidecar.Id{}) || listener == nil {
			return nil, errSidecarCalendarRequest
		}
		if err := self.ctx().Err(); err != nil {
			return nil, err
		}
		local, remote, err := self.backend()
		if err != nil {
			return nil, err
		}
		if remote != nil {
			return nil, ErrSidecarComputeNotBuilt
		}
		return self.linkListeners.add(self.ctx(), memberId, func() (sidecarCalendarLinksObservation, error) {
			return local.OpenCalendarLinksObservation(memberId)
		}, listener)
	})
}

// Retires the refresh as the SDK Sidecar closes its wrappers.
func (self *SidecarCalendar) close() {
	self.linkListeners.stateLock.Lock()
	defer self.linkListeners.stateLock.Unlock()
	self.linkListeners.closed = true
	if watch := self.linkListeners.watch; watch != nil {
		self.linkListeners.retireWithLock(watch)
	}
}

// Shares a worker with listeners for the same authorized scope. The Core gives each client generation its own
// cancellation signal, even where the committed binding number does not change.
func (self *sidecarCalendarLinksListeners) add(ctx context.Context, memberId sidecar.Id, open sidecarCalendarLinksOpen, listener SidecarCalendarListener) (Sub, error) {
	observation, err := open()
	if err != nil {
		return nil, err
	}
	scope := sidecarCalendarLinksScope{memberId: memberId, generation: observation.Done()}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || ctx.Err() != nil {
		return nil, context.Canceled
	}
	if scope.generation == nil {
		return nil, sidecar.ErrCalendarLinkRefused
	}
	select {
	case <-scope.generation:
		return nil, sidecar.ErrCalendarLinkRefused
	default:
	}
	watch := self.watch
	if watch != nil && (watch.scope != scope || !watch.live()) {
		self.retireWithLock(watch)
		watch = nil
	}
	listen := &sidecarCalendarLinksListen{listener: listener, pendingCatchUp: true}
	if watch == nil {
		watchCtx, cancel := context.WithCancel(ctx)
		watch = &sidecarCalendarLinksWatch{
			ctx: watchCtx, cancel: cancel, scope: scope, observation: observation, open: open,
			wake: make(chan struct{}, 1), listeners: map[*sidecarCalendarLinksListen]struct{}{},
		}
		self.watch = watch
		go func() { _ = trace(func() { self.run(watch) }) }()
	} else {
		watch.requestRefresh()
	}
	watch.listeners[listen] = struct{}{}
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(watch.listeners, listen)
		if self.watch == watch && len(watch.listeners) == 0 {
			self.retireWithLock(watch)
		}
	}), nil
}

// Cancels an old refresh without changing a newer one. The caller holds stateLock.
func (self *sidecarCalendarLinksListeners) retireWithLock(watch *sidecarCalendarLinksWatch) {
	if self.watch == watch {
		self.watch = nil
	}
	watch.cancel()
	clear(watch.listeners)
}

// Checks both the owner of the refresh and the original native generation.
func (self *sidecarCalendarLinksWatch) live() bool {
	if self.ctx.Err() != nil {
		return false
	}
	select {
	case <-self.scope.generation:
		return false
	default:
		return true
	}
}

// Rechecks consent and the committed original client before each deferred callback can begin.
func (self *sidecarCalendarLinksWatch) authorized() bool {
	if !self.live() {
		return false
	}
	observation, err := self.open()
	return err == nil && observation.Done() == self.scope.generation && self.live()
}

// Asks the refresh worker for another read without blocking its caller.
func (self *sidecarCalendarLinksWatch) requestRefresh() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Surrounds a local link mutation. An action without a listener at admission can wake a new listener's verified
// read. A known local completion stays with the scope it started in.
func (self *sidecarCalendarLinksListeners) mutate(call func() error) error {
	self.stateLock.Lock()
	original := self.watch
	if original != nil {
		self.localWrites[original.scope]++
		original.writeSequence++
	}
	self.stateLock.Unlock()
	succeeded := false
	defer func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if original != nil {
			if writes := self.localWrites[original.scope] - 1; writes > 0 {
				self.localWrites[original.scope] = writes
			} else {
				delete(self.localWrites, original.scope)
			}
		}
		watch := self.watch
		if !succeeded || watch == nil || !watch.live() {
			return
		}
		if original != nil {
			if watch.scope != original.scope {
				return
			}
			watch.completed++
		}
		watch.requestRefresh()
	}()
	err := call()
	succeeded = err == nil
	return err
}

// Establishes a baseline and rereads it after a local completion or at the configured cadence.
func (self *sidecarCalendarLinksListeners) run(watch *sidecarCalendarLinksWatch) {
	defer func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.retireWithLock(watch)
	}()
	for self.refresh(watch) {
		var wait <-chan time.Time
		if interval := self.settings.RefreshInterval; interval > 0 {
			wait = self.after(interval)
		}
		select {
		case <-watch.ctx.Done():
			return
		case <-watch.scope.generation:
			return
		case <-watch.wake:
		case <-wait:
		}
	}
}

// Reads and validates the revision before dispatch. A periodic read overlapping an app write is discarded so it
// cannot tell an intermediate state and then tell the same act again on completion.
func (self *sidecarCalendarLinksListeners) refresh(watch *sidecarCalendarLinksWatch) bool {
	self.stateLock.Lock()
	if self.watch != watch || !watch.live() {
		self.stateLock.Unlock()
		return false
	}
	completed, sequence := watch.completed, watch.writeSequence
	if completed == 0 && self.localWrites[watch.scope] > 0 {
		self.stateLock.Unlock()
		return true
	}
	self.stateLock.Unlock()

	ctx, cancel := context.WithTimeout(watch.ctx, self.settings.ReadTimeout)
	snapshot, err := watch.observation.Read(ctx)
	cancel()
	if errors.Is(err, sidecar.ErrCalendarLinkRefused) {
		return false
	}
	if err != nil || snapshot == nil {
		return watch.live()
	}

	self.stateLock.Lock()
	if self.watch != watch || !watch.live() {
		self.stateLock.Unlock()
		return false
	}
	if completed == 0 && watch.writeSequence != sequence {
		self.stateLock.Unlock()
		return true
	}
	changes := completed
	if completed == 0 && watch.haveRevision && watch.revision != snapshot.Revision {
		changes = 1
	}
	watch.revision, watch.haveRevision = snapshot.Revision, true
	watch.completed -= completed
	var listeners []*sidecarCalendarLinksListen
	for listen := range watch.listeners {
		if changes > 0 || listen.pendingCatchUp {
			listen.pendingCatchUp = false
			listeners = append(listeners, listen)
		}
	}
	self.stateLock.Unlock()

	for range max(changes, 1) {
		for _, listen := range listeners {
			if !watch.authorized() {
				return false
			}
			self.stateLock.Lock()
			_, attached := watch.listeners[listen]
			self.stateLock.Unlock()
			if !watch.live() {
				return false
			}
			if attached {
				_ = trace(listen.listener.OnLinksChanged)
			}
		}
	}
	return true
}
