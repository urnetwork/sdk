//go:build !ios_extension && !js

package sdk

// What the plan sheets cost, as counts that do not depend on the machine: how
// many reads a tap and a burst make, how often an app is called, and what is left
// after Close. The benchmarks report the time beside them.

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/connect"
)

// A thousand changes of the balance while a read is out are one more read, and
// never two at once.
func TestSidecarComputePlansBurstIsOneMoreRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.tiersGate = make(chan struct{})
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.settle()
		for range 1000 {
			source.changed()
		}
		holder.settle()
		source.tiersGate <- struct{}{}
		source.tiersGate <- struct{}{}
		holder.ready(SidecarComputeActPlan)
		holder.settle()
		connect.AssertEqual(t, source.counted("tiers"), 2)
	})
}

// With no sheet and no payment, nothing is read however often the balance moves.
func TestSidecarComputePlansReadNothingWhileClosed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.settle()
		for range 1000 {
			source.changed()
		}
		holder.settle()
		connect.AssertEqual(t, source.counted("tiers"), 0)
		connect.AssertEqual(t, source.counted("balance"), 0)
	})
}

// A thousand changes of the amount within a frame are one call of the app now
// and one for the last of them.
func TestSidecarComputePlansBurstIsOneCall(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, newTestComputePlansSource(testComputeCatalog()))
		holder.vc.Open(SidecarComputeSheetCredits, "model")
		holder.ready(SidecarComputeActCredits)
		sidecarViewSettle()
		calls := holder.app.calls()
		for i := range 1000 {
			holder.vc.SetCredits(int64(i))
		}
		sidecarViewSettle()
		connect.AssertEqual(t, holder.app.calls()-calls <= 2, true)
		snapshot, _ := holder.app.lastSnapshot()
		connect.AssertEqual(t, snapshot.Credits, int64(500))
	})
}

// A press costs one checkout and reads nothing first: the checkout itself checks
// the offer. The read after it is the one that shows the result.
func TestSidecarComputePlansPressReadsNothingFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		release := make(chan struct{})
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
			<-release
			return &sidecarComputePage{url: "https://checkout.example/" + plan}, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.vc.Proceed(holder.ready(SidecarComputeActPlan).Button.OfferId)
		holder.settle()
		connect.AssertEqual(t, source.counted("tiers"), 1)
		close(release)
		holder.purchase(SidecarComputePurchaseBrowser)
		connect.AssertEqual(t, source.counted("tiers"), 1)
		connect.AssertEqual(t, source.counted("subscribe"), 1)
	})
}

// Nothing runs on after Close, also with a read, a store's answer and a proof
// out: the bubble fails for a goroutine that is still there. No call comes then
// either.
func TestSidecarComputePlansLeaveNothingRunning(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.tiersGate = make(chan struct{})
		source.reportAnswer = func(report int) (status string, finalize string, err error) {
			return PurchaseReportStatusPending, "keep", nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.vc.ReportPurchase(nil, "google_play", "proof", "compute.mini.monthly", "{}")
		holder.purchase(SidecarComputePurchaseCrediting)
		holder.vc.Close()
		synctest.Wait()
		calls := holder.app.calls()
		source.changed()
		holder.vc.Open(SidecarComputeSheetCredits, "model")
		sidecarViewSettle()
		connect.AssertEqual(t, holder.app.calls(), calls)
	})
}

// T67's large layout: a thousand sellers are held, and a page of them crosses.
func testComputeLargeMarket(sellerCount int) *sidecarComputePlansState {
	state := &sidecarComputePlansState{catalog: testComputeCatalog(), build: testComputeDirect, sheet: SidecarComputeSheetTask}
	state.launch.role = sidecarComputeRoleTask
	state.launch.read.answer(false)
	state.launch.sellerCount = sidecarComputeSellerPageCount
	for i := range sellerCount {
		machine := testComputeMachineA
		machine.provider = fmt.Sprintf("tee-%d", i)
		machine.hourNanoUsd += int64(i)
		state.launch.machines = append(state.launch.machines, machine)
		state.catalog.sellers = append(state.catalog.sellers, testComputeSeller(machine.provider, "cpu-1", machine.hourNanoUsd))
	}
	return state
}

func TestSidecarComputePlansLargeMarketCrossesAPage(t *testing.T) {
	state := testComputeLargeMarket(1000)
	snapshot := state.snapshot(1)
	connect.AssertEqual(t, snapshot.Sellers.Len(), sidecarComputeSellerPageCount)
	connect.AssertEqual(t, snapshot.Launch.SellerCount, int64(1000))
	connect.AssertEqual(t, snapshot.Launch.Layout, SidecarComputeLayoutLarge)
	state.launch.search = "TEE-99"
	snapshot = state.snapshot(2)
	connect.AssertEqual(t, snapshot.Launch.SellerCount, int64(11))
	connect.AssertEqual(t, testComputeLargeMarket(13).snapshot(1).Launch.Layout, SidecarComputeLayoutMedium)
	connect.AssertEqual(t, testComputeLargeMarket(12).snapshot(1).Launch.Layout, SidecarComputeLayoutSmall)
}

func BenchmarkSidecarComputePlansSnapshot(b *testing.B) {
	state := &sidecarComputePlansState{
		catalog: testComputeCatalog(), build: testComputeDirect, sheet: SidecarComputeSheetPlans, chosen: "mini", method: sidecarComputeMethodCard,
	}
	b.ReportAllocs()
	for b.Loop() {
		state.snapshot(1)
	}
}

func BenchmarkSidecarComputePlansLargeMarket(b *testing.B) {
	state := testComputeLargeMarket(1000)
	b.ReportAllocs()
	for b.Loop() {
		state.snapshot(1)
	}
}
