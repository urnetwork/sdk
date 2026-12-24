//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_view_controller_perf_test.go -- what the Bridge costs: one read
// before its first rows, a page of rows of a network of any size, a change of one
// endpoint the same small and large where the app pays for it, and a burst as a
// few reads.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
)

// A network of deviceCount devices with entryCount endpoints each, of which
// changed, if one is, says something else.
func testBridgeNetwork(deviceCount int, entryCount int, changed int) string {
	list := &strings.Builder{}
	list.WriteString(`{"v":1,"lists":"all","devices":[`)
	for i := range deviceCount {
		whose := "member"
		if i == 0 {
			whose = "this_device"
		} else {
			list.WriteString(",")
		}
		fmt.Fprintf(list, `{"sidecar":"device-%04d","name":"laptop %d","whose":%q,"online":true,"entries":[`, i, i, whose)
		for j := range entryCount {
			if 0 < j {
				list.WriteString(",")
			}
			desc := ""
			if i*entryCount+j == changed {
				desc = "changed"
			}
			fmt.Fprintf(list, `{"kind":"socket","proto":"tcp","port":%d,"address":"100.64.%d.%d:%d","desc":%q,"badge":"reachable"}`, 1000+j, i/250, i%250, 1000+j, desc)
		}
		list.WriteString("]}")
	}
	list.WriteString("]}")
	return list.String()
}

// One read, and a page of rows, for ten thousand endpoints. The rest are made
// as the person scrolls, from memory, and no more than the window are held.
func TestSidecarBridgeOpensInOneRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeNetwork(1000, 10, -1))
		// nothing is followed, so the read is the opening's alone
		source.text = testBridgeText(1)
		view := openTestBridgeView(t, ownerCtx, source)
		snapshot, byteCount := view.app.lastSnapshot()
		if source.lists() != 1 || snapshot.Devices.Count != 50 || snapshot.Devices.TotalCount != 1000 || snapshot.EndpointCount != 10000 || snapshot.DevicesSizeId != SidecarSizeLarge {
			t.Fatalf("%d reads for %+v", source.lists(), snapshot.Devices)
		}
		t.Logf("a page of %d devices crosses as %d B", snapshot.Devices.Count, byteCount)
		view.OpenEndpoints("")
		sidecarViewSettle()
		snapshot, byteCount = view.app.lastSnapshot()
		if source.lists() != 1 || snapshot.Endpoints.Count != 50 || snapshot.Endpoints.TotalCount != 10000 {
			t.Fatalf("%d reads for %+v", source.lists(), snapshot.Endpoints)
		}
		t.Logf("a page of %d endpoints crosses as %d B", snapshot.Endpoints.Count, byteCount)
		seen := map[string]bool{}
		for {
			for _, row := range view.endpoints.rows {
				seen[row.Key] = true
			}
			if !view.GetSnapshot().Endpoints.HasOlder || 1000 < len(seen) {
				break
			}
			view.LoadMoreEndpoints()
			sidecarViewSettle()
		}
		if source.lists() != 1 || len(view.endpoints.rows) != 200 || len(seen) < 1000 {
			t.Fatalf("%d reads, %d rows held, %d seen", source.lists(), len(view.endpoints.rows), len(seen))
		}
		view.app.checkGiven()
	})
}

// One endpoint that changed crosses alone, and the rest keep their versions, also
// when a device before them came in.
func TestSidecarBridgeSendsOnlyWhatChanged(t *testing.T) {
	for _, deviceCount := range []int{10, 1000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestBridgeSource(testBridgeNetwork(deviceCount, 10, -1))
			view := openTestBridgeView(t, ownerCtx, source)
			view.OpenEndpoints("")
			sidecarViewSettle()
			// each of a list's first refreshes reads a page ahead, up to its limit
			for range 3 {
				for _, changed := range []int{7, -1} {
					source.set(true, func(source *testBridgeSource) { source.listJson = testBridgeNetwork(deviceCount, 10, changed) })
					sidecarViewSettle()
				}
			}
			// what crosses in all, since a change may be told in more than one call
			endpoints, devices := []*SidecarBridgeEntryRow{}, 0
			apply := view.app.apply
			view.app.apply = func(snapshot *SidecarBridgeSnapshot) {
				apply(snapshot)
				endpoints = append(endpoints, snapshot.EndpointRows.getAll()...)
				devices += snapshot.DeviceRows.Len()
			}
			source.set(true, func(source *testBridgeSource) { source.listJson = testBridgeNetwork(deviceCount, 10, 7) })
			sidecarViewSettle()
			if len(endpoints) != 1 || endpoints[0].Description != "changed" || devices != 0 {
				t.Fatalf("%d endpoints and %d devices cross for one", len(endpoints), devices)
			}
			// the same answer again wakes nobody
			calls := view.app.calls()
			source.set(true, func(source *testBridgeSource) {})
			sidecarViewSettle()
			if view.app.calls() != calls {
				t.Fatal("an answer that says the same is a change")
			}
			endpoints, devices = nil, 0
			source.set(true, func(source *testBridgeSource) {
				source.listJson = strings.Replace(source.listJson, `"devices":[`, `"devices":[{"sidecar":"new","whose":"own","online":true,"entries":[]},`, 1)
			})
			sidecarViewSettle()
			if len(endpoints) != 0 || devices != 1 || view.devices.rows[0].Key != "new" {
				t.Fatalf("%d endpoints and %d devices cross for a new device", len(endpoints), devices)
			}
		})
	}
}

// What the person does on a page of a large network costs what it does on a small
// one: nothing walks the network but a read, a filter and a search.
func TestSidecarBridgeActCost(t *testing.T) {
	costs := []sidecarUpdateCost{}
	for _, deviceCount := range []int{10, 1000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			view := openTestBridgeView(t, ownerCtx, newTestBridgeSource(testBridgeNetwork(deviceCount, 10, -1)))
			view.OpenEndpoints("")
			sidecarViewSettle()
			view.app.keepNone = true
			keys := []string{view.endpoints.rows[0].Key, view.endpoints.rows[1].Key}
			costs = append(costs, measureSidecarUpdate(t, func(i int) {
				view.OpenEntry(keys[i%2])
				sidecarViewSettle()
			}))
		})
	}
	checkSidecarUpdateCost(t, "opening an endpoint", costs[0], costs[1])
}

// A program that opens a thousand ports is a few reads and a few calls, the last
// of them among them.
func TestSidecarBridgeHearsABurstAsAFew(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeNetwork(2, 0, -1))
		view := openTestBridgeView(t, ownerCtx, source)
		calls, reads := view.app.calls(), source.lists()
		for i := range 1000 {
			source.set(true, func(source *testBridgeSource) { source.listJson = testBridgeNetwork(2, 1+i%8, -1) })
		}
		synctest.Wait()
		sidecarViewSettle()
		if count := view.GetSnapshot().EndpointCount; count != 2*(1+999%8) {
			t.Fatalf("the last of the burst was lost: %d endpoints", count)
		}
		if calls, reads := view.app.calls()-calls, source.lists()-reads; 8 < calls || 3 < reads {
			t.Fatalf("%d calls and %d reads for a burst", calls, reads)
		}
	})
}
