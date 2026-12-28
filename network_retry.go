//go:build !sidecar_page

package sdk

// network_retry.go -- a failed connect tries again by itself when the network
// changes (owner, 2026-12-04).
//
// The device runs this rule (device_local_network_retry.go), in the process
// that runs the tunnel, so it also runs while the app is in the background or
// closed. The connect screen does not retry on its own: it shows the device's
// connect, including a retry, so each device has one retrier.
//
// While the connect has failed, a network change schedules one retry. The
// retry waits until the network has been quiet for SettleTimeout: a switch from
// Wi-Fi to cellular reports several changes within a second or two, and the
// retry should dial the network the device ends up on. A network that never
// goes quiet, such as a link estimate that keeps moving, still gets its retry
// MaxSettleTimeout after the first change. While there is no network, the
// retry does not run; the network coming back is a change of its own and
// schedules it again.
//
// A network that keeps flapping must not cause a storm of connects. Automatic
// retries are at least MinInterval apart, and the gap doubles after each one,
// up to MaxInterval. The user's own connect, Retry among them, or a connect
// that succeeds starts the count over.
//
// The host reports a change from its own threads, often its ui thread, and a
// report must never wait on the device's state (DeviceLocal.SetOffline). So a
// report only notes the change. The retry's own goroutine (Run) then asks the
// device whether its connect has failed, which can wait on the device's state.
//
// The retry's state has its own lock, which is never held while the owner is
// called. The clock is injected, so the tests set the times.

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// The defaults of networkRetrySettings.
const (
	// a network switch reports a burst of changes within a second or two
	defaultNetworkRetrySettleTimeout = 2 * time.Second
	// a network that keeps changing waits no longer than this
	defaultNetworkRetryMaxSettleTimeout = 10 * time.Second
	// at most one automatic retry per 10 s
	defaultNetworkRetryMinInterval = 10 * time.Second
	// after repeated failures, at most one automatic retry per 5 minutes: 12
	// an hour, at most, from a network that keeps changing and never connects
	defaultNetworkRetryMaxInterval = 5 * time.Minute
)

type networkRetrySettings struct {
	// how long the network must be quiet before the retry runs. Zero or less
	// retries at the first change
	SettleTimeout time.Duration
	// the longest the retry waits for the network to go quiet, from the first
	// change. Zero or less: no limit
	MaxSettleTimeout time.Duration
	// the gap after the first automatic retry before the next one may run,
	// doubled after each automatic retry after that. Zero or less: no gap
	MinInterval time.Duration
	// the longest gap. Zero or less: the gap keeps doubling
	MaxInterval time.Duration
}

func defaultNetworkRetrySettings() *networkRetrySettings {
	return &networkRetrySettings{
		SettleTimeout:    defaultNetworkRetrySettleTimeout,
		MaxSettleTimeout: defaultNetworkRetryMaxSettleTimeout,
		MinInterval:      defaultNetworkRetryMinInterval,
		MaxInterval:      defaultNetworkRetryMaxInterval,
	}
}

// The time and the timer that the retry waits on: time.Now and time.AfterFunc,
// except in the tests.
type networkRetryClock struct {
	now func() time.Time
	// calls callback once timeout has passed, unless the returned stop is
	// called first
	afterFunc func(timeout time.Duration, callback func()) (stop func() bool)
}

func defaultNetworkRetryClock() networkRetryClock {
	return networkRetryClock{
		now: time.Now,
		// The stop also lets go of callback. The runtime can keep a stopped
		// timer, and all its function reaches, for the whole of its time: here
		// a closed device for up to MaxInterval.
		afterFunc: func(timeout time.Duration, callback func()) func() bool {
			held := &atomic.Pointer[func()]{}
			held.Store(&callback)
			timer := time.AfterFunc(timeout, func() {
				if callback := held.Load(); callback != nil {
					(*callback)()
				}
			})
			return func() bool {
				stopped := timer.Stop()
				held.Store(nil)
				return stopped
			}
		},
	}
}

// What the retry asks its owner, always without the retry's lock.
type networkRetryOwner struct {
	// the generation of the current connect, and whether it has failed in a
	// way a retry is for
	failed func() (generation int64, ok bool)
	// whether there is a network to retry on
	online func() bool
	// connects again if the generation that failed is still the current one,
	// and reports whether it did
	retry func(generation int64) bool
	log   connect.Logger
}

type networkRetry struct {
	stateLock sync.Mutex
	settings  *networkRetrySettings
	clock     networkRetryClock
	owner     networkRetryOwner
	closed    bool
	// a network change came while the connect was failed, and the retry waits
	// for its time
	pending bool
	// the generation that failed, which the retry connects again
	pendingGeneration int64
	// the first and the last network change of the pending retry
	firstChangeTime time.Time
	changeTime      time.Time
	// the automatic retries since the user's own connect or a success
	retryCount int
	// when the last automatic retry ran
	retryTime time.Time
	// counts the timers armed, so a timer that an earlier change armed does
	// nothing
	timerSequence uint64
	stopTimer     func() bool

	// the changes noted and not decided yet: the kind of the last one, and
	// the times of the first and the last
	noted         bool
	noteChange    networkChange
	firstNoteTime time.Time
	lastNoteTime  time.Time
	noteSequence  uint64
	// the notes Run has decided on, up to this noteSequence
	decidedSequence uint64
	// wakes Run for new notes
	noteWake chan struct{}
	// fires after each decision, for the tests
	decidedMonitor *connect.Monitor
}

func newNetworkRetry(settings *networkRetrySettings, clock networkRetryClock, owner networkRetryOwner) *networkRetry {
	return &networkRetry{
		settings:       settings,
		clock:          clock,
		owner:          owner,
		noteWake:       make(chan struct{}, 1),
		decidedMonitor: connect.NewMonitor(),
	}
}

// When the pending retry may run: SettleTimeout after the last change, or
// MaxSettleTimeout after the first if that is sooner, and not before the gap
// after the last automatic retry has passed. Must be called with stateLock.
func (self *networkRetry) dueTimeWithLock() time.Time {
	dueTime := self.changeTime.Add(max(self.settings.SettleTimeout, 0))
	if 0 < self.settings.MaxSettleTimeout {
		if latest := self.firstChangeTime.Add(self.settings.MaxSettleTimeout); latest.Before(dueTime) {
			dueTime = latest
		}
	}
	if 0 < self.retryCount {
		if earliest := self.retryTime.Add(self.intervalWithLock()); dueTime.Before(earliest) {
			dueTime = earliest
		}
	}
	return dueTime
}

// The gap after the last automatic retry: MinInterval after the first, then
// twice the gap before it for each one after, up to MaxInterval. Must be
// called with stateLock.
func (self *networkRetry) intervalWithLock() time.Duration {
	interval := self.settings.MinInterval
	if interval <= 0 {
		return 0
	}
	for range self.retryCount - 1 {
		if 0 < self.settings.MaxInterval && self.settings.MaxInterval <= interval {
			break
		}
		// past a day the gap no longer matters, and it cannot overflow
		if 24*time.Hour <= interval {
			break
		}
		interval *= 2
	}
	if 0 < self.settings.MaxInterval {
		interval = min(interval, self.settings.MaxInterval)
	}
	return interval
}

// Arms the timer for the pending retry's due time, in place of any timer armed
// before. Must be called with stateLock.
func (self *networkRetry) scheduleWithLock(now time.Time) {
	self.stopTimerWithLock()
	self.timerSequence += 1
	timerSequence := self.timerSequence
	self.stopTimer = self.clock.afterFunc(max(self.dueTimeWithLock().Sub(now), 0), func() {
		self.due(timerSequence)
	})
}

// Must be called with stateLock.
func (self *networkRetry) stopTimerWithLock() {
	if self.stopTimer != nil {
		self.stopTimer()
		self.stopTimer = nil
	}
}

// A network change, on the host's thread. It is only noted, under the retry's
// own lock, and Run decides on it: the host never waits on the device.
func (self *networkRetry) changed(change networkChange) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		now := self.clock.now()
		if !self.noted {
			self.firstNoteTime = now
		}
		self.noted = true
		self.noteChange = change
		self.lastNoteTime = now
		self.noteSequence += 1
	}()
	select {
	case self.noteWake <- struct{}{}:
	default:
		// a wake is pending, and its decision takes every note made by then
	}
}

// Run decides on the noted changes until ctx ends. The device starts it on
// its own goroutine and joins it as it closes.
func (self *networkRetry) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-self.noteWake:
		}
		self.decide()
	}
}

// Takes the changes noted so far. While the connect has failed they schedule
// the retry, or move the scheduled one to SettleTimeout after the last of
// them.
func (self *networkRetry) decide() {
	var change networkChange
	var firstNoteTime time.Time
	var lastNoteTime time.Time
	var noteSequence uint64
	noted := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		noted = self.noted
		change = self.noteChange
		firstNoteTime = self.firstNoteTime
		lastNoteTime = self.lastNoteTime
		noteSequence = self.noteSequence
		self.noted = false
	}()
	defer func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.decidedSequence = max(self.decidedSequence, noteSequence)
		self.decidedMonitor.NotifyAll()
	}()
	if !noted {
		return
	}

	// can wait on the device's state, which is why it runs here
	generation, failed := self.owner.failed()
	if !failed {
		return
	}
	scheduled := false
	var timeout time.Duration
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		if !self.pending || self.pendingGeneration != generation {
			self.firstChangeTime = firstNoteTime
		}
		self.pending = true
		self.pendingGeneration = generation
		self.changeTime = lastNoteTime
		now := self.clock.now()
		self.scheduleWithLock(now)
		scheduled = true
		timeout = max(self.dueTimeWithLock().Sub(now), 0)
	}()
	if scheduled && self.owner.log != nil {
		self.owner.log.Infof("[retry]network change %s while the connect failed: retry in %s\n", change, timeout)
	}
}

// The timer of the pending retry fired. The retry runs when nothing changed
// since: the same failed generation, still failed, and a network.
func (self *networkRetry) due(timerSequence uint64) {
	var generation int64
	run := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || !self.pending || timerSequence != self.timerSequence {
			return
		}
		now := self.clock.now()
		if now.Before(self.dueTimeWithLock()) {
			// a timer that fired early
			self.scheduleWithLock(now)
			return
		}
		self.pending = false
		self.stopTimer = nil
		generation = self.pendingGeneration
		run = true
	}()
	if !run {
		return
	}

	if currentGeneration, failed := self.owner.failed(); !failed || currentGeneration != generation {
		return
	}
	if !self.owner.online() {
		// the network coming back is a change, which schedules the retry again
		if self.owner.log != nil {
			self.owner.log.Infof("[retry]the retry waits: no network\n")
		}
		return
	}
	retryTime := self.clock.now()
	if !self.owner.retry(generation) {
		// the user acted first
		return
	}
	retryCount := 0
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.retryCount += 1
		self.retryTime = retryTime
		retryCount = self.retryCount
	}()
	if self.owner.log != nil {
		self.owner.log.Infof("[retry]retry %d: connecting again after a network change\n", retryCount)
	}
}

// The user's own connect or disconnect, or a connect that succeeded: the count
// starts over, and a pending retry is dropped.
func (self *networkRetry) reset() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pending = false
	self.retryCount = 0
	self.retryTime = time.Time{}
	self.stopTimerWithLock()
}

func (self *networkRetry) close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	self.pending = false
	self.stopTimerWithLock()
}
