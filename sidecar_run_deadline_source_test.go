//go:build !ios_extension && !js

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func testCoreRunCard(change func(card *sidecar.HarnessRunCard)) *sidecar.HarnessRunCard {
	at := time.Date(2026, 4, 1, 17, 2, 1, 0, time.UTC)
	card := &sidecar.HarnessRunCard{
		At:           at,
		WorkRevision: 44,
		Goal:         "Ship login",
		Estimate:     15,
		Clock:        sidecar.HarnessDeadline{Run: sidecar.Id{15: 1}, Revision: 8, Due: at.Add(-121 * time.Second), Phase: "Overdue", Source: "proposal"},
		Fit:          sidecar.HarnessDeadlineFit{SkeletonWorking: true, Cuts: []sidecar.HarnessPlanCut{{Step: "oauth", Why: "40 min behind"}, {Step: "gone", Why: "late"}}},
		Steps: []sidecar.HarnessCardStep{
			{Id: "main", Title: "Main", State: sidecar.AgentWorkTodo},
			{Id: "a", Title: "A", State: sidecar.AgentWorkTodo, Later: true, Estimate: 2},
			{Id: "running", Title: "Running", State: sidecar.AgentWorkDoing, Later: true},
			{Id: "oauth", Title: "OAuth\nlogin", State: sidecar.AgentWorkTodo, Later: true},
		},
	}
	if change != nil {
		change(card)
	}
	return card
}

func TestSidecarRunCardClock(t *testing.T) {
	overdue := sidecarRunCardOf(testCoreRunCard(nil), nil)
	if overdue.Phase != SidecarRunOverdue || overdue.OverdueMinutes != 3 || overdue.DueFrom != SidecarRunDueProposal || !overdue.SkeletonWorking || !overdue.CanExtend ||
		!overdue.CanStop || overdue.CanReview || overdue.Revision != 8 || overdue.WorkRevision != 44 || overdue.CpuPercent != -1 {
		t.Fatalf("an overdue run is %+v", *overdue)
	}
	none := sidecarRunCardOf(testCoreRunCard(func(card *sidecar.HarnessRunCard) {
		card.Clock.Due, card.Clock.Phase, card.Clock.Source = time.Time{}, "first pass", "none"
	}), nil)
	if none.DueMillis != 0 || none.CanExtend || !none.CanChangeDue || none.OverdueMinutes != 0 {
		t.Fatalf("a run with no deadline is %+v", *none)
	}
	stopped := sidecarRunCardOf(testCoreRunCard(func(card *sidecar.HarnessRunCard) {
		card.Clock.Phase, card.Clock.FirstReady = "stop", card.At
	}), nil)
	if stopped.CanStop || stopped.CanChangeDue || stopped.CanExtend || !stopped.CanReview {
		t.Fatalf("a stopped run is %+v", *stopped)
	}
}

func TestSidecarRunCardMoves(t *testing.T) {
	shown := func(change func(card *sidecar.HarnessRunCard)) (string, *SidecarRunCard) {
		card := sidecarRunCardOf(testCoreRunCard(func(card *sidecar.HarnessRunCard) {
			card.Clock.Phase = "first pass"
			if change != nil {
				change(card)
			}
		}), nil)
		keys := ""
		for _, step := range card.Movable.getAll() {
			keys += step.StepId + " "
		}
		return keys, card
	}
	keys, card := shown(nil)
	if keys != "a oauth " || card.Movable.Get(1).Title != "OAuth login" || card.Movable.Get(0).Minutes != 2 {
		t.Fatalf("the later steps that wait are %q", keys)
	}
	if card.Cuts.Len() != 2 || !card.Cuts.Get(0).CanMoveBack || card.Cuts.Get(0).Title != "OAuth login" || card.Cuts.Get(1).CanMoveBack || card.Cuts.Get(1).Title != "gone" {
		t.Fatalf("the cuts are %+v and %+v", *card.Cuts.Get(0), *card.Cuts.Get(1))
	}
	for _, change := range []func(card *sidecar.HarnessRunCard){
		func(card *sidecar.HarnessRunCard) { card.Clock.FirstReady = card.At },
		func(card *sidecar.HarnessRunCard) { card.WorkRevision = 0 },
		func(card *sidecar.HarnessRunCard) { card.Clock.Phase = "wrap-up" },
		func(card *sidecar.HarnessRunCard) { card.Clock.Phase = "Overdue" },
	} {
		if keys, card := shown(change); keys != "" || card.Cuts.Get(0).CanMoveBack {
			t.Errorf("a plan that takes no move offers %q", keys)
		}
	}
}

func TestSidecarRunCardHostsAndResults(t *testing.T) {
	first, second := sidecar.Id{15: 1}, sidecar.Id{15: 2}
	card := sidecarRunCardOf(testCoreRunCard(func(card *sidecar.HarnessRunCard) {
		card.Hosts = []sidecar.HarnessHostSample{
			{SidecarId: first, Physical: 1, Logical: 1, Load: 1, Total: 4096, Available: 512},
			{SidecarId: second, Physical: 2, Logical: 6, Load: 0, Total: 2048, Available: 256,
				Volumes: []sidecar.HarnessHostVolume{{Total: 1000, Free: 900}, {Total: 1024, Free: 24}, {Total: 10, Free: 20}}},
			// numbers that cannot be
			{SidecarId: sidecar.Id{15: 3}, Physical: 1, Logical: 1, Load: 1, Total: 128, Available: 512},
			{SidecarId: sidecar.Id{15: 4}, Physical: 0, Logical: 1, Load: 1, Total: 128},
			{SidecarId: sidecar.Id{15: 5}, Physical: 1, Logical: 1, Load: 2, Total: 128},
		}
		card.Results = []sidecar.HarnessPassResult{
			{Stage: "delivered", At: card.At, Checks: "passed"},
			{Stage: "tried, not kept", Index: 1, Detail: "time\u202eout\x1b[31m"},
			{Stage: "kept", Index: 2, Checks: "passed"},
			{Stage: "another"},
		}
	}), map[string]string{first.String(): "desk"})
	if card.CpuPercent != 25 || card.Hosts.Len() != 2 || card.Hosts.Get(0).Name != "desk" || card.Hosts.Get(0).MemoryUsedBytes != 3584 ||
		card.Hosts.Get(1).DiskUsedBytes != 1000 || card.Hosts.Get(1).DiskBytes != 1024 || card.Hosts.Get(1).DeviceId != second.String() {
		t.Fatalf("the hosts are %d, busy %d", card.Hosts.Len(), card.CpuPercent)
	}
	kinds := ""
	for _, result := range card.Results.getAll() {
		kinds += result.Kind + " "
	}
	if kinds != "first_pass not_kept later " || card.Results.Get(1).Detail != "timeout[31m" {
		t.Fatalf("the results are %q, %q", kinds, card.Results.Get(1).Detail)
	}
}

func TestSidecarRunCardIntent(t *testing.T) {
	intent := sidecarRunCardOf(testCoreRunCard(func(card *sidecar.HarnessRunCard) {
		card.Ask, card.Done, card.FirstPass = "Fix login", "People sign in", []string{"Password login"}
		card.Asks = []sidecar.AgentWorkAsk{{Text: "keep the old page", Answered: "kept"}}
		card.Later = []sidecar.HarnessCardLater{{Text: "OAuth", Why: "asked for", Kind: "do"}}
		card.Also = []sidecar.HarnessCardAlso{{Text: "Dark mode", Kind: "offer"}}
		card.Unclear = []sidecar.HarnessCardUnclear{{Text: "Which provider", Question: "Google?"}}
	}), nil).Intent
	if intent == nil || intent.Goal != "Ship login" || intent.FirstPassMinutes != 15 || intent.FirstPass.Get(0) != "Password login" || intent.Asks.Get(0).Answered != "kept" ||
		intent.Later.Get(0).Kind != SidecarRunFurtherDo || intent.Also.Get(0).Kind != SidecarRunFurtherOffer || intent.Unclear.Get(0).Question != "Google?" {
		t.Fatalf("the intent is %+v", intent)
	}
	for what, change := range map[string]func(card *sidecar.HarnessRunCard){
		"no goal":    func(card *sidecar.HarnessRunCard) { card.Goal = " " },
		"no plan":    func(card *sidecar.HarnessRunCard) { card.WorkRevision = 0 },
		"minus":      func(card *sidecar.HarnessRunCard) { card.Estimate = -1 },
		"other kind": func(card *sidecar.HarnessRunCard) { card.Later = []sidecar.HarnessCardLater{{Text: "x", Kind: "run"}} },
		"no text":    func(card *sidecar.HarnessRunCard) { card.Also = []sidecar.HarnessCardAlso{{Kind: "do"}} },
		"both ways": func(card *sidecar.HarnessRunCard) {
			card.Unclear = []sidecar.HarnessCardUnclear{{Text: "x", Default: "a", Question: "b"}}
		},
		"neither way": func(card *sidecar.HarnessRunCard) { card.Unclear = []sidecar.HarnessCardUnclear{{Text: "x"}} },
	} {
		if intent := sidecarRunCardOf(testCoreRunCard(change), nil).Intent; intent != nil {
			t.Errorf("%s: it shows %+v", what, *intent)
		}
	}
}

// T33: what the agent understood and its steps have what a screen would not show written out, and what a language spells
// with kept.
func TestSidecarRunCardWordsAreSafe(t *testing.T) {
	const persian = "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"
	card := sidecarRunCardOf(testCoreRunCard(func(card *sidecar.HarnessRunCard) {
		card.Goal, card.Done, card.FirstPass = "Pay\u200cPal\n"+persian, "Done\u202e", []string{persian, "a\u200bb"}
		card.Unclear = []sidecar.HarnessCardUnclear{{Text: "Which\u2066 one", Default: "a\ufe0f"}}
		card.Clock.Phase = "first pass"
		for i := range card.Steps {
			card.Steps[i].Title = persian + "\nsafe\u202e"
		}
		card.Fit.Cuts[0].Why = "late\u00ad"
	}), nil)
	intent := card.Intent
	if intent == nil || intent.Goal != "Pay\\u{200C}Pal\n"+persian || intent.Done != `Done\u{202E}` || intent.FirstPass.Get(0) != persian || intent.FirstPass.Get(1) != `a\u{200B}b` ||
		intent.Unclear.Get(0).Text != `Which\u{2066} one` || intent.Unclear.Get(0).Takes != `a\u{FE0F}` {
		t.Errorf("the intent is %+v", intent)
	}
	const step = persian + ` safe\u{202E}`
	if card.Movable.Len() == 0 || card.Movable.Get(0).Title != step || card.Cuts.Len() == 0 || card.Cuts.Get(0).Title != step || card.Cuts.Get(0).Why != `late\u{00AD}` {
		t.Errorf("the steps are %+v, %+v", card.Movable, card.Cuts)
	}
}
