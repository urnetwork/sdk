//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
)

// Reads the active member's standing text with the exact vault, byte limit
// and last change time. A legacy value has no recorded change time.
func (self *SidecarHarness) Instructions() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args == nil {
			return "", errSidecarHarnessNoCore
		}
		if local := self.args.local; local != nil {
			view, err := local.HarnessInstructions(self.ctx())
			if err != nil {
				return "", err
			}
			return sidecarHarnessJson(view)
		}
		if self.args.remote == nil {
			return "", errSidecarHarnessNoCore
		}
		network := self.network()
		request := &sidecar.HarnessInstructionsShowParams{Network: network}
		view := &sidecar.HarnessInstructions{}
		if err := self.remote().call(self.ctx(), sidecar.HarnessDaemonMethodInstructionsShow, request, false, view); err != nil {
			return "", err
		}
		if network != self.network() {
			return "", errSidecarHarnessSearchNetworkChanged
		}
		return sidecarHarnessJson(view)
	})
}

// A confirmed edit uses the same vault and exact original text displayed
// by Instructions. The host rechecks them before every write.
func (self *SidecarHarness) SetInstructions(vault string, before string, text string, confirmed bool) error {
	return traceWithError(func() error {
		if !confirmed {
			return sidecar.ErrHarnessPersonOnly
		}
		id, err := sidecar.ParseId(vault)
		if err != nil || id == (sidecar.Id{}) || !utf8.ValidString(before) || !utf8.ValidString(text) {
			return errSidecarHarnessRequest
		}
		if self.args == nil {
			return errSidecarHarnessNoCore
		}
		if local := self.args.local; local != nil {
			return local.SetHarnessInstructions(self.ctx(), &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}, id, before, text)
		}
		if self.args.remote == nil {
			return errSidecarHarnessNoCore
		}
		request := &sidecar.HarnessInstructionsSetParams{Network: self.network(), VaultId: id, Before: &before, Text: &text}
		return self.remote().call(self.ctx(), sidecar.HarnessDaemonMethodInstructionsSet, request, true, &json.RawMessage{})
	})
}

// A question belongs to an exact run, even when an agent name is reused.
type sidecarControlAnswerQuestionParams struct {
	Network  string                           `json:"network,omitempty"`
	Agent    string                           `json:"agent"`
	Run      sidecar.Id                       `json:"run"`
	Response *sidecar.HarnessQuestionResponse `json:"response"`
}

// Return the current choice cards after a reconnect or event gap. The
// snapshot does not move the event feed's cursor or acknowledge an answer.
func (self *SidecarHarness) PendingQuestions(agent string, run string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		agentId, err := sidecar.ParseId(agent)
		if err != nil || agentId == (sidecar.Id{}) {
			return "", errSidecarHarnessRequest
		}
		runId, err := sidecar.ParseId(run)
		if err != nil || runId == (sidecar.Id{}) {
			return "", errSidecarHarnessRequest
		}
		var pending []*sidecar.HarnessQuestionRequest
		if known, err := self.managedAct(agentId.String(), "ur_questions", &sidecar.HarnessRunQuestions{Run: runId}, &pending); known {
			if err != nil {
				return "", err
			}
		} else if self.harness != nil {
			pending = self.harness.PendingQuestions(agentId, runId)
		} else {
			request := &sidecarControlHarnessEventsParams{Network: self.network(), Agent: agentId.String()}
			var reply struct {
				Questions []*sidecar.HarnessQuestionRequest `json:"questions"`
			}
			if err := self.remote().call(self.ctx(), sidecarControlMethodHarnessEvents, request, true, &reply); err != nil {
				return "", err
			}
			if request.Network != self.network() {
				return "", errSidecarHarnessSearchNetworkChanged
			}
			pending = reply.Questions
		}
		for _, question := range pending {
			if question == nil || question.AgentId != agentId || question.RunId != runId || question.Id == (sidecar.Id{}) {
				return "", sidecar.ErrHarnessQuestionNotPending
			}
		}
		if len(pending) == 0 {
			return "[]", nil
		}
		return sidecarHarnessJson(pending)
	})
}

// Submit the person's choices to their exact agent, run and question.
// The host owns the timeout, option range and one-answer rule.
func (self *SidecarHarness) RespondQuestion(agent string, run string, responseJson string) error {
	return traceWithError(func() error {
		agentId, err := sidecar.ParseId(agent)
		if err != nil || agentId == (sidecar.Id{}) {
			return errSidecarHarnessRequest
		}
		runId, err := sidecar.ParseId(run)
		if err != nil || runId == (sidecar.Id{}) {
			return errSidecarHarnessRequest
		}
		response := &sidecar.HarnessQuestionResponse{}
		if err := sidecarComputeDecode(responseJson, response); err != nil || response.Id == (sidecar.Id{}) || len(response.Answers) == 0 {
			return errSidecarHarnessRequest
		}
		if known, err := self.managedAct(agentId.String(), "ur_questions", &sidecar.HarnessRunQuestions{Run: runId, Response: response}, nil); known {
			return err
		}
		if self.harness != nil {
			return self.harness.AnswerQuestion(agentId, runId, response)
		}
		request := &sidecarControlAnswerQuestionParams{Network: self.network(), Agent: agentId.String(), Run: runId, Response: response}
		return self.remote().call(self.ctx(), "harness.respond_question", request, true, &json.RawMessage{})
	})
}
