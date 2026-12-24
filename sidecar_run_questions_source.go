//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_run_questions_source.go -- the questions of a run of the harness that is open here (sidecar_run_harness.go).

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunQuestionsSource.
type sidecarRunQuestionsHarnessSource struct {
	harness func() (sidecarRunHarness, error)
}

func newSidecarRunQuestionsSource(owner *Sidecar) sidecarRunQuestionsSource {
	return &sidecarRunQuestionsHarnessSource{harness: func() (sidecarRunHarness, error) { return sidecarRunHarnessOf(owner) }}
}

// See sidecarRunQuestionsSource. An agent that is not open asks nothing.
func (self *sidecarRunQuestionsHarnessSource) read(ctx context.Context, agentId string) (*sidecarRunQuestionsRead, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	read := &sidecarRunQuestionsRead{runId: harness.runIdOf(agentId)}
	if !sidecarIsId(read.runId) {
		return &sidecarRunQuestionsRead{}, nil
	}
	if read.waiting, err = self.waiting(harness, agentId, read.runId); err != nil {
		return nil, err
	}
	return read, nil
}

func (self *sidecarRunQuestionsHarnessSource) waiting(harness sidecarRunHarness, agentId string, runId string) ([]*sidecarRunQuestionAsked, error) {
	requests, err := harness.questions(agentId, runId)
	if err != nil {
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
	harness, err := self.harness()
	if err != nil {
		return err
	}
	waiting, err := self.waiting(harness, agentId, question.runId)
	if err != nil {
		return err
	}
	isSame := slices.ContainsFunc(waiting, func(now *sidecarRunQuestionAsked) bool {
		return now.id == question.id && now.content == question.content
	})
	id, err := sidecar.ParseId(question.id)
	if !isSame || err != nil {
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
	err = harness.answerQuestion(agentId, question.runId, response)
	if errors.Is(err, sidecar.ErrHarnessQuestionNotPending) {
		return errSidecarRunQuestionChanged
	}
	return err
}

// See sidecarRunQuestionsSource.
func (self *sidecarRunQuestionsHarnessSource) watch(agentId string, watch *sidecarRunQuestionsWatch) Sub {
	harness, err := self.harness()
	if err != nil {
		return newSub(func() {})
	}
	return harness.watch(agentId, func(event *sidecar.HarnessEvent) {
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
			header:      sidecarAskedLine(asked.Header),
			question:    sidecarAskedLine(asked.Question),
			multiple:    asked.MultiSelect,
			recommended: -1,
		}
		if asked.Recommended != nil {
			part.recommended = *asked.Recommended
		}
		labels, previews := []string{}, []string{}
		for _, option := range asked.Options {
			labels, previews = append(labels, option.Label), append(previews, option.Preview)
		}
		previews = sidecar.ApprovalUntrustedPreviews(previews)
		// an answer names the option by its place, so a label may be shown as something else than it is
		for i, label := range sidecar.ApprovalUntrustedChoices(labels) {
			part.options = append(part.options, sidecarRunQuestionOption{
				label:       label,
				description: sidecarAskedLine(asked.Options[i].Description),
				preview:     previews[i],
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
