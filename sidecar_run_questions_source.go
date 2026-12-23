//go:build !ios_extension && !js

package sdk

// sidecar_run_questions_source.go -- the questions of a run of the harness the bot opened on this Sidecar.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunQuestionsSource.
type sidecarRunQuestionsHarnessSource struct {
	owner *Sidecar
}

func newSidecarRunQuestionsSource(owner *Sidecar) sidecarRunQuestionsSource {
	return &sidecarRunQuestionsHarnessSource{owner: owner}
}

// See sidecarRunQuestionsSource. An agent that is not open asks nothing.
func (self *sidecarRunQuestionsHarnessSource) read(ctx context.Context, agentId string) (*sidecarRunQuestionsRead, error) {
	harness := self.owner.botHarness()
	if harness == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	read := &sidecarRunQuestionsRead{}
	for _, state := range harness.agentStates() {
		if state.Agent == agentId {
			read.runId = state.Run
		}
	}
	if !sidecarIsId(read.runId) {
		return &sidecarRunQuestionsRead{}, nil
	}
	waiting, err := self.waiting(harness, agentId, read.runId)
	if err != nil {
		return nil, err
	}
	read.waiting = waiting
	return read, nil
}

func (self *sidecarRunQuestionsHarnessSource) waiting(harness *SidecarHarness, agentId string, runId string) ([]*sidecarRunQuestionAsked, error) {
	questionsJson, err := harness.PendingQuestions(agentId, runId)
	if err != nil {
		return nil, err
	}
	requests := []*sidecar.HarnessQuestionRequest{}
	if err := json.Unmarshal([]byte(questionsJson), &requests); err != nil {
		return nil, err
	}
	waiting := []*sidecarRunQuestionAsked{}
	for _, request := range requests {
		// one the event would not carry is not shown as something the person can answer
		if question := sidecarRunQuestionAskedOf(sidecar.NewHarnessQuestionEvent(request)); question != nil && question.attended {
			waiting = append(waiting, question)
		}
	}
	return waiting, nil
}

// See sidecarRunQuestionsSource. What waits is read again first, so that an answer is for the question that was shown.
func (self *sidecarRunQuestionsHarnessSource) answer(ctx context.Context, agentId string, question *sidecarRunQuestionAsked, answers []sidecarRunQuestionAnswer) error {
	harness := self.owner.botHarness()
	if harness == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	isSame := func() (bool, error) {
		waiting, err := self.waiting(harness, agentId, question.runId)
		for _, now := range waiting {
			if now.id == question.id {
				return now.content == question.content, err
			}
		}
		return false, err
	}
	same, err := isSame()
	if err != nil {
		return err
	}
	if !same {
		return errSidecarRunQuestionChanged
	}
	id, err := sidecar.ParseId(question.id)
	if err != nil {
		return errSidecarRunQuestionChanged
	}
	response := &sidecar.HarnessQuestionResponse{Id: id}
	for i, answer := range answers {
		sent := sidecar.HarnessQuestionAnswer{Question: i, Choices: answer.choices}
		if answer.isOther {
			sent.Other = &answer.other
		}
		response.Answers = append(response.Answers, sent)
	}
	responseJson, err := json.Marshal(response)
	if err != nil {
		return err
	}
	err = harness.RespondQuestion(agentId, question.runId, string(responseJson))
	if errors.Is(err, sidecar.ErrHarnessQuestionNotPending) {
		return errSidecarRunQuestionChanged
	}
	return err
}

// See sidecarRunQuestionsSource.
func (self *sidecarRunQuestionsHarnessSource) watch(agentId string, watch *sidecarRunQuestionsWatch) Sub {
	harness := self.owner.botHarness()
	if harness == nil {
		return newSub(func() {})
	}
	return harness.watchEvents(agentId, false, func(event *sidecar.HarnessEvent) {
		switch event.Type {
		case sidecar.HarnessEventQuestion:
			if question := sidecarRunQuestionAskedOf(event); question != nil {
				watch.asked(question)
			}
		case sidecar.HarnessEventQuestionAnswered:
			if result := sidecarRunQuestionResultOf(event.QuestionAnswered()); result != nil {
				watch.came(result)
			}
		case sidecar.HarnessEventAgentStart, sidecar.HarnessEventAgentEnd:
			// it may be another run now
			watch.changed()
		}
	}, watch.changed)
}

// The question of an event, nil for one the core does not take.
func sidecarRunQuestionAskedOf(event *sidecar.HarnessEvent) *sidecarRunQuestionAsked {
	return sidecarRunQuestionAskedFrom(event.Question(), event.Enclave)
}

// The question as it was asked, nil for none or for one that cannot be shown as it is.
func sidecarRunQuestionAskedFrom(request *sidecar.HarnessQuestionRequest, enclave string) *sidecarRunQuestionAsked {
	if request == nil {
		return nil
	}
	content, err := json.Marshal(request)
	if err != nil {
		return nil
	}
	question := &sidecarRunQuestionAsked{
		id:             request.Id.String(),
		runId:          request.RunId.String(),
		content:        string(content),
		enclave:        sidecarSessionLine(enclave),
		attended:       request.Attended,
		tainted:        request.Tainted,
		working:        request.Working,
		askedAtMillis:  sidecarRunMillis(request.AskedAt),
		deadlineMillis: sidecarRunMillis(request.Deadline),
	}
	for _, asked := range request.Questions {
		part := sidecarRunQuestionPart{
			header:      sidecarSessionLine(asked.Header),
			question:    sidecarSessionLine(asked.Question),
			multiple:    asked.MultiSelect,
			recommended: -1,
		}
		if asked.Recommended != nil {
			part.recommended = *asked.Recommended
		}
		for _, option := range asked.Options {
			// a label that shows as something else than it is sent as is not one to choose
			if sidecarSessionLine(option.Label) != option.Label {
				return nil
			}
			part.options = append(part.options, sidecarRunQuestionOption{
				label:       option.Label,
				description: sidecarSessionLine(option.Description),
				preview:     sidecarShownText(option.Preview),
			})
		}
		question.parts = append(question.parts, part)
	}
	return question
}

func sidecarRunQuestionResultOf(resolution *sidecar.HarnessQuestionResolution) *sidecarRunQuestionResult {
	if resolution == nil {
		return nil
	}
	result := &sidecarRunQuestionResult{
		id:    resolution.Id.String(),
		runId: resolution.RunId.String(),
		why:   sidecarSessionLine(resolution.Why),
	}
	switch resolution.Source {
	case sidecar.HarnessQuestionPerson:
		result.state = SidecarRunQuestionAnswered
	case sidecar.HarnessQuestionUnattended:
		result.state = SidecarRunQuestionDecided
	case sidecar.HarnessQuestionTimeout:
		result.state = SidecarRunQuestionDecided
		result.timedOut = true
	case sidecar.HarnessQuestionWithdrawn:
		result.state = SidecarRunQuestionWithdrawn
	case sidecar.HarnessQuestionCanceled:
		result.state = SidecarRunQuestionCanceled
	default:
		return nil
	}
	for i, answer := range resolution.Answers {
		if answer.Question != i {
			return nil
		}
		came := sidecarRunQuestionAnswer{choices: answer.Choices}
		if answer.Other != nil {
			came.isOther = true
			came.other = sidecarShownText(*answer.Other)
		}
		result.answers = append(result.answers, came)
	}
	return result
}
