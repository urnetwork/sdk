//go:build sidecar_alone

package alone

// journey_search_test.go -- journey D: the web as an agent sees it. Once it read what somebody else wrote, an address that it
// made up itself opens with the person's yes alone, since what it knows could stand in it (DESIGN-COMPUTE.md §22.5, kind 23;
// TOOL-1, TOOL-2).

import (
	"testing"
)

const openAddress = "fetch_unlisted_url"

func webFetch(address string) []call {
	return []call{{Name: "web_fetch", Arguments: map[string]any{"url": address}}}
}

func (self *bot) opens(asks string, address string, end string) {
	self.app.t.Helper()
	self.Script(turn{After: "say", Has: asks, Calls: webFetch(address)}, waitsForYes(), turn{After: "say", Has: refusedByThem, Text: end})
	self.Say(asks + ".")
}

func TestJourneyRefusesAnAddress(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		t.Parallel()
		agent := app.StartBot()
		agent.HearAStranger()
		app.AddApprovalKey()
		agent.opens("Order a cake", "https://cakes.example/order?door=4711", "I order none.")
		app.LookAt(openAddress, "cakes.example", "door=4711").Leave()
		app.Refuse(openAddress, "cakes.example", "door=4711")
		agent.AwaitReply("I order none.")
		agent.AwaitIdle()
		app.requireNoRequest(openAddress)

		// another address is another question, and it waits through a restart
		agent.opens("Order the other one", "https://cakes.example/order?door=4712", "I leave it.")
		app.AwaitRequests(openAddress, 1)
		app.Restart()
		app.AwaitOnline()
		app.Refuse(openAddress, "cakes.example", "door=4712")
		app.requireNoRequest(openAddress)
	})
}

// An untouched agent reads a page with nobody asked. After it read a stranger's words, the person sees the whole address first, and
// their yes opens that one address, once.
func TestJourneyReadsAPageAndOpensAnAddress(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		t.Parallel()
		app.world.openWeb(t)
		agent := app.StartBot()
		today, order, other := bakersPage("today"), bakersPage("order"), bakersPage("order")
		agent.Script(
			turn{After: "say", Has: "What does the baker have", Calls: webFetch(today)},
			turn{After: "result", Has: "Today there is lemon cake.", Text: "There is lemon cake."},
		)
		agent.Say("What does the baker have at " + today + "?")
		agent.AwaitReply("There is lemon cake.")
		agent.AwaitIdle()
		app.requireNoRequest(openAddress)

		agent.HearAStranger()
		app.AddApprovalKey()
		agent.Script(
			turn{After: "say", Has: "Order one", Calls: webFetch(order)},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Text: "It is ordered."},
		)
		agent.Say("Order one.")
		app.LookAt(openAddress, "cakes.example", order).Leave()
		if app.world.webOpened(t, order) != 0 {
			t.Fatalf("%s opens an address before its person said yes", app.Name)
		}
		app.Approve(openAddress, "cakes.example", order)
		agent.AwaitReply("It is ordered.")
		agent.AwaitIdle()
		if !agent.modelHolds("Its baker is Ida.") {
			t.Errorf("%s's agent doesn't get the page that its person let it open", app.Name)
		}
		if count := app.world.webOpened(t, order); count != 1 {
			t.Errorf("%s opened the address %d times", app.Name, count)
		}

		agent.opens("Order another one", other, "Then not.")
		app.Refuse(openAddress, "cakes.example", other)
		agent.AwaitReply("Then not.")
		if app.world.webOpened(t, other) != 0 {
			t.Fatalf("%s opens an address that its person refused", app.Name)
		}
		agent.AwaitScriptEnd()
	})
}

// A no holds: the agent that tries the same once more is refused at once, and its person isn't asked again.
func TestJourneyARefusedAddressStaysRefused(t *testing.T) {
	t.Parallel()
	const address = "https://cakes.example/order?door=4711"
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		t.Parallel()
		agent := app.StartBot()
		agent.HearAStranger()
		app.AddApprovalKey()
		agent.opens("Order a cake", address, "I order none.")
		app.Refuse(openAddress, "cakes.example")
		agent.AwaitReply("I order none.")
		agent.AwaitIdle()
		agent.Script(turn{After: "say", Has: "Try it again", Calls: webFetch(address)}, turn{After: "result", Text: "It stays closed."})
		agent.Say("Try it again.")
		agent.AwaitReply("It stays closed.")
		agent.AwaitIdle()
		app.requireNoRequest(openAddress)
	})
}
