//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

var testImportSha256 = strings.Repeat("f", 64)

// The core's sheet of a file with an agent that can run and one whose model is
// refused.
func testImportSheet(token string) map[string]any {
	return map[string]any{
		"review_id": token, "sha256": testImportSha256, "file_kind": "prompt", "name": "Weekly report", "description": "Writes it",
		"entry": "writer", "expires": testArchiveExpires(), "trusted": false,
		"agents": []any{
			map[string]any{"name": "writer", "role": "entry", "model": "claude", "model_refused": false, "file_profile": "enclave", "profile": "local",
				"tools": []string{"read"}, "profile_tools": false, "dropped_tools": []string{"deploy"},
				"file_budget": map[string]any{"day_nano_usd": 9, "month_nano_usd": 90, "run_nano_usd": 3},
				"budget":      map[string]any{"day_nano_usd": 5, "month_nano_usd": 50, "run_nano_usd": 3}, "budget_capped": true},
			map[string]any{"name": "checker", "role": "", "model": "gone", "model_refused": true, "check": "model_refused",
				"check_message": "This network does not allow gone.", "file_profile": "local", "profile": "local",
				"tools": []string{"read"}, "profile_tools": true, "dropped_tools": []string{}, "budget_capped": false},
		},
		"models":   []string{"claude", "open"},
		"schedule": map[string]any{"trigger": "daily 07:00", "runner": "studio", "off": true},
		"history":  map[string]any{"in_file": true, "byte_count": 512, "imported": false, "untrusted": true},
	}
}

// A file a test imports. Safe for concurrent use.
type testImportSource struct {
	stateLock sync.Mutex
	left      bool
	change    func(sheet map[string]any)
	reviewErr error
	actErr    error
	result    string

	reviewCount int
	acted       []string
	closes      int
}

func (self *testImportSource) close() {
	self.set(func(source *testImportSource) { source.closes += 1 })
}

func (self *testImportSource) set(set func(source *testImportSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testImportSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testImportSource) review(ctx context.Context, path string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reviewCount += 1
	if self.reviewErr != nil {
		return nil, self.reviewErr
	}
	sheet := testImportSheet(fmt.Sprintf("review-%d", self.reviewCount))
	if self.change != nil {
		self.change(sheet)
	}
	return json.Marshal(sheet)
}

func (self *testImportSource) act(ctx context.Context, token string, choices []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.acted = append(self.acted, token+" "+string(choices))
	if self.actErr != nil {
		return nil, self.actErr
	}
	return []byte(self.result), nil
}

func (self *testImportSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return nil
}

type testImportApp struct {
	*sidecarTestApp[SidecarProgramImportSnapshot]
	vc *SidecarProgramImportViewController
}

func newTestImportApp(t *testing.T, ownerCtx context.Context, source *testImportSource) *testImportApp {
	t.Helper()
	if source.result == "" {
		source.result = fmt.Sprintf(`{"program_id":%q,"kind":"imported","name":"Weekly report","source":%q,"trusted":false}`, testArchiveDerived, testImportSha256)
	}
	vc := newSidecarProgramImportViewController(ownerCtx, source, "/work/report.agentx", defaultSidecarViewSettings(), defaultSidecarReviewSettings())
	self := &testImportApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarProgramImportSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarProgramImportSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarProgramImportSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testImportApp) ProgramImportChanged() {
	self.changed()
}

func (self *testImportApp) settle() *SidecarProgramImportSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

// A program is added once, untrusted, and only when each agent whose model is
// refused here has another.
func TestImportNeedsAModelForEachAgentWhoseModelIsRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testImportSource{}
		app := newTestImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		file := snapshot.Import
		connect.AssertEqual(t, "checker", file.Agents.Get(0).Name)
		connect.AssertEqual(t, SidecarImportModelRefused, file.Agents.Get(0).Check)
		writer := file.Agents.Get(1)
		connect.AssertEqual(t, []string{"deploy"}, writer.DroppedTools.getAll())
		connect.AssertEqual(t, []int64{9, 5}, []int64{writer.FileBudget.DayNanoUsd, writer.Budget.DayNanoUsd})
		connect.AssertEqual(t, []bool{true, true, true}, []bool{writer.BudgetLowered, file.HasSchedule, file.HasHistory})
		connect.AssertEqual(t, false, snapshot.Review.CanAct)

		version := snapshot.Review.Version
		app.vc.Add(version)
		app.vc.SetModel(version, "checker", "gone")
		app.vc.SetModel(version, "writer", "open")
		app.vc.SetModel(version+1, "checker", "open")
		connect.AssertEqual(t, false, app.settle().Review.CanAct)
		connect.AssertEqual(t, 0, len(source.acted))

		app.vc.SetModel(version, "checker", "open")
		app.vc.SetModel(version, "checker", "")
		connect.AssertEqual(t, false, app.settle().Review.CanAct)
		app.vc.SetModel(version, "checker", "open")
		connect.AssertEqual(t, true, app.settle().Review.CanAct)
		app.vc.Add(version)
		app.vc.Add(version)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewStageDone, snapshot.Review.Stage)
		connect.AssertEqual(t, testArchiveDerived, snapshot.ProgramId)
		connect.AssertEqual(t, []string{`review-1 {"models":{"checker":"open"}}`}, source.acted)
	})
}

// What arrives has no trust, no history and no schedule that runs, or it is not
// shown at all (ProgramActionsTest).
func TestImportNeverTakesHistoryOrTrustOrAnActiveSchedule(t *testing.T) {
	agent := func(sheet map[string]any) map[string]any { return sheet["agents"].([]any)[0].(map[string]any) }
	for name, change := range map[string]func(sheet map[string]any){
		"trusted":               func(sheet map[string]any) { sheet["trusted"] = true },
		"trust not said":        func(sheet map[string]any) { delete(sheet, "trusted") },
		"history taken in":      func(sheet map[string]any) { sheet["history"].(map[string]any)["imported"] = true },
		"history not said":      func(sheet map[string]any) { delete(sheet, "history") },
		"history to be trusted": func(sheet map[string]any) { sheet["history"].(map[string]any)["untrusted"] = false },
		"a schedule that runs":  func(sheet map[string]any) { sheet["schedule"].(map[string]any)["off"] = false },
		"no digest":             func(sheet map[string]any) { sheet["sha256"] = "F" + testImportSha256[1:] },
		"no agents":             func(sheet map[string]any) { sheet["agents"] = []any{} },
		"an agent twice":        func(sheet map[string]any) { sheet["agents"] = []any{agent(sheet), agent(sheet)} },
		"a check not said":      func(sheet map[string]any) { delete(agent(sheet), "model_refused") },
		"no model to choose":    func(sheet map[string]any) { sheet["models"] = []string{} },
		"a budget not read":     func(sheet map[string]any) { agent(sheet)["budget"] = map[string]any{"day_nano_usd": -1} },
		"one that is over":      func(sheet map[string]any) { sheet["expires"] = "1999-01-01T00:00:00Z" },
	} {
		sheet := testImportSheet("review")
		change(sheet)
		encoded, err := json.Marshal(sheet)
		if err != nil {
			t.Fatal(err)
		}
		if _, packSha256, err := newSidecarProgramImport(encoded, time.Now()); err == nil || packSha256 != "" {
			t.Errorf("%s was taken", name)
		}
	}
}

// A skill or a pack is given to its own review, and nothing here can add it.
func TestImportGivesASkillOrPackToItsOwnReview(t *testing.T) {
	pack := map[string]any{
		"file_kind": "import", "name": "tidy", "sha256": testImportSha256, "review_id": "", "trusted": false,
		"reference": map[string]any{"name": "tidy"}, "offer": map[string]any{}, "items": []any{},
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testImportSource{change: func(sheet map[string]any) {
			for name := range sheet {
				delete(sheet, name)
			}
			for name, value := range pack {
				sheet[name] = value
			}
		}}
		app := newTestImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, testImportSha256, snapshot.PackSha256)
		connect.AssertEqual(t, "", snapshot.Review.Problem)
		connect.AssertEqual(t, []bool{false, false}, []bool{snapshot.Review.CanReview, snapshot.Review.CanAct})
		app.vc.Review()
		app.vc.Add(snapshot.Review.Version)
		app.settle()
		connect.AssertEqual(t, 1, source.reviewCount)
		connect.AssertEqual(t, 0, len(source.acted))
	})
	// one that says it can be added as a program is neither
	for name, value := range map[string]any{"review_id": "review", "trusted": true, "sha256": "f", "file_kind": "prompt"} {
		changed := map[string]any{}
		for field, value := range pack {
			changed[field] = value
		}
		changed[name] = value
		encoded, err := json.Marshal(changed)
		if err != nil {
			t.Fatal(err)
		}
		if held, packSha256, err := newSidecarProgramImport(encoded, time.Now()); held != nil || packSha256 != "" || err == nil {
			t.Errorf("a pack with %s %v was taken", name, value)
		}
	}
}

// A file that could not be read is read again when the person asks, and an add
// whose answer was lost is not sent again: the review was used.
func TestImportFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testImportSource{reviewErr: &sidecarReadError{offline: true}, actErr: errors.New("the connection was lost")}
		app := newTestImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, SidecarReviewProblemOffline, app.settle().Review.Problem)
		time.Sleep(time.Hour)
		connect.AssertEqual(t, 1, source.reviewCount)
		source.set(func(source *testImportSource) { source.reviewErr = nil })
		app.vc.Review()
		version := app.settle().Review.Version
		app.vc.SetModel(version, "checker", "open")
		app.vc.Add(version)
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReviewProblemActFailed, snapshot.Review.Problem)
		app.vc.Add(version)
		time.Sleep(time.Hour)
		connect.AssertEqual(t, 1, len(source.acted))
		// a second reading asks for the choices again
		app.vc.Review()
		snapshot = app.settle()
		connect.AssertEqual(t, "", snapshot.Import.Agents.Get(0).ChosenModel)
	})
}

// An answer that is not of this file, or that came trusted, is not a success.
func TestImportChecksWhatWasAdded(t *testing.T) {
	good := fmt.Sprintf(`{"program_id":%q,"kind":"imported","source":%q,"trusted":false}`, testArchiveDerived, testImportSha256)
	for _, change := range [][2]string{
		{`"trusted":false`, `"trusted":true`}, {`,"trusted":false`, ``}, {`"imported"`, `"prompt"`},
		{testImportSha256, strings.Repeat("e", 64)}, {testArchiveDerived, "x"},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testImportSource{result: strings.Replace(good, change[0], change[1], 1)}
			app := newTestImportApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			version := app.settle().Review.Version
			app.vc.SetModel(version, "checker", "open")
			app.vc.Add(version)
			snapshot := app.settle()
			if snapshot.ProgramId != "" || snapshot.Review.Problem != SidecarReviewProblemActFailed {
				t.Errorf("%q: %+v", change[1], snapshot.Review)
			}
		})
	}
}

// A file of 500 agents is one read, and a choice for one of them stays small
// work.
func TestImportCostsLittle(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testImportSource{change: func(sheet map[string]any) {
			refused := sheet["agents"].([]any)[1].(map[string]any)
			agents := []any{}
			for i := range 500 {
				agent := map[string]any{}
				for name, value := range refused {
					agent[name] = value
				}
				agent["name"] = fmt.Sprintf("agent-%03d", i)
				agents = append(agents, agent)
			}
			sheet["agents"] = agents
		}}
		app := newTestImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		version := app.settle().Review.Version
		held := app.vc.GetSnapshot().Import.Agents.getAll()
		before := app.calls()
		app.vc.SetModel(version, "agent-007", "open")
		snapshot := app.settle()
		if calls := app.calls() - before; 2 < calls {
			t.Fatalf("%d calls for one choice", calls)
		}
		same := 0
		for i, agent := range snapshot.Import.Agents.getAll() {
			if held[i] == agent {
				same += 1
			}
		}
		connect.AssertEqual(t, 499, same)
		connect.AssertEqual(t, 1, source.reviewCount)
		connect.AssertEqual(t, true, slices.IsSortedFunc(held, func(a *SidecarProgramImportAgent, b *SidecarProgramImportAgent) int {
			return strings.Compare(a.Name, b.Name)
		}))
	})
}

// A hidden view keeps the file it opened, and one that closed lets it go.
func TestImportLetsItsFileGoWhenItCloses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testImportSource{}
		app := newTestImportApp(t, ownerCtx, source)
		app.vc.Start()
		app.settle()
		app.vc.Stop()
		app.settle()
		connect.AssertEqual(t, 0, source.closes)
		app.vc.Close()
		testReviewSettle()
		connect.AssertEqual(t, 1, source.closes)
	})
}
