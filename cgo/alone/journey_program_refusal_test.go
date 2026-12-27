//go:build sidecar_alone

package alone

// journey_program_refusal_test.go -- a program that doesn't start says why and what to do about it (COMPUTE 29.9, 29.12), and
// a template whose agents a second model writes drafts for, or a library's first skill (COMPUTE 41.19, 54.6): what it costs is in the
// plan before anything is installed. None of it needs a computer in the cloud.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T15, T17: the file that somebody gave the person is the first that they run, so nobody asked them yet who may read their work. The run says
// that first and starts nothing. Once they have read it, the form stands as it was, and the same press starts the run.
func TestJourneyReadsWhyAProgramDoesNotStart(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		bot := app.StartBot()
		bot.Script(turn{After: "say", Text: "Water them on Monday."})
		bot.Say("When do I water the plants?")
		bot.AwaitReply("Water them on Monday.")
		bot.AwaitIdle()
		content, err := os.ReadFile(bot.Program().Export("plants.agentx"))
		if err != nil {
			t.Fatal(err)
		}

		other := app.Beside(app.kind)
		other.SignUp()
		other.Pay(Pro)
		other.SetUp()
		other.AwaitOnline()
		other.world.credit(t, other.NetworkId, 5*usd)
		path := filepath.Join(other.directory, "plants.agentx")
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		imported := other.ImportProgram(path)
		imported.requireTiersFirst()
		bot.Script(turn{After: "say", Text: "Monday it is, for you too."})
		imported.Run("Monday it is, for you too.")
	})
}

// Run is refused for the page of the privacy tiers, which the person hasn't read: that is said, and no run is there after it. The page
// opens over the form, and with the person's yes the refusal is gone and nothing has started.
func (self *program) requireTiersFirst() {
	self.app.t.Helper()
	if self.app.ur != nil {
		shown, err := self.app.ur.enter(self.app.t.Context(), []typed{{prompt: "[y/N] ", answer: "y", optional: true}}, "program", "run", self.id)
		if err == nil || !strings.Contains(shown, "First read who can read your work, and accept it: ur models tiers accept.") {
			self.app.t.Fatalf("ur doesn't say what the person has to read before the run: %v: %s", err, shown)
		}
		self.app.AcceptTiers()
		return
	}
	page := self.app.Open("Program", self.id)
	defer page.Close()
	page.Await("a program to run", func(page Snapshot) bool { return page.Bool("page.can_run") })
	page.Act("OpenRun")
	form := page.Await("what it is given", func(page Snapshot) bool { return page.Bool("form.can_start") })
	if !form.Bool("form.untrusted") {
		self.app.t.Errorf("%s doesn't say that nobody here has read what the program's agents are told: %s", self.app.Name, form)
	}
	page.Act("StartRun")
	refused := page.Await("why it doesn't start", func(page Snapshot) bool { return page.Text("failed") != "" || page.Text("started_run_id") != "" })
	if refused.Text("started_run_id") != "" || refused.Text("refusal.reason_id") != "disclosure" || refused.Text("refusal.way_id") != "disclosure" || !refused.Bool("refusal.needs_tiers") {
		self.app.t.Fatalf("%s doesn't say what the person has to read before the run: %s", self.app.Name, refused)
	}
	self.app.AcceptTiers()
	accepted := page.Await("a form without the refusal", func(page Snapshot) bool { return page.at("refusal") == nil && page.Bool("form.can_start") })
	if runs := accepted.List("runs"); len(runs) != 0 || accepted.Text("started_run_id") != "" {
		self.app.t.Errorf("%s has %d runs of a program that nobody started: %s", self.app.Name, len(runs), accepted)
	}
}

// T50, T51: the evaluations write drafts with a model of the person's choice, whose price stands in the plan. A library that the
// repository uses too little is said to be so, with nothing to install and nothing to pay.
func TestJourneyLetsAModelDraft(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		bot := app.StartBot()
		repository := app.OwnRepository("shop")
		bot.FillRepository(repository)

		if app.ur != nil {
			drafts := app.Ur("program", "new", "--template=evals", "--repo="+repository.id, "--drafts="+privateModelWhole, "--dry-run")
			if !strings.Contains(drafts, "Drafts use "+privateModelWhole) || !strings.Contains(drafts, " per run.") {
				t.Errorf("ur doesn't say which model drafts, or for how much: %s", drafts)
			}
			taught := app.Ur("program", "new", "--template=evals", "--repo="+repository.id, "--drafts="+privateModelWhole, "--teach=testing", "--dry-run")
			if !strings.Contains(taught, "Tasks that use testing: ") || !strings.Contains(taught, "nothing is spent") {
				t.Errorf("ur doesn't say that the library has too few tasks: %s", taught)
			}
			return
		}

		plan := app.PlanTemplate("evals", repository)
		defer plan.Close()
		if row := plan.page.Now().Row("templates", "key", "evals"); row == nil || !row.Bool("can_draft") || !row.Bool("can_teach") {
			t.Fatalf("%s offers no drafts for the evaluations: %s", app.Name, row)
		}
		model := app.PickModel(privateModel)
		plan.page.Act("SetDraftModel", int64(plan.plan.Number("review.version")), model)
		plan.page.Await("a plan with the drafting model", func(page Snapshot) bool {
			return page.Text("review.problem") != "" || page.Text("plan.draft_model") == model
		})
		plan.awaitPlan()
		if plan.plan.Text("plan.draft_model") != model || plan.plan.Text("plan.draft_label") == "" || plan.plan.Number("plan.draft_nano_usd") <= 0 ||
			plan.plan.Number("plan.run_budget_nano_usd") < plan.plan.Number("plan.draft_nano_usd") {
			t.Errorf("%s's plan doesn't say which model drafts, or for how much: %s", app.Name, plan.plan)
		}

		plan.page.Act("SetTeach", true)
		plan.page.Act("SetLibrary", "testing")
		plan.page.Await("a form that is filled", func(page Snapshot) bool { return page.Text("form.library") == "testing" && page.Bool("form.whole") })
		plan.page.Act("Review")
		plan.awaitPlan()
		if plan.plan.Text("plan.teach.library") != "testing" || plan.plan.Number("plan.teach.needed_count") <= plan.plan.Number("plan.teach.measured_on_count") ||
			plan.plan.Number("plan.teach.cost_nano_usd") != 0 || plan.plan.Text("plan.blocked") == "" || plan.plan.Bool("review.can_act") {
			t.Errorf("%s doesn't say that the library has too few tasks: %s", app.Name, plan.plan)
		}
	})
}
