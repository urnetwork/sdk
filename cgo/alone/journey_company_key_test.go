//go:build sidecar_alone

package alone

// journey_company_key_test.go -- a Team whose company's provider takes a signed key and gives no secret, from each app (row
// team-sign-in of plan/w8/EVERY-APP.md; DESIGN-UI.md's TM8, DESIGN.md §7.6).

import (
	"strings"
	"testing"
)

// The Owner makes the Team's key, gives its public half to the provider, and the company's people come in. A new key takes over
// without a sign-in that fails: the old one signs until the provider has the new one and the Owner switches.
func TestJourneySignsInWithTheTeamsKey(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		domain := companyDomain(app)
		app.signUpAt(domain)
		app.GetIn()
		app.makeTeam()
		app.world.serveDomain(t, domain, app.addDomain(domain))
		app.verifyDomain(domain)
		of, first := app.ConnectCompanyByKey()
		name, _, _ := strings.Cut(app.Address, "@")
		app.world.hire(t, name, app.Address)
		comesIn := func(when string, comes bool) {
			t.Helper()
			if end := app.signInThroughCompanyOnSite(app.Address, name); (end.state == "done") != comes || end.state == "none" {
				t.Fatalf("%s: a sign-in through %s's company ends with %q", when, app.Name, end.state)
			}
		}
		comesIn("with the first key", true)
		second := app.NewTeamKey(first)
		comesIn("with a new key that the provider doesn't have", true)
		app.UseTeamKey(false)
		comesIn("after the Owner's no", true)
		// the provider takes the new key alone, and the Team signs with the old one still
		app.world.giveCompanyKeys(t, of, second)
		comesIn("before the switch", false)
		app.UseTeamKey(true)
		comesIn("with the new key", true)
		app.Restart()
		app.AwaitOnline()
		comesIn("after a restart", true)
	})
}
