//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// A run a test holds, and what the controller asked of it. Its items are pages
// of a hundred in the order of their ids, with a cursor that is good for one
// state of the list, as the core's are. Safe for concurrent use.
type testPlanSource struct {
	stateLock sync.Mutex
	// what a follow tells at once, "" for nothing
	state     string
	followErr error
	left      bool

	// the open step's items: each one's state, by its place
	itemStates []string
	itemsErr   error
	// a cursor of another list revision is refused
	listRevision int64
	// an older daemon, which doesn't know to be asked for cells
	noCells bool
	delay   time.Duration

	earlierPages map[int64]string
	earlierErr   error

	followCount  int
	openCount    int
	itemQueries  []string
	earlierReads []int64
	told         func(encoded []byte, err error)
}

func newTestPlanSource(state string) *testPlanSource {
	return &testPlanSource{state: state, earlierPages: map[int64]string{}}
}

func (self *testPlanSource) change(change func(source *testPlanSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testPlanSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testPlanSource) follow(told func(encoded []byte, err error)) (Sub, error) {
	state, err := func() (string, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.followCount += 1
		if self.followErr != nil {
			return "", self.followErr
		}
		self.openCount += 1
		self.told = told
		return self.state, nil
	}()
	if err != nil {
		return nil, err
	}
	if state != "" {
		told([]byte(state), nil)
	}
	return newSub(func() {
		self.change(func(source *testPlanSource) {
			source.openCount -= 1
		})
	}), nil
}

func (self *testPlanSource) tell(state string) {
	told := func() func(encoded []byte, err error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.state = state
		return self.told
	}()
	told([]byte(state), nil)
}

func testPlanItemId(i int) string {
	return fmt.Sprintf("i%06d", i)
}

func (self *testPlanSource) items(ctx context.Context, goalRevision int64, query []byte) ([]byte, error) {
	encoded, delay, err := func() ([]byte, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.itemQueries = append(self.itemQueries, string(query))
		if self.itemsErr != nil {
			return nil, self.delay, self.itemsErr
		}
		encoded, err := self.pageWithLock(query)
		return encoded, self.delay, err
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	return encoded, err
}

func (self *testPlanSource) pageWithLock(query []byte) ([]byte, error) {
	asked := struct {
		Step   string
		State  string
		Search string
		Cursor string
		Cells  int
	}{}
	if err := json.Unmarshal(query, &asked); err != nil {
		return nil, err
	}
	if self.noCells && asked.Cells != 0 {
		return nil, errors.New("the params do not decode")
	}
	start := 0
	if asked.Cursor != "" {
		revision, place, _ := strings.Cut(asked.Cursor, ":")
		if revision != fmt.Sprint(self.listRevision) {
			return nil, errors.New("the cursor is of another list")
		}
		start, _ = strconv.Atoi(place)
	}
	counts := map[string]int{}
	// the places of those that match
	places := []int{}
	for i, state := range self.itemStates {
		counts[state] += 1
		if (asked.State == "" || asked.State == state) && strings.Contains(fmt.Sprintf("Item %d", i), asked.Search) {
			places = append(places, i)
		}
	}
	items := []map[string]any{}
	cursor := ""
	for _, i := range places {
		if i < start {
			continue
		}
		if len(items) == 100 {
			cursor = fmt.Sprintf("%d:%d", self.listRevision, i)
			break
		}
		items = append(items, map[string]any{"id": testPlanItemId(i), "name": fmt.Sprintf("Item %d", i), "state": self.itemStates[i]})
	}
	cells := []map[string]any{}
	cellCount := min(asked.Cells, len(places))
	for i := range cellCount {
		group := places[i*len(places)/cellCount : (i+1)*len(places)/cellCount]
		cell := map[string]any{"count": len(group), "state": self.itemStates[group[0]]}
		if slices.ContainsFunc(group, func(place int) bool { return self.itemStates[place] == SidecarWorkStepFailed }) {
			cell["state"] = SidecarWorkStepFailed
		}
		if 0 < i {
			cell["cursor"] = fmt.Sprintf("%d:%d", self.listRevision, group[0])
		}
		cells = append(cells, cell)
	}
	return json.Marshal(map[string]any{
		"summary": map[string]any{"known": len(self.itemStates), "total": len(self.itemStates), "counts": counts},
		"items":   items, "cursor": cursor, "cells": cells,
	})
}

func (self *testPlanSource) earlierGoals(ctx context.Context, before int64) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.earlierReads = append(self.earlierReads, before)
	return []byte(self.earlierPages[before]), self.earlierErr
}

func (self *testPlanSource) queries() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.itemQueries...)
}

// An app that shows a plan, with the items it holds.
type testPlanApp struct {
	*sidecarTestApp[SidecarPlanSnapshot]
	vc     *SidecarPlanViewController
	holder *sidecarTestHolder[SidecarPlanItem]
}

func newTestPlanApp(t *testing.T, ownerCtx context.Context, source *testPlanSource) *testPlanApp {
	t.Helper()
	vc := newSidecarPlanViewController(ownerCtx, source, testPlanAgent, testPlanRun, defaultSidecarViewSettings(), defaultSidecarPlanSettings())
	self := &testPlanApp{vc: vc, holder: &sidecarTestHolder[SidecarPlanItem]{}}
	self.sidecarTestApp = &sidecarTestApp[SidecarPlanSnapshot]{
		t:         t,
		since:     vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarPlanSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarPlanSnapshot) {
			if snapshot.Items == nil {
				self.holder.rows = nil
				return
			}
			self.holder.apply(t, snapshot.Items.List, snapshot.Items.Rows.getAll(), nil)
		},
	}
	vc.AddListener(self)
	return self
}

func (self *testPlanApp) PlanChanged() {
	self.changed()
}

func (self *testPlanApp) settle() *SidecarPlanSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	snapshot, _ := self.lastSnapshot()
	if snapshot == nil {
		snapshot = self.read()
	}
	self.checkGiven()
	return snapshot
}

// The first and last items held, and how many.
func (self *testPlanApp) held() string {
	self.lock.Lock()
	defer self.lock.Unlock()
	if len(self.holder.rows) == 0 {
		return "none"
	}
	return fmt.Sprintf("%s to %s, %d", self.holder.rows[0].Key, self.holder.rows[len(self.holder.rows)-1].Key, len(self.holder.rows))
}

const testPlanProgress = `"progress":{"kind":"steps","done":1,"failed":0,"skipped":0,"open":1,"total":2,"fraction":0.5,"time_left_s":600}`

func testPlanTwoSteps(revision int64) string {
	return testPlanState(revision, 1, testPlanWork(revision, 1, testPlanStep("a", "done"), testPlanStep("b", "doing")),
		testPlanProgress+`,"activity":{"busy":"working","needs_you":0}`)
}

// A run whose one step has so many items, each done but the first.
func testPlanBatch(revision int64, itemCount int) string {
	step := testPlanStep("batch", "doing", fmt.Sprintf(`"items":{"known":%d,"total":%d,"counts":{"done":%d,"failed":1}}`, itemCount, itemCount, itemCount-1))
	return testPlanState(revision, 1, testPlanWork(revision, 1, step), `"progress":{"kind":"steps","done":0,"failed":0,"skipped":0,"open":1,"total":1}`)
}

func newTestPlanBatchSource(itemCount int) *testPlanSource {
	source := newTestPlanSource(testPlanBatch(1, itemCount))
	source.itemStates = make([]string, itemCount)
	for i := range source.itemStates {
		source.itemStates[i] = SidecarWorkStepDone
	}
	source.itemStates[0] = SidecarWorkStepFailed
	return source
}

func TestPlanIsFollowedOnlyWhileShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource(testPlanTwoSteps(4))
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		connect.AssertEqual(t, SidecarReadLoading, app.settle().Read.State)
		connect.AssertEqual(t, 0, source.followCount)

		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, "a b", testPlanKeys(snapshot.Steps.getAll()))
		connect.AssertEqual(t, []int64{1, 2, 600}, []int64{snapshot.Status.Finished, snapshot.Status.Total, snapshot.Status.TimeLeftSeconds})
		// what an earlier report was is not known, so nothing says what changed
		connect.AssertEqual(t, 0, snapshot.Changes.Len())

		app.vc.Stop()
		app.settle()
		connect.AssertEqual(t, 0, source.openCount)
		app.vc.Start()
		app.settle()
		connect.AssertEqual(t, []int{1, 2}, []int{source.openCount, source.followCount})
	})
}

// A card is one report's change from the report before it, once.
func TestPlanMakesACardOnlyOfReportsInARow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		report := func(revision int64, state string) string {
			return testPlanState(revision, 1, testPlanWork(revision, 1, testPlanStep("a", state)), "")
		}
		source := newTestPlanSource(report(1, "todo"))
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		cards := func() string {
			keys := []string{}
			for _, change := range app.settle().Changes.getAll() {
				keys = append(keys, fmt.Sprintf("%d:%t", change.Revision, change.NewGoal))
			}
			return strings.Join(keys, " ")
		}
		connect.AssertEqual(t, "1:true", cards())
		source.tell(report(2, "doing"))
		connect.AssertEqual(t, "1:true 2:false", cards())
		// the same report again, an older one, and one after a gap
		source.tell(report(2, "doing"))
		source.tell(report(1, "failed"))
		connect.AssertEqual(t, "1:true 2:false", cards())
		source.tell(report(5, "done"))
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarWorkStepDone, snapshot.Steps.Get(0).State)
		connect.AssertEqual(t, 2, snapshot.Changes.Len())
		// a goal cleared is no card, and the one after it is new
		source.tell(testPlanState(6, 1, "null", `"progress":{"kind":"none","open":0}`))
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.HasPlan)
		connect.AssertEqual(t, SidecarWorkKindNoGoal, snapshot.Status.Kind)
		source.tell(report(7, "todo"))
		connect.AssertEqual(t, "1:true 2:false 7:true", cards())
	})
}

// The list of cards is bounded, by the newest.
func TestPlanKeepsTheNewestCards(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource("")
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		sidecarViewSettle()
		for i := range 60 {
			state := "doing"
			if i%2 == 0 {
				state = "todo"
			}
			source.tell(testPlanState(int64(i+1), 1, testPlanWork(int64(i+1), 1, testPlanStep("a", state)), ""))
		}
		changes := app.settle().Changes
		connect.AssertEqual(t, []int64{50, 11, 60}, []int64{int64(changes.Len()), changes.Get(0).Revision, changes.Get(changes.Len() - 1).Revision})
	})
}

// How it ended is said only when the run said it.
func TestPlanSaysHowARunEndedOnlyWhenItIsKnown(t *testing.T) {
	ended := strings.Replace(testPlanTwoSteps(4), `"fraction":0.5`, `"fraction":0.5,"ended":"stopped"`, 1)
	for _, one := range []struct {
		state   string
		final   bool
		outcome string
		unknown bool
	}{
		{ended, true, SidecarWorkOutcomeStopped, false},
		{ended, false, SidecarWorkOutcomeStopped, true},
		{testPlanTwoSteps(4), true, SidecarWorkOutcomeNone, true},
		{"", false, SidecarWorkOutcomeNone, true},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestPlanSource(one.state)
			app := newTestPlanApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			source.tell(fmt.Sprintf(`{"closed":true,"agent":%q,"run":%q,"final_state_available":%t}`, testPlanAgent, testPlanRun, one.final))
			source.tell(testPlanTwoSteps(9))
			snapshot := app.settle()
			connect.AssertEqual(t, one.outcome, snapshot.Status.Outcome)
			connect.AssertEqual(t, []bool{true, one.unknown}, []bool{snapshot.Closed, snapshot.EndUnknown})
			connect.AssertEqual(t, int64(0), snapshot.Status.TimeLeftSeconds)
			if one.state != "" && snapshot.GoalRevision != 1 {
				t.Fatal("the plan it last had is gone")
			}
			// a run that is over is not followed again
			app.vc.Stop()
			app.vc.Start()
			app.settle()
			connect.AssertEqual(t, 1, source.followCount)
		})
	}
}

func TestPlanThatCannotBeReadIsNotAnEmptyOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource("null")
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadFailed, snapshot.Read.State)
		connect.AssertEqual(t, SidecarWorkUnavailable, snapshot.Status.State)
		// one that can stands over a later one that can't
		source.tell(testPlanTwoSteps(4))
		connect.AssertEqual(t, SidecarReadContent, app.settle().Read.State)
		source.tell("null")
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, 2, snapshot.Steps.Len())
		// a retry follows once more, on one subscription
		app.vc.Refresh()
		app.settle()
		connect.AssertEqual(t, []int{1, 2}, []int{source.openCount, source.followCount})
	})
}

func TestPlanOfARunElsewhereIsUnavailable(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource("")
		source.followErr = &sidecarReadError{state: SidecarReadUnavailable}
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, SidecarReadUnavailable, app.settle().Read.State)
	})
}

// A source says that it can't read the plan now, before the first one and after it: the plan
// that came stays, and says that it is not of now. Of a source that was replaced nothing is
// taken.
func TestPlanSaysWhenItCannotBeReadNow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource("")
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, SidecarReadLoading, app.settle().Read.State)
		source.told(nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarPlanNotKnown})
		snapshot := app.settle()
		connect.AssertEqual(t, []string{SidecarReadUnavailable, SidecarPlanNotKnown}, []string{snapshot.Read.State, snapshot.Read.ErrorId})

		source.tell(testPlanTwoSteps(4))
		snapshot = app.settle()
		connect.AssertEqual(t, []string{SidecarReadContent, SidecarStaleNone, ""}, []string{snapshot.Read.State, snapshot.Read.Stale, snapshot.Read.ErrorId})
		source.told(nil, &sidecarReadError{id: SidecarPlanRunNotHere})
		snapshot = app.settle()
		connect.AssertEqual(t, []string{SidecarReadContent, SidecarStaleRefreshFailed}, []string{snapshot.Read.State, snapshot.Read.Stale})
		connect.AssertEqual(t, []bool{true, true}, []bool{snapshot.Read.CanRetry, snapshot.Steps.Len() == 2})

		replaced := source.told
		app.vc.Refresh()
		connect.AssertEqual(t, SidecarStaleNone, app.settle().Read.Stale)
		replaced(nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarPlanRunNotHere})
		snapshot = app.settle()
		connect.AssertEqual(t, []string{SidecarReadContent, SidecarStaleNone}, []string{snapshot.Read.State, snapshot.Read.Stale})
	})
}

// Nothing of a member stays on the screen after they leave.
func TestPlanIsForgottenAsItsMemberLeaves(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(20)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.OpenStep("batch")
		connect.AssertEqual(t, 20, app.settle().Items.List.Count)
		source.change(func(source *testPlanSource) { source.left = true })
		source.tell(testPlanBatch(2, 20))
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadNotAllowed, snapshot.Read.State)
		connect.AssertEqual(t, "", snapshot.Status.Goal)
		connect.AssertEqual(t, 0, snapshot.Steps.Len()+snapshot.Changes.Len()+snapshot.Holds.Len())
		if snapshot.Items != nil {
			t.Fatal("its items stay")
		}
	})
}

// A wait shows once it is a minute old, with no other word of the run.
func TestPlanAWaitsMinutesGoOnWithNoReport(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource(testPlanState(2, 1, testPlanWork(2, 1, testPlanStep("a", "doing")),
			`"activity":{"busy":"waiting","waits":[{"id":1,"cause":"agent","on":"reader","started":"1999-12-31T23:59:50Z","duration_ms":0}]}`))
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		time.Sleep(time.Second)
		synctest.Wait()
		first := app.read().Status.Waits.Len()
		connect.AssertEqual(t, []int{0, 1}, []int{first, app.settle().Status.Waits.Len()})
		connect.AssertEqual(t, 1, source.followCount)
	})
}

func TestPlanStepsItemsAreReadAPageAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(1050)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		if snapshot.Items != nil || len(source.queries()) != 0 {
			t.Fatal("items were read with no step open")
		}
		app.vc.OpenStep("nothing")
		app.vc.OpenStep("batch")
		snapshot = app.settle()
		connect.AssertEqual(t, []string{`{"step":"batch"}`}, source.queries())
		connect.AssertEqual(t, "i000000 to i000099, 100", app.held())
		connect.AssertEqual(t, 1050, snapshot.Items.List.TotalCount)
		connect.AssertEqual(t, []bool{true, false}, []bool{snapshot.Items.List.HasOlder, snapshot.Items.List.HasNewer})

		for range 12 {
			app.vc.LoadNextItems()
			app.settle()
		}
		// to the end, with a bounded window, each page read once
		connect.AssertEqual(t, "i000650 to i001049, 400", app.held())
		connect.AssertEqual(t, 11, len(source.queries()))
		for range 12 {
			app.vc.LoadPreviousItems()
			app.settle()
		}
		connect.AssertEqual(t, "i000000 to i000399, 400", app.held())
	})
}

func TestPlanItemsAreFilteredAndSearchedInTheCore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(300)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.OpenStep("batch")
		app.settle()
		app.vc.SetItemsState(SidecarWorkStepFailed)
		app.vc.SetItemsState("paused")
		snapshot := app.settle()
		connect.AssertEqual(t, "i000000 to i000000, 1", app.held())
		connect.AssertEqual(t, SidecarWorkStepFailed, snapshot.Items.State)

		app.vc.SetItemsState("")
		app.settle()
		before := len(source.queries())
		for _, search := range []string{"2", "29", "299"} {
			app.vc.SetItemsSearch(search)
			time.Sleep(50 * time.Millisecond)
		}
		snapshot = app.settle()
		connect.AssertEqual(t, "i000299 to i000299, 1", app.held())
		// only the last of what was typed was read
		connect.AssertEqual(t, 1, len(source.queries())-before)
		connect.AssertEqual(t, "299", snapshot.Items.Search)
		app.vc.SetItemsSearch("no such")
		connect.AssertEqual(t, SidecarReadEmpty, app.settle().Items.Read.State)
	})
}

func testPlanCells(snapshot *SidecarPlanSnapshot) string {
	cells := []string{}
	for _, cell := range snapshot.Items.Cells.getAll() {
		cells = append(cells, fmt.Sprintf("%s %d", cell.State, cell.Count))
	}
	return strings.Join(cells, ", ")
}

// The strip is the whole of the list in as many cells as fit, and a cell opens
// its own items.
func TestPlanACellOpensItsItems(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(1000)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.vc.SetItemsCellCount(3)
		app.settle()
		app.vc.OpenStep("batch")
		snapshot := app.settle()
		connect.AssertEqual(t, []string{`{"cells":3,"step":"batch"}`}, source.queries())
		connect.AssertEqual(t, "failed 333, done 333, done 334", testPlanCells(snapshot))
		connect.AssertEqual(t, int64(-1), snapshot.Items.Cell)
		connect.AssertEqual(t, 1000, snapshot.Items.List.TotalCount)

		app.vc.SetItemsCell(1)
		app.vc.SetItemsCell(3)
		snapshot = app.settle()
		connect.AssertEqual(t, int64(1), snapshot.Items.Cell)
		connect.AssertEqual(t, "i000333 to i000432, 100", app.held())
		connect.AssertEqual(t, 333, snapshot.Items.List.TotalCount)
		connect.AssertEqual(t, []bool{true, false}, []bool{snapshot.Items.List.HasOlder, snapshot.Items.List.HasNewer})
		for range 5 {
			app.vc.LoadNextItems()
			snapshot = app.settle()
		}
		// to the cell's own end
		connect.AssertEqual(t, "i000333 to i000665, 333", app.held())
		connect.AssertEqual(t, false, snapshot.Items.List.HasOlder)
		connect.AssertEqual(t, "failed 333, done 333, done 334", testPlanCells(snapshot))

		app.vc.SetItemsCell(-1)
		connect.AssertEqual(t, int64(-1), app.settle().Items.Cell)
		connect.AssertEqual(t, "i000000 to i000099, 100", app.held())

		// a filter has cells of its own, and none of them open
		app.vc.SetItemsCell(2)
		app.settle()
		app.vc.SetItemsState(SidecarWorkStepFailed)
		snapshot = app.settle()
		connect.AssertEqual(t, "failed 1", testPlanCells(snapshot))
		connect.AssertEqual(t, int64(-1), snapshot.Items.Cell)
		app.vc.CloseStep()
		app.settle()
		app.vc.OpenStep("batch")
		connect.AssertEqual(t, "failed 333, done 333, done 334", testPlanCells(app.settle()))
	})
}

// The open cell stays the same part of the list as the list changes, and a strip
// laid out again keeps the list's place.
func TestPlanCellsFollowTheList(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(250)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.vc.SetItemsCellCount(5)
		app.settle()
		app.vc.OpenStep("batch")
		app.settle()
		app.vc.SetItemsCell(2)
		app.settle()
		source.change(func(source *testPlanSource) {
			source.listRevision = 2
			source.itemStates[120] = SidecarWorkStepFailed
		})
		source.tell(strings.Replace(testPlanBatch(2, 250), `"done":249,"failed":1`, `"done":248,"failed":2`, 1))
		snapshot := app.settle()
		connect.AssertEqual(t, "failed 50, done 50, failed 50, done 50, done 50", testPlanCells(snapshot))
		connect.AssertEqual(t, int64(2), snapshot.Items.Cell)
		connect.AssertEqual(t, "i000100 to i000149, 50", app.held())
		connect.AssertEqual(t, SidecarWorkStepFailed, app.holder.rows[20].State)

		// other cells: the one that was open is none of them
		app.vc.SetItemsCellCount(2)
		snapshot = app.settle()
		connect.AssertEqual(t, "failed 125, done 125", testPlanCells(snapshot))
		connect.AssertEqual(t, int64(-1), snapshot.Items.Cell)
		app.vc.LoadNextItems()
		app.settle()
		connect.AssertEqual(t, "i000000 to i000199, 200", app.held())
		app.vc.SetItemsCellCount(1)
		connect.AssertEqual(t, "failed 250", testPlanCells(app.settle()))
		if held := app.held(); held != "i000000 to i000249, 250" && held != "i000000 to i000199, 200" {
			t.Fatalf("the list lost its place: %s", held)
		}
	})
}

// An older daemon shows its items with no strip, and is asked for one once.
func TestPlanItemsOfAnOlderDaemonHaveNoCells(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(20)
		source.noCells = true
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.vc.SetItemsCellCount(5)
		app.settle()
		app.vc.OpenStep("batch")
		snapshot := app.settle()
		connect.AssertEqual(t, "i000000 to i000019, 20", app.held())
		connect.AssertEqual(t, 0, snapshot.Items.Cells.Len())
		app.vc.SetItemsState(SidecarWorkStepFailed)
		app.settle()
		connect.AssertEqual(t, []string{`{"cells":5,"step":"batch"}`, `{"step":"batch"}`, `{"state":"failed","step":"batch"}`}, source.queries())
	})
}

// A report can change the list, and its old cursors with it.
func TestPlanItemsAreReadAgainAsTheListChanges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(250)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.OpenStep("batch")
		app.settle()
		// the list changes with no report, so the next page's cursor is refused
		source.change(func(source *testPlanSource) { source.listRevision = 1 })
		app.vc.LoadNextItems()
		snapshot := app.settle()
		connect.AssertEqual(t, "i000000 to i000199, 200", app.held())
		connect.AssertEqual(t, SidecarListIdle, snapshot.Items.List.Older)

		source.change(func(source *testPlanSource) {
			source.listRevision = 2
			source.itemStates[3] = SidecarWorkStepFailed
		})
		source.tell(strings.Replace(testPlanBatch(2, 250), `"done":249,"failed":1`, `"done":248,"failed":2`, 1))
		app.settle()
		connect.AssertEqual(t, "i000000 to i000199, 200", app.held())
		connect.AssertEqual(t, SidecarWorkStepFailed, app.holder.rows[3].State)
	})
}

// Another goal can have a step of the same id, whose items are not these.
func TestPlanAnotherGoalClosesTheOpenStep(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(20)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.OpenStep("batch")
		app.settle()
		source.tell(strings.Replace(testPlanBatch(2, 20), `"goal_revision":1`, `"goal_revision":2`, 1))
		if app.settle().Items != nil {
			t.Fatal("the step of the goal before stays open")
		}
	})
}

func TestPlanItemsOnAnotherDeviceSayWhere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(20)
		source.itemsErr = &sidecarReadError{state: SidecarReadUnavailable, id: sidecarPlanItemsElsewhere}
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.OpenStep("batch")
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.Items.Elsewhere)
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.Items.Read.State)
		// the step's own counts stand
		connect.AssertEqual(t, int64(1), snapshot.Steps.Get(0).Items.Failed)
		connect.AssertEqual(t, 1, len(source.queries()))
	})
}

// A page that contradicts itself is a failure, not a shorter list.
func TestPlanItemsThatContradictThemselvesAreRefused(t *testing.T) {
	summary := `"summary":{"known":2,"total":2,"counts":{"done":1,"failed":1}}`
	item := func(id string, state string) string {
		return fmt.Sprintf(`{"id":%q,"name":"Item","state":%q}`, id, state)
	}
	for name, page := range map[string]string{
		"nothing":               `null`,
		"no summary":            `{"items":[]}`,
		"counts that are not":   `{"summary":{"known":3,"total":3,"counts":{"done":1}},"items":[]}`,
		"an item twice":         `{` + summary + `,"items":[` + item("a", "done") + `,` + item("a", "failed") + `]}`,
		"out of order":          `{` + summary + `,"items":[` + item("b", "done") + `,` + item("a", "failed") + `]}`,
		"a state not counted":   `{` + summary + `,"items":[` + item("a", "todo") + `]}`,
		"an item with no name":  `{` + summary + `,"items":[{"id":"a","state":"done"}]}`,
		"a cursor to nothing":   `{` + summary + `,"items":[],"cursor":"one"}`,
		"a cursor to this page": `{` + summary + `,"items":[` + item("c", "done") + `],"cursor":"here"}`,
	} {
		query := &sidecarPlanItemsQuery{goalRevision: 1, step: "batch"}
		source := &sidecarPlanItemsSource{source: testPlanPage(page)}
		_, err := source.readAt(context.Background(), query, sidecarPlanItemsPage{cursor: "here", after: "0"})
		if err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	page := `{` + summary + `,"items":[` + item("a", "done") + `,` + item("b", "failed") + `]}`
	source := &sidecarPlanItemsSource{source: testPlanPage(page)}
	if answer, err := source.readAt(context.Background(), &sidecarPlanItemsQuery{step: "batch"}, sidecarPlanItemsPage{}); err != nil || len(answer.items) != 2 || answer.count != 2 {
		t.Fatalf("%v %v", answer, err)
	}
	for name, cells := range map[string]string{
		"cells of more items":       `[{"state":"done","count":2},{"state":"failed","count":1,"cursor":"one"}]`,
		"a cell of nothing":         `[{"state":"done","count":2},{"state":"failed","count":0,"cursor":"one"}]`,
		"a cell of no counted item": `[{"state":"todo","count":2}]`,
		"two cells of one start":    `[{"state":"done","count":1},{"state":"failed","count":1}]`,
		"cells that are not":        `[1]`,
	} {
		source := &sidecarPlanItemsSource{source: testPlanPage(strings.TrimSuffix(page, "}") + `,"cells":` + cells + `}`)}
		if _, err := source.readAt(context.Background(), &sidecarPlanItemsQuery{step: "batch", cellCount: 2}, sidecarPlanItemsPage{}); err == nil {
			t.Errorf("%s were taken", name)
		}
	}
	// the cell says it has more items than the list
	if _, err := source.readAt(context.Background(), &sidecarPlanItemsQuery{step: "batch"}, sidecarPlanItemsPage{left: 3}); err == nil {
		t.Error("a cell cut short was taken")
	}
	if _, err := source.readAt(context.Background(), &sidecarPlanItemsQuery{step: "batch", state: "failed"}, sidecarPlanItemsPage{}); err == nil {
		t.Fatal("items of another state were taken")
	}
}

// A source of one page of items and nothing else.
type testPlanPage string

func (self testPlanPage) current() bool {
	return true
}

func (self testPlanPage) follow(told func(encoded []byte, err error)) (Sub, error) {
	return nil, errors.New("not this source")
}

func (self testPlanPage) items(ctx context.Context, goalRevision int64, query []byte) ([]byte, error) {
	return []byte(self), nil
}

func (self testPlanPage) earlierGoals(ctx context.Context, before int64) ([]byte, error) {
	return nil, errors.New("not this source")
}

func TestPlanEarlierGoalsAreReadOnePageAtATap(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		goal := func(revision int) string {
			return fmt.Sprintf(`{"goal":"Goal %d","goal_revision":%d,"closed_at":"2026-11-30T12:00:00Z","counts":{"done":1}}`, revision, revision)
		}
		source := newTestPlanSource(testPlanTwoSteps(9))
		source.earlierPages[0] = `{"goals":[` + goal(7) + `,` + goal(5) + `],"next_before":5}`
		source.earlierPages[5] = `{"goals":[` + goal(2) + `]}`
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, true, app.settle().HasEarlier)
		connect.AssertEqual(t, 0, len(source.earlierReads))
		app.vc.LoadEarlier()
		app.vc.LoadEarlier()
		connect.AssertEqual(t, 2, app.settle().EarlierGoals.Len())

		source.change(func(source *testPlanSource) { source.earlierErr = errors.New("gone") })
		app.vc.LoadEarlier()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarListFailed, snapshot.EarlierRead)
		connect.AssertEqual(t, 2, snapshot.EarlierGoals.Len())
		source.change(func(source *testPlanSource) { source.earlierErr = nil })
		app.vc.LoadEarlier()
		snapshot = app.settle()
		connect.AssertEqual(t, []bool{false, true}, []bool{snapshot.HasEarlier, snapshot.EarlierRead == SidecarListIdle})
		connect.AssertEqual(t, "Goal 2", snapshot.EarlierGoals.Get(2).Goal)
		app.vc.LoadEarlier()
		app.settle()
		connect.AssertEqual(t, []int64{0, 5, 5}, source.earlierReads)
	})
}
