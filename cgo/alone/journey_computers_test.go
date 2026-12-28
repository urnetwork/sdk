//go:build sidecar_alone

package alone

// journey_computers_test.go -- a person who has only this app rents a cloud computer of ours (T3, T67; gate.txt kind 19), and
// what they are told where it doesn't come: on Community, without money, after their no, and where the seller has none, gives
// one that never starts, one that isn't the one it says it is, or takes it away while it starts. In none of them is anything paid.
//
// The seller is ours (world_computers_test.go), and so is the policy that names its host and image: no released app trusts
// either. No computer gets to run here: these app programs have no tunnel (app/starts.go), and an app sees its computer run only
// through one. So using, stopping and paying for one are not proven here.

import (
	"strings"
	"testing"
)

// A person with an approval key, hosted storage, credits and the page of the privacy tiers accepted.
func (self *App) startComputers() *balance {
	self.t.Helper()
	self.SignUp()
	self.Pay(Compute)
	self.SetUp()
	self.AddApprovalKey()
	self.AwaitOnline()
	self.world.credit(self.t, self.NetworkId, 5*usd)
	self.AcceptTiers()
	bar := self.OpenBalance()
	bar.Await("the credits", func(now Snapshot) bool { return now.Number("available_nano_usd") == float64(5*usd) })
	return bar
}

// The seller was asked for one computer, of the shape that the person chose, and learned nothing but how it reaches us.
func (self *App) awaitSold() soldComputer {
	self.t.Helper()
	sold := []soldComputer{}
	self.Until("asking the seller", func() bool {
		sold = self.world.computers(self.t, self.NetworkId)
		return len(sold) != 0
	})
	if len(sold) != 1 || sold[0].Template != computerSellersTemplate || len(sold[0].Given) != 3 {
		self.t.Errorf("%s asked the seller for %+v", self.Name, sold)
	}
	return sold[0]
}

// A network that keeps its own storage is rented none: the app says so, and nothing is asked of the seller.
func TestJourneyCommunityIsRentedNoComputer(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AwaitOnline()
		if app.ur != nil {
			shown, err := app.ur.enter(t.Context(), nil, "enclave", "create", "--machines")
			if err == nil || !strings.Contains(shown, "rents no cloud computer to a free network") {
				t.Errorf("ur doesn't say that Community is rented none (%v): %s", err, shown)
			}
		} else {
			page := app.openComputerForm()
			defer page.Close()
			form := page.Await("why there is no seller", func(page Snapshot) bool { return page.Text("launch.sellers_reason") != "" })
			if form.Text("launch.sellers_reason") != "no_room" || form.Text("button.state") == "ready" || len(form.List("sellers")) != 0 {
				t.Errorf("%s offers Community a computer: %s", app.Name, form)
			}
		}
		if sold := app.world.computers(t, app.NetworkId); len(sold) != 0 {
			t.Errorf("%s asked the seller for %+v", app.Name, sold)
		}
	})
}

// With no money for the month to set aside, the last button leads to the plans and asks for nothing. Without a month set aside
// the start needs money too, and ends with nothing made.
func TestJourneyComputerWithoutMoney(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AddApprovalKey()
		app.AwaitOnline()
		app.AcceptTiers()
		month := app.ChooseComputer("box", true)
		if app.ur != nil {
			// ur asks first and is refused after it
			month.Approve()
			month.AwaitNotStarted(waitTimeout)
		} else {
			month.page.Await("the way to money", func(page Snapshot) bool {
				return page.Text("launch.state") == "unfunded" || page.Text("sheet") == "tiers" && page.Text("action") == "enclave"
			})
		}
		month.Close()
		app.requireNoRequest("enclave_create")

		made := app.ChooseComputer("hut", false)
		defer made.Close()
		made.Approve()
		made.AwaitNotStarted(waitTimeout)
		if sold := app.world.computers(t, app.NetworkId); len(sold) != 0 {
			t.Errorf("%s asked the seller for %+v with no money to pay for it", app.Name, sold)
		}
	})
}

// The person reads the terms and says no.
func TestJourneyRefusesAComputer(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		defer bar.Close()
		made := app.ChooseComputer("box", false)
		defer made.Close()
		if made.hourNanoUsd < computerSellersHourUsd {
			t.Errorf("%s shows %d nano-USD an hour, less than the seller takes", app.Name, made.hourNanoUsd)
		}
		made.Refuse()
		if sold := app.world.computers(t, app.NetworkId); len(sold) != 0 {
			t.Errorf("%s asked the seller for %+v after its person's no", app.Name, sold)
		}
		app.requireNoComputer(bar, 5*usd)
	})
}

// The seller has none left, or gives one that isn't the one it says it is, or takes it away while it starts: the person is told
// that it didn't start, the app lists none that starts or runs, and the seller keeps none of ours.
func TestJourneyComputerDoesNotCome(t *testing.T) {
	t.Parallel()
	for _, does := range []string{computerNoRoom, computerStranger, computerGone} {
		t.Run(does, func(t *testing.T) {
			t.Parallel()
			forEachApp(t, func(t *testing.T, app *App) {
				t.Parallel()
				bar := app.startComputers()
				defer bar.Close()
				app.world.computersDo(t, app.NetworkId, does)
				made := app.ChooseComputer("box", true)
				defer made.Close()
				made.Approve()
				app.awaitSold()
				made.AwaitNotStarted(computerStartWait)
				app.requireNoComputer(bar, 5*usd)
				if state := app.ComputerState("box"); state != "" && state != "failed" {
					t.Errorf("%s lists the computer as %s", app.Name, state)
				}
				if sold := app.awaitSold(); sold.Error != "" {
					t.Errorf("the computer couldn't speak to our server: %s", sold.Error)
				}
			})
		})
	}
}

// A computer that never starts: the app shows it on its way, and is given up after the quarter of an hour that it has.
func TestJourneyComputerNeverStarts(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		defer bar.Close()
		app.world.computersDo(t, app.NetworkId, computerNever)
		made := app.ChooseComputer("box", true)
		defer made.Close()
		made.Approve()
		app.awaitSold()
		app.Until("listing the computer on its way", func() bool { return app.ComputerState("box") == "starting" })
		made.AwaitNotStarted(computerStartWait)
		app.requireNoComputer(bar, 5*usd)
		if state := app.ComputerState("box"); state != "" && state != "failed" {
			t.Errorf("%s lists the computer as %s", app.Name, state)
		}
	})
}

// The app ends while its computer starts. The one at the seller doesn't stay and cost: it is given up, whether the app
// is there or not, and the app says nothing else once it is back.
func TestJourneyQuitsWhileAComputerStarts(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		bar.Close()
		app.world.computersDo(t, app.NetworkId, computerNever)
		made := app.ChooseComputer("box", true)
		made.Approve()
		app.awaitSold()
		app.away(func() {
			app.UntilWithin(computerStartWait, "rid of the computer while the app is closed", func() bool {
				return app.world.computers(t, app.NetworkId)[0].Deleted
			})
		})
		app.AwaitOnline()
		bar = app.OpenBalance()
		defer bar.Close()
		app.requireNoComputer(bar, 5*usd)
		if state := app.ComputerState("box"); state != "" && state != "failed" {
			t.Errorf("%s lists the computer as %s", app.Name, state)
		}
	})
}

// A computer that failed is removed, and its name is free again.
func TestJourneyRemovesAComputer(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		defer bar.Close()
		app.world.computersDo(t, app.NetworkId, computerStranger)
		made := app.ChooseComputer("box", false)
		defer made.Close()
		made.Approve()
		made.AwaitNotStarted(waitTimeout)
		if app.ComputerState("box") == "" {
			return
		}
		if app.ur == nil {
			t.Fatalf("%s goes on listing a computer that failed, and has no way to remove it", app.Name)
		}
		if shown := app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "enclave", "rm", "box"); !strings.Contains(shown, "removed enclave") {
			t.Errorf("ur removes a computer that failed with %s", shown)
		}
		if state := app.ComputerState("box"); state != "" {
			t.Errorf("ur still lists the computer it removed as %s", state)
		}
	})
}
