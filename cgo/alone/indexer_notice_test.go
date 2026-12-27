//go:build sidecar_alone

package alone

// indexer_notice_test.go -- steps of the journeys in journey_indexer_notice_test.go that need more than a journey may import.

import (
	"net/url"
	"testing"
)

func (self *World) colleagueTeam(t *testing.T) *colleagueTeam {
	t.Helper()
	team := &colleagueTeam{world: self}
	self.tell(t, "/colleague/team", url.Values{}, team)
	return team
}

// The Owner invites this person and lets their device in, by the number that it shows.
func (self *colleagueTeam) takeIn(app *App) {
	app.t.Helper()
	of := url.Values{"network_id": {self.NetworkId}}
	of.Set("address", app.Address)
	app.Join(self.world.ask(app.t, "/colleague/invite", of), &App{NetworkId: self.NetworkId})
	of.Set("number", app.AwaitWaiting())
	self.world.ask(app.t, "/colleague/let-in", of)
	app.AwaitOnline()
}

// The Owner sets the Team's mail up on a cloud computer.
func (self *colleagueTeam) startIndexer(app *App) (enclaveId string) {
	app.t.Helper()
	return self.world.ask(app.t, "/colleague/start-indexer", url.Values{"network_id": {self.NetworkId}})
}
