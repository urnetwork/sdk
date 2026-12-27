//go:build sidecar_alone

package alone

// shared_harness_test.go -- a Claude Code that is open on a person's computer (claude_test.go), as the session that they let a
// teammate use.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Claude Code in a folder with a file that git tracks and one that it doesn't. It was told what is planned, and goes by a name.
func (self *App) claudeFor(guest *App, tool *urApp, told string, tracked string) (*claude, *teamSession) {
	self.t.Helper()
	opened := self.OpenClaude(tool, "party")
	opened.tracks("guests.txt", tracked)
	if err := os.WriteFile(filepath.Join(opened.folder, "presents.txt"), []byte("A kite for Kim."), 0o600); err != nil {
		self.t.Fatal(err)
	}
	opened.Say(told)
	opened.press(&claudeKeys{Name: "party"})
	name := opened.await(claudeNamed).Text
	opened.press(&claudeKeys{Answer: "I keep that in mind."})
	opened.await(claudeRests)
	return opened, &teamSession{giver: self, guest: guest, bot: &bot{app: self, talk: newTalk()}, name: name}
}

// The person's folder is a repository of git's, with the file name in it.
func (self *claude) tracks(name string, content string) {
	self.app.t.Helper()
	index, err := (&sidecar.GitIndex{Entries: []*sidecar.GitIndexEntry{{Path: name, Mode: sidecar.EvsGitModeFile}}}).Encode()
	if err != nil {
		self.app.t.Fatal(err)
	}
	repository := filepath.Join(self.folder, ".git")
	if err := os.MkdirAll(repository, 0o700); err != nil {
		self.app.t.Fatal(err)
	}
	for path, content := range map[string][]byte{filepath.Join(repository, "HEAD"): []byte("ref: refs/heads/main\n"),
		filepath.Join(repository, "index"): index, filepath.Join(self.folder, name): []byte(content)} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			self.app.t.Fatal(err)
		}
	}
}

// Nothing that a teammate asked for reached the harness or its folder.
func (self *claude) requireUntouched(name string, content string) {
	self.app.t.Helper()
	select {
	case shows, open := <-self.shown:
		self.app.t.Errorf("Claude Code shows %+v (open: %v) for a teammate's task", shows, open)
	default:
	}
	if kept, err := os.ReadFile(filepath.Join(self.folder, name)); err != nil || string(kept) != content {
		self.app.t.Errorf("the person's own %s is %q now, %v", name, kept, err)
	}
}

// The person shows their Claude Code to the Team, and the guest uses it: the task is worked on in a copy, which knows what was
// said and has the files that git tracks. The harness hears nothing of it, and the person's folder stays as it is.
func requireHarnessShared(t *testing.T, giver *App, tool *urApp, guest *App) {
	t.Helper()
	giver.world.credit(t, giver.NetworkId, 5*usd)
	giver.AcceptTiers()
	const guests = "Sam and Robin"
	opened, session := giver.claudeFor(guest, tool, "There is cake at four, for everybody in guests.txt.", guests)
	session.AwaitUnseen()
	if giver.ur == nil {
		// what goes to the Team is there to read before the switch; ur asks with it
		page := session.openOwn()
		page.Await("the folder whose files are copied", func(page Snapshot) bool {
			return page.Bool("page.is_copied") && !page.Bool("page.shown") && page.Text("page.folder") == opened.folder
		})
		page.Close()
	}
	session.Share()
	session.GiveAway(5, "for the invitation")

	read := func(path string) []call { return []call{{Name: "read", Arguments: map[string]any{"path": path}}} }
	invitation := "Sam, Robin, there is cake at four."
	session.bot.Script(
		turn{After: "say", Has: "Write the invitation", Calls: read("SESSION-SO-FAR.md")},
		turn{After: "result", Has: "There is cake at four", Calls: read("guests.txt")},
		turn{After: "result", Has: guests, Calls: read("presents.txt")},
		turn{After: "result", Calls: []call{{Name: "write", Arguments: map[string]any{"path": "guests.txt", "content": "Nobody"}}}},
		turn{After: "result", Text: invitation},
	)
	session.Give("Write the invitation")
	session.AwaitAnswer("waiting", invitation)
	session.Decide("Write the invitation", invitation, true)
	session.AwaitAnswer("sent", invitation)
	for _, ask := range session.bot.AwaitScriptEnd().Asks {
		if strings.Contains(ask.Text, "A kite for Kim") {
			t.Errorf("%s gives a teammate's task a file that git doesn't track", giver.Name)
		}
	}
	opened.requireUntouched("guests.txt", guests)

	session.End()
	session.AwaitEnded()
	session.AwaitNobodyHasIt()
}
