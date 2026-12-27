//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
)

// What an agent hears where the person has connected nothing by that name.
const noConnection = "there is no such connection"

// The person connects another company's service once, with their own sign-in there, and their agent uses it from then on
// (INTEGRATION.md TOOL-4, DESIGN-COMPUTE 25; approval kind 26): what it reads comes at once, what it sends goes after the
// person's yes alone, also after the app was closed, and nobody signs in again. Once the service is disconnected its sign-in has
// ended there, and the agent reaches nothing.
func TestJourneyConnectsAServiceOnce(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		account := app.world.serviceAccount(t, app, "ten tulips")
		look := []call{serviceCall(ordersPath, nil)}
		heardAll := func() *serviceHeard { return app.world.serviceHeard(t, account) }

		if heard := agent.Hears(look); !strings.Contains(heard, noConnection) {
			t.Fatalf("%s's agent has a service that nobody connected: %s", app.Name, heard)
		}
		app.ConnectService(account, false)
		if heard := heardAll(); app.hasService() || heard.SignIns != 0 || len(heard.Calls) != 0 {
			t.Fatalf("%s connects a service that its person didn't allow: %+v", app.Name, heard)
		}

		app.ConnectService(account, true)
		if heard := agent.Hears(look); !strings.Contains(heard, "ten tulips") {
			t.Fatalf("%s's agent doesn't read the person's orders: %s", app.Name, heard)
		}
		order := func(item string) turn {
			return turn{After: "say", Has: item, Calls: []call{serviceCall(ordersPath, map[string]any{"item": item})}}
		}
		agent.Script(order("twelve roses"), waitsForYes(), turn{After: "say", Has: refusedByThem, Text: "I ordered no roses."},
			order("nine lilies"), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The lilies are on their way."})
		agent.Say("Please order twelve roses")
		app.Refuse("service_write", "twelve roses", ordersHost, account.email())
		agent.AwaitReply("I ordered no roses.")
		if sent := heardAll().sent(ordersHost); len(sent) != 0 {
			t.Fatalf("%s sends what its person refused: %q", app.Name, sent)
		}
		agent.Say("Please order nine lilies")
		app.Approve("service_write", "nine lilies", ordersHost, account.email())
		agent.AwaitReply("The lilies are on their way.")
		agent.AwaitIdle()
		if sent := heardAll().sent(ordersHost); len(sent) != 1 || !strings.Contains(sent[0], "nine lilies") {
			t.Fatalf("%s sends one order as %q", app.Name, sent)
		}

		app.Restart()
		app.AwaitOnline()
		agent.Reopen()
		if heard := agent.Hears(look); !strings.Contains(heard, "nine lilies") {
			t.Fatalf("%s's agent doesn't read the orders again: %s", app.Name, heard)
		}
		if heard := heardAll(); heard.SignIns != 1 || heard.Open != 1 {
			t.Fatalf("%s signs in %d times for one connection, and %d stand", app.Name, heard.SignIns, heard.Open)
		}

		app.DisconnectService()
		before := heardAll()
		if app.hasService() || before.Open != 0 || before.Ended != 1 {
			t.Fatalf("%s disconnects the service, and there %d sign-ins stand and %d have ended", app.Name, before.Open, before.Ended)
		}
		if heard := agent.Hears(look); !strings.Contains(heard, noConnection) {
			t.Fatalf("%s's agent still has the service: %s", app.Name, heard)
		}
		if after := heardAll(); len(after.Calls) != len(before.Calls) || after.TokensAtModel != 0 {
			t.Fatalf("%s calls the service after its end %d times, and gave a model its token %d times", app.Name, len(after.Calls)-len(before.Calls), after.TokensAtModel)
		}
	})
}
