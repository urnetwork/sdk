//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_template.go -- the templates of the signed release, and the plan for
// one in a repository, read from the core (DESIGN-UI T50, T51).
//
// A plan is taken whole or not at all. One that is not of the template, the
// repository and the choices asked, that would write outside its own places, or
// whose text would show as another, is refused: the person agrees to what is on
// the screen, and the core installs what the plan's digest covers.

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// The one template that has a model that drafts.
const sidecarDraftTemplateKey = "evals"

// A template of the release. Immutable.
type SidecarTemplate struct {
	// its id, for Choose
	Key     string `json:"key"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Summary string `json:"summary"`
	// what it checks, and the tools it installs for that
	Languages *StringList `json:"languages"`
	Installs  *StringList `json:"installs"`
	// when it runs unless another time is chosen
	When *SidecarProgramScheduleForm `json:"when"`
	// the kind of work its model is chosen for
	Task string `json:"task"`
	// it can have a model that drafts beside its agents (SetDraftModel)
	CanDraft bool `json:"can_draft"`
	// it can write a first skill for a library instead (SetTeach)
	CanTeach bool `json:"can_teach"`
	// of its archive, which is signed with this release
	Sha256 string `json:"sha256"`

	trigger sidecarProgramTrigger
}

type SidecarTemplateList struct {
	exportedList[*SidecarTemplate]
}

func NewSidecarTemplateList() *SidecarTemplateList {
	return &SidecarTemplateList{
		exportedList: *newExportedList[*SidecarTemplate](),
	}
}

// What a plan does to a file (SidecarTemplateFile.Action). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarTemplateFileNew = "new"
	// joined into the file that is there
	SidecarTemplateFileMerge = "merge"
	// put beside the file that is there, which it can't be joined into
	SidecarTemplateFileBeside = "beside"
	// the file that is there is used as it is
	SidecarTemplateFileKept = "adopt"
	// of the release: what an update changes in the template itself
	SidecarTemplateFileUpdate   = "update"
	SidecarTemplateFileBaseline = "baseline"
)

// A file of a plan. Its lines are read with OpenFile. Immutable.
type SidecarTemplateFile struct {
	Key string `json:"key"`
	// untrusted
	Path   string `json:"path"`
	Action string `json:"action"`

	before string
	after  string
}

type SidecarTemplateFileList struct {
	exportedList[*SidecarTemplateFile]
}

func NewSidecarTemplateFileList() *SidecarTemplateFileList {
	return &SidecarTemplateFileList{
		exportedList: *newExportedList[*SidecarTemplateFile](),
	}
}

// A check a template runs. Immutable.
type SidecarTemplateCheck struct {
	Tool     string `json:"tool"`
	Version  string `json:"version"`
	Language string `json:"language"`
	Licence  string `json:"licence"`
	// the exact command
	Command string `json:"command"`
	// a new finding of it holds a branch back
	Holds bool `json:"holds"`
	// the longest it may run
	Seconds int64 `json:"seconds"`
	// of the tool's own file, checked before it runs; "" for one with no pin
	Sha256 string `json:"sha256"`
}

type SidecarTemplateCheckList struct {
	exportedList[*SidecarTemplateCheck]
}

func NewSidecarTemplateCheckList() *SidecarTemplateCheckList {
	return &SidecarTemplateCheckList{
		exportedList: *newExportedList[*SidecarTemplateCheck](),
	}
}

// Why a plan can't be installed (SidecarTemplatePlan.Blocked), "" when it can.
const (
	// the program was changed since, so its update is a proposal to read
	SidecarTemplateProposalOnly = "proposal"
	// nothing in the repository is in a language it checks
	SidecarTemplateNoChecks = "no_checks"
	// a tool has no verified file for the enclave (MissingPins)
	SidecarTemplateMissingPins = "missing_pins"
	// there is no agents' enclave: CreateNanoUsd is what one costs
	SidecarTemplateNoRunner = "no_runner"
	SidecarTemplateNoModel  = "no_model"
	// too few tasks use the library to measure a skill for it
	SidecarTemplateTeachTooFew = "too_few_tasks"
	// nothing in the repository uses it, or there is a skill for it already
	SidecarTemplateTeachNotUsed  = "library_not_used"
	SidecarTemplateTeachHasSkill = "has_skill"
	// the core does not say
	SidecarTemplateUnavailable = "unavailable"
)

// What teaching a library would do. Nothing in it is a promise that the skill will
// help. Immutable.
type SidecarTemplateTeachPlan struct {
	// untrusted, and where a pull request would put its skill
	Library    string      `json:"library"`
	SkillPaths *StringList `json:"skill_paths"`
	// the tasks: of merged pull requests that use it, and the person's own
	MinedCount int `json:"mined_count"`
	OwnCount   int `json:"own_count"`
	// how they are divided, and how many it takes to measure on
	DraftedFromCount int `json:"drafted_from_count"`
	MeasuredOnCount  int `json:"measured_on_count"`
	NeededCount      int `json:"needed_count"`
	// of all, and what they may cost with the skill's writing, 0 when it is blocked
	RunCount    int   `json:"run_count"`
	CostNanoUsd int64 `json:"cost_nano_usd"`
	// the run's budget where the cost is over it: it asks once before it goes past.
	// 0 when it won't ask
	AsksOverNanoUsd int64 `json:"asks_over_nano_usd"`
	// the folder of the repository for tasks of the person's own
	OwnTasksPath string `json:"own_tasks_path"`
	// the files in that folder that aren't a task, so none of them is in OwnCount: untrusted, as shown text. A task is a
	// YAML file with a task and a check
	UnreadTasks *StringList `json:"unread_tasks"`
}

// What installing, updating or changing a template would do. Immutable.
type SidecarTemplatePlan struct {
	Template *SidecarTemplate `json:"template"`
	// untrusted, and the commit it was read at. One of the person's own has its name in
	// RepositoryName, and then Repository is ""
	Repository     string `json:"repository"`
	RepositoryName string `json:"repository_name"`
	Base           string `json:"base"`
	// the version installed now, "" for a new one
	Previous string `json:"previous"`
	// a SidecarTemplate* value: why it can't be installed, "" when it can
	Blocked string `json:"blocked"`

	Languages   *StringList `json:"languages"`
	Unsupported *StringList `json:"unsupported"`
	MissingPins *StringList `json:"missing_pins"`

	Checks *SidecarTemplateCheckList `json:"checks"`
	// what is written, those that change a file that is there first
	Files *SidecarTemplateFileList `json:"files"`
	// what an update changes in the template itself
	Changes *SidecarTemplateFileList `json:"changes"`
	// where the findings there are now are kept, so that only new ones count
	Baseline string `json:"baseline"`
	// the instructions of its agent, whole, and how many of its characters can't
	// be seen
	Instructions string `json:"instructions"`
	HiddenCount  int    `json:"hidden_count"`
	// it pushes only branches under this
	Prefix string `json:"prefix"`

	When *SidecarProgramScheduleForm `json:"when"`
	// the device or enclave it runs on, untrusted; "" for none
	RunnerName string `json:"runner_name"`
	// what creating an enclave costs, 0 when there is one or no price is known
	CreateNanoUsd int64  `json:"create_nano_usd"`
	Model         string `json:"model"`
	// the repository is hosted: its changes arrive as a pull request, and its
	// checks can run on the host
	Hosted  bool `json:"hosted"`
	Actions bool `json:"actions"`

	Agents *SidecarProgramReviewAgentList `json:"agents"`
	// the model that drafts beside the agents, "" for no drafts, and its most a
	// run on top of theirs, inside the run's budget
	DraftModel   string `json:"draft_model"`
	DraftLabel   string `json:"draft_label"`
	DraftNanoUsd int64  `json:"draft_nano_usd"`
	// nil when it measures what the repository has. DraftModel writes the skill
	Teach *SidecarTemplateTeachPlan `json:"teach"`

	RunBudgetNanoUsd   int64 `json:"run_budget_nano_usd"`
	MonthBudgetNanoUsd int64 `json:"month_budget_nano_usd"`
	// what the approval covers
	Sha256 string `json:"sha256"`

	trigger    string
	zone       string
	scheduleId string
}

// What came of an install, an update or a change. Immutable.
type SidecarTemplateReceipt struct {
	ProgramId string `json:"program_id"`
	// the branch it pushed, "" for none. Draft: a pull request in draft is open
	// for it; Parked: it waits to be read, since the program or a file changed
	Branch string `json:"branch"`
	Draft  bool   `json:"draft"`
	Parked bool   `json:"parked"`
	// what its checks found at the start, kept in the baseline
	FindingCount int64 `json:"finding_count"`
	// it waits for an approval on another device
	Waits bool `json:"waits"`
}

// An offer of a program's page: an update of its template, or its drafts.
type sidecarTemplateOffer struct {
	programId   string
	programName string
	// the version of the program the offer is of
	entryId    string
	templateId string
	repository string
	// the release's version, and the one installed
	version   string
	installed string
	proposal  bool
	// of its drafts now, "" for none, and the library it teaches
	draftModel string
	library    string
}

// A text that can be shown as it is on one line, and goes back to the core as it
// was: "" for any other.
func sidecarPlainText(text string) string {
	if text == "" || strings.TrimSpace(text) != text || sidecarShownText(text) != text || strings.ContainsAny(text, "\n\t") {
		return ""
	}
	return text
}

func (self sidecarJsonObject) plainText(name string) string {
	text, _ := self.text(name)
	return sidecarPlainText(text)
}

// The plain names of a field, false when one is not.
func (self sidecarJsonObject) plainNames(name string) (*StringList, bool) {
	names, ok := self.names(name)
	return names, ok && !slices.ContainsFunc(names.getAll(), func(name string) bool { return sidecarPlainText(name) == "" })
}

// A model's name, with no space, and none of the words for a choice.
func sidecarModelNameFits(model string) bool {
	return sidecarPlainText(model) != "" && !strings.ContainsAny(model, " ") && model != SidecarReviewerAuto && model != SidecarReviewerNone
}

// A path inside a repository, or the name of one: no way out of it, and none
// into .git.
func sidecarRepositoryPathFits(path string) bool {
	return sidecarPlainText(path) != "" && !strings.ContainsAny(path, ":\\") && !slices.ContainsFunc(strings.Split(path, "/"), func(part string) bool {
		return part == "" || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") || strings.EqualFold(part, ".git")
	})
}

// A digest that is one: 64 lowercase hexadecimal digits, not all zero.
func sidecarDigestFits(text string) bool {
	return sidecarSha256Fits(text) && strings.Trim(text, "0") != ""
}

// The parts of a version in dotted decimals, nil for any other.
func sidecarVersionParts(version string) []string {
	parts := strings.Split(version, ".")
	if slices.ContainsFunc(parts, func(part string) bool {
		return part == "" || strings.Trim(part, "0123456789") != "" || 1 < len(part) && part[0] == '0'
	}) {
		return nil
	}
	return parts
}

// Whether a version is newer than the one installed, however long its numbers
// are.
func sidecarVersionNewer(version string, installed string) bool {
	next, current := sidecarVersionParts(version), sidecarVersionParts(installed)
	if next == nil || current == nil {
		return false
	}
	for i := range max(len(next), len(current)) {
		a, b := "0", "0"
		if i < len(next) {
			a = next[i]
		}
		if i < len(current) {
			b = current[i]
		}
		if len(a) != len(b) {
			return len(b) < len(a)
		}
		if a != b {
			return b < a
		}
	}
	return false
}

// The release's templates (sidecar.ProgramTemplates) in its order, false for a
// list that is not whole.
func newSidecarTemplates(encoded []byte) (*SidecarTemplateList, bool) {
	objects, ok := sidecarJsonObject{"templates": encoded}.wholeObjects("templates")
	if !ok {
		return nil, false
	}
	list := NewSidecarTemplateList()
	keys := map[string]bool{}
	for _, object := range objects {
		template := &SidecarTemplate{
			Key: object.plainText("id"), Name: object.plainText("name"), Version: object.plainText("version"),
			Summary: object.plainText("summary"), Task: object.plainText("task"),
		}
		template.Sha256, _ = object.text("sha256")
		var languagesRead, installsRead, triggerRead bool
		template.Languages, languagesRead = object.plainNames("languages")
		template.Installs, installsRead = object.plainNames("installs")
		template.trigger, triggerRead = parseSidecarProgramTrigger(object.plainText("trigger"))
		if !sidecarRepositoryPathFits(template.Key) || strings.Contains(template.Key, "/") || keys[template.Key] || template.Name == "" ||
			sidecarVersionParts(template.Version) == nil || template.Summary == "" || template.Task == "" || !sidecarDigestFits(template.Sha256) ||
			!languagesRead || !installsRead || !triggerRead || template.Languages.Len() == 0 || template.Installs.Len() == 0 {
			return nil, false
		}
		template.When = template.trigger.shown("")
		// a core whose drafts don't run yet doesn't say so of any template
		template.CanDraft = template.Key == sidecarDraftTemplateKey && object.flag("drafts")
		template.CanTeach = template.CanDraft
		keys[template.Key] = true
		list.Add(template)
	}
	return list, true
}

// The controls of a time that is shown and not changed.
func (self sidecarProgramTrigger) shown(zone string) *SidecarProgramScheduleForm {
	form := (&sidecarProgramScheduleDraft{trigger: self}).form()
	form.TimeZone = zone
	form.Problems = NewStringList()
	return form
}

// The update a program's page offers, or the change of its drafts, nil for none
// it may (sidecar.ProgramPage).
func newSidecarTemplateOffer(page sidecarJsonObject, programId string, isDrafts bool) *sidecarTemplateOffer {
	program := page.object("program")
	actions, _ := page.names("actions")
	pageProgramId, _ := program.id("id")
	kind, _ := program.text("kind")
	origin := program.plainText("template_origin")
	if pageProgramId != programId || kind != "template" || origin == "" || actions == nil || !actions.Contains("favorite") {
		return nil
	}
	own := program.flag("trusted") && !program.has("source")
	offer := &sidecarTemplateOffer{programId: programId, programName: program.shownText("name")}
	object := page.object("template_update")
	if isDrafts {
		object = page.object("template_drafts")
	}
	offer.entryId, _ = object.id("entry_id")
	offer.version = object.plainText("version")
	offer.repository = object.plainText("repository")
	offer.library, _ = object.text("library")
	offer.draftModel, _ = object.text("draft_model")
	if offer.entryId == "" || !sidecarRepositoryPathFits(offer.repository) || object.has("draft_model") && !sidecarModelNameFits(offer.draftModel) ||
		object.has("library") && (!sidecarLibraryFits(offer.library) || offer.draftModel == "") {
		return nil
	}
	if isDrafts {
		draftProgramId, _ := object.id("program_id")
		offer.templateId = sidecarDraftTemplateKey
		offer.installed = offer.version
		if !own || program.flag("schedule_paused") || !actions.Contains("schedule") || draftProgramId != programId ||
			sidecarVersionParts(offer.version) == nil || !strings.HasSuffix(origin, " "+offer.version+", unchanged") {
			return nil
		}
		return offer
	}
	offer.templateId = object.plainText("template")
	offer.installed = object.plainText("installed_version")
	offer.proposal = object.flag("proposal")
	if !sidecarRepositoryPathFits(offer.templateId) || strings.Contains(offer.templateId, "/") || !object.has("proposal") ||
		!strings.HasSuffix(origin, " "+offer.installed) || !sidecarVersionNewer(offer.version, offer.installed) ||
		!offer.proposal && (!own || strings.HasPrefix(origin, "changed from ")) {
		return nil
	}
	return offer
}

// The plan for a request (sidecar.ProgramTemplatePreview), as an update or a
// change of offer; nil for a new install.
func newSidecarTemplatePlan(encoded []byte, template *SidecarTemplate, request sidecarJsonObject, offer *sidecarTemplateOffer) (*sidecarHeldReview[SidecarTemplatePlan], error) {
	object := newSidecarJsonObject(encoded)
	isDrafts := request.flag("draft_change")
	held := &sidecarHeldReview[SidecarTemplatePlan]{}
	plan := &SidecarTemplatePlan{
		Template: template, Repository: object.plainText("repository"), Base: object.plainText("base"), Previous: object.plainText("previous"),
		Checks: NewSidecarTemplateCheckList(), Files: NewSidecarTemplateFileList(), Changes: NewSidecarTemplateFileList(), Agents: NewSidecarProgramReviewAgentList(),
		Model: object.plainText("model"), RunnerName: object.plainText("runner"), Hosted: object.flag("hosted"), Actions: object.flag("actions"),
		zone: object.plainText("zone"), trigger: object.plainText("trigger"),
	}
	held.shown = plan
	held.token, _ = object.text("preview_sha256")
	plan.Sha256 = held.token
	plan.Prefix, _ = object.text("prefix")
	plan.Baseline, _ = object.text("baseline")
	trigger, triggerRead := parseSidecarProgramTrigger(plan.trigger)
	plan.When = trigger.shown(plan.zone)
	var runRead, monthRead, createRead bool
	plan.RunBudgetNanoUsd, runRead = object.count("run_nano_usd")
	plan.MonthBudgetNanoUsd, monthRead = object.count("month_nano_usd")
	plan.CreateNanoUsd, createRead = object.countOrNone("create_price_nano_usd")

	// the template of the release, and what was asked for
	previousEntryId, _ := object.id("previous_entry_id")
	askedEntryId, _ := request.text("entry_id")
	if !sidecarDigestFits(held.token) || !object.same(request, "template") ||
		object.plainText("name") != template.Name || object.plainText("version") != template.Version || object.plainText("sha256") != template.Sha256 ||
		object.plainText("task") != template.Task || object.flag("draft_change") != isDrafts || previousEntryId != askedEntryId ||
		object.flag("proposal") != (offer != nil && offer.proposal) || !runRead || !monthRead || plan.RunBudgetNanoUsd == 0 || plan.MonthBudgetNanoUsd < plan.RunBudgetNanoUsd ||
		plan.Base == "" || !triggerRead || plan.zone == "" || request.has("trigger") && !object.same(request, "trigger") || request.has("zone") && !object.same(request, "zone") ||
		!createRead || plan.Actions && !plan.Hosted {
		return nil, errSidecarReview
	}
	if offer != nil && (plan.Repository != offer.repository || template.Version != offer.version) || !sidecarRepositoryPathFits(plan.Repository) {
		return nil, errSidecarReview
	}
	teachReason, teachRead := plan.setTeach(object, request, offer)
	if !teachRead || !plan.setDrafts(object, request, held.ask) || !plan.setAgents(object, request, offer != nil, held.ask) {
		return nil, errSidecarReview
	}
	runnerId, _ := object.id("runner_id")
	if teachReason != "" && object.flag("can_install") {
		// A program that is there goes on: with a skill of the library's in the
		// repository it measures that one
		if offer == nil {
			return nil, errSidecarReview
		}
		plan.Teach = nil
	}
	if isDrafts {
		return held, plan.checkDrafts(object, offer, runnerId)
	}
	if plan.Prefix != "ur/"+template.Key+"/" || offer == nil && (plan.Previous != "" || !object.same(request, "repository")) ||
		offer != nil && plan.Previous != offer.installed || object.has("program_id") || object.has("schedule_id") || !plan.setWork(object, offer != nil) {
		return nil, errSidecarReview
	}
	switch {
	case object.flag("can_install"):
		if object.flag("proposal") || plan.MissingPins.Len() != 0 || runnerId == "" || plan.RunnerName == "" || plan.Model == "" || plan.Checks.Len() == 0 ||
			!plan.writesManifest() {
			return nil, errSidecarReview
		}
	case object.flag("proposal"):
		plan.Blocked = SidecarTemplateProposalOnly
	case teachReason != "":
		plan.Blocked = teachReason
	case plan.Checks.Len() == 0:
		plan.Blocked = SidecarTemplateNoChecks
	case plan.MissingPins.Len() != 0:
		plan.Blocked = SidecarTemplateMissingPins
	case runnerId == "" || plan.RunnerName == "":
		plan.Blocked = SidecarTemplateNoRunner
	case plan.Model == "":
		plan.Blocked = SidecarTemplateNoModel
	default:
		plan.Blocked = SidecarTemplateUnavailable
	}
	return held, nil
}

// A library as a person names it, on one line.
func sidecarLibraryFits(library string) bool {
	return sidecarPlainText(library) != "" && utf8.RuneCountInString(library) <= 200
}

// What teaching the library that was asked for would do, or the one the program
// teaches, and why it can't, "" where it can. False for figures that don't agree.
func (self *SidecarTemplatePlan) setTeach(object sidecarJsonObject, request sidecarJsonObject, offer *sidecarTemplateOffer) (reason string, ok bool) {
	library, _ := request.text("library")
	if offer != nil {
		library = offer.library
	}
	object = object.object("teach")
	if object == nil {
		return "", library == ""
	}
	teach := &SidecarTemplateTeachPlan{Library: object.plainText("library"), OwnTasksPath: object.plainText("tasks_path")}
	reason, _ = object.text("reason")
	counts := map[string]int64{}
	for _, name := range []string{"mined", "own", "drafted_from", "measured_on", "needed", "runs"} {
		count, read := object.count(name)
		if !read || math.MaxInt32 < count {
			return "", false
		}
		counts[name] = count
	}
	var pathsRead, costRead, asksRead bool
	teach.SkillPaths, pathsRead = object.uniqueNames("paths")
	teach.CostNanoUsd, costRead = object.count("nano_usd")
	teach.AsksOverNanoUsd, asksRead = object.countOrNone("asks_over_nano_usd")
	all := counts["mined"] + counts["own"]
	if library == "" || teach.Library != library || !self.Template.CanTeach || !sidecarRepositoryPathFits(teach.OwnTasksPath) || !pathsRead || !costRead || !asksRead ||
		slices.ContainsFunc(teach.SkillPaths.getAll(), func(path string) bool { return !sidecarSkillPathFits(path) }) ||
		counts["drafted_from"] != all/4 || counts["measured_on"] != all-all/4 || counts["needed"] == 0 {
		return "", false
	}
	var unread []string
	if object.has("unread_tasks") && json.Unmarshal(object["unread_tasks"], &unread) != nil {
		return "", false
	}
	teach.UnreadTasks = NewStringList()
	for _, name := range unread {
		// a name that can't be shown as it is still counts for a file that is missing
		teach.UnreadTasks.Add(strings.Join(strings.Fields(sidecarShownText(name)), " "))
	}
	teach.MinedCount, teach.OwnCount = int(counts["mined"]), int(counts["own"])
	teach.DraftedFromCount, teach.MeasuredOnCount, teach.NeededCount = int(counts["drafted_from"]), int(counts["measured_on"]), int(counts["needed"])
	teach.RunCount = int(counts["runs"])
	arms := counts["drafted_from"] + 2*counts["measured_on"]
	switch reason {
	case "":
		if counts["measured_on"] < counts["needed"] || counts["runs"] == 0 || counts["runs"]%arms != 0 || teach.CostNanoUsd == 0 ||
			teach.AsksOverNanoUsd != 0 && teach.AsksOverNanoUsd != self.RunBudgetNanoUsd || (teach.AsksOverNanoUsd != 0) != (self.RunBudgetNanoUsd < teach.CostNanoUsd) {
			return "", false
		}
	case SidecarTemplateTeachTooFew, SidecarTemplateTeachNotUsed, SidecarTemplateTeachHasSkill:
		if counts["runs"] != 0 || teach.CostNanoUsd != 0 || teach.AsksOverNanoUsd != 0 || reason == SidecarTemplateTeachTooFew && counts["needed"] <= counts["measured_on"] {
			return "", false
		}
	default:
		return "", false
	}
	self.Teach = teach
	return reason, true
}

// The model that drafts, as it was chosen: its own recipient and its own price.
func (self *SidecarTemplatePlan) setDrafts(object sidecarJsonObject, request sidecarJsonObject, ask func(kind string, agent string, disclosureId string, version int64)) bool {
	asked, _ := request.text("draft_model")
	drafts := object.object("drafts")
	if drafts == nil {
		return asked == "" && !object.has("drafts")
	}
	self.DraftModel = drafts.plainText("model")
	self.DraftLabel, _ = drafts.text("label")
	var costRead bool
	self.DraftNanoUsd, costRead = drafts.count("extra_nano_usd")
	id, version, ok := drafts.disclosure(self.DraftLabel)
	if !ok || !costRead || self.DraftModel == "" || self.DraftModel != asked || !self.Template.CanDraft || !sidecarLabelKnown(self.DraftLabel) ||
		self.RunBudgetNanoUsd < self.DraftNanoUsd {
		return false
	}
	if id != "" {
		ask(SidecarReviewAskDrafts, "", id, version)
	}
	return true
}

// The agents with who reviews their work, as it was chosen. What is held for the
// checks of them all, and for the drafts, stays inside each budget.
func (self *SidecarTemplatePlan) setAgents(object sidecarJsonObject, request sidecarJsonObject, isChange bool, ask func(kind string, agent string, disclosureId string, version int64)) bool {
	reviewers := object.object("reviewers")
	if len(reviewers) == 0 {
		return object.flag("proposal") && !object.flag("can_install")
	}
	chosen, _ := request.text("reviewer_model")
	if chosen == "" && !isChange {
		chosen = SidecarReviewerAuto
	}
	room := min(self.RunBudgetNanoUsd, self.MonthBudgetNanoUsd) - self.DraftNanoUsd
	for _, name := range slices.Sorted(maps.Keys(reviewers)) {
		agent := &SidecarProgramReviewAgent{Name: name, Model: self.Model}
		if sidecarPlainText(name) == "" || !agent.setReviewer(reviewers.object(name), ask) || room < agent.HoldNanoUsd ||
			chosen != "" && chosen != agent.reviewerChoice() {
			return false
		}
		room -= agent.HoldNanoUsd
		self.Agents.Add(agent)
	}
	return true
}

// The choice as it is asked for: auto, none, or the model named.
func (self *SidecarProgramReviewAgent) reviewerChoice() string {
	if self.Reviewer == SidecarReviewerNamed {
		return self.ReviewerModel
	}
	return self.Reviewer
}

// Whether a change of the drafts changes nothing else.
func (self *SidecarTemplatePlan) checkDrafts(object sidecarJsonObject, offer *sidecarTemplateOffer, runnerId string) error {
	programId, _ := object.id("program_id")
	_, scheduleEntryRead := object.id("schedule_entry_id")
	priorAction, _ := object.text("prior_action")
	self.scheduleId, _ = object.id("schedule_id")
	for _, name := range []string{"files", "changes", "checks", "lockfiles", "tool_pins", "missing_pins", "languages", "unsupported"} {
		if value := string(object[name]); value != "" && value != "null" && value != "[]" && value != "{}" {
			return errSidecarReview
		}
	}
	instructions, _ := object.text("instructions")
	if offer == nil || programId != offer.programId || self.scheduleId == "" || !scheduleEntryRead || !sidecarDigestFits(priorAction) ||
		self.Prefix != "" || self.Baseline != "" || instructions != "" || self.Previous != "" || self.CreateNanoUsd != 0 || self.Hosted || self.Actions ||
		runnerId == "" || self.RunnerName == "" || self.Model == "" {
		return errSidecarReview
	}
	self.Languages, self.Unsupported, self.MissingPins = NewStringList(), NewStringList(), NewStringList()
	if !object.flag("can_install") {
		self.Blocked = SidecarTemplateUnavailable
	}
	return nil
}

// The checks, the files and the instructions.
func (self *SidecarTemplatePlan) setWork(object sidecarJsonObject, isUpdate bool) bool {
	var languagesRead, unsupportedRead, missingRead bool
	self.Languages, languagesRead = object.plainNames("languages")
	self.Unsupported, unsupportedRead = object.plainNames("unsupported")
	self.MissingPins, missingRead = object.plainNames("missing_pins")
	instructions, _ := object.text("instructions")
	self.Instructions = sidecarShownText(instructions)
	self.HiddenCount = sidecarHiddenCount(instructions)
	if !languagesRead || !unsupportedRead || !missingRead || strings.TrimSpace(self.Instructions) == "" || self.Baseline != self.root()+"baseline.json" {
		return false
	}
	for name := range object.object("lockfiles") {
		pin, _ := object.object("lockfiles").text(name)
		if name != "go.sum" && name != "package-lock.json" || !sidecarDigestFits(pin) {
			return false
		}
	}
	return self.setChecks(object) && self.setFiles(object, isUpdate)
}

// Where a template keeps its own files.
func (self *SidecarTemplatePlan) root() string {
	return ".ur/" + self.Template.Key + "/"
}

// The checks the release has for these languages. Each tool has its pin, or is
// said to have none.
func (self *SidecarTemplatePlan) setChecks(object sidecarJsonObject) bool {
	checks, ok := object.wholeObjects("checks")
	if !ok {
		return false
	}
	pins := object.object("tool_pins")
	needed := map[string]bool{}
	for _, one := range checks {
		check := &SidecarTemplateCheck{
			Tool: one.plainText("tool"), Version: one.plainText("version"), Language: one.plainText("language"), Licence: one.plainText("licence"),
			Holds: one.flag("holds"),
		}
		command, commandRead := one.plainNames("command")
		config, configRead := one.names("config")
		check.Seconds, _ = one.count("seconds")
		pin := check.Tool + "@" + check.Version
		check.Sha256, _ = pins.text(pin)
		needed[pin] = true
		if check.Tool == "" || check.Version == "" || check.Language == "" || check.Licence == "" || one.plainText("reader") == "" || check.Seconds == 0 ||
			!commandRead || command.Len() == 0 || !configRead || slices.ContainsFunc(config.getAll(), func(path string) bool { return !sidecarRepositoryPathFits(path) }) ||
			!self.Template.Installs.Contains(check.Tool) || !self.Template.Languages.Contains(check.Language) ||
			sidecarDigestFits(check.Sha256) == self.MissingPins.Contains(pin) {
			return false
		}
		check.Command = strings.Join(command.getAll(), " ")
		self.Checks.Add(check)
	}
	for _, name := range append(slices.Collect(maps.Keys(pins)), self.MissingPins.getAll()...) {
		if !needed[name] {
			return false
		}
	}
	return true
}

// The files the plan writes or keeps, and what an update changes in the template.
func (self *SidecarTemplatePlan) setFiles(object sidecarJsonObject, isUpdate bool) bool {
	read := func(name string, fits func(file *SidecarTemplateFile) bool) ([]*SidecarTemplateFile, bool) {
		objects, ok := object.wholeObjects(name)
		files := []*SidecarTemplateFile{}
		paths := map[string]bool{}
		for _, one := range objects {
			file := &SidecarTemplateFile{Path: one.plainText("path")}
			file.Key = name + " " + file.Path
			file.Action, _ = one.text("action")
			var afterRead bool
			file.before, _ = one.text("before")
			file.after, afterRead = one.text("after")
			// two names that one disk could hold as one file
			folded := strings.ToLower(file.Path)
			// a text that shows as another can't be agreed to
			if !afterRead || one.has("before") && !one.isText("before") || !sidecarRepositoryPathFits(file.Path) || paths[folded] || !fits(file) ||
				!sidecarFileTextFits(file.before) || !sidecarFileTextFits(file.after) {
				return nil, false
			}
			paths[folded] = true
			files = append(files, file)
		}
		return files, ok
	}
	files, filesRead := read("files", func(file *SidecarTemplateFile) bool {
		switch file.Action {
		case SidecarTemplateFileKept:
			return file.Path != self.Baseline && file.before == file.after
		case SidecarTemplateFileNew, SidecarTemplateFileMerge, SidecarTemplateFileBeside:
			return file.Path != self.Baseline
		}
		return false
	})
	changes, changesRead := read("changes", func(file *SidecarTemplateFile) bool {
		return isUpdate && (file.Action == SidecarTemplateFileUpdate ||
			file.Action == SidecarTemplateFileBaseline && file.Path == self.Baseline && sidecarDigestFits(file.before))
	})
	if !filesRead || !changesRead {
		return false
	}
	order := []string{SidecarTemplateFileMerge, SidecarTemplateFileBeside, SidecarTemplateFileNew, SidecarTemplateFileKept}
	slices.SortStableFunc(files, func(a *SidecarTemplateFile, b *SidecarTemplateFile) int {
		return slices.Index(order, a.Action) - slices.Index(order, b.Action)
	})
	self.Files.addAll(files...)
	self.Changes.addAll(changes...)
	return true
}

func (self sidecarJsonObject) isText(name string) bool {
	_, ok := self.text(name)
	return ok
}

// Whether a file's text shows as it is, whichever its line ends are.
func sidecarFileTextFits(text string) bool {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return sidecarShownText(text) == text
}

// Whether the plan writes the template's own manifest, or puts it beside another.
func (self *SidecarTemplatePlan) writesManifest() bool {
	manifest := self.root() + "manifest.json"
	return slices.ContainsFunc(self.Files.getAll(), func(file *SidecarTemplateFile) bool {
		return file.Path == manifest || file.Action == SidecarTemplateFileBeside && file.Path == self.root()+"proposals/"+manifest
	})
}

// What came of it (sidecar.ProgramTemplateResult), and the approval it waits for,
// "" for none.
func (self *SidecarTemplatePlan) receipt(encoded []byte, offer *sidecarTemplateOffer) (*SidecarTemplateReceipt, string, error) {
	object := newSidecarJsonObject(encoded)
	receipt := &SidecarTemplateReceipt{Draft: object.flag("draft"), Parked: object.flag("parked")}
	receipt.ProgramId, _ = object.id("program")
	receipt.Branch, _ = object.text("branch")
	var findingsRead bool
	receipt.FindingCount, findingsRead = object.count("findings")
	scheduleId, _ := object.id("schedule")
	pendingId, _ := object.id("pending")
	receipt.Waits = pendingId != ""
	isDrafts := self.scheduleId != ""
	wrote := receipt.Branch != "" || receipt.Draft || receipt.Parked || receipt.FindingCount != 0
	if receipt.ProgramId == "" || scheduleId == "" || !findingsRead || !object.has("draft") || !object.has("parked") || object.has("pending") != receipt.Waits ||
		offer != nil && receipt.ProgramId != offer.programId || object.flag("draft_change") != isDrafts || isDrafts && scheduleId != self.scheduleId ||
		(isDrafts || receipt.Waits) && wrote {
		return nil, "", errSidecarReview
	}
	if !isDrafts && !receipt.Waits {
		branch := self.Prefix + "install"
		if offer != nil {
			branch = self.Prefix + "update"
		}
		if receipt.Branch != branch || self.Hosted && offer != nil && !receipt.Parked || receipt.Draft != (self.Hosted && !receipt.Parked) {
			return nil, "", errSidecarReview
		}
	}
	return receipt, pendingId, nil
}
