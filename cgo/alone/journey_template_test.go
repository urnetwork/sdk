//go:build sidecar_alone

package alone

// journey_template_test.go -- a template of the release (T50 to T53; COMPUTE 41): read, planned for one of the network's own
// repositories, refused, installed, its checks and its report read, and an update of it taken.
//
// A template runs in a cloud computer of the person's own, and none gets to run in the server of these journeys (world_computers_test.go).
// The page of ur.io installs none, and says "This isn't available yet." in place of the plan (D-UI-131).

import (
	"strings"
	"testing"
)

// The six of the release, in its words.
var releaseTemplates = []string{"guardrails", "ci-gate", "mutation", "properties", "dead-code", "evals"}

// A person with a Go program in a repository of their own and a plan for the template key, before they have a computer.
func (self *App) startTemplate(key string, tool string) (repository ownRepository) {
	self.t.Helper()
	bot := self.StartBot()
	self.AddApprovalKey()
	repository = self.OwnRepository("shop")
	bot.FillRepository(repository)
	names := self.Templates()
	for _, each := range releaseTemplates {
		if names[each] == "" {
			self.t.Errorf("%s doesn't list the template %s: %v", self.Name, each, names)
		}
	}
	first := self.PlanTemplate(key, repository)
	first.requirePlans(tool)
	first.requireNoComputerYet()
	first.Close()

	self.world.computersDo(self.t, self.NetworkId, computerRuns)
	made := self.ChooseComputer("workshop", false)
	defer made.Close()
	made.Approve()
	self.UntilWithin(computerStartWait, "shown a computer that runs", func() bool { return self.ComputerState("workshop") == "running" })
	return repository
}

// Install, its yes, and the program that is there then.
func (self *App) installTemplate(key string, repository ownRepository, reviewer string) *program {
	self.t.Helper()
	plan := self.PlanTemplate(key, repository)
	if reviewer != "" {
		plan.SetReviewer(reviewer)
	}
	plan.Send("new")
	self.Approve("program_schedule")
	return plan.AwaitProgram()
}

// T50, T51, T52, T53, T69, kind 29: the no leaves nothing, the yes a program whose checks and report the person reads.
func TestJourneyInstallsATemplate(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		repository := app.startTemplate("guardrails", "gofumpt")

		refused := app.PlanTemplate("guardrails", repository)
		refused.Send("new")
		app.Refuse("program_schedule")
		refused.requireNothing()

		// ur's plan says who reviews, and its settings change it
		reviewer := privateModel
		if app.ur != nil {
			reviewer = ""
		}
		installed := app.installTemplate("guardrails", repository, reviewer)
		installed.AwaitCheck("gofumpt")
		if app.ur == nil {
			installed.MarkNotUseful("gofumpt")
		}

		// what the evaluations say of a rule has a page of its own
		evals := app.installTemplate("evals", repository, "")
		if app.ur != nil {
			app.awaitShown("the report of the evaluations", func(shown string) bool { return strings.Contains(shown, "evals") }, "program", "show", evals.id)
			return
		}
		report := app.Open("TemplateReport", evals.id)
		defer report.Close()
		report.Await("the report, or that there is none yet", func(page Snapshot) bool {
			return page.at("report") != nil || page.Text("read.state") == "empty"
		})
	})
}

// T51: an update shows what it changes against the version that is there, and waits for a yes as the install did. Every app of these
// journeys is of one release, and a release has one version of each template: an older one is what is missing here.
func TestJourneyUpdatesATemplate(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		repository := app.startTemplate("guardrails", "gofumpt")
		installed := app.installTemplate("guardrails", repository, "")
		installed.AwaitCheck("gofumpt")

		if app.ur == nil {
			page := app.Open("Program", installed.id)
			defer page.Close()
			page.Await("a newer version of its template", func(page Snapshot) bool { return page.Text("page.update_version") != "" })
		}
		plan := installed.PlanUpdate("guardrails", repository)
		if app.ur != nil && !strings.Contains(plan.shown, "Update from ") || app.ur == nil && plan.plan.Text("plan.previous") == "" {
			t.Fatalf("%s's update doesn't say from which version: %s %s", app.Name, plan.shown, plan.plan)
		}
		plan.Send("update")
		app.Approve("program_schedule")
		if updated := plan.AwaitProgram(); updated.id != installed.id {
			t.Fatalf("%s's update left another program than %s: %s", app.Name, installed.id, updated.id)
		}
	})
}
