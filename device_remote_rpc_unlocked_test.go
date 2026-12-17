// A DeviceRemote never holds stateLock across its rpc
// (device_remote_rpc_unlocked.go): the getters an app calls on its main thread
// answer while a write's rpc is in flight, while an api request is being sent,
// and while the run loop waits to reach the device process.
//
// The apple app makes about 50 of these calls on its main thread at launch; one
// that waited for another's rpc waited as long as the tunnel extension took to
// answer it.
//
// The orderings are barriers: a write or a request held in a fake device
// service, a dial held in the dialer. Timers only bound a broken run.
package sdk

import (
	"context"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Bounds a broken run; a passing run never waits for it.
var deviceRemoteUnlockedTestGuard = testingScaled(5 * time.Second)

// A device service whose write and api request are held until released, and
// whose reads answer at once.
type heldDeviceRpc struct {
	entered chan struct{}
	release chan struct{}
}

func (self *heldDeviceRpc) hold() {
	close(self.entered)
	<-self.release
}

func (self *heldDeviceRpc) SetTunnelStarted(_ bool, _ RpcVoid) error {
	self.hold()
	return nil
}

func (self *heldDeviceRpc) HttpPostRaw(_ *DeviceRemoteHttpRequest, _ RpcVoid) error {
	self.hold()
	return nil
}

func (self *heldDeviceRpc) GetConnectEnabled(_ RpcNoArg, connectEnabled *bool) error {
	*connectEnabled = true
	return nil
}

func (self *heldDeviceRpc) GetProvidePaused(_ RpcNoArg, providePaused *bool) error {
	*providePaused = true
	return nil
}

// A remote with a live service to backend, as after a sync.
func newHeldDeviceRpcRemote(t *testing.T) (*DeviceRemote, *heldDeviceRpc, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	clientConn, serverConn := net.Pipe()
	backend := &heldDeviceRpc{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	server := rpc.NewServer()
	if err := server.RegisterName("DeviceLocalRpc", backend); err != nil {
		t.Fatal(err)
	}
	go server.ServeConn(serverConn)
	service := &rpcClientWithTimeout{
		ctx:         ctx,
		log:         connect.NewNoopLogger(),
		timeout:     time.Minute,
		closeClient: clientConn.Close,
		client:      newDeviceRpcClient(clientConn),
	}
	settings := defaultDeviceRpcSettings()
	settings.RequireRemoteApi = true
	remote := &DeviceRemote{
		ctx:                  ctx,
		log:                  connect.NewNoopLogger(),
		settings:             settings,
		service:              service,
		remoteConnected:      true,
		httpResponseChannels: map[connect.Id]chan *DeviceRemoteHttpResponse{},
	}
	// what the remote knows of the device, as from its sync: the getters
	// answer it (device_remote_getter_read.go)
	remote.lastKnownState.ConnectEnabled.Set(true)
	remote.lastKnownState.ProvidePaused.Set(true)
	release := sync.OnceFunc(func() {
		close(backend.release)
	})
	t.Cleanup(func() {
		release()
		cancel()
		service.Close()
		serverConn.Close()
		// the getters' reads end with the service
		remote.backgroundWorkers.Wait()
	})
	return remote, backend, release
}

func waitDeviceRemoteUnlocked(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(deviceRemoteUnlockedTestGuard):
		t.Fatal(what)
	}
}

// What a getter on the app's main thread needs while the held call is in
// flight: stateLock free, and the getters answering.
func requireDeviceRemoteGettersAnswer(t *testing.T, remote *DeviceRemote, held string) {
	t.Helper()
	if !remote.stateLock.TryLock() {
		t.Fatalf("%s held stateLock: every getter waited for it", held)
	}
	remote.stateLock.Unlock()

	answered := make(chan struct{})
	var connectEnabled, providePaused bool
	var clientJwt string
	go func() {
		defer close(answered)
		connectEnabled = remote.GetConnectEnabled()
		providePaused = remote.GetProvidePaused()
		clientJwt = remote.GetClientJwt()
	}()
	waitDeviceRemoteUnlocked(t, answered, "the getters waited for "+held)
	if !connectEnabled || !providePaused || clientJwt != "" {
		t.Fatalf("getters answered connectEnabled=%t providePaused=%t clientJwt=%q", connectEnabled, providePaused, clientJwt)
	}
}

// The write returns at once, its rpc made on the remote's writer
// (device_remote_write_queue.go), pending until the device service answers it.
func TestDeviceRemoteGettersAnswerWhileAWriteRpcIsInFlight(t *testing.T) {
	remote, backend, release := newHeldDeviceRpcRemote(t)

	written := make(chan struct{})
	go func() {
		defer close(written)
		remote.SetTunnelStarted(true)
	}()
	waitDeviceRemoteUnlocked(t, backend.entered, "the write never reached the device service")
	waitDeviceRemoteUnlocked(t, written, "the write waited for the device service's answer")

	requireDeviceRemoteGettersAnswer(t, remote, "a write's rpc")
	func() {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		if !remote.state.TunnelStarted.Get(false) {
			t.Fatal("the write the device service holds is not pending, so the getter does not answer it")
		}
	}()

	release()
	testingDeviceRemoteWritesDelivered(t, remote)
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	if remote.state.TunnelStarted.IsSet || !remote.lastKnownState.TunnelStarted.Get(false) {
		t.Fatalf("the delivered write: pending=%t lastKnown=%t, want delivered and known",
			remote.state.TunnelStarted.IsSet, remote.lastKnownState.TunnelStarted.Get(false))
	}
}

func TestDeviceRemoteGettersAnswerWhileAnApiRequestIsSent(t *testing.T) {
	remote, backend, release := newHeldDeviceRpcRemote(t)

	type result struct {
		body []byte
		err  error
	}
	requested := make(chan result, 1)
	go func() {
		body, err := remote.httpPostRaw(t.Context(), "https://api.invalid/status", []byte(`{}`), "")
		requested <- result{body, err}
	}()
	waitDeviceRemoteUnlocked(t, backend.entered, "the api request never reached the device service")

	requireDeviceRemoteGettersAnswer(t, remote, "an api request's rpc")

	// the response the device process sends may overtake the rpc's own reply:
	// the request is registered before it goes out
	remote.stateLock.Lock()
	var requestId connect.Id
	for id := range remote.httpResponseChannels {
		requestId = id
	}
	registered := len(remote.httpResponseChannels)
	remote.stateLock.Unlock()
	if registered != 1 {
		t.Fatalf("%d api requests registered while the request was sent, want 1", registered)
	}
	remote.httpResponse(newDeviceRemoteHttpResponseWithLimit(requestId, []byte("ok"), nil, 1024))
	release()

	select {
	case got := <-requested:
		if got.err != nil || string(got.body) != "ok" {
			t.Fatalf("api response: body=%q err=%v", got.body, got.err)
		}
	case <-time.After(deviceRemoteUnlockedTestGuard):
		t.Fatal("the api request did not return its response")
	}
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	if len(remote.httpResponseChannels) != 0 {
		t.Fatal("the api request's registration leaked")
	}
}

// A dialer whose dial is held until released or canceled.
type heldDeviceRpcDialer struct {
	enterOnce sync.Once
	entered   chan struct{}
	release   chan struct{}
}

func (self *heldDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	self.enterOnce.Do(func() {
		close(self.entered)
	})
	select {
	case <-self.release:
	case <-ctx.Done():
	}
	return nil, nil, context.Canceled
}

func TestDeviceRemoteGettersAnswerWhileTheRunLoopWaitsToReconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	dialer := &heldDeviceRpcDialer{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	settings := defaultDeviceRpcSettings()
	remote := &DeviceRemote{
		ctx:              ctx,
		log:              connect.NewNoopLogger(),
		settings:         settings,
		reconnectMonitor: connect.NewMonitor(),
		dialer:           dialer,
		dialerChanged:    make(chan struct{}),
	}
	remote.state.ProvidePaused.Set(true)
	remote.lastKnownState.ConnectEnabled.Set(true)
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		remote.run()
	}()
	t.Cleanup(func() {
		cancel()
		<-ran
	})
	waitDeviceRemoteUnlocked(t, dialer.entered, "the run loop never dialed")

	// no live service: the getters answer the pending write and the last
	// known state
	requireDeviceRemoteGettersAnswer(t, remote, "the run loop's dial")
}

// The live service's rpc is made by deviceRemoteRpc, which releases stateLock.
// An rpc on self.service, with closeService as its cleanup, is made under
// stateLock, and every getter waits for it: the first conversion missed five,
// in three files it did not look in, and this check then missed the window
// monitor's, whose type argument holds brackets of its own
// (rpcCall[map[connect.Id]bool]): a getter waited for it while a connect view
// opened its grid.
func TestDeviceRemoteMakesNoRpcUnderStateLock(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	lockedRpc := regexp.MustCompile(`rpcCall\w*(?:\[[^()]*?\])?\(\s*self\.service\b`)
	for _, call := range []string{
		"rpcCall[map[connect.Id]bool](self.service, ",
		"rpcCallNoArg[*DeviceRemoteContractStatus](\n\t\tself.service, ",
		"rpcCallVoid(self.service, ",
	} {
		if !lockedRpc.MatchString(call) {
			t.Fatalf("the check misses %q", call)
		}
	}
	checked := 0
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		checked += 1
		for _, at := range lockedRpc.FindAllIndex(source, -1) {
			line := 1 + strings.Count(string(source[:at[0]]), "\n")
			t.Errorf("%s:%d makes an rpc under stateLock: use deviceRemoteRpc", path, line)
		}
	}
	if checked == 0 {
		t.Fatal("no source to check")
	}
}
