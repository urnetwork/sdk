//go:build !ios_extension

package sdk

// connect_view_controller_network_retry.go -- after a failed connect, the
// connect screen tries again by itself when the network changes (owner,
// 2026-12-04).
//
// While the connection status is ConnectFailed, the apps show Retry. A network
// change the host reports (device_network_change.go) then schedules one
// automatic retry, which is the connect that Retry makes: Connect to the
// selected location. A change counts when the network comes back after there
// was none, when the device moves to another network, type or interface, and
// when the OS reports a change of the network's quality. Nothing is scheduled
// after the user's own disconnect, while connecting or connected, or while the
// account is out of balance, when the apps show Upgrade instead of Retry.
//
// The retry waits until the network has been quiet for SettleTimeout: a switch
// from Wi-Fi to cellular reports several changes within a second or two, and
// the retry should dial the network the device ends up on. A network that
// never goes quiet, such as a link estimate that keeps moving, still gets its
// retry MaxSettleTimeout after the first change. While the host says there is
// no network (TransportDelay.NoNetwork), the retry does not run; the network
// coming back is a change of its own and schedules it again.
//
// A network that keeps flapping must not cause a storm of connects. Automatic
// retries are at least MinInterval apart, and the gap doubles after each
// automatic retry, up to MaxInterval. The user's own connect, Retry among them,
// or a connection that succeeds starts the count over.
//
// The retry's state has its own lock, which is never held while the controller
// or the device is called. The clock is injected, so the tests set the times.

import (
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The defaults of connectNetworkRetrySettings.
const (
	// a network switch reports a burst of changes within a second or two
	defaultConnectNetworkRetrySettleTimeout = 2 * time.Second
	// a network that keeps changing waits no longer than this
	defaultConnectNetworkRetryMaxSettleTimeout = 10 * time.Second
	// at most one automatic retry per 10 s
	defaultConnectNetworkRetryMinInterval = 10 * time.Second
	// after repeated failures, at most one automatic retry per 5 minutes: 12
	// an hour, at most, from a network that keeps changing and never connects
	defaultConnectNetworkRetryMaxInterval = 5 * time.Minute
)

type connectNetworkRetrySettings struct {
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

func defaultConnectNetworkRetrySettings() *connectNetworkRetrySettings {
	return &connectNetworkRetrySettings{
		SettleTimeout:    defaultConnectNetworkRetrySettleTimeout,
		MaxSettleTimeout: defaultConnectNetworkRetryMaxSettleTimeout,
		MinInterval:      defaultConnectNetworkRetryMinInterval,
		MaxInterval:      defaultConnectNetworkRetryMaxInterval,
	}
}

// The time and the timer that the retry waits on: time.Now and time.AfterFunc,
// except in the tests.
type connectNetworkRetryClock struct {
	now func() time.Time
	// calls callback once timeout has passed, unless the returned stop is
	// called first
	afterFunc func(timeout time.Duration, callback func()) (stop func() bool)
}

func defaultConnectNetworkRetryClock() connectNetworkRetryClock {
	return connectNetworkRetryClock{
		now: time.Now,
		afterFunc: func(timeout time.Duration, callback func()) func() bool {
			return time.AfterFunc(timeout, callback).Stop
		},
	}
}

// The automatic retry of one connect view controller.
type connectNetworkRetry struct {
	stateLock sync.Mutex
	settings  *connectNetworkRetrySettings
	clock     connectNetworkRetryClock
	closed    bool
	// a network change came while the connect was failed, and the retry waits
	// for its time
	pending bool
	// the generation that failed, which the retry connects again
	pendingGeneration uint64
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
}

func newConnectNetworkRetry(settings *connectNetworkRetrySettings, clock connectNetworkRetryClock) *connectNetworkRetry {
	return &connectNetworkRetry{
		settings: settings,
		clock:    clock,
	}
}

// When the pending retry may run: SettleTimeout after the last change, or
// MaxSettleTimeout after the first if that is sooner, and not before the gap
// after the last automatic retry has passed. Must be called with stateLock.
func (self *connectNetworkRetry) dueTimeWithLock() time.Time {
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
func (self *connectNetworkRetry) intervalWithLock() time.Duration {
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
func (self *connectNetworkRetry) scheduleWithLock(connectViewController *ConnectViewController, now time.Time) {
	self.stopTimerWithLock()
	self.timerSequence += 1
	timerSequence := self.timerSequence
	self.stopTimer = self.clock.afterFunc(max(self.dueTimeWithLock().Sub(now), 0), func() {
		self.due(connectViewController, timerSequence)
	})
}

// Must be called with stateLock.
func (self *connectNetworkRetry) stopTimerWithLock() {
	if self.stopTimer != nil {
		self.stopTimer()
		self.stopTimer = nil
	}
}

// A network change, with the controller's state when it came. While the
// connect is failed it schedules the retry, or moves the scheduled one to
// SettleTimeout from now.
func (self *connectNetworkRetry) changed(
	connectViewController *ConnectViewController,
	change networkChange,
	failed bool,
	generation uint64,
) {
	scheduled := false
	var timeout time.Duration
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || !failed {
			return
		}
		now := self.clock.now()
		if !self.pending || self.pendingGeneration != generation {
			self.firstChangeTime = now
		}
		self.pending = true
		self.pendingGeneration = generation
		self.changeTime = now
		self.scheduleWithLock(connectViewController, now)
		scheduled = true
		timeout = max(self.dueTimeWithLock().Sub(now), 0)
	}()
	if scheduled {
		deviceLog(connectViewController.device).Infof(
			"[cvc]network change %s while the connect failed: retry in %s\n",
			change,
			timeout,
		)
	}
}

// The timer of the pending retry fired. The retry runs when nothing changed
// since: the same failed generation, the account in balance, and a network.
func (self *connectNetworkRetry) due(connectViewController *ConnectViewController, timerSequence uint64) {
	var generation uint64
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
			self.scheduleWithLock(connectViewController, now)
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

	log := deviceLog(connectViewController.device)
	location, ok := connectViewController.networkRetryLocation(generation)
	if !ok {
		return
	}
	if contractStatus := connectViewController.device.GetContractStatus(); contractStatus != nil && contractStatus.InsufficientBalance {
		log.Infof("[cvc]network retry skipped: out of balance\n")
		return
	}
	if delay := connectViewController.device.GetTransportDelay(); delay != nil && delay.NoNetwork {
		// the network coming back is a change, which schedules the retry again
		log.Infof("[cvc]network retry waits: no network\n")
		return
	}

	retryTime := self.clock.now()
	if !connectViewController.connect(location, &generation) {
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
	log.Infof("[cvc]network retry %d: connecting again after a network change\n", retryCount)
}

// The user's own connect, or a connection that succeeded: the count starts
// over, and a pending retry is dropped.
func (self *connectNetworkRetry) reset() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pending = false
	self.retryCount = 0
	self.retryTime = time.Time{}
	self.stopTimerWithLock()
}

// The connect is no longer failed: a pending retry is dropped, and the count
// stays.
func (self *connectNetworkRetry) cancel() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pending = false
	self.stopTimerWithLock()
}

func (self *connectNetworkRetry) close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	self.pending = false
	self.stopTimerWithLock()
}

// Subscribes the retry to the status and to the device's network changes.
// Called by the constructor, before the first status.
func (self *ConnectViewController) listenToNetworkChanges() {
	self.networkRetryStatusSub = self.AddConnectionStatusListener(connectionStatusCallback(self.networkRetryStatusChanged))
	if networkDevice, ok := self.device.(device); ok {
		self.networkChangeSub = networkDevice.addNetworkChangeListener(self)
	}
}

// The device's networkChangeListener.
func (self *ConnectViewController) networkChanged(change networkChange) {
	failed := false
	var generation uint64
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		failed = !self.closed && self.connected && self.connectionStatus == ConnectFailed
		generation = self.generation
	}()
	self.networkRetry.changed(self, change, failed, generation)
}

// Follows the status for the retry: a success starts the count over, and any
// status but failed drops a pending retry.
func (self *ConnectViewController) networkRetryStatusChanged() {
	switch self.GetConnectionStatus() {
	case ConnectFailed:
	case Connected:
		self.networkRetry.reset()
	default:
		self.networkRetry.cancel()
	}
}

// The location the retry connects to, while the generation that failed is
// still current and still failed.
func (self *ConnectViewController) networkRetryLocation(generation uint64) (*ConnectLocation, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.connected || self.generation != generation || self.connectionStatus != ConnectFailed {
		return nil, false
	}
	return self.selectedLocation, true
}

// Starts the generation of a connect. The user's gesture (retry nil) always
// does. The automatic retry does only while the generation it saw fail is
// current and still failed, checked under the lock that every gesture takes,
// so a disconnect or connect since then wins.
func (self *ConnectViewController) beginConnectGeneration(retry *uint64) bool {
	if retry == nil {
		self.beginGeneration(DestinationSet)
		return true
	}
	began := false
	locationMatchChanged := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || !self.connected || self.generation != *retry || self.connectionStatus != ConnectFailed {
			return
		}
		self.generation += 1
		self.connectionStatus = DestinationSet
		began = true
		if self.locationMatch != (connect.WindowLocationMatch{}) {
			self.locationMatch = connect.WindowLocationMatch{}
			locationMatchChanged = true
		}
	}()
	if began {
		self.connectionStatusChanged()
		self.postQuantumUnavailableUpdated()
	}
	if locationMatchChanged {
		self.locationMatchChanged()
	}
	return began
}

// beginLocalPreferenceGesture for a connect, with the retry's condition of
// beginConnectGeneration.
func (self *ConnectViewController) beginLocalPreferenceConnect(retry *uint64) (uint64, bool) {
	if retry == nil {
		return self.beginLocalPreferenceGesture()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.connected || self.generation != *retry || self.connectionStatus != ConnectFailed {
		return 0, false
	}
	self.generation += 1
	return self.generation, true
}

// A ConnectionStatusListener that calls back.
type connectionStatusCallback func()

func (self connectionStatusCallback) ConnectionStatusChanged() {
	self()
}
