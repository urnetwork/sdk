package sdk

// Tests of the log lines of what the device drops while the process is over
// its memory backstop's line (device_local_flow_drop_log.go), and of the
// memory report's fields of the same drops: one pair of lines an episode, at
// most so many an hour, nothing allocated by a drop, and both wired into the
// device.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Keeps the lines of the drops, and signals each.
type flowDropLogTestLogger struct {
	connect.Logger
	stateLock sync.Mutex
	lines     []string
	written   chan struct{}
}

func newFlowDropLogTestLogger() *flowDropLogTestLogger {
	return &flowDropLogTestLogger{Logger: connect.NewNoopLogger(), written: make(chan struct{}, 1024)}
}

func (self *flowDropLogTestLogger) Infof(format string, args ...any) {
	if !strings.HasPrefix(format, "[memory]new flows ") {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.lines = append(self.lines, strings.TrimPrefix(strings.TrimSuffix(fmt.Sprintf(format, args...), "\n"), "[memory]new flows "))
	self.written <- struct{}{}
}

// The lines so far, and forgets them.
func (self *flowDropLogTestLogger) take() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	lines := self.lines
	self.lines = nil
	return lines
}

// A limiter as newMemoryBackstopTestLimiter's, with the lines of its drops.
type flowDropLogTestFixture struct {
	t         *testing.T
	limiter   *flowOpenerLimiter
	reading   *atomic.Int64
	line      int64
	log       *flowDropLogTestLogger
	flowIndex int
}

func newFlowDropLogTestFixture(t *testing.T) *flowDropLogTestFixture {
	t.Helper()
	limiter, reading, line := newMemoryBackstopTestLimiter(t)
	log := newFlowDropLogTestLogger()
	limiter.setDropLog(newFlowDropLog(defaultFlowDropLogSettings(), limiter.backstop, log))
	return &flowDropLogTestFixture{t: t, limiter: limiter, reading: reading, line: int64(line), log: log}
}

// The openers of count new flows and DNS questions in one batch, with the
// process at reading; returns how many were admitted.
func (self *flowDropLogTestFixture) open(count int, reading int64) int {
	self.t.Helper()
	self.reading.Store(reading)
	kinds := []flowOpenerTestKind{flowOpenerTestDnsQuestion, flowOpenerTestTcpSyn, flowOpenerTestQuicInitial}
	packets := [][]byte{}
	for range count {
		self.flowIndex += 1
		packet := flowOpenerTestPacket(self.t, kinds[self.flowIndex%len(kinds)], self.flowIndex, uint16(self.flowIndex))
		packets = append(packets, connect.MessagePoolCopy(packet))
	}
	admitted := self.limiter.admitOwnedPacketBatch(packets, true)
	for _, packet := range admitted {
		connect.MessagePoolReturn(packet)
	}
	return len(admitted)
}

func (self *flowDropLogTestFixture) check(when string, want ...string) {
	self.t.Helper()
	synctest.Wait()
	if lines := self.log.take(); !slices.Equal(lines, want) {
		self.t.Fatalf("%s: the lines are\n%s\nwant\n%s", when, strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// One line when the device begins to drop new flows and DNS questions and one
// when it has stopped, with the reading, the line, the drops and how long:
// none under the line, and one pair for drops that come seconds apart.
func TestFlowDropLogWritesOneLineAtTheBeginningAndOneAtTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newFlowDropLogTestFixture(t)
		line := fixture.line
		if admitted := fixture.open(3, line); admitted != 3 {
			t.Fatalf("under the line %d of 3 openers were admitted", admitted)
		}
		fixture.check("under the line")

		if admitted := fixture.open(5, line+1000); admitted != 0 {
			t.Fatalf("over the line %d openers were admitted", admitted)
		}
		fixture.check("at the first drops",
			fmt.Sprintf("dropped heap_and_stack_bytes=%d line_bytes=%d unlogged_episodes=0 unlogged_drops=0", line+1000, line))

		// the apps try again, higher over the line, under it, and over it
		time.Sleep(4 * time.Second)
		fixture.open(2, line+5000)
		time.Sleep(4 * time.Second)
		if admitted := fixture.open(1, line-1); admitted != 1 {
			t.Fatal("under the line an opener was dropped")
		}
		time.Sleep(time.Second)
		fixture.open(1, line+10)
		fixture.reading.Store(line - 1)
		time.Sleep(10*time.Second - time.Nanosecond)
		fixture.check("before the drops have stopped for 10 s")
		time.Sleep(time.Nanosecond)
		fixture.check("once the drops have stopped for 10 s",
			fmt.Sprintf("admitted again drops=8 duration_ms=9000 highest_heap_and_stack_bytes=%d line_bytes=%d", line+5000, line))

		time.Sleep(time.Hour)
		fixture.check("an hour later")
	})
}

// A device at the edge of its line for hours writes six pairs an hour, and the
// next pair says how many episodes were left out, and their drops.
func TestFlowDropLogIsBoundedAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newFlowDropLogTestFixture(t)
		line := fixture.line
		episode := func(drops int) {
			fixture.open(drops, line+1)
			fixture.reading.Store(line)
			time.Sleep(time.Minute)
		}
		pair := func(drops int, unloggedEpisodes int, unloggedDrops int) []string {
			return []string{
				fmt.Sprintf("dropped heap_and_stack_bytes=%d line_bytes=%d unlogged_episodes=%d unlogged_drops=%d", line+1, line, unloggedEpisodes, unloggedDrops),
				fmt.Sprintf("admitted again drops=%d duration_ms=0 highest_heap_and_stack_bytes=%d line_bytes=%d", drops, line+1, line),
			}
		}
		for i := range 6 {
			episode(1 + i)
			fixture.check(fmt.Sprintf("episode %d", 1+i), pair(1+i, 0, 0)...)
		}
		for range 54 {
			episode(3)
		}
		fixture.check("the rest of the hour")
		episode(2)
		fixture.check("the next hour", pair(2, 54, 3*54)...)
		if dropped := fixture.limiter.backstopDropped(); dropped != 21+3*54+2 {
			t.Errorf("%d drops counted, want %d", dropped, 21+3*54+2)
		}
	})
}

// A device that closes while it drops writes the end, and nothing after it.
func TestFlowDropLogEndsWithTheDevice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newFlowDropLogTestFixture(t)
		line := fixture.line
		fixture.open(4, line+1)
		time.Sleep(time.Second)
		fixture.open(1, line+1)
		synctest.Wait()
		fixture.log.take()
		fixture.limiter.close()
		fixture.check("at the close",
			fmt.Sprintf("admitted again drops=5 duration_ms=1000 highest_heap_and_stack_bytes=%d line_bytes=%d", line+1, line))
		fixture.open(1, line+1)
		fixture.limiter.close()
		time.Sleep(time.Hour)
		fixture.check("after the close")
	})
}

// A drop past the first allocates nothing: it comes when memory is short.
func TestFlowDropLogAllocatesNothingForADrop(t *testing.T) {
	fixture := newFlowDropLogTestFixture(t)
	fixture.open(1, fixture.line+1)
	// the begin line is out, and the timer waits for the drops to stop
	<-fixture.log.written
	dropLog := fixture.limiter.dropLog
	defer dropLog.close()
	if allocations := testing.AllocsPerRun(1000, func() {
		dropLog.dropped(time.Now())
	}); allocations != 0 {
		t.Errorf("a drop allocates %v times", allocations)
	}
}

// The iOS device over its line: the drops reach its log and its memory
// report, whose summary names the line, the highest reading and the drops.
func TestDeviceLocalDropsOverTheMemoryBackstopReachTheLogAndTheReport(t *testing.T) {
	reading := &atomic.Int64{}
	log := newFlowDropLogTestLogger()
	device := poolRetainedTestStillDevice(t, func(settings *DeviceLocalSettings) {
		// no brake samples it: only the test's packets ask the backstop
		settings.memoryBrake = nil
		settings.testingMemoryBackstopMeasure = func() ByteCount { return ByteCount(reading.Load()) }
		settings.memoryBackstop.MeasureInterval = 0
		settings.DisableLogging = false
		settings.ClientSettings.Log = log
	})
	line := int64(device.transferMemory.memoryBackstop().LineByteCount())
	reading.Store(line + 3*1024*1024)
	for i := range 7 {
		if flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, i, uint16(i))) != 0 {
			t.Fatal("over the line a DNS question was admitted")
		}
	}
	select {
	case <-log.written:
	case <-time.After(30 * time.Second):
		t.Fatal("the device wrote no line of its drops")
	}
	device.flowOpenerLimiter.close()
	want := []string{
		fmt.Sprintf("dropped heap_and_stack_bytes=%d line_bytes=%d unlogged_episodes=0 unlogged_drops=0", line+3*1024*1024, line),
		"admitted again drops=7 ",
	}
	if lines := log.take(); len(lines) != 2 || lines[0] != want[0] || !strings.HasPrefix(lines[1], want[1]) {
		t.Errorf("the device's lines are %q, want %q", lines, want)
	}

	view := device.memoryReportView()
	encoded, err := json.Marshal(view.Ledger)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int64{
		"backstop_line_bytes": line, "backstop_highest_bytes": line + 3*1024*1024, "backstop_drops": 7,
	} {
		if value, ok := fields[name].(float64); !ok || int64(value) != want {
			t.Errorf("the report's %s is %v, want %d", name, fields[name], want)
		}
	}
	report := &memoryReport{Ledger: view.Ledger}
	if summary := report.summary(defaultMemoryReportSettings()); !strings.Contains(summary,
		"heap objects and stacks: highest reading 28.0 MiB of a 25.0 MiB line, 7 new flows and dns questions dropped over it") {
		t.Errorf("the summary does not name the drops:\n%s", summary)
	}
}
