//go:build !sidecar_page

package sdk

// transport_connect.go -- how promptly the window transports connect, the
// connect half of the transport quality (transport_delay.go).
//
// The delay window reads only connections that are up: a transport still
// dialing publishes no delay stats, and a direction with no live sample reads
// 0 (connect/DELAY.md D4). So a device whose transports took a long time to
// connect, as on a weak cell signal, read normal operation the whole time
// (field report, 2026-11-07). This window reads the window transports'
// connect state instead.
//
// It holds the platform transports of one multi client generation, which the
// generator reports as it builds each one: the first transport of a window
// client, and every migration's and move's replacement
// (ApiMultiClientGeneratorSettings.PlatformTransportCreated). A transport is
//   - trying while it dials or waits out its own backoff
//     (PlatformTransportStateConnecting, less a wait for memory budget);
//   - connected while a connection of it has routes registered;
//   - otherwise held: its owner disabled it, its pinned family is away, a
//     client limit holds its dials, or it waits out the platform's refusal of
//     its dials, a 429 with Retry-After, a QUIC connection cap close, or a
//     refused key exchange or credential (PlatformTransportStateRefused). A
//     hold says nothing about the network, and a refusal came over a network
//     that reached the platform.
//
// The window stalls while at least one transport is trying and no more are
// connected than trying: nothing connected yet, every connection lost, or
// more of the window dialing than carrying. One transport stuck beside a
// working window, such as on a broken edge, is no stall. A stall reads the
// longest stretch in it without a transport connecting, from its start or
// from the last transport that connected in it. Counting from the last
// connect keeps connect's own dial pacing out of the reading: it spreads a
// burst of new dials over up to 10 s (ClientStrategy.NextConnectTime) and a
// lost connection's re-dial over ReconnectJitter, but on a working network
// the dials it lets through keep connecting, one at least every pacing step.
//
// A stall counts the time the device tried. During a stall the reader evaluates
// once a second, so a longer gap between two calls is one in which the process
// did not run, as the device slept or the host suspended it: it is taken out of
// the stall. Go's monotonic clock stops while a phone sleeps, but not while a
// Windows computer does, and nowhere while the process alone is suspended, so a
// stall open at such a pause would read all of it as it ends.
//
// The reading scores like a standing queue: 0 at or below the good stall, 1 at
// or above the bad stall, linear between. The transport delay window folds it
// into both directions, where the level's quantization and hysteresis apply,
// so an ongoing stall deepens the level as it grows. An ended stall longer
// than the good stall stays evidence for the window timeout after it ends, as
// a delay sample does, so connections that keep dropping and slowly
// reconnecting do not flap the level. A transport that starts an attempt
// after a stall ended and connects within the prompt connect timeout clears
// that stall sooner: connects are prompt again. A stall is the fallback's
// when at least one transport is connected and DNS carries every connected
// one (D10).
//
// The window also reads whether the device is on the fallback: DNS carries most
// of its connected transports, by the mode each transport elected. The delay
// window reads the samples of DNS-carried transports by it.
//
// Safe for concurrent use. The state is behind the window's own lock, under
// which only the transports' own state is read, so neither the generator's
// setup path nor a transport watcher ever waits on the device. The readings
// take the clock as an argument, so the tests construct the times
// (transport_connect_test.go); each transport's watcher stamps time.Now.

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The defaults of the DeviceLocalSettings connect fields, from the window
// transports' own connect timing (connect.DefaultPlatformTransportSettings,
// pinned by TestTransportConnectThresholdsFollowConnectDefaults).
const (
	// ReconnectTimeout: the span connect gives one dial attempt before it
	// paces the next. By then Auto has started H1, H3 and DNS, which start
	// ModeInitialDelay apart.
	defaultTransportDelayGoodConnectStall = 5 * time.Second
	// HttpConnectTimeout, WsHandshakeTimeout, QuicConnectTimeout and
	// QuicHandshakeTimeout: a stall this long outlasted a whole dial timeout.
	defaultTransportDelayBadConnectStall = 15 * time.Second
	// ModeInitialDelay: Auto's head start for its preferred carrier, inside
	// which a healthy connect lands.
	defaultTransportDelayPromptConnectTimeout = 2 * time.Second
	// The good stall: a pause shorter than it adds less than a level to a stall,
	// and five evaluations (transportDelayEvaluateInterval) are far past one that
	// is late on a busy device.
	defaultTransportDelaySuspendTimeout = defaultTransportDelayGoodConnectStall
)

// The view of a window platform transport the window reads.
// *connect.PlatformTransport is the one production implementation.
type transportConnectCarrier interface {
	State() connect.PlatformTransportState
	IsWaitingForBudget() bool
	// the elected carrier mode, TransportModeNone while nothing is connected
	ActiveMode() connect.TransportMode
	// closes on the next connect change; take it before reading State
	ConnectedNotify() <-chan struct{}
	// closes once the transport has closed
	Done() <-chan struct{}
}

// What the window holds of one transport.
type transportConnectCarrierState struct {
	// connected when last observed
	connected bool
	// when its current attempt began: when the generator built it, or when it
	// lost its last connection
	attemptStartTime time.Time
}

// One ended stall that is still evidence.
type transportConnectStall struct {
	// the longest stretch in the stall without a transport connecting
	longest  time.Duration
	endTime  time.Time
	fallback bool
}

// One reading of the window, which the transport delay window folds into
// both directions.
type transportConnectScore struct {
	// the stall reading that set the quality, 0 with none
	stall time.Duration
	// 0 (normal operation) to 1 (worst), unquantized
	quality float64
	// the stall that set the quality was the fallback's. false while the
	// quality is 0
	fallback bool
	// DNS carries most of the connected transports, as last read with any
	// connected: the device is on the fallback
	dnsCarried bool
}

// transportConnectWindow is the connect state of one multi client generation's
// window transports and the stalls it read in them.
type transportConnectWindow struct {
	ctx                  context.Context
	goodStall            time.Duration
	badStall             time.Duration
	promptConnectTimeout time.Duration
	// a gap this long between two calls during a stall is a pause of the
	// process. Zero or less takes out none
	suspendTimeout time.Duration
	// how long an ended stall stays evidence: the delay window's timeout
	timeout time.Duration
	// wakes the reader (DeviceLocal.notifyTransportDelay). Called outside the
	// lock, and must not block
	changed func()

	stateLock sync.Mutex
	closed    bool
	// the generation the window takes transports from, and the context its
	// watchers run under, canceled by the next reset
	generation       int64
	generationCtx    context.Context
	generationCancel context.CancelFunc
	carrierStates    map[transportConnectCarrier]*transportConnectCarrierState
	// the current stall: whether there is one, the later of its start and the
	// last connect in it, and its longest stretch before that
	stalled           bool
	stallProgressTime time.Time
	stallLongest      time.Duration
	// the last call that moved the window on, for its pauses
	resumeTime time.Time
	// whether DNS carries most of the connected transports, held while none is
	// connected
	dnsCarried bool
	// the ended stalls longer than the good stall, oldest first
	endedStalls []transportConnectStall

	// the transports the window's watcher observes: those track took for the
	// current generation and that have not closed. One watcher observes them
	// all (watchCarriers), running while there is one, as a watcher per
	// transport ran while its transport did
	watchedCarriers map[transportConnectCarrier]struct{}
	watcherRunning  bool
	// wakes the watcher to take a transport track added
	watchWake chan struct{}

	// the watcher, joined by wait
	watchers sync.WaitGroup
}

// Builds the window from the device settings. The stall thresholds and the
// prompt connect timeout are taken as set: a prompt timeout of zero or less
// clears no stall early. The evidence lasts the delay window's timeout, whose
// zero or less takes its default.
func newTransportConnectWindow(ctx context.Context, settings *DeviceLocalSettings, changed func()) *transportConnectWindow {
	timeout := settings.TransportDelayWindowTimeout
	if timeout <= 0 {
		timeout = defaultTransportDelayWindowTimeout
	}
	if changed == nil {
		changed = func() {}
	}
	return &transportConnectWindow{
		ctx:                  ctx,
		goodStall:            settings.TransportDelayGoodConnectStall,
		badStall:             settings.TransportDelayBadConnectStall,
		promptConnectTimeout: settings.TransportDelayPromptConnectTimeout,
		suspendTimeout:       settings.transportDelaySuspendTimeout,
		timeout:              timeout,
		changed:              changed,
		carrierStates:        map[transportConnectCarrier]*transportConnectCarrierState{},
		watchedCarriers:      map[transportConnectCarrier]struct{}{},
		watchWake:            make(chan struct{}, 1),
	}
}

// q_connect: 0 with no stall and at or below good, 1 at or above bad, and
// linear between them, as a standing queue scores.
func transportConnectStallQuality(stall time.Duration, goodStall time.Duration, badStall time.Duration) float64 {
	if stall <= 0 {
		return 0
	}
	return transportDelayQueueQuality(stall, goodStall, badStall)
}

// Starts the window over for a generation: every transport, the stall and the
// evidence are dropped, and the watcher stops watching the retired
// generation's transports.
func (self *transportConnectWindow) reset(generation int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.generationCancel != nil {
		self.generationCancel()
	}
	self.generation = generation
	self.generationCtx, self.generationCancel = context.WithCancel(self.ctx)
	self.carrierStates = map[transportConnectCarrier]*transportConnectCarrierState{}
	self.watchedCarriers = map[transportConnectCarrier]struct{}{}
	self.stalled = false
	self.stallLongest = 0
	self.dnsCarried = false
	self.endedStalls = nil
}

// Starts the stalls over at now and keeps the transports. The device's network
// came back, and the time the transports tried without one says nothing about
// it (DeviceLocal.SetOffline). A transport still trying starts its attempt now,
// so a stall from here on belongs to the new network.
func (self *transportConnectWindow) restartStalls(now time.Time) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.resumeWithLock(now)
	self.stalled = false
	self.stallLongest = 0
	self.endedStalls = nil
	for _, carrierState := range self.carrierStates {
		if !carrierState.connected {
			carrierState.attemptStartTime = now
		}
	}
	self.updateWithLock(now)
}

// Ends the window with the device: no transport is taken from here on and the
// watcher ends. wait joins it.
func (self *transportConnectWindow) close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	if self.generationCancel != nil {
		self.generationCancel()
	}
	self.carrierStates = map[transportConnectCarrier]*transportConnectCarrierState{}
	self.watchedCarriers = map[transportConnectCarrier]struct{}{}
	self.stalled = false
	self.endedStalls = nil
}

// Joins the watcher. Call after close.
func (self *transportConnectWindow) wait() {
	self.watchers.Wait()
}

// Takes a transport the generator just built for the generation and watches
// it until it closes or the generation retires. A transport of any other
// generation is dropped: a retired generator can still be building. Called on
// the generator's setup path, so it only takes the window's lock and starts
// or wakes the watcher.
func (self *transportConnectWindow) track(generation int64, carrier transportConnectCarrier) {
	start := false
	tracked := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || !self.addWithLock(generation, carrier, time.Now()) {
			return false
		}
		self.watchedCarriers[carrier] = struct{}{}
		if !self.watcherRunning {
			self.watcherRunning = true
			// under the lock with closed false, so the add cannot race wait
			self.watchers.Add(1)
			start = true
		}
		return true
	}()
	if !tracked {
		return
	}
	if start {
		go connect.HandleError(self.watchCarriers)
	} else {
		select {
		case self.watchWake <- struct{}{}:
		default:
		}
	}
	self.changed()
}

// Observes every watched transport on each of its connect changes until it
// closes or its generation retires, and ends once none is watched. For each
// transport it subscribes before it reads, first when it takes the transport
// and then after each change, so a change after a read wakes the next round,
// as a watcher of the transport's own did; every wake is a change of a
// transport's registered connections, a transport's close, a retired
// generation or a transport to take, so the loop never spins. One goroutine
// for the window, not one per transport.
func (self *transportConnectWindow) watchCarriers() {
	defer self.watchers.Done()
	// the connect notification of each transport, taken before its last read
	notifies := map[transportConnectCarrier]<-chan struct{}{}
	notifiesGeneration := int64(0)
	for {
		var generation int64
		var generationCtx context.Context
		carriers := []transportConnectCarrier{}
		watching := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed || len(self.watchedCarriers) == 0 {
				self.watcherRunning = false
				return false
			}
			generation = self.generation
			generationCtx = self.generationCtx
			for carrier := range self.watchedCarriers {
				carriers = append(carriers, carrier)
			}
			return true
		}()
		if !watching {
			return
		}
		if generation != notifiesGeneration {
			// a transport of the new generation is taken afresh, as a new
			// watcher took it
			clear(notifies)
			notifiesGeneration = generation
		}
		for carrier := range notifies {
			if !slices.Contains(carriers, carrier) {
				delete(notifies, carrier)
			}
		}
		for _, carrier := range carriers {
			if _, ok := notifies[carrier]; !ok {
				notifies[carrier] = carrier.ConnectedNotify()
				if self.observe(generation, carrier, time.Now()) {
					self.changed()
				}
			}
		}

		cases := make([]reflect.SelectCase, 0, 2+2*len(carriers))
		cases = append(
			cases,
			reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(generationCtx.Done())},
			reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(self.watchWake)},
		)
		for _, carrier := range carriers {
			cases = append(
				cases,
				reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(carrier.Done())},
				reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(notifies[carrier])},
			)
		}
		chosen, _, _ := reflect.Select(cases)
		if chosen < 2 {
			// the generation retired, or a transport to take: read the
			// watched transports again
			continue
		}
		carrier := carriers[(chosen-2)/2]
		if (chosen-2)%2 == 0 {
			// the transport closed
			delete(notifies, carrier)
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if generation == self.generation {
					delete(self.watchedCarriers, carrier)
				}
			}()
			if self.remove(generation, carrier, time.Now()) {
				self.changed()
			}
			continue
		}
		notifies[carrier] = carrier.ConnectedNotify()
		if self.observe(generation, carrier, time.Now()) {
			self.changed()
		}
	}
}

// Takes a transport of the generation at now, without a watcher, and reports
// whether the window kept it.
func (self *transportConnectWindow) add(generation int64, carrier transportConnectCarrier, now time.Time) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.closed && self.addWithLock(generation, carrier, now)
}

// Its first attempt starts now, and a transport that already connected
// connected now. Must be called with stateLock.
func (self *transportConnectWindow) addWithLock(generation int64, carrier transportConnectCarrier, now time.Time) bool {
	if carrier == nil || generation != self.generation || self.generationCtx == nil {
		return false
	}
	if _, ok := self.carrierStates[carrier]; ok {
		return false
	}
	self.resumeWithLock(now)
	carrierState := &transportConnectCarrierState{
		attemptStartTime: now,
	}
	self.carrierStates[carrier] = carrierState
	self.observeWithLock(carrier, carrierState, now)
	return true
}

// Reads the transport's connect state at now and reports whether the window
// holds it.
func (self *transportConnectWindow) observe(generation int64, carrier transportConnectCarrier, now time.Time) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if generation != self.generation {
		return false
	}
	carrierState, ok := self.carrierStates[carrier]
	if !ok {
		return false
	}
	self.resumeWithLock(now)
	self.observeWithLock(carrier, carrierState, now)
	return true
}

// Takes the time since the last call out of the current stall when the process
// did not run in it, before anything reads the stall at now. The caller is the
// first to run after the pause, whichever it is. Must be called with stateLock.
func (self *transportConnectWindow) resumeWithLock(now time.Time) {
	gap := transportConnectElapsed(self.resumeTime, now)
	self.resumeTime = now
	if self.stalled && 0 < self.suspendTimeout && self.suspendTimeout <= gap {
		self.stallProgressTime = self.stallProgressTime.Add(gap)
	}
}

// A connect is progress of the current stall, and when its attempt started
// after an ended stall and took no longer than the prompt connect timeout,
// that stall is no longer evidence. A lost connection starts the transport's
// next attempt. Must be called with stateLock.
func (self *transportConnectWindow) observeWithLock(
	carrier transportConnectCarrier,
	carrierState *transportConnectCarrierState,
	now time.Time,
) {
	connected := carrier.State() == connect.PlatformTransportStateConnected
	if connected != carrierState.connected {
		carrierState.connected = connected
		if connected {
			if self.stalled {
				self.stallLongest = max(self.stallLongest, transportConnectElapsed(self.stallProgressTime, now))
				self.stallProgressTime = now
			}
			if transportConnectElapsed(carrierState.attemptStartTime, now) <= self.promptConnectTimeout {
				attemptStartTime := carrierState.attemptStartTime
				self.endedStalls = slices.DeleteFunc(self.endedStalls, func(stall transportConnectStall) bool {
					return !stall.endTime.After(attemptStartTime)
				})
			}
		} else {
			carrierState.attemptStartTime = now
		}
	}
	self.updateWithLock(now)
}

// Drops a transport that closed and reports whether the window held it.
func (self *transportConnectWindow) remove(generation int64, carrier transportConnectCarrier, now time.Time) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if generation != self.generation {
		return false
	}
	if _, ok := self.carrierStates[carrier]; !ok {
		return false
	}
	self.resumeWithLock(now)
	delete(self.carrierStates, carrier)
	self.updateWithLock(now)
	return true
}

// Ages out the ended stalls older than the timeout and scores the window: the
// longest stall reading among the current stall, as it stands at now, and the
// live ended ones. Returns whether the caller must evaluate again while time
// passes: during a stall the reading grows, and ended stalls age out.
func (self *transportConnectWindow) evaluate(now time.Time) (transportConnectScore, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.resumeWithLock(now)
	self.updateWithLock(now)
	self.endedStalls = slices.DeleteFunc(self.endedStalls, func(stall transportConnectStall) bool {
		return !self.liveWithLock(stall.endTime, now)
	})
	score := transportConnectScore{
		dnsCarried: self.dnsCarried,
	}
	take := func(stall time.Duration, fallback bool) {
		switch {
		case score.stall < stall:
			score.stall = stall
			score.fallback = fallback
		case 0 < stall && score.stall == stall:
			// a reading the usual transports share is the user's network
			score.fallback = score.fallback && fallback
		}
	}
	if self.stalled {
		take(
			max(self.stallLongest, transportConnectElapsed(self.stallProgressTime, now)),
			self.fallbackWithLock(),
		)
	}
	for _, stall := range self.endedStalls {
		take(stall.longest, stall.fallback)
	}
	score.quality = transportConnectStallQuality(score.stall, self.goodStall, self.badStall)
	if score.quality <= 0 {
		score.fallback = false
	}
	return score, self.stalled || 0 < len(self.endedStalls)
}

// Counts the trying and connected transports at now, and those DNS carries, and
// moves the stall: one starts when at least one transport is trying and no more
// are connected than trying, and ends when that no longer holds. An ended stall
// longer than the good stall stays evidence. Must be called with stateLock.
func (self *transportConnectWindow) updateWithLock(now time.Time) {
	tryingCount := 0
	connectedCount := 0
	dnsCarriedCount := 0
	for carrier := range self.carrierStates {
		switch carrier.State() {
		case connect.PlatformTransportStateConnecting:
			// waiting for memory budget is the device's limit, not the
			// network's
			if !carrier.IsWaitingForBudget() {
				tryingCount += 1
			}
		case connect.PlatformTransportStateConnected:
			connectedCount += 1
			if transportModeDnsCarried(carrier.ActiveMode()) {
				dnsCarriedCount += 1
			}
		}
	}
	if 0 < connectedCount {
		self.dnsCarried = connectedCount < 2*dnsCarriedCount
	}
	stalled := 0 < tryingCount && connectedCount <= tryingCount
	switch {
	case stalled && !self.stalled:
		self.stalled = true
		self.stallProgressTime = now
		self.stallLongest = 0
	case !stalled && self.stalled:
		self.stalled = false
		longest := max(self.stallLongest, transportConnectElapsed(self.stallProgressTime, now))
		if self.goodStall < longest {
			self.endedStalls = append(self.endedStalls, transportConnectStall{
				longest:  longest,
				endTime:  now,
				fallback: self.fallbackWithLock(),
			})
		}
	}
}

// At least one transport is connected and DNS carries every connected one: a
// stall then waited on the fallback, not on the user's network (D10). Must be
// called with stateLock.
func (self *transportConnectWindow) fallbackWithLock() bool {
	connectedCount := 0
	for carrier := range self.carrierStates {
		if carrier.State() != connect.PlatformTransportStateConnected {
			continue
		}
		connectedCount += 1
		if !transportModeDnsCarried(carrier.ActiveMode()) {
			return false
		}
	}
	return 0 < connectedCount
}

// Whether a transport elected the fallback (D10).
func transportModeDnsCarried(mode connect.TransportMode) bool {
	return mode == connect.TransportModeH3Dns || mode == connect.TransportModeH3DnsPump
}

// The window's transports as a log line names them: the connected ones by the
// mode each elected, as "h1=7 h3=0 h3dns=1 h3dnspump=0", and the rest as trying
// or held.
func (self *transportConnectWindow) logText() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	modeCounts := map[connect.TransportMode]int{}
	tryingCount := 0
	heldCount := 0
	for carrier := range self.carrierStates {
		switch carrier.State() {
		case connect.PlatformTransportStateConnected:
			modeCounts[carrier.ActiveMode()] += 1
		case connect.PlatformTransportStateConnecting:
			tryingCount += 1
		default:
			heldCount += 1
		}
	}
	return fmt.Sprintf(
		"h1=%d h3=%d h3dns=%d h3dnspump=%d trying=%d held=%d",
		modeCounts[connect.TransportModeH1],
		modeCounts[connect.TransportModeH3],
		modeCounts[connect.TransportModeH3Dns],
		modeCounts[connect.TransportModeH3DnsPump],
		tryingCount,
		heldCount,
	)
}

// An ended stall is evidence while it ended less than the timeout ago on both
// the monotonic and the wall clock, as a delay sample is live
// (transportDelayWindow.live): the wall clock counts a sleep the monotonic
// clock skips. Must be called with stateLock.
func (self *transportConnectWindow) liveWithLock(endTime time.Time, now time.Time) bool {
	return now.Sub(endTime) < self.timeout &&
		now.Round(0).Sub(endTime.Round(0)) < self.timeout
}

// The time from start to now, on the monotonic clock when both carry it, which
// a phone's sleep stops (resumeWithLock has the rest). Never negative.
func transportConnectElapsed(start time.Time, now time.Time) time.Duration {
	return max(now.Sub(start), 0)
}
