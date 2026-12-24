package sdk

// The dns lookup window the app's dns screen follows, sent over the device
// rpc at each lookup epoch (device_rpc_dns_lookup_window.go). The device and
// the app's remote are the production pair over a loopback rpc listener with
// its own key material, as the packet tunnel starts it (SetRpcServer), and
// the remote's dialer counts the bytes the remote reads on its reverse stream:
// what the device sends the app. The window is full, at the iOS policy's
// count and per-lookup cap, as on a phone with the dns screen open. Each
// count is between barriers: the remote's listener has the window the device
// holds.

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
type testingDnsLookupWindowDialer struct {
	*WebsocketDeviceRpcDialer
	reverseByteCount atomic.Int64
}

func (self *testingDnsLookupWindowDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	forward, reverse, err := self.WebsocketDeviceRpcDialer.Dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	return forward, &testingDnsLookupWindowReadCountConn{Conn: reverse, byteCount: &self.reverseByteCount}, nil
}

type testingDnsLookupWindowReadCountConn struct {
	net.Conn
	byteCount *atomic.Int64
}

func (self *testingDnsLookupWindowReadCountConn) Read(b []byte) (int, error) {
	n, err := self.Conn.Read(b)
	self.byteCount.Add(int64(n))
	return n, err
}

// The remote's listener: the last window it heard, as the rpc form, and how
// many it heard.
type testingDnsLookupWindowRpcListener struct {
	stateLock sync.Mutex
	window    *DnsLookupWindowRpc
	count     int
}

func (self *testingDnsLookupWindowRpcListener) DnsLookupWindowChanged(window *DnsLookupWindow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.window = newDnsLookupWindowRpc(window)
	self.count += 1
}

func (self *testingDnsLookupWindowRpcListener) heard() (*DnsLookupWindowRpc, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.window, self.count
}

type testingDnsLookupWindowPair struct {
	t              *testing.T
	device         *DeviceLocal
	remote         *DeviceRemote
	dialer         *testingDnsLookupWindowDialer
	listener       *testingDnsLookupWindowRpcListener
	lookupIndex    int
	windowMaxCount int
	addrCount      int
}

// A device at the iOS window settings (256 lookups, 8 addresses a lookup)
// with its rpc listener, and the app's remote synced to it with a dns lookup
// window listener.
func newTestingDnsLookupWindowPair(t *testing.T) *testingDnsLookupWindowPair {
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
	settings.BlockActionWindowDuration = time.Hour
	settings.dnsLookupMaxAddrCount = 8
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
	dialer := &testingDnsLookupWindowDialer{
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
	pair := &testingDnsLookupWindowPair{
		t:              t,
		device:         device,
		remote:         remote,
		dialer:         dialer,
		listener:       &testingDnsLookupWindowRpcListener{},
		windowMaxCount: settings.BlockActionWindowMaxCount,
		addrCount:      settings.dnsLookupMaxAddrCount,
	}
	sub := remote.AddDnsLookupWindowChangeListener(pair.listener)
	t.Cleanup(sub.Close)
	testingDeviceRemoteWritesDelivered(t, remote)
	return pair
}

// count new lookups for an epoch, each an answer at the per-lookup address cap.
func (self *testingDnsLookupWindowPair) lookups(count int) []*connect.DnsLookup {
	dnsLookups := []*connect.DnsLookup{}
	for range count {
		self.lookupIndex += 1
		addrs := []netip.Addr{}
		for i := range self.addrCount {
			addrs = append(addrs, netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}))
		}
		dnsLookups = append(dnsLookups, &connect.DnsLookup{
			Time:        time.Now(),
			Name:        fmt.Sprintf("l%08d.window.example", self.lookupIndex),
			Answered:    true,
			Addrs:       addrs,
			AnswerCount: len(addrs),
			Source:      connect.DnsLookupSourceResolver,
			Latency:     12 * time.Millisecond,
		})
	}
	return dnsLookups
}

// The barrier: the remote's listener has the window the device holds.
func (self *testingDnsLookupWindowPair) awaitRemoteWindow() *DnsLookupWindowRpc {
	self.t.Helper()
	want := newDnsLookupWindowRpc(self.device.GetDnsLookups())
	var heard *DnsLookupWindowRpc
	if !testing_waitFor(30*time.Second, func() bool {
		heard, _ = self.listener.heard()
		return reflect.DeepEqual(heard, want)
	}) {
		heardCount := 0
		if heard != nil {
			heardCount = len(heard.DnsLookups)
		}
		self.t.Fatalf("the remote did not hear the device's window of %d lookups (heard %d)", len(want.DnsLookups), heardCount)
	}
	return heard
}

// Fills the window with epochs of 32 lookups, each heard before the next.
func (self *testingDnsLookupWindowPair) fill() {
	self.t.Helper()
	for range self.windowMaxCount / 32 {
		self.device.updateDnsLookups(self.lookups(32))
		self.awaitRemoteWindow()
	}
	if window := self.awaitRemoteWindow(); len(window.DnsLookups) != self.windowMaxCount {
		self.t.Fatalf("the window holds %d lookups, want %d", len(window.DnsLookups), self.windowMaxCount)
	}
}

// The bytes the remote read on its reverse stream while run ran.
func (self *testingDnsLookupWindowPair) measure(run func()) int64 {
	before := self.dialer.reverseByteCount.Load()
	run()
	return self.dialer.reverseByteCount.Load() - before
}

// What one lookup at the iOS cap (8 addresses) may cost on the reverse
// stream: it encodes to about 0.25 KB, and the call that carries it to under
// 0.1 KB more. The whole window is 256 lookups, about 64 KB.
const testingDnsLookupWindowLookupByteBound = 512

// An epoch that adds lookups to the full window sends the app those lookups
// and how many of the oldest left: at most a lookup's bound for each new
// lookup, where the whole window was sent again. The app's window is the
// device's after each.
func TestDeviceRpcDnsLookupWindowEpochSendsOnlyItsChange(t *testing.T) {
	pair := newTestingDnsLookupWindowPair(t)
	pair.fill()
	// warm: an epoch's first encoding on the stream carries its types
	pair.device.updateDnsLookups(pair.lookups(1))
	pair.awaitRemoteWindow()

	for _, newCount := range []int{1, 1, 4, 16} {
		byteCount := pair.measure(func() {
			pair.device.updateDnsLookups(pair.lookups(newCount))
			pair.awaitRemoteWindow()
		})
		window, _ := pair.listener.heard()
		t.Logf("an epoch of %d new lookups with the window full (%d): %d bytes to the app", newCount, len(window.DnsLookups), byteCount)
		if bound := int64(newCount * testingDnsLookupWindowLookupByteBound); bound < byteCount {
			t.Errorf("an epoch of %d new lookups sent %d bytes to the app, over %d", newCount, byteCount, bound)
		}
		if len(window.DnsLookups) != pair.windowMaxCount {
			t.Errorf("the app's window holds %d lookups, want %d", len(window.DnsLookups), pair.windowMaxCount)
		}
	}
}
