//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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
		// each report has its progress in it, as a session tells it
		report := func(revision int, done int, steps ...string) {
			progress := fmt.Sprintf(`"steps":[%s],"progress":{"kind":"steps","goal":"Fix the test","done":%d,"failed":0,"skipped":0,"open":%d,"total":%d,"fraction":%g,"added":0,"done_24h":null,"time_left_s":null,"ended":null}}}`,
				strings.Join(steps, ","), done, len(steps)-done, len(steps), float64(done)/float64(len(steps)))
			work, _, _ := strings.Cut(sidecarTestWork(sidecarTestThreadRunId, revision, 1, steps...), `"steps":[`)
			thread.emit(json.RawMessage(work + progress))
			sidecarTestPass(2 * time.Second)
		}

		plan.Start()
		sidecarTestPass(time.Second)
		check("before the thread opened", SidecarReadUnavailable, SidecarStaleNone, SidecarPlanRunNotHere, 0)
		app.Start()
		sidecarTestPass(2 * time.Second)
		check("before the session told a plan", SidecarReadUnavailable, SidecarStaleNone, SidecarPlanNotKnown, 0)
		report(1, 0, sidecarTestStep("s1", "doing"))
		check("the plan", SidecarReadContent, SidecarStaleNone, "", 1)

		app.Stop()
		time.Sleep(3 * sidecarThreadLinkKeep)
		report(2, 1, sidecarTestStep("s1", "done"), sidecarTestStep("s2", "doing"))
		snapshot := check("the plan over the hidden thread", SidecarReadContent, SidecarStaleNone, "", 2)
		if snapshot.Status.Goal != "Fix the test" || snapshot.Status.Finished != 1 || snapshot.Status.Total != 2 || snapshot.Closed {
			t.Errorf("the plan is %+v", *snapshot.Status)
		}

		app.Close()
		sidecarTestPass(2 * sidecarPlanLinkGone)
		check("after the thread closed", SidecarReadContent, SidecarStaleRefreshFailed, SidecarPlanRunNotHere, 2)
	})
}
