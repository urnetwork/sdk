//go:build sidecar_alone

package alone

// directory_test.go -- the Team's directory sync (DESIGN-UI.md, TM8): the company's directory tells our server who left, and
// their access ends at once. The person turns the sync on, gives the directory its token, and signs the removal that the
// directory can't sign.

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var (
	urSyncToken  = regexp.MustCompile(`shown once, for the IdP alone: (\S+)`)
	urSyncUrl    = regexp.MustCompile(`at the SCIM base URL (\S+);`)
	urSyncChange = regexp.MustCompile(`(?m) member_revoke \S+ member (\S+)$`)
)

// What the person gives the company's directory: where it finds the Team, and its token.
type companyDirectory struct {
	url   string
	token string
}

// The page of the Team's sign-in, with the question before act.
func (self *App) askOfSync(act string, open string) (page *View, asks Snapshot) {
	self.t.Helper()
	page = self.Open("TeamSignIn")
	page.Await("the directory sync", func(page Snapshot) bool { return page.Bool("sync_known") && page.Text("change_reason_id") == "" })
	page.Act(open)
	return page, page.Await("the question", func(page Snapshot) bool {
		return page.Text("sync.act_id") == act && page.Text("sync.state_id") == "confirm"
	})
}

func (self *App) confirmOfSync(page *View, asks Snapshot) (end Snapshot) {
	self.t.Helper()
	page.Act("ConfirmSync", asks.Number("sync.id"))
	end = page.Await("that it is done", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("sync.state_id"))
	})
	if end.Text("sync.state_id") != "done" {
		self.t.Fatalf("%s doesn't change the directory sync: %s", self.Name, end.Text("sync.error_id"))
	}
	return end
}

func (self *App) closeOfSync(page *View, asks Snapshot) (after Snapshot) {
	self.t.Helper()
	page.Act("CloseSync", asks.Number("sync.id"))
	return page.Await("no question", func(page Snapshot) bool { return page.at("sync") == nil })
}

// The person makes a token for the company's directory, which turns the sync on. The token is shown once. again says that the
// directory has one already, which ends with this.
func (self *App) StartDirectory(again bool) (of companyDirectory) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrSigningIn(nil, "admin", "scim-token", "issue")
		token, address := urSyncToken.FindStringSubmatch(shown), urSyncUrl.FindStringSubmatch(shown)
		if token == nil || address == nil {
			self.t.Fatal("ur makes no token for the directory")
		}
		return companyDirectory{url: address[1], token: token[1]}
	}
	page, asks := self.askOfSync("new_token", "OpenNewToken")
	defer page.Close()
	if asks.Bool("sync.ends_token") != again {
		self.t.Errorf("%s doesn't say whether the directory's token of now ends: %s", self.Name, asks)
	}
	end := self.confirmOfSync(page, asks)
	of = companyDirectory{url: end.Text("sync.url"), token: end.Text("sync.secret")}
	if of.url == "" || of.token == "" {
		self.t.Fatalf("%s makes no token for the directory", self.Name)
	}
	if self.closeOfSync(page, asks).shows(of.token) {
		self.t.Errorf("%s shows the token once more", self.Name)
	}
	page.Await("that the sync is on", func(page Snapshot) bool { return page.Bool("sync_on") })
	return of
}

// The person is asked whether to make a token, and says no.
func (self *App) LeaveDirectoryOff() {
	self.t.Helper()
	if self.ur != nil {
		self.urRefused("admin", "scim-token", "issue", "--device")
		return
	}
	page, asks := self.askOfSync("new_token", "OpenNewToken")
	defer page.Close()
	if self.closeOfSync(page, asks).Bool("sync_on") {
		self.t.Fatalf("%s turns the directory sync on after a no", self.Name)
	}
}

// The person turns the sync off, or says no to it.
func (self *App) EndDirectory(answer bool) {
	self.t.Helper()
	if self.ur != nil {
		if !answer {
			self.urRefused("admin", "scim-token", "remove", "--device")
		} else if shown := self.UrSigningIn(nil, "admin", "scim-token", "remove"); !strings.Contains(shown, "SCIM is off") {
			self.t.Fatalf("ur doesn't turn the directory sync off: %s", shown)
		}
		return
	}
	page, asks := self.askOfSync("turn_off", "OpenTurnOff")
	defer page.Close()
	if !answer {
		self.closeOfSync(page, asks)
		return
	}
	self.confirmOfSync(page, asks)
	page.Await("that the sync is off", func(page Snapshot) bool { return page.Bool("sync_known") && !page.Bool("sync_on") })
}

// The person says no to a command of ur on their other terminal.
func (self *App) urRefused(args ...string) {
	self.t.Helper()
	person := self.Person
	self.Person = func(ask Ask) bool { return false }
	defer func() { self.Person = person }()
	if shown, err := self.ur.enter(self.t.Context(), []typed{self.signingIn("admin")}, args...); err == nil {
		self.t.Fatalf("ur %s goes on after a no: %s", strings.Join(args, " "), shown)
	}
}

// One request of the company's directory, at the address that the person gave it.
func (self *App) askAsDirectory(of companyDirectory, method string, path string, args any, result any) (status int, said string) {
	self.t.Helper()
	at, err := url.Parse(of.url)
	if err != nil || at.Scheme != "https" || !strings.HasPrefix(at.Path, "/scim/") {
		self.t.Fatalf("no directory can use the address %q", of.url)
	}
	return self.siteAnswerTo(method, at.Path+path, of.token, args, result)
}

// Whether the directory gets in, and whom it finds under address.
func (self *App) directoryFinds(of companyDirectory, address string) (id string, active bool, status int) {
	self.t.Helper()
	found := struct {
		Resources []struct {
			Id     string `json:"id"`
			Active bool   `json:"active"`
		} `json:"Resources"`
	}{}
	query := url.Values{"filter": {`userName eq "` + address + `"`}}
	status, _ = self.askAsDirectory(of, http.MethodGet, "/Users?"+query.Encode(), nil, &found)
	if len(found.Resources) == 0 {
		return "", false, status
	}
	return found.Resources[0].Id, found.Resources[0].Active, status
}

// Somebody leaves the company: its directory turns them off, as directories do.
func (self *App) TurnOffInDirectory(of companyDirectory, member *App) {
	self.t.Helper()
	id, active, status := self.directoryFinds(of, member.Address)
	if id == "" || !active {
		self.t.Fatalf("the directory doesn't find %s in the Team: %d", member.Address, status)
	}
	user := struct {
		Active bool `json:"active"`
	}{Active: true}
	if status, said := self.askAsDirectory(of, http.MethodPatch, "/Users/"+id, map[string]any{
		"schemas":    []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []any{map[string]any{"op": "replace", "path": "active", "value": false}},
	}, &user); status != http.StatusOK || user.Active {
		self.t.Fatalf("the directory doesn't turn %s off: %d: %s", member.Address, status, said)
	}
}

// The page of the Team's people that says whose removals wait for a signature, once what it says of them is as is means. ur.io's
// (react Team.jsx, useListed) reads the server's list anew and hands it to the Worker, which holds it to the log; an app has
// both.
func (self *App) awaitOwed(page *View, what string, is func(owedMemberIds []string) bool) {
	self.t.Helper()
	if self.Name != "browser" {
		page.Await(what, func(page Snapshot) bool {
			return page.Text("read.state") == "content" && is(page.Texts("owed_member_ids"))
		})
		return
	}
	team := self.openOn("site", "Team")
	defer team.Close()
	said, listCount := "", 0
	self.Until(what, func() bool {
		// a list counts for those alone whom the Worker saw in the log before the list was read, which the second is sure of. What
		// the page says is of the list that it was given a round ago.
		if 2 <= listCount {
			if snapshot := page.Await("its people", func(page Snapshot) bool { return true }); is(snapshot.Texts("owed_member_ids")) {
				return true
			}
		}
		team.Act("Refresh")
		listed := ""
		if team.Read("ListedMembers", &listed); listed != "" && listed != said {
			page.Act("SayListed", listed)
			said = listed
			listCount += 1
		}
		return false
	})
}

// Somebody whom the directory turned off is still in the Team's signed log until a person who may signs it: the app tells them
// so, and they do. key is the Team's id of that person.
func (self *App) SignOwedRemoval(key string) {
	self.t.Helper()
	if self.ur != nil {
		told := false
		for _, line := range urSyncChange.FindAllStringSubmatch(self.UrSigningIn(nil, "admin", "scim-changes"), -1) {
			told = told || line[1] == key
		}
		if !told {
			self.t.Fatal("ur doesn't say whose removal waits for a signature")
		}
		if shown := self.UrSigningIn(self.signs(), "admin", "members", "remove", key); !strings.Contains(shown, "MemberRevoke landed") {
			self.t.Fatalf("ur doesn't sign the removal: %s", shown)
		}
		return
	}
	page := self.Open("TeamPeople")
	defer page.Close()
	owes := func(owedMemberIds []string) bool { return slices.Contains(owedMemberIds, key) }
	self.awaitOwed(page, "whose removal waits for a signature", owes)
	if self.Name == "browser" {
		result := self.Open("TeamMembership")
		defer result.Close()
		outcome, _ := self.decideSheet("team_remove", map[string]any{"member": key, "email": ""}, true)
		if end := result.Await("that it is done", func(page Snapshot) bool {
			return page.Text("kind_id") == "remove" && slices.Contains([]string{"done", "failed"}, page.Text("state_id"))
		}); end.Text("state_id") != "done" {
			self.t.Fatalf("the sheet ends with %s: %s", outcome, end)
		}
	} else {
		page.Act("OpenRemoval", key)
		asks := page.Await("what it does", func(page Snapshot) bool {
			return slices.Contains([]string{"confirm", "failed"}, page.Text("removal.state_id"))
		})
		if asks.Text("removal.state_id") == "failed" {
			self.t.Fatalf("%s can't sign the removal: %s", self.Name, asks.Text("removal.error_id"))
		}
		page.Act("ConfirmRemoval", asks.Number("removal.id"))
		if end := page.Await("that it is done", func(page Snapshot) bool {
			return slices.Contains([]string{"done", "failed"}, page.Text("removal.state_id"))
		}); end.Text("removal.error_id") != "" {
			self.t.Fatalf("%s doesn't sign the removal: %s", self.Name, end.Text("removal.error_id"))
		}
	}
	self.awaitOwed(page, "that no removal waits", func(owedMemberIds []string) bool { return !owes(owedMemberIds) })
}

// No removal waits for a signature.
func (self *App) requireNothingOwed() {
	self.t.Helper()
	if self.ur != nil {
		return
	}
	page := self.Open("TeamPeople")
	defer page.Close()
	self.awaitOwed(page, "that no removal waits", func(owedMemberIds []string) bool { return len(owedMemberIds) == 0 })
}
