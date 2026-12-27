//go:build !ios_extension && !sidecar_page

package sdk

// The Advanced editor's speed check (owner, 2026-12-07): "Test connected
// providers" measures each connected provider, the rows show every connected
// provider and each one's progress as the test runs, and "Remove slow
// providers" or a row's remove disconnects providers. The rules live here so
// every app shows the same rows and removes the same providers:
//
//   - A row for every connected provider, at once and always: the provider
//     list (Device.GetConnectedProviderLocations), so a provider removed there
//     or here leaves the rows as it leaves the list. Rows keep their order
//     while a test runs; a provider that joins goes to the end, and a test
//     starts in the provider list's order.
//   - A row's state (ProviderSpeedState*): waiting until the test reaches it,
//     testing_latency while its pings run, waiting again with its latency
//     until its download, testing_speed during the download, then done, or
//     no_answer when it answered no ping. Before any test every row waits; a
//     provider that joins during a test is not in it (InTest false): it waits
//     untested, and the next test measures it.
//   - What you see is the current state (owner, 2026-12-08: "once all the
//     providers you see have a result, the button should change from 'stop
//     testing' to 'test connected providers'"). A test measures the rows
//     present when it starts (InTest), and it ends the moment each of them
//     still present has a result, done or no_answer: GetRunning goes false
//     and the listener hears it. A row that leaves is not waited for, and
//     neither is one the device's pass does not measure, which leaves the
//     test, untested. The device's pass covers its window's exits as they
//     were when it started, some the rows do not show, and it is stopped
//     when the test ends, so nothing past the rows holds the test open.
//   - A test is one pass of the device's measurement
//     (Device.TestConnectedProvidersRun): timed pings through each exit, whose
//     median round trip is the provider's latency, then a download through
//     each exit in turn. The device reports each provider's progress on its
//     exits as the pass goes (Exit.Test*), and the view controller reads them
//     every PollInterval while the test runs, so a remote device needs no
//     more than the exits it reads. The listener fires on every change of the
//     rows: a state, a latency, a speed, a provider that comes or goes.
//   - Its own results only (owner, 2026-12-09: "Fix it properly"): each test
//     starts its pass with a run id of its own, the device tags the pass's
//     exits with it (Exit.TestRunId), and the test takes only the exits of its
//     run. A remote device's exits are its last read of them, which can still
//     hold an earlier pass, finished, right after the app opens with the
//     connection up or right after a stop: the test ended at once with that
//     pass's results. A device too old to have runs answers run 0, an unknown
//     run: the test then takes a pass with no run that started after the
//     test's baseline only once it has seen it running, so a finished pass it
//     never saw run, an earlier one, is never its own.
//   - A provider's speed is the test's download through its exit
//     (Exit.TestSpeedBytesPerSecond, device_local_speed_download.go); when
//     the download did not measure, once the test is done, what connect
//     measured it carrying lately (Exit.GoodputBytesPerSecond), and a provider
//     that carried nothing has no speed to show.
//   - Legacy (owner, 2026-12-09: "show them as speed test not supported, and
//     remove these legacy providers along with slow providers"): a provider
//     that does not serve the synthetic speed range, whose download's
//     connection was not answered or was refused (Exit.TestLegacy), is done at
//     once with its latency and Legacy, and no speed, goodput neither. The apps
//     show "Speed test not supported" in place of its speed. It is not slow,
//     and RemoveSlowProviders removes it with the slow ones.
//   - The ring of a download fills with its bytes only (owner, 2026-12-09:
//     "Fill on data only"): until the first byte the download connects
//     (Exit.TestSpeedConnecting) and its row shows the spinner, and a legacy
//     provider's ends at once, not supported.
//   - Slow, once a test is done: a provider that does not work, one that
//     answered no ping (no_answer) or whose test is done with no download
//     speed and not legacy (the download was cut off or measured too little;
//     owner, 2026-12-07: "a zero speed test provider should be removed"); and,
//     relative to the set, a latency over SlowLatencyFactor
//     (2) times the median latency, or a speed under SlowSpeedFactor (0.5)
//     times the median speed. Once any provider has a download, only downloads
//     compare: goodput measures what an exit carried, not what it can. A row
//     that shows goodput in place of a failed download still shows it, and is
//     slow. A provider the test did not reach (waiting) is never slow.
//   - Not connected (GetConnected false, the device's Device.GetConnectEnabled):
//     there is nothing to test. The apps show advanced_speed_connect_first in
//     place of the rows and disable the test; a test asked for while not
//     connected does not start, and one running when the device disconnects
//     ends. The listener fires when the connection comes or goes.
//   - Connected with no provider yet (no rows): nothing to test either. The
//     apps show conn_finding_providers in place of the rows and disable the
//     test; a test asked for does not start and leaves the list untested.
//   - What each row and the button draw is decided here, so the apps draw it
//     and derive nothing (CODESTYLE, SDK): a row's indicator, its ring's
//     progress and its second line's tone (ProviderSpeedResult.Indicator,
//     IndicatorProgress, Tone), and the button (GetButton). See
//     providerSpeedRowDrawing for the rule, which every app drew the same
//     way, and which a test's rows that joined during it extend: a dash, and
//     the faint line of a row never tested.
//   - StopTest stops a running test at once (the "Stop testing" button): the
//     device's pings and downloads cancel; a row whose test completed keeps
//     it, and is judged slow or not with the other completed rows; a row the
//     test did not complete waits again, with its latency when that was
//     measured and nothing it had not measured. Only completed rows are ever
//     slow, so RemoveSlowProviders acts only on them.
//   - RemoveProvider removes one provider from the connection, as the provider
//     list's remove does, and its row goes at once; during a test the device
//     skips the rest of its test. RemoveSlowProviders ("Remove slow and legacy
//     providers") removes the slow and the legacy ones: every one that does not
//     work (no answer, legacy, or done with no download speed), even below the
//     connection's fewest providers, as the window refills at once (owner,
//     2026-12-07: "Remove dead ones anyway"); and the merely slow ones, which
//     work, only down to the connection's fewest: Web and Streaming's minimum
//     window, else the default fewest (2). No answer goes first, then legacy
//     and no speed, then the slowest: the furthest above the latency median,
//     then the furthest under the speed median.
//
// Rows show where a provider is, never its carrier, address or network.

import (
	"context"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// fires on every change of the rows, and when a test starts or completes.
// Signal only: re-read GetRunning and GetResults. Called with no lock held.
type ProviderSpeedCheckListener interface {
	ProviderSpeedCheckChanged()
}

// A speed check row's indicator, at its right edge (ProviderSpeedResult.
// Indicator). Keep these untyped so gomobile exports them on every app
// platform.
const (
	// nothing: no test it is in runs, or it has its result
	ProviderSpeedIndicatorNone = "none"
	// a measurement in progress, filling from 0 to 1 (IndicatorProgress): its
	// latency, then its speed
	ProviderSpeedIndicatorRing = "ring"
	// in the running test, waiting for a measurement
	ProviderSpeedIndicatorSpinner = "spinner"
	// not in the running test: it joined during it, or the test's pass does
	// not measure it
	ProviderSpeedIndicatorDash = "dash"
)

// The tone of a speed check row's second line, its latency and speed
// (ProviderSpeedResult.Tone).
const (
	// the secondary text
	ProviderSpeedToneNormal = "normal"
	// never tested: it waits with no latency and no speed, and no test it is
	// in runs
	ProviderSpeedToneFaint = "faint"
	// it answered no ping, or a test found it slow
	ProviderSpeedToneWarning = "warning"
)

// The speed check's button (ProviderSpeedCheckViewController.GetButton).
const (
	// "Test connected providers"
	ProviderSpeedButtonTest = "test"
	// "Stop testing": a test runs
	ProviderSpeedButtonStop = "stop"
	// nothing to test: not connected, or no provider yet
	ProviderSpeedButtonDisabled = "disabled"
)

// One provider's row.
type ProviderSpeedResult struct {
	// the provider, as the provider list shows it
	ClientId *Id
	// where it is, as the provider list shows it; empty when unknown
	Country     string
	CountryCode string
	Region      string
	City        string
	// its state in the test, a ProviderSpeedState* value (see the file
	// comment)
	State string
	// the median round trip of the test's pings, in milliseconds, once
	// measured
	HasLatency    bool
	LatencyMillis float64
	// the test's download speed, in bytes per second, once measured
	HasSpeed            bool
	SpeedBytesPerSecond int64
	// The speed is at least that: the test read no further, as one short of
	// memory (device_local_speed_memory.go), and the apps say "or more".
	SpeedAtLeast bool
	// slow compared with the rest, once a test is done: RemoveSlowProviders
	// removes it
	Slow bool
	// How far along the test of its latency and of its speed is, 0 to 1:
	// live while State is testing_latency or testing_speed, never back, and 1
	// once the latency, or the speed, is known (the download ended, with or
	// without a speed). 0 for a measurement not started, and the speed's for
	// a provider with no answer.
	LatencyProgress float64
	SpeedProgress   float64
	// Whether the running test measures it: true for the rows present when
	// the test started, while it runs; false for a row that joined during the
	// test, which waits untested for the next one, and for every row while no
	// test runs. The apps show a spinner for a row in the test with no result
	// yet, and a dash for a waiting row that is not in it.
	InTest bool
	// What the row draws (providerSpeedRowDrawing): its indicator, a
	// ProviderSpeedIndicator* value; the ring's progress, 0 to 1, of the
	// measurement in progress, its latency's then its speed's, and 0 for any
	// other indicator; and its second line's tone, a ProviderSpeedTone*
	// value.
	Indicator         string
	IndicatorProgress float64
	Tone              string
	// The provider does not serve the speed test (see the file comment): its
	// test is done with no speed, and the apps show "Speed test not
	// supported" in place of it. RemoveSlowProviders removes it.
	Legacy bool

	// whether the speed is the test's download rather than goodput
	testedSpeed bool
	// its download connects: started, no byte yet (Exit.TestSpeedConnecting)
	speedConnecting bool
}

type ProviderSpeedResultList struct {
	exportedList[*ProviderSpeedResult]
}

func NewProviderSpeedResultList() *ProviderSpeedResultList {
	return &ProviderSpeedResultList{
		exportedList: *newExportedList[*ProviderSpeedResult](),
	}
}

type providerSpeedCheckSettings struct {
	// How often a running test reads the device's exits for the rows' progress.
	// The listener hears at most one change a read, so a quarter second shows
	// each change promptly and the progress at most four times a second.
	// Non-positive reads every 100 ms.
	PollInterval time.Duration
	// The longest a test waits for the device's pass: past the device's own
	// bound on a pass (deviceSpeedCheckSettings.PassTimeout, two minutes), so
	// the device ends a pass before the view controller gives up on it.
	// Non-positive waits until the view controller closes.
	Timeout time.Duration
	// Slow: a latency over this many times the median latency.
	SlowLatencyFactor float64
	// Slow: a speed under this fraction of the median speed.
	SlowSpeedFactor float64
}

func defaultProviderSpeedCheckSettings() *providerSpeedCheckSettings {
	return &providerSpeedCheckSettings{
		PollInterval:      250 * time.Millisecond,
		Timeout:           135 * time.Second,
		SlowLatencyFactor: speedCheckSlowLatencyFactor,
		SlowSpeedFactor:   speedCheckSlowSpeedFactor,
	}
}

// What the speed check reads of a device and asks of it. DeviceLocal and
// DeviceRemote both have it.
type providerSpeedCheckDevice interface {
	TestConnectedProvidersRun(runId int64) int64
	StopTestingConnectedProviders() bool
	GetExits() *ExitList
	GetConnectedProviderLocations() *ConnectedProviderLocationList
	AddConnectedProviderLocationChangeListener(listener ConnectedProviderLocationChangeListener) Sub
	GetConnectEnabled() bool
	AddConnectChangeListener(listener ConnectChangeListener) Sub
	GetPerformanceProfile() *PerformanceProfile
	RemoveConnectedProvider(clientId *Id)
}

// The Advanced editor's speed check. Safe for concurrent use.
type ProviderSpeedCheckViewController struct {
	ctx      context.Context
	cancel   context.CancelFunc
	device   providerSpeedCheckDevice
	settings *providerSpeedCheckSettings

	// serializes the refreshes, each a read of the device and its rows
	refreshLock sync.Mutex

	stateLock sync.Mutex
	// whether the device is connected (GetConnected)
	connected bool
	// its reads, which can overlap: each change is read off the device's call
	connectedReads numberedReads
	running        bool
	// each test's own, so a test's reads end with it
	testGeneration uint64
	// the latest run of Optimize that showed here
	joinedRunId int64
	// whether a test has completed
	tested bool
	// the running test's run, once the device answered (runStarted): its run
	// id, 0 for an unknown run, the pass of a device with none (see the file
	// comment). For an unknown run, the device's latest pass start before the
	// test, which its own pass starts after, and the start of the pass with no
	// run seen running since
	runStarted bool
	runId      int64
	// the running test follows a pass somebody else started, which its end
	// leaves alone (startTest)
	joined                  bool
	baselineStartedMillis   int64
	unknownRunStartedMillis int64
	// the rows the running test measures (InTest): those present when it
	// started, less any that left or that its pass does not measure
	testClientIds map[connect.Id]bool
	// whether the running test's pass has shown which providers it measures
	passSeen bool
	// the rows' providers in their order, and the rows
	order []connect.Id
	rows  map[connect.Id]*ProviderSpeedResult
	// the providers removed here, off the rows until the provider list no
	// longer has them
	removed map[connect.Id]bool

	listeners *connect.CallbackList[ProviderSpeedCheckListener]
	// the device's provider list, connection and Optimize listeners
	locationsSub Sub
	connectSub   Sub
	optimizeSub  Sub
}

// What the speed check reads of a device's Optimize (device_optimize.go),
// whose test of every exit shows here as a test.
type providerSpeedCheckOptimizeDevice interface {
	GetOptimizeStatus() *OptimizeStatus
	AddOptimizeStatusChangeListener(listener OptimizeStatusChangeListener) Sub
}

func newProviderSpeedCheckViewController(
	ctx context.Context,
	device Device,
	settings *providerSpeedCheckSettings,
) *ProviderSpeedCheckViewController {
	speedCheckDevice, _ := device.(providerSpeedCheckDevice)
	return newProviderSpeedCheckViewControllerWithDevice(ctx, speedCheckDevice, settings)
}

// A speed check of the device, its rows the device's providers from the start,
// and following the provider list as providers come and go.
func newProviderSpeedCheckViewControllerWithDevice(
	ctx context.Context,
	device providerSpeedCheckDevice,
	settings *providerSpeedCheckSettings,
) *ProviderSpeedCheckViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	self := &ProviderSpeedCheckViewController{
		ctx:       cancelCtx,
		cancel:    cancel,
		device:    device,
		settings:  settings,
		rows:      map[connect.Id]*ProviderSpeedResult{},
		removed:   map[connect.Id]bool{},
		listeners: connect.NewCallbackList[ProviderSpeedCheckListener](),
	}
	if device != nil {
		// listens before it reads, so a change in between is not missed
		self.locationsSub = device.AddConnectedProviderLocationChangeListener(providerSpeedCheckLocationsListener{self})
		self.connectSub = device.AddConnectChangeListener(providerSpeedCheckConnectListener{self})
		self.connectChanged()
		if optimizeDevice, ok := device.(providerSpeedCheckOptimizeDevice); ok {
			listener := providerSpeedCheckOptimizeListener{self}
			self.optimizeSub = optimizeDevice.AddOptimizeStatusChangeListener(listener)
			listener.OptimizeStatusChanged(optimizeDevice.GetOptimizeStatus())
		}
	}
	return self
}

// The device's connection coming and going, taken off the device's call.
type providerSpeedCheckConnectListener struct {
	speedCheck *ProviderSpeedCheckViewController
}

func (self providerSpeedCheckConnectListener) ConnectChanged(connectEnabled bool) {
	speedCheck := self.speedCheck
	if speedCheck.ctx.Err() != nil {
		return
	}
	go connect.HandleError(speedCheck.connectChanged)
}

// Takes the device's connection as it stands: a disconnect ends a running
// test; the rows follow the provider list.
func (self *ProviderSpeedCheckViewController) connectChanged() {
	read := func() uint64 {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.connectedReads.begin()
	}()
	connected := self.device.GetConnectEnabled()
	connectedChanged, endTest, generation := func() (bool, bool, uint64) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.connectedReads.stores(read) {
			return false, false, 0
		}
		changed := self.connected != connected
		self.connected = connected
		return changed, !connected && self.running, self.testGeneration
	}()
	if endTest {
		self.complete(generation, nil)
	}
	rowsChanged := self.refresh(false)
	if connectedChanged || rowsChanged {
		self.changed()
	}
}

// A run of Optimize that tests every exit shows as a test, its rows filling
// as in one started here. The device runs one pass at a time, so there is no
// other test it could be taken for.
type providerSpeedCheckOptimizeListener struct {
	speedCheck *ProviderSpeedCheckViewController
}

func (self providerSpeedCheckOptimizeListener) OptimizeStatusChanged(status *OptimizeStatus) {
	speedCheck := self.speedCheck
	if status == nil || status.TestRunId == 0 || speedCheck.ctx.Err() != nil || !speedCheck.joinsRun(status.TestRunId) {
		return
	}
	runId := status.TestRunId
	go connect.HandleError(func() {
		speedCheck.startTest(runId, func() int64 {
			return runId
		})
	})
}

// Whether the run is one to join: not one joined before, whose end here can
// come before the device's.
func (self *ProviderSpeedCheckViewController) joinsRun(runId int64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.joinedRunId == runId {
		return false
	}
	self.joinedRunId = runId
	return true
}

// The provider list's changes, refreshed off the device's call.
type providerSpeedCheckLocationsListener struct {
	speedCheck *ProviderSpeedCheckViewController
}

func (self providerSpeedCheckLocationsListener) ConnectedProviderLocationsChanged() {
	speedCheck := self.speedCheck
	if speedCheck.ctx.Err() != nil {
		return
	}
	go connect.HandleError(func() {
		if speedCheck.refresh(false) {
			speedCheck.changed()
		}
	})
}

func (self *ProviderSpeedCheckViewController) Start() {}

func (self *ProviderSpeedCheckViewController) Stop() {}

func (self *ProviderSpeedCheckViewController) Close() {
	self.cancel()
	if self.locationsSub != nil {
		self.locationsSub.Close()
	}
	if self.connectSub != nil {
		self.connectSub.Close()
	}
	if self.optimizeSub != nil {
		self.optimizeSub.Close()
	}
}

func (self *ProviderSpeedCheckViewController) AddListener(listener ProviderSpeedCheckListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

func (self *ProviderSpeedCheckViewController) changed() {
	for _, listener := range self.listeners.Get() {
		connect.HandleError(listener.ProviderSpeedCheckChanged)
	}
}

// Whether the device is connected. While it is not there is nothing to test:
// the apps show advanced_speed_connect_first in place of the rows and disable
// the test (see the file comment).
func (self *ProviderSpeedCheckViewController) GetConnected() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connected
}

// Whether a test is running: from its start until every row in it has a
// result, it is stopped, or the device's pass ends. The button reads "Stop
// testing" while it runs.
func (self *ProviderSpeedCheckViewController) GetRunning() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.running
}

// Whether a test has completed.
func (self *ProviderSpeedCheckViewController) GetTested() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.tested
}

// A row for every connected provider, in the rows' order (see the file
// comment).
func (self *ProviderSpeedCheckViewController) GetResults() *ProviderSpeedResultList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	results := NewProviderSpeedResultList()
	for _, row := range self.orderedRowsWithLock() {
		cloned := *row
		cloned.ClientId = cloneId(row.ClientId)
		cloned.Indicator, cloned.IndicatorProgress, cloned.Tone = providerSpeedRowDrawing(row, self.running)
		results.Add(&cloned)
	}
	return results
}

// What a row draws, with a test running or not; the same rule Android,
// Apple, Windows and Linux each drew (owner, 2026-12-07: "when any
// meausrement is in progress, show the spinner for that measurement. when
// there is no active measurement and a pending value, show the indefinite
// spinner"), with a test's rows that joined during it:
//
//   - the indicator: the ring while its latency, then its speed, is measured,
//     at that measurement's progress, the spinner in its place while its
//     download connects, with no byte yet; the spinner while a test it is in
//     runs and it waits with a value to come; the dash while a test runs that
//     it is not in; else none. A state this build does not know waits.
//   - the tone: warning when it answered no ping, or its test is done and it
//     is slow or legacy; faint when it was never tested, waiting with no
//     latency and no speed while no test it is in runs; else normal.
func providerSpeedRowDrawing(row *ProviderSpeedResult, running bool) (indicator string, indicatorProgress float64, tone string) {
	indicator = ProviderSpeedIndicatorNone
	waiting := false
	switch row.State {
	case ProviderSpeedStateTestingLatency:
		indicator = ProviderSpeedIndicatorRing
		indicatorProgress = min(max(row.LatencyProgress, 0), 1)
	case ProviderSpeedStateTestingSpeed:
		if row.speedConnecting {
			// no byte yet: nothing to fill
			indicator = ProviderSpeedIndicatorSpinner
		} else {
			indicator = ProviderSpeedIndicatorRing
			indicatorProgress = min(max(row.SpeedProgress, 0), 1)
		}
	case ProviderSpeedStateDone, ProviderSpeedStateNoAnswer:
	default:
		waiting = true
		switch {
		case !running:
		case !row.InTest:
			indicator = ProviderSpeedIndicatorDash
		case !row.HasLatency || !row.HasSpeed:
			indicator = ProviderSpeedIndicatorSpinner
		}
	}
	switch {
	case row.State == ProviderSpeedStateNoAnswer,
		row.State == ProviderSpeedStateDone && (row.Slow || row.Legacy):
		tone = ProviderSpeedToneWarning
	case waiting && !row.HasLatency && !row.HasSpeed && !(running && row.InTest):
		tone = ProviderSpeedToneFaint
	default:
		tone = ProviderSpeedToneNormal
	}
	return
}

// The button, a ProviderSpeedButton* value: stop while a test runs, so the
// moment every row of the test has a result it reads test again; disabled with
// nothing to test, not connected or no provider yet; else test.
func (self *ProviderSpeedCheckViewController) GetButton() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	switch {
	case self.running:
		return ProviderSpeedButtonStop
	case self.device == nil || !self.connected || len(self.order) == 0:
		return ProviderSpeedButtonDisabled
	default:
		return ProviderSpeedButtonTest
	}
}

// Must be called with stateLock.
func (self *ProviderSpeedCheckViewController) orderedRowsWithLock() []*ProviderSpeedResult {
	rows := make([]*ProviderSpeedResult, 0, len(self.order))
	for _, providerId := range self.order {
		if row := self.rows[providerId]; row != nil {
			rows = append(rows, row)
		}
	}
	return rows
}

// Whether any row is slow or legacy: "Remove slow and legacy providers" has
// something to do.
func (self *ProviderSpeedCheckViewController) GetHasSlowProviders() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.ContainsFunc(self.orderedRowsWithLock(), func(row *ProviderSpeedResult) bool {
		return row.Slow || row.Legacy
	})
}

// Starts a test, unless one runs, the device is not connected, or it has no
// connected provider to test: the "Test connected providers" button. A test
// that does not start leaves the list as it was, untested if it was.
func (self *ProviderSpeedCheckViewController) TestConnectedProviders() {
	if self.device == nil {
		return
	}
	// positive, and the test's own
	runId := rand.Int64N(math.MaxInt64) + 1
	self.startTest(runId, func() int64 {
		return self.device.TestConnectedProvidersRun(runId)
	})
}

// Starts a test of the pass that startRun starts or names: startRun returns
// the run of the pass that then runs, as Device.TestConnectedProvidersRun
// answers for runId. A pass another started, or that Optimize runs, is
// followed and not stopped once the rows here have their results: it may have
// more to measure.
func (self *ProviderSpeedCheckViewController) startTest(runId int64, startRun func() int64) {
	if self.device == nil || !self.GetConnected() {
		return
	}
	locations := self.device.GetConnectedProviderLocations().getAll()
	if !self.hasProviderToTest(locations) {
		return
	}
	// the device's passes as they read before this one, for a device with no
	// runs: its own starts after
	var baselineStartedMillis int64
	for _, exit := range self.device.GetExits().getAll() {
		if exit != nil {
			baselineStartedMillis = max(baselineStartedMillis, exit.TestStartedMillis)
		}
	}
	var generation uint64
	started := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.running || self.ctx.Err() != nil {
			return false
		}
		self.running = true
		self.testGeneration += 1
		generation = self.testGeneration
		self.runStarted = false
		self.runId = 0
		self.joined = self.joinedRunId == runId
		self.baselineStartedMillis = baselineStartedMillis
		self.unknownRunStartedMillis = 0
		// a test starts in the provider list's order, every row waiting
		self.order = nil
		self.rows = map[connect.Id]*ProviderSpeedResult{}
		self.applyLocationsWithLock(locations)
		self.testClientIds = map[connect.Id]bool{}
		self.passSeen = false
		for _, providerId := range self.order {
			self.testClientIds[providerId] = true
			self.rows[providerId].InTest = true
		}
		return true
	}()
	if !started {
		return
	}
	self.changed()
	run := startRun()
	if run < 0 {
		// the device has no exit to measure after all: no test
		self.abandon(generation)
		return
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.running && self.testGeneration == generation {
			// the device's answer: this test's run, the run of a pass that
			// was already running, or 0 for an unknown run
			self.runStarted = true
			self.runId = run
			self.joined = self.joined || run != 0 && run != runId
		}
	}()
	go connect.HandleError(func() {
		self.poll(generation)
	}, func() {
		self.complete(generation, nil)
	})
}

// Whether the provider list has a provider to test: one not removed here.
func (self *ProviderSpeedCheckViewController) hasProviderToTest(locations []*ConnectedProviderLocation) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.ContainsFunc(locations, func(location *ConnectedProviderLocation) bool {
		return location != nil && location.ClientId != nil && !self.removed[location.ClientId.toConnectId()]
	})
}

// Ends the test of generation as one that never ran: the list is not marked
// tested.
func (self *ProviderSpeedCheckViewController) abandon(generation uint64) {
	abandoned := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.running || self.testGeneration != generation {
			return false
		}
		self.endTestWithLock()
		return true
	}()
	if abandoned {
		self.changed()
	}
}

// Ends the running test: no row is in a test. Must be called with stateLock.
func (self *ProviderSpeedCheckViewController) endTestWithLock() {
	self.running = false
	self.runStarted = false
	self.runId = 0
	self.unknownRunStartedMillis = 0
	self.testClientIds = nil
	self.passSeen = false
	for _, row := range self.rows {
		row.InTest = false
	}
}

// Whether every row of the test of generation still present has a result,
// done or no_answer, so the test is over: what you see is the current state.
// True for a test none of whose rows is left.
func (self *ProviderSpeedCheckViewController) testRowsAnswered(generation uint64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.running || self.testGeneration != generation {
		return false
	}
	for providerId := range self.testClientIds {
		row := self.rows[providerId]
		if row == nil {
			continue
		}
		switch row.State {
		case ProviderSpeedStateDone, ProviderSpeedStateNoAnswer:
		default:
			return false
		}
	}
	return true
}

// Whether the test of generation runs.
func (self *ProviderSpeedCheckViewController) testRunning(generation uint64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.running && self.testGeneration == generation
}

// Reads the device until the pass of the test of generation completes, the
// test times out, ends, or the view controller closes, refreshing the rows on
// each read.
func (self *ProviderSpeedCheckViewController) poll(generation uint64) {
	pollInterval := self.settings.PollInterval
	if pollInterval <= 0 {
		pollInterval = 100 * time.Millisecond
	}
	var timeout <-chan time.Time
	if 0 < self.settings.Timeout {
		timeout = time.After(self.settings.Timeout)
	}
	for {
		select {
		case <-self.ctx.Done():
			self.complete(generation, nil)
			return
		case <-timeout:
			self.complete(generation, self.device.GetExits().getAll())
			return
		case <-time.After(pollInterval):
		}
		if !self.testRunning(generation) {
			// ended, as by a disconnect
			return
		}
		exits := self.device.GetExits().getAll()
		passCompleted := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.noteUnknownRunWithLock(exits)
			return slices.ContainsFunc(exits, func(exit *Exit) bool {
				return exit != nil && exit.TestedMillis != 0 && self.ofRunWithLock(exit)
			})
		}()
		if passCompleted {
			self.complete(generation, exits)
			return
		}
		if self.refreshExits(exits, false) {
			self.changed()
		}
		if self.testRowsAnswered(generation) {
			// every row of the test has a result: it ends now
			self.completeAnswered(generation, exits)
			return
		}
	}
}

// Ends the test of generation, unless it has ended: with the exits of its
// completed pass, the final rows; with none, the rows as they stand.
func (self *ProviderSpeedCheckViewController) complete(generation uint64, exits []*Exit) {
	if !self.testRunning(generation) {
		return
	}
	if exits != nil {
		self.refreshExits(exits, true)
	}
	completed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.running || self.testGeneration != generation {
			return false
		}
		// what the test did not reach did not answer it
		for _, row := range self.rows {
			if !row.InTest {
				continue
			}
			switch row.State {
			case ProviderSpeedStateTestingLatency, ProviderSpeedStateTestingSpeed:
				row.speedConnecting = false
				row.LatencyProgress = 1
				if row.HasLatency {
					row.State = ProviderSpeedStateDone
					row.SpeedProgress = 1
				} else {
					row.State = ProviderSpeedStateNoAnswer
				}
			}
		}
		self.endTestWithLock()
		self.tested = true
		self.judgeWithLock()
		return true
	}()
	if completed {
		self.changed()
	}
}

// Ends the test of generation, every row of which has a result. The device's
// pass stops first, so what it measures past the rows ends with the test and a
// next test starts a pass of its own, unless another started it (startTest).
// The rows take the exits' reading as the
// test's last: a row whose download measured nothing shows the goodput its
// provider carried, as at the end of a pass.
func (self *ProviderSpeedCheckViewController) completeAnswered(generation uint64, exits []*Exit) {
	joined := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.joined
	}()
	if !joined {
		self.device.StopTestingConnectedProviders()
	}
	completed := func() bool {
		self.refreshLock.Lock()
		defer self.refreshLock.Unlock()
		locations := self.device.GetConnectedProviderLocations().getAll()
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.running || self.testGeneration != generation {
			return false
		}
		self.applyLocationsWithLock(locations)
		self.applyExitsWithLock(exits, false, true)
		self.endTestWithLock()
		self.tested = true
		self.judgeWithLock()
		return true
	}()
	if completed {
		self.changed()
	}
}

// Reads the device's provider list, and while a test runs its exits, into the
// rows. Returns whether the rows changed.
func (self *ProviderSpeedCheckViewController) refresh(readExits bool) bool {
	self.refreshLock.Lock()
	defer self.refreshLock.Unlock()
	if self.device == nil {
		return false
	}
	self.stateLock.Lock()
	running := self.running
	self.stateLock.Unlock()
	var exits []*Exit
	if readExits || running {
		exits = self.device.GetExits().getAll()
	}
	return self.refreshExitsWithRefreshLock(exits, false)
}

func (self *ProviderSpeedCheckViewController) refreshExits(exits []*Exit, final bool) bool {
	self.refreshLock.Lock()
	defer self.refreshLock.Unlock()
	return self.refreshExitsWithRefreshLock(exits, final)
}

// Must be called with refreshLock.
func (self *ProviderSpeedCheckViewController) refreshExitsWithRefreshLock(exits []*Exit, final bool) bool {
	locations := self.device.GetConnectedProviderLocations().getAll()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	before := providerSpeedRowsSnapshot(self.orderedRowsWithLock())
	self.applyLocationsWithLock(locations)
	if self.running {
		self.applyExitsWithLock(exits, final, final)
	}
	return !slices.Equal(before, providerSpeedRowsSnapshot(self.orderedRowsWithLock()))
}

// Makes the rows the provider list's providers: a row per provider not
// removed here, in the rows' order, new ones at the end, waiting. Must be
// called with stateLock.
func (self *ProviderSpeedCheckViewController) applyLocationsWithLock(locations []*ConnectedProviderLocation) {
	listed := map[connect.Id]*ConnectedProviderLocation{}
	listOrder := []connect.Id{}
	for _, location := range locations {
		if location == nil || location.ClientId == nil {
			continue
		}
		providerId := location.ClientId.toConnectId()
		if _, ok := listed[providerId]; ok {
			continue
		}
		listed[providerId] = location
		listOrder = append(listOrder, providerId)
	}
	// a removed provider the list no longer has may come back as a new row
	for providerId := range self.removed {
		if _, ok := listed[providerId]; !ok {
			delete(self.removed, providerId)
		}
	}
	order := []connect.Id{}
	inOrder := map[connect.Id]bool{}
	for _, providerId := range self.order {
		if _, ok := listed[providerId]; ok && !self.removed[providerId] {
			order = append(order, providerId)
			inOrder[providerId] = true
		}
	}
	for _, providerId := range listOrder {
		if !inOrder[providerId] && !self.removed[providerId] {
			order = append(order, providerId)
			inOrder[providerId] = true
		}
	}
	// a row of the test that leaves is not waited for, and comes back as a
	// row that joined
	for providerId := range self.testClientIds {
		if !inOrder[providerId] {
			delete(self.testClientIds, providerId)
		}
	}
	rows := map[connect.Id]*ProviderSpeedResult{}
	for _, providerId := range order {
		location := listed[providerId]
		row := self.rows[providerId]
		if row == nil {
			// not in a running test: it joined during it
			row = &ProviderSpeedResult{
				ClientId: cloneId(location.ClientId),
				State:    ProviderSpeedStateWaiting,
			}
		}
		row.Country = location.Country
		row.CountryCode = location.CountryCode
		row.Region = location.Region
		row.City = location.City
		rows[providerId] = row
	}
	self.order = order
	self.rows = rows
}

// Records the start of a pass with no run seen running, for a test of an
// unknown run (see the file comment). Must be called with stateLock.
func (self *ProviderSpeedCheckViewController) noteUnknownRunWithLock(exits []*Exit) {
	if !self.runStarted || self.runId != 0 {
		return
	}
	for _, exit := range exits {
		if exit != nil && exit.TestRunId == 0 && exit.TestedMillis == 0 && self.baselineStartedMillis < exit.TestStartedMillis {
			self.unknownRunStartedMillis = max(self.unknownRunStartedMillis, exit.TestStartedMillis)
		}
	}
}

// Whether the exit reports the running test's pass (see the file comment):
// its run's, once the device answered; for an unknown run, a pass with no run
// that started after the test's baseline, and that, finished, was seen
// running. Must be called with stateLock.
func (self *ProviderSpeedCheckViewController) ofRunWithLock(exit *Exit) bool {
	switch {
	case !self.runStarted:
		return false
	case self.runId != 0:
		return exit.TestRunId == self.runId
	case exit.TestRunId != 0 || exit.TestStartedMillis <= self.baselineStartedMillis:
		return false
	default:
		return exit.TestedMillis == 0 || exit.TestStartedMillis == self.unknownRunStartedMillis
	}
}

// Takes the running test's progress from the exits of its pass into the rows
// of the test (ofRunWithLock), with final the pass completed. A provider the
// test covers with no progress yet waits; final, it did not answer. With
// goodputFallback, a row whose download measured nothing shows the goodput
// its provider carried, unless it is legacy. Must be called with stateLock.
func (self *ProviderSpeedCheckViewController) applyExitsWithLock(exits []*Exit, final bool, goodputFallback bool) {
	self.noteUnknownRunWithLock(exits)
	byProvider := map[connect.Id][]*Exit{}
	measured := map[connect.Id]bool{}
	for _, exit := range exits {
		if exit == nil || exit.ProviderClientId == nil {
			continue
		}
		providerId := exit.ProviderClientId.toConnectId()
		byProvider[providerId] = append(byProvider[providerId], exit)
		if self.ofRunWithLock(exit) {
			measured[providerId] = true
		}
	}
	if !self.passSeen && 0 < len(measured) {
		// the pass shows every provider it measures at once, from its start:
		// a row of the test it does not measure would wait for it forever,
		// so it leaves the test, untested
		self.passSeen = true
		for providerId := range self.testClientIds {
			if !measured[providerId] {
				delete(self.testClientIds, providerId)
				if row := self.rows[providerId]; row != nil {
					row.InTest = false
				}
			}
		}
	}
	for _, providerId := range self.order {
		row := self.rows[providerId]
		if !self.testClientIds[providerId] {
			// not in the test: untested, whatever the pass measures of it
			row.InTest = false
			continue
		}
		values := &ProviderSpeedResult{}
		state := ""
		for _, exit := range byProvider[providerId] {
			if !self.ofRunWithLock(exit) {
				continue
			}
			if exit.TestState != "" {
				state = exit.TestState
			}
			values.LatencyProgress = max(values.LatencyProgress, min(1, exit.TestLatencyProgress))
			values.SpeedProgress = max(values.SpeedProgress, min(1, exit.TestSpeedProgress))
			values.speedConnecting = values.speedConnecting || exit.TestSpeedConnecting
			addProviderSpeedExit(values, exit, true, goodputFallback)
		}
		switch {
		case state != "":
			row.State = state
		case final && self.testClientIds[providerId]:
			row.State = ProviderSpeedStateNoAnswer
		default:
			row.State = ProviderSpeedStateWaiting
		}
		row.HasLatency = values.HasLatency
		row.LatencyMillis = values.LatencyMillis
		row.HasSpeed = values.HasSpeed
		row.SpeedBytesPerSecond = values.SpeedBytesPerSecond
		row.SpeedAtLeast = values.SpeedAtLeast
		row.testedSpeed = values.testedSpeed
		row.Legacy = values.Legacy
		row.speedConnecting = values.speedConnecting
		row.Slow = false
		// never back within a test
		row.LatencyProgress = max(row.LatencyProgress, values.LatencyProgress)
		row.SpeedProgress = max(row.SpeedProgress, values.SpeedProgress)
	}
}

// Marks the slow rows among the completed ones (see the file comment); no
// other row is slow. Must be called with stateLock.
func (self *ProviderSpeedCheckViewController) judgeWithLock() {
	completed := []*ProviderSpeedResult{}
	for _, row := range self.orderedRowsWithLock() {
		switch row.State {
		case ProviderSpeedStateDone, ProviderSpeedStateNoAnswer:
			completed = append(completed, row)
		default:
			row.Slow = false
		}
	}
	judgeProviderSpeedRows(completed, self.settings)
}

// Stops the running test at once: the "Stop testing" button. The device's
// pings and downloads cancel (Device.StopTestingConnectedProviders), and the
// rows take what the device had measured: a row whose test completed keeps
// it; a row the test did not complete waits again, with its latency when that
// was measured and nothing it had not measured. GetRunning goes false and the
// listener hears it once. Nothing happens while no test runs.
func (self *ProviderSpeedCheckViewController) StopTest() {
	if self.device == nil {
		return
	}
	self.stateLock.Lock()
	generation := self.testGeneration
	running := self.running
	self.stateLock.Unlock()
	if !running {
		return
	}
	self.device.StopTestingConnectedProviders()
	exits := self.device.GetExits().getAll()
	stopped := func() bool {
		self.refreshLock.Lock()
		defer self.refreshLock.Unlock()
		if !self.testRunning(generation) {
			return false
		}
		self.refreshExitsWithRefreshLock(exits, false)
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.running || self.testGeneration != generation {
			return false
		}
		for _, row := range self.rows {
			if !row.InTest {
				continue
			}
			switch row.State {
			case ProviderSpeedStateDone, ProviderSpeedStateNoAnswer:
				continue
			}
			// not completed: waits again, with only what it had measured
			row.State = ProviderSpeedStateWaiting
			if row.HasLatency {
				row.LatencyProgress = 1
			} else {
				row.LatencyMillis = 0
				row.LatencyProgress = 0
			}
			row.HasSpeed = false
			row.SpeedBytesPerSecond = 0
			row.SpeedAtLeast = false
			row.testedSpeed = false
			row.speedConnecting = false
			row.SpeedProgress = 0
		}
		self.endTestWithLock()
		self.judgeWithLock()
		return true
	}()
	if stopped {
		self.changed()
	}
}

// Marks each slow row (see the file comment). A legacy row is not slow.
func judgeProviderSpeedRows(rows []*ProviderSpeedResult, settings *providerSpeedCheckSettings) {
	measures := providerSpeedMeasures(rows)
	medians := providerSpeedMeasureMedians(measures)
	for i, row := range rows {
		row.Slow = measures[i].slow(medians, settings.SlowLatencyFactor, settings.SlowSpeedFactor)
	}
}

// What the rules read of the row (provider_speed_rules.go).
func (self *ProviderSpeedResult) measure() providerSpeedMeasure {
	return providerSpeedMeasure{
		state:               self.State,
		hasLatency:          self.HasLatency,
		latencyMillis:       self.LatencyMillis,
		hasSpeed:            self.HasSpeed,
		speedBytesPerSecond: self.SpeedBytesPerSecond,
		testedSpeed:         self.testedSpeed,
		legacy:              self.Legacy,
	}
}

func providerSpeedMeasures(rows []*ProviderSpeedResult) []providerSpeedMeasure {
	measures := make([]providerSpeedMeasure, 0, len(rows))
	for _, row := range rows {
		measures = append(measures, row.measure())
	}
	return measures
}

// Removes the provider from the connection, as the provider list's remove
// does (Device.RemoveConnectedProvider, which holds it off the list until the
// window reports it gone), and drops its row at once. During a test the
// device skips the rest of the provider's test. clientId is the row's
// ClientId as a string.
func (self *ProviderSpeedCheckViewController) RemoveProvider(clientId string) {
	if self.device == nil {
		return
	}
	providerId, err := connect.ParseId(clientId)
	if err != nil {
		return
	}
	self.removeProviders([]connect.Id{providerId})
}

// Marks the providers removed here, drops their rows, asks the device to
// remove them and tells the listeners.
func (self *ProviderSpeedCheckViewController) removeProviders(providerIds []connect.Id) {
	if len(providerIds) == 0 {
		return
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		for _, providerId := range providerIds {
			self.removed[providerId] = true
			delete(self.rows, providerId)
			self.order = slices.DeleteFunc(self.order, func(orderId connect.Id) bool {
				return orderId == providerId
			})
		}
	}()
	for _, providerId := range providerIds {
		self.device.RemoveConnectedProvider(newId(providerId))
	}
	self.changed()
}

// Disconnects the slow providers, the slowest first, keeping at least the
// connection's fewest providers in the window that the profile uses, and
// returns how many it removed. The rows of the removed providers go.
func (self *ProviderSpeedCheckViewController) RemoveSlowProviders() int32 {
	if self.device == nil {
		return 0
	}
	performanceProfile := self.device.GetPerformanceProfile()
	minKeep := speedCheckMinKeep(performanceProfile)
	otherWindow := speedCheckOtherWindow(self.device.GetExits().getAll(), performanceProfile)
	removeIds := func() []connect.Id {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		removeIds := []connect.Id{}
		for _, clientId := range slowProvidersToRemove(self.orderedRowsWithLock(), minKeep, otherWindow) {
			removeIds = append(removeIds, clientId.toConnectId())
		}
		return removeIds
	}()
	self.removeProviders(removeIds)
	return int32(len(removeIds))
}

// What a refresh compares of the rows, by value.
type providerSpeedRowSnapshot struct {
	clientId            connect.Id
	country             string
	countryCode         string
	region              string
	city                string
	state               string
	hasLatency          bool
	latencyMillis       float64
	hasSpeed            bool
	speedBytesPerSecond int64
	speedAtLeast        bool
	slow                bool
	latencyProgress     float64
	speedProgress       float64
	inTest              bool
	legacy              bool
	speedConnecting     bool
}

func providerSpeedRowsSnapshot(rows []*ProviderSpeedResult) []providerSpeedRowSnapshot {
	snapshot := make([]providerSpeedRowSnapshot, 0, len(rows))
	for _, row := range rows {
		snapshot = append(snapshot, providerSpeedRowSnapshot{
			clientId:            row.ClientId.toConnectId(),
			country:             row.Country,
			countryCode:         row.CountryCode,
			region:              row.Region,
			city:                row.City,
			state:               row.State,
			hasLatency:          row.HasLatency,
			latencyMillis:       row.LatencyMillis,
			hasSpeed:            row.HasSpeed,
			speedBytesPerSecond: row.SpeedBytesPerSecond,
			speedAtLeast:        row.SpeedAtLeast,
			slow:                row.Slow,
			latencyProgress:     row.LatencyProgress,
			speedProgress:       row.SpeedProgress,
			inTest:              row.InTest,
			legacy:              row.Legacy,
			speedConnecting:     row.speedConnecting,
		})
	}
	return snapshot
}

// Adds one exit of the provider to its values: its latency when current and
// answered (the least of its exits'), its test download when current (the
// most), and with goodputFallback, the goodput it carried when no download
// measured; a provider legacy by any current exit has no speed.
func addProviderSpeedExit(result *ProviderSpeedResult, exit *Exit, current bool, goodputFallback bool) {
	if current && exit.TestLegacy {
		// not supported: no speed, goodput neither
		result.Legacy = true
	}
	defer func() {
		if result.Legacy {
			result.HasSpeed = false
			result.SpeedBytesPerSecond = 0
			result.SpeedAtLeast = false
			result.testedSpeed = false
		}
	}()
	if current && 0 < exit.TestSampleCount &&
		(!result.HasLatency || exit.TestLatencyMillis < result.LatencyMillis) {
		result.HasLatency = true
		result.LatencyMillis = exit.TestLatencyMillis
	}
	if current && 0 < exit.TestSpeedBytesPerSecond {
		// the test's download, over any goodput
		if !result.testedSpeed {
			result.SpeedBytesPerSecond = 0
		}
		result.testedSpeed = true
		result.HasSpeed = true
		if result.SpeedBytesPerSecond < exit.TestSpeedBytesPerSecond {
			result.SpeedBytesPerSecond = exit.TestSpeedBytesPerSecond
			result.SpeedAtLeast = exit.TestSpeedAtLeast
		}
	} else if goodputFallback && !result.testedSpeed && 0 < exit.GoodputBytesPerSecond {
		result.HasSpeed = true
		result.SpeedBytesPerSecond += exit.GoodputBytesPerSecond
	}
}

// One row per provider, in the provider list's order, the providers the list
// does not hold after it: its latency when the pass newer than baselineMillis
// answered a ping of it, its speed when it carried traffic, and slow by the
// rule (see the file comment).
func providerSpeedResults(
	exits []*Exit,
	baselineMillis int64,
	locations []*ConnectedProviderLocation,
	settings *providerSpeedCheckSettings,
) []*ProviderSpeedResult {
	byProvider := map[connect.Id]*ProviderSpeedResult{}
	order := []connect.Id{}
	for _, exit := range exits {
		if exit == nil || exit.ProviderClientId == nil {
			continue
		}
		providerId := exit.ProviderClientId.toConnectId()
		result, ok := byProvider[providerId]
		if !ok {
			result = &ProviderSpeedResult{ClientId: cloneId(exit.ProviderClientId), State: ProviderSpeedStateWaiting}
			byProvider[providerId] = result
			order = append(order, providerId)
		}
		// one provider can hold an exit in more than one window
		current := baselineMillis < exit.TestedMillis
		if current && exit.TestState != "" {
			result.State = exit.TestState
		}
		addProviderSpeedExit(result, exit, current, true)
	}

	// the provider list's order, then the rest as the exits gave them
	listOrder := map[connect.Id]int{}
	for i, location := range locations {
		if location == nil || location.ClientId == nil {
			continue
		}
		providerId := location.ClientId.toConnectId()
		listOrder[providerId] = i
		if result, ok := byProvider[providerId]; ok {
			result.Country = location.Country
			result.CountryCode = location.CountryCode
			result.Region = location.Region
			result.City = location.City
		}
	}
	slices.SortStableFunc(order, func(a connect.Id, b connect.Id) int {
		aIndex, aListed := listOrder[a]
		bIndex, bListed := listOrder[b]
		switch {
		case aListed && bListed:
			return aIndex - bIndex
		case aListed:
			return -1
		case bListed:
			return 1
		default:
			return 0
		}
	})

	results := make([]*ProviderSpeedResult, 0, len(order))
	for _, providerId := range order {
		results = append(results, byProvider[providerId])
	}
	judgeProviderSpeedRows(results, settings)
	return results
}

// The providers whose exits are all in a window that the profile doesn't use.
// With Web or Streaming chosen the other window still holds a few exits. They
// take no new connection, so a removal doesn't count them among the fewest it
// keeps. None when the profile uses every window.
func speedCheckOtherWindow(exits []*Exit, performanceProfile *PerformanceProfile) map[connect.Id]bool {
	otherWindow := map[connect.Id]bool{}
	if performanceProfile == nil {
		return otherWindow
	}
	switch performanceProfile.WindowType {
	case WindowTypeQuality, WindowTypeSpeed:
	default:
		return otherWindow
	}
	for _, exit := range exits {
		if exit == nil || exit.ProviderClientId == nil || exit.Done {
			continue
		}
		providerId := exit.ProviderClientId.toConnectId()
		other := exit.WindowType != "" && exit.WindowType != performanceProfile.WindowType
		if seen, ok := otherWindow[providerId]; ok {
			other = other && seen
		}
		otherWindow[providerId] = other
	}
	return otherWindow
}

// The slow and legacy providers to remove, the slowest first: every one that
// does not work or is legacy, and the merely slow ones while at least minKeep
// rows remain. One in otherWindow (speedCheckOtherWindow) is none of those that
// remain, so a slow one there goes whatever is left.
func slowProvidersToRemove(results []*ProviderSpeedResult, minKeep int, otherWindow map[connect.Id]bool) []*Id {
	slow := []*ProviderSpeedResult{}
	for _, result := range results {
		if result.Slow || result.Legacy {
			slow = append(slow, result)
		}
	}
	medians := providerSpeedMeasureMedians(providerSpeedMeasures(results))
	slowness := func(result *ProviderSpeedResult) float64 {
		return result.measure().slowness(medians)
	}
	slices.SortStableFunc(slow, func(a *ProviderSpeedResult, b *ProviderSpeedResult) int {
		aSlowness, bSlowness := slowness(a), slowness(b)
		switch {
		case bSlowness < aSlowness:
			return -1
		case aSlowness < bSlowness:
			return 1
		default:
			return 0
		}
	})
	// every row that does not work goes, the fewest regardless; the merely
	// slow ones keep the fewest of what remains
	counts := func(result *ProviderSpeedResult) bool {
		return !result.Legacy && !result.measure().notWorking() && !otherWindow[result.ClientId.toConnectId()]
	}
	remainingCount := 0
	for _, result := range results {
		if counts(result) {
			remainingCount += 1
		}
	}
	clientIds := make([]*Id, 0, len(slow))
	for _, result := range slow {
		if counts(result) {
			if remainingCount <= max(1, minKeep) {
				continue
			}
			remainingCount -= 1
		}
		clientIds = append(clientIds, cloneId(result.ClientId))
	}
	return clientIds
}
