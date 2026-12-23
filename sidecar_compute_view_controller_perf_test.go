//go:build !ios_extension && !js

package sdk

// What the compute balance's page costs: reads, rows held and calls of the app,
// none of which depend on the machine, and benchmarks beside them.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A hundred thousand charges are paged to the end and back with the window's
// rows held, one page of the api for each step older, and none of them lost or
// twice.
func TestSidecarComputeActivityPagesToTheEndAndBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		const chargeCount = 10_050
		source := newTestComputeViewSource()
		source.chargeCount = chargeCount
		vc, _ := openTestComputeView(ownerCtx, t, source)
		vc.SetActivityShown(true)
		sidecarViewSettle()
		limit := defaultSidecarComputeViewSettings().list.RowLimit
		check := func(snapshot *SidecarComputeViewSnapshot) (oldest int, newest int) {
			rows := snapshot.Charges.getAll()
			connect.AssertEqual(t, 0 < len(rows) && len(rows) <= limit, true)
			for i, row := range rows {
				var place int
				fmt.Sscanf(row.Key, "charge-%d", &place)
				if i == 0 {
					newest = place
				}
				if place != newest-i {
					t.Fatalf("row %d is charge %d after %d", i, place, newest)
				}
			}
			return newest - len(rows) + 1, newest
		}
		steps := 0
		for vc.GetSnapshot().ChargeList.HasOlder {
			vc.LoadOlder()
			sidecarViewSettle()
			check(vc.GetSnapshot())
			steps += 1
		}
		oldest, _ := check(vc.GetSnapshot())
		connect.AssertEqual(t, oldest, 0)
		connect.AssertEqual(t, source.counted("charges"), steps+1)
		reads := source.counted("charges")
		back := 0
		for vc.GetSnapshot().ChargeList.HasNewer {
			vc.LoadNewer()
			sidecarViewSettle()
			check(vc.GetSnapshot())
			back += 1
		}
		_, newest := check(vc.GetSnapshot())
		connect.AssertEqual(t, newest, chargeCount-1)
		// toward newer the api has no page, so a step reads from the place above
		connect.AssertEqual(t, source.counted("charges")-reads <= 3*back, true)
	})
}

// New charges come on top while the person is at the newest end, and the places
// of the older pages stay good.
func TestSidecarComputeActivityTakesNewCharges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		source.chargeCount = 300
		vc, _ := openTestComputeView(ownerCtx, t, source)
		vc.SetActivityShown(true)
		sidecarViewSettle()
		source.set(func(source *testComputeViewSource) {
			source.chargeCount = 330
			source.accountRead.version = 2
		})
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Charges.Get(0).Key, "charge-000329")
		for vc.GetSnapshot().ChargeList.HasOlder {
			vc.LoadOlder()
			sidecarViewSettle()
		}
		rows := vc.GetSnapshot().Charges.getAll()
		connect.AssertEqual(t, rows[len(rows)-1].Key, "charge-000000")
	})
}

// A thousand changes while a read is out are at most one more read of each, and
// a handful of calls of the app: one for each answer.
func TestSidecarComputeViewBurst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputeViewSource()
		_, app := openTestComputeView(ownerCtx, t, source)
		sidecarViewSettle()
		source.set(func(source *testComputeViewSource) { source.delay = 100 * time.Millisecond })
		calls, reads := app.calls(), source.counted("account")
		for i := range 1000 {
			source.set(func(source *testComputeViewSource) { source.accountRead.version = int64(i) + 10 })
			source.changed()
		}
		sidecarViewSettle()
		connect.AssertEqual(t, app.calls()-calls <= 6, true)
		connect.AssertEqual(t, source.counted("account")-reads <= 2, true)
	})
}

func testComputeLargeSpend(modelCount int, agentCount int) (models *sidecarComputeSpend, agents *sidecarComputeSpend) {
	days := make([]string, 30)
	figures := make([]sidecarComputeFigures, 30)
	for i := range days {
		days[i] = fmt.Sprintf("2026-11-%02d", i+1)
		figures[i] = testComputeFigures(int64(i))
	}
	spendOf := func(rowCount int) *sidecarComputeSpend {
		line := sidecarComputeSpendLine{service: SidecarComputeServiceInference, total: testComputeFigures(1), days: figures}
		for i := range rowCount {
			total := testComputeFigures(int64(i) + 1)
			line.rows = append(line.rows, testComputeSpendRow(fmt.Sprintf("row-%d", i), fmt.Sprintf("Row %d", i), &total, figures...))
		}
		return &sidecarComputeSpend{days: days, firstChargeDay: days[0], lines: []sidecarComputeSpendLine{line}}
	}
	return spendOf(modelCount), spendOf(agentCount)
}

func BenchmarkSidecarComputeViewSnapshot(b *testing.B) {
	models, agents := testComputeLargeSpend(500, 200)
	state := &sidecarComputeViewState{
		window: SidecarComputeWindowRecent, account: &sidecarComputeAccount{state: "active"}, catalog: testComputeCatalog(),
		modelSpend: models, agentSpend: agents,
	}
	b.ReportAllocs()
	for b.Loop() {
		state.snapshot(1)
	}
}
