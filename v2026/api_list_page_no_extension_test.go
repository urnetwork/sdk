//go:build !ios_extension

// The tests of api_list_page_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_list_page_test.go
// builds there.
package sdk

import (
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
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

// The manage devices list holds every page of the network's devices.
func TestManageDevicesListsEveryPageOfDevices(t *testing.T) {
	server := &testingListPageServer{devices: testingListPageDevices(2*networkClientsPageLimit + 50)}
	api := newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt)
	server.install(t, api)
	this := server.devices[len(server.devices)-1].ClientId
	device := &testingManageDevicesDevice{api: api, clientId: this, retries: make(chan struct{}, 8)}
	vc := newManageDevicesViewControllerWithDevice(t.Context(), device, defaultManageDevicesSettings())
	defer vc.Close()
	listener := newTestingManageDevicesListener()
	defer vc.AddManageDevicesListener(listener).Close()

	vc.Start()
	snapshot := listener.until(t, "the list never loaded", func(s *ManageDevicesSnapshot) bool { return s.Loaded })
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorNone)
	connect.AssertEqual(t, snapshot.Devices.Len(), len(server.devices))
	// this device, from the last page, first
	connect.AssertEqual(t, *snapshot.Devices.Get(0).ClientId, *this)
	connect.AssertEqual(t, snapshot.Devices.Get(0).ThisDevice, true)
	server.assertPaged(t, "/network/clients", networkClientsPageLimit, 3)
}

// The network menu reads every page of the devices: this device from the last
// page, and every online peer counted.
func TestNetworkMenuReadsEveryPageOfDevices(t *testing.T) {
	devices := testingListPageDevices(2*networkClientsPageLimit + 50)
	server := &testingListPageServer{devices: devices}
	this := devices[len(devices)-1].ClientId
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)

	menu.vc.MenuOpened()
	menu.read(t)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ErrorId, NetworkMenuErrorNone)
	if snapshot.ThisDevice == nil {
		t.Fatal("no this device")
	}
	connect.AssertEqual(t, *snapshot.ThisDevice.ClientId, *this)
	onlinePeerCount := 0
	for _, device := range devices[:len(devices)-1] {
		if device.Connections.Len() != 0 {
			onlinePeerCount += 1
		}
	}
	connect.AssertEqual(t, snapshot.OnlinePeerCount, onlinePeerCount)
	connect.AssertEqual(t, snapshot.Peers.Len()+snapshot.PeerOverflowCount, len(devices)-1)
	server.assertPaged(t, "/network/clients", networkClientsPageLimit, 3)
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
	snapshot = listener.until(t, "the whole list never loaded", func(s *ManageDevicesSnapshot) bool {
		return !s.Loading && s.Devices.Len() == len(server.devices)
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

// A list longer than the sdk keeps is now a failed load, which every screen has
// words and a retry for.
func TestManageDevicesTooLongIsAFailedLoad(t *testing.T) {
	server := &testingListPageServer{devices: testingListPageDevices(2*networkClientsPageLimit + 50)}
	api := newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt)
	server.install(t, api)
	// less than the first page
	api.listPageSettings.RetainedByteMaxCount = 1
	this := server.devices[len(server.devices)-1].ClientId
	device := &testingManageDevicesDevice{api: api, clientId: this, retries: make(chan struct{}, 8)}
	vc := newManageDevicesViewControllerWithDevice(t.Context(), device, defaultManageDevicesSettings())
	defer vc.Close()
	listener := newTestingManageDevicesListener()
	defer vc.AddManageDevicesListener(listener).Close()

	vc.Start()
	snapshot := listener.until(t, "the load never failed", func(s *ManageDevicesSnapshot) bool { return !s.Loading && s.ErrorId != "" })
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorLoadFailed)
	connect.AssertEqual(t, snapshot.Loaded, false)
	connect.AssertEqual(t, snapshot.Devices.Len(), 0)
	paths, _ := server.requests()
	connect.AssertEqual(t, paths, []string{"/network/clients"})
}

// Devices past the walk's byte cap are a failed read in the network menu too,
// which shows no device.
func TestNetworkMenuTooLongIsAFailedRead(t *testing.T) {
	devices := testingListPageDevices(2*networkClientsPageLimit + 50)
	server := &testingListPageServer{devices: devices}
	this := devices[len(devices)-1].ClientId
	api := newTestingNetworkMenuApi(t, this, testingNetworkMenuNetworkJwt)
	server.install(t, api)
	// less than the first page
	api.listPageSettings.RetainedByteMaxCount = 1
	menu := newTestingNetworkMenu(t, api, nil)

	menu.vc.MenuOpened()
	menu.read(t)
	snapshot := menu.vc.GetSnapshot()
	connect.AssertEqual(t, snapshot.ErrorId, NetworkMenuErrorLoadFailed)
	connect.AssertEqual(t, snapshot.Loaded, false)
	connect.AssertEqual(t, snapshot.ThisDevice == nil, true)
	connect.AssertEqual(t, snapshot.Peers.Len(), 0)
	paths, _ := server.requests()
	connect.AssertEqual(t, paths, []string{"/network/clients"})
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
