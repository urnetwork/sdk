//go:build sidecar_alone

package alone

// journey_own_harness_test.go -- a task for the Claude Code that is open on the person's own computer (T19 to T22; INTEGRATION.md
// BOT-6): the person sends it from this app, reads first who can read it, and answers what the harness asks before it runs a
// command. Their yes runs it, their no doesn't, and the harness goes on after both.
//
// The computer is ur's own, and Windows' and Linux's app's, whose daemon the person's ur on the same computer speaks to. A phone, a
// Mac and a browser run no ur, so there it is another computer of the person's, with ur on it. No app brings ur, which a harness
// needs: the person has it from us beside the app.
//
// Claude Code is a stand-in (claude_test.go). The files, the hooks, the MCP server, the daemon, the offer, the run and the answer are
// the release's.
//
// The release hands a task to no harness yet: each way in sidecar's harness_attached_paths.json is open until its live check has
// passed, so the journey is red in every app, and says so. server/sidecare2e/testdata/alone/harness_attached_paths.json is the same
// file with Claude Code's hooks as passed, for the journeys' programs alone. Its commit is made up: it stands for a check that nobody
// has run, and is no word on the release. Nothing uses it before whoever builds those programs puts it in their overlay.

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The person's computer with ur on it: whose app it is, and its ur.
func (self *App) computerWithUr() (computer *App, tool *urApp) {
	self.t.Helper()
	switch self.Name {
	case "ur":
		return self, self.ur
	case "windows", "linux":
		tool = &urApp{program: filepath.Join(filepath.Dir(self.program), "ur"), directory: self.directory, environment: self.environment()}
		if self.world.TrustFile == "" {
			tool.environment = append(tool.environment, "SSL_CERT_FILE="+self.world.CaFile)
		}
		return self, tool
	}
	computer = self.Beside("ur")
	computer.SignIn(self)
	self.LetIn(computer, computer.AwaitWaiting())
	computer.AwaitOnline()
	return computer, computer.ur
}

// A task that the person sent to a session, and where they follow it: the page of the runs, or in ur the command that sent it.
type sentTask struct {
	app      *App
	id       string
	page     *View
	terminal *terminal
}

// Waits until this app knows of a session that is open on claudeModel. Nothing is sent before.
func (self *App) awaitSessionOffer(page *View) {
	self.t.Helper()
	why := "the app says that no session is open"
	if !sidecar.AttachedDeliveryEnabled("claude", claudeVersion, "hook") {
		// one look is enough
		why = "this release hands no harness a task: each way in sidecar's harness_attached_paths.json is open, and none has passed"
	}
	for end := time.Now().Add(waitTimeout); ; time.Sleep(time.Second) {
		found := false
		if self.ur != nil {
			listed, err := self.ur.enter(self.t.Context(), nil, "models", "--harness")
			found = err == nil && strings.Contains(listed, claudeModel)
		} else {
			page.Act("Send", "", claudeModel, "", "auto", "Is anybody there?")
			step := page.Await("what becomes of a task", func(page Snapshot) bool {
				return page.Text("send.step") == "no_session" || page.Text("send.step") == "tiers" || page.Text("send.step") == "failed"
			}).Text("send.step")
			page.Act("CancelSend")
			page.Await("an end of it", func(page Snapshot) bool { return page.Text("send.step") == "" })
			found = step == "tiers"
		}
		if found {
			return
		}
		if !sidecar.AttachedDeliveryEnabled("claude", claudeVersion, "hook") || !time.Now().Before(end) {
			self.t.Fatalf("%s sees no session of the Claude Code that is open on the person's computer: %s", self.Name, why)
		}
	}
}

// Sends task. The first one waits until the person accepted who can read it, and a no leaves it unsent.
func (self *App) SendTask(page *View, task string, first bool) *sentTask {
	self.t.Helper()
	sent := &sentTask{app: self, page: page}
	if self.ur != nil {
		if first {
			refused := self.Terminal("run", "--model="+claudeModel, task)
			refused.Await("or anything else for Not now: ")
			refused.Type("n")
			if refused.AwaitEnd(); refused.err == nil {
				self.t.Errorf("ur sends a task whose readers the person didn't accept: %s", refused.all())
			}
		}
		sent.terminal = self.Terminal("run", "--model="+claudeModel, task)
		if first {
			sent.terminal.Await("or anything else for Not now: ")
			sent.terminal.Type("y")
		}
		sent.terminal.Await("Send a task to ")
		if asked := sent.terminal.AwaitText("[y/N] "); !strings.Contains(asked, task) {
			self.t.Errorf("ur asks for a yes to a task and doesn't show it: %s", asked)
		}
		sent.terminal.Type("y")
		sent.terminal.Await("\nrun ")
		return sent
	}
	send := func() Snapshot {
		page.Act("Send", "", claudeModel, "", "auto", task)
		return page.Await("what becomes of the task", func(page Snapshot) bool {
			step := page.Text("send.step")
			return step == "tiers" || step == "failed" || step == "no_session" || step == "" && page.Text("sent_run_id") != sent.id
		})
	}
	sent.id = page.Now().Text("sent_run_id")
	shown := send()
	if first {
		if shown.Text("send.step") != "tiers" || !shown.Bool("send.needs_tiers") {
			self.t.Fatalf("%s doesn't say who can read the task before it sends it: %s", self.Name, shown)
		}
		page.Act("CancelSend")
		if left := page.Await("an end of it", func(page Snapshot) bool { return page.Text("send.step") == "" }); left.Number("run_count") != 0 {
			self.t.Errorf("%s has sent a task whose readers the person didn't accept: %s", self.Name, left)
		}
		send()
		// the same page asks, and once it is accepted the task goes by itself
		self.AcceptTiers()
	}
	shown = page.Await("the run of the task", func(page Snapshot) bool {
		step := page.Text("send.step")
		return page.Text("sent_run_id") != sent.id || step == "failed" || step == "no_session"
	})
	if shown.Text("sent_run_id") == sent.id {
		self.t.Fatalf("%s sends no task to the open session: %s", self.Name, shown)
	}
	sent.id = shown.Text("sent_run_id")
	page.Act("OpenRun", sent.id)
	return sent
}

// Waits until the task stands in line behind what the session works on.
func (self *sentTask) AwaitQueued() {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await("  queued  ")
		return
	}
	self.page.Await("the task in line", func(page Snapshot) bool {
		return page.Text("run.key") == self.id && page.Text("run.state") == "queued" && 0 < page.Number("run.position")
	})
}

// The harness asks before it runs command, on this app's screen, for this one time. The person answers it here.
func (self *sentTask) Answer(command string, allow bool) {
	self.app.t.Helper()
	if self.terminal != nil {
		if asked := self.terminal.AwaitText("Type allow or deny for this prompt only  "); !strings.Contains(asked, command) {
			self.app.t.Errorf("ur asks for a yes and doesn't show the command: %s", asked)
		}
		if allow {
			self.terminal.Type("allow")
		} else {
			self.terminal.Type("deny")
		}
		return
	}
	asks := func(page Snapshot) bool {
		return page.Text("run.key") == self.id && page.Text("run.prompt.state") == "answer" && page.Bool("run.prompt.can_answer")
	}
	asked := self.page.Await("the harness's question", asks)
	if !strings.Contains(asked.Text("run.prompt.text"), command) {
		self.app.t.Errorf("%s doesn't show the command that the harness asks for: %s", self.app.Name, asked)
	}
	if asked.Number("needs_you_count") != 1 {
		self.app.t.Errorf("%s doesn't count the question among what waits for the person: %s", self.app.Name, asked)
	}
	self.page.Act("Answer", self.id, asked.Text("run.prompt.id"), allow)
	self.page.Await("that the answer is on its way", func(page Snapshot) bool {
		if reason := page.Text("run.failed_reason"); reason != "" {
			self.app.t.Fatalf("%s's answer to the harness isn't taken: %s", self.app.Name, page)
		}
		return !asks(page)
	})
}

// The task has ended, with what the harness said last.
func (self *sentTask) AwaitResult(words string) {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await(words)
		if self.terminal.AwaitEnd(); self.terminal.err != nil {
			self.app.t.Errorf("ur ends a task that was done with %v: %s", self.terminal.err, self.terminal.all())
		}
		return
	}
	end := self.page.Await("the end of the task", func(page Snapshot) bool {
		state := page.Text("run.state")
		return page.Text("run.key") == self.id && (state == "finished" || state == "failed" || state == "stopped")
	})
	if end.Text("run.state") != "finished" || !strings.Contains(end.Text("run.result"), words) {
		self.app.t.Errorf("%s doesn't show that the harness ended with %q: %s", self.app.Name, words, end)
	}
}

func TestJourneyAnswersItsOwnHarness(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AwaitOnline()
		computer, tool := app.computerWithUr()
		claude := app.OpenClaude(tool, "garden")
		var page *View
		if app.ur == nil {
			page = app.Open("AttachedRuns")
			defer page.Close()
			page.Await("the runs", func(page Snapshot) bool {
				return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
			})
		}
		app.awaitSessionOffer(page)

		// the session works on something of the person's own, and the task from here waits for its end
		claude.Say("Sort the list.")
		task := "Make the flaky test stable: `touch stable`"
		run := app.SendTask(page, task, true)
		run.AwaitQueued()
		claude.AnswersAndTakes(task)
		if claude.hasFile("stable") {
			t.Error("the harness ran a command that nobody allowed")
		}
		run.Answer("touch stable", true)
		claude.await(claudeRan)
		claude.await(claudeRests)
		run.AwaitResult(claudeDoneWords)
		if !claude.hasFile("stable") {
			t.Error("the command that the person allowed left no file")
		}

		// the no: nothing is run, and the harness says so
		claude.Say("Sort the other list.")
		task = "Remove what is left over: `touch gone`"
		run = app.SendTask(page, task, false)
		run.AwaitQueued()
		claude.AnswersAndTakes(task)
		if computer != app {
			// the computer shows the question, and only where the task was sent from it is answered
			app.requireNotAnsweredAt(computer, run)
		}
		run.Answer("touch gone", false)
		claude.await(claudeRefused)
		claude.await(claudeRests)
		run.AwaitResult(claudeRefusedWords)
		if claude.hasFile("gone") {
			t.Error("the harness ran the command that the person refused")
		}

		// with its window closed nothing is sent any more
		claude.Close()
		app.awaitNoSessionOffer(page)
	})
}

// ur on the person's other computer lists the question of a task that was sent from here, and doesn't take an answer to it.
func (self *App) requireNotAnsweredAt(computer *App, run *sentTask) {
	self.t.Helper()
	asked := run.page.Await("the harness's question", func(page Snapshot) bool {
		return page.Text("run.key") == run.id && page.Text("run.prompt.id") != ""
	})
	if shown, err := computer.ur.enter(self.t.Context(), nil, "run", "answer", run.id, asked.Text("run.prompt.id"), "allow"); err == nil || strings.Contains(shown, "[y/N]") {
		self.t.Errorf("the computer takes an answer that only %s may give (%v): %s", self.Name, err, shown)
	}
}

// The session is gone with its window: a task for its model goes nowhere, and the app says so.
func (self *App) awaitNoSessionOffer(page *View) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("without the closed session", func() bool {
			listed, err := self.ur.enter(self.t.Context(), nil, "models", "--harness")
			return err == nil && !strings.Contains(listed, claudeModel)
		})
		if shown, err := self.ur.enter(self.t.Context(), nil, "run", "--model="+claudeModel, "Is anybody there?"); err == nil {
			self.t.Errorf("ur sends a task to a session that is closed: %s", shown)
		}
		return
	}
	before := page.Now().Number("run_count")
	page.Await("that the session is gone", func(now Snapshot) bool {
		if now.Text("send.step") == "" && now.Number("run_count") == before {
			page.Act("Send", "", claudeModel, "", "queue", "Is anybody there?")
		}
		return now.Text("send.step") == "no_session"
	})
	page.Act("CancelSend")
	page.Await("an end of it", func(page Snapshot) bool { return page.Text("send.step") == "" })
}
