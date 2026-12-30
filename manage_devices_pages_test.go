//go:build !ios_extension && !sidecar_page

package sdk

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The controller on its own, with the stand-in server and a delay of the
// search that the test ends.
type testingManageDevicesPages struct {
	t        *testing.T
	server   *testingManageDevicesServer
	vc       *ManageDevicesViewController
	listener *testingManageDevicesListener
	// one for each search that waits
	searchTimers chan chan time.Time
}

func newTestingManageDevicesPages(t *testing.T, server *testingManageDevicesServer, thisClientId *Id, change func(settings *manageDevicesPageSettings)) *testingManageDevicesPages {
	api := newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt)
	server.install(t, api)
	self := &testingManageDevicesPages{
		t:            t,
		server:       server,
		listener:     newTestingManageDevicesListener(),
		searchTimers: make(chan chan time.Time, 16),
	}
	settings := defaultManageDevicesSettings()
	settings.pages.searchAfter = func(time.Duration) <-chan time.Time {
		timer := make(chan time.Time, 1)
		self.searchTimers <- timer
		return timer
	}
	if change != nil {
		change(settings.pages)
	}
	if thisClientId != nil {
		device := &testingManageDevicesDevice{api: api, clientId: thisClientId, retries: make(chan struct{}, 8)}
		self.vc = newManageDevicesViewControllerWithDevice(t.Context(), device, settings)
	} else {
		self.vc = newManageDevicesViewControllerWithApi(t.Context(), api, settings)
	}
	t.Cleanup(self.vc.Close)
	self.vc.AddManageDevicesListener(self.listener)
	self.vc.Start()
	self.settled("the list never loaded")
	return self
}

// Waits until nothing is read or waited for.
func (self *testingManageDevicesPages) settled(message string) *ManageDevicesSnapshot {
	self.t.Helper()
	return self.listener.until(self.t, message, func(s *ManageDevicesSnapshot) bool {
		return !s.Loading && !s.LoadingMore && s.RemovingClientId == nil
	})
}

// Types a search and lets the typing rest.
func (self *testingManageDevicesPages) search(text string) *ManageDevicesSnapshot {
	self.t.Helper()
	self.vc.SetSearch(text)
	self.rest()
	return self.settled("the search never ended")
}

func (self *testingManageDevicesPages) rest() {
	self.t.Helper()
	select {
	case timer := <-self.searchTimers:
		timer <- time.Time{}
	case <-time.After(testingScaled(30 * time.Second)):
		self.t.Fatal("no search waits")
	}
}

func testingManagedClients(count int, connected func(i int) bool) []*NetworkClientInfo {
	clients := []*NetworkClientInfo{}
	for i := range count {
		clients = append(clients, testingManagedClient(NewId(), fmt.Sprintf("device %d", i), "17.0 iPad", int64(1_000_000-i), connected(i)))
	}
	return clients
}

// The ids that the page would show if it held every row: this device, then the
// connected ones, then the others, each the last seen first.
func testingManagedOrder(thisClientId *Id, clients ...*NetworkClientInfo) []Id {
	rows := []*managedDeviceRow{}
	list := NewNetworkClientInfoList()
	list.addAll(clients...)
	for _, row := range managedDeviceRowsOf(list, ManagedDeviceKindDevice, thisClientId) {
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a *managedDeviceRow, b *managedDeviceRow) int {
		switch {
		case a.ThisDevice || !b.ThisDevice && managedDeviceRowBefore(a, b):
			return -1
		default:
			return 1
		}
	})
	clientIds := []Id{}
	for _, row := range rows {
		clientIds = append(clientIds, *row.ClientId)
	}
	return clientIds
}

// 5,000 devices: the page counts them all, holds a window of them, and the
// window goes to the list's end and back without missing one. No answer is
// longer than a page. This device is first all the way, and the proxies stand
// in their places. Before, a network of this size got no list.
func TestManageDevicesPagesFiveThousandDevices(t *testing.T) {
	devices := testingManagedClients(5000, func(i int) bool { return i%40 == 0 })
	this := devices[4321].ClientId
	proxies := []*NetworkClientInfo{
		testingManagedClient(NewId(), "proxy on", "", 999_000, true),
		testingManagedClient(NewId(), "proxy off", "", 997_500, false),
		testingManagedClient(NewId(), "proxy last", "", 5, false),
	}
	server := &testingManageDevicesServer{devices: slices.Clone(devices), proxies: proxies}
	pages := newTestingManageDevicesPages(t, server, this, func(settings *manageDevicesPageSettings) { settings.WindowPageCount = 3 })
	want := testingManagedOrder(this, append(slices.Clone(devices), proxies...)...)

	first := pages.vc.GetSnapshot()
	connect.AssertEqual(t, first.TotalCount, 5003)
	connect.AssertEqual(t, first.ConnectedCount, 126)
	connect.AssertEqual(t, first.MatchCount, 5003)
	connect.AssertEqual(t, first.ShowsSearch, true)
	connect.AssertEqual(t, first.HasBefore, false)
	connect.AssertEqual(t, first.EmptyId, ManageDevicesEmptyNone)

	// each window is one piece of the whole order, after this device
	place := func(snapshot *ManageDevicesSnapshot) (start int, end int) {
		t.Helper()
		got := testingManagedClientIds(snapshot.Devices)
		if got[0] != *this || 3*networkClientsPageLimit+len(proxies)+1 < len(got) {
			t.Fatalf("a window of %d rows, this device first: %t", len(got), got[0] == *this)
		}
		start = slices.Index(want, got[1])
		end = start + len(got) - 1
		if start < 1 || len(want) < end || !slices.Equal(want[start:end], got[1:]) {
			t.Fatalf("the window from %d isn't in the list's order", start)
		}
		connect.AssertEqual(t, snapshot.HasBefore, start != 1)
		connect.AssertEqual(t, snapshot.HasMore, end != len(want))
		return start, end
	}
	snapshot := first
	_, end := place(snapshot)
	for snapshot.HasMore {
		pages.vc.LoadMore()
		snapshot = pages.settled("the next rows never came")
		start, nextEnd := place(snapshot)
		if end < start || nextEnd <= end {
			t.Fatalf("rows %d to %d follow row %d", start, nextEnd, end)
		}
		end = nextEnd
	}
	start, _ := place(snapshot)
	for snapshot.HasBefore {
		pages.vc.LoadBefore()
		snapshot = pages.settled("the rows before never came")
		nextStart, nextEnd := place(snapshot)
		if start <= nextStart || nextEnd < start {
			t.Fatalf("rows %d to %d come before row %d", nextStart, nextEnd, start)
		}
		start = nextStart
	}
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices)[:50], testingManagedClientIds(first.Devices)[:50])
	server.change(func() {
		if networkClientsPageLimit < server.answerMaxCount {
			t.Errorf("an answer of %d devices", server.answerMaxCount)
		}
	})
	// at the front there is nothing before, and a call of it does nothing
	requestCount := len(server.sentQueries())
	pages.vc.LoadBefore()
	connect.AssertEqual(t, len(server.sentQueries()), requestCount)
}

// A refresh, and a removal, leave the window where it is.
func TestManageDevicesRefreshKeepsTheWindow(t *testing.T) {
	devices := testingManagedClients(1000, func(int) bool { return false })
	server := &testingManageDevicesServer{devices: slices.Clone(devices)}
	pages := newTestingManageDevicesPages(t, server, nil, func(settings *manageDevicesPageSettings) { settings.WindowPageCount = 2 })
	for range 4 {
		pages.vc.LoadMore()
		pages.settled("the next rows never came")
	}
	scrolled := pages.vc.GetSnapshot()
	connect.AssertEqual(t, *scrolled.Devices.Get(0).ClientId, *devices[300].ClientId)
	pages.vc.Refresh()
	refreshed := pages.settled("the refresh never ended")
	connect.AssertEqual(t, testingManagedClientIds(refreshed.Devices), testingManagedClientIds(scrolled.Devices))
	connect.AssertEqual(t, refreshed.TotalCount, 1000)

	pages.vc.RemoveDevice(devices[350].ClientId)
	// the removal's own snapshot, and then the end of the refresh that it starts: left unread, that end would stand for the
	// next refresh's below
	pages.listener.until(t, "the removal never ended", func(s *ManageDevicesSnapshot) bool { return s.TotalCount == 999 && !s.Loading })
	removed := pages.settled("the list never reloaded")
	connect.AssertEqual(t, *removed.Devices.Get(0).ClientId, *devices[300].ClientId)
	connect.AssertEqual(t, slices.Contains(testingManagedClientIds(removed.Devices), *devices[350].ClientId), false)
	connect.AssertEqual(t, removed.HasBefore, true)

	// the list ends before the window: it starts from its front
	server.change(func() { server.devices = server.devices[:30] })
	pages.vc.Refresh()
	short := pages.settled("the refresh never ended")
	connect.AssertEqual(t, testingManagedClientIds(short.Devices), testingManagedOrder(nil, devices[:30]...))
	connect.AssertEqual(t, short.HasBefore || short.HasMore, false)
	connect.AssertEqual(t, short.TotalCount, 30)
}

// The typing is asked for once it rests, with its last text alone; the proxies
// and this device are searched by the same rule.
func TestManageDevicesSearch(t *testing.T) {
	this, kitchen, spec, proxy := NewId(), NewId(), NewId(), NewId()
	described := testingManagedClient(NewId(), "Tablet", "", 40, false)
	described.DeviceDescription = "kitchen wall"
	server := &testingManageDevicesServer{
		devices: []*NetworkClientInfo{
			testingManagedClient(this, "Office 100%", "", 10, false),
			testingManagedClient(kitchen, "Kitchen", "", 20, true),
			described,
			testingManagedClient(spec, "Phone", "16.1 Pixel 8", 30, false),
		},
		proxies: []*NetworkClientInfo{testingManagedClient(proxy, "kitchen proxy", "", 25, false)},
	}
	pages := newTestingManageDevicesPages(t, server, this, nil)
	connect.AssertEqual(t, pages.vc.GetSnapshot().ShowsSearch, false)

	requestCount := len(server.sentQueries())
	for _, text := range []string{"k", "ki", " KITCHEN "} {
		pages.vc.SetSearch(text)
		connect.AssertEqual(t, pages.vc.GetSnapshot().Search, text)
		connect.AssertEqual(t, pages.vc.GetSnapshot().Loading, true)
	}
	connect.AssertEqual(t, len(server.sentQueries()), requestCount)
	for range 3 {
		pages.rest()
	}
	snapshot := pages.settled("the search never ended")
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices), []Id{*kitchen, *described.ClientId, *proxy})
	connect.AssertEqual(t, snapshot.MatchCount, 3)
	connect.AssertEqual(t, snapshot.TotalCount, 5)
	connect.AssertEqual(t, snapshot.ShowsSearch, true)
	searches := []string{}
	for _, query := range server.sentQueries()[requestCount:] {
		if query.Has("search") {
			searches = append(searches, query.Get("search"))
		}
	}
	connect.AssertEqual(t, searches, []string{"KITCHEN"})

	for _, c := range []struct {
		search  string
		want    []Id
		emptyId string
	}{
		{search: "100%", want: []Id{*this}},
		{search: "pixel", want: []Id{*spec}},
		{search: proxy.String(), want: []Id{*proxy}},
		{search: "nowhere", want: []Id{}, emptyId: ManageDevicesEmptyNoMatch},
	} {
		snapshot := pages.search(c.search)
		if got := testingManagedClientIds(snapshot.Devices); !slices.Equal(got, c.want) || snapshot.EmptyId != c.emptyId || snapshot.MatchCount != len(c.want) {
			t.Errorf("search %q: %v, empty %q, %d match", c.search, got, snapshot.EmptyId, snapshot.MatchCount)
		}
	}

	// the filter holds with the search, and alone
	pages.search("kitchen")
	pages.vc.SetFilter(ManageDevicesFilterConnected)
	snapshot = pages.settled("the filter never ended")
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices), []Id{*kitchen})
	snapshot = pages.search("")
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices), []Id{*kitchen})
	connect.AssertEqual(t, snapshot.FilterId, ManageDevicesFilterConnected)
	server.change(func() { server.devices[1].Connections = NewNetworkClientConnectionList() })
	pages.vc.Refresh()
	connect.AssertEqual(t, pages.settled("the refresh never ended").EmptyId, ManageDevicesEmptyNoneConnected)
	pages.vc.SetFilter("offline")
	pages.vc.SetFilter(ManageDevicesFilterAll)
	snapshot = pages.settled("the filter never ended")
	connect.AssertEqual(t, snapshot.Devices.Len(), 5)
	connect.AssertEqual(t, snapshot.ShowsSearch, false)
}

// The answer of an earlier search that comes after a later one's changes
// nothing.
func TestManageDevicesDropsALateAnswer(t *testing.T) {
	server := &testingManageDevicesServer{devices: testingManagedClients(30, func(int) bool { return false })}
	asked, answer, answered := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server.beforeAnswer = func(query url.Values) {
		if query.Get("search") == "device 1" {
			close(asked)
			<-answer
			defer close(answered)
		}
	}
	pages := newTestingManageDevicesPages(t, server, nil, nil)
	pages.vc.SetSearch("device 1")
	pages.rest()
	<-asked
	snapshot := pages.search("device 22")
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices), []Id{*server.devices[22].ClientId})
	close(answer)
	<-answered
	// one more read of the same list goes behind the late answer
	pages.vc.Refresh()
	snapshot = pages.settled("the refresh never ended")
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices), []Id{*server.devices[22].ClientId})
	connect.AssertEqual(t, snapshot.Search, "device 22")
}

// A removal in a searched list keeps the search, and the counts are less by one.
func TestManageDevicesRemovesInASearchedList(t *testing.T) {
	server := &testingManageDevicesServer{devices: testingManagedClients(200, func(i int) bool { return i < 5 })}
	removed := server.devices[3].ClientId
	pages := newTestingManageDevicesPages(t, server, nil, nil)
	snapshot := pages.search("DEVICE 3")
	// 3 and 30 to 39
	connect.AssertEqual(t, snapshot.MatchCount, 11)
	connect.AssertEqual(t, *snapshot.Devices.Get(0).ClientId, *removed)

	pages.vc.RemoveDevice(removed)
	snapshot = pages.listener.until(t, "the removal never ended", func(s *ManageDevicesSnapshot) bool {
		return s.RemovingClientId == nil && s.Devices.Len() == 10
	})
	connect.AssertEqual(t, []int{snapshot.MatchCount, snapshot.TotalCount, snapshot.ConnectedCount}, []int{10, 199, 4})
	snapshot = pages.settled("the list never reloaded")
	connect.AssertEqual(t, []int{snapshot.MatchCount, snapshot.TotalCount, snapshot.ConnectedCount}, []int{10, 199, 4})
	connect.AssertEqual(t, snapshot.Search, "DEVICE 3")
	connect.AssertEqual(t, server.removedClientIds(), []Id{*removed})
}

// Rows that could not be loaded leave the others, and are asked for again.
func TestManageDevicesLoadMoreFailsAndGoesOn(t *testing.T) {
	devices := testingManagedClients(150, func(int) bool { return false })
	server := &testingManageDevicesServer{devices: slices.Clone(devices)}
	pages := newTestingManageDevicesPages(t, server, nil, nil)
	server.change(func() { server.listStatus = http.StatusBadGateway })
	pages.vc.LoadMore()
	snapshot := pages.settled("the read never failed")
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorLoadMoreFailed)
	connect.AssertEqual(t, snapshot.Devices.Len(), 100)
	connect.AssertEqual(t, snapshot.HasMore, true)

	// a search that fails says so, and the text typed back is the list held
	snapshot = pages.search("device 149")
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorLoadFailed)
	connect.AssertEqual(t, snapshot.EmptyId, ManageDevicesEmptyNone)
	pages.vc.SetSearch("")
	snapshot = pages.settled("the text never came back")
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorNone)

	server.change(func() { server.listStatus = 0 })
	pages.vc.LoadMore()
	snapshot = pages.settled("the next rows never came")
	connect.AssertEqual(t, snapshot.ErrorId, ManageDevicesErrorNone)
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices), testingManagedOrder(nil, devices...))
}

// Devices that come online, go offline and sign in while the list is scrolled:
// no row is shown twice, and the ones that stay are all there on the way back.
func TestManageDevicesWindowUnderChanges(t *testing.T) {
	devices := testingManagedClients(600, func(i int) bool { return i < 10 })
	server := &testingManageDevicesServer{devices: slices.Clone(devices)}
	pages := newTestingManageDevicesPages(t, server, nil, func(settings *manageDevicesPageSettings) { settings.WindowPageCount = 2 })
	shown := map[Id]bool{}
	see := func(snapshot *ManageDevicesSnapshot) {
		t.Helper()
		clientIds := testingManagedClientIds(snapshot.Devices)
		inWindow := map[Id]bool{}
		for _, clientId := range clientIds {
			if inWindow[clientId] {
				t.Fatalf("%s is shown twice", &clientId)
			}
			inWindow[clientId] = true
			shown[clientId] = true
		}
	}
	for range 4 {
		pages.vc.LoadMore()
		see(pages.settled("the next rows never came"))
	}
	server.change(func() {
		// connected ones go offline, into the pages that the window left, and
		// one of the window comes online
		for i := range 8 {
			server.devices[i].Connections = NewNetworkClientConnectionList()
			server.devices[i].AuthTime = NewTimeUnixMilli(int64(1_000_000 - 250))
		}
		server.devices[420].Connections.Add(&NetworkClientConnection{ClientId: server.devices[420].ClientId, ConnectionId: NewId()})
	})
	clear(shown)
	snapshot := pages.vc.GetSnapshot()
	for snapshot.HasBefore {
		pages.vc.LoadBefore()
		snapshot = pages.settled("the rows before never came")
		see(snapshot)
	}
	for i, device := range devices[:300] {
		if !shown[*device.ClientId] {
			t.Errorf("device %d was not shown on the way back", i)
		}
	}
}

// A server that looks at few devices for each page: a search still finds the
// last one, and the rows still come.
func TestManageDevicesReadsOnThroughEmptyPages(t *testing.T) {
	devices := testingManagedClients(90, func(int) bool { return false })
	server := &testingManageDevicesServer{devices: slices.Clone(devices), scanLimit: 7}
	pages := newTestingManageDevicesPages(t, server, nil, nil)
	if count := pages.vc.GetSnapshot().Devices.Len(); count < 20 {
		t.Errorf("%d rows, fewer than a screen of them", count)
	}
	snapshot := pages.search("device 89")
	connect.AssertEqual(t, testingManagedClientIds(snapshot.Devices), []Id{*devices[89].ClientId})
	connect.AssertEqual(t, snapshot.HasMore, false)
}
