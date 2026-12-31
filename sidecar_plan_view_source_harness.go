//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_plan_view_source_harness.go -- the plan of a run of this device's own
// Harness: the app's, the daemon's, or the one in ur.io's page Worker. A run that is
// not in it can be one of an open thread's session (sidecar_plan_view_source_link.go).

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"

	"github.com/urnetwork/sidecar"
)

type sidecarHarnessPlanSource struct {
	sidecarViewMember
	owner   *Sidecar
	agentId string
	runId   string
	// an open thread's link told the run's plan
	linked atomic.Bool
}

// Opens the plan of a run that the bot's harness holds, or that an open thread has a link
// to, for the member signed in to api.
func (self *Sidecar) OpenRunPlanViewController(api *Api, agentId string, runId string) *SidecarPlanViewController {
	agentId = idTextOf(agentId)
	runId = idTextOf(runId)
	source := &sidecarHarnessPlanSource{
		sidecarViewMember: newSidecarViewMember(self, api),
		owner:             self,
		agentId:           agentId,
		runId:             runId,
	}
	return newSidecarPlanViewController(self.ctx, source, agentId, runId, defaultSidecarViewSettings(), defaultSidecarPlanSettings())
}

// The harness is asked for at each read, since the bot may open it after the page. An
// agent that is not open in it, which another device or an enclave may run, or whose run
// is another by now, has no plan to read here.
func (self *sidecarHarnessPlanSource) work() (*SidecarHarnessWork, error) {
	work, err := self.owner.harnessWork(self.agentId, self.runId)
	switch {
	case errors.Is(err, sidecar.ErrHarnessAgentUnknown):
		err = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarPlanRunNotHere}
	case errors.Is(err, errSidecarRemoteNoMethod):
		err = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarErrorUnsupported}
	}
	return work, err
}

// Whether the Harness here was asked and does not have the run, or there is none to ask.
func (self *sidecarHarnessPlanSource) isNotHere(err error) bool {
	var readError *sidecarReadError
	return errors.As(err, &readError) && readError.state == SidecarReadUnavailable && readError.id != SidecarErrorUnsupported
}

type sidecarHarnessPlanFollower struct {
	told func(encoded []byte, err error)
}

func (self *sidecarHarnessPlanFollower) OnWorkState(stateJson string) {
	self.told([]byte(stateJson), nil)
}

func (self *sidecarHarnessPlanSource) follow(told func(encoded []byte, err error)) (Sub, error) {
	work, err := self.work()
	if self.isNotHere(err) {
		return self.followLink(told)
	}
	if err != nil {
		return nil, err
	}
	return work.Subscribe(&sidecarHarnessPlanFollower{told: told})
}

// The page is of the goal asked for only when that is the run's goal before the
// read and after it: another goal can have a step of the same id.
func (self *sidecarHarnessPlanSource) items(ctx context.Context, goalRevision int64, query []byte) ([]byte, error) {
	work, err := self.work()
	if self.isNotHere(err) && self.linked.Load() {
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: sidecarPlanItemsElsewhere}
	}
	if err != nil {
		return nil, err
	}
	if !self.hasGoal(work, goalRevision) {
		return nil, &sidecarReadError{}
	}
	encoded, err := work.Items(string(query))
	if err != nil {
		return nil, err
	}
	if !self.hasGoal(work, goalRevision) {
		return nil, &sidecarReadError{}
	}
	return []byte(encoded), nil
}

func (self *sidecarHarnessPlanSource) hasGoal(work *SidecarHarnessWork, goalRevision int64) bool {
	view, err := work.view()
	return err == nil && view.Work != nil && view.Work.GoalRevision == uint64(goalRevision)
}

func (self *sidecarHarnessPlanSource) earlierGoals(ctx context.Context, before int64) ([]byte, error) {
	work, err := self.work()
	if self.isNotHere(err) && self.linked.Load() {
		return []byte(`{"goals":[]}`), nil
	}
	if err != nil {
		return nil, err
	}
	beforeText := ""
	if 0 < before {
		beforeText = strconv.FormatInt(before, 10)
	}
	encoded, err := work.EarlierGoals(beforeText)
	return []byte(encoded), err
}
