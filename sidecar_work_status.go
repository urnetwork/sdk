//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_work_status.go -- how far along a program or an agent is, and
// whether it is doing anything right now (DESIGN-UI, "Program progress and
// activity"), worked out once for every screen that shows it: the program list
// and page, the session, the agents' cards and the desktop menus.
//
// The program reports its progress and the Harness measures its activity, so
// the two are checked apart. Counts that contradict each other are no
// progress, never a zero or "No goal". The apps draw the bar and the dot, and
// write the words from the numbers here.

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// The version of the core's status object read here (sidecar.ProgramStatusVersion).
const sidecarWorkStatusVersion = 1

// What a status shows (SidecarWorkStatus.State). Keep these untyped so gomobile
// exports them on every app platform.
const (
	// not read yet
	SidecarWorkLoading = "loading"
	// it could not be read, or not by this version
	SidecarWorkUnavailable = "unavailable"
	// the program has not run
	SidecarWorkNoRuns = "no_runs"
	// a run is shown: Outcome is empty while it goes on
	SidecarWorkRun = "run"
)

// What the progress counts (SidecarWorkStatus.Kind).
const (
	// the progress could not be read, or contradicts itself
	SidecarWorkKindUnknown = ""
	// Finished of Total steps
	SidecarWorkKindSteps = "steps"
	// Finished of Total of a batch, in Unit where that is set
	SidecarWorkKindCount = "count"
	// a goal with no end
	SidecarWorkKindOpenEnded = "open_ended"
	// no goal was set
	SidecarWorkKindNoGoal = "none"
)

// How the bar is drawn (SidecarWorkStatus.Bar).
const (
	SidecarWorkBarNone = "none"
	// one bar: Fraction in all, FailedFraction of it at its end in the error
	// color
	SidecarWorkBarFilled = "filled"
	// one piece for each step, in Segments
	SidecarWorkBarSegments = "segments"
	// striped, and never moving
	SidecarWorkBarStriped = "striped"
)

// What it is doing (SidecarWorkStatus.Activity).
const (
	// not known, which is neither idle nor offline
	SidecarWorkActivityUnknown = ""
	// the only state that moves
	SidecarWorkActivityWorking = "working"
	SidecarWorkActivityWaiting = "waiting"
	SidecarWorkActivityIdle    = "idle"
	SidecarWorkActivityOffline = "offline"
)

// How a run ended (SidecarWorkStatus.Outcome).
const (
	SidecarWorkOutcomeNone = ""
	SidecarWorkOutcomeDone = "done"
	// the person stopped it
	SidecarWorkOutcomeStopped = "stopped"
	SidecarWorkOutcomeFailed  = "failed"
	// it ended with steps left open
	SidecarWorkOutcomeEnded = "ended"
)

// A step's state (SidecarWorkSegment.State).
const (
	SidecarWorkStepTodo    = "todo"
	SidecarWorkStepDoing   = "doing"
	SidecarWorkStepBlocked = "blocked"
	SidecarWorkStepDone    = "done"
	SidecarWorkStepFailed  = "failed"
	SidecarWorkStepSkipped = "skipped"
	// a state this version does not know
	SidecarWorkStepUnknown = "unknown"
)

const (
	// The most steps whose bar has a piece for each.
	sidecarWorkSegmentCount = 12
	// The most steps a plan holds.
	sidecarWorkStepCount = 100
	// A wait shows once it has lasted this long.
	sidecarWorkWaitShown = time.Minute
	// Two shares of a whole this near are one: a fraction crosses JSON.
	sidecarWorkShareError = 1e-9
)

// One step's piece of the bar.
type SidecarWorkSegment struct {
	// a SidecarWorkStep* value
	State string `json:"state"`
	// how much of the piece is filled, from 0 to 1
	Fraction float64 `json:"fraction"`
}

type SidecarWorkSegmentList struct {
	exportedList[*SidecarWorkSegment]
}

func NewSidecarWorkSegmentList() *SidecarWorkSegmentList {
	return &SidecarWorkSegmentList{
		exportedList: *newExportedList[*SidecarWorkSegment](),
	}
}

// Something the work has waited on for a minute or more.
type SidecarWorkWait struct {
	Key string `json:"key"`
	// person, approval, job, agent, provider, store, session, device, key or
	// host, or a cause a later core adds
	Cause string `json:"cause"`
	// what it waits on, in the Harness's words
	On string `json:"on"`
	// when it began, in unix milliseconds
	StartedAtMillis int64 `json:"started_at_millis"`
}

type SidecarWorkWaitList struct {
	exportedList[*SidecarWorkWait]
}

func NewSidecarWorkWaitList() *SidecarWorkWaitList {
	return &SidecarWorkWaitList{
		exportedList: *newExportedList[*SidecarWorkWait](),
	}
}

// Progress and activity, ready to draw. Immutable.
type SidecarWorkStatus struct {
	// a SidecarWorkLoading, SidecarWorkUnavailable, SidecarWorkNoRuns or
	// SidecarWorkRun value: every other field is empty for the first three
	State string `json:"state"`

	// the program's own words for its goal, untrusted; "" with no goal
	Goal string `json:"goal"`
	// a SidecarWorkKind* value
	Kind string `json:"kind"`
	// steps and count: how many are finished, the failed and skipped with them
	Finished int64 `json:"finished"`
	Total    int64 `json:"total"`
	Failed   int64 `json:"failed"`
	// count: the program's own word for what it counts, untrusted; "" for none
	Unit string `json:"unit"`
	// steps: how many the program added since its plan's start
	Added int64 `json:"added"`
	// open ended: open steps, and those finished in the last 24 hours
	HasOpen    bool  `json:"has_open"`
	Open       int64 `json:"open"`
	HasDone24h bool  `json:"has_done_24h"`
	Done24h    int64 `json:"done_24h"`
	// no goal: its agents at work
	HasAgentsRunning bool  `json:"has_agents_running"`
	AgentsRunning    int64 `json:"agents_running"`
	// the guess of the time left, in seconds; 0 for no guess
	TimeLeftSeconds int64 `json:"time_left_seconds"`

	// a SidecarWorkBar* value
	Bar            string                  `json:"bar"`
	Fraction       float64                 `json:"fraction"`
	FailedFraction float64                 `json:"failed_fraction"`
	Segments       *SidecarWorkSegmentList `json:"segments"`

	// a SidecarWorkOutcome* value: the run is over, and nothing below is set
	Outcome string `json:"outcome"`

	// a SidecarWorkActivity* value
	Activity string `json:"activity"`
	// the Harness's line of what happens now, such as "running go test";
	// untrusted, "" for none
	ActivityText string `json:"activity_text"`
	// idle and offline: when it was last active or seen, in unix milliseconds;
	// 0 when not known
	LastActiveAtMillis int64 `json:"last_active_at_millis"`
	// how many things run at once; 0 when not known
	RunningCount int64 `json:"running_count"`
	// what it has waited on for a minute or more, the oldest first
	Waits *SidecarWorkWaitList `json:"waits"`
	// how many things wait for the person; 0 for none
	NeedsYou int64 `json:"needs_you"`
	// how many of its devices can't be reached
	DevicesOffline int64 `json:"devices_offline"`
	// how many runs go on beside the one shown
	ExtraRuns int64 `json:"extra_runs"`
}

func newSidecarWorkStatus(state string) *SidecarWorkStatus {
	return &SidecarWorkStatus{
		State:    state,
		Bar:      SidecarWorkBarNone,
		Segments: NewSidecarWorkSegmentList(),
		Waits:    NewSidecarWorkWaitList(),
	}
}

// A program's status and the run it shows.
type sidecarProgramStatus struct {
	programId string
	// the run shown, "" for none
	runId  string
	status *SidecarWorkStatus
	// when the status shows more with no word from the core, as a wait's first
	// minute ends; zero for never
	changesAt time.Time
	// the object read, for the status at changesAt; nil without one
	object sidecarJsonObject
}

// The same status at a later time.
func (self *sidecarProgramStatus) at(now time.Time) *sidecarProgramStatus {
	if self.object == nil {
		return self
	}
	return newSidecarProgramStatus(self.object, now)
}

// One status object of the core (sidecar.ProgramStatus) at now; nil when it
// names no program.
func newSidecarProgramStatus(object sidecarJsonObject, now time.Time) *sidecarProgramStatus {
	programId, ok := object.id("program")
	if !ok {
		return nil
	}
	program := &sidecarProgramStatus{
		programId: programId,
		status:    newSidecarWorkStatus(SidecarWorkUnavailable),
	}
	version, ok := object.integer("v")
	if !ok || version != sidecarWorkStatusVersion {
		return program
	}
	if object.null("run") {
		program.status.State = SidecarWorkNoRuns
		return program
	}
	runId, ok := object.id("run")
	if !ok {
		return program
	}
	progress := object.object("progress")
	runsRunning, runsRead := object.count("runs_running")
	outcome, ended := progress.text("ended")
	// an entry agent's plan can end while the run's other agents work on. The
	// run goes on then, its bar where the plan ended
	if ended && (!runsRead || runsRunning == 0) {
		switch outcome {
		case SidecarWorkOutcomeDone, SidecarWorkOutcomeStopped, SidecarWorkOutcomeFailed, SidecarWorkOutcomeEnded:
		default:
			return program
		}
		if !runsRead {
			return program
		}
		program.runId = runId
		program.status.State = SidecarWorkRun
		program.status.Outcome = outcome
		program.status.setProgress(progress, nil)
		program.status.TimeLeftSeconds = 0
		return program
	}
	program.runId = runId
	program.status.State = SidecarWorkRun
	program.status.setProgress(progress, nil)
	program.changesAt = program.status.setActivity(object, now)
	if !program.changesAt.IsZero() {
		program.object = object
	}
	if 1 < runsRunning {
		program.status.ExtraRuns = runsRunning - 1
	}
	return program
}

// What runs, waits and needs the person. When a wait not yet shown will be,
// zero for none.
func (self *SidecarWorkStatus) setActivity(object sidecarJsonObject, now time.Time) (changesAt time.Time) {
	busy, _ := object.text("busy")
	switch busy {
	case SidecarWorkActivityWorking, SidecarWorkActivityWaiting:
		self.Activity = busy
	case SidecarWorkActivityIdle, SidecarWorkActivityOffline:
		self.Activity = busy
		// a time ahead of this device's clock says nothing of how long ago
		if lastActiveAt, ok := object.millis("last_active"); ok && lastActiveAt <= now.UnixMilli() {
			self.LastActiveAtMillis = lastActiveAt
		}
	}
	self.ActivityText = object.shownText("activity")
	self.RunningCount, _ = object.count("running_count")
	self.NeedsYou, _ = object.count("needs_you")
	self.DevicesOffline, _ = object.count("devices_offline")
	if 0 < self.NeedsYou {
		// no guess while the run waits on the person
		self.TimeLeftSeconds = 0
	}
	waits := []*SidecarWorkWait{}
	for _, wait := range object.objects("waits") {
		startedAt, ok := wait.millis("started")
		cause, _ := wait.text("cause")
		on := wait.shownText("on")
		if !ok || cause == "" || on == "" || wait.has("ended") {
			continue
		}
		shownAt := time.UnixMilli(startedAt).Add(sidecarWorkWaitShown)
		if now.Before(shownAt) {
			if changesAt.IsZero() || shownAt.Before(changesAt) {
				changesAt = shownAt
			}
			continue
		}
		// the Harness's ids are counted for each run
		runId, _ := wait.text("run")
		id, _ := wait.integer("id")
		waits = append(waits, &SidecarWorkWait{
			Key:             fmt.Sprintf("%s/%d", runId, id),
			Cause:           cause,
			On:              on,
			StartedAtMillis: startedAt,
		})
	}
	slices.SortStableFunc(waits, func(a *SidecarWorkWait, b *SidecarWorkWait) int {
		return cmp.Compare(a.StartedAtMillis, b.StartedAtMillis)
	})
	self.Waits.addAll(waits...)
	return
}

// One step of a plan, as the bar's pieces need it.
type sidecarWorkStep struct {
	// a SidecarWorkStep* value
	state string
	// how much of an open step's items are finished
	hasFraction bool
	fraction    float64
}

func (self sidecarWorkStep) filled() float64 {
	switch self.state {
	case SidecarWorkStepDone, SidecarWorkStepFailed, SidecarWorkStepSkipped:
		return 1
	case SidecarWorkStepUnknown:
		return 0
	}
	return self.fraction
}

func (self sidecarWorkStep) open() bool {
	switch self.state {
	case SidecarWorkStepTodo, SidecarWorkStepDoing, SidecarWorkStepBlocked:
		return true
	}
	return false
}

// The goal, the numbers and the bar of a progress object
// (sidecar.ProgramStatusProgress), with its plan's steps in order where the
// screen has them. What contradicts itself leaves the kind unknown.
func (self *SidecarWorkStatus) setProgress(progress sidecarJsonObject, steps []sidecarWorkStep) {
	kind, _ := progress.text("kind")
	goal := progress.shownText("goal")
	switch kind {
	case SidecarWorkKindSteps, SidecarWorkKindCount:
		self.setFinite(kind, goal, progress, steps)
	case SidecarWorkKindOpenEnded:
		if goal == "" {
			return
		}
		self.Kind = kind
		self.Goal = goal
		self.Bar = SidecarWorkBarStriped
		self.Open, self.HasOpen = progress.count("open")
		self.Done24h, self.HasDone24h = progress.count("done_24h")
	case SidecarWorkKindNoGoal:
		if goal != "" {
			// a goal contradicts it
			return
		}
		self.Kind = kind
		self.Bar = SidecarWorkBarStriped
		// the core gives the agents running as open
		self.AgentsRunning, self.HasAgentsRunning = progress.count("open")
	}
}

func (self *SidecarWorkStatus) setFinite(kind string, goal string, progress sidecarJsonObject, steps []sidecarWorkStep) {
	done, doneRead := progress.count("done")
	failed, failedRead := progress.count("failed")
	skipped, skippedRead := progress.count("skipped")
	open, openRead := progress.count("open")
	total, totalRead := progress.count("total")
	fraction, fractionRead := progress.number("fraction")
	if goal == "" || !doneRead || !failedRead || !skippedRead || !openRead || !totalRead || !fractionRead ||
		fraction < 0 || 1 < fraction {
		return
	}
	// subtracted one by one, so that no sum of untrusted counts overflows
	if total < done || total-done < failed || total-done-failed < skipped || total-done-failed-skipped != open {
		return
	}
	finished := total - open
	finishedShare := 0.0
	if 0 < total {
		finishedShare = float64(finished) / float64(total)
	}
	same := sidecarSameShare(fraction, finishedShare)
	if fraction < finishedShare && !same || total == 0 && fraction != 0 {
		return
	}
	switch kind {
	case SidecarWorkKindSteps:
		if sidecarWorkStepCount < total {
			return
		}
		self.Added, _ = progress.count("added")
	case SidecarWorkKindCount:
		if total == 0 || !same {
			return
		}
		if unit := progress.shownText("unit"); !strings.ContainsAny(unit, "\n\t") {
			self.Unit = unit
		}
	}
	self.Kind = kind
	self.Goal = goal
	self.Finished = finished
	self.Total = total
	self.Failed = failed
	self.Bar = SidecarWorkBarFilled
	self.Fraction = fraction
	if 0 < total {
		self.FailedFraction = min(float64(failed)/float64(total), fraction)
	}
	if left, ok := progress.count("time_left_s"); ok && 0 < open {
		self.TimeLeftSeconds = left
	}
	if kind == SidecarWorkKindSteps && sidecarWorkStepsMatch(steps, done, failed, skipped, open, fraction) {
		self.Bar = SidecarWorkBarSegments
		for _, step := range steps {
			self.Segments.Add(&SidecarWorkSegment{State: step.state, Fraction: step.filled()})
		}
	}
}

// Whether the steps are a plan's the bar can have pieces for: as many as it
// counts, their states no contradiction of its counts, and filled as far.
func sidecarWorkStepsMatch(steps []sidecarWorkStep, done int64, failed int64, skipped int64, open int64, fraction float64) bool {
	if len(steps) == 0 || sidecarWorkSegmentCount < len(steps) || int64(len(steps)) != done+failed+skipped+open {
		return false
	}
	stateCounts := map[string]int64{}
	openCount := int64(0)
	filled := 0.0
	for _, step := range steps {
		if step.hasFraction && (!step.open() || step.fraction < 0 || 1 < step.fraction || math.IsNaN(step.fraction)) {
			return false
		}
		stateCounts[step.state] += 1
		if step.open() {
			openCount += 1
		}
		filled += step.filled()
	}
	// a step of an unknown state may be any of those not failed
	return stateCounts[SidecarWorkStepDone] <= done && stateCounts[SidecarWorkStepSkipped] <= skipped &&
		stateCounts[SidecarWorkStepFailed] == failed && openCount <= open &&
		sidecarSameShare(filled/float64(len(steps)), fraction)
}

func sidecarSameShare(a float64, b float64) bool {
	return math.Abs(a-b) < sidecarWorkShareError
}
