package sdk

// A pass that proves what it says (device_local_speed_second_try.go) and the
// meter of its small downloads (device_local_speed_meter.go), over exits and a
// link that are the test's own, on a clock that only their bytes move.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// An exit across the device's link.
type testingSpeedExitModel struct {
	providerClientId connect.Id
	roundTrip        time.Duration
	bitsPerSecond    float64
	// how many of its first connections are not answered, or refused
	unansweredCount int
	refusedCount    int
	// it answers no ping
	silent bool
	// its body ends after this many bytes, 0 for never
	cutByteCount int64
	// it leaves the window at its second connection
	leaves bool
	// it leaves as the second round of pings starts
	leavesLater bool
	// the pause in its first download, after this many bytes
	pauseByteCount int64
	pauseDuration  time.Duration

	dialCount int
	gone      bool
}

// The device's link and the exits behind it.
type testingSpeedNet struct {
	t     testing.TB
	exits []*testingSpeedExitModel
	// the link's own rate, and the round trip it adds
	bitsPerSecond float64
	roundTrip     time.Duration
	// each round trip's length against the mean, in turn; nil for steady
	jitter []float64
	// the link answers nothing from then on
	downTime time.Time
	// the rounds of pings in which each exit loses one, from 1
	lossRounds []int
	// the device's own packet path carries no connection after this many, 0
	// for never. Pings do not take it
	pathDialCount int
	// how long a round of pings waits for a silent exit, on the bubble's clock
	silentDuration time.Duration

	stateLock sync.Mutex
	now       time.Time
	pins      map[netip.Addr]connect.Id
	readCount map[connect.Id]int64
	// the pings and connections in order, how many exits each round of pings
	// asks at once, and the bytes each download asked for
	events          []string
	pingConcurrency []int
	askedByteCounts []int64
}

func newTestingSpeedNet(t testing.TB, bitsPerSecond float64, roundTrip time.Duration, exits ...*testingSpeedExitModel) *testingSpeedNet {
	self := &testingSpeedNet{
		t:             t,
		exits:         exits,
		bitsPerSecond: bitsPerSecond,
		roundTrip:     roundTrip,
		now:           time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC),
		pins:          map[netip.Addr]connect.Id{},
		readCount:     map[connect.Id]int64{},
	}
	for i, exit := range exits {
		exit.providerClientId = testingOptimizeId(i + 1)
	}
	return self
}

func (self *testingSpeedNet) clock() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.now
}

func (self *testingSpeedNet) downWithLock() bool {
	return !self.downTime.IsZero() && !self.now.Before(self.downTime)
}

func (self *testingSpeedNet) exitWithLock(providerClientId connect.Id) *testingSpeedExitModel {
	index := slices.IndexFunc(self.exits, func(exit *testingSpeedExitModel) bool {
		return exit.providerClientId == providerClientId
	})
	return self.exits[index]
}

func (self *testingSpeedNet) pin(destination netip.Addr, providerClientId connect.Id) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pins[destination] = providerClientId
	return func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.pins, destination)
	}
}

func (self *testingSpeedNet) dial(ctx context.Context, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	exit := self.exitWithLock(self.pins[netip.MustParseAddr(host)])
	exit.dialCount += 1
	dialCount := 0
	for _, exit := range self.exits {
		dialCount += exit.dialCount
	}
	self.events = append(self.events, fmt.Sprintf("dial %d", 1+slices.Index(self.exits, exit)))
	if exit.leaves && 1 < exit.dialCount {
		exit.gone = true
	}
	switch {
	case exit.gone, self.downWithLock(), exit.dialCount <= exit.unansweredCount,
		0 < self.pathDialCount && self.pathDialCount < dialCount:
		return nil, testingSpeedDialTimeout{}
	case exit.dialCount <= exit.refusedCount:
		return nil, errors.New("connection refused")
	}
	return &testingSpeedConn{net: self, exit: exit, first: exit.dialCount == 1}, nil
}

func (self *testingSpeedNet) ping(ctx context.Context, settings *connect.ExitMeasureSettings) []*connect.ExitMeasurement {
	if 0 < self.silentDuration {
		defer func() {
			select {
			case <-ctx.Done():
			case <-time.After(self.silentDuration):
			}
		}()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.events = append(self.events, "ping")
	self.pingConcurrency = append(self.pingConcurrency, settings.Concurrency)
	measurements := []*connect.ExitMeasurement{}
	round := len(self.pingConcurrency)
	for _, exit := range self.exits {
		if exit.leavesLater && 1 < round {
			exit.gone = true
		}
		if exit.gone {
			continue
		}
		measurement := &connect.ExitMeasurement{ProviderClientId: exit.providerClientId}
		if exit.silent || self.downWithLock() {
			measurement.LostCount = settings.SampleCount
		} else {
			measurement.SampleCount = settings.SampleCount
			measurement.LatencyMillis = float64((exit.roundTrip + self.roundTrip) / time.Millisecond)
			if slices.Contains(self.lossRounds, round) {
				measurement.SampleCount -= 1
				measurement.LostCount = 1
			}
		}
		measurements = append(measurements, measurement)
	}
	return measurements
}

func (self *testingSpeedNet) inWindow(providerClientId connect.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.exitWithLock(providerClientId).gone
}

// A download as tcp brings it: rounds of a round trip each, twice as much in
// each as in the one before, no faster than the exit and the link carry.
type testingSpeedConn struct {
	net   *testingSpeedNet
	exit  *testingSpeedExitModel
	first bool

	request        []byte
	headed         bool
	readByteCount  int64
	roundTime      time.Time
	roundCount     int
	roundByteCount int64
	roundRemaining int64
	pausedOnce     bool
}

func (self *testingSpeedConn) Write(b []byte) (int, error) {
	self.request = append(self.request, b...)
	return len(b), nil
}

func (self *testingSpeedConn) Read(b []byte) (int, error) {
	self.net.stateLock.Lock()
	defer self.net.stateLock.Unlock()
	if self.net.downWithLock() {
		return 0, os.ErrDeadlineExceeded
	}
	var byteCount int64
	if _, err := fmt.Sscanf(string(self.request), "GET /download/%d ", &byteCount); err != nil {
		self.net.t.Errorf("requested %q", self.request)
		return 0, err
	}
	if !self.headed {
		self.headed = true
		self.net.askedByteCounts = append(self.net.askedByteCounts, byteCount)
		self.net.now = self.net.now.Add(self.nextRoundTrip())
		self.roundTime = self.net.now
		self.roundByteCount = 14 * 1024
		self.roundRemaining = self.roundByteCount
		return copy(b, fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", byteCount)), nil
	}
	if byteCount <= self.readByteCount {
		return 0, io.EOF
	}
	if 0 < self.exit.cutByteCount && self.exit.cutByteCount <= self.readByteCount {
		return 0, errors.New("connection reset by peer")
	}
	if self.first && !self.pausedOnce && 0 < self.exit.pauseDuration && self.exit.pauseByteCount <= self.readByteCount {
		self.pausedOnce = true
		self.net.now = self.net.now.Add(self.exit.pauseDuration)
	}
	if self.roundRemaining == 0 {
		if roundEnd := self.roundTime.Add(self.nextRoundTrip()); self.net.now.Before(roundEnd) {
			self.net.now = roundEnd
		}
		self.roundTime = self.net.now
		self.roundByteCount *= 2
		self.roundRemaining = self.roundByteCount
	}
	n := min(int64(len(b)), self.roundRemaining, 7*1024, byteCount-self.readByteCount)
	self.roundRemaining -= n
	self.readByteCount += n
	self.net.readCount[self.exit.providerClientId] += n
	bytesPerSecond := min(self.exit.bitsPerSecond, self.net.bitsPerSecond) / 8
	self.net.now = self.net.now.Add(time.Duration(float64(n) / bytesPerSecond * float64(time.Second)))
	return int(n), nil
}

func (self *testingSpeedConn) nextRoundTrip() time.Duration {
	roundTrip := self.exit.roundTrip + self.net.roundTrip
	if 0 < len(self.net.jitter) {
		roundTrip = time.Duration(float64(roundTrip) * self.net.jitter[self.roundCount%len(self.net.jitter)])
	}
	self.roundCount += 1
	return roundTrip
}

func (self *testingSpeedConn) Close() error                     { return nil }
func (self *testingSpeedConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (self *testingSpeedConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (self *testingSpeedConn) SetDeadline(time.Time) error      { return nil }
func (self *testingSpeedConn) SetReadDeadline(time.Time) error  { return nil }
func (self *testingSpeedConn) SetWriteDeadline(time.Time) error { return nil }

// Runs one pass over the net's exits, and returns it as Optimize reads it.
func (self *testingSpeedNet) pass(options speedCheckPassOptions) *speedCheckPassView {
	self.t.Helper()
	check := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	if options.proof == nil {
		options.proof = defaultSpeedProofSettings()
	}
	providerClientIds := []connect.Id{}
	for _, exit := range self.exits {
		providerClientIds = append(providerClientIds, exit.providerClientId)
	}
	pass := check.beginPassWith(providerClientIds, self.clock(), func() {}, options)
	measurements := self.ping(context.Background(), &connect.ExitMeasureSettings{SampleCount: 5})
	for _, measurement := range measurements {
		pass.latencyMeasured(measurement)
	}
	speedProofExits(context.Background(), pass, measurements, &speedProofExitsPath{
		pin:      self.pin,
		dial:     self.dial,
		ping:     self.ping,
		inWindow: self.inWindow,
		now:      self.clock,
	}, options.proof, nil)
	pass.finish(self.clock())
	return check.view()
}

func testingAutomaticDownloadSettings() *speedDownloadSettings {
	settings := *defaultOptimizeSettings().AutomaticDownloadSettings
	settings.Budget = newSpeedByteBudget(optimizeAutomaticRunByteCount)
	return &settings
}

// The exits an automatic run would remove for what the pass measured.
func testingAutomaticVerdict(view *speedCheckPassView) []connect.Id {
	core := newOptimizeCore(defaultOptimizeSettings(), nil, optimizeHistory{})
	core.run = &optimizeRun{automatic: true, measures: map[connect.Id]providerSpeedMeasure{}}
	facts := &optimizeFacts{}
	for providerClientId := range view.providers {
		facts.providerClientIds = append(facts.providerClientIds, providerClientId)
	}
	if view.inconclusive != "" {
		return []connect.Id{}
	}
	worst := core.worst(core.takeMeasures(facts, view))
	slices.SortFunc(worst, connect.Id.Cmp)
	return worst
}

// Slow, medium and fast exits, near and far.
func testingSpeedExitModels() []*testingSpeedExitModel {
	return []*testingSpeedExitModel{
		{roundTrip: 30 * time.Millisecond, bitsPerSecond: 200e6},
		{roundTrip: 80 * time.Millisecond, bitsPerSecond: 100e6},
		{roundTrip: 60 * time.Millisecond, bitsPerSecond: 1e6},
		{roundTrip: 40 * time.Millisecond, bitsPerSecond: 40e6},
		{roundTrip: 90 * time.Millisecond, bitsPerSecond: 2e6},
		{roundTrip: 70 * time.Millisecond, bitsPerSecond: 7e6},
		{roundTrip: 85 * time.Millisecond, bitsPerSecond: 15e6},
		{roundTrip: 20 * time.Millisecond, bitsPerSecond: 3e6},
		{roundTrip: 95 * time.Millisecond, bitsPerSecond: 30e6},
	}
}

// A download that ends early says of each exit what the whole one says, on a
// fast link and on mobile ones, for less data. A mobile link that is itself the
// slow part proves nothing, and costs three downloads.
func TestSpeedMeterEndsEarlyWithTheSameVerdict(t *testing.T) {
	for _, link := range []struct {
		name          string
		bitsPerSecond float64
		roundTrip     time.Duration
		jitter        []float64
		slow          bool
	}{
		{name: "fast", bitsPerSecond: 300e6, roundTrip: 5 * time.Millisecond},
		{name: "mobile", bitsPerSecond: 25e6, roundTrip: 50 * time.Millisecond, jitter: []float64{1, 1.3, 0.8, 1.6, 0.9}},
		{name: "slow mobile", bitsPerSecond: 6e6, roundTrip: 120 * time.Millisecond, jitter: []float64{1, 1.5, 0.8, 1.9, 0.9}},
		// connect's cellular link profiles
		{name: "poor lte", bitsPerSecond: 2e6, roundTrip: 300 * time.Millisecond, jitter: []float64{1, 1.3, 0.7}, slow: true},
		{name: "very poor", bitsPerSecond: 500e3, roundTrip: 800 * time.Millisecond, jitter: []float64{1, 1.35, 0.65}, slow: true},
	} {
		run := func(settings *speedDownloadSettings) (*speedCheckPassView, int64) {
			speedNet := newTestingSpeedNet(t, link.bitsPerSecond, link.roundTrip, testingSpeedExitModels()...)
			speedNet.jitter = link.jitter
			view := speedNet.pass(speedCheckPassOptions{runId: 1, downloadSettings: settings})
			var byteCount int64
			for _, readCount := range speedNet.readCount {
				byteCount += readCount
			}
			return view, byteCount
		}
		early, earlyByteCount := run(testingAutomaticDownloadSettings())
		// the same reading of every byte asked for
		wholeSettings := testingAutomaticDownloadSettings()
		meter := *wholeSettings.Meter
		meter.FastBytesPerSecond = math.Inf(1)
		meter.SlowBytesPerSecond = 0
		wholeSettings.Meter = &meter
		wholeSettings.ReadDuration = 0
		whole, wholeByteCount := run(wholeSettings)
		// the tap's download of 4 MiB, over its time
		tap, _ := run(defaultOptimizeSettings().TapDownloadSettings)

		if link.slow {
			for _, view := range []*speedCheckPassView{early, whole, tap} {
				// a link this slow does not even end the least download
				if view.inconclusive != speedInconclusiveSlowLink && view.inconclusive != speedInconclusiveMostFailed {
					t.Fatalf("%s: %q", link.name, view.inconclusive)
				}
			}
			if 3*optimizeAutomaticExitByteCount < earlyByteCount {
				t.Fatalf("%s: read %d", link.name, earlyByteCount)
			}
			continue
		}
		want := []connect.Id{testingOptimizeId(3), testingOptimizeId(5), testingOptimizeId(8)}
		if link.bitsPerSecond < 10e6 {
			// half of what the link carries is less than the third exit's
			want = want[:2]
		}
		for name, view := range map[string]*speedCheckPassView{"early": early, "whole": whole, "tap": tap} {
			if verdict := testingAutomaticVerdict(view); !slices.Equal(verdict, want) {
				for providerClientId, provider := range view.providers {
					t.Logf("%s: %+v", providerClientId, provider)
				}
				t.Fatalf("%s, %s: %v, not %v", link.name, name, verdict, want)
			}
		}
		if wholeByteCount <= earlyByteCount {
			t.Fatalf("%s: read %d early and %d whole", link.name, earlyByteCount, wholeByteCount)
		}
		t.Logf("%s: %d KiB of %d", link.name, earlyByteCount/1024, wholeByteCount/1024)
	}
}

// Bytes that queued in a gap and arrive together do not read as a fast exit.
func TestSpeedMeterCountsABurstWithItsGap(t *testing.T) {
	now := time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC)
	meter := newSpeedMeter(defaultSpeedMeterSettings(), 40*time.Millisecond)
	// 4 Mbit/s, delivered 150 KB at a time
	meter.read(now, 1000)
	for range 5 {
		now = now.Add(300 * time.Millisecond)
		for range 10 {
			if meter.read(now, 15*1000) {
				t.Fatalf("ended at %f", meter.bytesPerSecond())
			}
			now = now.Add(time.Millisecond)
		}
	}
	if megabits := meter.bytesPerSecond() * 8 / 1e6; megabits < 3 || 5 < megabits {
		t.Fatalf("reads %f Mbit/s", megabits)
	}
}

// The budget takes a download whole or not at all, and nothing once it ended.
func TestSpeedByteBudget(t *testing.T) {
	budget := newSpeedByteBudget(optimizeAutomaticRunByteCount)
	downloadCount := 0
	for budget.take(optimizeAutomaticExitByteCount) {
		downloadCount += 1
	}
	if downloadCount != 18 || budget.covers(optimizeAutomaticExitByteCount) {
		t.Fatalf("%d downloads", downloadCount)
	}
	if used := budget.end(); optimizeAutomaticRunByteCount < used || used != 18*speedDownloadCost(optimizeAutomaticExitByteCount) {
		t.Fatalf("used %d", used)
	}
	budget = newSpeedByteBudget(optimizeAutomaticRunByteCount)
	budget.end()
	if budget.take(1) {
		t.Fatal("an ended budget gives")
	}
	var none *speedByteBudget
	if !none.take(math.MaxInt32) || !none.covers(math.MaxInt32) {
		t.Fatal("no budget is no bound")
	}
}

// A pass whose data runs out leaves the rest untested, and asks for no more.
func TestSpeedProofLeavesWhatTheDataDoesNotCover(t *testing.T) {
	speedNet := newTestingSpeedNet(t, 300e6, 5*time.Millisecond, testingSpeedExitModels()...)
	settings := testingAutomaticDownloadSettings()
	settings.Budget = newSpeedByteBudget(4 * speedDownloadCost(settings.ByteCount))
	view := speedNet.pass(speedCheckPassOptions{runId: 1, downloadSettings: settings})
	provenCount := 0
	for _, provider := range view.providers {
		if provider.proven {
			provenCount += 1
		}
	}
	if provenCount != 4 || len(speedNet.readCount) != 4 || view.inconclusive != "" {
		t.Fatalf("%d proven of %d downloads, %q", provenCount, len(speedNet.readCount), view.inconclusive)
	}
}

// One pass over good exits beside one that is not, whose result is wanted.
func testingSecondTry(t *testing.T, exit *testingSpeedExitModel, set func(*testingSpeedNet)) (speedCheckProviderView, *testingSpeedNet) {
	t.Helper()
	exits := []*testingSpeedExitModel{
		exit,
		{roundTrip: 30 * time.Millisecond, bitsPerSecond: 100e6},
		{roundTrip: 40 * time.Millisecond, bitsPerSecond: 100e6},
		{roundTrip: 50 * time.Millisecond, bitsPerSecond: 100e6},
	}
	speedNet := newTestingSpeedNet(t, 300e6, 5*time.Millisecond, exits...)
	if set != nil {
		set(speedNet)
	}
	view := speedNet.pass(speedCheckPassOptions{runId: 1, downloadSettings: testingAutomaticDownloadSettings()})
	if view.inconclusive != "" {
		t.Fatalf("proved nothing: %s", view.inconclusive)
	}
	for i := 2; i <= 4; i += 1 {
		if provider := view.providers[testingOptimizeId(i)]; !provider.proven || !provider.measure.testedSpeed {
			t.Fatalf("a good exit reads %+v", provider)
		}
	}
	return view.providers[testingOptimizeId(1)], speedNet
}

// One failed connection says nothing: an exit that answers the second supports
// the test.
func TestSpeedSecondTryClearsAnExitThatAnswers(t *testing.T) {
	for _, exit := range []*testingSpeedExitModel{
		{roundTrip: 60 * time.Millisecond, bitsPerSecond: 50e6, unansweredCount: 1},
		{roundTrip: 60 * time.Millisecond, bitsPerSecond: 50e6, refusedCount: 1},
	} {
		provider, _ := testingSecondTry(t, exit, nil)
		if !provider.proven || provider.measure.legacy || !provider.measure.testedSpeed || exit.dialCount != 2 {
			t.Fatalf("reads %+v after %d tries", provider, exit.dialCount)
		}
	}
}

// Two connections refused or not answered, with its pings answered around the
// second: it does not support the test.
func TestSpeedSecondTryFindsAnUnsupportedExit(t *testing.T) {
	for _, exit := range []*testingSpeedExitModel{
		{roundTrip: 60 * time.Millisecond, bitsPerSecond: 50e6, unansweredCount: 9},
		{roundTrip: 60 * time.Millisecond, bitsPerSecond: 50e6, refusedCount: 9},
	} {
		provider, _ := testingSecondTry(t, exit, nil)
		if !provider.proven || !provider.measure.legacy || exit.dialCount != 2 {
			t.Fatalf("reads %+v after %d tries", provider, exit.dialCount)
		}
	}
}

// An exit that left the window meanwhile is not called unsupported.
func TestSpeedSecondTryProvesNothingOfAnExitThatLeft(t *testing.T) {
	provider, _ := testingSecondTry(t, &testingSpeedExitModel{
		roundTrip: 60 * time.Millisecond, bitsPerSecond: 50e6, unansweredCount: 9, leaves: true,
	}, nil)
	if provider.proven || provider.measure.legacy {
		t.Fatalf("reads %+v", provider)
	}
}

// Nor is one whose second try met the device's own link down.
func TestSpeedSecondTryProvesNothingOnADeadLink(t *testing.T) {
	provider, speedNet := testingSecondTry(t, &testingSpeedExitModel{
		// the last to download, so the link goes down after the others
		roundTrip: 90 * time.Millisecond, bitsPerSecond: 50e6, unansweredCount: 9,
	}, func(speedNet *testingSpeedNet) {
		speedNet.exits[0].unansweredCount = 9
	})
	if !provider.measure.legacy {
		t.Fatalf("with the link up it reads %+v", provider)
	}
	// the same again, the link down from the end of the good downloads
	end := speedNet.now
	provider, _ = testingSecondTry(t, &testingSpeedExitModel{
		roundTrip: 90 * time.Millisecond, bitsPerSecond: 50e6, unansweredCount: 9,
	}, func(speedNet *testingSpeedNet) {
		speedNet.downTime = end
	})
	if provider.proven || provider.measure.legacy {
		t.Fatalf("with the link down it reads %+v", provider)
	}
}

// An exit that answers neither its pings nor its connection, while the others
// answer theirs, does not work.
func TestSpeedSecondTryFindsADeadExit(t *testing.T) {
	provider, _ := testingSecondTry(t, &testingSpeedExitModel{
		roundTrip: 60 * time.Millisecond, bitsPerSecond: 50e6, unansweredCount: 9, silent: true,
	}, nil)
	if !provider.proven || provider.measure.state != ProviderSpeedStateNoAnswer {
		t.Fatalf("reads %+v", provider)
	}
}

// An exit that connects and is cut off twice delivers nothing: it does not
// work, which is not the same as not supporting the test.
func TestSpeedSecondTryFindsAnExitThatDeliversNothing(t *testing.T) {
	provider, _ := testingSecondTry(t, &testingSpeedExitModel{
		roundTrip: 60 * time.Millisecond, bitsPerSecond: 50e6, cutByteCount: 1,
	}, nil)
	if !provider.proven || provider.measure.legacy || provider.measure.hasSpeed {
		t.Fatalf("reads %+v", provider)
	}
}

// A download with a pause in it is tried again, and reads what the exit
// carries: the pause of a mobile link removes no exit.
func TestSpeedSecondTryRepeatsAPausedDownload(t *testing.T) {
	exit := &testingSpeedExitModel{
		roundTrip: 60 * time.Millisecond, bitsPerSecond: 7e6,
		pauseByteCount: 100 * 1024, pauseDuration: 1400 * time.Millisecond,
	}
	provider, _ := testingSecondTry(t, exit, nil)
	if !provider.proven || exit.dialCount != 2 || provider.measure.speedBytesPerSecond < testingMegabits(6) {
		t.Fatalf("reads %+v after %d tries", provider, exit.dialCount)
	}
}

// The nearest exits serve the test, and the others answer their pings only, the
// last of them far behind the rest.
func testingUnsupportedNet(t *testing.T, servedCount int, unsupportedCount int) *testingSpeedNet {
	exits := []*testingSpeedExitModel{}
	for i := range servedCount + unsupportedCount {
		exit := &testingSpeedExitModel{roundTrip: time.Duration(20+5*i) * time.Millisecond, bitsPerSecond: 50e6}
		if servedCount <= i {
			exit.unansweredCount = 9
			if i+1 == servedCount+unsupportedCount {
				exit.roundTrip = 300 * time.Millisecond
			}
		}
		exits = append(exits, exit)
	}
	return newTestingSpeedNet(t, 300e6, 5*time.Millisecond, exits...)
}

// The automatic run of a full window of the net's exits, with good exits to
// replace them.
func testingOptimizeNet(t *testing.T, speedNet *testingSpeedNet) (*speedCheckPassView, *testingOptimizeWorld) {
	t.Helper()
	view := speedNet.pass(speedCheckPassOptions{runId: 1, downloadSettings: testingAutomaticDownloadSettings()})
	world := newTestingOptimizeWorld(t, len(speedNet.exits))
	world.views = view.providers
	world.inconclusive = view.inconclusive
	world.spares = testingOptimizeIds(40)[20:]
	world.advance(2 * time.Second)
	world.finishRun()
	return view, world
}

// Many providers do not serve the test. With their pings back that is no fault
// of the link: the run judges the window, and only the far one of them goes.
func TestSpeedProofDoesNotTakeUnsupportedForItsOwnLink(t *testing.T) {
	for _, window := range []struct{ servedCount, unsupportedCount int }{
		{servedCount: 3, unsupportedCount: 5},
		{servedCount: 1, unsupportedCount: 5},
		{servedCount: 1, unsupportedCount: 3},
	} {
		speedNet := testingUnsupportedNet(t, window.servedCount, window.unsupportedCount)
		view, world := testingOptimizeNet(t, speedNet)
		if view.inconclusive != "" || world.status.RemovedCount != 1 {
			t.Fatalf("%+v: %q, %+v", window, view.inconclusive, world.status)
		}
		world.requireRemoved(testingOptimizeId(window.servedCount + window.unsupportedCount))
		for i := range speedNet.exits {
			provider := view.providers[testingOptimizeId(i+1)]
			if !provider.proven || provider.measure.legacy != (window.servedCount <= i) {
				t.Fatalf("%+v: exit %d reads %+v", window, i+1, provider)
			}
		}
		servedDialCount := 0
		for _, exit := range speedNet.exits[:window.servedCount] {
			servedDialCount += exit.dialCount
		}
		if servedDialCount != window.servedCount+1 || len(speedNet.askedByteCounts) != window.servedCount {
			t.Fatalf("%+v: %d connections and %d downloads", window, servedDialCount, len(speedNet.askedByteCounts))
		}
	}
}

// The same window, but something else may be wrong: nothing goes.
func TestSpeedProofRemovesNoUnsupportedExitInDoubt(t *testing.T) {
	good := testingUnsupportedNet(t, 3, 0)
	good.pass(speedCheckPassOptions{runId: 1, downloadSettings: testingAutomaticDownloadSettings()})
	for _, doubt := range []struct {
		name         string
		inconclusive string
		set          func(speedNet *testingSpeedNet)
	}{
		{"lost pings", speedInconclusiveMostFailed, func(speedNet *testingSpeedNet) {
			speedNet.lossRounds = []int{1}
		}},
		{"lost pings around the second try", speedInconclusiveMostFailed, func(speedNet *testingSpeedNet) {
			speedNet.lossRounds = []int{2, 3}
		}},
		{"the link is gone after the good downloads", speedInconclusiveMostFailed, func(speedNet *testingSpeedNet) {
			speedNet.downTime = good.now
		}},
		{"no exit serves the test", speedInconclusiveUnsupported, func(speedNet *testingSpeedNet) {
			for _, exit := range speedNet.exits {
				exit.unansweredCount = 9
			}
		}},
		{"the device connects no more after three", speedInconclusiveNoConnection, func(speedNet *testingSpeedNet) {
			for _, exit := range speedNet.exits {
				exit.unansweredCount = 0
			}
			speedNet.pathDialCount = 3
		}},
		{"no exit is left that delivered", speedInconclusiveNoConnection, func(speedNet *testingSpeedNet) {
			for _, exit := range speedNet.exits[:3] {
				exit.leavesLater = true
			}
		}},
	} {
		speedNet := testingUnsupportedNet(t, 3, 5)
		doubt.set(speedNet)
		if view, world := testingOptimizeNet(t, speedNet); view.inconclusive != doubt.inconclusive || len(world.removes) != 0 {
			t.Fatalf("%s: %q, removed %d", doubt.name, view.inconclusive, len(world.removes))
		}
	}
}

// Most exits failing is the device's own link, or no better exit to be had.
func TestSpeedProofTakesMostFailedForItsOwnLink(t *testing.T) {
	models := func(failedCount int) []*testingSpeedExitModel {
		exits := testingSpeedExitModels()[:6]
		for _, exit := range exits {
			exit.bitsPerSecond = 50e6
		}
		for i := range failedCount {
			exits[i].cutByteCount = 1
		}
		return exits
	}
	speedNet := newTestingSpeedNet(t, 300e6, 5*time.Millisecond, models(4)...)
	view := speedNet.pass(speedCheckPassOptions{runId: 1, downloadSettings: testingAutomaticDownloadSettings()})
	if view.inconclusive != speedInconclusiveMostFailed {
		t.Fatalf("4 of 6 failed: %q", view.inconclusive)
	}
	for _, exit := range speedNet.exits {
		if 1 < exit.dialCount {
			t.Fatal("a second try after the pass proved nothing")
		}
	}
	speedNet = newTestingSpeedNet(t, 300e6, 5*time.Millisecond, models(3)...)
	view = speedNet.pass(speedCheckPassOptions{runId: 1, downloadSettings: testingAutomaticDownloadSettings()})
	if verdict := testingAutomaticVerdict(view); view.inconclusive != "" || len(verdict) != 3 {
		t.Fatalf("3 of 6 failed: %q, %v", view.inconclusive, verdict)
	}
}

// A pass of pings downloads nothing and proves only which exits do not answer.
func TestSpeedProofOfPingsAlone(t *testing.T) {
	exits := testingSpeedExitModels()[:5]
	exits[1].silent = true
	speedNet := newTestingSpeedNet(t, 300e6, 5*time.Millisecond, exits...)
	view := speedNet.pass(speedCheckPassOptions{runId: 1, pingOnly: true})
	for _, exit := range exits {
		provider := view.providers[exit.providerClientId]
		if !provider.proven || provider.measure.hasSpeed || provider.measure.legacy ||
			(provider.measure.state == ProviderSpeedStateNoAnswer) != exit.silent {
			t.Fatalf("reads %+v", provider)
		}
		if exit.dialCount != 0 {
			t.Fatal("a pass of pings connects")
		}
	}

	// the link itself is down: nothing
	speedNet = newTestingSpeedNet(t, 300e6, 5*time.Millisecond, testingSpeedExitModels()[:5]...)
	speedNet.downTime = speedNet.now
	view = speedNet.pass(speedCheckPassOptions{runId: 1, pingOnly: true})
	if view.inconclusive != speedInconclusiveMostFailed {
		t.Fatalf("a dead link proves %q", view.inconclusive)
	}
}

// An exit of the Advanced editor's pass has one try, as before.
func TestSpeedCheckWithoutProofHasOneTry(t *testing.T) {
	check := newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings())
	providerClientId := testingOptimizeId(1)
	pass := check.beginPass([]connect.Id{providerClientId}, time.Now(), func() {}, 7)
	pass.latencyMeasured(&connect.ExitMeasurement{ProviderClientId: providerClientId, SampleCount: 5, LatencyMillis: 40})
	pass.downloadStarting(context.Background(), providerClientId)
	pass.downloadLegacy(providerClientId)
	if provider := check.view().providers[providerClientId]; !provider.measure.legacy || !provider.proven {
		t.Fatalf("reads %+v", provider)
	}
}
