//go:build sidecar_alone

package alone

// limits_test.go -- steps of the journeys in journey_limits_test.go that need more than a journey may import.

import (
	"strconv"
	"strings"
)

// The person asks for one more public name and says yes, and it ends at the limit.
func (self *App) requireAddressLimit(computer *App, port int, name string, limit addressLimit) {
	self.t.Helper()
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), []typed{self.unlocking(true)}, "bridge", "public-tls", name+":127.0.0.1:"+strconv.Itoa(port), "--audience=public", "--expires=1h")
		if err == nil || !strings.Contains(shown, "Public addresses in use: 1 of 1. "+limit.says) || strings.Contains(shown, "tls_endpoints") {
			self.t.Fatalf("ur doesn't say the limit of public addresses (%v): %s", err, shown)
		}
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	host := self.askForName(names, port, name, "public")
	self.Approve("publish", host)
	row := names.Await("the name to end", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return row != nil && (row.Text("state_id") == "ended" || row.Text("state_id") == "open")
	}).Row("names", "host", host)
	if row.Text("state_id") != "ended" || row.Text("ended_id") != "limit" {
		self.t.Fatalf("%s: one name more than the plan has is %s", self.Name, row)
	}
	self.requireLimit("the public addresses", row, "limit", Limit{fact: "limit_fact_addresses", help: limit.help, offer: limit.offer, used: 1, limit: 1})
	if (row.Number("limit.until_millis") != 0) != (limit.offer == "") {
		self.t.Errorf("%s says that the limit ends at %f", self.Name, row.Number("limit.until_millis"))
	}
}
