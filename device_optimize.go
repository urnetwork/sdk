package sdk

// device_optimize.go -- Optimize: one tap, or a new window by itself, tests
// the connected providers and replaces the slow ones (owner, 2026-12-26: "the
// optimize button should run the speed test and remove slow providers in one
// tap", and "the first connect is a key moment for us to start with a high
// quality connection").
//
// It lives in the device (DeviceLocal), so it also runs with no screen open: a
// connection made from a tray, a widget or a shortcut. The apps draw what
// OptimizeViewController tells them (optimize_view_controller.go) and decide
// nothing. This file is the rules, as a core that is told the facts and asks
// for the actions, with no clock and no goroutine of its own;
// device_local_optimize.go runs it.
//
// The automatic run belongs to a window, not to what the person did: one for
// each (ConnectionGeneration, FormGeneration) of the window status. A single
// exit replaced, by the window or by Optimize, leaves both as they are. It
// starts once the window is full, no page is loading, and memory allows, and
// optimizeSettings bounds how often. A hosted device starts one only while
// somebody follows its status. A window that a bound skips is not made up for;
// only the short distance after a changed place or mode is waited for.
//
// A run is one speed check pass that proves what it says
// (device_local_speed_second_try.go), then the removal, then one short pass
// over the exits that replaced the removed ones, never a third:
//
//   - Nobody asked for the automatic run's data, so it has a hard bound, for a
//     run and for a day (device_local_speed_meter.go). It asks little of each
//     exit and ends a download once its result is clear, so it takes every
//     speed above optimizeFastBytesPerSecond as that speed: what the rest of a
//     download would have read then changes no verdict. When the day has no
//     data left for a test of every exit, the run asks for pings only and
//     removes only exits that do not answer.
//   - An exit goes when it does not work, or is slow by the shared rules
//     (provider_speed_rules.go) and not fast by itself
//     (optimizeFastLatencyMillis, optimizeFastBytesPerSecond). One that does
//     not serve the test has no speed to judge, which says nothing of how fast
//     it is, so its latency alone decides (optimizeSlow).
//   - At most MaxRemoveFraction of the tested exits go, the worst first, and
//     never below the connection's fewest providers. In a window of two one may
//     go while the other has just been measured as fast by itself.
//   - After a tap an exit goes at once, with the connections it has. The
//     automatic run cuts none: its exit takes no new connection from then on,
//     which counts as removed, and leaves once its own ended
//     (connect.RemoteUserNatMultiClient.RetireProvider). A tap whose test proves
//     anything removes those that are still leaving.
//   - They go a few at a time. The next go only when a replacement was added;
//     when none is in time, the rest stay. A window with a hard ceiling, as a
//     phone's, gets the replacement of a retired exit only once that may leave,
//     which the run does not wait for: there all go together, and the
//     replacements are not tested.
//   - Short of memory, as beside the limit of the iOS packet tunnel, an
//     automatic run ends. A tap's goes on one small step at a time, and stands
//     still while there is no memory for the next
//     (device_local_speed_memory.go).
//   - A pass that proved nothing, as on a slow or broken link of the device's
//     own, removes nothing.

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/urnetwork/connect"
)

// What Optimize shows (OptimizeStatus.State, OptimizeSnapshot.State). Untyped,
// as gomobile exports them.
const (
	// nothing: not connected, or nothing to choose between
	OptimizeStateHidden = "hidden"
	// nothing yet: the automatic run waits for the full window
	OptimizeStateWaiting = "waiting"
	// "Optimize"
	OptimizeStateReady = "ready"
	// a run, or the Advanced editor's own test
	OptimizeStateRunning = "running"
	// the run's result, for a moment
	OptimizeStateDone = "done"
)

// How a run ended (OptimizeStatus.Result), "" unless done.
const (
	OptimizeResultRemoved = "removed"
	OptimizeResultNone    = "none"
	// it proved nothing. Only after a tap
	OptimizeResultFailed = "failed"
)

// An exit this near and this fast stays, however fast the others are: it is
// slow only beside them, and replacing it wins the person nothing. Below 100 ms
// a page or a call does not feel delayed. 10 Mbit/s carries an HD video twice,
// and optimizeAutomaticExitByteCount can still prove it across a 100 ms round
// trip.
const (
	optimizeFastLatencyMillis  = 100
	optimizeFastBytesPerSecond = 10 * 1000 * 1000 / 8
)

// The fewest exits there is a choice between.
const optimizeMinProviderCount = 2

// The data of the automatic run: at most this much in one run, its second tries
// and replacements included, and in one day, headers counted; and what it asks
// of one exit. A run has 18 such downloads, enough for a full window of 12 and
// 6 more.
const (
	optimizeAutomaticRunByteCount  = ByteCount(10 * 1024 * 1024)
	optimizeAutomaticDayByteCount  = ByteCount(50 * 1024 * 1024)
	optimizeAutomaticExitByteCount = int64(512 * 1024)
)

type optimizeSettings struct {
	// optimizeMinProviderCount
	MinProviderCount int
	// A window that never reads full is taken as it stands once it has held
	// MinProviderCount exits this long. 20 s: past it the window waits for
	// exits that may not come. Not from its first exit: a device without
	// traffic is held to one for as long as that lasts (connect
	// ip_remote_multi_client_cold_hold.go).
	FillTimeout time.Duration
	// No page is loading: under QuietByteCount came from the network in
	// QuietDuration. A run waits for that at most QuietTimeout.
	QuietByteCount ByteCount
	QuietDuration  time.Duration
	QuietTimeout   time.Duration
	// How long a full window waits for the device's memory to allow a run.
	MemoryTimeout time.Duration
	// How long after it was full somebody may come to follow a hosted device
	// and its window still gets its run.
	UnattendedTimeout time.Duration
	// A run the host refuses is asked for again after HostBusyInterval and up
	// to HostBusySpread more, so that the windows that wait do not ask in step,
	// for at most HostBusyTimeout.
	HostBusyInterval time.Duration
	HostBusySpread   time.Duration
	HostBusyTimeout  time.Duration

	// The least time between two automatic runs, for the same place and mode,
	// and after a change of either, and the most in one day. A shaky mobile
	// link can start the window over many times an hour.
	SamePlaceInterval  time.Duration
	OtherPlaceInterval time.Duration
	MaxDayCount        int
	// The most data of one automatic run, and of a day's.
	RunByteCount ByteCount
	DayByteCount ByteCount
	// A window of only exits tested this recently has nothing to learn.
	TestedAge time.Duration

	// The download of each exit in an automatic run, and in a tap's.
	AutomaticDownloadSettings *speedDownloadSettings
	TapDownloadSettings       *speedDownloadSettings
	// What the two passes ask as proof.
	ProofSettings      *speedProofSettings
	ShortProofSettings *speedProofSettings

	// The share of the tested exits that may go in a run.
	MaxRemoveFraction float64
	// How long a removal waits for its replacements.
	ReplaceTimeout time.Duration
	// The longest a run takes.
	AutomaticTimeout time.Duration
	TapTimeout       time.Duration
	// The pings of a tap's run while memory is low
	// (device_local_speed_memory.go).
	LowPingSettings *connect.ExitMeasureSettings
	// While memory is low, a tap's run starts no step this long before its end,
	// so that the last one is over in time and the run ends with what it
	// measured. A second try takes at most 12 s, 6 to connect and 6 to read.
	LastStepTimeout time.Duration
	// Its last round of pings is given up this long before its end.
	EndMargin time.Duration
	// How long the result shows.
	DoneDuration time.Duration
	// How often a run is looked at.
	PollInterval time.Duration
}

func defaultOptimizeSettings() *optimizeSettings {
	shortProofSettings := defaultSpeedProofSettings()
	// a few new exits beside one known to be fast: each stands for itself
	shortProofSettings.MaxFailedFraction = 0
	shortProofSettings.SlowLinkExitCount = 0
	automaticDownloadSettings := defaultSpeedDownloadSettings()
	automaticDownloadSettings.ByteCount = optimizeAutomaticExitByteCount
	automaticDownloadSettings.ReadDuration = 1500 * time.Millisecond
	automaticDownloadSettings.Timeout = 6 * time.Second
	automaticDownloadSettings.Meter = defaultSpeedMeterSettings()
	// the Advanced editor's download, that also tells of a pause
	tapDownloadSettings := defaultSpeedDownloadSettings()
	tapDownloadSettings.Meter = defaultSpeedMeterSettings()
	tapDownloadSettings.Meter.EndsEarly = false
	return &optimizeSettings{
		MinProviderCount:          optimizeMinProviderCount,
		FillTimeout:               20 * time.Second,
		QuietByteCount:            32 * 1024,
		QuietDuration:             1 * time.Second,
		QuietTimeout:              20 * time.Second,
		MemoryTimeout:             2 * time.Minute,
		UnattendedTimeout:         60 * time.Second,
		HostBusyInterval:          10 * time.Second,
		HostBusySpread:            5 * time.Second,
		HostBusyTimeout:           2 * time.Minute,
		SamePlaceInterval:         10 * time.Minute,
		OtherPlaceInterval:        1 * time.Minute,
		MaxDayCount:               12,
		RunByteCount:              optimizeAutomaticRunByteCount,
		DayByteCount:              optimizeAutomaticDayByteCount,
		TestedAge:                 1 * time.Hour,
		AutomaticDownloadSettings: automaticDownloadSettings,
		TapDownloadSettings:       tapDownloadSettings,
		ProofSettings:             defaultSpeedProofSettings(),
		ShortProofSettings:        shortProofSettings,
		MaxRemoveFraction:         0.5,
		ReplaceTimeout:            15 * time.Second,
		AutomaticTimeout:          60 * time.Second,
		TapTimeout:                120 * time.Second,
		LowPingSettings: &connect.ExitMeasureSettings{
			SampleCount:   3,
			SampleTimeout: 3 * time.Second,
			Concurrency:   1,
		},
		LastStepTimeout: 15 * time.Second,
		EndMargin:       2 * time.Second,
		DoneDuration:    6 * time.Second,
		PollInterval:    250 * time.Millisecond,
	}
}

// The identity of a window (WindowStatus).
type optimizeWindow struct {
	connectionGeneration int64
	formGeneration       int64
}

// Since when a window has had a choice of exits, and has been full; zero when
// it has not.
type optimizeWindowTimes struct {
	window     optimizeWindow
	choiceTime time.Time
	filledTime time.Time
}

// Takes the window's exits and whether it is full. A new window begins anew,
// and a choice that is lost begins anew when it is back.
func (self *optimizeWindowTimes) note(now time.Time, window optimizeWindow, count int, minCount int, filled bool) {
	if self.window != window {
		*self = optimizeWindowTimes{window: window}
	}
	if count < minCount {
		self.choiceTime = time.Time{}
	} else if self.choiceTime.IsZero() {
		self.choiceTime = now
	}
	if filled && self.filledTime.IsZero() {
		self.filledTime = now
	}
}

// When the window counts as full, which may be ahead: once it says so, or has
// had a choice for fillTimeout. Zero when neither is in sight.
func (self optimizeWindowTimes) fullTime(fillTimeout time.Duration) time.Time {
	fullTime := self.filledTime
	if !self.choiceTime.IsZero() {
		if choiceFullTime := self.choiceTime.Add(fillTimeout); fullTime.IsZero() || choiceFullTime.Before(fullTime) {
			fullTime = choiceFullTime
		}
	}
	return fullTime
}

// The device as it stands at one step of the core.
type optimizeFacts struct {
	now time.Time
	// connected, through a window whose exits can be replaced: not to one
	// chosen provider, and not a window of one
	connected   bool
	replaceable bool
	window      optimizeWindow
	filled      bool
	// since when the window has what a run waits for
	windowTimes optimizeWindowTimes
	// the providers of the exits that take new connections, each once
	providerClientIds []connect.Id
	// the providers that a run by itself took out of new connections and that
	// still have some
	retiringClientIds []connect.Id
	// the connection's fewest providers, and how many may be replaced at once
	minKeep      int
	replaceCount int
	// a window at its hard ceiling: a retired exit's replacement comes only
	// once that may leave
	replacesLate bool
	// the place and the mode, for the least distance between two runs
	place               string
	insufficientBalance bool
	// what came from the network since the device started
	receivedByteCount ByteCount
	// whether memory allows a run to start by itself, and whether it ends one:
	// the brake is engaged, and a tap's run goes on in small steps
	memoryReady bool
	memoryOver  bool
	// too close to the limit for any step of a tap's run
	// (device_local_speed_memory.go)
	memoryFull bool
	// a hosted device, and since when somebody follows its status, zero for
	// nobody
	hosted     bool
	followTime time.Time
	// no run starts by itself, and none goes on (Device.SetAutomaticOptimize)
	automaticOff bool
	// the speed check's latest pass, nil for none
	pass *speedCheckPassView
}

// What the core asks of the device.
type optimizeActions interface {
	// asks the host for a run (DeviceLocalSettings.SpeedCheckGate); release
	// gives it back
	allow() (release func(), allowed bool)
	// starts a pass, and returns whether it is the one that runs
	startPass(options speedCheckPassOptions) bool
	// stops the pass of the run, if it runs
	stopPass(runId int64)
	// removes the provider at once and keeps it out for the day, as when the
	// person removes it
	removeProvider(providerClientId connect.Id)
	// takes the provider out of new connections, and out of the connection once
	// its own ended. It stays out for the connection
	retireProvider(providerClientId connect.Id)
	storeHistory(history optimizeHistory)
	newRunId() int64
	// a random time under most
	spread(most time.Duration) time.Duration
	// one line of a run that started, ended or was skipped, with counts and
	// reasons and no provider named
	log(line string)
}

// The automatic runs so far, kept across restarts of the process: a packet
// tunnel that the system stops and starts must not test at every start.
type optimizeHistory struct {
	LastMillis int64  `json:"last_millis,omitempty"`
	LastPlace  string `json:"last_place,omitempty"`
	// the day of LastMillis in utc, its runs, and their data: a run that has
	// not ended counts with all it may use
	Day          string    `json:"day,omitempty"`
	DayCount     int       `json:"day_count,omitempty"`
	DayByteCount ByteCount `json:"day_byte_count,omitempty"`
}

func optimizeDay(now time.Time) string {
	return now.UTC().Format(time.DateOnly)
}

// How long an automatic run for the place has to wait, and why it is skipped
// for good, "" when it is not. A time in the future is a clock set back, and
// says nothing.
func (self optimizeHistory) check(now time.Time, place string, settings *optimizeSettings) (wait time.Duration, skipReason string) {
	if self.LastMillis == 0 || now.UnixMilli() < self.LastMillis {
		return 0, ""
	}
	if self.Day == optimizeDay(now) && settings.MaxDayCount <= self.DayCount {
		return 0, "day_count"
	}
	elapsed := now.Sub(time.UnixMilli(self.LastMillis))
	switch {
	case self.LastPlace != place:
		return max(0, settings.OtherPlaceInterval-elapsed), ""
	case elapsed < settings.SamePlaceInterval:
		return 0, "same_place"
	default:
		return 0, ""
	}
}

// What the day has left of dayByteCount.
func (self optimizeHistory) remainingByteCount(now time.Time, dayByteCount ByteCount) ByteCount {
	if self.Day != optimizeDay(now) {
		return dayByteCount
	}
	return max(0, dayByteCount-self.DayByteCount)
}

// Adds a run that may use byteCount.
func (self optimizeHistory) add(now time.Time, place string, byteCount ByteCount) optimizeHistory {
	next := optimizeHistory{Day: optimizeDay(now)}
	if self.Day == next.Day {
		next.DayCount = self.DayCount
		next.DayByteCount = self.DayByteCount
	}
	next.LastMillis = now.UnixMilli()
	next.LastPlace = place
	next.DayCount += 1
	next.DayByteCount += byteCount
	return next
}

type optimizePhase int

const (
	// no run, and none waits
	optimizeIdle optimizePhase = iota
	// the window's automatic run waits
	optimizePending
	optimizeTesting
	optimizeReplacing
	optimizeShortTesting
	optimizeShortReplacing
	// the result shows
	optimizeDone
)

// The parts of a run's progress: the test, the replacements, the short pass.
const (
	optimizeTestShare    = 0.75
	optimizeReplaceShare = 0.10
	optimizeShortShare   = 0.15
)

// One run.
type optimizeRun struct {
	automatic bool
	startTime time.Time
	release   func()
	// a tap's run that was short of memory: some of its downloads are small
	lowMemory bool
	// the running or latest pass
	passRunId int64
	progress  float64
	// what an automatic run may use, nil for a tap. With no data left for a
	// test it asks for pings only
	budget          *speedByteBudget
	budgetByteCount ByteCount
	pingOnly        bool
	// what the passes proved, by provider, and every provider seen before the
	// phase's first removal
	measures map[connect.Id]providerSpeedMeasure
	known    map[connect.Id]bool
	// what still goes, the worst first, and how many went
	queue        []connect.Id
	queueCount   int
	removedCount int
	// the removals of the phase, and when the last of them were made while
	// their replacements are waited for, else zero
	phaseRemovedCount int
	batchTime         time.Time
}

// The rules of Optimize (see the file comment). Not safe for concurrent use:
// one goroutine steps it.
type optimizeCore struct {
	settings *optimizeSettings
	actions  optimizeActions
	history  optimizeHistory
	// when each provider was last tested
	testedTimes map[connect.Id]time.Time

	hasWindow bool
	window    optimizeWindow
	// the connection had a choice of exits, so the control shows until it ends
	shown bool
	phase optimizePhase
	// the pending run still waits for the window or a quiet moment, so nothing
	// is drawn; else it waits for longer, and the person may tap
	waiting bool
	// when the window came to have a choice of exits, when it was full, and
	// when all else allowed its run
	choiceTime  time.Time
	fullTime    time.Time
	allowedTime time.Time
	// when the host first refused the pending run, and when it is asked again
	hostBusyTime time.Time
	hostAskTime  time.Time
	// the last sample of the received bytes
	quietTime      time.Time
	quietByteCount ByteCount

	run *optimizeRun
	// the latest pass of a run, so one that ended is not taken for the
	// Advanced editor's
	ownRunId int64
	// the result that shows
	doneTime      time.Time
	doneAutomatic bool
	result        string
	removedCount  int
	// the Advanced editor's own test, whose progress shows
	otherRunId    int64
	otherProgress float64
	otherRunning  bool
}

func newOptimizeCore(settings *optimizeSettings, actions optimizeActions, history optimizeHistory) *optimizeCore {
	return &optimizeCore{
		settings:    settings,
		actions:     actions,
		history:     history,
		testedTimes: map[connect.Id]time.Time{},
	}
}

// Takes the facts, acts on them, and returns what shows and when to step
// again, 0 for not before something changes. tapped is a tap since the last
// step.
func (self *optimizeCore) step(facts *optimizeFacts, tapped bool) (OptimizeStatus, time.Duration) {
	self.follow(facts)
	if self.run != nil && !self.run.automatic && (facts.memoryOver || facts.memoryFull) {
		self.run.lowMemory = true
	}
	if self.available(facts) {
		self.followOther(facts)
		switch self.phase {
		case optimizePending:
			self.pending(facts)
		case optimizeDone:
			if self.settings.DoneDuration <= facts.now.Sub(self.doneTime) {
				self.phase = optimizeIdle
			}
		case optimizeTesting:
			self.testing(facts)
		case optimizeShortTesting:
			self.shortTesting(facts)
		case optimizeReplacing, optimizeShortReplacing:
			self.replacing(facts)
		}
		if tapped && self.canTap(facts) {
			self.start(facts, false)
		}
	} else {
		self.otherRunning = false
	}
	return self.status(facts), self.nextStep(facts)
}

// Whether nothing goes on that needs further steps: no run and no result that
// shows. What a hosted device then waits for is somebody to follow it.
func (self *optimizeCore) atRest() bool {
	return self.run == nil && !self.otherRunning && self.phase != optimizeDone
}

// Whether there is anything to optimize.
func (self *optimizeCore) available(facts *optimizeFacts) bool {
	return facts.connected && facts.replaceable && !facts.insufficientBalance
}

// Follows the window: a new one ends the old one's run, and has its own.
func (self *optimizeCore) follow(facts *optimizeFacts) {
	if !facts.connected || !facts.replaceable {
		self.end()
		self.hasWindow = false
		self.shown = false
		self.phase = optimizeIdle
		return
	}
	if !self.hasWindow || self.window != facts.window {
		self.end()
		if !self.hasWindow || self.window.connectionGeneration != facts.window.connectionGeneration {
			self.shown = false
		}
		self.hasWindow = true
		self.window = facts.window
		self.phase = optimizePending
		self.waiting = true
		self.choiceTime = time.Time{}
		self.fullTime = time.Time{}
		self.allowedTime = time.Time{}
		self.hostBusyTime = time.Time{}
		self.hostAskTime = time.Time{}
		self.quietTime = time.Time{}
	}
	if facts.insufficientBalance || facts.automaticOff && self.run != nil && self.run.automatic {
		// without a balance every exit stops carrying: what is measured says
		// nothing of them
		self.end()
	}
	if self.settings.MinProviderCount <= len(facts.providerClientIds) {
		self.shown = true
	}
}

// Ends the run with no result: its window is gone, or its test was stopped.
func (self *optimizeCore) end() {
	if run := self.run; run != nil {
		self.endRun()
		self.actions.log(fmt.Sprintf("end automatic=%t result=cut_off removed=%d", run.automatic, run.removedCount))
	}
}

// Ends the run, its pass with it. Must be called with a run.
func (self *optimizeCore) endRun() {
	run := self.run
	self.actions.stopPass(run.passRunId)
	run.release()
	self.run = nil
	self.phase = optimizeIdle
	if 0 < run.budgetByteCount {
		// the day gets back what the run did not use
		self.history.DayByteCount = max(0, self.history.DayByteCount-run.budgetByteCount+run.budget.end())
		self.actions.storeHistory(self.history)
	}
}

// Ends the run with its result. One that started by itself and proved nothing
// says nothing, nor does one of pings that all came back: it knows no speeds.
func (self *optimizeCore) finish(facts *optimizeFacts, result string) {
	run := self.run
	if run == nil {
		return
	}
	self.endRun()
	self.actions.log(fmt.Sprintf(
		"end automatic=%t result=%s removed=%d ms=%d",
		run.automatic, result, run.removedCount, facts.now.Sub(run.startTime).Milliseconds(),
	))
	if run.automatic && result == OptimizeResultFailed || run.pingOnly && result == OptimizeResultNone {
		return
	}
	self.phase = optimizeDone
	self.doneTime = facts.now
	self.doneAutomatic = run.automatic
	self.result = result
	self.removedCount = 0
	if result == OptimizeResultRemoved {
		self.removedCount = run.removedCount
	}
}

// Follows a pass that is not the run's: the Advanced editor's own test. It
// shows as a run, and the window needs none of its own after it.
func (self *optimizeCore) followOther(facts *optimizeFacts) {
	pass := facts.pass
	self.otherRunning = self.run == nil && pass != nil && pass.running && pass.runId != self.ownRunId
	if !self.otherRunning {
		return
	}
	if self.otherRunId != pass.runId {
		self.otherRunId = pass.runId
		self.otherProgress = 0
	}
	self.otherProgress = max(self.otherProgress, min(pass.progress, speedCheckProgressRunningMax))
	switch self.phase {
	case optimizePending:
		self.skip("other_test")
	case optimizeDone:
		self.phase = optimizeIdle
	}
}

// The window's automatic run is not to be, for the reason.
func (self *optimizeCore) skip(reason string) {
	self.phase = optimizeIdle
	self.actions.log("skip reason=" + reason)
}

// Starts the window's automatic run when everything allows it. Once the control
// shows, it stays.
func (self *optimizeCore) pending(facts *optimizeFacts) {
	now := facts.now
	settings := self.settings
	count := len(facts.providerClientIds)
	if count < settings.MinProviderCount {
		self.choiceTime = time.Time{}
		return
	}
	if facts.hosted {
		followTime := facts.followTime
		if followTime.IsZero() {
			followTime = now
		}
		fullTime := facts.windowTimes.fullTime(settings.FillTimeout)
		if !fullTime.IsZero() && settings.UnattendedTimeout <= followTime.Sub(fullTime) {
			self.skip("unattended")
			return
		}
		if facts.followTime.IsZero() {
			// nobody waits for a run by itself, so a tap needs not wait either
			self.waiting = false
			return
		}
	}
	if self.choiceTime.IsZero() {
		self.choiceTime = now
	}
	if self.fullTime.IsZero() {
		if !facts.filled && now.Sub(self.choiceTime) < settings.FillTimeout {
			return
		}
		self.fullTime = now
	}
	if facts.automaticOff {
		self.waiting = false
		return
	}
	sinceFull := now.Sub(self.fullTime)
	if self.allTested(facts) {
		self.skip("tested")
		return
	}
	wait, skipReason := self.history.check(now, facts.place, settings)
	if skipReason != "" {
		self.skip(skipReason)
		return
	}
	if 0 < wait {
		self.waiting = false
		return
	}
	if !facts.memoryReady {
		self.waiting = false
		if settings.MemoryTimeout <= sinceFull {
			self.skip("memory")
		}
		return
	}
	if !self.hostBusyTime.IsZero() {
		if settings.HostBusyTimeout <= now.Sub(self.hostBusyTime) {
			self.skip("host_busy")
			return
		}
		if now.Before(self.hostAskTime) {
			return
		}
	}
	if self.allowedTime.IsZero() {
		self.allowedTime = now
	}
	if !self.quiet(facts) && now.Sub(self.allowedTime) < settings.QuietTimeout {
		return
	}
	self.start(facts, true)
}

// Whether every exit of the window was tested lately.
func (self *optimizeCore) allTested(facts *optimizeFacts) bool {
	return !slices.ContainsFunc(facts.providerClientIds, func(providerClientId connect.Id) bool {
		testedTime, ok := self.testedTimes[providerClientId]
		return !ok || self.settings.TestedAge <= facts.now.Sub(testedTime)
	})
}

// Whether little came from the network since the sample before, which is at
// least QuietDuration old.
func (self *optimizeCore) quiet(facts *optimizeFacts) bool {
	if self.quietTime.IsZero() || facts.receivedByteCount < self.quietByteCount {
		self.quietTime = facts.now
		self.quietByteCount = facts.receivedByteCount
		return false
	}
	elapsed := facts.now.Sub(self.quietTime)
	if elapsed <= 0 || elapsed < self.settings.QuietDuration {
		return false
	}
	received := facts.receivedByteCount - self.quietByteCount
	self.quietTime = facts.now
	self.quietByteCount = facts.receivedByteCount
	return float64(received)*self.settings.QuietDuration.Seconds() < float64(self.settings.QuietByteCount)*elapsed.Seconds()
}

// Starts a run, which is the window's own: its automatic run waits no more,
// unless the host refuses that one for now.
func (self *optimizeCore) start(facts *optimizeFacts, automatic bool) {
	release, allowed := self.actions.allow()
	if !allowed && automatic {
		self.waiting = false
		if self.hostBusyTime.IsZero() {
			self.hostBusyTime = facts.now
		}
		self.hostAskTime = facts.now.Add(self.settings.HostBusyInterval + self.actions.spread(self.settings.HostBusySpread))
		return
	}
	self.phase = optimizeIdle
	maps.DeleteFunc(self.testedTimes, func(_ connect.Id, testedTime time.Time) bool {
		return self.settings.TestedAge <= facts.now.Sub(testedTime)
	})
	self.run = &optimizeRun{
		automatic: automatic,
		startTime: facts.now,
		release:   release,
		known:     map[connect.Id]bool{},
	}
	if !allowed {
		self.finish(facts, OptimizeResultFailed)
		return
	}
	if automatic {
		run := self.run
		byteCount := min(self.settings.RunByteCount, self.history.remainingByteCount(facts.now, self.settings.DayByteCount))
		testByteCount := ByteCount(len(facts.providerClientIds)) * speedDownloadCost(self.settings.AutomaticDownloadSettings.ByteCount)
		run.pingOnly = byteCount < min(testByteCount, self.settings.RunByteCount)
		if !run.pingOnly {
			run.budgetByteCount = byteCount
		}
		run.budget = newSpeedByteBudget(run.budgetByteCount)
		// before the first byte, so a process that is stopped in the middle
		// has counted them
		self.history = self.history.add(facts.now, facts.place, run.budgetByteCount)
		self.actions.storeHistory(self.history)
	}
	self.actions.log(fmt.Sprintf(
		"start automatic=%t exits=%d pings_only=%t data=%d",
		automatic, len(facts.providerClientIds), self.run.pingOnly, self.run.budgetByteCount,
	))
	if !self.startPass(facts.providerClientIds, self.settings.ProofSettings) {
		self.finish(facts, OptimizeResultFailed)
		return
	}
	self.phase = optimizeTesting
}

// Starts a pass of the run over the providers. Both passes of a run download
// the same amount, so what they measure compares.
func (self *optimizeCore) startPass(providerClientIds []connect.Id, proof *speedProofSettings) bool {
	self.run.passRunId = self.actions.newRunId()
	self.ownRunId = self.run.passRunId
	options := speedCheckPassOptions{
		runId:             self.run.passRunId,
		providerClientIds: slices.Clone(providerClientIds),
		proof:             proof,
		pingOnly:          self.run.pingOnly,
	}
	if self.run.automatic {
		downloadSettings := *self.settings.AutomaticDownloadSettings
		downloadSettings.Budget = self.run.budget
		options.downloadSettings = &downloadSettings
	} else {
		options.downloadSettings = self.settings.TapDownloadSettings
		options.gate = &speedStepGate{
			lowDownloadSettings: self.settings.AutomaticDownloadSettings,
			lowPingSettings:     self.settings.LowPingSettings,
			pollInterval:        self.settings.PollInterval,
			limitTime:           self.lastStepTime(),
			endTime:             self.run.startTime.Add(self.settings.TapTimeout - self.settings.EndMargin),
		}
	}
	return self.actions.startPass(options)
}

// When a run that is short of memory starts its last step.
func (self *optimizeCore) lastStepTime() time.Time {
	return self.run.startTime.Add(self.settings.TapTimeout - self.settings.LastStepTimeout)
}

// Whether the run has to end: its time is over, or the memory for one that
// nobody asked for. A tap's run goes on in small steps.
func (self *optimizeCore) over(facts *optimizeFacts) bool {
	elapsed := facts.now.Sub(self.run.startTime)
	if self.run.automatic {
		return facts.memoryOver || self.settings.AutomaticTimeout <= elapsed
	}
	return self.settings.TapTimeout <= elapsed
}

// Whether the run's removals are replaced only after it.
func (self *optimizeRun) replacesLate(facts *optimizeFacts) bool {
	return self.automatic && facts.replacesLate
}

func (self *optimizeRun) know(providerClientIds []connect.Id) {
	for _, providerClientId := range providerClientIds {
		self.known[providerClientId] = true
	}
}

func (self *optimizeRun) advance(progress float64) {
	self.progress = max(self.progress, min(progress, speedCheckProgressRunningMax))
}

// Follows the run's pass. Returns it once it completed, nil before that;
// ended when there is nothing to wait for, as it proved nothing, and stopped
// when that is because the person stopped it.
func (self *optimizeCore) followPass(facts *optimizeFacts, progressStart float64, progressShare float64) (pass *speedCheckPassView, ended bool, stopped bool) {
	pass = facts.pass
	if pass == nil || pass.runId != self.run.passRunId {
		return nil, true, false
	}
	self.run.advance(progressStart + progressShare*pass.progress)
	if pass.running {
		return nil, self.over(facts), false
	}
	unsettled := false
	for providerClientId, provider := range pass.providers {
		switch {
		case !provider.proven:
			unsettled = true
		case !self.run.pingOnly:
			self.testedTimes[providerClientId] = facts.now
		}
	}
	if pass.stopped && unsettled {
		return nil, true, true
	}
	return pass, pass.inconclusive != "", false
}

func (self *optimizeCore) testing(facts *optimizeFacts) {
	pass, ended, stopped := self.followPass(facts, 0, optimizeTestShare)
	switch {
	case stopped:
		self.end()
		return
	case ended:
		self.finish(facts, OptimizeResultFailed)
		return
	case pass == nil:
		return
	}
	run := self.run
	run.measures = map[connect.Id]providerSpeedMeasure{}
	for providerClientId := range pass.providers {
		run.known[providerClientId] = true
	}
	candidates := self.takeMeasures(facts, pass)
	if len(run.measures) == 0 {
		// it ended before it had measured any
		self.finish(facts, OptimizeResultFailed)
		return
	}
	maxCount := int(self.settings.MaxRemoveFraction * float64(len(run.measures)))
	run.queue = self.worst(candidates)
	run.queue = run.queue[:min(len(run.queue), maxCount)]
	run.queueCount = len(run.queue)
	self.phase = optimizeReplacing
	if !run.automatic && !run.lowMemory {
		self.removeRetiring(facts)
	}
	self.replacing(facts)
}

// Removes the exits that a run by itself left to their connections. Where the
// window had room, their replacements are among the tested ones; at its hard
// ceiling they come only now, and count as this phase's: all at once, so none
// is removed while memory is low.
func (self *optimizeCore) removeRetiring(facts *optimizeFacts) {
	run := self.run
	count := len(facts.retiringClientIds)
	if count == 0 {
		return
	}
	for _, providerClientId := range facts.retiringClientIds {
		self.actions.removeProvider(providerClientId)
	}
	run.removedCount += count
	if facts.replacesLate {
		run.know(facts.providerClientIds)
		run.queueCount += count
		run.phaseRemovedCount = count
		run.batchTime = facts.now
	}
}

func (self *optimizeCore) shortTesting(facts *optimizeFacts) {
	pass, ended, _ := self.followPass(facts, optimizeTestShare+optimizeReplaceShare, optimizeShortShare)
	if ended {
		self.finish(facts, OptimizeResultRemoved)
		return
	}
	if pass == nil {
		return
	}
	run := self.run
	maps.DeleteFunc(run.measures, func(providerClientId connect.Id, _ providerSpeedMeasure) bool {
		return !slices.Contains(facts.providerClientIds, providerClientId)
	})
	candidates := slices.DeleteFunc(self.takeMeasures(facts, pass), func(providerClientId connect.Id) bool {
		// only the replacements are judged; the rest had their turn
		return run.known[providerClientId]
	})
	run.know(candidates)
	run.queue = self.worst(candidates)
	run.queueCount = len(run.queue)
	run.phaseRemovedCount = 0
	self.phase = optimizeShortReplacing
	self.replacing(facts)
}

// Takes what the pass proved of the providers still in the window, and returns
// them.
func (self *optimizeCore) takeMeasures(facts *optimizeFacts, pass *speedCheckPassView) []connect.Id {
	providerClientIds := []connect.Id{}
	for providerClientId, provider := range pass.providers {
		if provider.proven && slices.Contains(facts.providerClientIds, providerClientId) {
			measure := provider.measure
			if self.run.automatic || self.run.lowMemory {
				measure.speedBytesPerSecond = min(measure.speedBytesPerSecond, optimizeFastBytesPerSecond)
			}
			self.run.measures[providerClientId] = measure
			providerClientIds = append(providerClientIds, providerClientId)
		}
	}
	return providerClientIds
}

// The candidates that go, the worst first, judged among all the run measured.
func (self *optimizeCore) worst(candidates []connect.Id) []connect.Id {
	measures := self.run.measures
	medians := providerSpeedMeasureMedians(slices.Collect(maps.Values(measures)))
	worst := slices.DeleteFunc(slices.Clone(candidates), func(providerClientId connect.Id) bool {
		measure := measures[providerClientId]
		if self.run.pingOnly {
			return measure.state != ProviderSpeedStateNoAnswer
		}
		return !optimizeSlow(measure, medians)
	})
	slices.SortFunc(worst, func(a connect.Id, b connect.Id) int {
		aSlowness, bSlowness := optimizeSlowness(measures[a], medians), optimizeSlowness(measures[b], medians)
		switch {
		case bSlowness < aSlowness:
			return -1
		case aSlowness < bSlowness:
			return 1
		default:
			return a.Cmp(b)
		}
	})
	return worst
}

// Whether the provider is slow enough to go. One that does not serve the test
// is judged by its latency, against the others' and by itself.
func optimizeSlow(measure providerSpeedMeasure, medians providerSpeedMedians) bool {
	if measure.legacy {
		return optimizeFastLatencyMillis < measure.latencyMillis &&
			speedCheckSlowLatencyFactor < optimizeSlowness(measure, medians)
	}
	return !optimizeFast(measure) && measure.slow(medians, speedCheckSlowLatencyFactor, speedCheckSlowSpeedFactor)
}

// How far past the rules the provider is (providerSpeedMeasure.slowness). One
// that does not serve the test ranks by its latency over the median. The shared
// order puts it before every slow one, for the Advanced editor.
func optimizeSlowness(measure providerSpeedMeasure, medians providerSpeedMedians) float64 {
	if !measure.legacy {
		return measure.slowness(medians)
	}
	if !measure.hasLatency || medians.latencyMillis <= 0 {
		return 0
	}
	return measure.latencyMillis / medians.latencyMillis
}

// Whether the provider works and is fast by itself.
func optimizeFast(measure providerSpeedMeasure) bool {
	return measure.hasLatency && measure.latencyMillis <= optimizeFastLatencyMillis &&
		measure.testedSpeed && optimizeFastBytesPerSecond <= measure.speedBytesPerSecond
}

// Removes the queue a few at a time, each time once the replacements of the
// last ones were added, then tests those, or ends.
func (self *optimizeCore) replacing(facts *optimizeFacts) {
	run := self.run
	short := self.phase == optimizeShortReplacing
	if run.phaseRemovedCount == 0 {
		// what joined before the phase's first removal replaces none of it
		run.know(facts.providerClientIds)
	}
	arrived := slices.DeleteFunc(slices.Clone(facts.providerClientIds), func(providerClientId connect.Id) bool {
		return run.known[providerClientId]
	})
	if !short && 0 < run.queueCount {
		run.advance(optimizeTestShare + optimizeReplaceShare*float64(min(len(arrived), run.phaseRemovedCount))/float64(run.queueCount))
	}
	if self.over(facts) {
		run.queue = nil
	} else if !run.batchTime.IsZero() && len(arrived) < run.phaseRemovedCount {
		if facts.now.Sub(run.batchTime) < self.settings.ReplaceTimeout {
			return
		}
		// no replacement came: the rest stay
		run.queue = nil
	}
	run.batchTime = time.Time{}

	// short of memory, a removal and the test of the replacements are steps too:
	// the apps open the removed exit's connections again at once, and the window
	// dials a replacement, before its memory comes back. When the time for steps
	// is over, the worst exit still goes if there is memory for it
	last := run.lowMemory && !facts.now.Before(self.lastStepTime())
	if run.lowMemory && facts.memoryFull && (0 < len(run.queue) || !short && 0 < len(arrived) && 0 < run.removedCount) {
		switch {
		case !last:
		case 0 < run.removedCount:
			self.finish(facts, OptimizeResultRemoved)
		default:
			// a slow exit was found and stays
			self.finish(facts, OptimizeResultFailed)
		}
		return
	}
	batch := self.nextBatch(facts)
	for _, providerClientId := range batch {
		if run.automatic {
			self.actions.retireProvider(providerClientId)
		} else {
			self.actions.removeProvider(providerClientId)
		}
	}
	run.phaseRemovedCount += len(batch)
	run.removedCount += len(batch)
	if 0 < len(batch) && !(short && len(run.queue) == 0) && !run.replacesLate(facts) && !last {
		run.batchTime = facts.now
		return
	}

	switch {
	case run.removedCount == 0:
		self.finish(facts, OptimizeResultNone)
	case short || last || len(arrived) == 0 || self.over(facts):
		self.finish(facts, OptimizeResultRemoved)
	default:
		self.startShort(facts, arrived)
	}
}

// Takes the next providers to remove from the queue.
func (self *optimizeCore) nextBatch(facts *optimizeFacts) []connect.Id {
	run := self.run
	run.queue = slices.DeleteFunc(run.queue, func(providerClientId connect.Id) bool {
		return !slices.Contains(facts.providerClientIds, providerClientId)
	})
	count := len(facts.providerClientIds)
	replaceCount := max(1, facts.replaceCount)
	if run.replacesLate(facts) {
		replaceCount = len(run.queue)
	}
	batchCount := min(len(run.queue), replaceCount, count-max(1, facts.minKeep))
	if batchCount <= 0 && 0 < len(run.queue) && count == 2 && facts.minKeep == 2 {
		// a window of two holds nothing beside its fewest: one may go while
		// the other is known to be good
		other := facts.providerClientIds[0]
		if other == run.queue[0] {
			other = facts.providerClientIds[1]
		}
		if optimizeFast(run.measures[other]) {
			batchCount = 1
		}
	}
	if batchCount <= 0 {
		run.queue = nil
		return nil
	}
	batch := slices.Clone(run.queue[:batchCount])
	run.queue = slices.Clone(run.queue[batchCount:])
	return batch
}

// Tests the replacements, beside the fastest exit the first pass found: what
// it measures now tells a slow exit from a link that got slow since.
func (self *optimizeCore) startShort(facts *optimizeFacts, arrived []connect.Id) {
	providerClientIds := slices.Clone(arrived)
	var reference connect.Id
	var referenceSpeed int64
	for _, providerClientId := range facts.providerClientIds {
		if measure, ok := self.run.measures[providerClientId]; ok && measure.testedSpeed && referenceSpeed < measure.speedBytesPerSecond {
			reference = providerClientId
			referenceSpeed = measure.speedBytesPerSecond
		}
	}
	if 0 < referenceSpeed {
		providerClientIds = append(providerClientIds, reference)
	}
	if !self.startPass(providerClientIds, self.settings.ShortProofSettings) {
		self.finish(facts, OptimizeResultRemoved)
		return
	}
	self.phase = optimizeShortTesting
}

// An exit that is still leaving counts as one there is a choice of: a tap
// removes it.
func (self *optimizeCore) canTap(facts *optimizeFacts) bool {
	return self.shown && self.available(facts) &&
		self.run == nil && !self.otherRunning &&
		(self.phase == optimizeIdle || self.phase == optimizePending && !self.waiting) &&
		0 < len(facts.providerClientIds) &&
		self.settings.MinProviderCount <= len(facts.providerClientIds)+len(facts.retiringClientIds)
}

func (self *optimizeCore) status(facts *optimizeFacts) OptimizeStatus {
	status := OptimizeStatus{
		Supported: true,
		State:     OptimizeStateHidden,
	}
	switch {
	case !self.shown || !self.available(facts):
	case self.run != nil:
		status.State = OptimizeStateRunning
		status.Automatic = self.run.automatic
		status.Progress = self.run.progress
		if self.phase == optimizeTesting && !self.run.pingOnly {
			// pings alone make no speed test for the Advanced editor to show
			status.TestRunId = self.run.passRunId
		}
	case self.otherRunning:
		status.State = OptimizeStateRunning
		status.Progress = self.otherProgress
	case self.phase == optimizeDone:
		status.State = OptimizeStateDone
		status.Automatic = self.doneAutomatic
		status.Result = self.result
		status.RemovedCount = self.removedCount
	case self.phase == optimizePending && self.waiting:
		status.State = OptimizeStateWaiting
	default:
		status.State = OptimizeStateReady
		status.CanTap = self.canTap(facts)
	}
	return status
}

// When to look again without being told of a change, 0 for never.
func (self *optimizeCore) nextStep(facts *optimizeFacts) time.Duration {
	settings := self.settings
	atLeast := func(wait time.Duration) time.Duration {
		return max(wait, settings.PollInterval)
	}
	switch {
	case !self.available(facts):
		return 0
	case self.run != nil, self.otherRunning:
		return settings.PollInterval
	case self.phase == optimizeDone:
		return atLeast(settings.DoneDuration - facts.now.Sub(self.doneTime))
	case self.phase != optimizePending:
		return 0
	case len(facts.providerClientIds) < settings.MinProviderCount:
		// the window tells of the next exit
		return 0
	case self.fullTime.IsZero():
		return atLeast(settings.FillTimeout - facts.now.Sub(self.choiceTime))
	case facts.automaticOff:
		return 0
	case facts.now.Before(self.hostAskTime):
		return atLeast(self.hostAskTime.Sub(facts.now))
	default:
		// a quiet moment, memory, or the distance to the last run
		return atLeast(settings.QuietDuration)
	}
}
