//go:build !ios_extension

package sdk

// sidecar_team_sign_in_view_controller_perf_test.go -- what the Sign-in page
// costs: the Team's one read, a burst as a few calls, and silence while nothing
// changes.

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

func TestSidecarTeamSignInCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInSource()
		view := openTestTeamSignInView(t, ownerCtx, source)
		if source.factsCount != 1 || source.refreshCount != 0 {
			t.Fatalf("%d looks and %d reads to open", source.factsCount, source.refreshCount)
		}
		calls := view.app.calls()
		for i := range 1000 {
			source.read(func(facts *sidecarTeamFacts) {
				facts.signInFacts.providers = []SidecarTeamProviderRow{{Id: "one", Issuer: fmt.Sprintf("https://login-%d.example", i), ClientId: "client", AuthId: SidecarTeamAuthClientSecret}}
			})
		}
		snapshot := view.settled()
		if burst := view.app.calls() - calls; 4 < burst || snapshot.Providers.Len() != 1 || snapshot.Providers.Get(0).Issuer != "https://login-999.example" {
			t.Fatalf("%d calls for a burst", burst)
		}
		calls = view.app.calls()
		time.Sleep(time.Hour)
		synctest.Wait()
		if view.app.calls() != calls {
			t.Fatalf("%d calls with nothing changed", view.app.calls()-calls)
		}
	})
}
