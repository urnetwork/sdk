//go:build sidecar_alone

package alone

// journey_models_test.go -- journey D, models: who can read a talk is said before the first word leaves; a key of the
// person's own; and a model on the device itself, or why there is none.

import (
	"slices"
	"strings"
	"testing"
)

// T86: nothing leaves the device before the person has read who can read it. Then the same message goes on.
func TestJourneyReadsWhoReadsAlong(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		app.world.credit(t, app.NetworkId, 5*usd)
		bot := app.NewBot(privateModel)
		bot.Script(turn{After: "say", Text: "It stays between us."})
		if bot.terminal != nil {
			bot.Say("Can you keep a secret?")
			bot.terminal.Await("or anything else for Not now: ")
			if asks := bot.Heard().Asks; len(asks) != 0 {
				t.Fatalf("%s sent a message before its person had read who reads along: %+v", app.Name, asks)
			}
			bot.terminal.Type("y")
			bot.AwaitReply("It stays between us.")
			return
		}
		bot.send("Can you keep a secret?")
		requests := app.Open("RunRequests")
		defer requests.Close()
		bot.screen.Await("the page of the tiers, or a session that waits for it", func(page Snapshot) bool {
			if agentId := page.Text("session.agent_id"); agentId != "" {
				requests.Act("SetAgent", agentId)
			}
			return page.Text("session.agent_id") != "" || page.Text("notice.id") != "" || page.Text("no_model.why_id") != ""
		})
		if asks := bot.Heard().Asks; len(asks) != 0 {
			t.Fatalf("%s sent a message before its person had read who reads along: %+v", app.Name, asks)
		}
		app.AcceptTiers()
		page := bot.screen.Await("the session, or a message to send again", func(page Snapshot) bool { return page.Text("session.agent_id") != "" || page.Bool("can_send") })
		if page.Text("session.agent_id") == "" {
			bot.screen.Act("Send")
			page = bot.screen.Await("the session", func(page Snapshot) bool { return page.Text("session.agent_id") != "" })
		}
		bot.follow(page.Text("session.agent_id"))
		bot.AwaitReply("It stays between us.")
	})
}

// T60, T4, T24: a company's model under the person's own key, by this device's own connection. The company's service gets that key and
// no other, and the talk costs the network's balance nothing.
func TestJourneyUsesAKeyOfItsOwn(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		app.AcceptTiers()
		key, host := app.world.providerKey(t, app.Address)
		app.CallModelsDirectly()
		app.AddOwnKey("work", "https://"+host+"/v1", key)
		bot := app.NewBot(app.ownKeyModelName())
		bot.Script(turn{After: "say", Text: "Your own key opens this."})
		bot.Say("Who pays for this talk?")
		bot.AwaitReply("Your own key opens this.")
		for _, ask := range bot.AwaitScriptEnd().Asks {
			if ask.Key != app.Address || ask.Model != ownKeyModel {
				t.Errorf("%s asked the company as somebody else: %+v", app.Name, ask)
			}
		}
	})
}

// T4: a model on this device is offered where the device can run one. Where it can't, the row stands there and says why.
func TestJourneyLooksForALocalModel(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.SetUp()
		app.AwaitOnline()
		if app.ur != nil {
			if shown := app.Ur("models", "--local"); len(strings.Split(strings.TrimSpace(shown), "\n")) < 2 {
				t.Fatalf("ur names no local model and no reason: %s", shown)
			}
			return
		}
		picker := app.Open("ModelPicker", "choice", "", "", "", "")
		defer picker.Close()
		picker.Act("SetShowAll", true)
		page := picker.Await("the models of this device, or why there are none", func(page Snapshot) bool {
			return page.Text("read.state") == "content" &&
				(page.Text("local_none_id") != "" || slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool { return row.Bool("local") }))
		})
		for _, row := range page.List("rows") {
			if row.Bool("local") && !row.Bool("can_pick") && row.Text("reason") == "" && row.Text("on_device.state") == "" {
				t.Errorf("%s offers a local model that can't be picked, without a reason: %v", app.Name, row)
			}
		}
	})
}
