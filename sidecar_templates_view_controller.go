//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_templates_view_controller.go -- the templates of the signed release,
// and the install of one (DESIGN-UI T50, T51); and, opened from a program's page,
// the update of its template, or the change of the model that drafts for it.
//
//   - A plan writes nothing. It is made again for each choice, and what is
//     installed is the plan on the screen: its digest goes with the act.
//   - An update is of the version of the program its page showed. The page is
//     read again before the plan and before the act, and one that moved ends it.
//   - An update that is a proposal is to read, never to install here.
//   - An install is sent once. One that waits for an approval elsewhere goes on in
//     the enclave; only a change of drafts is sent again, with the approval it
//     waits for.

import (
	"context"
	"strings"
	"time"
)

// Where the templates come from. Each method runs off the view's goroutine.
type sidecarTemplatesSource interface {
	sidecarViewMember
	sidecarInstallSource
	// the release's list, and the page of a program
	templates(ctx context.Context) ([]byte, error)
	page(ctx context.Context, programId string) ([]byte, error)
	preview(ctx context.Context, request []byte) ([]byte, error)
	install(ctx context.Context, request []byte) ([]byte, error)
	// the member's own, as the page of the storage lists them
	repositories(ctx context.Context) (*sidecarStorageRepositoriesReading, error)
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
}

type SidecarTemplatesListener interface {
	TemplatesChanged()
}

// What a form is for (SidecarTemplateForm.Change). Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarTemplateInstall = "install"
	SidecarTemplateUpdate  = "update"
	// the model that drafts for an installed template, and nothing else
	SidecarTemplateDrafts = "drafts"
)

// The choices for one template. Immutable.
type SidecarTemplateForm struct {
	Template *SidecarTemplate `json:"template"`
	// a SidecarTemplate* value, and the program of an update or a change
	Change      string `json:"change"`
	ProgramId   string `json:"program_id"`
	ProgramName string `json:"program_name"`
	// as it was typed, "" while RepositoryName isn't; fixed for a program that has one
	Repository string `json:"repository"`
	// the name of the one of the person's own that it is, untrusted; "" for one on a git
	// host
	RepositoryName string `json:"repository_name"`
	// those that can be picked, by SetRepository with their Key; empty for a program that
	// has one. Draw Name, which is never "" here
	Repositories     *SidecarStorageRepositoryList `json:"repositories"`
	RepositoriesRead *SidecarReadState             `json:"repositories_read"`
	// why there is no plan for it, nil for none. It goes with the next change of the form
	// or the next Review
	RepositoryProblem *SidecarTemplateRepositoryProblem `json:"repository_problem"`
	// when it runs. TimeZone "" is the enclave's own
	When *SidecarProgramScheduleForm `json:"when"`
	// the model that drafts, "" for none; only where Template.CanDraft
	DraftModel string `json:"draft_model"`
	// It writes a first skill for Library, as it was typed, instead of measuring what
	// the repository has; only where Template.CanTeach. DraftModel writes the skill,
	// so it can't be "" then: NeedsDraftModel while it is
	Teach           bool   `json:"teach"`
	Library         string `json:"library"`
	NeedsDraftModel bool   `json:"needs_draft_model"`
	// the form has all a plan needs. WhenProblem is a SidecarSchedule* value
	Whole       bool   `json:"whole"`
	WhenProblem string `json:"when_problem"`
}

// A file of the plan, opened. Immutable.
type SidecarTemplateFileText struct {
	File *SidecarTemplateFile `json:"file"`
	// Lines is not ready yet
	Loading bool `json:"loading"`
	// what changes, with the lines between folded; the whole file for a new one
	Lines        *SidecarDiffLineList `json:"lines"`
	AddedCount   int                  `json:"added_count"`
	RemovedCount int                  `json:"removed_count"`
}

// What the page draws. Immutable.
type SidecarTemplatesSnapshot struct {
	Version int64 `json:"version"`
	// of the release's list, and of the program's page for an update
	Read      *SidecarReadState    `json:"read"`
	Templates *SidecarTemplateList `json:"templates"`
	// SidecarInstallNotYet, or "". Then a template can be read, and the sentence stands
	// where its form and its review would
	InstallState string `json:"install_state"`
	// nil on the list
	Form   *SidecarTemplateForm `json:"form"`
	Review *SidecarReview       `json:"review"`
	// nil before a review
	Plan *SidecarTemplatePlan `json:"plan"`
	// nil for none open
	File *SidecarTemplateFileText `json:"file"`
	// nil before it was installed
	Receipt *SidecarTemplateReceipt `json:"receipt"`
}

// The snapshot's state. Immutable.
type sidecarTemplatesState struct {
	read         sidecarRead
	templates    *SidecarTemplateList
	installState string
	form         *SidecarTemplateForm
	review       sidecarReviewState[SidecarTemplatePlan]
	file         *SidecarTemplateFileText
	receipt      *SidecarTemplateReceipt
	repositories sidecarTemplateRepositoriesState
}

// The choices as they are made. A value: a change makes another.
type sidecarTemplateDraft struct {
	template   *SidecarTemplate
	repository string
	// "" and false until the person chooses: the release, or the version
	// installed, has a time of its own
	trigger    sidecarProgramTrigger
	hasTrigger bool
	zone       string
	draftModel string
	// the library it teaches, "" until one is typed
	teach   bool
	library string
	// who reviews its agents' work, with the quote it was accepted by; "" for the
	// one it has, or auto
	reviewerModel string
	reviewerQuote string
}

// The gallery, and the offer of an update.
type sidecarTemplatesAnswer struct {
	templates *SidecarTemplateList
	offer     *sidecarTemplateOffer
}

type SidecarTemplatesViewController struct {
	*sidecarView[sidecarTemplatesState]
	source sidecarTemplatesSource
	// a SidecarTemplate* value: an install, or the update or the change of drafts of
	// programId
	kind      string
	programId string

	// nil on the list
	draft *sidecarTemplateDraft
	// what the program's page offers, nil for an install
	offer *sidecarTemplateOffer
	// the approval a change of drafts waits for
	pendingId string

	reader       *sidecarReader[sidecarTemplatesState, *sidecarTemplatesAnswer]
	repositories *sidecarReader[sidecarTemplatesState, *sidecarStorageRepositoriesReading]
	reviewer     *sidecarReviewer[sidecarTemplatesState, SidecarTemplatePlan]
	files        sidecarViewAsks
}

// Opens the release's templates for the member signed in to api.
func (self *Sidecar) OpenTemplatesViewController(api *Api) *SidecarTemplatesViewController {
	return newSidecarTemplatesViewController(self.ctx, newSidecarTemplatesSource(self, api), SidecarTemplateInstall, "", defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

// Opens the update that a program's page offers for its template.
func (self *Sidecar) OpenTemplateUpdateViewController(api *Api, programId string) *SidecarTemplatesViewController {
	programId = idTextOf(programId)
	return newSidecarTemplatesViewController(self.ctx, newSidecarTemplatesSource(self, api), SidecarTemplateUpdate, programId, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

// Opens the change of the model that drafts for a program's template.
func (self *Sidecar) OpenTemplateDraftsViewController(api *Api, programId string) *SidecarTemplatesViewController {
	programId = idTextOf(programId)
	return newSidecarTemplatesViewController(self.ctx, newSidecarTemplatesSource(self, api), SidecarTemplateDrafts, programId, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

func newSidecarTemplatesViewController(
	ownerCtx context.Context,
	source sidecarTemplatesSource,
	kind string,
	programId string,
	viewSettings *sidecarViewSettings,
	settings *sidecarReviewSettings,
) *SidecarTemplatesViewController {
	self := &SidecarTemplatesViewController{source: source, kind: kind, programId: programId}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarTemplatesState{templates: NewSidecarTemplateList()}, sidecarViewHooks[sidecarTemplatesState]{
		member: source,
		left: func(state *sidecarTemplatesState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop:  func() { self.reviewer.stop() },
	})
	self.reader = &sidecarReader[sidecarTemplatesState, *sidecarTemplatesAnswer]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTemplatesState) *sidecarRead { return &state.read },
		read:   self.readTemplates,
		set:    self.setTemplates,
	}
	self.repositories = self.newRepositoriesReader()
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarTemplatesState, SidecarTemplatePlan]{
		settings:    settings,
		stateOf:     func(state *sidecarTemplatesState) *sidecarReviewState[SidecarTemplatePlan] { return &state.review },
		review:      self.readPlan,
		act:         self.install,
		disclosures: source.disclosures,
	})
	return self
}

func (self *SidecarTemplatesViewController) AddListener(listener SidecarTemplatesListener) Sub {
	return self.listen(listener.TemplatesChanged)
}

func (self *SidecarTemplatesViewController) GetSnapshot() *SidecarTemplatesSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTemplatesSnapshot{
		Version:      version,
		Read:         state.read.snapshot(),
		Templates:    state.templates,
		InstallState: state.installState,
		Form:         state.shownForm(),
		Review:       state.review.snapshot(state.canReview(), state.review.shown != nil && state.review.shown.Blocked == ""),
		Plan:         state.shownPlan(),
		Receipt:      state.receipt,
	}
	if snapshot.Plan != nil {
		snapshot.File = state.file
	}
	return snapshot
}

func (self *sidecarTemplatesState) canReview() bool {
	return self.form != nil && self.form.Whole && self.installState == ""
}

func (self *SidecarTemplatesViewController) start() {
	self.reviewer.start()
	if self.current().read.answered {
		self.askRepositories()
		if file := self.current().file; file != nil && file.Loading {
			self.readFile(file.File)
		}
		return
	}
	self.reader.ask(false)
}

// Reads again what could not be read: the templates, the person's repositories, a plan,
// or the text of a disclosure.
func (self *SidecarTemplatesViewController) Refresh() {
	self.do(func() {
		switch state := self.current(); {
		case !state.read.answered:
			self.reader.ask(true)
		case self.draft != nil && !state.repositories.read.answered:
			self.repositories.ask(true)
			if state.review.textsUnread {
				self.reviewer.readTexts()
			}
		case state.review.textsUnread:
			self.reviewer.readTexts()
		}
	})
}

func (self *SidecarTemplatesViewController) readTemplates(ctx context.Context) (*sidecarTemplatesAnswer, error) {
	readSidecarInstallState(ctx, self.sidecarView, self.source, func(state *sidecarTemplatesState, installState string) {
		state.installState = installState
	})
	encoded, err := self.source.templates(ctx)
	if err != nil {
		return nil, err
	}
	templates, ok := newSidecarTemplates(encoded)
	if !ok {
		return nil, &sidecarReadError{}
	}
	answer := &sidecarTemplatesAnswer{templates: templates}
	if self.kind != SidecarTemplateInstall {
		answer.offer, err = self.readOffer(ctx)
		if err == nil && sidecarTemplateOf(templates, answer.offer) == nil {
			// the page and the release this app has are of two versions
			err = &sidecarReadError{state: SidecarReadUnavailable}
		}
	}
	return answer, err
}

// What the program's page offers now.
func (self *SidecarTemplatesViewController) readOffer(ctx context.Context) (*sidecarTemplateOffer, error) {
	encoded, err := self.source.page(ctx, self.programId)
	if err != nil {
		return nil, err
	}
	offer := newSidecarTemplateOffer(newSidecarJsonObject(encoded), self.programId, self.kind == SidecarTemplateDrafts)
	if offer == nil {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	return offer, nil
}

func sidecarTemplateOf(templates *SidecarTemplateList, offer *sidecarTemplateOffer) *SidecarTemplate {
	for _, template := range templates.getAll() {
		if template.Key == offer.templateId && template.Version == offer.version {
			return template
		}
	}
	return nil
}

func (self *SidecarTemplatesViewController) setTemplates(state *sidecarTemplatesState, answer *sidecarTemplatesAnswer) bool {
	state.templates = answer.templates
	if self.offer = answer.offer; self.offer != nil {
		self.draft = newSidecarTemplateDraft(sidecarTemplateOf(answer.templates, self.offer))
		self.draft.repository = self.offer.repository
		self.draft.draftModel = self.offer.draftModel
		self.draft.library = self.offer.library
		self.draft.teach = self.offer.library != ""
		state.form = self.form()
		self.do(self.askRepositories)
		if self.kind == SidecarTemplateUpdate {
			// an update has nothing to fill in first
			self.do(self.reviewer.ask)
		}
	}
	return answer.templates.Len() == 0
}

func newSidecarTemplateDraft(template *SidecarTemplate) *sidecarTemplateDraft {
	return &sidecarTemplateDraft{template: template, trigger: template.trigger}
}

func (self *SidecarTemplatesViewController) form() *SidecarTemplateForm {
	if self.draft == nil {
		return nil
	}
	form := &SidecarTemplateForm{
		Template: self.draft.template, Change: self.kind, ProgramId: self.programId,
		Repository: self.draft.repository, When: self.draft.trigger.shown(self.draft.zone), DraftModel: self.draft.draftModel,
		Teach: self.draft.teach, Library: self.draft.library, NeedsDraftModel: self.draft.teach && self.draft.draftModel == "",
	}
	if self.offer != nil {
		form.ProgramName = self.offer.programName
	}
	if self.draft.hasTrigger {
		_, form.WhenProblem = self.draft.trigger.text()
	}
	form.Whole = form.WhenProblem == "" && sidecarRepositoryPathFits(strings.TrimSpace(self.draft.repository)) &&
		(!form.Teach || !form.NeedsDraftModel && sidecarLibraryFits(strings.TrimSpace(form.Library)))
	return form
}

// Chooses one of the templates, or goes back to them with "".
func (self *SidecarTemplatesViewController) Choose(key string) {
	self.do(func() {
		if self.kind != SidecarTemplateInstall || self.current().review.acting {
			return
		}
		self.draft = nil
		for _, template := range self.current().templates.getAll() {
			if template.Key == key {
				self.draft = newSidecarTemplateDraft(template)
			}
		}
		self.files.drop()
		self.reviewer.giveUp("")
		self.change(func(state *sidecarTemplatesState) {
			state.form = self.form()
			state.file = nil
			state.receipt = nil
		})
		self.askRepositories()
	})
}

// Changes the choices. The plan before is given up: another is asked for.
func (self *SidecarTemplatesViewController) edit(edit func(draft *sidecarTemplateDraft)) {
	self.do(func() {
		if self.draft == nil || self.kind == SidecarTemplateDrafts || !self.reviewer.open() {
			return
		}
		draft := *self.draft
		edit(&draft)
		if draft == *self.draft {
			return
		}
		self.draft = &draft
		self.leavePlan()
	})
}

// Lets the plan go, and what is open of it: the choices stand.
func (self *SidecarTemplatesViewController) leavePlan() {
	self.files.drop()
	self.reviewer.giveUp("")
	self.change(func(state *sidecarTemplatesState) {
		state.form = self.form()
		state.file = nil
	})
}

// The repository as it is typed, or the Key of the one that was picked
// (SidecarTemplateForm.Repositories). That of an update is the program's own.
func (self *SidecarTemplatesViewController) SetRepository(repository string) {
	self.edit(func(draft *sidecarTemplateDraft) {
		if self.offer == nil {
			draft.repository = repository
		}
	})
}

// Whether it writes a first skill for a library, or measures the rules and skills
// that the repository has. That of an update is the program's own.
func (self *SidecarTemplatesViewController) SetTeach(on bool) {
	self.edit(func(draft *sidecarTemplateDraft) {
		if self.offer == nil {
			draft.teach = on && draft.template.CanTeach
		}
	})
}

// The library, command or internal tool as it is typed.
func (self *SidecarTemplatesViewController) SetLibrary(library string) {
	self.edit(func(draft *sidecarTemplateDraft) {
		if self.offer == nil && draft.template.CanTeach {
			draft.library = library
		}
	})
}

// The controls of the time, as those of a schedule (SidecarProgramScheduleForm).
// Until one is used it runs at the release's time, or the one it has.

func (self *SidecarTemplatesViewController) setTrigger(set func(trigger *sidecarProgramTrigger)) {
	self.edit(func(draft *sidecarTemplateDraft) {
		set(&draft.trigger)
		draft.hasTrigger = true
	})
}

func (self *SidecarTemplatesViewController) SetEvery(every string) {
	self.setTrigger(func(trigger *sidecarProgramTrigger) { trigger.setEvery(every) })
}

func (self *SidecarTemplatesViewController) SetTime(hour int, minute int) {
	self.setTrigger(func(trigger *sidecarProgramTrigger) { trigger.setTime(hour, minute) })
}

// Whether it runs on a day, mon to sun.
func (self *SidecarTemplatesViewController) SetDay(day string, on bool) {
	self.setTrigger(func(trigger *sidecarProgramTrigger) { trigger.setDay(day, on) })
}

func (self *SidecarTemplatesViewController) SetHours(hours int) {
	self.setTrigger(func(trigger *sidecarProgramTrigger) { trigger.setHours(hours) })
}

// An IANA zone, "" for the enclave's own.
func (self *SidecarTemplatesViewController) SetZone(zone string) {
	self.edit(func(draft *sidecarTemplateDraft) { draft.zone = zone })
}

// Chooses the model that drafts beside the agents, "" for none, from the form or
// from the plan of version. The plan is made again: the model is another
// recipient, at another price. A library can't be taught with none. One chosen
// before can be taken away also where drafts don't run.
func (self *SidecarTemplatesViewController) SetDraftModel(reviewVersion int64, model string) {
	self.choose(reviewVersion, func(draft *sidecarTemplateDraft) bool {
		draft.draftModel = model
		return model == "" && !draft.teach || draft.template.CanDraft && sidecarModelNameFits(model)
	})
}

// Chooses who reviews the agents' work: "auto", "none" or a model, with the quote
// the person accepted for it (SidecarDeliveryReviewViewController), from the plan
// of version. The plan is made again.
func (self *SidecarTemplatesViewController) SetReviewer(reviewVersion int64, model string, quote string) {
	self.choose(reviewVersion, func(draft *sidecarTemplateDraft) bool {
		draft.reviewerModel = model
		draft.reviewerQuote = quote
		return self.kind != SidecarTemplateDrafts && sidecarDigestFits(quote) &&
			(model == SidecarReviewerAuto || model == SidecarReviewerNone || sidecarModelNameFits(model))
	})
}

func (self *SidecarTemplatesViewController) choose(reviewVersion int64, choose func(draft *sidecarTemplateDraft) (fits bool)) {
	self.do(func() {
		state := self.current()
		// a choice made over a plan that is gone is not of the one shown
		if self.draft == nil || !self.reviewer.open() || state.review.reviewing || state.review.version != reviewVersion ||
			state.review.shown != nil && state.review.shown.Blocked == SidecarTemplateProposalOnly {
			return
		}
		draft := *self.draft
		if !choose(&draft) {
			return
		}
		self.draft = &draft
		hadPlan := state.review.shown != nil
		self.leavePlan()
		if hadPlan || self.kind == SidecarTemplateDrafts {
			self.reviewer.ask()
		}
	})
}

// Asks the core what it would do: the checks, each file, the budgets. It writes
// nothing.
func (self *SidecarTemplatesViewController) Review() {
	self.do(func() {
		if state := self.current(); state.canReview() && state.review.shown == nil && !state.review.reviewing && self.reviewer.open() {
			self.reviewer.ask()
		}
	})
}

// The request of the choices (sidecar.ProgramTemplateRequest).
func (self *SidecarTemplatesViewController) request() sidecarJsonObject {
	draft := self.draft
	request := sidecarJsonObject{}
	request.setText("template", draft.template.Key)
	if draft.draftModel != "" {
		request.setText("draft_model", draft.draftModel)
	}
	if self.offer != nil {
		request.setText("entry_id", self.offer.entryId)
	}
	if self.kind == SidecarTemplateDrafts {
		request.setValue("draft_change", true)
		request.setText("program_id", self.programId)
		return request
	}
	request.setText("repository", strings.TrimSpace(draft.repository))
	if self.offer == nil && draft.teach {
		request.setText("library", strings.TrimSpace(draft.library))
	}
	if self.kind == SidecarTemplateUpdate {
		request.setValue("update", true)
	}
	if draft.hasTrigger {
		trigger, _ := draft.trigger.text()
		request.setText("trigger", trigger)
	}
	if draft.zone != "" {
		request.setText("zone", draft.zone)
	}
	if draft.reviewerModel != "" {
		request.setText("reviewer_model", draft.reviewerModel)
		request.setText("reviewer_quote", draft.reviewerQuote)
	}
	return request
}

func (self *SidecarTemplatesViewController) readPlan() func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarTemplatePlan], error) {
	if !self.current().canReview() {
		return nil
	}
	self.pendingId = ""
	request := self.request()
	draft, template := self.draft, self.draft.template
	offer := self.offer
	self.setRepositoryProblem(nil)
	return func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarTemplatePlan], error) {
		if err := self.checkOffer(ctx, offer); err != nil {
			return nil, err
		}
		encoded, err := self.source.preview(ctx, request.encode())
		if err != nil {
			if problem := newSidecarTemplateRepositoryProblem(err); problem != nil {
				self.do(func() {
					// each change makes another draft
					if self.checkMember() && self.draft == draft {
						self.setRepositoryProblem(problem)
					}
				})
			}
			return nil, err
		}
		return newSidecarTemplatePlan(encoded, template, request, offer)
	}
}

func (self *SidecarTemplatesViewController) setRepositoryProblem(problem *SidecarTemplateRepositoryProblem) {
	if form := self.current().form; form == nil || form.RepositoryProblem == problem {
		return
	}
	self.change(func(state *sidecarTemplatesState) {
		form := *state.form
		form.RepositoryProblem = problem
		state.form = &form
	})
}

// Whether the program is still what its page showed.
func (self *SidecarTemplatesViewController) checkOffer(ctx context.Context, offer *sidecarTemplateOffer) error {
	if offer == nil {
		return nil
	}
	now, err := self.readOffer(ctx)
	if err != nil {
		return err
	}
	if *now != *offer {
		return errSidecarReview
	}
	return nil
}

// Opens a file of the plan of version: what changes in it, line by line.
func (self *SidecarTemplatesViewController) OpenFile(reviewVersion int64, key string) {
	self.do(func() {
		plan := self.current().review.shown
		if plan == nil || self.current().review.version != reviewVersion {
			return
		}
		for _, file := range append(plan.Files.getAll(), plan.Changes.getAll()...) {
			if file.Key == key {
				self.readFile(file)
				return
			}
		}
	})
}

func (self *SidecarTemplatesViewController) readFile(file *SidecarTemplateFile) {
	self.change(func(state *sidecarTemplatesState) {
		state.file = &SidecarTemplateFileText{File: file, Loading: true, Lines: NewSidecarDiffLineList()}
	})
	sidecarViewAsk(self.sidecarView, &self.files, func(ctx context.Context) (*SidecarTemplateFileText, error) {
		text := &SidecarTemplateFileText{File: file}
		if file.Action == SidecarTemplateFileKept {
			// nothing changes in it: it is shown whole
			text.Lines = NewSidecarDiffLineList()
			for _, line := range sidecarLines(file.after) {
				text.Lines.Add(&SidecarDiffLine{Kind: SidecarDiffSame, Text: line})
			}
			return text, nil
		}
		text.Lines = newSidecarLineDiff(file.before, file.after)
		for _, line := range text.Lines.getAll() {
			switch line.Kind {
			case SidecarDiffAdded:
				text.AddedCount += 1
			case SidecarDiffRemoved:
				text.RemovedCount += 1
			}
		}
		return text, nil
	}, func(text *SidecarTemplateFileText, err error) {
		if err == nil {
			self.change(func(state *sidecarTemplatesState) {
				state.file = text
			})
		}
	})
}

func (self *SidecarTemplatesViewController) CloseFile() {
	self.do(func() {
		self.files.drop()
		self.change(func(state *sidecarTemplatesState) {
			state.file = nil
		})
	})
}

// Accepts one of a plan's asks, or takes that back.
func (self *SidecarTemplatesViewController) Accept(reviewVersion int64, key string, accepted bool) {
	self.do(func() {
		self.reviewer.accept(reviewVersion, key, accepted)
	})
}

// Installs, updates or changes what the plan of version says, once everything it
// asks is accepted.
func (self *SidecarTemplatesViewController) Install(reviewVersion int64) {
	self.do(func() {
		if plan := self.current().review.shown; plan != nil && plan.Blocked == "" {
			self.reviewer.actOn(reviewVersion)
		}
	})
}

func (self *SidecarTemplatesViewController) install(review *sidecarHeldReview[SidecarTemplatePlan]) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	request := self.request()
	request.setText("preview_sha256", review.token)
	// of a change that waits: its first sending gave this
	pendingId := self.pendingId
	if pendingId != "" {
		request.setText("pending", pendingId)
	}
	offer := self.offer
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		if pendingId == "" {
			if err := self.checkOffer(ctx, offer); err != nil {
				return nil, err
			}
		}
		encoded, err := self.source.install(ctx, request.encode())
		if err != nil {
			return nil, err
		}
		receipt, waitsId, err := review.shown.receipt(encoded, offer)
		if err != nil {
			return nil, err
		}
		if pendingId != "" && waitsId != "" && waitsId != pendingId {
			return nil, errSidecarReview
		}
		stage := SidecarReviewStageDone
		if waitsId != "" && self.kind == SidecarTemplateDrafts {
			stage = SidecarReviewStagePending
		}
		return &sidecarReviewOutcome{stage: stage, then: func() {
			self.pendingId = waitsId
			self.change(func(state *sidecarTemplatesState) {
				state.receipt = receipt
			})
		}}, nil
	}
}

// Goes back from the plan to the choices, which stand.
func (self *SidecarTemplatesViewController) Back() {
	self.do(func() {
		state := self.current()
		if state.review.acting {
			return
		}
		if plan := state.review.shown; plan != nil && self.draft != nil && !self.draft.hasTrigger {
			// the time the plan has, for the controls to begin from
			if trigger, ok := parseSidecarProgramTrigger(plan.trigger); ok {
				draft := *self.draft
				draft.trigger = trigger
				self.draft = &draft
			}
		}
		self.leavePlan()
		self.change(func(state *sidecarTemplatesState) {
			state.receipt = nil
		})
	})
}
