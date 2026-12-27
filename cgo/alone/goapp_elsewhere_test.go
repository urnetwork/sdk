//go:build sidecar_alone

package alone

// goapp_elsewhere_test.go -- a Go app on another device of the person's: started there, its log read from here, and stopped.

import (
	"slices"
	"strings"
)

// Run on another device, or Keep running on: the person picks computer, reads what it may do, and says yes.
func (self *goApp) RunOn(computer *App) {
	self.app.t.Helper()
	self.page.Await("Run on another device", func(page Snapshot) bool { return page.Bool("can_run_on") })
	self.page.Act("OpenPlaces", true)
	id := computer.sidecarId()
	self.page.Await("the computer among the places", func(page Snapshot) bool {
		row := page.Row("places.places", "device_id", id)
		return row != nil && row.Bool("can_pick")
	})
	self.page.Act("PickPlace", id)
	card := self.page.Await("Run on it", func(page Snapshot) bool { return page.Bool("places.can_run_on") })
	if !card.Bool("places.runs_here") && card.Text("places.review.digest") == "" {
		self.app.t.Errorf("%s starts a file that has never run and doesn't say what it may do: %s", self.app.Name, card)
	}
	self.page.Act("RunOn", id, card.Text("places.digest"))
	self.page.Await("its start there", func(page Snapshot) bool {
		if id := page.Text("error_id"); id != "" {
			self.app.t.Fatalf("%s doesn't start it there: %s %s", self.app.Name, id, page.Text("error_text"))
		}
		return page.Text("starting_device_id") == "" && self.runOf(page, computer).Text("state_id") == "running"
	})
}

func (self *goApp) runOf(page Snapshot, computer *App) Snapshot {
	return page.Row("runs", "device_id", computer.sidecarId())
}

// Its log on computer, once it holds line. Once the computer is off, isOff, that is said with the time.
func (self *goApp) AwaitLogOn(computer *App, line string, isOff bool) {
	self.app.t.Helper()
	log := self.app.Open("GoAppLog", self.key)
	defer log.Close()
	log.Act("SetDevice", computer.sidecarId())
	log.Await("the line "+line+" of the other computer", func(page Snapshot) bool {
		return (0 < page.Number("as_of_millis")) == isOff && slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool { return strings.Contains(row.Text("text"), line) })
	})
}

// Stops it on computer, from here.
func (self *goApp) StopOn(computer *App) {
	self.app.t.Helper()
	self.page.Act("StopGoApp", computer.sidecarId())
	self.page.Await("its end there", func(page Snapshot) bool { return self.runOf(page, computer).Text("state_id") == "stopped" })
}

// The other computer of the person's with nothing but ur on it, where a program goes on while this app is closed.
func (self *App) computerForGoApps() *App {
	self.t.Helper()
	computer := self.Beside("ur")
	computer.SignIn(self)
	self.LetIn(computer, computer.AwaitWaiting())
	computer.AwaitOnline()
	return computer
}
