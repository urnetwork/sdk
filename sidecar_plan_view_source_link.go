//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_plan_view_source_link.go -- the plan of a run on another device or in an
// enclave, as far as its session gives it (DESIGN-COMPUTE.md, 7.10; T26): the thread
// that shows the session here has a link to it, whose log this reads the agent's newest
// report from (sidecar.HarnessLinkLog). No link is opened for a plan.
//
//   - The log is read at the pace of a run's own reports, while the plan is shown. The
//     thread can open before the plan or after it.
//   - The other side tells its plan as the link begins to watch, and one of an earlier
//     version only when the plan changes next. Until it is told, the plan is not known,
//     which is no run without a plan: it is unavailable then and says so.
//   - Without the link, the plan stays as it was last, and says that it could not be read
//     again.
//   - The items of a step and the goals before are only on the run's own device.

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/urnetwork/sidecar"
)

// How long the link can be gone before the plan says so. One that is opened again at
// once is no news.
const sidecarPlanLinkGone = 5 * time.Second

// Follows the run by its thread's link, until the Sub closes.
func (self *sidecarHarnessPlanSource) followLink(told func(encoded []byte, err error)) (Sub, error) {
	agentId, runId, err := sidecarHarnessWorkIds(self.agentId, self.runId)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(self.owner.ctx)
	follower := &sidecarPlanLinkFollower{agentId: agentId, runId: runId, linked: &self.linked, told: told}
	interval := sidecar.DefaultHarnessSettings().WorkUpdateMinInterval
	go func() {
		defer cancel()
		// a callback's panic can hold private report text
		_ = trace(func() {
			for ctx.Err() == nil {
				follower.read(self.linkWork(), time.Now())
				if sidecarViewWait(ctx, interval) != nil {
					return
				}
			}
		})
	}()
	return newSub(cancel), nil
}

// What the link of the agent's open thread brought, nil for no such link.
func (self *sidecarHarnessPlanSource) linkWork() *sidecar.HarnessLinkWork {
	if log := self.owner.harnessLinkLog(self.agentId); log != nil {
		return log.Work()
	}
	return nil
}

// Tells each report once, and why there is none. For one goroutine.
type sidecarPlanLinkFollower struct {
	agentId sidecar.Id
	runId   sidecar.Id
	// a link told the run's plan, to this follower or one before it
	linked *atomic.Bool
	told   func(encoded []byte, err error)

	// the last report told, nil after a failure
	shown *sidecar.HarnessWorkView
	// the failure told last
	failure string
	// since when the link is gone, zero while it is there
	goneAt time.Time
}

func (self *sidecarPlanLinkFollower) read(work *sidecar.HarnessLinkWork, now time.Time) {
	switch {
	case work == nil || work.IsKnown && work.Update.RunId != self.runId:
		self.fail(SidecarPlanRunNotHere, now)
		return
	case !work.IsKnown:
		self.fail(SidecarPlanNotKnown, now)
		return
	}
	self.goneAt = time.Time{}
	view := sidecar.NewHarnessWorkView(self.agentId, self.runId, work.Update)
	if view.Work == nil {
		// it was cleared, as the Harness's own report of no goal says it
		view.Progress = &sidecar.AgentWorkProgress{Kind: sidecar.AgentWorkProgressNone}
	}
	view.Activity = &sidecar.AgentWorkActivity{Busy: sidecar.AgentStateIdle}
	if work.Running {
		view.Activity.Busy = sidecar.AgentStateWorking
	}
	if self.shown != nil && view.ShowsSame(self.shown) {
		return
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		return
	}
	self.shown, self.failure = view, ""
	self.linked.Store(true)
	self.told(encoded, nil)
}

// A plan that was told once stays, and is only not of now.
func (self *sidecarPlanLinkFollower) fail(reason string, now time.Time) {
	failure := &sidecarReadError{state: SidecarReadUnavailable, id: reason}
	if self.linked.Load() {
		if self.goneAt.IsZero() {
			self.goneAt = now
		}
		if now.Sub(self.goneAt) < sidecarPlanLinkGone {
			return
		}
		failure = &sidecarReadError{id: reason}
	}
	if self.failure == reason {
		return
	}
	self.shown, self.failure = nil, reason
	self.told(nil, failure)
}
