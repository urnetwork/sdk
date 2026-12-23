//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_plan_view_source_harness.go -- the plan of a run of this device's own
// Harness.

import (
	"context"
	"errors"
	"strconv"
)

type sidecarHarnessPlanSource struct {
	sidecarViewMember
	owner   *Sidecar
	agentId string
	runId   string
}

// Opens the plan of a run that the bot's harness holds, for the member signed in to
// api.
func (self *Sidecar) OpenRunPlanViewController(api *Api, agentId string, runId string) *SidecarPlanViewController {
	source := &sidecarHarnessPlanSource{
		sidecarViewMember: newSidecarViewMember(self, api),
		owner:             self,
		agentId:           agentId,
		runId:             runId,
	}
	return newSidecarPlanViewController(self.ctx, source, agentId, runId, defaultSidecarViewSettings(), defaultSidecarPlanSettings())
}

// The harness is asked for at each read, since the bot may open it after the page.
func (self *sidecarHarnessPlanSource) work() (*SidecarHarnessWork, error) {
	harness := self.owner.botHarness()
	if harness == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	work, err := harness.Work(self.agentId, self.runId)
	if errors.Is(err, errSidecarHarnessWorkLocal) {
		err = &sidecarReadError{state: SidecarReadUnavailable}
	}
	return work, err
}

type sidecarHarnessPlanFollower struct {
	told func(encoded []byte)
}

func (self *sidecarHarnessPlanFollower) OnWorkState(stateJson string) {
	self.told([]byte(stateJson))
}

func (self *sidecarHarnessPlanSource) follow(told func(encoded []byte)) (Sub, error) {
	work, err := self.work()
	if err != nil {
		return nil, err
	}
	return work.Subscribe(&sidecarHarnessPlanFollower{told: told})
}

// The page is of the goal asked for only when that is the run's goal before the
// read and after it: another goal can have a step of the same id.
func (self *sidecarHarnessPlanSource) items(ctx context.Context, goalRevision int64, query []byte) ([]byte, error) {
	work, err := self.work()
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
	update, err := work.harness.WorkState(work.agentId, work.runId)
	return err == nil && update != nil && update.Work != nil && update.Work.GoalRevision == uint64(goalRevision)
}

func (self *sidecarHarnessPlanSource) earlierGoals(ctx context.Context, before int64) ([]byte, error) {
	work, err := self.work()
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
