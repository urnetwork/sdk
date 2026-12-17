//go:build !ios_extension

package sdk

// The lists the api reads a page at a time (api_list_page.go): the network's
// devices, 100 a page, and its points, 500 a page. Each answer is bounded by
// its page, and the walk adds every page to one list it hands the caller
// whole, so what the caller's process holds grows with the list. The bound
// these tests want is the one the pages were introduced to keep: the 2 MiB
// the iOS extension reads one answer under.
//
// Unbounded before the walk took a byte cap of its own
// (apiListPageSettings.RetainedByteMaxCount): it kept every page, up to
// 10,000 pages, 5,000,000 points or 1,000,000 devices; 64 pages held 7.36 MB
// of points or 2.32 MB of devices. Now a list past the cap is refused whole,
// with the typed refusal (ApiErrorKindListTooLong) and no list.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"testing"
)

// What one walk may hold: the iOS extension's cap on one api answer, which
// the paged walk was introduced to stay under.
const memoryBoundListPageRetainedByteCount = 2 * 1024 * 1024

// Installs a server that answers pageCount full pages of the list at path,
// each made when it is asked for, so the server itself holds none of them.
func memoryBoundListPageServer(t *testing.T, api *Api, path string, pageCount int, page func(limit int, first int) map[string]any) {
	t.Helper()
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, _ string) ([]byte, error) {
		parsedUrl, err := url.Parse(requestUrl)
		if err != nil || parsedUrl.Path != path {
			t.Errorf("unexpected get %s", requestUrl)
			return nil, fmt.Errorf("unexpected get %s", requestUrl)
		}
		limit, err := strconv.Atoi(parsedUrl.Query().Get("limit"))
		if err != nil {
			return nil, err
		}
		index := 0
		if cursor := parsedUrl.Query().Get("cursor"); cursor != "" {
			if index, err = strconv.Atoi(cursor); err != nil {
				return nil, err
			}
		}
		answer := page(limit, index*limit)
		if index+1 < pageCount {
			answer["next_cursor"] = strconv.Itoa(index + 1)
		}
		return json.Marshal(answer)
	})
}

// The network's points over 4, 16 and 64 full pages of 500: the walk's list
// holds at most memoryBoundListPageRetainedByteCount, whatever the number of
// pages (or the walk refuses the list whole, typed).
func TestMemoryBoundApiListPageAccountPointsWalkRetainsABoundedList(t *testing.T) {
	for _, pageCount := range []int{4, 16, 64} {
		api := newTestingListPageApi(t)
		memoryBoundListPageServer(t, api, "/account/points", pageCount, func(limit int, first int) map[string]any {
			points := &AccountPointsList{exportedList: *newExportedList[*AccountPoint]()}
			for i := range limit {
				points.Add(&AccountPoint{
					AccountPointId:   NewId(),
					NetworkId:        NewId(),
					AccountPaymentId: NewId(),
					Event:            AccountPointEventPayout,
					PointValue:       int64(1_000_000 + first + i),
				})
			}
			return map[string]any{"network_points": points}
		})
		result, err := api.readAccountPoints(t.Context(), testingManageDevicesNetworkJwt)
		if err != nil {
			// a walk refuses a list past its bound whole, typed, and then
			// holds nothing; the shortest list is within it. The kind is
			// spelled as apps read it (ApiErrorKindListTooLong), so the test
			// also builds, and fails on its bound, against a walk without one.
			if pageCount == 4 || ApiErrorKindFor(err) != "list_too_long" || result != nil {
				t.Fatalf("%d pages: %v, kind %q, result %v", pageCount, err, ApiErrorKindFor(err), result)
			}
			t.Logf("%d pages: the walk refused the list: %v", pageCount, err)
			continue
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d pages: the walk holds %d points, %d bytes as json", pageCount, result.AccountPoints.Len(), len(encoded))
		if memoryBoundListPageRetainedByteCount < len(encoded) {
			t.Fatalf("%d pages of %d points: the walk holds %d points, %d bytes, past %d",
				pageCount, accountPointsPageLimit, result.AccountPoints.Len(), len(encoded), memoryBoundListPageRetainedByteCount)
		}
	}
}

// The network's devices over 4, 16 and 64 full pages of 100: the walk's list
// holds at most memoryBoundListPageRetainedByteCount, whatever the number of
// pages (or the walk refuses the list whole, typed).
func TestMemoryBoundApiListPageNetworkClientsWalkRetainsABoundedList(t *testing.T) {
	for _, pageCount := range []int{4, 16, 64} {
		api := newTestingListPageApi(t)
		memoryBoundListPageServer(t, api, "/network/clients", pageCount, func(limit int, first int) map[string]any {
			devices := NewNetworkClientInfoList()
			for i := range limit {
				devices.Add(testingManagedClient(NewId(), fmt.Sprintf("synthetic device %d", first+i), "synthetic spec", int64(1_000+first+i), i%2 == 0))
			}
			return map[string]any{"clients": devices}
		})
		result, err := api.readNetworkClients(t.Context(), testingManageDevicesNetworkJwt)
		if err != nil {
			if pageCount == 4 || ApiErrorKindFor(err) != "list_too_long" || result != nil {
				t.Fatalf("%d pages: %v, kind %q, result %v", pageCount, err, ApiErrorKindFor(err), result)
			}
			t.Logf("%d pages: the walk refused the list: %v", pageCount, err)
			continue
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d pages: the walk holds %d devices, %d bytes as json", pageCount, result.Clients.Len(), len(encoded))
		if memoryBoundListPageRetainedByteCount < len(encoded) {
			t.Fatalf("%d pages of %d devices: the walk holds %d devices, %d bytes, past %d",
				pageCount, networkClientsPageLimit, result.Clients.Len(), len(encoded), memoryBoundListPageRetainedByteCount)
		}
	}
}
