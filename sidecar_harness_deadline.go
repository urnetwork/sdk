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
	agentId = idTextOf(agentId)
	return traceWithReturnError(func() (string, error) {
		return self.deadlineAction(&sidecar.HarnessDeadlineParams{Agent: agentId})
	})
}

// Applies one person action to the run and revision shown by Deadline.
// Extend is a duration in nanoseconds. Due is an absolute RFC3339 time.
func (self *SidecarHarness) ChangeDeadline(agentId, runId, changeJson string) (string, error) {
	agentId = idTextOf(agentId)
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
	clock := &sidecar.HarnessDeadline{}
	if known, err := self.managedAct(params.Agent, "ur_deadline", params, clock); known {
		if err != nil {
			return "", err
		}
	} else if self.harness == nil {
		params.Network = self.network()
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

// Returns the current private run card as JSON. A caller may
// display it without confirming a review or changing any deadline.
func (self *SidecarHarness) RunCard(agentId string) (string, error) {
	agentId = idTextOf(agentId)
	return traceWithReturnError(func() (string, error) {
		return self.runCard(&sidecar.HarnessDeadlineParams{Agent: agentId, Card: true})
	})
}

// Records that the person reviewed this exact revision.
// It neither accepts an approval nor promotes a rejected later candidate.
func (self *SidecarHarness) ReviewFirstPass(agentId, runId string, revision int64) (string, error) {
	agentId = idTextOf(agentId)
	return traceWithReturnError(func() (string, error) {
		run, err := sidecar.ParseId(runId)
		if err != nil {
			return "", err
		}
		if revision <= 0 {
			return "", errors.New("read the run card before reviewing")
		}
		return self.runCard(&sidecar.HarnessDeadlineParams{Agent: agentId, Run: run, Card: true, ReviewRevision: uint64(revision)})
	})
}

// The daemon and in-process path use the same ownership and revision checks.
func (self *SidecarHarness) runCard(params *sidecar.HarnessDeadlineParams) (string, error) {
	card, err := self.runCardOf(params)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(card)
	return string(data), err
}

// The card of exactly params' agent and, where it names one, its run.
func (self *SidecarHarness) runCardOf(params *sidecar.HarnessDeadlineParams) (*sidecar.HarnessRunCard, error) {
	card := &sidecar.HarnessRunCard{}
	if known, err := self.managedAct(params.Agent, "ur_deadline", params, card); known {
		if err != nil {
			return nil, err
		}
	} else if self.harness == nil {
		params.Network = self.network()
		err := sidecarRemoteKnown(self.remote().call(self.ctx(), "harness.deadline", params, true, card),
			sidecar.ErrHarnessNotPrompted, sidecar.ErrHarnessAgentUnknown)
		if errors.Is(err, sidecar.ErrHarnessAgentUnknown) {
			return nil, errSidecarHarnessAgent
		}
		if err != nil {
			return nil, err
		}
	} else {
		agent, err := self.agent(params.Agent)
		if err != nil {
			return nil, err
		}
		card, err = self.harness.RunCardAction(self.ctx(), agent, params)
		if err != nil {
			return nil, err
		}
	}
	if !sidecarRunCardAnswers(card, params) {
		return nil, errors.New("the run card changed")
	}
	return card, nil
}

// Changes only the three displayed deadline preferences in the editor's
// exact vault. A text edit is a separate confirmed operation.
func (self *SidecarHarness) SetDeadlineDefaults(vault, beforeJson, nextJson string, confirmed bool) error {
	return traceWithError(func() error {
		if !confirmed {
			return sidecar.ErrHarnessPersonOnly
		}
		id, err := sidecar.ParseId(vault)
		var before, next sidecar.HarnessDeadlineDefaults
		if err != nil || id == (sidecar.Id{}) || json.Unmarshal([]byte(beforeJson), &before) != nil || json.Unmarshal([]byte(nextJson), &next) != nil {
			return errSidecarHarnessRequest
		}
		if self.args == nil {
			return errSidecarHarnessNoCore
		}
		if local := self.args.local; local != nil {
			return local.SetHarnessDeadlineDefaults(self.ctx(), &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}, id, before, next)
		}
		if self.args.remote == nil {
			return errSidecarHarnessNoCore
		}
		request := &sidecar.HarnessInstructionsSetParams{Network: self.network(), VaultId: id, BeforeDeadline: &before, Deadline: &next}
		return self.setPreferences(request)
	})
}

// Changes only the two displayed parallel preferences in the editor's
// exact vault. A text edit is a separate confirmed operation.
func (self *SidecarHarness) SetParallelDefaults(vault, beforeJson, nextJson string, confirmed bool) error {
	return traceWithError(func() error {
		if !confirmed {
			return sidecar.ErrHarnessPersonOnly
		}
		id, err := sidecar.ParseId(vault)
		var before, next sidecar.HarnessParallelDefaults
		if err != nil || id == (sidecar.Id{}) || json.Unmarshal([]byte(beforeJson), &before) != nil || json.Unmarshal([]byte(nextJson), &next) != nil {
			return errSidecarHarnessRequest
		}
		if self.args == nil {
			return errSidecarHarnessNoCore
		}
		if local := self.args.local; local != nil {
			return local.SetHarnessParallelDefaults(self.ctx(), &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}, id, before, next)
		}
		if self.args.remote == nil {
			return errSidecarHarnessNoCore
		}
		request := &sidecar.HarnessInstructionsSetParams{Network: self.network(), VaultId: id, BeforeParallel: &before, Parallel: &next}
		return self.setPreferences(request)
	})
}

// Reorders a pending later item on the currently displayed plan. An empty
// destination means last. A cut can instead move back to the first pass.
func (self *SidecarHarness) MovePlanStep(agentId, runId string, revision, workRevision int64, step, before string, moveBack bool) (string, error) {
	agentId = idTextOf(agentId)
	return traceWithReturnError(func() (string, error) {
		run, err := sidecar.ParseId(runId)
		if err != nil || run == (sidecar.Id{}) || revision <= 0 || workRevision <= 0 || step == "" || step == before || moveBack && before != "" {
			return "", errSidecarHarnessRequest
		}
		move := &sidecar.HarnessPlanMove{Revision: uint64(revision), WorkRevision: uint64(workRevision), Step: step, Before: before, MoveBack: moveBack}
		return self.runCard(&sidecar.HarnessDeadlineParams{Agent: agentId, Run: run, Card: true, Move: move})
	})
}
