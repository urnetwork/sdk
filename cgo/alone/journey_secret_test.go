//go:build sidecar_alone

package alone

import (
	"slices"
	"strings"
	"testing"
)

// What an agent hears of a call for whose value the person said no, and of one with a value that they no longer keep.
const (
	declinedByThem = "declined"
	notApproved    = "human-only input was not approved"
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
		if app.kind != "mac-store" {
			// a Mac has both ways: its key, and without one its unlock
			app.AddApprovalKey()
		}
		account := app.world.serviceAccount(t, app, "ten tulips")
		app.ConnectService(account, true)
		code, ask := newDoorCode(), &privateAsk{name: doorCode, host: ordersHost}
		app.world.watchModel(t, code)

		agent.Script(orderWithCode(ordersPath, "twelve roses", ask.standIn()), waitsForYes(), turn{After: "say", Has: declinedByThem, Text: "I ordered no roses."},
			orderWithCode(ordersPath, "nine lilies", ask.standIn()), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The lilies are on their way."})
		agent.Say("Please order twelve roses")
		agent.AwaitParked()
		app.DeclinePrivate(ask)
		agent.AwaitReply("I ordered no roses.")
		if sent := app.world.serviceHeard(t, account).sent(ordersHost); len(sent) != 0 {
			t.Fatalf("%s sends an order without the value that its person refused: %q", app.Name, sent)
		}
		agent.Say("Please order nine lilies")
		agent.AwaitParked()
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
// a session and without typing it again. For another host the app says where the saved one goes, and asks for a value anew.
// Erased, it is gone at once, also for the session that filled it just before: an agent has to ask for it again.
//
// The unlock of a computer without an approval key is a yes to one call (37.15): there each call asks, and the dialog saves nothing.
// ur's person saves the value by a command of its own. A desktop app has none, so its person types the value for each call, and an
// agent that names a saved one is refused.
func TestJourneySavesAValueByNameAndErasesIt(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		holdsKey := app.holdsKey()
		account := app.world.serviceAccount(t, app, "ten tulips")
		app.ConnectService(account, true)
		code, booksCode, newCode := newDoorCode(), newDoorCode(), newDoorCode()
		for _, value := range []string{code, booksCode, newCode} {
			app.world.watchModel(t, value)
		}
		typedOnce, saved := &privateAsk{name: doorCode, host: ordersHost}, &privateAsk{name: doorCode, host: ordersHost, saved: true}
		elsewhere := &privateAsk{name: doorCode, host: booksHost, savedFor: ordersHost}
		requireSaved := func() { t.Helper(); app.requireSaved(saved, code) }
		savedCode, unknown := "", saved.standIn()
		if saves := holdsKey || app.ur != nil; !saves {
			saved, elsewhere, savedCode = typedOnce, &privateAsk{name: doorCode, host: booksHost}, code
			requireSaved = func() {
				t.Helper()
				if row, _, _ := app.savedPrivate(doorCode); row != nil {
					t.Fatalf("%s saved a value that its person gave for one call: %s", app.Name, row)
				}
			}
		}
		// the third order runs with nothing asked where a yes holds for the session
		daisies := []turn{orderWithCode(ordersPath, "six daisies", saved.standIn()), {After: "result", Has: "order-4", Text: "The daisies are on their way."}}
		if !holdsKey {
			daisies = []turn{daisies[0], waitsForYes(), {After: "say", Has: approvedAndRan, Text: "The daisies are on their way."}}
		}
		requireSent := func(host string, count int, with string) {
			t.Helper()
			sent := app.world.serviceHeard(t, account).sent(host)
			if len(sent) != count || 0 < count && !strings.Contains(sent[count-1], with) {
				t.Fatalf("%s sends %s %d orders, and not %d: %q", app.Name, host, len(sent), count, sent)
			}
		}

		agent.Script(append(append([]turn{
			orderWithCode(ordersPath, "nine lilies", typedOnce.standIn()), waitsForYes(), {After: "say", Has: approvedAndRan, Text: "The lilies are on their way."},
			orderWithCode(ordersPath, "twelve roses", saved.standIn()), waitsForYes(), {After: "say", Has: approvedAndRan, Text: "The roses are on their way."},
		}, daisies...),
			orderWithCode("https://"+booksHost+ordersPath, "two books", elsewhere.standIn()), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The books are on their way."})...)
		agent.Say("Please order nine lilies")
		agent.AwaitParked()
		app.AnswerPrivate(typedOnce, code, holdsKey)
		agent.AwaitReply("The lilies are on their way.")
		requireSent(ordersHost, 1, code)
		if app.ur != nil {
			app.SavePrivate(typedOnce, code)
		}
		requireSaved()

		agent.Say("Please order twelve roses")
		agent.AwaitParked()
		app.AnswerPrivate(saved, savedCode, false)
		agent.AwaitReply("The roses are on their way.")
		requireSent(ordersHost, 2, code)
		agent.Say("Please order six daisies")
		if !holdsKey {
			agent.AwaitParked()
			app.AnswerPrivate(saved, savedCode, false)
		}
		agent.AwaitReply("The daisies are on their way.")
		requireSent(ordersHost, 3, code)
		agent.Say("Please order two books")
		agent.AwaitParked()
		app.AnswerPrivate(elsewhere, booksCode, false)
		agent.AwaitReply("The books are on their way.")
		agent.AwaitIdle()
		requireSent(booksHost, 1, booksCode)
		requireSaved()

		if saved.saved {
			app.EraseSaved(doorCode)
		}
		next := (*bot)(nil)
		for _, session := range []func() *bot{
			func() *bot { return agent },
			func() *bot {
				agent.Close()
				next = app.NewBot(privateModel)
				return next
			},
		} {
			asks := session()
			if heard := asks.Hears(orderWithCode(ordersPath, "five asters", unknown).Calls); !strings.Contains(heard, notApproved) {
				t.Fatalf("%s's agent hears of a value that its person doesn't keep: %s", app.Name, heard)
			}
			requireSent(ordersHost, 3, code)
			for _, value := range []string{code, booksCode} {
				app.requirePrivate(asks, value)
			}
		}
		next.Script(orderWithCode(ordersPath, "eight irises", typedOnce.standIn()), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The irises are on their way."})
		next.Say("Please order eight irises")
		next.AwaitParked()
		app.AnswerPrivate(typedOnce, newCode, false)
		next.AwaitReply("The irises are on their way.")
		next.AwaitIdle()
		requireSent(ordersHost, 4, newCode)
		heard := app.world.serviceHeard(t, account)
		if slices.ContainsFunc(append(heard.sent(ordersHost)[3:], heard.sent(booksHost)...), func(body string) bool { return strings.Contains(body, code) }) {
			t.Fatalf("%s sends the saved value to another host, or after its erasure", app.Name)
		}
		app.requirePrivate(next, newCode)
	})
}
