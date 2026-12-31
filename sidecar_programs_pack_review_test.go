//go:build !ios_extension && !js && !sidecar_http

// No live model, paid provider or approval service participates in these checks.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// One authorized installation in a synthetic UTC month. No app input
// carries the enrolled service's private agent or receipt.
func testPackCard() *sidecar.ProgramImportProgress {
	return &sidecar.ProgramImportProgress{
		Reference: &sidecar.ProgramImportReference{Name: "sample", Task: "build", Fields: &protocol.ImportFields{Model: "personal", BudgetMonth: 17}, Enclave: sidecar.NewId().String(), Snapshot: strings.Repeat("a", 64)},
		Phase:     "ready", MonthSpentNanoUsd: 9,
		Live: &sidecar.ProgramImportLive{PricePerHour: 1, Budget: &sidecar.ProgramImportBudget{Period: "2026-12", SpentNanoUsd: 9, LimitNanoUsd: 17}},
	}
}

// The paired daemon renders one review and consumes it at most once.
// The test records only the amount the person actually confirmed.
type testPackBackend struct {
	sidecarBackend
	card        *sidecar.ProgramImportProgress
	reads       int
	writes      int
	networkName string
	args        []sidecar.ProgramPackControl
	control     func() error
}

// Capture the selected personal network independently of the request.
func (self *testPackBackend) network() string { return self.networkName }

// Round-trip replies like the control transport so no pointer to the
// backend's next revision can alter the result previously shown.
func (self *testPackBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	var reply any
	switch method {
	case sidecar.DaemonMethodPackList:
		req, ok := params.(*sidecar.ProgramPackRequest)
		if !ok || confirmed || req.Input != "sample" || req.Network != self.networkName {
			return errSidecarProgramsRequest
		}
		self.reads++
		reply = []*sidecar.ProgramImportProgress{self.card}
	case sidecar.DaemonMethodPackControl:
		req, ok := params.(*sidecar.ProgramPackControl)
		if !ok || !confirmed || req.Network != self.networkName || req.Input != "sample" {
			return errSidecarProgramsRequest
		}
		self.args = append(self.args, *req)
		self.writes++
		if err := self.control(); err != nil {
			return err
		}
		reply = self.card
	default:
		return errors.New("unexpected method")
	}
	data, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

// A raise binds only the approved amount in the current UTC period.
func testPackRaise() (*testPackBackend, string) {
	card := testPackCard()
	card.Phase = "stopped"
	card.MonthSpentNanoUsd = 17
	card.Live.Budget.SpentNanoUsd = 17
	action := sidecar.ProgramImportAction{Action: "raise", Review: sidecar.ProgramSha256{27}}
	card.Live.Actions = []sidecar.ProgramImportAction{action}
	body := `{"input":"sample","action":"raise","review":"` + action.Review.String() + `","amount_nano_usd":20}`
	return &testPackBackend{card: card, networkName: "paired"}, body
}

// The pending decision has no spending authority. A later confirmation
// requires a fresh card and uses exactly its new amount and receipt.
func TestProgramsPackRaiseCurrent(t *testing.T) {
	b, body := testPackRaise()
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
	old := b.card.Live.Actions[0].Review
	fresh := sidecar.ProgramSha256{28}
	b.control = func() error {
		b.card.Live.Actions[0].Review = fresh
		b.card.Live.RaiseOutcome = "approval_pending"
		return nil
	}
	response, err := programs.ControlPack(body)
	if err != nil || !strings.Contains(response, `"raise_outcome":"approval_pending"`) || b.writes != 1 || b.args[0].AmountNanoUsd != 20 || b.args[0].Review != old {
		t.Fatal("pending did not bind original amount", err)
	}
	for _, hidden := range []string{"billing_agent_id", "approval_id", "seal", "subject"} {
		if strings.Contains(response, hidden) {
			t.Fatal("private authority reached app", hidden)
		}
	}
	b.card.Live.RaiseOutcome = ""
	changed := strings.Replace(body, ":20}", ":24}", 1)
	for _, stale := range []string{body, changed} {
		if got, err := programs.ControlPack(stale); err == nil || got != "" || b.writes != 1 {
			t.Fatal("stale approval reused", err)
		}
	}
	b.control = func() error {
		b.card.Live.Actions = nil
		b.card.Live.Budget.LimitNanoUsd = 24
		b.card.Live.RaiseOutcome = "done"
		return nil
	}
	response, err = programs.ControlPack(strings.Replace(changed, old.String(), fresh.String(), 1))
	if err != nil || b.writes != 2 || b.args[1].AmountNanoUsd != 24 || b.args[1].Review != fresh ||
		!strings.Contains(response, `"raise_outcome":"done"`) || !strings.Contains(response, `"limit_nano_usd":24`) ||
		!strings.Contains(response, `"phase":"stopped"`) {
		t.Fatal("incorrect completed amount or implicit resume", err)
	}
}

// No private control can supply its subject, signed entry or billing period.
func TestProgramsPackRaiseFields(t *testing.T) {
	b, body := testPackRaise()
	p := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
	b.control = func() error { t.Fatal("malformed amount submitted"); return nil }
	for _, wrong := range []string{":0}", ":17}", ":-1}", ":9223372036854775808}", ":1.5}", ":null}", ":20,\"agent_id\":\"other\"}", ":20,\"period\":\"month\"}", ":20,\"amount_nano_usd\":21}"} {
		if _, err := p.ControlPack(strings.Replace(body, ":20}", wrong, 1)); err == nil {
			t.Fatal("accepted invalid increase", wrong)
		}
	}
	for _, change := range []func(*sidecar.ProgramImportProgress){
		func(item *sidecar.ProgramImportProgress) { item.Live.Actions = nil },
		func(item *sidecar.ProgramImportProgress) {
			item.Live.Actions = append(item.Live.Actions, item.Live.Actions[0])
		},
		func(item *sidecar.ProgramImportProgress) { item.Phase = "unavailable"; item.Live = nil },
		func(item *sidecar.ProgramImportProgress) { item.Live.Budget.LimitNanoUsd = 18 },
		func(item *sidecar.ProgramImportProgress) { item.Reference.Removed = true },
	} {
		fixture, _ := testPackRaise()
		b.card = fixture.card
		change(b.card)
		if _, err := p.ControlPack(body); err == nil || b.writes != 0 {
			t.Fatal("missing or stale enrollment used")
		}
	}
}

// An expired month or substituted copy cannot inherit a result even
// after the transport reported success. Denial never retries.
func TestProgramsPackRaiseReadback(t *testing.T) {
	for _, change := range []func(*testPackBackend){
		func(b *testPackBackend) { b.card.Live.Budget.Period = "2027-01" },
		func(b *testPackBackend) { b.card.Live.Budget.LimitNanoUsd = 19 },
		func(b *testPackBackend) { b.card.Reference.Fields.BudgetMonth = 20 },
		func(b *testPackBackend) { b.card.Reference.Enclave = sidecar.NewId().String() },
		func(b *testPackBackend) { b.card.Reference.Snapshot = strings.Repeat("b", 64) },
		func(b *testPackBackend) { b.card.Phase = "waking" },
		func(b *testPackBackend) { b.card.Live.RaiseOutcome = "approval_pending" },
		func(b *testPackBackend) { b.card.Live.RaiseOutcome = "unknown" },
		func(b *testPackBackend) {
			b.card.Live.Actions = []sidecar.ProgramImportAction{{Action: "raise", Review: sidecar.ProgramSha256{27}}}
		},
		func(b *testPackBackend) { b.networkName = "changed" },
	} {
		b, body := testPackRaise()
		p := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
		b.control = func() error {
			b.card.Live.Budget.LimitNanoUsd = 20
			b.card.Live.RaiseOutcome = "done"
			b.card.Live.Actions = nil
			change(b)
			return nil
		}
		if got, err := p.ControlPack(body); err == nil || got != "" || b.writes != 1 {
			t.Fatal("unverified raise returned", err)
		}
	}
	for _, reason := range []string{"denied", "expired", "wrong subject", "changed policy", "uncertain", "another member"} {
		b, body := testPackRaise()
		p := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
		refusal := errors.New(reason)
		b.control = func() error { return refusal }
		if got, err := p.ControlPack(body); !errors.Is(err, refusal) || got != "" || b.writes != 1 {
			t.Fatal("lost refusal", reason)
		}
	}
	b, body := testPackRaise()
	ctx, cancel := context.WithCancel(t.Context())
	p := newSidecarPrograms(&sidecarComputeArgs{ctx: ctx, remote: b})
	b.control = func() error {
		cancel()
		b.card.Live.Actions = nil
		b.card.Live.Budget.LimitNanoUsd = 20
		b.card.Live.RaiseOutcome = "done"
		return nil
	}
	defer cancel()
	if _, err := p.ControlPack(body); err == nil || b.writes != 1 {
		t.Fatal("response beyond enrollment")
	}
	if _, err := p.ControlPack(body); err == nil || b.writes != 1 || b.reads != 1 {
		t.Fatal("closed enrollment dispatched")
	}
}

// Existing Retry and pull requests still require the exact offered
// action. A pull consumes the review without changing the running phase.
func TestProgramsPackRetryAndPull(t *testing.T) {
	for _, action := range []string{"retry", "pull"} {
		b := &testPackBackend{card: testPackCard(), networkName: "paired"}
		offer := sidecar.ProgramImportAction{Action: action, Review: sidecar.ProgramSha256{44}}
		if action == "retry" {
			b.card.Phase = "failed"
		} else {
			if err := json.Unmarshal([]byte(`{"branch":"reviewed","pull":{"branch":"reviewed"}}`), &offer); err != nil {
				t.Fatal(err)
			}
		}
		b.card.Live.Actions = []sidecar.ProgramImportAction{offer}
		p := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
		body := `{"input":"sample","action":"` + action + `","review":"` + offer.Review.String() + `"}`
		b.control = func() error {
			b.card.Live.Actions = nil
			if action == "retry" {
				b.card.Phase = "waking"
			}
			return nil
		}
		if _, err := p.ControlPack(body); err != nil || b.writes != 1 || b.args[0].Action != action || b.args[0].AmountNanoUsd != 0 {
			t.Fatal(action, err)
		}
		if _, err := p.ControlPack(body); err == nil || b.writes != 1 {
			t.Fatal("stale control", action)
		}
	}
}

// A failed setup's page offers its Retry alone: the answer is the installed import, of the same review in an enclave.
func TestProgramsPackRetrySetup(t *testing.T) {
	review := sidecar.ProgramSha256{45}
	body := `{"input":"sample","action":"retry","review":"` + review.String() + `"}`
	failed := func() *sidecar.ProgramImportProgress {
		card := testPackCard()
		card.Reference.Enclave, card.Reference.Snapshot = "", ""
		card.Phase, card.MonthSpentNanoUsd = "failed", 0
		card.SetupLog = []sidecar.ProgramImportLogLine{{Phase: "setup", Text: "Ran the pack's setup."}}
		card.Live = &sidecar.ProgramImportLive{SetupStep: "setup", Log: "The approved setup did not finish.", Actions: []sidecar.ProgramImportAction{{Action: "retry", Review: review}}}
		return card
	}
	for name, sample := range map[string]struct {
		before func(*sidecar.ProgramImportProgress)
		after  func(*sidecar.ProgramImportProgress)
		writes int
	}{
		"installed":      {writes: 1},
		"another commit": {writes: 1, after: func(card *sidecar.ProgramImportProgress) { card.Reference.Fields.Commit = "other" }},
		"another budget": {writes: 1, after: func(card *sidecar.ProgramImportProgress) { card.Reference.Fields.BudgetMonth++ }},
		"still failed":   {writes: 1, after: func(card *sidecar.ProgramImportProgress) { *card = *failed() }},
		"a page with a month": {before: func(card *sidecar.ProgramImportProgress) {
			card.Live.Budget = &sidecar.ProgramImportBudget{Period: "2026-12", LimitNanoUsd: 17}
		}},
		"a page with an enclave": {before: func(card *sidecar.ProgramImportProgress) { card.Reference.Enclave = sidecar.NewId().String() }},
		"a page to talk to":      {before: func(card *sidecar.ProgramImportProgress) { card.Live.Talk = true }},
	} {
		b := &testPackBackend{card: failed(), networkName: "paired"}
		if sample.before != nil {
			sample.before(b.card)
		}
		b.control = func() error {
			b.card = testPackCard()
			if sample.after != nil {
				sample.after(b.card)
			}
			return nil
		}
		p := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
		_, err := p.ControlPack(body)
		if (err == nil) != (name == "installed") || b.writes != sample.writes {
			t.Errorf("%s: %d writes, %v", name, b.writes, err)
		}
	}
	// nothing else of a failed setup's page acts, and it is no import to talk to
	b := &testPackBackend{card: failed(), networkName: "paired"}
	p := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
	for _, action := range []string{"stop", "wake", "setup", "pull"} {
		if _, err := p.ControlPack(strings.Replace(body, "retry", action, 1)); err == nil || b.writes != 0 {
			t.Errorf("a failed setup took %s", action)
		}
	}
	if _, err := p.reviewedPack("sample", "paired"); err == nil {
		t.Error("a failed setup reads as an installation")
	}
}

// Set up again answers the same import at the same commit in another enclave, and nothing else.
func TestProgramsPackSetupAgain(t *testing.T) {
	review := sidecar.ProgramSha256{46}
	body := `{"input":"sample","action":"setup","review":"` + review.String() + `"}`
	for name, change := range map[string]func(*sidecar.ProgramImportReference){
		"set up":                 nil,
		"the same enclave":       func(reference *sidecar.ProgramImportReference) { reference.Fields.UpdateOf = "pin" },
		"another commit":         func(reference *sidecar.ProgramImportReference) { reference.Fields.Commit = "other" },
		"another model":          func(reference *sidecar.ProgramImportReference) { reference.Fields.Model = "other" },
		"of no commit before it": func(reference *sidecar.ProgramImportReference) { reference.Fields.UpdateOf = "" },
	} {
		b := &testPackBackend{card: testPackCard(), networkName: "paired"}
		b.card.Phase, b.card.Reference.Fields.Commit = "failed", "pin"
		b.card.Live.Actions = []sidecar.ProgramImportAction{{Action: "retry", Review: sidecar.ProgramSha256{47}}, {Action: "setup", Review: review}}
		b.control = func() error {
			b.card.Phase, b.card.Live.Actions = "ready", nil
			if name != "the same enclave" {
				b.card.Reference.Enclave, b.card.Reference.Snapshot = sidecar.NewId().String(), strings.Repeat("b", 64)
			}
			b.card.Reference.Fields.UpdateOf = "pin"
			if change != nil {
				change(b.card.Reference)
			}
			return nil
		}
		p := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
		if _, err := p.ControlPack(body); (err == nil) != (change == nil) || b.writes != 1 {
			t.Errorf("%s: %d writes, %v", name, b.writes, err)
		}
	}
}

// A Start the plan's running enclaves refuse answers the stopped import with another one to stop first.
func TestProgramsPackStopFirst(t *testing.T) {
	review := sidecar.ProgramSha256{48}
	body := `{"input":"sample","action":"wake","review":"` + review.String() + `"}`
	for name, sample := range map[string]struct {
		first *sidecar.ProgramImportStopFirst
		log   string
		ok    bool
	}{
		"another import":  {first: &sidecar.ProgramImportStopFirst{Input: "other", Review: sidecar.ProgramSha256{3}}, log: "the plan's enclaves all run", ok: true},
		"no reason":       {first: &sidecar.ProgramImportStopFirst{Input: "other", Review: sidecar.ProgramSha256{3}}},
		"no review":       {first: &sidecar.ProgramImportStopFirst{Input: "other"}, log: "the plan's enclaves all run"},
		"itself":          {first: &sidecar.ProgramImportStopFirst{Input: "sample", Review: sidecar.ProgramSha256{3}}, log: "the plan's enclaves all run"},
		"nothing to stop": {log: "the plan's enclaves all run"},
	} {
		b := &testPackBackend{card: testPackCard(), networkName: "paired"}
		b.card.Phase = "stopped"
		b.card.Live.Actions = []sidecar.ProgramImportAction{{Action: "wake", Review: review}}
		b.control = func() error {
			b.card.Live.Actions = []sidecar.ProgramImportAction{{Action: "wake", Review: sidecar.ProgramSha256{49}}}
			b.card.Live.StopFirst, b.card.Live.Log = sample.first, sample.log
			return nil
		}
		p := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: b})
		if _, err := p.ControlPack(body); (err == nil) != sample.ok || b.writes != 1 {
			t.Errorf("%s: %d writes, %v", name, b.writes, err)
		}
	}
}

// An enclave is one in both spellings of its id: a read that spells it the other way is no change, and no new one.
func TestProgramsPackEnclaveIsOneInEitherSpelling(t *testing.T) {
	const dashed, digits = "0a9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b", "0a9f1c223b4d4e5f8a6b7c8d9e0f1a2b"
	before := &sidecar.ProgramImportReference{Enclave: dashed, Name: "site", Task: "build", Snapshot: "one"}
	after := *before
	after.Enclave = digits
	if !sidecarPackSame(before, &after, false) || sidecarPackSame(before, &after, true) {
		t.Fatal("the two spellings of an enclave's id are two enclaves")
	}
	if before.Enclave != dashed || after.Enclave != digits {
		t.Fatal("the comparison changed what was read")
	}
	after.Enclave = "1b9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b"
	if sidecarPackSame(before, &after, false) {
		t.Fatal("another enclave was taken for this one")
	}
}
