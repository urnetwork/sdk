//go:build sidecar_alone

package alone

// journey_bot_test.go -- journey D: a person who has only this app works with their Bot. It answers and writes files, asks
// them something, is stopped, and is found again after the app has ended.

import (
	"strings"
	"testing"
)

// T1, T4, T86: the first message, on a model whose answers nobody else can read, and the agent's own files.
func TestJourneyTalksWithTheBot(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(
			turn{After: "say", Think: "A list is a file.", Text: "I write it down.", Calls: []call{{Name: "write", Arguments: map[string]any{"path": "list.txt", "content": "flour\nsalt\n"}}}},
			turn{After: "result", Calls: []call{{Name: "edit", Arguments: map[string]any{"path": "list.txt", "edits": []map[string]any{{"oldText": "salt", "newText": "sea salt"}}}}}},
			turn{After: "result", Calls: []call{{Name: "read", Arguments: map[string]any{"path": "list.txt"}}}},
			turn{After: "result", Has: "flour\nsea salt", Text: "Two things stand on the list."},
			turn{After: "say", Has: "And now", Text: "Nothing more to buy."},
		)
		bot.Say("Write my shopping list: flour and salt.")
		bot.AwaitReply("Two things stand on the list.")
		bot.AwaitIdle()
		bot.Say("And now?")
		bot.AwaitReply("Nothing more to buy.")
		bot.AwaitIdle()
		for _, ask := range bot.AwaitScriptEnd().Asks {
			if !ask.Answered || !ask.Whole || ask.Model == "" {
				t.Errorf("%s's model was asked something else, or not to the end: %+v", app.Name, ask)
			}
		}
	})
}

func askHowMany(why string) call {
	return call{Name: "ask_person", Arguments: map[string]any{"why": why, "questions": []map[string]any{{
		"header": "Guests", "question": "How many guests come?", "recommended": 0,
		"options": []map[string]any{{"label": "Four", "description": "One table"}, {"label": "Twelve", "description": "Three tables"}},
	}}}}
}

// T32: the agent asks its person, who answers with a choice and later in their own words.
func TestJourneyAnswersItsBot(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(
			turn{After: "say", Has: "Plan the dinner", Calls: []call{askHowMany("The room depends on it.")}},
			waitsForAnswer(),
			turn{After: "say", Has: "Twelve", Text: "Then it is the large room."},
			turn{After: "say", Has: "Ask me again", Calls: []call{askHowMany("The food depends on it.")}},
			waitsForAnswer(),
			turn{After: "say", Has: "nine and a dog", Text: "Then I count nine plates."},
		)
		bot.Say("Plan the dinner.")
		bot.Answer("Twelve", "")
		bot.AwaitReply("Then it is the large room.")
		bot.AwaitIdle()
		bot.Say("Ask me again about the food.")
		bot.Answer("", "nine and a dog")
		bot.AwaitReply("Then I count nine plates.")
		bot.AwaitScriptEnd()
	})
}

// T32, T9: a question still waits after the app has ended, and its answer is taken.
func TestJourneyAnswersItsBotAfterARestart(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(turn{After: "say", Calls: []call{askHowMany("The room depends on it.")}}, waitsForAnswer())
		bot.Say("Plan the dinner.")
		bot.AwaitScriptEnd()
		bot.awaitQuestion()
		bot.Close()
		app.Restart()
		app.AwaitOnline()
		bot.Reopen()
		bot.Script(turn{Has: "Four", Text: "Then it is the small room."})
		bot.Answer("Four", "")
		bot.AwaitReply("Then it is the small room.")
	})
}

// T1: Stop ends an answer in the middle; what was said stays, and the next message is answered.
func TestJourneyStopsTheBot(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(turn{After: "say", Text: "First the long part. ", Hold: true, Calls: []call{{Name: "write", Arguments: map[string]any{"path": "never.txt", "content": "never"}}}})
		bot.Say("Tell me all of it.")
		bot.AwaitReply("First the long part.")
		bot.Stop()
		bot.Script(
			turn{After: "say", Has: "only the end", Calls: []call{{Name: "ls", Arguments: map[string]any{}}}},
			turn{After: "result", Text: "The end is short."},
		)
		bot.Say("Tell me only the end.")
		bot.AwaitReply("The end is short.")
		for _, ask := range bot.AwaitScriptEnd().Asks {
			if ask.Role == "tool" && strings.Contains(ask.Text, "never.txt") {
				t.Errorf("%s's agent wrote a file after Stop: %+v", app.Name, ask)
			}
		}
	})
}

// T1, T9: the app ends with no word in the middle of an answer. The session is in the list, says that it was cut off, and
// goes on.
func TestJourneyGoesOnWithTheBot(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(
			turn{After: "say", Text: "The first chapter is done."},
			turn{After: "say", Has: "second", Text: "The second chapter begins. ", Hold: true},
		)
		bot.Say("Write the first chapter.")
		bot.AwaitReply("The first chapter is done.")
		bot.AwaitIdle()
		bot.Say("Write the second one.")
		bot.AwaitReply("The second chapter begins.")
		bot.Close()
		app.Crash()
		app.AwaitOnline()
		bot.Reopen()
		bot.AwaitReply("The first chapter is done.")
		bot.Script(turn{Has: "Go on", Text: "The second chapter is done too."})
		bot.GoOn()
		bot.AwaitReply("The second chapter is done too.")
		bot.AwaitScriptEnd()
	})
}
