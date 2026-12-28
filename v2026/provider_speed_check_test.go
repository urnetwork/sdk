package sdk

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func testingSpeedExit(providerId *Id, testedMillis int64, latencyMillis float64, goodput int64) *Exit {
	exit := &Exit{
		ProviderClientId:      providerId,
		GoodputBytesPerSecond: goodput,
	}
	if 0 < testedMillis {
		exit.TestedMillis = testedMillis
		exit.TestSampleCount = 5
		exit.TestLatencyMillis = latencyMillis
	}
	return exit
}

// A device whose exits read through steps: each read of its exits after a
// test starts is the next step, the last one repeating. Its provider list is
// set by the test, which tells its listeners. The exits of the steps and of a
// stopped pass are the test's pass: they carry its run, unless they carry one
// of their own, or the device is one with no runs (noRuns), which answers
// run 0 and tags nothing.
type testingSpeedCheckDevice struct {
	stateLock sync.Mutex
	// the exits before a test, and each read's after it starts
	exits     []*Exit
	steps     [][]*Exit
	stepIndex int
	testing   bool
	// the run of the test, and whether the device has none; runningRunId, a
	// pass already running under a run of its own, which a test then follows
	runId        int64
	noRuns       bool
	runningRunId int64
	locations    []*ConnectedProviderLocation
	removed      []*Id
	testCount    int32
	// how many tests the device was asked to start, and to stop
	testStarts int
	stopCalls  int
	// the exits a stopped pass leaves, read after a stop
	stoppedExits     []*Exit
	stopped          bool
	connected        bool
	profile          *PerformanceProfile
	listeners        *connect.CallbackList[ConnectedProviderLocationChangeListener]
	connectListeners *connect.CallbackList[ConnectChangeListener]
}

// A connected device with the providers.
func newTestingSpeedCheckDevice(providerIds ...*Id) *testingSpeedCheckDevice {
	device := &testingSpeedCheckDevice{
		testCount:        int32(len(providerIds)),
		connected:        true,
		listeners:        connect.NewCallbackList[ConnectedProviderLocationChangeListener](),
		connectListeners: connect.NewCallbackList[ConnectChangeListener](),
	}
	for _, providerId := range providerIds {
		device.locations = append(device.locations, &ConnectedProviderLocation{ClientId: providerId, Country: "Somewhere"})
	}
	return device
}

func (self *testingSpeedCheckDevice) TestConnectedProvidersRun(runId int64) int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.testStarts += 1
	self.testing = true
	self.stopped = false
	self.stepIndex = 0
	switch {
	case self.testCount == 0:
		return speedCheckRunNone
	case self.noRuns:
		self.runId = 0
		return 0
	case self.runningRunId != 0:
		self.runId = self.runningRunId
		return self.runningRunId
	default:
		self.runId = runId
		return runId
	}
}

// The test's pass's exits: each with the test's run, unless it has its own.
// Must be called with stateLock.
func (self *testingSpeedCheckDevice) ofRunWithLock(exits []*Exit) []*Exit {
	run := []*Exit{}
	for _, exit := range exits {
		copied := *exit
		if copied.TestRunId == 0 {
			copied.TestRunId = self.runId
		}
		run = append(run, &copied)
	}
	return run
}

// Stops the pass as the device does: its exits read as the stopped pass left
// them from then on.
func (self *testingSpeedCheckDevice) StopTestingConnectedProviders() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.stopCalls += 1
	if !self.testing || self.stopped {
		return false
	}
	self.stopped = true
	return true
}

func (self *testingSpeedCheckDevice) GetConnectEnabled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connected
}

func (self *testingSpeedCheckDevice) AddConnectChangeListener(listener ConnectChangeListener) Sub {
	callbackId := self.connectListeners.Add(listener)
	return newSub(func() {
		self.connectListeners.Remove(callbackId)
	})
}

// Connects or disconnects, with the provider list a connection has, and tells
// the listeners.
func (self *testingSpeedCheckDevice) setConnected(connected bool, providerIds ...*Id) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.connected = connected
		self.testCount = int32(len(providerIds))
	}()
	for _, listener := range self.connectListeners.Get() {
		listener.ConnectChanged(connected)
	}
	self.setLocations(providerIds...)
}

func (self *testingSpeedCheckDevice) GetExits() *ExitList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	exits := NewExitList()
	if self.stopped {
		exits.addAll(self.ofRunWithLock(self.stoppedExits)...)
		return exits
	}
	if !self.testing || len(self.steps) == 0 {
		exits.addAll(self.exits...)
		return exits
	}
	exits.addAll(self.ofRunWithLock(self.steps[min(self.stepIndex, len(self.steps)-1)])...)
	self.stepIndex += 1
	return exits
}

func (self *testingSpeedCheckDevice) GetConnectedProviderLocations() *ConnectedProviderLocationList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	locations := NewConnectedProviderLocationList()
	locations.addAll(self.locations...)
	return locations
}

func (self *testingSpeedCheckDevice) AddConnectedProviderLocationChangeListener(listener ConnectedProviderLocationChangeListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Sets the provider list and tells the listeners.
func (self *testingSpeedCheckDevice) setLocations(providerIds ...*Id) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.locations = nil
		for _, providerId := range providerIds {
			self.locations = append(self.locations, &ConnectedProviderLocation{ClientId: providerId, Country: "Somewhere"})
		}
	}()
	for _, listener := range self.listeners.Get() {
		listener.ConnectedProviderLocationsChanged()
	}
}

func (self *testingSpeedCheckDevice) GetPerformanceProfile() *PerformanceProfile {
	return self.profile
}

func (self *testingSpeedCheckDevice) RemoveConnectedProvider(clientId *Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removed = append(self.removed, clientId)
}

// The progress of a provider's exit in the pass that started at startedMillis.
func testingProgressExit(providerId *Id, startedMillis int64, state string, latencyMillis float64, speed int64) *Exit {
	exit := &Exit{ProviderClientId: providerId, TestStartedMillis: startedMillis, TestState: state}
	if 0 < latencyMillis {
		exit.TestSampleCount = 5
		exit.TestLatencyMillis = latencyMillis
	}
	if state == ProviderSpeedStateNoAnswer {
		exit.TestLostCount = 5
	}
	exit.TestSpeedBytesPerSecond = speed
	return exit
}

func testingCompleted(exits []*Exit, testedMillis int64) []*Exit {
	completed := []*Exit{}
	for _, exit := range exits {
		copied := *exit
		copied.TestedMillis = testedMillis
		completed = append(completed, &copied)
	}
	return completed
}

// The client ids the device was asked to remove, in order.
func (self *testingSpeedCheckDevice) removedIds() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	ids := []string{}
	for _, clientId := range self.removed {
		ids = append(ids, clientId.String())
	}
	return ids
}

// Each measurement's progress, 0 to 1 and never back, as the device reports
// it: the pings done of those planned; the download's bytes of those asked
// for, under 1 until it ends; and nothing more of a provider removed during
// the pass.
func TestDeviceSpeedCheckReportsProgress(t *testing.T) {
	settings := defaultDeviceSpeedCheckSettings()
	settings.DownloadSettings = &speedDownloadSettings{
		Port:         8080,
		ByteCount:    4 * 1024 * 1024,
		ReadDuration: 3 * time.Second,
		Timeout:      8 * time.Second,
		MinByteCount: 1,
	}
	speedCheck := newDeviceSpeedCheck(settings)
	now := time.UnixMilli(1_700_000_000_000)
	speedCheck.now = func() time.Time {
		return now
	}
	provider, removed := connect.NewId(), connect.NewId()
	speedCheck.begin([]connect.Id{provider, removed}, now)
	read := func(providerId connect.Id) *Exit {
		exits := NewExitList()
		exits.Add(&Exit{ProviderClientId: newId(providerId)})
		speedCheck.annotate(exits)
		return exits.Get(0)
	}
	near := func(what string, got float64, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Fatalf("%s: %v, want %v", what, got, want)
		}
	}

	speedCheck.latencyStarted(provider)
	near("before a ping", read(provider).TestLatencyProgress, 0)
	speedCheck.latencySampled(provider, 2, 5)
	near("two pings of five", read(provider).TestLatencyProgress, 0.4)
	speedCheck.latencySampled(provider, 1, 5)
	near("a late lower count", read(provider).TestLatencyProgress, 0.4)
	speedCheck.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: provider, SampleCount: 5, LatencyMillis: 30})
	near("measured", read(provider).TestLatencyProgress, 1)
	near("no download yet", read(provider).TestSpeedProgress, 0)

	speedCheck.downloadStarting(context.Background(), provider)
	firstReadTime := now.Add(time.Second)
	now = firstReadTime
	speedCheck.downloadRead(provider, 1024*1024, firstReadTime)
	near("a quarter of the bytes", read(provider).TestSpeedProgress, 0.25)
	speedCheck.downloadRead(provider, 512*1024, firstReadTime)
	near("a late lower count", read(provider).TestSpeedProgress, 0.25)
	speedCheck.downloadRead(provider, 2*1024*1024, firstReadTime)
	near("half the bytes", read(provider).TestSpeedProgress, 0.5)
	speedCheck.downloadRead(provider, 4*1024*1024, firstReadTime)
	near("every byte, before it ends", read(provider).TestSpeedProgress, speedCheckProgressRunningMax)
	speedCheck.downloadMeasured(provider, 5_000_000, true)
	near("measured", read(provider).TestSpeedProgress, 1)

	// removed during its download: its progress stops, and its exits report
	// nothing of the pass
	speedCheck.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: removed, SampleCount: 5, LatencyMillis: 40})
	speedCheck.downloadStarting(context.Background(), removed)
	speedCheck.downloadRead(removed, 1024*1024, now)
	speedCheck.skip(removed)
	speedCheck.downloadRead(removed, 4*1024*1024, now)
	if exit := read(removed); exit.TestState != "" || exit.TestSpeedProgress != 0 || exit.TestLatencyProgress != 0 {
		t.Fatalf("a removed provider reported %+v", exit)
	}
}

// A download's progress moves with its bytes only (owner, 2026-12-09: "Fill
// on data only"): until its first byte it connects, with no progress however
// long that takes, and a provider whose connection is never answered is
// legacy at once, its test done with its progress complete and no speed, and
// no later download of it starts. The ring had filled on the download's
// timeout, so a provider that never answered looked like one downloading.
func TestDeviceSpeedCheckDownloadProgressMovesOnlyWithItsBytes(t *testing.T) {
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	now := time.UnixMilli(1_700_000_000_000)
	speedCheck.now = func() time.Time {
		return now
	}
	answering, legacy := connect.NewId(), connect.NewId()
	speedCheck.begin([]connect.Id{answering, legacy}, now)
	read := func(providerId connect.Id) *Exit {
		exits := NewExitList()
		exits.Add(&Exit{ProviderClientId: newId(providerId)})
		speedCheck.annotate(exits)
		return exits.Get(0)
	}
	for _, providerId := range []connect.Id{answering, legacy} {
		speedCheck.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: providerId, SampleCount: 5, LatencyMillis: 30})
	}

	// connecting: no byte, no progress, at any time
	speedCheck.downloadStarting(context.Background(), answering)
	for _, wait := range []time.Duration{800 * time.Millisecond, 7 * time.Second} {
		now = now.Add(wait)
		if exit := read(answering); exit.TestSpeedProgress != 0 || !exit.TestSpeedConnecting || exit.TestState != ProviderSpeedStateTestingSpeed {
			t.Fatalf("connecting after %v: progress %v, connecting %t, state %s", wait, exit.TestSpeedProgress, exit.TestSpeedConnecting, exit.TestState)
		}
	}
	// the first data: progress with the bytes only
	speedCheck.downloadRead(answering, 1024*1024, now)
	if exit := read(answering); exit.TestSpeedProgress != 0.25 || exit.TestSpeedConnecting {
		t.Fatalf("a quarter of the bytes: progress %v, connecting %t", exit.TestSpeedProgress, exit.TestSpeedConnecting)
	}
	now = now.Add(time.Minute)
	if exit := read(answering); exit.TestSpeedProgress != 0.25 {
		t.Fatalf("time alone moved the progress to %v", exit.TestSpeedProgress)
	}
	speedCheck.downloadMeasured(answering, 5_000_000, true)
	if exit := read(answering); exit.TestSpeedProgress != 1 || exit.TestLegacy || exit.TestSpeedBytesPerSecond != 5_000_000 {
		t.Fatalf("measured: %+v", exit)
	}

	// a connection never answered: connecting, then legacy at once
	speedCheck.downloadStarting(context.Background(), legacy)
	now = now.Add(2 * time.Second)
	if exit := read(legacy); exit.TestSpeedProgress != 0 || !exit.TestSpeedConnecting {
		t.Fatalf("legacy before it is known: progress %v, connecting %t", exit.TestSpeedProgress, exit.TestSpeedConnecting)
	}
	speedCheck.downloadLegacy(legacy)
	exit := read(legacy)
	if !exit.TestLegacy || exit.TestState != ProviderSpeedStateDone || exit.TestSpeedProgress != 1 ||
		exit.TestSpeedConnecting || exit.TestSpeedBytesPerSecond != 0 || exit.TestSampleCount != 5 {
		t.Fatalf("legacy: %+v", exit)
	}
	if _, start := speedCheck.downloadStarting(context.Background(), legacy); start {
		t.Fatal("a legacy provider's later download started")
	}
}

// The device's stop cancels the pass's context at once, keeps what each
// provider had measured, lets the next pass begin, and leaves the next pass
// untouched by a late report of the stopped one.
func TestDeviceSpeedCheckStopCancelsThePass(t *testing.T) {
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	measured, unmeasured, completed := connect.NewId(), connect.NewId(), connect.NewId()
	startedTime := time.UnixMilli(1_700_000_000_000)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pass := speedCheck.beginPass([]connect.Id{measured, unmeasured, completed}, startedTime, cancel, 0)
	if pass == nil {
		t.Fatal("the pass did not begin")
	}
	pass.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: measured, SampleCount: 5, LatencyMillis: 30})
	pass.latencyStarted(unmeasured)
	pass.latencySampled(unmeasured, 2, 5)
	pass.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: completed, SampleCount: 5, LatencyMillis: 31})
	if _, start := pass.downloadStarting(context.Background(), completed); !start {
		t.Fatal("the download did not start")
	}
	pass.downloadMeasured(completed, 6_000_000, true)
	downloadCtx, start := pass.downloadStarting(ctx, measured)
	if !start {
		t.Fatal("the second download did not start")
	}

	if !speedCheck.stop(startedTime.Add(time.Second)) || speedCheck.stop(startedTime.Add(time.Second)) {
		t.Fatal("the stop did not stop the one pass")
	}
	if ctx.Err() == nil || downloadCtx.Err() == nil {
		t.Fatal("the stop did not cancel the pass's context")
	}
	read := func(providerId connect.Id) *Exit {
		exits := NewExitList()
		exits.Add(&Exit{ProviderClientId: newId(providerId)})
		speedCheck.annotate(exits)
		return exits.Get(0)
	}
	if exit := read(measured); exit.TestState != ProviderSpeedStateWaiting || exit.TestLatencyMillis != 30 || exit.TestLatencyProgress != 1 ||
		exit.TestSpeedProgress != 0 || exit.TestSpeedBytesPerSecond != 0 {
		t.Fatalf("the provider downloading %+v", exit)
	}
	if exit := read(unmeasured); exit.TestState != ProviderSpeedStateWaiting || exit.TestSampleCount != 0 || exit.TestLatencyProgress != 0 {
		t.Fatalf("the provider pinging %+v", exit)
	}
	if exit := read(completed); exit.TestState != ProviderSpeedStateDone || exit.TestSpeedBytesPerSecond != 6_000_000 {
		t.Fatalf("the completed provider %+v", exit)
	}

	// the next pass begins at once, and the stopped pass's late reports
	// touch nothing
	next := speedCheck.beginPass([]connect.Id{measured}, startedTime.Add(2*time.Second), func() {}, 0)
	if next == nil {
		t.Fatal("the next pass did not begin after the stop")
	}
	pass.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: measured, SampleCount: 5, LatencyMillis: 99})
	pass.downloadMeasured(measured, 1, true)
	pass.finish(startedTime.Add(3 * time.Second))
	if exit := read(measured); exit.TestState != ProviderSpeedStateWaiting || exit.TestSampleCount != 0 || exit.TestedMillis != 0 {
		t.Fatalf("a late report of the stopped pass reached the next one: %+v", exit)
	}
}

// A stop during a download cancels it through its context: the loop ends at
// once with no speed.
func TestSpeedDownloadExitsEndsOnAStop(t *testing.T) {
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	provider, next := connect.NewId(), connect.NewId()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pass := speedCheck.beginPass([]connect.Id{provider, next}, time.UnixMilli(1_700_000_000_000), cancel, 0)
	measurements := []*connect.ExitMeasurement{
		{ProviderClientId: provider, SampleCount: 5, LatencyMillis: 30},
		{ProviderClientId: next, SampleCount: 5, LatencyMillis: 31},
	}
	for _, measurement := range measurements {
		pass.latencyMeasured(measurement)
	}
	dials := 0
	dial := func(dialCtx context.Context, address string) (net.Conn, error) {
		dials += 1
		// the user stops while the download dials
		speedCheck.stop(time.UnixMilli(1_700_000_001_000))
		<-dialCtx.Done()
		return nil, dialCtx.Err()
	}
	pin := func(netip.Addr, connect.Id) func() { return func() {} }
	speeds := speedDownloadExits(ctx, measurements, pin, dial, defaultSpeedDownloadSettings(), time.Now, nil, pass, nil, nil)
	if len(speeds) != 0 || dials != 1 {
		t.Fatalf("speeds %v after %d dials", speeds, dials)
	}
}

// The device keeps one pass at a time and reports each provider's progress on
// its exits as it goes: waiting, testing its latency, waiting with its
// latency, testing its speed, done with it; no answer without a ping back;
// and at the end, what the pass did not finish.
func TestDeviceSpeedCheckReportsEachProviderAsItGoes(t *testing.T) {
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	measured, silent, unreached, other := connect.NewId(), connect.NewId(), connect.NewId(), connect.NewId()
	startedTime := time.UnixMilli(1_700_000_000_000)
	if !speedCheck.begin([]connect.Id{measured, silent, unreached}, startedTime) || speedCheck.begin(nil, startedTime) {
		t.Fatal("a second pass started while one runs")
	}
	read := func() map[connect.Id]*Exit {
		exits := NewExitList()
		for _, providerId := range []connect.Id{measured, silent, unreached, other} {
			exits.Add(&Exit{ProviderClientId: newId(providerId)})
		}
		exits.Add(&Exit{})
		speedCheck.annotate(exits)
		byProvider := map[connect.Id]*Exit{}
		for _, exit := range exits.getAll() {
			if exit.ProviderClientId != nil {
				byProvider[exit.ProviderClientId.toConnectId()] = exit
			}
		}
		return byProvider
	}
	expect := func(providerId connect.Id, state string) *Exit {
		t.Helper()
		exit := read()[providerId]
		if exit.TestState != state || exit.TestStartedMillis != startedTime.UnixMilli() {
			t.Fatalf("state %q started %d, want %q", exit.TestState, exit.TestStartedMillis, state)
		}
		return exit
	}

	expect(measured, ProviderSpeedStateWaiting)
	speedCheck.latencyStarted(measured)
	expect(measured, ProviderSpeedStateTestingLatency)
	speedCheck.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: measured, SampleCount: 4, LostCount: 1, LatencyMillis: 33, JitterMillis: 2})
	if exit := expect(measured, ProviderSpeedStateWaiting); exit.TestSampleCount != 4 || exit.TestLatencyMillis != 33 || exit.TestedMillis != 0 {
		t.Fatalf("waiting with its latency %+v", exit)
	}
	speedCheck.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: silent, SampleCount: 0, LostCount: 5})
	expect(silent, ProviderSpeedStateNoAnswer)
	if _, start := speedCheck.downloadStarting(context.Background(), silent); start {
		t.Fatal("a provider with no answer downloads")
	}
	downloadCtx, start := speedCheck.downloadStarting(context.Background(), measured)
	if !start || downloadCtx.Err() != nil {
		t.Fatal("the download did not start")
	}
	expect(measured, ProviderSpeedStateTestingSpeed)
	speedCheck.downloadMeasured(measured, 2_500_000.5, true)
	if exit := expect(measured, ProviderSpeedStateDone); exit.TestSpeedBytesPerSecond != 2_500_000 {
		t.Fatalf("done %+v", exit)
	}
	if read()[other].TestState != "" {
		t.Fatal("an exit of another provider took the pass")
	}

	finishedTime := startedTime.Add(time.Minute)
	speedCheck.finish(finishedTime)
	exits := read()
	if exits[unreached].TestState != ProviderSpeedStateNoAnswer || exits[measured].TestState != ProviderSpeedStateDone {
		t.Fatalf("finished: unreached %q measured %q", exits[unreached].TestState, exits[measured].TestState)
	}
	for _, providerId := range []connect.Id{measured, silent, unreached} {
		if exits[providerId].TestedMillis != finishedTime.UnixMilli() {
			t.Fatal("a finished pass did not report its completion")
		}
	}
	if !speedCheck.begin(nil, finishedTime) {
		t.Fatal("a finished pass left the next one blocked")
	}
}

// The exit's speed fields cross the device rpc.
func TestExitRpcCarriesTheSpeedFields(t *testing.T) {
	exit := &Exit{
		ClientId: NewId(), ProviderClientId: NewId(),
		RttMillis: 21.5, HasRtt: true, JitterMillis: 3.25, HasJitter: true, GoodputBytesPerSecond: 1234567,
		TestedMillis: 1_700_000_000_000, TestSampleCount: 5, TestLostCount: 1, TestLatencyMillis: 33.5, TestJitterMillis: 2.5,
		TestSpeedBytesPerSecond: 7_000_000, TestState: ProviderSpeedStateDone, TestStartedMillis: 1_699_999_990_000,
		TestLatencyProgress: 1, TestSpeedProgress: 0.5, TestRunId: 42, TestSpeedConnecting: true, TestLegacy: true, TestSpeedAtLeast: true,
	}
	got := newExitRpc(exit).toExit()
	if got.ProviderClientId == nil || got.ProviderClientId.Cmp(exit.ProviderClientId) != 0 ||
		got.RttMillis != exit.RttMillis || !got.HasRtt || got.JitterMillis != exit.JitterMillis || !got.HasJitter ||
		got.GoodputBytesPerSecond != exit.GoodputBytesPerSecond || got.TestedMillis != exit.TestedMillis ||
		got.TestSampleCount != exit.TestSampleCount || got.TestLostCount != exit.TestLostCount ||
		got.TestLatencyMillis != exit.TestLatencyMillis || got.TestJitterMillis != exit.TestJitterMillis ||
		got.TestSpeedBytesPerSecond != exit.TestSpeedBytesPerSecond || got.TestState != exit.TestState ||
		got.TestStartedMillis != exit.TestStartedMillis ||
		got.TestLatencyProgress != exit.TestLatencyProgress || got.TestSpeedProgress != exit.TestSpeedProgress ||
		got.TestRunId != exit.TestRunId || !got.TestSpeedConnecting || !got.TestLegacy || !got.TestSpeedAtLeast {
		t.Fatalf("crossed as %+v", got)
	}
	if bare := (&Exit{}); newExitRpc(bare).toExit().ProviderClientId != nil {
		t.Fatal("no provider crossed as the zero id")
	}
}

// Only a connection the provider does not answer, or refuses, makes it legacy:
// one cut off or too little reached the synthetic speed server, and one that
// failed on the device's own side (no remote route) says nothing of the
// provider.
func TestSpeedDownloadExitsMarkLegacyOnlyAProviderThatDoesNotAnswer(t *testing.T) {
	measured, unanswered, refused, cutOff, tooLittle, unrouted :=
		connect.NewId(), connect.NewId(), connect.NewId(), connect.NewId(), connect.NewId(), connect.NewId()
	providerIds := []connect.Id{measured, unanswered, refused, cutOff, tooLittle, unrouted}
	measurements := []*connect.ExitMeasurement{}
	for _, providerId := range providerIds {
		measurements = append(measurements, &connect.ExitMeasurement{ProviderClientId: providerId, SampleCount: 5, LatencyMillis: 30})
	}
	settings := defaultSpeedDownloadSettings()
	settings.ByteCount = 4 * 32 * 1024
	settings.ReadDuration = 0
	settings.MinByteCount = 2 * 32 * 1024
	speedCheck := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	speedCheck.begin(providerIds, time.UnixMilli(1_700_000_000_000))
	for _, measurement := range measurements {
		speedCheck.latencyMeasured(measurement)
	}
	pinned := map[netip.Addr]connect.Id{}
	pin := func(destination netip.Addr, providerClientId connect.Id) func() {
		pinned[destination] = providerClientId
		return func() { delete(pinned, destination) }
	}
	chunk := 32 * 1024
	requests := make(chan string, len(providerIds))
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(address)
		providerId := pinned[netip.MustParseAddr(host)]
		switch providerId {
		case unanswered:
			return nil, fmt.Errorf("connect: %w", context.DeadlineExceeded)
		case refused:
			return nil, errors.New("connection was refused")
		case unrouted:
			return nil, ErrTunnelNotConnected
		}
		client, server := net.Pipe()
		switch providerId {
		case cutOff:
			testingSpeedServer(t, server, "403 Forbidden", 0, nil, requests)
		case tooLittle:
			testingSpeedServer(t, server, "200 OK", 2*chunk, []int{chunk, chunk}, requests)
		default:
			testingSpeedServer(t, server, "200 OK", 4*chunk, []int{chunk, chunk, chunk, chunk}, requests)
		}
		return client, nil
	}
	speedDownloadExits(context.Background(), measurements, pin, dial, settings, testingStepClock(100*time.Millisecond), nil, speedCheck, nil, nil)

	exits := NewExitList()
	for _, providerId := range providerIds {
		exits.Add(&Exit{ProviderClientId: newId(providerId)})
	}
	speedCheck.annotate(exits)
	legacy := map[connect.Id]bool{unanswered: true, refused: true}
	for i, exit := range exits.getAll() {
		providerId := providerIds[i]
		if exit.TestLegacy != legacy[providerId] || exit.TestState != ProviderSpeedStateDone || exit.TestSpeedProgress != 1 {
			t.Errorf("exit %d: legacy %t, state %s, progress %v; want legacy %t, done", i, exit.TestLegacy, exit.TestState, exit.TestSpeedProgress, legacy[providerId])
		}
		if (providerId == measured) != (0 < exit.TestSpeedBytesPerSecond) {
			t.Errorf("exit %d: speed %d", i, exit.TestSpeedBytesPerSecond)
		}
	}
}

// A download's connection has the connect budget, seconds rather than the
// download's whole timeout, longer for a provider whose pings measured a long
// round trip, and never past the timeout; with no budget, the timeout alone.
func TestSpeedDownloadGivesItsConnectionTheConnectBudget(t *testing.T) {
	settings := defaultSpeedDownloadSettings()
	budget := func(latencyMillis float64) time.Duration {
		return speedDownloadConnectTimeout(settings, &connect.ExitMeasurement{SampleCount: 5, LatencyMillis: latencyMillis})
	}
	cases := []struct {
		latencyMillis float64
		want          time.Duration
	}{
		{40, 3 * time.Second},
		{1500, 4500 * time.Millisecond},
		{5000, 8 * time.Second},
	}
	for _, c := range cases {
		if got := budget(c.latencyMillis); got != c.want {
			t.Errorf("latency %v ms: budget %v, want %v", c.latencyMillis, got, c.want)
		}
	}

	// the dial's deadline is the budget's, set before the dial
	var dialDeadline, dialTime time.Time
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		dialDeadline, _ = ctx.Deadline()
		dialTime = time.Now()
		return nil, errors.New("connection was refused")
	}
	pin := func(netip.Addr) func() { return func() {} }
	if _, err := speedDownload(context.Background(), pin, dial, netip.MustParseAddr("198.18.1.1"), settings, 3*time.Second, time.Now, nil); err == nil {
		t.Fatal("a refused connection measured")
	}
	if wait := dialDeadline.Sub(dialTime); wait <= 0 || 3*time.Second < wait {
		t.Fatalf("the dial's deadline was %v after it dialed, want at most the 3 s budget", wait)
	}
	noBudget := *settings
	noBudget.ConnectTimeout = 0
	if got := speedDownloadConnectTimeout(&noBudget, &connect.ExitMeasurement{SampleCount: 5, LatencyMillis: 40}); got != 0 {
		t.Fatalf("no budget: %v", got)
	}
}

// The device process's TestConnectedProvidersRun.
type testingSpeedRunDeviceProcess struct {
	runId int64
}

func (self *testingSpeedRunDeviceProcess) TestConnectedProvidersRun(runId int64, run *int64) error {
	self.runId = runId
	*run = runId
	return nil
}

// A device process too old to have runs: the old start only.
type testingSpeedNoRunDeviceProcess struct {
	exitCount int32
}

func (self *testingSpeedNoRunDeviceProcess) TestConnectedProviders(_ RpcNoArg, exitCount *int32) error {
	*exitCount = self.exitCount
	return nil
}

// A remote device starts its process's pass with the run; a process too old to
// have runs starts one with none, answered 0 (an unknown run), or -1 with no
// exit to measure, and keeps the rpc session.
func TestDeviceRemoteTestConnectedProvidersRunFallsBackForAnOlderProcess(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	if run := deviceRemote.TestConnectedProvidersRun(5); run != speedCheckRunNone {
		t.Fatalf("with no device process: run %d", run)
	}

	process := &testingSpeedRunDeviceProcess{}
	testExtenderProvideDeviceProcess(t, deviceRemote, process)
	if run := deviceRemote.TestConnectedProvidersRun(5); run != 5 || process.runId != 5 {
		t.Fatalf("run %d, the process started %d", run, process.runId)
	}

	testExtenderProvideDeviceProcess(t, deviceRemote, &testingSpeedNoRunDeviceProcess{exitCount: 3})
	if run := deviceRemote.TestConnectedProvidersRun(5); run != 0 {
		t.Fatalf("an older process with exits: run %d, want 0", run)
	}
	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("the missing method tore the rpc session down")
	}
	testExtenderProvideDeviceProcess(t, deviceRemote, &testingSpeedNoRunDeviceProcess{})
	if run := deviceRemote.TestConnectedProvidersRun(5); run != speedCheckRunNone {
		t.Fatalf("an older process with no exit: run %d, want -1", run)
	}
}
