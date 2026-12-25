//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_template_results.go -- what an installed template's checks found, and
// what its evals measured (DESIGN-UI T52, T53), read from the core. A page that
// contradicts itself is refused whole: a rate, a verdict or a price on it would
// be a guess.

import (
	"math"
	"slices"
	"strings"
)

// Where a check is (SidecarTemplateCheckRow.State). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// a rule too often not useful stopped holding branches back
	SidecarTemplateCheckPaused   = "paused"
	SidecarTemplateCheckFindings = "findings"
	SidecarTemplateCheckPassing  = "passing"
	// its last run is not on this device
	SidecarTemplateCheckUnavailable = "unavailable"
)

// Something a check found. Immutable.
type SidecarTemplateFinding struct {
	Key string `json:"key"`
	// untrusted, all of it
	Rule    string `json:"rule"`
	Place   string `json:"place"`
	Message string `json:"message"`
	Fix     string `json:"fix"`
	// it was said not to be useful, or that can be said now
	NotUseful bool `json:"not_useful"`
	CanMark   bool `json:"can_mark"`
}

type SidecarTemplateFindingList struct {
	exportedList[*SidecarTemplateFinding]
}

func NewSidecarTemplateFindingList() *SidecarTemplateFindingList {
	return &SidecarTemplateFindingList{
		exportedList: *newExportedList[*SidecarTemplateFinding](),
	}
}

// A check with its last run and its record. Immutable.
type SidecarTemplateCheckRow struct {
	Key      string `json:"key"`
	Tool     string `json:"tool"`
	Language string `json:"language"`
	// a SidecarTemplateCheck* value
	State string `json:"state"`

	// the last run's findings reached this device: how many it fixed and left, and
	// what one fix cost and took, 0 for none fixed
	HasCounts     bool  `json:"has_counts"`
	FixedCount    int   `json:"fixed_count"`
	LeftCount     int   `json:"left_count"`
	NanoUsdPerFix int64 `json:"nano_usd_per_fix"`
	MillisPerFix  int64 `json:"millis_per_fix"`

	// Of the last ReportedCount findings, how many led to a change and how many
	// were said not to be useful: 0 until enough were reported to say
	ReportedCount  int `json:"reported_count"`
	ActedOnCount   int `json:"acted_on_count"`
	NotUsefulCount int `json:"not_useful_count"`

	// a new finding of it holds a branch back
	Holds     bool `json:"holds"`
	CanResume bool `json:"can_resume"`

	Findings *SidecarTemplateFindingList `json:"findings"`
}

type SidecarTemplateCheckRowList struct {
	exportedList[*SidecarTemplateCheckRow]
}

func NewSidecarTemplateCheckRowList() *SidecarTemplateCheckRowList {
	return &SidecarTemplateCheckRowList{
		exportedList: *newExportedList[*SidecarTemplateCheckRow](),
	}
}

// A test and how long it takes. Immutable.
type SidecarTemplateSlowTest struct {
	Test   string `json:"test"`
	Millis int64  `json:"millis"`
}

type SidecarTemplateSlowTestList struct {
	exportedList[*SidecarTemplateSlowTest]
}

func NewSidecarTemplateSlowTestList() *SidecarTemplateSlowTestList {
	return &SidecarTemplateSlowTestList{
		exportedList: *newExportedList[*SidecarTemplateSlowTest](),
	}
}

// How long nine in ten runs of the fast tests take. Immutable.
type SidecarTemplateFastTests struct {
	P90Millis    int64                        `json:"p90_millis"`
	BudgetMillis int64                        `json:"budget_millis"`
	WithinBudget bool                         `json:"within_budget"`
	Slowest      *SidecarTemplateSlowTestList `json:"slowest"`
}

// A pull request of the template's, as the host names it, and its checks' state.
// It is text to show: there is no address to open. Immutable.
type SidecarTemplatePull struct {
	Name string `json:"name"`
	Ci   string `json:"ci"`
}

// What the checks page shows. Immutable.
type SidecarTemplateChecks struct {
	// paused and failing first
	Rows *SidecarTemplateCheckRowList `json:"rows"`
	// nil for a template with no fast tests
	Fast *SidecarTemplateFastTests `json:"fast"`
	// the pull request open now, and the one that changes the checks; nil for none
	Open    *SidecarTemplatePull `json:"open"`
	Changes *SidecarTemplatePull `json:"changes"`

	entryId string
}

// A text of any lines that shows as it is, false for any other.
func (self sidecarJsonObject) wholeText(name string) (string, bool) {
	if !self.has(name) {
		return "", true
	}
	text, ok := self.text(name)
	return text, ok && sidecarShownText(text) == text
}

func (self sidecarJsonObject) pull(name string) (*SidecarTemplatePull, bool) {
	if !self.has(name) {
		return nil, true
	}
	object := self.object(name)
	pull := &SidecarTemplatePull{Name: object.plainText("pull"), Ci: object.plainText("ci")}
	return pull, pull.Name != "" && pull.Ci != ""
}

// The checks of programId (sidecar.ProgramTemplateChecks), nil for a page that is
// not one, or that contradicts itself.
func newSidecarTemplateChecks(encoded []byte, programId string) *SidecarTemplateChecks {
	object := newSidecarJsonObject(encoded)
	checks := &SidecarTemplateChecks{Rows: NewSidecarTemplateCheckRowList()}
	pageProgramId, _ := object.id("program_id")
	checks.entryId, _ = object.id("entry_id")
	rows, rowsRead := object.wholeObjects("rows")
	var fastRead, openRead, changesRead bool
	checks.Fast, fastRead = newSidecarTemplateFastTests(object)
	checks.Open, openRead = object.pull("open")
	checks.Changes, changesRead = object.pull("changes")
	if pageProgramId != programId || checks.entryId == "" || !rowsRead || !fastRead || !openRead || !changesRead {
		return nil
	}
	keys := map[string]bool{}
	shown := []*SidecarTemplateCheckRow{}
	for _, one := range rows {
		row := newSidecarTemplateCheckRow(one)
		if row == nil || keys[row.Key] {
			return nil
		}
		keys[row.Key] = true
		for _, finding := range row.Findings.getAll() {
			if keys[finding.Key] {
				return nil
			}
			keys[finding.Key] = true
		}
		shown = append(shown, row)
	}
	order := []string{SidecarTemplateCheckPaused, SidecarTemplateCheckFindings, SidecarTemplateCheckPassing, SidecarTemplateCheckUnavailable}
	slices.SortStableFunc(shown, func(a *SidecarTemplateCheckRow, b *SidecarTemplateCheckRow) int {
		return slices.Index(order, a.State) - slices.Index(order, b.State)
	})
	checks.Rows.addAll(shown...)
	return checks
}

// A row with its record and findings, nil for one whose counts do not agree.
func newSidecarTemplateCheckRow(object sidecarJsonObject) *SidecarTemplateCheckRow {
	health := object.object("health")
	row := &SidecarTemplateCheckRow{
		Key: health.plainText("rule"), Tool: object.plainText("tool"), Language: object.plainText("language"),
		Holds: health.flag("holds"), CanResume: object.flag("can_resume"), Findings: NewSidecarTemplateFindingList(),
	}
	row.State, _ = object.text("state")
	reported, reportedRead := health.count("reported")
	actedOn, actedOnRead := health.count("acted_on")
	notUseful, notUsefulRead := health.count("not_useful")
	fixed, fixedRead := object.count("fixed")
	left, leftRead := object.count("left")
	perFix, perFixRead := object.countOrNone("nano_usd_per_fix")
	millis, millisRead := object.countOrNone("millis_per_fix")
	measured, paused := health.flag("measured"), health.flag("paused")
	prefix := row.Language + "/" + row.Tool
	findings, findingsRead := object.wholeObjects("findings")
	if row.Tool == "" || row.Language == "" || row.Key != prefix && !strings.HasPrefix(row.Key, prefix+"/") ||
		!reportedRead || !actedOnRead || !notUsefulRead || !fixedRead || !leftRead || !findingsRead ||
		50 < reported || measured != (20 <= reported) || reported < actedOn || reported < notUseful ||
		row.Holds && (paused || notUseful != 0) || row.CanResume && !paused || paused != (row.State == SidecarTemplateCheckPaused) ||
		int64(len(findings)) != fixed+left || !perFixRead || !millisRead {
		return nil
	}
	switch row.State {
	case SidecarTemplateCheckPassing, SidecarTemplateCheckUnavailable:
		if len(findings) != 0 {
			return nil
		}
	case SidecarTemplateCheckFindings:
		if len(findings) == 0 {
			return nil
		}
	case SidecarTemplateCheckPaused:
	default:
		return nil
	}
	for _, one := range findings {
		finding := &SidecarTemplateFinding{Rule: one.plainText("rule"), Place: one.plainText("place"), NotUseful: one.flag("not_useful"), CanMark: one.flag("can_mark")}
		finding.Key, _ = one.id("id")
		var messageRead, fixRead bool
		finding.Message, messageRead = one.wholeText("message")
		finding.Fix, fixRead = one.wholeText("fix")
		if finding.Key == "" || finding.Rule == "" || finding.Place == "" || !messageRead || strings.TrimSpace(finding.Message) == "" || !fixRead ||
			finding.CanMark && finding.NotUseful {
			return nil
		}
		row.Findings.Add(finding)
	}
	// a record can reach this device without the run that added to it
	row.HasCounts = row.State == SidecarTemplateCheckPassing || len(findings) != 0
	if row.HasCounts {
		row.FixedCount, row.LeftCount = int(fixed), int(left)
	}
	if row.HasCounts && fixed != 0 {
		row.NanoUsdPerFix, row.MillisPerFix = perFix, millis
	}
	if measured {
		row.ReportedCount, row.ActedOnCount, row.NotUsefulCount = int(reported), int(actedOn), int(notUseful)
	}
	return row
}

func newSidecarTemplateFastTests(object sidecarJsonObject) (*SidecarTemplateFastTests, bool) {
	if !object.has("fast") {
		return nil, true
	}
	object = object.object("fast")
	tests := &SidecarTemplateFastTests{WithinBudget: object.flag("within_budget"), Slowest: NewSidecarTemplateSlowTestList()}
	var p90Read, budgetRead bool
	tests.P90Millis, p90Read = object.count("p90_millis")
	tests.BudgetMillis, budgetRead = object.count("budget_millis")
	slowest, slowestRead := object.wholeObjects("slowest")
	for _, one := range slowest {
		test := &SidecarTemplateSlowTest{Test: one.plainText("test")}
		var millisRead bool
		test.Millis, millisRead = one.count("millis")
		if test.Test == "" || !millisRead {
			return nil, false
		}
		tests.Slowest.Add(test)
	}
	// the core compared finer times than these: equal ones may be either
	agrees := tests.P90Millis == tests.BudgetMillis || tests.WithinBudget == (tests.P90Millis < tests.BudgetMillis)
	return tests, p90Read && budgetRead && slowestRead && tests.Slowest.Len() != 0 && agrees
}

// What an eval found (SidecarTemplateEffect.Verdict).
const (
	SidecarTemplateHelps = "helps"
	SidecarTemplateHurts = "hurts"
	// the runs could not tell it from no rule
	SidecarTemplateNoDifference = "no_difference"
	SidecarTemplateCostsMore    = "costs_more"
	// a skill that too few of its runs opened to say anything of its text
	SidecarTemplateRarelyOpened = "rarely_opened"
)

// How far a library's first skill came (SidecarTemplateReport.TeachStateId).
const (
	SidecarTemplateTeachMeasured = "measured"
	// every run passed without one
	SidecarTemplateTeachNotNeeded = "not_needed"
	// the draft was given up before anything was measured
	SidecarTemplateTeachDropped = "dropped"
)

// What a draft changes (SidecarTemplateDraft.KindId).
const (
	SidecarTemplateDraftAgents     = "agents"
	SidecarTemplateDraftRepository = "repository"
	// only the line that a model decides by whether to open the skill
	SidecarTemplateDraftDescription = "description"
)

// The core's words for them.
var sidecarTemplateDraftKinds = map[string]string{
	"how the agents work":        SidecarTemplateDraftAgents,
	"what this repository needs": SidecarTemplateDraftRepository,
	"its description":            SidecarTemplateDraftDescription,
}

// The core's words for them.
var sidecarTemplateVerdicts = map[string]string{
	"helps":                    SidecarTemplateHelps,
	"hurts":                    SidecarTemplateHurts,
	"no detectable difference": SidecarTemplateNoDifference,
	"costs more for nothing":   SidecarTemplateCostsMore,
	"rarely opened":            SidecarTemplateRarelyOpened,
}

// What a rule changed, in the share of runs that pass. Each is a difference of the
// same tasks with it and without it, never of two totals. Immutable.
type SidecarTemplateEffect struct {
	// a SidecarTemplate* value
	Verdict string `json:"verdict"`
	// -1 to 1, with the interval it is in
	Gain float64 `json:"gain"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
	// in points of a hundred: the gain, and the most it may help or hurt by when
	// nothing was found
	GainPoints int `json:"gain_points"`
	UpToPoints int `json:"up_to_points"`
	// how far apart wordings of one rule came out
	WordingSpread float64 `json:"wording_spread"`
	// the difference that counts as none, and the smallest these runs can find
	Margin        float64 `json:"margin"`
	MinimumPoints int     `json:"minimum_points"`
	// it helps, though most of its runs never opened the skill
	ClearerDescription bool `json:"clearer_description"`
}

// How often runs opened a skill. A run with no record is in no rate. Immutable.
type SidecarTemplateOpenings struct {
	OpenedCount   int `json:"opened_count"`
	KnownCount    int `json:"known_count"`
	NotKnownCount int `json:"not_known_count"`
	// too few of the known runs opened it to judge its text
	Rare bool `json:"rare"`
	// how the runs that opened it did beside the same tasks without it, in points.
	// The model chose those runs, so it decides nothing. False when there is none
	HasGain    bool `json:"has_gain"`
	GainPoints int  `json:"gain_points"`
}

// How runs with one wording did. Immutable.
type SidecarTemplateScore struct {
	// untrusted: the rule's text, "" for runs without one
	Text string `json:"text"`
	// the share of runs that pass, and of tasks whose every run does
	Pass    float64 `json:"pass"`
	PassAll float64 `json:"pass_all"`
	// what a run that passed cost and took, those that failed counted in. False
	// when none passed
	HasPerPass     bool    `json:"has_per_pass"`
	NanoUsdPerPass int64   `json:"nano_usd_per_pass"`
	MinutesPerPass float64 `json:"minutes_per_pass"`
	// nil for a rule file, which is always read, and for runs without the skill
	Openings *SidecarTemplateOpenings `json:"openings"`
}

type SidecarTemplateScoreList struct {
	exportedList[*SidecarTemplateScore]
}

func NewSidecarTemplateScoreList() *SidecarTemplateScoreList {
	return &SidecarTemplateScoreList{
		exportedList: *newExportedList[*SidecarTemplateScore](),
	}
}

// A wording a model drafted from some tasks and that was measured on the others.
// Immutable.
type SidecarTemplateDraft struct {
	// a SidecarTemplateDraft* value, and whether it is for how the agents work
	KindId      string                 `json:"kind_id"`
	ForAgents   bool                   `json:"for_agents"`
	Model       string                 `json:"model"`
	Effect      *SidecarTemplateEffect `json:"effect"`
	Before      *SidecarTemplateScore  `json:"before"`
	After       *SidecarTemplateScore  `json:"after"`
	Lines       *SidecarDiffLineList   `json:"lines"`
	DraftedFrom *StringList            `json:"drafted_from"`
	MeasuredOn  *StringList            `json:"measured_on"`
	// the pull request that proposes it, only for one that helps
	Pull *SidecarTemplatePull `json:"pull"`
}

type SidecarTemplateDraftList struct {
	exportedList[*SidecarTemplateDraft]
}

func NewSidecarTemplateDraftList() *SidecarTemplateDraftList {
	return &SidecarTemplateDraftList{
		exportedList: *newExportedList[*SidecarTemplateDraft](),
	}
}

// What the eval's page shows. Immutable.
type SidecarTemplateReport struct {
	// the rule or skill measured, untrusted, and its digest, "" where none was
	Path   string `json:"path"`
	Sha256 string `json:"sha256"`
	// the skill's name, "" for a rule file, which every run reads
	Skill      string `json:"skill"`
	AlwaysRead bool   `json:"always_read"`

	// The library a first skill was written for, untrusted, "" for a report on what
	// the repository has. Then TeachStateId is a SidecarTemplateTeach* value
	Library      string `json:"library"`
	TeachStateId string `json:"teach_state_id"`
	// the tasks the skill was written from, none of which measured it
	DraftedFrom *StringList `json:"drafted_from"`
	// the skill as a new file, nil where none was measured
	SkillLines *SidecarDiffLineList `json:"skill_lines"`
	// the pull request that adds it, only for one that helps
	Addition *SidecarTemplatePull `json:"addition"`

	// nil where nothing was measured
	Effect *SidecarTemplateEffect `json:"effect"`
	// without the rule first, then with it, then with its other wordings
	Scores *SidecarTemplateScoreList `json:"scores"`

	// how it was measured
	Model string      `json:"model"`
	Cli   string      `json:"cli"`
	Tasks *StringList `json:"tasks"`
	// of each wording for each task, and of all
	RunCount      int64 `json:"run_count"`
	TotalRunCount int64 `json:"total_run_count"`

	// the pull request that removes it, only for one that hurts
	Removal *SidecarTemplatePull      `json:"removal"`
	Drafts  *SidecarTemplateDraftList `json:"drafts"`
	// drafts given up before they were measured: a command in them fails here
	DroppedDraftCount int `json:"dropped_draft_count"`
}

// The effect of an object, whose names are those of a report or of a draft's.
func newSidecarTemplateEffect(object sidecarJsonObject, spreadName string, plan sidecarJsonObject, minimumName string) *SidecarTemplateEffect {
	verdict, _ := object.text("verdict")
	effect := &SidecarTemplateEffect{Verdict: sidecarTemplateVerdicts[verdict]}
	var gainRead, lowRead, highRead, spreadRead, marginRead, minimumRead bool
	effect.Gain, gainRead = object.number("gain")
	effect.Low, lowRead = object.number("low")
	effect.High, highRead = object.number("high")
	effect.WordingSpread, spreadRead = object.number(spreadName)
	effect.Margin, marginRead = plan.number("margin")
	minimum, minimumRead := plan.count(minimumName)
	if !gainRead || !lowRead || !highRead || !spreadRead || !marginRead || !minimumRead || effect.Verdict == "" || effect.High < effect.Low ||
		1 < math.Abs(effect.Gain) || !sidecarShareFits(effect.WordingSpread) || !sidecarShareFits(effect.Margin) || math.MaxInt32 < minimum {
		return nil
	}
	effect.MinimumPoints = int(minimum)
	effect.GainPoints = int(math.Round(100 * effect.Gain))
	// up to: never less than what was found
	effect.UpToPoints = int(math.Ceil(100*max(math.Abs(effect.Low), math.Abs(effect.High)) - 1e-9))
	return effect
}

func sidecarShareFits(share float64) bool {
	return 0 <= share && share <= 1
}

func newSidecarTemplateScore(object sidecarJsonObject, passName string, passAll float64, passAllRead bool) *SidecarTemplateScore {
	score := &SidecarTemplateScore{PassAll: passAll}
	var passRead bool
	score.Pass, passRead = object.number(passName)
	cost, costRead := object.number("nano_usd_per_pass")
	score.MinutesPerPass, _ = object.number("minutes_per_pass")
	if !passRead || !passAllRead || !costRead || !sidecarShareFits(score.Pass) || !sidecarShareFits(score.PassAll) || cost < 0 || 1<<62 <= cost || score.MinutesPerPass < 0 {
		return nil
	}
	if score.HasPerPass = 0 < score.Pass; score.HasPerPass {
		score.NanoUsdPerPass = int64(math.Round(cost))
	} else {
		score.MinutesPerPass = 0
	}
	return score
}

// How often runCount runs opened a skill, nil for counts that can't be. withGain is
// for runs that stand beside runs without the skill.
func newSidecarTemplateOpenings(object sidecarJsonObject, runCount int64, below float64, withGain bool) *SidecarTemplateOpenings {
	opened, openedRead := object.count("opened")
	known, knownRead := object.count("known")
	notKnown, notKnownRead := object.count("not_known")
	gain, gainRead := object.number("gain")
	if !openedRead || !knownRead || !notKnownRead || !gainRead || known < opened || runCount < known || notKnown != runCount-known || math.MaxInt32 < runCount || 1 < math.Abs(gain) {
		return nil
	}
	openings := &SidecarTemplateOpenings{
		OpenedCount: int(opened), KnownCount: int(known), NotKnownCount: int(notKnown),
		Rare: 0 < known && float64(opened) < below*float64(known), HasGain: withGain && 0 < opened,
	}
	if openings.HasGain {
		openings.GainPoints = int(math.Round(100 * gain))
	}
	return openings
}

// Whether a verdict is one that these openings allow: a text most runs never read
// isn't judged by its cost, and only such a text is rarely opened.
func (self *SidecarTemplateEffect) setOpenings(openings *SidecarTemplateOpenings) bool {
	rare := openings != nil && openings.Rare
	self.ClearerDescription = rare && self.Verdict == SidecarTemplateHelps
	return rare || self.Verdict != SidecarTemplateRarelyOpened
}

// The report of programId (sidecar.ProgramTemplateReportView), nil for a page that
// is not one, or that contradicts itself.
func newSidecarTemplateReport(encoded []byte, programId string) *SidecarTemplateReport {
	object := newSidecarJsonObject(encoded)
	pageProgramId, _ := object.id("program_id")
	_, entryRead := object.id("entry_id")
	measured := object.object("report")
	plan := measured.object("preview")
	report := &SidecarTemplateReport{
		Path: plan.plainText("path"), Model: plan.plainText("model"), Cli: plan.plainText("cli_version"),
		Skill: plan.plainText("skill"), Library: plan.plainText("library"),
		Scores: NewSidecarTemplateScoreList(), Drafts: NewSidecarTemplateDraftList(),
	}
	report.AlwaysRead = report.Skill == ""
	below, _ := plan.number("rarely_opened_below")
	teach := object.object("teach")
	dropped, droppedRead := object.countOrNone("dropped_drafts")
	if teach != nil {
		report.TeachStateId, _ = teach.text("state")
	}
	// of a library whose skill wasn't measured there is nothing but the runs without
	isMeasured := teach == nil || report.TeachStateId == SidecarTemplateTeachMeasured
	if isMeasured {
		report.Sha256, _ = plan.text("rule_sha256")
		report.Effect = newSidecarTemplateEffect(measured, "wording_spread", plan, "minimum_points")
		if !sidecarDigestFits(report.Sha256) || report.Effect == nil {
			return nil
		}
	}
	var tasksRead, removalRead bool
	report.Tasks, tasksRead = measured.uniqueNames("tasks")
	report.Removal, removalRead = object.pull("removal")
	report.RunCount, _ = plan.count("runs")
	report.TotalRunCount, _ = plan.count("total_runs")
	taskCount, _ := plan.count("tasks")
	armCount, _ := plan.count("arms")
	arms, armsRead := measured.wholeObjects("arms")
	drafts, draftsRead := object.wholeObjects("drafts")
	if pageProgramId != programId || !entryRead || report.Path == "" || report.Model == "" || report.Cli == "" ||
		plan.has("skill") != (report.Skill != "") || plan.has("library") != (report.Library != "") || report.AlwaysRead && plan.has("rarely_opened_below") || !sidecarShareFits(below) ||
		!tasksRead || taskCount == 0 || taskCount != int64(report.Tasks.Len()) || !armsRead ||
		report.RunCount < 3 || math.MaxInt32 < report.RunCount ||
		!removalRead || report.Removal != nil && (!isMeasured || report.Effect.Verdict != SidecarTemplateHurts) || !draftsRead || !droppedRead || 2 < int64(len(drafts))+dropped {
		return nil
	}
	report.DroppedDraftCount = int(dropped)
	if teach == nil {
		if report.Library != "" || object.has("teach") || armCount != int64(len(arms)) || len(arms) < 3 || 4 < len(arms) || report.TotalRunCount != taskCount*armCount*report.RunCount {
			return nil
		}
	} else if armCount != 2 || !report.setTeach(teach, arms, taskCount) || len(drafts) != 0 || dropped != 0 || report.Removal != nil {
		return nil
	}
	for i, arm := range arms {
		passAll, passAllRead := arm.number("pass_all")
		score := newSidecarTemplateScore(arm.object("metrics"), "success", passAll, passAllRead)
		text, textRead := arm.wholeText("text")
		// the first runs are without a rule
		if score == nil || !textRead || (strings.TrimSpace(text) == "") != (i == 0) {
			return nil
		}
		score.Text = text
		if arm.has("openings") != (i != 0 && report.Skill != "") {
			return nil
		}
		if arm.has("openings") {
			score.Openings = newSidecarTemplateOpenings(arm.object("openings"), taskCount*report.RunCount, below, true)
			if score.Openings == nil {
				return nil
			}
		}
		report.Scores.Add(score)
	}
	if isMeasured && !report.Effect.setOpenings(report.Scores.Get(1).Openings) {
		return nil
	}
	for _, one := range drafts {
		draft := report.newDraft(one)
		if draft == nil || report.Drafts.Len() == 1 && report.Drafts.Get(0).KindId == draft.KindId {
			return nil
		}
		report.Drafts.Add(draft)
	}
	return report
}

// What came of a library's first skill: the tasks it was written from, a quarter of
// all, its file, and the pull request that waits.
func (self *SidecarTemplateReport) setTeach(teach sidecarJsonObject, arms []sidecarJsonObject, taskCount int64) bool {
	changes, changesRead := teach.wholeObjects("changes")
	var fromRead, additionRead bool
	self.DraftedFrom, fromRead = teach.uniqueNames("drafted_from")
	self.Addition, additionRead = teach.pull("addition")
	if self.Library == "" || self.Skill == "" || !changesRead || !fromRead || !additionRead {
		return false
	}
	fromCount := int64(self.DraftedFrom.Len())
	if fromCount != (fromCount+taskCount)/4 || self.TotalRunCount != self.RunCount*(fromCount+2*taskCount) ||
		slices.ContainsFunc(self.DraftedFrom.getAll(), func(name string) bool { return self.Tasks.Contains(name) }) {
		return false
	}
	switch self.TeachStateId {
	case SidecarTemplateTeachMeasured:
		if len(arms) != 2 || len(changes) == 0 || self.Addition != nil && self.Effect.Verdict != SidecarTemplateHelps {
			return false
		}
		text, _ := arms[1].text("text")
		for i, change := range changes {
			action, _ := change.text("action")
			after, _ := change.text("after")
			path := change.plainText("path")
			if action != SidecarTemplateFileNew || change.has("before") || after != text || !sidecarSkillPathFits(path) || i == 0 && path != self.Path {
				return false
			}
		}
		self.SkillLines = newSidecarLineDiff("", text)
		return true
	case SidecarTemplateTeachNotNeeded, SidecarTemplateTeachDropped:
		return len(arms) == 1 && len(changes) == 0 && self.Addition == nil
	}
	return false
}

// The path of a skill's own file.
func sidecarSkillPathFits(path string) bool {
	return sidecarRepositoryPathFits(path) && strings.HasSuffix(path, "/SKILL.md")
}

// The plain names of a field, each once.
func (self sidecarJsonObject) uniqueNames(name string) (*StringList, bool) {
	names, ok := self.plainNames(name)
	if !ok || names.Len() == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	for _, one := range names.getAll() {
		if seen[one] {
			return nil, false
		}
		seen[one] = true
	}
	return names, true
}

// A draft of the rule that was measured, on tasks it was not drafted from.
func (self *SidecarTemplateReport) newDraft(object sidecarJsonObject) *SidecarTemplateDraft {
	comparison := object.object("report")
	split := comparison.object("preview")
	change := object.object("change")
	draft := &SidecarTemplateDraft{
		Model:  object.plainText("model"),
		Effect: newSidecarTemplateEffect(comparison, "wordingSpread", split, "minimumPoints"),
	}
	scope, _ := comparison.text("scope")
	draft.KindId = sidecarTemplateDraftKinds[scope]
	draft.ForAgents = draft.KindId == SidecarTemplateDraftAgents
	below, _ := split.number("rarelyOpenedBelow")
	measuredOn, _ := split.names("measuredOn")
	scoreOf := func(name string) *SidecarTemplateScore {
		scores := object.object(name)
		passAll, passAllRead := scores.number("pass_all")
		score := newSidecarTemplateScore(scores, "pass", passAll, passAllRead)
		if score == nil || measuredOn == nil || scores.has("openings") != (self.Skill != "") {
			return nil
		}
		if self.Skill != "" {
			// none of these runs is without the skill, so there is no gain to give
			score.Openings = newSidecarTemplateOpenings(scores.object("openings"), int64(measuredOn.Len())*self.RunCount, below, false)
			if score.Openings == nil {
				return nil
			}
		}
		return score
	}
	draft.Before = scoreOf("before")
	draft.After = scoreOf("after")
	action, _ := change.text("action")
	before, beforeRead := change.wholeText("before")
	after, afterRead := change.wholeText("after")
	var fromRead, onRead, pullRead bool
	draft.DraftedFrom, fromRead = split.uniqueNames("draftedFrom")
	draft.MeasuredOn, onRead = split.uniqueNames("measuredOn")
	draft.Pull, pullRead = object.pull("pull")
	if draft.Model == "" || draft.Effect == nil || draft.KindId == "" || draft.KindId == SidecarTemplateDraftDescription && self.Skill == "" || draft.Before == nil || draft.After == nil ||
		!sidecarShareFits(below) || !draft.Effect.setOpenings(draft.After.Openings) ||
		change.plainText("path") != self.Path || action != SidecarTemplateFileUpdate || !beforeRead || before != self.Scores.Get(1).Text ||
		!afterRead || strings.TrimSpace(after) == "" || !fromRead || !onRead || !pullRead || draft.Effect.Margin != self.Effect.Margin {
		return nil
	}
	// each task is in one of the two, and there are no others
	parts := append(draft.DraftedFrom.getAll(), draft.MeasuredOn.getAll()...)
	tasks := self.Tasks.getAll()
	slices.Sort(parts)
	slices.Sort(tasks)
	proposed, _ := comparison.text("proposedRule")
	if !slices.Equal(parts, tasks) || draft.Pull != nil && (draft.Effect.Verdict != SidecarTemplateHelps || proposed != after) {
		return nil
	}
	draft.Lines = newSidecarLineDiff(before, after)
	return draft
}
