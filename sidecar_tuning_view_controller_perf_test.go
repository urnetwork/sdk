//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_tuning_view_controller_perf_test.go -- what the list of models costs
// while a tuning runs, with as many models as one key can bring.

import (
	"context"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar/tuning"
)

// A run that ends changes one row, and costs the same beside a thousand models
// as beside ten.
func TestSidecarTuningListProgressCost(t *testing.T) {
	cost := func(modelCount int) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newSidecarTestTuning()
			source.listed = []*tuning.ModelView{source.view}
			for i := range modelCount {
				source.listed = append(source.listed, &tuning.ModelView{Model: fmt.Sprintf("workkey-model-%04d", i), Provider: "workkey", Pays: SidecarTuningPaysKey})
			}
			page := newSidecarTestTuningList(t, ownerCtx, source, 100)
			page.Start()
			page.settle()
			told := [2]*tuning.View{}
			for i := range told {
				told[i] = sidecarTestTuningView(sidecarTestTuningId, tuning.StateRunning, func(view *tuning.View) { view.Runs += i })
			}
			page.told(told[0])
			page.told(told[1])
			snapshot, byteCount := page.app.lastSnapshot()
			t.Logf("a run that ends beside %d models: %s", modelCount, sidecarBindingCostOf(t, snapshot))
			if snapshot.List.Reset || snapshot.Rows.Len() != 1 || 2048 < byteCount {
				t.Errorf("%d rows in %d B for one run", snapshot.Rows.Len(), byteCount)
			}
			page.app.keepNone = true
			cost = measureSidecarUpdate(t, func(i int) {
				source.tell(told[i%2])
				sidecarViewSettle()
			})
			page.Close()
		})
		return
	}
	small, large := cost(10), cost(1000)
	t.Logf("a run that ends: %.0f B beside 10 models, %.0f B beside 1000", small.byteCount, large.byteCount)
	if 24*1024 < small.byteCount || small.allocCount*1.1+2 < large.allocCount {
		t.Errorf("%+v beside 10 models, %+v beside 1000", small, large)
	}
}

// The first snapshot of a thousand models has one window of them.
func TestSidecarTuningListFirstWindow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		for i := range 1000 {
			source.listed = append(source.listed, &tuning.ModelView{Model: fmt.Sprintf("workkey-model-%04d", i), Provider: "workkey", Pays: SidecarTuningPaysKey})
		}
		page := newSidecarTestTuningList(t, ownerCtx, source, 100)
		page.Start()
		page.settle()
		snapshot, byteCount := page.app.lastSnapshot()
		t.Logf("1000 models: %d B, %s", byteCount, sidecarBindingCostOf(t, snapshot))
		if snapshot.Rows.Len() != 100 || snapshot.List.TotalCount != 1000 || 64*1024 < byteCount {
			t.Errorf("%d rows in %d B", snapshot.Rows.Len(), byteCount)
		}
		page.Close()
	})
}
