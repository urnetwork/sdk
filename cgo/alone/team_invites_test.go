//go:build sidecar_alone

package alone

// team_invites_test.go -- a Team's open invitations (DESIGN-UI.md's TM2, owner decision 1452): each app lists them and takes one
// back. A link is shown once, when it is made, and never in that list.

import (
	"regexp"
	"slices"
	"strings"
)

// The key of the open invitation to address, "" for none. ur's list is read once, on the person's word.
func (self *App) openInvitation(address string, role string) (key string) {
	self.t.Helper()
	if self.ur == nil {
		self.t.Fatal("only ur reads the list as text")
	}
	shown := self.UrSigningIn(nil, "admin", "members", "invites")
	line := regexp.MustCompile(`(?m)^(\S+)  ` + regexp.QuoteMeta(address) + `  as (.+), until `).FindStringSubmatch(shown)
	if line == nil {
		return ""
	}
	if line[2] != role {
		self.t.Errorf("ur says that %s is invited as %s, not as %s", address, line[2], role)
	}
	return line[1]
}

// The person reads who is invited, and takes the invitation to address back, or says no at the question. link is what no list
// may show again.
func (self *App) TakeInvitationBack(address string, role string, link string, answer bool) {
	self.t.Helper()
	if self.ur != nil {
		key := self.openInvitation(address, role)
		if key == "" {
			self.t.Fatalf("ur doesn't list the invitation to %s", address)
		}
		if answer {
			self.UrSigningIn(nil, "admin", "members", "uninvite", key)
			return
		}
		person := self.Person
		self.Person = func(ask Ask) bool { return ask.Kind != "consent" }
		_, err := self.UrTrySigningIn(nil, "admin", "members", "uninvite", key)
		self.Person = person
		if err == nil {
			self.t.Fatal("ur takes an invitation back without the yes")
		}
		if self.openInvitation(address, role) != key {
			self.t.Fatalf("the invitation to %s is gone after a no", address)
		}
		return
	}
	page := self.Open("TeamInvites")
	defer page.Close()
	list := page.Await("the open invitations", func(page Snapshot) bool { return page.Row("rows", "email", address) != nil })
	row := list.Row("rows", "email", address)
	if row.Text("role_id") != role || !row.Bool("mine") || row.Number("expire_millis") == 0 {
		self.t.Errorf("%s lists the invitation to %s with other facts: %s", self.Name, address, row)
	}
	if list.shows(link) {
		self.t.Errorf("%s shows an invitation's link in the list", self.Name)
	}
	page.Act("OpenTakeBack", row.Text("key"))
	asks := page.Await("the question", func(page Snapshot) bool { return page.Text("take_back.state_id") == "confirm" })
	if asks.Text("take_back.email") != address {
		self.t.Errorf("%s asks about another invitation: %s", self.Name, asks)
	}
	if !answer {
		page.Act("CancelTakeBack", asks.Number("take_back.id"))
		page.Await("no question, and the invitation as it was", func(page Snapshot) bool {
			return page.at("take_back") == nil && page.Row("rows", "email", address) != nil
		})
		return
	}
	page.Act("ConfirmTakeBack", asks.Number("take_back.id"))
	end := page.Await("that it is taken back", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("take_back.state_id"))
	})
	if end.Text("take_back.state_id") != "done" {
		self.t.Fatalf("%s doesn't take an invitation back: %s", self.Name, end)
	}
}

// The list, read anew, has no invitation to address: it was taken back, or its person joined.
func (self *App) AwaitNoInvitation(address string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrSigningIn(nil, "admin", "members", "invites"); strings.Contains(shown, address) {
			self.t.Fatalf("ur still lists the invitation to %s: %s", address, shown)
		}
		return
	}
	page := self.Open("TeamInvites")
	defer page.Close()
	page.Await("a list without that invitation", func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("read.state")) && page.Row("rows", "email", address) == nil
	})
}
