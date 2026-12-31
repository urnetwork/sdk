//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_schedule_view_controller.go -- a program's schedule, new or as
// it is (DESIGN-UI T18): the form, and its review (sidecar_review.go). A
// controller is opened for one program and ends with its sheet.

import (
	"context"
	"reflect"
	"slices"
	"time"
)

// Where a review comes from. Each method runs off the view's goroutine.
type sidecarProgramScheduleSource interface {
	sidecarViewMember
	// the program's page (sidecar.ProgramPage)
	page(ctx context.Context) ([]byte, error)
	// the devices of the member a schedule could run on
	// hosted says that the device in hand starts its own schedules
	runners(ctx context.Context, hosted bool) ([]*SidecarProgramRunner, error)
	// the core's review of the options, and the act on the review of token
	review(ctx context.Context, options []byte) ([]byte, error)
	act(ctx context.Context, token string) ([]byte, error)
	// the disclosures of ids, whole, in the person's language, without those that
	// could not be read
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
}

type SidecarProgramScheduleListener interface {
	ProgramScheduleChanged()
}

// What the sheet draws. Immutable.
type SidecarProgramScheduleSnapshot struct {
	Version int64 `json:"version"`
	// the program's id and name, untrusted
	ProgramId   string `json:"program_id"`
	ProgramName string `json:"program_name"`
	// the program, for the form
	Read *SidecarReadState `json:"read"`

	// nil until the program is read
	Form *SidecarProgramScheduleForm `json:"form"`
	// the last name or branch typed was not one: SidecarScheduleReach* or
	// SidecarScheduleNeedsFinish, "" for none
	BadEntry string `json:"bad_entry"`

	Review *SidecarReview `json:"review"`
	// what the person confirms, nil in the form
	Terms *SidecarProgramScheduleTerms `json:"terms"`
}

// The snapshot's state. Immutable.
type sidecarProgramScheduleState struct {
	name     string
	read     sidecarRead
	form     *SidecarProgramScheduleForm
	badEntry string
	review   sidecarReviewState[SidecarProgramScheduleTerms]
}

type SidecarProgramScheduleViewController struct {
	*sidecarView[sidecarProgramScheduleState]
	source    sidecarProgramScheduleSource
	programId string

	// the form, once the page was read
	draft *sidecarProgramScheduleDraft
	zone  string

	pages    *sidecarReader[sidecarProgramScheduleState, *sidecarProgramSchedulePage]
	reviewer *sidecarReviewer[sidecarProgramScheduleState, SidecarProgramScheduleTerms]
}

// Opens a schedule of the program, new or as it is, for the member signed in to
// api.
func (self *Sidecar) OpenProgramScheduleViewController(api *Api, programId string) *SidecarProgramScheduleViewController {
	programId = idTextOf(programId)
	source := newSidecarProgramScheduleSource(self, api, programId)
	return newSidecarProgramScheduleViewController(self.ctx, source, programId, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

func newSidecarProgramScheduleViewController(
	ownerCtx context.Context,
	source sidecarProgramScheduleSource,
	programId string,
	viewSettings *sidecarViewSettings,
	settings *sidecarReviewSettings,
) *SidecarProgramScheduleViewController {
	self := &SidecarProgramScheduleViewController{
		source:    source,
		programId: programId,
	}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarProgramScheduleState{}, sidecarViewHooks[sidecarProgramScheduleState]{
		member: source,
		left: func(state *sidecarProgramScheduleState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop:  func() { self.reviewer.stop() },
	})
	self.pages = &sidecarReader[sidecarProgramScheduleState, *sidecarProgramSchedulePage]{
		view:   self.sidecarView,
		readOf: func(state *sidecarProgramScheduleState) *sidecarRead { return &state.read },
		read:   self.readPage,
		set:    self.setPage,
	}
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarProgramScheduleState, SidecarProgramScheduleTerms]{
		settings: settings,
		stateOf: func(state *sidecarProgramScheduleState) *sidecarReviewState[SidecarProgramScheduleTerms] {
			return &state.review
		},
		review:      self.readReview,
		act:         self.act,
		disclosures: source.disclosures,
	})
	return self
}

func (self *SidecarProgramScheduleViewController) AddListener(listener SidecarProgramScheduleListener) Sub {
	return self.listen(listener.ProgramScheduleChanged)
}

func (self *SidecarProgramScheduleViewController) GetSnapshot() *SidecarProgramScheduleSnapshot {
	state, version, _ := self.since(0)
	return &SidecarProgramScheduleSnapshot{
		Version:     version,
		ProgramId:   self.programId,
		ProgramName: state.name,
		Read:        state.read.snapshot(),
		Form:        state.form,
		BadEntry:    state.badEntry,
		Review:      state.review.snapshot(state.form != nil && state.form.Problems.Len() == 0, true),
		Terms:       state.review.shown,
	}
}

// The part of a program's page a form begins with.
type sidecarProgramSchedulePage struct {
	name     string
	schedule sidecarJsonObject
	runners  []*SidecarProgramRunner
}

func (self *SidecarProgramScheduleViewController) readPage(ctx context.Context) (*sidecarProgramSchedulePage, error) {
	encoded, err := self.source.page(ctx)
	if err != nil {
		return nil, err
	}
	object := newSidecarJsonObject(encoded)
	program := object.object("program")
	page := &sidecarProgramSchedulePage{name: program.shownText("name")}
	actions, _ := object.names("actions")
	if programId, _ := program.id("id"); programId != self.programId || page.name == "" || actions == nil {
		return nil, &sidecarReadError{}
	}
	if !actions.Contains("schedule") || !program.flag("trusted") {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	if schedule := object.object("schedule"); schedule != nil {
		if programId, _ := schedule.id("program_id"); programId == self.programId {
			page.schedule = schedule
		}
	}
	page.runners, err = self.source.runners(ctx, object.flag("runs_schedules"))
	return page, err
}

func (self *SidecarProgramScheduleViewController) start() {
	self.reviewer.start()
	if self.draft == nil {
		self.pages.ask(false)
	}
}

func (self *SidecarProgramScheduleViewController) setPage(state *sidecarProgramScheduleState, page *sidecarProgramSchedulePage) bool {
	draft := newSidecarProgramScheduleDraft(page.schedule, page.runners)
	if draft.zone == "" {
		draft.zone = self.zone
	}
	self.draft = &draft
	state.name = page.name
	state.form = draft.form()
	return false
}

// Reads again what could not be read: the program, or a disclosure's text.
func (self *SidecarProgramScheduleViewController) Refresh() {
	self.do(func() {
		if self.draft == nil {
			self.pages.ask(true)
		} else if self.current().review.textsUnread {
			self.reviewer.readTexts()
		}
	})
}

// Changes the form. A review of the form before is given up.
func (self *SidecarProgramScheduleViewController) edit(edit func(draft *sidecarProgramScheduleDraft) (badEntry string)) {
	self.do(func() {
		if self.draft == nil || !self.reviewer.open() {
			return
		}
		draft := *self.draft
		badEntry := edit(&draft)
		if !reflect.DeepEqual(&draft, self.draft) {
			self.draft = &draft
			self.reviewer.giveUp("")
		}
		self.change(func(state *sidecarProgramScheduleState) {
			state.form = self.draft.form()
			state.badEntry = badEntry
		})
	})
}

// The zone of a schedule that has none yet, as the device has it.
func (self *SidecarProgramScheduleViewController) SetDefaultZone(zone string) {
	self.do(func() {
		self.zone = zone
		if self.draft != nil && self.draft.zone == "" {
			draft := *self.draft
			draft.zone = zone
			self.draft = &draft
			self.change(func(state *sidecarProgramScheduleState) {
				state.form = draft.form()
			})
		}
	})
}

func (self *SidecarProgramScheduleViewController) SetZone(zone string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.zone = zone
		return ""
	})
}

// How often it runs, a SidecarSchedule* value.
func (self *SidecarProgramScheduleViewController) SetEvery(every string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.trigger.setEvery(every)
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) SetTime(hour int, minute int) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.trigger.setTime(hour, minute)
		return ""
	})
}

// Whether it runs on a day, mon to sun.
func (self *SidecarProgramScheduleViewController) SetDay(day string, on bool) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.trigger.setDay(day, on)
		return ""
	})
}

// The day of one run, YYYY-MM-DD.
func (self *SidecarProgramScheduleViewController) SetDate(date string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.trigger.date = date
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) SetHours(hours int) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.trigger.setHours(hours)
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) SetHasDue(hasDue bool) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.trigger.due = hasDue
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) SetDueTime(hour int, minute int) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.trigger.setDueTime(hour, minute)
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) SetDueMinutes(minutes int) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.trigger.dueMinutes = minutes
		return ""
	})
}

// Picks one of the runners that fit.
func (self *SidecarProgramScheduleViewController) SetRunner(key string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		if slices.ContainsFunc(draft.runners, func(runner *SidecarProgramRunner) bool { return runner.Key == key && runner.Unfit == SidecarRunnerFits }) {
			draft.runner = key
		}
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) SetCatchUpMinutes(minutes int64) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		if 0 <= minutes && minutes <= 1<<32-1 {
			draft.catchUp = minutes
		}
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) SetPauseMinutes(minutes int64) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		if 0 <= minutes && minutes <= 1<<32-1 {
			draft.pause = minutes
		}
		return ""
	})
}

// Allows a run one more tool, recipient, domain or site, a SidecarScheduleReach*
// kind. A name that can't be one is not added, and BadEntry says its kind.
func (self *SidecarProgramScheduleViewController) AddReach(kind string, name string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		if !draft.addReach(kind, name) {
			return kind
		}
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) RemoveReach(kind string, name string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.removeReach(kind, name)
		return ""
	})
}

// Whether a run may finish branches. Turned off, those listed are forgotten.
func (self *SidecarProgramScheduleViewController) SetAllowsFinish(allows bool) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.allowsFinish = allows
		if !allows {
			draft.finishes = nil
		}
		return ""
	})
}

// Allows a run to finish one branch, with a SidecarFinish* practice.
func (self *SidecarProgramScheduleViewController) AddFinish(repository string, branch string, target string, remote string, destination string, practice string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		if !draft.addFinish(&SidecarProgramFinish{Repository: repository, Branch: branch, Target: target, Remote: remote, Destination: destination, Practice: practice}) {
			return SidecarScheduleNeedsFinish
		}
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) RemoveFinish(key string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.finishes = slices.DeleteFunc(slices.Clone(draft.finishes), func(finish *SidecarProgramFinish) bool { return finish.Key == key })
		return ""
	})
}

// The most one run and one month may cost, in USD as typed.
func (self *SidecarProgramScheduleViewController) SetRunBudget(usd string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.runBudget = usd
		return ""
	})
}

func (self *SidecarProgramScheduleViewController) SetMonthBudget(usd string) {
	self.edit(func(draft *sidecarProgramScheduleDraft) string {
		draft.monthBudget = usd
		return ""
	})
}

// Asks the core for its review of the form.
func (self *SidecarProgramScheduleViewController) Review() {
	self.do(func() {
		if state := self.current(); state.review.shown == nil && !state.review.reviewing {
			self.change(func(state *sidecarProgramScheduleState) {
				state.badEntry = ""
			})
			self.reviewer.ask()
		}
	})
}

// Whether a run may wait for the price the review offers. The whole review is
// made again: its terms are others.
func (self *SidecarProgramScheduleViewController) SetCheapest(reviewVersion int64, cheapest bool) {
	self.do(func() {
		if !self.reviewer.shows(reviewVersion) || !self.current().review.shown.HasCheapest || self.draft.cheapest == cheapest {
			return
		}
		draft := *self.draft
		draft.cheapest = cheapest
		self.draft = &draft
		// the review shown stays until the other comes, and can't be acted on
		self.reviewer.ask()
	})
}

func (self *SidecarProgramScheduleViewController) readReview() func(ctx context.Context, now time.Time) (*sidecarHeldSchedule, error) {
	if self.draft == nil {
		return nil
	}
	options, ok := self.draft.options()
	if !ok {
		return nil
	}
	return func(ctx context.Context, now time.Time) (*sidecarHeldSchedule, error) {
		encoded, err := self.source.review(ctx, options.encode())
		if err != nil {
			return nil, err
		}
		return newSidecarProgramScheduleReview(encoded, self.programId, options, now)
	}
}

func (self *SidecarProgramScheduleViewController) act(review *sidecarHeldSchedule) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		encoded, err := self.source.act(ctx, review.token)
		if err != nil {
			return nil, err
		}
		stage, err := review.shown.outcome(encoded)
		return &sidecarReviewOutcome{stage: stage}, err
	}
}

// Accepts one of a review's asks, or takes that back.
func (self *SidecarProgramScheduleViewController) Accept(reviewVersion int64, key string, accepted bool) {
	self.do(func() {
		self.reviewer.accept(reviewVersion, key, accepted)
	})
}

// Does what the review of version says, once everything it asks is accepted.
func (self *SidecarProgramScheduleViewController) Act(reviewVersion int64) {
	self.do(func() {
		self.reviewer.actOn(reviewVersion)
	})
}

// Goes back to the form, which stands. A schedule that waits for an approval
// elsewhere goes on there: the program shows it.
func (self *SidecarProgramScheduleViewController) Back() {
	self.do(self.reviewer.back)
}

// What the core says of a schedule it was given (sidecar.ProgramPageScheduleFiled):
// a SidecarReviewStage* value.
func (self *SidecarProgramScheduleTerms) outcome(encoded []byte) (string, error) {
	object := newSidecarJsonObject(encoded)
	state, _ := object.text("state")
	switch state {
	case "pending":
		if _, ok := object.id("approval_id"); ok {
			return SidecarReviewStagePending, nil
		}
	case "filed":
		scheduleId, _ := object.id("schedule_id")
		if _, ok := object.id("schedule_entry_id"); ok && scheduleId == self.scheduleId {
			return SidecarReviewStageDone, nil
		}
	}
	return "", errSidecarReview
}
