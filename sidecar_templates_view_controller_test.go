//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The offers of T50, T51 and the change of drafts, as TemplateReviewTest had them.
const (
	testTemplateProgram  = "66cf0efa-c74c-4f66-94c4-056e0f2f38d2"
	testTemplateEntry    = "c69aee64-e371-449d-ad28-7def0848ab0d"
	testTemplateSchedule = "e55d0740-8311-47ba-bd53-9a25f05a91fc"
	testTemplatePending  = "5112fb17-2132-41a4-beae-50f91619636d"
)

var (
	testTemplateArchive = strings.Repeat("b", 64)
	testTemplatePin     = strings.Repeat("c", 64)
	testTemplateDigest  = strings.Repeat("d", 64)
)

func testTemplateGallery(key string) []any {
	return []any{map[string]any{
		"id": key, "name": "Guardrails", "summary": "Lint", "version": "1.0", "sha256": testTemplateArchive,
		"languages": []string{"Go"}, "installs": []string{"lint"}, "trigger": "weekly mon 06:00", "task": "review",
		"drafts": key == "evals",
	}}
}

func testTemplatePlan(key string) map[string]any {
	root := ".ur/" + key + "/"
	return map[string]any{
		"template": key, "name": "Guardrails", "version": "1.0", "sha256": testTemplateArchive, "repository": "mine/project", "base": "head",
		"prefix": "ur/" + key + "/", "task": "review", "baseline": root + "baseline.json", "instructions": "Review a private path",
		"trigger": "weekly mon 06:00", "zone": "UTC", "model": "Model", "run_nano_usd": 50, "month_nano_usd": 500,
		"runner_id": testTemplateProgram, "runner": "My enclave", "hosted": true, "actions": true, "languages": []string{"Go"}, "unsupported": nil,
		"reviewers": map[string]any{"helper": map[string]any{"choice": "auto", "model": "review-model", "label": "A1", "worst_case_nano_usd": 7}},
		"tool_pins": map[string]any{"lint@1": testTemplatePin}, "can_install": true, "preview_sha256": testTemplateDigest,
		"checks": []any{map[string]any{"tool": "lint", "version": "1", "language": "Go", "licence": "MIT", "command": []string{"lint", "./..."},
			"reader": "json", "config": nil, "whole": false, "seconds": 120, "holds": true}},
		"files": []any{
			map[string]any{"path": root + "manifest.json", "action": "new", "after": "Signed tools\n"},
			map[string]any{"path": ".github/lint.yml", "action": "merge", "before": "a: 1\r\n", "after": "a: 1\nb: 2\n"},
		},
	}
}

func testTemplateUpdatePlan(key string) map[string]any {
	plan := testTemplatePlan(key)
	plan["previous_entry_id"] = testTemplateEntry
	plan["previous"] = "0.99"
	return plan
}

func testTemplateDraftsPlan() map[string]any {
	plan := testTemplatePlan("evals")
	for name, value := range map[string]any{
		"prefix": "", "baseline": "", "instructions": "", "hosted": false, "actions": false, "languages": nil, "tool_pins": nil, "checks": nil, "files": nil,
		"reviewers":    map[string]any{"helper": map[string]any{"choice": "named", "model": "review-model", "label": "A1", "worst_case_nano_usd": 7}},
		"draft_change": true, "program_id": testTemplateProgram, "previous_entry_id": testTemplateEntry, "schedule_id": testTemplateSchedule,
		"schedule_entry_id": testTemplateEntry, "prior_action": testTemplatePin,
	} {
		plan[name] = value
	}
	return plan
}

// What teaching a library would do: 22 tasks of merged pull requests and two of the person's own. A sample for the apps'
// own pictures.
func testTemplateTeachPlan(library string) map[string]any {
	return map[string]any{"library": library, "skill": "widgetkit", "paths": []string{".agents/skills/widgetkit/SKILL.md"}, "mined": 22, "own": 2, "tasks_path": ".ur/evals/tasks",
		"drafted_from": 6, "measured_on": 18, "needed": 9, "runs": 126, "nano_usd": 90, "asks_over_nano_usd": 50,
		"unread_tasks": []string{".ur/evals/tasks/notes.yaml", ".ur/evals/tasks/two\nlines.yml"}}
}

// The page of the program an update or a change is of.
func testTemplateProgramPage(kind string) map[string]any {
	page := map[string]any{
		"program": map[string]any{
			"id": testTemplateProgram, "name": "Checks", "kind": "template", "trusted": true, "template_origin": "from Guardrails 0.99",
		},
		"actions":         []string{"favorite", "schedule"},
		"template_update": map[string]any{"entry_id": testTemplateEntry, "installed_version": "0.99", "template": "guardrails", "version": "1.0", "repository": "mine/project", "proposal": false},
	}
	if kind == SidecarTemplateDrafts {
		page["program"].(map[string]any)["template_origin"] = "from Guardrails 1.0, unchanged"
		page["template_drafts"] = map[string]any{"program_id": testTemplateProgram, "entry_id": testTemplateEntry, "repository": "mine/project", "version": "1.0", "draft_model": "old-model"}
	}
	return page
}

func testTemplatePendingResult() map[string]any {
	return map[string]any{"program": testTemplateProgram, "schedule": testTemplateSchedule, "pending": testTemplatePending, "draft": false, "parked": false, "findings": 0}
}

// The templates of a test. Safe for concurrent use.
type testTemplatesSource struct {
	// the person's own repositories
	testStorageRepositorySource
	stateLock sync.Mutex
	left      bool
	// whether it can be installed, or that this can't be read
	installs    string
	installsErr error
	kind        string
	key         string
	// a core whose drafts don't run
	noDrafts bool
	// change what is answered next
	changePage    func(page map[string]any)
	changePlan    func(plan map[string]any)
	previewErr    error
	installErr    error
	results       []map[string]any
	afterInstall  func(source *testTemplatesSource)
	previewed     []sidecarJsonObject
	installed     []sidecarJsonObject
	pageCount     int
	templateCount int
}

func newTestTemplatesSource(kind string) *testTemplatesSource {
	source := &testTemplatesSource{kind: kind, key: "guardrails", results: []map[string]any{testTemplatePendingResult()}}
	if kind == SidecarTemplateDrafts {
		source.key = "evals"
		source.results[0]["draft_change"] = true
	}
	return source
}

func (self *testTemplatesSource) set(set func(source *testTemplatesSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testTemplatesSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testTemplatesSource) installState(ctx context.Context) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.installs, self.installsErr
}

func (self *testTemplatesSource) templates(ctx context.Context) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.templateCount += 1
	gallery := testTemplateGallery(self.key)
	if self.noDrafts {
		delete(gallery[0].(map[string]any), "drafts")
	}
	return json.Marshal(gallery)
}

func (self *testTemplatesSource) page(ctx context.Context, programId string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pageCount += 1
	page := testTemplateProgramPage(self.kind)
	if self.changePage != nil {
		self.changePage(page)
	}
	return json.Marshal(page)
}

func (self *testTemplatesSource) preview(ctx context.Context, request []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	object := newSidecarJsonObject(request)
	self.previewed = append(self.previewed, object)
	if self.previewErr != nil {
		return nil, self.previewErr
	}
	plan := testTemplatePlan(self.key)
	switch self.kind {
	case SidecarTemplateUpdate:
		plan = testTemplateUpdatePlan(self.key)
	case SidecarTemplateDrafts:
		plan = testTemplateDraftsPlan()
	}
	if repository, ok := object.text("repository"); ok {
		plan["repository"] = repository
	}
	if trigger, ok := object.text("trigger"); ok {
		plan["trigger"] = trigger
	}
	if model, ok := object.text("draft_model"); ok {
		plan["drafts"] = map[string]any{"model": model, "label": "none", "disclosure_id": testReviewDisclosure, "disclosure_version": 3, "extra_nano_usd": 17}
	}
	if model, ok := object.text("reviewer_model"); ok {
		reviewer := map[string]any{"choice": model}
		if model != "none" {
			reviewer = map[string]any{"choice": "named", "model": model, "label": "none", "disclosure_id": testReviewDisclosure, "disclosure_version": 3, "worst_case_nano_usd": 25, "same_family": true}
		}
		plan["reviewers"] = map[string]any{"helper": reviewer}
	}
	if library, ok := object.text("library"); ok {
		plan["teach"] = testTemplateTeachPlan(library)
	}
	if self.changePlan != nil {
		self.changePlan(plan)
	}
	return json.Marshal(plan)
}

func (self *testTemplatesSource) install(ctx context.Context, request []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.installed = append(self.installed, newSidecarJsonObject(request))
	if self.afterInstall != nil {
		self.afterInstall(self)
	}
	if self.installErr != nil {
		return nil, self.installErr
	}
	result := self.results[0]
	if 1 < len(self.results) {
		self.results = self.results[1:]
	}
	return json.Marshal(result)
}

func (self *testTemplatesSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return []*SidecarDisclosureText{testReviewText(3)}
}

func (self *testTemplatesSource) installCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.installed)
}

type testTemplatesApp struct {
	*sidecarTestApp[SidecarTemplatesSnapshot]
	vc *SidecarTemplatesViewController
}

func newTestTemplatesApp(t *testing.T, ownerCtx context.Context, source *testTemplatesSource) *testTemplatesApp {
	t.Helper()
	programId := ""
	if source.kind != SidecarTemplateInstall {
		programId = testTemplateProgram
	}
	vc := newSidecarTemplatesViewController(ownerCtx, source, source.kind, programId, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
	self := &testTemplatesApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarTemplatesSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarTemplatesSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarTemplatesSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testTemplatesApp) TemplatesChanged() {
	self.changed()
}

func (self *testTemplatesApp) settle() *SidecarTemplatesSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

// Opens the plan of the one template in mine/project.
func (self *testTemplatesApp) plan() *SidecarTemplatesSnapshot {
	self.t.Helper()
	self.vc.Start()
	snapshot := self.settle()
	if snapshot.Form == nil {
		self.vc.Choose(snapshot.Templates.Get(0).Key)
		self.vc.SetRepository(" mine/project ")
		self.vc.Review()
		snapshot = self.settle()
	}
	return snapshot
}

func (self *testTemplatesApp) acceptAll(snapshot *SidecarTemplatesSnapshot) {
	self.t.Helper()
	for _, ask := range snapshot.Review.Asks.getAll() {
		self.vc.Accept(snapshot.Review.Version, ask.Key, true)
	}
}

// The gallery and the choices ask nothing of the enclave; the plan shows every
// file, tool and price, and the install carries its digest, once.
func TestTemplateIsInstalledAsItsPlanSays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, SidecarScheduleWeekly, snapshot.Templates.Get(0).When.Every)
		app.vc.Choose("other")
		app.vc.Review()
		app.vc.Choose("guardrails")
		app.vc.Review()
		connect.AssertEqual(t, false, app.settle().Form.Whole)
		connect.AssertEqual(t, 0, len(source.previewed))

		app.vc.SetRepository(" mine/project ")
		app.vc.Review()
		snapshot = app.settle()
		plan := snapshot.Plan
		// the time and the zone are the release's and the enclave's until they are set
		connect.AssertEqual(t, true, source.previewed[0].only("template", "repository"))
		connect.AssertEqual(t, []string{"", "My enclave", "ur/guardrails/"}, []string{plan.Blocked, plan.RunnerName, plan.Prefix})
		connect.AssertEqual(t, []int64{50, 500, 14}, []int64{plan.RunBudgetNanoUsd, plan.MonthBudgetNanoUsd, plan.Agents.Get(0).HoldNanoUsd})
		connect.AssertEqual(t, SidecarTemplateFileMerge, plan.Files.Get(0).Action)
		connect.AssertEqual(t, []string{"lint ./...", testTemplatePin}, []string{plan.Checks.Get(0).Command, plan.Checks.Get(0).Sha256})

		app.vc.OpenFile(snapshot.Review.Version, plan.Files.Get(0).Key)
		file := app.settle().File
		connect.AssertEqual(t, []int{2, 1}, []int{file.AddedCount, file.RemovedCount})
		app.vc.CloseFile()

		app.vc.Install(snapshot.Review.Version)
		app.vc.Install(snapshot.Review.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewStageDone, snapshot.Review.Stage)
		connect.AssertEqual(t, []bool{true, false, false}, []bool{snapshot.Receipt.Waits, snapshot.Receipt.Draft, snapshot.Receipt.Parked})
		time.Sleep(time.Hour)
		connect.AssertEqual(t, 1, source.installCount())
		digest, _ := source.installed[0].text("preview_sha256")
		connect.AssertEqual(t, testTemplateDigest, digest)
		app.vc.Choose("")
		if snapshot = app.settle(); snapshot.Form != nil || snapshot.Receipt != nil || snapshot.Plan != nil {
			t.Fatal("the last install is still shown")
		}
	})
}

// A plan that is not of what was asked, or that reaches outside its own places, is
// refused, and nothing is installed.
func TestTemplateRefusesAPlanThatIsNotWhatWasAsked(t *testing.T) {
	file := func(plan map[string]any, i int) map[string]any { return plan["files"].([]any)[i].(map[string]any) }
	check := func(plan map[string]any) map[string]any { return plan["checks"].([]any)[0].(map[string]any) }
	reviewer := func(plan map[string]any) map[string]any {
		return plan["reviewers"].(map[string]any)["helper"].(map[string]any)
	}
	for name, change := range map[string]func(plan map[string]any){
		"another archive":              func(plan map[string]any) { plan["sha256"] = testTemplatePin },
		"an unknown runner":            func(plan map[string]any) { plan["runner_id"] = "unknown" },
		"no digest":                    func(plan map[string]any) { plan["preview_sha256"] = strings.Repeat("0", 64) },
		"no pin":                       func(plan map[string]any) { plan["tool_pins"] = map[string]any{"lint@1": strings.Repeat("0", 64)} },
		"another tool's pin":           func(plan map[string]any) { plan["tool_pins"] = map[string]any{"other@1": testTemplatePin} },
		"a file twice":                 func(plan map[string]any) { file(plan, 1)["path"] = strings.ToUpper(file(plan, 0)["path"].(string)) },
		"a way out":                    func(plan map[string]any) { file(plan, 1)["path"] = "../other" },
		"a hook":                       func(plan map[string]any) { file(plan, 1)["path"] = "a/.GIT/hooks/pre-commit" },
		"an unknown act":               func(plan map[string]any) { file(plan, 1)["action"] = "delete" },
		"a kept file that changes":     func(plan map[string]any) { file(plan, 1)["action"] = "adopt" },
		"a text that shows as another": func(plan map[string]any) { file(plan, 1)["after"] = "a: \u202e1" },
		"no manifest":                  func(plan map[string]any) { file(plan, 0)["path"] = "other.json" },
		"another repository":           func(plan map[string]any) { plan["repository"] = "mine/other" },
		"a name that turns":            func(plan map[string]any) { plan["runner"] = "Named\u202erunner" },
		"another baseline":             func(plan map[string]any) { plan["baseline"] = ".ur/guardrails/other.json" },
		"another prefix":               func(plan map[string]any) { plan["prefix"] = "ur/other/" },
		"another time":                 func(plan map[string]any) { plan["trigger"] = "sometimes" },
		"no budget":                    func(plan map[string]any) { plan["run_nano_usd"] = 0 },
		"a month under a run":          func(plan map[string]any) { plan["month_nano_usd"] = 49 },
		"an update unasked":            func(plan map[string]any) { plan["previous"] = "0.9" },
		"a change of the template": func(plan map[string]any) {
			plan["changes"] = []any{map[string]any{"path": "a", "action": "update", "after": ""}}
		},
		"a proposal to install":   func(plan map[string]any) { plan["proposal"] = true },
		"no checks":               func(plan map[string]any) { plan["checks"], plan["tool_pins"] = nil, nil },
		"a tool it does not have": func(plan map[string]any) { check(plan)["tool"] = "other" },
		"no command":              func(plan map[string]any) { check(plan)["command"] = []string{} },
		"an unknown lockfile":     func(plan map[string]any) { plan["lockfiles"] = map[string]any{"yarn.lock": testTemplatePin} },
		"no reviewers":            func(plan map[string]any) { delete(plan, "reviewers") },
		"another reviewer":        func(plan map[string]any) { reviewer(plan)["choice"] = "named" },
		"a hold over the budget":  func(plan map[string]any) { reviewer(plan)["worst_case_nano_usd"] = 26 },
		"a price below nothing":   func(plan map[string]any) { reviewer(plan)["worst_case_nano_usd"] = -1 },
		"drafts nobody chose": func(plan map[string]any) {
			plan["drafts"] = map[string]any{"model": "m", "label": "A1", "extra_nano_usd": 1}
		},
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTemplatesSource(SidecarTemplateInstall)
				source.changePlan = change
				app := newTestTemplatesApp(t, ownerCtx, source)
				defer app.vc.Close()
				snapshot := app.plan()
				if snapshot.Plan != nil || snapshot.Review.Problem != SidecarReviewProblemRefused {
					t.Fatalf("it was shown: %+v", snapshot.Review)
				}
				app.vc.Install(snapshot.Review.Version)
				app.settle()
				connect.AssertEqual(t, 0, source.installCount())
			})
		})
	}
}

// Why a plan can't be installed is said, with what an enclave costs.
func TestTemplateSaysWhatStopsAnInstall(t *testing.T) {
	for blocked, change := range map[string]func(plan map[string]any){
		SidecarTemplateNoRunner: func(plan map[string]any) {
			plan["runner_id"], plan["runner"], plan["create_price_nano_usd"] = "00000000-0000-0000-0000-000000000000", "", int64(9_000_000_000)
		},
		SidecarTemplateMissingPins: func(plan map[string]any) { plan["tool_pins"], plan["missing_pins"] = nil, []string{"lint@1"} },
		SidecarTemplateNoChecks: func(plan map[string]any) {
			plan["checks"], plan["tool_pins"], plan["unsupported"] = nil, nil, []string{"Haskell"}
		},
		SidecarTemplateNoModel:     func(plan map[string]any) { plan["model"] = "" },
		SidecarTemplateUnavailable: func(plan map[string]any) {},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTemplatesSource(SidecarTemplateInstall)
			source.changePlan = func(plan map[string]any) {
				plan["can_install"] = false
				change(plan)
			}
			app := newTestTemplatesApp(t, ownerCtx, source)
			defer app.vc.Close()
			snapshot := app.plan()
			if snapshot.Plan == nil {
				t.Fatalf("%s: %+v", blocked, snapshot.Review)
			}
			connect.AssertEqual(t, blocked, snapshot.Plan.Blocked)
			connect.AssertEqual(t, false, snapshot.Review.CanAct)
			if blocked == SidecarTemplateNoRunner {
				connect.AssertEqual(t, int64(9_000_000_000), snapshot.Plan.CreateNanoUsd)
			}
			app.vc.Install(snapshot.Review.Version)
			app.settle()
			connect.AssertEqual(t, 0, source.installCount())
		})
	}
}

// The form says which template can have a model that drafts, and the others take
// none.
func TestTemplateSaysWhetherItDrafts(t *testing.T) {
	for key, can := range map[string]bool{"guardrails": false, "evals": true} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTemplatesSource(SidecarTemplateInstall)
			source.key = key
			app := newTestTemplatesApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			app.vc.Choose(key)
			app.vc.SetDraftModel(0, "selected-model")
			form := app.settle().Form
			connect.AssertEqual(t, can, form.Template.CanDraft)
			connect.AssertEqual(t, can, form.DraftModel == "selected-model")
		})
	}
}

// A core whose drafts don't run yet says so of no template, and then no form
// offers a model that drafts or a library to teach.
func TestTemplateOffersNoDraftsThatDoNotRun(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		source.key, source.noDrafts = "evals", true
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.Choose("evals")
		app.vc.SetDraftModel(0, "selected-model")
		app.vc.SetTeach(true)
		form := app.settle().Form
		connect.AssertEqual(t, false, form.Template.CanDraft)
		connect.AssertEqual(t, false, form.Template.CanTeach)
		connect.AssertEqual(t, "", form.DraftModel)
		connect.AssertEqual(t, false, form.Teach)
	})
}

// A program that has a model for drafts from before can lose it there, and take
// no other.
func TestTemplateTakesAwayDraftsThatDoNotRun(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateDrafts)
		source.noDrafts = true
		source.changePage = func(page map[string]any) {
			page["template_drafts"].(map[string]any)["draft_model"] = "old-model"
		}
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, "old-model", snapshot.Form.DraftModel)
		app.vc.SetDraftModel(snapshot.Review.Version, "selected-model")
		snapshot = app.settle()
		connect.AssertEqual(t, "old-model", snapshot.Form.DraftModel)
		app.vc.SetDraftModel(snapshot.Review.Version, "")
		connect.AssertEqual(t, "", app.settle().Form.DraftModel)
	})
}

// Another reviewer, or a model that drafts, is another plan at another price, with
// its own disclosure to accept; an answer for a plan that is gone changes nothing.
func TestTemplateChoicesAreEachReviewedAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		source.key = "evals"
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		first := app.plan().Review.Version
		app.vc.SetReviewer(first, "review-model", "")
		app.vc.SetReviewer(first, "review model", testTemplatePin)
		connect.AssertEqual(t, 1, len(source.previewed))
		app.vc.SetReviewer(first, "review-model", testTemplatePin)
		app.vc.SetReviewer(first, "none", testTemplateDigest)
		app.vc.Install(first)
		snapshot := app.settle()
		connect.AssertEqual(t, 2, len(source.previewed))
		connect.AssertEqual(t, SidecarReviewAskReviewer, snapshot.Review.Asks.Get(0).Kind)
		connect.AssertEqual(t, true, snapshot.Plan.Agents.Get(0).SameFamily)
		app.vc.Install(snapshot.Review.Version)
		app.settle()
		connect.AssertEqual(t, 0, source.installCount())

		// the checks hold 50 of a budget of 50, so no drafts fit beside them
		app.vc.SetDraftModel(snapshot.Review.Version, "selected-model")
		connect.AssertEqual(t, SidecarReviewProblemRefused, app.settle().Review.Problem)
		app.vc.SetReviewer(0, "none", testTemplatePin)
		app.vc.Review()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewAskDrafts, snapshot.Review.Asks.Get(0).Kind)
		connect.AssertEqual(t, int64(17), snapshot.Plan.DraftNanoUsd)
		app.acceptAll(snapshot)
		app.vc.Install(snapshot.Review.Version)
		app.settle()
		request := source.installed[0]
		values := []string{}
		for _, name := range []string{"draft_model", "reviewer_model", "reviewer_quote", "preview_sha256"} {
			value, _ := request.text(name)
			values = append(values, value)
		}
		connect.AssertEqual(t, []string{"selected-model", "none", testTemplatePin, testTemplateDigest}, values)
	})
}

// A library is taught only once it is named and a model is there to write its skill. The plan says what that takes, and
// too few tasks stop it before anything runs.
func TestTemplateTeachesALibrary(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		source.key = "evals"
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, true, app.settle().Templates.Get(0).CanTeach)
		app.vc.Choose("evals")
		app.vc.SetRepository("mine/project")
		connect.AssertEqual(t, true, app.settle().Form.Whole)
		app.vc.SetTeach(true)
		form := app.settle().Form
		connect.AssertEqual(t, []bool{true, false, true}, []bool{form.Teach, form.Whole, form.NeedsDraftModel})
		app.vc.SetLibrary(" github.com/acme/widgetkit ")
		connect.AssertEqual(t, false, app.settle().Form.Whole)
		app.vc.SetDraftModel(0, "writer")
		form = app.settle().Form
		connect.AssertEqual(t, []bool{true, false}, []bool{form.Whole, form.NeedsDraftModel})
		// a library can't be taught with no model to write its skill
		app.vc.SetDraftModel(0, "")
		connect.AssertEqual(t, "writer", app.settle().Form.DraftModel)
		app.vc.Review()
		snapshot := app.settle()
		if snapshot.Plan == nil || snapshot.Plan.Teach == nil {
			t.Fatal("no plan for the library", snapshot.Review)
		}
		teach := snapshot.Plan.Teach
		connect.AssertEqual(t, "", snapshot.Plan.Blocked)
		connect.AssertEqual(t, "github.com/acme/widgetkit", teach.Library)
		connect.AssertEqual(t, []int{22, 2, 6, 18, 9, 126}, []int{teach.MinedCount, teach.OwnCount, teach.DraftedFromCount, teach.MeasuredOnCount, teach.NeededCount, teach.RunCount})
		connect.AssertEqual(t, []string{".ur/evals/tasks/notes.yaml", ".ur/evals/tasks/two lines.yml"}, teach.UnreadTasks.getAll())
		connect.AssertEqual(t, []int64{90, 50}, []int64{teach.CostNanoUsd, teach.AsksOverNanoUsd})
		connect.AssertEqual(t, []string{".agents/skills/widgetkit/SKILL.md"}, teach.SkillPaths.getAll())

		// measuring what the repository has sends no library, and keeps what was typed
		app.vc.Back()
		app.vc.SetTeach(false)
		app.vc.Review()
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Plan != nil && snapshot.Plan.Teach == nil)
		connect.AssertEqual(t, " github.com/acme/widgetkit ", snapshot.Form.Library)
	})
	for name, c := range map[string]struct {
		change  func(plan map[string]any)
		blocked string
		refused bool
	}{
		"too few tasks": {func(plan map[string]any) {
			plan["can_install"] = false
			maps.Copy(plan["teach"].(map[string]any), map[string]any{"mined": 8, "own": 2, "drafted_from": 2, "measured_on": 8, "runs": 0, "nano_usd": 0, "asks_over_nano_usd": 0, "reason": "too_few_tasks"})
		}, SidecarTemplateTeachTooFew, false},
		"a library nobody uses": {func(plan map[string]any) {
			plan["can_install"] = false
			maps.Copy(plan["teach"].(map[string]any), map[string]any{"mined": 0, "own": 0, "drafted_from": 0, "measured_on": 0, "runs": 0, "nano_usd": 0, "asks_over_nano_usd": 0, "reason": "library_not_used"})
		}, SidecarTemplateTeachNotUsed, false},
		"another library":            {func(plan map[string]any) { plan["teach"].(map[string]any)["library"] = "other" }, "", true},
		"no plan for it":             {func(plan map[string]any) { delete(plan, "teach") }, "", true},
		"tasks that don't add up":    {func(plan map[string]any) { plan["teach"].(map[string]any)["measured_on"] = 17 }, "", true},
		"a cost over what is said":   {func(plan map[string]any) { delete(plan["teach"].(map[string]any), "asks_over_nano_usd") }, "", true},
		"a skill outside its folder": {func(plan map[string]any) { plan["teach"].(map[string]any)["paths"] = []string{"../SKILL.md"} }, "", true},
		"a reason beside an install": {func(plan map[string]any) {
			maps.Copy(plan["teach"].(map[string]any), map[string]any{"runs": 0, "nano_usd": 0, "asks_over_nano_usd": 0, "reason": "has_skill"})
		}, "", true},
	} {
		request := sidecarJsonObject{}
		request.setText("template", "evals")
		request.setText("repository", "mine/project")
		request.setText("library", "widgetkit")
		request.setText("draft_model", "writer")
		plan := testTemplatePlan("evals")
		plan["drafts"] = map[string]any{"model": "writer", "label": "none", "disclosure_id": testReviewDisclosure, "disclosure_version": 3, "extra_nano_usd": 17}
		plan["teach"] = testTemplateTeachPlan("widgetkit")
		c.change(plan)
		encoded, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		gallery, err := json.Marshal(testTemplateGallery("evals"))
		if err != nil {
			t.Fatal(err)
		}
		templates, ok := newSidecarTemplates(gallery)
		if !ok {
			t.Fatal("no templates")
		}
		held, err := newSidecarTemplatePlan(encoded, templates.Get(0), request, nil)
		if c.refused != (err != nil) || err == nil && held.shown.Blocked != c.blocked {
			t.Errorf("%s: %v, %+v", name, err, held)
		}
	}
}

// A program that teaches a library keeps it, through an update and a change of its model.
func TestTemplateKeepsTheLibraryItTeaches(t *testing.T) {
	for _, kind := range []string{SidecarTemplateUpdate, SidecarTemplateDrafts} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTemplatesSource(kind)
			source.key = "evals"
			source.changePage = func(page map[string]any) {
				page["template_update"].(map[string]any)["template"] = "evals"
				for _, name := range []string{"template_update", "template_drafts"} {
					if offer, ok := page[name].(map[string]any); ok {
						offer["library"], offer["draft_model"] = "widgetkit", "old-model"
					}
				}
			}
			source.changePlan = func(plan map[string]any) { plan["teach"] = testTemplateTeachPlan("widgetkit") }
			app := newTestTemplatesApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			form := app.settle().Form
			if form == nil {
				t.Fatal(kind, "has no form")
			}
			connect.AssertEqual(t, true, form.Teach)
			connect.AssertEqual(t, []string{"widgetkit", "old-model"}, []string{form.Library, form.DraftModel})
			app.vc.SetLibrary("other")
			app.vc.SetTeach(false)
			connect.AssertEqual(t, "widgetkit", app.settle().Form.Library)
			if kind == SidecarTemplateDrafts {
				app.vc.SetDraftModel(0, "new-model")
			}
			snapshot := app.settle()
			if snapshot.Plan == nil || snapshot.Plan.Teach == nil || snapshot.Plan.Teach.Library != "widgetkit" {
				t.Fatalf("%s: the plan lost its library: %+v", kind, snapshot.Plan)
			}
			for _, request := range source.previewed {
				if request.has("library") {
					t.Errorf("%s sent the library again", kind)
				}
			}
		})
	}
}

func TestTemplateRefusesDraftsThatAreNotAsChosen(t *testing.T) {
	drafts := func(plan map[string]any) map[string]any { return plan["drafts"].(map[string]any) }
	for name, change := range map[string]func(plan map[string]any){
		"another model":   func(plan map[string]any) { drafts(plan)["model"] = "another" },
		"over the budget": func(plan map[string]any) { drafts(plan)["extra_nano_usd"] = 37 },
		"no provider":     func(plan map[string]any) { drafts(plan)["disclosure_id"] = "inference:" },
		"no version":      func(plan map[string]any) { drafts(plan)["disclosure_version"] = 0 },
		"below nothing":   func(plan map[string]any) { drafts(plan)["extra_nano_usd"] = -1 },
		"not said":        func(plan map[string]any) { delete(plan, "drafts") },
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTemplatesSource(SidecarTemplateInstall)
			source.key = "evals"
			source.changePlan = change
			app := newTestTemplatesApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			app.vc.Choose("evals")
			app.vc.SetRepository("mine/project")
			for _, model := range []string{"auto", "none", "a model"} {
				app.vc.SetDraftModel(0, model)
			}
			connect.AssertEqual(t, "", app.settle().Form.DraftModel)
			app.vc.SetDraftModel(0, "selected-model")
			app.vc.Review()
			if snapshot := app.settle(); snapshot.Plan != nil || snapshot.Review.Problem != SidecarReviewProblemRefused {
				t.Errorf("%s was shown", name)
			}
		})
	}
}

// An update is of the version its page showed, read again before the act, and one
// that is a proposal is never installed.
func TestTemplateUpdateIsOfTheVersionInstalled(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateUpdate)
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.plan()
		connect.AssertEqual(t, []string{"0.99", "Checks"}, []string{snapshot.Plan.Previous, snapshot.Form.ProgramName})
		connect.AssertEqual(t, 1, len(source.previewed))
		version := snapshot.Review.Version
		source.set(func(source *testTemplatesSource) {
			source.changePage = func(page map[string]any) {
				page["program"].(map[string]any)["template_origin"] = "from Guardrails 0.98"
				page["template_update"].(map[string]any)["installed_version"] = "0.98"
			}
		})
		app.vc.Install(version)
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.settle().Review.Problem)
		connect.AssertEqual(t, 0, source.installCount())
		app.vc.Review()
		connect.AssertEqual(t, SidecarReviewProblemRefused, app.settle().Review.Problem)

		source.set(func(source *testTemplatesSource) {
			source.changePage = nil
			source.results = []map[string]any{{"program": testTemplateProgram, "schedule": testTemplateSchedule, "branch": "ur/guardrails/update", "draft": false, "parked": true, "findings": 0}}
		})
		app.vc.Review()
		app.vc.Install(app.settle().Review.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, []bool{true, false}, []bool{snapshot.Receipt.Parked, snapshot.Receipt.Waits})
		connect.AssertEqual(t, 1, source.installCount())
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateUpdate)
		source.changePage = func(page map[string]any) {
			page["program"].(map[string]any)["template_origin"] = "changed from Guardrails 0.99"
			page["template_update"].(map[string]any)["proposal"] = true
		}
		source.changePlan = func(plan map[string]any) {
			plan["can_install"], plan["proposal"] = false, true
			delete(plan, "reviewers")
		}
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.plan()
		connect.AssertEqual(t, SidecarTemplateProposalOnly, snapshot.Plan.Blocked)
		app.vc.Install(snapshot.Review.Version)
		app.vc.SetReviewer(snapshot.Review.Version, "none", testTemplatePin)
		app.settle()
		connect.AssertEqual(t, 0, source.installCount())
		connect.AssertEqual(t, 1, len(source.previewed))
	})
}

// Which pages offer an update or a change of drafts.
func TestTemplateOffers(t *testing.T) {
	program := func(page map[string]any) map[string]any { return page["program"].(map[string]any) }
	update := func(page map[string]any) map[string]any { return page["template_update"].(map[string]any) }
	drafts := func(page map[string]any) map[string]any { return page["template_drafts"].(map[string]any) }
	offerOf := func(kind string, change func(page map[string]any)) *sidecarTemplateOffer {
		page := testTemplateProgramPage(kind)
		if change != nil {
			change(page)
		}
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		return newSidecarTemplateOffer(newSidecarJsonObject(encoded), testTemplateProgram, kind == SidecarTemplateDrafts)
	}
	if offerOf(SidecarTemplateUpdate, nil) == nil || offerOf(SidecarTemplateDrafts, nil) == nil {
		t.Fatal("no offer")
	}
	if offerOf(SidecarTemplateUpdate, func(page map[string]any) {
		update(page)["version"] = "100000000000000000000.0"
		program(page)["template_origin"] = "from Guardrails 99999999999999999999.9"
		update(page)["installed_version"] = "99999999999999999999.9"
	}) == nil {
		t.Error("a long version was not compared")
	}
	for name, change := range map[string]func(page map[string]any){
		"another program":    func(page map[string]any) { program(page)["id"] = testTemplateEntry },
		"not a template":     func(page map[string]any) { program(page)["kind"] = "prompt" },
		"no right to change": func(page map[string]any) { page["actions"] = []string{"run"} },
		"not trusted":        func(page map[string]any) { program(page)["trusted"] = false },
		"imported":           func(page map[string]any) { program(page)["source"] = testTemplatePin },
		"changed":            func(page map[string]any) { program(page)["template_origin"] = "changed from Guardrails 0.99" },
		"an older version":   func(page map[string]any) { update(page)["version"] = "0.98" },
		"the same version":   func(page map[string]any) { update(page)["version"] = "0.99" },
		"a version not read": func(page map[string]any) { update(page)["version"] = "1.0-beta" },
		"another installed":  func(page map[string]any) { update(page)["installed_version"] = "0.9" },
		"proposal not said":  func(page map[string]any) { delete(update(page), "proposal") },
		"a way out":          func(page map[string]any) { update(page)["template"] = "../x" },
		"no entry":           func(page map[string]any) { update(page)["entry_id"] = "" },
	} {
		if offerOf(SidecarTemplateUpdate, change) != nil {
			t.Errorf("an update with %s was offered", name)
		}
	}
	for name, change := range map[string]func(page map[string]any){
		"another program": func(page map[string]any) { drafts(page)["program_id"] = testTemplateEntry },
		"a paused run":    func(page map[string]any) { program(page)["schedule_paused"] = true },
		"no schedule":     func(page map[string]any) { page["actions"] = []string{"favorite"} },
		"a changed one":   func(page map[string]any) { program(page)["template_origin"] = "from Guardrails 1.0" },
		"a choice's word": func(page map[string]any) { drafts(page)["draft_model"] = "auto" },
	} {
		if offerOf(SidecarTemplateDrafts, change) != nil {
			t.Errorf("a change of drafts with %s was offered", name)
		}
	}
}

// A change of drafts changes one program's drafting model, and is sent again only
// with the approval it waits for.
func TestTemplateDraftsWaitForTheirOwnApproval(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateDrafts)
		done := testTemplatePendingResult()
		delete(done, "pending")
		done["draft_change"] = true
		source.results = []map[string]any{source.results[0], source.results[0], done}
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, "old-model", snapshot.Form.DraftModel)
		connect.AssertEqual(t, 0, len(source.previewed))
		app.vc.SetRepository("mine/other")
		app.vc.SetReviewer(0, "none", testTemplatePin)
		app.vc.SetDraftModel(0, "")
		snapshot = app.settle()
		connect.AssertEqual(t, []string{"", "mine/project"}, []string{snapshot.Plan.DraftModel, snapshot.Plan.Repository})
		app.vc.Install(snapshot.Review.Version)
		connect.AssertEqual(t, SidecarReviewStagePending, app.settle().Review.Stage)
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewStageDone, snapshot.Review.Stage)
		connect.AssertEqual(t, false, snapshot.Receipt.Waits)
		sent := []string{}
		for _, request := range source.installed {
			pending, _ := request.text("pending")
			digest, _ := request.text("preview_sha256")
			sent = append(sent, pending+" "+digest)
		}
		connect.AssertEqual(t, []string{" " + testTemplateDigest, testTemplatePending + " " + testTemplateDigest, testTemplatePending + " " + testTemplateDigest}, sent)
	})
	for name, change := range map[string]func(plan map[string]any){
		"another program": func(plan map[string]any) { plan["program_id"] = testTemplateEntry },
		"files too": func(plan map[string]any) {
			plan["files"] = []any{map[string]any{"path": "a", "action": "new", "after": "a"}}
		},
		"no schedule":    func(plan map[string]any) { delete(plan, "schedule_id") },
		"no prior act":   func(plan map[string]any) { delete(plan, "prior_action") },
		"a prefix":       func(plan map[string]any) { plan["prefix"] = "ur/evals/" },
		"a version back": func(plan map[string]any) { plan["previous"] = "0.9" },
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTemplatesSource(SidecarTemplateDrafts)
			source.changePlan = change
			app := newTestTemplatesApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			app.vc.SetDraftModel(0, "")
			if snapshot := app.settle(); snapshot.Plan != nil {
				t.Errorf("%s was shown", name)
			}
		})
	}
}

// An answer that is unclear, or never came, is not a success and is not sent
// again.
func TestTemplateAnUnclearInstallIsNotRepeated(t *testing.T) {
	bad := []func(result map[string]any){
		func(result map[string]any) { result["pending"] = "" },
		func(result map[string]any) { result["pending"] = "unknown" },
		func(result map[string]any) { result["draft"] = true },
		func(result map[string]any) { result["branch"] = "ur/guardrails/install" },
		func(result map[string]any) { delete(result, "pending"); result["branch"] = "ur/guardrails/other" },
		func(result map[string]any) { result["draft_change"] = true },
		func(result map[string]any) { delete(result, "parked") },
	}
	for i, change := range bad {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTemplatesSource(SidecarTemplateInstall)
			change(source.results[0])
			app := newTestTemplatesApp(t, ownerCtx, source)
			defer app.vc.Close()
			version := app.plan().Review.Version
			app.vc.Install(version)
			snapshot := app.settle()
			if snapshot.Receipt != nil || snapshot.Review.Problem != SidecarReviewProblemActFailed {
				t.Errorf("answer %d was taken", i)
			}
			app.vc.Install(version)
			time.Sleep(time.Hour)
			connect.AssertEqual(t, 1, source.installCount())
		})
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		source.installErr = errors.New("the connection was lost")
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Install(app.plan().Review.Version)
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReviewProblemActFailed, snapshot.Review.Problem)
		connect.AssertEqual(t, "mine/project", strings.TrimSpace(snapshot.Form.Repository))
		connect.AssertEqual(t, 1, source.installCount())
	})
}

// Nothing is installed for a person who left, and nothing they saw stays.
func TestTemplatesEndWithTheMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		version := app.plan().Review.Version
		source.set(func(source *testTemplatesSource) { source.left = true })
		app.vc.Install(version)
		snapshot := app.settle()
		connect.AssertEqual(t, 0, source.installCount())
		if snapshot.Plan != nil || snapshot.Form != nil || snapshot.Read.State != SidecarReadNotAllowed {
			t.Fatalf("%+v", snapshot)
		}
	})
}

// A plan of 500 files reads no lines until one is opened, and typing a repository
// asks nothing.
func TestTemplateCostsLittle(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		text := strings.Repeat("a line of a file\n", 400)
		source.changePlan = func(plan map[string]any) {
			files := plan["files"].([]any)
			for i := range 500 {
				files = append(files, map[string]any{"path": fmt.Sprintf("checks/%03d.yml", i), "action": "merge", "before": text, "after": text + "one more\n"})
			}
			plan["files"] = files
		}
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.plan()
		if _, byteCount := app.lastSnapshot(); 128*1024 < byteCount {
			t.Fatalf("%d bytes for a plan whose files are %d", byteCount, 1000*len(text))
		}
		i := slices.IndexFunc(snapshot.Plan.Files.getAll(), func(file *SidecarTemplateFile) bool { return file.Path == "checks/250.yml" })
		app.vc.OpenFile(snapshot.Review.Version, snapshot.Plan.Files.Get(i).Key)
		file := app.settle().File
		connect.AssertEqual(t, []int{1, 0}, []int{file.AddedCount, file.RemovedCount})
		if 10 < file.Lines.Len() {
			t.Fatalf("%d lines for one that changed", file.Lines.Len())
		}
		before := app.calls()
		for i := range 200 {
			app.vc.SetRepository("mine/" + strings.Repeat("x", i+1))
		}
		app.settle()
		if calls := app.calls() - before; 10 < calls {
			t.Fatalf("%d calls", calls)
		}
		connect.AssertEqual(t, 1, len(source.previewed))
	})
}
