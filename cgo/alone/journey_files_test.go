//go:build sidecar_alone

package alone

// journey_files_test.go -- journey E, a person's own hand in the files of an agent: they edit while it wants to write, both
// change the same words, they look for a file, and they save what a run left on this device alone.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func readFile(path string) []call {
	return []call{{Name: "read", Arguments: map[string]any{"path": path}}}
}

// T44: while the person has a change that isn't saved, the agent's own waits. They see who waits, save, and both are there.
func TestJourneyEditsWhileAnAgentWaits(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(turn{After: "say", Calls: write("guests.txt", "Kim\nLee\n")}, turn{After: "result", Text: "Two guests so far."})
		bot.Say("Write down who comes.")
		bot.AwaitReply("Two guests so far.")
		bot.AwaitIdle()
		file := bot.OpenFile("guests.txt")
		defer file.Close()
		file.AwaitText("Kim\nLee\n")
		file.Type("Sam\n")

		bot.Script(
			turn{After: "say", Has: "Ann", Calls: []call{{Name: "edit", Arguments: map[string]any{"path": "guests.txt",
				"edits": []any{map[string]any{"oldText": "Lee\n", "newText": "Lee\nAnn\n"}}}}}},
			turn{After: "result", Has: `"parked"`, Text: "I wait until you have saved."},
			turn{After: "say", Has: savedAndRan, Calls: readFile("guests.txt")},
			turn{After: "result", Has: "Sam", Text: "Now there are four."},
		)
		bot.Say("Ann comes too.")
		file.AwaitWaiter()
		// it hears at once that its change waits, and nothing more before the person has saved
		bot.AwaitReply("I wait until you have saved.")
		if left := bot.Heard().Left; left != 2 {
			t.Fatalf("%s's agent went on while its person edits the file: %d turns left", app.Name, left)
		}
		file.Save("saved")
		bot.AwaitReply("Now there are four.")
		if heard := bot.AwaitScriptEnd(); !strings.Contains(heard.Asks[len(heard.Asks)-1].Text, "Ann") {
			t.Fatalf("%s lost the agent's change: %+v", app.Name, heard.Asks[len(heard.Asks)-1])
		}
	})
}

// T45: a branch that the agent switches to changes the file which the person has open. Changes in different places are
// joined; where both changed the same words the person says which stay, and nothing is lost.
func TestJourneyDecidesWhereTwoEditsMeet(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		letter := "Dear Kim\n\nwe come on Monday.\n\nSam\n"
		theirs := map[string]string{"joined": strings.Replace(letter, "Sam", "Sam and Lee", 1), "mine": "Hello Kim" + letter[len("Dear Kim"):],
			"theirs": "Hello Kim" + letter[len("Dear Kim"):], "copy": "Hello Kim" + letter[len("Dear Kim"):]}
		rounds := []string{"joined", "mine", "theirs", "copy"}
		made := []call{}
		for _, round := range rounds {
			path := round + "/letter.txt"
			made = slices.Concat(made, write(path, letter), git("-C", round, "init"), git("-C", round, "add", "-A"), git("-C", round, "commit", "-m", "A letter"),
				git("-C", round, "switch", "-c", "other"), write(path, theirs[round]), git("-C", round, "commit", "-a", "-m", "Another letter"), git("-C", round, "switch", "main"))
		}
		bot.Script(turn{After: "say", Calls: made}, turn{After: "result", Text: "There are four letters."})
		bot.Say("Write four letters.")
		bot.AwaitReply("There are four letters.")
		bot.AwaitIdle()

		switched := "The other one is there now: "
		for _, round := range rounds {
			path := round + "/letter.txt"
			file := bot.OpenFile(path)
			file.AwaitText(letter)
			file.Type("My ")
			bot.Script(turn{After: "say", Has: "the other " + round, Calls: git("-C", round, "switch", "other")}, turn{After: "result", Text: switched + round})
			bot.Say("Take the other " + round + ".")
			bot.AwaitReply(switched + round)
			bot.AwaitIdle()
			if round == "joined" {
				file.Save("merged")
			} else {
				file.Save("conflict")
				file.Decide(round)
			}
			file.Close()
		}

		want := map[string]string{"joined/letter.txt": "My " + theirs["joined"], "mine/letter.txt": "My " + letter, "theirs/letter.txt": theirs["theirs"], "copy/letter.txt": theirs["copy"]}
		for path, text := range want {
			first, _, _ := strings.Cut(text, "\n")
			bot.Script(turn{After: "say", Has: "Read " + path, Calls: readFile(path)}, turn{After: "result", Has: first, Text: path + " is as you say."})
			bot.Say("Read " + path)
			bot.AwaitReply(path + " is as you say.")
			bot.AwaitIdle()
			asks := bot.AwaitScriptEnd().Asks
			if last := asks[len(asks)-1].Text; strings.Contains(last, "My ") != strings.HasPrefix(text, "My ") || path == "joined/letter.txt" && !strings.Contains(last, "Sam and Lee") {
				t.Fatalf("%s's %s is %q, not %q", app.Name, path, last, text)
			}
		}
	})
}

// T46: the person looks for a file by a part of its name, sees which there are, and opens one. Words that no file has find
// nothing. A file that the agent wrote as it said those words belongs to them as well (DESIGN-COMPUTE 39.8), so the garden's list
// has a turn of its own.
func TestJourneyFindsAFile(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(
			turn{After: "say", Has: "Start my lists", Calls: slices.Concat(write("holiday-packing.txt", "Boots and a map\n"), write("holiday-budget.txt", "Two hundred for the train\n"))},
			turn{After: "result", Text: "Two lists are there."},
			turn{After: "say", Has: "And one for the garden", Calls: write("garden.txt", "Ivy\n")},
			turn{After: "result", Text: "The third is there too."},
		)
		bot.Say("Start my lists.")
		bot.AwaitReply("Two lists are there.")
		bot.Say("And one for the garden.")
		bot.AwaitReply("The third is there too.")
		bot.AwaitIdle()
		file := bot.FindFile("holiday", 2, "holiday-budget.txt")
		file.AwaitText("Two hundred for the train\n")
		file.Close()
		if app.ur != nil {
			// a shell finds what is in the folders that the person added
			folder := filepath.Join(app.directory, "lists")
			if err := os.MkdirAll(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"garden-own.txt", "holiday-own.txt"} {
				if err := os.WriteFile(filepath.Join(folder, name), []byte("Ivy\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "threads", "add", folder)
			shown := ""
			app.Until("finding the garden's list", func() bool {
				shown = app.Ur("find", "garden*")
				return strings.Contains(shown, "garden-own.txt")
			})
			if strings.Contains(shown, "holiday") {
				t.Fatalf("ur finds something else for garden*: %s", shown)
			}
			return
		}
		page := app.Open("FileEditor")
		defer page.Close()
		page.Act("Show", "zeppelin", bot.agentId, false)
		none := &editor{bot: bot, page: page, path: "zeppelin"}
		none.await("no file at all", func(file Snapshot, text string) bool {
			return !file.Bool("busy") && !file.Bool("reading") && file.at("cards") != nil && len(file.List("cards")) == 0
		})
	})
}

// T85: a run ends with a commit that its host doesn't have. The person looks at the push, leaves it, and then sends it.
func TestJourneySavesWorkThatWasLeft(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		path := bot.name + "/notes"
		address, key := app.world.gitRepository(t, path, "Bring bread."), app.world.ownKey(t, "")
		app.world.gitAllow(t, key.Public, path)
		app.SetUpGit("Dana Example", "dana@journeys.dev", key)
		app.AddRepository(address)
		add := func(end string) []turn {
			return []turn{{After: "say", Calls: git("clone", address, "notes")}, {After: "result", Calls: write("notes/README.md", "Bring bread and salt.\n")},
				{After: "result", Calls: git("-C", "notes", "commit", "-a", "-m", "Salt too")}, {After: "result", Text: end}}
		}
		bot.Script(add("It is written down.")...)
		bot.Say("Add salt to my notes.")
		bot.AwaitReply("It is written down.")
		bot.AwaitIdle()
		program := bot.Program()
		app.requireEverythingSaved()

		bot.Script(add("It is written down once more.")...)
		program.Run("It is written down once more.")
		left := app.OpenKept("pushes")
		defer left.Close()
		left.Push(false, "Salt too")
		before := app.world.gitCommits(t, path)
		if len(before) != 1 {
			t.Fatalf("%s pushed what its person only looked at: %q", app.Name, before)
		}
		left.Push(true, "Salt too")
		if commits := app.world.gitCommits(t, path); len(commits) != 2 || commits[0] != "Dana Example <dana@journeys.dev>|Salt too" {
			t.Fatalf("%s's push left %q at the host", app.Name, commits)
		}
		app.requireEverythingSaved()
	})
}

// T85: work that no host has stays on this device until the person deletes it.
func TestJourneyDeletesWorkThatWasLeft(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		begin := func(end string) []turn {
			return []turn{{After: "say", Calls: slices.Concat(write("notes/poem.txt", "The ivy\n"), git("-C", "notes", "init"), git("-C", "notes", "add", "-A"), git("-C", "notes", "commit", "-m", "A poem"))},
				{After: "result", Text: end}}
		}
		bot.Script(begin("Here is a poem.")...)
		bot.Say("Write me a poem.")
		bot.AwaitReply("Here is a poem.")
		bot.AwaitIdle()
		program := bot.Program()
		bot.Script(begin("Here is another poem.")...)
		program.Run("Here is another poem.")
		left := app.OpenKept("stays")
		defer left.Close()
		left.Delete()
		app.requireEverythingSaved()
	})
}
