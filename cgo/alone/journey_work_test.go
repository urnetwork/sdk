//go:build sidecar_alone

package alone

// journey_work_test.go -- journey E, work: files that an agent and its person both change, and skills.

import (
	"strings"
	"testing"
)

// T1, T44: an agent makes a file, reads it and edits it; the person opens it, changes it, and the agent reads that.
func TestJourneySharesAFileWithItsAgent(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		read := []call{{Name: "read", Arguments: map[string]any{"path": "plants.txt"}}}
		bot.Script(
			turn{After: "say", Calls: []call{{Name: "write", Arguments: map[string]any{"path": "plants.txt", "content": "ivy on Monday\nfern on Tuesday\n"}}}},
			turn{After: "result", Calls: read},
			turn{After: "result", Has: "fern on Tuesday", Calls: []call{{Name: "edit", Arguments: map[string]any{"path": "plants.txt",
				"edits": []any{map[string]any{"oldText": "fern on Tuesday", "newText": "fern on Friday"}}}}}},
			turn{After: "result", Text: "The list is in plants.txt."},
			turn{After: "say", Calls: read},
			turn{After: "result", Has: "moss on Sunday", Text: "And the moss on Sunday."},
		)
		bot.Say("Write down when I water the plants.")
		bot.AwaitReply("The list is in plants.txt.")
		bot.AwaitIdle()
		file := bot.OpenFile("plants.txt")
		file.AwaitText("ivy on Monday\nfern on Friday\n")
		file.Type("moss on Sunday\n")
		file.Save("saved")
		file.Close()
		bot.Say("I added one.")
		bot.AwaitReply("And the moss on Sunday.")
		bot.AwaitScriptEnd()
	})
}

// T54, T55: the skills that come with the app are there to read, one by one, and an agent reads the same one.
func TestJourneyOpensASkill(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		if app.ur == nil {
			skills := app.Open("Skills")
			defer skills.Close()
			list := skills.Await("the skills", func(page Snapshot) bool {
				return page.Text("read.state") == "content" && 0 < len(page.List("categories"))
			})
			skill := list.List("categories")[0].List("skills")[0]
			page := app.Open("SkillGet", skill.Text("name"))
			defer page.Close()
			page.Await("the skill "+skill.Text("name"), func(page Snapshot) bool {
				return page.Text("skill.name") == skill.Text("name") && page.Text("skill.summary") != ""
			})
		}
		bot.Script(
			turn{After: "say", Calls: []call{{Name: "skill_read", Arguments: map[string]any{"name": "sidecar-support"}}}},
			turn{After: "result", Has: "sidecar", Text: "I read how to ask for help."},
		)
		bot.Say("How do I get help here?")
		bot.AwaitReply("I read how to ask for help.")
		bot.AwaitScriptEnd()
	})
}

// T1: a session of many talks. What is on the screen stays a small part of it, older text comes from the device's storage as
// the person goes up, all the way to the first words, and the same after a restart.
func TestJourneyReadsBackALongTalk(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		// each answer is some 24 KB: together they are ten times what a screen may hold of a talk
		const talkCount = 60
		bot := app.StartBot()
		for i := range talkCount {
			answer := strings.Repeat("The ivy grows along the wall and the fern stands in its shade. ", 380) + "This was answer " + ordinal(i) + "."
			bot.Script(turn{After: "say", Text: answer})
			bot.Say("Tell me more, question " + ordinal(i) + ".")
			bot.AwaitReply("This was answer " + ordinal(i) + ".")
			bot.AwaitIdle()
		}
		if bot.terminal != nil {
			bot.Close()
			for _, words := range []string{"question " + ordinal(0) + ".", "This was answer " + ordinal(talkCount-1) + "."} {
				if shown := app.Ur("harness", "show", bot.name); !strings.Contains(shown, words) {
					t.Fatalf("ur's record of a long talk has no %q", words)
				}
			}
			return
		}
		bot.requireAllReadable(talkCount)
		bot.Close()
		app.Restart()
		app.AwaitOnline()
		bot.Reopen()
		bot.requireAllReadable(talkCount)
	})
}
