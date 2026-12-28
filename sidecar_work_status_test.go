//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const (
	testWorkProgramId = "00000000-0000-4000-8000-000000000101"
	testWorkRunId     = "00000000-0000-4000-8000-000000000401"
	testWorkGoal      = "<fixture goal> https://work.example/check"
)

var testWorkNow = time.UnixMilli(1_800_000_000_000)

// A status object of a run at work on 20 steps, with fields changed or, as
// nil, left out. A field of progress is named progress.<name>.
func testWorkObject(changes map[string]any) sidecarJsonObject {
	progress := map[string]any{
		"kind": "steps", "goal": testWorkGoal, "done": 10, "failed": 1, "skipped": 1, "open": 8, "total": 20,
		"fraction": 0.6, "unit": json.RawMessage("null"), "added": 0, "time_left_s": 600, "ended": json.RawMessage("null"),
	}
	object := map[string]any{
		"v": 1, "program": testWorkProgramId, "run": testWorkRunId, "runs_running": 2, "busy": "working",
		"last_active": testWorkNow.UTC().Format(time.RFC3339Nano), "needs_you": 0, "progress": progress,
	}
	for name, value := range changes {
		target := object
		if field, ok := strings.CutPrefix(name, "progress."); ok {
			target, name = progress, field
		}
		if value == nil {
			delete(target, name)
		} else {
			target[name] = value
		}
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		panic(err)
	}
	return newSidecarJsonObject(encoded)
}

func testWorkStatus(t *testing.T, changes map[string]any) *SidecarWorkStatus {
	t.Helper()
	program := newSidecarProgramStatus(testWorkObject(changes), testWorkNow)
	if program == nil || program.programId != testWorkProgramId {
		t.Fatalf("no status for %v", changes)
	}
	return program.status
}

var testWorkNull = json.RawMessage("null")

func TestWorkStatusAnotherVersionOrARunLeftOutIsUnavailable(t *testing.T) {
	for name, changes := range map[string]map[string]any{
		"another version":    {"v": 2},
		"no version":         {"v": nil},
		"a run left out":     {"run": nil},
		"a run that is none": {"run": "elsewhere"},
		"the zero run":       {"run": "00000000-0000-0000-0000-000000000000"},
	} {
		status := testWorkStatus(t, changes)
		// nothing of it shows, so a screen cannot take it for idle or no goal
		if !reflect.DeepEqual(newSidecarWorkStatus(SidecarWorkUnavailable), status) {
			t.Fatalf("%s: %+v", name, status)
		}
	}
}

func TestWorkStatusARunStatedAsNoneIsNoRunsYet(t *testing.T) {
	status := testWorkStatus(t, map[string]any{"run": testWorkNull})
	if !reflect.DeepEqual(newSidecarWorkStatus(SidecarWorkNoRuns), status) {
		t.Fatalf("%+v", status)
	}
}

func TestWorkStatusKeepsProgressActivityAndNeedsYouApart(t *testing.T) {
	status := testWorkStatus(t, map[string]any{"needs_you": 2, "runs_running": 3, "running_count": 3, "devices_offline": 1, "activity": "running go test"})
	connect.AssertEqual(t, SidecarWorkRun, status.State)
	connect.AssertEqual(t, testWorkGoal, status.Goal)
	connect.AssertEqual(t, SidecarWorkKindSteps, status.Kind)
	connect.AssertEqual(t, int64(12), status.Finished)
	connect.AssertEqual(t, int64(20), status.Total)
	connect.AssertEqual(t, int64(1), status.Failed)
	connect.AssertEqual(t, SidecarWorkBarFilled, status.Bar)
	connect.AssertEqual(t, 0.6, status.Fraction)
	connect.AssertEqual(t, 0.05, status.FailedFraction)
	connect.AssertEqual(t, SidecarWorkActivityWorking, status.Activity)
	connect.AssertEqual(t, "running go test", status.ActivityText)
	connect.AssertEqual(t, int64(2), status.NeedsYou)
	connect.AssertEqual(t, int64(2), status.ExtraRuns)
	connect.AssertEqual(t, int64(3), status.RunningCount)
	connect.AssertEqual(t, int64(1), status.DevicesOffline)
	// a working program is not said to have been active some time ago
	connect.AssertEqual(t, int64(0), status.LastActiveAtMillis)
}

func TestWorkStatusGuessesNoTimeWhileTheRunWaitsOnThePerson(t *testing.T) {
	connect.AssertEqual(t, int64(600), testWorkStatus(t, nil).TimeLeftSeconds)
	connect.AssertEqual(t, int64(0), testWorkStatus(t, map[string]any{"needs_you": 1}).TimeLeftSeconds)
	// nothing is left to do
	connect.AssertEqual(t, int64(0), testWorkStatus(t, map[string]any{"progress.done": 18, "progress.open": 0, "progress.fraction": 1.0}).TimeLeftSeconds)
}

func TestWorkStatusContradictoryProgressIsUnknownNeverNoGoalOrZero(t *testing.T) {
	for name, changes := range map[string]map[string]any{
		"a fraction below what is finished": {"progress.fraction": 0.5},
		"a fraction over the whole":         {"progress.fraction": 1.5},
		"a fraction that is text":           {"progress.fraction": "0.6"},
		"counts that do not add up":         {"progress.open": 7},
		"counts that overflow a sum":        {"progress.done": int64(1<<63 - 1), "progress.total": int64(1<<63 - 1), "progress.skipped": 0, "progress.open": 0},
		"a count below zero":                {"progress.failed": -1},
		"no goal beside steps":              {"progress.goal": " "},
		"done left out":                     {"progress.done": nil},
		"total left out":                    {"progress.total": nil},
		"fraction left out":                 {"progress.fraction": nil},
		"another kind":                      {"progress.kind": "percent"},
		"more steps than a plan holds":      {"progress.done": 100, "progress.failed": 0, "progress.skipped": 0, "progress.open": 1, "progress.total": 101, "progress.fraction": 0.995},
		"no steps but a fraction":           {"progress.done": 0, "progress.failed": 0, "progress.skipped": 0, "progress.open": 0, "progress.total": 0, "progress.fraction": 0.1},
		"a goal beside none":                {"progress.kind": "none"},
		"no progress":                       {"progress": nil},
	} {
		status := testWorkStatus(t, changes)
		if status.State != SidecarWorkRun || status.Kind != SidecarWorkKindUnknown || status.Bar != SidecarWorkBarNone || status.Goal != "" {
			t.Fatalf("%s: %+v", name, status)
		}
		// the activity is the Harness's own, and stands
		connect.AssertEqual(t, SidecarWorkActivityWorking, status.Activity)
	}
}

func TestWorkStatusACountedBatchHasItsUnitAndAGrownPlanMovesTheBarBack(t *testing.T) {
	batch := map[string]any{
		"progress.kind": "count", "progress.done": 340, "progress.failed": 0, "progress.skipped": 0, "progress.open": 160,
		"progress.total": 500, "progress.fraction": 0.68, "progress.unit": "messages",
	}
	status := testWorkStatus(t, batch)
	connect.AssertEqual(t, SidecarWorkKindCount, status.Kind)
	connect.AssertEqual(t, int64(340), status.Finished)
	connect.AssertEqual(t, "messages", status.Unit)
	batch["progress.unit"] = "a\nb"
	connect.AssertEqual(t, "", testWorkStatus(t, batch).Unit)
	// a batch fills by its count alone
	batch["progress.fraction"] = 0.7
	connect.AssertEqual(t, SidecarWorkKindUnknown, testWorkStatus(t, batch).Kind)

	before := testWorkStatus(t, map[string]any{"progress.fraction": 0.625})
	after := testWorkStatus(t, map[string]any{"progress.fraction": 0.5, "progress.open": 13, "progress.total": 25, "progress.added": 5})
	connect.AssertEqual(t, before.Finished, after.Finished)
	connect.AssertEqual(t, int64(5), after.Added)
	if before.Fraction <= after.Fraction {
		t.Fatal("the bar did not move back")
	}
}

func TestWorkStatusIndefiniteWorkKeepsOnlyWhatIsStated(t *testing.T) {
	open := testWorkStatus(t, map[string]any{"busy": "waiting", "progress.kind": "open_ended", "progress.open": 5, "progress.done_24h": 31, "progress.fraction": testWorkNull})
	connect.AssertEqual(t, SidecarWorkKindOpenEnded, open.Kind)
	connect.AssertEqual(t, SidecarWorkBarStriped, open.Bar)
	connect.AssertEqual(t, true, open.HasOpen && open.HasDone24h)
	connect.AssertEqual(t, int64(5), open.Open)
	connect.AssertEqual(t, int64(31), open.Done24h)
	connect.AssertEqual(t, SidecarWorkActivityWaiting, open.Activity)
	connect.AssertEqual(t, int64(0), open.TimeLeftSeconds)
	unstated := testWorkStatus(t, map[string]any{"progress.kind": "open_ended", "progress.open": nil, "progress.done_24h": testWorkNull})
	connect.AssertEqual(t, false, unstated.HasOpen || unstated.HasDone24h)

	none := testWorkStatus(t, map[string]any{"progress.kind": "none", "progress.goal": testWorkNull, "progress.open": 2})
	connect.AssertEqual(t, SidecarWorkKindNoGoal, none.Kind)
	connect.AssertEqual(t, SidecarWorkBarStriped, none.Bar)
	connect.AssertEqual(t, true, none.HasAgentsRunning)
	connect.AssertEqual(t, int64(2), none.AgentsRunning)
	unstated = testWorkStatus(t, map[string]any{"progress.kind": "none", "progress.goal": testWorkNull, "progress.open": nil})
	connect.AssertEqual(t, SidecarWorkKindNoGoal, unstated.Kind)
	connect.AssertEqual(t, false, unstated.HasAgentsRunning)
}

func TestWorkStatusActivityIsOnlyWhatTheObjectSays(t *testing.T) {
	at := func(offset time.Duration) string { return testWorkNow.Add(offset).UTC().Format(time.RFC3339Nano) }
	idle := testWorkStatus(t, map[string]any{"busy": "idle", "last_active": at(-5 * time.Minute)})
	connect.AssertEqual(t, SidecarWorkActivityIdle, idle.Activity)
	connect.AssertEqual(t, testWorkNow.Add(-5*time.Minute).UnixMilli(), idle.LastActiveAtMillis)
	offline := testWorkStatus(t, map[string]any{"busy": "offline", "last_active": testWorkNull})
	connect.AssertEqual(t, SidecarWorkActivityOffline, offline.Activity)
	connect.AssertEqual(t, int64(0), offline.LastActiveAtMillis)
	// a device whose clock is ahead was not active in the future
	connect.AssertEqual(t, int64(0), testWorkStatus(t, map[string]any{"busy": "idle", "last_active": at(time.Minute)}).LastActiveAtMillis)
	for _, busy := range []any{nil, "blocked", "busy", 7} {
		connect.AssertEqual(t, SidecarWorkActivityUnknown, testWorkStatus(t, map[string]any{"busy": busy}).Activity)
	}
	unstated := testWorkStatus(t, map[string]any{"needs_you": 1.5, "runs_running": "2"})
	connect.AssertEqual(t, int64(0), unstated.NeedsYou)
	connect.AssertEqual(t, int64(0), unstated.ExtraRuns)
}

func TestWorkStatusARunIsOverOnlyWhereNoneRuns(t *testing.T) {
	for _, outcome := range []string{SidecarWorkOutcomeDone, SidecarWorkOutcomeStopped, SidecarWorkOutcomeFailed, SidecarWorkOutcomeEnded} {
		status := testWorkStatus(t, map[string]any{"runs_running": 0, "needs_you": 1, "progress.ended": outcome})
		connect.AssertEqual(t, outcome, status.Outcome)
		// the bar stays where it stopped, and nothing says that it still works
		connect.AssertEqual(t, 0.6, status.Fraction)
		connect.AssertEqual(t, int64(0), status.TimeLeftSeconds)
		connect.AssertEqual(t, SidecarWorkActivityUnknown, status.Activity)
		connect.AssertEqual(t, int64(0), status.NeedsYou)
	}
	// the entry agent's plan ended while the run's other agents work on
	going := testWorkStatus(t, map[string]any{"runs_running": 1, "progress.ended": SidecarWorkOutcomeEnded})
	connect.AssertEqual(t, SidecarWorkOutcomeNone, going.Outcome)
	connect.AssertEqual(t, SidecarWorkActivityWorking, going.Activity)
	for _, changes := range []map[string]any{
		{"runs_running": 0, "progress.ended": "cancelled"},
		{"runs_running": nil, "progress.ended": SidecarWorkOutcomeStopped},
	} {
		connect.AssertEqual(t, SidecarWorkUnavailable, testWorkStatus(t, changes).State)
	}
}

func TestWorkStatusShowsAWaitOnceItLastedAMinute(t *testing.T) {
	wait := func(id int, cause string, on string, age time.Duration, ended string) string {
		return fmt.Sprintf(`{"id":%d,"phase":"start","row":"K-1","cause":%q,"on":%q,"holds":"call","run":%q,"started":%q,"duration_ms":0%s}`,
			id, cause, on, testWorkRunId, testWorkNow.Add(-age).UTC().Format(time.RFC3339Nano), ended)
	}
	waits := json.RawMessage("[" + strings.Join([]string{
		wait(1, "approval", "your approval to push", 4*time.Minute, ""),
		wait(2, "job", "a build", 20*time.Second, ""),
		wait(3, "store", "the store", 50*time.Second, ""),
		wait(4, "provider", "a retry", 9*time.Minute, ""),
		wait(5, "agent", "over", 9*time.Minute, `,"ended":"done"`),
	}, ",") + "]")
	program := newSidecarProgramStatus(testWorkObject(map[string]any{"waits": waits}), testWorkNow)
	shown := []string{}
	for _, wait := range program.status.Waits.getAll() {
		shown = append(shown, wait.Cause+" "+wait.On)
	}
	connect.AssertEqual(t, []string{"provider a retry", "approval your approval to push"}, shown)
	// the store's minute ends in 10 s, with no word from the core
	connect.AssertEqual(t, testWorkNow.Add(10*time.Second).UnixMilli(), program.changesAt.UnixMilli())
	later := newSidecarProgramStatus(testWorkObject(map[string]any{"waits": waits}), program.changesAt)
	connect.AssertEqual(t, 3, later.status.Waits.Len())
}

func TestWorkStatusBarHasPiecesOnlyForAPlanThatAgreesWithItsCounts(t *testing.T) {
	step := func(state string) sidecarWorkStep { return sidecarWorkStep{state: state} }
	half := func(state string) sidecarWorkStep {
		return sidecarWorkStep{state: state, hasFraction: true, fraction: 0.5}
	}
	steps := []sidecarWorkStep{step(SidecarWorkStepDone), step(SidecarWorkStepFailed), step(SidecarWorkStepUnknown), half(SidecarWorkStepDoing)}
	for len(steps) < 12 {
		steps = append(steps, step(SidecarWorkStepTodo))
	}
	progress := func(open int, total int, fraction float64) sidecarJsonObject {
		return testWorkObject(map[string]any{
			"progress.done": 1, "progress.skipped": 0, "progress.open": open, "progress.total": total, "progress.fraction": fraction,
		}).object("progress")
	}
	bar := func(object sidecarJsonObject, steps []sidecarWorkStep) *SidecarWorkStatus {
		status := newSidecarWorkStatus(SidecarWorkRun)
		status.setProgress(object, steps)
		connect.AssertEqual(t, SidecarWorkKindSteps, status.Kind)
		return status
	}
	twelve := progress(10, 12, 2.5/12)
	status := bar(twelve, steps)
	connect.AssertEqual(t, SidecarWorkBarSegments, status.Bar)
	connect.AssertEqual(t, 12, status.Segments.Len())
	connect.AssertEqual(t, SidecarWorkSegment{State: SidecarWorkStepUnknown}, *status.Segments.Get(2))
	connect.AssertEqual(t, SidecarWorkSegment{State: SidecarWorkStepDoing, Fraction: 0.5}, *status.Segments.Get(3))

	for name, changed := range map[string][]sidecarWorkStep{
		"no steps":                      nil,
		"a step short":                  steps[:11],
		"a failed step not counted":     append(slices.Clone(steps[:11]), step(SidecarWorkStepFailed)),
		"filled further than it counts": append(slices.Clone(steps[:11]), half(SidecarWorkStepTodo)),
		"part of a finished step":       append([]sidecarWorkStep{half(SidecarWorkStepDone)}, steps[1:]...),
	} {
		status := bar(twelve, changed)
		if status.Bar != SidecarWorkBarFilled || status.Segments.Len() != 0 {
			t.Fatalf("%s: %s", name, status.Bar)
		}
	}
	connect.AssertEqual(t, SidecarWorkBarFilled, bar(progress(11, 13, 2.5/13), append(slices.Clone(steps), step(SidecarWorkStepBlocked))).Bar)
	// an open step keeps the part of it that is done in every open state
	for _, state := range []string{SidecarWorkStepTodo, SidecarWorkStepBlocked} {
		object := testWorkObject(map[string]any{"progress.done": 1, "progress.failed": 0, "progress.skipped": 0, "progress.open": 1, "progress.total": 2, "progress.fraction": 0.75}).object("progress")
		connect.AssertEqual(t, 0.5, bar(object, []sidecarWorkStep{step(SidecarWorkStepDone), half(state)}).Segments.Get(1).Fraction)
	}
}

// The core's own answers, as its goldens hold them.
func TestWorkStatusReadsTheCoresGoldens(t *testing.T) {
	read := func(name string) *sidecarProgramStatus {
		encoded, err := os.ReadFile("testdata/app/programs/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return newSidecarProgramStatus(newSidecarJsonObject(encoded), time.UnixMilli(1_797_336_000_000))
	}
	working := read("status-working")
	connect.AssertEqual(t, testWorkProgramId, working.programId)
	connect.AssertEqual(t, testWorkRunId, working.runId)
	connect.AssertEqual(t, "Migrate the repos", working.status.Goal)
	connect.AssertEqual(t, int64(1), working.status.Finished)
	connect.AssertEqual(t, int64(1), working.status.NeedsYou)
	connect.AssertEqual(t, "running go test", working.status.ActivityText)
	connect.AssertEqual(t, SidecarWorkNoRuns, read("status-no-runs").status.State)
	stopped := read("status-stopped").status
	connect.AssertEqual(t, SidecarWorkOutcomeStopped, stopped.Outcome)
	connect.AssertEqual(t, int64(12), stopped.Finished)
	elsewhere := read("status-idle-elsewhere").status
	connect.AssertEqual(t, SidecarWorkActivityIdle, elsewhere.Activity)
	connect.AssertEqual(t, SidecarWorkKindNoGoal, elsewhere.Kind)
}

func TestWorkStatusTextIsCleanedAndNamesNoOtherProgram(t *testing.T) {
	status := testWorkStatus(t, map[string]any{"progress.goal": "Migrate\u202e the\u0007 repos", "activity": "\u2067run\r\n"})
	connect.AssertEqual(t, "Migrate the repos", status.Goal)
	connect.AssertEqual(t, "run", status.ActivityText)
	for _, encoded := range []string{`{"v":1}`, `[]`, `null`, ``, `{"program":"0F5B4A96-8B12-4ECF-9A7B-5C6D7E8F90A1"}`, `{"program":"00000000-0000-0000-0000-000000000000"}`} {
		if program := newSidecarProgramStatus(newSidecarJsonObject([]byte(encoded)), testWorkNow); program != nil {
			t.Fatalf("%s: %+v", encoded, program)
		}
	}
}
