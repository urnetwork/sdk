//go:build sidecar_alone

package alone

// paygo_test.go -- steps of the journeys in journey_paygo_test.go that need more than a journey may import.

import (
	"net/http"
	"net/url"
)

// Pay as you go as our site answers it to the person signed in there.
func (self *App) paygoAtSite() (meter Snapshot) {
	self.t.Helper()
	self.siteCall(http.MethodGet, "/compute/paygo", self.siteSignIn(), nil, &meter)
	return meter
}

// Our server looks at the network's balance, as it does every minute, and adds credit where the person lets it. Whether it did.
func (self *App) lookAtBalance() (added bool) {
	self.t.Helper()
	return self.world.ask(self.t, "/paygo/look", url.Values{"network_id": {self.NetworkId}}) == "charged"
}

// The card company bills what was added, once it comes to the amount that the person set.
func (self *App) billPaygo() {
	self.t.Helper()
	self.world.ask(self.t, "/paygo/bill", url.Values{})
}
