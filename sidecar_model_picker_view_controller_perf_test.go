//go:build !ios_extension && !js

package sdk

// What the model picker costs: reads, rows that cross to the app and calls of
// it, none of which depend on the machine, and benchmarks beside them.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A catalog of rowCount models of a provider after this device's own.
func testManyModels(rowCount int) []*sidecar.InferPickerRow {
	rows := []*sidecar.InferPickerRow{testModelFile(sidecar.InferPullFileAbsent)}
	for i := range rowCount {
		rows = append(rows, testModelRow(testModelEntry(fmt.Sprintf("provider-model-%05d", i), "tee", "A1")))
	}
	return rows
}

func testModelPull(doneByteCount int64) *sidecar.InferPullStatus {
	return &sidecar.InferPullStatus{
		Name: "local", State: sidecar.InferPullRunning, Progress: &sidecar.InferPullProgress{DoneByteCount: doneByteCount, ByteCount: 2_500_000_000},
	}
}

// A thousand statuses of a download read nothing, and each one the app hears of
// brings the one row.
func TestSidecarModelPickerDownloadCosts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestModelsSource(testManyModels(400)...)
		_, app := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		sidecarViewSettle()
		listings, settings, calls := source.counted("models:files"), source.counted("settings"), app.calls()
		// the first rows cross when the page opens
		app.read()
		app.apply = func(snapshot *SidecarModelPickerSnapshot) {
			if 1 < snapshot.Rows.Len() || snapshot.List.Reset {
				t.Errorf("a status brought %d rows", snapshot.Rows.Len())
			}
		}
		const statusCount = 1_000
		for i := range statusCount {
			source.pulled(testModelPull(int64(i+1) * 1_000_000))
			time.Sleep(time.Millisecond)
		}
		sidecarViewSettle()
		connect.AssertEqual(t, []int{source.counted("models:files"), source.counted("settings")}, []int{listings, settings})
		connect.AssertEqual(t, app.calls()-calls <= statusCount/16+2, true)
		snapshot, _ := app.lastSnapshot()
		connect.AssertEqual(t, snapshot.Rows.Get(0).OnDevice.DoneByteCount, int64(statusCount*1_000_000))
	})
}

// The list opens with a page of rows however many there are, and more of them
// come without another read.
func TestSidecarModelPickerPagesALongList(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		const rowCount = 1_250
		source := newTestModelsSource(testManyModels(rowCount)...)
		vc, app := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
		page := defaultSidecarModelPickerSettings().PageRowCount
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []int{snapshot.Rows.Len(), snapshot.List.TotalCount}, []int{page, rowCount + 1})
		app.read()
		for vc.GetSnapshot().List.HasOlder {
			held := vc.GetSnapshot().Rows.Len()
			vc.LoadOlder()
			sidecarViewSettle()
			last, _ := app.lastSnapshot()
			connect.AssertEqual(t, last.Rows.Len(), min(page, rowCount+1-held))
		}
		connect.AssertEqual(t, vc.GetSnapshot().Rows.Len(), rowCount+1)
		connect.AssertEqual(t, source.counted("models:files"), 1)
	})
}

// A download's status costs the same with ten thousand models as with a
// hundred: only the rows shown are looked at.
func TestSidecarModelPickerStatusCostDoesNotGrow(t *testing.T) {
	measure := func(rowCount int) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestModelsSource(testManyModels(rowCount)...)
			vc, app := openTestModelPicker(ownerCtx, t, source, testPersonalModels("files"))
			app.keepNone = true
			app.read()
			cost = measureSidecarUpdate(t, func(i int) {
				source.pulled(testModelPull(int64(i + 1)))
				sidecarViewSettle()
				vc.GetSnapshotSince(app.version)
			})
		})
		return
	}
	checkSidecarUpdateCost(t, "a download's status", measure(200), measure(10_000))
}

func BenchmarkSidecarModelPickerShow(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := newTestModelsSource()
	vc := newSidecarModelPickerViewController(ctx, source, testPersonalModels("files"), defaultSidecarModelPickerSettings())
	defer vc.Close()
	picker := testModelPicker("files", testManyModels(1_000)...)
	vc.change(func(state *sidecarModelPickerState) {
		state.setList("files", &sidecarModelList{picker: picker})
	})
	b.ReportAllocs()
	for b.Loop() {
		vc.show()
		vc.GetSnapshot()
	}
}
