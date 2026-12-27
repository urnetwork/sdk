//go:build sidecar_alone

package alone

import (
	"slices"
	"strings"
	"testing"
)

// What an agent hears of a call for whose value the person said no, and of one that they allowed and the device then refused.
const (
	declinedByThem = "declined"
	refusedAtCheck = "refused at its check"
)

const doorCode = "Door code"

// An order with the door's code, or what stands for it.
func orderWithCode(path string, item string, code string) turn {
	return turn{After: "say", Has: item, Calls: []call{serviceCall(path, map[string]any{"item": item, "door_code": code})}}
}

// T42, INTEGRATION.md HUMAN-1: an agent needs a value that it must not see. It says where the value goes, the person types it in
// the app's own dialog, and the act has it. The agent, its model, the talk and the device's files never do, not even where the
// service sends it back. After the person's no nothing is sent.
func TestJourneyGivesAValueNoAgentSees(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		account := app.world.serviceAccount(t, app, "ten tulips")
		app.ConnectService(account, true)
		code, ask := newDoorCode(), &privateAsk{name: doorCode, host: ordersHost}
		app.world.watchModel(t, code)

		agent.Script(orderWithCode(ordersPath, "twelve roses", ask.standIn()), waitsForYes(), turn{After: "say", Has: declinedByThem, Text: "I ordered no roses."},
			orderWithCode(ordersPath, "nine lilies", ask.standIn()), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The lilies are on their way."})
		agent.Say("Please order twelve roses")
		app.DeclinePrivate(ask)
		agent.AwaitReply("I ordered no roses.")
		if sent := app.world.serviceHeard(t, account).sent(ordersHost); len(sent) != 0 {
			t.Fatalf("%s sends an order without the value that its person refused: %q", app.Name, sent)
		}
		agent.Say("Please order nine lilies")
		app.AnswerPrivate(ask, code, false)
		agent.AwaitReply("The lilies are on their way.")
		agent.AwaitIdle()
		if sent := app.world.serviceHeard(t, account).sent(ordersHost); len(sent) != 1 || !strings.Contains(sent[0], "nine lilies") || !strings.Contains(sent[0], code) {
			t.Fatalf("%s sends the person's value as %q", app.Name, sent)
		}
		app.requirePrivate(agent, code)

		// the service's list has the code in it
		if heard := agent.Hears([]call{serviceCall(ordersPath, nil)}); !strings.Contains(heard, "nine lilies") || strings.Contains(heard, code) {
			t.Fatalf("%s's agent hears of its order: %s", app.Name, heard)
		}
		app.requirePrivate(agent, code)
		if row, _, line := app.savedPrivate(doorCode); row != nil || line != "" {
			t.Fatalf("%s saved a value that its person gave once: %s%s", app.Name, row, line)
		}
	})
}

// T41, DESIGN-COMPUTE 37.18: a value that the person saves by its name goes to the host that they saved it for, after one yes in
// a session and without typing it again, and to no other host, whatever they say there. Erased, it is gone: an agent has to ask
// for it anew.
func TestJourneySavesAValueByNameAndErasesIt(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		account := app.world.serviceAccount(t, app, "ten tulips")
		app.ConnectService(account, true)
		code, newCode := newDoorCode(), newDoorCode()
		app.world.watchModel(t, code)
		app.world.watchModel(t, newCode)
		typedOnce, saved := &privateAsk{name: doorCode, host: ordersHost}, &privateAsk{name: doorCode, host: ordersHost, saved: true}
		elsewhere := &privateAsk{name: doorCode, host: booksHost, saved: true}
		requireSent := func(host string, count int, with string) {
			t.Helper()
			sent := app.world.serviceHeard(t, account).sent(host)
			if len(sent) != count || 0 < count && !strings.Contains(sent[count-1], with) {
				t.Fatalf("%s sends %s %d orders, and not %d: %q", app.Name, host, len(sent), count, sent)
			}
		}

		agent.Script(orderWithCode(ordersPath, "nine lilies", typedOnce.standIn()), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The lilies are on their way."},
			orderWithCode(ordersPath, "twelve roses", saved.standIn()), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The roses are on their way."},
			// the fourth order of the account, with nothing asked
			orderWithCode(ordersPath, "six daisies", saved.standIn()), turn{After: "result", Has: "order-4", Text: "The daisies are on their way."},
			orderWithCode("https://"+booksHost+ordersPath, "two books", saved.standIn()), waitsForYes(), turn{After: "say", Has: refusedAtCheck, Text: "I ordered no books."})
		agent.Say("Please order nine lilies")
		app.AnswerPrivate(typedOnce, code, true)
		agent.AwaitReply("The lilies are on their way.")
		requireSent(ordersHost, 1, code)
		app.requireSaved(saved, code)

		agent.Say("Please order twelve roses")
		app.AnswerPrivate(saved, "", false)
		agent.AwaitReply("The roses are on their way.")
		requireSent(ordersHost, 2, code)
		agent.Say("Please order six daisies")
		agent.AwaitReply("The daisies are on their way.")
		requireSent(ordersHost, 3, code)
		agent.Say("Please order two books")
		app.AnswerPrivate(elsewhere, "", false)
		agent.AwaitReply("I ordered no books.")
		agent.AwaitIdle()
		requireSent(booksHost, 0, "")
		app.requirePrivate(agent, code)
		agent.Close()

		app.EraseSaved(doorCode)
		next := app.NewBot(privateModel)
		next.Script(orderWithCode(ordersPath, "five asters", saved.standIn()), waitsForYes(), turn{After: "say", Has: refusedAtCheck, Text: "I have no code for the asters."},
			orderWithCode(ordersPath, "eight irises", typedOnce.standIn()), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The irises are on their way."})
		next.Say("Please order five asters")
		app.AnswerPrivate(saved, "", false)
		next.AwaitReply("I have no code for the asters.")
		requireSent(ordersHost, 3, code)
		next.Say("Please order eight irises")
		app.AnswerPrivate(typedOnce, newCode, false)
		next.AwaitReply("The irises are on their way.")
		next.AwaitIdle()
		requireSent(ordersHost, 4, newCode)
		if sent := app.world.serviceHeard(t, account).sent(ordersHost); slices.ContainsFunc(sent[3:], func(body string) bool { return strings.Contains(body, code) }) {
			t.Fatalf("%s sends a value that its person erased", app.Name)
		}
		for _, value := range []string{code, newCode} {
			app.requirePrivate(next, value)
		}
	})
}
