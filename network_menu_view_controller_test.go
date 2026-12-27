//go:build !ios_extension

package sdk

// network_menu_view_controller_test.go -- the network in a desktop menu
// (network_menu_view_controller.go): what the menu lists and copies, that it
// reads the devices only while open and within its budget, and that it keeps
// sidecar's listener rules over a stand-in for SidecarListeners that answers
// List's JSON.
//
// The api runs against an in-process stand-in for GET /network/clients. The
// clock and the refresh wait are the test's, and every wait is on a hook or a
// listener call of the controller's, never on time.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

const testingNetworkMenuNetworkJwt = "synthetic-network-menu-network-credential"

// testingNetworkMenuServer answers GET /network/clients and records the
// credential of each request.
type testingNetworkMenuServer struct {
	stateLock   sync.Mutex
	clients     []*NetworkClientInfo
	credentials []string
	// a status to answer with, 0 for 200
	status int
	// when set, each request waits for it to close
	gate chan struct{}
}

func (self *testingNetworkMenuServer) install(t *testing.T, api *Api) {
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		gate := func() chan struct{} {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.credentials = append(self.credentials, byJwt)
			return self.gate
		}()
		// a server before pages: the query is not read
		if requestPath, _, _ := strings.Cut(requestUrl, "?"); !strings.HasSuffix(requestPath, "/network/clients") {
			t.Errorf("unexpected get %s", requestUrl)
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.status != 0 {
			return nil, &connect.HttpStatusError{StatusCode: self.status, Status: http.StatusText(self.status)}
		}
		list := NewNetworkClientInfoList()
		list.addAll(self.clients...)
		return json.Marshal(&NetworkClientsResult{Clients: list})
	})
}

func (self *testingNetworkMenuServer) requestCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.credentials)
}

func (self *testingNetworkMenuServer) sentCredentials() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.credentials...)
}

func (self *testingNetworkMenuServer) setStatus(status int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.status = status
}

// testingNetworkMenuClock is the controller's clock and its refresh wait: the
// test moves the time, and receives each wait the refresh loop arms.
type testingNetworkMenuClock struct {
	stateLock sync.Mutex
	time      time.Time
	waits     chan chan time.Time
}

func newTestingNetworkMenuClock() *testingNetworkMenuClock {
	return &testingNetworkMenuClock{
		time:  time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
		waits: make(chan chan time.Time, 64),
	}
}

func (self *testingNetworkMenuClock) now() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.time
}

func (self *testingNetworkMenuClock) advance(duration time.Duration) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.time = self.time.Add(duration)
}

func (self *testingNetworkMenuClock) after(time.Duration) <-chan time.Time {
	wait := make(chan time.Time, 1)
	// a test that fires no waits lets them go
	select {
	case self.waits <- wait:
	default:
	}
	return wait
}

// the next wait the refresh loop arms
func (self *testingNetworkMenuClock) armed(t *testing.T) chan time.Time {
	t.Helper()
	select {
	case wait := <-self.waits:
		return wait
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the refresh loop armed no wait")
		return nil
	}
}

// testingNetworkMenuListener records every snapshot.
type testingNetworkMenuListener struct {
	snapshots chan *NetworkMenuSnapshot
}

func newTestingNetworkMenuListener() *testingNetworkMenuListener {
	return &testingNetworkMenuListener{snapshots: make(chan *NetworkMenuSnapshot, 256)}
}

func (self *testingNetworkMenuListener) NetworkMenuChanged(snapshot *NetworkMenuSnapshot) {
	self.snapshots <- snapshot
}

// until waits for a snapshot that satisfies done, or fails.
func (self *testingNetworkMenuListener) until(t *testing.T, message string, done func(*NetworkMenuSnapshot) bool) *NetworkMenuSnapshot {
	t.Helper()
	for {
		select {
		case snapshot := <-self.snapshots:
			if done(snapshot) {
				return snapshot
			}
		case <-time.After(testingScaled(30 * time.Second)):
			t.Fatal(message)
			return nil
		}
	}
}

func testingNetworkMenuClientToken(t *testing.T, clientId *Id) string {
	t.Helper()
	clientToken, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, gojwt.MapClaims{
		"network_id": NewId().String(),
		"user_id":    credentialTestUserId,
		"client_id":  clientId.String(),
	}).SignedString([]byte("synthetic-network-menu-key"))
	if err != nil {
		t.Fatal(err)
	}
	return clientToken
}

// An api that holds this device's client token, and the network credential
// beside it unless networkByJwt is empty, as a signed-in app's api does.
func newTestingNetworkMenuApi(t *testing.T, thisClientId *Id, networkByJwt string) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, "https://network-menu.example")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testingScaled(5*time.Second))
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			t.Errorf("close network menu API: %v", err)
		}
	})
	api.SetByJwt(testingNetworkMenuClientToken(t, thisClientId))
	func() {
		api.mutex.Lock()
		defer api.mutex.Unlock()
		api.networkByJwt = networkByJwt
	}()
	return api
}

func testingNetworkMenuClient(clientId *Id, name string, spec string, authMillis int64, online bool) *NetworkClientInfo {
	connections := NewNetworkClientConnectionList()
	if online {
		connections.Add(&NetworkClientConnection{ClientId: clientId, ConnectionId: NewId()})
	}
	return &NetworkClientInfo{
		ClientId:    clientId,
		DeviceName:  name,
		DeviceSpec:  spec,
		AuthTime:    NewTimeUnixMilli(authMillis),
		Connections: connections,
	}
}

// testingNetworkMenu is a controller over the stand-ins, with a hook that
// says when each read of the devices has been applied.
type testingNetworkMenu struct {
	vc            *NetworkMenuViewController
	clock         *testingNetworkMenuClock
	listener      *testingNetworkMenuListener
	reads         chan struct{}
	listenerReads chan struct{}
	asks          chan []string
}

func newTestingNetworkMenu(t *testing.T, api *Api, source networkMenuListenersSource) *testingNetworkMenu {
	t.Helper()
	return newTestingNetworkMenuWithPrograms(t, api, source, nil)
}

// A controller over the stand-ins, with a Programs section when programs is
// not nil.
func newTestingNetworkMenuWithPrograms(
	t *testing.T,
	api *Api,
	source networkMenuListenersSource,
	programs networkMenuProgramsSection,
) *testingNetworkMenu {
	t.Helper()
	clock := newTestingNetworkMenuClock()
	settings := defaultNetworkMenuSettings()
	settings.now = clock.now
	settings.after = clock.after
	menu := &testingNetworkMenu{
		clock:         clock,
		listener:      newTestingNetworkMenuListener(),
		reads:         make(chan struct{}, 64),
		listenerReads: make(chan struct{}, 64),
		asks:          make(chan []string, 64),
	}
	menu.vc = newNetworkMenuViewController(t.Context(), api, source, programs, settings)
	menu.vc.testingAfterDevicesRead = func() {
		menu.reads <- struct{}{}
	}
	menu.vc.testingAfterListenersRead = func() {
		menu.listenerReads <- struct{}{}
	}
	menu.vc.testingAfterListenersAsked = func(sidecarIds []string) {
		menu.asks <- sidecarIds
	}
	t.Cleanup(menu.vc.Close)
	sub := menu.vc.AddNetworkMenuChangeListener(menu.listener)
	t.Cleanup(sub.Close)
	return menu
}

// waits for one read of the devices to be applied
func (self *testingNetworkMenu) read(t *testing.T) {
	t.Helper()
	select {
	case <-self.reads:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("no read of the devices finished")
	}
}

// waits for a listener list read to complete
func (self *testingNetworkMenu) listenersRead(t *testing.T) {
	t.Helper()
	select {
	case <-self.listenerReads:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("no listener list read completed")
	}
}

// waits for one opening's live asks
func (self *testingNetworkMenu) asked(t *testing.T) []string {
	t.Helper()
	select {
	case sidecarIds := <-self.asks:
		return sidecarIds
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("no opening's live asks finished")
		return nil
	}
}

func testingNetworkMenuPeerNames(peers *NetworkMenuDeviceList) []string {
	names := []string{}
	for _, peer := range peers.getAll() {
		names = append(names, peer.Name)
	}
	return names
}

// The menu lists this device apart, then the network's other devices online
// first by name and offline last seen first, each with its platform and the
// client id it copies; child clients and hosted proxies are not listed. The
// read carries the network credential.
func TestNetworkMenuListsThisDeviceAndPeers(t *testing.T) {
	this, laptop, tablet, phone, child, proxy := NewId(), NewId(), NewId(), NewId(), NewId(), NewId()
	childClient := testingNetworkMenuClient(child, "Child", "", 4_000, true)
	childClient.SourceClientId = laptop
	proxyClient := testingNetworkMenuClient(proxy, "Proxy", "", 4_000, true)
	proxyClient.ProxyClient = &ProxyClient{ClientId: proxy, HttpProxyUrl: "https://proxy.example"}
	server := &testingNetworkMenuServer{
		clients: []*NetworkClientInfo{
			testingNetworkMenuClient(tablet, "", "17.0 iPad Air", 1_000, false),
			testingNetworkMenuClient(phone, "Phone", "16.1 Pixel 8", 2_000, true),
			testingNetworkMenuClient(this, "Desk", "windows amd64", 3_000, true),
			testingNetworkMenuClient(laptop, "Laptop", "15.5.0 MacBook Pro", 500, true),
			childClient,
			proxyClient,
		},
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)

	connect.AssertEqual(t, menu.vc.GetSnapshot().Loaded, false)
	menu.vc.MenuOpened()
	menu.read(t)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.Loaded, true)
	connect.AssertEqual(t, snapshot.Loading, false)
	connect.AssertEqual(t, snapshot.ErrorId, NetworkMenuErrorNone)

	if snapshot.ThisDevice == nil {
		t.Fatal("no this device")
	}
	connect.AssertEqual(t, *snapshot.ThisDevice.ClientId, *this)
	connect.AssertEqual(t, snapshot.ThisDevice.Name, "Desk")
	connect.AssertEqual(t, snapshot.ThisDevice.Platform, "Windows")
	connect.AssertEqual(t, snapshot.ThisDevice.CopyText, this.String())

	connect.AssertEqual(t, testingNetworkMenuPeerNames(snapshot.Peers), []string{"Laptop", "Phone", "17.0 iPad Air"})
	connect.AssertEqual(t, snapshot.OnlinePeerCount, 2)
	connect.AssertEqual(t, snapshot.PeerOverflowCount, 0)
	laptopPeer := snapshot.Peers.Get(0)
	connect.AssertEqual(t, laptopPeer.Online, true)
	connect.AssertEqual(t, laptopPeer.Platform, "macOS")
	connect.AssertEqual(t, laptopPeer.CopyText, laptop.String())
	connect.AssertEqual(t, laptopPeer.LastSeenTime, int64(500))
	connect.AssertEqual(t, snapshot.Peers.Get(1).Platform, "Android")
	tabletPeer := snapshot.Peers.Get(2)
	connect.AssertEqual(t, tabletPeer.Online, false)
	connect.AssertEqual(t, tabletPeer.Platform, "iPadOS")
	connect.AssertEqual(t, tabletPeer.Spec, "17.0 iPad Air")

	encoded, _ := json.Marshal(snapshot)
	if strings.Contains(string(encoded), "proxy.example") {
		t.Fatalf("the snapshot carries proxy credentials: %s", encoded)
	}
	connect.AssertEqual(t, server.sentCredentials(), []string{testingNetworkMenuNetworkJwt})
	// the listeners part is sidecar's, which this api has none of
	connect.AssertEqual(t, snapshot.ListenersState, NetworkMenuListenersUnavailable)
	connect.AssertEqual(t, snapshot.ListenerGroups.Len(), 0)
}

// Nothing is read until the menu opens, an opening within
// RefreshMinInterval of the last read reads nothing, and one after it reads
// again.
func TestNetworkMenuReadsAtOpeningWithinItsInterval(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{
		clients: []*NetworkClientInfo{testingNetworkMenuClient(this, "Desk", "", 1_000, true)},
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)
	interval := menu.vc.settings.RefreshMinInterval

	connect.AssertEqual(t, server.requestCount(), 0)
	menu.vc.MenuOpened()
	menu.read(t)
	connect.AssertEqual(t, server.requestCount(), 1)
	menu.vc.MenuClosed()

	menu.clock.advance(interval - time.Second)
	menu.vc.MenuOpened()
	menu.vc.MenuClosed()
	connect.AssertEqual(t, server.requestCount(), 1)

	menu.clock.advance(time.Second)
	menu.vc.MenuOpened()
	menu.read(t)
	connect.AssertEqual(t, server.requestCount(), 2)
}

// While the menu stays open the devices are read every OpenRefreshInterval;
// once it closes, a refresh that comes due reads nothing.
func TestNetworkMenuRefreshesOnlyWhileOpen(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{
		clients: []*NetworkClientInfo{testingNetworkMenuClient(this, "Desk", "", 1_000, true)},
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)
	interval := menu.vc.settings.OpenRefreshInterval

	menu.vc.MenuOpened()
	menu.read(t)
	wait := menu.clock.armed(t)
	menu.clock.advance(interval)
	wait <- menu.clock.now()
	menu.read(t)
	connect.AssertEqual(t, server.requestCount(), 2)

	// the loop armed its next wait before the menu closed, and it comes due
	// once the menu is closed
	wait = menu.clock.armed(t)
	menu.vc.MenuClosed()
	menu.clock.advance(interval)
	wait <- menu.clock.now()

	// an opening a second before the next read is due reads nothing; the
	// loop arms its next wait only after it took the closing, so a read the
	// due wait made would be counted by then
	menu.clock.advance(-time.Second)
	menu.vc.MenuOpened()
	menu.clock.armed(t)
	connect.AssertEqual(t, server.requestCount(), 2)
}

// An opening that no MenuClosed ends stops reading after OpenMaxDuration, so
// a platform that misses a close does not read forever.
func TestNetworkMenuOpeningWithoutACloseEnds(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{
		clients: []*NetworkClientInfo{testingNetworkMenuClient(this, "Desk", "", 1_000, true)},
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)

	menu.vc.MenuOpened()
	menu.read(t)
	wait := menu.clock.armed(t)
	menu.clock.advance(menu.vc.settings.OpenMaxDuration)
	wait <- menu.clock.now()

	// the expired opening ends with no read
	for {
		opening, notify := menu.vc.open.Get()
		if opening == nil {
			break
		}
		select {
		case <-notify:
		case <-time.After(testingScaled(30 * time.Second)):
			t.Fatal("the opening never ended")
		}
	}
	connect.AssertEqual(t, server.requestCount(), 1)

	// the next MenuOpened opens it again
	menu.vc.MenuOpened()
	menu.read(t)
	connect.AssertEqual(t, server.requestCount(), 2)
}

// Duplicate host notices keep the original deadline, even without periodic
// refresh. An expiry belonging to the old menu leaves its replacement open.
func TestNetworkMenuOpeningExpiresFromFirstNotice(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	clock := newTestingNetworkMenuClock()
	settings := defaultNetworkMenuSettings()
	settings.OpenRefreshInterval = 0
	settings.now = clock.now
	settings.after = clock.after
	vc := newNetworkMenuViewController(t.Context(), api, nil, nil, settings)
	t.Cleanup(vc.Close)

	vc.MenuOpened()
	expiry := clock.armed(t)
	first := vc.open.Value()
	if first == nil || !first.deadline.Equal(clock.now().Add(settings.OpenMaxDuration)) {
		t.Fatal("first opening did not arm its deadline")
	}
	clock.advance(settings.OpenMaxDuration - time.Second)
	vc.MenuOpened()
	if vc.open.Value() != first {
		t.Fatal("duplicate notice started another opening")
	}
	clock.advance(time.Second)
	expiry <- clock.now()
	select {
	case <-first.ctx.Done():
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("duplicate notice extended the opening's deadline")
	}

	vc.MenuOpened()
	replacement := vc.open.Value()
	vc.closeOpening(first)
	if replacement == nil || replacement == first || vc.open.Value() != replacement || replacement.ctx.Err() != nil {
		t.Fatal("the old opening's expiry closed its replacement")
	}
}

// One read runs at a time: an opening while a read is in flight starts no
// second one.
func TestNetworkMenuReadsOneAtATime(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{
		clients: []*NetworkClientInfo{testingNetworkMenuClient(this, "Desk", "", 1_000, true)},
		gate:    make(chan struct{}),
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)

	menu.vc.MenuOpened()
	menu.listener.until(t, "the read never started", func(s *NetworkMenuSnapshot) bool { return s.Loading })
	menu.vc.MenuClosed()
	menu.clock.advance(menu.vc.settings.RefreshMinInterval)
	menu.vc.MenuOpened()
	close(server.gate)
	menu.read(t)
	connect.AssertEqual(t, server.requestCount(), 1)
	connect.AssertEqual(t, menu.vc.GetSnapshot().Loaded, true)
}

// A failed read holds the next one back, the wait doubling up to its cap; a
// success ends the backoff.
func TestNetworkMenuBacksOffAfterFailures(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{
		clients: []*NetworkClientInfo{testingNetworkMenuClient(this, "Desk", "", 1_000, true)},
		status:  http.StatusInternalServerError,
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)
	settings := menu.vc.settings
	reopen := func() {
		menu.vc.MenuClosed()
		menu.vc.MenuOpened()
	}

	menu.vc.MenuOpened()
	menu.read(t)
	connect.AssertEqual(t, menu.vc.GetSnapshot().ErrorId, NetworkMenuErrorLoadFailed)
	connect.AssertEqual(t, menu.vc.GetSnapshot().Loaded, false)

	backoff := settings.FailureBackoff
	requestCount := 1
	for backoff < settings.FailureBackoffMax {
		menu.clock.advance(backoff - time.Second)
		reopen()
		connect.AssertEqual(t, server.requestCount(), requestCount)
		menu.clock.advance(time.Second)
		reopen()
		menu.read(t)
		requestCount += 1
		connect.AssertEqual(t, server.requestCount(), requestCount)
		backoff *= 2
	}
	// capped
	menu.clock.advance(settings.FailureBackoffMax - time.Second)
	reopen()
	connect.AssertEqual(t, server.requestCount(), requestCount)
	menu.clock.advance(time.Second)
	server.setStatus(0)
	reopen()
	menu.read(t)
	requestCount += 1
	connect.AssertEqual(t, menu.vc.GetSnapshot().ErrorId, NetworkMenuErrorNone)
	connect.AssertEqual(t, menu.vc.GetSnapshot().Loaded, true)

	// a success reads again after RefreshMinInterval alone
	menu.clock.advance(settings.RefreshMinInterval)
	reopen()
	menu.read(t)
	connect.AssertEqual(t, server.requestCount(), requestCount+1)
}

// An api with no network credential sends nothing for the devices list, and
// the menu says the app has to sign in again.
func TestNetworkMenuWithoutTheNetworkCredentialSendsNothing(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{}
	api := newTestingNetworkMenuApi(t, this, "")
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)

	menu.vc.MenuOpened()
	menu.read(t)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ErrorId, NetworkMenuErrorSignInRequired)
	connect.AssertEqual(t, snapshot.Loaded, false)
	connect.AssertEqual(t, server.requestCount(), 0)
}

// Past PeerMaxCount the menu lists the online devices first and counts the
// rest.
func TestNetworkMenuCapsThePeers(t *testing.T) {
	this := NewId()
	clients := []*NetworkClientInfo{testingNetworkMenuClient(this, "Desk", "", 1_000, true)}
	for i := 0; i < 20; i += 1 {
		clients = append(clients, testingNetworkMenuClient(NewId(), fmt.Sprintf("offline %02d", i), "", int64(1_000+i), false))
	}
	for i := 0; i < 10; i += 1 {
		clients = append(clients, testingNetworkMenuClient(NewId(), fmt.Sprintf("online %02d", i), "", 1_000, true))
	}
	server := &testingNetworkMenuServer{clients: clients}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)

	menu.vc.MenuOpened()
	menu.read(t)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.Peers.Len(), menu.vc.settings.PeerMaxCount)
	connect.AssertEqual(t, snapshot.PeerOverflowCount, 30-menu.vc.settings.PeerMaxCount)
	connect.AssertEqual(t, snapshot.OnlinePeerCount, 10)
	names := testingNetworkMenuPeerNames(snapshot.Peers)
	connect.AssertEqual(t, names[0], "online 00")
	connect.AssertEqual(t, names[9], "online 09")
	// offline, last seen first
	connect.AssertEqual(t, names[10], "offline 19")
	connect.AssertEqual(t, names[len(names)-1], "offline 05")
}

// The platform each app's spec names.
func TestNetworkMenuPlatformOfSpec(t *testing.T) {
	cases := []struct {
		spec     string
		platform string
	}{
		{spec: "15.5.0 MacBook Pro (16-inch, Nov 2023)", platform: "macOS"},
		{spec: "15.5.0 Mac15,7", platform: "macOS"},
		{spec: "26.1.0 iMac (24-inch, 2023)", platform: "macOS"},
		{spec: "15.1.0 Mac mini (2024)", platform: "macOS"},
		{spec: "18.5 iPhone 16 Pro Max", platform: "iOS"},
		{spec: "18.5 iPhone17,2", platform: "iOS"},
		{spec: "17.0 iPad Air (5th generation)", platform: "iPadOS"},
		{spec: "16.1 Pixel 8 Pro", platform: "Android"},
		{spec: "14 Samsung Galaxy S24 Ultra", platform: "Android"},
		{spec: "windows amd64", platform: "Windows"},
		{spec: "windows arm64", platform: "Windows"},
		{spec: "linux amd64", platform: "Linux"},
		{spec: "linux arm64", platform: "Linux"},
		{spec: "26.0 Apple Vision Pro", platform: "visionOS"},
		{spec: "26.0 Apple Watch", platform: ""},
		{spec: "", platform: ""},
		{spec: "debian machine", platform: ""},
		{spec: "provider", platform: ""},
	}
	for _, c := range cases {
		if platform := networkMenuPlatformOf(c.spec); platform != c.platform {
			t.Errorf("%q: platform %q, want %q", c.spec, platform, c.platform)
		}
	}
}

// testingNetworkMenuListeners stands in for sidecar's SidecarListeners: it
// answers List with the JSON it holds, records each live ask, and says when
// what List answers changed.
type testingNetworkMenuListeners struct {
	stateLock   sync.Mutex
	listJson    string
	listCount   int
	options     []string
	refreshes   []string
	changeds    map[int]func()
	nextChanged int

	afterList              func(int)
	afterRefresh           func(string)
	beforeSubscription     func()
	afterSubscriptionClose func()
}

func newTestingNetworkMenuListeners(listJson string) *testingNetworkMenuListeners {
	return &testingNetworkMenuListeners{listJson: listJson, changeds: map[int]func(){}}
}

func (self *testingNetworkMenuListeners) List(optionsJson string) (string, error) {
	count, listJson := func() (int, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.listCount += 1
		self.options = append(self.options, optionsJson)
		return self.listCount, self.listJson
	}()
	if self.afterList != nil {
		self.afterList(count)
	}
	return listJson, nil
}

func (self *testingNetworkMenuListeners) Refresh(sidecarId string) error {
	self.stateLock.Lock()
	self.refreshes = append(self.refreshes, sidecarId)
	self.stateLock.Unlock()
	if self.afterRefresh != nil {
		self.afterRefresh(sidecarId)
	}
	return nil
}

func (self *testingNetworkMenuListeners) addChangeCallback(changed func()) Sub {
	if self.beforeSubscription != nil {
		self.beforeSubscription()
	}
	self.stateLock.Lock()
	id := self.nextChanged
	self.nextChanged += 1
	self.changeds[id] = changed
	self.stateLock.Unlock()
	return newSub(func() {
		self.stateLock.Lock()
		delete(self.changeds, id)
		self.stateLock.Unlock()
		if self.afterSubscriptionClose != nil {
			self.afterSubscriptionClose()
		}
	})
}

// sets what List answers and says it changed
func (self *testingNetworkMenuListeners) change(listJson string) {
	changeds := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.listJson = listJson
		changeds := []func(){}
		for _, changed := range self.changeds {
			changeds = append(changeds, changed)
		}
		return changeds
	}()
	for _, changed := range changeds {
		changed()
	}
}

func (self *testingNetworkMenuListeners) listCountNow() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.listCount
}

func (self *testingNetworkMenuListeners) refreshedSidecarIds() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.refreshes...)
}

// List's JSON (sidecar DESIGN-UI.md's List shape), with the documentation
// addresses and the example network
func testingNetworkMenuListJson(t *testing.T, disclosure string, lists string, devices []map[string]any) string {
	t.Helper()
	listJson, err := json.Marshal(map[string]any{
		"v":          1,
		"disclosure": disclosure,
		"lists":      lists,
		"devices":    devices,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(listJson)
}

func testingNetworkMenuListDevice(sidecarId string, name string, whose string, online bool, withheld any, entries ...map[string]any) map[string]any {
	if entries == nil {
		entries = []map[string]any{}
	}
	return map[string]any{
		"sidecar":      sidecarId,
		"name":         name,
		"private_name": name + ".net.example",
		"whose":        whose,
		"online":       online,
		"updated":      "2026-12-01T12:00Z",
		"withheld":     withheld,
		"badge":        "",
		"truncated":    false,
		"entries":      entries,
	}
}

func testingNetworkMenuListEntry(kind string, address string, desc string, badge string, rule string) map[string]any {
	return map[string]any{
		"kind":         kind,
		"proto":        "tcp",
		"port":         5432,
		"address":      address,
		"private_name": "host.net.example:5432",
		"desc":         desc,
		"desc_by":      "program",
		"badge":        badge,
		"rule":         rule,
	}
}

func testingNetworkMenuGroupNames(groups *NetworkMenuListenerGroupList) []string {
	names := []string{}
	for _, group := range groups.getAll() {
		names = append(names, group.DeviceName)
	}
	return names
}

// Until the person acknowledges listeners:publish the menu shows "review in
// app" in the list's place, never an empty list, and asks no device live.
func TestNetworkMenuListenersReviewInAppUntilAcknowledged(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{
		clients: []*NetworkClientInfo{testingNetworkMenuClient(this, "Desk", "", 1_000, true)},
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "required", "own", []map[string]any{
		testingNetworkMenuListDevice("s-this", "desk", "this_device", true, "disclosure"),
		testingNetworkMenuListDevice("s-phone", "phone", "own", true, "disclosure"),
	}))
	menu := newTestingNetworkMenu(t, api, source)
	connect.AssertEqual(t, menu.vc.GetSnapshot().ListenersState, NetworkMenuListenersLoading)

	menu.vc.MenuOpened()
	connect.AssertEqual(t, len(menu.asked(t)), 0)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ListenersState, NetworkMenuListenersReviewInApp)
	connect.AssertEqual(t, snapshot.ListenerGroups.Len(), 0)
	connect.AssertEqual(t, source.refreshedSidecarIds(), []string{})
}

// The menu keeps sidecar's rules: devices in Bridge's order; a hidden device,
// one the network leaves out, a hidden entry, an own-view entry and an
// unknown kind never shown; this desktop's own unconfirmed list shown as
// "review in app"; a device that publishes nothing yet shown as waiting; a
// badge with the rule it names; entries past the cap counted. It reads List
// without the own view.
func TestNetworkMenuListenersKeepSidecarRules(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{
		clients: []*NetworkClientInfo{testingNetworkMenuClient(this, "Desk", "", 1_000, true)},
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	hiddenEntry := testingNetworkMenuListEntry("socket", "192.0.2.20:6379", "redis", "reachable", "listeners rule")
	hiddenEntry["hidden"] = true
	source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "acknowledged", "all", []map[string]any{
		testingNetworkMenuListDevice("s-build", "build1", "tagged", true, nil,
			testingNetworkMenuListEntry("socket", "198.51.100.7:22", "sshd", "blocked", "grant ssh-admins"),
		),
		testingNetworkMenuListDevice("s-laptop", "laptop", "member", true, nil,
			testingNetworkMenuListEntry("socket", "192.0.2.20:5432", "postgres", "reachable", "listeners rule"),
			hiddenEntry,
			testingNetworkMenuListEntry("socket", "192.0.2.20:9222", "chrome", "this_device_only", ""),
			testingNetworkMenuListEntry("tls", "shop.net.example:443", "shop", "reachable", "audience members"),
			testingNetworkMenuListEntry("unknown_kind", "192.0.2.20:1", "", "reachable", ""),
		),
		testingNetworkMenuListDevice("s-this", "desk", "this_device", true, "device"),
		testingNetworkMenuListDevice("s-phone", "phone", "own", false, "disclosure"),
		testingNetworkMenuListDevice("s-hidden", "secret", "own", true, "hidden"),
		testingNetworkMenuListDevice("s-left-out", "ci", "tagged", true, "network"),
		testingNetworkMenuListDevice("s-empty", "quiet", "member", true, nil),
	}))
	menu := newTestingNetworkMenu(t, api, source)

	menu.vc.MenuOpened()
	menu.asked(t)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ListenersState, NetworkMenuListenersShown)
	connect.AssertEqual(t, testingNetworkMenuGroupNames(snapshot.ListenerGroups), []string{"desk", "phone", "laptop", "build1"})

	desk := snapshot.ListenerGroups.Get(0)
	connect.AssertEqual(t, desk.ThisDevice, true)
	connect.AssertEqual(t, desk.ReviewInApp, true)
	connect.AssertEqual(t, desk.Entries.Len(), 0)
	phone := snapshot.ListenerGroups.Get(1)
	connect.AssertEqual(t, phone.Badge, NetworkMenuBadgeWaiting)
	connect.AssertEqual(t, phone.ReviewInApp, false)
	connect.AssertEqual(t, phone.Entries.Len(), 0)

	laptop := snapshot.ListenerGroups.Get(2)
	connect.AssertEqual(t, laptop.SidecarId, "s-laptop")
	connect.AssertEqual(t, laptop.PrivateName, "laptop.net.example")
	connect.AssertEqual(t, laptop.Entries.Len(), 2)
	postgres := laptop.Entries.Get(0)
	connect.AssertEqual(t, postgres.Address, "192.0.2.20:5432")
	connect.AssertEqual(t, postgres.ListenerDescription, "postgres")
	connect.AssertEqual(t, postgres.Badge, NetworkMenuBadgeReachable)
	connect.AssertEqual(t, postgres.CopyText, "192.0.2.20:5432")
	connect.AssertEqual(t, laptop.Entries.Get(1).Kind, "tls")
	connect.AssertEqual(t, laptop.Entries.Get(1).CopyText, "shop.net.example:443")

	sshd := snapshot.ListenerGroups.Get(3).Entries.Get(0)
	connect.AssertEqual(t, sshd.Badge, NetworkMenuBadgeBlocked)
	connect.AssertEqual(t, sshd.Rule, "grant ssh-admins")

	encoded, _ := json.Marshal(snapshot)
	for _, never := range []string{"redis", "chrome", "secret", "ci.net.example", "unknown_kind"} {
		if strings.Contains(string(encoded), never) {
			t.Errorf("the snapshot shows %q: %s", never, encoded)
		}
	}
	connect.AssertEqual(t, source.options[0], `{"include_own_view":false}`)
	// lists of every device are stored: no device is asked live
	connect.AssertEqual(t, source.refreshedSidecarIds(), []string{})
}

// Past ListenerEntryMaxCount the menu counts the entries it does not list.
func TestNetworkMenuListenersCapTheEntries(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	entries := []map[string]any{}
	for i := 0; i < 60; i += 1 {
		entries = append(entries, testingNetworkMenuListEntry("socket", fmt.Sprintf("192.0.2.20:%d", 8000+i), "", "reachable", ""))
	}
	source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "acknowledged", "all", []map[string]any{
		testingNetworkMenuListDevice("s-laptop", "laptop", "member", true, nil, entries...),
	}))
	menu := newTestingNetworkMenu(t, api, source)

	menu.vc.MenuOpened()
	menu.asked(t)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ListenerGroups.Get(0).Entries.Len(), menu.vc.settings.ListenerEntryMaxCount)
	connect.AssertEqual(t, snapshot.ListenerOverflowCount, 60-menu.vc.settings.ListenerEntryMaxCount)
}

// Owner decision 816: where this device's stored lists hold only its own
// entries, an opening asks the online devices live, in Bridge's order, never
// this one or an offline one, each at most once a
// ListenersRefreshMinInterval and at most ListenersRefreshMaxCount of them.
func TestNetworkMenuListenersAskOnlineDevicesWhenListsAreOwn(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	devices := []map[string]any{
		testingNetworkMenuListDevice("s-this", "desk", "this_device", true, nil),
		testingNetworkMenuListDevice("s-phone", "phone", "own", true, nil),
		testingNetworkMenuListDevice("s-laptop", "laptop", "member", false, nil),
	}
	for i := 0; i < 20; i += 1 {
		devices = append(devices, testingNetworkMenuListDevice(fmt.Sprintf("s-runner-%02d", i), fmt.Sprintf("runner %02d", i), "tagged", true, nil))
	}
	source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "acknowledged", "own", devices))
	menu := newTestingNetworkMenu(t, api, source)
	settings := menu.vc.settings

	menu.vc.MenuOpened()
	asked := menu.asked(t)
	connect.AssertEqual(t, len(asked), settings.ListenersRefreshMaxCount)
	connect.AssertEqual(t, asked[0], "s-phone")
	connect.AssertEqual(t, asked[1], "s-runner-00")
	connect.AssertEqual(t, asked[len(asked)-1], fmt.Sprintf("s-runner-%02d", settings.ListenersRefreshMaxCount-2))
	connect.AssertEqual(t, source.refreshedSidecarIds(), asked)

	// within the interval, the devices not yet asked are asked, and no other
	menu.vc.MenuClosed()
	menu.clock.advance(settings.ListenersRefreshMinInterval - time.Second)
	menu.vc.MenuOpened()
	connect.AssertEqual(t, menu.asked(t), []string{
		fmt.Sprintf("s-runner-%02d", settings.ListenersRefreshMaxCount-1),
		"s-runner-16", "s-runner-17", "s-runner-18", "s-runner-19",
	})
	menu.vc.MenuClosed()
	menu.vc.MenuOpened()
	connect.AssertEqual(t, len(menu.asked(t)), 0)

	// after it, each again
	menu.vc.MenuClosed()
	menu.clock.advance(time.Second)
	menu.vc.MenuOpened()
	connect.AssertEqual(t, menu.asked(t)[0], "s-phone")
}

// A change of the listeners while the menu is open reads them again; one
// while it is closed reads nothing until the next opening.
func TestNetworkMenuListenersChangeReadsWhileOpen(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	listJson := func(desc string) string {
		return testingNetworkMenuListJson(t, "acknowledged", "all", []map[string]any{
			testingNetworkMenuListDevice("s-laptop", "laptop", "member", true, nil,
				testingNetworkMenuListEntry("socket", "192.0.2.20:5432", desc, "reachable", ""),
			),
		})
	}
	source := newTestingNetworkMenuListeners(listJson("first"))
	menu := newTestingNetworkMenu(t, api, source)
	description := func(s *NetworkMenuSnapshot) string {
		if s.ListenerGroups.Len() == 0 {
			return ""
		}
		return s.ListenerGroups.Get(0).Entries.Get(0).ListenerDescription
	}

	menu.vc.MenuOpened()
	menu.listener.until(t, "the listeners never showed", func(s *NetworkMenuSnapshot) bool { return description(s) == "first" })
	source.change(listJson("second"))
	menu.listener.until(t, "the change never showed", func(s *NetworkMenuSnapshot) bool { return description(s) == "second" })

	menu.vc.MenuClosed()
	listCount := source.listCountNow()
	source.change(listJson("third"))
	connect.AssertEqual(t, source.listCountNow(), listCount)
	menu.vc.MenuOpened()
	menu.listener.until(t, "the opening never read the change", func(s *NetworkMenuSnapshot) bool { return description(s) == "third" })
}

// An old List result belongs to the menu that requested it, including its
// proposed live asks.
func TestNetworkMenuListenersDropsClosedOpeningRead(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	listJson := func(lists, name string) string {
		return testingNetworkMenuListJson(t, "acknowledged", lists, []map[string]any{
			testingNetworkMenuListDevice("s-peer", name, "member", true, nil,
				testingNetworkMenuListEntry("socket", "192.0.2.20:5432", name, "reachable", ""),
			),
		})
	}
	source := newTestingNetworkMenuListeners(listJson("own", "old"))
	oldRead := make(chan struct{})
	releaseOldRead := make(chan struct{})
	releaseCurrentRead := make(chan struct{})
	source.afterList = func(count int) {
		var release chan struct{}
		switch count {
		case 1:
			close(oldRead)
			release = releaseOldRead
		case 2:
			release = releaseCurrentRead
		default:
			return
		}
		select {
		case <-release:
		case <-t.Context().Done():
		}
	}
	menu := newTestingNetworkMenu(t, api, source)
	menu.vc.MenuOpened()
	select {
	case <-oldRead:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("old opening did not start its read")
	}
	menu.vc.MenuClosed()
	source.change(listJson("all", "current"))
	menu.vc.MenuOpened()
	close(releaseOldRead)
	menu.listenersRead(t)
	connect.AssertEqual(t, len(menu.asked(t)), 0)
	connect.AssertEqual(t, len(source.refreshedSidecarIds()), 0)
	connect.AssertEqual(t, menu.vc.GetSnapshot().ListenersState, NetworkMenuListenersLoading)
	close(releaseCurrentRead)
	menu.asked(t)
	connect.AssertEqual(t, testingNetworkMenuGroupNames(menu.vc.GetSnapshot().ListenerGroups), []string{"current"})
}

// Closing the controller also releases a subscription whose registration
// finishes after the close, without starting the opening's initial List.
func TestNetworkMenuListenersClosesLateSubscription(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "acknowledged", "all", nil))
	subscribing := make(chan struct{})
	releaseSubscription := make(chan struct{})
	unsubscribed := make(chan struct{})
	source.beforeSubscription = func() {
		close(subscribing)
		select {
		case <-releaseSubscription:
		case <-t.Context().Done():
		}
	}
	source.afterSubscriptionClose = func() { close(unsubscribed) }
	menu := newTestingNetworkMenu(t, api, source)
	menu.vc.MenuOpened()
	select {
	case <-subscribing:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("opening never registered its subscription")
	}
	menu.vc.Close()
	close(releaseSubscription)
	select {
	case <-unsubscribed:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("late subscription was not released")
	}
	connect.AssertEqual(t, source.listCountNow(), 0)
}

// A close can interrupt the opening's batch of live asks. Remaining devices
// keep their refresh budget for the next opening.
func TestNetworkMenuListenersStopsLiveAsksOnClose(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "acknowledged", "own", []map[string]any{
		testingNetworkMenuListDevice("s-a", "A", "member", true, nil),
		testingNetworkMenuListDevice("s-b", "B", "member", true, nil),
	}))
	firstAsk := make(chan struct{})
	releaseFirstAsk := make(chan struct{})
	source.afterRefresh = func(sidecarId string) {
		if sidecarId == "s-a" {
			close(firstAsk)
			select {
			case <-releaseFirstAsk:
			case <-t.Context().Done():
			}
		}
	}
	menu := newTestingNetworkMenu(t, api, source)
	menu.vc.MenuOpened()
	select {
	case <-firstAsk:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("opening never made its first live ask")
	}
	menu.vc.MenuClosed()
	close(releaseFirstAsk)
	connect.AssertEqual(t, menu.asked(t), []string{"s-a"})
	menu.vc.MenuOpened()
	connect.AssertEqual(t, menu.asked(t), []string{"s-b"})
}

// An initial list that returns after a newer disclosure state cannot admit
// any live ask.
func TestNetworkMenuListenersRejectsAsksFromSupersededInitialList(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "acknowledged", "own", []map[string]any{
		testingNetworkMenuListDevice("s-peer", "Peer", "member", true, nil),
	}))
	initialRead := make(chan struct{})
	releaseInitialRead := make(chan struct{})
	source.afterList = func(count int) {
		if count == 1 {
			close(initialRead)
			select {
			case <-releaseInitialRead:
			case <-t.Context().Done():
			}
		}
	}
	menu := newTestingNetworkMenu(t, api, source)
	menu.vc.MenuOpened()
	select {
	case <-initialRead:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("opening never started its initial list")
	}
	source.change(testingNetworkMenuListJson(t, "required", "own", nil))
	menu.listener.until(t, "the required disclosure never showed", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ListenersState == NetworkMenuListenersReviewInApp
	})
	menu.listenersRead(t)
	close(releaseInitialRead)
	menu.listenersRead(t)
	connect.AssertEqual(t, len(menu.asked(t)), 0)
	connect.AssertEqual(t, len(source.refreshedSidecarIds()), 0)
}

// The opening waits for the changed list and skips a withdrawn peer even
// when the earlier list reached the live ask worker.
func TestNetworkMenuListenersDropsWithdrawnLiveAsk(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	first := testingNetworkMenuListDevice("s-a", "A", "member", true, nil)
	second := testingNetworkMenuListDevice("s-b", "B", "member", true, nil)
	source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "acknowledged", "own", []map[string]any{
		first, second,
	}))
	firstAsk := make(chan struct{})
	releaseFirstAsk := make(chan struct{})
	source.afterRefresh = func(sidecarId string) {
		if sidecarId == "s-a" {
			close(firstAsk)
			select {
			case <-releaseFirstAsk:
			case <-t.Context().Done():
			}
		}
	}
	changedRead := make(chan struct{})
	releaseChangedRead := make(chan struct{})
	source.afterList = func(count int) {
		if count == 2 {
			close(changedRead)
			select {
			case <-releaseChangedRead:
			case <-t.Context().Done():
			}
		}
	}
	menu := newTestingNetworkMenu(t, api, source)
	menu.vc.MenuOpened()
	select {
	case <-firstAsk:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("opening never made its first live ask")
	}
	menu.listenersRead(t)
	source.change(testingNetworkMenuListJson(t, "acknowledged", "own", []map[string]any{first}))
	select {
	case <-changedRead:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("opening did not read the change that withdrew the second peer")
	}
	if sidecarId, notify := menu.vc.nextListenerAsk(menu.vc.open.Value(), []string{"s-a"}); sidecarId != "" || notify == nil {
		t.Fatal("a pending list did not suspend the remaining asks")
	}
	close(releaseChangedRead)
	menu.listenersRead(t)
	close(releaseFirstAsk)
	connect.AssertEqual(t, menu.asked(t), []string{"s-a"})
	connect.AssertEqual(t, source.refreshedSidecarIds(), []string{"s-a"})
}

// Current rows can start the asks while the first List is still pending. A
// further authorized update keeps the opening's earlier asks and total cap.
func TestNetworkMenuListenersContinuesLiveAsksAfterAuthorizedChange(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	listJson := func(disclosure, description string) string {
		return testingNetworkMenuListJson(t, disclosure, "own", []map[string]any{
			testingNetworkMenuListDevice("s-a", "A", "member", true, nil,
				testingNetworkMenuListEntry("socket", "192.0.2.20:5432", description, "reachable", ""),
			),
			testingNetworkMenuListDevice("s-b", "B", "member", true, nil),
			testingNetworkMenuListDevice("s-c", "C", "member", true, nil),
		})
	}
	source := newTestingNetworkMenuListeners(listJson("acknowledged", "before"))
	initialRead := make(chan struct{})
	releaseInitialRead := make(chan struct{})
	source.afterList = func(count int) {
		if count == 1 {
			close(initialRead)
			select {
			case <-releaseInitialRead:
			case <-t.Context().Done():
			}
		}
	}
	firstAsk := make(chan struct{})
	releaseFirstAsk := make(chan struct{})
	var firstAskOnce sync.Once
	source.afterRefresh = func(sidecarId string) {
		if sidecarId == "s-a" {
			firstAskOnce.Do(func() {
				close(firstAsk)
				select {
				case <-releaseFirstAsk:
				case <-t.Context().Done():
				}
			})
		}
	}
	menu := newTestingNetworkMenu(t, api, source)
	menu.vc.settings.ListenersRefreshMaxCount = 2
	menu.vc.MenuOpened()
	select {
	case <-initialRead:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("opening never started its initial list")
	}
	source.change(listJson("acknowledged", "current"))
	select {
	case <-firstAsk:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the current list did not start the live asks")
	}
	menu.listenersRead(t)
	menu.clock.advance(menu.vc.settings.ListenersRefreshMinInterval)
	source.change(listJson("grace", "after"))
	description := func(snapshot *NetworkMenuSnapshot) string {
		if snapshot.ListenerGroups.Len() == 0 {
			return ""
		}
		return snapshot.ListenerGroups.Get(0).Entries.Get(0).ListenerDescription
	}
	menu.listener.until(t, "the authorized description change never showed", func(snapshot *NetworkMenuSnapshot) bool {
		return description(snapshot) == "after"
	})
	menu.listenersRead(t)
	close(releaseFirstAsk)
	connect.AssertEqual(t, menu.asked(t), []string{"s-a", "s-b"})
	close(releaseInitialRead)
	menu.listenersRead(t)
	connect.AssertEqual(t, source.refreshedSidecarIds(), []string{"s-a", "s-b"})
	connect.AssertEqual(t, description(menu.vc.GetSnapshot()), "after")
}

// Once an accepted list requires disclosure, a renewed acknowledgment can
// update the menu but cannot resume the same opening's live asks.
func TestNetworkMenuListenersDoesNotResumeLiveAsksAfterRequiredDisclosure(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	authorized := testingNetworkMenuListJson(t, "acknowledged", "own", []map[string]any{
		testingNetworkMenuListDevice("s-a", "A", "member", true, nil),
		testingNetworkMenuListDevice("s-b", "B", "member", true, nil),
	})
	source := newTestingNetworkMenuListeners(authorized)
	firstAsk := make(chan struct{})
	releaseFirstAsk := make(chan struct{})
	source.afterRefresh = func(sidecarId string) {
		if sidecarId == "s-a" {
			close(firstAsk)
			select {
			case <-releaseFirstAsk:
			case <-t.Context().Done():
			}
		}
	}
	menu := newTestingNetworkMenu(t, api, source)
	menu.vc.MenuOpened()
	select {
	case <-firstAsk:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("opening never made its first live ask")
	}
	source.change(testingNetworkMenuListJson(t, "required", "own", nil))
	menu.listener.until(t, "the required disclosure never showed", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ListenersState == NetworkMenuListenersReviewInApp
	})
	source.change(authorized)
	menu.listener.until(t, "the renewed acknowledgment never showed", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ListenersState == NetworkMenuListenersShown
	})
	close(releaseFirstAsk)
	connect.AssertEqual(t, menu.asked(t), []string{"s-a"})
	connect.AssertEqual(t, source.refreshedSidecarIds(), []string{"s-a"})
}

// A changed list needs an unambiguous version and authorization before
// showing entries or admitting asks, even if an older list later returns.
func TestNetworkMenuListenersRejectsMalformedDisclosureChange(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields string
	}{
		{"unknown disclosure", `"v":1,"disclosure":"unrecognized","lists":"own"`},
		{"omitted disclosure", `"v":1,"lists":"own"`},
		{"uppercase disclosure", `"v":1,"Disclosure":"acknowledged","lists":"own"`},
		{"duplicate disclosure", `"v":1,"disclosure":"required","disclosure":"acknowledged","lists":"own"`},
		{"disclosure case alias", `"v":1,"Disclosure":"required","disclosure":"acknowledged","lists":"own"`},
		{"uppercase version", `"V":1,"disclosure":"acknowledged","lists":"own"`},
		{"duplicate version", `"v":2,"v":1,"disclosure":"acknowledged","lists":"own"`},
		{"unknown scope", `"v":1,"disclosure":"acknowledged","lists":"unrecognized"`},
		{"uppercase scope", `"v":1,"disclosure":"acknowledged","Lists":"own"`},
		{"duplicate scope", `"v":1,"disclosure":"acknowledged","lists":"all","lists":"own"`},
	} {
		api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
		server := &testingNetworkMenuServer{}
		server.install(t, api)
		devices := []map[string]any{
			testingNetworkMenuListDevice("s-peer", "Peer", "member", true, nil,
				testingNetworkMenuListEntry("socket", "192.0.2.20:5432", "Peer's listener", "reachable", ""),
			),
		}
		source := newTestingNetworkMenuListeners(testingNetworkMenuListJson(t, "acknowledged", "own", devices))
		initialRead := make(chan struct{})
		releaseInitialRead := make(chan struct{})
		source.afterList = func(count int) {
			if count == 1 {
				close(initialRead)
				select {
				case <-releaseInitialRead:
				case <-t.Context().Done():
				}
			}
		}
		menu := newTestingNetworkMenu(t, api, source)
		menu.vc.MenuOpened()
		select {
		case <-initialRead:
		case <-time.After(testingScaled(30 * time.Second)):
			t.Fatal("opening never started its initial list")
		}

		changedDevices, err := json.Marshal(devices)
		if err != nil {
			t.Fatal(err)
		}
		source.change(fmt.Sprintf(`{%s,"devices":%s}`, test.fields, changedDevices))
		menu.listenersRead(t)
		snapshot := menu.vc.GetSnapshot()
		if snapshot.ListenersState != NetworkMenuListenersFailed || snapshot.ListenerGroups.Len() != 0 ||
			snapshot.ListenerOverflowCount != 0 {
			t.Errorf("%s exposed the changed list: state %q, groups %d, overflow %d",
				test.name, snapshot.ListenersState, snapshot.ListenerGroups.Len(), snapshot.ListenerOverflowCount)
		}
		close(releaseInitialRead)
		menu.listenersRead(t)
		connect.AssertEqual(t, len(menu.asked(t)), 0)
		connect.AssertEqual(t, len(source.refreshedSidecarIds()), 0)
		menu.vc.Close()
	}
}

// Unrelated fields can extend a v1 reply without changing its current
// listener rows or live-ask candidates.
func TestNetworkMenuListenersAcceptsAdditionalJsonFields(t *testing.T) {
	listJson := `{
		"v":1, "disclosure":"grace", "disclosure_version":2, "lists":"own",
		"future":{"disclosure":"required"},
		"devices":[{
			"sidecar":"s-peer", "name":"Peer", "whose":"member", "online":true, "future_badges":[],
			"entries":[
				{"kind":"socket", "address":"192.0.2.20:5432", "desc":"Peer's listener", "future_flags":{}},
				{"kind":"socket", "address":"192.0.2.20:5433", "Hidden":true}
			]
		}]
	}`
	list, err := parseNetworkMenuListenersJson(listJson)
	if err != nil {
		t.Fatal(err)
	}
	state, groups, overflowCount, askSidecarIds := networkMenuListenersFrom(list, 50)
	if state != NetworkMenuListenersShown || len(groups) != 1 || groups[0].Entries.Len() != 1 || overflowCount != 0 {
		t.Fatalf("additional fields changed the supported list: state %q, groups %d, overflow %d",
			state, len(groups), overflowCount)
	}
	connect.AssertEqual(t, groups[0].Entries.Get(0).ListenerDescription, "Peer's listener")
	connect.AssertEqual(t, askSidecarIds, []string{"s-peer"})
	duplicateVisibility := strings.Replace(listJson, `"Hidden":true`, `"Hidden":true,"hidden":false`, 1)
	if _, err := parseNetworkMenuListenersJson(duplicateVisibility); err == nil {
		t.Fatal("the parser accepted conflicting visibility keys")
	}
}

// A list this build can't read leaves the section failed, not empty.
func TestNetworkMenuListenersUnreadableListFails(t *testing.T) {
	this := NewId()
	server := &testingNetworkMenuServer{}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	source := newTestingNetworkMenuListeners(`{"v":2,"devices":[]}`)
	menu := newTestingNetworkMenu(t, api, source)

	menu.vc.MenuOpened()
	menu.asked(t)
	connect.AssertEqual(t, menu.vc.GetSnapshot().ListenersState, NetworkMenuListenersFailed)
}

// With no programs section the snapshot says so, and carries no programs.
func TestNetworkMenuProgramsUnavailableWithoutASection(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)
	unavailable := func(snapshot *NetworkMenuSnapshot) {
		t.Helper()
		if snapshot.ProgramsState != NetworkMenuProgramsUnavailable || snapshot.Programs == nil ||
			snapshot.Programs.Len() != 0 || snapshot.ProgramOverflowCount != 0 {
			t.Fatalf("a menu without a programs section showed programs: %+v", snapshot)
		}
	}
	unavailable(menu.vc.GetSnapshot())
	menu.vc.MenuOpened()
	menu.read(t)
	unavailable(menu.vc.GetSnapshot())
}
