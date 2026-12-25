//go:build !ios && !android && !js

package sdk

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/gossip"
	"github.com/urnetwork/connect/protocol"
)

// The provider extender role in the sdk (EXTENDER.md G1 to G3, F3).
//
// The operator is two httptest servers, one per family loopback, exactly as
// the api-v4 and api-v6 hosts an activation is posted to, plus a third that
// answers `/hello`. The loop is single threaded, so the hello of pass n+1
// proves pass n ran to completion, which is what every cadence assertion here
// waits on rather than a clock.
//
// The carriers bind ephemeral loopback ports through the provider settings
// seam, and every address the operator publishes is a documentation address,
// so nothing outside the machine is touched.

// The addresses the fixture operator publishes for each family.
const (
	testProvideExtenderIpv4 = "198.51.100.11"
	testProvideExtenderIpv6 = "2001:db8::11"
)

// The space these tests run under, and the host its records are keyed by.
const testProvideExtenderHost = "space.example"

// Synthetic encoding tld of the dns carrier in these tests.
const testProvideExtenderDnsTld = "x.example."

// testExtenderClock is the only clock the activation loop reads, so every
// cadence decision is a step rather than a wait.
type testExtenderClock struct {
	stateLock sync.Mutex
	now       time.Time
}

// The fixture clock starts at the real instant: the directory judges a
// record's expiry against the process clock, so a record signed in a fake
// epoch would be expired the moment it is applied.
func newTestExtenderClock() *testExtenderClock {
	return &testExtenderClock{now: time.Now()}
}

func (self *testExtenderClock) Now() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.now
}

func (self *testExtenderClock) advance(d time.Duration) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.now = self.now.Add(d)
}

// One activation post as the operator saw it.
type testProvideExtenderPost struct {
	ipVersion int
	args      *connect.ExtenderActivateArgs
	byJwt     string
}

// testProvideExtenderOperator serves `/network/extender-activate` and
// `/hello` for both families (C2, C7).
type testProvideExtenderOperator struct {
	clock          *testExtenderClock
	rootPrivateKey ed25519.PrivateKey

	v4Url    string
	v6Url    string
	helloUrl string

	posts  chan *testProvideExtenderPost
	hellos chan struct{}

	stateLock     sync.Mutex
	clientAddress string
	// a token the operator answers 401, as it does a removed client's; "" for none
	refusedJwt string
	// non-empty refuses every activation with this message
	refusal string
	// refuses every activation of a public key, by its hex, with its message,
	// as the operator refuses a key another network holds (C2c)
	keyRefusals map[string]string
	// the address published for each family, which a test moves to prove a
	// stale mesh address is dropped rather than kept (G2, D2)
	publishedIps map[int]string
	postCounts   map[int]int
	activatedIps map[int]string
	// keeps each signed record newer than the last, which is what the newest
	// wins rule of B5 needs when two activations land in the same instant
	issueSerial int
	// signs the camouflage key an activation posts into its record, as an
	// operator with phase 14b does; off ignores it, as one without does
	signCamouflageKey bool
	// has the record require tcp-camouflage-v1 when it carries a key, as an
	// operator does for an extender in its capability cohort
	requireCamouflage bool
	// the lifetime of a record, zero for the fixture's two weeks
	recordLifetime time.Duration
	// says on each activation that it keeps each address's ports
	// (connect.ExtenderActivateResult.AddressPorts, connect EXTENDER.md S10), as
	// an operator with them does; off says nothing, as one without does
	addressPorts bool
}

func newTestProvideExtenderOperator(
	t *testing.T,
	clock *testExtenderClock,
	rootPrivateKey ed25519.PrivateKey,
) *testProvideExtenderOperator {
	t.Helper()
	operator := &testProvideExtenderOperator{
		clock:          clock,
		rootPrivateKey: rootPrivateKey,
		posts:          make(chan *testProvideExtenderPost, 64),
		hellos:         make(chan struct{}, 64),
		clientAddress:  testProvideExtenderIpv4 + ":41001",
		publishedIps: map[int]string{
			4: testProvideExtenderIpv4,
			6: testProvideExtenderIpv6,
		},
		postCounts:   map[int]int{},
		activatedIps: map[int]string{},
	}
	v4Server := newTestProvideExtenderServer(t, "127.0.0.1", operator.familyHandler(4))
	v6Server := newTestProvideExtenderServer(t, "[::1]", operator.familyHandler(6))
	helloServer := newTestProvideExtenderServer(t, "127.0.0.1", http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			select {
			case operator.hellos <- struct{}{}:
			default:
			}
			operator.writeHello(w)
		}))
	t.Cleanup(func() {
		v4Server.Close()
		v6Server.Close()
		helloServer.Close()
	})
	operator.v4Url = v4Server.URL
	operator.v6Url = v6Server.URL
	operator.helloUrl = helloServer.URL
	return operator
}

// One httptest server on the given loopback address, which is how a family api
// host is reached without any name service.
func newTestProvideExtenderServer(
	t *testing.T,
	loopbackHost string,
	handler http.Handler,
) *httptest.Server {
	t.Helper()
	listener, err := net.Listen("tcp", loopbackHost+":0")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	return server
}

func (self *testProvideExtenderOperator) familyHandler(ipVersion int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hello" {
			self.writeHello(w)
			return
		}
		if r.URL.Path != connect.ExtenderActivatePath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		args := &connect.ExtenderActivateArgs{}
		if err := json.NewDecoder(r.Body).Decode(args); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		self.stateLock.Lock()
		refusal := self.refusal
		if keyRefusal, ok := self.keyRefusals[args.PublicKeyHex]; ok && refusal == "" {
			refusal = keyRefusal
		}
		self.postCounts[ipVersion] += 1
		byJwt := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		tokenRefused := byJwt != "" && byJwt == self.refusedJwt
		self.stateLock.Unlock()
		select {
		case self.posts <- &testProvideExtenderPost{ipVersion: ipVersion, args: args, byJwt: byJwt}:
		default:
		}
		if tokenRefused {
			http.Error(w, "Not authorized.", http.StatusUnauthorized)
			return
		}

		if refusal != "" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(&connect.ExtenderActivateResult{
				Activated: false,
				Error:     refusal,
			})
			return
		}
		result, err := self.activateResult(ipVersion, args)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	})
}

func (self *testProvideExtenderOperator) writeHello(w http.ResponseWriter) {
	self.stateLock.Lock()
	clientAddress := self.clientAddress
	self.stateLock.Unlock()
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"client_address":%q}`, clientAddress)
}

// The signed answer of one activation: this extender's own record for every
// family it has activated so far (C2).
func (self *testProvideExtenderOperator) activateResult(
	ipVersion int,
	args *connect.ExtenderActivateArgs,
) (*connect.ExtenderActivateResult, error) {
	publicKey, err := connect.ParseExtenderPublicKeyHex(args.PublicKeyHex)
	if err != nil {
		return nil, err
	}
	now := self.clock.Now()

	self.stateLock.Lock()
	ip := self.publishedIps[ipVersion]
	self.activatedIps[ipVersion] = ip
	activatedIps := []string{}
	for _, activatedIpVersion := range []int{4, 6} {
		if activatedIp, ok := self.activatedIps[activatedIpVersion]; ok {
			activatedIps = append(activatedIps, activatedIp)
		}
	}
	self.issueSerial += 1
	issueTime := now.Add(time.Duration(self.issueSerial) * time.Millisecond)
	recordLifetime := 14 * 24 * time.Hour
	if 0 < self.recordLifetime {
		recordLifetime = self.recordLifetime
	}
	var realityPublicKey []byte
	var requiredCapabilities []string
	if self.signCamouflageKey && args.RealityPublicKeyHex != "" {
		var keyErr error
		if realityPublicKey, keyErr = connect.ParseExtenderRealityPublicKeyHex(args.RealityPublicKeyHex); keyErr != nil {
			self.stateLock.Unlock()
			return nil, keyErr
		}
		if self.requireCamouflage {
			requiredCapabilities = []string{connect.ExtenderCapabilityTcpCamouflageV1}
		}
	}
	addressPorts := self.addressPorts
	self.stateLock.Unlock()

	expireTime := now.Add(recordLifetime)
	addresses := []*protocol.ExtenderAddress{}
	for _, activatedIp := range activatedIps {
		addr := netip.MustParseAddr(activatedIp)
		addressIpVersion := 4
		if addr.Is6() {
			addressIpVersion = 6
		}
		addresses = append(addresses, &protocol.ExtenderAddress{
			Ip:        activatedIp,
			IpVersion: uint32(addressIpVersion),
			Carriers:  slices.Clone(args.Carriers),
		})
	}
	record, err := connect.SignExtenderRecord(self.rootPrivateKey, &protocol.ExtenderRecordBody{
		PublicKey:    publicKey,
		Addresses:    addresses,
		TcpPort:      uint32(args.TcpPort),
		UdpPort:      uint32(args.UdpPort),
		DnsPort:      uint32(args.DnsPort),
		DnsTld:       args.DnsTld,
		CountryCode:  "zz",
		IssueTimeMs:  uint64(issueTime.UnixMilli()),
		ExpireTimeMs: uint64(expireTime.UnixMilli()),
		NetworkHost:  testProvideExtenderHost,

		RealityPublicKey:     realityPublicKey,
		RequiredCapabilities: requiredCapabilities,
	})
	if err != nil {
		return nil, err
	}
	recordBytes, err := proto.Marshal(record)
	if err != nil {
		return nil, err
	}
	return &connect.ExtenderActivateResult{
		Activated:    true,
		Ip:           ip,
		IpVersion:    ipVersion,
		Carriers:     slices.Clone(args.Carriers),
		ExpireTime:   &expireTime,
		AllowedHosts: []string{testProvideExtenderHost, "*." + testProvideExtenderHost},
		Record:       base64.StdEncoding.EncodeToString(recordBytes),
		AddressPorts: addressPorts,
	}, nil
}

func (self *testProvideExtenderOperator) setClientAddress(clientAddress string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.clientAddress = clientAddress
}

// Moves the address this operator publishes for one family, which is what a
// host whose public address changed looks like from here.
func (self *testProvideExtenderOperator) setPublishedIp(ipVersion int, ip string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.publishedIps[ipVersion] = ip
}

// Answers 401 to every activation made with `refusedJwt`, "" for none.
func (self *testProvideExtenderOperator) setRefusedJwt(refusedJwt string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refusedJwt = refusedJwt
}

func (self *testProvideExtenderOperator) setRefusal(refusal string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refusal = refusal
}

// Refuses every activation of one public key with `refusal`, as the operator
// refuses a key another network holds (C2c).
func (self *testProvideExtenderOperator) setKeyRefusal(publicKey []byte, refusal string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.keyRefusals == nil {
		self.keyRefusals = map[string]string{}
	}
	self.keyRefusals[hex.EncodeToString(publicKey)] = refusal
}

func (self *testProvideExtenderOperator) postCount(ipVersion int) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.postCounts[ipVersion]
}

// testProvideExtenderFixture is one providing device whose extender role runs
// against the fixture operator on ephemeral loopback carriers.
type testProvideExtenderFixture struct {
	t     *testing.T
	clock *testExtenderClock

	rootPrivateKey ed25519.PrivateKey
	operator       *testProvideExtenderOperator

	networkSpaceManager *NetworkSpaceManager
	networkSpace        *NetworkSpace
	device              *DeviceLocal
	storagePath         string

	tcpPort int
	udpPort int
	dnsPort int
	// whether the role serves the peer-to-peer webrtc carrier as the device's
	// default has it (connect/EXTENDER.md S8). Off unless a test opts in: the
	// other tests are of the socket carriers and expect what they post and
	// bind to be those alone (device_local_extender_webrtc_test.go)
	webRtc bool

	// the statuses the change listener reported
	statuses chan *ExtenderProvideStatus

	stateLock  sync.Mutex
	wakeSerial int
}

// Builds the space, the device and the operator, and turns provide on, which
// is what starts the role (G2). configure runs on the role's settings before
// it is built.
func newTestProvideExtenderFixture(
	t *testing.T,
	configure func(settings *deviceLocalExtenderSettings),
) *testProvideExtenderFixture {
	t.Helper()
	return newTestProvideExtenderFixtureWithDevice(t, nil, configure)
}

// The same fixture with the device's own settings adjusted first, which is how
// a test reaches the provider egress the relay dials through (G2).
func newTestProvideExtenderFixtureWithDevice(
	t *testing.T,
	configureDevice func(settings *DeviceLocalSettings),
	configure func(settings *deviceLocalExtenderSettings),
) *testProvideExtenderFixture {
	t.Helper()
	return newTestProvideExtenderFixtureWithSpace(t, nil, configureDevice, configure)
}

// The same fixture over a space `newSpace` built, which is how a test runs the
// role on a url-only space (F1). Nil builds the manager-backed space these
// tests otherwise use, which is what an app has.
func newTestProvideExtenderFixtureWithSpace(
	t *testing.T,
	newSpace func(ctx context.Context) *NetworkSpace,
	configureDevice func(settings *DeviceLocalSettings),
	configure func(settings *deviceLocalExtenderSettings),
) *testProvideExtenderFixture {
	t.Helper()
	return newTestProvideExtenderFixtureWithOptions(t, &testProvideExtenderFixtureOptions{
		newSpace:        newSpace,
		configureDevice: configureDevice,
		configure:       configure,
	})
}

// What a fixture is built with beyond the defaults.
type testProvideExtenderFixtureOptions struct {
	newSpace        func(ctx context.Context) *NetworkSpace
	configureDevice func(settings *DeviceLocalSettings)
	configure       func(settings *deviceLocalExtenderSettings)
	// the device's client jwt, "" for none, and the client it names; a zero
	// client takes a new id
	byJwt    string
	clientId connect.Id
	// runs once the space and the operator exist and before the device
	// provides, so the role's first post already meets what it set
	prepare func(fixture *testProvideExtenderFixture)
	// runs once the device exists and before it provides, so the role is
	// built from what it set on the device's provider
	beforeProvide func(device *DeviceLocal)
	// leaves the role's webrtc carrier as the device and its provider set it,
	// on by default (testProvideExtenderFixture.webRtc)
	webRtc bool
}

func newTestProvideExtenderFixtureWithOptions(
	t *testing.T,
	options *testProvideExtenderFixtureOptions,
) *testProvideExtenderFixture {
	t.Helper()
	newSpace := options.newSpace
	configureDevice := options.configureDevice
	configure := options.configure
	testEnableExtenderNode(t)
	testEnableExtenderProvideRole(t)

	storagePath, err := os.MkdirTemp("", "test_provide_extender")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(storagePath) })

	_, rootPrivateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clock := newTestExtenderClock()
	operator := newTestProvideExtenderOperator(t, clock, rootPrivateKey)

	// the quic and dns carriers each need a udp port of their own
	udpPorts := testFreeUdpPorts(t, 2)
	fixture := &testProvideExtenderFixture{
		t:              t,
		clock:          clock,
		rootPrivateKey: rootPrivateKey,
		operator:       operator,
		storagePath:    storagePath,
		tcpPort:        testFreeTcpPort(t),
		udpPort:        udpPorts[0],
		dnsPort:        udpPorts[1],
		webRtc:         options.webRtc,
		statuses:       make(chan *ExtenderProvideStatus, 256),
	}

	rootPublicKey := rootPrivateKey.Public().(ed25519.PublicKey)
	if newSpace != nil {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		fixture.networkSpace = newSpace(ctx)
		t.Cleanup(fixture.networkSpace.Close)
		// a url-only space takes its anchor from the bundled table, which
		// names no synthetic host, so the fixture root key is installed the
		// way a hello answer installs one (B4)
		keySet, err := connect.NewExtenderRootKeySetFromHex(hex.EncodeToString(rootPublicKey))
		if err != nil {
			t.Fatal(err)
		}
		// a space that derives no extender network keeps no directory, which
		// is the space a start error is tested on
		if fixture.networkSpace.extenderDirectory != nil {
			fixture.networkSpace.extenderDirectory.SetRootKeys(keySet)
		}
	} else {
		fixture.networkSpaceManager = NewNetworkSpaceManager(storagePath)
		fixture.networkSpace = fixture.networkSpaceManager.updateNetworkSpace(
			NewNetworkSpaceKey(testProvideExtenderHost, "main"),
			func(values *NetworkSpaceValues) {
				values.ExtenderRootPublicKeys = []string{hex.EncodeToString(rootPublicKey)}
			},
		)
		t.Cleanup(fixture.networkSpaceManager.Close)
	}

	settings := DefaultDeviceLocalSettings()
	settings.AllowProvider = true
	settings.Verbose = false
	settings.DisableLogging = true
	settings.providerExtenderSettings = func(extenderSettings *deviceLocalExtenderSettings) {
		fixture.configureExtender(extenderSettings)
		if configure != nil {
			configure(extenderSettings)
		}
	}
	if configureDevice != nil {
		configureDevice(settings)
	}
	if options.prepare != nil {
		options.prepare(fixture)
	}
	clientId := options.clientId
	if clientId == (connect.Id{}) {
		clientId = connect.NewId()
	}
	device, err := newDeviceLocalWithOverrides(
		fixture.networkSpace, options.byJwt, "", "", "", NewId(), settings, clientId)
	if err != nil {
		t.Fatal(err)
	}
	fixture.device = device
	t.Cleanup(func() {
		_ = device.CloseAndWait(context.Background())
	})

	device.AddExtenderProvideStatusChangeListener(
		&testProvideExtenderStatusListener{fixture: fixture})

	if options.beforeProvide != nil {
		options.beforeProvide(device)
	}
	// providing is what the role follows (G2)
	device.SetProvideMode(ProvideModePublic)
	return fixture
}

// The role's settings: ephemeral loopback carriers, the fixture operator, and
// the fake clock every cadence decision reads.
func (self *testProvideExtenderFixture) configureExtender(settings *deviceLocalExtenderSettings) {
	if !self.webRtc {
		settings.WebRtcCarrier = false
	}
	settings.TcpPort = self.tcpPort
	settings.UdpPort = self.udpPort
	settings.DnsPort = self.dnsPort
	settings.DnsTld = testProvideExtenderDnsTld
	settings.Listen = func(network string, address string) (net.Listener, error) {
		return net.Listen(network, testLoopbackAddress(address))
	}
	settings.ListenPacket = func(network string, address string) (net.PacketConn, error) {
		return net.ListenPacket(network, testLoopbackAddress(address))
	}
	// the bundled spoof list is empty until operations provide it (A10); a
	// synthetic name keeps the whitelist shape explicit here
	settings.SpoofDomains = []string{"spoof.example"}
	settings.ApiUrlV4 = self.operator.v4Url
	settings.ApiUrlV6 = self.operator.v6Url
	settings.ApiUrl = ""
	settings.HelloUrl = self.operator.helloUrl
	// one dialer, so one request reaches the operator per call: the resilient
	// variants race the same request and would count a pass more than once
	strategySettings := testOfflineClientStrategySettings()
	strategySettings.EnableResilient = false
	// the operator and the carriers are on loopback; the peer records carry
	// documentation addresses, which the pinger never sends to
	strategySettings.ConnectSettings.DialContextSettings = testLoopbackDialContextSettings()
	settings.ClientStrategySettings = strategySettings
	// every stepped pass advances the clock by at least this, so the caller
	// address check -- the pass barrier -- runs on every step
	settings.AddressCheckTimeout = 1 * time.Minute
	settings.RequestTimeout = 20 * time.Second
	settings.Now = self.clock.Now
	settings.IpVersionSupported = func(ipVersion int) bool { return true }
	settings.ConfigureActivator = func(activatorSettings *connect.ExtenderActivatorSettings) {
		// the post a revocation owes goes at once, which is what a test here waits on
		activatorSettings.RevokedPostJitter = -1
	}
}

// The loopback form of a carrier bind address, so a test never binds a
// wildcard port on the machine it runs on.
func testLoopbackAddress(address string) string {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return address
	}
	return net.JoinHostPort("127.0.0.1", port)
}

// The ports the tests bind themselves: below the range the kernel picks from
// for a bind to port 0 (10240 up on the nightly's host), so another process's
// such bind cannot take a port between the check that it is free and the
// test's bind.
const (
	testPortMin = 2048
	testPortEnd = 10240
)

// The last port handed out, from a random start so processes side by side
// rarely look at the same one.
var testPortCursor = func() *atomic.Uint64 {
	cursor := &atomic.Uint64{}
	cursor.Store(uint64(mathrand.IntN(testPortEnd - testPortMin)))
	return cursor
}()

// The next port that `bind` can take on loopback. Successive calls return
// distinct ports.
func testFreePort(t *testing.T, bind func(address string) (io.Closer, error)) int {
	t.Helper()
	for range testPortEnd - testPortMin {
		port := testPortMin + int(testPortCursor.Add(1)%(testPortEnd-testPortMin))
		if bound, err := bind(fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			bound.Close()
			return port
		}
	}
	t.Fatal("no free port on loopback")
	return 0
}

// One free tcp port on loopback.
func testFreeTcpPort(t *testing.T) int {
	t.Helper()
	return testFreePort(t, func(address string) (io.Closer, error) {
		return net.Listen("tcp", address)
	})
}

// Free udp ports on loopback, distinct from each other, released for the
// caller to bind: a fixture whose quic and dns ports are one refuses to listen
// with two udp carriers on one port.
func testFreeUdpPorts(t *testing.T, count int) []int {
	t.Helper()
	ports := make([]int, 0, count)
	for range count {
		ports = append(ports, testFreePort(t, func(address string) (io.Closer, error) {
			return net.ListenPacket("udp", address)
		}))
	}
	return ports
}

// A udp port on loopback held bound for the test, as another process would
// hold it. Binding port 0 and keeping the socket leaves no moment in which
// the port is free.
func testHeldUdpPort(t *testing.T) int {
	t.Helper()
	packetConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { packetConn.Close() })
	return packetConn.LocalAddr().(*net.UDPAddr).Port
}

type testProvideExtenderStatusListener struct {
	fixture *testProvideExtenderFixture
}

func (self *testProvideExtenderStatusListener) ExtenderProvideStatusChanged(
	status *ExtenderProvideStatus,
) {
	select {
	case self.fixture.statuses <- status:
	default:
	}
}

// Wakes the activation loop with a directory change, which is a wake it
// already selects on. Each call adds a fresh unverified address so the change
// is real.
func (self *testProvideExtenderFixture) wake() {
	self.stateLock.Lock()
	self.wakeSerial += 1
	serial := self.wakeSerial
	self.stateLock.Unlock()
	self.networkSpace.extenderDirectory.AddBootstrap(
		netip.MustParseAddr(fmt.Sprintf("203.0.113.%d", serial)), connect.ExtenderSourceDns)
}

// Waits for the loop to begin one pass, which its caller address check marks.
// Because the loop is single threaded, this also proves every earlier pass
// finished.
func (self *testProvideExtenderFixture) waitPass() {
	self.t.Helper()
	select {
	case <-self.operator.hellos:
	case <-time.After(testingScaled(60 * time.Second)):
		self.t.Fatal("the activation loop did not run a pass")
	}
}

// Advances the fake clock, wakes the loop and waits for the pass it starts.
func (self *testProvideExtenderFixture) step(d time.Duration) {
	self.t.Helper()
	self.clock.advance(d)
	self.wake()
	self.waitPass()
}

func (self *testProvideExtenderFixture) waitPost() *testProvideExtenderPost {
	self.t.Helper()
	select {
	case post := <-self.operator.posts:
		return post
	case <-time.After(testingScaled(60 * time.Second)):
		self.t.Fatal("the activation loop did not post an activation")
		return nil
	}
}

// Waits for a status the predicate accepts, reported through the change
// listener (F3).
func (self *testProvideExtenderFixture) waitStatus(
	name string,
	accept func(status *ExtenderProvideStatus) bool,
) *ExtenderProvideStatus {
	self.t.Helper()
	deadline := time.After(testingScaled(60 * time.Second))
	for {
		select {
		case status := <-self.statuses:
			if accept(status) {
				return status
			}
		case <-deadline:
			self.t.Fatalf(
				"the status never reported %s, last = %+v",
				name, self.device.GetExtenderProvideStatus())
			return nil
		}
	}
}

// The node the space runs, once any swap under way has installed it: the first
// post's answer rebuilds the node, and the space runs none in between.
func (self *testProvideExtenderFixture) waitExtenderNode() *spaceExtenderNode {
	self.t.Helper()
	deadline := time.After(testingScaled(60 * time.Second))
	for {
		update := self.networkSpace.extenderNodeMonitor.NotifyChannel()
		if extenderNode := self.networkSpace.getExtenderNode(); extenderNode != nil {
			return extenderNode
		}
		select {
		case <-update:
		case <-deadline:
			self.t.Fatal("the space runs no node")
		}
	}
}

// Waits for the space's extender node to advertise exactly these mesh
// addresses. The node is rebuilt on every change of the activated set, so this
// is the barrier for both the first activation and a moved address (G2, D2).
func (self *testProvideExtenderFixture) waitNodeListenAddrs(expectedAddrs []string) {
	self.t.Helper()
	slices.Sort(expectedAddrs)
	deadline := time.After(testingScaled(60 * time.Second))
	for {
		// every swap notifies this monitor, so the subscribe belongs before
		// the read: a rebuild in between wakes the next wait rather than
		// being lost
		update := self.networkSpace.extenderNodeMonitor.NotifyChannel()
		extenderNode := self.networkSpace.getExtenderNode()
		listenAddrs := []string{}
		if extenderNode.role() == gossip.NodeRoleExtender {
			for _, listenAddr := range extenderNode.node.ListenAddrs() {
				listenAddrs = append(listenAddrs, listenAddr.String())
			}
			slices.Sort(listenAddrs)
			if slices.Equal(listenAddrs, expectedAddrs) {
				return
			}
		}
		select {
		case <-update:
		case <-deadline:
			self.t.Fatalf(
				"node role = %q with addrs %v, expected an extender node at %v",
				extenderNode.role(), listenAddrs, expectedAddrs)
		}
	}
}

// The role of this device, nil when it runs none.
func (self *testProvideExtenderFixture) extender() *deviceLocalExtender {
	self.device.stateLock.Lock()
	provider := self.device.provider
	self.device.stateLock.Unlock()
	if provider == nil {
		return nil
	}
	provider.stateLock.Lock()
	defer provider.stateLock.Unlock()
	return provider.extender
}

// The own directory entry of this extender's key, nil when it has none.
func (self *testProvideExtenderFixture) ownEntry(ip string) *connect.ExtenderDirectoryEntry {
	publicKey := self.extender().publicKey
	for _, entry := range self.networkSpace.extenderDirectory.Snapshot().Entries {
		if entry.Ip.String() == ip && slices.Equal(entry.PublicKey, publicKey) {
			return entry
		}
	}
	return nil
}

// A providing desktop binds all three carriers, activates over v4 and over v6,
// appears in its own directory, becomes a listening extender node, and reports
// every step through the status listener (G2, G3, F3).
func TestDeviceLocalProviderExtenderActivatesEveryFamily(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)

	fixture.waitPass()
	posts := map[int]*testProvideExtenderPost{}
	for range 2 {
		post := fixture.waitPost()
		posts[post.ipVersion] = post
	}
	if len(posts) != 2 {
		t.Fatalf("posts = %v, expected one per family", posts)
	}

	expectedCarriers := []string{
		connect.ExtenderCarrierTcp,
		connect.ExtenderCarrierQuic,
		connect.ExtenderCarrierDns,
	}
	for ipVersion, post := range posts {
		if !slices.Equal(post.args.Carriers, expectedCarriers) {
			t.Fatalf("v%d carriers = %v, expected %v", ipVersion, post.args.Carriers, expectedCarriers)
		}
		if post.args.TcpPort != fixture.tcpPort ||
			post.args.UdpPort != fixture.udpPort ||
			post.args.DnsPort != fixture.dnsPort {
			t.Fatalf("v%d ports = %d/%d/%d, expected the bound carriers",
				ipVersion, post.args.TcpPort, post.args.UdpPort, post.args.DnsPort)
		}
		if post.args.DnsTld != testProvideExtenderDnsTld {
			t.Fatalf("v%d dns tld = %q", ipVersion, post.args.DnsTld)
		}
		// the dns ports that actually bound, which the operator probes one by
		// one (L2). Only the unprivileged carrier is bound here
		if !slices.Equal(post.args.DnsPorts, []int{fixture.dnsPort}) {
			t.Fatalf("v%d dns ports = %v, expected the bound carrier %d",
				ipVersion, post.args.DnsPorts, fixture.dnsPort)
		}
	}

	status := fixture.waitStatus("both families activated", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})
	if !status.Enabled || !status.Listening {
		t.Fatalf("status = %+v, expected an enabled listening extender", status)
	}
	if status.ListenError != "" {
		t.Fatalf("listen error = %q, expected every carrier to bind", status.ListenError)
	}
	if status.Ipv4 != testProvideExtenderIpv4 || status.Ipv6 != testProvideExtenderIpv6 {
		t.Fatalf("status addresses = %s / %s", status.Ipv4, status.Ipv6)
	}
	if status.LastActivationError != "" || status.LastActivationTime == 0 {
		t.Fatalf("status = %+v, expected a clean activation", status)
	}
	if status.RevokedTime != 0 {
		t.Fatalf("revoked time = %d, expected none", status.RevokedTime)
	}
	if status.DnsPorts != strconv.Itoa(fixture.dnsPort) {
		t.Fatalf("status dns ports = %q, expected the bound carrier %d",
			status.DnsPorts, fixture.dnsPort)
	}
	// and the state an app renders, derived from exactly these fields (N3)
	if !status.Supported {
		t.Fatalf("status = %+v, expected a build that carries the role", status)
	}
	if status.State != ExtenderProvideStateActive || status.ErrorCase != "" || status.Reason != "" {
		t.Fatalf("state = %q, %q, %q, expected active with nothing to say",
			status.State, status.ErrorCase, status.Reason)
	}

	// the operator's record for this extender's own key is in the directory,
	// with the carriers the activation proved (C2, E1)
	for _, ip := range []string{testProvideExtenderIpv4, testProvideExtenderIpv6} {
		entry := fixture.ownEntry(ip)
		if entry == nil {
			t.Fatalf("%s is not in the directory under the extender key", ip)
		}
		if entry.State != connect.ExtenderStateActive {
			t.Fatalf("%s state = %q, expected active", ip, entry.State)
		}
		if !slices.Equal(entry.Carriers, expectedCarriers) {
			t.Fatalf("%s carriers = %v, expected %v", ip, entry.Carriers, expectedCarriers)
		}
	}

	// the space's node is now a listening extender node, advertising one mesh
	// address per activated family (D2, G2)
	fixture.waitNodeListenAddrs([]string{
		fmt.Sprintf("/ip4/%s/tcp/%d", testProvideExtenderIpv4, fixture.tcpPort),
		fmt.Sprintf("/ip6/%s/tcp/%d", testProvideExtenderIpv6, fixture.tcpPort),
	})
}

// A revocation of this extender's own key, observed in the directory,
// re-activates at once and is reported in the status (G3, B5, F3).
func TestDeviceLocalProviderExtenderReactivatesOnRevocation(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)
	fixture.waitPass()
	fixture.waitPost()
	fixture.waitPost()
	fixture.waitStatus("activated", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})

	// the operator revoked this key; the record it signs next is newer, so the
	// addresses return to active
	fixture.clock.advance(1 * time.Hour)
	revocation, err := connect.SignExtenderRevocation(
		fixture.rootPrivateKey,
		&protocol.ExtenderRevocationBody{
			PublicKey:   fixture.extender().publicKey,
			IssueTimeMs: uint64(fixture.clock.Now().UnixMilli()),
			NetworkHost: testProvideExtenderHost,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.networkSpace.extenderDirectory.ApplyRevocation(revocation); err != nil {
		t.Fatal(err)
	}

	// the re-activation is immediate: it does not wait out the 24 hour tick,
	// and the record it issues is newer than the revocation, so the address
	// returns to active (B5)
	fixture.waitPost()
	fixture.waitStatus("re-activated", func(status *ExtenderProvideStatus) bool {
		return status.RevokedTime == 0 && status.ActivatedV4
	})
	if entry := fixture.ownEntry(testProvideExtenderIpv4); entry == nil ||
		entry.State != connect.ExtenderStateActive {
		t.Fatalf("the re-activated address is %+v, expected active", entry)
	}
}

// Once the network removes this device's client the operator refuses its token: one post
// hears so, and every loop of the role stops with it. A new token activates every family
// at once.
func TestDeviceLocalProviderExtenderStopsOnARefusedTokenUntilItChanges(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)
	fixture.waitPass()
	fixture.waitPost()
	fixture.waitPost()
	fixture.waitStatus("activated", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})
	provider := func() *deviceLocalProvider {
		fixture.device.stateLock.Lock()
		defer fixture.device.stateLock.Unlock()
		return fixture.device.provider
	}()

	fixture.operator.setRefusedJwt("removed-client-token")
	provider.SetByJwt("removed-client-token")
	fixture.step(24 * time.Hour)
	if post := fixture.waitPost(); post.byJwt != "removed-client-token" {
		t.Fatalf("posted with %q", post.byJwt)
	}
	fixture.waitStatus("refused", func(status *ExtenderProvideStatus) bool {
		return !status.ActivatedV4 && !status.ActivatedV6
	})
	if !provider.extenderTokenRefusal.Refused("removed-client-token", fixture.clock.Now()) {
		t.Fatal("the role kept the operator's word to itself")
	}
	if posts := fixture.operator.postCount(4) + fixture.operator.postCount(6); posts != 3 {
		t.Fatalf("posts = %d, expected the two that activated and the one refused", posts)
	}

	provider.SetByJwt("signed-in-again-token")
	for range 2 {
		if post := fixture.waitPost(); post.byJwt != "signed-in-again-token" {
			t.Fatalf("posted with %q", post.byJwt)
		}
	}
	fixture.waitStatus("activated again", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})
}

// A revocation that stands, because the operator refuses the re-activation, is
// what the status reports as revoked (F3, G3).
func TestDeviceLocalProviderExtenderReportsARevokedKey(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)
	fixture.waitPass()
	fixture.waitPost()
	fixture.waitPost()
	fixture.waitStatus("activated", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})

	fixture.operator.setRefusal("the tcp carrier did not answer")
	fixture.clock.advance(1 * time.Hour)
	revocation, err := connect.SignExtenderRevocation(
		fixture.rootPrivateKey,
		&protocol.ExtenderRevocationBody{
			PublicKey:   fixture.extender().publicKey,
			IssueTimeMs: uint64(fixture.clock.Now().UnixMilli()),
			NetworkHost: testProvideExtenderHost,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.networkSpace.extenderDirectory.ApplyRevocation(revocation); err != nil {
		t.Fatal(err)
	}

	status := fixture.waitStatus("revoked", func(status *ExtenderProvideStatus) bool {
		return status.RevokedTime != 0
	})
	if status.ActivatedV4 || status.ActivatedV6 {
		t.Fatalf("status = %+v, expected a revoked extender to be inactive", status)
	}
	if !strings.Contains(status.LastActivationError, "the tcp carrier did not answer") {
		t.Fatalf("last activation error = %q, expected the operator's refusal", status.LastActivationError)
	}
	// a revocation is the state whatever else the role reports, and the case
	// is the whole message (N3)
	if status.State != ExtenderProvideStateError ||
		status.ErrorCase != ExtenderProvideErrorRevoked ||
		status.Reason != "" {
		t.Fatalf("state = %q, %q, %q, expected the revoked error",
			status.State, status.ErrorCase, status.Reason)
	}

	// the operator accepts again on the next attempt, which the backoff holds
	// for ten minutes (G3)
	fixture.operator.setRefusal("")
	fixture.clock.advance(11 * time.Minute)
	fixture.wake()
	fixture.waitPost()
	fixture.waitStatus("recovered", func(status *ExtenderProvideStatus) bool {
		return status.RevokedTime == 0 && status.ActivatedV4
	})
}

// A caller address that no longer matches what the operator published
// re-activates on the address check (G3).
func TestDeviceLocalProviderExtenderReactivatesOnAddressChange(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)
	fixture.waitPass()
	fixture.waitPost()
	fixture.waitPost()

	// the same address changes nothing, and neither does a new source port:
	// every check arrives on its own connection
	fixture.step(2 * time.Minute)
	fixture.operator.setClientAddress(testProvideExtenderIpv4 + ":41002")
	fixture.step(2 * time.Minute)
	fixture.step(2 * time.Minute)
	if count := fixture.operator.postCount(4); count != 1 {
		t.Fatalf("posts with an unchanged address = %d, expected one", count)
	}

	// this host moved, so the operator sees a new caller address and publishes
	// the extender at it
	movedIpv4 := "198.51.100.12"
	fixture.operator.setPublishedIp(4, movedIpv4)
	fixture.operator.setClientAddress(movedIpv4 + ":41003")
	fixture.clock.advance(2 * time.Minute)
	fixture.wake()
	fixture.waitPost()
	if count := fixture.operator.postCount(4); count < 2 {
		t.Fatalf("posts after the address changed = %d, expected a re-activation", count)
	}
	fixture.waitStatus("the moved address", func(status *ExtenderProvideStatus) bool {
		return status.Ipv4 == movedIpv4
	})

	// the node is rebuilt on the new address, and the address this host no
	// longer has is gone rather than still advertised (G2, D2)
	expectedAddrs := []string{
		fmt.Sprintf("/ip4/%s/tcp/%d", movedIpv4, fixture.tcpPort),
		fmt.Sprintf("/ip6/%s/tcp/%d", testProvideExtenderIpv6, fixture.tcpPort),
	}
	fixture.waitNodeListenAddrs(expectedAddrs)
}

// The relay's forward dial is the device's own egress, so a relayed connection
// never enters the device's tunnel, and the extender narrows it by the
// client's family itself (A7, G2).
func TestDeviceLocalProviderExtenderRelaysThroughTheDeviceEgress(t *testing.T) {
	dials := make(chan string, 8)
	fixture := newTestProvideExtenderFixtureWithDevice(
		t,
		func(settings *DeviceLocalSettings) {
			settings.ProviderDialContextSettings = &connect.DialContextSettings{
				DialContext: func(
					ctx context.Context,
					network string,
					address string,
				) (net.Conn, error) {
					select {
					case dials <- network + " " + address:
					default:
					}
					return nil, fmt.Errorf("the device egress is a test seam")
				},
			}
		},
		nil,
	)
	fixture.waitPass()

	dialContext := fixture.extender().settings.DialContext
	if dialContext == nil {
		t.Fatal("the role has no forward dial")
	}
	conn, err := dialContext(context.Background(), "tcp4", "dest.example:443")
	if conn != nil {
		conn.Close()
	}
	if err == nil {
		t.Fatal("the forward dial did not reach the device egress")
	}
	select {
	case dial := <-dials:
		if dial != "tcp4 dest.example:443" {
			t.Fatalf("forward dial = %q, expected the family narrowed destination", dial)
		}
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatal("the forward dial did not reach the device egress")
	}

	// the whitelist is the space's operator patterns (A5)
	expectedHosts := []string{testProvideExtenderHost, "*." + testProvideExtenderHost}
	if allowedHosts := fixture.extender().settings.AllowedHosts; !slices.Equal(allowedHosts, expectedHosts) {
		t.Fatalf("allowed hosts = %v, expected %v", allowedHosts, expectedHosts)
	}
}

// The relayed traffic the device reports is the role's own server counters
// (O1, O2): one session over the tcp carrier moves known chunks in each
// direction and the stats carry exactly those bytes and reads. The role that
// is turned off reports nil at once, and the one started again reports a
// fresh server's zero.
func TestDeviceLocalProviderExtenderStatsFollowTheRelay(t *testing.T) {
	const ingressChunkByteCount = 64
	const egressChunkByteCount = 96
	const chunkCount = 3

	// one raw destination: for every chunk it reads it answers a chunk of the
	// other size, so every relayed byte is the test's own
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	// each connection the destination accepts: the role's forward dial
	accepted := make(chan struct{}, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			select {
			case accepted <- struct{}{}:
			default:
			}
			go func() {
				defer conn.Close()
				ingressChunk := make([]byte, ingressChunkByteCount)
				egressChunk := bytes.Repeat([]byte("e"), egressChunkByteCount)
				for {
					if _, err := io.ReadFull(conn, ingressChunk); err != nil {
						return
					}
					if _, err := conn.Write(egressChunk); err != nil {
						return
					}
				}
			}()
		}
	}()
	endpointAddress := listener.Addr().String()

	fixture := newTestProvideExtenderFixtureWithDevice(
		t,
		func(settings *DeviceLocalSettings) {
			// the role's forward dial is the device egress, which sends every
			// destination to the raw endpoint
			settings.ProviderDialContextSettings = &connect.DialContextSettings{
				DialContext: func(
					ctx context.Context,
					network string,
					address string,
				) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", endpointAddress)
				},
			}
		},
		nil,
	)
	fixture.waitStatus("listening", func(status *ExtenderProvideStatus) bool {
		return status.Enabled && status.Listening
	})

	stats := fixture.device.GetExtenderStats()
	if stats == nil || *stats != (ExtenderStats{}) {
		t.Fatalf("stats = %+v while the role runs idle, expected zero", stats)
	}

	// one relayed session: each chunk is answered before the next is sent, so
	// a chunk is one read on each side, and the answer is written by the
	// endpoint only after the relay counted the chunk, so every count has
	// landed when the read returns. The first chunk waits for the role's
	// forward dial, which it makes once it has taken the stream over from its
	// http server: a chunk that came before was split there, the server's
	// background read holding its first byte, and relayed as two reads.
	connectSettings := connect.DefaultConnectSettings()
	connectSettings.ConnectTimeout = 10 * time.Second
	connectSettings.TlsTimeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), testingScaled(20*time.Second))
	defer cancel()
	conn, _, err := connect.DialExtender(
		ctx,
		connectSettings,
		&connect.ExtenderConfig{
			Profile: connect.ExtenderProfile{
				ConnectMode: connect.ExtenderConnectModeTcpTls,
				ServerName:  "front.example",
				Port:        fixture.tcpPort,
			},
			Ip:        netip.MustParseAddr("127.0.0.1"),
			PublicKey: fixture.extender().publicKey,
		},
		&connect.ExtenderDial{
			DestinationHost: testProvideExtenderHost,
			DestinationPort: 443,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(testingScaled(20 * time.Second))); err != nil {
		t.Fatal(err)
	}
	select {
	case <-accepted:
	case <-time.After(20 * time.Second):
		t.Fatal("the role did not dial the destination")
	}
	ingressChunk := bytes.Repeat([]byte("i"), ingressChunkByteCount)
	egressChunk := make([]byte, egressChunkByteCount)
	for i := range chunkCount {
		if _, err := conn.Write(ingressChunk); err != nil {
			t.Fatalf("chunk %d write: %s", i, err)
		}
		if _, err := io.ReadFull(conn, egressChunk); err != nil {
			t.Fatalf("chunk %d read: %s", i, err)
		}
	}

	expected := &ExtenderStats{
		IngressByteCount: chunkCount * ingressChunkByteCount,
		IngressReadCount: chunkCount,
		EgressByteCount:  chunkCount * egressChunkByteCount,
		EgressReadCount:  chunkCount,
	}
	connect.AssertEqual(t, fixture.device.GetExtenderStats(), expected)
	serverStats := fixture.extender().currentServer().Stats()
	connect.AssertEqual(t, serverStats.IngressByteCount, expected.IngressByteCount)
	connect.AssertEqual(t, serverStats.IngressReadCount, expected.IngressReadCount)
	connect.AssertEqual(t, serverStats.EgressByteCount, expected.EgressByteCount)
	connect.AssertEqual(t, serverStats.EgressReadCount, expected.EgressReadCount)
	conn.Close()

	// the role stops synchronously, so there is no series at once
	fixture.device.SetProvideExtender(false)
	if stats := fixture.device.GetExtenderStats(); stats != nil {
		t.Fatalf("stats = %+v with the role off, expected nil", stats)
	}
	// and a restarted role is a fresh server, counting from zero
	fixture.device.SetProvideExtender(true)
	stats = fixture.device.GetExtenderStats()
	if stats == nil || *stats != (ExtenderStats{}) {
		t.Fatalf("stats = %+v after a restart, expected a fresh zero", stats)
	}
}

// The opt-out stops the extender server, the activation loop and the extender
// node together, and turning it back on starts them again (F3, G2).
func TestDeviceLocalProviderExtenderOptOut(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)
	fixture.waitPass()
	fixture.waitPost()
	fixture.waitPost()
	fixture.waitStatus("activated", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})
	if !fixture.device.GetProvideExtender() {
		t.Fatal("the setting is off by default, expected on")
	}

	fixture.device.SetProvideExtender(false)
	if fixture.extender() != nil {
		t.Fatal("the opt-out left the role running")
	}
	if status := fixture.device.GetExtenderProvideStatus(); status.Enabled || status.Listening {
		t.Fatalf("status after the opt-out = %+v, expected disabled", status)
	}
	// the carriers are released, so the ports bind again
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", fixture.tcpPort)))
	if err != nil {
		t.Fatalf("the opt-out did not release the tcp carrier: %v", err)
	}
	listener.Close()
	// the member node returns (D5, G2)
	if role := fixture.networkSpace.getExtenderNode().role(); role != gossip.NodeRoleMember {
		t.Fatalf("node role after the opt-out = %q, expected member", role)
	}

	fixture.device.SetProvideExtender(true)
	if fixture.extender() == nil {
		t.Fatal("turning the setting back on did not start the role")
	}
	fixture.waitPost()
	fixture.waitStatus("re-activated", func(status *ExtenderProvideStatus) bool {
		return status.Enabled && status.Listening && status.ActivatedV4
	})

	// turning provide off stops the role the same way (G2)
	fixture.device.SetProvideMode(ProvideModeNone)
	if fixture.extender() != nil {
		t.Fatal("the role outlived providing")
	}
	if role := fixture.networkSpace.getExtenderNode().role(); role != gossip.NodeRoleMember {
		t.Fatalf("node role after provide off = %q, expected member", role)
	}
}

// An optional carrier whose port is taken disables only that carrier (G2, F3):
// udp 443 held by another process leaves the extender on tcp 443, which it
// requires, and the dns carrier, activated, with the status naming the one
// that failed. The mesh rides tcp, so the node still advertises it (D2).
func TestDeviceLocalProviderExtenderSkipsAFailedCarrier(t *testing.T) {
	occupiedPort := testHeldUdpPort(t)

	fixture := newTestProvideExtenderFixture(t, func(settings *deviceLocalExtenderSettings) {
		settings.UdpPort = occupiedPort
	})

	fixture.waitPass()
	post := fixture.waitPost()
	expectedCarriers := []string{connect.ExtenderCarrierTcp, connect.ExtenderCarrierDns}
	if !slices.Equal(post.args.Carriers, expectedCarriers) {
		t.Fatalf("carriers = %v, expected the carriers that bound", post.args.Carriers)
	}

	status := fixture.waitStatus("the failed carrier", func(status *ExtenderProvideStatus) bool {
		return status.ListenError != "" && status.ActivatedV4
	})
	if !status.Listening {
		t.Fatalf("status = %+v, expected the remaining carriers to be listening", status)
	}
	if !strings.HasPrefix(status.ListenError, connect.ExtenderCarrierQuic+": ") {
		t.Fatalf("listen error = %q, expected the quic carrier", status.ListenError)
	}
	if status.TcpUnavailableError != "" {
		t.Fatalf("tcp unavailable = %q, expected the role to hold tcp 443", status.TcpUnavailableError)
	}
	// one carrier down while another is activated is still active (N3)
	if status.State != ExtenderProvideStateActive {
		t.Fatalf("state = %q, expected active", status.State)
	}

	// the tcp carrier carries the mesh, so the activated address is
	// advertised (D2)
	fixture.waitNodeListenAddrs([]string{
		fmt.Sprintf("/ip4/%s/tcp/%d", testProvideExtenderIpv4, fixture.tcpPort),
		fmt.Sprintf("/ip6/%s/tcp/%d", testProvideExtenderIpv6, fixture.tcpPort),
	})
}

// An operator with no family api hosts is activated through the plain api url,
// once per cycle, and the family comes from the answer (C2, G3).
func TestDeviceLocalProviderExtenderUsesThePlainApiUrl(t *testing.T) {
	var operatorV6Url string
	fixture := newTestProvideExtenderFixture(t, func(settings *deviceLocalExtenderSettings) {
		operatorV6Url = settings.ApiUrlV6
		settings.ApiUrl = settings.ApiUrlV6
		settings.ApiUrlV4 = ""
		settings.ApiUrlV6 = ""
	})

	fixture.waitPass()
	if post := fixture.waitPost(); post.ipVersion != 6 {
		t.Fatalf("posted to v%d, expected the plain api url %s", post.ipVersion, operatorV6Url)
	}
	status := fixture.waitStatus("the reported family", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV6
	})
	if status.ActivatedV4 || status.Ipv4 != "" {
		t.Fatalf("status = %+v, expected only the family the answer named", status)
	}
	if status.Ipv6 != testProvideExtenderIpv6 {
		t.Fatalf("v6 address = %s", status.Ipv6)
	}

	// one post per cycle: there is no second url to reach the other family with
	fixture.step(1 * time.Minute)
	if count := fixture.operator.postCount(6); count != 1 {
		t.Fatalf("posts = %d, expected one per cycle", count)
	}
	if count := fixture.operator.postCount(4); count != 0 {
		t.Fatalf("posts to the v4 host = %d, expected none", count)
	}
}

// The extender identity is the space's `.extender_key`, so the member node and
// the role are the same peer (B1, G2).
func TestDeviceLocalProviderExtenderReusesTheMemberNodeKey(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, nil)
	fixture.waitPass()
	fixture.waitPost()

	keySeed, err := fixture.networkSpace.asyncLocalState.GetLocalState().GetOrCreateExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := connect.ExtenderPublicKeyFromSeed(keySeed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fixture.extender().publicKey, publicKey) {
		t.Fatal("the role did not take the stored identity key")
	}
	if !slices.Equal(fixture.extender().currentServer().PublicKey(), publicKey) {
		t.Fatal("the extender server did not take the stored identity key")
	}

	// the node the role installed carries the same identity, so the peer id
	// the mesh knows this host by does not change when it becomes an extender
	extenderPeerId := fixture.waitExtenderNode().node.PeerId()
	fixture.device.SetProvideExtender(false)
	memberPeerId := fixture.networkSpace.getExtenderNode().node.PeerId()
	if extenderPeerId != memberPeerId {
		t.Fatalf("peer id = %s as an extender and %s as a member", extenderPeerId, memberPeerId)
	}
}

// The setting is persisted per space and survives a reload of local state
// (F3).
func TestProvideExtenderSettingPersists(t *testing.T) {
	storagePath, err := os.MkdirTemp("", "test_provide_extender_setting")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(storagePath) })

	localState := newLocalState(context.Background(), storagePath)
	if !localState.GetProvideExtender() {
		t.Fatal("the default is off, expected on")
	}
	if err := localState.SetProvideExtender(false); err != nil {
		t.Fatal(err)
	}
	if localState.GetProvideExtender() {
		t.Fatal("the setting did not take")
	}
	if reloaded := newLocalState(context.Background(), storagePath); reloaded.GetProvideExtender() {
		t.Fatal("the setting did not survive a reload")
	}
	if err := localState.SetProvideExtender(true); err != nil {
		t.Fatal(err)
	}
	if reloaded := newLocalState(context.Background(), storagePath); !reloaded.GetProvideExtender() {
		t.Fatal("the setting did not survive a reload")
	}
}

// This build carries the role; ios, android and js take the stub whose status
// is disabled (G1). The tag-only builds are checked by the build itself.
func TestExtenderProvideSupportedOnThisBuild(t *testing.T) {
	if !extenderProvideSupported {
		t.Fatal("the desktop build does not carry the provider extender role")
	}
	status := disabledExtenderProvideStatus()
	if status.Enabled || status.Listening || status.ListenError != "" ||
		status.ActivatedV4 || status.ActivatedV6 ||
		status.Ipv4 != "" || status.Ipv6 != "" ||
		status.LastActivationTime != 0 || status.LastActivationError != "" ||
		status.RevokedTime != 0 || status.ConnectionCount != 0 {
		t.Fatalf("the disabled status is %+v, expected every field zero", status)
	}
}

// A url-only space runs the role exactly as a stored one does (F1, G2): the
// space is built from an api url alone, with no local state to keep an
// identity in, so the identity comes from the key material the embedder passed
// in and the activation runs under it.
func TestDeviceLocalProviderExtenderActivatesOnAUrlOnlySpace(t *testing.T) {
	keySeed, err := connect.NewExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := connect.ExtenderPublicKeyFromSeed(keySeed)
	if err != nil {
		t.Fatal(err)
	}
	keyMaterial := NewDeviceLocalKeyMaterial(nil, nil, nil)
	keyMaterial.SetExtenderKeySeed(keySeed)

	fixture := newTestProvideExtenderFixtureWithSpace(
		t,
		newTestProvideExtenderUrlSpace,
		func(settings *DeviceLocalSettings) {
			settings.KeyMaterial = keyMaterial
		},
		nil,
	)
	if fixture.networkSpace.asyncLocalState != nil {
		t.Fatal("the url-only space kept local state")
	}

	fixture.waitPass()
	post := fixture.waitPost()
	if post.args.PublicKeyHex != hex.EncodeToString(publicKey) {
		t.Fatalf("the activation named %q, expected the key material identity", post.args.PublicKeyHex)
	}
	status := fixture.waitStatus("a family activated", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 || status.ActivatedV6
	})
	if !status.Enabled || !status.Listening {
		t.Fatalf("status = %+v, expected an enabled listening extender", status)
	}
	if !slices.Equal(fixture.extender().publicKey, publicKey) {
		t.Fatal("the role did not take the key material identity")
	}
	// the embedder reads the same seed back, so saving it after start keeps
	// this identity across restarts (B1)
	if !slices.Equal(fixture.device.GetKeyMaterial().GetExtenderKeySeed(), keySeed) {
		t.Fatal("the key material did not carry the identity back")
	}
}

// A role asked for that cannot be built reports why, in red, rather than
// setting up forever (N3): here an identity the space cannot activate under.
// The error stands until the role is no longer asked for, and comes back when
// it is asked for again.
func TestDeviceLocalProviderExtenderReportsAStartError(t *testing.T) {
	fixture := newTestProvideExtenderFixture(t, func(settings *deviceLocalExtenderSettings) {
		settings.IdentityKeySeed = []byte("not an extender key seed")
	})

	status := fixture.waitStatus("the start error", func(status *ExtenderProvideStatus) bool {
		return status.ErrorCase == ExtenderProvideErrorStart
	})
	if status.Enabled || status.Listening {
		t.Fatalf("status = %+v, expected a role that never started", status)
	}
	if status.State != ExtenderProvideStateError {
		t.Fatalf("state = %q, expected error", status.State)
	}
	if !strings.Contains(status.StartError, "identity") || status.Reason != status.StartError {
		t.Fatalf("start error = %q, reason = %q, expected the identity error as the reason",
			status.StartError, status.Reason)
	}
	if fixture.extender() != nil {
		t.Fatal("a role that could not start was installed")
	}
	// no role, so no series: the stats agree with Enabled (O2, O4)
	if stats := fixture.device.GetExtenderStats(); stats != nil {
		t.Fatalf("stats = %+v for a role that could not start, expected nil", stats)
	}

	// turning the setting off is not a start error
	fixture.device.SetProvideExtender(false)
	status = fixture.device.GetExtenderProvideStatus()
	if status.State != ExtenderProvideStateOff || status.ErrorCase != "" || status.StartError != "" {
		t.Fatalf("status = %+v, expected off with nothing standing", status)
	}

	// and asking again fails again, for the same reason
	fixture.device.SetProvideExtender(true)
	status = fixture.device.GetExtenderProvideStatus()
	if status.ErrorCase != ExtenderProvideErrorStart || !strings.Contains(status.StartError, "identity") {
		t.Fatalf("status = %+v, expected the start error again", status)
	}
}

// A space whose api url derives no extender network keeps no directory, and a
// provider asked to run the role there reports that rather than setting up
// forever (N3, F1). Providing off is not a start error either.
func TestDeviceLocalProviderExtenderReportsASpaceWithNoDirectory(t *testing.T) {
	fixture := newTestProvideExtenderFixtureWithSpace(
		t,
		func(ctx context.Context) *NetworkSpace {
			strategySettings := testOfflineClientStrategySettings()
			strategySettings.Log = connect.NewNoopLogger()
			return NewNetworkSpaceWithUrls(ctx, "https://192.0.2.1", "wss://192.0.2.1", strategySettings)
		},
		func(settings *DeviceLocalSettings) {
			// the provider's h3 carrier opens its udp socket through the
			// provider seam, toward the documentation address of the urls
			settings.ProviderDialContextSettings = testLoopbackDialContextSettings()
		},
		nil,
	)
	if fixture.networkSpace.extenderDirectory != nil {
		t.Fatal("the ip literal space kept an extender directory, so the role would start")
	}

	status := fixture.waitStatus("the start error", func(status *ExtenderProvideStatus) bool {
		return status.ErrorCase == ExtenderProvideErrorStart
	})
	if status.Enabled || status.State != ExtenderProvideStateError {
		t.Fatalf("status = %+v, expected the start error", status)
	}
	if !strings.Contains(status.StartError, "extender directory") {
		t.Fatalf("start error = %q, expected the missing directory", status.StartError)
	}
	if stats := fixture.device.GetExtenderStats(); stats != nil {
		t.Fatalf("stats = %+v for a role that could not start, expected nil", stats)
	}

	fixture.device.SetProvideMode(ProvideModeNone)
	fixture.waitStatus("not providing", func(status *ExtenderProvideStatus) bool {
		return status.State == ExtenderProvideStateNotProviding
	})
	if status := fixture.device.GetExtenderProvideStatus(); status.StartError != "" || status.ErrorCase != "" {
		t.Fatalf("status = %+v, expected nothing standing while not providing", status)
	}
}

// A pushed status carries its error case and reason intact over the real
// transport (N2, N3). The device provides with the role on and an identity it
// cannot activate under, so it reports the start error without running a role;
// only a build that carries the role can report one.
func TestDeviceRemoteExtenderProvideStatusPushCarriesTheErrorCase(t *testing.T) {
	testEnableExtenderProvideRole(t)
	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t,
		networkSpace,
		func(settings *DeviceLocalSettings) {
			settings.AllowProvider = true
			settings.providerExtenderSettings = func(extenderSettings *deviceLocalExtenderSettings) {
				extenderSettings.IdentityKeySeed = []byte("not an extender key seed")
			}
		},
	)

	statuses := make(chan *ExtenderProvideStatus, 16)
	sub := deviceRemote.AddExtenderProvideStatusChangeListener(
		extenderProvideStatusChangeListenerFunc(func(status *ExtenderProvideStatus) {
			select {
			case statuses <- status:
			default:
			}
		}),
	)
	defer sub.Close()

	// providing is what asks for the role
	deviceLocal.SetProvideMode(ProvideModePublic)

	deadline := time.After(testingScaled(60 * time.Second))
	for {
		select {
		case status := <-statuses:
			if status.ErrorCase != ExtenderProvideErrorStart {
				continue
			}
			local := deviceLocal.GetExtenderProvideStatus()
			if status.State != ExtenderProvideStateError ||
				local.StartError == "" ||
				status.StartError != local.StartError ||
				status.Reason != local.StartError {
				t.Fatalf("pushed = %+v, local = %+v, expected the start error intact", status, local)
			}
			return
		case <-deadline:
			t.Fatalf(
				"the start error never crossed the rpc, local = %+v",
				deviceLocal.GetExtenderProvideStatus(),
			)
		}
	}
}

// The operator's refusal is a refused case, not a failed request (N2, N3):
// after a first activation the operator refuses the daily one, no family stays
// active, and the status carries the operator's text with the refusal flag. A
// refusal of the required tcp test has a case of its own, which says the device
// can't be reached from the internet; any other refusal is refused. The texts are
// the operator's (server extenderProbeStepRun.refusal).
func TestDeviceLocalProviderExtenderReportsARefusal(t *testing.T) {
	for _, c := range []struct {
		refusal   string
		errorCase string
	}{
		{
			refusal:   "the forward failed after 1 s: status 502",
			errorCase: ExtenderProvideErrorActivationRefused,
		},
		{
			refusal:   "the tcp carrier did not answer within the 10 s probe budget: i/o timeout",
			errorCase: ExtenderProvideErrorActivationUnreachable,
		},
	} {
		t.Run(c.errorCase, func(t *testing.T) {
			fixture := newTestProvideExtenderFixture(t, nil)
			fixture.waitPass()
			fixture.waitPost()
			fixture.waitPost()
			fixture.waitStatus("activated", func(status *ExtenderProvideStatus) bool {
				return status.ActivatedV4 && status.ActivatedV6
			})

			fixture.operator.setRefusal(c.refusal)
			// the daily activation (G3)
			fixture.step(25 * time.Hour)
			fixture.waitPost()

			status := fixture.waitStatus(c.errorCase, func(status *ExtenderProvideStatus) bool {
				return status.ErrorCase == c.errorCase
			})
			if status.State != ExtenderProvideStateError || status.ActivatedV4 || status.ActivatedV6 {
				t.Fatalf("status = %+v, expected an inactive refused extender", status)
			}
			if !status.LastActivationRefused {
				t.Fatalf("status = %+v, expected the refusal flag", status)
			}
			if !strings.Contains(status.Reason, c.refusal) ||
				status.Reason != status.LastActivationError {
				t.Fatalf("reason = %q, expected the operator's refusal", status.Reason)
			}
		})
	}
}

// In the fallback mode one api url activates whichever family its answer names,
// and a refusal marks every family it has activated, with the operator's reason
// (N6, G3): the plain url answers v4 on the first pass and v6 on the next, and
// refuses the one after.
func TestDeviceLocalProviderExtenderFallbackRefusalMarksEveryFamily(t *testing.T) {
	const refusal = "the udp carrier did not answer"

	var handlerLock sync.Mutex
	refused := false
	postCount := 0
	posts := make(chan int, 16)
	var operator *testProvideExtenderOperator
	operatorReady := make(chan struct{})

	server := newTestProvideExtenderServer(t, "127.0.0.1", http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != connect.ExtenderActivatePath {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			select {
			case <-operatorReady:
			case <-time.After(testingScaled(30 * time.Second)):
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			args := &connect.ExtenderActivateArgs{}
			if err := json.NewDecoder(r.Body).Decode(args); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			handlerLock.Lock()
			postCount += 1
			post := postCount
			refuse := refused
			handlerLock.Unlock()
			select {
			case posts <- post:
			default:
			}

			w.Header().Set("Content-Type", "application/json")
			if refuse {
				json.NewEncoder(w).Encode(&connect.ExtenderActivateResult{
					Activated: false,
					Error:     refusal,
				})
				return
			}
			// the one url names v4 on odd passes and v6 on even ones
			ipVersion := 4
			if post%2 == 0 {
				ipVersion = 6
			}
			result, err := operator.activateResult(ipVersion, args)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			json.NewEncoder(w).Encode(result)
		}))
	t.Cleanup(server.Close)

	fixture := newTestProvideExtenderFixture(t, func(settings *deviceLocalExtenderSettings) {
		settings.ApiUrl = server.URL
		settings.ApiUrlV4 = ""
		settings.ApiUrlV6 = ""
	})
	operator = fixture.operator
	close(operatorReady)

	waitPost := func(expected int) {
		t.Helper()
		select {
		case post := <-posts:
			if post != expected {
				t.Fatalf("post %d, expected post %d", post, expected)
			}
		case <-time.After(testingScaled(60 * time.Second)):
			t.Fatalf("the activation loop did not post activation %d", expected)
		}
	}

	fixture.waitPass()
	waitPost(1)
	fixture.waitStatus("v4 through the one url", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4
	})

	// the daily activation (G3) names the other family
	fixture.step(25 * time.Hour)
	waitPost(2)
	fixture.waitStatus("both families through the one url", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})

	func() {
		handlerLock.Lock()
		defer handlerLock.Unlock()
		refused = true
	}()
	fixture.step(25 * time.Hour)
	waitPost(3)

	status := fixture.waitStatus("refused", func(status *ExtenderProvideStatus) bool {
		return status.ErrorCase == ExtenderProvideErrorActivationRefused
	})
	if status.ActivatedV4 || status.ActivatedV6 || !status.LastActivationRefused || status.Reason != refusal {
		t.Fatalf("status = %+v, expected every family refused with the operator's reason", status)
	}

	ipVersions := []int{}
	for _, family := range fixture.extender().activatorStatus().Families {
		ipVersions = append(ipVersions, family.IpVersion)
		if family.Activated || !family.LastRefused || family.LastError != refusal {
			t.Fatalf("v%d = %+v, expected refused with the operator's reason", family.IpVersion, family)
		}
	}
	if !slices.Equal(ipVersions, []int{4, 6}) {
		t.Fatalf("families = %v, expected both families the one url activated", ipVersions)
	}
}

// A refused status crosses the real transport with its case, flag and reason
// intact (N2, N3): a role activating against a refusing operator, pushed to a
// remote listener.
func TestDeviceRemoteExtenderProvideStatusPushCarriesARefusal(t *testing.T) {
	testEnableExtenderProvideRole(t)

	_, rootPrivateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clock := newTestExtenderClock()
	operator := newTestProvideExtenderOperator(t, clock, rootPrivateKey)
	operator.setRefusal("the dns carrier did not answer")
	// the role's settings as the provider extender fixture builds them, over
	// ephemeral loopback carriers and the refusing operator
	udpPorts := testFreeUdpPorts(t, 2)
	role := &testProvideExtenderFixture{
		t:        t,
		clock:    clock,
		operator: operator,
		tcpPort:  testFreeTcpPort(t),
		udpPort:  udpPorts[0],
		dnsPort:  udpPorts[1],
	}

	_, networkSpace := testExtenderStatusSpace(t)
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t,
		networkSpace,
		func(settings *DeviceLocalSettings) {
			settings.AllowProvider = true
			settings.providerExtenderSettings = role.configureExtender
		},
	)

	statuses := make(chan *ExtenderProvideStatus, 16)
	sub := deviceRemote.AddExtenderProvideStatusChangeListener(
		extenderProvideStatusChangeListenerFunc(func(status *ExtenderProvideStatus) {
			select {
			case statuses <- status:
			default:
			}
		}),
	)
	defer sub.Close()

	// providing is what starts the role, which activates at start (G3)
	deviceLocal.SetProvideMode(ProvideModePublic)

	deadline := time.After(testingScaled(60 * time.Second))
	for {
		select {
		case status := <-statuses:
			if status.ErrorCase != ExtenderProvideErrorActivationRefused {
				continue
			}
			local := deviceLocal.GetExtenderProvideStatus()
			if status.State != ExtenderProvideStateError ||
				!status.LastActivationRefused ||
				!strings.Contains(status.Reason, "the dns carrier did not answer") ||
				status.Reason != local.Reason ||
				status.LastActivationRefused != local.LastActivationRefused {
				t.Fatalf("pushed = %+v, local = %+v, expected the refusal intact", status, local)
			}
			return
		case <-deadline:
			t.Fatalf(
				"the refusal never crossed the rpc, local = %+v",
				deviceLocal.GetExtenderProvideStatus(),
			)
		}
	}
}

// With no seed anywhere the role generates one, and the embedder reads it back
// through the key material, which is the only place a url-only space can keep
// it (B1, G2).
func TestDeviceLocalProviderExtenderExposesAGeneratedKeySeed(t *testing.T) {
	fixture := newTestProvideExtenderFixtureWithSpace(t, newTestProvideExtenderUrlSpace, nil, nil)

	fixture.waitPass()
	post := fixture.waitPost()

	keySeed := fixture.device.GetKeyMaterial().GetExtenderKeySeed()
	if len(keySeed) == 0 {
		t.Fatal("the key material carried no generated identity")
	}
	publicKey, err := connect.ExtenderPublicKeyFromSeed(keySeed)
	if err != nil {
		t.Fatal(err)
	}
	if post.args.PublicKeyHex != hex.EncodeToString(publicKey) {
		t.Fatalf("the activation named %q, expected the generated identity", post.args.PublicKeyHex)
	}
	if !slices.Equal(fixture.extender().publicKey, publicKey) {
		t.Fatal("the role ran under an identity the key material does not carry")
	}
	// the same seed every time it is read, so an embedder that saves it after
	// start saves the identity that activated
	if !slices.Equal(fixture.device.GetKeyMaterial().GetExtenderKeySeed(), keySeed) {
		t.Fatal("the key material carried a second identity")
	}
}

// An embedder that runs many providers in one process turns the role off, and
// nothing then binds a carrier or activates (G1).
func TestDeviceLocalProviderExtenderDisabledBySettings(t *testing.T) {
	fixture := newTestProvideExtenderFixtureWithSpace(
		t,
		newTestProvideExtenderUrlSpace,
		func(settings *DeviceLocalSettings) {
			settings.ProvideExtenderEnabled = false
		},
		nil,
	)

	// providing is on, which is what the role follows when it is allowed to
	deadline := time.Now().Add(testingScaled(60 * time.Second))
	for !fixture.device.GetProvideEnabled() {
		if deadline.Before(time.Now()) {
			t.Fatal("the device never started providing")
		}
		time.Sleep(time.Millisecond)
	}
	// the user's own setting is untouched: only the embedder's switch is off
	if !fixture.device.GetProvideExtender() {
		t.Fatal("the persisted setting was turned off, expected only the embedder switch")
	}
	if fixture.extender() != nil {
		t.Fatal("the role ran with the embedder switch off")
	}
	if status := fixture.device.GetExtenderProvideStatus(); status.Enabled || status.Listening {
		t.Fatalf("status = %+v, expected a disabled role", status)
	}
	// nothing reaches the operator, which is the observable half of the role
	// not running
	select {
	case post := <-fixture.operator.posts:
		t.Fatalf("the role activated v%d with the embedder switch off", post.ipVersion)
	case <-fixture.operator.hellos:
		t.Fatal("the role ran an activation pass with the embedder switch off")
	case <-time.After(5 * time.Second):
	}
}

// A hosted device never runs the role: its space is shared across unrelated
// customers and an extender published for it would name the proxy host (G1).
func TestDeviceLocalProviderExtenderDisabledWhenHosted(t *testing.T) {
	fixture := newTestProvideExtenderFixtureWithSpace(
		t,
		newTestProvideExtenderUrlSpace,
		func(settings *DeviceLocalSettings) {
			settings.HostedIncompatible = true
		},
		nil,
	)
	if fixture.extender() != nil {
		t.Fatal("a hosted device ran the provider extender role")
	}
	if status := fixture.device.GetExtenderProvideStatus(); status.Enabled {
		t.Fatalf("status = %+v, expected a disabled role", status)
	}
	select {
	case post := <-fixture.operator.posts:
		t.Fatalf("a hosted device activated v%d", post.ipVersion)
	case <-fixture.operator.hellos:
		t.Fatal("a hosted device ran an activation pass")
	case <-time.After(5 * time.Second):
	}
}

// The url-only space of these tests: an api url and nothing else, which is
// what a headless embedder builds (F1).
func newTestProvideExtenderUrlSpace(ctx context.Context) *NetworkSpace {
	strategySettings := testOfflineClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	return NewNetworkSpaceWithUrls(
		ctx,
		"https://api."+testProvideExtenderHost,
		"wss://connect."+testProvideExtenderHost,
		strategySettings,
	)
}

// The role's dns carrier is the extender's unprivileged 4053, and it binds 53
// beside it only when the device opts in (L2): off by default, which every app
// runs with on every platform, and on where the sn miner sets it. The device
// setting is what reaches the role, whatever host runs this. The ports are
// what an activation advertises, so a default that drifted would publish a
// port no client expects an app to bind.
func TestDeviceLocalProviderExtenderSettingsDnsPorts(t *testing.T) {
	if DefaultDeviceLocalSettings().ProvideExtenderDnsPrivilegedPort {
		t.Fatal("the device default binds 53")
	}
	cases := []struct {
		name              string
		configure         func(settings *DeviceLocalSettings)
		dnsPrivilegedPort bool
	}{
		{name: "the device default", dnsPrivilegedPort: false},
		{
			name: "a device that opts in",
			configure: func(settings *DeviceLocalSettings) {
				settings.ProvideExtenderDnsPrivilegedPort = true
			},
			dnsPrivilegedPort: true,
		},
	}
	for _, c := range cases {
		ctx, cancel := context.WithCancel(context.Background())
		networkSpace := newTestProvideExtenderUrlSpace(ctx)
		settings := testExtenderStatusDeviceSettings()
		if c.configure != nil {
			c.configure(settings)
		}
		device, err := newDeviceLocalWithOverrides(
			networkSpace, "", "", "", "", NewId(), settings, connect.NewId())
		if err != nil {
			t.Fatal(err)
		}
		extenderSettings, err := device.provider.extenderSettings()
		if err != nil {
			t.Fatalf("%s: the space has no identity to activate under: %s", c.name, err)
		}
		connect.AssertEqual(t, extenderSettings.DnsPort, connect.ExtenderDnsPort)
		connect.AssertEqual(t, extenderSettings.DnsPort, connect.DefaultWhodisPort)
		if extenderSettings.DnsPrivilegedPort != c.dnsPrivilegedPort {
			t.Errorf("%s: the role binds 53 = %t, expected %t",
				c.name, extenderSettings.DnsPrivilegedPort, c.dnsPrivilegedPort)
		}
		_ = device.CloseAndWait(context.Background())
		networkSpace.Close()
		cancel()
	}
}

// The listen seam of a test role that also records every udp port it is asked
// to bind, the loopback seam the fixture installed answering each.
func testRecordUdpBinds(settings *deviceLocalExtenderSettings, udpBinds chan int) {
	listenPacket := settings.ListenPacket
	settings.ListenPacket = func(network string, address string) (net.PacketConn, error) {
		if _, portText, err := net.SplitHostPort(address); err == nil {
			if port, err := strconv.Atoi(portText); err == nil {
				udpBinds <- port
			}
		}
		return listenPacket(network, address)
	}
}

// The udp ports a test role has been asked to bind so far.
func testDrainUdpBinds(udpBinds chan int) []int {
	ports := []int{}
	for {
		select {
		case port := <-udpBinds:
			ports = append(ports, port)
		default:
			return ports
		}
	}
}

// A device that does not opt in binds its dns carrier on the configured port
// alone and never asks for 53, on whatever host runs this, and advertises the
// one port (L2).
func TestDeviceLocalProviderExtenderBindsTheDnsCarrierOnItsPortAloneByDefault(t *testing.T) {
	udpBinds := make(chan int, 64)
	fixture := newTestProvideExtenderFixture(t, func(settings *deviceLocalExtenderSettings) {
		testRecordUdpBinds(settings, udpBinds)
	})

	fixture.waitPass()
	for range 2 {
		post := fixture.waitPost()
		if !slices.Equal(post.args.DnsPorts, []int{fixture.dnsPort}) {
			t.Fatalf("v%d dns ports = %v, expected the configured port %d alone",
				post.ipVersion, post.args.DnsPorts, fixture.dnsPort)
		}
	}
	fixture.waitStatus("the configured dns port alone", func(status *ExtenderProvideStatus) bool {
		return status.DnsPorts == strconv.Itoa(fixture.dnsPort)
	})
	// the activation offers what bound, so every bind was attempted by now
	if slices.Contains(testDrainUdpBinds(udpBinds), connect.DefaultDnsPort) {
		t.Fatal("a device that did not opt in asked to bind 53")
	}
}

// A device that opts in, as the sn miner does, activates on both dns ports,
// and the activation advertises them ascending, 53 first (L2). The privileged
// bind is served by an ephemeral socket here, so nothing on this machine needs
// privilege.
func TestDeviceLocalProviderExtenderActivatesEveryDnsPort(t *testing.T) {
	fixture := newTestProvideExtenderFixtureWithDevice(
		t,
		func(settings *DeviceLocalSettings) {
			settings.ProvideExtenderDnsPrivilegedPort = true
		},
		func(settings *deviceLocalExtenderSettings) {
			settings.ListenPacket = func(network string, address string) (net.PacketConn, error) {
				if _, port, err := net.SplitHostPort(address); err == nil &&
					port == strconv.Itoa(connect.DefaultDnsPort) {
					// the privileged bind without the privilege: the advertised
					// port is the configured one, not the socket's
					return net.ListenPacket(network, "127.0.0.1:0")
				}
				return net.ListenPacket(network, testLoopbackAddress(address))
			}
		},
	)

	fixture.waitPass()
	expectedDnsPorts := []int{connect.DefaultDnsPort, fixture.dnsPort}
	for range 2 {
		post := fixture.waitPost()
		if !slices.Equal(post.args.DnsPorts, expectedDnsPorts) {
			t.Fatalf("v%d dns ports = %v, expected %v",
				post.ipVersion, post.args.DnsPorts, expectedDnsPorts)
		}
		// the single port stays for an operator that predates the list
		if post.args.DnsPort != fixture.dnsPort {
			t.Fatalf("v%d dns port = %d, expected the configured carrier %d",
				post.ipVersion, post.args.DnsPort, fixture.dnsPort)
		}
	}

	expectedDnsPortsText := fmt.Sprintf("%d,%d", connect.DefaultDnsPort, fixture.dnsPort)
	status := fixture.waitStatus("both dns ports", func(status *ExtenderProvideStatus) bool {
		return status.DnsPorts == expectedDnsPortsText
	})
	if status.ListenError != "" {
		t.Fatalf("listen error = %q, expected every carrier to bind", status.ListenError)
	}
}

// A device that opts in on a host that refuses 53 keeps the dns carrier on its
// configured port: the refused bind never stops the carrier, which serves and
// is advertised on the one port that bound (L2).
func TestDeviceLocalProviderExtenderKeepsTheDnsCarrierWhen53IsRefused(t *testing.T) {
	fixture := newTestProvideExtenderFixtureWithDevice(
		t,
		func(settings *DeviceLocalSettings) {
			settings.ProvideExtenderDnsPrivilegedPort = true
		},
		func(settings *deviceLocalExtenderSettings) {
			settings.ListenPacket = func(network string, address string) (net.PacketConn, error) {
				if _, port, err := net.SplitHostPort(address); err == nil &&
					port == strconv.Itoa(connect.DefaultDnsPort) {
					return nil, fmt.Errorf("listen udp %s: bind: permission denied", address)
				}
				return net.ListenPacket(network, testLoopbackAddress(address))
			}
		},
	)

	fixture.waitPass()
	for range 2 {
		post := fixture.waitPost()
		if !slices.Contains(post.args.Carriers, connect.ExtenderCarrierDns) {
			t.Fatalf("v%d carriers = %v, expected the dns carrier to serve", post.ipVersion, post.args.Carriers)
		}
		if !slices.Equal(post.args.DnsPorts, []int{fixture.dnsPort}) {
			t.Fatalf("v%d dns ports = %v, expected the port that bound", post.ipVersion, post.args.DnsPorts)
		}
	}
	status := fixture.waitStatus("the dns carrier on its port", func(status *ExtenderProvideStatus) bool {
		return status.Listening && status.DnsPorts == strconv.Itoa(fixture.dnsPort)
	})
	// a carrier that serves has no standing bind failure to render
	if status.ListenError != "" {
		t.Fatalf("listen error = %q, expected none for a serving carrier", status.ListenError)
	}
}

// One peer of the provider extender: an identity key, the documentation
// address its signed record lists, and what it answers the role's ping with.
type testProvideExtenderPeer struct {
	ip         string
	publicKey  ed25519.PublicKey
	privateKey ed25519.PrivateKey
	// a co-signature, a refusal or no verdict
	outcome connect.ExtenderPingOutcome
	// the ping is kept in flight until the role closes it
	hold bool
}

// A peer at the documentation ip with a fresh identity, answering as told.
func newTestProvideExtenderPeer(
	t *testing.T,
	ip string,
	outcome connect.ExtenderPingOutcome,
) *testProvideExtenderPeer {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &testProvideExtenderPeer{
		ip:         ip,
		publicKey:  publicKey,
		privateKey: privateKey,
		outcome:    outcome,
	}
}

// The peer's own attestor, which signs as an extender does: with its identity
// key and under the peer probe domain only (GEOMAP §2.2).
func (self *testProvideExtenderPeer) attestor() *connect.ExtenderProbeAttestor {
	return connect.NewExtenderProbeExtenderAttestor(
		self.publicKey,
		connect.NewExtenderPeerProbeSigner(self.privateKey),
	)
}

// Publishes a peer as the operator does: a record signed by the fixture root
// key for the fixture's network host, applied the way the mesh applies one.
func (self *testProvideExtenderFixture) applyPeerRecord(peer *testProvideExtenderPeer) {
	self.t.Helper()
	now := self.clock.Now()
	record, err := connect.SignExtenderRecord(self.rootPrivateKey, &protocol.ExtenderRecordBody{
		PublicKey: peer.publicKey,
		Addresses: []*protocol.ExtenderAddress{
			{
				Ip:        peer.ip,
				IpVersion: 4,
				Carriers:  []string{connect.ExtenderCarrierTcp},
			},
		},
		TcpPort:      443,
		CountryCode:  "zz",
		IssueTimeMs:  uint64(now.UnixMilli()),
		ExpireTimeMs: uint64(now.Add(24 * time.Hour).UnixMilli()),
		NetworkHost:  testProvideExtenderHost,
	})
	if err != nil {
		self.t.Fatal(err)
	}
	if _, err := self.networkSpace.extenderDirectory.ApplyRecord(record, connect.ExtenderSourceGossip); err != nil {
		self.t.Fatal(err)
	}
}

// One probe of the role's own server over its tcp carrier on loopback, made
// by the given attestor (GEOMAP §2.4).
func (self *testProvideExtenderFixture) probeExtender(
	attestor *connect.ExtenderProbeAttestor,
) *connect.ExtenderLatencyProbe {
	self.t.Helper()
	connectSettings := connect.DefaultConnectSettings()
	connectSettings.ConnectTimeout = 10 * time.Second
	connectSettings.TlsTimeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), testingScaled(20*time.Second))
	defer cancel()
	probe, err := connect.ProbeExtenderLatency(
		ctx,
		connectSettings,
		&connect.ExtenderConfig{
			Profile: connect.ExtenderProfile{
				ConnectMode: connect.ExtenderConnectModeTcpTls,
				ServerName:  "front.example",
				Port:        self.tcpPort,
			},
			Ip:        netip.MustParseAddr("127.0.0.1"),
			PublicKey: self.extender().publicKey,
		},
		attestor,
	)
	if err != nil {
		self.t.Fatal(err)
	}
	if !probe.Attested {
		self.t.Fatalf("the probe attested nothing: %v", probe.AttestErr)
	}
	return probe
}

// The role's peer pings as the peers answer them (GEOMAP §2.3). Each claim is
// the one the role's own attestor signed, and each answer is made the way a
// peer's server makes it: a co-signature by the peer's key over the exact
// claim, a refusal with its reason, or no verdict. A held peer keeps its ping
// in flight until the role closes it.
type testProvideExtenderPeerPings struct {
	t *testing.T

	// closed when the held ping starts, and when it returns
	held     chan struct{}
	released chan struct{}

	stateLock sync.Mutex
	// the role's identity key, which every claim must be signed under
	publicKey ed25519.PublicKey
	ipPeers   map[string]*testProvideExtenderPeer
	holding   bool
}

// The peers of a role, with none yet and no key to judge claims by.
func newTestProvideExtenderPeerPings(t *testing.T) *testProvideExtenderPeerPings {
	return &testProvideExtenderPeerPings{
		t:        t,
		held:     make(chan struct{}),
		released: make(chan struct{}),
		ipPeers:  map[string]*testProvideExtenderPeer{},
	}
}

// Sets the role's identity key every claim must be signed under.
func (self *testProvideExtenderPeerPings) setPublicKey(publicKey ed25519.PublicKey) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.publicKey = publicKey
}

// Adds a peer the role's pings may reach.
func (self *testProvideExtenderPeerPings) addPeer(peer *testProvideExtenderPeer) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.ipPeers[peer.ip] = peer
}

// One probe of one peer carrier, answered as that peer answers it.
func (self *testProvideExtenderPeerPings) ping(
	ctx context.Context,
	extenderConfig *connect.ExtenderConfig,
	attestor *connect.ExtenderProbeAttestor,
) (*connect.ExtenderLatencyProbe, error) {
	self.stateLock.Lock()
	publicKey := self.publicKey
	peer := self.ipPeers[extenderConfig.Ip.String()]
	hold := peer != nil && peer.hold && !self.holding
	if hold {
		self.holding = true
	}
	self.stateLock.Unlock()

	if peer == nil || !bytes.Equal(extenderConfig.PublicKey, peer.publicKey) {
		self.t.Errorf("the role pinged %s, which is no peer of this test", extenderConfig.Ip)
		return nil, fmt.Errorf("no peer at %s in this test", extenderConfig.Ip)
	}
	if hold {
		defer close(self.released)
		close(self.held)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	// the role pings as itself: an extender attestor over its identity key
	if attestor == nil ||
		attestor.Kind() != connect.ExtenderPingerKindExtender ||
		!bytes.Equal(attestor.ExtenderPublicKey, publicKey) {
		self.t.Errorf("the role pinged %s without its own extender attestor", extenderConfig.Ip)
		return nil, fmt.Errorf("the ping of %s carried no attestor of the role", extenderConfig.Ip)
	}

	rtt := 10 * time.Millisecond
	nonce, err := connect.NewExtenderProbeNonce()
	if err != nil {
		return nil, err
	}
	attestation := &protocol.ExtenderProbeAttestation{
		PingerExtenderPublicKey: slices.Clone(attestor.ExtenderPublicKey),
		ExtenderPublicKey:       slices.Clone(extenderConfig.PublicKey),
		ProbeNonce:              nonce,
		RttMs:                   uint32(rtt / time.Millisecond),
		TimestampMs:             uint64(time.Now().UnixMilli()),
	}
	if err := connect.SignExtenderProbeAttestation(attestor, attestation); err != nil {
		self.t.Errorf("the role's attestor did not sign its claim: %s", err)
		return nil, err
	}
	// what a peer checks before it co-signs (GEOMAP §2.4)
	if !connect.VerifyExtenderProbeAttestation(publicKey, attestation) {
		self.t.Errorf("the role's claim on %s does not verify under its identity key", extenderConfig.Ip)
	}
	probe := &connect.ExtenderLatencyProbe{
		Rtt:         rtt,
		Response:    &protocol.ExtenderResponse{PublicKey: slices.Clone(extenderConfig.PublicKey)},
		Attested:    true,
		Attestation: attestation,
		Outcome:     peer.outcome,
	}
	switch peer.outcome {
	case connect.ExtenderPingCosigned:
		cosignature, err := connect.SignExtenderProbeVerdict(
			func(data []byte) []byte {
				return ed25519.Sign(peer.privateKey, data)
			},
			attestation,
		)
		if err != nil {
			return nil, err
		}
		probe.Verdict = &protocol.ExtenderProbeVerdict{
			Accepted:    true,
			Cosignature: cosignature,
		}
		probe.Cosigned = true
	case connect.ExtenderPingRejected:
		probe.Verdict = &protocol.ExtenderProbeVerdict{
			Reason: connect.ExtenderProbeVerdictReasonRttBelowObserved,
		}
		probe.Reason = connect.ExtenderProbeVerdictReasonRttBelowObserved
	}
	return probe, nil
}

// The role pings its peers and judges theirs by the same records (GEOMAP §2.1
// to §2.5). Its server refuses an extender that pings it as an unknown pinger
// until the directory holds an active record of that key, and co-signs it
// after. Its pinger pings every other active extender as this extender,
// signing with the identity key, reports every attested ping to the role's
// api url, and counts what the peers answered on the provide status. Closing
// the role joins a ping still in flight.
func TestDeviceLocalProviderExtenderPingsItsPeers(t *testing.T) {
	reports := make(chan *connect.ExtenderPingReport, 64)
	reportServer := newTestProvideExtenderServer(t, "127.0.0.1", http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != connect.ExtenderPingReportPath {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			args := &connect.ExtenderPingReportArgs{}
			if err := json.NewDecoder(r.Body).Decode(args); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, report := range args.Pings {
				select {
				case reports <- report:
				default:
				}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(&connect.ExtenderPingReportResult{Accepted: len(args.Pings)})
		}))
	t.Cleanup(reportServer.Close)

	pings := newTestProvideExtenderPeerPings(t)
	fixture := newTestProvideExtenderFixture(t, func(settings *deviceLocalExtenderSettings) {
		// the family urls still activate, since the plain url is only their
		// fallback; it is the first url the reports go to (GEOMAP §2.5)
		settings.ApiUrl = reportServer.URL
		settings.ConfigurePeerPinger = func(pingerSettings *connect.ExtenderPeerPingerSettings) {
			// a new peer is pinged at once, with one probe
			pingerSettings.SpreadTimeout = 0
			pingerSettings.ProbeCount = 1
			pingerSettings.Ping = pings.ping
		}
		settings.ConfigurePingReporter = func(reporterSettings *connect.ExtenderPingReporterSettings) {
			// every report is posted as it arrives
			reporterSettings.MaxBatchCount = 1
		}
	})
	fixture.waitStatus("both families activated", func(status *ExtenderProvideStatus) bool {
		return status.ActivatedV4 && status.ActivatedV6
	})
	publicKey := fixture.extender().publicKey
	pings.setPublicKey(publicKey)
	// a peer refuses a pinger it does not know, so the pinger waits for this
	// extender's own record, which the activation applies (GEOMAP §2.1)
	directory := fixture.networkSpace.extenderDirectory
	ownRecordDeadline := time.After(testingScaled(60 * time.Second))
	for {
		_, update := directory.ChangeMonitor().Get()
		if directory.IsActiveKey(publicKey) {
			break
		}
		select {
		case <-update:
		case <-ownRecordDeadline:
			t.Fatal("this extender's own record never became active")
		}
	}

	// the server knows an extender pinger only by an active record of its key
	cosignedPeer := newTestProvideExtenderPeer(t, "198.51.100.21", connect.ExtenderPingCosigned)
	pings.addPeer(cosignedPeer)
	probe := fixture.probeExtender(cosignedPeer.attestor())
	if probe.Outcome != connect.ExtenderPingRejected ||
		probe.Reason != connect.ExtenderProbeVerdictReasonUnknownPinger {
		t.Fatalf(
			"a probe by an extender with no record came to %q, reason %d, expected an unknown pinger",
			probe.Outcome,
			probe.Reason,
		)
	}
	fixture.applyPeerRecord(cosignedPeer)
	// a loaded host can stretch the interval the server observes past the
	// claim, which is refused as below observed; that says nothing of the
	// verifier, so the probe is made again
	for range 3 {
		probe = fixture.probeExtender(cosignedPeer.attestor())
		if probe.Reason != connect.ExtenderProbeVerdictReasonRttBelowObserved {
			break
		}
	}
	if probe.Outcome != connect.ExtenderPingCosigned {
		t.Fatalf(
			"a probe by an active peer came to %q, reason %d, expected a co-signature",
			probe.Outcome,
			probe.Reason,
		)
	}

	// the pinger pings every peer as it appears, and the provide status
	// counts what each answered
	peers := []*testProvideExtenderPeer{cosignedPeer}
	for i, outcome := range []connect.ExtenderPingOutcome{
		connect.ExtenderPingRejected,
		connect.ExtenderPingRejected,
		connect.ExtenderPingUnknown,
		connect.ExtenderPingUnknown,
		connect.ExtenderPingUnknown,
	} {
		peer := newTestProvideExtenderPeer(t, fmt.Sprintf("198.51.100.%d", 22+i), outcome)
		pings.addPeer(peer)
		fixture.applyPeerRecord(peer)
		peers = append(peers, peer)
	}
	status := fixture.waitStatus("every peer pinged", func(status *ExtenderProvideStatus) bool {
		return status.PeerPingCount == len(peers)
	})
	connect.AssertEqual(t, status.PeerPingCosignedCount, 1)
	connect.AssertEqual(t, status.PeerPingRejectedCount, 2)
	connect.AssertEqual(t, status.PeerPingUnknownCount, 3)
	// the pinger reads the role's clock, which this test never moves
	connect.AssertEqual(t, status.LastPeerPingTime, fixture.clock.Now().UnixMilli())

	// and every ping that attested reached the operator as this extender's,
	// whatever the peer answered (GEOMAP §2.5)
	publicKeyHex := hex.EncodeToString(publicKey)
	outcomeCounts := map[connect.ExtenderPingOutcome]int{}
	targetKeyHexes := map[string]bool{}
	reportDeadline := time.After(testingScaled(60 * time.Second))
	for range peers {
		select {
		case report := <-reports:
			if report.PingerKind != connect.ExtenderPingerKindExtender ||
				report.PingerExtenderPublicKeyHex != publicKeyHex ||
				report.PingerClientId != "" {
				t.Fatalf("report = %+v, expected a ping by this extender", report)
			}
			if report.Outcome == connect.ExtenderPingCosigned &&
				(report.TargetExtenderPublicKeyHex != hex.EncodeToString(cosignedPeer.publicKey) ||
					report.Cosignature == "") {
				t.Fatalf("report = %+v, expected the co-signed peer's co-signature", report)
			}
			outcomeCounts[report.Outcome] += 1
			targetKeyHexes[report.TargetExtenderPublicKeyHex] = true
		case <-reportDeadline:
			t.Fatalf("the operator saw %v of %d pings", outcomeCounts, len(peers))
		}
	}
	connect.AssertEqual(t, outcomeCounts, map[connect.ExtenderPingOutcome]int{
		connect.ExtenderPingCosigned: 1,
		connect.ExtenderPingRejected: 2,
		connect.ExtenderPingUnknown:  3,
	})
	connect.AssertEqual(t, len(targetKeyHexes), len(peers))

	// the role is not closed until every ping it started has ended
	heldPeer := newTestProvideExtenderPeer(t, "198.51.100.29", connect.ExtenderPingUnknown)
	heldPeer.hold = true
	pings.addPeer(heldPeer)
	fixture.applyPeerRecord(heldPeer)
	select {
	case <-pings.held:
	case <-time.After(testingScaled(60 * time.Second)):
		t.Fatal("the role never pinged the newest peer")
	}
	fixture.device.SetProvideExtender(false)
	select {
	case <-pings.released:
	default:
		t.Fatal("the role closed with a peer ping still in flight")
	}
	if status := fixture.device.GetExtenderProvideStatus(); status.Enabled || status.PeerPingCount != 0 {
		t.Fatalf("status = %+v with the role off, expected the disabled status", status)
	}
}
