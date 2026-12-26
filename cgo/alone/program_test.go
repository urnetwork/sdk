//go:build sidecar_alone

package alone

// program_test.go -- a program on its pages: exported to a file, shared by a link, taken from a file by somebody else, read
// and trusted, run, and put on a schedule. What asks for an approval asks the same person in the same app (approve_test.go).

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type program struct {
	app *App
	id  string
}

var programIdPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// The program that a message of the person's made, from the list of programs. The person has no other.
func (self *bot) Program() *program {
	self.app.t.Helper()
	if self.app.ur != nil {
		listed := self.app.Ur("program", "ls")
		id := programIdPattern.FindString(listed)
		if id == "" {
			self.app.t.Fatalf("ur lists no program: %s", listed)
		}
		return &program{app: self.app, id: id}
	}
	page := self.app.Open("Programs")
	defer page.Close()
	rows := page.Await("the program", func(page Snapshot) bool { return 0 < len(page.List("rows")) }).List("rows")
	if len(rows) != 1 {
		self.app.t.Fatalf("%s lists %d programs of one talk: %v", self.app.Name, len(rows), rows)
	}
	return &program{app: self.app, id: rows[0].Text("key")}
}

// A review on one of the pages, once it can be acted on, with what it asks accepted.
func awaitReview(page *View, path string, accept func(version int64, key string)) (version int64) {
	page.app.t.Helper()
	for {
		now := page.Await("what will happen", func(page Snapshot) bool {
			return page.Text(path+".problem") != "" || page.Text(path+".stage") == "review" && !page.Bool(path+".reviewing")
		})
		if problem := now.Text(path + ".problem"); problem != "" {
			page.app.t.Fatalf("%s reviews nothing: %s: %s", page.app.Name, problem, now)
		}
		version = int64(now.Number(path + ".version"))
		if now.Bool(path + ".can_act") {
			return version
		}
		asked := false
		for _, ask := range now.List(path + ".asks") {
			if accept != nil && !ask.Bool("accepted") {
				accept(version, ask.Text("key"))
				asked = true
			}
		}
		if !asked {
			page.app.t.Fatalf("%s's review can't go on: %s", page.app.Name, now)
		}
		page.Await("the person's yes", func(page Snapshot) bool {
			return int64(page.Number(path+".version")) != version || page.Bool(path+".can_act") || !slices.ContainsFunc(page.List(path+".asks"), func(ask Snapshot) bool { return !ask.Bool("accepted") })
		})
	}
}

// Export, after the review of what goes in. The file is the person's, in their own folder.
func (self *program) Export(name string) (path string) {
	self.app.t.Helper()
	path = filepath.Join(self.app.directory, name)
	if self.app.ur != nil {
		self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, {prompt: "[y/N] ", answer: "y"}}, "program", "export", self.id, "-o", path)
	} else {
		page := self.app.Open("ProgramExport", self.id)
		defer page.Close()
		page.Act("Review")
		page.Act("Export", awaitReview(page, "review", nil), path)
		page.Await("the file", func(page Snapshot) bool {
			return page.Text("review.stage") == "done" || page.Text("review.problem") != ""
		})
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		self.app.t.Fatalf("%s wrote no program to %s: %v", self.app.Name, path, err)
	}
	return path
}

// Share, up to the approval that it waits for. The link comes with AwaitLink.
type share struct {
	program  *program
	page     *View
	terminal *terminal
	// why the link may not answer, as the page says before it is made
	warning string
}

func (self *program) Share() *share {
	self.app.t.Helper()
	made := &share{program: self}
	if self.app.ur != nil {
		made.terminal = self.app.Terminal("program", "share", self.id, "--audience=anyone")
		for _, question := range []string{"for a share? ", "Share this program?"} {
			made.terminal.Await(question)
			made.terminal.Await("[y/N] ")
			made.terminal.Type("y")
		}
		return made
	}
	made.page = self.app.Open("ProgramShare", self.id)
	made.page.Act("SetAudience", "anyone")
	made.page.Act("Review")
	version := awaitReview(made.page, "review", nil)
	made.warning = made.page.Await("who answers the link", func(page Snapshot) bool { return page.at("contents") != nil }).Text("contents.warning")
	made.page.Act("Share", version)
	made.page.Await("the approval", func(page Snapshot) bool {
		return page.Text("review.stage") != "review" || page.Text("review.problem") != ""
	})
	return made
}

// The end of a share: its link, or "" where the person said no.
func (self *share) AwaitEnd() (link string) {
	self.program.app.t.Helper()
	if self.terminal != nil {
		self.terminal.AwaitEnd()
		_, link, _ = strings.Cut(self.terminal.unread(), "https://")
		if link = strings.TrimSpace(link); link != "" {
			link = "https://" + strings.Fields(link)[0]
		}
		return link
	}
	defer self.page.Close()
	end := self.page.Await("the link", func(page Snapshot) bool {
		return page.Text("review.stage") == "done" || page.Text("review.problem") != ""
	})
	if end.Text("review.stage") != "done" {
		return ""
	}
	return end.Text("contents.link")
}

// Import of a file that somebody gave the person: what it holds is read first, and it is added untrusted.
func (self *App) ImportProgram(path string) *program {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering([]typed{{prompt: "Import this program? It stays untrusted until you trust it.", answer: "y"}}, "program", "import", path)
		_, after, found := strings.Cut(shown, "Imported program ")
		if !found {
			self.t.Fatalf("ur imports nothing: %s", shown)
		}
		return &program{app: self, id: programIdPattern.FindString(after)}
	}
	page := self.Open("ProgramImport", path)
	defer page.Close()
	page.Act("Review")
	page.Act("Add", awaitReview(page, "review", nil))
	end := page.Await("the program", func(page Snapshot) bool { return page.Text("program_id") != "" || page.Text("review.problem") != "" })
	if end.Text("program_id") == "" {
		self.t.Fatalf("%s imports nothing: %s", self.Name, end)
	}
	return &program{app: self, id: end.Text("program_id")}
}

func (self *program) IsTrusted() bool {
	self.app.t.Helper()
	if self.app.ur != nil {
		return !strings.Contains(self.app.Ur("program", "show", self.id), "untrusted")
	}
	page := self.app.Open("Program", self.id)
	defer page.Close()
	return page.Await("the program", func(page Snapshot) bool { return page.Text("page.row.key") != "" }).Bool("page.trusted")
}

// The person reads what each agent of it is told, which has to have words, and trusts it.
func (self *program) Trust(words string) {
	self.app.t.Helper()
	if self.app.ur != nil {
		if shown := self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "program", "trust", self.id); !strings.Contains(shown, words) {
			self.app.t.Fatalf("ur doesn't show what the program says: %s", shown)
		}
		return
	}
	page := self.app.Open("Program", self.id)
	defer page.Close()
	page.Await("a program to trust", func(page Snapshot) bool { return page.Bool("page.can_trust") })
	page.Act("ReviewTrust")
	version := awaitReview(page, "review", nil)
	page.Await("what it says", func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("trust"), func(agent Snapshot) bool { return strings.Contains(agent.Text("instructions"), words) })
	})
	page.Act("Confirm", version)
	page.Await("the person's trust", func(page Snapshot) bool { return page.Bool("page.trusted") })
}

// Run again, and the words that the run's agent ends with.
func (self *program) Run(answer string) {
	self.app.t.Helper()
	if self.app.ur != nil {
		view := self.app.Terminal("harness", "--plain", "--agent="+self.begin())
		view.Await(answer)
		return
	}
	self.app.awaitRun(self.begin(), answer)
}

// Run on the program's page: the run that it starts, or in ur its agent.
func (self *program) begin() (runId string) {
	self.app.t.Helper()
	if self.app.ur != nil {
		shown := self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "program", "run", self.id)
		_, name, found := strings.Cut(shown, "Follow it with ur harness --agent=")
		if !found {
			self.app.t.Fatalf("ur starts nothing: %s", shown)
		}
		return strings.Fields(name)[0]
	}
	page := self.app.Open("Program", self.id)
	defer page.Close()
	page.Await("a program to run", func(page Snapshot) bool { return page.Bool("page.can_run") })
	page.Act("OpenRun")
	page.Await("what it is given", func(page Snapshot) bool { return page.Bool("form.can_start") })
	page.Act("StartRun")
	started := page.Await("the run", func(page Snapshot) bool { return page.Text("started_run_id") != "" || page.Text("failed") != "" })
	if started.Text("started_run_id") == "" {
		self.app.t.Fatalf("%s starts nothing: %s", self.app.Name, started)
	}
	return started.Text("started_run_id")
}

// The chat of a run says text.
func (self *App) awaitRun(runId string, text string) {
	self.t.Helper()
	thread := self.Open("SessionThread", "", runId)
	defer thread.Close()
	thread.Await("the run's "+text, func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("texts"), func(each Snapshot) bool { return strings.Contains(each.Text("text"), text) })
	})
}

// Schedules the program once at a time, up to the approval that it waits for.
type schedule struct {
	program  *program
	page     *View
	terminal *terminal
}

func (self *program) Schedule(at time.Time) *schedule {
	self.app.t.Helper()
	at = at.UTC()
	made := &schedule{program: self}
	if self.app.ur != nil {
		made.terminal = self.app.Terminal("program", "schedule", self.id, "once "+at.Format("2006-01-02 15:04"), "--zone=UTC", "--run-nano-usd="+fmt.Sprint(usd), "--month-nano-usd="+fmt.Sprint(2*usd))
		for _, question := range []string{"Review a schedule for program", "Submit this schedule for approval on your devices?"} {
			made.terminal.Await(question)
			made.terminal.Await("[y/N] ")
			made.terminal.Type("y")
		}
		return made
	}
	page := self.app.Open("ProgramSchedule", self.id)
	made.page = page
	form := page.Await("the form", func(page Snapshot) bool { return page.Text("read.state") == "content" && page.Text("form.every") != "" })
	page.Act("SetZone", "UTC")
	page.Act("SetEvery", "once")
	page.Act("SetDate", at.Format("2006-01-02"))
	page.Act("SetTime", at.Hour(), at.Minute())
	page.Act("SetRunBudget", "1")
	page.Act("SetMonthBudget", "2")
	if form.Text("form.runner") == "" {
		at := slices.IndexFunc(form.List("form.runners"), func(runner Snapshot) bool { return runner.Text("unfit") == "" })
		if at < 0 {
			self.app.t.Fatalf("%s has nothing that could run a schedule: %s", self.app.Name, form)
		}
		page.Act("SetRunner", form.List("form.runners")[at].Text("key"))
	}
	page.Act("Review")
	page.Act("Act", awaitReview(page, "review", func(version int64, key string) { page.Act("Accept", version, key, true) }))
	page.Await("the approval", func(page Snapshot) bool {
		return page.Text("review.stage") != "review" || page.Text("review.problem") != ""
	})
	return made
}

// Whether the schedule stands once the person has decided.
func (self *schedule) AwaitEnd() bool {
	self.program.app.t.Helper()
	if self.terminal != nil {
		self.terminal.AwaitEnd()
		return strings.Contains(self.terminal.unread(), "Scheduled program ")
	}
	defer self.page.Close()
	end := self.page.Await("the schedule", func(page Snapshot) bool {
		return page.Text("review.stage") == "done" || page.Text("review.problem") != ""
	})
	return end.Text("review.stage") == "done"
}
