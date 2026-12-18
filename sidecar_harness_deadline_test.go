//go:build !ios_extension && !js

// The local SDK card uses the daemon's public JSON and preserves all ids.
package sdk

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Normalize only dynamic fields before comparing the mobile display shape.
func TestSidecarHarnessRunCard(t *testing.T) {
	world := newSidecarHarnessTestWorld(t, nil, true)
	listener := newSidecarHarnessTestListener()
	sub := world.view.AddListener(listener)
	defer sub.Close()
	id, err := world.view.NewAgent(`{"name":"helper","model":"` + sidecarHarnessTestModel + `"}`)
	if err != nil {
		t.Fatal(err)
	}
	world.router.script(sidecarHarnessTestText("Ready"))
	if err := world.view.Prompt(id, "Please finish in 20 minutes"); err != nil {
		t.Fatal(err)
	}
	listener.until(t, sidecar.HarnessEventAgentSettled)
	encoded, err := world.view.RunCard(id)
	var card sidecar.HarnessRunCard
	if err != nil || json.Unmarshal([]byte(encoded), &card) != nil || card.Agent.String() != id || card.Clock.Revision == 0 || card.At.IsZero() || card.Clock.Run == (sidecar.Id{}) {
		t.Fatalf("card %q: %v", encoded, err)
	}
	if card.Clock.Due.Sub(card.Clock.Requested) != 20*time.Minute || card.Clock.Source != sidecar.HarnessDeadlinePerson || card.Reviewed {
		t.Fatalf("clock %+v", card.Clock)
	}
	if _, err := world.view.ReviewFirstPass(id, sidecar.NewId().String(), int64(card.Clock.Revision)); err == nil {
		t.Fatal("reviewed a different run")
	}
	if _, err := world.view.ReviewFirstPass(id, card.Clock.Run.String(), 0); err == nil {
		t.Fatal("reviewed without a revision")
	}
	change, _ := json.Marshal(sidecar.HarnessDeadlineChange{Revision: card.Clock.Revision, Extend: 15 * time.Minute})
	if _, err := world.view.ChangeDeadline(id, card.Clock.Run.String(), string(change)); err != nil {
		t.Fatal(err)
	}
	next, err := world.view.RunCard(id)
	var after sidecar.HarnessRunCard
	if err != nil || json.Unmarshal([]byte(next), &after) != nil || after.Clock.Due.Sub(card.Clock.Due) != 15*time.Minute || after.Clock.Revision <= card.Clock.Revision || after.Clock.Run != card.Clock.Run {
		t.Fatalf("extended card %q: %v", next, err)
	}
	if _, err := world.view.ChangeDeadline(id, card.Clock.Run.String(), string(change)); err == nil {
		t.Fatal("duplicate extension")
	}
}

// Guard the private mobile reader's field names, numeric units and omissions.
func TestSidecarHarnessRunCardGolden(t *testing.T) {
	agent, run := sidecar.NewId(), sidecar.NewId()
	at := time.Date(2026, time.April, 1, 16, 40, 0, 0, time.UTC)
	card := sidecar.HarnessRunCard{
		At: at, Agent: agent, Clock: sidecar.HarnessDeadline{
			Run: run, Revision: 8, Requested: at.Add(-20 * time.Minute), Due: at.Add(40 * time.Minute),
			Source: sidecar.HarnessDeadlinePerson, Phase: "later", Tier: "HIGH", FirstReady: at,
			FirstCount: 1, FirstChecked: 1, LaterCount: 2,
		},
		Fit:     sidecar.HarnessDeadlineFit{Fits: true, SkeletonWorking: true},
		Results: []sidecar.HarnessPassResult{{Stage: "delivered", At: at, Checks: "passed"}, {Stage: "tried, not kept", At: at, Index: 1, Checks: "failed", Detail: "parse error"}},
	}
	data, err := json.Marshal(card)
	want := `{"at":"2026-04-01T16:40:00Z","agent":"` + agent.String() + `","clock":{"run":"` + run.String() + `","revision":8,"requested":"2026-04-01T16:20:00Z","due":"2026-04-01T17:20:00Z","source":"person","phase":"later","tier":"HIGH","first_ready":"2026-04-01T16:40:00Z","first_count":1,"first_checked":1,"later_count":2},"fit":{"estimate_minutes":0,"forecast_minutes":0,"review_minutes":0,"behind_minutes":0,"fits":true,"skeleton_working":true},"results":[{"stage":"delivered","at":"2026-04-01T16:40:00Z","checks":"passed"},{"stage":"tried, not kept","at":"2026-04-01T16:40:00Z","index":1,"checks":"failed","detail":"parse error"}]}`
	if err != nil || string(data) != want {
		t.Fatalf("card %s, %v", data, err)
	}
	change := sidecar.HarnessDeadlineChange{Revision: 8, Extend: 15 * time.Minute}
	data, err = json.Marshal(change)
	if err != nil || string(data) != `{"revision":8,"extend":900000000000}` {
		t.Fatalf("change %s, %v", data, err)
	}
}

// Reordering an active plan is a confirmed act on both current revisions.
func TestSidecarHarnessMovePlanStep(t *testing.T) {
	agent, run := sidecar.NewId(), sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{"harness.deadline": &sidecar.HarnessRunCard{Agent: agent, WorkRevision: 12, Clock: sidecar.HarnessDeadline{Run: run, Revision: 8}}})
	view := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	move := func(work int64, before string, restore bool) error {
		_, err := view.MovePlanStep(agent.String(), run.String(), 8, work, "extras", before, restore)
		return err
	}
	if move(0, "notes", false) == nil || move(11, "notes", true) == nil || move(11, "extras", false) == nil {
		t.Fatal("accepted ambiguous or unbound move")
	}
	if err := move(11, "notes", false); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 1 || !calls[0].confirmed || calls[0].method != "harness.deadline" {
		t.Fatalf("requests %+v", calls)
	}
	var params sidecar.HarnessDeadlineParams
	if err := json.Unmarshal(calls[0].params, &params); err != nil || params.Agent != agent.String() || params.Run != run || params.Network != "the paired network" ||
		!params.Card || params.Move == nil || *params.Move != (sidecar.HarnessPlanMove{Revision: 8, WorkRevision: 11, Step: "extras", Before: "notes"}) {
		t.Fatalf("move lost its owner or revision: %+v, %v", params, err)
	}
}
