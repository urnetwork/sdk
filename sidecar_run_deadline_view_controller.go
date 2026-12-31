//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_run_deadline_view_controller.go -- the card of the run the bot shows (DESIGN-UI.md's T1 and T33): what the
// agent understood, when it is due, what the first pass is, how it goes, and the person's changes to them.
//
// The card is read whole and shown whole: an event only says that it is to be read again. A change names the run and the
// revision the person saw. It is sent once, and the card is read again after it, whatever it answered; until that read
// is in, no other change can be made.

import (
	"context"
	"errors"
	"time"
)

// Where a run stands (SidecarRunCard.Phase). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarRunFirstPass = "first_pass"
	// the first pass is in, and what comes after it is under way
	SidecarRunLater = "later"
	// little time is left
	SidecarRunFinalize = "finalize"
	SidecarRunWrapUp   = "wrap_up"
	SidecarRunOverdue  = "overdue"
	SidecarRunStopped  = "stopped"
)

// Who set when a run is due (SidecarRunCard.DueFrom).
const (
	SidecarRunDuePerson   = "person"
	SidecarRunDueProgram  = "program"
	SidecarRunDueParent   = "parent"
	SidecarRunDueSpec     = "spec"
	SidecarRunDueProposal = "proposal"
	SidecarRunDueDefault  = "default"
	SidecarRunDueNone     = "none"
)

// What a pass came to (SidecarRunResult.Kind).
const (
	SidecarRunResultFirstPass = "first_pass"
	SidecarRunResultLater     = "later"
	// it was tried, and what stood before it was kept
	SidecarRunResultNotKept = "not_kept"
)

// What an agent means to do beside what was asked (SidecarRunFurther.Kind).
const (
	SidecarRunFurtherDo = "do"
	// it asks first
	SidecarRunFurtherOffer = "offer"
)

// The person's changes (SidecarRunDeadlineSnapshot.Act and FailedAct).
const (
	SidecarRunActExtend   = "extend"
	SidecarRunActSetDue   = "set_due"
	SidecarRunActNoDue    = "no_due"
	SidecarRunActStop     = "stop"
	SidecarRunActReview   = "review"
	SidecarRunActMoveStep = "move_step"
	SidecarRunActMoveBack = "move_back"
)

// Why a change was not made (SidecarRunDeadlineSnapshot.FailedReason).
const (
	SidecarRunActFailed  = "failed"
	SidecarRunActOffline = "offline"
	// what was shown is not the run or its card any more, which is shown now
	SidecarRunActChanged = "changed"
	// the time is past, or the one it has
	SidecarRunActTimeInvalid = "time_invalid"
)

// Work the agent means to do, or offers, beside what was asked. The model's text.
type SidecarRunFurther struct {
	Text string `json:"text"`
	Why  string `json:"why"`
	// a SidecarRunFurther* value
	Kind string `json:"kind"`
}

type SidecarRunFurtherList struct {
	exportedList[*SidecarRunFurther]
}

func NewSidecarRunFurtherList() *SidecarRunFurtherList {
	return &SidecarRunFurtherList{
		exportedList: *newExportedList[*SidecarRunFurther](),
	}
}

// One thing the person asked for, and how the agent answered it, "" while it has not.
type SidecarRunAsk struct {
	Text     string `json:"text"`
	Answered string `json:"answered"`
}

type SidecarRunAskList struct {
	exportedList[*SidecarRunAsk]
}

func NewSidecarRunAskList() *SidecarRunAskList {
	return &SidecarRunAskList{
		exportedList: *newExportedList[*SidecarRunAsk](),
	}
}

// What is not settled: what the agent takes, or what it asks. Exactly one of the two is set.
type SidecarRunUnclear struct {
	Text     string `json:"text"`
	Takes    string `json:"takes"`
	Question string `json:"question"`
}

type SidecarRunUnclearList struct {
	exportedList[*SidecarRunUnclear]
}

func NewSidecarRunUnclearList() *SidecarRunUnclearList {
	return &SidecarRunUnclearList{
		exportedList: *newExportedList[*SidecarRunUnclear](),
	}
}

// What the agent understood, in its own words: a model's text, whoever it says it speaks for.
type SidecarRunIntent struct {
	Goal string `json:"goal"`
	// what the person asked, and what done looks like
	Ask  string `json:"ask"`
	Done string `json:"done"`
	// the parts of the ask
	Asks *SidecarRunAskList `json:"asks"`
	// the least that meets Done, and how long it takes, 0 when not said
	FirstPass        *StringList `json:"first_pass"`
	FirstPassMinutes int         `json:"first_pass_minutes"`
	// after the first pass, and beside the ask
	Later   *SidecarRunFurtherList `json:"later"`
	Also    *SidecarRunFurtherList `json:"also"`
	Unclear *SidecarRunUnclearList `json:"unclear"`
}

// A later step that has not begun, which the person can move among the others.
type SidecarRunStep struct {
	StepId  string `json:"step_id"`
	Title   string `json:"title"`
	Minutes int    `json:"minutes"`
}

type SidecarRunStepList struct {
	exportedList[*SidecarRunStep]
}

func NewSidecarRunStepList() *SidecarRunStepList {
	return &SidecarRunStepList{
		exportedList: *newExportedList[*SidecarRunStep](),
	}
}

// A part of the first pass moved to later, to be done in time.
type SidecarRunCut struct {
	StepId string `json:"step_id"`
	Title  string `json:"title"`
	Why    string `json:"why"`
	// it can go back to the first pass
	CanMoveBack bool `json:"can_move_back"`
}

type SidecarRunCutList struct {
	exportedList[*SidecarRunCut]
}

func NewSidecarRunCutList() *SidecarRunCutList {
	return &SidecarRunCutList{
		exportedList: *newExportedList[*SidecarRunCut](),
	}
}

// A finished pass. The checks' and the review's texts are a tool's and a model's.
type SidecarRunResult struct {
	// a SidecarRunResult* value
	Kind     string `json:"kind"`
	AtMillis int64  `json:"at_millis"`
	Checks   string `json:"checks"`
	Detail   string `json:"detail"`
	Review   string `json:"review"`
}

type SidecarRunResultList struct {
	exportedList[*SidecarRunResult]
}

func NewSidecarRunResultList() *SidecarRunResultList {
	return &SidecarRunResultList{
		exportedList: *newExportedList[*SidecarRunResult](),
	}
}

// How busy one device the run uses is.
type SidecarRunHost struct {
	DeviceId string `json:"device_id"`
	// "" when not known
	Name            string `json:"name"`
	CpuPercent      int    `json:"cpu_percent"`
	MemoryUsedBytes int64  `json:"memory_used_bytes"`
	MemoryBytes     int64  `json:"memory_bytes"`
	// of its fullest disk, 0 for none
	DiskUsedBytes int64 `json:"disk_used_bytes"`
	DiskBytes     int64 `json:"disk_bytes"`
}

type SidecarRunHostList struct {
	exportedList[*SidecarRunHost]
}

func NewSidecarRunHostList() *SidecarRunHostList {
	return &SidecarRunHostList{
		exportedList: *newExportedList[*SidecarRunHost](),
	}
}

// The card of one run as it was read. Immutable.
type SidecarRunCard struct {
	RunId string `json:"run_id"`
	// of the deadline, for the person's changes
	Revision int64 `json:"revision"`
	// of the plan, 0 for none
	WorkRevision int64 `json:"work_revision"`
	AtMillis     int64 `json:"at_millis"`
	// a SidecarRun* phase, "" for one this build does not know
	Phase string `json:"phase"`
	// 0 for no deadline, and a SidecarRunDue* value
	DueMillis int64  `json:"due_millis"`
	DueFrom   string `json:"due_from"`
	// when the first pass was delivered, 0 while it is not
	ReadyMillis int64 `json:"ready_millis"`
	// whole minutes past the deadline, 0 when not overdue
	OverdueMinutes int `json:"overdue_minutes"`
	// how long the first pass still takes, and how far behind it is. 0 when not known
	RemainingMinutes int `json:"remaining_minutes"`
	BehindMinutes    int `json:"behind_minutes"`
	// the first pass's parts and those that passed their check, and the later ones and those kept
	FirstCount        int `json:"first_count"`
	FirstCheckedCount int `json:"first_checked_count"`
	LaterCount        int `json:"later_count"`
	LaterKeptCount    int `json:"later_kept_count"`
	// the parts work together, though not all of them are done
	SkeletonWorking bool `json:"skeleton_working"`
	// the person has seen the first pass
	Reviewed bool `json:"reviewed"`

	CanChangeDue bool `json:"can_change_due"`
	CanExtend    bool `json:"can_extend"`
	CanStop      bool `json:"can_stop"`
	CanReview    bool `json:"can_review"`

	// nil while the agent has said nothing of it
	Intent *SidecarRunIntent `json:"intent"`
	// the later steps that can be moved, in their order. The whole plan is the plan page's (T25)
	Movable *SidecarRunStepList   `json:"movable"`
	Cuts    *SidecarRunCutList    `json:"cuts"`
	Results *SidecarRunResultList `json:"results"`
	Hosts   *SidecarRunHostList   `json:"hosts"`
	// of them together, by their cores, in percent, -1 when there is none
	CpuPercent int `json:"cpu_percent"`
}

// What the run's card shows. Immutable. Version rises with every change.
type SidecarRunDeadlineSnapshot struct {
	Version int64 `json:"version"`
	// empty while the agent has no card
	Read    *SidecarReadState `json:"read"`
	AgentId string            `json:"agent_id"`
	// nil while there is none
	Card *SidecarRunCard `json:"card"`
	// the change under way, a SidecarRunAct* value or "". No other can be made
	Act string `json:"act"`
	// the last change that was not made and why, until the next one
	FailedAct    string `json:"failed_act"`
	FailedReason string `json:"failed_reason"`
}

type SidecarRunDeadlineListener interface {
	RunDeadlineChanged()
}

// One change to the run at revision. Exactly one of what follows.
type sidecarRunChange struct {
	runId         string
	revision      int64
	extendMinutes int
	dueMillis     int64
	noDue         bool
	stop          bool
	review        bool
	move          *sidecarRunMove
}

type sidecarRunMove struct {
	workRevision int64
	stepId       string
	// the step it goes before, "" for the last place
	beforeStepId string
	// back to the first pass
	back bool
}

// The change named another run or an older card than the run has.
var errSidecarRunChanged = errors.New("the run's card changed since it was shown")

// Where the card is. read answers nil for an agent with none.
type sidecarRunDeadlineSource interface {
	read(ctx context.Context, agentId string) (*SidecarRunCard, error)
	change(ctx context.Context, agentId string, change *sidecarRunChange) error
	// calls changed when agentId's card may have changed
	watch(agentId string, changed func()) Sub
}

type sidecarRunDeadlineState struct {
	read         sidecarRead
	agentId      string
	card         *SidecarRunCard
	act          string
	failedAct    string
	failedReason string
}

// The run card's controller. Safe for concurrent use.
type SidecarRunDeadlineViewController struct {
	*sidecarView[sidecarRunDeadlineState]
	source sidecarRunDeadlineSource

	// the rest is the view's goroutine's
	started bool
	// rises with each agent shown
	agentGeneration uint64
	// follows the agent's events
	watch Sub
	news  sidecarViewPace
	reads sidecarReader[sidecarRunDeadlineState, *SidecarRunCard]
	sends sidecarViewSends
	// a change is on its way, so the card is read once it was answered
	sending bool
}

// The card of the run of an agent of this device, SetAgent's. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenRunDeadlineViewController(api *Api) *SidecarRunDeadlineViewController {
	return newSidecarRunDeadlineViewController(self.ctx, newSidecarRunDeadlineSource(self), newSidecarViewMember(self, api), defaultSidecarViewSettings())
}

func newSidecarRunDeadlineViewController(
	ownerCtx context.Context,
	source sidecarRunDeadlineSource,
	member sidecarViewMember,
	settings *sidecarViewSettings,
) *SidecarRunDeadlineViewController {
	self := &SidecarRunDeadlineViewController{source: source}
	opening := sidecarRunDeadlineState{read: sidecarRead{answered: true, empty: true}}
	self.sidecarView = newSidecarView(ownerCtx, settings, opening, sidecarViewHooks[sidecarRunDeadlineState]{
		member: member,
		left: func(state *sidecarRunDeadlineState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			self.started = true
			self.follow()
		},
		stop: func() {
			if self.started {
				self.started = false
				self.unfollow()
			}
		},
	})
	self.reads = sidecarReader[sidecarRunDeadlineState, *SidecarRunCard]{
		view:   self.sidecarView,
		readOf: func(state *sidecarRunDeadlineState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*SidecarRunCard, error) {
			return self.source.read(ctx, self.current().agentId)
		},
		set: func(state *sidecarRunDeadlineState, card *SidecarRunCard) bool {
			state.card = card
			return card == nil
		},
		// a change the read was made after is over, whatever came of the read
		done: func(err error) {
			self.change(func(state *sidecarRunDeadlineState) {
				state.act = ""
				if state.read.hidden != "" {
					state.card = nil
				}
			})
		},
	}
	return self
}

func (self *SidecarRunDeadlineViewController) AddListener(listener SidecarRunDeadlineListener) Sub {
	return self.listen(listener.RunDeadlineChanged)
}

// All that is shown. The card is one small value, so it crosses whole.
func (self *SidecarRunDeadlineViewController) GetSnapshot() *SidecarRunDeadlineSnapshot {
	state, version, _ := self.since(0)
	return &SidecarRunDeadlineSnapshot{
		Version:      version,
		Read:         state.read.snapshot(),
		AgentId:      state.agentId,
		Card:         state.card,
		Act:          state.act,
		FailedAct:    state.failedAct,
		FailedReason: state.failedReason,
	}
}

// Shows the card of the agent's run, "" for no agent.
func (self *SidecarRunDeadlineViewController) SetAgent(agentId string) {
	agentId = idTextOf(agentId)
	self.do(func() {
		if self.current().agentId == agentId {
			return
		}
		self.unfollow()
		self.agentGeneration += 1
		self.sending = false
		self.reads.answeredAt = time.Time{}
		self.change(func(state *sidecarRunDeadlineState) {
			*state = sidecarRunDeadlineState{agentId: agentId}
			if agentId == "" {
				state.read.answer(true)
			}
		})
		if self.started {
			self.follow()
		}
	})
}

// Reads the card again, for the person's Retry.
func (self *SidecarRunDeadlineViewController) Retry() {
	self.do(func() {
		if self.current().agentId == "" || self.sending {
			return
		}
		self.reads.ask(true)
	})
}

// Makes the run due so many minutes later.
func (self *SidecarRunDeadlineViewController) Extend(runId string, revision int64, minutes int) {
	runId = idTextOf(runId)
	self.act(SidecarRunActExtend, runId, revision, func(card *SidecarRunCard) (*sidecarRunChange, string) {
		if !card.CanExtend || minutes <= 0 {
			return nil, SidecarRunActChanged
		}
		return &sidecarRunChange{extendMinutes: minutes}, ""
	})
}

// Sets when the run is due, in unix milliseconds.
func (self *SidecarRunDeadlineViewController) SetDue(runId string, revision int64, dueMillis int64) {
	runId = idTextOf(runId)
	self.act(SidecarRunActSetDue, runId, revision, func(card *SidecarRunCard) (*sidecarRunChange, string) {
		switch {
		case !card.CanChangeDue:
			return nil, SidecarRunActChanged
		case dueMillis <= card.AtMillis || dueMillis == card.DueMillis:
			return nil, SidecarRunActTimeInvalid
		}
		return &sidecarRunChange{dueMillis: dueMillis}, ""
	})
}

// Takes the deadline away.
func (self *SidecarRunDeadlineViewController) RemoveDue(runId string, revision int64) {
	runId = idTextOf(runId)
	self.act(SidecarRunActNoDue, runId, revision, func(card *SidecarRunCard) (*sidecarRunChange, string) {
		if !card.CanExtend {
			return nil, SidecarRunActChanged
		}
		return &sidecarRunChange{noDue: true}, ""
	})
}

// Stops the run now, with what it has.
func (self *SidecarRunDeadlineViewController) StopRun(runId string, revision int64) {
	runId = idTextOf(runId)
	self.act(SidecarRunActStop, runId, revision, func(card *SidecarRunCard) (*sidecarRunChange, string) {
		if !card.CanStop {
			return nil, SidecarRunActChanged
		}
		return &sidecarRunChange{stop: true}, ""
	})
}

// Says that the person has seen the first pass. It approves nothing.
func (self *SidecarRunDeadlineViewController) Review(runId string, revision int64) {
	runId = idTextOf(runId)
	self.act(SidecarRunActReview, runId, revision, func(card *SidecarRunCard) (*sidecarRunChange, string) {
		if !card.CanReview {
			return nil, SidecarRunActChanged
		}
		return &sidecarRunChange{review: true}, ""
	})
}

// Moves a step of Movable before another, or last with "".
func (self *SidecarRunDeadlineViewController) MoveStep(runId string, revision int64, stepId string, beforeStepId string) {
	runId = idTextOf(runId)
	self.act(SidecarRunActMoveStep, runId, revision, func(card *SidecarRunCard) (*sidecarRunChange, string) {
		at, before := -1, card.Movable.Len()
		for i, step := range card.Movable.getAll() {
			switch step.StepId {
			case stepId:
				at = i
			case beforeStepId:
				before = i
			}
		}
		if at < 0 || beforeStepId != "" && before == card.Movable.Len() || before == at+1 || stepId == beforeStepId {
			return nil, SidecarRunActChanged
		}
		return &sidecarRunChange{move: &sidecarRunMove{workRevision: card.WorkRevision, stepId: stepId, beforeStepId: beforeStepId}}, ""
	})
}

// Moves a cut back to the first pass.
func (self *SidecarRunDeadlineViewController) MoveBack(runId string, revision int64, stepId string) {
	runId = idTextOf(runId)
	self.act(SidecarRunActMoveBack, runId, revision, func(card *SidecarRunCard) (*sidecarRunChange, string) {
		for _, cut := range card.Cuts.getAll() {
			if cut.StepId == stepId && cut.CanMoveBack {
				return &sidecarRunChange{move: &sidecarRunMove{workRevision: card.WorkRevision, stepId: stepId, back: true}}, ""
			}
		}
		return nil, SidecarRunActChanged
	})
}

// Makes one change to the card the person saw, if it is the card now and no other change is under way. changeOf gives
// it, or why it cannot be made.
func (self *SidecarRunDeadlineViewController) act(
	act string,
	runId string,
	revision int64,
	changeOf func(card *SidecarRunCard) (change *sidecarRunChange, reason string),
) {
	self.do(func() {
		state := self.current()
		if state.act != "" || self.sending {
			return
		}
		card := state.card
		if card == nil || card.RunId != runId || card.Revision != revision {
			self.fail(act, SidecarRunActChanged)
			return
		}
		change, reason := changeOf(card)
		if change == nil {
			self.fail(act, reason)
			return
		}
		change.runId, change.revision = runId, revision
		// what is read now may be from before the change
		self.reads.drop()
		self.sending = true
		self.change(func(state *sidecarRunDeadlineState) {
			state.act = act
			state.failedAct = ""
			state.failedReason = ""
		})
		agentGeneration, agentId := self.agentGeneration, state.agentId
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.change(ctx, agentId, change)
		}, func(_ bool, err error) {
			if agentGeneration != self.agentGeneration {
				return
			}
			self.sending = false
			switch {
			case err == nil:
			case errors.Is(err, errSidecarRunChanged):
				self.fail(act, SidecarRunActChanged)
			case sidecarIsOffline(err):
				self.fail(act, SidecarRunActOffline)
			default:
				self.fail(act, SidecarRunActFailed)
			}
			if self.started {
				self.reads.ask(false)
				return
			}
			self.change(func(state *sidecarRunDeadlineState) { state.act = "" })
		})
	})
}

func (self *SidecarRunDeadlineViewController) fail(act string, reason string) {
	self.change(func(state *sidecarRunDeadlineState) {
		state.failedAct = act
		state.failedReason = reason
	})
}

// Follows the agent and reads its card, in that order, so that no change falls between them.
func (self *SidecarRunDeadlineViewController) follow() {
	state := self.current()
	if state.agentId == "" {
		return
	}
	agentGeneration := self.agentGeneration
	self.watch = self.source.watch(state.agentId, func() {
		self.do(func() {
			if self.started && agentGeneration == self.agentGeneration {
				self.changed()
			}
		})
	})
	if !self.sending {
		self.reads.ask(false)
	}
}

func (self *SidecarRunDeadlineViewController) unfollow() {
	if self.watch != nil {
		self.watch.Close()
		self.watch = nil
	}
	self.reads.drop()
}

// The card may have changed. While a change is sent it is not read: it is once that was answered.
func (self *SidecarRunDeadlineViewController) changed() {
	sidecarViewPaced(self.sidecarView, &self.news, func() {
		if self.started && !self.sending {
			self.reads.ask(false)
		}
	})
}
