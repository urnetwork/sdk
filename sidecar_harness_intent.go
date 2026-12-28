//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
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
		return self.setPreferences(request)
	})
}

// Sends a confirmed edit of the preferences to the paired daemon.
func (self *SidecarHarness) setPreferences(request *sidecar.HarnessInstructionsSetParams) error {
	err := sidecarSaveApart(self.ctx(), self.remote(), sidecar.HarnessDaemonMethodInstructionsSet, request)
	return sidecarRemoteKnown(err, sidecar.ErrHarnessInstructionsChanged, sidecar.ErrHarnessConfigConflict)
}

// Sends a confirmed edit of the member's harness config to the paired daemon, which waits up to
// ModelsKeySettings.ConfigWriteMovedTimeout for a network's config that is moving on. It takes a session of its own, so
// the app's other calls go on meanwhile on the shared one, and is bounded by that wait and CallTimeout together: a
// daemon that answers nothing holds the person's save no longer.
func sidecarSaveApart(ctx context.Context, remote sidecarBackend, method string, params any) error {
	saveCtx, cancel := sidecar.WithRequestTimeout(ctx, nil, sidecar.DefaultModelsKeySettings().ConfigWriteMovedTimeout+sidecarCallTimeoutOf(remote))
	defer cancel()
	return sidecarCallApart(saveCtx, remote, method, params, true, &json.RawMessage{})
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
		if asked, managed, err := self.managedQuestions(agentId, runId, nil); managed {
			if err != nil {
				return "", err
			}
			pending = asked
		} else if self.harness != nil {
			pending = self.harness.PendingQuestions(agentId, runId)
		} else {
			request := &sidecarControlHarnessEventsParams{Network: self.network(), Agent: agentId.String()}
			var reply struct {
				Questions []*sidecar.HarnessQuestionRequest `json:"questions"`
			}
			if err := self.lookRemote(request, &reply); err != nil {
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

// Reads an agent's events once, on a session of its own. The daemon takes a
// session that reads a run's events for the person watching it as long as the
// session lasts, so a look on the app's shared session would leave the run
// someone to ask until the app closes, whoever is there.
func (self *SidecarHarness) lookRemote(params *sidecarControlHarnessEventsParams, reply any) error {
	remote := self.remote()
	dialer, ownSession := remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if !ownSession {
		return remote.call(self.ctx(), sidecarControlMethodHarnessEvents, params, true, reply)
	}
	callTimeout := defaultSidecarRemoteSettings().CallTimeout
	if backend, ok := remote.(*sidecarRemoteBackend); ok {
		callTimeout = backend.settings.CallTimeout
	}
	ctx, cancel := context.WithTimeout(self.ctx(), callTimeout)
	defer cancel()
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return sidecarSessionEndedErr(remote, err)
	}
	defer channel.close()
	err = channel.call(ctx, sidecarControlMethodHarnessEvents, params, true, reply)
	var refusal *sidecarControlError
	if err == nil || errors.As(err, &refusal) {
		return err
	}
	return sidecarSessionEndedErr(remote, err)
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
		if _, managed, err := self.managedQuestions(agentId, runId, response); managed {
			return err
		}
		if self.harness != nil {
			return self.harness.AnswerQuestion(agentId, runId, response)
		}
		request := &sidecarControlAnswerQuestionParams{Network: self.network(), Agent: agentId.String(), Run: runId, Response: response}
		err = self.remote().call(self.ctx(), "harness.respond_question", request, true, &json.RawMessage{})
		return sidecarRemoteKnown(err, sidecar.ErrHarnessQuestionNotPending)
	})
}
