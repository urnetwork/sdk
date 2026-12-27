//go:build sidecar_alone

package alone

// journey_left_behind_test.go -- what networks that nobody is signed in to left on a device, and erasing it (DESIGN.md, decision
// 1471; DESIGN-UI.md, START-7). The apps ask on the screen of the sign-in, the browser in the key origin's own sheet. ur has nobody
// who signs out of it: it is in both networks at once, and ur logout takes it out of the one that is named.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestJourneyErasesWhatASignedOutNetworkLeft(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		first := &App{NetworkId: app.NetworkId, Address: app.Address}
		if app.ur != nil {
			journeyUrLeavesOneOfTwo(t, app, first)
			return
		}
		app.signOutAndLeave("recipes")
		app.requireLeft("after the first sign-out", first)

		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("letters")
		app.signOutAndLeave("letters")
		app.Restart()
		app.requireLeft("after both", first, app)

		// the person thinks better of it
		app.Person = func(ask Ask) bool { return false }
		if app.Name == "browser" {
			app.eraseLeft(first)
		}
		app.requireLeft("after a no", first, app)

		app.Person = func(ask Ask) bool { return true }
		app.eraseLeft(first)
		app.requireLeft("after the first was erased", app)
		app.requireNothingOf(first.NetworkId, first.Address, "recipes")
		app.Restart()
		app.requireLeft("after a new start", app)

		app.SignIn(app)
		app.AwaitOnline()
		app.AwaitRepository("letters")
	})
}

func journeyUrLeavesOneOfTwo(t *testing.T, app *App, first *App) {
	app.SignUp()
	app.connectUr(app.NetworkId)
	app.AwaitOnline()
	app.Ur("repo", "create", "letters", "--network="+app.NetworkId)

	// without a name it signs out of neither
	if shown, err := app.ur.enter(t.Context(), nil, "logout"); err == nil || !strings.Contains(shown, "several networks") {
		t.Fatalf("ur logout doesn't ask which of two networks is meant (%v): %s", err, shown)
	}
	app.UrAnswering([]typed{urNo}, "logout", "--network="+first.NetworkId)
	app.ur.awaitOnline(t, first.NetworkId)
	app.AwaitOnline()

	// the storage, which is on this device alone, and then the sign-out
	app.UrAnswering([]typed{urYes, urYes}, "logout", "--network="+first.NetworkId)
	app.requireNothingOf(first.NetworkId, first.Address, "recipes")
	app.Restart()
	app.AwaitOnline()
	app.AwaitRepository("letters")
}

// Signs the person out of the app alone: the device stays in the network, and all that it holds stays with it. The apps offer
// that where another device of the person's uses the storage here, the browser by a box in its question.
func (self *App) signOutAndLeave(repository string) {
	self.t.Helper()
	if self.Name == "browser" {
		self.must(&request{Op: "sign_out_alone"})
		return
	}
	other := self.Beside(self.next())
	other.SignIn(self)
	self.LetIn(other, other.AwaitWaiting())
	other.AwaitOnline()
	other.AwaitRepository(repository)

	page := self.Open("SignOut")
	page.Act("Ask")
	asks := page.Await("its question", func(page Snapshot) bool { return !slices.Contains([]string{"", "reading"}, page.Text("step_id")) })
	if asks.Text("step_id") == "ask" {
		page.Act("SignOut", asks.Number("version"))
		asks = page.Await("what comes of it", func(page Snapshot) bool {
			return !slices.Contains([]string{"ask", "signing_out"}, page.Text("step_id"))
		})
	}
	if asks.Text("step_id") != "shared" {
		self.t.Fatalf("%s doesn't say that another device uses the storage here: %s", self.Name, asks)
	}
	page.Act("SignOutAndLeave", asks.Number("version"))
	page.Await("that the person is signed out", func(page Snapshot) bool { return page.Text("step_id") == "done" })
	self.must(&request{Op: "signed_out"})
}

// One network of what the app finds on its device while nobody is signed in.
type leftNetwork struct {
	Id          string `json:"id"`
	NetworkId   string `json:"network_id"`
	NetworkName string `json:"network_name"`
}

// The networks that the app's question names. The browser's sheet has a name for each, and no more.
func (self *App) left() (networks []leftNetwork) {
	self.t.Helper()
	answer := self.must(&request{Op: "left_data"})
	if self.Name == "browser" {
		names := []string{}
		if err := json.Unmarshal(answer, &names); err != nil {
			self.t.Fatalf("%v: %s", err, answer)
		}
		for _, name := range names {
			networks = append(networks, leftNetwork{Id: name, NetworkName: name})
		}
		return networks
	}
	left := struct {
		Some     bool          `json:"some"`
		OtherUr  bool          `json:"other_ur"`
		Networks []leftNetwork `json:"networks"`
	}{}
	if err := json.Unmarshal(answer, &left); err != nil {
		self.t.Fatalf("%v: %s", err, answer)
	}
	if left.OtherUr || left.Some != (0 < len(left.Networks)) {
		self.t.Fatalf("%s doesn't name what is left: %s", self.Name, answer)
	}
	return left.Networks
}

// The network's name, as its person chose it at the sign-up.
func (self *App) networkName() string {
	name, _, _ := strings.Cut(self.Address, "@")
	return name
}

// The question names exactly the networks of these accounts.
func (self *App) requireLeft(when string, accounts ...*App) {
	self.t.Helper()
	names, networks := []string{}, self.left()
	for _, account := range accounts {
		names = append(names, account.networkName())
		if !slices.ContainsFunc(networks, func(network leftNetwork) bool {
			return network.NetworkName == account.networkName() && (network.NetworkId == account.NetworkId || self.Name == "browser")
		}) {
			self.t.Errorf("%s, %s doesn't name %s", when, self.Name, account.networkName())
		}
	}
	if len(networks) != len(accounts) {
		self.t.Fatalf("%s, %s names %+v, not %s", when, self.Name, networks, names)
	}
}

// The person leaves this one account's network chosen in the question, and answers it.
func (self *App) eraseLeft(account *App) {
	self.t.Helper()
	networks := self.left()
	at := slices.IndexFunc(networks, func(network leftNetwork) bool { return network.NetworkName == account.networkName() })
	if at < 0 {
		self.t.Fatalf("%s doesn't name %s: %+v", self.Name, account.networkName(), networks)
	}
	answer := self.must(&request{Op: "erase_left_data", Args: []any{[]string{networks[at].Id}}})
	if self.Name == "browser" {
		// its sheet's outcome, and a yes may be a no: what is left says which
		return
	}
	erased := struct {
		Ok   bool   `json:"ok"`
		Code string `json:"code"`
	}{}
	if err := json.Unmarshal(answer, &erased); err != nil || !erased.Ok {
		self.t.Fatalf("%s doesn't erase what %s left: %s (%v)", self.Name, account.networkName(), answer, err)
	}
}
