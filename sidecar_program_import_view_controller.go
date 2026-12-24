//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_import_view_controller.go -- a program from a file
// (DESIGN-UI T17). Opening reads the file through every check of the core's
// reader and writes nothing. What arrives is untrusted: no trust, no schedule and
// no history comes with it, and the sheet is refused if the core says otherwise.
// A file that is a skill or a pack is another review (T56): its digest is given,
// and nothing here can add it.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// What an agent of the file needs before it can run
// (SidecarProgramImportAgent.Check), "" for nothing. Keep these untyped so
// gomobile exports them on every app platform.
const (
	// this network does not allow its model: another is chosen here
	SidecarImportModelRefused = "model_refused"
	// a disclosure is accepted before its first run
	SidecarImportNeedsDisclosure = "disclosure_required"
	// a tool of it is not allowed
	SidecarImportToolRefused = "tool_refused"
)

// Where a file to import is read, and the act on it. Each method runs off the
// view's goroutine.
type sidecarProgramImportSource interface {
	sidecarViewMember
	review(ctx context.Context, path string) ([]byte, error)
	act(ctx context.Context, token string, choices []byte) ([]byte, error)
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
	// the view closed
	close()
}

type SidecarProgramImportListener interface {
	ProgramImportChanged()
}

// The most an agent may spend, 0 for no limit of that kind. Immutable.
type SidecarProgramBudget struct {
	RunNanoUsd   int64 `json:"run_nano_usd"`
	DayNanoUsd   int64 `json:"day_nano_usd"`
	MonthNanoUsd int64 `json:"month_nano_usd"`
}

// An agent of the file, all of it untrusted. Immutable.
type SidecarProgramImportAgent struct {
	Name  string `json:"name"`
	Role  string `json:"role"`
	Model string `json:"model"`
	// a model is chosen for it before it can be added: the file's is refused, or
	// would run on a personal plan
	NeedsModel  bool   `json:"needs_model"`
	NeedsPlan   bool   `json:"needs_plan"`
	ChosenModel string `json:"chosen_model"`

	// a SidecarImport* value, and what the core says of it
	Check     string `json:"check"`
	CheckText string `json:"check_text"`
	// the disclosure of SidecarImportNeedsDisclosure, "" for any other
	DisclosureId string `json:"disclosure_id"`

	// what it may use here, whether that is its profile's own set, and what the
	// file named that it does not get
	Profile      string      `json:"profile"`
	FileProfile  string      `json:"file_profile"`
	Tools        *StringList `json:"tools"`
	ProfileTools bool        `json:"profile_tools"`
	DroppedTools *StringList `json:"dropped_tools"`

	// what the file gives it and what it gets here, nil for none; lowered to this
	// network's own limits
	FileBudget    *SidecarProgramBudget `json:"file_budget"`
	Budget        *SidecarProgramBudget `json:"budget"`
	BudgetLowered bool                  `json:"budget_lowered"`
}

type SidecarProgramImportAgentList struct {
	exportedList[*SidecarProgramImportAgent]
}

func NewSidecarProgramImportAgentList() *SidecarProgramImportAgentList {
	return &SidecarProgramImportAgentList{
		exportedList: *newExportedList[*SidecarProgramImportAgent](),
	}
}

// What the file holds. Immutable.
type SidecarProgramImport struct {
	// untrusted
	Name           string `json:"name"`
	Description    string `json:"description"`
	TemplateOrigin string `json:"template_origin"`
	// the file's own digest, which the program keeps as its source
	Sha256 string `json:"sha256"`

	// those that need a model first, then the file's order
	Agents *SidecarProgramImportAgentList `json:"agents"`
	// the models to choose from
	Models *StringList `json:"models"`

	// the file names a schedule, untrusted: it arrives off
	HasSchedule bool   `json:"has_schedule"`
	Trigger     string `json:"trigger"`
	// the file carries history: it stays in the file
	HasHistory       bool  `json:"has_history"`
	HistoryByteCount int64 `json:"history_byte_count"`
}

// What the sheet draws. Immutable.
type SidecarProgramImportSnapshot struct {
	Version int64          `json:"version"`
	Review  *SidecarReview `json:"review"`
	// nil before it is read
	Import *SidecarProgramImport `json:"import"`
	// the file is a skill or a pack, to open as T56: the digest its own review is
	// asked by, "" for a program
	PackSha256 string `json:"pack_sha256"`
	// the program that was added, untrusted; "" before
	ProgramId string `json:"program_id"`
}

// The snapshot's state. Immutable.
type sidecarProgramImportState struct {
	review     sidecarReviewState[SidecarProgramImport]
	packSha256 string
	// the models chosen by agent, in place of the review's
	agents    *SidecarProgramImportAgentList
	programId string
}

type SidecarProgramImportViewController struct {
	*sidecarView[sidecarProgramImportState]
	source   sidecarProgramImportSource
	path     string
	reviewer *sidecarReviewer[sidecarProgramImportState, SidecarProgramImport]
	opened   bool
}

// Opens the file at path, an absolute path the app may read, for the member
// signed in to api. The file is read as the view is first shown and at a Review
// after a failure; the app deletes its own copy once the view closed.
func (self *Sidecar) OpenProgramImportViewController(api *Api, path string) *SidecarProgramImportViewController {
	return newSidecarProgramImportViewController(self.ctx, newSidecarProgramImportSource(self, api), path, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

func newSidecarProgramImportViewController(
	ownerCtx context.Context,
	source sidecarProgramImportSource,
	path string,
	viewSettings *sidecarViewSettings,
	settings *sidecarReviewSettings,
) *SidecarProgramImportViewController {
	self := &SidecarProgramImportViewController{source: source, path: path}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarProgramImportState{}, sidecarViewHooks[sidecarProgramImportState]{
		member: source,
		left: func(state *sidecarProgramImportState) {
			state.review.problem = SidecarReviewProblemNotAllowed
		},
		start: self.start,
		stop:  func() { self.reviewer.stop() },
	})
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarProgramImportState, SidecarProgramImport]{
		settings:    settings,
		stateOf:     func(state *sidecarProgramImportState) *sidecarReviewState[SidecarProgramImport] { return &state.review },
		review:      self.readFile,
		act:         self.add,
		disclosures: source.disclosures,
	})
	context.AfterFunc(self.ctx, source.close)
	return self
}

func (self *SidecarProgramImportViewController) AddListener(listener SidecarProgramImportListener) Sub {
	return self.listen(listener.ProgramImportChanged)
}

func (self *SidecarProgramImportViewController) GetSnapshot() *SidecarProgramImportSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarProgramImportSnapshot{
		Version:    version,
		Review:     state.review.snapshot(state.packSha256 == "", state.modelsChosen()),
		Import:     state.review.shown,
		PackSha256: state.packSha256,
		ProgramId:  state.programId,
	}
	if snapshot.Import != nil && state.agents != nil {
		shown := *snapshot.Import
		shown.Agents = state.agents
		snapshot.Import = &shown
	}
	return snapshot
}

// The agents with the models chosen, nil for none.
func (self *sidecarProgramImportState) shownAgents() *SidecarProgramImportAgentList {
	if self.agents != nil {
		return self.agents
	}
	if self.review.shown != nil {
		return self.review.shown.Agents
	}
	return nil
}

func (self *sidecarProgramImportState) modelsChosen() bool {
	agents := self.shownAgents()
	return agents != nil && !slices.ContainsFunc(agents.getAll(), func(agent *SidecarProgramImportAgent) bool {
		return agent.NeedsModel && agent.ChosenModel == ""
	})
}

func (self *SidecarProgramImportViewController) start() {
	self.reviewer.start()
	if !self.opened {
		self.opened = true
		self.reviewer.ask()
	}
}

// Reads the file again, after one that failed or was over. The models chosen
// are chosen again: the review is another.
func (self *SidecarProgramImportViewController) Review() {
	self.do(func() {
		if state := self.current(); state.review.shown == nil && !state.review.reviewing && self.reviewer.open() {
			self.reviewer.ask()
		}
	})
}

func (self *SidecarProgramImportViewController) readFile() func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarProgramImport], error) {
	if self.current().packSha256 != "" {
		return nil
	}
	self.change(func(state *sidecarProgramImportState) {
		state.agents = nil
	})
	return func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarProgramImport], error) {
		encoded, err := self.source.review(ctx, self.path)
		if err != nil {
			return nil, err
		}
		held, packSha256, err := newSidecarProgramImport(encoded, now)
		if packSha256 != "" {
			self.do(func() {
				// not a failure of this file: it has another review
				self.reviewer.giveUp("")
				self.change(func(state *sidecarProgramImportState) {
					state.packSha256 = packSha256
				})
			})
		}
		return held, err
	}
}

// Chooses one of the review's models for an agent that needs one, "" for none.
func (self *SidecarProgramImportViewController) SetModel(reviewVersion int64, agent string, model string) {
	self.do(func() {
		if !self.reviewer.shows(reviewVersion) || model != "" && !self.current().review.shown.Models.Contains(model) {
			return
		}
		agents := NewSidecarProgramImportAgentList()
		for _, one := range self.current().shownAgents().getAll() {
			if one.Name == agent && one.NeedsModel {
				chosen := *one
				chosen.ChosenModel = model
				one = &chosen
			}
			agents.Add(one)
		}
		self.change(func(state *sidecarProgramImportState) {
			state.agents = agents
		})
	})
}

// Adds the program, untrusted, once every agent that needs a model has one.
func (self *SidecarProgramImportViewController) Add(reviewVersion int64) {
	self.do(func() {
		if self.current().modelsChosen() {
			self.reviewer.actOn(reviewVersion)
		}
	})
}

func (self *SidecarProgramImportViewController) add(review *sidecarHeldReview[SidecarProgramImport]) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	models := map[string]string{}
	for _, agent := range self.current().shownAgents().getAll() {
		if agent.NeedsModel {
			models[agent.Name] = agent.ChosenModel
		}
	}
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		choices, err := json.Marshal(map[string]any{"models": models})
		if err != nil {
			return nil, err
		}
		encoded, err := self.source.act(ctx, review.token, choices)
		if err != nil {
			return nil, err
		}
		object := newSidecarJsonObject(encoded)
		programId, ok := object.id("program_id")
		kind, _ := object.text("kind")
		source, _ := object.text("source")
		if !ok || kind != "imported" || source != review.shown.Sha256 || !object.has("trusted") || object.flag("trusted") {
			return nil, errSidecarReview
		}
		return &sidecarReviewOutcome{stage: SidecarReviewStageDone, then: func() {
			self.change(func(state *sidecarProgramImportState) {
				state.programId = programId
			})
		}}, nil
	}
}

func sidecarSha256Fits(text string) bool {
	return len(text) == 64 && strings.Trim(text, "0123456789abcdef") == ""
}

// The review of a file (sidecar.ProgramImportReview), or the digest of one that
// is a skill or a pack, whose review is another.
func newSidecarProgramImport(encoded []byte, now time.Time) (*sidecarHeldReview[SidecarProgramImport], string, error) {
	object := newSidecarJsonObject(encoded)
	kind, _ := object.text("file_kind")
	if kind == "import" || object.has("reference") || object.has("offer") {
		sha256, _ := object.text("sha256")
		token, _ := object.text("review_id")
		if kind != "import" || token != "" || !object.has("trusted") || object.flag("trusted") || !sidecarSha256Fits(sha256) {
			sha256 = ""
		}
		return nil, sha256, errSidecarReview
	}
	held, open := newSidecarHeldReview[SidecarProgramImport](object, now)
	shown := &SidecarProgramImport{
		Name: object.shownText("name"), Description: object.shownText("description"), TemplateOrigin: object.shownText("template_origin"),
		Agents: NewSidecarProgramImportAgentList(),
	}
	shown.Sha256, _ = object.text("sha256")
	history := object.object("history")
	shown.HasHistory = history.flag("in_file")
	shown.HistoryByteCount, _ = history.count("byte_count")
	var modelsRead bool
	shown.Models, modelsRead = object.names("models")
	agents, agentsRead := object.wholeObjects("agents")
	if !open || shown.Name == "" || !sidecarSha256Fits(shown.Sha256) || !modelsRead || !agentsRead || len(agents) == 0 ||
		// it arrives with no trust, no history and no schedule that runs
		!object.has("trusted") || object.flag("trusted") || !history.flag("untrusted") || !history.has("imported") || history.flag("imported") {
		return nil, "", errSidecarReview
	}
	if object.has("schedule") {
		schedule := object.object("schedule")
		if !schedule.flag("off") {
			return nil, "", errSidecarReview
		}
		shown.HasSchedule = true
		shown.Trigger = schedule.shownText("trigger")
	}
	names := map[string]bool{}
	for _, one := range agents {
		agent := newSidecarProgramImportAgent(one)
		if agent == nil || names[agent.Name] || agent.NeedsModel && shown.Models.Len() == 0 {
			return nil, "", errSidecarReview
		}
		names[agent.Name] = true
		shown.Agents.Add(agent)
	}
	needed := shown.Agents.getAll()
	slices.SortStableFunc(needed, func(a *SidecarProgramImportAgent, b *SidecarProgramImportAgent) int {
		return sidecarImportOrder(a) - sidecarImportOrder(b)
	})
	shown.Agents = NewSidecarProgramImportAgentList()
	shown.Agents.addAll(needed...)
	held.shown = shown
	return held, "", nil
}

func sidecarImportOrder(agent *SidecarProgramImportAgent) int {
	if agent.NeedsModel {
		return 0
	}
	return 1
}

func newSidecarProgramImportAgent(object sidecarJsonObject) *SidecarProgramImportAgent {
	agent := &SidecarProgramImportAgent{
		Name: object.exactText("name"), Role: object.shownText("role"), Model: object.shownText("model"),
		CheckText: object.shownText("check_message"), Profile: object.shownText("profile"), FileProfile: object.shownText("file_profile"),
		ProfileTools: object.flag("profile_tools"), BudgetLowered: object.flag("budget_capped"),
	}
	agent.Check, _ = object.text("check")
	agent.NeedsPlan = object.flag("plan_choice")
	agent.NeedsModel = object.flag("model_refused") || agent.NeedsPlan
	agent.DisclosureId, _ = object.text("disclosure_id")
	var toolsRead, droppedRead, fileBudgetRead, budgetRead bool
	agent.Tools, toolsRead = object.names("tools")
	agent.DroppedTools, droppedRead = object.names("dropped_tools")
	agent.FileBudget, fileBudgetRead = object.budget("file_budget")
	agent.Budget, budgetRead = object.budget("budget")
	if agent.Name == "" || !object.has("model_refused") || !toolsRead || !droppedRead || !fileBudgetRead || !budgetRead {
		return nil
	}
	return agent
}

// The budget of a field, nil for none; false for one that can't be read.
func (self sidecarJsonObject) budget(name string) (*SidecarProgramBudget, bool) {
	if !self.has(name) {
		return nil, true
	}
	object := self.object(name)
	budget := &SidecarProgramBudget{}
	var runRead, dayRead, monthRead bool
	budget.RunNanoUsd, runRead = object.count("run_nano_usd")
	budget.DayNanoUsd, dayRead = object.count("day_nano_usd")
	budget.MonthNanoUsd, monthRead = object.count("month_nano_usd")
	return budget, runRead && dayRead && monthRead
}
