//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const (
	testPlanAgent = "00000000-0000-4000-8000-000000000011"
	testPlanRun   = "00000000-0000-4000-8000-000000000012"
)

var testPlanTime = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func testPlanStep(id string, state string, more ...string) string {
	fields := append([]string{fmt.Sprintf(`"id":%q,"title":"Step %s","state":%q`, id, id, state)}, more...)
	return "{" + strings.Join(fields, ",") + "}"
}

func testPlanWork(revision int64, goalRevision int64, steps ...string) string {
	return fmt.Sprintf(`{"goal":"Fix the flaky test","goal_revision":%d,"revision":%d,"steps":[%s]}`, goalRevision, revision, strings.Join(steps, ","))
}

func testPlanOf(t *testing.T, revision int64, goalRevision int64, steps ...string) *sidecarPlan {
	t.Helper()
	plan, ok := newSidecarPlan(newSidecarJsonObject([]byte(testPlanWork(revision, goalRevision, steps...))), revision)
	if !ok {
		t.Fatalf("the plan was refused: %v", steps)
	}
	return plan
}

// A state of the run, with more as its other fields.
func testPlanState(revision int64, progressRevision int64, work string, more string) string {
	if more != "" {
		more = "," + more
	}
	return fmt.Sprintf(`{"agent":%q,"run":%q,"revision":%d,"progress_revision":%d,"work":%s%s}`,
		testPlanAgent, testPlanRun, revision, progressRevision, work, more)
}

func testPlanKeys(steps []*SidecarPlanStep) string {
	keys := []string{}
	for _, step := range steps {
		keys = append(keys, step.Key)
	}
	return strings.Join(keys, " ")
}

// A plan is taken whole, or it is unavailable.
func TestPlanThatContradictsItselfIsRefused(t *testing.T) {
	step := testPlanStep("a", "todo")
	for name, work := range map[string]string{
		"no goal":             `{"goal":"","goal_revision":1,"revision":2,"steps":[]}`,
		"another revision":    testPlanWork(3, 1, step),
		"no goal revision":    testPlanWork(2, 0, step),
		"a goal ahead":        testPlanWork(2, 3, step),
		"a step twice":        testPlanWork(2, 1, step, step),
		"a step with no id":   testPlanWork(2, 1, testPlanStep("", "todo")),
		"a step of no state":  testPlanWork(2, 1, `{"id":"a","title":"A"}`),
		"a hole in the steps": testPlanWork(2, 1, step, "null"),
		"items that miscount": testPlanWork(2, 1, testPlanStep("a", "doing", `"items":{"known":3,"total":5,"counts":{"done":1}}`)),
		"items past the most": testPlanWork(2, 1, testPlanStep("a", "doing", `"items":{"known":10001,"total":10001,"counts":{"done":10001}}`)),
		"fewer in all":        testPlanWork(2, 1, testPlanStep("a", "doing", `"items":{"known":2,"total":1,"counts":{"done":2}}`)),
		"a batch past itself": testPlanWork(2, 1, testPlanStep("a", "doing", `"count":{"done":3,"total":2}`)),
	} {
		if _, ok := newSidecarPlan(newSidecarJsonObject([]byte(work)), 2); ok {
			t.Errorf("%s was taken", name)
		}
	}
	steps := []string{}
	for i := range 101 {
		steps = append(steps, testPlanStep(fmt.Sprint(i), "todo"))
	}
	if _, ok := newSidecarPlan(newSidecarJsonObject([]byte(testPlanWork(2, 1, steps...))), 2); ok {
		t.Error("a plan of 101 steps was taken")
	}
}

func TestPlanStepsHaveTheirNumbersAndLinks(t *testing.T) {
	work := `{"goal":"Check\u202e it","goal_revision":1,"revision":1,"steps":[
		{"id":"build","title":"Build","state":"failed"},
		{"id":"test","title":"Te\u202est","state":"blocked","after":["build","build","gone"],"note":"after build"},
		{"id":"mail","title":"Sort mail","state":"doing","count":{"done":34,"total":120,"unit":"messages"}},
		{"id":"label","title":"Label","state":"todo","pass":"later","estimate":5,"skeleton":true,
			"items":{"known":8,"total":10,"counts":{"done":6,"failed":1,"skipped":1}}},
		{"id":"later","title":"Later","state":"todo","items":{"total":10}},
		{"id":"odd","title":"Odd","state":"paused"}],
		"graph":{"critical_path":["build","test"],"blocked_by":{"test":"build"}}}`
	plan, ok := newSidecarPlan(newSidecarJsonObject([]byte(work)), 1)
	if !ok {
		t.Fatal("refused")
	}
	connect.AssertEqual(t, "Check it", plan.goal)
	test, mail, label, later := plan.steps[1], plan.steps[2], plan.steps[3], plan.steps[4]
	connect.AssertEqual(t, []string{"Test", "Build"}, []string{test.Title, test.BlockedBy})
	connect.AssertEqual(t, []int{1}, test.After.getAll())
	connect.AssertEqual(t, []bool{true, true, false}, []bool{plan.steps[0].Critical, test.Critical, mail.Critical})
	connect.AssertEqual(t, []int64{34, 120}, []int64{mail.Finished, mail.Total})
	connect.AssertEqual(t, "messages", mail.Unit)
	connect.AssertEqual(t, []int64{8, 10, 1}, []int64{label.Finished, label.Total, label.Items.Failed})
	connect.AssertEqual(t, 0.8, label.Fraction)
	connect.AssertEqual(t, []bool{true, true, true}, []bool{label.HasItems, label.Later, label.Skeleton})
	connect.AssertEqual(t, int64(5), label.EstimateMinutes)
	// counts that are not said are not zero
	connect.AssertEqual(t, []bool{false, false}, []bool{later.HasItems, later.HasCount})
	connect.AssertEqual(t, SidecarWorkStepUnknown, plan.steps[5].State)
	connect.AssertEqual(t, "mail", plan.batchKey())
}

// Up to 12 steps are the plan as it is; past that, what is at work comes first.
func TestPlanGroupsOnlyALongPlan(t *testing.T) {
	steps := []string{}
	states := []string{"done", "blocked", "todo", "doing", "todo", "failed", "todo", "todo", "doing", "skipped", "todo", "done"}
	for i, state := range states {
		steps = append(steps, testPlanStep(string(rune('a'+i)), state))
	}
	shown, groups := testPlanOf(t, 1, 1, steps...).shown(nil)
	connect.AssertEqual(t, "a b c d e f g h i j k l", testPlanKeys(shown))
	connect.AssertEqual(t, 1, groups.Len())
	connect.AssertEqual(t, SidecarPlanAll, groups.Get(0).Id)

	long := testPlanOf(t, 1, 1, append(steps, testPlanStep("m", "todo"))...)
	shown, groups = long.shown(nil)
	connect.AssertEqual(t, "d i b c e g h k m f a l j", testPlanKeys(shown))
	order := []string{}
	for _, group := range groups.getAll() {
		order = append(order, fmt.Sprintf("%s %d", group.Id, group.Count))
	}
	connect.AssertEqual(t, "now 3, next 3, todo 3, failed 1, done 2, skipped 1", strings.Join(order, ", "))
}

// A step that did not change is the same value, and one that did has a later
// version.
func TestPlanStepsThatDidNotChangeAreTheSameValue(t *testing.T) {
	before, _ := testPlanOf(t, 1, 1, testPlanStep("a", "doing"), testPlanStep("b", "todo")).shown(nil)
	now, _ := testPlanOf(t, 2, 1, testPlanStep("a", "done"), testPlanStep("b", "todo")).shown(before)
	if now[1] != before[1] || now[0] == before[0] || now[0].Version != before[0].Version+1 {
		t.Fatalf("%+v %+v", now[0], now[1])
	}
}

func TestPlanChangeSaysWhatOneReportChanged(t *testing.T) {
	change := func(before *sidecarPlan, now *sidecarPlan) *SidecarPlanChange {
		return newSidecarPlanChange(testPlanRun, 2, before, now, testPlanTime)
	}
	first := testPlanOf(t, 1, 1, testPlanStep("s1", "doing"), testPlanStep("s2", "todo"), testPlanStep("s3", "todo"))
	card := change(nil, first)
	connect.AssertEqual(t, []bool{true, true}, []bool{card.NewGoal, card.Whole})
	connect.AssertEqual(t, "Fix the flaky test", card.Goal)
	connect.AssertEqual(t, "s1 s2 s3", testPlanKeys(card.Steps.getAll()))
	connect.AssertEqual(t, testPlanTime.UnixMilli(), card.AtMillis)

	card = change(first, testPlanOf(t, 2, 1, testPlanStep("s1", "done"), testPlanStep("s2", "failed"), testPlanStep("s4", "doing"),
		testPlanStep("s3", "blocked"), testPlanStep("s5", "doing")))
	connect.AssertEqual(t, []int{1, 1, 0, 1, 2, 0, 2}, []int{card.Done, card.Failed, card.Skipped, card.Blocked, card.Added, card.Removed, card.RunningCount})
	connect.AssertEqual(t, false, card.NewGoal)

	// a step that moved or left is a change with no state to count
	card = change(first, testPlanOf(t, 2, 1, testPlanStep("s2", "todo"), testPlanStep("s1", "doing"), testPlanStep("s3", "todo")))
	connect.AssertEqual(t, []string{"s2", "s1"}, card.ChangedKeys.getAll())
	connect.AssertEqual(t, 0, card.Done+card.Added+card.Removed)
	card = change(first, testPlanOf(t, 2, 1, testPlanStep("s1", "doing"), testPlanStep("s3", "todo")))
	connect.AssertEqual(t, 1, card.Removed)

	// another goal is shown whole, and the same report is no card
	connect.AssertEqual(t, true, change(first, testPlanOf(t, 2, 2, testPlanStep("t1", "todo"))).NewGoal)
	if change(first, first) != nil || change(first, nil) != nil {
		t.Fatal("a card of nothing")
	}
}

func TestPlanChangeOfALongPlanIsItsChangedSteps(t *testing.T) {
	steps := []string{}
	for i := range 13 {
		steps = append(steps, testPlanStep(fmt.Sprintf("s%d", i), "todo"))
	}
	before := testPlanOf(t, 1, 1, steps...)
	now := slices.Clone(steps)
	now[4] = testPlanStep("s4", "done")
	card := newSidecarPlanChange(testPlanRun, 2, before, testPlanOf(t, 2, 1, now...), testPlanTime)
	connect.AssertEqual(t, "s4", testPlanKeys(card.Steps.getAll()))
	connect.AssertEqual(t, false, card.Whole)

	cut, ok := newSidecarPlan(newSidecarJsonObject([]byte(`{"goal":"Fix","goal_revision":1,"revision":1,"truncated":true,"omitted_steps":4,
		"steps":[{"id":"a","title":"A","state":"todo"}]}`)), 1)
	if !ok || cut.omittedCount != 4 || newSidecarPlanChange(testPlanRun, 1, nil, cut, testPlanTime) != nil {
		t.Fatal("a plan cut to size made a card, or was not shown as cut")
	}
}

func TestPlanReportKeepsProgressApartFromActivity(t *testing.T) {
	report := func(state string) *sidecarPlanReport {
		report, ok := newSidecarPlanReport(newSidecarJsonObject([]byte(state)), testPlanAgent, testPlanRun, testPlanTime)
		if !ok {
			t.Fatalf("refused: %s", state)
		}
		return report
	}
	work := testPlanWork(2, 1, testPlanStep("a", "done"), testPlanStep("b", "doing"))
	progress := `"progress":{"kind":"steps","done":1,"failed":0,"skipped":0,"open":1,"total":2,"fraction":0.5,"time_left_s":600,"added":1}`
	live := report(testPlanState(2, 1, work, progress+`,"activity":{"busy":"working","activity":"running go test","running_count":2}`)).status
	connect.AssertEqual(t, "Fix the flaky test", live.Goal)
	connect.AssertEqual(t, SidecarWorkBarSegments, live.Bar)
	connect.AssertEqual(t, []int64{1, 2, 600, 2}, []int64{live.Finished, live.Total, live.TimeLeftSeconds, live.RunningCount})
	connect.AssertEqual(t, SidecarWorkActivityWorking, live.Activity)

	// no guess of the time while it waits on the person
	waiting := report(testPlanState(2, 1, work, progress+`,"activity":{"busy":"blocked","needs_you":2,"oldest":{"kind":"question","id":"q1"}},
		"parked":[{"parked":"`+testProgramId(5)+`","tool":"send","waiting_on":"approval","outcome":"changed"},
			{"parked":"`+testProgramId(6)+`","tool":"send","waiting_on":"gone","outcome":"withdrawn"}],
		"jobs":[{"job":"j1","tool":"build","output":"private"}]`))
	connect.AssertEqual(t, int64(0), waiting.status.TimeLeftSeconds)
	connect.AssertEqual(t, SidecarWorkActivityWaiting, waiting.status.Activity)
	connect.AssertEqual(t, []string{"question", "q1"}, []string{waiting.needsYouKind, waiting.needsYouKey})
	connect.AssertEqual(t, 2, len(waiting.holds))
	connect.AssertEqual(t, []bool{true, false}, []bool{waiting.holds[0].Parked, waiting.holds[1].Parked})

	// what is missing is not zero, and no goal is not a plan
	connect.AssertEqual(t, SidecarWorkKindUnknown, report(testPlanState(2, 1, work, "")).status.Kind)
	connect.AssertEqual(t, SidecarWorkKindNoGoal, report(testPlanState(3, 1, "null", `"progress":{"kind":"none","open":0}`)).status.Kind)
	connect.AssertEqual(t, SidecarWorkKindUnknown, report(testPlanState(3, 1, "null", progress)).status.Kind)

	for name, state := range map[string]string{
		"nothing":       `null`,
		"no plan said":  `{"agent":"` + testPlanAgent + `","run":"` + testPlanRun + `","revision":2,"progress_revision":1}`,
		"another agent": strings.Replace(testPlanState(2, 1, work, ""), testPlanAgent, testProgramId(9), 1),
		"another run":   strings.Replace(testPlanState(2, 1, work, ""), testPlanRun, testProgramId(9), 1),
		"an odd time":   testPlanState(2, 1, work, `"progress":{"kind":"steps","sampled_at":"yesterday"}`),
	} {
		if _, ok := newSidecarPlanReport(newSidecarJsonObject([]byte(state)), testPlanAgent, testPlanRun, testPlanTime); ok {
			t.Errorf("%s was taken", name)
		}
	}
}

func TestPlanReportsAreTakenInOrder(t *testing.T) {
	at := func(revision int64, progressRevision int64, sampledAt int64) *sidecarPlanReport {
		return &sidecarPlanReport{revision: revision, progressRevision: progressRevision, sampledAtMillis: sampledAt}
	}
	held := at(4, 2, 100)
	for _, one := range []struct {
		report  *sidecarPlanReport
		follows bool
	}{
		{at(5, 0, 0), true}, {at(4, 3, 50), true}, {at(4, 2, 100), true}, {at(4, 2, 0), true},
		{at(4, 2, 99), false}, {at(4, 1, 200), false}, {at(3, 9, 200), false},
	} {
		if one.report.follows(held) != one.follows {
			t.Errorf("%+v", one.report)
		}
	}
	connect.AssertEqual(t, true, held.follows(nil))
}

func TestPlanEarlierGoalsOnlyGoBack(t *testing.T) {
	goal := func(revision int) string {
		return fmt.Sprintf(`{"goal":"Older","goal_revision":%d,"closed_at":"2026-11-30T12:00:00Z","counts":{"blocked":1}}`, revision)
	}
	goals, next, ok := newSidecarPlanGoals([]byte(`{"goals":[`+goal(5)+`,`+goal(3)+`],"next_before":3}`), 0)
	if !ok || next != 3 || len(goals) != 2 || goals[1].Counts.Blocked != 1 {
		t.Fatalf("%v %d %t", goals, next, ok)
	}
	if _, next, ok := newSidecarPlanGoals([]byte(`{"goals":[]}`), 3); !ok || next != 0 {
		t.Fatal("the end was refused")
	}
	for name, page := range map[string]string{
		"one held already":   `{"goals":[` + goal(3) + `]}`,
		"out of order":       `{"goals":[` + goal(1) + `,` + goal(2) + `]}`,
		"a next that is not": `{"goals":[` + goal(2) + `],"next_before":1}`,
		"a next of nothing":  `{"goals":[],"next_before":1}`,
		"no page":            `null`,
	} {
		if _, _, ok := newSidecarPlanGoals([]byte(page), 3); ok {
			t.Errorf("%s was taken", name)
		}
	}
}

// A program's page tells its run's plan as the Harness would.
func TestPlanOfAProgramsPage(t *testing.T) {
	state := func(page string, revision int64) sidecarJsonObject {
		return newSidecarJsonObject(sidecarProgramPlanState(newSidecarJsonObject([]byte(page)), testPlanRun, revision))
	}
	status := `"status":{"v":1,"program":"` + testProgramId(1) + `","run":"` + testPlanRun + `","busy":"working","needs_you":0,
		"progress":{"kind":"steps","done":0,"failed":0,"skipped":0,"open":1,"total":1,"fraction":0}}`
	object := state(`{"work":`+testPlanWork(4, 1, testPlanStep("a", "doing"))+`,`+status+`}`, 4)
	report, ok := newSidecarPlanReport(object, "", testPlanRun, testPlanTime)
	if !ok || report.plan == nil || report.status.Activity != SidecarWorkActivityWorking || report.status.Total != 1 {
		t.Fatalf("%+v", report)
	}
	other := strings.Replace(`{`+status+`}`, testPlanRun, testProgramId(8), 1)
	for page, closed := range map[string]bool{
		strings.Replace(other, `"needs_you":0`, `"needs_you":0,"runs_running":0`, 1): true,
		`{"status":{"v":1,"run":null}}`:                                              true,
		// the page shows the newest at work, and this one can be too
		strings.Replace(other, `"needs_you":0`, `"needs_you":0,"runs_running":2`, 1): false,
		other: false,
	} {
		connect.AssertEqual(t, closed, state(page, 4).flag("closed"))
	}
	for _, page := range []string{`{}`, `{` + status + `}`} {
		// a plan that can't be read is not a goal that was cleared
		if _, ok := newSidecarPlanReport(state(page, 4), "", testPlanRun, testPlanTime); ok {
			t.Errorf("%s was taken", page)
		}
	}
}
