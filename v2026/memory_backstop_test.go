package sdk

// Tests of the device's measured memory backstop (memory_backstop.go): its
// line from the device's budget, its drop of new flows and DNS questions at
// the packet entry over the line and nothing under it, the constructor's
// wiring into every owner that asks it, and no refusal in a steady iOS
// workload.

import (
	"context"
	"fmt"
	"math"
	"net"
	"runtime"
	"runtime/debug"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The line is the soft limit less the runtime reserve's part that is not
// goroutine stacks: 25 MiB at the iOS packet tunnel's 32/32, at its soft limit
// on a device without a reserve, from the process's soft limit when the
// device names none, and none without a soft limit.
func TestDeviceMemoryBackstopLineIsTheSoftLimitLessTheReservesOtherPart(t *testing.T) {
	ios := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(iosPacketTunnelMemoryTargetByteCount, "ios")
	android := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(64*1024*1024, "android")
	hosted := DefaultLowMemoryDeviceLocalSettings()
	disabled := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(iosPacketTunnelMemoryTargetByteCount, "ios")
	disabled.memoryBackstop.Disabled = true
	cases := []struct {
		name             string
		settings         *DeviceLocalSettings
		processSoftLimit ByteCount
		line             ByteCount
	}{
		{name: "ios 32/32", settings: ios, processSoftLimit: math.MaxInt64, line: 25 * 1024 * 1024},
		{name: "android, the process's limit", settings: android, processSoftLimit: 96 * 1024 * 1024, line: 96 * 1024 * 1024},
		{name: "hosted, the proxy's limit", settings: hosted, processSoftLimit: 6500 * 1024 * 1024, line: 6500 * 1024 * 1024},
		{name: "no soft limit", settings: android, processSoftLimit: math.MaxInt64, line: 0},
		{name: "off", settings: disabled, processSoftLimit: 32 * 1024 * 1024, line: 0},
	}
	for _, c := range cases {
		if line := memoryBackstopLineByteCount(c.settings, c.processSoftLimit); line != c.line {
			t.Errorf("%s: a line of %d, want %d", c.name, line, c.line)
		}
	}
}

// A limiter of the iOS settings with a backstop whose reading the test sets.
func newMemoryBackstopTestLimiter(t *testing.T) (*flowOpenerLimiter, *atomic.Int64, ByteCount) {
	t.Helper()
	settings := defaultDeviceLocalSettingsForPlatformPolicy("ios", false)
	reading := &atomic.Int64{}
	settings.testingMemoryBackstopMeasure = func() ByteCount {
		return ByteCount(reading.Load())
	}
	settings.memoryBackstop.MeasureInterval = 0
	backstop := newDeviceMemoryBackstop(settings)
	if backstop == nil {
		t.Fatal("the iOS settings built no backstop")
	}
	limiter := newFlowOpenerLimiter(settings.flowOpenerRate, settings.MemoryTargetByteCount)
	limiter.setMemoryBackstop(backstop)
	return limiter, reading, backstop.LineByteCount()
}

// Over the line a new flow's first packet is dropped, whatever its kind (a
// TCP SYN, a QUIC Initial, a UDP datagram, a DNS question), and takes no
// token; a packet of a flow admitted before is never dropped. Under the line
// the same openers are admitted.
func TestFlowOpenerDropsNewFlowsOverTheMemoryBackstopAndAdmitsThemUnderIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limiter, reading, line := newMemoryBackstopTestLimiter(t)
		kinds := []flowOpenerTestKind{flowOpenerTestTcpSyn, flowOpenerTestQuicInitial, flowOpenerTestUdpData, flowOpenerTestDnsQuestion}
		// a flow admitted under the line
		reading.Store(int64(line))
		admittedFlow := flowOpenerTestPacket(t, flowOpenerTestUdpData, 1, 0)
		if !limiter.admitPacket(admittedFlow, false) {
			t.Fatal("under the line an opener was dropped")
		}
		tokens := limiter.tokenUnits

		reading.Store(int64(line + 1))
		for i, kind := range kinds {
			if limiter.admitPacket(flowOpenerTestPacket(t, kind, 100+i, 9), false) {
				t.Errorf("over the line a new flow's opener of kind %d was admitted", kind)
			}
		}
		if limiter.tokenUnits != tokens {
			t.Errorf("openers dropped over the line took tokens")
		}
		if !limiter.admitPacket(admittedFlow, false) {
			t.Error("over the line a packet of an admitted flow was dropped")
		}
		if dropped := limiter.backstopDroppedCount.Load(); dropped != int64(len(kinds)) {
			t.Errorf("%d openers counted dropped by the backstop, want %d", dropped, len(kinds))
		}

		reading.Store(int64(line))
		for i, kind := range kinds {
			if !limiter.admitPacket(flowOpenerTestPacket(t, kind, 100+i, 9), false) {
				t.Errorf("under the line a new flow's opener of kind %d was dropped", kind)
			}
		}
	})
}

// The iOS device builds its backstop at 25 MiB and gives the same one to
// every owner that asks it: its flow opener, its window carriers' dial
// admission, its provider carrier's, and its strategy's API requests; closing
// the device takes it back from the strategy.
func TestDeviceLocalMemoryBackstopIsWiredIntoEveryAdmission(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
	settings.DisableLogging = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return &memoryBoundIosFlowPathEmptyGenerator{}
	}
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, fixture.initialJwt, "memory-backstop", "test", "0",
		fixture.instanceId, settings, connect.NewId(), true,
	)
	if err != nil {
		t.Fatal(err)
	}
	backstop := device.transferMemory.memoryBackstop()
	if backstop == nil || backstop.LineByteCount() != 25*1024*1024 {
		t.Fatalf("the iOS device's backstop has a line of %d, want 25 MiB", backstop.LineByteCount())
	}
	if device.flowOpenerLimiter.backstop != backstop {
		t.Error("the flow opener does not ask the device's backstop")
	}
	if transport := device.windowPlatformTransportSettings(); transport.MemoryBackstop != backstop || transport.DialMemoryBudget != device.transferMemory.dialBudget() {
		t.Error("the window carriers' dials do not ask the device's backstop in its ledger")
	}
	func() {
		device.provider.stateLock.Lock()
		defer device.provider.stateLock.Unlock()
		if device.provider.platformTransportSettings.MemoryBackstop != backstop {
			t.Error("the provider carrier's dials do not ask the device's backstop")
		}
	}()
	if device.clientStrategy.MemoryBackstop() != backstop {
		t.Error("the strategy's API requests do not ask the device's backstop")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := device.CloseAndWait(ctx); err != nil {
		t.Fatal(err)
	}
	if device.clientStrategy.MemoryBackstop() != nil {
		t.Error("the closed device's backstop is still the strategy's")
	}
}

// A steady workload of the iOS packet tunnel at 32/32 never meets the
// backstop: the window filled with eight exits, and for 30 rounds the
// device's apps keep 100 flows going and open 10 new ones a round, TCP and
// QUIC, as a browsing phone does. The backstop reads the process's own heap
// objects and goroutine stacks at every admission, and none is over its line:
// it refuses nothing, and its highest reading is logged against the line.
// The process is the test's alone (runIsolatedLoadTest).
func TestMemoryBackstopRefusesNothingInASteadyIosWorkload(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	providers := newMemoryBoundIosFlowPathProviders(t, 8)
	device := newMemoryBoundIosFlowPathDevice(t, memoryBoundIosFlowPathDeviceOptions{
		generator:      providers,
		postQuantumOff: true,
	})
	providers.setDevice(device)
	listener := &memoryBoundIosFlowPathWindowListener{changes: make(chan *WindowStatus, 1)}
	sub := device.AddWindowStatusChangeListener(listener)
	defer sub.Close()
	providers.release()
	memoryBoundIosFlowPathWaitForWindow(t, device, listener)
	backstop := device.transferMemory.memoryBackstop()
	if backstop == nil {
		t.Fatal("the iOS device has no backstop")
	}
	if limit := debug.SetMemoryLimit(-1); backstop.LineByteCount() != ByteCount(limit)-7*1024*1024 {
		t.Fatalf("a line of %d under a soft limit of %d", backstop.LineByteCount(), limit)
	}
	tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()
	const steadyFlowCount = 100
	const newFlowCount = 10
	steady := memoryBoundIosFlowPathBurst(tunIp, steadyFlowCount, 20000, 0)
	next := steadyFlowCount
	for round := range 30 {
		packets := append([][]byte{}, steady...)
		packets = append(packets, memoryBoundIosFlowPathBurst(tunIp, newFlowCount, 20000+next, next)...)
		next += newFlowCount
		memoryBoundIosFlowPathSend(device, memoryBoundIosFlowPathBatches(packets))
		// a round of a browsing phone's traffic, about a tenth of a second
		time.Sleep(100 * time.Millisecond)
		if stats := backstop.Stats(); 0 < stats.OverReadCount {
			t.Fatalf("round %d: the backstop read %d over its line of %d: %+v", round, stats.OverReadCount, stats.LineByteCount, stats)
		}
	}
	stats := backstop.Stats()
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	t.Logf("[memory-backstop] steady ios workload: %d readings, highest %d (%.1f MiB) against a line of %d (%.1f MiB), refused %d, waited %d; heap in use %d, stacks %d",
		stats.ReadCount, stats.PeakByteCount, float64(stats.PeakByteCount)/(1024*1024),
		stats.LineByteCount, float64(stats.LineByteCount)/(1024*1024),
		stats.RefusedCount, stats.WaitedCount, memStats.HeapInuse, memStats.StackInuse)
	if stats.ReadCount == 0 {
		t.Fatal("the steady workload never read the backstop")
	}
	if 0 < stats.RefusedCount || 0 < stats.WaitedCount || 0 < stats.OverReadCount {
		t.Fatal(fmt.Sprintf("the steady workload met the backstop: %+v", stats))
	}
}
