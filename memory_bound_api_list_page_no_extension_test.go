//go:build !ios_extension

// The tests of memory_bound_api_list_page_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of memory_bound_api_list_page_test.go
// builds there.
package sdk

import (
	"encoding/json"
	"testing"
)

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
