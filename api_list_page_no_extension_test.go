//go:build !ios_extension

// The tests of api_list_page_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_list_page_test.go
// builds there.
package sdk

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The points controller sums every page of the points.
func TestAccountPointsViewControllerSumsEveryPage(t *testing.T) {
	server := &testingListPageServer{points: testingListPagePoints(2*accountPointsPageLimit + 234)}
	api := newTestingListPageApi(t)
	server.install(t, api)

	vc := newAccountPointsViewController(t.Context(), api)
	defer vc.Close()
	listener := &testingAccountPointsListener{snapshots: make(chan AccountPointsSnapshot, 16)}
	vc.AddSnapshotListener(listener)
	vc.Refresh()

	list := &AccountPointsList{}
	list.addAll(server.points...)
	sums := AccountPointsSumsOf(list)
	timeout := time.After(10 * time.Second)
	for {
		select {
		case snapshot := <-listener.snapshots:
			if snapshot.LoadState != AccountPointsLoadLoaded || snapshot.Refreshing {
				continue
			}
			connect.AssertEqual(t, snapshot.Net, sums.Net)
			connect.AssertEqual(t, snapshot.Payout, sums.Payout)
			connect.AssertEqual(t, snapshot.LinkedAccount, sums.LinkedAccount)
			server.assertPaged(t, "/account/points", accountPointsPageLimit, 3)
			return
		case <-timeout:
			t.Fatal("the points never loaded")
		}
	}
}

// The devices page reaches every page of the network's devices in the server's order (manage_devices_pages.go), a page at a
// time, each device once.
func TestManageDevicesListsEveryPageOfDevices(t *testing.T) {
	devices := testingManagedClients(2*networkClientsPageLimit+50, func(i int) bool { return i%2 == 0 })
	server := &testingManageDevicesServer{devices: slices.Clone(devices)}
	// this device is on the last page
	this := testingManagedOrder(nil, devices...)[len(devices)-1]
	pages := newTestingManageDevicesPages(t, server, &this, nil)

	snapshot := pages.vc.GetSnapshot()
	for snapshot.HasMore {
		count := snapshot.Devices.Len()
		// this device is first before its own page is read
		connect.AssertEqual(t, *snapshot.Devices.Get(0).ClientId, this)
		connect.AssertEqual(t, snapshot.TotalCount, len(devices))
		pages.vc.LoadMore()
		snapshot = pages.settled("the next rows never came")
		if snapshot.Devices.Len() <= count {
			t.Fatalf("%d devices after %d", snapshot.Devices.Len(), count)
		}
	}
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorNone)
	connect.AssertEqual(t, snapshot.TotalCount, len(devices))
	// this device first
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices), testingManagedOrder(&this, devices...))
	connect.AssertEqual(t, snapshot.Devices.Get(0).ThisDevice, true)
	server.assertPaged(t, 3)
}

// The network menu counts the devices of every page, this one named with its status, and reads one page for it, and this
// device by itself.
func TestNetworkMenuReadsEveryPageOfDevices(t *testing.T) {
	devices := testingManagedClients(2*networkClientsPageLimit+50, func(i int) bool { return i%2 == 0 })
	server := &testingManageDevicesServer{devices: slices.Clone(devices)}
	this := testingManagedOrder(nil, devices...)[len(devices)-1]
	api := newTestingNetworkMenuApi(t, &this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)

	menu.vc.MenuOpened()
	menu.read(t)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ErrorId, NetworkMenuErrorNone)
	if snapshot.ThisDevice == nil {
		t.Fatal("no this device")
	}
	connect.AssertEqual(t, *snapshot.ThisDevice.ClientId, this)
	onlinePeerCount := 0
	for _, device := range devices {
		if *device.ClientId != this && device.Connections.Len() != 0 {
			onlinePeerCount += 1
		}
	}
	connect.AssertEqual(t, snapshot.OnlinePeerCount, onlinePeerCount)
	connect.AssertEqual(t, snapshot.Peers.Len()+snapshot.PeerOverflowCount, len(devices)-1)
	server.assertPaged(t, 1)
}

// Each of pageCount pages was read once, after the one before it, and none is longer than a page.
func (self *testingManageDevicesServer) assertPaged(t *testing.T, pageCount int) {
	t.Helper()
	cursors := map[string]bool{}
	for _, query := range self.sentQueries() {
		if !query.Has("order") {
			continue
		}
		connect.AssertEqual(t, query.Get("limit"), strconv.Itoa(networkClientsPageLimit))
		connect.AssertEqual(t, query.Get("cursor") == "", len(cursors) == 0)
		connect.AssertEqual(t, cursors[query.Get("cursor")], false)
		cursors[query.Get("cursor")] = true
	}
	connect.AssertEqual(t, len(cursors), pageCount)
	self.change(func() { connect.AssertEqual(t, self.answerMaxCount <= networkClientsPageLimit, true) })
}

// Points past the walk's byte cap leave the points controller too long: no
// figures, the last answer's dropped too, since they no longer count every
// point, and no payment's points. Refresh reads again, and loads once the
// points fit.
func TestAccountPointsViewControllerSaysThePointsAreTooLong(t *testing.T) {
	paid := NewId()
	points := testingListPagePoints(2*accountPointsPageLimit + 234)
	points[0].AccountPaymentId = paid
	server := &testingListPageServer{points: points}
	api := newTestingListPageApi(t)
	server.install(t, api)

	vc := newAccountPointsViewController(t.Context(), api)
	defer vc.Close()
	listener := &testingAccountPointsListener{snapshots: make(chan AccountPointsSnapshot, 16)}
	vc.AddSnapshotListener(listener)
	until := func(message string, done func(snapshot AccountPointsSnapshot) bool) AccountPointsSnapshot {
		t.Helper()
		timeout := time.After(10 * time.Second)
		for {
			select {
			case snapshot := <-listener.snapshots:
				if done(snapshot) {
					return snapshot
				}
			case <-timeout:
				t.Fatal(message)
			}
		}
	}
	loaded := func(snapshot AccountPointsSnapshot) bool {
		return snapshot.LoadState == AccountPointsLoadLoaded && !snapshot.Refreshing
	}

	vc.Refresh()
	snapshot := until("the points never loaded", loaded)
	list := &AccountPointsList{}
	list.addAll(points...)
	connect.AssertEqual(t, snapshot, testingAccountPointsSnapshot(AccountPointsLoadLoaded, false, *AccountPointsSumsOf(list)))
	connect.AssertEqual(t, vc.GetPaymentPoints(paid).Net, NanoPointsToPoints(points[0].PointValue))

	// one more point passes a cap of the points read
	api.listPageSettings.RetainedByteMaxCount = server.answerByteCount("/account/points")
	func() {
		server.stateLock.Lock()
		defer server.stateLock.Unlock()
		server.points = append(append([]*AccountPoint{}, points...), testingListPagePoints(1)...)
	}()
	vc.Refresh()
	snapshot = until("the points were never too long", func(snapshot AccountPointsSnapshot) bool {
		return !snapshot.Refreshing
	})
	connect.AssertEqual(t, snapshot, testingAccountPointsSnapshot(AccountPointsLoadTooLong, false, AccountPointsSums{}))
	connect.AssertEqual(t, *vc.GetPaymentPoints(paid), AccountPointsSums{})

	// Refresh reads again: loading, then loaded once the points fit
	api.listPageSettings.RetainedByteMaxCount = 0
	vc.Refresh()
	connect.AssertEqual(t, vc.GetSnapshot().LoadState, AccountPointsLoadLoading)
	snapshot = until("the points never loaded again", loaded)
	connect.AssertEqual(t, snapshot.Net, AccountPointsSumsOf(list).Net+NanoPointsToPoints(server.points[len(server.points)-1].PointValue))
}

// The server answers a network with more clients than an app can list its newest
// devices alone: the manage devices list holds them and says so, until a load
// answers the whole list.
func TestManageDevicesSaysTheDevicesAreTheNewestOnly(t *testing.T) {
	server := &testingListPageServer{
		devices:           testingListPageDevices(networkClientsPageLimit + 50),
		newestDevicesOnly: true,
	}
	api := newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt)
	server.install(t, api)
	device := &testingManageDevicesDevice{api: api, clientId: server.devices[0].ClientId, retries: make(chan struct{}, 8)}
	vc := newManageDevicesViewControllerWithDevice(t.Context(), device, defaultManageDevicesSettings())
	defer vc.Close()
	listener := newTestingManageDevicesListener()
	defer vc.AddManageDevicesListener(listener).Close()
	connect.AssertEqual(t, vc.GetSnapshot().NewestDevicesOnly, false)

	vc.Start()
	snapshot := listener.until(t, "the list never loaded", func(s *ManageDevicesSnapshot) bool { return s.Loaded && !s.Loading })
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorNone)
	connect.AssertEqual(t, snapshot.NewestDevicesOnly, true)
	connect.AssertEqual(t, snapshot.Devices.Len(), networkClientsPageLimit)

	func() {
		server.stateLock.Lock()
		defer server.stateLock.Unlock()
		server.newestDevicesOnly = false
	}()
	vc.Refresh()
	// the list is read in pages, the next one as the screen reaches its end
	listener.until(t, "the whole list never started", func(s *ManageDevicesSnapshot) bool {
		return !s.Loading && !s.NewestDevicesOnly && s.HasMore
	})
	vc.LoadMore()
	snapshot = listener.until(t, "the whole list never loaded", func(s *ManageDevicesSnapshot) bool {
		return !s.Loading && !s.LoadingMore && s.Devices.Len() == len(server.devices)
	})
	connect.AssertEqual(t, snapshot.NewestDevicesOnly, false)
}

// The device a screen runs on is always in its list: when the network's newest
// devices lack it, it is read by its id. A device the network doesn't have adds
// nothing, and one the list holds is not read again.
func TestTheNewestDevicesAloneHoldThisDevice(t *testing.T) {
	devices := testingListPageDevices(networkClientsPageLimit + 50)
	for _, test := range []struct {
		this      *Id
		listed    bool
		listCount int
		readCount int
	}{
		{this: devices[len(devices)-1].ClientId, listed: true, listCount: networkClientsPageLimit + 1, readCount: 2},
		{this: devices[0].ClientId, listed: true, listCount: networkClientsPageLimit, readCount: 1},
		{this: NewId(), listed: false, listCount: networkClientsPageLimit, readCount: 2},
	} {
		readCount := func(server *testingListPageServer) (count int) {
			paths, _ := server.requests()
			for _, path := range paths {
				if path == "/network/clients" {
					count += 1
				}
			}
			return
		}

		server := &testingListPageServer{devices: devices, newestDevicesOnly: true}
		api := newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt)
		server.install(t, api)
		device := &testingManageDevicesDevice{api: api, clientId: test.this, retries: make(chan struct{}, 8)}
		vc := newManageDevicesViewControllerWithDevice(t.Context(), device, defaultManageDevicesSettings())
		defer vc.Close()
		listener := newTestingManageDevicesListener()
		defer vc.AddManageDevicesListener(listener).Close()
		vc.Start()
		snapshot := listener.until(t, "the list never loaded", func(s *ManageDevicesSnapshot) bool { return s.Loaded && !s.Loading })
		connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorNone)
		connect.AssertEqual(t, snapshot.NewestDevicesOnly, true)
		connect.AssertEqual(t, snapshot.Devices.Len(), test.listCount)
		connect.AssertEqual(t, snapshot.Devices.Get(0).ThisDevice, test.listed)
		connect.AssertEqual(t, readCount(server), test.readCount)

		server = &testingListPageServer{devices: devices, newestDevicesOnly: true}
		api = newTestingNetworkMenuApi(t, test.this, testingNetworkMenuNetworkJwt)
		server.install(t, api)
		menu := newTestingNetworkMenu(t, api, nil)
		menu.vc.MenuOpened()
		menu.read(t)
		connect.AssertEqual(t, menu.vc.GetSnapshot().ThisDevice != nil, test.listed)
		connect.AssertEqual(t, readCount(server), test.readCount)
	}
}

// The devices page and the network menu read a page of a list that is past the
// walk's byte cap, whatever the network's size: neither is refused.
func TestDevicesPageAndMenuHaveNoByteCap(t *testing.T) {
	devices := testingListPageDevices(2*networkClientsPageLimit + 50)
	this := devices[len(devices)-1].ClientId
	server := &testingManageDevicesServer{devices: devices}
	for i, device := range devices {
		device.AuthTime = NewTimeUnixMilli(int64(1_000_000 - i))
		if device.Connections == nil {
			device.Connections = NewNetworkClientConnectionList()
		}
	}
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	api.listPageSettings.RetainedByteMaxCount = 1
	vc := newManageDevicesViewControllerWithDevice(
		t.Context(),
		&testingManageDevicesDevice{api: api, clientId: this, retries: make(chan struct{}, 8)},
		defaultManageDevicesSettings(),
	)
	defer vc.Close()
	listener := newTestingManageDevicesListener()
	defer vc.AddManageDevicesListener(listener).Close()
	vc.Start()
	snapshot := listener.until(t, "the list never loaded", func(s *ManageDevicesSnapshot) bool { return !s.Loading })
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorNone)
	connect.AssertEqual(t, *snapshot.Devices.Get(0).ClientId, *this)
	connect.AssertEqual(t, snapshot.TotalCount, len(devices))

	menu := newTestingNetworkMenu(t, api, nil)
	menu.vc.MenuOpened()
	menu.read(t)
	menuSnapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, menuSnapshot.ErrorId, NetworkMenuErrorNone)
	connect.AssertEqual(t, *menuSnapshot.ThisDevice.ClientId, *this)
	connect.AssertEqual(t, menuSnapshot.Peers.Len()+menuSnapshot.PeerOverflowCount, len(devices)-1)
	online := 0
	for _, device := range devices[:len(devices)-1] {
		if 0 < device.Connections.Len() {
			online += 1
		}
	}
	connect.AssertEqual(t, menuSnapshot.OnlinePeerCount, online)
}

// testingListPagePoints (api_list_page_test.go) names the events of its points
// by value, so that it builds in the iOS network extension's binding
// (ios_extension), which leaves out the AccountPointEvent constants. Each
// value is its constant's: a changed constant fails here instead of leaving
// the fixture's points on an event the server no longer records.
func TestListPagePointsEventsAreTheAccountPointEvents(t *testing.T) {
	want := []string{AccountPointEventPayout, AccountPointEventPayoutLinkedAccount, AccountPointEventPayoutMultiplier, AccountPointEventPayoutReliability}
	events := []string{}
	for _, point := range testingListPagePoints(len(want)) {
		events = append(events, point.Event)
	}
	if !slices.Equal(events, want) {
		t.Fatalf("testingListPagePoints events %q, want the AccountPointEvent constants %q", events, want)
	}
}
