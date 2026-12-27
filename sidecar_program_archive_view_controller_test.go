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

const (
	testArchiveDerived = "00000000-0000-4000-8000-000000000102"
	testArchiveLink    = "https://programs-harbor.example.com/s1"
)

func testArchiveExpires() string {
	return time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339Nano)
}

// The core's sheet for options, with one picture in the history.
func testArchiveContents(programId string, options sidecarJsonObject, isShare bool, token string) map[string]any {
	review := map[string]any{
		"review_id": token, "program_id": programId, "kind": "prompt", "name": "Weekly report", "expires": testArchiveExpires(),
		"agents":  []any{map[string]any{"name": "writer", "model": "claude"}},
		"history": options.flag("history"), "agentx_byte_count": 48213,
		"removed": []any{map[string]any{"rule": "credential", "count": 3}}, "removed_count": 3,
	}
	if options.flag("history") {
		review["counts"] = []any{map[string]any{"category": "sessions", "count": 4}}
		review["binary"] = []any{map[string]any{
			"id": "picture", "type": "image/png", "size": 120, "included": slices.Contains(options.shownLines("binary"), "picture"),
		}}
	}
	if isShare {
		review["description"] = "Writes the report"
		review["share_id"] = "s1"
		review["link"] = testArchiveLink
		audience, _ := options.text("audience")
		review["audience"] = audience
		review["audiences"] = []string{"team", "anyone"}
		review["stranger_lines"] = []string{}
		review["lines"] = []string{"Share Weekly report with " + audience}
		if audience == "anyone" {
			review["stranger_lines"] = []string{"They read the instructions"}
		}
		review["serving"] = []any{map[string]any{"sidecar_id": testProgramId(30), "enclave": false}}
		review["warning"] = "none_always_on"
	}
	return review
}

func testArchiveProposal(token string, instructions string, accepted bool) map[string]any {
	return map[string]any{
		"proposal": token, "program_id": testArchiveDerived, "parent_id": testProgramId(1), "model": "editor", "goal": "Report",
		"name": "Report", "description": "", "entry": "writer", "expires": testArchiveExpires(),
		"agents": []any{map[string]any{"name": "writer", "model": "claude", "role": "entry", "profile": "write", "instructions": instructions}},
		"edges":  []any{},
		"diff": []any{
			map[string]any{"agent": "writer", "before": "Collect.\nWrite.", "after": instructions},
			map[string]any{"agent": "checker", "before": "Check.", "after": ""},
		},
		"citations": []any{map[string]any{"id": "cited", "agent": "writer", "untrusted": true}},
		"untrusted": true, "accepted": accepted, "discarded": false,
	}
}

// A program a test exports or shares. Safe for concurrent use.
type testArchiveSource struct {
	stateLock sync.Mutex
	left      bool
	isShare   bool
	// the editor's provider waits for its disclosure
	asks bool
	// the program was imported from another tool
	imported bool
	// change what the core answers, by the call
	change map[string]func(answer map[string]any)
	errs   map[string]error
	// what each act answers, the last one again and again
	acts []string

	calls []string
	// times it was closed
	closes int
	asked  []sidecarJsonObject
}

func newTestArchiveSource(isShare bool) *testArchiveSource {
	source := &testArchiveSource{isShare: isShare, change: map[string]func(answer map[string]any){}, errs: map[string]error{}}
	if isShare {
		source.acts = []string{fmt.Sprintf(`{"state":"shared","share_id":"s1","link":%q,"entry_id":%q}`, testArchiveLink, testProgramId(9))}
	}
	return source
}

func (self *testArchiveSource) set(set func(source *testArchiveSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testArchiveSource) close() {
	self.set(func(source *testArchiveSource) { source.closes += 1 })
}

func (self *testArchiveSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testArchiveSource) callsOf(name string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	count := 0
	for _, call := range self.calls {
		if call == name || strings.HasPrefix(call, name+" ") {
			count += 1
		}
	}
	return count
}

func (self *testArchiveSource) answer(name string, call string, options []byte, answer func(options sidecarJsonObject, token string) map[string]any) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, call)
	object := newSidecarJsonObject(options)
	self.asked = append(self.asked, object)
	if err := self.errs[name]; err != nil {
		return nil, err
	}
	view := answer(object, fmt.Sprintf("%s-%d", name, len(self.calls)))
	if change := self.change[name]; change != nil {
		change(view)
	}
	return json.Marshal(view)
}

func (self *testArchiveSource) reviewEditor(ctx context.Context, options []byte) ([]byte, error) {
	return self.answer("editor", "editor", options, func(options sidecarJsonObject, token string) map[string]any {
		return map[string]any{
			"review_id": token, "program_id": testProgramId(1), "goal": "Report", "allow_history": options.flag("allow_history"), "model": "editor",
			"disclosure_id": testReviewDisclosure, "disclosure_version": 3, "acknowledgment_required": self.asks, "expires": testArchiveExpires(),
		}
	})
}

func (self *testArchiveSource) propose(ctx context.Context, options []byte) ([]byte, error) {
	return self.answer("propose", "propose", options, func(options sidecarJsonObject, token string) map[string]any {
		return testArchiveProposal(token, "Write.", false)
	})
}

func (self *testArchiveSource) decide(ctx context.Context, token string, decision string, instructions map[string]string, plans map[string]string) ([]byte, error) {
	return self.answer("decide", fmt.Sprintf("decide %s %s %v %v", decision, token, instructions, plans), []byte("{}"), func(options sidecarJsonObject, token string) map[string]any {
		switch decision {
		case "discard":
			return map[string]any{"parent_id": testProgramId(1), "discarded": true, "accepted": false}
		case "edit":
			return testArchiveProposal(token, instructions["writer"], false)
		}
		return testArchiveProposal(token, "Write.", true)
	})
}

func (self *testArchiveSource) acknowledge(ctx context.Context, disclosureId string, version int64) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, fmt.Sprintf("acknowledge %s %d", disclosureId, version))
	return self.errs["acknowledge"]
}

func (self *testArchiveSource) review(ctx context.Context, programId string, options []byte) ([]byte, error) {
	return self.answer("review", "review "+programId, options, func(options sidecarJsonObject, token string) map[string]any {
		return testArchiveContents(programId, options, self.isShare, token)
	})
}

func (self *testArchiveSource) act(ctx context.Context, token string, path string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "act "+token+" "+path)
	if err := self.errs["act"]; err != nil {
		return nil, err
	}
	if 0 < len(self.acts) {
		answer := self.acts[0]
		if 1 < len(self.acts) {
			self.acts = self.acts[1:]
		}
		return []byte(answer), nil
	}
	programId := testProgramId(1)
	if self.isDerivedWithLock() {
		programId = testArchiveDerived
	}
	return []byte(fmt.Sprintf(`{"program_id":%q,"path":%q,"byte_count":48213}`, programId, path)), nil
}

func (self *testArchiveSource) isDerivedWithLock() bool {
	return slices.Contains(self.calls, "review "+testArchiveDerived)
}

func (self *testArchiveSource) isImport(ctx context.Context, programId string) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.imported, self.errs["kind"]
}

func (self *testArchiveSource) deviceNames(ctx context.Context) map[string]string {
	return map[string]string{testProgramId(30): "studio"}
}

func (self *testArchiveSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return []*SidecarDisclosureText{testReviewText(3)}
}

type testArchiveApp struct {
	*sidecarTestApp[SidecarProgramArchiveSnapshot]
	vc     *SidecarProgramArchiveViewController
	source *testArchiveSource
}

func newTestArchiveApp(t *testing.T, ownerCtx context.Context, source *testArchiveSource) *testArchiveApp {
	t.Helper()
	act := SidecarProgramExport
	if source.isShare {
		act = SidecarProgramShare
	}
	vc := newSidecarProgramArchiveViewController(ownerCtx, source, act, testProgramId(1), defaultSidecarViewSettings(), defaultSidecarReviewSettings())
	self := &testArchiveApp{vc: vc, source: source}
	self.sidecarTestApp = &sidecarTestApp[SidecarProgramArchiveSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarProgramArchiveSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarProgramArchiveSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testArchiveApp) ProgramArchiveChanged() {
	self.changed()
}

func (self *testArchiveApp) settle() *SidecarProgramArchiveSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

// Asks for a smaller program for a goal, and gives the proposal.
func (self *testArchiveApp) propose(allowHistory bool) *SidecarProgramArchiveSnapshot {
	self.t.Helper()
	self.vc.SetForGoal(true)
	self.vc.SetGoal("Report")
	self.vc.SetAllowHistory(allowHistory)
	self.vc.ReviewEditor()
	snapshot := self.settle()
	if snapshot.EditorTerms == nil {
		self.t.Fatalf("the editor has no review: %+v", snapshot.Editor)
	}
	for _, ask := range snapshot.Editor.Asks.getAll() {
		self.vc.AcceptEditor(snapshot.Editor.Version, ask.Key, true)
	}
	self.vc.Propose(snapshot.Editor.Version)
	return self.settle()
}

// The sheet opens on what would leave, with no history, and writes it once.
func TestArchiveOpensOnTheWholeProgramAndWritesItOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(false)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReviewStageReview, snapshot.Review.Stage)
		contents := snapshot.Contents
		connect.AssertEqual(t, []bool{false, false}, []bool{contents.History, snapshot.History})
		connect.AssertEqual(t, []int64{3, 48213}, []int64{contents.RemovedCount, contents.ByteCount})
		connect.AssertEqual(t, "credential", contents.Removed.Get(0).Id)

		app.vc.Share(snapshot.Review.Version)
		app.vc.Export(snapshot.Review.Version, "")
		app.vc.Export(snapshot.Review.Version, "/work/report.agentx")
		app.vc.Export(snapshot.Review.Version, "/work/other.agentx")
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewStageDone, snapshot.Review.Stage)
		connect.AssertEqual(t, int64(48213), snapshot.WrittenByteCount)
		connect.AssertEqual(t, 1, source.callsOf("act"))
		if last := source.calls[len(source.calls)-1]; !strings.HasSuffix(last, " /work/report.agentx") {
			t.Fatal(last)
		}
	})
}

// History, and each file no scan can read, leave only as they are chosen, and
// each choice is another review.
func TestArchiveHistoryAndFilesAreChosenOneByOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(false)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		first := app.settle().Review.Version
		app.vc.SetBinary(first, "picture", true)
		app.vc.SetHistory(true)
		app.vc.Export(first, "/work/report.agentx")
		snapshot := app.settle()
		connect.AssertEqual(t, 0, source.callsOf("act"))
		connect.AssertEqual(t, 2, source.callsOf("review"))
		connect.AssertEqual(t, true, snapshot.Contents.History)
		connect.AssertEqual(t, false, snapshot.Contents.Binary.Get(0).Included)

		app.vc.SetBinary(snapshot.Review.Version, "unknown", true)
		app.vc.SetBinary(snapshot.Review.Version, "picture", true)
		snapshot = app.settle()
		connect.AssertEqual(t, 3, source.callsOf("review"))
		connect.AssertEqual(t, true, snapshot.Contents.Binary.Get(0).Included)
		app.vc.SetHistory(false)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Contents.History)
		connect.AssertEqual(t, 0, snapshot.Contents.Binary.Len())
	})
}

func TestArchiveRefusesASheetThatIsNotWhatWasChosen(t *testing.T) {
	for name, change := range map[string]func(review map[string]any){
		"another program":       func(review map[string]any) { review["program_id"] = testProgramId(2) },
		"history not asked for": func(review map[string]any) { review["history"] = true; review["counts"] = []any{} },
		"history not said":      func(review map[string]any) { delete(review, "history") },
		"a file not chosen": func(review map[string]any) {
			review["binary"] = []any{map[string]any{"id": "x", "size": 1, "included": true}}
		},
		"a file that may be there":  func(review map[string]any) { review["binary"] = []any{map[string]any{"id": "x", "size": 1}} },
		"no count of what was cut":  func(review map[string]any) { delete(review, "removed_count") },
		"no agents":                 func(review map[string]any) { review["agents"] = []any{} },
		"no handle":                 func(review map[string]any) { review["review_id"] = "" },
		"one that is over":          func(review map[string]any) { review["expires"] = "1999-01-01T00:00:00Z" },
		"counts that are not whole": func(review map[string]any) { review["removed"] = []any{map[string]any{"rule": "credential"}} },
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestArchiveSource(false)
				source.change["review"] = change
				app := newTestArchiveApp(t, ownerCtx, source)
				defer app.vc.Close()
				app.vc.Start()
				snapshot := app.settle()
				connect.AssertEqual(t, SidecarReviewProblemRefused, snapshot.Review.Problem)
				if snapshot.Contents != nil {
					t.Fatal("it was shown")
				}
				source.set(func(source *testArchiveSource) { source.change["review"] = nil })
				app.vc.Refresh()
				connect.AssertEqual(t, SidecarReviewStageReview, app.settle().Review.Stage)
			})
		})
	}
}

// A model's proposal is asked for once, edited and accepted by its own handle
// each time, and only what was accepted can leave.
func TestArchiveASmallerProgramIsProposedEditedAcceptedAndThenReviewed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(false)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		snapshot := app.propose(true)
		connect.AssertEqual(t, 1, source.callsOf("propose"))
		proposal := snapshot.Proposal
		connect.AssertEqual(t, []bool{true, true, false}, []bool{proposal.Untrusted, proposal.CanAccept, proposal.Accepted})
		connect.AssertEqual(t, 2, proposal.Agents.Len())
		connect.AssertEqual(t, true, proposal.Agents.Get(1).LeftOut)
		connect.AssertEqual(t, SidecarDiffRemoved, proposal.Agents.Get(0).Diff.Get(0).Kind)
		// nothing of it can leave yet
		app.vc.Review()
		app.vc.SetCitation(proposal.Version, "cited", true)
		connect.AssertEqual(t, 1, func() int { app.settle(); return source.callsOf("review") }())

		app.vc.EditProposal(proposal.Version, "nobody", "Write twice.")
		app.vc.EditProposal(proposal.Version, "writer", "Write.\nCheck.")
		app.vc.AcceptProposal(proposal.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, 1, source.callsOf("decide"))
		connect.AssertEqual(t, "Write.\nCheck.", snapshot.Proposal.Agents.Get(0).Instructions)
		// back to the words the core will answer with
		app.vc.EditProposal(snapshot.Proposal.Version, "writer", "Write.")
		snapshot = app.settle()
		app.vc.AcceptProposal(proposal.Version)
		app.vc.AcceptProposal(snapshot.Proposal.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, 3, source.callsOf("decide"))
		connect.AssertEqual(t, true, snapshot.Proposal.Accepted)
		connect.AssertEqual(t, true, snapshot.Review.CanReview)

		// history the model read leaves only if it is chosen
		app.vc.Review()
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Contents.History)
		app.vc.SetCitation(snapshot.Proposal.Version, "cited", true)
		app.vc.Review()
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Contents.History)
		asked := source.asked[len(source.asked)-1]
		connect.AssertEqual(t, []string{"cited"}, asked.shownLines("citations"))
		app.vc.Export(snapshot.Review.Version, "/work/report.agentx")
		connect.AssertEqual(t, SidecarReviewStageDone, app.settle().Review.Stage)
	})
}

// The editor's provider must be accepted, in the version read, before it is sent
// anything; then it is recorded and the model is asked, in that order.
func TestArchiveTheEditorsDisclosureIsAcceptedFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(false)
		source.asks = true
		source.change["propose"] = func(answer map[string]any) { answer["citations"] = []any{} }
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.vc.SetForGoal(true)
		app.vc.SetGoal("Report")
		app.vc.ReviewEditor()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReviewAskEditor, snapshot.Editor.Asks.Get(0).Kind)
		connect.AssertEqual(t, testReviewText(3).Summary, snapshot.Editor.Asks.Get(0).Disclosure.Summary)
		connect.AssertEqual(t, false, snapshot.Editor.CanAct)
		app.vc.Propose(snapshot.Editor.Version)
		app.settle()
		connect.AssertEqual(t, 0, source.callsOf("acknowledge")+source.callsOf("propose"))

		app.vc.AcceptEditor(snapshot.Editor.Version, snapshot.Editor.Asks.Get(0).Key, true)
		app.vc.Propose(snapshot.Editor.Version)
		snapshot = app.settle()
		if snapshot.Proposal == nil {
			t.Fatal("no proposal")
		}
		at := slices.Index(source.calls, "acknowledge "+testReviewDisclosure+" 3")
		if at < 0 || source.calls[at+1] != "propose" {
			t.Fatal(source.calls)
		}
	})
}

// A model's work is not asked for twice because an answer was lost, and a spent
// proposal is gone.
func TestArchiveAFailedProposalOrDecisionIsNotRepeated(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(false)
		source.errs["propose"] = errors.New("the connection was lost")
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.propose(false)
		connect.AssertEqual(t, SidecarReviewProblemActFailed, snapshot.Editor.Problem)
		connect.AssertEqual(t, "Report", snapshot.Goal)
		time.Sleep(time.Hour)
		connect.AssertEqual(t, 1, source.callsOf("propose"))

		source.set(func(source *testArchiveSource) {
			source.errs["propose"] = nil
			source.errs["decide"] = errors.New("the connection was lost")
			source.change["propose"] = func(answer map[string]any) { answer["citations"] = []any{} }
		})
		app.vc.ReviewEditor()
		app.vc.Propose(app.settle().Editor.Version)
		snapshot = app.settle()
		app.vc.AcceptProposal(snapshot.Proposal.Version)
		snapshot = app.settle()
		if snapshot.Proposal != nil {
			t.Fatal("a spent proposal is shown")
		}
		connect.AssertEqual(t, SidecarReviewProblemActFailed, snapshot.ProposalProblem)
		connect.AssertEqual(t, 1, source.callsOf("decide"))
	})
}

func TestArchiveRefusesAProposalThatIsNotOfTheGoalReviewed(t *testing.T) {
	now := time.Now()
	terms := &SidecarProgramEditorTerms{Goal: "Report", Model: "editor", AllowHistory: true}
	read := func(before *sidecarHeldProposal, accepted bool, change func(answer map[string]any)) (*sidecarHeldProposal, error) {
		answer := testArchiveProposal("next", "Write.", accepted)
		if change != nil {
			change(answer)
		}
		encoded, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		return newSidecarProgramProposal(encoded, testProgramId(1), terms, before, accepted, now)
	}
	agent := func(answer map[string]any) map[string]any { return answer["agents"].([]any)[0].(map[string]any) }
	for name, change := range map[string]func(answer map[string]any){
		"another program":              func(answer map[string]any) { answer["parent_id"] = testProgramId(2) },
		"the program itself":           func(answer map[string]any) { answer["program_id"] = testProgramId(1) },
		"another goal":                 func(answer map[string]any) { answer["goal"] = "Delete" },
		"another model":                func(answer map[string]any) { answer["model"] = "other" },
		"accepted by itself":           func(answer map[string]any) { answer["accepted"] = true },
		"not said to be a model's":     func(answer map[string]any) { delete(answer, "untrusted") },
		"no agents":                    func(answer map[string]any) { answer["agents"] = []any{} },
		"an agent twice":               func(answer map[string]any) { answer["agents"] = []any{agent(answer), agent(answer)} },
		"hidden instructions":          func(answer map[string]any) { delete(agent(answer), "instructions") },
		"a name that shows as another": func(answer map[string]any) { agent(answer)["name"] = "wri\u202eter" },
		"a plan with no model": func(answer map[string]any) {
			agent(answer)["plan_model"] = true
			agent(answer)["model"] = ""
		},
		"an unknown edge": func(answer map[string]any) {
			answer["edges"] = []any{map[string]any{"from": "writer", "to": "writer", "kind": "owns"}}
		},
		"one that is over": func(answer map[string]any) { answer["expires"] = "1999-01-01T00:00:00Z" },
	} {
		if _, err := read(nil, false, change); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	first, err := read(nil, false, func(answer map[string]any) { answer["proposal"] = "first" })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := read(first, true, nil); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(answer map[string]any){
		"the same handle": func(answer map[string]any) { answer["proposal"] = "first" },
		"other words":     func(answer map[string]any) { agent(answer)["instructions"] = "Write\u200b." },
		"another program": func(answer map[string]any) { answer["program_id"] = testProgramId(7) },
		"an edge not read": func(answer map[string]any) {
			answer["edges"] = []any{map[string]any{"from": "writer", "to": "x", "kind": "launches"}}
		},
	} {
		if _, err := read(first, true, change); err == nil {
			t.Errorf("accepted with %s", name)
		}
	}
	// history that was withheld has no citations
	terms.AllowHistory = false
	if _, err := read(nil, false, nil); err == nil {
		t.Error("citations of history the model may not read were taken")
	}
}

// A plan is accepted by itself, for the agent and model shown.
func TestArchiveAPlanIsAcceptedForTheAgentShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(false)
		plan := func(answer map[string]any) {
			if agents, ok := answer["agents"]; ok {
				agents.([]any)[0].(map[string]any)["plan_model"] = true
			}
		}
		source.change["propose"] = plan
		source.change["decide"] = plan
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		proposal := app.propose(true).Proposal
		connect.AssertEqual(t, false, proposal.CanAccept)
		app.vc.AcceptProposal(proposal.Version)
		app.vc.AcceptPlan(proposal.Version, "nobody", true)
		app.settle()
		connect.AssertEqual(t, 0, source.callsOf("decide"))
		app.vc.AcceptPlan(proposal.Version, "writer", true)
		app.vc.AcceptProposal(proposal.Version)
		app.settle()
		last := source.calls[len(source.calls)-1]
		if !strings.HasPrefix(last, "decide accept ") || !strings.HasSuffix(last, " map[writer:claude]") {
			t.Fatal(last)
		}
	})
}

// A share waits for the other device with one handle, and its link is given only
// as the core confirms it.
func TestArchiveAShareWaitsAndGivesItsLink(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		pending := fmt.Sprintf(`{"state":"pending","share_id":"s1","link":%q,"approval_id":%q}`, testArchiveLink, testReviewApproval)
		source.acts = []string{pending, pending, source.acts[0]}
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, []string{SidecarShareTeam, SidecarShareNoneAlwaysOn}, []string{snapshot.Contents.Audience, snapshot.Contents.Warning})
		connect.AssertEqual(t, "studio", snapshot.Contents.Servers.Get(0).Name)
		app.vc.Share(snapshot.Review.Version)
		connect.AssertEqual(t, SidecarReviewStagePending, app.settle().Review.Stage)
		// what was sent can't change
		app.vc.SetHistory(true)
		app.vc.SetForGoal(true)
		app.vc.SetAudience(SidecarShareAnyone)
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewStageDone, snapshot.Review.Stage)
		connect.AssertEqual(t, []bool{false, false}, []bool{snapshot.History, snapshot.ForGoal})
		connect.AssertEqual(t, SidecarShareTeam, snapshot.Audience)
		connect.AssertEqual(t, 3, source.callsOf("act"))
		connect.AssertEqual(t, 1, source.callsOf("review"))
		connect.AssertEqual(t, testArchiveLink, snapshot.Contents.Link)
	})
}

// A share is for the network's members until the person picks any account, which
// takes the history out: strangers get it by a press after, each a review of its
// own. The act is on exactly the audience shown.
func TestArchiveAShareForAnyAccountIsAChoiceOfItsOwn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.vc.SetAudience(SidecarShareAnyone)
		snapshot := app.settle()
		connect.AssertEqual(t, []string{SidecarShareTeam, SidecarShareTeam}, []string{snapshot.Audience, snapshot.Contents.Audience})
		connect.AssertEqual(t, 0, snapshot.Contents.StrangerLines.Len())
		connect.AssertEqual(t, 2, snapshot.Contents.Audiences.Len())
		app.vc.SetAudience("everyone")
		app.vc.SetAudience(SidecarShareTeam)
		app.settle()
		connect.AssertEqual(t, 1, source.callsOf("review"))

		app.vc.SetHistory(true)
		app.vc.SetBinary(app.settle().Review.Version, "picture", true)
		members := app.settle()
		connect.AssertEqual(t, []bool{true, true}, []bool{members.Contents.History, members.Contents.Binary.Get(0).Included})
		app.vc.SetAudience(SidecarShareAnyone)
		// the review before is over for the act at once
		app.vc.Share(members.Review.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, 0, source.callsOf("act"))
		connect.AssertEqual(t, []string{SidecarShareAnyone, SidecarShareAnyone}, []string{snapshot.Audience, snapshot.Contents.Audience})
		connect.AssertEqual(t, []bool{false, false}, []bool{snapshot.History, snapshot.Contents.History})
		connect.AssertEqual(t, 1, snapshot.Contents.StrangerLines.Len())

		app.vc.SetHistory(true)
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Contents.History)
		connect.AssertEqual(t, false, snapshot.Contents.Binary.Get(0).Included)
		connect.AssertEqual(t, SidecarShareAnyone, snapshot.Contents.Audience)
		app.vc.SetAudience(SidecarShareTeam)
		// nor is the wide one sent once the page says members again
		app.vc.Share(snapshot.Review.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, 0, source.callsOf("act"))
		connect.AssertEqual(t, []bool{true, true}, []bool{snapshot.History, snapshot.Contents.History})
		connect.AssertEqual(t, SidecarShareTeam, snapshot.Contents.Audience)

		// what is sent is the last review, of the audience shown
		app.vc.Share(snapshot.Review.Version)
		app.settle()
		reviewCount := len(source.calls) - 1
		connect.AssertEqual(t, 1, source.callsOf("act"))
		connect.AssertEqual(t, fmt.Sprintf("act review-%d", reviewCount), strings.TrimSpace(source.calls[reviewCount]))
		audience, _ := source.asked[len(source.asked)-1].text("audience")
		connect.AssertEqual(t, SidecarShareTeam, audience)
	})
}

// The history chosen for a smaller program goes out of it as well once it is for
// any account.
func TestArchiveTheSharerSaysWhatAnImportDoes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		source.imported = true
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		if opened := app.settle(); !opened.TakesDescription || opened.Contents == nil {
			t.Fatalf("an import that is shared whole takes a description: %t", opened.TakesDescription)
		}
		app.vc.SetDescription("  Tidies the inbox  ")
		if typed := app.settle(); typed.Contents != nil || !typed.Review.CanReview || typed.Description != "  Tidies the inbox  " {
			t.Errorf("the review from before the words is given up: %s", sidecarTestJson(t, typed))
		}
		app.vc.Review()
		app.settle()
		said, _ := source.asked[len(source.asked)-1].text("description")
		connect.AssertEqual(t, "Tidies the inbox", said)

		// one that is too long is not asked with
		app.vc.SetDescription(strings.Repeat("ä", sidecarProgramDescriptionCharCount+3))
		if long := app.settle(); long.DescriptionOverCount != 3 || long.Review.CanReview {
			t.Errorf("%d characters too many, and it can be reviewed: %t", long.DescriptionOverCount, long.Review.CanReview)
		}
		app.vc.SetDescription("Short")
		app.vc.Review()
		app.settle()

		// history beside it takes none, and what was typed stays for when it is off again
		app.vc.SetHistory(true)
		if history := app.settle(); history.TakesDescription || history.Description != "Short" || source.asked[len(source.asked)-1].has("description") {
			t.Errorf("with history: %s", sidecarTestJson(t, history))
		}
		app.vc.SetHistory(false)
		if whole := app.settle(); !whole.TakesDescription || !source.asked[len(source.asked)-1].has("description") {
			t.Errorf("without history again: %s", sidecarTestJson(t, whole))
		}
	})
}

func TestArchiveOnlyAnImportTakesTheSharersWords(t *testing.T) {
	for name, change := range map[string]func(source *testArchiveSource){
		"it has its own":        func(source *testArchiveSource) {},
		"its kind isn't known":  func(source *testArchiveSource) { source.imported, source.errs["kind"] = false, errors.New("no") },
		"a file is not a share": func(source *testArchiveSource) { source.imported, source.isShare = true, false },
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestArchiveSource(true)
			change(source)
			app := newTestArchiveApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			app.vc.SetDescription("Tidies the inbox")
			if snapshot := app.settle(); snapshot.TakesDescription || snapshot.Description != "" || snapshot.Contents == nil {
				t.Errorf("%s: %s", name, sidecarTestJson(t, snapshot))
			}
		})
	}
}

func TestArchiveAnyAccountTakesTheChosenHistoryOut(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.vc.AcceptProposal(app.propose(true).Proposal.Version)
		app.vc.SetCitation(app.settle().Proposal.Version, "cited", true)
		app.vc.Review()
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.Contents.History)
		app.vc.SetAudience(SidecarShareAnyone)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Contents.History)
		connect.AssertEqual(t, false, snapshot.Proposal.Citations.Get(0).Included)
		connect.AssertEqual(t, SidecarShareAnyone, snapshot.Contents.Audience)
		app.vc.SetCitation(snapshot.Proposal.Version, "cited", true)
		app.vc.Review()
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Contents.History)
		connect.AssertEqual(t, SidecarShareAnyone, snapshot.Contents.Audience)
	})
}

// Where the network lets only members in, no wider share is offered or asked
// for; one the core stops allowing between two reviews is for the members again.
func TestArchiveOffersOnlyWhatTheNetworkAllows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		members := app.settle()
		source.set(func(source *testArchiveSource) { source.errs["review"] = errors.New("share_members_only") })
		app.vc.SetAudience(SidecarShareAnyone)
		snapshot := app.settle()
		// the members' review went with it, though the page says members again
		app.vc.Share(members.Review.Version)
		app.settle()
		connect.AssertEqual(t, 0, source.callsOf("act"))
		if snapshot.Contents != nil || snapshot.Audience != SidecarShareTeam || snapshot.Review.Problem == "" {
			t.Fatalf("a wide share refused: %q, %+v", snapshot.Audience, snapshot.Review)
		}
		source.set(func(source *testArchiveSource) {
			delete(source.errs, "review")
			source.change["review"] = func(review map[string]any) { review["audiences"] = []string{"team"} }
		})
		app.vc.Review()
		connect.AssertEqual(t, 1, app.settle().Contents.Audiences.Len())
		app.vc.SetAudience(SidecarShareAnyone)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarShareTeam, snapshot.Contents.Audience)
		connect.AssertEqual(t, 3, source.callsOf("review"))
	})
}

// A later core can name an audience that this version has no word for. The sheet
// then says nothing of who can open the link: no pick stays, no share goes out, and
// a review that can be read brings the choice back.
func TestArchiveNamesNoAudienceItDoesNotKnow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		known := app.settle()
		connect.AssertEqual(t, 2, known.Audiences.Len())
		source.set(func(source *testArchiveSource) {
			source.change["review"] = func(review map[string]any) {
				review["audience"], review["audiences"] = "partners", []string{"team", "partners"}
			}
		})
		app.vc.SetAudience(SidecarShareAnyone)
		snapshot := app.settle()
		if snapshot.Audience != "" || snapshot.Audiences.Len() != 0 || snapshot.Contents != nil || snapshot.Review.CanAct || snapshot.Review.Problem == "" {
			t.Fatalf("a share for partners: %q of %d, %+v", snapshot.Audience, snapshot.Audiences.Len(), snapshot.Review)
		}
		app.vc.Share(known.Review.Version)
		app.vc.SetAudience(SidecarShareAnyone)
		app.settle()
		connect.AssertEqual(t, 0, source.callsOf("act"))
		connect.AssertEqual(t, 2, source.callsOf("review"))

		// it is one of several now, and the share is for the members
		source.set(func(source *testArchiveSource) {
			source.change["review"] = func(review map[string]any) { review["audiences"] = []string{"team", "partners", "anyone"} }
		})
		app.vc.Review()
		snapshot = app.settle()
		if snapshot.Audience != SidecarShareTeam || snapshot.Contents == nil || snapshot.Contents.Audience != SidecarShareTeam || !snapshot.Review.CanAct {
			t.Fatalf("a share for the members: %q, %+v", snapshot.Audience, snapshot.Review)
		}
		connect.AssertEqual(t, []string{SidecarShareTeam, SidecarShareAnyone}, snapshot.Audiences.getAll())
		app.vc.SetAudience("partners")
		app.settle()
		connect.AssertEqual(t, 3, source.callsOf("review"))
	})
}

// The choice stays in its place while what it changes is reviewed again, and after
// a review that failed for another reason.
func TestArchiveKeepsTheAudiencesWhileItReviewsAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.set(func(source *testArchiveSource) { source.errs["review"] = errors.New("the store is busy") })
		app.vc.SetAudience(SidecarShareAnyone)
		snapshot := app.settle()
		if snapshot.Contents != nil || snapshot.Audience != SidecarShareTeam || snapshot.Audiences.Len() != 2 {
			t.Fatalf("after a failed review: %q of %d", snapshot.Audience, snapshot.Audiences.Len())
		}
	})
}

// A sheet for others than were asked for is refused, and so is one open to
// strangers that does not say what they read.
func TestArchiveRefusesAShareForOthersThanWereChosen(t *testing.T) {
	for name, change := range map[string]func(review map[string]any){
		"any account, not asked for": func(review map[string]any) {
			review["audience"], review["stranger_lines"] = "anyone", []string{"They read it"}
		},
		"no audience":                     func(review map[string]any) { delete(review, "audience") },
		"an audience that is not offered": func(review map[string]any) { review["audiences"] = []string{"anyone"} },
		"none offered":                    func(review map[string]any) { delete(review, "audiences") },
		"strangers of a share for the members": func(review map[string]any) {
			review["stranger_lines"] = []string{"They read it"}
		},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestArchiveSource(true)
			source.change["review"] = change
			app := newTestArchiveApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			if snapshot := app.settle(); snapshot.Contents != nil || snapshot.Review.Problem == "" {
				t.Errorf("%s was shown", name)
			}
		})
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.set(func(source *testArchiveSource) {
			source.change["review"] = func(review map[string]any) { review["stranger_lines"] = []string{} }
		})
		app.vc.SetAudience(SidecarShareAnyone)
		if snapshot := app.settle(); snapshot.Contents != nil {
			t.Error("a share for any account that says nothing of what they read was shown")
		}
	})
}

func TestShareLinkIsTheSharesOwnAndNothingMore(t *testing.T) {
	connect.AssertEqual(t, true, sidecarShareLinkFits(testArchiveLink, "s1"))
	for _, link := range []string{
		"http://programs-harbor.example.com/s1", "https://harbor.example.com/s1", "https://programs-harbor.example.com/s2",
		"https://programs-harbor.example.com/s1/", "https://programs-harbor.example.com:444/s1", "https://programs-harbor.example.com:/s1",
		"https://a@programs-harbor.example.com/s1", "https://programs-harbor.example.com/s1?x=1", "https://programs-harbor.example.com/s1?",
		"https://programs-harbor.example.com/s1#x", "https://programs-harbor.example.com/s1#", "https://programs-harbor.example.com/%731", "", "s1",
	} {
		if sidecarShareLinkFits(link, "s1") {
			t.Errorf("%q was taken", link)
		}
	}
}

func TestArchiveEndsWithTheMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(true)
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		version := app.settle().Review.Version
		source.set(func(source *testArchiveSource) { source.left = true })
		app.vc.Share(version)
		snapshot := app.settle()
		if source.callsOf("act") != 0 || snapshot.Contents != nil || snapshot.Review.Problem != SidecarReviewProblemNotAllowed {
			t.Fatalf("%d acts, %+v", source.callsOf("act"), snapshot.Review)
		}
	})
}

// A review of 10,000 things is read once and costs a sheet that stays small, and
// typing a goal reads nothing.
func TestArchiveCostsLittle(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestArchiveSource(false)
		source.change["review"] = func(review map[string]any) {
			review["removed"] = []any{map[string]any{"rule": "credential", "count": 10_000}}
			review["removed_count"] = 10_000
		}
		app := newTestArchiveApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		if _, byteCount := app.lastSnapshot(); 4*1024 < byteCount {
			t.Fatalf("%d bytes", byteCount)
		}
		app.vc.SetForGoal(true)
		app.settle()
		before := app.calls()
		for i := range 1000 {
			app.vc.SetGoal(strings.Repeat("x", i+1))
		}
		snapshot := app.settle()
		if calls := app.calls() - before; 10 < calls || len(snapshot.Goal) != 1000 {
			t.Fatalf("%d calls, %d characters", calls, len(snapshot.Goal))
		}
		connect.AssertEqual(t, 1, len(source.calls))
		// a goal too long to ask with
		app.vc.SetGoal(strings.Repeat("x", sidecarProgramGoalCharCount+1))
		connect.AssertEqual(t, false, app.settle().Editor.CanReview)
	})
}

// The name of a page's file is one its Worker made, and no path.
func TestArchiveTellsOnlyAFileTheWorkerNamed(t *testing.T) {
	name := "page-file-" + strings.Repeat("0a", 16)
	for writtenFile, told := range map[string]bool{name: true, "/work/report.agentx": false, "../" + name: false} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestArchiveSource(false)
			source.acts = []string{fmt.Sprintf(`{"program_id":%q,"byte_count":48213,"written_file":%q}`, testProgramId(1), writtenFile)}
			app := newTestArchiveApp(t, ownerCtx, source)
			app.vc.Start()
			app.vc.Export(app.settle().Review.Version, "/work/report.agentx")
			snapshot := app.settle()
			if told {
				connect.AssertEqual(t, writtenFile, snapshot.WrittenFile)
			} else {
				connect.AssertEqual(t, SidecarReviewProblemActFailed, snapshot.Review.Problem)
				connect.AssertEqual(t, "", snapshot.WrittenFile)
			}
			connect.AssertEqual(t, 0, source.closes)
			app.vc.Close()
			testReviewSettle()
			connect.AssertEqual(t, 1, source.closes)
		})
	}
}
