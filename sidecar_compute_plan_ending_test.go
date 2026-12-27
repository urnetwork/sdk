//go:build !ios_extension && !js

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// The balance page shows one date for a plan that is paid: it renews then, or it ends then once its renewal is off.
func TestSidecarComputeViewTellsAPlanThatEnds(t *testing.T) {
	catalog := testComputeCatalog().testPaid("pro", "stripe")
	renews, ends := &SidecarComputeViewSnapshot{}, &SidecarComputeViewSnapshot{}
	renews.addPlan(catalog, testComputeDirect)
	period := *catalog.period
	period.state = sidecarComputePeriodEnding
	ends.addPlan(catalog.testWith(func(catalog *sidecarComputeCatalog) { catalog.period = &period }), testComputeDirect)
	connect.AssertEqual(t, []any{renews.PlanEnding, renews.PlanRenewMillis}, []any{false, catalog.period.endMillis})
	connect.AssertEqual(t, []any{ends.PlanEnding, ends.PlanRenewMillis}, []any{true, catalog.period.endMillis})
}
