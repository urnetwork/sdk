//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const testTemplateFinding = "5112fb17-2132-41a4-beae-50f91619636e"

// The answers TemplateResultsTest had: a paused rule with one finding it fixed.
func testTemplateChecks() map[string]any {
	return map[string]any{
		"program_id": testTemplateProgram, "entry_id": testTemplateEntry,
		"rows": []any{
			testTemplateRow("Go", "vet", SidecarTemplateCheckPassing, 5),
			map[string]any{
				"language": "Go", "tool": "lint", "state": "paused", "fixed": 1, "left": 0, "can_resume": true, "nano_usd_per_fix": 30, "millis_per_fix": 900,
				"health": map[string]any{"rule": "Go/lint", "reported": 20, "acted_on": 7, "not_useful": 3, "measured": true, "paused": true, "holds": false},
				"findings": []any{map[string]any{"id": testTemplateFinding, "rule": "nest", "place": "private.go", "message": "private warning", "fix": "return",
					"not_useful": false, "can_mark": true}},
			},
		},
		"fast":    map[string]any{"p90_millis": 500, "budget_millis": 500, "within_budget": true, "slowest": []any{map[string]any{"test": "TestOne", "millis": 400}}},
		"open":    map[string]any{"pull": "#7", "ci": "green"},
		"changes": map[string]any{"pull": "#6", "ci": "pending"},
	}
}

func testTemplateRow(language string, tool string, state string, reported int) map[string]any {
	return map[string]any{
		"language": language, "tool": tool, "state": state, "fixed": 0, "left": 0, "can_resume": false,
		"health": map[string]any{"rule": language + "/" + tool, "reported": reported, "acted_on": 1, "not_useful": 0, "measured": 20 <= reported,
			"paused": state == SidecarTemplateCheckPaused, "holds": state == SidecarTemplateCheckPassing},
	}
}

func testTemplateScores() map[string]any {
	return map[string]any{"pass": 0.5, "pass_all": 0.3, "nano_usd_per_pass": 12}
}

func testTemplateReport() map[string]any {
	arm := func(text string, pass float64) any {
		return map[string]any{"text": text, "pass_all": 0.3, "metrics": map[string]any{"success": pass, "nano_usd_per_pass": 12.4, "minutes_per_pass": 1.5}}
	}
	return map[string]any{
		"program_id": testTemplateProgram, "entry_id": testTemplateEntry,
		"report": map[string]any{
			"preview": map[string]any{"path": "rules.md", "rule_sha256": strings.Repeat("a", 64), "model": "model", "cli_version": "1.0",
				"tasks": 2, "arms": 3, "runs": 3, "total_runs": 18, "margin": 0.05, "minimum_points": 198},
			"tasks": []string{"task A", "task B"}, "arms": []any{arm("", 0), arm("rule", 0.5), arm("alternative", 0.5)},
			"gain": 0.004, "low": -0.081, "high": 0.09, "wording_spread": 0, "verdict": "no detectable difference",
		},
		"drafts": []any{map[string]any{
			"model": "draft model", "change": map[string]any{"path": "rules.md", "action": "update", "before": "rule", "after": "draft"},
			"before": testTemplateScores(), "after": testTemplateScores(),
			"report": map[string]any{
				"preview": map[string]any{"draftedFrom": []string{"task A"}, "measuredOn": []string{"task B"}, "margin": 0.05, "minimumPoints": 281},
				"scope":   "how the agents work", "gain": 0, "low": -1, "high": 1, "wordingSpread": 0, "verdict": "no detectable difference",
			},
		}},
	}
}

// Safe for concurrent use.
type testTemplateResultsSource struct {
	stateLock sync.Mutex
	left      bool
	page      map[string]any
	readErr   error
	wordErr   error
	delay     time.Duration

	readCount int
	words     []string
}

func (self *testTemplateResultsSource) set(set func(source *testTemplateResultsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testTemplateResultsSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testTemplateResultsSource) checks(ctx context.Context, programId string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount += 1
	if self.readErr != nil {
		return nil, self.readErr
	}
	return json.Marshal(self.page)
}

func (self *testTemplateResultsSource) report(ctx context.Context, programId string) ([]byte, error) {
	return self.checks(ctx, programId)
}

func (self *testTemplateResultsSource) word(kind string, request []byte) error {
	delay, err := func() (time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.words = append(self.words, kind+" "+string(request))
		return self.delay, self.wordErr
	}()
	time.Sleep(delay)
	return err
}

func (self *testTemplateResultsSource) mark(ctx context.Context, request []byte) error {
	return self.word("mark", request)
}

func (self *testTemplateResultsSource) resume(ctx context.Context, request []byte) error {
	return self.word("resume", request)
}

type testTemplateResultsApp struct {
	*sidecarTestApp[SidecarTemplateResultsSnapshot]
	vc *SidecarTemplateResultsViewController
}

func newTestTemplateResultsApp(t *testing.T, ownerCtx context.Context, source *testTemplateResultsSource, isReport bool) *testTemplateResultsApp {
	t.Helper()
	vc := newSidecarTemplateResultsViewController(ownerCtx, source, testTemplateProgram, isReport, defaultSidecarViewSettings())
	self := &testTemplateResultsApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarTemplateResultsSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarTemplateResultsSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarTemplateResultsSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testTemplateResultsApp) TemplateResultsChanged() {
	self.changed()
}

func (self *testTemplateResultsApp) settle() *SidecarTemplateResultsSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

// The checks that need a person come first, a rate shows only once it was
// measured, and counts only for a run that reached this device.
func TestTemplateChecksShowWhatIsKnown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTemplateResultsSource{page: testTemplateChecks()}
		source.page["rows"] = append(source.page["rows"].([]any), testTemplateRow("Go", "race", SidecarTemplateCheckPaused, 20))
		app := newTestTemplateResultsApp(t, ownerCtx, source, false)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		rows := snapshot.Checks.Rows
		connect.AssertEqual(t, []string{"Go/lint", "Go/race", "Go/vet"}, []string{rows.Get(0).Key, rows.Get(1).Key, rows.Get(2).Key})
		lint, race, vet := rows.Get(0), rows.Get(1), rows.Get(2)
		connect.AssertEqual(t, []int{20, 7, 3, 1, 0}, []int{lint.ReportedCount, lint.ActedOnCount, lint.NotUsefulCount, lint.FixedCount, lint.LeftCount})
		connect.AssertEqual(t, []int64{30, 900}, []int64{lint.NanoUsdPerFix, lint.MillisPerFix})
		connect.AssertEqual(t, []bool{true, false, true}, []bool{lint.HasCounts, race.HasCounts, vet.HasCounts})
		connect.AssertEqual(t, 0, vet.ReportedCount)
		connect.AssertEqual(t, true, snapshot.Checks.Fast.WithinBudget)
		connect.AssertEqual(t, []string{"#7", "pending"}, []string{snapshot.Checks.Open.Name, snapshot.Checks.Changes.Ci})
	})
}

func TestTemplateChecksRefuseAPageThatContradictsItself(t *testing.T) {
	row := func(page map[string]any) map[string]any { return page["rows"].([]any)[1].(map[string]any) }
	health := func(page map[string]any) map[string]any { return row(page)["health"].(map[string]any) }
	finding := func(page map[string]any) map[string]any { return row(page)["findings"].([]any)[0].(map[string]any) }
	for name, change := range map[string]func(page map[string]any){
		"another program":       func(page map[string]any) { page["program_id"] = testTemplateEntry },
		"no entry":              func(page map[string]any) { page["entry_id"] = "garbage" },
		"another rule":          func(page map[string]any) { health(page)["rule"] = "Go/other" },
		"more left than found":  func(page map[string]any) { row(page)["left"] = 1 },
		"more than were kept":   func(page map[string]any) { health(page)["reported"] = 51 },
		"measured too early":    func(page map[string]any) { health(page)["reported"] = 19 },
		"marked twice":          func(page map[string]any) { finding(page)["not_useful"] = true },
		"a place that turns":    func(page map[string]any) { finding(page)["place"] = "private\u202ego" },
		"a message that turns":  func(page map[string]any) { finding(page)["message"] = "private\u202ewarning" },
		"paused and holding":    func(page map[string]any) { health(page)["holds"] = true },
		"paused and passing":    func(page map[string]any) { row(page)["state"] = "passing" },
		"an unknown state":      func(page map[string]any) { row(page)["state"] = "fine" },
		"a rule twice":          func(page map[string]any) { page["rows"] = append(page["rows"].([]any), row(page)) },
		"a price below nothing": func(page map[string]any) { row(page)["nano_usd_per_fix"] = -1 },
		"fast and over":         func(page map[string]any) { page["fast"].(map[string]any)["p90_millis"] = 501 },
		"a pull with no name":   func(page map[string]any) { page["open"] = map[string]any{"ci": "green"} },
	} {
		page := testTemplateChecks()
		change(page)
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if newSidecarTemplateChecks(encoded, testTemplateProgram) != nil {
			t.Errorf("%s was shown", name)
		}
	}
}

// One tap sends one word, about the row and the version read; the page is read
// again, and an uncertain word is not sent twice.
func TestTemplateChecksSendOneWordAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTemplateResultsSource{page: testTemplateChecks(), delay: 5 * time.Second}
		app := newTestTemplateResultsApp(t, ownerCtx, source, false)
		defer app.vc.Close()
		app.vc.Start()
		version := app.settle().ChecksVersion
		app.vc.Mark(version, "unknown")
		app.vc.Resume(version, "Go/vet")
		app.vc.Mark(version, testTemplateFinding)
		app.vc.Mark(version, testTemplateFinding)
		app.vc.Resume(version, "Go/lint")
		snapshot := app.settle()
		connect.AssertEqual(t, testTemplateFinding, snapshot.SendingKey)
		app.vc.Resume(snapshot.ChecksVersion, "Go/lint")
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, 2, source.readCount)
		common := fmt.Sprintf(`"program_id":%q,"rule":"Go/lint"}`, testTemplateProgram)
		connect.AssertEqual(t, []string{fmt.Sprintf(`mark {"entry_id":%q,"finding_id":%q,`, testTemplateEntry, testTemplateFinding) + common}, source.words)

		source.set(func(source *testTemplateResultsSource) { source.wordErr = errors.New("the connection was lost") })
		app.vc.Resume(snapshot.ChecksVersion, "Go/lint")
		time.Sleep(time.Minute)
		app.vc.Resume(snapshot.ChecksVersion, "Go/lint")
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewProblemActFailed, snapshot.Problem)
		connect.AssertEqual(t, 2, len(source.words))
		connect.AssertEqual(t, fmt.Sprintf(`resume {"entry_id":%q,`, testTemplateEntry)+common, source.words[1])

		source.set(func(source *testTemplateResultsSource) { source.left = true })
		app.vc.Resume(snapshot.ChecksVersion, "Go/lint")
		if snapshot = app.settle(); snapshot.Checks != nil || len(source.words) != 2 {
			t.Fatal("a word was sent, or the page kept, for a person who left")
		}
	})
}

// A verdict is given in points, and its interval never says less than was found.
func TestTemplateReportSaysWhatWasMeasured(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app := newTestTemplateResultsApp(t, ownerCtx, &testTemplateResultsSource{page: testTemplateReport()}, true)
		defer app.vc.Close()
		app.vc.Start()
		report := app.settle().Report
		connect.AssertEqual(t, SidecarTemplateNoDifference, report.Effect.Verdict)
		connect.AssertEqual(t, []int{0, 9, 198}, []int{report.Effect.GainPoints, report.Effect.UpToPoints, report.Effect.MinimumPoints})
		connect.AssertEqual(t, 3, report.Scores.Len())
		// no price for a pass when nothing passed
		connect.AssertEqual(t, []bool{false, true}, []bool{report.Scores.Get(0).HasPerPass, report.Scores.Get(1).HasPerPass})
		connect.AssertEqual(t, []int64{0, 12}, []int64{report.Scores.Get(0).NanoUsdPerPass, report.Scores.Get(1).NanoUsdPerPass})
		draft := report.Drafts.Get(0)
		connect.AssertEqual(t, true, draft.ForAgents)
		connect.AssertEqual(t, []string{"task A", "task B"}, append(draft.DraftedFrom.getAll(), draft.MeasuredOn.getAll()...))
		connect.AssertEqual(t, 281, draft.Effect.MinimumPoints)
		connect.AssertEqual(t, []string{"rule", "draft"}, []string{draft.Lines.Get(0).Text, draft.Lines.Get(1).Text})
	})
}

// The report of a skill, whose drafts change its description and then its text. A sample for the apps' own pictures.
func testTemplateSkillReport() map[string]any {
	page := testTemplateReport()
	measured := page["report"].(map[string]any)
	plan := measured["preview"].(map[string]any)
	plan["path"], plan["skill"], plan["rarely_opened_below"] = ".agents/skills/widgets/SKILL.md", "widgets", 0.5
	openings := func(opened int, known int, all int, gain float64) map[string]any {
		return map[string]any{"opened": opened, "known": known, "not_known": all - known, "gain": gain}
	}
	arms := measured["arms"].([]any)
	arms[1].(map[string]any)["openings"] = openings(1, 5, 6, -0.25)
	arms[2].(map[string]any)["openings"] = openings(4, 6, 6, 0.1)
	measured["verdict"] = "rarely opened"
	draft := page["drafts"].([]any)[0].(map[string]any)
	draft["change"].(map[string]any)["path"] = plan["path"]
	before, after := testTemplateScores(), testTemplateScores()
	before["openings"], after["openings"] = openings(0, 3, 3, 0), openings(3, 3, 3, 0)
	draft["before"], draft["after"] = before, after
	draft["report"].(map[string]any)["scope"] = "its description"
	draft["report"].(map[string]any)["preview"].(map[string]any)["rarelyOpenedBelow"] = 0.5
	page["dropped_drafts"] = 1
	return page
}

// The report of a library's first skill, or of one that was never measured.
func testTemplateTeachReport(state string) map[string]any {
	page := testTemplateReport()
	delete(page, "drafts")
	measured := page["report"].(map[string]any)
	plan := measured["preview"].(map[string]any)
	names := []string{}
	for i := range 9 {
		names = append(names, "task "+string(rune('A'+i)))
	}
	measured["tasks"] = names
	maps.Copy(plan, map[string]any{"path": ".agents/skills/widgetkit/SKILL.md", "skill": "widgetkit", "library": "github.com/acme/widgetkit", "rarely_opened_below": 0.5,
		"arms": 2, "tasks": 9, "total_runs": 3 * (3 + 2*9)})
	arms := measured["arms"].([]any)[:2]
	arms[1].(map[string]any)["openings"] = map[string]any{"opened": 9, "known": 27, "not_known": 0, "gain": 0.4}
	teach := map[string]any{"state": state, "drafted_from": []string{"task X", "task Y", "task Z"}}
	if state == SidecarTemplateTeachMeasured {
		measured["verdict"], measured["low"], measured["high"], measured["gain"] = "helps", 0.2, 0.8, 0.5
		teach["changes"] = []any{map[string]any{"path": plan["path"], "action": "new", "after": "rule"}, map[string]any{"path": ".claude/skills/widgetkit/SKILL.md", "action": "new", "after": "rule"}}
		teach["addition"] = map[string]any{"pull": "#9", "ci": "green"}
	} else {
		arms = arms[:1]
		measured["verdict"], plan["rule_sha256"] = "", strings.Repeat("0", 64)
	}
	measured["arms"] = arms
	page["teach"] = teach
	return page
}

func testTemplateReportOf(t *testing.T, page map[string]any) *SidecarTemplateReport {
	t.Helper()
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	return newSidecarTemplateReport(encoded, testTemplateProgram)
}

// A skill has its rate, and a rule file has none. A run with no record is said beside the rate and is not in it.
func TestTemplateReportSaysHowOftenASkillWasOpened(t *testing.T) {
	rule := testTemplateReportOf(t, testTemplateReport())
	connect.AssertEqual(t, true, rule.AlwaysRead)
	connect.AssertEqual(t, true, rule.Scores.Get(1).Openings == nil)
	report := testTemplateReportOf(t, testTemplateSkillReport())
	if report == nil {
		t.Fatal("the report was refused")
	}
	connect.AssertEqual(t, []string{"widgets", SidecarTemplateRarelyOpened}, []string{report.Skill, report.Effect.Verdict})
	connect.AssertEqual(t, false, report.AlwaysRead)
	connect.AssertEqual(t, true, report.Scores.Get(0).Openings == nil)
	connect.AssertEqual(t, SidecarTemplateOpenings{OpenedCount: 1, KnownCount: 5, NotKnownCount: 1, Rare: true, HasGain: true, GainPoints: -25}, *report.Scores.Get(1).Openings)
	connect.AssertEqual(t, SidecarTemplateOpenings{OpenedCount: 4, KnownCount: 6, HasGain: true, GainPoints: 10}, *report.Scores.Get(2).Openings)
	draft := report.Drafts.Get(0)
	connect.AssertEqual(t, SidecarTemplateDraftDescription, draft.KindId)
	connect.AssertEqual(t, false, draft.ForAgents)
	connect.AssertEqual(t, SidecarTemplateOpenings{OpenedCount: 3, KnownCount: 3}, *draft.After.Openings)
	connect.AssertEqual(t, true, draft.Before.Openings.Rare)
	connect.AssertEqual(t, 1, report.DroppedDraftCount)

	measured := func(page map[string]any) map[string]any { return page["report"].(map[string]any) }
	arm := func(page map[string]any, i int) map[string]any {
		return measured(page)["arms"].([]any)[i].(map[string]any)
	}
	helps := testTemplateSkillReport()
	measured(helps)["verdict"], measured(helps)["low"] = "helps", 0.001
	if report := testTemplateReportOf(t, helps); report == nil || !report.Effect.ClearerDescription {
		t.Error("a skill that helps and is rarely opened doesn't ask for a clearer description")
	}
	for name, change := range map[string]func(page map[string]any){
		"a rate for no skill":               func(page map[string]any) { arm(page, 0)["openings"] = arm(page, 1)["openings"] },
		"no rate for a skill":               func(page map[string]any) { delete(arm(page, 2), "openings") },
		"runs that are missing":             func(page map[string]any) { arm(page, 1)["openings"].(map[string]any)["not_known"] = 0 },
		"more opened than known":            func(page map[string]any) { arm(page, 1)["openings"].(map[string]any)["opened"] = 6 },
		"rarely opened, though opened":      func(page map[string]any) { arm(page, 1)["openings"].(map[string]any)["opened"] = 3 },
		"three drafts":                      func(page map[string]any) { page["dropped_drafts"] = 2 },
		"a removal of one rarely opened":    func(page map[string]any) { page["removal"] = map[string]any{"pull": "#1", "ci": "green"} },
		"a library with nothing taught":     func(page map[string]any) { measured(page)["preview"].(map[string]any)["library"] = "widgetkit" },
		"a rule file that is rarely opened": func(page map[string]any) { delete(measured(page)["preview"].(map[string]any), "skill") },
	} {
		page := testTemplateSkillReport()
		change(page)
		if testTemplateReportOf(t, page) != nil {
			t.Errorf("%s was shown", name)
		}
	}
	description := testTemplateReport()
	description["drafts"].([]any)[0].(map[string]any)["report"].(map[string]any)["scope"] = "its description"
	if testTemplateReportOf(t, description) != nil {
		t.Error("a rule file got a draft of its description")
	}
}

// A library's first skill: one that helps waits with its pull request, and where nothing was measured nothing is claimed.
func TestTemplateReportSaysWhatWasTaught(t *testing.T) {
	report := testTemplateReportOf(t, testTemplateTeachReport(SidecarTemplateTeachMeasured))
	if report == nil {
		t.Fatal("the report was refused")
	}
	connect.AssertEqual(t, []string{"github.com/acme/widgetkit", "widgetkit", SidecarTemplateTeachMeasured, SidecarTemplateHelps, "#9"},
		[]string{report.Library, report.Skill, report.TeachStateId, report.Effect.Verdict, report.Addition.Name})
	connect.AssertEqual(t, true, report.Effect.ClearerDescription)
	connect.AssertEqual(t, []int{2, 3, 9}, []int{report.Scores.Len(), report.DraftedFrom.Len(), report.Tasks.Len()})
	connect.AssertEqual(t, SidecarDiffLine{Kind: SidecarDiffAdded, Text: "rule"}, SidecarDiffLine{Kind: report.SkillLines.Get(0).Kind, Text: report.SkillLines.Get(0).Text})
	for _, state := range []string{SidecarTemplateTeachNotNeeded, SidecarTemplateTeachDropped} {
		report := testTemplateReportOf(t, testTemplateTeachReport(state))
		if report == nil {
			t.Fatal(state, "was refused")
		}
		connect.AssertEqual(t, state, report.TeachStateId)
		connect.AssertEqual(t, true, report.Effect == nil && report.SkillLines == nil && report.Addition == nil && report.Sha256 == "")
		connect.AssertEqual(t, 1, report.Scores.Len())
	}
	teach := func(page map[string]any) map[string]any { return page["teach"].(map[string]any) }
	for name, change := range map[string]func(page map[string]any){
		"a skill written from what measured it": func(page map[string]any) { teach(page)["drafted_from"] = []string{"task A", "task Y", "task Z"} },
		"too large a part to write from": func(page map[string]any) {
			teach(page)["drafted_from"] = []string{"task W", "task X", "task Y", "task Z"}
		},
		"another file than the one measured": func(page map[string]any) { teach(page)["changes"].([]any)[0].(map[string]any)["after"] = "other" },
		"a file that is no skill":            func(page map[string]any) { teach(page)["changes"].([]any)[1].(map[string]any)["path"] = "Makefile" },
		"a pull request for one that doesn't help": func(page map[string]any) {
			page["report"].(map[string]any)["verdict"] = "no detectable difference"
		},
		"an unknown state":         func(page map[string]any) { teach(page)["state"] = "soon" },
		"a skill that wasn't kept": func(page map[string]any) { teach(page)["state"] = SidecarTemplateTeachDropped },
		"no library": func(page map[string]any) {
			delete(page["report"].(map[string]any)["preview"].(map[string]any), "library")
		},
	} {
		page := testTemplateTeachReport(SidecarTemplateTeachMeasured)
		change(page)
		if testTemplateReportOf(t, page) != nil {
			t.Errorf("%s was shown", name)
		}
	}
}

func TestTemplateReportRefusesOneThatContradictsItself(t *testing.T) {
	measured := func(page map[string]any) map[string]any { return page["report"].(map[string]any) }
	plan := func(page map[string]any) map[string]any { return measured(page)["preview"].(map[string]any) }
	draft := func(page map[string]any) map[string]any { return page["drafts"].([]any)[0].(map[string]any) }
	split := func(page map[string]any) map[string]any {
		return draft(page)["report"].(map[string]any)["preview"].(map[string]any)
	}
	pull := map[string]any{"pull": "#1", "ci": "green"}
	for name, change := range map[string]func(page map[string]any){
		"another program":             func(page map[string]any) { page["program_id"] = testTemplateEntry },
		"runs that do not add up":     func(page map[string]any) { plan(page)["total_runs"] = 21 },
		"too few runs":                func(page map[string]any) { plan(page)["runs"], plan(page)["total_runs"] = 2, 12 },
		"a task twice":                func(page map[string]any) { measured(page)["tasks"] = []string{"task A", "task A"} },
		"an interval turned round":    func(page map[string]any) { measured(page)["low"] = 0.5 },
		"an unknown verdict":          func(page map[string]any) { measured(page)["verdict"] = "better" },
		"a rule in the first runs":    func(page map[string]any) { measured(page)["arms"].([]any)[0].(map[string]any)["text"] = "rule" },
		"a removal of one that helps": func(page map[string]any) { page["removal"] = pull },
		"a task on both sides":        func(page map[string]any) { split(page)["measuredOn"] = []string{"task A"} },
		"another rule before":         func(page map[string]any) { draft(page)["change"].(map[string]any)["before"] = "different" },
		"a draft that turns":          func(page map[string]any) { draft(page)["change"].(map[string]any)["after"] = "\u202edraft" },
		"another margin":              func(page map[string]any) { split(page)["margin"] = 0.1 },
		"a pull of one that does not": func(page map[string]any) { draft(page)["pull"] = pull },
		"two drafts of one scope":     func(page map[string]any) { page["drafts"] = []any{draft(page), draft(page)} },
	} {
		page := testTemplateReport()
		change(page)
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if newSidecarTemplateReport(encoded, testTemplateProgram) != nil {
			t.Errorf("%s was shown", name)
		}
	}
	hurts := testTemplateReport()
	measured(hurts)["verdict"] = "hurts"
	hurts["removal"] = pull
	encoded, err := json.Marshal(hurts)
	if err != nil {
		t.Fatal(err)
	}
	if report := newSidecarTemplateReport(encoded, testTemplateProgram); report == nil || report.Removal.Name != "#1" {
		t.Error("the removal of a rule that hurts was refused")
	}
}

// 1,000 findings are one read, and one word about one of them wakes the app a few
// times.
func TestTemplateChecksCostLittle(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := testTemplateChecks()
		row := page["rows"].([]any)[1].(map[string]any)
		findings := []any{}
		for i := range 1000 {
			findings = append(findings, map[string]any{"id": testProgramId(i + 1), "rule": "nest", "place": "a.go", "message": "deep", "not_useful": false, "can_mark": true})
		}
		row["findings"], row["fixed"], row["left"] = findings, 10, 990
		source := &testTemplateResultsSource{page: page}
		app := newTestTemplateResultsApp(t, ownerCtx, source, false)
		defer app.vc.Close()
		app.vc.Start()
		version := app.settle().ChecksVersion
		before := app.calls()
		app.vc.Mark(version, testProgramId(500))
		app.settle()
		if calls := app.calls() - before; 6 < calls {
			t.Fatalf("%d calls for one word", calls)
		}
		connect.AssertEqual(t, 2, source.readCount)
	})
}
