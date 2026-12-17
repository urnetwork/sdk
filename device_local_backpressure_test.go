package sdk

import (
	"context"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

const (
	// The stack's default floor on the client's retransmission timeout.
	routeLocalDefaultRtoFloor = 200 * time.Millisecond
	// The floor on the client's retransmission timeout in the overload round, above
	// every flow deadline (runEchoFlow), so that no timer fires during the test.
	// With one in play the retransmit count moves with nothing lost: an
	// acknowledgement that stalls, of data or of a FIN, retransmits what the NAT
	// already holds. Under load the count then said whether the round outlasted the
	// floor, not whether a segment was lost.
	// A lost segment cannot pass unseen: a flow cannot finish its echo without
	// repairing it, and the one repair left, a fast retransmit on duplicate ACKs, is
	// counted. Without enough duplicate ACKs the flow misses its deadline instead
	// (TestDeviceLocalRouteLocalOverloadBackpressureSeesALostSegment).
	routeLocalOverloadRtoFloor = 5 * time.Minute
)

// TestDeviceLocalRouteLocalOverloadBackpressure drives the routeLocal path in the
// burst regime the steady-state load test deliberately avoids (that test keeps its
// windows small so "no packet is ever dropped"): many parallel flows with large
// gvisor buffers burst into the LocalUserNat's shared 1024-packet send channel while
// a throttled echo server stalls the per-flow socket writes.
//
// Mechanism note (why "many flows" and not "one big flow"): the NAT advertises at
// most a 64 KiB window per TCP flow (no window scaling), so a single flow can never
// fill its own 1024-slot sequence queue, and the shared channel only fills from
// AGGREGATE burst arrival outpacing the single dispatcher — which is also exactly
// how the original field failure manifested (worst under -race, where dispatch runs
// ~30x slower). The bridge uses the PRODUCTION IoLoop semantics
// (device_local_ioloop.go): when SendPacketNoCopy returns false the packet is
// dropped, not retried.
//
// The contract under test is the sendPacket fix: the routeLocal send blocks up to
// SendTimeout (backpressure) instead of dropping, and LocalUserNat assumes a
// lossless in-order source — so across the whole run there must be NO drops and NO
// client-side TCP retransmits (a retransmit means a segment was lost after gvisor
// emitted it). With the non-blocking send (timeout 0) this guard is what fails
// whenever a burst finds the channel momentarily full.
//
// A retransmit means that only with no retransmission timer in play, which is why
// the client runs above every flow deadline (routeLocalOverloadRtoFloor).
func TestDeviceLocalRouteLocalOverloadBackpressure(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping overload backpressure test in -short mode")
	}
	if runIsolatedLoadTest(t) {
		return
	}

	result := runRouteLocalOverload(t, nil)

	for _, flowErr := range result.flowErrs {
		t.Errorf("overload flow: %v", flowErr)
	}

	// The core backpressure contract: the routeLocal send must block (apply
	// backpressure) rather than drop, so the bridge -- which uses production IoLoop
	// drop semantics -- never drops a packet. This is the exact regression guard for
	// the sendPacket SendTimeout fix (with a non-blocking send this count is non-zero
	// whenever a burst finds the NAT channel momentarily full).
	if result.drops != 0 {
		t.Errorf("device send dropped %d packets under overload; the routeLocal send must block (backpressure), not drop", result.drops)
	}

	// Zero client-side retransmits is a stronger check that no segment was lost
	// anywhere.
	if result.retransmits != 0 || result.rtoTimeouts != 0 {
		t.Errorf("client tcp saw loss under overload: retransmits=%d rto timeouts=%d, want 0/0 (the source->NAT link must be lossless)",
			result.retransmits, result.rtoTimeouts)
	}
}

// A segment lost on the source->NAT link is still seen with no timer in play, which
// is what lets the overload test run its client without one. The lost segment is an
// early one of the overload round, so its flow has most of its data still to send:
// the data after the gap draws the NAT's duplicate ACKs, and the client retransmits
// on those. An ACK carrying echoed data or a changed window resets the client's
// count of them, and when three in a row never arrive the flow misses its deadline.
func TestDeviceLocalRouteLocalOverloadBackpressureSeesALostSegment(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping overload backpressure test in -short mode")
	}
	if runIsolatedLoadTest(t) {
		return
	}

	const lostDataSegmentNumber = 32

	dataSegmentCount := 0
	lost := false
	result := runRouteLocalOverload(t, func(packet []byte) bool {
		_, payload, err := connect.ParseIpPathWithPayload(packet)
		if err != nil || len(payload) == 0 {
			return false
		}
		dataSegmentCount += 1
		if dataSegmentCount != lostDataSegmentNumber {
			return false
		}
		lost = true
		return true
	})

	if !lost {
		t.Fatalf("the round sent %d data segments, none of them number %d", dataSegmentCount, lostDataSegmentNumber)
	}
	if result.retransmits == 0 && len(result.flowErrs) == 0 {
		t.Errorf("a lost segment passed unseen: every flow echoed its payload with no retransmit counted")
	}
	if result.rtoTimeouts != 0 {
		t.Errorf("a timer fired during the round: rto timeouts=%d, want 0", result.rtoTimeouts)
	}
	if result.drops != 0 {
		t.Errorf("device send dropped %d packets", result.drops)
	}
}

// What the client saw of one overload round.
type routeLocalOverloadResult struct {
	// the flows that did not echo their whole payload
	flowErrs    []error
	drops       int64
	retransmits uint64
	rtoTimeouts uint64
}

// Runs a warm-up and then the overload round, all flows in parallel against the
// throttled echo server, over a bridge with production IoLoop drop semantics.
// Anything left running after the teardown fails the test. The goroutine and
// pool baselines read process-wide counters, so each caller starts with
// runIsolatedLoadTest and owns its process.
//
// loseSegment, when set, sees the source's packets from the start of the overload
// round on, and a packet it answers true for never reaches the device. It runs on
// the bridge goroutine, one packet at a time.
func runRouteLocalOverload(t *testing.T, loseSegment func(packet []byte) bool) routeLocalOverloadResult {
	t.Helper()
	if os.Getenv(isolatedLoadTestEnv) != t.Name() {
		t.Fatal("route local overload leak checks need their own process: start the test with runIsolatedLoadTest")
	}

	const (
		flows        = 16
		bytesPerFlow = 256 << 10
		// throttle: the echo server reads the first slowBytes of each connection in
		// small delayed chunks. Each chunk delay stalls the NAT's per-flow socket
		// writes so the flows' window-refill bursts synchronize instead of smearing
		// out. The stalls are far below every stage's timeout (device SendTimeout 5s,
		// NAT WriteTimeout 15s), so a correct blocking chain absorbs them with zero
		// drops and zero retransmits.
		slowBytes  = 64 << 10
		slowChunk  = 8 << 10
		slowDelay  = 5 * time.Millisecond
		fastRounds = 1 // a fast warm-up round before the throttled overload round
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}
	// Before the device: an open device holds pooled buffers that its close
	// returns, and a baseline that counted them would offset a leak by as many.
	basePool := poolOutstanding()

	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.Verbose = false
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	device.SetRouteLocal(true)

	// LARGE windows: this is the point of the test. In-flight bytes per flow may reach
	// ~1 MiB, so the aggregate in-flight far exceeds the NAT's central channel
	// (1024 packets ~ 1.5 MiB) and the per-flow sequence buffers.
	tunSettings := connect.DefaultTunSettingsWithBufferSize(2048)
	tunSettings.Log = connect.NewNoopLogger()
	tunSettings.TcpSendBuffer = connect.TcpBufferRange{Min: 64 << 10, Default: 512 << 10, Max: 1 << 20}
	tunSettings.TcpReceiveBuffer = connect.TcpBufferRange{Min: 64 << 10, Default: 512 << 10, Max: 1 << 20}
	tunSettings.TcpMaxRto = routeLocalOverloadRtoFloor
	tunSettings.TcpMinRto = routeLocalOverloadRtoFloor
	tun, err := connect.CreateTun(ctx, tunSettings)
	if err != nil {
		testingCloseAndJoin(t, "device", device)
		t.Fatalf("create tun: %v", err)
	}

	unsub := device.AddReceivePacketCallback(func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
		tun.Write(packet)
	})

	// production-semantics bridge: drop (return to pool) when the device send fails.
	var drops atomic.Int64
	var overloadStarted atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		packets := make([][]byte, 64)
		for {
			n, err := tun.ReadBatch(packets)
			if err != nil {
				return
			}
			for _, packet := range packets[:n] {
				if loseSegment != nil && overloadStarted.Load() && loseSegment(packet) {
					MessagePoolReturn(packet)
					continue
				}
				if !device.SendPacketNoCopy(packet, int32(len(packet))) {
					drops.Add(1)
					MessagePoolReturn(packet)
				}
			}
		}
	}()

	teardown := func() {
		unsub()
		testingCloseAndJoin(t, "device", device)
		tun.Close()
		wg.Wait()
	}

	echoAddr, closeEcho := startThrottledTcpEchoServer(t, slowBytes, slowChunk, slowDelay)
	defer closeEcho()

	// fast warm-up (throttle applies per connection; these small flows barely feel it)
	for i := 0; i < fastRounds; i += 1 {
		if err := runLoadIteration(ctx, tun, echoAddr, 1, 2, 32<<10); err != nil {
			teardown()
			t.Fatalf("warm-up: %v", err)
		}
	}

	baseStacks := captureGoroutineStacks()

	// the overload round: all flows in parallel against the throttled server
	start := time.Now()
	overloadStarted.Store(true)
	errs := make(chan error, flows)
	for f := 0; f < flows; f += 1 {
		payload := makeLoadPayload(100+f, bytesPerFlow)
		go func() {
			errs <- runEchoFlow(ctx, tun, echoAddr, payload)
		}()
	}
	flowErrs := []error{}
	for f := 0; f < flows; f += 1 {
		if err := <-errs; err != nil {
			flowErrs = append(flowErrs, err)
		}
	}
	elapsed := time.Since(start)

	// Every flow has closed. Read the counters once each close has outlasted the
	// stack's default floor, so what they say cannot depend on how long the round ran.
	time.Sleep(2 * routeLocalDefaultRtoFloor)

	stats := tun.Stats()
	result := routeLocalOverloadResult{
		flowErrs:    flowErrs,
		drops:       drops.Load(),
		retransmits: stats.TCP.Retransmits.Value(),
		rtoTimeouts: stats.TCP.Timeouts.Value(),
	}
	t.Logf("overload: %d flows x %s in %v, bridge drops=%d, tcp retransmits=%d rto timeouts=%d",
		flows, humanBytes(bytesPerFlow), elapsed.Round(time.Millisecond), result.drops, result.retransmits, result.rtoTimeouts)

	teardown()
	// settle before the leak checks: tun.Close() releases the gvisor stack's
	// goroutines asynchronously (it deliberately does not Wait), so poll to a stable
	// goroutine count before diffing, the same way the churn/load tests do.
	sampleStable()
	reportGoroutineLeaks(t, baseStacks, captureGoroutineStacks(), 5)
	reportPoolLeaks(t, basePool, 8)
	return result
}

// startThrottledTcpEchoServer starts a loopback echo server that reads each
// connection's first slowBytes in chunk-sized reads separated by delay, then echoes
// at full speed. The slow phase stalls the NAT's egress socket writes, which is what
// pushes the backpressure all the way up the chain to DeviceLocal.sendPacket.
func startThrottledTcpEchoServer(t *testing.T, slowBytes int, chunk int, delay time.Duration) (addr string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("throttled echo listen: %v", err)
	}
	var wg sync.WaitGroup
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				buf := make([]byte, chunk)
				total := 0
				for total < slowBytes {
					n, err := conn.Read(buf)
					if 0 < n {
						if _, werr := conn.Write(buf[:n]); werr != nil {
							return
						}
						total += n
					}
					if err != nil {
						return
					}
					time.Sleep(delay)
				}
				io.Copy(conn, conn)
			}()
		}
	}()
	return ln.Addr().String(), func() {
		ln.Close()
		wg.Wait()
	}
}

// TestDeviceLocalIoLoopEndToEnd drives the REAL production io loop
// (device_local_ioloop.go) instead of a test bridge: packets flow tun <-> unix
// datagram socketpair <-> IoLoop <-> DeviceLocal, exercising the loop's pool
// ownership (MessagePoolGet / SendPacketNoCopy / MessagePoolReturn), its receive
// write path, and its shutdown. The test then closes the IoLoop on a QUIET link and
// requires its goroutine and fd to be released promptly — a reader parked in f.Read
// with no traffic must be unblocked by Close, or every stop/start of the platform
// tunnel leaks a goroutine and a file descriptor.
func TestDeviceLocalIoLoopEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping io loop end-to-end test in -short mode")
	}
	// The goroutine, pool and descriptor baselines read process-wide counters.
	if runIsolatedLoadTest(t) {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}
	echoAddr, closeEcho := startTcpEchoServer(t)
	defer closeEcho()
	// Before the device: an open device holds pooled buffers that its close
	// returns, and a baseline that counted them would offset a leak by as many.
	basePool := poolOutstanding()

	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.Verbose = false
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	device.SetRouteLocal(true)

	tunSettings := connect.DefaultTunSettingsWithBufferSize(2048)
	tunSettings.Log = connect.NewNoopLogger()
	tunSettings.TcpSendBuffer = connect.TcpBufferRange{Min: 4 * 1024, Default: 32 * 1024, Max: 64 * 1024}
	tunSettings.TcpReceiveBuffer = connect.TcpBufferRange{Min: 4 * 1024, Default: 32 * 1024, Max: 64 * 1024}
	tun, err := connect.CreateTun(ctx, tunSettings)
	if err != nil {
		testingCloseAndJoin(t, "device", device)
		t.Fatalf("create tun: %v", err)
	}

	// a unix datagram socketpair stands in for the platform TUN fd: datagram
	// framing preserves packet boundaries, one datagram = one IP packet.
	ioLoopFd, testSide := testingIoLoopSocketPair(t)
	defer testSide.Close()

	// test side of the socketpair <-> gvisor tun. The two directions get separate
	// wait groups so the teardown can quiesce the tun->fd direction first (see below)
	// while the fd->tun reader stays up until the fd closes.
	var writerWg sync.WaitGroup
	var readerWg sync.WaitGroup
	writerWg.Add(1)
	go func() {
		defer writerWg.Done()
		packets := make([][]byte, 64)
		for {
			n, err := tun.ReadBatch(packets)
			if err != nil {
				return
			}
			for _, packet := range packets[:n] {
				testSide.Write(packet)
				MessagePoolReturn(packet)
			}
		}
	}()
	readerWg.Add(1)
	go func() {
		defer readerWg.Done()
		buf := make([]byte, 2048)
		for {
			n, err := testSide.Read(buf)
			if 0 < n {
				tun.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	baseStacks := captureGoroutineStacks()
	baseFds := openFdCount()

	ioLoop := testingNewIoLoop(t, device, ioLoopFd)

	// real traffic through the production loop
	if err := runLoadIteration(ctx, tun, echoAddr, 4, 2, 64<<10); err != nil {
		t.Errorf("io loop load: %v", err)
	}
	// the loop plus its ctx watcher; the exact count is an implementation detail,
	// what matters is presence here and absence after Close
	if n := goroutinesWithFrame("sdk.(*IoLoop).run"); n == 0 {
		t.Error("expected IoLoop.run goroutines during traffic, found none")
	}

	// make the link DEFINITIVELY quiet before Close: closing the tun stops the
	// gvisor stack and the tun->fd writer, so nothing can arrive to wake a reader
	// parked in f.Read. Only then does Close's own unblocking behavior get tested —
	// with traffic still flowing, any stray packet would mask a parked-reader leak.
	tun.Close()
	writerWg.Wait()
	time.Sleep(200 * time.Millisecond)

	ioLoop.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if n := goroutinesWithFrame("sdk.(*IoLoop).run"); n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("IoLoop.run goroutine still parked in f.Read %v after Close on a quiet link (Close must unblock the fd read; every tunnel stop/start leaks a goroutine and an fd)", 5*time.Second)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	testingCloseAndJoin(t, "device", device)
	testSide.Close()
	readerWg.Wait()

	sampleStable()
	reportGoroutineLeaks(t, baseStacks, captureGoroutineStacks(), 2)
	reportPoolLeaks(t, basePool, 8)
	if fds := openFdCount(); baseFds >= 0 && fds > baseFds {
		t.Errorf("file descriptors leaked across io loop lifecycle: %d -> %d", baseFds, fds)
	}
}

// goroutinesWithFrame counts live goroutines whose raw stack contains substr. It
// works on the raw dump (not captureGoroutineStacks signatures, which truncate each
// frame at the first paren and so mangle pointer-receiver method names like
// "(*IoLoop).run").
func goroutinesWithFrame(substr string) int {
	var buf []byte
	for size := 1 << 20; ; size *= 2 {
		buf = make([]byte, size)
		if n := runtime.Stack(buf, true); n < size {
			buf = buf[:n]
			break
		}
	}
	n := 0
	for _, block := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(block, substr) {
			n += 1
		}
	}
	return n
}
