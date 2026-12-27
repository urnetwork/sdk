package sdk

// What the device rpc's queues hold in the device process
// (device_rpc_queue_memory.go): what a session needs, healthy, slow and with
// its app suspended, against the bound the device takes from its memory
// target; that nothing is lost while the queue waits; and that the device
// counts it. The device is the production one at the iOS packet tunnel's 32
// MiB with its own rpc listener, and the app is the production remote, behind
// a relay that can stop carrying bytes, as a suspended app's socket does.

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A loopback relay to target whose bytes, both ways, stop while suspended.
type testingRpcQueueRelay struct {
	hostPort string

	stateLock sync.Mutex
	// closed while the relay carries bytes
	running chan struct{}
	conns   []net.Conn
}

func newTestingRpcQueueRelay(t *testing.T, target string) *testingRpcQueueRelay {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	running := make(chan struct{})
	close(running)
	relay := &testingRpcQueueRelay{hostPort: listener.Addr().String(), running: running}
	t.Cleanup(func() {
		listener.Close()
		relay.resume()
		relay.stateLock.Lock()
		defer relay.stateLock.Unlock()
		for _, conn := range relay.conns {
			conn.Close()
		}
	})
	carry := func(to net.Conn, from net.Conn) {
		defer to.Close()
		defer from.Close()
		buffer := make([]byte, 16*1024)
		for {
			n, err := from.Read(buffer)
			<-relay.runs()
			if _, writeErr := to.Write(buffer[:n]); err != nil || writeErr != nil {
				return
			}
		}
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			targetConn, err := net.Dial("tcp", target)
			if err != nil {
				conn.Close()
				continue
			}
			relay.stateLock.Lock()
			relay.conns = append(relay.conns, conn, targetConn)
			relay.stateLock.Unlock()
			go carry(targetConn, conn)
			go carry(conn, targetConn)
		}
	}()
	return relay
}

func (self *testingRpcQueueRelay) runs() chan struct{} {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.running
}

func (self *testingRpcQueueRelay) suspend() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.running = make(chan struct{})
}

func (self *testingRpcQueueRelay) resume() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	select {
	case <-self.running:
	default:
		close(self.running)
	}
}

type testingRpcQueuePair struct {
	t      *testing.T
	device *DeviceLocal
	remote *DeviceRemote
	relay  *testingRpcQueueRelay
	apiUrl string
}

// The pair, synced, and an api whose answers are as large as the path asks.
func newTestingRpcQueuePair(t *testing.T, configure func(rpcSettings *deviceRpcSettings)) *testingRpcQueuePair {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		byteCount, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/answer/"))
		w.Header().Set("Content-Type", "application/json")
		w.Write(testingRpcQueueAnswer(byteCount))
	}))
	t.Cleanup(api.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace := scratchDeviceNewSpace(t)
	device := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), nil)
	strategy := newTestClientStrategy(ctx)
	t.Cleanup(strategy.Close)
	device.clientStrategy = strategy
	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	if err != nil {
		t.Fatal(err)
	}
	hostPort := testing_freeHostPort()
	if err := device.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), hostPort); err != nil {
		t.Fatal(err)
	}
	relay := newTestingRpcQueueRelay(t, hostPort)

	rpcSettings := defaultDeviceRpcSettings()
	rpcSettings.DisableLogging = true
	if configure != nil {
		configure(rpcSettings)
	}
	dialer := NewWebsocketDeviceRpcDialer(
		requireRemoteAddress(relay.hostPort), keyMaterial.GetClientPem(), keyMaterial.GetServerCertPem(), rpcSettings,
	)
	remote, err := newDeviceRemoteWithOverrides(
		networkSpace, testingRefreshableJwtWithMarker(t, "rpc-queue"), newId(device.instanceId), rpcSettings, device.clientId, dialer,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	remote.Sync()
	if !remote.waitForSync(30 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	return &testingRpcQueuePair{t: t, device: device, remote: remote, relay: relay, apiUrl: api.URL}
}

func testingRpcQueueAnswer(byteCount int) []byte {
	answer := make([]byte, byteCount)
	for i := range answer {
		answer[i] = byte(i % 251)
	}
	return answer
}

// Gets an answer of byteCount through the device, and checks every byte.
func (self *testingRpcQueuePair) get(byteCount int) error {
	answer, err := self.remote.httpGetRaw(self.t.Context(), fmt.Sprintf("%s/answer/%d", self.apiUrl, byteCount), "")
	if err != nil {
		return err
	}
	if !bytes.Equal(answer, testingRpcQueueAnswer(byteCount)) {
		return fmt.Errorf("the answer of %d bytes came back as %d other bytes", byteCount, len(answer))
	}
	return nil
}

// The most each direction held while run ran, to the app and from it.
func (self *testingRpcQueuePair) peaks(run func()) (sendByteCount int64, receiveByteCount int64) {
	budgets := []*deviceRpcByteBudget{self.device.rpcQueueMemory.sendBytes, self.device.rpcQueueMemory.receiveBytes}
	for _, budget := range budgets {
		budget.mu.Lock()
		budget.peak = budget.used
		budget.mu.Unlock()
	}
	run()
	_, sendByteCount, _ = budgets[0].stats()
	_, receiveByteCount, _ = budgets[1].stats()
	return
}

func (self *testingRpcQueuePair) together(runs ...func() error) {
	self.t.Helper()
	errs := make(chan error, len(runs))
	for _, run := range runs {
		go func() {
			errs <- run()
		}()
	}
	for range runs {
		select {
		case err := <-errs:
			if err != nil {
				self.t.Error(err)
			}
		case <-time.After(60 * time.Second):
			self.t.Fatal("a call through the device did not end")
		}
	}
}

// The block action windows the app heard, from the callback goroutine.
type testingRpcQueueBlockActionListener struct {
	stateLock sync.Mutex
	window    *BlockActionWindow
}

func (self *testingRpcQueueBlockActionListener) BlockActionWindowChanged(window *BlockActionWindow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.window = window
}

// The last block action of the last window heard, nil before one.
func (self *testingRpcQueueBlockActionListener) last() *BlockAction {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.window == nil || self.window.BlockActions == nil || self.window.BlockActions.Len() == 0 {
		return nil
	}
	return self.window.BlockActions.Get(self.window.BlockActions.Len() - 1)
}

// One epoch of the traffic windows: count entries each, at the iOS caps.
func (self *testingRpcQueuePair) trafficEpoch(index int, count int) {
	ips := []netip.Addr{}
	hosts := []string{}
	for i := range 16 {
		ips = append(ips, netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
		hosts = append(hosts, fmt.Sprintf("n%02d.cluster.example", i))
	}
	actions := []*connect.BlockAction{}
	lookups := []*connect.DnsLookup{}
	for i := range count {
		actions = append(actions, &connect.BlockAction{Time: time.Now(), Ips: ips, Hosts: hosts, PacketCount: 1, ByteCount: 1500})
		lookups = append(lookups, &connect.DnsLookup{
			Time: time.Now(), Name: fmt.Sprintf("l%d-%d.window.example", index, i), Answered: true,
			Addrs: ips[:8], AnswerCount: 8, Source: connect.DnsLookupSourceResolver,
		})
	}
	self.device.updateBlockActions(actions)
	self.device.updateDnsLookups(lookups)
}

// What a session queues in the device process: at its sync, with the app
// polling its status and calling in bursts, with both traffic windows full and
// on a screen, with two api answers of the largest size at once, and with the
// app slow and then suspended while the device goes on reporting. Each stays
// within the bound the device takes from its 32-MiB target, the session is the
// same one throughout, and what the suspended app missed is there once it runs
// again: the last value of every report, and both answers, whole.
func TestDeviceRpcQueuesHoldWhatASessionNeeds(t *testing.T) {
	pair := newTestingRpcQueuePair(t, nil)
	_, _, budgetByteCount := pair.device.rpcQueueMemory.stats()
	bound := budgetByteCount / 2
	if want := deviceRpcQueueByteCount(int64(iosPacketTunnelMemoryTargetByteCount)); bound != want {
		t.Fatalf("the device's queues hold %d bytes each way, want %d", bound, want)
	}
	session := pair.device.appRpcAcceptedCount.Load()
	blockActions := &testingRpcQueueBlockActionListener{}
	lookups := &testingDnsLookupWindowRpcListener{}
	judge := func(phase string, run func()) {
		t.Helper()
		sendByteCount, receiveByteCount := pair.peaks(run)
		t.Logf("%s: at most %d bytes queued to the app and %d from it, of %d each", phase, sendByteCount, receiveByteCount, bound)
		if bound < sendByteCount || bound < receiveByteCount {
			t.Errorf("%s: %d bytes queued to the app and %d from it, past the bound of %d each", phase, sendByteCount, receiveByteCount, bound)
		}
	}

	judge("status polls", func() {
		for range 50 {
			pair.remote.GetWindowStatus()
			pair.remote.GetContractStatus()
			pair.remote.GetPacketStats()
		}
	})
	judge("a burst of 64 calls", func() {
		runs := []func() error{}
		for range 64 {
			runs = append(runs, func() error {
				pair.remote.GetTunnelStarted()
				return nil
			})
		}
		pair.together(runs...)
	})
	judge("both traffic windows full and on a screen", func() {
		pair.trafficEpoch(0, 256)
		sub := pair.remote.AddBlockActionWindowChangeListener(blockActions)
		t.Cleanup(sub.Close)
		lookupSub := pair.remote.AddDnsLookupWindowChangeListener(lookups)
		t.Cleanup(lookupSub.Close)
		testingDeviceRemoteWritesDelivered(t, pair.remote)
		for i := range 20 {
			pair.trafficEpoch(1+i, 4)
		}
		if !testing_waitFor(30*time.Second, func() bool {
			window, _ := lookups.heard()
			return window != nil && len(window.DnsLookups) == 256 && strings.HasPrefix(window.DnsLookups[255].Name, "l20-")
		}) {
			t.Error("the app did not hear the last lookups")
		}
	})
	maxByteCount := defaultDeviceRpcSettings().httpMaxBodyBytes()
	judge("two api answers of the largest size at once", func() {
		pair.together(
			func() error { return pair.get(maxByteCount) },
			func() error { return pair.get(maxByteCount) },
		)
	})
	judge("the app suspended", func() {
		pair.relay.suspend()
		answered := make(chan struct{})
		go func() {
			defer close(answered)
			pair.together(
				func() error { return pair.get(maxByteCount) },
				func() error { return pair.get(maxByteCount) },
			)
		}()
		// every report the device makes while the app takes none
		for i := range 2000 {
			pair.device.SetTunnelStarted(i%2 == 0)
			if i%10 == 0 {
				pair.trafficEpoch(100+i, 1)
			}
		}
		pair.device.SetTunnelStarted(true)
		pair.device.SetRouteLocal(false)
		pair.trafficEpoch(9999, 1)
		pair.relay.resume()
		<-answered
		// what the app shows: its last reports, and the windows its listeners heard
		wantBlockAction := func() *BlockAction {
			actions := pair.device.GetBlockActions().BlockActions
			return actions.Get(actions.Len() - 1)
		}()
		if !testing_waitFor(30*time.Second, func() bool {
			window, _ := lookups.heard()
			heardBlockAction := blockActions.last()
			return pair.remote.GetTunnelStarted() && !pair.remote.GetRouteLocal() &&
				window != nil && len(window.DnsLookups) == 256 && strings.HasPrefix(window.DnsLookups[255].Name, "l9999-") &&
				heardBlockAction != nil && heardBlockAction.BlockActionId.Cmp(wantBlockAction.BlockActionId) == 0
		}) {
			t.Error("the app lost a report it missed while it was suspended")
		}
	})
	if accepted := pair.device.appRpcAcceptedCount.Load(); accepted != session {
		t.Errorf("the app took %d sessions, want the one it had", accepted-session+1)
	}
}

// Two api answers of the largest size leave little of themselves in the device
// process: the session's encoder kept its buffer, grown to the largest answer,
// for as long as the session lived, and each answer's frame held the queue to
// its whole size. Measured by the allocation sites of the rpc's client and mux,
// in a fresh process; the app is in the same process, so its sites are told
// apart by the device's reverse client writing only these.
func TestDeviceRpcAnswerLeavesNoBodyInTheSession(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	pair := newTestingRpcQueuePair(t, nil)
	maxByteCount := defaultDeviceRpcSettings().httpMaxBodyBytes()
	if err := pair.get(1024); err != nil {
		t.Fatal(err)
	}
	before := scratchDeviceReadAllocProfile()
	sendByteCount, _ := pair.peaks(func() {
		for range 2 {
			if err := pair.get(maxByteCount); err != nil {
				t.Fatal(err)
			}
		}
	})
	after := scratchDeviceReadAllocProfile()
	sites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)), "github.com/urnetwork/sdk/v2026.(*deviceRpcClient).writeRequest")
	allocByteCount, _, inUseByteCount := scratchDeviceSitesSum(sites)
	t.Logf("two answers of %d bytes: the session keeps %s of their encoding, which allocated %s; at most %s queued",
		maxByteCount, scratchDeviceKib(float64(inUseByteCount)), scratchDeviceKib(float64(allocByteCount)), scratchDeviceKib(float64(sendByteCount)))
	// a few pieces: two encoders' worth, the app's beside the device's
	bound := int64(4 * 64 * 1024)
	if bound < inUseByteCount {
		t.Errorf("the session keeps %d bytes of an answer's encoding, over %d", inUseByteCount, bound)
	}
	if queueBound := deviceRpcQueueByteCount(int64(iosPacketTunnelMemoryTargetByteCount)); queueBound < sendByteCount {
		t.Errorf("an answer queued %d bytes, over the device's %d", sendByteCount, queueBound)
	}
}

// A remote that predates answers in pieces, and one that asks for them, get the
// same answers, at and around the size of a piece. The first is sent one frame
// larger than the whole queue bound, which still crosses.
func TestDeviceRpcAnswersCrossWholeAndInPieces(t *testing.T) {
	chunkByteCount := defaultDeviceRpcSettings().HttpChunkByteCount
	for _, predates := range []bool{false, true} {
		pair := newTestingRpcQueuePair(t, func(rpcSettings *deviceRpcSettings) {
			rpcSettings.testingPredatesHttpResponseChunks = predates
		})
		for _, byteCount := range []int{
			0, 1, chunkByteCount - 1, chunkByteCount, chunkByteCount + 1, 3*chunkByteCount + 7,
			defaultDeviceRpcSettings().httpMaxBodyBytes(),
		} {
			if err := pair.get(byteCount); err != nil {
				t.Errorf("predates=%t, %d bytes: %v", predates, byteCount, err)
			}
		}
		if accepted := pair.device.appRpcAcceptedCount.Load(); accepted != 1 {
			t.Errorf("predates=%t: the answers took %d sessions, want 1", predates, accepted)
		}
	}
}

// The pieces of an answer and the answer itself land in any order, and the
// request completes once, with the whole body. A piece of a request that has
// ended, or one that does not fit its body, is not taken, and a body larger
// than the limit is an error.
func TestDeviceRemoteTakesAnAnswersPiecesInAnyOrder(t *testing.T) {
	newRequest := func() (*DeviceRemote, connect.Id, chan *DeviceRemoteHttpResponse) {
		settings := defaultDeviceRpcSettings()
		settings.HttpMaxBodyBytes = 64
		requestId := connect.NewId()
		responses := make(chan *DeviceRemoteHttpResponse, 1)
		return &DeviceRemote{
			settings:             settings,
			httpResponseChannels: map[connect.Id]chan *DeviceRemoteHttpResponse{requestId: responses},
		}, requestId, responses
	}
	body := testingRpcQueueAnswer(10)
	for _, order := range [][]int{{0, 1, 2, 3}, {3, 2, 1, 0}, {1, 3, 0, 2}, {2, 0, 3, 1}} {
		remote, requestId, responses := newRequest()
		for step, i := range order {
			if i < 3 {
				chunk := &DeviceRemoteHttpResponseChunk{
					RequestId: requestId, Offset: 4 * i, ByteCount: len(body), BodyBytes: body[4*i : min(4*i+4, len(body))],
				}
				if !remote.httpResponseChunk(chunk) {
					t.Fatalf("order %v: piece %d was not taken", order, i)
				}
			} else {
				remote.httpResponse(&DeviceRemoteHttpResponse{RequestId: requestId, ChunkedByteCount: len(body)})
			}
			select {
			case response, ok := <-responses:
				if !ok || step != len(order)-1 || !bytes.Equal(response.BodyBytes, body) || response.Error != nil {
					t.Fatalf("order %v: step %d completed the request with %v", order, step, response)
				}
			default:
				if step == len(order)-1 {
					t.Fatalf("order %v: the request did not complete", order)
				}
			}
		}
		if len(remote.httpResponseBodies) != 0 {
			t.Errorf("order %v: %d bodies kept after the request", order, len(remote.httpResponseBodies))
		}
	}

	remote, requestId, responses := newRequest()
	for _, chunk := range []*DeviceRemoteHttpResponseChunk{
		{RequestId: connect.NewId(), ByteCount: 4, BodyBytes: body[:4]},
		{RequestId: requestId, ByteCount: 65, BodyBytes: body[:4]},
		{RequestId: requestId, ByteCount: 4, Offset: 1, BodyBytes: body[:4]},
		{RequestId: requestId, ByteCount: 4, Offset: -1, BodyBytes: body[:4]},
		{RequestId: requestId, ByteCount: 0},
		nil,
	} {
		if remote.httpResponseChunk(chunk) {
			t.Errorf("the remote took the piece %+v", chunk)
		}
	}
	remote.httpResponse(&DeviceRemoteHttpResponse{RequestId: requestId, ChunkedByteCount: 65})
	if response := <-responses; response == nil || response.Error == nil || response.BodyBytes != nil {
		t.Errorf("an answer over the limit completed with %+v", response)
	}

	// a request that ends early lets go of what landed
	remote, requestId, responses = newRequest()
	remote.httpResponseChunk(&DeviceRemoteHttpResponseChunk{RequestId: requestId, ByteCount: 8, BodyBytes: body[:4]})
	remote.removeHttpResponseChannel(requestId, responses)
	if len(remote.httpResponseBodies) != 0 {
		t.Errorf("an ended request keeps %d bodies", len(remote.httpResponseBodies))
	}
	if remote.httpResponseChunk(&DeviceRemoteHttpResponseChunk{RequestId: requestId, Offset: 4, ByteCount: 8, BodyBytes: body[:4]}) {
		t.Error("a piece of an ended request was taken")
	}
}

// The frames that fit the budget hold at most it together, and a frame larger
// than all of it, whole from a peer that predates answers in pieces, is taken
// while there is room left and not once there is none.
func TestDeviceRpcByteBudgetTakesOneOversizeFrame(t *testing.T) {
	budget := newDeviceRpcByteBudget(10)
	for _, step := range []struct {
		byteCount int
		taken     bool
	}{
		{byteCount: 4, taken: true},
		{byteCount: 7, taken: false},
		{byteCount: 30, taken: true},
		{byteCount: 30, taken: false},
		{byteCount: 1, taken: false},
	} {
		if taken := budget.tryAcquire(step.byteCount); taken != step.taken {
			t.Errorf("with %d of 10 held, a frame of %d was taken: %t, want %t", budget.used, step.byteCount, taken, step.taken)
		}
	}
	if used, peak, maxBytes := budget.stats(); used != 34 || peak != 34 || maxBytes != 10 {
		t.Errorf("the budget holds %d, at most %d, of %d", used, peak, maxBytes)
	}
	budget.release(30)
	budget.release(4)
	if used, peak, _ := budget.stats(); used != 0 || peak != 34 {
		t.Errorf("the drained budget holds %d, at most %d", used, peak)
	}
}

// What the queues hold is in MemoryUsed and in its total while they hold it,
// for every rpc server the device starts.
func TestDeviceLocalMemoryUsedCountsTheRpcQueues(t *testing.T) {
	device := scratchDeviceNewIosDevice(t, scratchDeviceNewSpace(t), scratchDeviceKeyMaterial(t), nil)
	if usage := device.MemoryUsed(); usage.RpcQueueUsedByteCount != 0 ||
		usage.RpcQueueBudgetByteCount != 2*deviceRpcQueueByteCount(int64(iosPacketTunnelMemoryTargetByteCount)) {
		t.Fatalf("idle queues are counted as %d of %d", usage.RpcQueueUsedByteCount, usage.RpcQueueBudgetByteCount)
	}
	// the muxes of two servers, one replacing the other
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const frameByteCount = 100 * 1024
	for i := range 2 {
		settings := newDeviceLocalRpcSettings(device)
		settings.KeepAliveTimeout = 0
		mux := newDeviceRpcMux(ctx, newBoundedDeviceRpcTestWs(nil), settings)
		defer mux.close()
		if !mux.sendBytes.tryAcquire(frameByteCount) || !mux.receiveBytes.tryAcquire(frameByteCount) {
			t.Fatal("a session could not queue a frame")
		}
		usage := device.MemoryUsed()
		if want := int64(2 * (i + 1) * frameByteCount); usage.RpcQueueUsedByteCount != want || usage.RpcQueuePeakByteCount != want {
			t.Errorf("%d bytes queued are counted as %d, at most %d", want, usage.RpcQueueUsedByteCount, usage.RpcQueuePeakByteCount)
		}
		// the root, dial and flow ledgers each hold what they admit and what
		// small work counts in them, as MemoryUsed sums them
		if others := usage.DnsByteCount + usage.BlockerByteCount + usage.TrafficWindowByteCount + usage.MemorySamplerByteCount + usage.poolRetainedByteCount() + usage.ExtenderDirectoryByteCount +
			usage.TransferRootUsedByteCount + usage.TransferRootCountedByteCount +
			usage.DialLedgerUsedByteCount + usage.DialLedgerCountedByteCount +
			int64(device.transferMemory.flowBudget().UsedByteCount()) + usage.FlowLedgerCountedByteCount +
			usage.PlatformTransportUsedByteCount; usage.TotalByteCount != others+usage.RpcQueueUsedByteCount {
			t.Errorf("the total %d is not the others' %d and the queues' %d", usage.TotalByteCount, others, usage.RpcQueueUsedByteCount)
		}
	}
}
