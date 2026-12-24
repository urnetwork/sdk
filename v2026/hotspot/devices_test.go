package hotspot

// The devices on the proxy (devices.go, sdk PROXY-DEVICES.md), through the
// proxy's public api with a real local listener and synthetic clients. Each
// client is a loopback connection that the test listener reports as coming
// from a synthetic address on the hotspot subnet, chosen by the client's own
// port, so every connection belongs to the device the test meant. The
// hotspot subnet must be private for the proxy to bind it; every destination
// is a documentation address or an .example name. Time is the devices' clock
// and sample wait, which the idle tests drive.

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// Synthetic devices on the hotspot subnet of testHotspotInterfaces.
var (
	testDeviceA = netip.MustParseAddr("192.168.43.20")
	testDeviceB = netip.MustParseAddr("192.168.43.21")
	testDeviceC = netip.MustParseAddr("192.168.43.22")
)

// The source each client connection reports, by the client's local port. The
// test registers a connection's source as soon as its dial returns; the
// listener holds the accepted connection until then, so the screen never sees
// a connection before its source is known.
type testSources struct {
	stateLock sync.Mutex
	sources   map[int]netip.AddrPort
	changed   chan struct{}
}

func newTestSources() *testSources {
	return &testSources{
		sources: map[int]netip.AddrPort{},
		changed: make(chan struct{}),
	}
}

func (self *testSources) register(port int, source netip.AddrPort) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sources[port] = source
	close(self.changed)
	self.changed = make(chan struct{})
}

// The registered source of the port; false only when the test never
// registered it, which a liveness bound ends.
func (self *testSources) wait(port int) (netip.AddrPort, bool) {
	timeout := time.After(testIoTimeout)
	for {
		source, ok, changed := func() (netip.AddrPort, bool, chan struct{}) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			source, ok := self.sources[port]
			return source, ok, self.changed
		}()
		if ok {
			return source, true
		}
		select {
		case <-changed:
		case <-timeout:
			return netip.AddrPort{}, false
		}
	}
}

// Listens on loopback in place of each hotspot bind, and reports each
// accepted connection as coming from its registered source.
type testSourcesListen struct {
	sources *testSources

	stateLock sync.Mutex
	actual    map[netip.AddrPort]string
	// the next accepted connection's write blocks here while armed
	writeGate *testWriteGate
}

func (self *testSourcesListen) listen(ctx context.Context, address netip.AddrPort) (net.Listener, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.actual == nil {
		self.actual = map[netip.AddrPort]string{}
	}
	self.actual[address] = listener.Addr().String()
	return &testSourcesListener{
		Listener: listener,
		listen:   self,
	}, nil
}

func (self *testSourcesListen) actualAddress(t *testing.T, requested string) string {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	actual, ok := self.actual[netip.MustParseAddrPort(requested)]
	if !ok {
		t.Fatalf("the proxy never listened on %s", requested)
	}
	return actual
}

func (self *testSourcesListen) gate() *testWriteGate {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.writeGate
}

type testSourcesListener struct {
	net.Listener
	listen *testSourcesListen
}

func (self *testSourcesListener) Accept() (net.Conn, error) {
	conn, err := self.Listener.Accept()
	if err != nil {
		return nil, err
	}
	source, ok := self.listen.sources.wait(conn.RemoteAddr().(*net.TCPAddr).Port)
	if !ok {
		// unregistered: its loopback source, which the screen refuses
		return conn, nil
	}
	return &testSourceConn{
		Conn:   conn,
		source: net.TCPAddrFromAddrPort(source),
		listen: self.listen,
	}, nil
}

// A connection as the proxy sees it: from its synthetic source, and with its
// writes held at the gate while one is armed.
type testSourceConn struct {
	net.Conn
	source *net.TCPAddr
	listen *testSourcesListen
}

func (self *testSourceConn) RemoteAddr() net.Addr {
	return self.source
}

func (self *testSourceConn) Write(b []byte) (int, error) {
	if gate := self.listen.gate(); gate != nil {
		gate.hold()
	}
	return self.Conn.Write(b)
}

// Holds the proxy's writes to its clients: each write tells entered, then
// waits for release. A barrier inside the data path, under the counting
// connection.
type testWriteGate struct {
	entered  chan struct{}
	released chan struct{}
}

func (self *testWriteGate) hold() {
	select {
	case self.entered <- struct{}{}:
	default:
	}
	<-self.released
}

// Counts what a client wrote and read on its own side.
type testCountingConn struct {
	net.Conn
	writtenCount atomic.Int64
	readCount    atomic.Int64
}

func (self *testCountingConn) Read(b []byte) (int, error) {
	n, err := self.Conn.Read(b)
	self.readCount.Add(int64(n))
	return n, err
}

func (self *testCountingConn) Write(b []byte) (int, error) {
	n, err := self.Conn.Write(b)
	self.writtenCount.Add(int64(n))
	return n, err
}

// Dials the proxy as the device at source would.
func dialFrom(t *testing.T, sources *testSources, proxyAddress string, source netip.Addr) *testCountingConn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", proxyAddress, testIoTimeout)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
	})
	localPort := conn.LocalAddr().(*net.TCPAddr).Port
	sources.register(localPort, netip.AddrPortFrom(source, uint16(40000+localPort%20000)))
	conn.SetDeadline(time.Now().Add(testIoTimeout))
	return &testCountingConn{Conn: conn}
}

// Sends a CONNECT on the connection and reads the answer.
func httpConnectOn(t *testing.T, conn net.Conn, target string, authorization string) (*http.Response, *bufio.Reader) {
	t.Helper()
	request := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if authorization != "" {
		request += "Proxy-Authorization: " + authorization + "\r\n"
	}
	request += "\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("write connect: %v", err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read connect response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}
	return response, reader
}

// Records the events a proxy tells, in order.
type testDeviceEvents struct {
	events chan *sdk.HotspotProxyDeviceEvent
}

func newTestDeviceEvents() *testDeviceEvents {
	return &testDeviceEvents{
		events: make(chan *sdk.HotspotProxyDeviceEvent, 64),
	}
}

func (self *testDeviceEvents) HotspotProxyDeviceEvent(event *sdk.HotspotProxyDeviceEvent) {
	self.events <- event
}

// The next event, the wait only a liveness bound.
func (self *testDeviceEvents) next(t *testing.T) *sdk.HotspotProxyDeviceEvent {
	t.Helper()
	select {
	case event := <-self.events:
		return event
	case <-time.After(testIoTimeout):
		t.Fatal("no device event was told")
		return nil
	}
}

func (self *testDeviceEvents) expectNone(t *testing.T) {
	t.Helper()
	select {
	case event := <-self.events:
		t.Fatalf("unexpected device event %+v %+v", event, event.Device)
	default:
	}
}

// Counts the devices changes a proxy tells.
type testDevicesChanges struct {
	changes chan struct{}
}

func newTestDevicesChanges() *testDevicesChanges {
	return &testDevicesChanges{
		changes: make(chan struct{}, 1),
	}
}

func (self *testDevicesChanges) HotspotProxyDevicesChanged(devices *sdk.HotspotProxyDevices) {
	select {
	case self.changes <- struct{}{}:
	default:
	}
}

// Waits for a told change after which read matches, the wait only a liveness
// bound.
func waitForDevices(
	t *testing.T,
	changes *testDevicesChanges,
	read func() *sdk.HotspotProxyDevices,
	match func(devices *sdk.HotspotProxyDevices) bool,
) *sdk.HotspotProxyDevices {
	t.Helper()
	timeout := time.After(testIoTimeout)
	for {
		if devices := read(); match(devices) {
			return devices
		}
		select {
		case <-changes.changes:
		case <-timeout:
			devices := read()
			t.Fatalf("the devices never matched: %s", testDevicesString(devices))
			return nil
		}
	}
}

func testDevicesString(devices *sdk.HotspotProxyDevices) string {
	devicesJson, _ := json.Marshal(devices)
	return string(devicesJson)
}

func connectedDevice(devices *sdk.HotspotProxyDevices, address netip.Addr) *sdk.HotspotProxyDevice {
	for i := range devices.Connected.Len() {
		if device := devices.Connected.Get(i); device.Address == address.String() {
			return device
		}
	}
	return nil
}

func blockedDevice(devices *sdk.HotspotProxyDevices, address netip.Addr) *sdk.HotspotProxyBlockedDevice {
	for i := range devices.Blocked.Len() {
		if blocked := devices.Blocked.Get(i); blocked.Address == address.String() {
			return blocked
		}
	}
	return nil
}

// A clock the test moves.
type testClock struct {
	stateLock sync.Mutex
	time      time.Time
}

func (self *testClock) now() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.time
}

func (self *testClock) advance(duration time.Duration) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.time = self.time.Add(duration)
}

// A proxy on the synthetic hotspot, on and listening, whose tunnel reaches a
// ping origin, and the listeners of its devices and events.
type testDevicesProxy struct {
	hotspotProxy *HotspotProxy
	listen       *testSourcesListen
	sources      *testSources
	tunnel       *testTunnel
	origin       *testOrigin
	events       *testDeviceEvents
	changes      *testDevicesChanges
	httpAddress  string
	socksAddress string
	status       *sdk.HotspotProxyStatus
}

func newTestDevicesProxy(
	t *testing.T,
	store hotspotProxyStore,
	adjust func(settings *hotspotProxySettings),
) *testDevicesProxy {
	t.Helper()
	origin := newTestOrigin(t)
	sources := newTestSources()
	listen := &testSourcesListen{sources: sources}
	tunnel := &testTunnel{target: origin.address}
	tunnel.connected.Store(true)
	settings := defaultHotspotProxySettings()
	settings.listen = listen.listen
	settings.httpProxySettings.StatsLogInterval = 0
	settings.socksProxySettings.StatsLogInterval = 0
	// liveness only: the counts and the joins do not depend on it
	settings.deviceSampleInterval = 5 * time.Millisecond
	if adjust != nil {
		adjust(settings)
	}
	ctx, cancel := context.WithCancel(context.Background())
	hotspotProxy := newHotspotProxy(ctx, settings, tunnel.dial, nil, store, connect.NewNoopLogger())
	t.Cleanup(func() {
		hotspotProxy.Close()
		cancel()
	})
	events := newTestDeviceEvents()
	eventSub := hotspotProxy.AddDeviceEventListener(events)
	t.Cleanup(eventSub.Close)
	changes := newTestDevicesChanges()
	changesSub := hotspotProxy.AddDevicesChangeListener(changes)
	t.Cleanup(changesSub.Close)
	hotspotProxy.SetInterfaces(testHotspotInterfaces())
	hotspotProxy.SetEnabled(true)
	return &testDevicesProxy{
		hotspotProxy: hotspotProxy,
		listen:       listen,
		sources:      sources,
		tunnel:       tunnel,
		origin:       origin,
		events:       events,
		changes:      changes,
		httpAddress:  listen.actualAddress(t, "192.168.43.1:8080"),
		socksAddress: listen.actualAddress(t, "192.168.43.1:1080"),
		status:       hotspotProxy.GetStatus(),
	}
}

func (self *testDevicesProxy) authorization() string {
	return basicProxyAuthorization(self.status.Username, self.status.Password)
}

// A CONNECT from the device through the tunnel to the ping origin, which
// answers one ping.
func (self *testDevicesProxy) connect(t *testing.T, source netip.Addr) (*testCountingConn, *bufio.Reader) {
	t.Helper()
	conn := dialFrom(t, self.sources, self.httpAddress, source)
	response, reader := httpConnectOn(t, conn, "origin.example:443", self.authorization())
	if response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT from %s = %d, want 200", source, response.StatusCode)
	}
	pingPong(t, conn, reader)
	return conn, reader
}

func (self *testDevicesProxy) devices() *sdk.HotspotProxyDevices {
	return self.hotspotProxy.GetDevices()
}

// A device that signs in joins, with an event; one that connects without the
// credentials is never listed and never joins. The join carries the notify
// setting as it was, off by default.
func TestHotspotProxyDeviceJoinsWithAnEvent(t *testing.T) {
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, nil)

	if devices := proxy.devices(); devices.Connected.Len() != 0 || devices.Blocked.Len() != 0 ||
		devices.NotifyOnJoin || devices.MaxDeviceCount != 64 || devices.TotalBytesUp != 0 {
		t.Fatalf("devices before any device = %s", testDevicesString(devices))
	}

	conn, _ := proxy.connect(t, testDeviceA)
	joined := proxy.events.next(t)
	if joined.EventType != sdk.HotspotProxyDeviceEventJoined || joined.Reason != "" || joined.Notify ||
		joined.Device == nil || joined.Device.Address != "192.168.43.20" || joined.Device.DeviceId == "" ||
		joined.Device.DisplayName != "192.168.43.20" || joined.Device.FirstSeenTime == 0 {
		t.Fatalf("join = %+v %+v", joined, joined.Device)
	}
	devices := proxy.devices()
	if devices.Connected.Len() != 1 {
		t.Fatalf("devices after a join = %s", testDevicesString(devices))
	}
	device := devices.Connected.Get(0)
	if device.DeviceId != joined.Device.DeviceId || device.ConnectionCount != 1 || device.Label != "" || device.HostName != "" {
		t.Fatalf("connected device = %+v", device)
	}

	// no credentials: refused, never listed, never joined
	unsigned := dialFrom(t, proxy.sources, proxy.httpAddress, testDeviceB)
	if response, _ := httpConnectOn(t, unsigned, "origin.example:443", ""); response.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("CONNECT without credentials = %d, want 407", response.StatusCode)
	}
	unsigned.Close()

	// a socks sign-in joins, and carries the setting turned on
	proxy.hotspotProxy.SetNotifyOnJoin(true)
	socksConn := dialFrom(t, proxy.sources, proxy.socksAddress, testDeviceC)
	socksSelectMethod(t, socksConn, 0x02)
	if authStatus := socksAuthenticate(t, socksConn, proxy.status.Username, proxy.status.Password); authStatus != 0x00 {
		t.Fatalf("socks sign-in: %#x", authStatus)
	}
	// in order: had the device without credentials joined, its join came first
	socksJoined := proxy.events.next(t)
	if socksJoined.EventType != sdk.HotspotProxyDeviceEventJoined || socksJoined.Device.Address != "192.168.43.22" || !socksJoined.Notify {
		t.Fatalf("socks join = %+v %+v", socksJoined, socksJoined.Device)
	}
	devices = proxy.devices()
	if devices.Connected.Len() != 2 || devices.Connected.Get(0).Address != "192.168.43.20" ||
		devices.Connected.Get(1).Address != "192.168.43.22" || !devices.NotifyOnJoin || connectedDevice(devices, testDeviceB) != nil {
		t.Fatalf("devices after the socks join = %s", testDevicesString(devices))
	}

	// another connection of a joined device joins nothing: the next event is
	// the join of the device without credentials, once it signs in
	proxy.connect(t, testDeviceA)
	conn.Close()
	proxy.connect(t, testDeviceB)
	if next := proxy.events.next(t); next.EventType != sdk.HotspotProxyDeviceEventJoined || next.Device.Address != "192.168.43.21" {
		t.Fatalf("event after a second connection of a joined device = %+v %+v", next, next.Device)
	}
}

// Waits until every connection of the device is closed on the proxy's side:
// its counting is then done. The wait is only a liveness bound.
func waitForDeviceConnectionsClosed(t *testing.T, proxy *testDevicesProxy, address netip.Addr) *sdk.HotspotProxyDevice {
	t.Helper()
	deadline := time.Now().Add(testIoTimeout)
	for {
		device := connectedDevice(proxy.devices(), address)
		if device != nil && device.ConnectionCount == 0 {
			return device
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("the connections of %s never closed: %s", address, testDevicesString(proxy.devices()))
		}
		runtime.Gosched()
	}
}

// Each device's bytes are its own: up is what it sent over its connections,
// down what it was sent, both counted on the proxy's side of the same
// connections. The total adds them up.
func TestHotspotProxyCountsBytesPerDevice(t *testing.T) {
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, nil)

	connA, readerA := proxy.connect(t, testDeviceA)
	for range 3 {
		pingPong(t, connA, readerA)
	}
	connA2, _ := proxy.connect(t, testDeviceA)
	connB, _ := proxy.connect(t, testDeviceB)
	for _, conn := range []*testCountingConn{connA, connA2, connB} {
		conn.Close()
	}
	// once the proxy closed its side of every connection, all its counting is
	// done
	devices := waitForDevices(t, proxy.changes, proxy.devices, func(devices *sdk.HotspotProxyDevices) bool {
		deviceA := connectedDevice(devices, testDeviceA)
		deviceB := connectedDevice(devices, testDeviceB)
		return deviceA != nil && deviceB != nil && deviceA.ConnectionCount == 0 && deviceB.ConnectionCount == 0
	})
	deviceA := connectedDevice(devices, testDeviceA)
	deviceB := connectedDevice(devices, testDeviceB)
	wantUpA := connA.writtenCount.Load() + connA2.writtenCount.Load()
	wantDownA := connA.readCount.Load() + connA2.readCount.Load()
	if deviceA.BytesUp != wantUpA || deviceA.BytesDown != wantDownA {
		t.Fatalf("device a counted up %d down %d, its clients wrote %d and read %d", deviceA.BytesUp, deviceA.BytesDown, wantUpA, wantDownA)
	}
	if deviceB.BytesUp != connB.writtenCount.Load() || deviceB.BytesDown != connB.readCount.Load() {
		t.Fatalf("device b counted up %d down %d, its client wrote %d and read %d", deviceB.BytesUp, deviceB.BytesDown, connB.writtenCount.Load(), connB.readCount.Load())
	}
	if deviceA.BytesUp <= deviceB.BytesUp || deviceA.BytesDown <= deviceB.BytesDown {
		t.Fatalf("device a moved more than device b, yet counted up %d down %d against %d %d", deviceA.BytesUp, deviceA.BytesDown, deviceB.BytesUp, deviceB.BytesDown)
	}
	if devices.TotalBytesUp != deviceA.BytesUp+deviceB.BytesUp || devices.TotalBytesDown != deviceA.BytesDown+deviceB.BytesDown {
		t.Fatalf("total up %d down %d, want the devices added up", devices.TotalBytesUp, devices.TotalBytesDown)
	}
}

// A SOCKS UDP flow counts into the device of its association: what it sends
// is up, what comes back is down.
func TestHotspotProxyCountsUdpFlowsIntoTheirDevice(t *testing.T) {
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, nil)
	conn, _ := proxy.connect(t, testDeviceA)
	proxy.events.next(t)
	// the device's connection closed, so its own counts are settled
	conn.Close()
	before := waitForDeviceConnectionsClosed(t, proxy, testDeviceA)

	flowSide, destinationSide := net.Pipe()
	defer destinationSide.Close()
	flow := proxy.hotspotProxy.devices.countFlow(testDeviceA, flowSide)
	defer flow.Close()
	go func() {
		buf := make([]byte, 64)
		n, err := destinationSide.Read(buf)
		if err == nil {
			destinationSide.Write(append(buf[:n:n], buf[:n]...))
		}
	}()
	if _, err := flow.Write([]byte("datagram")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 64)
	n, err := flow.Read(reply)
	if err != nil || string(reply[:n]) != "datagramdatagram" {
		t.Fatalf("flow reply %q %v", reply[:n], err)
	}
	// the flow counted before its calls returned
	after := connectedDevice(proxy.devices(), testDeviceA)
	if after.BytesUp != before.BytesUp+8 || after.BytesDown != before.BytesDown+16 {
		t.Fatalf("flow counted up %d down %d, want 8 and 16", after.BytesUp-before.BytesUp, after.BytesDown-before.BytesDown)
	}
	if stranger := proxy.hotspotProxy.devices.countFlow(netip.MustParseAddr("192.168.43.99"), flowSide); stranger != flowSide {
		t.Fatal("a flow of an address that is no device was counted")
	}
}

// A disconnect closes every connection of the device at once and blocks its
// address: its next connection is closed as it is accepted, before anything
// is dialed, while other devices go on. Allow lets it connect and join again.
func TestHotspotProxyDisconnectClosesAndBlocksUntilAllowed(t *testing.T) {
	store := &memoryHotspotProxyStore{}
	proxy := newTestDevicesProxy(t, store, nil)

	connA, _ := proxy.connect(t, testDeviceA)
	idleA := dialFrom(t, proxy.sources, proxy.httpAddress, testDeviceA)
	joined := proxy.events.next(t)
	connB, readerB := proxy.connect(t, testDeviceB)
	proxy.events.next(t)
	// the idle connection is admitted before the disconnect
	waitForDevices(t, proxy.changes, proxy.devices, func(devices *sdk.HotspotProxyDevices) bool {
		device := connectedDevice(devices, testDeviceA)
		return device != nil && device.ConnectionCount == 2
	})

	proxy.hotspotProxy.DisconnectDevice(joined.Device.DeviceId)

	left := proxy.events.next(t)
	if left.EventType != sdk.HotspotProxyDeviceEventLeft || left.Reason != sdk.HotspotProxyDeviceLeftDisconnected ||
		left.Device.Address != "192.168.43.20" || left.Device.BytesUp == 0 {
		t.Fatalf("leave = %+v %+v", left, left.Device)
	}
	for _, conn := range []net.Conn{connA, idleA} {
		conn.SetReadDeadline(time.Now().Add(testIoTimeout))
		if n, err := conn.Read(make([]byte, 1)); err == nil {
			t.Fatalf("a connection of the disconnected device still reads: %d", n)
		}
	}
	devices := proxy.devices()
	if connectedDevice(devices, testDeviceA) != nil || connectedDevice(devices, testDeviceB) == nil {
		t.Fatalf("devices after the disconnect = %s", testDevicesString(devices))
	}
	blocked := blockedDevice(devices, testDeviceA)
	if blocked == nil || blocked.DeviceId != joined.Device.DeviceId || blocked.BlockTime == 0 || blocked.DisplayName != "192.168.43.20" {
		t.Fatalf("blocked = %s", testDevicesString(devices))
	}

	// refused as accepted: nothing read, nothing dialed
	dialCount := proxy.tunnel.dialCount.Load()
	refused := dialFrom(t, proxy.sources, proxy.httpAddress, testDeviceA)
	io.WriteString(refused, "CONNECT origin.example:443 HTTP/1.1\r\nHost: origin.example:443\r\nProxy-Authorization: "+proxy.authorization()+"\r\n\r\n")
	expectClosedWithoutAnswer(t, refused, "a connection from the blocked address")
	refusedSocks := dialFrom(t, proxy.sources, proxy.socksAddress, testDeviceA)
	refusedSocks.Write([]byte{0x05, 0x01, 0x02})
	expectClosedWithoutAnswer(t, refusedSocks, "a socks connection from the blocked address")
	if dialed := proxy.tunnel.dialCount.Load(); dialed != dialCount {
		t.Fatalf("the blocked address dialed %d times", dialed-dialCount)
	}
	// the other device goes on
	pingPong(t, connB, readerB)
	// kept in the store
	stored := store.GetHotspotProxyDevicePreferences()
	if stored.Blocked.Len() != 1 || stored.Blocked.Get(0).Address != "192.168.43.20" {
		t.Fatalf("stored blocks = %+v", stored.Blocked)
	}

	proxy.hotspotProxy.AllowDevice(blocked.DeviceId)
	if devices := proxy.devices(); devices.Blocked.Len() != 0 {
		t.Fatalf("blocked after allow = %s", testDevicesString(devices))
	}
	if stored := store.GetHotspotProxyDevicePreferences(); stored.Blocked.Len() != 0 {
		t.Fatalf("stored blocks after allow = %+v", stored.Blocked)
	}
	proxy.connect(t, testDeviceA)
	rejoined := proxy.events.next(t)
	if rejoined.EventType != sdk.HotspotProxyDeviceEventJoined || rejoined.Device.Address != "192.168.43.20" ||
		rejoined.Device.FirstSeenTime < left.Time {
		t.Fatalf("join after allow = %+v %+v", rejoined, rejoined.Device)
	}
}

// A joined device leaves once it has had no open connection for the idle
// timeout, never while a connection is open, with its final usage, which the
// total keeps. The devices' clock and samples are the test's.
func TestHotspotProxyIdleDeviceLeaves(t *testing.T) {
	clock := &testClock{time: time.UnixMilli(1_700_000_000_000)}
	ticks := make(chan time.Time)
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, func(settings *hotspotProxySettings) {
		settings.now = clock.now
		settings.deviceSampleAfter = func(delay time.Duration) <-chan time.Time {
			return ticks
		}
	})
	idleTimeout := defaultHotspotProxySettings().deviceIdleTimeout
	// a tick is taken only once the sample before it and its telling are
	// done, so two in a row prove the first sample's events were all told
	sample := func() {
		for range 2 {
			select {
			case ticks <- clock.now():
			case <-time.After(testIoTimeout):
				t.Fatal("the devices did not sample")
			}
		}
	}

	connA, _ := proxy.connect(t, testDeviceA)
	proxy.connect(t, testDeviceB)
	proxy.events.next(t)
	proxy.events.next(t)

	// a then closes its connections; b keeps one open
	connA.Close()
	waitForDeviceConnectionsClosed(t, proxy, testDeviceA)
	// its last bytes seen at this time
	sample()
	clock.advance(idleTimeout - time.Second)
	sample()
	proxy.events.expectNone(t)

	clock.advance(time.Second)
	sample()
	left := proxy.events.next(t)
	if left.EventType != sdk.HotspotProxyDeviceEventLeft || left.Reason != sdk.HotspotProxyDeviceLeftIdle ||
		left.Device.Address != "192.168.43.20" || left.Device.BytesUp != connA.writtenCount.Load() {
		t.Fatalf("idle leave = %+v %+v", left, left.Device)
	}
	devices := proxy.devices()
	deviceB := connectedDevice(devices, testDeviceB)
	if connectedDevice(devices, testDeviceA) != nil || deviceB == nil || deviceB.ConnectionCount != 1 {
		t.Fatalf("devices after the idle leave = %s", testDevicesString(devices))
	}
	if devices.TotalBytesUp != left.Device.BytesUp+deviceB.BytesUp {
		t.Fatalf("total up %d, want a's %d and b's %d", devices.TotalBytesUp, left.Device.BytesUp, deviceB.BytesUp)
	}

	// an open connection keeps b however long it idles
	clock.advance(10 * idleTimeout)
	sample()
	proxy.events.expectNone(t)
	if connectedDevice(proxy.devices(), testDeviceB) == nil {
		t.Fatal("a device with an open connection left")
	}
}

// The rate is the bytes of the last sample over its time, and an active
// device's last active time moves with the samples.
func TestHotspotProxyDeviceRate(t *testing.T) {
	clock := &testClock{time: time.UnixMilli(1_700_000_000_000)}
	ticks := make(chan time.Time)
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, func(settings *hotspotProxySettings) {
		settings.now = clock.now
		settings.deviceSampleAfter = func(delay time.Duration) <-chan time.Time {
			return ticks
		}
	})
	sample := func() {
		for range 2 {
			select {
			case ticks <- clock.now():
			case <-time.After(testIoTimeout):
				t.Fatal("the devices did not sample")
			}
		}
	}
	conn, reader := proxy.connect(t, testDeviceA)
	proxy.events.next(t)
	clock.advance(time.Second)
	sample()
	before := connectedDevice(proxy.devices(), testDeviceA)

	// a ping's bytes up are counted as the proxy reads it, before it relays
	// it, so before its pong comes back
	for range 10 {
		pingPong(t, conn, reader)
	}
	clock.advance(2 * time.Second)
	sample()
	devices := proxy.devices()
	device := connectedDevice(devices, testDeviceA)
	if device.BytesUp != before.BytesUp+40 || device.RateUp != 20 || devices.TotalRateUp != 20 {
		t.Fatalf("40 bytes up over 2 s: up %d (before %d), rate %d, total rate %d", device.BytesUp, before.BytesUp, device.RateUp, devices.TotalRateUp)
	}
	if device.LastActiveTime != clock.now().UnixMilli() || device.LastActiveTime <= before.LastActiveTime {
		t.Fatalf("last active %d, before %d, sampled at %d", device.LastActiveTime, before.LastActiveTime, clock.now().UnixMilli())
	}

	// a quiet second: no rate
	clock.advance(time.Second)
	sample()
	clock.advance(time.Second)
	sample()
	if device := connectedDevice(proxy.devices(), testDeviceA); device.RateUp != 0 || device.RateDown != 0 {
		t.Fatalf("rate of a quiet device: up %d down %d", device.RateUp, device.RateDown)
	}
}

// The setting, the labels and the blocks are the store's: the next proxy of
// the same local state starts with them. The setting is off until turned on,
// and nothing of a device's usage is stored.
func TestHotspotProxyDeviceSettingsPersist(t *testing.T) {
	localStorageDir := t.TempDir()
	asyncLocalState := sdk.NewAsyncLocalState(localStorageDir)
	defer asyncLocalState.CloseAndWait(context.Background())
	localState := asyncLocalState.GetLocalState()

	first := newTestDevicesProxy(t, localState, nil)
	if first.devices().NotifyOnJoin {
		t.Fatal("notify on join is on by default")
	}
	first.connect(t, testDeviceA)
	joinedA := first.events.next(t)
	first.connect(t, testDeviceB)
	joinedB := first.events.next(t)

	first.hotspotProxy.SetNotifyOnJoin(true)
	first.hotspotProxy.SetDeviceLabel(joinedA.Device.DeviceId, "  Laptop on the couch  ")
	first.hotspotProxy.DisconnectDevice(joinedB.Device.DeviceId)
	devices := first.devices()
	deviceA := connectedDevice(devices, testDeviceA)
	if !devices.NotifyOnJoin || deviceA.Label != "Laptop on the couch" || deviceA.DisplayName != "Laptop on the couch" ||
		blockedDevice(devices, testDeviceB) == nil {
		t.Fatalf("devices after the changes = %s", testDevicesString(devices))
	}
	first.hotspotProxy.Close()

	storedBytes, err := os.ReadFile(filepath.Join(localStorageDir, ".by", ".hotspot_proxy_devices"))
	if err != nil {
		t.Fatal(err)
	}
	for _, usage := range []string{"bytes", "rate", "origin.example", "connection"} {
		if strings.Contains(string(storedBytes), usage) {
			t.Fatalf("the stored device settings name %q: %s", usage, storedBytes)
		}
	}

	second := newTestDevicesProxy(t, localState, nil)
	devices = second.devices()
	if !devices.NotifyOnJoin || devices.Connected.Len() != 0 || devices.TotalBytesUp != 0 {
		t.Fatalf("the next proxy's devices = %s", testDevicesString(devices))
	}
	if blocked := blockedDevice(devices, testDeviceB); blocked == nil || blocked.DeviceId != joinedB.Device.DeviceId {
		t.Fatalf("the next proxy's blocks = %s", testDevicesString(devices))
	}
	refused := dialFrom(t, second.sources, second.httpAddress, testDeviceB)
	refused.Write([]byte("CONNECT origin.example:443 HTTP/1.1\r\n\r\n"))
	expectClosedWithoutAnswer(t, refused, "the blocked address on the next proxy")

	// a was joined when the first proxy stopped: a rejoin, with its label
	second.connect(t, testDeviceA)
	joined := second.events.next(t)
	if joined.Notify || !joined.Rejoin || joined.Device.Label != "Laptop on the couch" || joined.Device.DisplayName != "Laptop on the couch" {
		t.Fatalf("join on the next proxy = %+v %+v", joined, joined.Device)
	}
	// a device the first proxy never had notifies
	second.connect(t, testDeviceC)
	if joinedC := second.events.next(t); !joinedC.Notify || joinedC.Rejoin {
		t.Fatalf("join of a new device on the next proxy = %+v %+v", joinedC, joinedC.Device)
	}

	second.hotspotProxy.SetDeviceLabel(joined.Device.DeviceId, "")
	second.hotspotProxy.SetNotifyOnJoin(false)
	stored := localState.GetHotspotProxyDevicePreferences()
	if stored.NotifyOnJoin || stored.Labels.Len() != 0 || stored.Blocked.Len() != 1 {
		t.Fatalf("stored after removing the label and the setting = %+v", stored)
	}
}

// The joined addresses in the store, the wait only a liveness bound: the
// devices' goroutine stores them after a join.
func waitForStoredJoinedAddresses(t *testing.T, store hotspotProxyStore, want ...netip.Addr) {
	t.Helper()
	deadline := time.Now().Add(testIoTimeout)
	for {
		stored := store.GetHotspotProxyDevicePreferences().JoinedAddresses
		matches := stored.Len() == len(want)
		for _, address := range want {
			matches = matches && stored.Contains(address.String())
		}
		if matches {
			return
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("the store's joined addresses %v, want %v", stored, want)
		}
		runtime.Gosched()
	}
}

// New credentials make every device leave and join again: within the rejoin
// window each comes back as a rejoin with no notification, while a device
// that was not joined then still notifies, and so does one that comes back
// after the window. A rejoin's link and tag are its device's.
func TestHotspotProxyRejoinAfterNewCredentialsDoesNotNotify(t *testing.T) {
	clock := &testClock{time: time.UnixMilli(1_700_000_000_000)}
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, func(settings *hotspotProxySettings) {
		settings.now = clock.now
	})
	proxy.hotspotProxy.SetNotifyOnJoin(true)
	proxy.connect(t, testDeviceA)
	proxy.connect(t, testDeviceB)
	for _, address := range []netip.Addr{testDeviceA, testDeviceB} {
		if joined := proxy.events.next(t); !joined.Notify || joined.Rejoin || joined.Device.Address != address.String() {
			t.Fatalf("first join = %+v %+v", joined, joined.Device)
		}
	}

	proxy.hotspotProxy.RegenerateCredentials()
	for range 2 {
		if left := proxy.events.next(t); left.EventType != sdk.HotspotProxyDeviceEventLeft || left.Reason != sdk.HotspotProxyDeviceLeftStopped {
			t.Fatalf("leave at the new credentials = %+v", left)
		}
	}
	// the listeners restarted with the new credentials
	proxy.status = proxy.hotspotProxy.GetStatus()
	proxy.httpAddress = proxy.listen.actualAddress(t, "192.168.43.1:8080")

	proxy.connect(t, testDeviceA)
	rejoined := proxy.events.next(t)
	if rejoined.EventType != sdk.HotspotProxyDeviceEventJoined || !rejoined.Rejoin || rejoined.Notify ||
		rejoined.Link != sdk.HotspotProxyDeviceLink(rejoined.Device.DeviceId) ||
		rejoined.NotificationTag != sdk.HotspotProxyDeviceNotificationTag(rejoined.Device.DeviceId) {
		t.Fatalf("rejoin after new credentials = %+v %+v", rejoined, rejoined.Device)
	}
	proxy.connect(t, testDeviceC)
	if joined := proxy.events.next(t); joined.Rejoin || !joined.Notify || joined.Device.Address != "192.168.43.22" {
		t.Fatalf("join of a new device after new credentials = %+v %+v", joined, joined.Device)
	}

	// past the window, b's join is new
	clock.advance(defaultHotspotProxySettings().rejoinWindow + time.Second)
	proxy.connect(t, testDeviceB)
	if joined := proxy.events.next(t); joined.Rejoin || !joined.Notify || joined.Device.Address != "192.168.43.21" {
		t.Fatalf("join after the rejoin window = %+v %+v", joined, joined.Device)
	}
}

// A proxy that restarts, in the same process or a new one after the last was
// killed, tells the devices that were joined as rejoins with no notification:
// the store has their addresses as soon as they join. A device that left on
// its own before the restart, and a new one, notify.
func TestHotspotProxyRejoinAfterRestartDoesNotNotify(t *testing.T) {
	store := &memoryHotspotProxyStore{}
	first := newTestDevicesProxy(t, store, nil)
	first.hotspotProxy.SetNotifyOnJoin(true)
	first.connect(t, testDeviceA)
	joinedA := first.events.next(t)
	first.connect(t, testDeviceB)
	joinedB := first.events.next(t)
	// kept as they join, so a killed process loses none
	waitForStoredJoinedAddresses(t, store, testDeviceA, testDeviceB)
	// b is disconnected and allowed again: it left before the restart
	first.hotspotProxy.DisconnectDevice(joinedB.Device.DeviceId)
	first.events.next(t)
	first.hotspotProxy.AllowDevice(joinedB.Device.DeviceId)
	waitForStoredJoinedAddresses(t, store, testDeviceA)
	first.hotspotProxy.Close()

	second := newTestDevicesProxy(t, store, nil)
	second.connect(t, testDeviceA)
	if rejoined := second.events.next(t); !rejoined.Rejoin || rejoined.Notify || rejoined.Device.DeviceId != joinedA.Device.DeviceId {
		t.Fatalf("join of a device joined at the restart = %+v %+v", rejoined, rejoined.Device)
	}
	second.connect(t, testDeviceB)
	if joined := second.events.next(t); joined.Rejoin || !joined.Notify {
		t.Fatalf("join of a device that left before the restart = %+v %+v", joined, joined.Device)
	}
	second.connect(t, testDeviceC)
	if joined := second.events.next(t); joined.Rejoin || !joined.Notify {
		t.Fatalf("join of a new device after the restart = %+v %+v", joined, joined.Device)
	}

	// off and on: the same, in one process
	second.hotspotProxy.SetEnabled(false)
	for range 3 {
		if left := second.events.next(t); left.Reason != sdk.HotspotProxyDeviceLeftStopped {
			t.Fatalf("leave as the proxy stopped = %+v", left)
		}
	}
	second.hotspotProxy.SetEnabled(true)
	// the listeners started again
	second.httpAddress = second.listen.actualAddress(t, "192.168.43.1:8080")
	for _, address := range []netip.Addr{testDeviceA, testDeviceB, testDeviceC} {
		second.connect(t, address)
		if rejoined := second.events.next(t); !rejoined.Rejoin || rejoined.Notify || rejoined.Device.Address != address.String() {
			t.Fatalf("join after off and on = %+v %+v", rejoined, rejoined.Device)
		}
	}
}

// Turning the proxy off clears the devices and the usage: every joined device
// leaves as stopped, and the next session starts from nothing. The blocks
// stay.
func TestHotspotProxyStopClearsTheUsage(t *testing.T) {
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, nil)
	proxy.connect(t, testDeviceA)
	joined := proxy.events.next(t)
	proxy.connect(t, testDeviceB)
	joinedB := proxy.events.next(t)
	proxy.hotspotProxy.DisconnectDevice(joinedB.Device.DeviceId)
	proxy.events.next(t)

	proxy.hotspotProxy.SetEnabled(false)
	left := proxy.events.next(t)
	if left.EventType != sdk.HotspotProxyDeviceEventLeft || left.Reason != sdk.HotspotProxyDeviceLeftStopped ||
		left.Device.DeviceId != joined.Device.DeviceId {
		t.Fatalf("leave as the proxy stopped = %+v %+v", left, left.Device)
	}
	devices := proxy.devices()
	if devices.Connected.Len() != 0 || devices.TotalBytesUp != 0 || devices.TotalBytesDown != 0 || devices.Blocked.Len() != 1 {
		t.Fatalf("devices once off = %s", testDevicesString(devices))
	}
}

// Past the device limit, a connection from a new address is closed as it is
// accepted; the devices already there go on.
func TestHotspotProxyDeviceLimit(t *testing.T) {
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, func(settings *hotspotProxySettings) {
		settings.maxDeviceCount = 1
	})
	conn, reader := proxy.connect(t, testDeviceA)
	over := dialFrom(t, proxy.sources, proxy.httpAddress, testDeviceB)
	over.Write([]byte("CONNECT origin.example:443 HTTP/1.1\r\n\r\n"))
	expectClosedWithoutAnswer(t, over, "a connection past the device limit")
	pingPong(t, conn, reader)
	if devices := proxy.devices(); devices.MaxDeviceCount != 1 || devices.Connected.Len() != 1 {
		t.Fatalf("devices at the limit = %s", testDevicesString(devices))
	}
}

// Every getter answers while the data path is held inside a write to a
// device: the counting takes no lock a getter needs.
func TestHotspotProxyDeviceGettersAnswerWhileTheDataPathIsBusy(t *testing.T) {
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, nil)
	conn, reader := proxy.connect(t, testDeviceA)
	proxy.events.next(t)

	gate := &testWriteGate{
		entered:  make(chan struct{}, 1),
		released: make(chan struct{}),
	}
	func() {
		proxy.listen.stateLock.Lock()
		defer proxy.listen.stateLock.Unlock()
		proxy.listen.writeGate = gate
	}()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.entered:
	case <-time.After(testIoTimeout):
		t.Fatal("the relay's write never reached the device's connection")
	}

	// held in the write: every getter answers
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		proxy.hotspotProxy.GetDevices()
		proxy.hotspotProxy.GetStatus()
		proxy.hotspotProxy.SetDeviceLabel(testDeviceA.String(), "Held")
		proxy.hotspotProxy.GetDevices()
	}()
	select {
	case <-answered:
	case <-time.After(testIoTimeout):
		t.Fatal("a getter waited on the data path")
	}
	if device := connectedDevice(proxy.devices(), testDeviceA); device == nil || device.DisplayName != "Held" {
		t.Fatalf("devices while the data path is held = %s", testDevicesString(proxy.devices()))
	}

	func() {
		proxy.listen.stateLock.Lock()
		defer proxy.listen.stateLock.Unlock()
		proxy.listen.writeGate = nil
	}()
	close(gate.released)
	pong := make([]byte, 4)
	if _, err := io.ReadFull(reader, pong); err != nil || string(pong) != "pong" {
		t.Fatalf("pong after the release: %q %v", pong, err)
	}
}

// The leases of the hotspot's dhcp servers name the devices; a lease's name
// is what its client sent, so only printable characters are kept.
func TestHotspotHostNamesFromLeases(t *testing.T) {
	dnsmasq := parseDnsmasqLeases(strings.Join([]string{
		"1733400000 02:00:00:00:00:01 192.0.2.23 laptop-one 01:02:00:00:00:00:01",
		"1733400000 02:00:00:00:00:02 192.0.2.24 * 01:02:00:00:00:00:02",
		"1733400000 02:00:00:00:00:03 192.0.2.25 tab\x07let *",
		"duid 00:01:00:01:02:00:00:00:00:09",
		"1733400000 1234 2001:db8::25 phone-six *",
		"",
	}, "\n"))
	want := map[netip.Addr]string{
		netip.MustParseAddr("192.0.2.23"): "laptop-one",
		netip.MustParseAddr("192.0.2.25"): "tablet",
	}
	if len(dnsmasq) != len(want) {
		t.Fatalf("dnsmasq leases = %v, want %v", dnsmasq, want)
	}
	for address, hostName := range want {
		if dnsmasq[address] != hostName {
			t.Errorf("dnsmasq %s = %q, want %q", address, dnsmasq[address], hostName)
		}
	}

	bootpd := parseBootpdLeases(strings.Join([]string{
		"{",
		"\tname=Phone-Example",
		"\tip_address=198.51.100.3",
		"\thw_address=1,2:0:0:0:0:1",
		"\tlease=0x6751a2b0",
		"}",
		"{",
		"\tip_address=198.51.100.4",
		"}",
		"{",
		"\tname=no-address",
		"}",
	}, "\n"))
	if len(bootpd) != 1 || bootpd[netip.MustParseAddr("198.51.100.3")] != "Phone-Example" {
		t.Fatalf("bootpd leases = %v", bootpd)
	}
	if long := cleanHotspotHostName(strings.Repeat("a", 300)); len(long) != maxHotspotHostNameLength {
		t.Fatalf("a long name kept %d bytes", len(long))
	}
}

// A device that joins is named by the leases where the system keeps them.
func TestHotspotProxyDeviceHostName(t *testing.T) {
	proxy := newTestDevicesProxy(t, &memoryHotspotProxyStore{}, func(settings *hotspotProxySettings) {
		settings.hostNames = func() map[netip.Addr]string {
			return map[netip.Addr]string{testDeviceA: "laptop-one"}
		}
	})
	proxy.connect(t, testDeviceA)
	joined := proxy.events.next(t)
	if joined.Device.HostName != "laptop-one" || joined.Device.DisplayName != "laptop-one" {
		t.Fatalf("join = %+v", joined.Device)
	}
	proxy.hotspotProxy.SetDeviceLabel(joined.Device.DeviceId, "Couch laptop")
	if device := connectedDevice(proxy.devices(), testDeviceA); device.DisplayName != "Couch laptop" || device.HostName != "laptop-one" {
		t.Fatalf("labelled device = %+v", device)
	}
	proxy.connect(t, testDeviceB)
	if joinedB := proxy.events.next(t); joinedB.Device.HostName != "" || joinedB.Device.DisplayName != "192.168.43.21" {
		t.Fatalf("join of a device with no lease = %+v", joinedB.Device)
	}
}

// A label is trimmed and cut to its length, and past the label limit the
// least recently set goes first.
func TestHotspotProxyDeviceLabelLimits(t *testing.T) {
	clock := &testClock{time: time.UnixMilli(1_700_000_000_000)}
	store := &memoryHotspotProxyStore{}
	proxy := newTestDevicesProxy(t, store, func(settings *hotspotProxySettings) {
		settings.now = clock.now
		settings.maxDeviceLabelCount = 2
		settings.maxDeviceLabelLength = 5
	})
	for _, address := range []netip.Addr{testDeviceA, testDeviceB, testDeviceC} {
		clock.advance(time.Second)
		proxy.hotspotProxy.SetDeviceLabel(address.String(), " abcdefgh ")
	}
	stored := store.GetHotspotProxyDevicePreferences()
	if stored.Labels.Len() != 2 {
		t.Fatalf("stored labels = %d, want 2", stored.Labels.Len())
	}
	for i := range stored.Labels.Len() {
		label := stored.Labels.Get(i)
		if label.Address == testDeviceA.String() || label.Label != "abcde" {
			t.Fatalf("stored label %+v", label)
		}
	}
	// not an address: nothing changes
	proxy.hotspotProxy.SetDeviceLabel("not-a-device", "x")
	proxy.hotspotProxy.DisconnectDevice("2001:db8::1")
	if devices := proxy.devices(); devices.Blocked.Len() != 0 {
		t.Fatalf("an id that is no ipv4 address was blocked: %s", testDevicesString(devices))
	}
}

// A device joined at a restart that does not come back within the rejoin
// window is forgotten as the window ends: after the next restart, a join at
// its address, which may be a new device's, notifies. The devices that came
// back are rejoins again.
func TestHotspotProxyRejoinWindowForgetsDevicesThatNeverCameBack(t *testing.T) {
	clock := &testClock{time: time.UnixMilli(1_700_000_000_000)}
	store := &memoryHotspotProxyStore{}
	proxy := newTestDevicesProxy(t, store, func(settings *hotspotProxySettings) {
		settings.now = clock.now
	})
	proxy.hotspotProxy.SetNotifyOnJoin(true)
	proxy.connect(t, testDeviceA)
	proxy.connect(t, testDeviceB)
	proxy.events.next(t)
	proxy.events.next(t)
	waitForStoredJoinedAddresses(t, store, testDeviceA, testDeviceB)

	restart := func() {
		t.Helper()
		proxy.hotspotProxy.SetEnabled(false)
		proxy.hotspotProxy.SetEnabled(true)
		proxy.httpAddress = proxy.listen.actualAddress(t, "192.168.43.1:8080")
	}
	restart()
	for range 2 {
		if left := proxy.events.next(t); left.Reason != sdk.HotspotProxyDeviceLeftStopped {
			t.Fatalf("leave at the restart = %+v", left)
		}
	}
	// a comes back within the window; b never does
	proxy.connect(t, testDeviceA)
	if rejoined := proxy.events.next(t); !rejoined.Rejoin || rejoined.Notify {
		t.Fatalf("a's join after the restart = %+v %+v", rejoined, rejoined.Device)
	}
	clock.advance(defaultHotspotProxySettings().rejoinWindow + time.Second)
	// the window is over as c joins: c is new, and b is forgotten
	proxy.connect(t, testDeviceC)
	if joined := proxy.events.next(t); joined.Rejoin || !joined.Notify {
		t.Fatalf("c's join after the window = %+v %+v", joined, joined.Device)
	}
	waitForStoredJoinedAddresses(t, store, testDeviceA, testDeviceC)

	restart()
	for range 2 {
		if left := proxy.events.next(t); left.Reason != sdk.HotspotProxyDeviceLeftStopped {
			t.Fatalf("leave at the second restart = %+v", left)
		}
	}
	proxy.connect(t, testDeviceB)
	if joined := proxy.events.next(t); joined.Rejoin || !joined.Notify {
		t.Fatalf("a join at the address that never came back = %+v %+v", joined, joined.Device)
	}
	for _, address := range []netip.Addr{testDeviceA, testDeviceC} {
		proxy.connect(t, address)
		if rejoined := proxy.events.next(t); !rejoined.Rejoin || rejoined.Notify || rejoined.Device.Address != address.String() {
			t.Fatalf("join after the second restart = %+v %+v", rejoined, rejoined.Device)
		}
	}
}
