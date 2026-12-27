//go:build !sidecar_page

package sdk

// device_local_speed_check.go -- the device side of the Advanced editor's
// speed check (provider_speed_check.go): one pass at a time, run in the
// background, of the multi client's latency measurement of every exit
// (connect RemoteUserNatMultiClient.MeasureExitsObserved), then a download
// through each exit in turn (device_local_speed_download.go), in the order of
// the provider list.
//
// The pass reports each provider's progress on its exits as it goes
// (GetExits, Exit.Test*): its state (ProviderSpeedState*), its latency once
// measured, its speed once downloaded, the run that started the pass, the
// time the pass started, and the time it completed, 0 while it runs. Each
// measurement's progress runs from 0 to 1 and never back: the latency's, the
// pings done (answered or not) of those planned; the download's, the bytes
// received against those asked for, under 1 until the download ends (owner,
// 2026-12-09: "Fill on data only"). Until its download's first byte the
// provider is connecting (Exit.TestSpeedConnecting), its progress unmoved.
// The speed check view controller starts a pass and reads the exits for its
// rows, so a remote device needs only the start call and the exits it
// already reads.
//
// The run (Exit.TestRunId): the speed check view controller starts a pass
// with an id of its own (DeviceLocal.TestConnectedProvidersRun) and takes
// only the exits of that run, so an earlier pass, as a remote device's last
// read of the exits may still hold it, is never taken for its own.
//
// Legacy (owner, 2026-12-09: "show them as speed test not supported ... just
// call it a legacy as soon as we know"): a provider that does not serve the
// synthetic speed range answers no connection to it, or refuses it. The
// first of its downloads whose connection is not answered within the connect
// budget (speedDownloadSettings.ConnectTimeout), or is refused, marks the
// provider legacy at once: its test is done, with its latency, no speed and
// its progress complete, and its later downloads are skipped. A connection
// the range answers that then measures nothing (cut off, too little) is the
// provider's download failing, not legacy: the provider serves the range.
//
// A provider removed during the pass (RemoveConnectedProvider) skips the rest
// of its test: a download in flight is canceled, a later one never starts,
// and its exits report nothing of the pass.
//
// Optimize (device_optimize.go) runs passes of its own through the same check,
// so one pass runs at a time, with speedCheckPassOptions: fewer bytes, some of
// the exits only, and a second try before an exit counts as failed
// (device_local_speed_second_try.go).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// A provider's state in a speed check pass (Exit.TestState,
// ProviderSpeedResult.State).
const (
	// in the pass, not yet measured, or measured and waiting for its download
	ProviderSpeedStateWaiting = "waiting"
	// its latency is being measured
	ProviderSpeedStateTestingLatency = "testing_latency"
	// its speed is being measured
	ProviderSpeedStateTestingSpeed = "testing_speed"
	// its test is done
	ProviderSpeedStateDone = "done"
	// it answered none of the test's pings
	ProviderSpeedStateNoAnswer = "no_answer"
)

type deviceSpeedCheckSettings struct {
	// The longest one pass may run. The latency of a full window, measured
	// four exits at a time, takes seconds; each download at most
	// speedDownloadSettings.Timeout, one exit at a time. Two minutes covers a
	// window of a dozen exits. Non-positive bounds it by the device's lifetime
	// only.
	PassTimeout time.Duration
	// The latency measurement of each exit (connect.DefaultExitMeasureSettings).
	ExitMeasureSettings *connect.ExitMeasureSettings
	// The download through each exit (defaultSpeedDownloadSettings). nil
	// measures latency only.
	DownloadSettings *speedDownloadSettings
	// The steps of the Advanced editor's own pass while memory is low
	// (device_local_speed_memory.go).
	StepGateSettings *speedStepGateSettings
}

func defaultDeviceSpeedCheckSettings() *deviceSpeedCheckSettings {
	return &deviceSpeedCheckSettings{
		PassTimeout:         120 * time.Second,
		ExitMeasureSettings: connect.DefaultExitMeasureSettings(),
		DownloadSettings:    defaultSpeedDownloadSettings(),
		StepGateSettings:    defaultSpeedStepGateSettings(),
	}
}

// The passes of one device and the latest one's progress. Safe for concurrent
// use.
type deviceSpeedCheck struct {
	settings *deviceSpeedCheckSettings
	// the clock of the downloads' progress
	now func() time.Time
	// hears that a pass began or ended, with no lock held. Set before the
	// check is used; nil hears nothing
	changed func()
	// changes the exits' path of a pass. Set by a test before the device
	// connects
	testingExitsPath func(path *speedProofExitsPath)

	stateLock sync.Mutex
	running   bool
	// the latest pass, running or completed; nil before the first
	pass *deviceSpeedCheckPass
}

// One pass: when it started and completed, and each provider's progress. Its
// methods take the check's stateLock and change it only while it is the
// check's running pass, so the reports of a pass that was stopped never touch
// the next one.
type deviceSpeedCheckPass struct {
	check *deviceSpeedCheck
	// the run that started the pass (Exit.TestRunId), 0 for a pass started
	// with none
	runId int64
	// its download, the check's own when the pass asks for no other
	downloadSettings *speedDownloadSettings
	// it asks for pings only (speedCheckPassOptions)
	pingOnly bool
	// what its steps ask (speedCheckPassOptions)
	gate *speedStepGate
	// the most its speeds say, "at least this", 0 for no such bound
	// (readsAtMost)
	maxBytesPerSecond float64
	// whether an exit that fails is tried a second time before it counts
	// (device_local_speed_second_try.go)
	secondTry bool
	// why the pass proved nothing about any exit, "" when it did
	inconclusive string
	startedTime  time.Time
	// zero while the pass runs
	finishedTime time.Time
	// stopped before it completed (deviceSpeedCheck.stop)
	stopped bool
	// cancels the pass's pings and downloads
	cancel    context.CancelFunc
	providers map[connect.Id]*deviceSpeedCheckProvider
}

// One provider's progress in a pass.
type deviceSpeedCheckProvider struct {
	state string
	// its latency measurement, once complete
	measurement *connect.ExitMeasurement
	// its download speed in bytes per second, once measured
	hasSpeed bool
	speed    float64
	// how far along its latency and its download are, 0 to 1, never back
	latencyProgress float64
	speedProgress   float64
	// its download: when it started, when its first byte came, and the bytes
	// of its body so far
	downloadStartTime     time.Time
	downloadFirstReadTime time.Time
	downloadByteCount     int64
	// removed during the pass: the rest of its test is skipped
	skipped bool
	// does not serve the synthetic speed range (see the file comment)
	legacy bool
	// failed once, waiting for its second try
	suspect bool
	// failed its first try, whatever the second said
	failed bool
	// that was a connection not answered or refused, though every ping before
	// it came back. No longer once the second try showed anything else
	unsupported bool
	// its first try delivered, with a pause in it
	paused bool
	// its second try proved nothing: neither working nor failed
	unproven bool
	// cancels its download in flight
	cancelDownload context.CancelFunc
}

func newDeviceSpeedCheck(settings *deviceSpeedCheckSettings) *deviceSpeedCheck {
	return &deviceSpeedCheck{
		settings: settings,
		now:      time.Now,
	}
}

// Claims the next pass over the providers, each waiting; false while one runs.
func (self *deviceSpeedCheck) begin(providerClientIds []connect.Id, startedTime time.Time) bool {
	return self.beginPass(providerClientIds, startedTime, func() {}, 0) != nil
}

// How one pass differs from the Advanced editor's, which has only a run.
type speedCheckPassOptions struct {
	runId int64
	// the download of each exit, nil for the check's own
	downloadSettings *speedDownloadSettings
	// the providers to test, nil for every exit's. The pings still go to every
	// exit
	providerClientIds []connect.Id
	// what only Optimize asks of a pass, nil for none
	// (device_local_speed_second_try.go)
	proof *speedProofSettings
	// asks the exits for an answer to their pings only, with proof
	pingOnly bool
	// asked before each step of a pass, nil for none
	// (device_local_speed_memory.go)
	gate *speedStepGate
}

// Claims the next pass of the run over the providers, each waiting, which
// cancel stops; nil while one runs.
func (self *deviceSpeedCheck) beginPass(providerClientIds []connect.Id, startedTime time.Time, cancel context.CancelFunc, runId int64) *deviceSpeedCheckPass {
	return self.beginPassWith(providerClientIds, startedTime, cancel, speedCheckPassOptions{runId: runId})
}

func (self *deviceSpeedCheck) beginPassWith(providerClientIds []connect.Id, startedTime time.Time, cancel context.CancelFunc, options speedCheckPassOptions) *deviceSpeedCheckPass {
	pass := func() *deviceSpeedCheckPass {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.running {
			return nil
		}
		self.running = true
		downloadSettings := options.downloadSettings
		if downloadSettings == nil {
			downloadSettings = self.settings.DownloadSettings
		}
		if options.pingOnly {
			downloadSettings = nil
		}
		pass := &deviceSpeedCheckPass{
			check:            self,
			runId:            options.runId,
			downloadSettings: downloadSettings,
			pingOnly:         options.pingOnly,
			gate:             options.gate,
			secondTry:        options.proof != nil,
			startedTime:      startedTime,
			cancel:           cancel,
			providers:        map[connect.Id]*deviceSpeedCheckProvider{},
		}
		for _, providerClientId := range providerClientIds {
			pass.providers[providerClientId] = &deviceSpeedCheckProvider{state: ProviderSpeedStateWaiting}
		}
		self.pass = pass
		return pass
	}()
	if pass != nil {
		self.notifyChanged()
	}
	return pass
}

// Must be called with no lock held.
func (self *deviceSpeedCheck) notifyChanged() {
	if self.changed != nil {
		self.changed()
	}
}

// The run of the running pass, and whether one runs.
func (self *deviceSpeedCheck) runningRunId() (int64, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.running || self.pass == nil {
		return 0, false
	}
	return self.pass.runId, true
}

// The running pass, nil for none.
func (self *deviceSpeedCheck) runningPass() *deviceSpeedCheckPass {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.running {
		return nil
	}
	return self.pass
}

// The running pass's reports, as the pass goroutine makes them. With no pass
// running they change nothing.
func (self *deviceSpeedCheck) latencyStarted(providerClientId connect.Id) {
	if pass := self.runningPass(); pass != nil {
		pass.latencyStarted(providerClientId)
	}
}

func (self *deviceSpeedCheck) latencySampled(providerClientId connect.Id, doneCount int, sampleCount int) {
	if pass := self.runningPass(); pass != nil {
		pass.latencySampled(providerClientId, doneCount, sampleCount)
	}
}

func (self *deviceSpeedCheck) latencyMeasured(measurement *connect.ExitMeasurement) {
	if pass := self.runningPass(); pass != nil {
		pass.latencyMeasured(measurement)
	}
}

func (self *deviceSpeedCheck) downloadStarting(ctx context.Context, providerClientId connect.Id) (context.Context, bool) {
	if pass := self.runningPass(); pass != nil {
		return pass.downloadStarting(ctx, providerClientId)
	}
	return ctx, false
}

func (self *deviceSpeedCheck) downloadRead(providerClientId connect.Id, bodyByteCount int64, firstReadTime time.Time) {
	if pass := self.runningPass(); pass != nil {
		pass.downloadRead(providerClientId, bodyByteCount, firstReadTime)
	}
}

func (self *deviceSpeedCheck) downloadMeasured(providerClientId connect.Id, bytesPerSecond float64, measured bool) {
	if pass := self.runningPass(); pass != nil {
		pass.downloadMeasured(providerClientId, bytesPerSecond, measured)
	}
}

func (self *deviceSpeedCheck) downloadLegacy(providerClientId connect.Id) {
	if pass := self.runningPass(); pass != nil {
		pass.downloadLegacy(providerClientId)
	}
}

// Completes the running pass.
func (self *deviceSpeedCheck) finish(finishedTime time.Time) {
	if pass := self.runningPass(); pass != nil {
		pass.finish(finishedTime)
	}
}

// The provider's progress while the pass is the running one, nil otherwise
// or when it has none or was skipped. Must be called with the check's
// stateLock.
func (self *deviceSpeedCheckPass) runningProviderWithLock(providerClientId connect.Id) *deviceSpeedCheckProvider {
	if !self.check.running || self.check.pass != self {
		return nil
	}
	provider := self.providers[providerClientId]
	if provider == nil || provider.skipped {
		return nil
	}
	return provider
}

// The provider's pings start.
func (self *deviceSpeedCheckPass) latencyStarted(providerClientId connect.Id) {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	if provider := self.runningProviderWithLock(providerClientId); provider != nil {
		provider.state = ProviderSpeedStateTestingLatency
	}
}

// One more of the provider's pings is done, answered or not.
func (self *deviceSpeedCheckPass) latencySampled(providerClientId connect.Id, doneCount int, sampleCount int) {
	if sampleCount <= 0 {
		return
	}
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	if provider := self.runningProviderWithLock(providerClientId); provider != nil {
		provider.latencyProgress = max(provider.latencyProgress, min(1, float64(doneCount)/float64(sampleCount)))
	}
}

// The provider's latency is measured: no answer ends its test, else it waits
// for its download, or is done when the pass downloads nothing.
func (self *deviceSpeedCheckPass) latencyMeasured(measurement *connect.ExitMeasurement) {
	if measurement == nil {
		return
	}
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.runningProviderWithLock(measurement.ProviderClientId)
	if provider == nil {
		return
	}
	provider.measurement = measurement
	provider.latencyProgress = 1
	switch {
	case measurement.SampleCount == 0 && self.secondTry:
		// asked once more before it counts as no answer
		self.suspectWithLock(provider)
	case measurement.SampleCount == 0:
		provider.state = ProviderSpeedStateNoAnswer
	case self.downloadSettings == nil:
		provider.state = ProviderSpeedStateDone
	default:
		provider.state = ProviderSpeedStateWaiting
	}
}

// The provider's download starts: returns its own context, which skipping the
// provider or stopping the pass cancels, or false to skip it, as for a
// provider that answered no ping or is legacy. The download connects until
// its first byte.
func (self *deviceSpeedCheckPass) downloadStarting(ctx context.Context, providerClientId connect.Id) (context.Context, bool) {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.runningProviderWithLock(providerClientId)
	if provider == nil || provider.state == ProviderSpeedStateNoAnswer || provider.legacy {
		return ctx, false
	}
	downloadCtx, cancel := context.WithCancel(ctx)
	provider.cancelDownload = cancel
	provider.state = ProviderSpeedStateTestingSpeed
	provider.downloadStartTime = self.check.now()
	provider.downloadFirstReadTime = time.Time{}
	provider.downloadByteCount = 0
	return downloadCtx, true
}

// The provider's download read more of its body: bodyByteCount so far, its
// first read at firstReadTime.
func (self *deviceSpeedCheckPass) downloadRead(providerClientId connect.Id, bodyByteCount int64, firstReadTime time.Time) {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.runningProviderWithLock(providerClientId)
	if provider == nil || provider.state != ProviderSpeedStateTestingSpeed {
		return
	}
	provider.downloadByteCount = max(provider.downloadByteCount, bodyByteCount)
	if provider.downloadFirstReadTime.IsZero() {
		provider.downloadFirstReadTime = firstReadTime
	}
}

// How far along the provider's download is (see the file comment): the bytes
// of its body against those asked for, nothing for the time it has run. Must
// be called with the check's stateLock.
func (self *deviceSpeedCheck) speedProgressWithLock(provider *deviceSpeedCheckProvider) float64 {
	if provider.state != ProviderSpeedStateTestingSpeed {
		return provider.speedProgress
	}
	progress := 0.0
	if self.pass != nil && self.pass.downloadSettings != nil && 0 < self.pass.downloadSettings.ByteCount {
		progress = float64(provider.downloadByteCount) / float64(self.pass.downloadSettings.ByteCount)
	}
	// 1 only once the download ended
	progress = min(progress, speedCheckProgressRunningMax)
	provider.speedProgress = max(provider.speedProgress, progress)
	return provider.speedProgress
}

// Whether the provider's download connects: it started, and its first byte
// has not come. Must be called with the check's stateLock.
func speedDownloadConnectingWithLock(provider *deviceSpeedCheckProvider) bool {
	return provider.state == ProviderSpeedStateTestingSpeed && provider.downloadFirstReadTime.IsZero()
}

// The most a measurement still running reads: it reads 1 when it ends.
const speedCheckProgressRunningMax = 0.99

// The provider's download ended, with its speed when measured.
func (self *deviceSpeedCheckPass) downloadMeasured(providerClientId connect.Id, bytesPerSecond float64, measured bool) {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.providers[providerClientId]
	if provider == nil {
		return
	}
	if provider.cancelDownload != nil {
		provider.cancelDownload()
		provider.cancelDownload = nil
	}
	if self.runningProviderWithLock(providerClientId) == nil {
		return
	}
	if !measured && self.secondTry && !provider.suspect {
		self.suspectWithLock(provider)
		return
	}
	provider.state = ProviderSpeedStateDone
	provider.speedProgress = 1
	provider.suspect = false
	if measured {
		provider.hasSpeed = true
		provider.speed = bytesPerSecond
	}
}

// The provider's download connected to nothing (see the file comment): the
// provider is legacy, its test done at once, with no speed and its progress
// complete.
func (self *deviceSpeedCheckPass) downloadLegacy(providerClientId connect.Id) {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.providers[providerClientId]
	if provider == nil {
		return
	}
	if provider.cancelDownload != nil {
		provider.cancelDownload()
		provider.cancelDownload = nil
	}
	if self.runningProviderWithLock(providerClientId) == nil {
		return
	}
	if self.secondTry && !provider.suspect {
		self.suspectWithLock(provider)
		measurement := provider.measurement
		provider.unsupported = measurement != nil && 0 < measurement.SampleCount && measurement.LostCount == 0
		return
	}
	provider.state = ProviderSpeedStateDone
	provider.speedProgress = 1
	provider.suspect = false
	provider.legacy = true
	provider.hasSpeed = false
	provider.speed = 0
}

// Skips the rest of the provider's test in the running pass, canceling its
// download in flight. Its exits report nothing of the pass.
func (self *deviceSpeedCheck) skip(providerClientId connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.running || self.pass == nil {
		return
	}
	provider := self.pass.runningProviderWithLock(providerClientId)
	if provider == nil {
		return
	}
	provider.skipped = true
	if provider.cancelDownload != nil {
		provider.cancelDownload()
		provider.cancelDownload = nil
	}
}

// Completes the pass, if it is still the running one. A provider the pass
// did not finish is done with its latency, or did not answer without one; in a
// pass with a second try it proved nothing, and waits.
func (self *deviceSpeedCheckPass) finish(finishedTime time.Time) {
	if self.finishRunning(finishedTime) {
		self.check.notifyChanged()
	}
}

// Returns whether the pass was the running one.
func (self *deviceSpeedCheckPass) finishRunning(finishedTime time.Time) bool {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	if !self.check.running || self.check.pass != self {
		return false
	}
	self.check.running = false
	self.finishedTime = finishedTime
	for _, provider := range self.providers {
		if provider.cancelDownload != nil {
			provider.cancelDownload()
			provider.cancelDownload = nil
		}
		if self.secondTry {
			if provider.state != ProviderSpeedStateDone && provider.state != ProviderSpeedStateNoAnswer {
				provider.unprovenWithLock()
			}
			continue
		}
		switch provider.state {
		case ProviderSpeedStateDone, ProviderSpeedStateNoAnswer:
		default:
			// what the pass did not finish ends here
			provider.latencyProgress = 1
			if provider.measurement != nil && 0 < provider.measurement.SampleCount {
				provider.state = ProviderSpeedStateDone
				provider.speedProgress = 1
			} else {
				provider.state = ProviderSpeedStateNoAnswer
			}
		}
	}
	return true
}

// Stops the running pass at once: its pings and downloads cancel through its
// context, and the next pass may begin right away. A provider whose test
// completed keeps it; one it did not complete waits again, with its latency
// when that was measured, and with nothing it had not measured. Returns
// whether a pass was running.
func (self *deviceSpeedCheck) stop(stoppedTime time.Time) bool {
	return self.stopWhere(stoppedTime, func(pass *deviceSpeedCheckPass) bool { return true })
}

// Stops the running pass when it is the run's.
func (self *deviceSpeedCheck) stopRun(runId int64, stoppedTime time.Time) bool {
	return self.stopWhere(stoppedTime, func(pass *deviceSpeedCheckPass) bool { return pass.runId == runId })
}

func (self *deviceSpeedCheck) stopWhere(stoppedTime time.Time, where func(pass *deviceSpeedCheckPass) bool) bool {
	stopped := self.stopRunning(stoppedTime, where)
	if stopped {
		self.notifyChanged()
	}
	return stopped
}

func (self *deviceSpeedCheck) stopRunning(stoppedTime time.Time, where func(pass *deviceSpeedCheckPass) bool) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.running || self.pass == nil || !where(self.pass) {
		return false
	}
	pass := self.pass
	self.running = false
	pass.stopped = true
	pass.finishedTime = stoppedTime
	if pass.cancel != nil {
		pass.cancel()
	}
	for _, provider := range pass.providers {
		if provider.cancelDownload != nil {
			provider.cancelDownload()
			provider.cancelDownload = nil
		}
		switch provider.state {
		case ProviderSpeedStateDone, ProviderSpeedStateNoAnswer:
		default:
			provider.state = ProviderSpeedStateWaiting
			if provider.measurement != nil && 0 < provider.measurement.SampleCount {
				provider.latencyProgress = 1
			} else {
				provider.measurement = nil
				provider.latencyProgress = 0
			}
			provider.hasSpeed = false
			provider.speed = 0
			provider.speedProgress = 0
		}
	}
	return true
}

// Puts the latest pass's progress of each exit's provider on the exit.
func (self *deviceSpeedCheck) annotate(exits *ExitList) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.pass == nil {
		return
	}
	for _, exit := range exits.getAll() {
		if exit == nil || exit.ProviderClientId == nil {
			continue
		}
		provider := self.pass.providers[exit.ProviderClientId.toConnectId()]
		if provider == nil || provider.skipped {
			continue
		}
		exit.TestRunId = self.pass.runId
		exit.TestStartedMillis = self.pass.startedTime.UnixMilli()
		exit.TestState = provider.state
		exit.TestLatencyProgress = provider.latencyProgress
		exit.TestSpeedProgress = self.speedProgressWithLock(provider)
		exit.TestSpeedConnecting = speedDownloadConnectingWithLock(provider)
		exit.TestLegacy = provider.legacy
		if !self.pass.finishedTime.IsZero() {
			exit.TestedMillis = self.pass.finishedTime.UnixMilli()
		}
		if measurement := provider.measurement; measurement != nil {
			exit.TestSampleCount = int32(measurement.SampleCount)
			exit.TestLostCount = int32(measurement.LostCount)
			exit.TestLatencyMillis = measurement.LatencyMillis
			exit.TestJitterMillis = measurement.JitterMillis
		}
		if provider.hasSpeed {
			speed := provider.speed
			if most := self.pass.maxBytesPerSecond; 0 < most && most <= speed {
				speed = most
				exit.TestSpeedAtLeast = true
			}
			exit.TestSpeedBytesPerSecond = int64(speed)
		}
	}
}

// The pass uses such a download. One that ends once it reads fast
// (speedMeterSettings.EndsEarly) doesn't tell how much faster the exit is, so
// from then on the exits' speeds compare up to that reading only: past it, one
// exit would look slow beside another just because its download was the small
// one.
func (self *deviceSpeedCheckPass) readsAtMost(settings *speedDownloadSettings) {
	if settings == nil || settings.Meter == nil || !settings.Meter.EndsEarly {
		return
	}
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	self.maxBytesPerSecond = settings.Meter.FastBytesPerSecond
}

// Ends a pass that memory left no time for another step. One that proves what
// it says ends with what it proved (device_local_speed_second_try.go). In the
// Advanced editor's own, a provider with no result waits again, as after a
// stop: it did not fail.
func (self *deviceSpeedCheckPass) endShortOfMemory(log connect.Logger) {
	if self.secondTry {
		self.endInconclusive(speedInconclusiveMemory, log)
		self.finish(time.Now())
		return
	}
	self.check.stopWhere(time.Now(), func(pass *deviceSpeedCheckPass) bool { return pass == self })
}

// The progress of a pass's downloads (deviceSpeedCheck).
type speedDownloadProgress interface {
	// the provider's download starts: its own context, or false to skip it
	downloadStarting(ctx context.Context, providerClientId connect.Id) (context.Context, bool)
	// the provider's download read more of its body
	downloadRead(providerClientId connect.Id, bodyByteCount int64, firstReadTime time.Time)
	// the provider's download ended, with its speed when measured
	downloadMeasured(providerClientId connect.Id, bytesPerSecond float64, measured bool)
	// the provider's download connected to nothing: it is legacy
	downloadLegacy(providerClientId connect.Id)
}

// Progress that also hears that a download delivered with a pause in it
// (errSpeedDownloadPaused), before downloadMeasured.
type speedDownloadPauseProgress interface {
	downloadPaused(providerClientId connect.Id)
}

// Downloads through each measured exit in turn and returns the speeds by
// provider client id, in bytes per second. An exit with no provider to pin,
// that answered no ping, or that progress skips (a legacy provider's later
// exits among them) gets none, and one whose download fails has no speed.
// pin is connect RemoteUserNatMultiClient.PinDestinationExit; now is the
// clock; progress may be nil.
//
// Each download's connection has the connect budget (speedDownloadConnectTimeout).
// One the provider does not answer within it, or refuses, makes the provider
// legacy (see the file comment) through progress.downloadLegacy. A failure of
// the device's own, no remote route or its sockets closed, says nothing of the
// provider and does not.
//
// The log gets one line for the pass at its default level, how its downloads
// ended, by count and with no provider named: measured; no answer, a
// connection not answered within the connect budget, and refused, the two
// that make a provider legacy; cut off, answered with nothing measurable; too
// little, a body under MinByteCount; unrouted, the device's own failure; and
// ended with the pass, stopped or skipped. Each failure, with its provider, is
// logged at level 1.
//
// It ends before the next download once next or goOn is false. next, when set,
// is asked before each download, which takes the settings it returns; goOn,
// when set, after each, with its result.
func speedDownloadExits(
	ctx context.Context,
	measurements []*connect.ExitMeasurement,
	pin func(destination netip.Addr, providerClientId connect.Id) func(),
	dial func(ctx context.Context, address string) (net.Conn, error),
	settings *speedDownloadSettings,
	now func() time.Time,
	log connect.Logger,
	progress speedDownloadProgress,
	next func() (settings *speedDownloadSettings, ok bool),
	goOn func(bytesPerSecond float64, measured bool) bool,
) map[connect.Id]float64 {
	speeds := map[connect.Id]float64{}
	// how each download ended, in the order the log line counts them
	outcomes := []string{"measured", "no_answer", "refused", "cut_off", "too_little", "unrouted", "ended"}
	outcomeCounts := map[string]int{}
	downloadCount := 0
	outcomeOf := func(downloadCtx context.Context, err error) string {
		var dialErr *speedDownloadDialError
		var timeoutErr interface{ Timeout() bool }
		switch {
		case err == nil:
			return "measured"
		case downloadCtx.Err() != nil:
			return "ended"
		case errors.As(err, &dialErr):
			switch {
			case errors.Is(dialErr.err, ErrTunnelNotConnected), errors.Is(dialErr.err, net.ErrClosed):
				return "unrouted"
			case errors.Is(dialErr.err, context.DeadlineExceeded),
				errors.As(dialErr.err, &timeoutErr) && timeoutErr.Timeout():
				return "no_answer"
			default:
				return "refused"
			}
		case errors.Is(err, errSpeedDownloadTooLittle):
			return "too_little"
		default:
			return "cut_off"
		}
	}
	defer func() {
		if log == nil || downloadCount == 0 {
			return
		}
		line := fmt.Sprintf("[speed]downloads=%d", downloadCount)
		for _, outcome := range outcomes {
			line += fmt.Sprintf(" %s=%d", outcome, outcomeCounts[outcome])
		}
		log.Infof("%s\n", line)
	}()
	for i, measurement := range measurements {
		address, ok := speedDownloadAddress(i)
		if !ok || ctx.Err() != nil {
			break
		}
		if measurement == nil || measurement.ProviderClientId == (connect.Id{}) || measurement.SampleCount == 0 {
			continue
		}
		exitSettings := settings
		if next != nil {
			if exitSettings, ok = next(); !ok {
				break
			}
		}
		if !exitSettings.Budget.covers(exitSettings.ByteCount) {
			// the rest stay untested
			break
		}
		if exitSettings.Meter != nil {
			exitSettings = exitSettings.forExit(measurement)
		}
		providerClientId := measurement.ProviderClientId
		downloadCtx := ctx
		if progress != nil {
			var start bool
			downloadCtx, start = progress.downloadStarting(ctx, providerClientId)
			if !start {
				continue
			}
		}
		pinExit := func(address netip.Addr) func() {
			return pin(address, providerClientId)
		}
		var onRead func(bodyByteCount int64, firstReadTime time.Time)
		if progress != nil {
			onRead = func(bodyByteCount int64, firstReadTime time.Time) {
				progress.downloadRead(providerClientId, bodyByteCount, firstReadTime)
			}
		}
		speed, err := speedDownload(downloadCtx, pinExit, dial, address, exitSettings, speedDownloadConnectTimeout(exitSettings, measurement), now, onRead)
		outcome := outcomeOf(downloadCtx, err)
		downloadCount += 1
		outcomeCounts[outcome] += 1
		if progress != nil {
			switch outcome {
			case "no_answer", "refused":
				progress.downloadLegacy(providerClientId)
			default:
				if pauseProgress, ok := progress.(speedDownloadPauseProgress); ok && errors.Is(err, errSpeedDownloadPaused) {
					pauseProgress.downloadPaused(providerClientId)
				}
				progress.downloadMeasured(providerClientId, speed, err == nil)
			}
		}
		if err != nil {
			if log != nil && log.V(1).Enabled() {
				log.Infof("[speed]download provider=%s %s err=%v\n", providerClientId, outcome, err)
			}
		} else {
			speeds[providerClientId] = speed
		}
		if goOn != nil && !goOn(speed, err == nil) {
			break
		}
	}
	return speeds
}

// The budget of a download's connection to the synthetic speed address: the
// settings' ConnectTimeout, or ConnectTimeoutRttFactor times the round trip
// the provider's pings measured when that is longer, so a provider far away
// is not taken for one that does not answer; never past Timeout. Non-positive
// is no budget of its own.
func speedDownloadConnectTimeout(settings *speedDownloadSettings, measurement *connect.ExitMeasurement) time.Duration {
	connectTimeout := settings.ConnectTimeout
	if connectTimeout <= 0 {
		return 0
	}
	if 0 < settings.ConnectTimeoutRttFactor && 0 < measurement.SampleCount && 0 < measurement.LatencyMillis {
		connectTimeout = max(connectTimeout, time.Duration(settings.ConnectTimeoutRttFactor*measurement.LatencyMillis*float64(time.Millisecond)))
	}
	if 0 < settings.Timeout {
		connectTimeout = min(connectTimeout, settings.Timeout)
	}
	return connectTimeout
}

// The measurements in the order of the provider list, the rest after it in
// the order they came.
func speedCheckDownloadOrder(measurements []*connect.ExitMeasurement, locations []*ConnectedProviderLocation) []*connect.ExitMeasurement {
	listOrder := map[connect.Id]int{}
	for i, location := range locations {
		if location == nil || location.ClientId == nil {
			continue
		}
		if _, ok := listOrder[location.ClientId.toConnectId()]; !ok {
			listOrder[location.ClientId.toConnectId()] = i
		}
	}
	ordered := slices.DeleteFunc(slices.Clone(measurements), func(measurement *connect.ExitMeasurement) bool {
		return measurement == nil
	})
	slices.SortStableFunc(ordered, func(a *connect.ExitMeasurement, b *connect.ExitMeasurement) int {
		aIndex, aListed := listOrder[a.ProviderClientId]
		bIndex, bListed := listOrder[b.ProviderClientId]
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
	return ordered
}

// TestConnectedProviders starts one speed check pass over the connection's
// exits in the background, with no run (TestConnectedProvidersRun), and
// returns how many exits it measures: 0 while disconnected. While a pass runs
// it starts none and returns the exits that one measures. The pass's progress
// arrives on GetExits (Exit.Test*), each exit's TestedMillis the time the
// pass completed.
func (self *DeviceLocal) TestConnectedProviders() int32 {
	exitCount, _ := self.testConnectedProviders(0)
	return exitCount
}

// TestConnectedProvidersRun starts one speed check pass of the run runId, a
// positive id of the caller's, as TestConnectedProviders does, and returns the
// run whose pass now runs: runId; while a pass runs, that pass's own run,
// which is 0 for one started with no run; and -1 when none can run, as while
// disconnected, or while the host allows none
// (DeviceLocalSettings.SpeedCheckGate). Each exit of the pass carries its run
// (Exit.TestRunId).
func (self *DeviceLocal) TestConnectedProvidersRun(runId int64) int64 {
	exitCount, run := self.testConnectedProviders(max(0, runId))
	if exitCount == 0 {
		return speedCheckRunNone
	}
	return run
}

// The run TestConnectedProvidersRun answers when no pass runs.
const speedCheckRunNone = int64(-1)

// Starts a pass of the run, and returns how many exits the running pass
// measures, 0 for none, and its run.
func (self *DeviceLocal) testConnectedProviders(runId int64) (int32, int64) {
	if self.speedCheck == nil {
		return 0, speedCheckRunNone
	}
	if pass := self.speedCheck.runningPass(); pass != nil && pass.pingOnly {
		// one that measures no speeds gives way to a test that does
		self.speedCheck.stopRun(pass.runId, time.Now())
	}
	release := func() {}
	if _, running := self.speedCheck.runningRunId(); !running {
		// one that runs is joined, which takes nothing more of the host
		var allowed bool
		release, allowed = self.speedCheckAllowed()
		if !allowed {
			return 0, speedCheckRunNone
		}
	}
	settings := self.speedCheck.settings
	options := speedCheckPassOptions{runId: runId}
	if 0 < settings.PassTimeout {
		options.gate = newSpeedStepGate(settings.StepGateSettings, time.Now(), settings.PassTimeout)
	}
	return self.startSpeedCheckPass(options, release)
}

// Asks the host for a pass (DeviceLocalSettings.SpeedCheckGate). release, not
// nil, gives it back, and may be called more than once.
func (self *DeviceLocal) speedCheckAllowed() (release func(), allowed bool) {
	if self.settings == nil || self.settings.SpeedCheckGate == nil {
		return func() {}, true
	}
	release, allowed = self.settings.SpeedCheckGate()
	if release == nil {
		return func() {}, allowed
	}
	return sync.OnceFunc(release), allowed
}

// Starts a pass, and returns how many exits the running pass measures, 0 for
// none, and its run. done is called once, when the pass this call started
// has ended, or at once when it started none.
func (self *DeviceLocal) startSpeedCheckPass(options speedCheckPassOptions, done func()) (int32, int64) {
	started := false
	defer func() {
		if !started {
			done()
		}
	}()
	multi, ok := self.multiClient()
	if !ok || self.speedCheck == nil {
		return 0, speedCheckRunNone
	}
	exits := multi.Exits()
	exitCount := int32(len(exits))
	if exitCount == 0 {
		return 0, speedCheckRunNone
	}
	providerClientIds := []connect.Id{}
	for _, exit := range exits {
		if exit != nil && exit.ProviderClientId != (connect.Id{}) &&
			(options.providerClientIds == nil || slices.Contains(options.providerClientIds, exit.ProviderClientId)) {
			providerClientIds = append(providerClientIds, exit.ProviderClientId)
		}
	}
	self.armSpeedStepGate(options.gate)
	settings := self.speedCheck.settings
	var ctx context.Context
	var cancel context.CancelFunc
	if 0 < settings.PassTimeout {
		ctx, cancel = context.WithTimeout(self.ctx, settings.PassTimeout)
	} else {
		ctx, cancel = context.WithCancel(self.ctx)
	}
	pass := self.speedCheck.beginPassWith(providerClientIds, time.Now(), cancel, options)
	if pass == nil {
		cancel()
		running, ok := self.speedCheck.runningRunId()
		if !ok {
			// the pass that ran ended as this one began: none runs
			return 0, speedCheckRunNone
		}
		return exitCount, running
	}
	started = true
	go connect.HandleError(func() {
		defer done()
		defer cancel()
		measureSettings := settings.ExitMeasureSettings
		low, ok := pass.gate.wait(ctx)
		if !ok {
			pass.endShortOfMemory(self.log)
			return
		}
		pingCtx := ctx
		if low {
			measureSettings = pass.gate.lowPingSettings
			var pingCancel context.CancelFunc
			pingCtx, pingCancel = context.WithDeadline(ctx, pass.gate.endTime)
			defer pingCancel()
		}
		measurements := multi.MeasureExitsObserved(pingCtx, measureSettings, &connect.ExitMeasureObserver{
			Started: pass.latencyStarted,
			Measured: func(measurement *connect.ExitMeasurement) {
				if measurement.SampleCount == 0 && pingCtx.Err() != nil {
					// the round was over before the exit had its time
					return
				}
				pass.latencyMeasured(measurement)
			},
			Sampled: pass.latencySampled,
		})
		if low && options.proof == nil && pingCtx.Err() != nil {
			pass.endShortOfMemory(self.log)
			return
		}
		if (pass.downloadSettings != nil || options.pingOnly) && ctx.Err() == nil {
			sockets := self.newSpeedDownloadSockets()
			path := &speedProofExitsPath{
				pin:  multi.PinDestinationExit,
				dial: sockets.dial,
				ping: func(ctx context.Context, settings *connect.ExitMeasureSettings) []*connect.ExitMeasurement {
					return multi.MeasureExits(ctx, settings)
				},
				inWindow: func(providerClientId connect.Id) bool {
					return slices.ContainsFunc(multi.Exits(), func(exit *connect.ExitInfo) bool {
						return exit != nil && !exit.Done && exit.ProviderClientId == providerClientId
					})
				},
				now: time.Now,
			}
			if testingExitsPath := self.speedCheck.testingExitsPath; testingExitsPath != nil {
				testingExitsPath(path)
			}
			if options.proof == nil {
				// top to bottom, as the rows show the provider list
				measurements = speedCheckDownloadOrder(measurements, self.GetConnectedProviderLocations().getAll())
				remaining := true
				speedDownloadExits(ctx, measurements, path.pin, path.dial, pass.downloadSettings, path.now, self.log, pass,
					func() (settings *speedDownloadSettings, ok bool) {
						settings, remaining = pass.nextDownload(ctx)
						return settings, remaining
					}, nil)
				if !remaining {
					pass.endShortOfMemory(self.log)
				}
			} else {
				speedProofExits(ctx, pass, measurements, path, options.proof, self.log)
			}
			sockets.close()
		}
		pass.finish(time.Now())
	}, func(err error) {
		// a pass that panicked is over
		pass.finish(time.Now())
	})
	return exitCount, options.runId
}

// StopTestingConnectedProviders stops the running speed check pass at once:
// its pings and downloads cancel, a provider whose test completed keeps it,
// and one it did not complete waits again with what it had measured. Returns
// whether a pass was running.
func (self *DeviceLocal) StopTestingConnectedProviders() bool {
	if self.speedCheck == nil {
		return false
	}
	return self.speedCheck.stop(time.Now())
}
