//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_plan.go -- the plan of one run (DESIGN-UI T25 to T27), read from the
// Harness's report of it: the goal, its steps in the order and groups shown, and
// what one report changed from the one before.
//
// A plan is the program's claim. It is checked, since it can be from another
// device: one that contradicts itself is unavailable, never a shorter plan.

import (
	"math"
	"reflect"
	"slices"
	"strconv"
	"time"
)

// Where a step is shown (SidecarPlanStep.Group). A plan of 12 steps or fewer is
// one group, in the plan's order. Keep these untyped so gomobile exports them on
// every app platform.
const (
	SidecarPlanAll = "all"
	// at work, then blocked
	SidecarPlanNow = "now"
	// the next to do
	SidecarPlanNext = "next"
	// the rest, which a narrow screen folds
	SidecarPlanTodo    = "todo"
	SidecarPlanFailed  = "failed"
	SidecarPlanDone    = "done"
	SidecarPlanSkipped = "skipped"
	// of a state this version does not know
	SidecarPlanUnknown = "unknown"
)

const (
	// how many of the steps to do are shown before the rest
	sidecarPlanNextCount = 3
	// the most items a step lists
	sidecarPlanItemCount = 10000
)

// How many of a step's items, or of a goal's steps, are in each state.
// Immutable.
type SidecarPlanCounts struct {
	Todo    int64 `json:"todo"`
	Doing   int64 `json:"doing"`
	Blocked int64 `json:"blocked"`
	Done    int64 `json:"done"`
	Failed  int64 `json:"failed"`
	Skipped int64 `json:"skipped"`
}

// The counts of an object, false when one is not a count or they are more
// together than a plan can have.
func newSidecarPlanCounts(object sidecarJsonObject) (*SidecarPlanCounts, bool) {
	counts := &SidecarPlanCounts{}
	total := int64(0)
	for name, count := range map[string]*int64{
		SidecarWorkStepTodo: &counts.Todo, SidecarWorkStepDoing: &counts.Doing, SidecarWorkStepBlocked: &counts.Blocked,
		SidecarWorkStepDone: &counts.Done, SidecarWorkStepFailed: &counts.Failed, SidecarWorkStepSkipped: &counts.Skipped,
	} {
		// a count of none is left out
		if len(object[name]) == 0 {
			continue
		}
		value, ok := object.count(name)
		if !ok || sidecarPlanItemCount < value {
			return nil, false
		}
		*count = value
		total += value
	}
	return counts, total <= sidecarPlanItemCount
}

func (self *SidecarPlanCounts) finished() int64 {
	return self.Done + self.Failed + self.Skipped
}

func (self *SidecarPlanCounts) all() int64 {
	return self.finished() + self.Todo + self.Doing + self.Blocked
}

// The count of one SidecarWorkStep* state.
func (self *SidecarPlanCounts) of(state string) int64 {
	switch state {
	case SidecarWorkStepTodo:
		return self.Todo
	case SidecarWorkStepDoing:
		return self.Doing
	case SidecarWorkStepBlocked:
		return self.Blocked
	case SidecarWorkStepDone:
		return self.Done
	case SidecarWorkStepFailed:
		return self.Failed
	case SidecarWorkStepSkipped:
		return self.Skipped
	}
	return 0
}

// One step. Immutable: a step that did not change is the same value in the next
// snapshot.
type SidecarPlanStep struct {
	Key string `json:"key"`
	// rises when what is below changes
	Version int64 `json:"version"`
	// a SidecarPlan* group
	Group string `json:"group"`
	// its place in the plan, from 1, which other steps name it by
	Number int `json:"number"`
	// a SidecarWorkStep* value
	State string `json:"state"`
	// the program's own words, untrusted; "" for a title that was cut
	Title string `json:"title"`
	Note  string `json:"note"`

	// the numbers of the steps it needs first
	After *IntList `json:"after"`
	// it is on the chain of steps that sets when the plan ends
	Critical bool `json:"critical"`
	// the title of the failed step that blocks it, untrusted, "" for none
	BlockedBy string `json:"blocked_by"`

	// with a deadline: it is for after the first pass, it is part of the
	// skeleton, and the program's estimate; 0 for none
	Later           bool  `json:"later"`
	Skeleton        bool  `json:"skeleton"`
	EstimateMinutes int64 `json:"estimate_minutes"`

	// how much of it is finished, from 0 to 1
	Fraction float64 `json:"fraction"`
	// a batch's or its items' numbers, the failed and skipped with the finished
	HasCount bool  `json:"has_count"`
	Finished int64 `json:"finished"`
	Total    int64 `json:"total"`
	// the program's word for what a batch counts, untrusted
	Unit string `json:"unit"`
	// it has named items, by state: the step opens them (OpenStep)
	HasItems bool               `json:"has_items"`
	Items    *SidecarPlanCounts `json:"items"`

	// the ids of the steps in After
	afterIds []string
}

type SidecarPlanStepList struct {
	exportedList[*SidecarPlanStep]
}

func NewSidecarPlanStepList() *SidecarPlanStepList {
	return &SidecarPlanStepList{
		exportedList: *newExportedList[*SidecarPlanStep](),
	}
}

type SidecarPlanGroup struct {
	// a SidecarPlan* group
	Id    string `json:"id"`
	Count int    `json:"count"`
}

type SidecarPlanGroupList struct {
	exportedList[*SidecarPlanGroup]
}

func NewSidecarPlanGroupList() *SidecarPlanGroupList {
	return &SidecarPlanGroupList{
		exportedList: *newExportedList[*SidecarPlanGroup](),
	}
}

// A plan as one report has it.
type sidecarPlan struct {
	goal         string
	goalRevision int64
	openEnded    bool
	// in the plan's order
	steps []*SidecarPlanStep
	// the report was cut to size: so many steps are left out
	truncated    bool
	omittedCount int64
	added        int64
}

// Whether each step is there with its title.
func (self *sidecarPlan) whole() bool {
	return !self.truncated && self.omittedCount == 0 &&
		!slices.ContainsFunc(self.steps, func(step *SidecarPlanStep) bool { return step.Title == "" })
}

func newSidecarPlanStep(object sidecarJsonObject, number int) *SidecarPlanStep {
	step := &SidecarPlanStep{Version: 1, Number: number, Title: object.shownText("title"), Note: object.shownText("note"), After: NewIntList(), Items: &SidecarPlanCounts{}}
	step.Key, _ = object.text("id")
	step.State, _ = object.text("state")
	if step.Key == "" || step.State == "" || !object.linesFit("after") {
		return nil
	}
	step.afterIds = object.shownLines("after")
	switch step.State {
	case SidecarWorkStepTodo, SidecarWorkStepDoing, SidecarWorkStepBlocked, SidecarWorkStepDone, SidecarWorkStepFailed, SidecarWorkStepSkipped:
	default:
		step.State = SidecarWorkStepUnknown
	}
	pass, _ := object.text("pass")
	step.Later = pass == "later"
	step.Skeleton = object.flag("skeleton")
	step.EstimateMinutes, _ = object.count("estimate")

	if items := object.object("items"); items.has("known") && items.has("counts") {
		known, knownRead := items.count("known")
		total, totalRead := items.count("total")
		counts, countsRead := newSidecarPlanCounts(items.object("counts"))
		if !knownRead || !totalRead || !countsRead || total < known || counts.all() != known {
			return nil
		}
		step.HasItems = true
		step.Items = counts
		step.setCount(counts.finished(), total)
	} else if count := object.object("count"); count != nil {
		done, doneRead := count.count("done")
		total, totalRead := count.count("total")
		if !doneRead || !totalRead || total < done {
			return nil
		}
		step.Unit = count.shownText("unit")
		step.setCount(done, total)
	}
	switch step.State {
	case SidecarWorkStepDone, SidecarWorkStepFailed, SidecarWorkStepSkipped:
		step.Fraction = 1
	}
	return step
}

func (self *SidecarPlanStep) setCount(finished int64, total int64) {
	if total <= 0 {
		return
	}
	self.HasCount = true
	self.Finished = finished
	self.Total = total
	self.Fraction = min(float64(finished)/float64(total), 1)
}

// The plan of a report (sidecar.AgentWorkSnapshot), false for one that
// contradicts itself.
func newSidecarPlan(object sidecarJsonObject, revision int64) (*sidecarPlan, bool) {
	plan := &sidecarPlan{
		goal: object.shownText("goal"), openEnded: object.flag("open_ended"), truncated: object.flag("truncated"),
	}
	planRevision, revisionRead := object.count("revision")
	var goalRead bool
	plan.goalRevision, goalRead = object.count("goal_revision")
	plan.omittedCount, _ = object.count("omitted_steps")
	steps, stepsRead := object.wholeObjects("steps")
	if plan.goal == "" || !revisionRead || planRevision != revision || !goalRead || plan.goalRevision == 0 || revision < plan.goalRevision ||
		!stepsRead || sidecarWorkStepCount < len(steps) {
		return nil, false
	}
	numbers := map[string]int{}
	for i, one := range steps {
		step := newSidecarPlanStep(one, i+1)
		if step == nil || numbers[step.Key] != 0 {
			return nil, false
		}
		numbers[step.Key] = step.Number
		plan.steps = append(plan.steps, step)
	}

	graph := object.object("graph")
	critical := graph.shownLines("critical_path")
	blockedBy := graph.object("blocked_by")
	for _, step := range plan.steps {
		for _, id := range step.afterIds {
			// a step can name one that was cut
			if number := numbers[id]; number != 0 && !slices.Contains(step.After.getAll(), number) {
				step.After.Add(number)
			}
		}
		step.Critical = slices.Contains(critical, step.Key)
		if id, ok := blockedBy.text(step.Key); ok && numbers[id] != 0 {
			step.BlockedBy = plan.steps[numbers[id]-1].Title
		}
	}

	// the program says it in two places, and must say the same
	progress := object.object("progress")
	plan.added, _ = object.count("added")
	if added, ok := progress.count("added"); ok && plan.added != added && object.has("added") || plan.openEnded || int64(len(plan.steps)) < plan.added {
		plan.added = 0
	}
	return plan, true
}

// The one step at work that counts its way through a batch, for the words beside
// the plan's own numbers; "" for none, or for more than one.
func (self *sidecarPlan) batchKey() string {
	key := ""
	for _, step := range self.steps {
		if step.State == SidecarWorkStepDoing && step.HasCount && step.Title != "" {
			if key != "" {
				return ""
			}
			key = step.Key
		}
	}
	return key
}

// The steps as the bar's pieces need them.
func (self *sidecarPlan) barSteps() []sidecarWorkStep {
	steps := []sidecarWorkStep{}
	for _, step := range self.steps {
		one := sidecarWorkStep{state: step.State}
		if one.open() {
			one.hasFraction = step.HasCount
			one.fraction = step.Fraction
		}
		steps = append(steps, one)
	}
	return steps
}

// The steps in the order shown, with their groups. A step the app holds that
// did not change stays the same value.
func (self *sidecarPlan) shown(held []*SidecarPlanStep) ([]*SidecarPlanStep, *SidecarPlanGroupList) {
	groups := NewSidecarPlanGroupList()
	order := []string{SidecarPlanAll}
	groupOf := func(step *SidecarPlanStep) string { return SidecarPlanAll }
	if sidecarWorkSegmentCount < len(self.steps) {
		order = []string{SidecarPlanNow, SidecarPlanNext, SidecarPlanTodo, SidecarPlanFailed, SidecarPlanDone, SidecarPlanSkipped, SidecarPlanUnknown}
		nextCount := 0
		groupOf = func(step *SidecarPlanStep) string {
			switch step.State {
			case SidecarWorkStepDoing, SidecarWorkStepBlocked:
				return SidecarPlanNow
			case SidecarWorkStepTodo:
				if nextCount < sidecarPlanNextCount {
					nextCount += 1
					return SidecarPlanNext
				}
				return SidecarPlanTodo
			case SidecarWorkStepFailed:
				return SidecarPlanFailed
			case SidecarWorkStepDone:
				return SidecarPlanDone
			case SidecarWorkStepSkipped:
				return SidecarPlanSkipped
			}
			return SidecarPlanUnknown
		}
	}
	grouped := map[string][]*SidecarPlanStep{}
	for _, step := range self.steps {
		one := *step
		one.Group = groupOf(step)
		if i := slices.IndexFunc(held, func(heldStep *SidecarPlanStep) bool { return heldStep.Key == one.Key }); 0 <= i {
			one.Version = held[i].Version
			if reflect.DeepEqual(&one, held[i]) {
				grouped[one.Group] = append(grouped[one.Group], held[i])
				continue
			}
			one.Version += 1
		}
		grouped[one.Group] = append(grouped[one.Group], &one)
	}
	// blocked after those at work
	slices.SortStableFunc(grouped[SidecarPlanNow], func(a *SidecarPlanStep, b *SidecarPlanStep) int {
		return sidecarPlanNowOrder(a) - sidecarPlanNowOrder(b)
	})
	steps := []*SidecarPlanStep{}
	for _, id := range order {
		if 0 < len(grouped[id]) {
			groups.Add(&SidecarPlanGroup{Id: id, Count: len(grouped[id])})
			steps = append(steps, grouped[id]...)
		}
	}
	return steps, groups
}

func sidecarPlanNowOrder(step *SidecarPlanStep) int {
	if step.State == SidecarWorkStepBlocked {
		return 1
	}
	return 0
}

// What one report changed, as its card in the run says it (T26). Immutable.
type SidecarPlanChange struct {
	// its run and revision, so it is made once
	Key      string `json:"key"`
	Revision int64  `json:"revision"`
	// when this device read it, in unix milliseconds
	AtMillis int64 `json:"at_millis"`
	// the program's words for the goal, untrusted; NewGoal when this report set
	// it, and then no count below is
	Goal    string `json:"goal"`
	NewGoal bool   `json:"new_goal"`
	// how many steps came to each state, and into and out of the plan. All 0:
	// the plan was updated in words, counts or order
	Done    int `json:"done"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	Blocked int `json:"blocked"`
	Added   int `json:"added"`
	Removed int `json:"removed"`
	// how many steps run at once; 0 when it is not more than one
	RunningCount int `json:"running_count"`
	// the whole plan as a checklist, else only the steps that changed
	Whole bool                 `json:"whole"`
	Steps *SidecarPlanStepList `json:"steps"`
	// those a screen reader names
	ChangedKeys *StringList `json:"changed_keys"`
}

type SidecarPlanChangeList struct {
	exportedList[*SidecarPlanChange]
}

func NewSidecarPlanChangeList() *SidecarPlanChangeList {
	return &SidecarPlanChangeList{
		exportedList: *newExportedList[*SidecarPlanChange](),
	}
}

// Whether two reports say the same of a step. What follows from the other steps
// does not count.
func (self *SidecarPlanStep) sameReport(other *SidecarPlanStep) bool {
	said := func(step SidecarPlanStep) SidecarPlanStep {
		step.Version = 0
		step.Group = ""
		step.Number = 0
		step.After = nil
		step.Critical = false
		step.BlockedBy = ""
		return step
	}
	a, b := said(*self), said(*other)
	return reflect.DeepEqual(&a, &b)
}

// The steps in both plans whose place among those changed.
func sidecarPlanMoved(before *sidecarPlan, now *sidecarPlan) map[string]bool {
	keysIn := func(plan *sidecarPlan, other *sidecarPlan) []string {
		keys := []string{}
		for _, step := range plan.steps {
			if slices.ContainsFunc(other.steps, func(one *SidecarPlanStep) bool { return one.Key == step.Key }) {
				keys = append(keys, step.Key)
			}
		}
		return keys
	}
	keptBefore, keptNow := keysIn(before, now), keysIn(now, before)
	moved := map[string]bool{}
	for i, key := range keptNow {
		moved[key] = keptBefore[i] != key
	}
	return moved
}

// The card of the report now of run, at revision, whose report before was
// before, nil where the run had no plan. The caller has both in a row: what
// changed over a gap is not known. Nil when there is nothing to show: the plan
// was cleared, was cut, or says the same.
func newSidecarPlanChange(run string, revision int64, before *sidecarPlan, now *sidecarPlan, at time.Time) *SidecarPlanChange {
	if now == nil || !now.whole() || len(now.steps) == 0 {
		return nil
	}
	change := &SidecarPlanChange{
		Key: run + "/" + strconv.FormatInt(revision, 10), Revision: revision, AtMillis: at.UnixMilli(), Goal: now.goal,
		Whole: len(now.steps) <= sidecarWorkSegmentCount, Steps: NewSidecarPlanStepList(), ChangedKeys: NewStringList(),
	}
	change.NewGoal = before == nil || before.goalRevision != now.goalRevision
	var moved map[string]bool
	if !change.NewGoal {
		moved = sidecarPlanMoved(before, now)
		for _, held := range before.steps {
			if _, kept := moved[held.Key]; !kept {
				change.Removed += 1
			}
		}
	}
	runningCount := 0
	for _, step := range now.steps {
		if step.State == SidecarWorkStepDoing {
			runningCount += 1
		}
		changed := change.NewGoal
		if !change.NewGoal {
			i := slices.IndexFunc(before.steps, func(held *SidecarPlanStep) bool { return held.Key == step.Key })
			if i < 0 {
				// a step new to the plan counts as added alone
				change.Added += 1
				changed = true
			} else {
				held := before.steps[i]
				changed = moved[step.Key] || !held.sameReport(step)
				if held.State != step.State {
					switch step.State {
					case SidecarWorkStepDone:
						change.Done += 1
					case SidecarWorkStepFailed:
						change.Failed += 1
					case SidecarWorkStepSkipped:
						change.Skipped += 1
					case SidecarWorkStepBlocked:
						change.Blocked += 1
					}
				}
			}
		}
		if changed {
			change.ChangedKeys.Add(step.Key)
		}
		if changed || change.Whole {
			change.Steps.Add(step)
		}
	}
	if change.ChangedKeys.Len() == 0 && change.Removed == 0 {
		return nil
	}
	if 1 < runningCount {
		change.RunningCount = runningCount
	}
	return change
}

// A report of one agent's run (the Work state), with its numbers.
type sidecarPlanReport struct {
	revision         int64
	progressRevision int64
	sampledAtMillis  int64
	// nil for no plan
	plan   *sidecarPlan
	status *SidecarWorkStatus
	// when the status shows more with no word from the source, zero for never
	changesAt time.Time
	// what the status was made from
	progress sidecarJsonObject
	activity sidecarJsonObject

	needsYouKind string
	needsYouKey  string
	holds        []*SidecarPlanHold
}

// A call or a job the run holds open without waiting on it.
type SidecarPlanHold struct {
	Key string `json:"key"`
	// a call that was set aside until an approval, else a job that runs on
	Parked bool `json:"parked"`
	// the tool, and what it waits on, untrusted
	Tool string `json:"tool"`
	On   string `json:"on"`
}

type SidecarPlanHoldList struct {
	exportedList[*SidecarPlanHold]
}

func NewSidecarPlanHoldList() *SidecarPlanHoldList {
	return &SidecarPlanHoldList{
		exportedList: *newExportedList[*SidecarPlanHold](),
	}
}

// A state of the run agent runs, false for one that is not of it or contradicts
// itself.
func newSidecarPlanReport(object sidecarJsonObject, agent string, run string, now time.Time) (*sidecarPlanReport, bool) {
	report := &sidecarPlanReport{progress: object.object("progress"), activity: object.object("activity")}
	reportAgent, _ := object.id("agent")
	reportRun, _ := object.id("run")
	var revisionRead, progressRead bool
	report.revision, revisionRead = object.count("revision")
	report.progressRevision, progressRead = object.count("progress_revision")
	if reportAgent != agent || reportRun != run || !revisionRead || !progressRead || len(object["work"]) == 0 {
		return nil, false
	}
	if work := object.object("work"); work != nil {
		var ok bool
		if report.plan, ok = newSidecarPlan(work, report.revision); !ok {
			return nil, false
		}
		if report.progress == nil {
			report.progress = work.object("progress")
		}
	} else if !object.null("work") {
		return nil, false
	}
	if report.progress.has("sampled_at") {
		var ok bool
		if report.sampledAtMillis, ok = report.progress.millis("sampled_at"); !ok {
			return nil, false
		}
	}
	report.setStatus(now)

	oldest := report.activity.object("oldest")
	report.needsYouKind, _ = oldest.text("kind")
	report.needsYouKey, _ = oldest.text("id")
	for _, one := range object.objects("parked") {
		key, _ := one.id("parked")
		// one that ended is told by its call
		if outcome, _ := one.text("outcome"); key != "" && (outcome == "" || outcome == "changed") {
			report.hold(&SidecarPlanHold{Key: key, Parked: true, Tool: one.shownText("tool"), On: one.shownText("waiting_on")})
		}
	}
	for _, one := range object.objects("jobs") {
		if key, _ := one.text("job"); key != "" {
			report.hold(&SidecarPlanHold{Key: key, Tool: one.shownText("tool")})
		}
	}
	return report, true
}

func (self *sidecarPlanReport) hold(hold *SidecarPlanHold) {
	if hold.Tool != "" && !slices.ContainsFunc(self.holds, func(held *SidecarPlanHold) bool { return held.Key == hold.Key }) {
		self.holds = append(self.holds, hold)
	}
}

// Works the numbers out as they are at now.
func (self *sidecarPlanReport) setStatus(now time.Time) {
	status := newSidecarWorkStatus(SidecarWorkRun)
	self.status = status
	self.changesAt = time.Time{}
	kind, _ := self.progress.text("kind")
	if (self.plan == nil) == (kind == SidecarWorkKindNoGoal) {
		progress := self.progress
		var steps []sidecarWorkStep
		if self.plan != nil {
			// the report has the goal in the plan alone
			progress = sidecarJsonObject{}
			for name, value := range self.progress {
				progress[name] = value
			}
			progress.setText("goal", self.plan.goal)
			if self.plan.whole() {
				steps = self.plan.barSteps()
			}
		}
		status.setProgress(progress, steps)
		status.Added = 0
		if self.plan != nil && status.Kind == SidecarWorkKindSteps {
			status.Added = self.plan.added
		}
	}
	if outcome, ended := self.progress.text("ended"); ended {
		status.TimeLeftSeconds = 0
		switch outcome {
		case SidecarWorkOutcomeDone, SidecarWorkOutcomeStopped, SidecarWorkOutcomeFailed, SidecarWorkOutcomeEnded:
			status.Outcome = outcome
			return
		}
	}
	self.changesAt = status.setActivity(self.activity, now)
	if busy, _ := self.activity.text("busy"); busy == "blocked" {
		// an agent's own word for waiting, which a program's status does not have
		status.Activity = SidecarWorkActivityWaiting
	}
}

func sidecarPlanRevision(work sidecarJsonObject) int64 {
	revision, _ := work.count("revision")
	return revision
}

// The state of a program's run, from its page (sidecar.ProgramPage), as the
// Harness of the device that runs it would tell it, with no agent named. A page
// shows the newest run at work, else the newest: one with nothing at work that
// shows another says that this run is over. A page of another run at work, or
// with no plan to read, is a state nothing can be read from.
func sidecarProgramPlanState(page sidecarJsonObject, runId string, revision int64) []byte {
	status := page.object("status")
	progress := status.object("progress")
	kind, _ := progress.text("kind")
	state := sidecarJsonObject{}
	state.setText("run", runId)
	shownRunId, ok := status.id("run")
	if ok && shownRunId != runId || status.null("run") {
		if runningCount, countRead := status.count("runs_running"); status.null("run") || countRead && runningCount == 0 {
			state["closed"] = []byte("true")
			return state.encode()
		}
		return []byte("{}")
	}
	if !ok || progress == nil || !page.has("work") && kind != SidecarWorkKindNoGoal {
		return []byte("{}")
	}
	state["work"] = []byte("null")
	if page.has("work") {
		state["work"] = page["work"]
	}
	state["revision"] = strconv.AppendInt(nil, revision, 10)
	state["progress_revision"] = []byte("0")
	state["progress"] = status["progress"]
	// the numbers of what it does are the status's own
	state["activity"] = status.encode()
	return state.encode()
}

// Whether this report is no older than held: one of the same revisions sampled
// earlier came late.
func (self *sidecarPlanReport) follows(held *sidecarPlanReport) bool {
	if held == nil || self.revision != held.revision {
		return held == nil || held.revision < self.revision
	}
	if self.progressRevision != held.progressRevision {
		return held.progressRevision < self.progressRevision
	}
	return self.sampledAtMillis == 0 || held.sampledAtMillis <= self.sampledAtMillis
}

// One of a step's named items. Immutable.
type SidecarPlanItem struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarWorkStep* value
	State string `json:"state"`
	// the program's own words, untrusted
	Name string `json:"name"`
	Note string `json:"note"`
}

func (self *SidecarPlanItem) rowKey() string {
	return self.Key
}

func (self *SidecarPlanItem) rowVersion() *int64 {
	return &self.Version
}

type SidecarPlanItemList struct {
	exportedList[*SidecarPlanItem]
}

func NewSidecarPlanItemList() *SidecarPlanItemList {
	return &SidecarPlanItemList{
		exportedList: *newExportedList[*SidecarPlanItem](),
	}
}

// An earlier goal of the run, with how its steps stood as it closed. Immutable.
type SidecarPlanGoal struct {
	Key string `json:"key"`
	// the program's own words, untrusted
	Goal string `json:"goal"`
	// in unix milliseconds
	ClosedAtMillis int64              `json:"closed_at_millis"`
	Counts         *SidecarPlanCounts `json:"counts"`
}

type SidecarPlanGoalList struct {
	exportedList[*SidecarPlanGoal]
}

func NewSidecarPlanGoalList() *SidecarPlanGoalList {
	return &SidecarPlanGoalList{
		exportedList: *newExportedList[*SidecarPlanGoal](),
	}
}

// A page of earlier goals (sidecar.HarnessWorkEarlierReply), newest first, each
// before the goal of revision before; and the revision the next page is before,
// 0 for no more. False for one that is out of order.
func newSidecarPlanGoals(encoded []byte, before int64) (goals []*SidecarPlanGoal, next int64, ok bool) {
	object := newSidecarJsonObject(encoded)
	objects, whole := object.wholeObjects("goals")
	if object == nil || !whole {
		return nil, 0, false
	}
	if before == 0 {
		before = math.MaxInt64
	}
	for _, one := range objects {
		revision, revisionRead := one.count("goal_revision")
		closedAt, closedRead := one.millis("closed_at")
		counts, countsRead := newSidecarPlanCounts(one.object("counts"))
		goal := &SidecarPlanGoal{Key: strconv.FormatInt(revision, 10), Goal: one.shownText("goal"), ClosedAtMillis: closedAt, Counts: counts}
		if !revisionRead || revision == 0 || before <= revision || !closedRead || !countsRead || goal.Goal == "" {
			return nil, 0, false
		}
		before = revision
		goals = append(goals, goal)
	}
	next, _ = object.count("next_before")
	if object.has("next_before") && (len(goals) == 0 || next != before) {
		return nil, 0, false
	}
	return goals, next, true
}

// A cell of the strip over a step's items: one, or a run of them in the order of
// the list. Immutable.
type SidecarPlanCell struct {
	// a SidecarWorkStep* value: the most urgent among its items
	State string `json:"state"`
	Count int64  `json:"count"`
}

type SidecarPlanCellList struct {
	exportedList[*SidecarPlanCell]
}

func NewSidecarPlanCellList() *SidecarPlanCellList {
	return &SidecarPlanCellList{
		exportedList: *newExportedList[*SidecarPlanCell](),
	}
}
