//go:build !ios_extension && !js

// The app and the desktop daemon share the same person-only clock request.
package sdk

import (
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Reads the run's deadline, source, phase, counts and revision as JSON.
func (self *SidecarHarness) Deadline(agentId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.deadlineAction(&sidecar.HarnessDeadlineParams{Agent: agentId})
	})
}

// Applies one person action to the run and revision shown by Deadline.
// Extend is a duration in nanoseconds. Due is an absolute RFC3339 time.
func (self *SidecarHarness) ChangeDeadline(agentId, runId, changeJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		run, err := sidecar.ParseId(runId)
		if err != nil {
			return "", err
		}
		change := &sidecar.HarnessDeadlineChange{}
		if err := json.Unmarshal([]byte(changeJson), change); err != nil {
			return "", err
		}
		if change.Revision == 0 {
			return "", errors.New("read the deadline before changing it")
		}
		return self.deadlineAction(&sidecar.HarnessDeadlineParams{Agent: agentId, Run: run, Change: change})
	})
}

// Person actions always take the confirmed path. Tools have no binding to this method.
func (self *SidecarHarness) deadlineAction(params *sidecar.HarnessDeadlineParams) (string, error) {
	var clock *sidecar.HarnessDeadline
	if self.harness == nil {
		params.Network = self.network()
		clock = &sidecar.HarnessDeadline{}
		if err := self.remote().call(self.ctx(), "harness.deadline", params, true, clock); err != nil {
			return "", err
		}
	} else {
		agent, err := self.agent(params.Agent)
		if err != nil {
			return "", err
		}
		clock, err = self.harness.DeadlineAction(self.ctx(), agent, params)
		if err != nil {
			return "", err
		}
	}
	b, err := json.Marshal(clock)
	return string(b), err
}
