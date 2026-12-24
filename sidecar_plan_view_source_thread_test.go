//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// The plan of a run that no Harness here has, for a member who stays.
type testPlanLinkSource struct {
	*sidecarHarnessPlanSource
}

func (self testPlanLinkSource) current() bool {
	return true
}

func (self testPlanLinkSource) follow(told func(encoded []byte, err error)) (Sub, error) {
	return self.followLink(told)
}

// The plan's page over the thread of a session in an enclave: it goes on with the run while the thread is hidden, and it
// says that it is not of now once the thread and its link are gone.
func TestPlanOfAThreadsSessionGoesOnWhileTheThreadIsHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		host := newSidecarTestLinkHost(t, sidecarTestLinkEnclave)
		thread := host.thread
		thread.exchange(0, 1)
		app, harness := host.app(t, ownerCtx, nil)
		source := testPlanLinkSource{&sidecarHarnessPlanSource{
			owner:   &Sidecar{ctx: ownerCtx, openedHarness: harness},
			agentId: sidecarTestThreadAgentId,
			runId:   sidecarTestThreadRunId,
		}}
		plan := newSidecarPlanViewController(ownerCtx, source, sidecarTestThreadAgentId, sidecarTestThreadRunId, defaultSidecarViewSettings(), defaultSidecarPlanSettings())
		defer plan.Close()
		check := func(what string, readState string, stale string, errorId string, stepCount int) *SidecarPlanSnapshot {
			t.Helper()
			snapshot := plan.GetSnapshot()
			if snapshot.Read.State != readState || snapshot.Read.Stale != stale || snapshot.Read.ErrorId != errorId || snapshot.Steps.Len() != stepCount {
				t.Fatalf("%s: the read is %+v, with %d steps", what, *snapshot.Read, snapshot.Steps.Len())
			}
			return snapshot
		}
		report := func(revision int, steps ...string) {
			thread.emit(json.RawMessage(sidecarTestWork(sidecarTestThreadRunId, revision, 1, steps...)))
			sidecarTestPass(2 * time.Second)
		}

		plan.Start()
		sidecarTestPass(time.Second)
		check("before the thread opened", SidecarReadUnavailable, SidecarStaleNone, SidecarPlanRunNotHere, 0)
		app.Start()
		sidecarTestPass(2 * time.Second)
		check("before the session told a plan", SidecarReadUnavailable, SidecarStaleNone, SidecarPlanNotKnown, 0)
		report(1, sidecarTestStep("s1", "doing"))
		check("the plan", SidecarReadContent, SidecarStaleNone, "", 1)

		app.Stop()
		time.Sleep(3 * sidecarThreadLinkKeep)
		report(2, sidecarTestStep("s1", "done"), sidecarTestStep("s2", "doing"))
		snapshot := check("the plan over the hidden thread", SidecarReadContent, SidecarStaleNone, "", 2)
		if snapshot.Status.Goal != "Fix the test" || snapshot.Closed {
			t.Errorf("the plan is %+v", *snapshot.Status)
		}

		app.Close()
		sidecarTestPass(2 * sidecarPlanLinkGone)
		check("after the thread closed", SidecarReadContent, SidecarStaleRefreshFailed, SidecarPlanRunNotHere, 2)
	})
}
