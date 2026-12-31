//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_plan_view_controller.go -- one run's plan (DESIGN-UI T25 to T27): its
// bar and words, its steps, what each report changed, its earlier goals, and the
// items of the step that is open. One controller serves the bar in the run, the
// cards there and the plan's own page. Another run is another controller.
//
//   - The source tells the run's state whole, each time. One older than what is
//     held, or of another run, is dropped.
//   - A card of a change is made only from two reports in a row, or the first
//     one. What changed over a gap is not known, so it is not said.
//   - Items are read a page at a time as the list nears its end, never the whole
//     list.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

// The tunables of a plan.
type sidecarPlanSettings struct {
	// The changes kept, for the cards of a run: more than are on a screen, and a
	// bound for a run that reports for days.
	ChangeCount int
	// How long a search waits for the next letter. A person types about five a
	// second.
	SearchDelay time.Duration
	Items       *sidecarListSettings
}

func defaultSidecarPlanSettings() *sidecarPlanSettings {
	items := defaultSidecarListSettings()
	// The core's own page. A smaller one would read the same page again for its
	// second half.
	items.PageRowCount = 100
	items.RowLimit = 400
	// A batch can finish many items a second, and each refresh reads what is
	// held again.
	items.RefreshInterval = 2 * time.Second
	return &sidecarPlanSettings{
		ChangeCount: 50,
		SearchDelay: 250 * time.Millisecond,
		Items:       items,
	}
}

// Where a run's plan comes from. Reads run off the view's goroutine.
type sidecarPlanSource interface {
	sidecarViewMember
	// tells the run's state as it stands, then at each change, one at a time on
	// any goroutine; last, that it closed. An error says that the state can't be read
	// now, and a state can still follow it
	follow(told func(encoded []byte, err error)) (Sub, error)
	// a page of a step's items (sidecar.HarnessWorkItemPage), of the goal of
	// goalRevision alone
	items(ctx context.Context, goalRevision int64, query []byte) ([]byte, error)
	// the goals before the one of revision before, 0 for the newest
	earlierGoals(ctx context.Context, before int64) ([]byte, error)
}

type SidecarPlanListener interface {
	PlanChanged()
}

// The items of the step that is open. Immutable.
type SidecarPlanItems struct {
	StepKey string            `json:"step_key"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarWorkStep* state to show alone, "" for all; and a name's part
	State  string `json:"state"`
	Search string `json:"search"`
	// the whole of the items that match, at most as many cells as SetItemsCellCount
	// said: empty until they are read, and where an older daemon has none
	Cells *SidecarPlanCellList `json:"cells"`
	// the cell whose items the list shows alone, -1 for all
	Cell int64              `json:"cell"`
	List *SidecarListWindow `json:"list"`
	// what the list's splices take from the version the app holds
	Rows *SidecarPlanItemList `json:"rows"`
	// another device runs it, and holds the names: the step's counts still stand
	Elsewhere bool `json:"elsewhere"`
}

// What the plan's screens draw. Immutable.
type SidecarPlanSnapshot struct {
	Version int64             `json:"version"`
	Agent   string            `json:"agent"`
	Run     string            `json:"run"`
	Read    *SidecarReadState `json:"read"`

	// the goal, the bar, the words' numbers and the dot
	Status *SidecarWorkStatus `json:"status"`
	// a SidecarSize* value, by the steps
	Size string `json:"size"`
	// false with no goal reported, which is not a plan of no steps
	HasPlan      bool  `json:"has_plan"`
	GoalRevision int64 `json:"goal_revision"`
	// the step whose own numbers stand beside the plan's, "" for none
	BatchKey string `json:"batch_key"`
	// in the order shown, group by group
	Steps  *SidecarPlanStepList  `json:"steps"`
	Groups *SidecarPlanGroupList `json:"groups"`
	// so many steps were left out of a report cut to size
	Truncated    bool  `json:"truncated"`
	OmittedCount int64 `json:"omitted_count"`

	// the oldest thing that waits for the person, for a tap on Needs you: its
	// kind and its own id, "" for none
	NeedsYouKind string `json:"needs_you_kind"`
	NeedsYouKey  string `json:"needs_you_key"`
	// calls set aside and jobs running on
	Holds *SidecarPlanHoldList `json:"holds"`

	// the run is over; EndUnknown when nothing says how
	Closed     bool `json:"closed"`
	EndUnknown bool `json:"end_unknown"`

	// oldest first, each once by its key
	Changes *SidecarPlanChangeList `json:"changes"`

	// the earlier goals read so far, newest first, whether there may be more,
	// and a SidecarList* state of reading them
	EarlierGoals *SidecarPlanGoalList `json:"earlier_goals"`
	HasEarlier   bool                 `json:"has_earlier"`
	EarlierRead  string               `json:"earlier_read"`

	// nil with no step open
	Items *SidecarPlanItems `json:"items"`
}

// The snapshot's state. Immutable.
type sidecarPlanState struct {
	read         sidecarRead
	status       *SidecarWorkStatus
	hasPlan      bool
	goalRevision int64
	batchKey     string
	steps        []*SidecarPlanStep
	groups       *SidecarPlanGroupList
	truncated    bool
	omittedCount int64
	needsYouKind string
	needsYouKey  string
	holds        []*SidecarPlanHold
	closed       bool
	endUnknown   bool
	changes      []*SidecarPlanChange

	earlier      []*SidecarPlanGoal
	earlierEnded bool
	earlierRead  string

	stepKey     string
	itemsRead   sidecarRead
	itemsState  string
	itemsSearch string
	itemsCells  []*SidecarPlanCell
	// -1 for none
	itemsCell int
	items     sidecarWindow[SidecarPlanItem]
}

type SidecarPlanViewController struct {
	*sidecarView[sidecarPlanState]
	source   sidecarPlanSource
	settings *sidecarPlanSettings
	agent    string
	run      string

	// what the source tells is of the last follow
	following   Sub
	followCount int
	// the last report taken
	report *sidecarPlanReport
	// where the next page of earlier goals begins
	earlierBefore int64

	items       *sidecarList[sidecarPlanState, SidecarPlanItem]
	itemsSource *sidecarPlanItemsSource
	// how many cells fit where the app draws them
	cellCount int

	ticks    sidecarViewAsks
	searches sidecarViewAsks
	earliers sidecarViewAsks
}

// Opens the plan of the run a program shows (SidecarProgramRow.RunId), for the
// member signed in to api. The agent is not named, and the items are read on the
// device that runs it.
func (self *Sidecar) OpenProgramPlanViewController(api *Api, programId string, runId string) *SidecarPlanViewController {
	programId = idTextOf(programId)
	runId = idTextOf(runId)
	return newSidecarPlanViewController(self.ctx, newSidecarProgramPlanSource(self, api, programId, runId), "", runId, defaultSidecarViewSettings(), defaultSidecarPlanSettings())
}

func newSidecarPlanViewController(
	ownerCtx context.Context,
	source sidecarPlanSource,
	agent string,
	run string,
	viewSettings *sidecarViewSettings,
	settings *sidecarPlanSettings,
) *SidecarPlanViewController {
	self := &SidecarPlanViewController{
		source:      source,
		settings:    settings,
		agent:       agent,
		run:         run,
		itemsSource: &sidecarPlanItemsSource{source: source},
	}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarPlanState{status: newSidecarWorkStatus(SidecarWorkLoading), itemsCell: -1}, sidecarViewHooks[sidecarPlanState]{
		member: source,
		left: func(state *sidecarPlanState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
	})
	self.items = newSidecarList(self.sidecarView, sidecarListConfig[sidecarPlanState, SidecarPlanItem]{
		source:   self.itemsSource,
		settings: settings.Items,
		windowOf: func(state *sidecarPlanState) *sidecarWindow[SidecarPlanItem] { return &state.items },
		readOf:   func(state *sidecarPlanState) *sidecarRead { return &state.itemsRead },
		// the first item stands where a mailbox has its newest
		compare:     func(a *SidecarPlanItem, b *SidecarPlanItem) int { return strings.Compare(b.Key, a.Key) },
		newestFirst: true,
		setFacts: func(state *sidecarPlanState, facts any) {
			state.itemsCells = facts.([]*SidecarPlanCell)
			state.itemsCell = min(state.itemsCell, len(state.itemsCells)-1)
		},
	})
	return self
}

func (self *SidecarPlanViewController) AddListener(listener SidecarPlanListener) Sub {
	return self.listen(listener.PlanChanged)
}

func (self *SidecarPlanViewController) GetSnapshot() *SidecarPlanSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot, with only the items that changed since the version held.
func (self *SidecarPlanViewController) GetSnapshotSince(version int64) *SidecarPlanSnapshot {
	state, nowVersion, held := self.since(version)
	snapshot := &SidecarPlanSnapshot{
		Version:      nowVersion,
		Agent:        self.agent,
		Run:          self.run,
		Read:         state.read.snapshot(),
		Status:       state.status,
		Size:         sidecarSizeOf(len(state.steps)),
		HasPlan:      state.hasPlan,
		GoalRevision: state.goalRevision,
		BatchKey:     state.batchKey,
		Steps:        NewSidecarPlanStepList(),
		Groups:       state.groups,
		Truncated:    state.truncated,
		OmittedCount: state.omittedCount,
		NeedsYouKind: state.needsYouKind,
		NeedsYouKey:  state.needsYouKey,
		Holds:        NewSidecarPlanHoldList(),
		Closed:       state.closed,
		EndUnknown:   state.endUnknown,
		Changes:      NewSidecarPlanChangeList(),
		EarlierGoals: NewSidecarPlanGoalList(),
		HasEarlier:   state.hasPlan && !state.earlierEnded,
		EarlierRead:  state.earlierRead,
	}
	if snapshot.EarlierRead == "" {
		snapshot.EarlierRead = SidecarListIdle
	}
	if snapshot.Groups == nil {
		snapshot.Groups = NewSidecarPlanGroupList()
	}
	snapshot.Steps.addAll(state.steps...)
	snapshot.Holds.addAll(state.holds...)
	snapshot.Changes.addAll(state.changes...)
	snapshot.EarlierGoals.addAll(state.earlier...)
	if state.stepKey != "" {
		var heldItems *sidecarWindow[SidecarPlanItem]
		if held != nil && held.stepKey == state.stepKey {
			heldItems = &held.items
		}
		snapshot.Items = &SidecarPlanItems{
			StepKey: state.stepKey, Read: state.itemsRead.snapshot(), State: state.itemsState, Search: state.itemsSearch, Cells: NewSidecarPlanCellList(), Cell: int64(state.itemsCell),
			Rows: NewSidecarPlanItemList(),
		}
		snapshot.Items.Cells.addAll(state.itemsCells...)
		snapshot.Items.Elsewhere = snapshot.Items.Read.ErrorId == sidecarPlanItemsElsewhere
		snapshot.Items.List = sidecarListWindowOf(&state.items, heldItems, func(row *SidecarPlanItem) {
			snapshot.Items.Rows.Add(row)
		})
	}
	return snapshot
}

func (self *SidecarPlanViewController) start() {
	state := self.current()
	if state.earlierRead == SidecarListLoading {
		// a Stop ended it
		self.change(func(state *sidecarPlanState) {
			state.earlierRead = ""
		})
	}
	if state.stepKey != "" {
		self.readItems(0)
	}
	if !state.closed {
		// nothing more is told of a run that is over
		self.follow(false)
	}
}

// Reads a plan that could not be read again.
func (self *SidecarPlanViewController) Refresh() {
	self.do(func() {
		if state := self.current(); state.read.failed && !state.closed {
			self.follow(true)
		}
	})
}

func (self *SidecarPlanViewController) follow(asked bool) {
	self.change(func(state *sidecarPlanState) {
		state.read.begin(asked)
	})
	if self.following != nil {
		self.following.Close()
	}
	self.followCount += 1
	followCount := self.followCount
	sub, err := self.source.follow(func(encoded []byte, err error) {
		self.do(func() {
			switch {
			case followCount != self.followCount:
				// one that was replaced says nothing more
			case err == nil:
				self.told(encoded)
			case !self.current().closed && self.checkMember():
				self.fail(err)
			}
		})
	})
	if err != nil {
		self.fail(err)
		return
	}
	self.following = newSub(sync.OnceFunc(sub.Close))
	self.keep(self.following)
}

func (self *SidecarPlanViewController) fail(err error) {
	self.change(func(state *sidecarPlanState) {
		if state.read.fail(err, time.Time{}) || !state.read.answered {
			state.status = newSidecarWorkStatus(SidecarWorkUnavailable)
			state.steps = nil
			state.groups = nil
			state.hasPlan = false
		}
	})
}

// The source said something of the run.
func (self *SidecarPlanViewController) told(encoded []byte) {
	if self.current().closed || !self.checkMember() {
		return
	}
	object := newSidecarJsonObject(encoded)
	if object.flag("closed") {
		agent, _ := object.id("agent")
		run, _ := object.id("run")
		if agent == self.agent && run == self.run {
			self.closeRun(object.flag("final_state_available"))
		}
		return
	}
	now := time.Now()
	report, ok := newSidecarPlanReport(object, self.agent, self.run, now)
	if !ok {
		// what is held stands: it was right, and this says nothing
		self.fail(&sidecarReadError{})
		return
	}
	if !report.follows(self.report) {
		return
	}
	before := self.report
	self.report = report
	self.show(before, now)
}

// The run is over. What it last said stays, with how it ended if it said so.
func (self *SidecarPlanViewController) closeRun(final bool) {
	self.ticks.drop()
	self.change(func(state *sidecarPlanState) {
		status := *state.status
		if status.State == SidecarWorkLoading {
			status = *newSidecarWorkStatus(SidecarWorkUnavailable)
		}
		status.Activity = SidecarWorkActivityUnknown
		status.ActivityText = ""
		status.LastActiveAtMillis = 0
		status.RunningCount = 0
		status.NeedsYou = 0
		status.TimeLeftSeconds = 0
		status.Waits = NewSidecarWorkWaitList()
		state.status = &status
		state.closed = true
		state.endUnknown = !final || status.Outcome == SidecarWorkOutcomeNone
		state.needsYouKind = ""
		state.needsYouKey = ""
		state.holds = nil
		state.read.answer(!state.hasPlan)
	})
}

// Shows the report held, which came after before.
func (self *SidecarPlanViewController) show(before *sidecarPlanReport, now time.Time) {
	report := self.report
	var change *SidecarPlanChange
	switch {
	case before != nil && report.revision == before.revision+1:
		change = newSidecarPlanChange(self.run, report.revision, before.plan, report.plan, now)
	case (before == nil || before.revision < report.revision) && report.revision == 1:
		change = newSidecarPlanChange(self.run, report.revision, nil, report.plan, now)
	}
	goalRevision := self.current().goalRevision
	self.change(func(state *sidecarPlanState) {
		plan := report.plan
		sidecarReadAnswered(state, func(state *sidecarPlanState) *sidecarRead { return &state.read }, now, func() bool {
			state.status = report.status
			state.needsYouKind = report.needsYouKind
			state.needsYouKey = report.needsYouKey
			state.holds = report.holds
			if change != nil {
				state.changes = append(state.changes[max(len(state.changes)-self.settings.ChangeCount+1, 0):len(state.changes):len(state.changes)], change)
			}
			state.hasPlan = plan != nil
			if plan == nil {
				state.goalRevision = 0
				state.batchKey = ""
				state.steps = nil
				state.groups = nil
				state.truncated = false
				state.omittedCount = 0
			} else {
				if state.goalRevision != plan.goalRevision {
					// the goal before is an earlier one now
					state.earlier = nil
					state.earlierEnded = false
					state.earlierRead = ""
				}
				state.goalRevision = plan.goalRevision
				state.batchKey = ""
				if report.status.Kind == SidecarWorkKindSteps && plan.whole() {
					state.batchKey = plan.batchKey()
				}
				state.steps, state.groups = plan.shown(state.steps)
				state.truncated = plan.truncated
				state.omittedCount = plan.omittedCount
			}
			return plan == nil
		})
	})
	self.tick()
	state := self.current()
	switch {
	case state.stepKey == "":
	case state.goalRevision != goalRevision || state.step(state.stepKey) == nil:
		// another goal can have a step of the same name
		self.closeStep()
	case before != nil && before.revision != report.revision:
		self.itemsSource.forget()
		self.items.refresh(false)
	}
}

func (self *sidecarPlanState) step(key string) *SidecarPlanStep {
	for _, step := range self.steps {
		if step.Key == key && step.HasItems {
			return step
		}
	}
	return nil
}

// Works the numbers out again as a wait's first minute ends.
func (self *SidecarPlanViewController) tick() {
	report := self.report
	if report.changesAt.IsZero() {
		self.ticks.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.ticks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(report.changesAt))
	}, func(_ bool, err error) {
		if err == nil && self.report == report {
			report.setStatus(time.Now())
			self.change(func(state *sidecarPlanState) {
				state.status = report.status
			})
			self.tick()
		}
	})
}

// Reads the goals before those held.
func (self *SidecarPlanViewController) LoadEarlier() {
	self.do(func() {
		state := self.current()
		if !state.hasPlan || state.earlierEnded || self.earliers.asking() {
			return
		}
		goalRevision := state.goalRevision
		before := int64(0)
		if 0 < len(state.earlier) {
			before = self.earlierBefore
		}
		self.change(func(state *sidecarPlanState) {
			state.earlierRead = SidecarListLoading
		})
		type answer struct {
			goals []*SidecarPlanGoal
			next  int64
		}
		sidecarViewAsk(self.sidecarView, &self.earliers, func(ctx context.Context) (*answer, error) {
			encoded, err := self.source.earlierGoals(ctx, before)
			if err != nil {
				return nil, err
			}
			goals, next, ok := newSidecarPlanGoals(encoded, before)
			if !ok {
				return nil, &sidecarReadError{}
			}
			return &answer{goals: goals, next: next}, nil
		}, func(answer *answer, err error) {
			if self.current().goalRevision != goalRevision {
				return
			}
			self.change(func(state *sidecarPlanState) {
				if err != nil {
					state.earlierRead = SidecarListFailed
					return
				}
				state.earlierRead = ""
				state.earlier = append(state.earlier[:len(state.earlier):len(state.earlier)], answer.goals...)
				state.earlierEnded = answer.next == 0
			})
			if err == nil {
				self.earlierBefore = answer.next
			}
		})
	})
}

// Opens the items of a step that has them.
func (self *SidecarPlanViewController) OpenStep(key string) {
	self.do(func() {
		if state := self.current(); state.stepKey != key && state.step(key) != nil {
			self.openItems(key, "", "", -1, 0)
		}
	})
}

func (self *SidecarPlanViewController) CloseStep() {
	self.do(self.closeStep)
}

func (self *SidecarPlanViewController) closeStep() {
	self.searches.drop()
	self.items.asks.drop()
	self.change(func(state *sidecarPlanState) {
		state.stepKey = ""
		state.itemsState = ""
		state.itemsSearch = ""
		state.itemsCells = nil
		state.itemsCell = -1
		state.items = sidecarWindow[SidecarPlanItem]{}
		state.itemsRead = sidecarRead{}
	})
}

// Shows the open step's items of one SidecarWorkStep* state, "" for all.
func (self *SidecarPlanViewController) SetItemsState(itemsState string) {
	self.do(func() {
		state := self.current()
		known := itemsState == "" || (&SidecarPlanCounts{Todo: 1, Doing: 1, Blocked: 1, Done: 1, Failed: 1, Skipped: 1}).of(itemsState) == 1
		if state.stepKey != "" && state.itemsState != itemsState && known {
			self.openItems(state.stepKey, itemsState, state.itemsSearch, -1, 0)
		}
	})
}

// Shows the open step's items with a part of their name, as it is typed.
func (self *SidecarPlanViewController) SetItemsSearch(search string) {
	self.do(func() {
		if state := self.current(); state.stepKey != "" && state.itemsSearch != search {
			self.openItems(state.stepKey, state.itemsState, search, -1, self.settings.SearchDelay)
		}
	})
}

// Shows one cell's items alone, by its place in the strip, and all of them with
// -1.
func (self *SidecarPlanViewController) SetItemsCell(cell int64) {
	self.do(func() {
		state := self.current()
		if state.stepKey != "" && state.itemsCell != int(cell) && -1 <= cell && cell < int64(len(state.itemsCells)) {
			self.openItems(state.stepKey, state.itemsState, state.itemsSearch, int(cell), 0)
		}
	})
}

// How many cells the strip has room for, as the app lays it out. With none said
// there is no strip.
func (self *SidecarPlanViewController) SetItemsCellCount(count int64) {
	self.do(func() {
		cellCount := int(min(max(count, 0), int64(self.settings.Items.PageRowCount)))
		if self.cellCount == cellCount {
			return
		}
		self.cellCount = cellCount
		state := self.current()
		switch {
		case state.stepKey == "":
		case 0 <= state.itemsCell:
			// the cells are other ones now
			self.openItems(state.stepKey, state.itemsState, state.itemsSearch, -1, 0)
		case state.itemsRead.answered:
			// the list keeps its place
			self.setItemsQuery()
			self.items.refresh(false)
		default:
			self.readItems(0)
		}
	})
}

// Shows the items of a step, or of one cell of them, read after wait.
func (self *SidecarPlanViewController) openItems(key string, itemsState string, search string, cell int, wait time.Duration) {
	self.change(func(state *sidecarPlanState) {
		if state.stepKey != key || state.itemsState != itemsState {
			state.itemsCells = nil
		}
		state.itemsCell = cell
		if state.stepKey != key || wait == 0 {
			// under a search the rows stay until the next ones come
			state.items = sidecarWindow[SidecarPlanItem]{}
			state.itemsRead = sidecarRead{}
		}
		state.stepKey = key
		state.itemsState = itemsState
		state.itemsSearch = search
	})
	self.readItems(wait)
}

// Reads the first of the items the state asks for, after wait.
func (self *SidecarPlanViewController) readItems(wait time.Duration) {
	sidecarViewAsk(self.sidecarView, &self.searches, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, wait)
	}, func(_ bool, err error) {
		if err == nil {
			self.setItemsQuery()
			self.items.openNewest()
		}
	})
}

// What the next read of the items asks for.
func (self *SidecarPlanViewController) setItemsQuery() {
	state := self.current()
	self.itemsSource.set(&sidecarPlanItemsQuery{
		goalRevision: state.goalRevision,
		step:         state.stepKey,
		state:        state.itemsState,
		search:       strings.TrimSpace(state.itemsSearch),
		cell:         state.itemsCell,
		cellCount:    self.cellCount,
	})
}

// Reads more items: the ones after those held, or the ones before that left the
// window.
func (self *SidecarPlanViewController) LoadNextItems() {
	self.do(self.items.loadOlder)
}

func (self *SidecarPlanViewController) LoadPreviousItems() {
	self.do(self.items.loadNewer)
}

// Reads the open step's items again.
func (self *SidecarPlanViewController) RefreshItems() {
	self.do(func() {
		if self.current().stepKey != "" {
			self.items.refresh(true)
		}
	})
}

// Whether the first item is in view, so the list holds on to its start.
func (self *SidecarPlanViewController) SetItemsAtStart(atStart bool) {
	self.do(func() {
		self.items.setAtNewest(atStart)
	})
}

// The read's ErrorId when this device's Harness does not have the run open, and no open
// thread has its session: another device or an enclave runs it, or it is over. The plan
// is then unavailable, or no longer of now where the thread told it before.
const SidecarPlanRunNotHere = "run_not_here"

// The read's ErrorId when an open thread has the session of a run on another device or in
// an enclave, which did not say whether there is a plan: one of an earlier version says it
// when the plan changes next.
const SidecarPlanNotKnown = "not_known"

// The id of the refusal when another device runs the plan and holds the items
// (sidecar.ErrProgramItemsElsewhere).
const sidecarPlanItemsElsewhere = "items_elsewhere"

// A step's items as pages in the order of their ids, for a list that asks from a
// row, over a core that hands a cursor forward. Safe for concurrent use.
type sidecarPlanItemsSource struct {
	source sidecarPlanSource

	stateLock sync.Mutex
	query     *sidecarPlanItemsQuery
	// an older daemon refuses to be asked for cells
	noCells bool
}

// What is asked for, and where the pages read so far begin.
type sidecarPlanItemsQuery struct {
	goalRevision int64
	step         string
	state        string
	search       string
	// the one cell to page, -1 for the whole list, and how many cells to ask for
	cell      int
	cellCount int
	pages     []sidecarPlanItemsPage
}

type sidecarPlanItemsPage struct {
	// "" for the first
	cursor string
	// the last item before it, "" for none
	after string
	// how many items of the one cell are from here on, 0 for the whole list
	left int
}

func (self *sidecarPlanItemsSource) set(query *sidecarPlanItemsQuery) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.query = query
}

// Lets the cursors go: they are of one state of the list.
func (self *sidecarPlanItemsSource) forget() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.query != nil {
		query := *self.query
		query.pages = nil
		self.query = &query
	}
}

// The query now, with its pages for the caller to add to.
func (self *sidecarPlanItemsSource) current() (*sidecarPlanItemsQuery, []sidecarPlanItemsPage) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.query == nil {
		return nil, nil
	}
	return self.query, append([]sidecarPlanItemsPage{}, self.query.pages...)
}

func (self *sidecarPlanItemsSource) keep(query *sidecarPlanItemsQuery, pages []sidecarPlanItemsPage) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.query == query {
		query.pages = pages
	}
}

func (self *sidecarPlanItemsSource) readPage(ctx context.Context, request *sidecarPageRequest[SidecarPlanItem]) (*sidecarPage[SidecarPlanItem], error) {
	query, pages := self.current()
	if query == nil {
		return nil, &sidecarReadError{}
	}
	page, pages, err := self.walk(ctx, query, pages, request)
	var readError *sidecarReadError
	refused := errors.As(err, &readError) && readError.state != ""
	if err != nil && ctx.Err() == nil && 1 < len(pages) && !refused {
		// the list may have changed since the cursors came: find the place again
		page, pages, err = self.walk(ctx, query, nil, request)
	}
	if err != nil {
		return nil, err
	}
	self.keep(query, pages)
	return page, nil
}

// Reads the pages the request needs, from the nearest one whose start is known.
func (self *sidecarPlanItemsSource) walk(
	ctx context.Context,
	query *sidecarPlanItemsQuery,
	pages []sidecarPlanItemsPage,
	request *sidecarPageRequest[SidecarPlanItem],
) (*sidecarPage[SidecarPlanItem], []sidecarPlanItemsPage, error) {
	result := &sidecarPage[SidecarPlanItem]{}
	if len(pages) == 0 {
		first := sidecarPlanItemsPage{}
		if 0 <= query.cell {
			// the cell is where the list as it is now has it
			answer, err := self.readAt(ctx, query, first)
			if err != nil {
				return nil, nil, err
			}
			if 0 < len(answer.cells) {
				first = answer.cellPages[min(query.cell, len(answer.cells)-1)]
			}
			result.facts = answer.cells
		}
		pages = []sidecarPlanItemsPage{first}
	}
	// the first item stands where the newest row would, so older is onward
	onward := request.older
	at := 0
	if request.from != nil {
		for at+1 < len(pages) && pages[at+1].after <= request.from.Key {
			at += 1
		}
	} else if !onward {
		at = len(pages) - 1
	}
	wanted := func(item *SidecarPlanItem) bool {
		switch {
		case request.from == nil:
			return true
		case item.Key == request.from.Key:
			return request.inclusive
		}
		return onward == (request.from.Key < item.Key)
	}

	next := func() (rows []*SidecarPlanItem, ended bool, err error) {
		answer, err := self.readAt(ctx, query, pages[at])
		if err != nil {
			return nil, false, err
		}
		result.totalCount = answer.count
		if 0 < pages[0].left {
			result.totalCount = pages[0].left
		}
		if answer.cells != nil {
			result.facts = answer.cells
		}
		if answer.cursor != "" && at+1 == len(pages) {
			next := sidecarPlanItemsPage{cursor: answer.cursor, after: answer.items[len(answer.items)-1].Key}
			if 0 < pages[at].left {
				next.left = pages[at].left - len(answer.items)
			}
			pages = append(pages, next)
		}
		for _, item := range answer.items {
			if wanted(item) {
				rows = append(rows, item)
			}
		}
		return rows, answer.cursor == "", nil
	}
	if onward {
		for {
			rows, ended, err := next()
			if err != nil {
				return nil, pages, err
			}
			result.rows = append(result.rows, rows...)
			if request.rowCount <= len(result.rows) || ended {
				result.more = request.rowCount < len(result.rows) || !ended
				result.rows = result.rows[:min(len(result.rows), request.rowCount)]
				return result, pages, nil
			}
			at += 1
		}
	}
	// back from the row, which may be past the last page whose start is known
	for {
		rows, ended, err := next()
		if err != nil {
			return nil, pages, err
		}
		if ended || request.from != nil && request.from.Key <= pages[at+1].after {
			result.rows = rows
			break
		}
		at += 1
	}
	for len(result.rows) < request.rowCount && 0 < at {
		at -= 1
		rows, _, err := next()
		if err != nil {
			return nil, pages, err
		}
		result.rows = append(rows, result.rows...)
	}
	result.more = 0 < at || request.rowCount < len(result.rows)
	result.rows = result.rows[max(len(result.rows)-request.rowCount, 0):]
	return result, pages, nil
}

// One page of the core's, checked.
type sidecarPlanItemsAnswer struct {
	items []*SidecarPlanItem
	// of the next page, "" at the end
	cursor string
	// how many the whole list has, 0 when that is not known
	count int
	// the whole list, with the page each cell begins; nil when not asked for
	cells     []*SidecarPlanCell
	cellPages []sidecarPlanItemsPage
}

func (self *sidecarPlanItemsSource) readAt(ctx context.Context, query *sidecarPlanItemsQuery, page sidecarPlanItemsPage) (*sidecarPlanItemsAnswer, error) {
	asked := map[string]any{"step": query.step}
	for name, value := range map[string]string{"state": query.state, "search": query.search, "cursor": page.cursor} {
		if value != "" {
			asked[name] = value
		}
	}
	// the first page of the list says them, whichever page is shown
	asksCells := 0 < query.cellCount && page == sidecarPlanItemsPage{} && !self.hasNoCells()
	if asksCells {
		asked["cells"] = query.cellCount
	}
	read := func() ([]byte, error) {
		encodedQuery, err := json.Marshal(asked)
		if err != nil {
			return nil, err
		}
		return self.source.items(ctx, query.goalRevision, encodedQuery)
	}
	encoded, err := read()
	var readError *sidecarReadError
	if err != nil && asksCells && ctx.Err() == nil && !(errors.As(err, &readError) && readError.state != "") {
		delete(asked, "cells")
		if encoded, err = read(); err == nil {
			self.setNoCells()
		}
	}
	if err != nil {
		return nil, err
	}
	object := newSidecarJsonObject(encoded)
	summary := object.object("summary")
	known, knownRead := summary.count("known")
	total, totalRead := summary.count("total")
	counts, countsRead := newSidecarPlanCounts(summary.object("counts"))
	objects, itemsRead := object.wholeObjects("items")
	cursor, _ := object.text("cursor")
	if !knownRead || !totalRead || !countsRead || !itemsRead || total < known || counts.all() != known ||
		cursor != "" && (len(objects) == 0 || cursor == page.cursor) {
		return nil, &sidecarReadError{}
	}
	answer := &sidecarPlanItemsAnswer{cursor: cursor}
	after := page.after
	for _, one := range objects {
		item := &SidecarPlanItem{Name: one.shownText("name"), Note: one.shownText("note")}
		item.Key, _ = one.text("id")
		item.State, _ = one.text("state")
		// in the order of their ids, so none comes twice
		if item.Key <= after || item.Name == "" || counts.of(item.State) == 0 || query.state != "" && item.State != query.state {
			return nil, &sidecarReadError{}
		}
		after = item.Key
		answer.items = append(answer.items, item)
	}
	switch {
	case query.search != "":
	case query.state != "":
		answer.count = int(counts.of(query.state))
	default:
		answer.count = int(known)
	}
	if asksCells {
		if err := answer.setCells(object, counts); err != nil {
			return nil, err
		}
	}
	if 0 < page.left {
		if page.left <= len(answer.items) {
			answer.items, answer.cursor = answer.items[:page.left], ""
		} else if answer.cursor == "" {
			return nil, &sidecarReadError{}
		}
	}
	return answer, nil
}

// The cells of a page. They are of the whole list, so their items add up to it.
func (self *sidecarPlanItemsAnswer) setCells(object sidecarJsonObject, counts *SidecarPlanCounts) error {
	objects, ok := object.wholeObjects("cells")
	if !ok {
		return &sidecarReadError{}
	}
	self.cells = []*SidecarPlanCell{}
	if len(objects) == 0 {
		// none to show, or an older daemon that didn't say
		return nil
	}
	sum := 0
	for i, one := range objects {
		cell := &SidecarPlanCell{}
		cell.State, _ = one.text("state")
		cell.Count, _ = one.count("count")
		cursor, _ := one.text("cursor")
		if counts.of(cell.State) == 0 || cell.Count < 1 || (cursor == "") != (i == 0) {
			return &sidecarReadError{}
		}
		sum += int(cell.Count)
		self.cells = append(self.cells, cell)
		self.cellPages = append(self.cellPages, sidecarPlanItemsPage{cursor: cursor, left: int(cell.Count)})
	}
	if self.count != 0 && self.count != sum {
		return &sidecarReadError{}
	}
	return nil
}

func (self *sidecarPlanItemsSource) hasNoCells() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.noCells
}

func (self *sidecarPlanItemsSource) setNoCells() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.noCells = true
}
