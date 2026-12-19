//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The editor's read is bound to the same displayed vault and source text.
func TestSidecarHarnessStandingInstructions(t *testing.T) {
	vault := sidecar.NewId()
	stamp := time.Date(2026, 7, 1, 8, 9, 10, 0, time.UTC)
	daemon := newTestComputeDaemon(map[string]any{
		"harness.instructions.show": &sidecar.HarnessInstructions{Text: "Prefer short answers.\n", VaultId: vault, MaxByteCount: 8192, ChangedAt: stamp},
		"harness.instructions.set":  map[string]bool{},
	})
	view := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	raw, err := view.Instructions()
	settings := &sidecar.HarnessInstructions{}
	if err != nil || json.Unmarshal([]byte(raw), settings) != nil || settings.VaultId != vault || !settings.ChangedAt.Equal(stamp) || settings.Text != "Prefer short answers.\n" || settings.MaxByteCount != 8192 {
		t.Fatalf("settings %q: %v", raw, err)
	}
	if !errors.Is(view.SetInstructions(vault.String(), settings.Text, "", false), sidecar.ErrHarnessPersonOnly) || !errors.Is(view.SetInstructions("", settings.Text, "", true), errSidecarHarnessRequest) {
		t.Fatal("editor accepted an unconfirmed or untargeted change")
	}
	if err := view.SetInstructions(vault.String(), settings.Text, "", true); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].confirmed || !calls[1].confirmed || calls[1].method != "harness.instructions.set" {
		t.Fatalf("calls %+v", calls)
	}
	params := &sidecar.HarnessInstructionsSetParams{}
	if err := json.Unmarshal(calls[1].params, params); err != nil || params.Network != "the paired network" || params.VaultId != vault || params.Text == nil || *params.Text != "" || params.Before == nil || *params.Before != settings.Text {
		t.Fatal("lost the precondition or failed to clear the text")
	}
}

// Reopening a card for an old run cannot answer a new run's question.
func TestSidecarHarnessQuestionCard(t *testing.T) {
	agent, run, id := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	question := &sidecar.HarnessQuestionRequest{Id: id, AgentId: agent, RunId: run, Attended: true, Working: true}
	daemon := newTestComputeDaemon(map[string]any{
		"harness.events":           map[string]any{"questions": []*sidecar.HarnessQuestionRequest{question}},
		"harness.respond_question": map[string]bool{},
	})
	view := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	raw, err := view.PendingQuestions(agent.String(), run.String())
	var cards []*sidecar.HarnessQuestionRequest
	if err != nil || json.Unmarshal([]byte(raw), &cards) != nil || len(cards) != 1 || cards[0].Id != id || !cards[0].Attended || !cards[0].Working {
		t.Fatalf("pending %q: %v", raw, err)
	}
	if raw, err := view.PendingQuestions(agent.String(), sidecar.NewId().String()); !errors.Is(err, sidecar.ErrHarnessQuestionNotPending) || raw != "" {
		t.Fatal("wrong run's card appeared")
	}
	if err := view.RespondQuestion(agent.String(), run.String(), `{"answers":[{}]}`); !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatal("missing question index accepted")
	}
	reply, err := json.Marshal(&sidecar.HarnessQuestionResponse{Id: id, Answers: []sidecar.HarnessQuestionAnswer{{Question: 0, Choices: []int{1}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := view.RespondQuestion(agent.String(), run.String(), string(reply)); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 3 || !calls[0].confirmed || !calls[2].confirmed || calls[2].method != "harness.respond_question" {
		t.Fatalf("calls %+v", calls)
	}
	var request sidecarControlAnswerQuestionParams
	if json.Unmarshal(calls[2].params, &request) != nil || request.Agent != agent.String() || request.Run != run || request.Response == nil || request.Response.Id != id || request.Response.Answers[0].Choices[0] != 1 {
		t.Fatal("lost run or question identity")
	}
}
