package sdk

// Logging in the packet tunnel: a line through the device's logger (connect's
// glog logger) formats into a buffer of glog's pool and writes it to the log
// file and to stderr, which the iOS process sends to its own log. The caller
// boxes the line's arguments. Nothing charges a line, and the pool keeps one
// buffer, as long as the longest line it formatted (up to glog's 15,000-byte
// cut), for each line that was formatting at once, until two collections
// pass.

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Lines as the tunnel logs them, each written 2,000 times in a fresh process:
// the bytes a line allocates, the call site's boxing included, stay under its
// ceiling: the list of its arguments, and little more since glog keeps its call
// sites. A verbose line behind its Enabled
// guard (CODESTYLE.md, Logging) allocates nothing while its level is off.
func TestMemoryBoundScratchDeviceLogLineIos(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	log := connect.DefaultLogger()
	stats := GetMemoryStats()
	memoryLine := extensionMemoryLine("periodic", stats, 34*1024*1024, 30*1024*1024, 40*1024*1024, 6, "")
	dialErr := fmt.Errorf("dial tcp 192.0.2.1:443: connect: connection refused")
	lines := []struct {
		name              string
		line              func()
		measuredByteCount float64
	}{
		{name: "rpc notification", measuredByteCount: 16, line: func() { log.Infof("[rpc]%s", "DeviceRemoteRpc.WindowStatusChanged") }},
		{name: "dial error", measuredByteCount: 48, line: func() { log.Infof("[t]%s dial %s err = %s", "h3", "192.0.2.1:443", dialErr) }},
		{name: "memory sample", measuredByteCount: 32, line: func() { log.Infof("%s", memoryLine) }},
		{name: "guarded verbose", measuredByteCount: 0, line: func() {
			if log.V(2).Enabled() {
				log.Infof("[t]%s dial %s err = %s", "h3", "192.0.2.1:443", dialErr)
			}
		}},
	}
	const count = 2000
	for _, c := range lines {
		c.line()
		byteCount, objectCount := scratchDeviceAllocationsPerCall(count, c.line)
		t.Logf("%s: %.0f bytes and %.1f objects a line", c.name, byteCount, objectCount)
		judgeScratchDeviceCeiling(t, "a "+c.name+" line", byteCount, c.measuredByteCount)
	}
}

// A value whose formatting waits at a barrier: entered says a line holds its
// buffer, release lets every line finish, and the text is the line's length.
type scratchDeviceLogBarrierValue struct {
	entered *sync.WaitGroup
	release chan struct{}
	text    string
}

func (self *scratchDeviceLogBarrierValue) String() string {
	self.entered.Done()
	<-self.release
	return self.text
}

// 64 lines of the longest glog keeps (15,000 bytes, a stack dump's) logged at
// once, each held at a barrier inside its formatting: what they hold in
// flight, and what the formatting pools keep of them after one collection,
// stay under their ceilings, inside the 2 MiB an owner no ledger charges may
// hold on iOS (memoryBoundIosUnledgeredByteCount). glog keeps at
// most 8 buffers of at most 4 KiB (glog internal/logsink bufferPool); what
// stays is fmt's printer pool, which keeps a printer's buffer up to 64 KiB
// for each line formatting at once, here all 64, since the barrier is in a
// line's formatting.
func TestMemoryBoundScratchDeviceLogConcurrentLinesIos(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	log := connect.DefaultLogger()
	const lineCount = 64
	const lineByteCount = 15000
	text := strings.Repeat("x", lineByteCount)

	// warm the pool with one line, so a line's own first buffer is not counted
	log.Infof("%s", text)
	before := scratchDeviceSettledRuntime()

	var entered sync.WaitGroup
	entered.Add(lineCount)
	release := make(chan struct{})
	var logged sync.WaitGroup
	logged.Add(lineCount)
	for range lineCount {
		go func() {
			defer logged.Done()
			log.Infof("[stack]%s", &scratchDeviceLogBarrierValue{entered: &entered, release: release, text: text})
		}()
	}
	entered.Wait()
	runtime.GC()
	inFlight := scratchDeviceReadRuntime()
	close(release)
	logged.Wait()
	// one collection moves the pool to its victim cache, which still holds it
	runtime.GC()
	pooled := scratchDeviceReadRuntime()
	runtime.GC()
	runtime.GC()
	after := scratchDeviceReadRuntime()

	inFlightByteCount := int64(inFlight.heapLiveByteCount) - int64(before.heapLiveByteCount)
	pooledByteCount := int64(pooled.heapLiveByteCount) - int64(before.heapLiveByteCount)
	t.Logf("%d lines of %d bytes at once: %d heap bytes in flight (%d a line), %d kept by the pool after one collection (%d a line), %d after three",
		lineCount, lineByteCount, inFlightByteCount, inFlightByteCount/lineCount, pooledByteCount, pooledByteCount/lineCount,
		int64(after.heapLiveByteCount)-int64(before.heapLiveByteCount))
	judgeScratchDeviceCeiling(t, fmt.Sprintf("%d lines in flight", lineCount), float64(inFlightByteCount), 81192)
	judgeScratchDeviceCeiling(t, fmt.Sprintf("what the pool keeps after %d lines at once", lineCount), float64(pooledByteCount), 1102824)
}
