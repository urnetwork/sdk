package sdk

// The device rpc between the app and the packet tunnel, measured in the
// tunnel's process: the status calls the app makes several times a second
// (GetTunnelStarted, GetWindowStatus, GetContractStatus, GetClientLimitStatus,
// GetDnsResolverStatus) and its sync, the change notifications the tunnel
// sends back, and the sessions the app opens.
//
// The tunnel and the app are two processes, as on the phone: the test body is
// the tunnel (a fresh process of the test binary with an iOS 32/32 device and
// its mTLS rpc listener, as SetRpcServer starts it), and it starts the app as
// a second process of the binary (TestMemoryBoundScratchDeviceRpcAppProcess),
// which dials the listener with the pinned client key and does what the tunnel
// asks over its stdin, answering on its stdout. Each answer is a barrier: the
// tunnel reads its heap profile before it asks for a run and after the app
// says the run is done. So only the tunnel's work is counted, and of the
// tunnel's allocations only those whose stacks pass through the rpc's own
// functions (scratchDeviceRpcServerFunctions): the device's timers allocate
// beside them.
//
// The rpc serves a session's calls one at a time on one goroutine
// (DeviceLocalRpc.run), so a burst of calls is held in the session's mux
// queue, at most MuxReceiveBufferSize frames and the device's
// MuxDeviceMaxQueuedBytes, not in goroutines. The queues are counted in the
// device's memory (device_rpc_queue_memory.go); what a call, a notification and
// a session allocate beside them is held to ceilings
// (judgeScratchDeviceCeiling).

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The app process's configuration, json, set by the tunnel that starts it.
const scratchDeviceRpcAppEnv = "URNETWORK_TEST_SCRATCH_DEVICE_RPC_APP"

// The prefix of the app process's answers on its stdout.
const scratchDeviceRpcAppPrefix = "scratch-device-app: "

type scratchDeviceRpcAppConfig struct {
	HostPort      string
	ClientPem     string
	ServerCertPem string
}

// The functions of the tunnel's side of the rpc: the session's serve loop and
// its codec, the reverse notifications and their client, the mux and its
// websocket and tls, and the listener and manager that accept sessions.
var scratchDeviceRpcServerFunctions = []string{
	"github.com/urnetwork/sdk/v2026.(*DeviceLocalRpc).",
	"github.com/urnetwork/sdk/v2026.newDeviceLocalRpc",
	"github.com/urnetwork/sdk/v2026.(*deviceRpcServer).",
	"github.com/urnetwork/sdk/v2026.newDeviceRpcServer",
	"github.com/urnetwork/sdk/v2026.(*gobServerCodec).",
	"github.com/urnetwork/sdk/v2026.newGobServerCodec",
	"github.com/urnetwork/sdk/v2026.(*rpcClientWithTimeout).",
	"github.com/urnetwork/sdk/v2026.(*deviceRpcClient).",
	"github.com/urnetwork/sdk/v2026.newDeviceRpcClient",
	"github.com/urnetwork/sdk/v2026.(*deviceRpcMux).",
	"github.com/urnetwork/sdk/v2026.(*deviceRpcMuxConn).",
	"github.com/urnetwork/sdk/v2026.newDeviceRpcMux",
	"github.com/urnetwork/sdk/v2026.(*WebsocketDeviceRpcListener).",
	"github.com/urnetwork/sdk/v2026.(*deviceLocalRpcManager).",
	"net/http.(*conn).serve",
}

// The goroutines of the tunnel's side of the rpc, by the functions above.
func scratchDeviceRpcGoroutines() int {
	return scratchDeviceGoroutinesThrough(scratchDeviceRpcServerFunctions...)
}

// The args and a reply of the status calls and the sync the app makes.
func scratchDeviceRpcCallValues(method string) (any, any) {
	switch method {
	case "GetTunnelStarted":
		return RpcNoArg(0), new(bool)
	case "GetContractStatus":
		return RpcNoArg(0), new(*DeviceRemoteContractStatus)
	case "GetWindowStatus":
		return RpcNoArg(0), new(*DeviceRemoteWindowStatus)
	case "GetClientLimitStatus":
		return RpcNoArg(0), new(*ClientLimitStatus)
	case "GetDnsResolverStatus":
		return RpcNoArg(0), new(*DnsResolverStatus)
	case "Sync":
		return &DeviceRemoteSyncRequest{RpcVersion: DeviceRpcVersion}, new(*DeviceRemoteSyncResponse)
	}
	panic("no values for " + method)
}

// The app's end of the reverse rpc: it answers each tunnel change and each
// block action and dns lookup window, whole or a delta, at once and says so on
// its stdout.
type scratchDeviceRpcAppReverse struct {
	notified func(name string)
}

func (self *scratchDeviceRpcAppReverse) TunnelChanged(tunnelStarted bool, _ RpcVoid) error {
	self.notified("TunnelChanged")
	return nil
}

func (self *scratchDeviceRpcAppReverse) BlockActionWindowChanged(window *DeviceRemoteBlockActionWindow, _ RpcVoid) error {
	self.notified("BlockActionWindowChanged")
	return nil
}

// A delta to the window the app holds, which it takes as the app's remote
// does (device_rpc_block_action_window.go).
func (self *scratchDeviceRpcAppReverse) BlockActionWindowDeltaChanged(delta *DeviceRemoteBlockActionWindowDelta, applied *bool) error {
	*applied = true
	self.notified("BlockActionWindowChanged")
	return nil
}

func (self *scratchDeviceRpcAppReverse) DnsLookupWindowChanged(window *DeviceRemoteDnsLookupWindow, _ RpcVoid) error {
	self.notified("DnsLookupWindowChanged")
	return nil
}

// A delta to the dns lookup window the app holds, which it takes as the app's
// remote does (device_rpc_dns_lookup_window.go).
func (self *scratchDeviceRpcAppReverse) DnsLookupWindowDeltaChanged(delta *DeviceRemoteDnsLookupWindowDelta, applied *bool) error {
	*applied = true
	self.notified("DnsLookupWindowChanged")
	return nil
}

// One session the app holds: the forward client, and the reverse server when
// it asked for one (SyncReverse).
type scratchDeviceRpcAppSession struct {
	forward net.Conn
	reverse net.Conn
	client  *deviceRpcClient
}

func (self *scratchDeviceRpcAppSession) close() {
	self.client.Close()
	self.forward.Close()
	self.reverse.Close()
}

// The app process of the rpc tests. It skips unless a tunnel test started it
// (scratchDeviceRpcAppEnv), then reads commands on its stdin until "exit":
//
//	dial                  opens the session the commands below use
//	calls <method> <n>    makes n calls, one after another
//	burst <method> <n>    starts n calls at once and waits for them all
//	reverse <listener>    syncs as the app's remote does, asks for the
//	                      reverse rpc and adds the listener (TunnelChange,
//	                      BlockActionWindowChange or DnsLookupWindowChange)
//	sessions <n>          opens n more sessions, each answering one call,
//	                      and closes those the tunnel refuses
//	close-sessions        closes those
//
// and answers each with one line on its stdout.
func TestMemoryBoundScratchDeviceRpcAppProcess(t *testing.T) {
	configJson := os.Getenv(scratchDeviceRpcAppEnv)
	if configJson == "" {
		t.Skip("the app process of the device rpc bounds; runs only when a tunnel test starts it")
	}
	var config scratchDeviceRpcAppConfig
	if err := json.Unmarshal([]byte(configJson), &config); err != nil {
		t.Fatal(err)
	}
	var outputLock sync.Mutex
	answer := func(format string, a ...any) {
		outputLock.Lock()
		defer outputLock.Unlock()
		fmt.Fprintf(os.Stdout, scratchDeviceRpcAppPrefix+format+"\n", a...)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	dial := func() (*scratchDeviceRpcAppSession, error) {
		dialer := NewWebsocketDeviceRpcDialer(
			requireRemoteAddress(config.HostPort), config.ClientPem, config.ServerCertPem, settings,
		)
		forward, reverse, err := dialer.Dial(ctx)
		if err != nil {
			return nil, err
		}
		return &scratchDeviceRpcAppSession{
			forward: forward,
			reverse: reverse,
			client:  newDeviceRpcClient(forward),
		}, nil
	}
	call := func(session *scratchDeviceRpcAppSession, method string) error {
		args, reply := scratchDeviceRpcCallValues(method)
		return session.client.Call("DeviceLocalRpc."+method, args, reply)
	}

	var session *scratchDeviceRpcAppSession
	sessions := []*scratchDeviceRpcAppSession{}
	defer func() {
		for _, s := range sessions {
			s.close()
		}
		if session != nil {
			session.close()
		}
	}()
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		count := 0
		if 3 <= len(fields) {
			count, _ = strconv.Atoi(fields[2])
		} else if 2 <= len(fields) {
			count, _ = strconv.Atoi(fields[1])
		}
		switch fields[0] {
		case "dial":
			var err error
			session, err = dial()
			if err != nil {
				answer("error dial %s", err)
				continue
			}
			answer("dialed")
		case "calls":
			errorCount := 0
			for range count {
				if err := call(session, fields[1]); err != nil {
					errorCount += 1
				}
			}
			answer("called %d errors", errorCount)
		case "burst":
			done := make(chan *deviceRpcCall, count)
			for range count {
				args, reply := scratchDeviceRpcCallValues(fields[1])
				session.client.Go("DeviceLocalRpc."+fields[1], args, reply, done)
			}
			errorCount := 0
			for range count {
				if c := <-done; c.Error != nil {
					errorCount += 1
				}
			}
			answer("bursted %d errors", errorCount)
		case "reverse":
			// a notification counts and says so under the output lock, so its
			// line comes before the answer of any count that includes it
			notifiedCounts := map[string]int{}
			reverse := &scratchDeviceRpcAppReverse{
				notified: func(name string) {
					outputLock.Lock()
					defer outputLock.Unlock()
					notifiedCounts[name] += 1
					fmt.Fprintf(os.Stdout, scratchDeviceRpcAppPrefix+"notified %s %d\n", name, notifiedCounts[name])
				},
			}
			server := newDeviceRpcServer("DeviceRemoteRpc", reverse, newDeviceRpcMethods(map[string]any{
				"TunnelChanged":                 (*scratchDeviceRpcAppReverse).TunnelChanged,
				"BlockActionWindowChanged":      (*scratchDeviceRpcAppReverse).BlockActionWindowChanged,
				"BlockActionWindowDeltaChanged": (*scratchDeviceRpcAppReverse).BlockActionWindowDeltaChanged,
				"DnsLookupWindowChanged":        (*scratchDeviceRpcAppReverse).DnsLookupWindowChanged,
				"DnsLookupWindowDeltaChanged":   (*scratchDeviceRpcAppReverse).DnsLookupWindowDeltaChanged,
			}))
			go server.ServeConn(session.reverse)
			// the remote's sync says what it takes, the block action and dns
			// lookup windows as deltas among it (DeviceRemote.takeSyncRequest)
			var syncResponse *DeviceRemoteSyncResponse
			syncRequest := &DeviceRemoteSyncRequest{
				RpcVersion:              DeviceRpcVersion,
				BlockActionWindowDeltas: true,
				DnsLookupWindowDeltas:   true,
			}
			if err := session.client.Call("DeviceLocalRpc.Sync", syncRequest, &syncResponse); err != nil {
				answer("error sync %s", err)
				continue
			}
			var void RpcVoid
			if err := session.client.Call("DeviceLocalRpc.SyncReverse", RpcNoArg(0), &void); err != nil {
				answer("error reverse %s", err)
				continue
			}
			if err := session.client.Call("DeviceLocalRpc.Add"+fields[1]+"Listener", connect.NewId(), &void); err != nil {
				answer("error listener %s", err)
				continue
			}
			func() {
				outputLock.Lock()
				defer outputLock.Unlock()
				fmt.Fprintf(os.Stdout, scratchDeviceRpcAppPrefix+"reversed %d\n", notifiedCounts[strings.TrimSuffix(fields[1], "Change")+"Changed"])
			}()
		case "sessions":
			// a session the tunnel refuses (past its bound, with every
			// session live) fails its call, and is closed and counted
			refusedCount := 0
			for range count {
				s, err := dial()
				if err != nil {
					answer("error session %s", err)
					break
				}
				if err := call(s, "GetTunnelStarted"); err != nil {
					s.close()
					refusedCount += 1
					continue
				}
				sessions = append(sessions, s)
			}
			answer("opened %d refused %d", len(sessions), refusedCount)
		case "close-sessions":
			for _, s := range sessions {
				s.close()
			}
			sessions = nil
			answer("closed")
		case "exit":
			answer("bye")
			return
		}
	}
}

// The tunnel's handle on the app process it started.
type scratchDeviceRpcApp struct {
	t       *testing.T
	command *exec.Cmd
	stdin   io.WriteCloser
	answers chan string
	done    chan struct{}
}

// Starts the device's rpc listener as the packet tunnel does (SetRpcServer
// with its own key material on a loopback port) and the app process that
// dials it. The app exits at cleanup.
func scratchDeviceStartRpcApp(t *testing.T, device *DeviceLocal) *scratchDeviceRpcApp {
	t.Helper()
	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	if err != nil {
		t.Fatal(err)
	}
	hostPort := testing_freeHostPort()
	if err := device.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), hostPort); err != nil {
		t.Fatal(err)
	}
	scratchDeviceWaitRpcListening(t, device)
	configJson, err := json.Marshal(&scratchDeviceRpcAppConfig{
		HostPort:      hostPort,
		ClientPem:     keyMaterial.GetClientPem(),
		ServerCertPem: keyMaterial.GetServerCertPem(),
	})
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable,
		"-test.run=^TestMemoryBoundScratchDeviceRpcAppProcess$",
		"-test.v",
		"-test.count=1",
		"-test.timeout=10m",
	)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, scratchDeviceFreshProcessEnv+"=") && !strings.HasPrefix(entry, scratchDeviceRpcAppEnv+"=") {
			command.Env = append(command.Env, entry)
		}
	}
	command.Env = append(command.Env, scratchDeviceRpcAppEnv+"="+string(configJson))
	command.Stderr = io.Discard
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	app := &scratchDeviceRpcApp{
		t:       t,
		command: command,
		stdin:   stdin,
		answers: make(chan string, 1024),
		done:    make(chan struct{}),
	}
	go func() {
		defer close(app.done)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if line, ok := strings.CutPrefix(scanner.Text(), scratchDeviceRpcAppPrefix); ok {
				app.answers <- line
			}
		}
	}()
	t.Cleanup(func() {
		fmt.Fprintf(stdin, "exit\n")
		stdin.Close()
		select {
		case <-app.done:
		case <-time.After(30 * time.Second):
			command.Process.Kill()
		}
		command.Wait()
	})
	return app
}

// Waits until the device's rpc listener holds its port. SetRpcServer returns
// before the listener binds: the rpc manager's goroutine binds it at its
// first accept. The app dials once, as soon as it starts, so a bind that came
// after it was refused. The wait reads the listener's own state, before the
// app starts and before anything is measured; its timeout only names a
// listener that never binds.
func scratchDeviceWaitRpcListening(t *testing.T, device *DeviceLocal) {
	t.Helper()
	var listener *WebsocketDeviceRpcListener
	device.stateLock.Lock()
	if device.deviceLocalRpcManager != nil {
		listener, _ = device.deviceLocalRpcManager.listener.(*WebsocketDeviceRpcListener)
	}
	device.stateLock.Unlock()
	if listener == nil {
		t.Fatal("the device has no websocket rpc listener")
	}
	listening := func() bool {
		listener.stateLock.Lock()
		defer listener.stateLock.Unlock()
		return listener.started
	}
	for deadline := time.Now().Add(30 * time.Second); !listening(); {
		if deadline.Before(time.Now()) {
			t.Fatal("the device's rpc listener did not bind in 30s")
		}
		time.Sleep(time.Millisecond)
	}
}

// Sends a command and waits for its answer, which must match want. The wait
// is the barrier; its timeout only names a stuck app.
func (self *scratchDeviceRpcApp) do(command string, want string) string {
	self.t.Helper()
	fmt.Fprintf(self.stdin, "%s\n", command)
	return self.await(want)
}

// Waits for the app's next answer, which must match want.
func (self *scratchDeviceRpcApp) await(want string) string {
	self.t.Helper()
	return self.awaitSkipping(want, "")
}

// Waits for the app's next answer that matches want, skipping the answers
// before it that match skip; any other answer fails.
func (self *scratchDeviceRpcApp) awaitSkipping(want string, skip string) string {
	self.t.Helper()
	for {
		select {
		case answer := <-self.answers:
			if regexp.MustCompile(want).MatchString(answer) {
				return answer
			}
			if skip != "" && regexp.MustCompile(skip).MatchString(answer) {
				continue
			}
			self.t.Fatalf("the app answered %q, want %q", answer, want)
		case <-self.done:
			self.t.Fatalf("the app exited, want %q", want)
		case <-time.After(2 * time.Minute):
			self.t.Fatalf("the app did not answer, want %q", want)
		}
		return ""
	}
}

// The tunnel's process for an rpc test: the iOS 32/32 device, connected to the
// best available location as a tunnel start restores it, its rpc listener, and
// the app with its session dialed and answered once.
//
// The answer, as the app's remote's first sync gets one, is the session's first
// write in the tunnel, before anything is measured. A session's writer takes
// its 16 KiB scratch at its first write (connect's FramedMessageConn), and one
// that has written nothing takes it at its first keepalive, KeepAliveTimeout
// (5 s) after it was accepted. Reading the heap profile at every allocation
// takes seconds, so without the answer where that keepalive fell, and whose
// cost its scratch was counted in, followed how fast the host ran: on a loaded
// host it fell inside the session TestMemoryBoundScratchDeviceRpcSessionsIos
// opens, 16,384 bytes more than that session costs and past both of its
// ceilings, with the very code they were measured on.
func scratchDeviceRpcTunnel(t *testing.T) (*DeviceLocal, *scratchDeviceRpcApp) {
	t.Helper()
	scratchDeviceProfileEveryAllocation()
	SetMemoryLimit(int64(iosPacketTunnelMemoryTargetByteCount))
	debug.SetGCPercent(gcPercentForPlatform("ios"))
	networkSpace := scratchDeviceNewSpace(t)
	device := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), nil)
	device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})
	app := scratchDeviceStartRpcApp(t, device)
	app.do("dial", "^dialed$")
	app.do("calls GetTunnelStarted 1", "^called 0 errors$")
	return device, app
}

// The tunnel's rpc allocations while run runs, per count, with the sites, and
// the bytes of the pool arrays left out of them.
//
// A collection empties every sync.Pool, and a pool's next use makes its
// per-processor array again (sync.(*Pool).pinSlow), such as the tls record
// buffers' and gob encoder buffers' pools on the rpc's path. That is the
// collection's cost, not a call's, and how many collections fall in the
// window follows the host's speed, not the calls: the tunnel's test process
// runs over the 32 MiB it sets as its limit (28 to 40 MiB live), so it
// collects back to back, 3 to 11 times in a window of 200 status calls that
// passed on a loaded host. Counted, the arrays were 712 to 1,800 bytes of a
// window that passed and 3,160 to 3,816 of one that failed, GetTunnelStarted
// at 169 to 173 bytes a call against its ceiling of 166. Without them it
// cost 149 to 154, what its ceiling was measured at (151), so the arrays are
// left out and the ceilings stay as they were. A pool's other allocations
// stay counted: its New, and the buffers a call takes again after a
// collection. What this does not see is the array of a pool made new for
// every call.
func scratchDeviceRpcMeasure(count int, run func()) (byteCount float64, objectCount float64, sites []*scratchDeviceAllocSite, poolArrayByteCount int64) {
	before := scratchDeviceReadAllocProfile()
	run()
	after := scratchDeviceReadAllocProfile()
	for _, site := range scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)), scratchDeviceRpcServerFunctions...) {
		if scratchDeviceStackHas(site.functions, "sync.(*Pool).pinSlow") {
			poolArrayByteCount += site.allocBytes
		} else {
			sites = append(sites, site)
		}
	}
	allocBytes, allocObjects, _ := scratchDeviceSitesSum(sites)
	return float64(allocBytes) / float64(count), float64(allocObjects) / float64(count), sites, poolArrayByteCount
}

// The status calls and the sync, each made 200 times after 20 to warm the
// session: the bytes the tunnel allocates for one call stay under the call's
// ceiling. A call starts no goroutine: the tunnel
// has as many rpc goroutines after the calls as before.
//
// Each call has a test and a fresh process of its own: a process gets five
// minutes, and on a busy machine the reads of the allocation profile around
// all six calls took longer.
func TestMemoryBoundScratchDeviceRpcGetTunnelStartedCallIos(t *testing.T) {
	scratchDeviceRequireRpcCallCeiling(t, "GetTunnelStarted", 151)
}

func TestMemoryBoundScratchDeviceRpcGetContractStatusCallIos(t *testing.T) {
	scratchDeviceRequireRpcCallCeiling(t, "GetContractStatus", 169)
}

func TestMemoryBoundScratchDeviceRpcGetWindowStatusCallIos(t *testing.T) {
	scratchDeviceRequireRpcCallCeiling(t, "GetWindowStatus", 988)
}

func TestMemoryBoundScratchDeviceRpcGetClientLimitStatusCallIos(t *testing.T) {
	scratchDeviceRequireRpcCallCeiling(t, "GetClientLimitStatus", 224)
}

func TestMemoryBoundScratchDeviceRpcGetDnsResolverStatusCallIos(t *testing.T) {
	scratchDeviceRequireRpcCallCeiling(t, "GetDnsResolverStatus", 240)
}

func TestMemoryBoundScratchDeviceRpcSyncCallIos(t *testing.T) {
	scratchDeviceRequireRpcCallCeiling(t, "Sync", 17756)
}

func scratchDeviceRequireRpcCallCeiling(t *testing.T, method string, measuredByteCount float64) {
	t.Helper()
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	_, app := scratchDeviceRpcTunnel(t)
	const warmCount = 20
	const count = 200
	app.do(fmt.Sprintf("calls %s %d", method, warmCount), "^called 0 errors$")
	goroutinesBefore := scratchDeviceRpcGoroutines()
	byteCount, objectCount, sites, poolArrayByteCount := scratchDeviceRpcMeasure(count, func() {
		app.do(fmt.Sprintf("calls %s %d", method, count), "^called 0 errors$")
	})
	goroutinesAfter := scratchDeviceRpcGoroutines()
	t.Logf("%s: %.1f bytes and %.1f objects a call (%d bytes of pool arrays left out); goroutines %d before, %d after; top call sites:\n%s",
		method, byteCount, objectCount, poolArrayByteCount, goroutinesBefore, goroutinesAfter,
		scratchDeviceTopCallSites(sites, 20))
	judgeScratchDeviceCeiling(t, "a call of "+method+" in the tunnel", byteCount, measuredByteCount)
	if goroutinesBefore < goroutinesAfter {
		t.Errorf("%s left %d rpc goroutines", method, goroutinesAfter-goroutinesBefore)
	}
}

// A burst from the app: 32 status calls at once (the session's receive queue
// holds 32 frames), 16 times over. The tunnel serves them one at a time, so
// the burst holds no goroutine of its own and leaves the heap where it was:
// what the burst costs is the calls' garbage, the same bytes a call as one
// at a time, under the same ceiling.
func TestMemoryBoundScratchDeviceRpcStatusBurstIos(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	_, app := scratchDeviceRpcTunnel(t)
	const burstCount = 32
	const rounds = 16
	app.do(fmt.Sprintf("burst GetWindowStatus %d", burstCount), "^bursted 0 errors$")
	goroutinesBefore := scratchDeviceRpcGoroutines()
	byteCount, objectCount, sites, _ := scratchDeviceRpcMeasure(burstCount*rounds, func() {
		for range rounds {
			app.do(fmt.Sprintf("burst GetWindowStatus %d", burstCount), "^bursted 0 errors$")
		}
	})
	goroutinesAfter := scratchDeviceRpcGoroutines()
	_, _, inUse := scratchDeviceSitesSum(sites)
	t.Logf("burst of %d, %d times: %s and %.1f objects a call, %d bytes of it in use after; rpc goroutines %d before, %d after; top call sites:\n%s",
		burstCount, rounds, scratchDeviceKib(byteCount), objectCount, inUse,
		goroutinesBefore, goroutinesAfter, scratchDeviceTopCallSites(sites, 10))
	if goroutinesBefore < goroutinesAfter {
		t.Errorf("the bursts left %d rpc goroutines", goroutinesAfter-goroutinesBefore)
	}
	judgeScratchDeviceCeiling(t, fmt.Sprintf("a call of a burst of %d in the tunnel", burstCount), byteCount, 1009)
}

// The tunnel's change notifications to the app: 200 tunnel changes, each
// delivered and answered before the next. A notification stays under its
// ceiling.
func TestMemoryBoundScratchDeviceRpcNotificationsIos(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	device, app := scratchDeviceRpcTunnel(t)
	fmt.Fprintf(app.stdin, "reverse TunnelChange\n")
	// the notifications of the listener's first report come before the answer
	reversed := app.awaitSkipping("^reversed [0-9]+$", "^notified TunnelChanged [0-9]+$")
	notifiedCount, _ := strconv.Atoi(strings.TrimPrefix(reversed, "reversed "))
	notify := func() {
		device.SetTunnelStarted(!device.GetTunnelStarted())
		notifiedCount += 1
		app.await(fmt.Sprintf("^notified TunnelChanged %d$", notifiedCount))
	}
	for range 20 {
		notify()
	}
	const count = 200
	byteCount, objectCount, sites, _ := scratchDeviceRpcMeasure(count, func() {
		for range count {
			notify()
		}
	})
	t.Logf("a tunnel change notification: %s and %.1f objects; top call sites:\n%s",
		scratchDeviceKib(byteCount), objectCount, scratchDeviceTopCallSites(sites, 10))
	judgeScratchDeviceCeiling(t, "a notification in the tunnel", byteCount, 388)
}

// The sessions the tunnel serves at once (deviceRpcSettings.MaxSessionCount
// at its 32 MiB): the app's one remote's and the one that replaces it while
// the old goes silent, or a few remotes at once.
const scratchDeviceRpcSessionBound = 4

// The sessions the app opens: one costs the tunnel its rpc state and the
// goroutines that serve it, so 16 sessions held open (an app that reconnects
// while its old sessions wait for the keepalive to reap them) held 16 times
// that while the tunnel accepted every session it was asked for. Bounded
// (deviceRpcSettings.MaxSessionCount), the tunnel holds at most
// scratchDeviceRpcSessionBound sessions' heap and goroutines however many the
// app opened: the app's sessions here stay live, so those past the bound are
// refused. What one session allocates and keeps stays under its ceilings, and
// what the sessions may queue together is the budget the device counts.
func TestMemoryBoundScratchDeviceRpcSessionsIos(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	device, app := scratchDeviceRpcTunnel(t)
	const sessionCount = 16
	app.do("sessions 1", "^opened 1 refused 0$")
	app.do("close-sessions", "^closed$")
	beforeProfile := scratchDeviceReadAllocProfile()
	before := scratchDeviceSettledRuntime()
	beforeGoroutines := scratchDeviceRpcGoroutines()
	app.do("sessions 1", "^opened 1 refused 0$")
	one := scratchDeviceSettledRuntime()
	oneGoroutines := scratchDeviceRpcGoroutines() - beforeGoroutines
	oneProfile := scratchDeviceReadAllocProfile()
	opened := app.do(fmt.Sprintf("sessions %d", sessionCount-1), "^opened [0-9]+ refused [0-9]+$")
	all := scratchDeviceSettledRuntime()
	allGoroutines := scratchDeviceRpcGoroutines() - beforeGoroutines
	allProfile := scratchDeviceReadAllocProfile()

	oneSites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(oneProfile.since(beforeProfile)), scratchDeviceRpcServerFunctions...)
	oneAllocBytes, _, oneInUse := scratchDeviceSitesSum(oneSites)
	allSites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(allProfile.since(beforeProfile)), scratchDeviceRpcServerFunctions...)
	_, _, allInUse := scratchDeviceSitesSum(allSites)
	t.Logf("one session: allocated %s, %s in use, heap live %+d, stacks %+d, %d goroutines; top call sites:\n%s",
		scratchDeviceKib(float64(oneAllocBytes)), scratchDeviceKib(float64(oneInUse)),
		int64(one.heapLiveByteCount)-int64(before.heapLiveByteCount),
		int64(one.stackByteCount)-int64(before.stackByteCount), oneGoroutines,
		scratchDeviceTopCallSites(oneSites, 12))
	t.Logf("%d sessions (%s): %s in use, stacks %+d, %d goroutines",
		sessionCount, opened, scratchDeviceKib(float64(allInUse)),
		int64(all.stackByteCount)-int64(before.stackByteCount), allGoroutines)
	app.do("close-sessions", "^closed$")

	if scratchDeviceRpcSessionBound*oneGoroutines < allGoroutines {
		t.Errorf("%d sessions hold %d goroutines, one holds %d: past %d sessions' worth, the goroutines grow with the sessions",
			sessionCount, allGoroutines, oneGoroutines, scratchDeviceRpcSessionBound)
	}
	if scratchDeviceRpcSessionBound*oneInUse < allInUse {
		t.Errorf("%d sessions keep %d bytes, one keeps %d: past %d sessions' worth, the heap grows with the sessions",
			sessionCount, allInUse, oneInUse, scratchDeviceRpcSessionBound)
	}
	judgeScratchDeviceCeiling(t, "opening a session", float64(oneAllocBytes), 125088)
	judgeScratchDeviceCeiling(t, "keeping a session open", float64(oneInUse), 53416)
	settings := newDeviceLocalRpcSettings(device)
	usage := device.MemoryUsed()
	if queued := 2 * settings.MuxDeviceMaxQueuedBytes; queued <= 0 || usage.RpcQueueBudgetByteCount != queued {
		t.Errorf("the sessions may queue %d bytes together, and the device counts a budget of %d", queued, usage.RpcQueueBudgetByteCount)
	}
}

// The block action window the app's split rules screen follows, sent to the
// app at each epoch that changes it: with the window full (256 actions, each
// at the iOS cap of 16 addresses and 16 names), 100 epochs of one new action,
// each delivered and answered before the next. The app syncs as its remote
// does, so the notification is the epoch's change, not the whole window
// (device_rpc_block_action_window.go). The tunnel's bytes an epoch, its own
// list of the window and the notification's conversion and encoding, stay under
// the epoch's ceiling.
func TestMemoryBoundScratchDeviceRpcBlockActionWindowNotificationsIos(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	device, app := scratchDeviceRpcTunnel(t)
	fmt.Fprintf(app.stdin, "reverse BlockActionWindowChange\n")
	reversed := app.awaitSkipping("^reversed [0-9]+$", "^notified BlockActionWindowChanged [0-9]+$")
	notifiedCount, _ := strconv.Atoi(strings.TrimPrefix(reversed, "reversed "))
	clusterIps := []netip.Addr{}
	clusterHosts := []string{}
	for i := range 32 {
		clusterIps = append(clusterIps, netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
		clusterHosts = append(clusterHosts, fmt.Sprintf("n%02d.cluster.example", i))
	}
	epoch := func() {
		device.updateBlockActions([]*connect.BlockAction{{
			Time:        time.Now(),
			Ips:         clusterIps,
			Hosts:       clusterHosts,
			PacketCount: 1,
			ByteCount:   1500,
		}})
		notifiedCount += 1
		app.await(fmt.Sprintf("^notified BlockActionWindowChanged %d$", notifiedCount))
	}
	limit := device.settings.BlockActionWindowMaxCount
	for range limit {
		epoch()
	}
	const count = 100
	before := scratchDeviceReadAllocProfile()
	for range count {
		epoch()
	}
	after := scratchDeviceReadAllocProfile()
	sites := scratchDeviceWithoutHelpers(after.since(before))
	rpcSites := scratchDeviceSitesThrough(sites, scratchDeviceRpcServerFunctions...)
	epochSites := scratchDeviceSitesThrough(sites,
		append([]string{"github.com/urnetwork/sdk/v2026.(*DeviceLocal).updateBlockActions"}, scratchDeviceRpcServerFunctions...)...)
	rpcBytes, _, _ := scratchDeviceSitesSum(rpcSites)
	epochBytes, epochObjects, _ := scratchDeviceSitesSum(epochSites)
	t.Logf("a block action epoch with %d in the window and the app listening: %s and %.0f objects, %s of it the notification; top call sites:\n%s",
		limit, scratchDeviceKib(float64(epochBytes)/count), float64(epochObjects)/count,
		scratchDeviceKib(float64(rpcBytes)/count), scratchDeviceTopCallSites(epochSites, 10))
	judgeScratchDeviceCeiling(t, "a block action epoch with the app listening", float64(epochBytes)/count, 5069)
}

// The dns lookup window the app's dns screen follows, sent to the app at each
// lookup epoch that changes it: with the window full (256 lookups, each at the
// iOS cap of 8 addresses), 100 epochs of one new lookup, each delivered and
// answered before the next. The app syncs as its remote does, so the
// notification is the epoch's change, not the whole window
// (device_rpc_dns_lookup_window.go). The tunnel's bytes an epoch, its own
// window and the notification's conversion and encoding, stay under the epoch's
// ceiling.
func TestMemoryBoundScratchDeviceRpcDnsLookupWindowNotificationsIos(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	device, app := scratchDeviceRpcTunnel(t)
	fmt.Fprintf(app.stdin, "reverse DnsLookupWindowChange\n")
	reversed := app.awaitSkipping("^reversed [0-9]+$", "^notified DnsLookupWindowChanged [0-9]+$")
	notifiedCount, _ := strconv.Atoi(strings.TrimPrefix(reversed, "reversed "))
	addrs := []netip.Addr{}
	for i := range 16 {
		addrs = append(addrs, netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}))
	}
	lookupIndex := 0
	epoch := func() {
		lookupIndex += 1
		device.updateDnsLookups([]*connect.DnsLookup{{
			Time:        time.Now(),
			Name:        fmt.Sprintf("l%08d.window.example", lookupIndex),
			Answered:    true,
			Addrs:       addrs,
			AnswerCount: len(addrs),
			Source:      connect.DnsLookupSourceResolver,
		}})
		notifiedCount += 1
		app.await(fmt.Sprintf("^notified DnsLookupWindowChanged %d$", notifiedCount))
	}
	limit := device.settings.BlockActionWindowMaxCount
	for range limit {
		epoch()
	}
	const count = 100
	before := scratchDeviceReadAllocProfile()
	for range count {
		epoch()
	}
	after := scratchDeviceReadAllocProfile()
	sites := scratchDeviceWithoutHelpers(after.since(before))
	rpcSites := scratchDeviceSitesThrough(sites, scratchDeviceRpcServerFunctions...)
	epochSites := scratchDeviceSitesThrough(sites,
		append([]string{"github.com/urnetwork/sdk/v2026.(*DeviceLocal).updateDnsLookups"}, scratchDeviceRpcServerFunctions...)...)
	rpcBytes, _, _ := scratchDeviceSitesSum(rpcSites)
	epochBytes, epochObjects, _ := scratchDeviceSitesSum(epochSites)
	t.Logf("a dns lookup epoch with %d in the window and the app listening: %s and %.0f objects, %s of it the notification; top call sites:\n%s",
		limit, scratchDeviceKib(float64(epochBytes)/count), float64(epochObjects)/count,
		scratchDeviceKib(float64(rpcBytes)/count), scratchDeviceTopCallSites(epochSites, 10))
	judgeScratchDeviceCeiling(t, "a dns lookup epoch with the app listening", float64(epochBytes)/count, 3778)
}
