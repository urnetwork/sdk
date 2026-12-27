//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

// The tuning's page with an app that follows it, and keeps the rows as an app's
// list does.
type sidecarTestTuningList struct {
	*SidecarTuningViewController
	t      *testing.T
	member *sidecarTestMember
	source *sidecarTestTuning
	app    *sidecarTestApp[SidecarTuningSnapshot]
	rows   []*SidecarTuningRow
}

func newSidecarTestTuningList(t *testing.T, ownerCtx context.Context, source *sidecarTestTuning, pageRowCount int) *sidecarTestTuningList {
	settings := defaultSidecarTuningSettings()
	settings.PageRowCount = pageRowCount
	member := &sidecarTestMember{}
	self := &sidecarTestTuningList{SidecarTuningViewController: newSidecarTuningViewController(ownerCtx, member, source, settings), t: t, member: member, source: source}
	since := func(heldVersion int64) *SidecarTuningSnapshot {
		snapshot := self.GetSnapshotSince(heldVersion)
		if snapshot.List.Reset {
			self.rows = nil
		}
		at := 0
		for _, edit := range snapshot.List.Edits.getAll() {
			self.rows = slices.Replace(self.rows, edit.Start, edit.Start+edit.Removed, snapshot.Rows.getAll()[at:at+edit.Added]...)
			at += edit.Added
		}
		return snapshot
	}
	self.app = &sidecarTestApp[SidecarTuningSnapshot]{t: t, since: since, versionOf: func(snapshot *SidecarTuningSnapshot) int64 { return snapshot.Version }}
	self.AddListener(self)
	return self
}

func (self *sidecarTestTuningList) TuningViewChanged() {
	self.app.changed()
}

func (self *sidecarTestTuningList) settle() *SidecarTuningSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	last, _ := self.app.lastSnapshot()
	return last
}

func (self *sidecarTestTuningList) told(tunings ...*tuning.View) *SidecarTuningSnapshot {
	self.t.Helper()
	self.source.tell(tunings...)
	return self.settle()
}

// The groups with their counts, and the rows with their states, as the app has
// them now.
func (self *sidecarTestTuningList) checkShown(groups string, rows ...string) {
	self.t.Helper()
	snapshot := self.settle()
	shown := []string{}
	for _, group := range snapshot.Groups.getAll() {
		shown = append(shown, fmt.Sprintf("%s %d", group.Key, group.Count))
	}
	if got := strings.Join(shown, ", "); got != groups {
		self.t.Fatalf("the groups are %q, want %q", got, groups)
	}
	got := []string{}
	for _, row := range self.rows {
		got = append(got, row.Key+" "+row.State)
	}
	if !slices.Equal(got, rows) {
		self.t.Fatalf("the rows are %q, want %q", got, rows)
	}
}

func sidecarTestTunedRow(model string, day string, stale sidecar.HarnessTunedStale) *sidecar.HarnessTunedView {
	return &sidecar.HarnessTunedView{Model: model, HarnessTunedRow: &sidecar.HarnessTunedRow{TuningId: sidecarTestTuningId.String(), MeasuredOn: day}, Stale: stale}
}

func sidecarTestTuningModels() []*tuning.ModelView {
	return []*tuning.ModelView{
		{Model: "engy-glm-5.2", Provider: "engy", Pays: SidecarTuningPaysBalance},
		{Model: "workkey-llama", Provider: "workkey", Pays: SidecarTuningPaysKey},
		{Model: "workkey-unpriced", Provider: "workkey", Pays: SidecarTuningPaysKey, WhyId: tuning.WhyPrice, Why: "its price isn't known"},
		{Model: "chatgpt-codex-6", Provider: "chatgpt", Pays: SidecarTuningPaysPlan, Plan: "ChatGPT Pro", Tuned: sidecarTestTunedRow("chatgpt-codex-6", "2026-12-20", "")},
		{Model: "grok-5", Provider: "grok", Pays: SidecarTuningPaysPlan, Plan: "SuperGrok"},
		{Model: "gemini-4", Provider: "google", Pays: SidecarTuningPaysPlan, WhyId: tuning.WhyProgram, Why: "it runs in its own program"},
		{Model: "local-small", Provider: "local", Pays: SidecarTuningPaysComputer},
	}
}

// What costs nothing more comes before what does, and what can't be tuned comes
// last with its reason. A key's model without a price stays with its key, where
// the person can enter one.
func TestSidecarTuningListGroupsByWhatPays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.listed = sidecarTestTuningModels()
		page := newSidecarTestTuningList(t, ownerCtx, source, 100)
		if snapshot := page.GetSnapshot(); snapshot.Read.State != SidecarReadLoading || !snapshot.RunsHere {
			t.Fatalf("%+v", snapshot)
		}
		page.Start()
		page.checkShown("plan:ChatGPT Pro 1, plan:SuperGrok 1, key 2, balance 1, computer 1, cannot 1",
			"chatgpt-codex-6 ready", "grok-5 ready", "workkey-llama ready", "workkey-unpriced cannot", "engy-glm-5.2 ready", "local-small ready", "gemini-4 cannot")
		if row := page.rows[0]; row.InUseDay != "2026-12-20" || row.StaleId != SidecarTuningStaleNone || row.PlanName != "ChatGPT Pro" || row.ProviderName != "ChatGPT" || row.WhyNotId != SidecarTuningCanBeTuned {
			t.Fatalf("%+v", row)
		}
		if row := page.rows[3]; row.GroupId != SidecarTuningGroupKey || row.WhyNotId != SidecarTuningWhyNotPrice {
			t.Fatalf("%+v", row)
		}
		if row := page.rows[6]; row.WhyNotId != SidecarTuningWhyNotProgram || row.WhyNot == "" {
			t.Fatalf("%+v", row)
		}
		page.Close()
	})
}

// A tuning that runs or waits stands first with how far it is. Its end puts the
// model back beside the others, and reads whether its settings are in use.
func TestSidecarTuningListFollowsTheTunings(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.listed = sidecarTestTuningModels()[:2]
		page := newSidecarTestTuningList(t, ownerCtx, source, 100)
		page.Start()
		page.settle()
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateRunning, nil))
		page.checkShown("active 1, key 1", "engy-glm-5.2 running", "workkey-llama ready")
		if row := page.rows[0]; row.Runs != 120 || row.LikelyAll != 240 || row.PauseId != "" {
			t.Fatalf("%+v", row)
		}
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StatePaused, func(view *tuning.View) {
			view.Pause, view.UntilMs = tuning.PausePlanLimit, 1_800_000_000_000
		}))
		if row := page.rows[0]; row.State != SidecarTuningPaused || row.PauseId != SidecarTuningPausePlanLimit || row.UntilMillis != 1_800_000_000_000 {
			t.Fatalf("%+v", row)
		}
		reads := source.modelsCount
		source.set(func(source *sidecarTestTuning) {
			source.listed = sidecarTestTuningModels()[:2]
			source.listed[0].Tuned = sidecarTestTunedRow("engy-glm-5.2", "2026-12-24", "")
		})
		// the newest tuning of a model counts
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateDone, sidecarTestTuningBetter),
			sidecarTestTuningView(sidecarTestOtherTuningId, tuning.StatePaused, nil))
		page.checkShown("key 1, balance 1", "workkey-llama ready", "engy-glm-5.2 better")
		if source.modelsCount != reads+1 || page.rows[1].InUseDay != "2026-12-24" || page.rows[1].Runs != 0 {
			t.Fatalf("%d reads, %+v", source.modelsCount-reads, page.rows[1])
		}
		page.Close()
	})
}

// A model that left the list keeps its row for as long as its tuning is here.
func TestSidecarTuningListKeepsAGoneModel(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.listed = sidecarTestTuningModels()[1:2]
		page := newSidecarTestTuningList(t, ownerCtx, source, 100)
		page.Start()
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateDone, sidecarTestTuningBetter))
		page.checkShown("key 1, cannot 1", "workkey-llama ready", "engy-glm-5.2 better")
		if row := page.rows[1]; row.WhyNotId != SidecarTuningWhyNotGone {
			t.Fatalf("%+v", row)
		}
		page.told()
		page.checkShown("key 1", "workkey-llama ready")
		page.Close()
	})
	// its page has the result to send, and none to use or to start
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.view = nil
		page := newSidecarTestTuningPage(t, ownerCtx, source)
		page.Start()
		if snapshot := page.settle(); snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("%+v", snapshot)
		}
		snapshot := page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateDone, sidecarTestTuningBetter))
		if snapshot.Read.State != SidecarReadContent || snapshot.State != SidecarTuningBetter || snapshot.WhyNotId != SidecarTuningWhyNotGone || snapshot.CanOpenStart ||
			snapshot.Result.CanUse || !snapshot.Result.CanSend || snapshot.Pays != SidecarTuningPaysBalance {
			t.Fatalf("%+v, %+v", snapshot, snapshot.Result)
		}
		if snapshot := page.told(); snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("%+v", snapshot.Read)
		}
		page.Close()
	})
}

// Where no tuning runs, the page lists the settings in use and nothing else.
func TestSidecarTuningListElsewhere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.elsewhere, source.listed = true, sidecarTestTuningModels()
		page := newSidecarTestTuningList(t, ownerCtx, source, 100)
		page.Start()
		page.checkShown("yours 1", "chatgpt-codex-6 elsewhere")
		source.set(func(source *sidecarTestTuning) { source.listed = source.listed[:2] })
		page.Refresh()
		if snapshot := page.settle(); snapshot.Read.State != SidecarReadEmpty || snapshot.RunsHere {
			t.Fatalf("%+v", snapshot)
		}
		page.Close()
	})
}

// A search holds over what comes later, and every word counts, the plan's too.
func TestSidecarTuningListSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.listed = sidecarTestTuningModels()
		page := newSidecarTestTuningList(t, ownerCtx, source, 2)
		page.Start()
		page.checkShown("plan:ChatGPT Pro 1, plan:SuperGrok 1, key 2, balance 1, computer 1, cannot 1", "chatgpt-codex-6 ready", "grok-5 ready")
		if snapshot := page.settle(); !snapshot.List.HasOlder || snapshot.List.TotalCount != 7 {
			t.Fatalf("%+v", snapshot.List)
		}
		page.LoadOlder()
		page.checkShown("plan:ChatGPT Pro 1, plan:SuperGrok 1, key 2, balance 1, computer 1, cannot 1", "chatgpt-codex-6 ready", "grok-5 ready", "workkey-llama ready", "workkey-unpriced cannot")
		page.SetQuery("Chatgpt  PRO")
		page.checkShown("plan:ChatGPT Pro 1", "chatgpt-codex-6 ready")
		page.SetQuery("glm")
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateRunning, nil))
		page.checkShown("active 1", "engy-glm-5.2 running")
		page.SetQuery("nothing has this name")
		page.checkShown("")
		if snapshot := page.settle(); !snapshot.NoMatch || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("%+v", snapshot)
		}
		page.SetQuery("")
		page.checkShown("active 1, plan:ChatGPT Pro 1, plan:SuperGrok 1, key 2, computer 1, cannot 1", "engy-glm-5.2 running", "chatgpt-codex-6 ready")
		page.Close()
	})
}

// A failed refresh takes nothing away, an old ur is said by its id, and a member
// who left holds nothing.
func TestSidecarTuningListFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.listed = sidecarTestTuningModels()[:1]
		page := newSidecarTestTuningList(t, ownerCtx, source, 100)
		page.Start()
		page.settle()
		source.set(func(source *sidecarTestTuning) { source.modelErr = errors.New("no answer") })
		page.Refresh()
		page.checkShown("balance 1", "engy-glm-5.2 ready")
		if snapshot := page.settle(); snapshot.Read.Stale != SidecarStaleRefreshFailed || !snapshot.Read.CanRetry {
			t.Fatalf("%+v", snapshot.Read)
		}
		source.set(func(source *sidecarTestTuning) {
			source.modelErr = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarTuningOldUr}
		})
		page.Refresh()
		page.checkShown("")
		if snapshot := page.settle(); snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != SidecarTuningOldUr {
			t.Fatalf("%+v", snapshot.Read)
		}
		page.member.gone.Store(true)
		page.Refresh()
		if snapshot := page.settle(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.List.Count != 0 {
			t.Fatalf("%+v", snapshot)
		}
		page.Close()
	})
}
