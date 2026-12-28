//go:build sidecar_alone

package alone

// team_test.go -- what the people of a Team do in their apps: make and pay it, invite, join, change what somebody may do, and
// sign what waits. Each person has one app and no other device.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The page of the Team's plan, once it says what the plan costs, or why it isn't sold here now.
func (self *App) openTeamOffer() (page *View, offer Snapshot) {
	self.t.Helper()
	page = self.Open("SidecarTeamPlan")
	if self.sellsInStore() {
		self.answerStore(page)
	}
	return page, page.Await("the plan's price and button", func(page Snapshot) bool {
		return page.Text("read.state") == "content" && (page.Text("button.state") == "ready" || page.Text("button.reason") != "")
	})
}

// The person makes their network a Team on the app's own page and pays on the page that it opens. The network is new: one whose
// devices hold its storage moves that first, as the page has them do.
func (self *App) BuyTeam() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAsPerson([]typed{urNo}, "admin", "team", "create", "--seats=3"); !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur makes a Team without the yes: %s", shown)
		}
		shown := self.UrAsPerson([]typed{urYes, {prompt: "the payment page", does: func(shown string) bool {
			if !strings.Contains(shown, "Waiting for the payment.") {
				return false
			}
			self.world.payTeam(self.t, self.NetworkId)
			return true
		}}}, "admin", "team", "create", "--seats=3")
		if !strings.Contains(shown, "Paid. The Team plan is on.") {
			self.t.Fatalf("ur doesn't see that the Team is paid: %s", shown)
		}
		return
	}
	moves := self.moveSettingsForTeam()
	self.buyOfferedTeam()
	if moves {
		self.awaitFilesOfTeam()
	}
}

// What comes before a Team is paid. A network whose device holds its storage moves its settings and its list of devices to us
// first, and its files stay on the device until the payment has come. Says whether it was one.
func (self *App) moveSettingsForTeam() (moves bool) {
	self.t.Helper()
	if self.Name == "windows" || self.Name == "linux" || self.Name == "browser" {
		// a desktop's or a browser's person adds it themselves, after they have paid
		return false
	}
	// the app takes the device into the network by itself, and from then on its storage counts as the device's
	standing := self.awaitStanding("to be set up, or to offer it", func(standing Snapshot) bool { return isOnline(standing) || isSetUpDue(standing) })
	page, offer := self.openTeamOffer()
	page.Close()
	if offer.Text("button.reason") != "own_storage" {
		return false
	}
	if offer.Text("button.act") != "move_storage" || offer.Text("button.state") != "ready" {
		self.t.Fatalf("%s sells no Team to a device with a storage of its own, and moves none: %s", self.Name, offer)
	}
	if !isOnline(standing) {
		self.setUpWithoutCode()
	}
	move := self.startStorageMove("LookForTeam")
	defer move.Close()
	move.awaitMove("that the settings moved", "unpaid")
	return true
}

// The Team is paid, and the files follow the settings by themselves.
func (self *App) awaitFilesOfTeam() {
	self.t.Helper()
	move := self.Open("StorageMove")
	defer move.Close()
	move.Act("LookForTeam")
	move.awaitMove("that the files followed the payment", "done")
}

func (self *App) buyOfferedTeam() {
	self.t.Helper()
	page, offer := self.openTeamOffer()
	defer page.Close()
	if offer.Text("button.act") != "buy_plan" || offer.Text("button.state") != "ready" {
		self.t.Fatalf("%s sells no Team: %s", self.Name, offer)
	}
	if len(offer.List("terms")) == 0 || len(offer.List("notes")) == 0 {
		self.t.Errorf("%s doesn't say what a Team costs and what changes: %s", self.Name, offer)
	}
	if self.sellsInStore() {
		self.buyInStore(page)
		return
	}
	page.Act("Proceed", offer.Text("button.offer_id"))
	opens := page.Await("the payment page", func(page Snapshot) bool {
		return len(page.List("handoffs")) != 0 || page.Text("purchase.error_id") != ""
	})
	if len(opens.List("handoffs")) == 0 || opens.List("handoffs")[0].Text("kind") != "open_url" || opens.List("handoffs")[0].Text("url") == "" {
		self.t.Fatalf("%s opens no payment page: %s", self.Name, opens)
	}
	var taken bool
	if page.Read("TakeHandoff", &taken, opens.List("handoffs")[0].Number("handoff_id")); !taken {
		self.t.Fatalf("%s doesn't open the payment page", self.Name)
	}
	self.world.payTeam(self.t, self.NetworkId)
	page.Act("Refresh")
	paid := page.Await("that it is paid", func(page Snapshot) bool { return page.Text("purchase.state_id") == "done" || page.Bool("plan_on") })
	if self.Name == "browser" {
		if byJwt := paid.Text("by_jwt"); byJwt != "" {
			self.must(&request{Op: "enter", Args: []any{byJwt}})
		}
	}
}

// What the app asks the store or the person, once it asks it.
func (self *App) takeHandoff(page *View, kind string) (handoff Snapshot) {
	self.t.Helper()
	page.Await("the app to go on with "+kind, func(page Snapshot) bool {
		handoff = page.Row("handoffs", "kind", kind)
		return handoff != nil
	})
	var taken bool
	if page.Read("TakeHandoff", &taken, handoff.Number("handoff_id")); !taken {
		self.t.Fatalf("%s doesn't take %s", self.Name, kind)
	}
	return handoff
}

// The store tells the app what the Team costs there.
func (self *App) answerStore(page *View) {
	self.t.Helper()
	asked := self.takeHandoff(page, "read_store").Number("handoff_id")
	for _, productId := range []string{"team.seats3.monthly", "team.seats3.yearly"} {
		page.Act("StoreProduct", asked, productId, askWorld[string](self.t, self.world, "/app-store/price", url.Values{"product_id": {productId}}))
	}
	page.Act("HandoffDone", asked, "read_store", "done")
}

// The person closes the store's sheet, which buys nothing, and then buys there.
func (self *App) buyInStore(page *View) {
	self.t.Helper()
	proceed := func() Snapshot {
		self.t.Helper()
		offer := page.Await("the button", func(page Snapshot) bool {
			return page.Text("button.state") == "ready" && page.Text("button.act") == "buy_plan"
		})
		page.Act("Proceed", offer.Text("button.offer_id"))
		return self.takeHandoff(page, "buy_in_store")
	}
	page.Act("HandoffDone", proceed().Number("handoff_id"), "buy_in_store", "cancelled")
	page.Await("that nothing was paid", func(page Snapshot) bool { return page.Text("purchase.state_id") == "not_paid" && !page.Bool("plan_on") })

	sheet := proceed()
	if sheet.Text("account_id") != self.NetworkId {
		self.t.Fatalf("%s buys for %s, not for %s", self.Name, sheet.Text("account_id"), self.NetworkId)
	}
	productId := sheet.Text("product_id")
	bought := askWorld[*storePurchase](self.t, self.world, "/app-store/buy",
		url.Values{"product_id": {productId}, "account_id": {self.NetworkId}, "store": {self.store()}})
	self.reportToPage(page, bought, map[string]string{"product_id": productId})
	page.Act("HandoffDone", sheet.Number("handoff_id"), "buy_in_store", "done")
	// the purchase is finished in the store only once our server has it
	done := map[string]string{"apple": "finish", "google": "acknowledge"}[self.store()]
	finish := self.takeHandoff(page, done)
	if finish.Text("proof_id") != bought.Id {
		self.t.Fatalf("%s finishes another purchase: %s", self.Name, finish)
	}
	page.Act("HandoffDone", finish.Number("handoff_id"), done, "done")
	page.Await("that the Team is on", func(page Snapshot) bool { return page.Text("purchase.state_id") == "done" || page.Bool("plan_on") })
}

// The person's new account becomes a Team with this device as its first. In the apps that sell none
// (TestJourneyMakesATeam says which), they do it on our site before the set-up.
func (self *App) StartTeam() (words []string) {
	self.t.Helper()
	self.SignUp()
	return self.makeTeam()
}

// The rest of StartTeam, for a person who is signed in.
func (self *App) makeTeam() (words []string) {
	self.t.Helper()
	self.BuyTeam()
	words = self.SetUp()
	self.AddApprovalKey()
	return words
}

// The app of the other person in a journey where it only stands beside this one: what it can't do would say nothing of this app.
func (self *App) colleague() string {
	if self.Name == "linux" {
		return "android"
	}
	return "linux"
}

// What ur asks before it signs: a yes, and the computer's unlock where the network's log needs one.
func (self *App) signs() []typed {
	self.t.Helper()
	unlock := self.unlocking(true)
	unlock.optional = true
	return []typed{{prompt: "[y/N] ", answer: "y"}, unlock}
}

var invitationPattern = regexp.MustCompile(`\S*ur-invite-\S+`)

// The person invites somebody by their address, and gets the invitation to send.
func (self *App) Invite(address string, role string) (invitation string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrSigningIn(nil, "admin", "members", "invite", address, "--role="+role)
		if invitation = invitationPattern.FindString(shown); invitation == "" {
			self.t.Fatalf("ur shows no invitation: %s", shown)
		}
		return invitation
	}
	if self.Name == "browser" {
		return self.inviteInSheet(address, role)
	}
	page := self.Open("TeamAdd")
	defer page.Close()
	ways := page.Await("the ways to add somebody", func(page Snapshot) bool { return len(page.List("ways")) != 0 })
	if way := ways.Row("ways", "id", "invite"); way == nil || way.Text("reason_id") != "" {
		self.t.Fatalf("%s can't invite: %s", self.Name, ways)
	}
	page.Act("OpenForm", "invite")
	id := page.Await("the form", func(page Snapshot) bool { return page.Text("form.state_id") == "edit" }).Number("form.id")
	page.Act("SetEmail", id, address)
	page.Act("SetRole", id, role)
	page.Await("that it can be sent", func(page Snapshot) bool { return page.Bool("form.can_send") && page.Text("form.role_id") == role })
	page.Act("Send", id)
	end := page.Await("the invitation", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("form.state_id"))
	})
	if invitation = end.Text("form.secret"); invitation == "" {
		self.t.Fatalf("%s makes no invitation: %s", self.Name, end)
	}
	return invitation
}

// ur.io's page names whom and as what. The sheet of the key origin says it again, takes the yes, and alone has the invitation.
func (self *App) inviteInSheet(address string, role string) (invitation string) {
	self.t.Helper()
	page := self.Open("TeamMembership")
	defer page.Close()
	outcome, shown := self.decideSheet("team_invite", map[string]any{"email": address, "role": role, "days": 7}, true)
	if !strings.Contains(shown, address) {
		self.t.Errorf("the sheet doesn't say whom it invites: %s", shown)
	}
	end := page.Await("that the invitation is made", func(page Snapshot) bool {
		return page.Text("kind_id") == "invite" && slices.Contains([]string{"done", "failed"}, page.Text("state_id"))
	})
	if outcome != "decided" || !end.Bool("link_ready") {
		self.t.Fatalf("%s makes no invitation (%s): %s", self.Name, outcome, end)
	}
	if err := json.Unmarshal(self.must(&request{Op: "invite_link"}), &invitation); err != nil || invitation == "" {
		self.t.Fatalf("%s shows no invitation: %v", self.Name, err)
	}
	if left := page.Await("the page after it", func(Snapshot) bool { return true }); left.shows(invitation) {
		self.t.Errorf("%s hands the invitation to its page", self.Name)
	}
	return invitation
}

// Lays the key origin's own sheet name over ur.io's page, and gives the person's yes or no to what stands there.
func (self *App) decideSheet(name string, args map[string]any, yes bool) (outcome string, shown string) {
	self.t.Helper()
	decided := struct {
		Outcome string `json:"outcome"`
		Shown   string `json:"shown"`
	}{}
	if err := json.Unmarshal(self.must(&request{Op: "decide_sheet", Name: name, Args: []any{args}, Yes: yes}), &decided); err != nil {
		self.t.Fatal(err)
	}
	return decided.Outcome, decided.Shown
}

// The page says which Team the invitation is for before the person joins. One that is good no more is refused there, and nothing is sent.
func (self *App) join(invitation string) (page *View, joined Snapshot) {
	self.t.Helper()
	page = self.Open("SidecarTeamJoin")
	page.Act("SetInvite", invitation)
	read := page.Await("what the invitation is for", func(page Snapshot) bool {
		return page.Bool("can_join") || page.Text("invitation.state_id") == "refused"
	})
	if !read.Bool("can_join") {
		return page, read
	}
	if read.Text("invitation.team_name") == "" || read.Text("invitation.role_id") == "" {
		self.t.Fatalf("%s doesn't say what the invitation is for: %s", self.Name, read)
	}
	page.Act("Join", invitation)
	return page, page.Await("that they joined", func(page Snapshot) bool { return slices.Contains([]string{"done", "failed"}, page.Text("state_id")) })
}

// An invitation that is somebody else's, or was taken back, lets this person in nowhere.
func (self *App) JoinInVain(invitation string) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.UrTrySigningIn(nil, "login", "--invite="+invitation); err == nil {
			self.t.Fatalf("ur joins with an invitation that isn't good for this person: %s", shown)
		}
		return
	}
	page, joined := self.join(invitation)
	defer page.Close()
	if joined.Text("state_id") != "failed" && joined.Text("invitation.state_id") != "refused" {
		self.t.Fatalf("%s joins with an invitation that isn't good for this person: %s", self.Name, joined)
	}
}

// The invited person joins with their own account, and their device asks to be let in.
func (self *App) Join(invitation string, team *App) {
	self.t.Helper()
	if self.ur != nil {
		self.ur.network = ""
		self.UrSigningIn(nil, "login", "--invite="+invitation)
		self.NetworkId = team.NetworkId
		return
	}
	page, joined := self.join(invitation)
	if joined.Text("state_id") != "done" {
		self.t.Fatalf("%s doesn't join: %s", self.Name, joined)
	}
	page.Act("OpenTeam")
	opened := page.Await("the Team's sign-in", func(page Snapshot) bool {
		return page.Text("opening.by_jwt") != "" || page.Text("opening.error_id") != ""
	})
	if opened.Text("opening.by_jwt") == "" {
		self.t.Fatalf("%s doesn't open the Team: %s", self.Name, opened)
	}
	page.Close()
	self.EnterNetwork(opened.Text("opening.by_jwt"))
	self.NetworkId = team.NetworkId

	// the app asks with the invitation once it is in the Team (android MainApplication.kt: switchNetwork)
	if isNotPaired(self.awaitStanding("to wait for the Team", isWaitingToAsk)) {
		// Windows' and Linux's app has that page on the one of a computer that waits, once its person had it set up
		self.must(&request{Op: "act", On: "app", Name: "Pair"})
		self.awaitStanding("to wait", isWaiting)
	}
	page = self.Open("TeamAsk")
	page.Act("SetInvite", invitation)
	ready := page.Await("where this device stands", func(page Snapshot) bool { return page.Bool("can_ask") || page.Text("device_id") == "waits" })
	if ready.Bool("can_ask") {
		page.Act("Ask", invitation)
		page.Await("that it asked", func(page Snapshot) bool { return page.Text("state_id") == "done" })
	}
	page.Close()
}

func isWaitingToAsk(standing Snapshot) bool {
	return isWaiting(standing) || slices.Contains([]string{"unenrolled", "set_up"}, standing.Text("state_id")) || isNotPaired(standing)
}

// The app goes to another network of the person's: it leaves this one as a sign-out does, and asks first where something
// here would be lost.
func (self *App) EnterNetwork(byJwt string) {
	self.t.Helper()
	if self.Name != "browser" {
		page := self.Open("SignOut")
		page.Act("AskIfAnythingIsLost")
		end := page.Await("that nothing is lost", func(page Snapshot) bool {
			return !slices.Contains([]string{"", "reading", "signing_out"}, page.Text("step_id"))
		})
		if self.leavesStorage && end.Text("step_id") == "shared" {
			page.Act("SignOutAndLeave", end.Number("version"))
			end = page.Await("that the storage stays", func(page Snapshot) bool { return page.Text("step_id") == "done" })
		}
		if end.Text("step_id") != "done" {
			self.t.Fatalf("%s asks before it goes to the Team, though nothing is here: %s", self.Name, end)
		}
		page.Close()
		self.must(&request{Op: "signed_out"})
	}
	self.must(&request{Op: "enter", Args: []any{byJwt}})
}

// Somebody with an account of their own is invited as role, joins in their app, and this person lets their device in.
func (self *App) TakeIn(member *App, role string) {
	self.t.Helper()
	member.SignUp()
	member.Join(self.Invite(member.Address, role), self)
	self.LetIn(member, member.AwaitWaiting())
	member.AwaitOnline()
}

// The line of ur admin members with address, as the apps' row has it, and an empty one for none.
func urPerson(shown string, address string) (row Snapshot) {
	row = Snapshot{}
	for _, line := range strings.Split(shown, "\n") {
		if fields := strings.Fields(line); 2 < len(fields) && fields[2] == address {
			row = Snapshot{"key": fields[0], "role_id": fields[1], "email": address}
		}
	}
	return row
}

// The row of the Team's people with address, once is says so.
func (self *App) awaitPerson(address string, what string, is func(row Snapshot) bool) (row Snapshot) {
	self.t.Helper()
	if self.ur != nil {
		self.Until(what, func() bool {
			row = urPerson(self.UrSigningIn(nil, "admin", "members"), address)
			return is(row)
		})
		return row
	}
	on := ""
	if self.Name == "browser" {
		// ur.io/react People.jsx: the site's sdk lists the people, and the page's Worker has the acts
		on = "site"
	}
	page := self.openOn(on, "TeamPeople")
	defer page.Close()
	page.Await(what, func(page Snapshot) bool {
		row = page.Row("rows", "email", address)
		if row == nil {
			row = Snapshot{}
		}
		return page.Text("read.state") == "content" && is(row)
	})
	return row
}

// What this person holds, their own app says on the Team's page: the list of its people is for some roles only.
func (self *App) AwaitRole(member *App, role string) {
	self.t.Helper()
	if member == self {
		self.awaitOwnRole(role)
		return
	}
	self.awaitPerson(member.Address, "that "+member.Address+" is "+role, func(row Snapshot) bool { return row.Text("role_id") == role })
}

func (self *App) awaitOwnRole(role string) {
	self.t.Helper()
	if self.ur != nil {
		self.ur.awaitStatus(self.t, "their role "+role, func(status *urStatus) bool {
			for _, network := range status.Networks {
				if network.NetworkId == self.NetworkId {
					return network.Standing.Role == role
				}
			}
			return false
		})
		return
	}
	on := ""
	if self.Name == "browser" {
		on = "site"
	}
	page := self.openOn(on, "Team")
	defer page.Close()
	page.Await("that they are "+role, func(page Snapshot) bool { return page.Text("role_id") == role })
}

// The key of member's row among the Team's people, or how the app says that this person's role doesn't see them.
func (self *App) findPerson(member *App) (key string, refused string) {
	self.t.Helper()
	if self.ur != nil {
		self.Until(member.Address, func() bool {
			shown, err := self.UrTrySigningIn(nil, "admin", "members")
			switch {
			case err != nil && strings.Contains(shown, urRoleRefusal):
				refused = shown
				return true
			case err != nil:
				self.t.Fatalf("ur admin members: %v: %s", err, shown)
			}
			key = urPerson(shown, member.Address).Text("key")
			return key != ""
		})
		return key, refused
	}
	on := ""
	if self.Name == "browser" {
		on = "site"
	}
	page := self.openOn(on, "TeamPeople")
	defer page.Close()
	page.Await(member.Address, func(page Snapshot) bool {
		if page.Text("read.state") == "not_allowed" && page.Text("read.error_id") == "role" {
			refused = "not_allowed"
			return true
		}
		key = page.Row("rows", "email", member.Address).Text("key")
		return page.Text("read.state") == "content" && key != ""
	})
	return key, refused
}

func (self *App) AwaitGone(member *App) {
	self.t.Helper()
	self.awaitPerson(member.Address, "that "+member.Address+" is gone", func(row Snapshot) bool { return row.Text("key") == "" })
}

// What the person's change of a role came to: signature is done or proposed, and error why there is none.
type roleChanged struct {
	signature string
	error     string
}

// The person gives member another role: the page says what it does, and they sign it.
func (self *App) ChangeRole(member *App, role string) (changed roleChanged) {
	self.t.Helper()
	if self.ur != nil {
		shown, err := self.UrTrySigningIn(self.signs(), "admin", "members", "role", member.Address, role)
		switch {
		case err != nil:
			return roleChanged{error: shown}
		case strings.Contains(shown, "It waits as "):
			return roleChanged{signature: "proposed"}
		}
		return roleChanged{signature: "done"}
	}
	key, refused := self.findPerson(member)
	if refused != "" {
		return roleChanged{error: refused}
	}
	page := self.Open("TeamPeople")
	defer page.Close()
	self.openPerson(page, key, member)
	person := page.Await("the person's page", func(page Snapshot) bool { return page.Text("person.row.key") == key })
	if reason := person.Text("person.role_reason_id"); reason != "" {
		return roleChanged{error: reason}
	}
	page.Act("OpenRoleChange", key)
	id := page.Await("the roles", func(page Snapshot) bool { return page.Text("role_change.state_id") == "edit" }).Number("role_change.id")
	page.Act("ChooseRole", id, role)
	plan := page.Await("what it does", func(page Snapshot) bool {
		return slices.Contains([]string{"confirm", "failed"}, page.Text("role_change.state_id"))
	})
	if plan.Text("role_change.state_id") == "failed" {
		return roleChanged{error: plan.Text("role_change.error_id")}
	}
	page.Act("ConfirmRoleChange", id)
	end := page.Await("the signature", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("role_change.state_id"))
	})
	return roleChanged{signature: end.Text("role_change.signature_id"), error: end.Text("role_change.error_id")}
}

func (self *App) openPerson(page *View, key string, member *App) {
	self.t.Helper()
	if self.Name == "browser" {
		page.Act("OpenNamedPerson", key, member.Address)
		return
	}
	page.Await("the person's row", func(page Snapshot) bool { return page.Row("rows", "key", key) != nil })
	page.Act("OpenPerson", key)
}

// The person reads what removing member does, and says no.
func (self *App) KeepPerson(member *App) {
	self.t.Helper()
	key := self.awaitPerson(member.Address, member.Address, func(row Snapshot) bool { return row.Text("key") != "" }).Text("key")
	if self.ur != nil {
		person := self.Person
		self.Person = func(ask Ask) bool { return ask.Kind != "consent" }
		defer func() { self.Person = person }()
		if shown, err := self.UrTrySigningIn(self.signs(), "admin", "members", "remove", key); err == nil {
			self.t.Fatalf("ur removes a person without the yes: %s", shown)
		}
		return
	}
	page := self.Open("TeamPeople")
	defer page.Close()
	self.openPerson(page, key, member)
	page.Await("the person's page", func(page Snapshot) bool { return page.Text("person.row.key") == key })
	if self.Name == "browser" {
		if outcome, shown := self.decideSheet("team_remove", map[string]any{"member": key, "email": member.Address}, false); outcome != "closed" || !strings.Contains(shown, member.Address) {
			self.t.Fatalf("a no in the sheet ends with %s: %s", outcome, shown)
		}
		return
	}
	page.Act("OpenRemoval", key)
	plan := page.Await("what it does", func(page Snapshot) bool { return page.Text("removal.state_id") == "confirm" })
	page.Act("CancelRemoval", plan.Number("removal.id"))
	page.Await("that the question is gone", func(page Snapshot) bool { return page.Text("removal.state_id") != "confirm" })
}

// The person removes member from the Team, and answers what ended it, "" where it was done.
func (self *App) RemovePerson(member *App) (refused string) {
	self.t.Helper()
	key, refused := self.findPerson(member)
	if refused != "" {
		return refused
	}
	if self.ur != nil {
		if shown, err := self.UrTrySigningIn(self.signs(), "admin", "members", "remove", key); err != nil {
			return shown
		}
		return ""
	}
	page := self.Open("TeamPeople")
	defer page.Close()
	self.openPerson(page, key, member)
	person := page.Await("the person's page", func(page Snapshot) bool { return page.Text("person.row.key") == key })
	if reason := person.Text("person.remove_reason_id"); reason != "" {
		return reason
	}
	if self.Name == "browser" {
		result := self.Open("TeamMembership")
		defer result.Close()
		outcome, _ := self.decideSheet("team_remove", map[string]any{"member": key, "email": member.Address}, true)
		end := result.Await("that it is done", func(page Snapshot) bool {
			return page.Text("kind_id") == "remove" && slices.Contains([]string{"done", "failed"}, page.Text("state_id"))
		})
		if outcome != "decided" && end.Text("error_id") == "" {
			self.t.Fatalf("the sheet ends with %s: %s", outcome, end)
		}
		return end.Text("error_id")
	}
	page.Act("OpenRemoval", key)
	plan := page.Await("what it does", func(page Snapshot) bool {
		return slices.Contains([]string{"confirm", "failed"}, page.Text("removal.state_id"))
	})
	if plan.Text("removal.state_id") == "failed" {
		return plan.Text("removal.error_id")
	}
	page.Act("ConfirmRemoval", plan.Number("removal.id"))
	end := page.Await("that it is done", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("removal.state_id"))
	})
	return end.Text("removal.error_id")
}

// Signs the one change of kind that waits for this person, once they saw whom it is about.
func (self *App) SignWaiting(kind string, member *App) {
	self.t.Helper()
	if self.ur != nil {
		id := ""
		self.Until("asked to sign", func() bool {
			found := changePattern.FindStringSubmatch(self.Ur("admin", "changes"))
			if found != nil {
				id = found[1]
			}
			return found != nil
		})
		self.UrSigningIn(self.signs(), "admin", "changes", "sign", id)
		return
	}
	page := self.Open("TeamRules")
	defer page.Close()
	change := Snapshot(nil)
	page.Await("the change that waits", func(page Snapshot) bool {
		change = page.Row("waiting", "change_id", kind)
		return change != nil && change.Text("reason_id") == ""
	})
	if email := change.Text("subject.email"); member != nil && email != "" && email != member.Address {
		self.t.Errorf("%s shows a change about %s, not %s", self.Name, email, member.Address)
	}
	page.Act("OpenSign", change.Text("key"))
	id := page.Await("its question", func(page Snapshot) bool { return page.Text("sign.state_id") == "confirm" }).Number("sign.id")
	page.Act("ConfirmSign", id)
	end := page.Await("the signature", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("sign.state_id"))
	})
	if end.Text("sign.state_id") != "done" {
		self.t.Fatalf("%s doesn't sign: %s", self.Name, end)
	}
}

var changePattern = regexp.MustCompile(`to sign it: ur admin changes sign (\S+)`)

// What one of a Team's own roles may do (SidecarTeamRight*). Each needs read beside it.
type right = string

const (
	mayRead    right = "read"
	mayInvite  right = "people"
	mayApprove right = "devices"
)

// The Team gets a role of its own with rights, and holder is in it: the role is saved with the access rules, and its rights
// are signed apart.
func (self *App) MakeRole(name string, holder *App, rights ...right) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), self.signs(), "acl", "role", "add", name); err != nil {
			self.t.Fatalf("ur makes no role: %v: %s", err, shown)
		}
		args := []string{"acl", "role", "rights", name, "--member=" + holder.Address}
		for _, right := range rights {
			args = append(args, "--right="+right)
		}
		self.UrSigningIn(self.signs(), args...)
		return
	}
	page := self.Open("TeamRoleEdit")
	defer page.Close()
	ready := page.Await("the Team's roles", func(page Snapshot) bool {
		return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
	})
	if reason := ready.Text("edit_reason_id"); reason == "no_policy" {
		self.changeRules(func(rules *View) { rules.Act("StartPolicy") })
	} else if reason != "" {
		self.t.Fatalf("%s can't make a role: %s", self.Name, reason)
	}
	page.Act("NewRole")
	asked := page.Await("a new role", func(page Snapshot) bool { return page.at("role") != nil || page.at("turn_on") != nil })
	if asked.at("role") == nil {
		// a Team from before roles of its own turns them on once
		page.Await("what turning them on does", func(page Snapshot) bool { return page.Text("turn_on.state_id") == "confirm" })
		page.Act("ConfirmTurnOn", asked.Number("turn_on.id"))
		page.Await("a new role", func(page Snapshot) bool { return page.at("role") != nil })
	}
	page.Act("SetName", name)
	page.Act("SetForPeople", true)
	page.Await("its name", func(page Snapshot) bool {
		return page.Text("role.name") == name && page.Text("role.name_error_id") == ""
	})
	self.changeRules(func(rules *View) { rules.Act("Review") })
	page.Await("that the role is saved", func(page Snapshot) bool {
		return page.at("role") != nil && !page.Bool("role.new_mark") && slices.ContainsFunc(page.List("rights"), func(right Snapshot) bool {
			return right.Text("right_id") == mayRead && right.Text("reason_id") == ""
		})
	})
	for _, right := range rights {
		page.Act("SetRight", right, true)
	}
	key := self.awaitPerson(holder.Address, holder.Address, func(row Snapshot) bool { return row.Text("key") != "" }).Text("key")
	page.Act("SetRightHolder", key, true)
	page.Await("that the rights can be signed", func(page Snapshot) bool { return page.Bool("rights_moved") })
	page.Act("OpenRightsChange")
	plan := page.Await("what they do", func(page Snapshot) bool {
		return slices.Contains([]string{"confirm", "failed"}, page.Text("rights_change.state_id"))
	})
	page.Act("ConfirmRightsChange", plan.Number("rights_change.id"))
	end := page.Await("the signature", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("rights_change.state_id"))
	})
	if end.Text("rights_change.signature_id") != "done" {
		self.t.Fatalf("%s doesn't give the rights: %s", self.Name, end)
	}
}

// Shows what the draft of the access rules does, as review asks for it, and saves it.
func (self *App) changeRules(review func(rules *View)) {
	self.t.Helper()
	rules := self.Open("TeamRules")
	defer rules.Close()
	rules.Await("the access rules", func(page Snapshot) bool {
		return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
	})
	review(rules)
	plan := rules.Await("what the change does", func(page Snapshot) bool {
		return slices.Contains([]string{"confirm", "blocked", "failed", "same"}, page.Text("change.state_id"))
	})
	if plan.Text("change.state_id") != "confirm" {
		self.t.Fatalf("%s can't save the rules: %s", self.Name, plan)
	}
	if plan.Bool("change.needs_understood") {
		rules.Act("SetChangeUnderstood", plan.Number("change.id"), true)
		rules.Await("that it can be saved", func(page Snapshot) bool { return page.Bool("change.can_confirm") })
	}
	rules.Act("ConfirmChange", plan.Number("change.id"))
	end := rules.Await("that they are saved", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed", "changed"}, page.Text("change.state_id"))
	})
	if end.Text("change.state_id") != "done" {
		self.t.Fatalf("%s doesn't save the rules: %s", self.Name, end)
	}
}

// What this person's app says against inviting somebody as role, "" where it does it.
func (self *App) refusesInvite(address string, role string) string {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.UrTrySigningIn(nil, "admin", "members", "invite", address, "--role="+role); err != nil {
			return shown
		}
		return ""
	}
	page := self.Open("TeamAdd")
	defer page.Close()
	way := page.Await("the ways to add somebody", func(page Snapshot) bool { return len(page.List("ways")) != 0 }).Row("ways", "id", "invite")
	if way == nil {
		return "it isn't there"
	}
	if reason := way.Text("reason_id"); reason != "" {
		return reason
	}
	page.Act("OpenForm", "invite")
	form := page.Await("the form", func(page Snapshot) bool { return page.Text("form.state_id") == "edit" })
	id := form.Number("form.id")
	if !slices.Contains(form.Texts("form.roles"), role) {
		return "it offers no such role"
	}
	page.Act("SetEmail", id, address)
	page.Act("SetRole", id, role)
	end := page.Await("whether it can be sent", func(page Snapshot) bool { return page.Bool("form.can_send") || page.Text("form.send_reason_id") != "" })
	if reason := end.Text("form.send_reason_id"); reason != "" {
		return reason
	}
	page.Act("Send", id)
	return page.Await("the answer", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("form.state_id"))
	}).Text("form.error_id")
}

// The row of the list at path whose field has value, nil where none has.
func (self Snapshot) Row(path string, field string, value string) Snapshot {
	for _, row := range self.List(path) {
		if row.Text(field) == value {
			return row
		}
	}
	return nil
}

// Signs in to the Team as member, whose account has a network of its own too: the app opens that one first, and the person
// goes to the Team from there.
func (self *App) SignInTo(team *App, member *App) {
	self.t.Helper()
	if self.ur != nil {
		self.NetworkId, self.Address, self.password = team.NetworkId, member.Address, member.password
		self.connectUr(team.NetworkId)
		return
	}
	self.SignIn(member)
	page := self.Open("Team")
	page.Act("OpenNetworks")
	page.Await("the person's networks", func(page Snapshot) bool { return page.Row("networks", "network_id", team.NetworkId) != nil })
	page.Act("SwitchNetwork", team.NetworkId)
	opened := page.Await("the Team's sign-in", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("switching.state_id"))
	})
	if opened.Text("switching.by_jwt") == "" {
		self.t.Fatalf("%s doesn't go to the Team: %s", self.Name, opened)
	}
	page.Close()
	self.EnterNetwork(opened.Text("switching.by_jwt"))
	self.NetworkId = team.NetworkId
}

// Leaves the Team, or answers why it can't be left. With a no the person only reads the question.
func (self *App) LeaveTeam(team string, answer bool) (refused string) {
	self.t.Helper()
	if self.ur != nil {
		if !answer {
			shown, _ := self.ur.enter(self.t.Context(), []typed{urNo}, "team", "leave", team)
			if !strings.Contains(shown, "you are still in the Team") {
				self.t.Fatalf("ur doesn't take a no to leaving the Team: %s", shown)
			}
			return ""
		}
		// its question comes before the page's
		if shown, err := self.ur.enter(self.t.Context(), []typed{urYes, self.signingIn("team")}, "team", "leave", team, "--device"); err != nil {
			return shown
		}
		return ""
	}
	page := self.Open("TeamLeave")
	defer page.Close()
	asks := page.Await("the question", func(page Snapshot) bool { return slices.Contains([]string{"confirm", "failed"}, page.Text("state_id")) })
	if !asks.Bool("can_confirm") {
		return asks.Text("error_id")
	}
	if asks.Text("network_name") != team {
		self.t.Errorf("%s asks about another Team than %s: %s", self.Name, team, asks)
	}
	if !answer {
		return ""
	}
	confirm := "Confirm"
	if self.Name == "browser" {
		// the sdk's name for it on our site
		confirm = "ConfirmLeave"
	}
	page.Act(confirm, asks.at("id"))
	end := page.Await("that the person left", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed", "unknown"}, page.Text("state_id"))
	})
	if end.Text("state_id") != "done" {
		return end.Text("state_id") + ": " + end.Text("error_id")
	}
	if self.Name != "browser" {
		self.awaitTeamEnd()
	}
	return ""
}

// The person whose Team, the network left, is over for them signs in again, and is in a network of their own.
func (self *App) ComeHome(left string) {
	self.t.Helper()
	credential := self.siteSignIn()
	if self.NetworkId = networkOf(self.t, credential); self.NetworkId == "" || self.NetworkId == left {
		self.t.Fatalf("%s is still in the Team that is over for them", self.Address)
	}
	if self.ur != nil {
		self.ur.network = self.NetworkId
		return
	}
	self.must(&request{Op: "signed_out"})
	self.must(&request{Op: "sign_in", Args: []any{map[string]string{"address": self.Address, "password": self.password}}})
}

// The network that a sign-in is for, by its own claim.
func networkOf(t *testing.T, credential string) string {
	t.Helper()
	parts := strings.Split(credential, ".")
	if len(parts) != 3 {
		t.Fatal("the sign-in is no signed claim")
	}
	claim := struct {
		NetworkId string `json:"network_id"`
	}{}
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err := errors.Join(err, json.Unmarshal(claims, &claim)); err != nil {
		t.Fatal(err)
	}
	return claim.NetworkId
}
