//go:build !ios_extension

package sdk

// sidecar_team_view_controller_perf_test.go -- what the Team page costs: it
// opens on what is held, and hears a config that catches up as a few changes.

import (
	"context"
	"testing"
	"testing/synctest"
)

// A Team that was read before is on the screen with no read and no wait.
func TestSidecarTeamViewOpensOnWhatIsHeld(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := newSidecarTeamViewController(ownerCtx, source, &testTeamMember{})
		view.Start()
		// no time passes
		synctest.Wait()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadContent || source.factsCount != 1 || source.refreshCount != 0 || source.networkReads != 0 {
			t.Fatalf("read %q after %d looks and %d reads", snapshot.Read.State, source.factsCount, source.refreshCount)
		}
	})
}

// A burst of entries is one look at a time, and one that changes nothing wakes
// no app.
func TestSidecarTeamViewHearsABurstAsAFew(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		view := openTestTeamView(t, ownerCtx, source)
		calls := view.app.calls()
		for range 1000 {
			source.move(nil, false)
		}
		sidecarViewSettle()
		if view.app.calls() != calls {
			t.Fatalf("%d calls for entries that changed nothing", view.app.calls()-calls)
		}
		for i := range 1000 {
			source.read(func(facts *sidecarTeamFacts) { facts.devices.count = int64(i) })
			source.wait(int64(i))
		}
		sidecarViewSettle()
		snapshot, byteCount := view.app.lastSnapshot()
		if burst := view.app.calls() - calls; 5 < burst {
			t.Fatalf("%d calls for a burst", burst)
		}
		if devices := testTeamRow(t, snapshot, SidecarTeamRowDevices); devices.Count != 999 || testTeamRow(t, snapshot, SidecarTeamRowWaiting).Count != 999 {
			t.Fatalf("the last of the burst was lost: %+v", *devices)
		}
		t.Logf("a snapshot is %d B", byteCount)
		view.app.checkGiven()
	})
}
