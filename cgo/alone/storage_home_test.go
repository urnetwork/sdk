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
	page := self.startMove(func(page *View) Snapshot {
		page.Act("LookForHome")
		offer := page.Await("what comes home", func(page Snapshot) bool { return page.Bool("move.can_start") || page.Text("move.blocked_id") != "" })
		if !offer.Bool("move.can_start") {
			self.t.Fatalf("%s can't bring the storage home: %s", self.Name, offer)
		}
		return offer
	})
	defer page.Close()
	end := page.Await("that it is here", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("move.step_id"))
	})
	if end.Text("move.step_id") != "done" {
		self.t.Fatalf("%s doesn't bring the storage home: %s", self.Name, end)
	}
}

// The network's storage, with repository in it, is on this device, and another one of the person's uses it: second, of this kind. With no
// plan each device begins with a storage of its own, so second came in while the storage was with us, in a paid month that is over.
func (self *App) StorageHereFor(kind string, repository string) (second *App) {
	self.t.Helper()
	self.SignUp()
	self.Pay(Compute)
	self.SetUp()
	self.MakeRepository(repository)
	self.AwaitStored("hosted", 1)
	second = self.Beside(kind)
	second.SignIn(self)
	self.LetIn(second, second.AwaitWaiting())
	second.AwaitOnline()

	self.PlanRunsOut()
	self.BringStorageHome()
	self.AwaitStoredHere(1)
	second.Restart()
	second.AwaitOnline()
	second.AwaitRepository(repository)
	return second
}

// Moves the network's storage to the person's other device, to the end. That one fetches it by itself while its app is open.
func (self *App) MoveStorageTo(other *App) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering(self.signs(), "storage", "move"); !strings.Contains(shown, "done: ") {
			self.t.Fatalf("ur doesn't move the storage to the other device: %s", shown)
		}
		return
	}
	page := self.startMove(func(page *View) Snapshot {
		page.Act("LookForDevice")
		offer := page.Await("the other device", func(page Snapshot) bool {
			return len(page.List("move.places")) != 0 || page.Text("move.blocked_id") != ""
		})
		if self.Name == "browser" && offer.Text("move.blocked_id") == "program" {
			// it lists the devices once that program is there
			return offer
		}
		places := offer.List("move.places")
		if len(places) != 1 || places[0].Text("blocked_id") != "" {
			self.t.Fatalf("%s can't move the storage to %s: %s", self.Name, other.Name, offer)
		}
		page.Act("ChoosePlace", places[0].Text("key"))
		return page.Await("the choice", func(page Snapshot) bool {
			return page.Text("move.to.key") == places[0].Text("key") && page.Bool("move.can_start")
		})
	})
	defer page.Close()
	end := page.Await("that it is there", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("move.step_id"))
	})
	if end.Text("move.step_id") != "done" {
		self.t.Fatalf("%s doesn't move the storage to %s: %s", self.Name, other.Name, end)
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
