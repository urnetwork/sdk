//go:build sidecar_alone

package alone

// journey_assistants_test.go -- an assistant outside URnetwork, such as Claude or ChatGPT, uses the person's private tools
// through a computer of their own (owner decisions 1596 and 1597). Row assistants of plan/w8/EVERY-APP.md.

import (
	"strings"
	"testing"
)

// The person turns it on at their computer and gives an assistant the address. The assistant gets in with their approval alone,
// which shows the same code as the page, reads what they allowed and nothing else, changes nothing, and is out once they
// remove it, from whichever app they have.
func TestJourneyLetsAnAssistantIn(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AddApprovalKey()
		computer := app.computerOfTheirs()
		app.MakeRepository("recipes")

		address := app.ServeAssistants(computer)
		app.AwaitAssistantsAt(computer, address)
		if names := app.assistants(); len(names) != 0 {
			t.Fatalf("%s lists assistants that nobody let in: %q", app.Name, names)
		}

		assistant := app.OutsideAssistant("Assistant")
		code := assistant.Connect(address, "files")
		app.Approve("assistant_use", code, "assistant.example", assistant.name)
		if state := assistant.Finish(); state != "in" {
			t.Fatalf("%s approved the assistant, which hears %q", app.Name, state)
		}
		app.Until("showing the assistant the repository", func() bool {
			read := assistant.Call("evs_repos", "{}")
			return read.Status == 200 && !read.Failed && strings.Contains(read.Text, "recipes")
		})
		if mail := assistant.Call("mail_list", "{}"); mail.Status != 200 || !mail.Failed {
			t.Errorf("%s: an assistant that may read files reads mail: %+v", app.Name, mail)
		}
		if written := assistant.Call("evs_write", `{"repo":"recipes","path":"bread.md","content":"flour"}`); written.Status != 200 || !written.Failed {
			t.Errorf("%s: an assistant that may only read writes: %+v", app.Name, written)
		}
		if names := app.assistants(); len(names) != 1 || !strings.Contains(names[0], assistant.name) {
			t.Fatalf("%s lists the assistants %q", app.Name, names)
		}

		app.TakeBack("assistant", false)
		if read := assistant.Call("evs_repos", "{}"); read.Status != 200 || read.Failed {
			t.Fatalf("%s kept the assistant, and it is out: %+v", app.Name, read)
		}
		app.TakeBack("assistant", true)
		app.Until("having the assistant out", func() bool { return assistant.Call("evs_repos", "{}").Status == 401 })
	})
}

// A no lets nobody in. Turning it off removes every assistant at once and takes the address away, and turning it on again
// brings none back. It needs no paid plan.
func TestJourneyTurnsAssistantsOff(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		computer := app.computerAtHome()
		app.AddApprovalKey()
		address := app.ServeAssistants(computer)

		unwanted, assistant := app.OutsideAssistant("Unwanted"), app.OutsideAssistant("Wanted")
		app.Refuse("assistant_use", unwanted.Connect(address, "files", "mail"))
		if state := unwanted.Finish(); state != "access_denied" {
			t.Fatalf("%s refused the assistant, which hears %q", app.Name, state)
		}
		app.Approve("assistant_use", assistant.Connect(address, "files"))
		if state := assistant.Finish(); state != "in" {
			t.Fatalf("%s approved the assistant, which hears %q", app.Name, state)
		}
		if read := assistant.Call("evs_repos", "{}"); read.Status != 200 || read.Failed {
			t.Fatalf("%s let the assistant in, and it reads %+v", app.Name, read)
		}

		app.ServeNoAssistants(computer)
		app.Until("having every assistant out", func() bool { return assistant.Call("evs_repos", "{}").Status != 200 })
		if again := app.ServeAssistants(computer); again != address {
			t.Errorf("%s has another address after it was turned on again: %q, not %q", app.Name, again, address)
		}
		if read := assistant.Call("evs_repos", "{}"); read.Status != 401 {
			t.Errorf("%s: an assistant that was removed is in again: %+v", app.Name, read)
		}
		if names := app.assistants(); len(names) != 0 {
			t.Errorf("%s still lists %q", app.Name, names)
		}
	})
}

// The same through a cloud computer of theirs, which has no screen: every app turns it on, a phone and a browser too, and the
// person's yes under Approvals is what turns it on. Off, or stopped, it serves nobody (owner decision 1613).
func TestJourneyLetsAnAssistantInOnACloudComputer(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		defer bar.Close()
		app.world.computersDo(t, app.NetworkId, computerRuns)
		made := app.ChooseComputer(cloudComputer, false)
		defer made.Close()
		made.Approve()
		app.awaitSold()
		app.awaitComputerRuns(cloudComputer)

		address := app.ServeAssistantsInTheCloud(cloudComputer)
		unwanted, assistant := app.OutsideAssistant("Unwanted"), app.OutsideAssistant("Wanted")
		app.Refuse("assistant_use", unwanted.Connect(address, "files"))
		if state := unwanted.Finish(); state != "access_denied" {
			t.Fatalf("%s refused the assistant, which hears %q", app.Name, state)
		}
		app.Approve("assistant_use", assistant.Connect(address, "files"), assistant.name)
		if state := assistant.Finish(); state != "in" {
			t.Fatalf("%s approved the assistant, which hears %q", app.Name, state)
		}
		if read := assistant.Call("evs_repos", "{}"); read.Status != 200 || read.Failed {
			t.Fatalf("%s let the assistant in, and it reads %+v", app.Name, read)
		}
		if names := app.assistants(); len(names) != 1 || !strings.Contains(names[0], assistant.name) {
			t.Fatalf("%s lists the assistants %q", app.Name, names)
		}

		app.ServeNoAssistantsInTheCloud(cloudComputer)
		app.Until("having every assistant out", func() bool { return assistant.Call("evs_repos", "{}").Status != 200 })
		if again := app.ServeAssistantsInTheCloud(cloudComputer); again != address {
			t.Errorf("%s has another address after it was turned on again: %q, not %q", app.Name, again, address)
		}
		if read := assistant.Call("evs_repos", "{}"); read.Status != 401 {
			t.Errorf("%s: an assistant that was removed is in again: %+v", app.Name, read)
		}

		app.StopComputer(cloudComputer)
		app.Until("closing the address with its computer", func() bool { return assistant.Call("evs_repos", "{}").Status != 401 })
		app.deleteComputer(cloudComputer, yes)
	})
}
