//go:build !ios_extension && !js

package sdk

import (
	"reflect"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func testCoreQuestion(change func(request *sidecar.HarnessQuestionRequest)) *sidecarRunQuestionAsked {
	at := time.Date(2026, 4, 1, 17, 0, 0, 0, time.UTC)
	recommended := 1
	request := &sidecar.HarnessQuestionRequest{
		Id: sidecar.Id{15: 1}, AgentId: sidecar.Id{15: 2}, RunId: sidecar.Id{15: 3},
		AskedAt: at, Deadline: at.Add(time.Minute), Attended: true, Tainted: true, Working: true,
		Questions: []sidecar.HarnessQuestion{{
			Header: "Login", Question: "Which one\u202e first?\nPay\u200cPal \u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", Recommended: &recommended,
			Options: []sidecar.HarnessQuestionOption{{Label: "Mail", Description: "A code"}, {Label: "Google", Description: "OAuth", Preview: "a\nb"}},
		}},
	}
	change(request)
	return sidecarRunQuestionAskedOf(sidecar.NewHarnessQuestionEvent(request))
}

// T32: a question is what the core asks, with what a screen would not show written out and what a language spells with
// kept.
func TestSidecarRunQuestionOfTheCore(t *testing.T) {
	question := testCoreQuestion(func(request *sidecar.HarnessQuestionRequest) {})
	if question == nil || !question.attended || !question.tainted || !question.working || question.deadlineMillis-question.askedAtMillis != 60_000 ||
		question.id != (sidecar.Id{15: 1}).String() || question.runId != (sidecar.Id{15: 3}).String() || len(question.parts) != 1 {
		t.Fatalf("it is %+v", question)
	}
	part := question.parts[0]
	if part.question != "Which one\\u{202E} first? Pay\\u{200C}Pal \u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645" || part.header != "Login" || part.recommended != 1 || part.multiple || len(part.options) != 2 ||
		part.options[1] != (sidecarRunQuestionOption{label: "Google", description: "OAuth", preview: "a\nb"}) {
		t.Fatalf("it asks %+v", part)
	}
	none := testCoreQuestion(func(request *sidecar.HarnessQuestionRequest) {
		request.Questions[0].Recommended = nil
		request.Deadline = time.Time{}
	})
	if none == nil || none.parts[0].recommended != -1 || none.deadlineMillis != 0 {
		t.Fatalf("with nothing recommended it is %+v", none)
	}
	if none.content == question.content {
		t.Fatal("another question has the same content")
	}
	hidden := testCoreQuestion(func(request *sidecar.HarnessQuestionRequest) {
		request.Questions[0].Options[0] = sidecar.HarnessQuestionOption{Label: "Mail\u202e", Description: "A\u200b code", Preview: "a\u200c\n\tb\tc"}
	})
	if hidden == nil || hidden.parts[0].options[0] != (sidecarRunQuestionOption{label: `Mail\u{202E}`, description: `A\u{200B} code`, preview: "a\\u{200C}\n  b\\u{0009}c"}) {
		t.Fatalf("an option with hidden characters is %+v", hidden)
	}
	if other := sidecarRunQuestionAskedOf(sidecar.NewHarnessEvent(sidecar.HarnessEventAgentEnd)); other != nil {
		t.Fatalf("another event is %+v", *other)
	}
}

func TestSidecarRunQuestionResultOfTheCore(t *testing.T) {
	typed := "by\u202e hand"
	resolutionOf := func(source sidecar.HarnessQuestionSource) *sidecar.HarnessQuestionResolution {
		return &sidecar.HarnessQuestionResolution{
			Id: sidecar.Id{15: 1}, RunId: sidecar.Id{15: 3}, Source: source, Why: "no one\nanswered",
			Answers: []sidecar.HarnessQuestionAnswer{{Question: 0, Choices: []int{1}}, {Question: 1, Other: &typed}},
		}
	}
	for source, state := range map[sidecar.HarnessQuestionSource]string{
		sidecar.HarnessQuestionPerson:     SidecarRunQuestionAnswered,
		sidecar.HarnessQuestionUnattended: SidecarRunQuestionDecided,
		sidecar.HarnessQuestionTimeout:    SidecarRunQuestionDecided,
		sidecar.HarnessQuestionWithdrawn:  SidecarRunQuestionWithdrawn,
		sidecar.HarnessQuestionCanceled:   SidecarRunQuestionCanceled,
	} {
		result := sidecarRunQuestionResultOf(resolutionOf(source))
		if result == nil || result.state != state || result.timedOut != (source == sidecar.HarnessQuestionTimeout) || result.why != "no one answered" {
			t.Fatalf("for %q it is %+v", source, result)
		}
		if len(result.answers) != 2 || !reflect.DeepEqual(result.answers[0].choices, []int{1}) || !result.answers[1].isOther || result.answers[1].other != "by hand" {
			t.Fatalf("for %q the answers are %+v", source, result.answers)
		}
	}
	if result := sidecarRunQuestionResultOf(resolutionOf("model")); result != nil {
		t.Fatalf("a source that is not known is %+v", *result)
	}
	// answers for other questions than those asked are none
	moved := resolutionOf(sidecar.HarnessQuestionPerson)
	moved.Answers[1].Question = 5
	if result := sidecarRunQuestionResultOf(moved); result != nil {
		t.Fatalf("moved answers are %+v", *result)
	}
}
