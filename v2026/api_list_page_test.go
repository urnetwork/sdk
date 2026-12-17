//go:build !ios_extension

package sdk

// api_list_page_test.go -- the lists the sdk reads a page at a time
// (api_list_page.go). Before, every read of GET /network/clients and GET
// /account/points asked for the whole list in one answer, which grows with the
// network without bound, and which the iOS network extension reads under a
// 2 MiB cap while the VPN tunnel is up. A stand-in for the server pages as the
// server does and records every request; as a server before pages, it answers
// the whole list and reads no query.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// the server's largest pages (server model/list_page.go)
const (
	testingListPageNetworkClientsMaxLimit = 500
	testingListPageAccountPointsMaxLimit  = 1000
)

// testingListPageServer answers GET /network/clients, GET /network/proxies and
// GET /account/points, and records each request's path and query.
type testingListPageServer struct {
	stateLock sync.Mutex
	// in the server's order
	devices []*NetworkClientInfo
	points  []*AccountPoint
	// answers as a server before pages: every list whole, no query read
	beforePages bool
	// when set, every page names it as its next cursor
	stuckCursor string
	paths       []string
	queries     []url.Values
	// the most rows an answer of each path held
	pathAnswerMaxRowCounts map[string]int
}

func (self *testingListPageServer) install(t *testing.T, api *Api) {
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, _ string) ([]byte, error) {
		parsedUrl, err := url.Parse(requestUrl)
		if err != nil {
			t.Errorf("get %s: %v", requestUrl, err)
			return nil, err
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		query := parsedUrl.Query()
		self.paths = append(self.paths, parsedUrl.Path)
		self.queries = append(self.queries, query)
		if self.pathAnswerMaxRowCounts == nil {
			self.pathAnswerMaxRowCounts = map[string]int{}
		}

		switch parsedUrl.Path {
		case "/network/clients":
			devices := self.devices
			nextCursor := ""
			if !self.beforePages {
				if clientId := query.Get("client_id"); clientId != "" {
					devices = []*NetworkClientInfo{}
					for _, device := range self.devices {
						if device.ClientId.String() == clientId {
							devices = append(devices, device)
						}
					}
				} else if query.Has("limit") || query.Has("cursor") {
					devices, nextCursor, err = testingListPage(self.devices, query, testingListPageNetworkClientsMaxLimit)
					if err != nil {
						return nil, err
					}
				}
			}
			self.pathAnswerMaxRowCounts[parsedUrl.Path] = max(self.pathAnswerMaxRowCounts[parsedUrl.Path], len(devices))
			list := NewNetworkClientInfoList()
			list.addAll(devices...)
			answer := map[string]any{"clients": list}
			if nextCursor = self.nextCursor(nextCursor); nextCursor != "" {
				answer["next_cursor"] = nextCursor
			}
			return json.Marshal(answer)
		case "/network/proxies":
			return json.Marshal(&NetworkClientsResult{Clients: NewNetworkClientInfoList()})
		case "/account/points":
			points := self.points
			nextCursor := ""
			if !self.beforePages && (query.Has("limit") || query.Has("cursor")) {
				points, nextCursor, err = testingListPage(self.points, query, testingListPageAccountPointsMaxLimit)
				if err != nil {
					return nil, err
				}
			}
			self.pathAnswerMaxRowCounts[parsedUrl.Path] = max(self.pathAnswerMaxRowCounts[parsedUrl.Path], len(points))
			list := &AccountPointsList{}
			list.addAll(points...)
			answer := map[string]any{"network_points": list}
			if self.beforePages || !query.Has("limit") && !query.Has("cursor") {
				// the whole list carries the deprecated alias
				answer["account_points"] = list
			}
			if nextCursor = self.nextCursor(nextCursor); nextCursor != "" {
				answer["next_cursor"] = nextCursor
			}
			return json.Marshal(answer)
		default:
			t.Errorf("unexpected get %s", requestUrl)
			return nil, errors.New("unexpected get")
		}
	})
}

// The next cursor a page names: the stuck cursor when one is set.
func (self *testingListPageServer) nextCursor(nextCursor string) string {
	if self.stuckCursor != "" {
		return self.stuckCursor
	}
	return nextCursor
}

// A page of `rows` as the server reads one: `limit` rows (100 when none, at
// most `maxLimit`) after the row the cursor names. The cursor is the index of
// the page's first row; "" on the last page.
func testingListPage[T any](rows []T, query url.Values, maxLimit int) ([]T, string, error) {
	limit := 100
	if query.Get("limit") != "" {
		var err error
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || maxLimit < limit {
			return nil, "", &connect.HttpStatusError{StatusCode: 400, Status: "Bad Request"}
		}
	}
	start := 0
	if cursor := query.Get("cursor"); cursor != "" {
		var err error
		start, err = strconv.Atoi(strings.TrimPrefix(cursor, "row-"))
		if err != nil || start < 0 || len(rows) < start {
			return nil, "", &connect.HttpStatusError{StatusCode: 400, Status: "Bad Request"}
		}
	}
	end := min(start+limit, len(rows))
	nextCursor := ""
	if end < len(rows) {
		nextCursor = fmt.Sprintf("row-%d", end)
	}
	return rows[start:end], nextCursor, nil
}

// Each request's path and query, in order.
func (self *testingListPageServer) requests() ([]string, []url.Values) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.paths...), append([]url.Values{}, self.queries...)
}

func (self *testingListPageServer) answerMaxRowCount(path string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pathAnswerMaxRowCounts[path]
}

// Requires every request for `path` to ask for a page of `limit`, the first
// with no cursor and each next with the cursor of the page before.
func (self *testingListPageServer) assertPaged(t *testing.T, path string, limit int, pageCount int) {
	t.Helper()
	paths, queries := self.requests()
	cursor := ""
	count := 0
	for i, requestPath := range paths {
		if requestPath != path {
			continue
		}
		query := queries[i]
		connect.AssertEqual(t, query.Get("limit"), strconv.Itoa(limit))
		connect.AssertEqual(t, query.Get("cursor"), cursor)
		count += 1
		cursor = fmt.Sprintf("row-%d", count*limit)
	}
	connect.AssertEqual(t, count, pageCount)
	connect.AssertEqual(t, self.answerMaxRowCount(path) <= limit, true)
}

func newTestingListPageApi(t *testing.T) *Api {
	t.Helper()
	api := newApi(t.Context(), nil, "https://list-page.example")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			t.Errorf("close list page API: %v", err)
		}
	})
	api.SetByJwt(testingManageDevicesNetworkJwt)
	return api
}

func testingListPageDevices(count int) []*NetworkClientInfo {
	devices := []*NetworkClientInfo{}
	for i := range count {
		devices = append(devices, testingManagedClient(NewId(), fmt.Sprintf("device %d", i), "synthetic spec", int64(1_000+i), i%2 == 0))
	}
	return devices
}

func testingListPagePoints(count int) []*AccountPoint {
	events := []string{AccountPointEventPayout, AccountPointEventPayoutLinkedAccount, AccountPointEventPayoutMultiplier, AccountPointEventPayoutReliability}
	points := []*AccountPoint{}
	for i := range count {
		points = append(points, &AccountPoint{AccountPointId: NewId(), Event: events[i%len(events)], PointValue: int64(1_000_000 * (1 + i%7))})
	}
	return points
}

func testingListPageClientIds(result *NetworkClientsResult) []Id {
	clientIds := []Id{}
	for _, client := range result.Clients.getAll() {
		clientIds = append(clientIds, *client.ClientId)
	}
	return clientIds
}

func testingListPageDeviceIds(devices []*NetworkClientInfo) []Id {
	clientIds := []Id{}
	for _, device := range devices {
		clientIds = append(clientIds, *device.ClientId)
	}
	return clientIds
}

func testingListPagePointIds(points []*AccountPoint) []Id {
	accountPointIds := []Id{}
	for _, point := range points {
		accountPointIds = append(accountPointIds, *point.AccountPointId)
	}
	return accountPointIds
}

// GetNetworkClients reads the devices a page at a time, each answer at most a
// page, and hands its callback every device once, in the server's order.
func TestGetNetworkClientsReadsEveryDeviceAPageAtATime(t *testing.T) {
	server := &testingListPageServer{devices: testingListPageDevices(2*networkClientsPageLimit + 50)}
	api := newTestingListPageApi(t)
	server.install(t, api)

	var result *NetworkClientsResult
	err := awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) {
		api.GetNetworkClients(connect.NewApiCallback(func(r *NetworkClientsResult, err error) {
			result = r
			cb.Result(r, err)
		}))
	})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, testingListPageClientIds(result), testingListPageDeviceIds(server.devices))
	server.assertPaged(t, "/network/clients", networkClientsPageLimit, 3)
}

// GetAccountPoints reads the points a page at a time, each answer at most a
// page, and hands its callback every point once.
func TestGetAccountPointsReadsEveryPointAPageAtATime(t *testing.T) {
	server := &testingListPageServer{points: testingListPagePoints(2*accountPointsPageLimit + 234)}
	api := newTestingListPageApi(t)
	server.install(t, api)

	var result *AccountPointsResult
	err := awaitApiCall(func(cb connect.ApiCallback[*AccountPointsResult]) {
		api.GetAccountPoints(connect.NewApiCallback(func(r *AccountPointsResult, err error) {
			result = r
			cb.Result(r, err)
		}))
	})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, testingListPagePointIds(result.AccountPoints.getAll()), testingListPagePointIds(server.points))
	server.assertPaged(t, "/account/points", accountPointsPageLimit, 3)
}

// A server before pages answers the first page's request with the whole list
// and no next cursor: the read ends there with every row.
func TestListPagesReadTheWholeListFromAServerBeforePages(t *testing.T) {
	server := &testingListPageServer{
		devices:     testingListPageDevices(networkClientsPageLimit + 1),
		points:      testingListPagePoints(accountPointsPageLimit + 1),
		beforePages: true,
	}
	api := newTestingListPageApi(t)
	server.install(t, api)

	var clientsResult *NetworkClientsResult
	err := awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) {
		api.GetNetworkClients(connect.NewApiCallback(func(r *NetworkClientsResult, err error) {
			clientsResult = r
			cb.Result(r, err)
		}))
	})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, testingListPageClientIds(clientsResult), testingListPageDeviceIds(server.devices))

	var pointsResult *AccountPointsResult
	err = awaitApiCall(func(cb connect.ApiCallback[*AccountPointsResult]) {
		api.GetAccountPoints(connect.NewApiCallback(func(r *AccountPointsResult, err error) {
			pointsResult = r
			cb.Result(r, err)
		}))
	})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, testingListPagePointIds(pointsResult.AccountPoints.getAll()), testingListPagePointIds(server.points))

	paths, _ := server.requests()
	connect.AssertEqual(t, paths, []string{"/network/clients", "/account/points"})
}

// A walk whose next cursor repeats ends with an error rather than read
// forever.
func TestListPageWalkThatDoesNotEndFails(t *testing.T) {
	server := &testingListPageServer{
		devices:     testingListPageDevices(networkClientsPageLimit + 1),
		stuckCursor: "row-1",
	}
	api := newTestingListPageApi(t)
	server.install(t, api)

	err := awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) { api.GetNetworkClients(cb) })
	connect.AssertEqual(t, errors.Is(err, errListPageWalkDoesNotEnd), true)
	paths, _ := server.requests()
	connect.AssertEqual(t, len(paths), 2)
}

// GetNetworkClient reads one device alone, by its client id, however many
// devices the network has; a client the network has no device for reads none.
// From a server before the lookup, which answers the whole list, it keeps the
// one device.
func TestGetNetworkClientReadsOneDevice(t *testing.T) {
	for _, beforePages := range []bool{false, true} {
		server := &testingListPageServer{
			devices:     testingListPageDevices(2*networkClientsPageLimit + 50),
			beforePages: beforePages,
		}
		api := newTestingListPageApi(t)
		server.install(t, api)

		device := server.devices[137]
		var result *NetworkClientsResult
		err := awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) {
			api.GetNetworkClient(device.ClientId, connect.NewApiCallback(func(r *NetworkClientsResult, err error) {
				result = r
				cb.Result(r, err)
			}))
		})
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, testingListPageClientIds(result), []Id{*device.ClientId})
		connect.AssertEqual(t, result.Clients.Get(0).DeviceName, device.DeviceName)

		err = awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) {
			api.GetNetworkClient(NewId(), connect.NewApiCallback(func(r *NetworkClientsResult, err error) {
				result = r
				cb.Result(r, err)
			}))
		})
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, result.Clients.Len(), 0)

		_, queries := server.requests()
		connect.AssertEqual(t, len(queries), 2)
		for _, query := range queries {
			connect.AssertEqual(t, query.Has("limit"), false)
			connect.AssertEqual(t, query.Has("client_id"), true)
		}
		if !beforePages {
			connect.AssertEqual(t, server.answerMaxRowCount("/network/clients"), 1)
		}
	}
}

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
