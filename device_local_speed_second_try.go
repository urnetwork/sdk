//go:build !sidecar_page

package sdk

// device_local_speed_second_try.go -- a speed check pass that removes nothing
// it cannot prove (Optimize, device_optimize.go).
//
// The Advanced editor's pass shows what one try measured and leaves the choice
// to the person. Optimize removes by itself, and one failed download says
// little: the exit may have left the window, the network may have changed, the
// device's own link may have paused. So, in such a pass:
//
//   - The nearest exits download first. When the first SlowLinkExitCount that
//     deliver all stay under SlowLinkBytesPerSecond, or no exit gets above it,
//     the device's own link is slow, and the pass ends with nothing proven
//     (speedInconclusiveSlowLink).
//   - An exit that fails in any way is tried once more, after the others. More
//     than MaxFailedFraction of the exits failing is the device's own link, or
//     no better exit to be had: nothing proven (speedInconclusiveMostFailed).
//   - A provider that does not serve the test says nothing of the link, and many
//     do not. An exit that answered every ping but not its connection does not
//     count above, unless its second try, with pings of its own, shows anything
//     else: the link may have gone after the first pings. When it takes such
//     exits to pass MaxFailedFraction, the device must still connect through one
//     that delivered (speedInconclusiveNoConnection). Pings do not take the
//     device's packet path, so they come back when that fails, no connection
//     does, and what the last exits measured is in doubt. And when no exit
//     delivers, nothing shows that the test works from here
//     (speedInconclusiveUnsupported).
//   - Every exit is pinged as the second try starts, and once more after it. A
//     ping needs a round trip and the second try sends its connection request
//     at the start and again each second or so, so pings answered at both ends
//     show that the way was open for it. speedSecondTryVerdict decides.
//   - A download that delivered slowly, with a pause in it, is tried again as
//     well: the pause may have been the link's.
//
// A pass may ask for pings only (speedCheckPassOptions.pingOnly), when there is
// no data to spend. Then it proves only which exits do not answer.

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

type speedProofSettings struct {
	// Under this best speed the device's own link is the slow part. 4 Mbit/s:
	// below it a download of a few seconds hurts what the person does
	// meanwhile, and the exits' speeds no longer differ. Non-positive: no such
	// end.
	SlowLinkBytesPerSecond float64
	// How many downloads that deliver decide it early, so a slow link is not
	// filled by every exit in turn. Non-positive decides at the end only.
	SlowLinkExitCount int
	// The largest share of the exits that may fail their first try. Half.
	// Non-positive: any share.
	MaxFailedFraction float64
	// The pings around the second try. 3 of 3 seconds each, as long as the
	// connection has.
	PingSettings *connect.ExitMeasureSettings
	// The second tries that connect at once, so a few exits that never answer
	// take one connect budget together. Their downloads run one at a time.
	// Non-positive connects one at a time.
	Concurrency int
}

func defaultSpeedProofSettings() *speedProofSettings {
	return &speedProofSettings{
		SlowLinkBytesPerSecond: 500 * 1000,
		SlowLinkExitCount:      3,
		MaxFailedFraction:      0.5,
		PingSettings: &connect.ExitMeasureSettings{
			SampleCount:   3,
			SampleTimeout: 3 * time.Second,
			Concurrency:   4,
		},
		Concurrency: 4,
	}
}

// Why a pass proved nothing (deviceSpeedCheckPass.inconclusive).
const (
	speedInconclusiveSlowLink   = "slow_link"
	speedInconclusiveMostFailed = "most_failed"
	// every exit answers its pings, and none its connection
	speedInconclusiveUnsupported = "unsupported"
	// the device connects no more
	speedInconclusiveNoConnection = "no_connection"
	// memory allowed no step (device_local_speed_memory.go)
	speedInconclusiveMemory = "memory"
)

// How a second try ended.
type speedVerdict int

const (
	// nothing proven: the exit is neither working nor failed
	speedVerdictUnproven speedVerdict = iota
	// it delivered
	speedVerdictMeasured
	// it does not serve the speed test
	speedVerdictLegacy
	// it connects and delivers nothing
	speedVerdictNoSpeed
	// it answers nothing
	speedVerdictNoAnswer
	// it answers, in a pass of pings only
	speedVerdictAnswers
)

// What a pass does to the window's exits, as the device gives it.
type speedProofExitsPath struct {
	// connect RemoteUserNatMultiClient.PinDestinationExit
	pin  func(destination netip.Addr, providerClientId connect.Id) func()
	dial func(ctx context.Context, address string) (net.Conn, error)
	// pings every exit of the window (connect MeasureExits)
	ping func(ctx context.Context, settings *connect.ExitMeasureSettings) []*connect.ExitMeasurement
	// whether the provider still has an exit in the window
	inWindow func(providerClientId connect.Id) bool
	now      func() time.Time
}

// Downloads through the pass's exits and settles each one (see the file
// comment), or through those that memory allows (device_local_speed_memory.go).
// Blocks until done or ctx is.
func speedProofExits(
	ctx context.Context,
	pass *deviceSpeedCheckPass,
	measurements []*connect.ExitMeasurement,
	path *speedProofExitsPath,
	settings *speedProofSettings,
	log connect.Logger,
) {
	if pass.mostFailed(settings.MaxFailedFraction) {
		pass.endInconclusive(speedInconclusiveMostFailed, log)
		return
	}
	measurements = speedProofOrder(measurements)
	if pass.downloadSettings == nil {
		speedSecondTry(ctx, pass, measurements, path, settings, log)
		return
	}
	best := 0.0
	deliveredCount := 0
	inconclusive := ""
	speedDownloadExits(ctx, measurements, path.pin, path.dial, pass.downloadSettings, path.now, log, pass,
		func() (*speedDownloadSettings, bool) { return pass.nextDownload(ctx) },
		func(bytesPerSecond float64, measured bool) bool {
			if measured {
				deliveredCount += 1
				best = max(best, bytesPerSecond)
			}
			switch {
			case 0 < settings.SlowLinkExitCount && settings.SlowLinkExitCount <= deliveredCount &&
				best < settings.SlowLinkBytesPerSecond:
				inconclusive = speedInconclusiveSlowLink
			case pass.mostFailed(settings.MaxFailedFraction):
				inconclusive = speedInconclusiveMostFailed
			}
			return inconclusive == ""
		})
	if ctx.Err() != nil {
		return
	}
	if inconclusive == "" && best < settings.SlowLinkBytesPerSecond {
		inconclusive = speedInconclusiveSlowLink
		if count, _, unsupportedCount := pass.failures(); count == unsupportedCount {
			inconclusive = speedInconclusiveUnsupported
		}
	}
	if inconclusive != "" {
		pass.endInconclusive(inconclusive, log)
		return
	}
	speedSecondTry(ctx, pass, measurements, path, settings, log)
}

// The measurements with the nearest exit first, so what the first downloads
// say of the device's own link comes from the exits most likely to be fast.
// One that answered no ping is last.
func speedProofOrder(measurements []*connect.ExitMeasurement) []*connect.ExitMeasurement {
	ordered := slices.DeleteFunc(slices.Clone(measurements), func(measurement *connect.ExitMeasurement) bool {
		return measurement == nil
	})
	slices.SortStableFunc(ordered, func(a *connect.ExitMeasurement, b *connect.ExitMeasurement) int {
		aAnswered, bAnswered := 0 < a.SampleCount, 0 < b.SampleCount
		switch {
		case aAnswered != bAnswered && aAnswered:
			return -1
		case aAnswered != bAnswered:
			return 1
		case a.LatencyMillis < b.LatencyMillis:
			return -1
		case b.LatencyMillis < a.LatencyMillis:
			return 1
		default:
			return 0
		}
	})
	return ordered
}

// One exit's second try.
type speedSecondTryResult struct {
	providerClientId connect.Id
	// it was still in the window when the try began
	inWindow bool
	// its first try delivered, with a pause in it
	paused bool
	// there was no data left to try it, or no memory
	untried bool
	// its connection was answered, and its download measured
	connected      bool
	measured       bool
	bytesPerSecond float64
}

// Tries the pass's failed exits once more and settles each.
func speedSecondTry(
	ctx context.Context,
	pass *deviceSpeedCheckPass,
	measurements []*connect.ExitMeasurement,
	path *speedProofExitsPath,
	settings *speedProofSettings,
	log connect.Logger,
) {
	suspects := slices.DeleteFunc(slices.Clone(measurements), func(measurement *connect.ExitMeasurement) bool {
		return !pass.isSuspect(measurement.ProviderClientId)
	})
	if len(suspects) == 0 {
		return
	}
	low, ok := pass.gate.wait(ctx)
	if !ok {
		// they failed once, which proves nothing
		return
	}

	var wait sync.WaitGroup
	start := func(work func()) {
		wait.Add(1)
		go connect.HandleError(func() {
			defer wait.Done()
			work()
		})
	}
	pingSettings := settings.PingSettings
	if low {
		// one after the other
		start = func(work func()) { work() }
		pingSettings = pass.gate.lowPingSettings
	}
	var before []*connect.ExitMeasurement
	start(func() {
		before = pass.gate.ping(ctx, path.ping, pingSettings)
	})
	results := make([]*speedSecondTryResult, len(suspects))
	connecting := make(chan struct{}, max(1, settings.Concurrency))
	// one download at a time, as in the first round
	var downloadLock sync.Mutex
	for i, suspect := range suspects {
		results[i] = &speedSecondTryResult{
			providerClientId: suspect.ProviderClientId,
			paused:           pass.isPaused(suspect.ProviderClientId),
		}
		// an address of its own, so nothing of the first try is met again
		address, ok := speedDownloadAddress(len(measurements) + i)
		if !ok {
			continue
		}
		start(func() {
			if low {
				if _, ok := pass.gate.wait(ctx); !ok {
					results[i].untried = true
					return
				}
			}
			speedSecondTryExit(ctx, pass, suspect, address, path, results[i], connecting, &downloadLock)
		})
	}
	wait.Wait()
	var after []*connect.ExitMeasurement
	connects := true
	if slices.ContainsFunc(results, func(result *speedSecondTryResult) bool { return !result.measured }) {
		if low, ok := pass.gate.wait(ctx); ok {
			if low {
				start = func(work func()) { work() }
				pingSettings = pass.gate.lowPingSettings
			}
			start(func() {
				after = pass.gate.ping(ctx, path.ping, pingSettings)
			})
			if count, failedCount, _ := pass.failures(); 0 < settings.MaxFailedFraction &&
				settings.MaxFailedFraction*float64(count) < float64(failedCount) {
				connects = false
				start(func() {
					if _, ok := pass.gate.wait(ctx); ok {
						connects = speedProofConnects(ctx, pass, measurements, len(measurements)+len(suspects), path)
					}
				})
			}
			wait.Wait()
		}
	}
	if ctx.Err() != nil {
		return
	}
	counts := map[speedVerdict]int{}
	for _, result := range results {
		verdict := speedSecondTryVerdict(result, path.inWindow(result.providerClientId), before, after)
		if pass.downloadSettings == nil && (verdict == speedVerdictLegacy || verdict == speedVerdictNoSpeed) {
			verdict = speedVerdictAnswers
		}
		counts[verdict] += 1
		pass.settle(result.providerClientId, verdict, result.bytesPerSecond)
	}
	if log != nil {
		log.Infof("[speed]second try=%d measured=%d unsupported=%d no_speed=%d no_answer=%d unproven=%d\n",
			len(results),
			counts[speedVerdictMeasured],
			counts[speedVerdictLegacy],
			counts[speedVerdictNoSpeed],
			counts[speedVerdictNoAnswer],
			counts[speedVerdictUnproven],
		)
	}
	switch {
	case pass.mostFailed(settings.MaxFailedFraction):
		pass.endInconclusive(speedInconclusiveMostFailed, log)
	case !connects:
		// what the exits around it measured is in doubt as well, so none goes
		pass.endInconclusive(speedInconclusiveNoConnection, log)
	}
}

// Whether the device still connects through the fastest exit that delivered in
// the first round and is still in the window, false when there is none.
// Nothing is downloaded. addressIndex is an address no try of the pass used.
func speedProofConnects(
	ctx context.Context,
	pass *deviceSpeedCheckPass,
	measurements []*connect.ExitMeasurement,
	addressIndex int,
	path *speedProofExitsPath,
) bool {
	var fastest *connect.ExitMeasurement
	fastestSpeed := 0.0
	for _, measurement := range measurements {
		speed := pass.measuredSpeed(measurement.ProviderClientId)
		if fastestSpeed < speed && path.inWindow(measurement.ProviderClientId) {
			fastest = measurement
			fastestSpeed = speed
		}
	}
	address, ok := speedDownloadAddress(addressIndex)
	if fastest == nil || !ok {
		return false
	}
	unpin := path.pin(address, fastest.ProviderClientId)
	defer unpin()
	settings := pass.downloadSettings
	conn, err := speedDownloadDial(ctx, path.dial, address, settings, speedDownloadConnectTimeout(settings, fastest))
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func speedSecondTryExit(
	ctx context.Context,
	pass *deviceSpeedCheckPass,
	suspect *connect.ExitMeasurement,
	address netip.Addr,
	path *speedProofExitsPath,
	result *speedSecondTryResult,
	connecting chan struct{},
	downloadLock *sync.Mutex,
) {
	providerClientId := suspect.ProviderClientId
	if result.inWindow = path.inWindow(providerClientId); !result.inWindow {
		return
	}
	if pass.downloadSettings == nil {
		return
	}
	settings := pass.downloadSettings.forExit(suspect)
	if !settings.Budget.covers(settings.ByteCount) {
		result.untried = true
		return
	}
	unpin := path.pin(address, providerClientId)
	defer unpin()
	conn, err := func() (net.Conn, error) {
		select {
		case connecting <- struct{}{}:
			defer func() { <-connecting }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return speedDownloadDial(ctx, path.dial, address, settings, speedDownloadConnectTimeout(settings, suspect))
	}()
	if err != nil {
		return
	}
	defer conn.Close()
	result.connected = true

	downloadLock.Lock()
	defer downloadLock.Unlock()
	// a connection that waited for memory would say nothing of the exit
	low, ok := pass.gate.read()
	if !ok {
		result.untried = true
		return
	}
	if low {
		settings = pass.gate.lowDownloadSettings.forExit(suspect)
		pass.readsAtMost(settings)
	}
	downloadCtx, start := pass.secondDownloadStarting(ctx, providerClientId)
	if !start {
		return
	}
	// a stopped pass, or a provider removed meanwhile, ends the read
	defer context.AfterFunc(downloadCtx, func() { conn.Close() })()
	if 0 < settings.Timeout {
		_ = conn.SetDeadline(time.Now().Add(settings.Timeout))
	}
	bytesPerSecond, _, err := measureSpeedDownload(conn, settings, path.now, func(bodyByteCount int64, firstReadTime time.Time) {
		pass.downloadRead(providerClientId, bodyByteCount, firstReadTime)
	})
	switch {
	case err == nil, errors.Is(err, errSpeedDownloadPaused):
		// slow and with a pause twice is the exit: a link that keeps pausing
		// fails most of them (MaxFailedFraction)
		result.measured = true
		result.bytesPerSecond = bytesPerSecond
	case errors.Is(err, errSpeedDownloadBudget):
		result.untried = true
	}
}

// What a second try proves. before and after are the pings of every exit
// around it; inWindow is whether the exit is still in the window after it.
//
//   - It delivered: measured.
//   - It left the window: nothing proven, it is no longer there. Nor is there
//     with no data left to try it.
//   - Its own pings all came back, before and after: the way to it was open
//     and the provider alive, so a connection not answered again is a provider
//     that does not serve the speed test, and one that is answered and
//     delivers nothing does not work. One that delivered with a pause the
//     first time failed only once: nothing proven.
//   - None of its own came back, and all of them did for at least half of the
//     other exits, at least one: the device's link was open and the provider
//     does not answer.
//   - Anything else is the device's own link: nothing proven.
func speedSecondTryVerdict(
	result *speedSecondTryResult,
	inWindow bool,
	before []*connect.ExitMeasurement,
	after []*connect.ExitMeasurement,
) speedVerdict {
	if result.measured {
		return speedVerdictMeasured
	}
	if !result.inWindow || !inWindow || result.untried {
		return speedVerdictUnproven
	}
	// the pings of a provider in both rounds: how many came back, and whether
	// any was lost
	type pings struct {
		roundCount    int
		answeredCount int
		lostCount     int
	}
	providerPings := map[connect.Id]*pings{}
	for _, round := range [][]*connect.ExitMeasurement{before, after} {
		for _, measurement := range round {
			if measurement == nil {
				continue
			}
			provider := providerPings[measurement.ProviderClientId]
			if provider == nil {
				provider = &pings{}
				providerPings[measurement.ProviderClientId] = provider
			}
			provider.roundCount += 1
			provider.answeredCount += measurement.SampleCount
			provider.lostCount += measurement.LostCount
		}
	}
	open := func(provider *pings) bool {
		return 2 <= provider.roundCount && 0 < provider.answeredCount && provider.lostCount == 0
	}
	own := providerPings[result.providerClientId]
	if own == nil {
		return speedVerdictUnproven
	}
	if open(own) {
		switch {
		case result.paused:
			return speedVerdictUnproven
		case result.connected:
			return speedVerdictNoSpeed
		default:
			return speedVerdictLegacy
		}
	}
	if 0 < own.answeredCount || own.roundCount < 2 {
		return speedVerdictUnproven
	}
	otherCount, otherOpenCount := 0, 0
	for providerClientId, provider := range providerPings {
		if providerClientId == result.providerClientId {
			continue
		}
		otherCount += 1
		if open(provider) {
			otherOpenCount += 1
		}
	}
	if 0 < otherOpenCount && otherCount <= 2*otherOpenCount {
		return speedVerdictNoAnswer
	}
	return speedVerdictUnproven
}

// Leaves the provider for its second try. Must be called with the check's
// stateLock.
func (self *deviceSpeedCheckPass) suspectWithLock(provider *deviceSpeedCheckProvider) {
	provider.suspect = true
	provider.failed = true
	provider.state = ProviderSpeedStateWaiting
}

// Nothing is proven about the provider: it waits, with its latency when that
// was measured. Must be called with the check's stateLock.
func (self *deviceSpeedCheckProvider) unprovenWithLock() {
	self.suspect = false
	self.unproven = true
	self.state = ProviderSpeedStateWaiting
	self.legacy = false
	self.hasSpeed = false
	self.speed = 0
}

func (self *deviceSpeedCheckPass) isSuspect(providerClientId connect.Id) bool {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.runningProviderWithLock(providerClientId)
	return provider != nil && provider.suspect
}

// The provider's first download delivered, with a pause in it.
func (self *deviceSpeedCheckPass) downloadPaused(providerClientId connect.Id) {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	if provider := self.runningProviderWithLock(providerClientId); provider != nil {
		provider.paused = true
	}
}

func (self *deviceSpeedCheckPass) isPaused(providerClientId connect.Id) bool {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.runningProviderWithLock(providerClientId)
	return provider != nil && provider.paused
}

// The provider's speed in bytes per second, 0 for none.
func (self *deviceSpeedCheckPass) measuredSpeed(providerClientId connect.Id) float64 {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.runningProviderWithLock(providerClientId)
	if provider == nil || !provider.hasSpeed {
		return 0
	}
	return provider.speed
}

// How many providers the pass has, how many of them failed their first try, and
// how many of those only do not serve the test, as far as it knows.
func (self *deviceSpeedCheckPass) failures() (count int, failedCount int, unsupportedCount int) {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	for _, provider := range self.providers {
		if provider.skipped {
			continue
		}
		count += 1
		if provider.failed {
			failedCount += 1
		}
		if provider.unsupported {
			unsupportedCount += 1
		}
	}
	return count, failedCount, unsupportedCount
}

// Whether more than fraction of the pass's providers failed their first try,
// not counting those that only do not serve the test.
func (self *deviceSpeedCheckPass) mostFailed(fraction float64) bool {
	count, failedCount, unsupportedCount := self.failures()
	return 0 < fraction && fraction*float64(count) < float64(failedCount-unsupportedCount)
}

// The pass proved nothing about any exit, for the reason.
func (self *deviceSpeedCheckPass) endInconclusive(reason string, log connect.Logger) {
	ended := func() bool {
		self.check.stateLock.Lock()
		defer self.check.stateLock.Unlock()
		if !self.check.running || self.check.pass != self {
			return false
		}
		self.inconclusive = reason
		return true
	}()
	if ended && log != nil {
		log.Infof("[speed]proved nothing reason=%s\n", reason)
	}
}

// The provider's second download starts, its connection answered: returns the
// context that skipping the provider or stopping the pass cancels, or false to
// skip it.
func (self *deviceSpeedCheckPass) secondDownloadStarting(ctx context.Context, providerClientId connect.Id) (context.Context, bool) {
	if !self.isSuspect(providerClientId) {
		return ctx, false
	}
	return self.downloadStarting(ctx, providerClientId)
}

// Ends the provider's test with what its second try proved.
func (self *deviceSpeedCheckPass) settle(providerClientId connect.Id, verdict speedVerdict, bytesPerSecond float64) {
	self.check.stateLock.Lock()
	defer self.check.stateLock.Unlock()
	provider := self.runningProviderWithLock(providerClientId)
	if provider == nil {
		return
	}
	if provider.cancelDownload != nil {
		provider.cancelDownload()
		provider.cancelDownload = nil
	}
	provider.speedProgress = 1
	if verdict != speedVerdictLegacy {
		provider.unsupported = false
	}
	if verdict == speedVerdictUnproven {
		provider.unprovenWithLock()
		return
	}
	provider.suspect = false
	provider.state = ProviderSpeedStateDone
	switch verdict {
	case speedVerdictMeasured:
		provider.hasSpeed = true
		provider.speed = bytesPerSecond
	case speedVerdictLegacy:
		provider.legacy = true
	case speedVerdictNoAnswer:
		provider.state = ProviderSpeedStateNoAnswer
	}
}

// A pass as Optimize reads it (deviceSpeedCheck.view).
type speedCheckPassView struct {
	runId int64
	// it runs; else it completed, or was stopped before it did
	running bool
	stopped bool
	// why it proved nothing, "" when it did
	inconclusive string
	// the most its speeds say, 0 when each was read from a whole download
	// (deviceSpeedCheckPass.readsAtMost)
	maxBytesPerSecond float64
	// how far along the whole pass is, 0 to 1
	progress  float64
	providers map[connect.Id]speedCheckProviderView
}

// One provider of a pass: proven when its test ended with a result.
type speedCheckProviderView struct {
	measure providerSpeedMeasure
	proven  bool
}

// The share of a provider's test that its pings are of the pass's progress;
// its download is the rest.
const speedCheckLatencyProgressShare = 0.3

// The latest pass, nil before the first.
func (self *deviceSpeedCheck) view() *speedCheckPassView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.pass == nil {
		return nil
	}
	view := &speedCheckPassView{
		runId:             self.pass.runId,
		running:           self.running,
		stopped:           self.pass.stopped,
		inconclusive:      self.pass.inconclusive,
		maxBytesPerSecond: self.pass.maxBytesPerSecond,
		providers:         map[connect.Id]speedCheckProviderView{},
	}
	count := 0
	for providerClientId, provider := range self.pass.providers {
		if provider.skipped {
			continue
		}
		count += 1
		view.progress += speedCheckLatencyProgressShare*provider.latencyProgress +
			(1-speedCheckLatencyProgressShare)*self.speedProgressWithLock(provider)
		providerView := speedCheckProviderView{
			proven: provider.state == ProviderSpeedStateDone || provider.state == ProviderSpeedStateNoAnswer,
			measure: providerSpeedMeasure{
				state:  provider.state,
				legacy: provider.legacy,
			},
		}
		if provider.measurement != nil && 0 < provider.measurement.SampleCount {
			providerView.measure.hasLatency = true
			providerView.measure.latencyMillis = provider.measurement.LatencyMillis
		}
		if provider.hasSpeed && 0 < provider.speed {
			providerView.measure.hasSpeed = true
			providerView.measure.testedSpeed = true
			providerView.measure.speedBytesPerSecond = int64(provider.speed)
		}
		view.providers[providerClientId] = providerView
	}
	if 0 < count {
		view.progress = min(1, view.progress/float64(count))
	}
	return view
}
