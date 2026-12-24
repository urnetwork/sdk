package sdk

// The block action window the app's split rules screen follows, sent over the
// device rpc at each block action epoch (device_rpc_block_action_window.go).
// The device and the app's remote are the production pair over a loopback
// rpc listener with its own key material, as the packet tunnel starts it
// (SetRpcServer), and the remote's dialer counts the bytes the remote reads
// on its reverse stream: what the device sends the app. The window is full,
// at the iOS policy's count and per-action caps, as on a phone in the
// foreground. Each count is between barriers: the remote's listener has the
// window the device holds.

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A dialer that counts what the remote reads on the reverse stream.
type testingBlockActionWindowDialer struct {
	*WebsocketDeviceRpcDialer
	reverseByteCount atomic.Int64
}

func (self *testingBlockActionWindowDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	forward, reverse, err := self.WebsocketDeviceRpcDialer.Dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	return forward, &testingBlockActionWindowReadCountConn{Conn: reverse, byteCount: &self.reverseByteCount}, nil
}

type testingBlockActionWindowReadCountConn struct {
	net.Conn
	byteCount *atomic.Int64
}

func (self *testingBlockActionWindowReadCountConn) Read(b []byte) (int, error) {
	n, err := self.Conn.Read(b)
	self.byteCount.Add(int64(n))
	return n, err
}

// The remote's listener: the last window it heard, as the rpc form, and how
// many it heard.
type testingBlockActionWindowListener struct {
	stateLock sync.Mutex
	window    *BlockActionWindowRpc
	count     int
}

func (self *testingBlockActionWindowListener) BlockActionWindowChanged(blockActionWindow *BlockActionWindow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.window = newBlockActionWindowRpc(blockActionWindow)
	self.count += 1
}

func (self *testingBlockActionWindowListener) heard() (*BlockActionWindowRpc, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.window, self.count
}

// The remote's tunnel listener, the barrier that follows a window the device
// does not send.
type testingBlockActionWindowTunnelListener struct {
	count atomic.Int64
}

func (self *testingBlockActionWindowTunnelListener) TunnelChanged(tunnelStarted bool) {
	self.count.Add(1)
}

type testingBlockActionWindowPair struct {
	t                *testing.T
	device           *DeviceLocal
	remote           *DeviceRemote
	dialer           *testingBlockActionWindowDialer
	listener         *testingBlockActionWindowListener
	tunnelListener   *testingBlockActionWindowTunnelListener
	actionIndex      int
	windowMaxCount   int
	actionValueCount int
}

// A device at the iOS window settings (256 actions, 16 addresses and 16
// names an action) with its rpc listener, and the app's remote synced to it
// with a block action window listener and a tunnel listener.
func newTestingBlockActionWindowPair(t *testing.T) *testingBlockActionWindowPair {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	settings := testDeviceLocalSettingsRpc()
	settings.EnableRpc = false
	settings.BlockActionWindowMaxCount = 256
	settings.blockActionMaxIpCount = 16
	settings.blockActionMaxHostCount = 16
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, settings, clientId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	if err != nil {
		t.Fatal(err)
	}
	hostPort := testing_freeHostPort()
	if err := device.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), hostPort); err != nil {
		t.Fatal(err)
	}

	rpcSettings := defaultDeviceRpcSettings()
	rpcSettings.DisableLogging = true
	dialer := &testingBlockActionWindowDialer{
		WebsocketDeviceRpcDialer: NewWebsocketDeviceRpcDialer(
			requireRemoteAddress(hostPort), keyMaterial.GetClientPem(), keyMaterial.GetServerCertPem(), rpcSettings,
		),
	}
	remote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, rpcSettings, clientId, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	remote.Sync()
	if !remote.waitForSync(15 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	pair := &testingBlockActionWindowPair{
		t:                t,
		device:           device,
		remote:           remote,
		dialer:           dialer,
		listener:         &testingBlockActionWindowListener{},
		tunnelListener:   &testingBlockActionWindowTunnelListener{},
		windowMaxCount:   settings.BlockActionWindowMaxCount,
		actionValueCount: settings.blockActionMaxIpCount,
	}
	blockActionSub := remote.AddBlockActionWindowChangeListener(pair.listener)
	t.Cleanup(blockActionSub.Close)
	tunnelSub := remote.AddTunnelChangeListener(pair.tunnelListener)
	t.Cleanup(tunnelSub.Close)
	testingDeviceRemoteWritesDelivered(t, remote)
	return pair
}

// count new actions for an epoch, each a cluster at the per-action caps.
func (self *testingBlockActionWindowPair) actions(count int) []*connect.BlockAction {
	blockActions := []*connect.BlockAction{}
	for range count {
		self.actionIndex += 1
		ips := []netip.Addr{}
		hosts := []string{}
		for i := range self.actionValueCount {
			ips = append(ips, netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
			hosts = append(hosts, fmt.Sprintf("n%02d.cluster%d.example", i, self.actionIndex))
		}
		blockActions = append(blockActions, &connect.BlockAction{
			Time:        time.Now(),
			Ips:         ips,
			Hosts:       hosts,
			PacketCount: 1,
			ByteCount:   1500,
		})
	}
	return blockActions
}

// The barrier: the remote's listener has the window the device holds.
func (self *testingBlockActionWindowPair) awaitRemoteWindow() *BlockActionWindowRpc {
	self.t.Helper()
	want := newBlockActionWindowRpc(self.device.GetBlockActions())
	var heard *BlockActionWindowRpc
	if !testing_waitFor(30*time.Second, func() bool {
		heard, _ = self.listener.heard()
		return reflect.DeepEqual(heard, want)
	}) {
		self.t.Fatalf("the remote did not hear the device's window of %d actions (heard %d)", len(want.BlockActions), len(heard.BlockActions))
	}
	return heard
}

// Fills the window with epochs of 32 actions, each heard before the next.
func (self *testingBlockActionWindowPair) fill() {
	self.t.Helper()
	for range self.windowMaxCount / 32 {
		self.device.updateBlockActions(self.actions(32))
		self.awaitRemoteWindow()
	}
	if window := self.awaitRemoteWindow(); len(window.BlockActions) != self.windowMaxCount {
		self.t.Fatalf("the window holds %d actions, want %d", len(window.BlockActions), self.windowMaxCount)
	}
}

// The bytes the remote read on its reverse stream while run ran.
func (self *testingBlockActionWindowPair) measure(run func()) int64 {
	before := self.dialer.reverseByteCount.Load()
	run()
	return self.dialer.reverseByteCount.Load() - before
}

// A tunnel change notification, heard: what it costs on the reverse stream
// is the barrier's own share of a reading.
func (self *testingBlockActionWindowPair) tunnelChange() {
	self.t.Helper()
	heardCount := self.tunnelListener.count.Load()
	self.device.SetTunnelStarted(!self.device.GetTunnelStarted())
	if !testing_waitFor(30*time.Second, func() bool {
		return heardCount < self.tunnelListener.count.Load()
	}) {
		self.t.Fatal("the remote did not hear the tunnel change")
	}
}

// What one action at the iOS caps (16 addresses, 16 names) may cost on the
// reverse stream: it encodes to about 0.6 KB, and the call that carries it
// to under 0.1 KB more. The whole window is 256 actions, about 160 KB.
const testingBlockActionWindowActionByteBound = 1024

// An epoch whose window has nothing new for the app, with the window full,
// sends at most this. It sends nothing; the tunnel change that follows it,
// its barrier, is subtracted at its own cost, and the barrier's call header
// may take a byte or two more as its sequence number grows.
const testingBlockActionWindowNoChangeByteBound = 8

// An epoch that leaves the window as the app has it sends nothing: the
// device's window with no new action (an epoch whose actions are already
// out of the window, or a repeat of the last window) costs the reverse
// stream no bytes, where the whole window, 256 actions at the iOS caps,
// was sent again.
func TestDeviceRpcBlockActionWindowEpochWithNoChangeSendsNothing(t *testing.T) {
	pair := newTestingBlockActionWindowPair(t)
	pair.fill()
	// warm the barrier's encoding
	pair.tunnelChange()
	pair.tunnelChange()

	tunnelByteCount := pair.measure(pair.tunnelChange)
	_, heardBefore := pair.listener.heard()
	byteCount := pair.measure(func() {
		pair.device.updateBlockActions(nil)
		pair.tunnelChange()
	})
	window, heardAfter := pair.listener.heard()
	noChangeByteCount := byteCount - tunnelByteCount
	t.Logf("an epoch with no change and the window full (%d): %d bytes to the app (the barrier %d)",
		len(window.BlockActions), noChangeByteCount, tunnelByteCount)
	if testingBlockActionWindowNoChangeByteBound < noChangeByteCount {
		t.Errorf("an epoch with no change sent %d bytes to the app, over %d", noChangeByteCount, testingBlockActionWindowNoChangeByteBound)
	}
	if heardBefore != heardAfter {
		t.Errorf("the app heard %d windows for an epoch with no change", heardAfter-heardBefore)
	}
	if !reflect.DeepEqual(window, newBlockActionWindowRpc(pair.device.GetBlockActions())) {
		t.Errorf("the app's window is not the device's")
	}
}

// An epoch that adds actions to the full window sends the app those actions
// and how many of the oldest left: at most an action's bound for each new
// action, where the whole window was sent again. The app's window is the
// device's after each.
func TestDeviceRpcBlockActionWindowEpochSendsOnlyItsChange(t *testing.T) {
	pair := newTestingBlockActionWindowPair(t)
	pair.fill()
	// warm: an epoch's first encoding on the stream carries its types
	pair.device.updateBlockActions(pair.actions(1))
	pair.awaitRemoteWindow()

	for _, newCount := range []int{1, 1, 4, 16} {
		byteCount := pair.measure(func() {
			pair.device.updateBlockActions(pair.actions(newCount))
			pair.awaitRemoteWindow()
		})
		window, _ := pair.listener.heard()
		t.Logf("an epoch of %d new actions with the window full (%d): %d bytes to the app", newCount, len(window.BlockActions), byteCount)
		if bound := int64(newCount * testingBlockActionWindowActionByteBound); bound < byteCount {
			t.Errorf("an epoch of %d new actions sent %d bytes to the app, over %d", newCount, byteCount, bound)
		}
		if len(window.BlockActions) != pair.windowMaxCount {
			t.Errorf("the app's window holds %d actions, want %d", len(window.BlockActions), pair.windowMaxCount)
		}
	}
}
