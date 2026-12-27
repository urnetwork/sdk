//go:build sidecar_alone

package alone

// journey_indexer_notice_test.go -- a cloud computer that receives a Team's mail, as its people meet it (DESIGN-UI.md B1, B10, B11;
// DESIGN-COMPUTE.md §11.10): every member is told of it, whoever set it up, and a Member's yes lets none in.
//
// Two halves of one thing, since no app here gets a computer to run (journey_computers_test.go):
//
//   - The one that the app is told of was set up by a colleague whose device is the server's own (alone_world_indexer_test.go). The
//     Team, the invitation, that Owner's signatures and the computer's own programs are the real ones. No seller, price or
//     receiver of mail is behind it, and that an app reaches the computer to ask it isn't shown.
//   - The one that the app sets up itself gets as far as the seller, as every computer does here. That it is let in after that, and
//     that its own Owner is told of it, isn't shown.

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// Another person's Team, as this person knows it.
type colleagueTeam struct {
	world     *World
	NetworkId string `json:"network_id"`
	Owner     string `json:"owner"`
}

func (self *World) colleagueTeam(t *testing.T) *colleagueTeam {
	t.Helper()
	team := &colleagueTeam{world: self}
	self.tell(t, "/colleague/team", url.Values{}, team)
	return team
}

// The Owner invites this person and lets their device in, by the number that it shows.
func (self *colleagueTeam) takeIn(app *App) {
	app.t.Helper()
	of := url.Values{"network_id": {self.NetworkId}}
	of.Set("address", app.Address)
	app.Join(self.world.ask(app.t, "/colleague/invite", of), &App{NetworkId: self.NetworkId})
	of.Set("number", app.AwaitWaiting())
	self.world.ask(app.t, "/colleague/let-in", of)
	app.AwaitOnline()
}

// The Owner sets the Team's mail up on a cloud computer.
func (self *colleagueTeam) startIndexer(app *App) (enclaveId string) {
	app.t.Helper()
	return self.world.ask(app.t, "/colleague/start-indexer", url.Values{"network_id": {self.NetworkId}})
}

const urIndexerNotice = "a cloud computer receives this network's mail"

// What the mail indexer's own screen says of a cloud computer that takes the mail, nil for none.
func (self *App) indexerNotice() (notice Snapshot) {
	self.t.Helper()
	page := self.Open("MailIndexer")
	defer page.Close()
	shown := page.Await("whether there is one", func(page Snapshot) bool {
		return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
	})
	if _, is := shown.at("notice").(map[string]any); is {
		notice = shown.at("notice").(map[string]any)
	}
	return notice
}

// Burner's home, once it is read, and whether it tells of such a computer.
func (self *App) homeTells(home *View, enclaveId string) bool {
	self.t.Helper()
	return home.Await("Burner's home", func(page Snapshot) bool { return page.Text("body") != "" }).Text("indexer_notice.enclave_id") == enclaveId
}

// Another member set it up, and this one did nothing: they are told who can read the mail there, who set it up and from when it
// receives, a day before it does. Got it ends it on Burner's home, for this device, and never on the indexer's own screen.
func TestJourneyHearsOfTheMailIndexer(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		team := app.world.colleagueTeam(t)
		team.takeIn(app)
		if app.ur != nil {
			if shown := app.Ur("mail", "indexer"); !strings.Contains(shown, "no cloud computer receives this network's mail") {
				t.Fatalf("ur tells of a computer before there is one: %s", shown)
			}
			team.startIndexer(app)
			app.Until("told of the computer", func() bool { return strings.Contains(app.Ur("mail", "status"), urIndexerNotice) })
			shown := app.Ur("mail", "indexer")
			for _, says := range []string{urIndexerNotice, "can read this mail, including password reset messages", "it receives everybody's new mail from "} {
				if !strings.Contains(shown, says) {
					t.Errorf("ur doesn't say %q: %s", says, shown)
				}
			}
			for _, never := range []string{"you set it up", "receives everybody's new mail now", "genuine", "verified", "checked", "secure"} {
				if strings.Contains(strings.ToLower(shown), never) {
					t.Errorf("ur says %q of a computer that a colleague set up, and that shows no proof: %s", never, shown)
				}
			}
			app.Restart()
			app.AwaitOnline()
			app.Until("told again after a restart", func() bool { return strings.Contains(app.Ur("mail", "status"), urIndexerNotice) })
			return
		}

		if notice := app.indexerNotice(); notice != nil {
			t.Fatalf("%s tells of a computer before there is one: %s", app.Name, notice)
		}
		enclaveId := team.startIndexer(app)
		var notice Snapshot
		app.Until("told of the computer", func() bool {
			notice = app.indexerNotice()
			return notice != nil
		})
		day := float64((24 * time.Hour).Milliseconds())
		if notice.Text("enclave_id") != enclaveId || notice.Text("readers") != "cathedral" || notice.Bool("set_up_by_me") || notice.Bool("receiving") ||
			notice.Number("set_up_at_millis") == 0 || notice.Number("receives_from_millis") != notice.Number("set_up_at_millis")+day {
			t.Errorf("%s says something else of the computer %s: %s", app.Name, enclaveId, notice)
		}
		if by := notice.Text("set_up_by"); by != "" && by != team.Owner {
			t.Errorf("%s says that %s set it up, and it was %s", app.Name, by, team.Owner)
		}

		home := app.Open("BurnerHome")
		told := home.Await("the notice on Burner's home", func(page Snapshot) bool { return page.Text("indexer_notice.enclave_id") == enclaveId })
		home.Act("DismissIndexerNotice", told.Text("indexer_notice.key"))
		home.Await("that Got it took it away", func(page Snapshot) bool { return page.Text("indexer_notice.enclave_id") == "" })
		home.Close()
		app.Restart()
		app.AwaitOnline()
		app.Until("told again on the indexer's screen", func() bool { return app.indexerNotice() != nil })
		home = app.Open("BurnerHome")
		defer home.Close()
		if app.homeTells(home, enclaveId) {
			t.Errorf("%s tells its person again what they had read", app.Name)
		}
	})
}

// A plain Member sets none up: the app says whom to ask, and nothing reaches the seller. The same person does once an Owner made
// them an Admin, by their own yes alone.
func TestJourneyLetsTheMailIndexerIn(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		app.AddApprovalKey()
		app.world.credit(t, app.NetworkId, 10*usd)
		app.world.computersDo(t, app.NetworkId, computerNever)
		app.AcceptTiers()

		app.requireSetsUpNoIndexer("post")
		owner.requireNoRequest("enclave_create")
		if sold := app.world.computers(t, app.NetworkId); len(sold) != 0 {
			t.Fatalf("%s asked the seller for a Member's computer: %+v", app.Name, sold)
		}

		if changed := owner.ChangeRole(app, "admin"); changed.signature != "done" {
			t.Fatalf("%s doesn't make a colleague Admin: %+v", owner.Name, changed)
		}
		app.AwaitRole(app, "admin")
		made := app.ChooseIndexer("post", true)
		defer made.Close()
		made.Approve()
		app.awaitSold()
	})
}

// The person is a Member who may set no indexer up. Their app names whom to ask and has no way to one of ours.
func (self *App) requireSetsUpNoIndexer(name string) {
	self.t.Helper()
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), nil, "enclave", "create", name, "--shape="+computerShape, "--provider="+computerSeller, "--role=indexer", "--no-reserve-month")
		if err == nil || !strings.Contains(shown, "an indexer enclave requires an Owner or Admin") {
			self.t.Fatalf("ur doesn't tell a Member who may set the network's mail up (%v): %s", err, shown)
		}
	} else {
		page := self.Open("MailIndexer")
		defer page.Close()
		shown := page.Await("whom to ask", func(page Snapshot) bool {
			return page.Text("ask") == "ask_admin" && page.Text("options_read.state") != "loading"
		})
		if len(shown.List("options")) != 0 {
			self.t.Fatalf("%s offers a Member a way to set the network's mail up: %s", self.Name, shown)
		}
	}
	self.requireNoRequest("enclave_create")
	if state := self.ComputerState(name); state != "" {
		self.t.Errorf("%s lists a Member's computer for the network's mail as %s", self.Name, state)
	}
}
