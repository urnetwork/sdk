//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_team_add_view_controller_perf_test.go -- what the ways into the Team
// cost: nothing is read to open them, and a key typed into a form costs the same
// whatever the Team has.

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
)

// It opens on the Team's last read.
func TestSidecarTeamAddOpensOnWhatIsHeld(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := newSidecarTeamAddViewController(ownerCtx, source, &testTeamMember{}, defaultSidecarTeamAddSettings())
		view.Start()
		view.OpenForm(SidecarTeamWayInvite)
		// no time passes
		synctest.Wait()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || snapshot.Form == nil || source.factsCount != 1 || source.refreshCount != 0 {
			t.Fatalf("read %q after %d looks and %d reads", snapshot.Read.State, source.factsCount, source.refreshCount)
		}
	})
}

// Typing is told as a few changes, and the last letter is among them.
func TestSidecarTeamAddTypingIsAFewCalls(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayInvite)
		calls := view.app.calls()
		for i := range 1000 {
			view.SetEmail(id, fmt.Sprintf("person-%d@example.invalid", i))
		}
		if form := view.form(); form.Email != "person-999@example.invalid" || !form.CanSend {
			t.Fatalf("the last letter was lost: %+v", form)
		}
		if burst := view.app.calls() - calls; 5 < burst || source.refreshCount != 0 {
			t.Fatalf("%d calls and %d reads for typing", burst, source.refreshCount)
		}
	})
}
