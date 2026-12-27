//go:build !ios_extension && !sidecar_http && !js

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
	"github.com/urnetwork/sidecar"
)

// A record that erases what it is told to, as far as a test lets it. Safe for concurrent use.
type testRecordEraseSource struct {
	stateLock sync.Mutex
	left      bool
	sizes     []*sidecar.SessionRunSize
	names     map[string]string
	found     *sidecar.SessionSearchResult
	searchErr error

	// what a run holds, and what became of each entry
	logId    sidecar.Id
	runs     map[sidecar.Id][]*sidecar.SessionPruneItem
	helpers  map[sidecar.Id][]sidecar.Id
	impact   *sidecar.RecordEraseSessionImpact
	team     bool
	keeps    bool
	unsent   bool
	planErr  error
	eraseErr error
	// how many entries an erasure takes before it stops, -1 for all, and whether they wait for the loop
	takes   int
	waits   bool
	delay   time.Duration
	specs   []sidecar.SessionPruneSpec
	erased  []sidecar.SessionPruneSpec
	queries []string
}

func newTestRecordEraseSource() *testRecordEraseSource {
	return &testRecordEraseSource{
		names: map[string]string{}, logId: sidecar.NewId(), takes: -1,
		runs: map[sidecar.Id][]*sidecar.SessionPruneItem{}, helpers: map[sidecar.Id][]sidecar.Id{}, impact: &sidecar.RecordEraseSessionImpact{},
	}
}

func (self *testRecordEraseSource) set(set func(source *testRecordEraseSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

// Adds a run with an entry of each of kinds.
func (self *testRecordEraseSource) run(label string, lastMillis int64, kinds ...string) sidecar.Id {
	runId := sidecar.NewId()
	self.set(func(source *testRecordEraseSource) {
		source.sizes = append(source.sizes, &sidecar.SessionRunSize{RunId: runId, AgentLabel: label, LastMillis: lastMillis, NodeCount: len(kinds), NodeByteCount: 100})
		for i, kind := range kinds {
			source.runs[runId] = append(source.runs[runId], &sidecar.SessionPruneItem{EntryId: sidecar.NewId(), Kind: kind, TimeMillis: lastMillis - int64(i)})
		}
	})
	return runId
}

func (self *testRecordEraseSource) entryIds(runId sidecar.Id) []sidecar.Id {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	ids := []sidecar.Id{}
	for _, item := range self.runs[runId] {
		ids = append(ids, item.EntryId)
	}
	return ids
}

func (self *testRecordEraseSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testRecordEraseSource) sessions(ctx context.Context) (*sidecarRecordEraseRuns, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &sidecarRecordEraseRuns{sizes: &sidecar.SessionSizes{Runs: slices.Clone(self.sizes)}, deviceNames: self.names}, nil
}

func (self *testRecordEraseSource) search(ctx context.Context, query string) (*sidecar.SessionSearchResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.queries = append(self.queries, query)
	return self.found, self.searchErr
}

func (self *testRecordEraseSource) itemWithLock(entryId sidecar.Id) *sidecar.SessionPruneItem {
	for _, items := range self.runs {
		for _, item := range items {
			if item.EntryId == entryId {
				return item
			}
		}
	}
	return nil
}

func (self *testRecordEraseSource) plan(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPrunePlan, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.specs = append(self.specs, *spec)
	if self.planErr != nil {
		return nil, self.planErr
	}
	plan := &sidecar.SessionPrunePlan{LogId: self.logId, Impact: self.impact, Team: self.team, TeamKeeps: self.keeps, Unsent: self.unsent && spec.RunId != nil}
	if spec.RunId != nil {
		plan.RunIds = []sidecar.Id{*spec.RunId}
		if spec.Helpers {
			plan.RunIds = append(plan.RunIds, self.helpers[*spec.RunId]...)
		}
		for _, runId := range plan.RunIds {
			for _, item := range self.runs[runId] {
				if !item.Erased {
					copied := *item
					plan.Items = append(plan.Items, &copied)
				}
			}
		}
		impact := *self.impact
		if spec.Helpers {
			impact.Helpers = nil
		}
		plan.Impact = &impact
	}
	for _, entryId := range spec.EntryIds {
		item := self.itemWithLock(entryId)
		if item == nil {
			plan.Missing = append(plan.Missing, entryId)
			continue
		}
		copied := *item
		plan.Items = append(plan.Items, &copied)
	}
	return plan, nil
}

func (self *testRecordEraseSource) erase(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPruned, error) {
	pruned, delay, err := func() (*sidecar.SessionPruned, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.erased = append(self.erased, *spec)
		pruned := &sidecar.SessionPruned{LogId: self.logId}
		for i, entryId := range spec.EntryIds {
			if 0 <= self.takes && self.takes <= i {
				break
			}
			item := *self.itemWithLock(entryId)
			item.Erased, item.Pending = true, self.waits
			for _, items := range self.runs {
				for j := range items {
					if items[j].EntryId == entryId {
						items[j] = &item
					}
				}
			}
			pruned.Erased = append(pruned.Erased, entryId)
			if self.waits {
				pruned.PendingCount += 1
			}
		}
		return pruned, self.delay, self.eraseErr
	}()
	return pruned, errors.Join(sidecarViewWait(ctx, delay), err)
}

func (self *testRecordEraseSource) asked() (specs []sidecar.SessionPruneSpec, erased []sidecar.SessionPruneSpec) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.specs), slices.Clone(self.erased)
}

// What the loop does by itself for what waits.
func (self *testRecordEraseSource) finish() {
	self.set(func(source *testRecordEraseSource) {
		for _, items := range source.runs {
			for i, item := range items {
				if item.Pending {
					ended := *item
					ended.Pending = false
					items[i] = &ended
				}
			}
		}
	})
}

type testRecordEraseApp struct {
	*sidecarTestApp[SidecarRecordEraseSnapshot]
	vc *SidecarRecordEraseViewController
}

func newTestRecordEraseApp(t *testing.T, ownerCtx context.Context, source sidecarRecordEraseSource) *testRecordEraseApp {
	t.Helper()
	vc := newSidecarRecordEraseViewController(ownerCtx, source, defaultSidecarViewSettings(), defaultSidecarRecordEraseSettings())
	self := &testRecordEraseApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarRecordEraseSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarRecordEraseSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarRecordEraseSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testRecordEraseApp) RecordEraseChanged() {
	self.changed()
}

func (self *testRecordEraseApp) settle() *SidecarRecordEraseSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

func testRecordEraseLines(lines *SidecarRecordEraseLineList) string {
	texts := []string{}
	for _, line := range lines.getAll() {
		texts = append(texts, fmt.Sprintf("%s:%d", line.Id, line.Count))
	}
	return strings.Join(texts, " ")
}

func testRecordEraseLabels(rows *SidecarRecordEraseRowList) []string {
	labels := []string{}
	for _, row := range rows.getAll() {
		labels = append(labels, row.Kind+" "+row.Label)
	}
	return labels
}

func TestRecordEraseTakesExactlyWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRecordEraseSource()
		runId := source.run("trip", 9000, "session_entry", "session_entry", "session_blob", "tool_call", "model_call", "context")
		source.set(func(source *testRecordEraseSource) {
			source.sizes[0].Open = true
			source.keeps, source.unsent = true, true
			source.impact = &sidecar.RecordEraseSessionImpact{Runs: []sidecar.Id{sidecar.NewId()}, Calls: []sidecar.Id{sidecar.NewId(), sidecar.NewId()}}
		})
		app := newTestRecordEraseApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, []string{"session trip"}, testRecordEraseLabels(app.settle().Rows))
		app.vc.Choose(runId.String())
		shown := app.settle()
		connect.AssertEqual(t, SidecarRecordEraseStepReview, shown.Step)
		connect.AssertEqual(t, "trip", shown.Plan.Label)
		connect.AssertEqual(t, "messages:2 files:1 tools:1 models:1 other:1", testRecordEraseLines(shown.Plan.Goes))
		connect.AssertEqual(t, "runs:1 calls:2 open:0 unsent:0 team:0 memory:0 copies:0 facts:0", testRecordEraseLines(shown.Plan.Stays))
		connect.AssertEqual(t, true, shown.CanErase && shown.Plan.CanTakeTeam && shown.Plan.CanChooseScope && !shown.Plan.CanTakeSession)
		listed := source.entryIds(runId)

		// the open session writes on after it was shown
		source.set(func(source *testRecordEraseSource) {
			source.runs[runId] = append(source.runs[runId], &sidecar.SessionPruneItem{EntryId: sidecar.NewId(), Kind: "session_entry"})
		})
		// a yes to anything else than what is shown erases nothing
		app.vc.Erase(shown.Plan.Revision - 1)
		app.settle()
		if _, erased := source.asked(); len(erased) != 0 {
			t.Fatalf("erased %+v without a yes to it", erased)
		}
		app.vc.Erase(shown.Plan.Revision)
		app.vc.Erase(shown.Plan.Revision)
		done := app.settle()
		connect.AssertEqual(t, SidecarRecordEraseStepDone, done.Step)
		connect.AssertEqual(t, 6, done.ErasedCount)
		connect.AssertEqual(t, false, done.CanErase || done.CanRetry)
		_, erased := source.asked()
		if len(erased) != 1 || erased[0].RunId != nil || !slices.Equal(erased[0].EntryIds, listed) || *erased[0].LogId != source.logId ||
			erased[0].Reason != sidecar.RecordErasureReasonNamePerson {
			t.Fatalf("erased %+v, shown were %v", erased, listed)
		}
		app.vc.Back()
		if back := app.settle(); back.Step != SidecarRecordEraseStepFind || back.Plan != nil || back.ErasedCount != 0 {
			t.Fatalf("back shows %+v", back)
		}
	})
}

// The answer of an act that failed or was lost is never taken for what became of it.
func TestRecordEraseAsksTheRecordWhatCameOfIt(t *testing.T) {
	lost := errors.New("the connection ended")
	for name, one := range map[string]struct {
		takes  int
		waits  bool
		err    error
		away   bool
		step   string
		error  string
		counts [3]int
	}{
		"all of it, and the answer was lost": {takes: -1, err: lost, step: SidecarRecordEraseStepDone, counts: [3]int{3, 0, 0}},
		"begun, and it goes on":              {takes: -1, waits: true, err: lost, step: SidecarRecordEraseStepGoesOn, counts: [3]int{0, 3, 0}},
		"some of it":                         {takes: 1, err: lost, step: SidecarRecordEraseStepPartial, error: SidecarRecordEraseErrorFailed, counts: [3]int{1, 0, 2}},
		"nothing, for a reason": {takes: 0, err: fmt.Errorf("refused: %w", sidecar.ErrRecordEraseNotAdmin), step: SidecarRecordEraseStepFailed,
			error: SidecarRecordEraseErrorNotAdmin, counts: [3]int{0, 0, 3}},
		"not known": {takes: 0, err: errSidecarRemoteOffline, away: true, step: SidecarRecordEraseStepUnsure, error: SidecarRecordEraseErrorOffline},
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestRecordEraseSource()
				runId := source.run("trip", 9000, "session_entry", "session_entry", "tool_call")
				app := newTestRecordEraseApp(t, ownerCtx, source)
				defer app.vc.Close()
				app.vc.Start()
				app.vc.OpenSession(runId.String())
				shown := app.settle()
				source.set(func(source *testRecordEraseSource) {
					source.takes, source.waits, source.eraseErr = one.takes, one.waits, one.err
					if one.away {
						source.planErr = one.err
					}
				})
				app.vc.Erase(shown.Plan.Revision)
				after := app.settle()
				connect.AssertEqual(t, one.step, after.Step)
				connect.AssertEqual(t, one.error, after.ErrorId)
				connect.AssertEqual(t, one.counts, [3]int{after.ErasedCount, after.PendingCount, after.LeftCount})

				// it is looked at again by itself, and nothing is ever sent again without a new yes
				source.finish()
				source.set(func(source *testRecordEraseSource) { source.planErr = nil })
				sidecarViewSettle()
				later := app.vc.GetSnapshot()
				switch one.step {
				case SidecarRecordEraseStepGoesOn:
					connect.AssertEqual(t, SidecarRecordEraseStepDone, later.Step)
				case SidecarRecordEraseStepUnsure:
					connect.AssertEqual(t, SidecarRecordEraseStepFailed, later.Step)
				default:
					connect.AssertEqual(t, one.step, later.Step)
				}
				if later.CanRetry {
					app.vc.Retry()
					again := app.settle()
					connect.AssertEqual(t, SidecarRecordEraseStepReview, again.Step)
					connect.AssertEqual(t, 3-one.counts[0], again.Plan.EntryCount)
					if again.Plan.Revision == shown.Plan.Revision {
						t.Fatal("a new count has the revision of the last")
					}
				}
				if _, erased := source.asked(); len(erased) != 1 {
					t.Fatalf("%d erasures for one yes", len(erased))
				}
			})
		})
	}
}

// An erasure goes on when its screen closes for a while, and is told on the return.
func TestRecordEraseGoesOnWhileHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRecordEraseSource()
		runId := source.run("trip", 9000, "session_entry")
		source.set(func(source *testRecordEraseSource) {
			source.delay, source.eraseErr = 10*time.Second, errors.New("the answer was lost")
		})
		app := newTestRecordEraseApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.vc.OpenSession(runId.String())
		app.vc.Erase(app.settle().Plan.Revision)
		connect.AssertEqual(t, SidecarRecordEraseStepErasing, app.settle().Step)
		// nothing takes the screen from an act under way
		app.vc.Back()
		app.vc.OpenSession(sidecar.NewId().String())
		connect.AssertEqual(t, SidecarRecordEraseStepErasing, app.settle().Step)
		app.vc.Stop()
		sidecarViewSettle()
		app.vc.Start()
		connect.AssertEqual(t, SidecarRecordEraseStepDone, app.settle().Step)
	})
}

func TestRecordEraseChoices(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRecordEraseSource()
		runId := source.run("trip", 9000, "session_entry", "session_blob")
		helperId := source.run("search", 8000, "session_entry")
		source.set(func(source *testRecordEraseSource) {
			source.sizes[1].HelperOfRunId = &runId
			source.helpers[runId] = []sidecar.Id{helperId}
			source.impact = &sidecar.RecordEraseSessionImpact{Helpers: []sidecar.Id{helperId}}
		})
		app := newTestRecordEraseApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, []string{"session trip"}, testRecordEraseLabels(app.settle().Rows))
		app.vc.OpenSession(runId.String())
		shown := app.settle()
		if shown.Plan.HelperCount != 1 || shown.Plan.WithHelpers || shown.Plan.EntryCount != 2 || !strings.HasPrefix(testRecordEraseLines(shown.Plan.Stays), "helpers:1 ") {
			t.Fatalf("a session with a helper: %+v", shown.Plan)
		}
		app.vc.SetHelpers(true)
		with := app.settle()
		if with.Plan.HelperCount != 1 || !with.Plan.WithHelpers || with.Plan.EntryCount != 3 || with.Plan.RunCount != 2 || strings.Contains(testRecordEraseLines(with.Plan.Stays), "helpers") {
			t.Fatalf("with its helper: %+v", with.Plan)
		}
		app.vc.ChooseScope("everything")
		app.vc.ChooseScope(SidecarRecordEraseScopeFiles)
		// the yes that the last choice was shown for is over
		app.vc.Erase(with.Plan.Revision)
		app.settle()
		specs, erased := source.asked()
		last := specs[len(specs)-1]
		if len(erased) != 0 || last.Scope != sidecar.RecordEraseRunBlobs || !last.Helpers || !last.Session || len(specs) != 3 {
			t.Fatalf("asked %+v, erased %+v", specs, erased)
		}
		if stays := testRecordEraseLines(app.vc.GetSnapshot().Plan.Stays); !strings.HasPrefix(stays, "rest:0 ") {
			t.Fatalf("a part of a session leaves %s", stays)
		}

		// one message, and from it the whole session
		entryIds := source.entryIds(runId)
		app.vc.OpenMessage(runId.String(), entryIds[0].String()+","+entryIds[1].String())
		message := app.settle()
		if message.Plan.Subject != SidecarRecordEraseMessage || message.Plan.EntryCount != 2 || !message.Plan.CanTakeSession || message.Plan.CanChooseScope ||
			testRecordEraseLines(message.Plan.Stays) != "helpers:1 words:0 copies:0 facts:0" {
			t.Fatalf("a message: %+v, stays %s", message.Plan, testRecordEraseLines(message.Plan.Stays))
		}
		app.vc.TakeSession()
		connect.AssertEqual(t, SidecarRecordEraseSession, app.settle().Plan.Subject)
		// what can't be read whole is no message
		asked, _ := source.asked()
		app.vc.OpenMessage(runId.String(), entryIds[0].String()+",x")
		app.settle()
		if again, _ := source.asked(); len(again) != len(asked) {
			t.Fatal("a part of a message was opened as the whole")
		}
	})
}

func TestRecordEraseOfTheTeamsRecord(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRecordEraseSource()
		runId := source.run("trip", 9000, "note")
		source.set(func(source *testRecordEraseSource) {
			source.team = true
			source.runs[runId][0].Other = true
		})
		app := newTestRecordEraseApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		entryId := source.entryIds(runId)[0]
		app.vc.OpenTeamEntry(source.logId.String(), entryId.String())
		shown := app.settle()
		if !shown.Plan.Team || shown.Plan.OthersCount != 1 || shown.Plan.CanTakeSession || testRecordEraseLines(shown.Plan.Stays) != "author:0 words:0 copies:0 facts:0" {
			t.Fatalf("an entry of the Team's record: %+v", shown.Plan)
		}
		app.vc.Erase(shown.Plan.Revision)
		connect.AssertEqual(t, SidecarRecordEraseStepDone, app.settle().Step)
		if _, erased := source.asked(); erased[0].Reason != sidecar.RecordErasureReasonNameModeration {
			t.Fatalf("another member's entry goes for the reason %q", erased[0].Reason)
		}
		// the same again: nothing is left
		app.vc.OpenTeamEntry(source.logId.String(), entryId.String())
		gone := app.settle()
		if gone.Step != SidecarRecordEraseStepRefused || gone.ErrorId != SidecarRecordEraseErrorGone || gone.CanRetry {
			t.Fatalf("an entry that is gone: %+v", gone)
		}
		source.set(func(source *testRecordEraseSource) { source.planErr = sidecar.ErrRecordEraseNotAdmin })
		app.vc.OpenTeamEntry(source.logId.String(), entryId.String())
		refused := app.settle()
		if refused.Step != SidecarRecordEraseStepRefused || refused.ErrorId != SidecarRecordEraseErrorNotAdmin || refused.CanErase {
			t.Fatalf("a member who is no admin: %+v", refused)
		}
	})
}

func TestRecordEraseFinds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRecordEraseSource()
		earlier := source.run("trip", 5000, "session_entry")
		later := source.run("trip", 9000, "session_entry")
		notes := source.run("notes", 7000, "session_entry")
		gone := source.run("gone", 9500, "session_entry")
		helper := source.run("helper", 6000, "session_entry")
		source.set(func(source *testRecordEraseSource) {
			source.sizes[1].ContinuesRunId = &earlier
			source.sizes[3].ErasedCount = 1
			source.sizes[4].HelperOfRunId = &gone
			source.found = &sidecar.SessionSearchResult{Runs: []*sidecar.SessionRunSize{{RunId: earlier}}, Incomplete: &sidecar.SessionSearchIncomplete{StoppedEarly: true}}
		})
		app := newTestRecordEraseApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		all := app.settle()
		// one row for a session and what it goes on from, none for what is gone, and one for the helper it left
		connect.AssertEqual(t, []string{"session trip", "session notes", "session helper"}, testRecordEraseLabels(all.Rows))
		connect.AssertEqual(t, later.String(), all.Rows.Get(0).Key)
		connect.AssertEqual(t, int64(200), all.Rows.Get(0).ByteCount)
		connect.AssertEqual(t, true, all.Rows.Get(2).Helper)

		// typed fast, it is searched for once
		app.vc.SetQuery("har")
		app.vc.SetQuery(" harbor ")
		found := app.settle()
		connect.AssertEqual(t, []string{"session trip"}, testRecordEraseLabels(found.Rows))
		connect.AssertEqual(t, SidecarSessionSearchPartial, found.Search)
		source.set(func(source *testRecordEraseSource) {
			connect.AssertEqual(t, []string{"harbor"}, source.queries)
			source.searchErr = errors.New("no search")
		})
		// a name is found though the search failed
		app.vc.SetQuery("NOTES")
		failed := app.settle()
		connect.AssertEqual(t, []string{"session notes"}, testRecordEraseLabels(failed.Rows))
		connect.AssertEqual(t, SidecarSessionSearchFailed, failed.Search)

		// an id is a run's, or an entry's
		app.vc.SetQuery(earlier.String())
		connect.AssertEqual(t, []string{"session trip"}, testRecordEraseLabels(app.settle().Rows))
		entryId := source.entryIds(notes)[0]
		app.vc.SetQuery(entryId.String())
		typed := app.settle()
		connect.AssertEqual(t, []string{"entry "}, testRecordEraseLabels(typed.Rows))
		app.vc.Choose(typed.Rows.Get(0).Key)
		connect.AssertEqual(t, SidecarRecordEraseEntry, app.settle().Plan.Subject)
		app.vc.Back()
		app.vc.SetQuery(helper.String())
		app.settle()
		// a run that no list has, as one whose messages are erased while its tool calls stay
		source.set(func(source *testRecordEraseSource) { source.sizes = nil })
		app.vc.Refresh()
		app.settle()
		app.vc.Choose(notes.String())
		if unlisted := app.settle(); unlisted.Step != SidecarRecordEraseStepReview || unlisted.Plan.Subject != SidecarRecordEraseSession || unlisted.Plan.EntryCount != 1 {
			t.Fatalf("a run that no list has: %+v", unlisted)
		}
		app.vc.Choose(sidecar.NewId().String())
		missing := app.settle()
		if missing.Step != SidecarRecordEraseStepRefused || missing.ErrorId != SidecarRecordEraseErrorMissing {
			t.Fatalf("an id of nothing: %+v", missing)
		}
	})
}

// A screen left by another member's sign-in shows and erases nothing.
func TestRecordEraseOfAnotherMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRecordEraseSource()
		runId := source.run("trip", 9000, "session_entry")
		app := newTestRecordEraseApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.vc.OpenSession(runId.String())
		revision := app.settle().Plan.Revision
		source.set(func(source *testRecordEraseSource) { source.left = true })
		app.vc.Erase(revision)
		left := app.settle()
		if left.Read.State != SidecarReadNotAllowed || left.Plan != nil || left.Rows.Len() != 0 || left.CanErase {
			t.Fatalf("after another sign-in: %+v", left)
		}
		if _, erased := source.asked(); len(erased) != 0 {
			t.Fatalf("erased %+v", erased)
		}
	})
}

// Over the daemon: each call by its method and network, the act alone as confirmed, and a refusal as the core's own.
func TestRecordEraseOverTheDaemon(t *testing.T) {
	entryId, runId := sidecar.NewId(), sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodHarnessRunsPrunePlan: &sidecar.SessionPrunePlan{RunIds: []sidecar.Id{runId}, Items: []*sidecar.SessionPruneItem{{EntryId: entryId, Kind: "session_entry"}}},
		sidecarControlMethodHarnessRunsPrune:     &sidecar.SessionPruned{Erased: []sidecar.Id{entryId}},
	})
	source := &sidecarRecordEraseNativeSource{owner: &Sidecar{remote: daemon}}
	plan, err := source.plan(t.Context(), &sidecar.SessionPruneSpec{RunId: &runId, Session: true})
	if err != nil || len(plan.Items) != 1 {
		t.Fatalf("the plan: %+v, %v", plan, err)
	}
	pruned, err := source.erase(t.Context(), &sidecar.SessionPruneSpec{EntryIds: []sidecar.Id{entryId}, Reason: sidecar.RecordErasureReasonNamePerson})
	if err != nil || !slices.Equal(pruned.Erased, []sidecar.Id{entryId}) {
		t.Fatalf("the erasure: %+v, %v", pruned, err)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].method != sidecarControlMethodHarnessRunsPrunePlan || calls[0].confirmed || calls[1].method != sidecarControlMethodHarnessRunsPrune || !calls[1].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}
	params := &sidecarControlHarnessRunsPruneParams{}
	if err := json.Unmarshal(calls[1].params, params); err != nil || params.Network != daemon.network() || params.RunId != nil || !slices.Equal(params.EntryIds, []sidecar.Id{entryId}) {
		t.Fatalf("the erasure's params %s: %v", calls[1].params, err)
	}
	for _, refusal := range sidecarRecordEraseRefusals {
		err := sidecarRecordEraseRemoteError(&sidecarControlError{Message: fmt.Sprintf("%v: entry 1", refusal.err)})
		connect.AssertEqual(t, refusal.id, sidecarRecordEraseErrorId(err))
	}
	if _, err := (&sidecarRecordEraseNativeSource{owner: &Sidecar{}}).plan(t.Context(), &sidecar.SessionPruneSpec{}); err == nil {
		t.Fatal("a Sidecar with no record gave a plan")
	}
}
