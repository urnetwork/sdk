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

// Nobody paid for the company any more, so our servers take no more of its files.
func (self *App) TeamRunsOut() {
	self.t.Helper()
	self.world.ask(self.t, "/plan/end", url.Values{"network_id": {self.NetworkId}})
	self.Until("read-only for our servers", func() bool { return !self.storesMore() })
	self.Restart()
	self.AwaitOnline()
}

// Brings the network's storage to this device, to the end.
func (self *App) BringStorageHome() {
	self.t.Helper()
	self.bringStorageHome(false)
}

// The same where a colleague's own device has a part of it to move: both the question and the end name that.
func (self *App) BringStorageHomeWithout(colleague *App) {
	self.t.Helper()
	self.bringStorageHome(true)
}

// That a page names a colleague whose folders stay, or none.
func namesWhoStays(page Snapshot) bool {
	return slices.ContainsFunc(page.List("move.lines"), func(line Snapshot) bool {
		return strings.HasPrefix(line.Text("word_id"), "storage_stays_people")
	})
}

func (self *App) bringStorageHome(stays bool) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering(self.signs(), "storage", "home")
		if !strings.Contains(shown, "done: ") || strings.Contains(shown, "What only its owner can move stays with URnetwork") != stays {
			self.t.Fatalf("ur doesn't bring the storage home, somebody's folders stay %t: %s", stays, shown)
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
	if namesWhoStays(offer) != stays {
		self.t.Fatalf("%s doesn't say before the yes that somebody's folders stay %t: %s", self.Name, stays, offer)
	}
	page.Act("StartMove", offer.Number("move.plan_version"), "")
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

// Waits until the colleague's own device has brought what the move left to them: the page names nobody any more.
func (self *App) AwaitFollowed(colleague *App) {
	self.t.Helper()
	if self.ur != nil {
		// its list names the colleague's folders only once they are here
		return
	}
	page := self.Open("StorageMove")
	defer page.Close()
	page.Await("what "+colleague.kind+" brings", func(page Snapshot) bool {
		return page.Text("move.step_id") == "done" && !namesWhoStays(page)
	})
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
	page := self.Open("StorageMove")
	defer page.Close()
	page.Act("LookForDevice")
	offer := page.Await("the other device", func(page Snapshot) bool {
		return len(page.List("move.places")) != 0 || page.Text("move.blocked_id") != ""
	})
	places := offer.List("move.places")
	if len(places) != 1 || places[0].Text("blocked_id") != "" {
		self.t.Fatalf("%s can't move the storage to %s: %s", self.Name, other.Name, offer)
	}
	page.Act("ChoosePlace", places[0].Text("key"))
	offer = page.Await("the choice", func(page Snapshot) bool {
		return page.Text("move.to.key") == places[0].Text("key") && page.Bool("move.can_start")
	})
	page.Act("StartMove", offer.Number("move.plan_version"), "")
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
