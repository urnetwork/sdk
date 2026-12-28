package sdk

// The startup memory trace (startup_trace.go): the glog flush runs every
// second through its window, a trace samples only in its window and writes at
// most its bound, the census fires once at its line, a repeat start's census
// is unconditional, the quick-death marker is read from the previous
// process's report, the device's part never waits on the device's lock, and
// every line survives the upload's mask.

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const startupTraceTestMib = int64(1024 * 1024)

// A clock the trace's sleeps move.
type startupTraceTestClock struct {
	stateLock sync.Mutex
	now       time.Time
}

func (self *startupTraceTestClock) Now() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.now
}

func (self *startupTraceTestClock) Advance(duration time.Duration) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.now = self.now.Add(duration)
}

// A tracer on a clock its own sleeps move, whose samples read goTotal for
// their index (from 1), and whose lines, flushes and censuses the fixture
// keeps. Its glog flush runs no goroutine: the flush's own test runs that.
type startupTraceTestFixture struct {
	tracer *startupTracer
	clock  *startupTraceTestClock

	stateLock   sync.Mutex
	goTotal     func(index int) int64
	goLimit     int64
	sampleCount int
	glogLines   []string
	hostLines   []string
	flushCount  int
	// each census's reason and the trace lines written before it
	censusReasons    []string
	censusLineCounts []int
	// called on the run's goroutine as it reads sample index
	onSample func(index int)
}

func newStartupTraceTestFixture(t *testing.T, settings *startupTraceSettings) *startupTraceTestFixture {
	t.Helper()
	fixture := &startupTraceTestFixture{
		clock:   &startupTraceTestClock{now: time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)},
		goTotal: func(int) int64 { return 20 * startupTraceTestMib },
		goLimit: 32 * startupTraceTestMib,
	}
	tracer := newStartupTracer(settings)
	tracer.now = fixture.clock.Now
	tracer.sleep = fixture.clock.Advance
	tracer.glogFlush.interval = 0
	tracer.glogFlush.now = fixture.clock.Now
	tracer.flushGlog = func() {
		fixture.stateLock.Lock()
		defer fixture.stateLock.Unlock()
		fixture.flushCount += 1
	}
	tracer.logGlog = func(line string) {
		fixture.stateLock.Lock()
		defer fixture.stateLock.Unlock()
		fixture.glogLines = append(fixture.glogLines, line)
	}
	tracer.readRuntime = func(sample *startupTraceSample) {
		fixture.stateLock.Lock()
		fixture.sampleCount += 1
		index := fixture.sampleCount
		goTotal := fixture.goTotal(index)
		onSample := fixture.onSample
		fixture.stateLock.Unlock()
		*sample = startupTraceSample{
			goTotalByteCount:    goTotal,
			heapObjectByteCount: goTotal / 2,
			stackByteCount:      3 * startupTraceTestMib,
			goroutineCount:      300,
			goLimitByteCount:    fixture.goLimit,
			gcCycleCount:        int64(index),
		}
		if onSample != nil {
			onSample(index)
		}
	}
	tracer.readDevice = func(device *DeviceLocal, sample *startupTraceDeviceSample) {
		*sample = startupTraceDeviceSample{known: true, flowCount: 7, brake: "released"}
	}
	tracer.census = func(reason string, elapsed time.Duration, sample *startupTraceSample) []string {
		fixture.stateLock.Lock()
		defer fixture.stateLock.Unlock()
		fixture.censusReasons = append(fixture.censusReasons, reason)
		fixture.censusLineCounts = append(fixture.censusLineCounts, fixture.traceLineCountWithLock())
		return []string{fmt.Sprintf("[memory] event=startup-census reason=%s", reason)}
	}
	tracer.host.Store(&startupTraceHost{
		footprint: func() int64 { return 40 * startupTraceTestMib },
		log: func(line string) {
			fixture.stateLock.Lock()
			defer fixture.stateLock.Unlock()
			fixture.hostLines = append(fixture.hostLines, line)
		},
	})
	fixture.tracer = tracer
	return fixture
}

func (self *startupTraceTestFixture) traceLineCountWithLock() int {
	count := 0
	for _, line := range self.glogLines {
		if strings.HasPrefix(line, "[memory] event=startup-trace ") {
			count += 1
		}
	}
	return count
}

// Starts a trace and waits for its run to end.
func (self *startupTraceTestFixture) run(t *testing.T, trigger string) *startupTrace {
	t.Helper()
	trace := self.tracer.start(trigger)
	if trace == nil {
		t.Fatalf("no trace started for %s", trigger)
	}
	select {
	case <-trace.done:
	case <-time.After(30 * time.Second):
		t.Fatal("the trace did not end")
	}
	return trace
}

// The trace lines written, and the host's.
func (self *startupTraceTestFixture) lines() (glogLines []string, hostLines []string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.glogLines...), append([]string{}, self.hostLines...)
}

func startupTraceTestTraceLines(lines []string) []string {
	var traceLines []string
	for _, line := range lines {
		if strings.HasPrefix(line, "[memory] event=startup-trace ") {
			traceLines = append(traceLines, line)
		}
	}
	return traceLines
}

// The value of key in a key=value line, "" without it.
func startupTraceTestField(line string, key string) string {
	for _, field := range strings.Fields(line) {
		if value, ok := strings.CutPrefix(field, key+"="); ok {
			return value
		}
	}
	return ""
}

// A trace started by the host's start-requested samples every 50 ms for its
// 5 s and no longer: 100 lines, numbered, at 0 to 4,950 ms, each to glog and to
// the host's log. A host event marks the line after it. Its glog flush runs
// through its window.
func TestStartupTraceSamplesOnlyInItsWindow(t *testing.T) {
	settings := defaultStartupTraceSettings()
	fixture := newStartupTraceTestFixture(t, settings)
	tracer := fixture.tracer
	fixture.onSample = func(index int) {
		// the trace's third sample: the start event's mark read the first
		if index == 4 {
			tracer.noteHostEvent("network-changed")
		}
	}
	start := fixture.clock.Now()
	tracer.noteHostEvent("start-requested")
	trace := func() *startupTrace {
		tracer.stateLock.Lock()
		defer tracer.stateLock.Unlock()
		return tracer.trace
	}()
	if trace == nil {
		t.Fatal("start-requested started no trace")
	}
	<-trace.done

	glogLines, hostLines := fixture.lines()
	traceLines := startupTraceTestTraceLines(glogLines)
	if len(traceLines) != 100 {
		t.Fatalf("the trace wrote %d lines in its 5 s at 50 ms, want 100", len(traceLines))
	}
	for i, line := range traceLines {
		if got, want := startupTraceTestField(line, "n"), fmt.Sprint(i+1); got != want {
			t.Fatalf("line %d is numbered %s: %q", i+1, got, line)
		}
		if got, want := startupTraceTestField(line, "t_ms"), fmt.Sprint(int64(i)*50); got != want {
			t.Fatalf("line %d is at %s ms, want %s: %q", i+1, got, want, line)
		}
		if startupTraceTestField(line, "trigger") != "start-requested" || startupTraceTestField(line, "phys_kib") != fmt.Sprint(40*1024) {
			t.Fatalf("line %d lacks its trigger or footprint: %q", i+1, line)
		}
		hostEvent := startupTraceTestField(line, "host_event")
		if (i+1 == 4) != (hostEvent == "network-changed") {
			t.Fatalf("line %d carries host_event %q; the event came during sample 3", i+1, hostEvent)
		}
	}
	if strings.Join(hostLines, "\n") != strings.Join(glogLines, "\n") {
		t.Fatal("the host's log did not get every line glog got")
	}
	if got := fixture.clock.Now().Sub(start); got != settings.Window {
		t.Fatalf("the trace sampled for %s, want its window %s", got, settings.Window)
	}
	if got, want := tracer.glogFlush.deadline, start.Add(settings.Window+settings.GlogFlushInterval); !got.Equal(want) {
		t.Fatalf("the trace's glog flush runs until %s, want %s", got, want)
	}

	// nothing more after the window, and the next start runs a new trace
	fixture.clock.Advance(time.Minute)
	if after, _ := fixture.lines(); len(after) != len(glogLines) {
		t.Fatal("the trace wrote past its window")
	}
	fixture.run(t, "device-created")
	glogLines, _ = fixture.lines()
	if got := len(startupTraceTestTraceLines(glogLines)); got != 200 {
		t.Fatalf("two traces wrote %d lines, want 200", got)
	}
}

// A trace writes at most MaxLineCount lines, a shorter window writes fewer,
// one trace runs at a time, and a process runs at most MaxTraceCount.
func TestStartupTraceWritesAtMostItsBound(t *testing.T) {
	settings := defaultStartupTraceSettings()
	settings.MaxLineCount = 10
	settings.MaxTraceCount = 2
	fixture := newStartupTraceTestFixture(t, settings)
	fixture.run(t, "start-requested")
	glogLines, _ := fixture.lines()
	if got := len(startupTraceTestTraceLines(glogLines)); got != 10 {
		t.Fatalf("the trace wrote %d lines, want its bound 10", got)
	}

	settings.Window = 200 * time.Millisecond
	fixture.run(t, "start-requested")
	glogLines, _ = fixture.lines()
	if got := len(startupTraceTestTraceLines(glogLines)); got != 14 {
		t.Fatalf("the traces wrote %d lines, want 10 and the 200-ms window's 4", got)
	}
	if trace := fixture.tracer.start("start-requested"); trace != nil {
		t.Fatal("a third trace started past the process's 2")
	}

	// a start while a trace runs starts none
	busy := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	release := make(chan struct{})
	busy.onSample = func(index int) {
		if index == 1 {
			<-release
		}
	}
	trace := busy.tracer.start("start-requested")
	if again := busy.tracer.start("device-created"); again != nil {
		t.Fatal("a second trace started while the first ran")
	}
	close(release)
	<-trace.done
}

// The census fires once, at the first sample at the line (the Go soft limit
// less 4 MiB), and is flushed at once; Go's total falling and crossing again
// takes no second census. Without a soft limit there is no line.
func TestStartupTraceCensusFiresOnceAtTheLine(t *testing.T) {
	fixture := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	fixture.goTotal = func(index int) int64 {
		switch {
		case index < 10:
			return 20 * startupTraceTestMib
		case index <= 20:
			// the line, then above it
			return 28*startupTraceTestMib + int64(index-10)
		case index <= 30:
			return 20 * startupTraceTestMib
		default:
			return 29 * startupTraceTestMib
		}
	}
	fixture.run(t, "start-requested")
	if got := strings.Join(fixture.censusReasons, ","); got != "go-line" {
		t.Fatalf("the censuses were %q, want one go-line", got)
	}
	if got := fixture.censusLineCounts[0]; got != 10 {
		t.Fatalf("the census came after trace line %d, want 10, the first at the line", got)
	}
	if fixture.flushCount != 1 {
		t.Fatalf("glog was flushed %d times, want once, for the census", fixture.flushCount)
	}
	glogLines, hostLines := fixture.lines()
	for _, lines := range [][]string{glogLines, hostLines} {
		if !strings.Contains(strings.Join(lines, "\n"), "[memory] event=startup-census reason=go-line") {
			t.Fatal("the census line did not reach both logs")
		}
	}

	unlimited := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	unlimited.goLimit = math.MaxInt64
	unlimited.goTotal = func(int) int64 { return 1 << 40 }
	unlimited.run(t, "start-requested")
	if len(unlimited.censusReasons) != 0 {
		t.Fatalf("a process without a soft limit took censuses %v", unlimited.censusReasons)
	}
}

// After a repeat start the next trace's census does not wait for the line: it
// fires once Go's total has grown 4 MiB in the trace, or at the trace's end.
// The repeat start's line reaches both logs, flushed at once, and only the
// next trace is a repeat start's.
func TestStartupTraceRepeatStartCensusIsUnconditional(t *testing.T) {
	fixture := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	fixture.goTotal = func(index int) int64 {
		if index < 5 {
			return 10 * startupTraceTestMib
		}
		return 14 * startupTraceTestMib
	}
	fixture.tracer.noteRepeatStart("[memory] event=repeat-start previous_process=4")
	if fixture.flushCount != 1 {
		t.Fatal("the repeat start's line was not flushed at once")
	}
	trace := fixture.run(t, "start-requested")
	if !trace.repeatStart {
		t.Fatal("the trace after a repeat start is not a repeat start's")
	}
	if got := strings.Join(fixture.censusReasons, ","); got != "repeat-growth" || fixture.censusLineCounts[0] != 5 {
		t.Fatalf("the censuses were %q after line %v, want repeat-growth after line 5", got, fixture.censusLineCounts)
	}
	glogLines, hostLines := fixture.lines()
	if glogLines[0] != "[memory] event=repeat-start previous_process=4" || hostLines[0] != glogLines[0] {
		t.Fatal("the repeat start's line did not reach both logs first")
	}

	// the next trace is an ordinary start's: Go's growth takes no census
	fixture.run(t, "start-requested")
	if len(fixture.censusReasons) != 1 {
		t.Fatalf("an ordinary trace took a census below the line: %v", fixture.censusReasons)
	}

	// a repeat start whose Go total never grows takes its census at the end
	flat := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	flat.goTotal = func(int) int64 { return 10 * startupTraceTestMib }
	flat.tracer.noteRepeatStart("[memory] event=repeat-start previous_process=9")
	flat.run(t, "start-requested")
	if got := strings.Join(flat.censusReasons, ","); got != "repeat-trace-end" || flat.censusLineCounts[0] != 100 {
		t.Fatalf("the flat repeat start's censuses were %q after line %v, want repeat-trace-end after line 100", got, flat.censusLineCounts)
	}
}

// The glog flush flushes every interval until its deadline and then stops; a
// later deadline starts it again, and an earlier one does nothing. The
// process's flush runs for its window from the process's start.
func TestStartupGlogFlushEverySecondThroughItsWindow(t *testing.T) {
	clock := &startupTraceTestClock{now: time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)}
	start := clock.Now()
	var flushCount int
	var flushLock sync.Mutex
	flush := &startupGlogFlush{
		interval: time.Second,
		now:      clock.Now,
		sleep:    clock.Advance,
		flush: func() {
			flushLock.Lock()
			defer flushLock.Unlock()
			flushCount += 1
		},
	}
	waitStopped := func() {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			flush.stateLock.Lock()
			running := flush.running
			flush.stateLock.Unlock()
			if !running {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the glog flush did not stop")
			}
			time.Sleep(time.Millisecond)
		}
	}
	flush.extend(start.Add(30 * time.Second))
	waitStopped()
	if flushCount != 30 || !clock.Now().Equal(start.Add(30*time.Second)) {
		t.Fatalf("the flush ran %d times to %s, want 30 every second to its 30 s", flushCount, clock.Now().Sub(start))
	}
	flush.extend(start.Add(10 * time.Second))
	waitStopped()
	if flushCount != 30 {
		t.Fatal("an earlier deadline flushed again")
	}
	flush.extend(clock.Now().Add(5 * time.Second))
	waitStopped()
	if flushCount != 35 {
		t.Fatalf("a later deadline flushed %d more times, want 5", flushCount-30)
	}

	tracer := newStartupTracer(defaultStartupTraceSettings())
	tracer.glogFlush.interval = 0
	tracer.startGlogFlush()
	if want := startupTraceProcessStart.Add(30 * time.Second); !tracer.glogFlush.deadline.Equal(want) {
		t.Fatalf("the process's glog flush runs until %s, want 30 s after the process's start", tracer.glogFlush.deadline)
	}
}

// The previous process's report says it ended while running within 10 s of
// its start: the next process reads it as a quick death, writes the
// repeat-start line, arms its tracer, and says so in its summary. A process
// that lived past 10 s (its report at the window), one that stopped, and a
// report without the window are no quick death.
func TestStartupTraceQuickDeathMarkerIsRead(t *testing.T) {
	settings := defaultMemoryReportSettings()
	dir := t.TempDir()

	// a process killed 2 s after its start, as the restart loop's are
	killed := newMemoryReportTestFixture(t, settings, dir)
	killed.reporter.takePrevious()
	killed.reporter.write("process-start", false)
	killed.reporter.noteEvent(killed.advance(2*time.Second), "tunnel-started", 44*memoryReportTestMib)
	killed.reporter.write("tunnel-started", false)

	next := newMemoryReportTestFixture(t, settings, dir)
	next.now = next.now.Add(5 * time.Second)
	previous := next.reporter.takePrevious()
	if previous == nil || !previous.QuickDeath || previous.Stopped {
		t.Fatalf("the killed process reads as %+v, want a quick death", previous)
	}
	fixture := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	if !noteMemoryReportRepeatStart(previous, fixture.tracer) {
		t.Fatal("a quick death's next process is not a repeat start")
	}
	glogLines, hostLines := fixture.lines()
	if len(glogLines) != 1 || len(hostLines) != 1 || fixture.flushCount != 1 {
		t.Fatalf("the repeat start wrote %d glog and %d host lines with %d flushes, want one each", len(glogLines), len(hostLines), fixture.flushCount)
	}
	line := glogLines[0]
	for key, want := range map[string]string{
		"event":                      "repeat-start",
		"previous_process":           "1",
		"previous_lived_at_least_ms": "2000",
		"previous_last_event":        "tunnel-started",
		"previous_phys_peak_kib":     fmt.Sprint(44 * 1024),
		"census":                     "unconditional",
	} {
		if got := startupTraceTestField(line, key); got != want {
			t.Errorf("the repeat start's %s is %q, want %q: %q", key, got, want, line)
		}
	}
	if trace := fixture.run(t, "start-requested"); !trace.repeatStart {
		t.Fatal("the repeat start did not arm the next trace")
	}
	next.reporter.write("process-start", false)
	report, summary := memoryReportTestRead(t, dir)
	if report.Previous == nil || !report.Previous.QuickDeath {
		t.Fatal("the report's previous process is not a quick death")
	}
	if !strings.Contains(summary, "it ended within 10s of its start: this process is a repeat start") {
		t.Fatalf("the summary does not say this is a repeat start:\n%s", summary)
	}

	// the process lives past the window: its report at the window says so,
	// and it is killed later with nothing after it
	next.advance(settings.QuickDeathWindow)
	next.reporter.write("startup-survived", false)
	afterLived := newMemoryReportTestFixture(t, settings, dir)
	if previous := afterLived.reporter.takePrevious(); previous == nil || previous.QuickDeath {
		t.Fatalf("a process that lived past the window reads as %+v, want no quick death", previous)
	}
	if noteMemoryReportRepeatStart(afterLived.reporter.previous, newStartupTracer(defaultStartupTraceSettings())) {
		t.Fatal("a process after one that lived is a repeat start")
	}

	// a process that stopped its tunnel 2 s after its start
	stopped := newMemoryReportTestFixture(t, settings, dir)
	stopped.reporter.write("process-start", false)
	stopped.advance(2 * time.Second)
	stopped.reporter.write("tunnel-stopped", false)
	afterStopped := newMemoryReportTestFixture(t, settings, dir)
	if previous := afterStopped.reporter.takePrevious(); previous == nil || previous.QuickDeath {
		t.Fatalf("a process that stopped reads as %+v, want no quick death", previous)
	}

	// without the window there is no quick death
	noWindow := *settings
	noWindow.QuickDeathWindow = 0
	afterStopped.reporter.write("process-start", false)
	unwindowed := newMemoryReportTestFixture(t, &noWindow, dir)
	if previous := unwindowed.reporter.takePrevious(); previous == nil || previous.QuickDeath {
		t.Fatal("a quick death was found without a window")
	}
	if noteMemoryReportRepeatStart(nil, newStartupTracer(defaultStartupTraceSettings())) {
		t.Fatal("a first process is a repeat start")
	}
}

// The reporter writes its report once at the quick-death window's end, so a
// process that lived past it leaves a report at least that old.
func TestMemoryReportWritesAtTheQuickDeathWindow(t *testing.T) {
	settings := defaultMemoryReportSettings()
	settings.Interval = 0
	settings.QuickDeathWindow = 20 * time.Millisecond
	dir := t.TempDir()
	fixture := newMemoryReportTestFixture(t, settings, dir)
	reporter := fixture.reporter
	reporter.now = time.Now
	reporter.processStart = time.Now()
	reporter.takePrevious()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		reporter.run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if content, err := os.ReadFile(filepath.Join(dir, memoryReportFileName)); err == nil && strings.Contains(string(content), `"event":"startup-survived"`) {
			// the write puts the summary down after the report, with its lock
			// held until both are there
			report := func() *memoryReport {
				reporter.writeLock.Lock()
				defer reporter.writeLock.Unlock()
				report, _ := memoryReportTestRead(t, dir)
				return report
			}()
			if age := time.Duration(report.UnixMillis-report.Process.StartUnixMillis) * time.Millisecond; age < settings.QuickDeathWindow {
				t.Fatalf("the report at the window is %s old, want at least %s", age, settings.QuickDeathWindow)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the report was not written at the quick-death window")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Parks count goroutines in one function until release closes.
func startupTraceTestPark(count int, release chan struct{}, parked *sync.WaitGroup) {
	for range count {
		parked.Add(1)
		go startupTraceTestParked(release, parked)
	}
}

func startupTraceTestParked(release chan struct{}, parked *sync.WaitGroup) {
	parked.Done()
	<-release
}

// Parks count goroutines as the sdk starts most, through connect.HandleError.
func startupTraceTestParkHandled(count int, release chan struct{}, parked *sync.WaitGroup) {
	for range count {
		parked.Add(1)
		go connect.HandleError(func() {
			parked.Done()
			<-release
		})
	}
}

// The census of the running test: the parked goroutines are one group, named
// by the function they started in; the groups and lines are bounded; the lines
// carry function names and counts, no address; past the goroutines it reads it
// counts them only.
func TestStartupTraceCensusIsBounded(t *testing.T) {
	release := make(chan struct{})
	var parked sync.WaitGroup
	startupTraceTestPark(64, release, &parked)
	startupTraceTestParkHandled(48, release, &parked)
	parked.Wait()
	defer close(release)

	settings := defaultStartupTraceSettings()
	settings.CensusMaxGroupCount = 3
	settings.CensusLineMaxByteCount = 160
	sample := &startupTraceSample{
		goTotalByteCount: 29 * startupTraceTestMib,
		goLimitByteCount: 32 * startupTraceTestMib,
		physByteCount:    47 * startupTraceTestMib,
		goroutineCount:   int64(runtime.NumGoroutine()),
	}
	lines := startupTraceCensus(settings, "go-line", 700*time.Millisecond, sample)
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "[memory] event=startup-census reason=go-line t_ms=700 ") {
		t.Fatalf("the census is %q", lines)
	}
	for _, key := range []string{"heap_objects_kib", "stacks_kib", "mspan_inuse_kib", "metadata_other_kib", "total_kib", "line_kib"} {
		if startupTraceTestField(lines[0], key) == "" {
			t.Errorf("the census lacks the memory class %s: %q", key, lines[0])
		}
	}
	groupCount := 0
	parkedFound := false
	handledFound := false
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, "[memory] event=startup-census-groups ") {
			t.Fatalf("a census line is %q", line)
		}
		if settings.CensusLineMaxByteCount < len(line) && 1 < len(strings.Fields(line))-5 {
			t.Errorf("a census line of %d bytes holds more than one group past its bound %d: %q", len(line), settings.CensusLineMaxByteCount, line)
		}
		for _, field := range strings.Fields(line)[5:] {
			name, count, ok := strings.Cut(field, "=")
			if !ok || count == "" {
				t.Fatalf("a census group is %q", field)
			}
			groupCount += 1
			if strings.HasPrefix(name, "sdk.startupTraceTestPark") && count == "64" {
				parkedFound = true
			}
			if strings.HasPrefix(name, "sdk.startupTraceTestParkHandled.func") && count == "48" {
				handledFound = true
			}
			if strings.HasPrefix(name, "connect.HandleError") || name == "runtime.goexit" {
				t.Errorf("the census groups by a frame every goroutine of a kind shares: %q", field)
			}
		}
		if strings.Contains(line, "0x") {
			t.Errorf("a census line carries an address: %q", line)
		}
	}
	if !parkedFound || !handledFound {
		t.Errorf("the 64 parked goroutines and the 48 started through connect.HandleError are not two groups named for their start: %q", lines[1:])
	}
	if 3+1 < groupCount {
		t.Errorf("the census lists %d groups, want at most 3 and the other", groupCount)
	}

	settings.CensusMaxGoroutineCount = 8
	capped := startupTraceCensus(settings, "go-line", 0, sample)
	if len(capped) != 2 || startupTraceTestField(capped[1], "not_read") == "" {
		t.Fatalf("a census past its goroutines is %q, want a count only", capped)
	}
}

// Every line the trace writes survives the upload's mask as written: a trace
// line, the census of the running test and the repeat start's line.
func TestStartupTraceLinesSurviveTheUploadMask(t *testing.T) {
	sample := &startupTraceSample{
		goTotalByteCount:    29 * startupTraceTestMib,
		heapObjectByteCount: 14 * startupTraceTestMib,
		stackByteCount:      3 * startupTraceTestMib,
		goroutineCount:      347,
		goLimitByteCount:    32 * startupTraceTestMib,
		gcCycleCount:        12,
		physByteCount:       47 * startupTraceTestMib,
		device: startupTraceDeviceSample{
			known:                true,
			ledgerByteCount:      9 * startupTraceTestMib,
			dnsByteCount:         512 * 1024,
			rootByteCount:        7 * startupTraceTestMib,
			dialByteCount:        768 * 1024,
			carrierByteCount:     300 * 1024,
			carrierCount:         6,
			h1LiveCount:          2,
			h1PendingCount:       1,
			exitCount:            4,
			flowCount:            212,
			flowOpenedCount:      301,
			dnsQuestionCount:     32,
			dnsDohCount:          12,
			appRpcCount:          1,
			appRpcAcceptedCount:  3,
			brake:                "engaged",
			backstopRefusedCount: 1400,
			backstopWaitedCount:  7,
		},
	}
	lines := []string{
		startupTraceLine(1, 7, 350*time.Millisecond, "start-requested", "tunnel-started", sample),
		startupTraceLine(2, 1, 0, "device-created", "", &startupTraceSample{physByteCount: -1}),
		startupMarkLine("tunnel-started", 1500*time.Millisecond, sample),
		startupTraceEndLine(1, 260, 5*time.Second, "window"),
		memoryReportRepeatStartLine(&memoryReportPrevious{
			Readable:               true,
			ProcessSequence:        41,
			ProcessStartUnixMillis: 1_797_400_000_000,
			LastReportUnixMillis:   1_797_400_001_830,
			LastEvent:              "tunnel-started",
			SessionCount:           1,
			ProcessPeak:            memoryReportPeak{ByteCount: 49 * startupTraceTestMib},
			KernelPeakByteCount:    50 * startupTraceTestMib,
			QuickDeath:             true,
		}),
	}
	lines = append(lines, startupTraceCensus(defaultStartupTraceSettings(), "repeat-growth", 1200*time.Millisecond, sample)...)
	redactor, err := newLogRedactor()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		if 1024 < len(line) {
			t.Errorf("a line of %d bytes is past what os_log keeps: %q", len(line), line)
		}
		if masked := redactor.maskLogLine(line + "\n"); masked != line+"\n" {
			t.Errorf("the upload masks the line\n%q\nto\n%q", line, masked)
		}
	}
}

// The device's part of a sample never takes the device's stateLock, which a
// destination change holds while it builds the window a trace watches: it
// completes while the lock is held, and reads the dial ledger's dials.
func TestStartupTraceDeviceSampleTakesNoDeviceLock(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	device := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(dialLedgerTestMib, true), true)
	ledger := device.transferMemory.dialBudget()
	if !ledger.TryReserve(256 * 1024) {
		t.Fatal("the ledger refused one dial")
	}
	defer ledger.Release(256 * 1024)

	device.stateLock.Lock()
	sampled := make(chan startupTraceDeviceSample, 1)
	go func() {
		var sample startupTraceDeviceSample
		device.startupTraceDeviceSample(&sample)
		sampled <- sample
	}()
	var sample startupTraceDeviceSample
	select {
	case sample = <-sampled:
	case <-time.After(30 * time.Second):
		device.stateLock.Unlock()
		t.Fatal("the device's sample waited on its stateLock")
	}
	device.stateLock.Unlock()
	if !sample.known || sample.dialByteCount < 256*1024 || sample.ledgerByteCount < sample.dialByteCount+sample.rootByteCount {
		t.Fatalf("the device's sample is %+v, want its dial ledger's dial within its ledger total", sample)
	}
	if sample.brake == "" {
		t.Fatal("the device's sample has no brake state")
	}
}

// A trace on the real clock, runtime and device: a device's creation starts
// it, and each of its lines carries the runtime's, the host's and the
// device's parts, under the window's bound.
func TestStartupTraceRunsOnARealDevice(t *testing.T) {
	shape := testingAuthClientShapeSpace(t)
	device := newSettingsOwnershipDevice(t, shape, dialLedgerTestSettings(dialLedgerTestMib, true), true)

	settings := defaultStartupTraceSettings()
	settings.Window = 200 * time.Millisecond
	tracer := newStartupTracer(settings)
	tracer.glogFlush.interval = 0
	var lineLock sync.Mutex
	var glogLines, hostLines []string
	tracer.logGlog = func(line string) {
		lineLock.Lock()
		defer lineLock.Unlock()
		glogLines = append(glogLines, line)
	}
	tracer.host.Store(&startupTraceHost{
		footprint: func() int64 { return 33 * startupTraceTestMib },
		log: func(line string) {
			lineLock.Lock()
			defer lineLock.Unlock()
			hostLines = append(hostLines, line)
		},
	})
	tracer.noteDevice(device)
	trace := func() *startupTrace {
		tracer.stateLock.Lock()
		defer tracer.stateLock.Unlock()
		return tracer.trace
	}()
	if trace == nil {
		t.Fatal("the device's creation started no trace")
	}
	<-trace.done

	lineLock.Lock()
	defer lineLock.Unlock()
	if len(glogLines) < 1 || 4 < len(glogLines) || len(hostLines) != len(glogLines) {
		t.Fatalf("the 200-ms trace at 50 ms wrote %d glog and %d host lines, want 1 to 4 of each", len(glogLines), len(hostLines))
	}
	for _, line := range glogLines {
		if startupTraceTestField(line, "trigger") != "device-created" ||
			startupTraceTestField(line, "phys_kib") != fmt.Sprint(33*1024) ||
			startupTraceTestField(line, "go_total_kib") == "0" ||
			startupTraceTestField(line, "goroutines") == "0" ||
			startupTraceTestField(line, "ledger_kib") == "" ||
			startupTraceTestField(line, "brake") == "" {
			t.Fatalf("a trace line lacks a part: %q", line)
		}
	}
}

// A trace line says what Go's total is made of, so a phone's line names the
// part that holds more than the host's: the parts (objects, free and unused
// heap, stacks, mspans, mcaches, the collector's metadata, other) add up to
// go_total_kib, each rounded up to a KiB. Beside them are the threads, and all
// the Ms, at least as many.
func TestStartupTraceLineSplitsTheGoTotal(t *testing.T) {
	tracer := newStartupTracer(defaultStartupTraceSettings())
	lines := make(chan string, 1)
	tracer.logGlog = func(line string) {
		select {
		case lines <- line:
		default:
		}
	}
	tracer.settings.MaxLineCount = 1
	trace := tracer.start("start-requested")
	<-trace.done
	line := <-lines

	field := func(key string) int64 {
		value := startupTraceTestField(line, key)
		count, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			t.Fatalf("the trace line's %s is %q: %q", key, value, line)
		}
		return count
	}
	partKeys := []string{
		"heap_objects_kib",
		"heap_free_kib",
		"heap_unused_kib",
		"stacks_kib",
		"mspan_kib",
		"mcache_kib",
		"gc_meta_kib",
		"other_kib",
	}
	var partKib int64
	for _, key := range partKeys {
		partKib += field(key)
	}
	// each part and the total round up by less than a KiB
	goTotalKib := field("go_total_kib")
	if partKib < goTotalKib || goTotalKib+int64(len(partKeys)) < partKib {
		t.Errorf("the parts add up to %d KiB, the Go total is %d KiB: %q", partKib, goTotalKib, line)
	}
	for _, key := range []string{"heap_objects_kib", "stacks_kib", "mspan_kib", "mcache_kib", "gc_meta_kib", "heap_goal_kib", "allocated_kib", "goroutines", "stack_start_kib", "threads"} {
		if field(key) <= 0 {
			t.Errorf("the trace line's %s is %d: %q", key, field(key), line)
		}
	}
	if field("ms") < field("threads") {
		t.Errorf("the trace line has fewer Ms than threads: %q", line)
	}
}

// The trace's runtime read allocates nothing.
func TestStartupTraceRuntimeReadAllocatesNothing(t *testing.T) {
	reader := &startupTraceRuntimeReader{}
	var sample startupTraceSample
	reader.read(&sample)
	if allocs := testing.AllocsPerRun(100, func() { reader.read(&sample) }); allocs != 0 {
		t.Fatalf("a runtime read allocates %.1f times, want none", allocs)
	}
	if sample.goTotalByteCount <= 0 || sample.goroutineCount <= 0 || sample.stackByteCount <= 0 {
		t.Fatalf("the runtime read is %+v", sample)
	}
}

// The app's rpc connections: open and accepted, as the manager accepts and
// each session ends.
func TestStartupTraceCountsTheAppsRpcConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newTestingRpcSessionRetirement(t)
		device := fixture.manager.deviceLocal
		first, firstPeer := fixture.accept(t)
		_, _ = fixture.accept(t)
		if open, accepted := device.appRpcConnectionCount.Load(), device.appRpcAcceptedCount.Load(); open != 2 || accepted != 2 {
			t.Fatalf("the device counts %d open and %d accepted, want 2 and 2", open, accepted)
		}
		if err := firstPeer.Close(); err != nil {
			t.Fatal(err)
		}
		<-first.done
		synctest.Wait()
		if open, accepted := device.appRpcConnectionCount.Load(), device.appRpcAcceptedCount.Load(); open != 1 || accepted != 2 {
			t.Fatalf("after one session ended the device counts %d open and %d accepted, want 1 and 2", open, accepted)
		}
		fixture.cancel()
		if err := fixture.manager.CloseAndWait(context.Background()); err != nil {
			t.Fatal(err)
		}
		if open := device.appRpcConnectionCount.Load(); open != 0 {
			t.Fatalf("after the manager closed the device counts %d open, want 0", open)
		}
	})
}

// The trace's own cost, measured on demand (SDK_STARTUP_TRACE_COST=1): one
// sample (the runtime read, a device's ledgers and counters, its line and the
// line's write to the trace file) and one census at 300 goroutines, about the host reproduction's peak.
func TestStartupTraceCost(t *testing.T) {
	if os.Getenv("SDK_STARTUP_TRACE_COST") == "" {
		t.Skip("set SDK_STARTUP_TRACE_COST=1 to measure the trace's cost")
	}
	fixture := testingAuthClientShapeSpace(t)
	device := newSettingsOwnershipDevice(t, fixture, dialLedgerTestSettings(dialLedgerTestMib, true), true)
	reader := &startupTraceRuntimeReader{}
	var sample startupTraceSample
	lineByteCount := 0
	dir := t.TempDir()
	traceFile := &startupTraceFile{
		maxByteCount: 1024 * 1024 * 1024,
		dir:          func() string { return dir },
		now:          time.Now,
	}
	sampleResult := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			reader.read(&sample)
			device.startupTraceDeviceSample(&sample.device)
			line := startupTraceLine(1, i, 50*time.Millisecond, "start-requested", "", &sample)
			lineByteCount = len(line)
			if err := traceFile.write(line); err != nil {
				b.Fatal(err)
			}
		}
	})
	t.Logf("one sample: %s, %d B/op, %d allocs/op; its line %d bytes", time.Duration(sampleResult.NsPerOp()), sampleResult.AllocedBytesPerOp(), sampleResult.AllocsPerOp(), lineByteCount)

	release := make(chan struct{})
	var parked sync.WaitGroup
	startupTraceTestPark(max(0, 300-runtime.NumGoroutine()), release, &parked)
	parked.Wait()
	defer close(release)
	settings := defaultStartupTraceSettings()
	censusSample := &startupTraceSample{goLimitByteCount: 32 * startupTraceTestMib}
	var census []string
	censusResult := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			census = startupTraceCensus(settings, "go-line", 0, censusSample)
		}
	})
	censusByteCount := 0
	for _, line := range census {
		censusByteCount += len(line)
	}
	t.Logf("one census at %d goroutines: %s, %d B/op, %d allocs/op; %d lines, %d bytes", runtime.NumGoroutine(), time.Duration(censusResult.NsPerOp()), censusResult.AllocedBytesPerOp(), censusResult.AllocsPerOp(), len(census), censusByteCount)
}
