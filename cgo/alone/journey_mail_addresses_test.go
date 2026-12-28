//go:build sidecar_alone

package alone

import (
	"slices"
	"strings"
	"testing"
)

// What the app shows of the person's addresses: each inbox, group and category by its address (B1).
func (self *App) addresses() []string {
	self.t.Helper()
	if self.ur != nil {
		addresses, logins := []string{}, strings.Fields(self.Ur("burner", "logins"))
		for _, word := range strings.Fields(self.Ur("mail", "address", "ls")) {
			if strings.Contains(word, "@") {
				addresses = append(addresses, word)
			}
		}
		for _, line := range strings.Split(self.Ur("burner", "ls"), "\n") {
			// its state and its label, whose address its login has
			if fields := strings.Fields(line); 1 < len(fields) && fields[0] == "live" {
				at := slices.IndexFunc(logins, func(word string) bool { return strings.Contains(word, "@"+fields[1]+".") })
				if at < 0 {
					self.t.Fatalf("ur shows no address of the category %s", fields[1])
				}
				addresses = append(addresses, logins[at])
			}
		}
		return addresses
	}
	home := self.Open("BurnerHome")
	defer home.Close()
	page := home.Await("its addresses", func(page Snapshot) bool { return page.Text("body") != "" && contentIs(page) })
	addresses := []string{}
	for _, list := range []string{"inboxes", "groups", "categories"} {
		for _, row := range page.List(list) {
			if row.Text("kind") == "all" {
				// "All inboxes", above them
				continue
			}
			addresses = append(addresses, row.Text("address"))
		}
	}
	return addresses
}

func (self *App) requireAddress(address string, there bool) {
	self.t.Helper()
	if addresses := self.addresses(); slices.Contains(addresses, address) != there {
		self.t.Fatalf("%s should have %s: %t. It has %q", self.Name, address, there, addresses)
	}
}

// Mail is turned on with the first address, and the person makes one more, a group and a category; what they refuse is never made
// (DESIGN-UI.md B2, B4, B5, B9, B16; gate.txt rows 8 and 9). A no ends its one request: they press again for the same address, and
// their yes to the new one removes it (owner decision 1482). What they removed stays gone, and the rest is there, after a restart.
func TestJourneyMakesMailAddresses(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		first := app.MakeAddress("dana")
		_, domain, _ := strings.Cut(first, "@")

		second := app.MakeAddress("sam")
		app.RemoveAddress(second, no)
		app.requireAddress(second, true)
		app.RemoveAddress(second, yes)
		app.requireAddress(second, false)
		app.RefuseCategory("tickets.example")
		_, category := app.MakeCategory("shop.example")
		group := app.MakeGroup("family")
		if want := "family@" + domain; group != want {
			t.Fatalf("%s makes the group %s, not %s", app.Name, group, want)
		}
		made := []string{first, category, group}
		for _, address := range made {
			app.requireAddress(address, true)
		}
		app.Restart()
		app.AwaitOnline()
		addresses := app.addresses()
		slices.Sort(addresses)
		slices.Sort(made)
		if !slices.Equal(addresses, made) {
			t.Fatalf("%s has %q after a restart, not %q", app.Name, addresses, made)
		}
	})
}

// With "Send when approved" on, the yes makes the address by itself (B2, B9), and a no makes none.
func TestJourneyMakesAnAddressWhenApproved(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		if app.ur != nil {
			// ur's own way: the yes is asked in the command
			app.requireAddress(app.MakeAddress("dana"), true)
			return
		}
		home := app.openMail()
		home.Act("SetSendWhenApproved", true)
		ask := func(name string) {
			home.Act("EditName", name)
			home.Await("the name", func(page Snapshot) bool {
				return page.Text("create.text") == name && page.Bool("create.can_create") && page.Bool("send_when_approved")
			})
			home.Act("CreateAddress")
			home.Await("the wait for the person", func(page Snapshot) bool { return page.Text("create.result") == "on_approval" })
		}
		ask("sam")
		app.Refuse("alias_create", "sam")
		home.Await("the no", func(page Snapshot) bool { return page.Text("create.result") == "refused" })
		ask("dana")
		app.Approve("alias_create", "dana")
		home.Await("the address", func(page Snapshot) bool {
			return slices.ContainsFunc(page.List("inboxes"), func(row Snapshot) bool { return strings.HasPrefix(row.Text("address"), "dana@") })
		})
		if addresses := app.addresses(); len(addresses) != 1 {
			t.Fatalf("%s has %q", app.Name, addresses)
		}
	})
}

// The person removes an address of theirs (B16), and then says yes or no to it.
func (self *App) RemoveAddress(address string, decision string) {
	self.t.Helper()
	if self.ur != nil {
		answers := []typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(decision == yes)}
		if shown, err := self.ur.enter(self.t.Context(), answers, "mail", "address", "rm", address); (err == nil) != (decision == yes) {
			self.t.Fatalf("ur mail address rm after a %s: %v: %s", decision, err, shown)
		}
		return
	}
	page := self.Open("MailInboxEdit")
	defer page.Close()
	page.Act("ShowInbox", address)
	page.Await("the inbox", func(page Snapshot) bool { return page.Text("address") == address && page.Bool("can_delete") })
	act := self.refusing
	if decision == yes {
		act = func(page *View, action string, shows string, begin func(), at func(page Snapshot) string) {
			self.t.Helper()
			self.approving(page, action, shows, begin, at)
		}
	}
	act(page, "alias_delete", address, func() { page.Act("Delete", address) }, func(page Snapshot) string {
		if page.Bool("deleted") {
			return "done"
		}
		return taskAt(page, "task")
	})
}

// The person says no to a category: it is not made, now or later.
func (self *App) RefuseCategory(site string) {
	self.t.Helper()
	before := self.addresses()
	if self.ur != nil {
		self.urRefusing("alias_create", nil, "burner", "create", site)
	} else {
		page := self.Open("NewCategory")
		defer page.Close()
		page.Act("EditSite", site)
		page.Await("Create", func(page Snapshot) bool { return page.Bool("can_create") })
		name, _, _ := strings.Cut(site, ".")
		self.refusing(page, "alias_create", name, func() { page.Act("Create") }, func(page Snapshot) string {
			if page.Text("created.label") != "" {
				return "done"
			}
			return taskAt(page, "task")
		})
	}
	if after := self.addresses(); len(after) != len(before) {
		self.t.Fatalf("%s has %q after its person's no, and had %q", self.Name, after, before)
	}
}

// A group of the network's, whose people share its mail (B4).
func (self *App) MakeGroup(name string) string {
	self.t.Helper()
	if self.ur != nil {
		shown := self.urApproving(name, []typed{{prompt: "[y/N] ", answer: "y"}}, "id", "group-create", name)
		for _, word := range strings.Fields(self.Ur("mail", "address", "ls")) {
			if strings.HasPrefix(word, name+"@") {
				return word
			}
		}
		self.t.Fatalf("ur lists no group after %s", shown)
	}
	page := self.Open("NewGroup")
	defer page.Close()
	page.Act("EditAddress", name)
	page.Await("Create", func(page Snapshot) bool { return page.Bool("can_create") })
	made := self.approving(page, "alias_create", name, func() { page.Act("Create") }, func(page Snapshot) string {
		if page.Text("created.address") != "" {
			return "done"
		}
		if page.Text("form.result") != "" && !page.Bool("form.creating") {
			return page.Text("form.result")
		}
		return ""
	})
	return made.Text("created.address")
}
