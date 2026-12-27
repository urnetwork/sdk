//go:build sidecar_alone

package alone

// storage_home_test.go -- the page that moves the storage, for the way back from our servers to the device in the person's hand.

import (
	"net/url"
	"slices"
	"strings"
)

// The paid month is over and nobody paid again: the app says so once it was opened again.
func (self *App) PlanRunsOut() {
	self.t.Helper()
	self.world.ask(self.t, "/plan/end", url.Values{"network_id": {self.NetworkId}})
	self.Restart()
	self.AwaitOnline()
	self.AwaitPlan("the plan's end", isFree)
}

// Brings the network's storage to this device, to the end.
func (self *App) BringStorageHome() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering(self.signs(), "storage", "home"); !strings.Contains(shown, "done: ") {
			self.t.Fatalf("ur doesn't bring the storage home: %s", shown)
		}
		return
	}
	page := self.Open("StorageMove")
	defer page.Close()
	page.Act("LookForHome")
	offer := page.Await("what comes home", func(page Snapshot) bool { return page.Bool("move.can_start") || page.Text("move.blocked_id") != "" })
	if !offer.Bool("move.can_start") {
		self.t.Fatalf("%s can't bring the storage home: %s", self.Name, offer)
	}
	page.Act("StartMove", offer.Number("move.plan_version"), "")
	end := page.Await("that it is here", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("move.step_id"))
	})
	if end.Text("move.step_id") != "done" {
		self.t.Fatalf("%s doesn't bring the storage home: %s", self.Name, end)
	}
}

// Waits until the page says that this device holds the network's storage, at least byteCount of it.
func (self *App) AwaitStoredHere(byteCount int64) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("saying that the data is here", func() bool {
			said := self.Ur("storage", "status")
			return strings.Contains(said, "store: ") && !strings.Contains(said, "URnetwork")
		})
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	page.Await("the data to be here", func(page Snapshot) bool {
		return page.Text("where.id") != "hosted" && page.Bool("where.holder_this") && float64(byteCount) <= page.Number("part.used_byte_count")
	})
}
