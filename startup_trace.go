//go:build !sidecar_page

package sdk

// The startup memory trace (owner 2026-12-17, "instrument the phone").
//
// The iOS packet tunnel is killed (jetsam, ActiveHard 50 MB) 0.2-0.4 s after
// its tunnel starts, at the end of a burst of about 16 MB in 0.3 s that a host
// reproduction does not show. Of that burst a phone shows the host's [memory]
// events in os_log and nothing of glog, which writes its files every 30 s: a
// process killed in its first seconds loses every glog line after its start.
// This file makes a looping start show what the burst is made of:
//
//   - the startup glog flush: for the first GlogFlushWindow of the process,
//     and through each trace, glog is flushed every GlogFlushInterval (1 s)
//     rather than every 30 s (glog's flushDaemon)
//   - the trace: for Window (5 s) after a start, one [memory]
//     event=startup-trace line every Interval (50 ms): the footprint, Go's
//     total and each part of it, the goroutines and threads, the device's
//     ledgers and carriers, its exits and flows, DNS questions in flight and
//     app rpc connections (startup_trace_device.go). The dial ledger stands
//     for the dials in flight: each holds 400 KiB (h1) or 448 KiB (h3) of it
//     while it dials (connect's measured H1DialMemoryByteCount and
//     H3DialMemoryByteCount), as connect exposes no count of them. A start is the
//     host's start-requested event
//     (RecordExtensionMemorySample), or a device's creation when no trace
//     runs, which is how a platform without that event starts one
//   - the census: once a trace, when Go's total first reaches the census line
//     (the Go soft limit less CensusMarginByteCount), the goroutines grouped by
//     the function each started in, and the runtime's memory classes
//   - the repeat start: the extension's memory report finds that the previous
//     process ended while running within its first 10 s
//     (memoryReportPrevious.QuickDeath). The line says so, and the next trace
//     takes its census unconditionally: at the line, or as soon as Go's total
//     has grown CensusMarginByteCount in the trace, or at the trace's end
//   - the burst: from the host's tunnel-started, a line every BurstInterval
//     (20 ms) for BurstWindow (2 s), and the trace runs on for Window after it
//   - the marks: one event=startup-mark line, with a sample, as each event of
//     a session's edges comes (MarkEventNames), in the trace file only
//
// Each trace line goes to glog, to the host's own log (os_log on Apple,
// SetExtensionStartupTraceHost) and to the trace file
// (startup_trace_file.go), which is what a killed process leaves and what
// "send feedback with logs" carries. The census and the repeat start flush
// glog at once.
//
// What a line says of the footprint: phys_kib less go_total_kib is what Go's
// runtime does not count (the program image, Swift and the system's
// frameworks, thread stacks), and go_total_kib is the sum of its parts. stage
// says how far the start is: no-device, device, carrier once the device holds
// a carrier's slot, which it takes as it goes online, and exits once the
// window holds one.
//
// Nothing in a line names a person, a peer, an address or an id: sizes,
// counts, durations, stage and event names and, in the census's groups, Go
// function names, which the trace file leaves out. The upload's mask leaves
// the lines as written.
//
// Bounded: a trace writes at most MaxLineCount lines and a process runs at most
// MaxTraceCount traces; a census reads at most CensusMaxGoroutineCount
// goroutines, lists at most CensusMaxGroupCount groups and writes lines of at
// most CensusLineMaxByteCount bytes. Nothing is kept between samples but a
// trace's counters. A sample reads runtime/metrics (no stop of the world), the
// host's footprint, and the device's ledgers and counters under their own
// locks, one at a time, never the device's stateLock; the census stops the
// world once (runtime.GoroutineProfile). A device on a server (hosted) starts
// no trace.
//
// The tracer is safe for concurrent use: stateLock guards its state and is
// held for no call out of it.

import (
	"fmt"
	"math"
	"runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/glog"
)

// Tunes the startup glog flush, trace and census. The sdk's own, unexported:
// neither the C ABI nor the mobile bindings carry it.
type startupTraceSettings struct {
	// How long from the process's start glog flushes every GlogFlushInterval
	// rather than every 30 s. 30 s. Non-positive flushes only through traces.
	GlogFlushWindow time.Duration
	// 1 s. Non-positive leaves glog's own 30 s.
	GlogFlushInterval time.Duration
	// The host events (RecordExtensionMemorySample) that start a trace:
	// start-requested, the extension's first event of a tunnel start.
	StartEventNames []string
	// How long a trace samples after its start. 5 s: the kill comes 0.2-0.4 s
	// after the tunnel starts, within 2 s of the start's request.
	Window time.Duration
	// 50 ms: six samples across the 0.3-s burst. Non-positive turns the trace
	// off.
	Interval time.Duration
	// The most trace lines one trace writes. 320: the window's 100, then at
	// most 160 after a burst event at its end.
	MaxLineCount int
	// The most traces one process runs. 4: a process's first start, and a few
	// restarts in place.
	MaxTraceCount int
	// How far below the Go soft limit the census line sits, and on a repeat
	// start how much Go's total grows in the trace before its census. 4 MiB.
	CensusMarginByteCount int64
	// The most goroutines a census reads, at most 256 bytes each. 2048; past
	// it the census counts them only.
	CensusMaxGoroutineCount int
	// The most groups a census lists, the largest first. 24; the rest count
	// as one.
	CensusMaxGroupCount int
	// The longest function name a census writes. 96.
	CensusNameMaxLength int
	// The longest census groups line. 800 bytes, well under 1 KiB, so no log
	// viewer cuts it; the census's first line has fixed fields, under 1 KiB.
	CensusLineMaxByteCount int
	// The most one process's trace file holds (startup_trace_file.go); lines
	// past it are not written there. 1 MiB, four full traces: three files
	// hold at most 3 MiB. Non-positive writes no file.
	FileMaxByteCount int64
	// How much of the end of the process before's file is read to say whether
	// it ended inside a trace. 8 KiB, several lines.
	FileTailByteCount int64
	// The host events that write one line to the trace file as they come,
	// whether or not a trace runs: a session's edges, and the process's first
	// sample, before anything of the tunnel's.
	MarkEventNames []string
	// The host events after which the burst comes: from one, a trace samples
	// every BurstInterval for BurstWindow, and runs on for Window. One that
	// comes when no trace runs starts one.
	BurstEventNames []string
	// 20 ms for 2 s: the burst grows about 50 MB/s, so the last line before a
	// kill is within about 1 MB of it.
	BurstInterval time.Duration
	BurstWindow   time.Duration
	// The host events that end a trace: the tunnel stops, so the process may
	// end at any time with nothing wrong.
	StopEventNames []string
}

func defaultStartupTraceSettings() *startupTraceSettings {
	return &startupTraceSettings{
		GlogFlushWindow:         30 * time.Second,
		GlogFlushInterval:       1 * time.Second,
		StartEventNames:         []string{"start-requested"},
		Window:                  5 * time.Second,
		Interval:                50 * time.Millisecond,
		MaxLineCount:            320,
		MaxTraceCount:           4,
		CensusMarginByteCount:   4 * 1024 * 1024,
		CensusMaxGoroutineCount: 2048,
		CensusMaxGroupCount:     24,
		CensusNameMaxLength:     96,
		CensusLineMaxByteCount:  800,
		FileMaxByteCount:        1024 * 1024,
		FileTailByteCount:       8 * 1024,
		MarkEventNames: []string{
			"initialized",
			"start-requested",
			"device-created",
			"tunnel-started",
			"tunnel-stopping",
			"tunnel-stopped",
			"deinit",
		},
		BurstEventNames: []string{"tunnel-started"},
		BurstInterval:   20 * time.Millisecond,
		BurstWindow:     2 * time.Second,
		StopEventNames:  []string{"tunnel-stopping", "tunnel-stopped", "deinit"},
	}
}

// When this process started, as near as the sdk sees it: its package
// initialization. The startup glog flush's window starts here.
var startupTraceProcessStart = time.Now()

// The host's side of the trace (SetExtensionStartupTraceHost): its footprint
// and its own log. Either may be nil.
type startupTraceHost struct {
	footprint func() int64
	log       func(line string)
}

// One sample of a trace. A count the trace could not read is -1.
type startupTraceSample struct {
	goTotalByteCount    int64
	heapObjectByteCount int64
	stackByteCount      int64
	goroutineCount      int64
	goLimitByteCount    int64
	gcCycleCount        int64
	physByteCount       int64
	// what Go's total holds beside its objects and stacks: free heap pages
	// not yet returned, the unused parts of the heap's spans, the spans' and
	// the processors' structures, the collector's and the other metadata, and
	// the rest with the profiling buckets
	heapFreeByteCount   int64
	heapUnusedByteCount int64
	mspanByteCount      int64
	mcacheByteCount     int64
	gcMetaByteCount     int64
	otherByteCount      int64
	// the objects the last collection kept, the heap size the next one ends
	// at, and all that was allocated (cumulative)
	heapLiveByteCount  int64
	heapGoalByteCount  int64
	allocatedByteCount int64
	// the stack a new goroutine starts with: the runtime's minimum (4 KiB on
	// ios) in a library linked with adaptivestackstart=0
	stackStartByteCount int64
	// the threads the runtime owns, and all its Ms, with those it keeps for
	// the host's threads that call into Go. A thread's stack is the system's
	// and outside Go's total.
	threadCount int64
	mCount      int64
	device      startupTraceDeviceSample
}

// The device's part of a sample (DeviceLocal.startupTraceDeviceSample). known
// is false before a device. Counts are now, but those named cumulative.
type startupTraceDeviceSample struct {
	known bool
	// the ledgers: their total, as DeviceLocal.MemoryUsed sums it, and its
	// parts. A dial holds 400 KiB (h1) or 448 KiB (h3) of the dial ledger
	// from its start to its end, which API requests and their response bodies
	// share.
	ledgerByteCount int64
	dnsByteCount    int64
	rootByteCount   int64
	dialByteCount   int64
	// the window multi client's flows' ledger, beside the root
	flowsByteCount   int64
	carrierByteCount int64
	// the carriers the device holds slots for, from their build, and of them
	// the h1 connections live and the h1 claims waiting for room
	carrierCount   int64
	h1LiveCount    int64
	h1PendingCount int64
	// the window's exits, its flows, and the flows it opened (cumulative, for
	// the window's life)
	exitCount       int64
	flowCount       int64
	flowOpenedCount int64
	// the DNS questions the tunnel's resolver has admitted and not answered,
	// and its DoH requests in flight
	dnsQuestionCount int64
	dnsDohCount      int64
	// the app's rpc connections open, and accepted (cumulative, for the
	// device's life)
	appRpcCount         int64
	appRpcAcceptedCount int64
	brake               string
	// the measured memory backstop (memory_backstop.go): the new flows and
	// DNS questions it dropped, and the dials and API requests that waited
	// their turn over its line (cumulative, for the device's life)
	backstopRefusedCount int64
	backstopWaitedCount  int64
}

// What one step of a trace asks of its run.
type startupTraceStep struct {
	line string
	// the census's reason, "" for none
	census string
	done   bool
}

// One trace: its start and what it has written. Its run's own.
type startupTrace struct {
	settings *startupTraceSettings
	// the trace's number in its process, from 1
	sequence int
	trigger  string
	start    time.Time
	// when the trace ends, and until when it samples every BurstInterval;
	// noteBurst moves both
	end      time.Time
	burstEnd time.Time
	// the previous process ended while running within its first seconds
	// (memoryReportPrevious.QuickDeath)
	repeatStart bool

	lineCount       int
	censusTaken     bool
	baselineKnown   bool
	baselineGoTotal int64
	// closed when the run ends
	done chan struct{}
}

// A burst event came at burstTime.
func (self *startupTrace) noteBurst(burstTime time.Time) {
	self.burstEnd = burstTime.Add(self.settings.BurstWindow)
	if end := burstTime.Add(self.settings.Window); self.end.Before(end) {
		self.end = end
	}
}

// The time from a sample at now to the next.
func (self *startupTrace) interval(now time.Time) time.Duration {
	if 0 < self.settings.BurstInterval && now.Before(self.burstEnd) {
		return self.settings.BurstInterval
	}
	return self.settings.Interval
}

// One sample at now, with the host event that came since the last, "" for
// none. Writes a line while the trace is in its window and under its bound,
// and asks for the census once.
func (self *startupTrace) step(now time.Time, sample *startupTraceSample, hostEvent string) startupTraceStep {
	elapsed := now.Sub(self.start)
	if !now.Before(self.end) || self.settings.MaxLineCount <= self.lineCount {
		step := startupTraceStep{done: true}
		if self.repeatStart && !self.censusTaken {
			// a repeat start's census is unconditional: the window ends
			// without one, so it is taken now
			self.censusTaken = true
			step.census = "repeat-trace-end"
		}
		return step
	}
	if !self.baselineKnown {
		self.baselineKnown = true
		self.baselineGoTotal = sample.goTotalByteCount
	}
	self.lineCount += 1
	step := startupTraceStep{
		line: startupTraceLine(self.sequence, self.lineCount, elapsed, self.trigger, hostEvent, sample),
	}
	if !self.censusTaken {
		margin := self.settings.CensusMarginByteCount
		switch {
		case 0 < sample.goLimitByteCount && sample.goLimitByteCount < math.MaxInt64/2 && sample.goLimitByteCount-margin <= sample.goTotalByteCount:
			step.census = "go-line"
		case self.repeatStart && self.baselineGoTotal+margin <= sample.goTotalByteCount:
			step.census = "repeat-growth"
		}
		if step.census != "" {
			self.censusTaken = true
		}
	}
	return step
}

// The [memory] line of one sample of a trace.
func startupTraceLine(traceSequence int, sequence int, elapsed time.Duration, trigger string, hostEvent string, sample *startupTraceSample) string {
	var builder strings.Builder
	builder.Grow(startupTraceLineGrowByteCount)
	fmt.Fprintf(
		&builder,
		"[memory] event=startup-trace trace=%d n=%d t_ms=%d trigger=%s",
		traceSequence,
		sequence,
		elapsed.Milliseconds(),
		trigger,
	)
	writeStartupTraceSample(&builder, sample)
	if hostEvent != "" {
		fmt.Fprintf(&builder, " host_event=%s", hostEvent)
	}
	return builder.String()
}

// The [memory] line of a host event, elapsed after the process's start.
func startupMarkLine(hostEvent string, elapsed time.Duration, sample *startupTraceSample) string {
	var builder strings.Builder
	builder.Grow(startupTraceLineGrowByteCount)
	fmt.Fprintf(&builder, "[memory] event=startup-mark host_event=%s process_ms=%d", hostEvent, elapsed.Milliseconds())
	writeStartupTraceSample(&builder, sample)
	return builder.String()
}

// The [memory] line that ends a trace: after it the process is not in one.
func startupTraceEndLine(traceSequence int, lineCount int, elapsed time.Duration, reason string) string {
	return fmt.Sprintf(
		"[memory] event=startup-trace-end trace=%d lines=%d t_ms=%d reason=%s",
		traceSequence, lineCount, elapsed.Milliseconds(), reason,
	)
}

// Room for a line with every field, so it is built in one allocation.
const startupTraceLineGrowByteCount = 896

// A sample's fields. Sizes in KiB.
func writeStartupTraceSample(builder *strings.Builder, sample *startupTraceSample) {
	device := &sample.device
	stage := "no-device"
	switch {
	case 0 < device.exitCount:
		stage = "exits"
	case 0 < device.carrierCount:
		stage = "carrier"
	case device.known:
		stage = "device"
	}
	fmt.Fprintf(
		builder,
		" stage=%s phys_kib=%d go_total_kib=%d heap_objects_kib=%d heap_free_kib=%d heap_unused_kib=%d stacks_kib=%d goroutines=%d stack_start_kib=%d mspan_kib=%d mcache_kib=%d gc_meta_kib=%d other_kib=%d threads=%d ms=%d heap_live_kib=%d heap_goal_kib=%d allocated_kib=%d gc=%d",
		stage,
		startupTraceKib(sample.physByteCount),
		startupTraceKib(sample.goTotalByteCount),
		startupTraceKib(sample.heapObjectByteCount),
		startupTraceKib(sample.heapFreeByteCount),
		startupTraceKib(sample.heapUnusedByteCount),
		startupTraceKib(sample.stackByteCount),
		sample.goroutineCount,
		startupTraceKib(sample.stackStartByteCount),
		startupTraceKib(sample.mspanByteCount),
		startupTraceKib(sample.mcacheByteCount),
		startupTraceKib(sample.gcMetaByteCount),
		startupTraceKib(sample.otherByteCount),
		sample.threadCount,
		sample.mCount,
		startupTraceKib(sample.heapLiveByteCount),
		startupTraceKib(sample.heapGoalByteCount),
		startupTraceKib(sample.allocatedByteCount),
		sample.gcCycleCount,
	)
	if !device.known {
		builder.WriteString(" device=none")
		return
	}
	fmt.Fprintf(
		builder,
		" ledger_kib=%d dns_kib=%d root_kib=%d dial_kib=%d flows_kib=%d carrier_kib=%d carriers=%d h1_live=%d h1_pending=%d exits=%d flows=%d flows_opened=%d dns_questions=%d dns_doh=%d app_rpc=%d app_rpc_accepted=%d brake=%s backstop_refused=%d backstop_waited=%d",
		startupTraceKib(device.ledgerByteCount),
		startupTraceKib(device.dnsByteCount),
		startupTraceKib(device.rootByteCount),
		startupTraceKib(device.dialByteCount),
		startupTraceKib(device.flowsByteCount),
		startupTraceKib(device.carrierByteCount),
		device.carrierCount,
		device.h1LiveCount,
		device.h1PendingCount,
		device.exitCount,
		device.flowCount,
		device.flowOpenedCount,
		device.dnsQuestionCount,
		device.dnsDohCount,
		device.appRpcCount,
		device.appRpcAcceptedCount,
		device.brake,
		device.backstopRefusedCount,
		device.backstopWaitedCount,
	)
}

// A byte count in KiB, rounded up; -1 stays -1.
func startupTraceKib(byteCount int64) int64 {
	if byteCount < 0 {
		return -1
	}
	return (byteCount + 1023) / 1024
}

// Reads the runtime's part of a sample from runtime/metrics, into an array
// read again each sample: no stop of the world and no allocation. Safe for
// concurrent use: a trace and a mark may read at once.
type startupTraceRuntimeReader struct {
	stateLock sync.Mutex
	samples   [22]metrics.Sample
}

func (self *startupTraceRuntimeReader) read(sample *startupTraceSample) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.samples[0].Name == "" {
		self.samples = [22]metrics.Sample{
			{Name: "/memory/classes/total:bytes"},
			{Name: "/memory/classes/heap/released:bytes"},
			{Name: "/memory/classes/heap/objects:bytes"},
			{Name: "/memory/classes/heap/stacks:bytes"},
			{Name: "/memory/classes/os-stacks:bytes"},
			{Name: "/sched/goroutines:goroutines"},
			{Name: "/gc/gomemlimit:bytes"},
			{Name: "/gc/cycles/total:gc-cycles"},
			{Name: "/memory/classes/heap/free:bytes"},
			{Name: "/memory/classes/heap/unused:bytes"},
			{Name: "/memory/classes/metadata/mspan/inuse:bytes"},
			{Name: "/memory/classes/metadata/mspan/free:bytes"},
			{Name: "/memory/classes/metadata/mcache/inuse:bytes"},
			{Name: "/memory/classes/metadata/mcache/free:bytes"},
			{Name: "/memory/classes/metadata/other:bytes"},
			{Name: "/memory/classes/other:bytes"},
			{Name: "/memory/classes/profiling/buckets:bytes"},
			{Name: "/gc/heap/live:bytes"},
			{Name: "/gc/heap/goal:bytes"},
			{Name: "/gc/heap/allocs:bytes"},
			{Name: "/sched/threads/total:threads"},
			{Name: "/gc/stack/starting-size:bytes"},
		}
	}
	metrics.Read(self.samples[:])
	// the sum of the samples from first to last
	value := func(first int, last int) int64 {
		var sum int64
		for i := first; i <= last; i += 1 {
			sum += mobileMetricInt64(&self.samples[i])
		}
		return sum
	}
	// the total less the heap released, as MemoryStats.TotalRuntimeByteCount
	sample.goTotalByteCount = max(0, value(0, 0)-value(1, 1))
	sample.heapObjectByteCount = value(2, 2)
	sample.stackByteCount = value(3, 4)
	sample.goroutineCount = value(5, 5)
	sample.goLimitByteCount = value(6, 6)
	sample.gcCycleCount = value(7, 7)
	sample.heapFreeByteCount = value(8, 8)
	sample.heapUnusedByteCount = value(9, 9)
	sample.mspanByteCount = value(10, 11)
	sample.mcacheByteCount = value(12, 13)
	sample.gcMetaByteCount = value(14, 14)
	sample.otherByteCount = value(15, 16)
	sample.heapLiveByteCount = value(17, 17)
	sample.heapGoalByteCount = value(18, 18)
	sample.allocatedByteCount = value(19, 19)
	sample.threadCount = value(20, 20)
	sample.stackStartByteCount = value(21, 21)
	// with no records to fill it only counts the runtime's Ms
	mCount, _ := runtime.ThreadCreateProfile(nil)
	sample.mCount = int64(mCount)
}

// The process's traces: which runs, which device they read, and the host's
// side.
type startupTracer struct {
	settings *startupTraceSettings
	now      func() time.Time
	// the interval between samples; tests move their clock instead
	sleep func(time.Duration)
	// glog's file flush
	flushGlog func()
	// the glog line of every line
	logGlog func(line string)
	// the runtime's part of a sample
	readRuntime func(sample *startupTraceSample)
	// the device's part of a sample
	readDevice func(device *DeviceLocal, sample *startupTraceDeviceSample)
	// the census's lines
	census func(reason string, elapsed time.Duration, sample *startupTraceSample) []string

	glogFlush *startupGlogFlush

	host atomic.Pointer[startupTraceHost]

	// the process's trace file
	file *startupTraceFile

	stateLock sync.Mutex
	// the newest device, held weakly: a closed device is never kept
	device     weak.Pointer[DeviceLocal]
	trace      *startupTrace
	traceCount int
	// the next trace is a repeat start's
	repeatStart bool
	// the newest host event since the last sample
	hostEvent string
	// a burst event since the last sample, when it came
	burstTime time.Time
	// a stop event came: the running trace ends
	stopped bool
}

func newStartupTracer(settings *startupTraceSettings) *startupTracer {
	runtimeReader := &startupTraceRuntimeReader{}
	tracer := &startupTracer{
		settings:    settings,
		now:         time.Now,
		sleep:       time.Sleep,
		flushGlog:   glog.Flush,
		logGlog:     func(line string) { glog.Info(line) },
		readRuntime: runtimeReader.read,
		readDevice: func(device *DeviceLocal, sample *startupTraceDeviceSample) {
			device.startupTraceDeviceSample(sample)
		},
	}
	tracer.census = func(reason string, elapsed time.Duration, sample *startupTraceSample) []string {
		return startupTraceCensus(settings, reason, elapsed, sample)
	}
	tracer.file = &startupTraceFile{
		maxByteCount:  settings.FileMaxByteCount,
		tailByteCount: settings.FileTailByteCount,
		dir:           GetLogDir,
		now:           func() time.Time { return tracer.now() },
	}
	tracer.glogFlush = &startupGlogFlush{
		interval: settings.GlogFlushInterval,
		now:      time.Now,
		sleep:    time.Sleep,
		flush:    func() { tracer.flushGlog() },
	}
	return tracer
}

// The process's tracer, made at first use: package initialization allocates
// nothing for it (build init_allocation_budget_test.go).
var processStartupTracerValue atomic.Pointer[startupTracer]

func processStartupTracer() *startupTracer {
	if tracer := processStartupTracerValue.Load(); tracer != nil {
		return tracer
	}
	processStartupTracerValue.CompareAndSwap(nil, newStartupTracer(defaultStartupTraceSettings()))
	return processStartupTracerValue.Load()
}

// Writes line to the trace file first, where a kill cannot take it, then to
// glog and to the host's log.
func (self *startupTracer) emit(line string) {
	self.emitFile(line)
	self.emitLog(line)
}

// Writes line to glog and to the host's log.
func (self *startupTracer) emitLog(line string) {
	self.logGlog(line)
	if host := self.host.Load(); host != nil && host.log != nil {
		host.log(line)
	}
}

// Writes line to the trace file (startup_trace_file.go).
func (self *startupTracer) emitFile(line string) {
	if err := self.file.write(line); err != nil {
		// the error's text names a path
		self.logGlog("[memory]the startup trace file is not written: " + memoryReportErrorText(err))
	}
}

// The host's footprint now, -1 without one.
func (self *startupTracer) footprint() int64 {
	if host := self.host.Load(); host != nil && host.footprint != nil {
		if byteCount := host.footprint(); 0 < byteCount {
			return byteCount
		}
	}
	return -1
}

// Starts the startup glog flush, for the window from the process's start.
// Called when glog has its directory (setLogDirWithRoot).
func (self *startupTracer) startGlogFlush() {
	self.glogFlush.extend(startupTraceProcessStart.Add(self.settings.GlogFlushWindow))
}

// A host event (RecordExtensionMemorySample), on its caller's goroutine: a
// marked event writes its line, a start event starts a trace, a burst event
// starts one or moves the running one into its burst, a stop event ends it,
// and a running trace's next line carries the event's name.
func (self *startupTracer) noteHostEvent(event string) {
	event = memoryReportEventName(event)
	now := self.now()
	burst := slices.Contains(self.settings.BurstEventNames, event)
	running := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.trace == nil {
			return false
		}
		self.hostEvent = event
		if burst {
			self.burstTime = now
		}
		if slices.Contains(self.settings.StopEventNames, event) {
			self.stopped = true
		}
		return true
	}()
	if slices.Contains(self.settings.MarkEventNames, event) {
		var sample startupTraceSample
		self.readSample(&sample)
		self.emitFile(startupMarkLine(event, now.Sub(startupTraceProcessStart), &sample))
	}
	if burst && running {
		self.glogFlush.extend(now.Add(self.settings.Window + self.settings.GlogFlushInterval))
	}
	if burst || slices.Contains(self.settings.StartEventNames, event) {
		self.start(event)
	}
}

// Reads one sample now: the runtime, the host's footprint right after it, and
// the newest device.
func (self *startupTracer) readSample(sample *startupTraceSample) {
	self.readRuntime(sample)
	sample.physByteCount = self.footprint()
	if 0 < sample.physByteCount {
		// the memory report's peaks see the trace's samples
		noteExtensionMemoryReportFootprint(sample.physByteCount)
	}
	device := func() *DeviceLocal {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.device.Value()
	}()
	sample.device = startupTraceDeviceSample{}
	if device != nil {
		self.readDevice(device, &sample.device)
	}
}

// The newest device, which the trace reads. Its creation starts a trace when
// none runs.
func (self *startupTracer) noteDevice(device *DeviceLocal) {
	if device == nil {
		return
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.device = weak.Make(device)
	}()
	self.start("device-created")
}

// The previous process ended while running within its first seconds: writes
// the repeat-start line, flushes glog, and arms the next trace's census
// unconditionally. line describes the previous process.
func (self *startupTracer) noteRepeatStart(line string) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.repeatStart = true
	}()
	self.emit(line)
	self.flushGlog()
}

// Starts a trace for trigger, unless one runs or the process has run its
// traces. Returns the trace started, nil for none.
func (self *startupTracer) start(trigger string) *startupTrace {
	if self.settings.Interval <= 0 || self.settings.Window <= 0 {
		return nil
	}
	now := self.now()
	trace := func() *startupTrace {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.trace != nil || self.settings.MaxTraceCount <= self.traceCount {
			return nil
		}
		self.traceCount += 1
		trace := &startupTrace{
			settings:    self.settings,
			sequence:    self.traceCount,
			trigger:     trigger,
			start:       now,
			end:         now.Add(self.settings.Window),
			repeatStart: self.repeatStart,
			done:        make(chan struct{}),
		}
		if slices.Contains(self.settings.BurstEventNames, trigger) {
			trace.noteBurst(now)
		}
		self.repeatStart = false
		self.hostEvent = ""
		self.burstTime = time.Time{}
		self.stopped = false
		self.trace = trace
		return trace
	}()
	if trace == nil {
		return nil
	}
	// the trace's lines reach the files within a flush interval, through
	// its window
	self.glogFlush.extend(now.Add(self.settings.Window + self.settings.GlogFlushInterval))
	go connect.HandleError(func() {
		self.run(trace)
	})
	return trace
}

// Samples the trace until it is done. Its end line is the last it writes to
// the trace file: a process whose file has none ended inside the trace.
func (self *startupTracer) run(trace *startupTrace) {
	defer func() {
		self.stateLock.Lock()
		if self.trace == trace {
			self.trace = nil
		}
		self.stateLock.Unlock()
		close(trace.done)
	}()
	// the census's flush, which syncs glog's files to the disk
	var flushes sync.WaitGroup
	defer flushes.Wait()
	var sample startupTraceSample
	for {
		now := self.now()
		hostEvent, burstTime, stopped := func() (string, time.Time, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			hostEvent, burstTime := self.hostEvent, self.burstTime
			self.hostEvent = ""
			self.burstTime = time.Time{}
			return hostEvent, burstTime, self.stopped
		}()
		if !burstTime.IsZero() {
			trace.noteBurst(burstTime)
		}
		if stopped {
			self.emitFile(startupTraceEndLine(trace.sequence, trace.lineCount, now.Sub(trace.start), "stop"))
			return
		}
		self.readSample(&sample)

		step := trace.step(now, &sample, hostEvent)
		if step.line != "" {
			self.emit(step.line)
		}
		if step.census != "" {
			for i, line := range self.census(step.census, now.Sub(trace.start), &sample) {
				if i == 0 {
					// the totals; the groups after it are function names
					self.emitFile(line)
				}
				self.emitLog(line)
			}
			// the census's groups are what a process killed next would lose.
			// Not waited for: the disk may take longer than a sample, and the
			// census comes as the burst does
			flushes.Add(1)
			go connect.HandleError(func() {
				defer flushes.Done()
				self.flushGlog()
			})
		}
		if step.done {
			self.emitFile(startupTraceEndLine(trace.sequence, trace.lineCount, now.Sub(trace.start), "window"))
			return
		}
		self.sleep(trace.interval(now))
	}
}

// The startup glog flush: glog flushed every interval until a deadline,
// which a trace extends. One goroutine at most, and none past the deadline.
type startupGlogFlush struct {
	// non-positive flushes nothing
	interval time.Duration
	now      func() time.Time
	sleep    func(time.Duration)
	flush    func()

	stateLock sync.Mutex
	deadline  time.Time
	running   bool
	// the flushes this process
	flushCount int64
}

// Flushes every interval until deadline, or a later deadline already set.
func (self *startupGlogFlush) extend(deadline time.Time) {
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.deadline.Before(deadline) {
			self.deadline = deadline
		}
		if self.interval <= 0 || self.running || !self.now().Before(self.deadline) {
			return false
		}
		self.running = true
		return true
	}()
	if !start {
		return
	}
	go connect.HandleError(self.run, func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.running = false
	})
}

func (self *startupGlogFlush) run() {
	for {
		self.sleep(self.interval)
		self.flush()
		done := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.flushCount += 1
			if self.now().Before(self.deadline) {
				return false
			}
			self.running = false
			return true
		}()
		if done {
			return
		}
	}
}

// The census: the goroutines grouped by the function each started in, and the
// runtime's memory classes, as at most a few lines.
//
// runtime.GoroutineProfile (package runtime; the extension links no
// runtime/pprof) records every goroutine's stack at one stop of the world, at
// most 256 bytes each here. A runtime.Stack text of every goroutine costs
// several times that, and a bounded one keeps the oldest goroutines, as it
// writes them oldest first: a burst's new goroutines would be the ones cut.
// A goroutine's group is its outermost frame, the function its go statement
// started, past runtime.goexit and connect.HandleError: a closure's name and a
// go statement's wrapper (gowrap) name the function that holds the go
// statement. A stack deeper than the 32 frames
// recorded groups by its 32nd frame, marked "deep:".
func startupTraceCensus(settings *startupTraceSettings, reason string, elapsed time.Duration, sample *startupTraceSample) []string {
	classes := startupTraceMemoryClasses()
	lineByteCount := int64(-1)
	if 0 < sample.goLimitByteCount && sample.goLimitByteCount < math.MaxInt64/2 {
		lineByteCount = sample.goLimitByteCount - settings.CensusMarginByteCount
	}
	header := fmt.Sprintf(
		"[memory] event=startup-census reason=%s t_ms=%d go_total_kib=%d go_limit_kib=%d line_kib=%d phys_kib=%d goroutines=%d %s",
		reason,
		elapsed.Milliseconds(),
		startupTraceKib(sample.goTotalByteCount),
		startupTraceKib(sample.goLimitByteCount),
		startupTraceKib(lineByteCount),
		startupTraceKib(sample.physByteCount),
		sample.goroutineCount,
		classes,
	)
	groupCounts, goroutineCount, complete := startupTraceGoroutineGroups(settings)
	if !complete {
		return []string{
			header,
			fmt.Sprintf("[memory] event=startup-census-groups part=1/1 not_read=%d max=%d", goroutineCount, settings.CensusMaxGoroutineCount),
		}
	}
	return append([]string{header}, startupTraceGroupLines(settings, groupCounts, goroutineCount)...)
}

// The runtime's memory classes now, in KiB, as one line's fields.
func startupTraceMemoryClasses() string {
	samples := [...]metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
		{Name: "/memory/classes/heap/stacks:bytes"},
		{Name: "/memory/classes/os-stacks:bytes"},
		{Name: "/memory/classes/metadata/mspan/inuse:bytes"},
		{Name: "/memory/classes/metadata/mspan/free:bytes"},
		{Name: "/memory/classes/metadata/mcache/inuse:bytes"},
		{Name: "/memory/classes/metadata/mcache/free:bytes"},
		{Name: "/memory/classes/metadata/other:bytes"},
		{Name: "/memory/classes/profiling/buckets:bytes"},
		{Name: "/memory/classes/other:bytes"},
		{Name: "/memory/classes/total:bytes"},
	}
	names := [...]string{
		"heap_objects",
		"heap_unused",
		"heap_free",
		"heap_released",
		"stacks",
		"os_stacks",
		"mspan_inuse",
		"mspan_free",
		"mcache_inuse",
		"mcache_free",
		"metadata_other",
		"profiling",
		"other",
		"total",
	}
	metrics.Read(samples[:])
	var builder strings.Builder
	for i := range samples {
		if 0 < i {
			builder.WriteByte(' ')
		}
		fmt.Fprintf(&builder, "%s_kib=%d", names[i], startupTraceKib(mobileMetricInt64(&samples[i])))
	}
	return builder.String()
}

// The goroutines' counts by the function each started in, and how many there
// were. complete is false when there were more than the census reads.
func startupTraceGoroutineGroups(settings *startupTraceSettings) (groupCounts map[string]int, goroutineCount int, complete bool) {
	goroutineCount = runtime.NumGoroutine()
	for range 2 {
		if settings.CensusMaxGoroutineCount < goroutineCount {
			return nil, goroutineCount, false
		}
		// room for the goroutines started since the count
		records := make([]runtime.StackRecord, min(settings.CensusMaxGoroutineCount, goroutineCount+goroutineCount/8+16))
		n, ok := runtime.GoroutineProfile(records)
		if !ok {
			goroutineCount = n
			continue
		}
		groupCounts = map[string]int{}
		for i := range records[:n] {
			groupCounts[startupTraceGoroutineGroup(settings, records[i].Stack())]++
		}
		return groupCounts, n, true
	}
	return nil, goroutineCount, false
}

// The group of one goroutine's stack: its outermost frame's function, past
// the frames every goroutine of a kind shares (startupTraceWrapperFunction).
func startupTraceGoroutineGroup(settings *startupTraceSettings, pcs []uintptr) string {
	name := ""
	frames := runtime.CallersFrames(pcs)
	for {
		// innermost first: the last kept is the outermost
		frame, more := frames.Next()
		if frame.Function != "" && !startupTraceWrapperFunction(frame.Function) {
			name = frame.Function
		}
		if !more {
			break
		}
	}
	if name == "" {
		name = "unknown"
	}
	name = startupTraceFunctionName(name, settings.CensusNameMaxLength)
	if len(pcs) == len(runtime.StackRecord{}.Stack0) {
		// recorded to its bound: the outermost frames are not in it
		name = "deep:" + name
	}
	return name
}

// A frame at the start of goroutines of every kind: runtime.goexit, under
// every goroutine, and connect.HandleError and its generic forms, which most
// go statements of the sdk and connect start (go connect.HandleError(func()
// {...})). The frame inside one names the go statement's function.
func startupTraceWrapperFunction(function string) bool {
	if function == "runtime.goexit" {
		return true
	}
	rest, ok := strings.CutPrefix(function, "github.com/urnetwork/connect.HandleError")
	return ok && (rest == "" || rest == "1" || rest == "2" || strings.HasPrefix(rest, "1[") || strings.HasPrefix(rest, "2["))
}

// A Go function name as a census writes it: without the urnetwork module
// path, and cut to maxLength.
func startupTraceFunctionName(name string, maxLength int) string {
	name = strings.TrimPrefix(name, "github.com/urnetwork/")
	if 0 < maxLength && maxLength < len(name) {
		name = name[:maxLength]
	}
	return name
}

// The groups as lines, the largest first, each at most CensusLineMaxByteCount
// bytes; groups past CensusMaxGroupCount count as one "other".
func startupTraceGroupLines(settings *startupTraceSettings, groupCounts map[string]int, goroutineCount int) []string {
	type group struct {
		name  string
		count int
	}
	groups := make([]group, 0, len(groupCounts))
	for name, count := range groupCounts {
		groups = append(groups, group{name: name, count: count})
	}
	slices.SortFunc(groups, func(a group, b group) int {
		if a.count != b.count {
			return b.count - a.count
		}
		return strings.Compare(a.name, b.name)
	})
	otherCount := 0
	if 0 <= settings.CensusMaxGroupCount && settings.CensusMaxGroupCount < len(groups) {
		for _, group := range groups[settings.CensusMaxGroupCount:] {
			otherCount += group.count
		}
		groups = groups[:settings.CensusMaxGroupCount]
	}
	fields := make([]string, 0, len(groups)+1)
	for _, group := range groups {
		fields = append(fields, fmt.Sprintf("%s=%d", group.name, group.count))
	}
	if 0 < otherCount {
		fields = append(fields, fmt.Sprintf("other=%d", otherCount))
	}

	// the fields packed into lines under the line bound
	prefix := fmt.Sprintf("[memory] event=startup-census-groups goroutines=%d groups=%d", goroutineCount, len(groupCounts))
	var parts [][]string
	var part []string
	partByteCount := 0
	for _, field := range fields {
		if 0 < len(part) && settings.CensusLineMaxByteCount < len(prefix)+len(" part=99/99")+partByteCount+1+len(field) {
			parts = append(parts, part)
			part = nil
			partByteCount = 0
		}
		part = append(part, field)
		partByteCount += 1 + len(field)
	}
	if 0 < len(part) || len(parts) == 0 {
		parts = append(parts, part)
	}
	lines := make([]string, 0, len(parts))
	for i, part := range parts {
		line := fmt.Sprintf("%s part=%d/%d", prefix, i+1, len(parts))
		if 0 < len(part) {
			line += " " + strings.Join(part, " ")
		}
		lines = append(lines, line)
	}
	return lines
}

// The hooks the host's events, the devices and the log setup call.

func noteStartupTraceHostEvent(event string) {
	processStartupTracer().noteHostEvent(event)
}

func noteStartupTraceDevice(device *DeviceLocal) {
	processStartupTracer().noteDevice(device)
}

func startStartupGlogFlush() {
	processStartupTracer().startGlogFlush()
}
