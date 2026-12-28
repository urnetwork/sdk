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
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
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
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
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

// T28, T31: the person's own stronger model is the mentor of a session whose agent runs on a cheaper one. The agent asks it, and
// asks nobody once the person has taken it away.
func TestJourneyPairsAMentor(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		key, host := app.world.providerKey(t, app.Address)
		app.CallModelsDirectly()
		app.AddOwnKey("work", "https://"+host+"/v1", key)
		mentor := app.ownKeyModelName()
		if app.ur == nil {
			mentor = app.PickModel(ownKeyModel)
		}
		bot.Script(turn{After: "say", Text: "I can't decide."})
		bot.Say("Which color does the door get?")
		bot.AwaitReply("I can't decide.")
		bot.AwaitIdle()

		// a mentor is there from the next run on
		again := func() {
			bot.Close()
			app.Restart()
			app.AwaitOnline()
			bot.Reopen()
		}
		bot.SetMentor(mentor)
		again()
		// the mentor's talk has a word of its own, longer than its worker's
		advice := newTalk() + "advice"
		app.world.script(t, advice, turn{Text: "Take the dark blue."})
		bot.Script(
			turn{After: "say", Has: "your mentor", Calls: []call{{Name: "mentor_ask", Arguments: map[string]any{"question": "Which color does the door get? (" + advice + ")"}}}},
			turn{After: "result", Has: "Take the dark blue.", Text: "The door gets dark blue."},
		)
		bot.Say("Ask your mentor.")
		bot.AwaitReply("The door gets dark blue.")
		bot.AwaitIdle()
		// the mentor also reads what the agent delivers, which is beside the talk
		if asks := app.world.heard(t, advice).Asks; len(asks) != 1 || asks[0].Key != app.Address || asks[0].Model != ownKeyModel {
			t.Fatalf("%s's agent asked somebody else than its mentor: %+v", app.Name, asks)
		}

		bot.SetMentor("none")
		again()
		bot.Script(turn{After: "say", Has: "the window", Text: "White, I think."})
		bot.Say("And the window?")
		bot.AwaitReply("White, I think.")
		asks := bot.Heard().Asks
		if last := asks[len(asks)-1]; slices.Contains(last.Tools, "mentor_ask") {
			t.Fatalf("%s's agent can still ask the mentor that its person took away: %v", app.Name, last.Tools)
		}
	})
}

// T4: a model on this device is offered where the device can run one. Where it can't, the row stands there and says why.
func TestJourneyLooksForALocalModel(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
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
