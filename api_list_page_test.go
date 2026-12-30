package sdk

// api_list_page_test.go -- the lists the sdk reads a page at a time
// (api_list_page.go). Before, every read of GET /network/clients and GET
// /account/points asked for the whole list in one answer, which grows with the
// network without bound, and which the iOS network extension reads under a
// 2 MiB cap while the VPN tunnel is up. A stand-in for the server pages as the
// server does and records every request and the size of every answer; as a
// server before pages, it answers the whole list and reads no query. The walk
// keeps at most its byte cap of answers: a list within it is read whole, a
// list past it is refused whole (ApiErrorKindListTooLong), and the screens
// that read the lists say so.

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

	"github.com/urnetwork/connect"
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
	// answers the devices list's first page as the only one, and as the
	// network's newest devices alone
	newestDevicesOnly bool
	// when set, every page names it as its next cursor
	stuckCursor string
	paths       []string
	queries     []url.Values
	// the most rows an answer of each path held
	pathAnswerMaxRowCounts map[string]int
	// the bytes of each answer of each path, in order
	pathAnswerByteCounts map[string][]int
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
		if self.pathAnswerByteCounts == nil {
			self.pathAnswerByteCounts = map[string][]int{}
		}
		answered := func(answer any) ([]byte, error) {
			body, err := json.Marshal(answer)
			if err == nil {
				self.pathAnswerByteCounts[parsedUrl.Path] = append(self.pathAnswerByteCounts[parsedUrl.Path], len(body))
			}
			return body, err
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
			if self.newestDevicesOnly && query.Get("client_id") == "" && !query.Has("cursor") {
				answer["newest_devices_only"] = true
				return answered(answer)
			}
			if nextCursor = self.nextCursor(nextCursor); nextCursor != "" {
				answer["next_cursor"] = nextCursor
			}
			return answered(answer)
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
			return answered(answer)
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

// The bytes of each answer of `path`, in order.
func (self *testingListPageServer) answerByteCounts(path string) []int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]int{}, self.pathAnswerByteCounts[path]...)
}

// The bytes of every answer of `path`.
func (self *testingListPageServer) answerByteCount(path string) int {
	byteCount := 0
	for _, answerByteCount := range self.answerByteCounts(path) {
		byteCount += answerByteCount
	}
	return byteCount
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
	// the AccountPointEvent values (account_points_view_controller.go), which the
	// iOS network extension's binding (ios_extension) leaves out
	events := []string{"payout", "payout_linked_account", "payout_multiplier", "payout_reliability"}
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

// The server answers a network with more clients than an app can list its newest
// devices alone, with no next page: the result says so, and an answer of the
// whole list doesn't.
func TestGetNetworkClientsSaysTheDevicesAreTheNewestOnly(t *testing.T) {
	devices := testingListPageDevices(networkClientsPageLimit + 50)
	for _, test := range []struct {
		newestDevicesOnly bool
		listCount         int
		pageCount         int
	}{
		{newestDevicesOnly: true, listCount: networkClientsPageLimit, pageCount: 1},
		{newestDevicesOnly: false, listCount: len(devices), pageCount: 2},
	} {
		server := &testingListPageServer{devices: devices, newestDevicesOnly: test.newestDevicesOnly}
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
		connect.AssertEqual(t, result.NewestDevicesOnly, test.newestDevicesOnly)
		connect.AssertEqual(t, testingListPageClientIds(result), testingListPageDeviceIds(devices[:test.listCount]))
		server.assertPaged(t, "/network/clients", networkClientsPageLimit, test.pageCount)
	}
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

// The bytes of each page's answer for `devices` and `points`, read whole with
// no byte cap (non-positive keeps none): the measure the byte cap tests set
// their caps by. Each list is three pages.
func testingListPageAnswerByteCounts(t *testing.T, devices []*NetworkClientInfo, points []*AccountPoint) ([]int, []int) {
	t.Helper()
	server := &testingListPageServer{devices: devices, points: points}
	api := newTestingListPageApi(t)
	server.install(t, api)
	api.listPageSettings.RetainedByteMaxCount = 0
	clientsResult, err := api.readNetworkClients(t.Context(), testingManageDevicesNetworkJwt)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, testingListPageClientIds(clientsResult), testingListPageDeviceIds(devices))
	pointsResult, err := api.readAccountPoints(t.Context(), testingManageDevicesNetworkJwt)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, testingListPagePointIds(pointsResult.AccountPoints.getAll()), testingListPagePointIds(points))
	clientsByteCounts := server.answerByteCounts("/network/clients")
	pointsByteCounts := server.answerByteCounts("/account/points")
	connect.AssertEqual(t, len(clientsByteCounts), 3)
	connect.AssertEqual(t, len(pointsByteCounts), 3)
	return clientsByteCounts, pointsByteCounts
}

func testingListPageSum(counts []int) int {
	sum := 0
	for _, count := range counts {
		sum += count
	}
	return sum
}

// A list within the walk's byte cap is read whole, every page and every row,
// a list of the cap exactly included; the default cap holds a list of three
// pages of each.
func TestListPageWalkReadsAListWithinItsByteCapWhole(t *testing.T) {
	devices := testingListPageDevices(2*networkClientsPageLimit + 50)
	points := testingListPagePoints(2*accountPointsPageLimit + 234)
	clientsByteCounts, pointsByteCounts := testingListPageAnswerByteCounts(t, devices, points)

	for _, byteMaxCount := range []int{defaultApiListPageSettings().RetainedByteMaxCount, testingListPageSum(clientsByteCounts)} {
		server := &testingListPageServer{devices: devices}
		api := newTestingListPageApi(t)
		server.install(t, api)
		api.listPageSettings.RetainedByteMaxCount = byteMaxCount
		var result *NetworkClientsResult
		err := awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) {
			api.GetNetworkClients(connect.NewApiCallback(func(r *NetworkClientsResult, err error) {
				result = r
				cb.Result(r, err)
			}))
		})
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, testingListPageClientIds(result), testingListPageDeviceIds(devices))
		server.assertPaged(t, "/network/clients", networkClientsPageLimit, 3)
	}

	for _, byteMaxCount := range []int{defaultApiListPageSettings().RetainedByteMaxCount, testingListPageSum(pointsByteCounts)} {
		server := &testingListPageServer{points: points}
		api := newTestingListPageApi(t)
		server.install(t, api)
		api.listPageSettings.RetainedByteMaxCount = byteMaxCount
		var result *AccountPointsResult
		err := awaitApiCall(func(cb connect.ApiCallback[*AccountPointsResult]) {
			api.GetAccountPoints(connect.NewApiCallback(func(r *AccountPointsResult, err error) {
				result = r
				cb.Result(r, err)
			}))
		})
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, testingListPagePointIds(result.AccountPoints.getAll()), testingListPagePointIds(points))
		server.assertPaged(t, "/account/points", accountPointsPageLimit, 3)
	}
}

// A list past the walk's byte cap is refused whole at the page that passes
// it, the last page or the first: the typed refusal (errListTooLong, which
// ApiErrorKindFor reads as ApiErrorKindListTooLong), no list handed on as the
// answer, and no page read after it.
func TestListPageWalkRefusesAListPastItsByteCapWhole(t *testing.T) {
	devices := testingListPageDevices(2*networkClientsPageLimit + 50)
	points := testingListPagePoints(2*accountPointsPageLimit + 234)
	clientsByteCounts, pointsByteCounts := testingListPageAnswerByteCounts(t, devices, points)

	for _, c := range []struct {
		byteMaxCount int
		pageCount    int
	}{
		{byteMaxCount: testingListPageSum(clientsByteCounts) - 1, pageCount: 3},
		{byteMaxCount: clientsByteCounts[0] - 1, pageCount: 1},
	} {
		server := &testingListPageServer{devices: devices}
		api := newTestingListPageApi(t)
		server.install(t, api)
		api.listPageSettings.RetainedByteMaxCount = c.byteMaxCount
		answered := false
		var result *NetworkClientsResult
		err := awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) {
			api.GetNetworkClients(connect.NewApiCallback(func(r *NetworkClientsResult, err error) {
				answered = true
				result = r
				cb.Result(r, err)
			}))
		})
		connect.AssertEqual(t, answered, true)
		connect.AssertEqual(t, errors.Is(err, errListTooLong), true)
		connect.AssertEqual(t, ApiErrorKindFor(err), ApiErrorKindListTooLong)
		connect.AssertEqual(t, result == nil, true)
		paths, _ := server.requests()
		connect.AssertEqual(t, len(paths), c.pageCount)
	}

	for _, c := range []struct {
		byteMaxCount int
		pageCount    int
	}{
		{byteMaxCount: testingListPageSum(pointsByteCounts) - 1, pageCount: 3},
		{byteMaxCount: pointsByteCounts[0] - 1, pageCount: 1},
	} {
		server := &testingListPageServer{points: points}
		api := newTestingListPageApi(t)
		server.install(t, api)
		api.listPageSettings.RetainedByteMaxCount = c.byteMaxCount
		answered := false
		var result *AccountPointsResult
		err := awaitApiCall(func(cb connect.ApiCallback[*AccountPointsResult]) {
			api.GetAccountPoints(connect.NewApiCallback(func(r *AccountPointsResult, err error) {
				answered = true
				result = r
				cb.Result(r, err)
			}))
		})
		connect.AssertEqual(t, answered, true)
		connect.AssertEqual(t, errors.Is(err, errListTooLong), true)
		connect.AssertEqual(t, ApiErrorKindFor(err), ApiErrorKindListTooLong)
		connect.AssertEqual(t, result == nil, true)
		paths, _ := server.requests()
		connect.AssertEqual(t, len(paths), c.pageCount)
	}

	// a server before pages answers the whole list in one answer: past the
	// cap, refused too
	server := &testingListPageServer{devices: devices, beforePages: true}
	api := newTestingListPageApi(t)
	server.install(t, api)
	api.listPageSettings.RetainedByteMaxCount = testingListPageSum(clientsByteCounts[:1])
	result, err := api.readNetworkClients(t.Context(), testingManageDevicesNetworkJwt)
	connect.AssertEqual(t, ApiErrorKindFor(err), ApiErrorKindListTooLong)
	connect.AssertEqual(t, result == nil, true)
}

// The walk's page cap ends a walk whose cursors do not repeat, after that many
// pages; a list within it is read whole.
func TestListPageWalkStopsAtItsPageCap(t *testing.T) {
	server := &testingListPageServer{devices: testingListPageDevices(2*networkClientsPageLimit + 50)}
	api := newTestingListPageApi(t)
	server.install(t, api)

	api.listPageSettings.PageMaxCount = 2
	_, err := api.readNetworkClients(t.Context(), testingManageDevicesNetworkJwt)
	connect.AssertEqual(t, errors.Is(err, errListPageWalkDoesNotEnd), true)
	paths, _ := server.requests()
	connect.AssertEqual(t, len(paths), 2)

	api.listPageSettings.PageMaxCount = 3
	result, err := api.readNetworkClients(t.Context(), testingManageDevicesNetworkJwt)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, testingListPageClientIds(result), testingListPageDeviceIds(server.devices))
	paths, _ = server.requests()
	connect.AssertEqual(t, len(paths), 5)
}
