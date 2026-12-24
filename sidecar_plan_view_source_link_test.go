//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The plan of a run elsewhere, as its thread's link gives it: each report is told once, what
// is not known is not a run without a plan, and a link that is gone leaves the plan that came.
func TestPlanOfALinkSaysOnlyWhatTheLinkTold(t *testing.T) {
	agentId, runId := sidecar.NewId(), sidecar.NewId()
	type toldPlan struct {
		report  *sidecarPlanReport
		failure *sidecarReadError
	}
	told := []toldPlan{}
	linked := &atomic.Bool{}
	newFollower := func() *sidecarPlanLinkFollower {
		return &sidecarPlanLinkFollower{agentId: agentId, runId: runId, linked: linked, told: func(encoded []byte, err error) {
			if err != nil {
				var failure *sidecarReadError
				if !errors.As(err, &failure) || encoded != nil {
					t.Fatalf("%s, %v", encoded, err)
				}
				told = append(told, toldPlan{failure: failure})
				return
			}
			// as the controller takes it
			report, ok := newSidecarPlanReport(newSidecarJsonObject(encoded), agentId.String(), runId.String(), testPlanTime)
			if !ok {
				t.Fatalf("%s can't be read", encoded)
			}
			told = append(told, toldPlan{report: report})
		}}
	}
	workOf := func(ofRunId sidecar.Id, revision uint64, encoded string, isRunning bool) *sidecar.HarnessLinkWork {
		update := &sidecar.HarnessWorkUpdate{RunId: ofRunId, Revision: revision}
		if err := json.Unmarshal([]byte(encoded), &update.Work); err != nil {
			t.Fatal(err)
		}
		return &sidecar.HarnessLinkWork{Update: update, IsKnown: true, Seq: revision, Running: isRunning}
	}
	now := testPlanTime
	follower := newFollower()
	// reads work and gives what was told of it, nil for nothing
	read := func(work *sidecar.HarnessLinkWork) *toldPlan {
		t.Helper()
		told = nil
		follower.read(work, now)
		if 1 < len(told) {
			t.Fatalf("%d were told of one read", len(told))
		}
		if len(told) == 0 {
			return nil
		}
		return &told[0]
	}
	checkFailure := func(what string, got *toldPlan, state string, id string) {
		t.Helper()
		if got == nil || got.failure == nil || got.failure.state != state || got.failure.id != id {
			t.Errorf("%s: %+v", what, got)
		}
	}
	checkNothing := func(what string, got *toldPlan) {
		t.Helper()
		if got != nil {
			t.Errorf("%s told %+v", what, *got)
		}
	}
	plan := testPlanWork(3, 1, testPlanStep("a", "done"), testPlanStep("b", "doing"))

	checkFailure("no thread", read(nil), SidecarReadUnavailable, SidecarPlanRunNotHere)
	checkNothing("no thread again", read(nil))
	checkFailure("a link that told no plan yet", read(&sidecar.HarnessLinkWork{Running: true}), SidecarReadUnavailable, SidecarPlanNotKnown)
	checkFailure("another run of the agent", read(workOf(sidecar.NewId(), 3, plan, true)), SidecarReadUnavailable, SidecarPlanRunNotHere)

	first := read(workOf(runId, 3, plan, true))
	if first == nil || first.report == nil || first.report.plan == nil || first.report.revision != 3 || len(first.report.plan.steps) != 2 ||
		first.report.status.Activity != SidecarWorkActivityWorking {
		t.Fatalf("the plan is %+v", first)
	}
	checkNothing("the same plan", read(workOf(runId, 3, plan, true)))
	settled := read(workOf(runId, 3, plan, false))
	if settled == nil || settled.report == nil || settled.report.status.Activity == SidecarWorkActivityWorking || !settled.report.follows(first.report) {
		t.Fatalf("the agent settled: %+v", settled)
	}

	// a link that is opened again at once is no news, and one that stays away is
	checkNothing("a link that ended", read(nil))
	now = now.Add(sidecarPlanLinkGone - time.Second)
	checkNothing("a link that is away", read(nil))
	checkNothing("a link that is back", read(workOf(runId, 3, plan, false)))
	checkNothing("a link that ended again", read(nil))
	now = now.Add(sidecarPlanLinkGone)
	checkFailure("a link that stays away", read(nil), "", SidecarPlanRunNotHere)
	checkNothing("a link that still does", read(nil))
	if again := read(workOf(runId, 3, plan, false)); again == nil || again.report == nil || !again.report.follows(settled.report) {
		t.Errorf("a link that is back after it was away: %+v", again)
	}

	// another follow of the same plan, as the person tries again
	follower = newFollower()
	checkNothing("a retry without a link", read(nil))
	now = now.Add(sidecarPlanLinkGone)
	checkFailure("a retry that found none", read(nil), "", SidecarPlanRunNotHere)

	cleared := read(workOf(runId, 4, "null", true))
	if cleared == nil || cleared.report == nil || cleared.report.plan != nil || cleared.report.revision != 4 ||
		cleared.report.status.Kind != SidecarWorkKindNoGoal {
		t.Errorf("a plan that was cleared: %+v", cleared)
	}
}
