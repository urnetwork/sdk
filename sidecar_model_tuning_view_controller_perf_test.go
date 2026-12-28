//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tuning_view_controller_perf_test.go -- what a tuning's page costs
// while hundreds of runs end, as DESIGN-UI.md allows.

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

// Each run that ends is one small snapshot, however many tunings the computer
// holds.
func TestSidecarTuningProgressCost(t *testing.T) {
	cost := func(tuningCount int) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
			page.Start()
			page.settle()
			tunings := make([]*tuning.View, tuningCount)
			for i := range tunings {
				tunings[i] = sidecarTestTuningView(sidecar.Id{3, byte(i), byte(i >> 8)}, tuning.StateDone, sidecarTestTuningBetter)
			}
			told := [2][]*tuning.View{}
			for i := range told {
				running := sidecarTestTuningView(sidecarTestTuningId, tuning.StateRunning, func(view *tuning.View) { view.Runs += i })
				told[i] = append([]*tuning.View{running}, tunings...)
			}
			page.told(told[0]...)
			snapshot, byteCount := page.app.lastSnapshot()
			t.Logf("a running tuning beside %d: %s", tuningCount, sidecarBindingCostOf(t, snapshot))
			if 1536 < byteCount {
				t.Errorf("%d B for a running tuning", byteCount)
			}
			page.app.keepNone = true
			calls, updateCount := page.app.calls(), 0
			cost = measureSidecarUpdate(t, func(i int) {
				page.source.tell(told[(i+1)%2]...)
				sidecarViewSettle()
				updateCount += 1
			})
			if now := page.app.calls() - calls; now != updateCount {
				t.Errorf("%d calls for %d runs", now, updateCount)
			}
			page.Close()
		})
		return
	}
	small, large := cost(1), cost(500)
	t.Logf("a run that ends: %.0f B beside 1 tuning, %.0f B beside 500", small.byteCount, large.byteCount)
	if 16*1024 < small.byteCount || small.allocCount*1.1+2 < large.allocCount {
		t.Errorf("%+v beside 1 tuning, %+v beside 500", small, large)
	}
}

// A hundred runs that end at once reach the app as a few calls.
func TestSidecarTuningBurst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		page.settle()
		calls := page.app.calls()
		for i := range 100 {
			page.source.tell(sidecarTestTuningView(sidecarTestTuningId, tuning.StateRunning, func(view *tuning.View) { view.Runs = i + 1 }))
		}
		if snapshot := page.settle(); snapshot.Progress.Runs != 100 {
			t.Fatalf("%+v", snapshot.Progress)
		}
		if now := page.app.calls() - calls; 4 < now {
			t.Errorf("%d calls for 100 runs", now)
		}
		page.Close()
	})
}

// What another model's tuning does wakes no app.
func TestSidecarTuningOfAnotherModelWakesNoApp(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		page.settle()
		other := func(runs int) *tuning.View {
			return sidecarTestTuningView(sidecarTestOtherTuningId, tuning.StateRunning, func(view *tuning.View) {
				view.Subject = &tuning.Subject{Model: "local-small", Provider: "local", Counting: tuning.CountTime}
				view.Runs = runs
			})
		}
		page.told(other(1))
		calls := page.app.calls()
		for i := range 20 {
			page.told(other(i + 2))
		}
		if now := page.app.calls() - calls; now != 0 {
			t.Errorf("%d calls for another model's runs", now)
		}
		page.Close()
	})
}
