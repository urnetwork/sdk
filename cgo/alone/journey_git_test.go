//go:build sidecar_alone

package alone

// journey_git_test.go -- journey E, Git: a person's repository at a git host of their own, their own SSH key, and an agent
// that clones it, commits under their name, and pushes only what they said yes to.

import (
	"slices"
	"strings"
	"testing"
)

func git(args ...string) []call {
	return []call{{Name: "git", Arguments: map[string]any{"args": args}}}
}

func write(path string, content string) []call {
	return []call{{Name: "write", Arguments: map[string]any{"path": path, "content": content}}}
}

// T78, T79, T80, T83, kind 34: clone, commit, a push with a yes and one with a no.
func TestJourneyPushesWithThePersonsKey(t *testing.T) {
	// Alone on its server: it reads every key that the Git host heard of.
	forEachApp(t, func(t *testing.T, app *App) {
		bot := app.StartBot()
		app.AddApprovalKey()
		path := bot.name + "/notes"
		address, key := app.world.gitRepository(t, path, "Bring bread."), app.world.ownKey(t, "correct horse")
		app.world.gitAllow(t, key.Public, path)
		app.SetUpGit("Dana Example", "dana@journeys.dev", key)
		app.AddRepository(address)

		bot.Script(
			turn{After: "say", Has: "Add salt", Calls: git("clone", address, "notes")},
			turn{After: "result", Calls: []call{{Name: "read", Arguments: map[string]any{"path": "notes/README.md"}}}},
			turn{After: "result", Has: "Bring bread.", Calls: write("notes/README.md", "Bring bread and salt.\n")},
			turn{After: "result", Calls: git("-C", "notes", "commit", "-a", "-m", "Salt too")},
			turn{After: "result", Calls: git("-C", "notes", "push", "origin", "main")},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Text: "The salt is at the host."},
		)
		bot.Say("Add salt to my notes and push them.")
		app.Approve("git_push", path)
		bot.AwaitReply("The salt is at the host.")
		bot.AwaitIdle()
		want := []string{"Dana Example <dana@journeys.dev>|Salt too", "Robin <robin@journeys.dev>|The first line"}
		if commits := app.world.gitCommits(t, path); !slices.Equal(commits, want) {
			t.Fatalf("%s's yes left %q at the host, not %q", app.Name, commits, want)
		}

		bot.Script(
			turn{After: "say", Has: "Empty my notes", Calls: write("notes/README.md", "Bring nothing.\n")},
			turn{After: "result", Calls: git("-C", "notes", "commit", "-a", "-m", "Nothing at all")},
			turn{After: "result", Calls: git("-C", "notes", "push", "origin", "main")},
			waitsForYes(),
			turn{After: "say", Has: refusedByThem, Text: "The host stays as it was."},
		)
		bot.Say("Empty my notes and push them.")
		app.Refuse("git_push", path)
		bot.AwaitReply("The host stays as it was.")
		if commits := app.world.gitCommits(t, path); !slices.Equal(commits, want) {
			t.Fatalf("%s's no left %q at the host, not %q", app.Name, commits, want)
		}
		app.requireNoRequest("git_push")
		app.world.requireOwnKeyAlone(t, key)
		bot.AwaitScriptEnd()
	})
}

// T83, kind 33: a repository that isn't on the list is asked about when the agent wants it. A no holds for the whole session, and a
// new session asks anew.
func TestJourneyAnAgentAsksForARepository(t *testing.T) {
	// Alone on its server: it reads every key that the Git host heard of.
	forEachApp(t, func(t *testing.T, app *App) {
		bot := app.StartBot()
		app.AddApprovalKey()
		known, other := bot.name+"/known", bot.name+"/other"
		key := app.world.ownKey(t, "")
		for _, path := range []string{known, other} {
			app.world.gitAllow(t, key.Public, path)
		}
		app.SetUpGit("Dana Example", "dana@journeys.dev", key)
		// the host is known through this one
		app.AddRepository(app.world.gitRepository(t, known, "Known."))
		address := app.world.gitRepository(t, other, "The other one.")

		bot.Script(
			turn{After: "say", Has: "my other repository", Calls: git("clone", address, "other")},
			waitsForYes(),
			turn{After: "say", Has: refusedByThem, Text: "Then I leave it."},
			turn{After: "say", Has: "after all", Calls: git("clone", address, "other")},
			turn{After: "result", Has: "approval denied", Text: "You said no to that."},
		)
		bot.Say("Read my other repository.")
		app.Refuse("git_repository_use", other)
		bot.AwaitReply("Then I leave it.")
		bot.AwaitIdle()
		if slices.ContainsFunc(app.world.gitHeard(t), func(event string) bool { return strings.HasPrefix(event, "exec ") && strings.Contains(event, other) }) {
			t.Fatalf("%s opened the repository that the person refused", app.Name)
		}
		bot.Say("Read it after all.")
		bot.AwaitReply("You said no to that.")
		app.requireNoRequest("git_repository_use")
		bot.AwaitScriptEnd()
		bot.Close()

		next := app.NewBot(privateModel)
		next.Script(
			turn{After: "say", Has: "my other repository", Calls: git("clone", address, "other")},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Calls: []call{{Name: "read", Arguments: map[string]any{"path": "other/README.md"}}}},
			turn{After: "result", Has: "The other one.", Text: "I have read it."},
		)
		next.Say("Read my other repository, please.")
		app.Approve("git_repository_use", other)
		next.AwaitReply("I have read it.")
		app.world.requireOwnKeyAlone(t, key)
		next.AwaitScriptEnd()
	})
}
