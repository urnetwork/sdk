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

func TestJourneyRefusesAnAddress(t *testing.T) {
	const (
		first  = "https://cakes.example/order?door=4711"
		second = "https://cakes.example/order?door=4712"
	)
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		agent.HearAStranger()
		app.AddApprovalKey()

		open := func(asks string, address string, end string) {
			t.Helper()
			agent.Script(turn{After: "say", Has: asks, Calls: webFetch(address)}, waitsForYes(), turn{After: "say", Has: refusedByThem, Text: end})
			agent.Say(asks + ".")
		}
		open("Order a cake", first, "I order none.")
		app.LookAt(openAddress, "cakes.example", "door=4711").Leave()
		app.Refuse(openAddress, "cakes.example", "door=4711")
		agent.AwaitReply("I order none.")
		agent.AwaitIdle()

		// the same once more is refused at once, and nobody is asked again
		agent.Script(turn{After: "say", Has: "Try it again", Calls: webFetch(first)}, turn{After: "result", Text: "It stays closed."})
		agent.Say("Try it again.")
		agent.AwaitReply("It stays closed.")
		agent.AwaitIdle()
		app.requireNoRequest(openAddress)

		// another address is another question, and it waits through a restart
		open("Order the other one", second, "I leave it.")
		app.AwaitRequests(openAddress, 1)
		app.Restart()
		app.AwaitOnline()
		app.Refuse(openAddress, "cakes.example", "door=4712")
		app.requireNoRequest(openAddress)
	})
}
