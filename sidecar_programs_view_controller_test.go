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

// A program list a test holds, and what the controller asked of it. Safe for
// concurrent use.
type testProgramsSource struct {
	stateLock sync.Mutex
	// each program's row as the core's JSON has it, by section, and its status
	rows     map[string][]map[string]any
	statuses map[string]map[string]any
	external []map[string]any
	partial  bool
	left     bool
	err      error
	// how long a read or an act takes, and what an act answers
	delay     time.Duration
	actErr    error
	followErr error

	readCount   int
	followCount int
	openCount   int
	acts        []string
	listed      func(encoded []byte)
	heard       func(encoded []byte)
}

func testProgramId(i int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
}

func newTestProgramsSource() *testProgramsSource {
	return &testProgramsSource{
		rows:     map[string][]map[string]any{},
		statuses: map[string]map[string]any{},
	}
}

// Adds program i, at work when it is in running.
func (self *testProgramsSource) add(section string, i int, name string) {
	running := 0
	if section == "running" {
		running = 1
	}
	self.rows[section] = append(self.rows[section], map[string]any{
		"id": testProgramId(i), "name": name, "kind": "prompt", "trusted": true, "agents_running": running, "agents_total": 1,
	})
	if running == 1 {
		self.statuses[testProgramId(i)] = testStatusOf(i, "working")
	} else {
		self.statuses[testProgramId(i)] = map[string]any{"v": 1, "program": testProgramId(i), "run": nil}
	}
}

func testStatusOf(i int, busy string) map[string]any {
	return map[string]any{
		"v": 1, "program": testProgramId(i), "run": testWorkRunId, "runs_running": 1, "busy": busy, "needs_you": 0,
		"last_active": time.Now().UTC().Format(time.RFC3339Nano),
		"progress":    map[string]any{"kind": "none", "goal": nil, "open": 1},
	}
}

func (self *testProgramsSource) change(change func(source *testProgramsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testProgramsSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testProgramsSource) encodeWithLock(withStatus bool) []byte {
	view := map[string]any{"external": self.external}
	for section, rows := range self.rows {
		encoded := []map[string]any{}
		for _, row := range rows {
			one := map[string]any{}
			for name, value := range row {
				one[name] = value
			}
			if status := self.statuses[row["id"].(string)]; withStatus && status != nil {
				one["status"] = status
			}
			encoded = append(encoded, one)
		}
		view[section] = encoded
	}
	if self.partial {
		view["unavailable"] = []map[string]any{{"source": "agents", "reason": "unavailable"}}
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		panic(err)
	}
	return encoded
}

func (self *testProgramsSource) list(ctx context.Context) ([]byte, error) {
	// what the core holds as it is asked, which can be old by the time it answers
	encoded, delay, err := func() ([]byte, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.readCount += 1
		return self.encodeWithLock(true), self.delay, self.err
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	return encoded, err
}

func (self *testProgramsSource) follow(listed func(encoded []byte), heard func(encoded []byte)) (Sub, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.followCount += 1
	if self.followErr != nil {
		return nil, self.followErr
	}
	self.openCount += 1
	self.listed = listed
	self.heard = heard
	return newSub(func() {
		self.change(func(source *testProgramsSource) {
			source.openCount -= 1
		})
	}), nil
}

// Tells the list as it is now, as the core does at a change of it.
func (self *testProgramsSource) tellList() {
	encoded, listed := func() ([]byte, func(encoded []byte)) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.encodeWithLock(false), self.listed
	}()
	listed(encoded)
}

func (self *testProgramsSource) tellStatus(status map[string]any) {
	encoded, err := json.Marshal(status)
	if err != nil {
		panic(err)
	}
	heard := func() func(encoded []byte) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.heard
	}()
	heard(encoded)
}

func (self *testProgramsSource) act(ctx context.Context, act string) error {
	delay, err := func() (time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.acts = append(self.acts, act)
		return self.delay, self.actErr
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return waitErr
	}
	return err
}

func (self *testProgramsSource) favorite(ctx context.Context, programId string, favorite bool) error {
	return self.act(ctx, fmt.Sprintf("favorite %s %t", programId, favorite))
}

func (self *testProgramsSource) stop(ctx context.Context, programId string) error {
	return self.act(ctx, "stop "+programId)
}

// An app that shows the program list, with the rows it holds.
type testProgramsApp struct {
	*sidecarTestApp[SidecarProgramsSnapshot]
	vc     *SidecarProgramsViewController
	holder *sidecarTestHolder[SidecarProgramRow]
}

func newTestProgramsApp(t *testing.T, ownerCtx context.Context, source *testProgramsSource) *testProgramsApp {
	t.Helper()
	vc := newSidecarProgramsViewController(ownerCtx, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
	self := &testProgramsApp{vc: vc, holder: &sidecarTestHolder[SidecarProgramRow]{}}
	self.sidecarTestApp = &sidecarTestApp[SidecarProgramsSnapshot]{
		t:         t,
		since:     vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarProgramsSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarProgramsSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	vc.AddListener(self)
	return self
}

func (self *testProgramsApp) ProgramsChanged() {
	self.changed()
}

// Lets everything settle, and gives what the app then holds.
func (self *testProgramsApp) settle() *SidecarProgramsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	snapshot, _ := self.lastSnapshot()
	if snapshot == nil {
		snapshot = self.read()
	}
	self.checkGiven()
	return snapshot
}

func (self *testProgramsApp) names() string {
	self.lock.Lock()
	defer self.lock.Unlock()
	names := []string{}
	for _, row := range self.holder.rows {
		names = append(names, row.Group+":"+row.Name)
	}
	return strings.Join(names, " ")
}

func (self *testProgramsApp) row(i int) *SidecarProgramRow {
	self.t.Helper()
	self.lock.Lock()
	defer self.lock.Unlock()
	at := slices.IndexFunc(self.holder.rows, func(row *SidecarProgramRow) bool { return row.Key == testProgramId(i) })
	if at < 0 {
		self.t.Fatalf("program %d is not shown", i)
	}
	return self.holder.rows[at]
}

func TestProgramsReadNothingUntilShownThenTheListWithItsStatuses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("running", 1, "Repo migration")
		source.add("favorites", 2, "Weekly report")
		source.add("all", 1, "Repo migration")
		source.add("all", 3, "Nightly review")
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadLoading, snapshot.Read.State)
		connect.AssertEqual(t, 0, source.readCount+source.followCount)

		source.statuses[testProgramId(1)] = testStatusOf(1, "working")
		app.vc.Start()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, 1, source.readCount)
		connect.AssertEqual(t, "running:Repo migration favorites:Weekly report other:Nightly review", app.names())
		connect.AssertEqual(t, 3, snapshot.Count)
		connect.AssertEqual(t, SidecarSizeSmall, snapshot.Size)
		connect.AssertEqual(t, SidecarWorkActivityWorking, app.row(1).Status.Activity)
		connect.AssertEqual(t, SidecarWorkNoRuns, app.row(2).Status.State)

		app.vc.Stop()
		app.settle()
		connect.AssertEqual(t, 0, source.openCount)
		app.vc.Start()
		app.settle()
		connect.AssertEqual(t, 1, source.openCount)
		connect.AssertEqual(t, 2, source.readCount)
	})
}

func TestProgramsShowNoneOnlyWhenThereAreNone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, SidecarReadEmpty, app.settle().Read.State)
		// an agent of no program is something to show
		source.change(func(source *testProgramsSource) {
			source.external = []map[string]any{{"name": "ur.claude.1", "running": true}}
		})
		app.vc.Refresh()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, "ur.claude.1", snapshot.External.Get(0).Name)
	})
}

func TestProgramsAFailedFirstReadIsFailedAndALaterOneKeepsTheList(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("favorites", 1, "Weekly report")
		source.err = errors.New("refused")
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadFailed, snapshot.Read.State)
		connect.AssertEqual(t, true, snapshot.Read.CanRetry)

		source.change(func(source *testProgramsSource) { source.err = nil })
		app.vc.Refresh()
		connect.AssertEqual(t, SidecarReadContent, app.settle().Read.State)

		source.change(func(source *testProgramsSource) { source.err = &sidecarReadError{offline: true} })
		app.vc.Refresh()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, SidecarStaleOffline, snapshot.Read.Stale)
		connect.AssertEqual(t, "favorites:Weekly report", app.names())

		// a surface that is gone takes what was held with it
		source.change(func(source *testProgramsSource) { source.err = &sidecarReadError{state: SidecarReadUnavailable} })
		app.vc.Refresh()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.Read.State)
		connect.AssertEqual(t, "", app.names())
		connect.AssertEqual(t, 0, snapshot.Count)
	})
}

func TestProgramsAReadNeverReplacesWhatWasHeardAfterItWasAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("running", 1, "Repo migration")
		source.delay = 10 * time.Second
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		time.Sleep(time.Second)
		// while the read is out, one program goes idle and another comes
		source.tellStatus(testStatusOf(1, "idle"))
		source.change(func(source *testProgramsSource) { source.add("favorites", 2, "Weekly report") })
		source.tellList()
		app.settle()
		connect.AssertEqual(t, "running:Repo migration favorites:Weekly report", app.names())
		connect.AssertEqual(t, SidecarWorkActivityIdle, app.row(1).Status.Activity)
		// the new one's status was in no answer yet
		connect.AssertEqual(t, SidecarWorkLoading, app.row(2).Status.State)

		// a read asked for later stands over it
		app.vc.Refresh()
		app.settle()
		connect.AssertEqual(t, SidecarWorkActivityWorking, app.row(1).Status.Activity)
		connect.AssertEqual(t, SidecarWorkNoRuns, app.row(2).Status.State)
	})
}

func TestProgramsALiveListKeepsEachStatusAndForgetsWhatWent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("running", 1, "Repo migration")
		source.add("favorites", 2, "Weekly report")
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.change(func(source *testProgramsSource) {
			source.rows["running"][0]["name"] = "Repo migration 2"
			source.rows["favorites"] = nil
		})
		source.tellList()
		app.settle()
		connect.AssertEqual(t, "running:Repo migration 2", app.names())
		connect.AssertEqual(t, SidecarWorkActivityWorking, app.row(1).Status.Activity)
		connect.AssertEqual(t, 1, source.readCount)

		source.change(func(source *testProgramsSource) { source.add("favorites", 2, "Weekly report") })
		source.tellList()
		app.settle()
		connect.AssertEqual(t, SidecarWorkLoading, app.row(2).Status.State)
	})
}

func TestProgramsStatusesThatCannotStartAreUnavailableUntilRefresh(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("running", 1, "Repo migration")
		source.followErr = errors.New("no feed")
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.StatusFailed)
		connect.AssertEqual(t, SidecarWorkUnavailable, app.row(1).Status.State)

		source.change(func(source *testProgramsSource) { source.followErr = nil })
		app.vc.Refresh()
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.StatusFailed)
		connect.AssertEqual(t, SidecarWorkActivityWorking, app.row(1).Status.Activity)
		connect.AssertEqual(t, 1, source.openCount)
	})
}

func TestProgramsShowNothingOfAMemberWhoLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("running", 1, "Repo migration")
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.change(func(source *testProgramsSource) { source.left = true })
		snapshot := app.read()
		connect.AssertEqual(t, SidecarReadNotAllowed, snapshot.Read.State)
		connect.AssertEqual(t, "", app.names())
		connect.AssertEqual(t, 0, snapshot.Count+snapshot.Groups.Len())
		app.vc.StopProgram(testProgramId(1))
		app.vc.Refresh()
		app.settle()
		connect.AssertEqual(t, 0, len(source.acts))
		connect.AssertEqual(t, 1, source.readCount)
	})
}

func TestProgramsAWaitShowsAfterItsFirstMinuteWithNoWord(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("running", 1, "Repo migration")
		status := testStatusOf(1, "waiting")
		status["waits"] = []map[string]any{{
			"id": 1, "phase": "start", "row": "K-1", "cause": "job", "on": "a build", "holds": "call", "run": testWorkRunId,
			"started": time.Now().UTC().Format(time.RFC3339Nano), "duration_ms": 0,
		}}
		source.statuses[testProgramId(1)] = status
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		time.Sleep(50 * time.Second)
		connect.AssertEqual(t, 0, app.row(1).Status.Waits.Len())
		time.Sleep(11 * time.Second)
		connect.AssertEqual(t, 1, app.row(1).Status.Waits.Len())
		connect.AssertEqual(t, 1, source.readCount)
	})
}

func TestProgramsAFavoriteShowsAtOnceAndGoesBackIfItFails(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("recent", 1, "Weekly report")
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.change(func(source *testProgramsSource) {
			source.delay = 5 * time.Second
			source.actErr = errors.New("refused")
		})
		app.vc.SetFavorite(testProgramId(1), true)
		app.vc.SetFavorite(testProgramId(1), true)
		time.Sleep(time.Second)
		row := app.row(1)
		connect.AssertEqual(t, true, row.Favorite)
		connect.AssertEqual(t, SidecarProgramActFavorite, row.Making)
		app.settle()
		row = app.row(1)
		connect.AssertEqual(t, false, row.Favorite)
		connect.AssertEqual(t, SidecarProgramActFavorite, row.Failed)
		// never made again by itself
		connect.AssertEqual(t, 1, len(source.acts))

		source.change(func(source *testProgramsSource) { source.actErr = nil })
		app.vc.SetFavorite(testProgramId(1), true)
		time.Sleep(6 * time.Second)
		row = app.row(1)
		if !row.Favorite || row.Making != "" || row.Failed != "" || len(source.acts) != 2 {
			t.Fatalf("%+v %v", row, source.acts)
		}
	})
}

func TestProgramsAStopIsSentOnceAndShowsUntilTheListSaysSo(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		source.add("running", 1, "Repo migration")
		source.add("recent", 2, "Weekly report")
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		source.change(func(source *testProgramsSource) { source.delay = 5 * time.Second })
		app.vc.StopProgram(testProgramId(1))
		app.vc.StopProgram(testProgramId(1))
		// nothing of it runs, and no such program
		app.vc.StopProgram(testProgramId(2))
		app.vc.StopProgram(testProgramId(9))
		time.Sleep(7 * time.Second)
		// it was made, and the list that says so is being read
		connect.AssertEqual(t, SidecarProgramActStop, app.row(1).Making)
		app.settle()
		connect.AssertEqual(t, "", app.row(1).Making)
		connect.AssertEqual(t, []string{"stop " + testProgramId(1)}, source.acts)
	})
}

func TestProgramsOverADozenAreGroupedByWhatNeedsAttention(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		for i := range 13 {
			source.add("running", i+1, fmt.Sprintf("p%02d", i+1))
		}
		source.statuses[testProgramId(9)]["needs_you"] = 1
		source.statuses[testProgramId(4)] = testStatusOf(4, "idle")
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSizeMedium, snapshot.Size)
		connect.AssertEqual(t, SidecarProgramGroupingActivity, snapshot.Grouping)
		connect.AssertEqual(t, false, snapshot.CanSearch)
		groups := []SidecarProgramGroup{}
		for _, group := range snapshot.Groups.getAll() {
			groups = append(groups, *group)
		}
		connect.AssertEqual(t, []SidecarProgramGroup{
			{Id: SidecarProgramNeedsYou, Count: 1, Urgent: true}, {Id: SidecarProgramActive, Count: 11}, {Id: SidecarProgramIdle, Count: 1},
		}, groups)
		if names := app.names(); !strings.HasPrefix(names, "needs_you:p09 active:p01") || !strings.HasSuffix(names, "active:p13 idle:p04") {
			t.Fatal(names)
		}

		// a status moves its row alone
		held := app.row(1)
		waits := testStatusOf(4, "waiting")
		waits["needs_you"] = 1
		source.tellStatus(waits)
		snapshot = app.settle()
		if !strings.HasPrefix(app.names(), "needs_you:p04 needs_you:p09 active:p01") || app.row(1) != held {
			t.Fatal(app.names())
		}
		connect.AssertEqual(t, 1, snapshot.Rows.Len())
		connect.AssertEqual(t, 2, snapshot.Groups.Len())

		// a dozen again: the sections
		source.change(func(source *testProgramsSource) { source.rows["running"] = source.rows["running"][:12] })
		source.tellList()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarProgramGroupingSection, snapshot.Grouping)
		if !strings.HasPrefix(app.names(), "running:p01 running:p02") {
			t.Fatal(app.names())
		}
	})
}

// A narrow window folds the groups of such a list, so it holds each group's rows.
func TestProgramsUpToAHundredComeWhole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		for i := range 100 {
			source.add("all", i+1, fmt.Sprintf("p%03d", i+1))
		}
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSizeMedium, snapshot.Size)
		if snapshot.List.Count != 100 || snapshot.List.HasOlder {
			t.Fatalf("%+v", snapshot.List)
		}
	})
}

func TestProgramsSearchAndFiltersFindAmongAllOfThem(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramsSource()
		for i := range 600 {
			section := "all"
			if i < 120 {
				section = "running"
			}
			source.add(section, i+1, fmt.Sprintf("p%04d", i+1))
		}
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSizeLarge, snapshot.Size)
		connect.AssertEqual(t, true, snapshot.CanSearch)
		connect.AssertEqual(t, 600, snapshot.Found)
		if snapshot.List.Count != 50 || !snapshot.List.HasOlder {
			t.Fatalf("%+v", snapshot.List)
		}

		// one that is far beyond the window
		app.vc.SetSearch("P0555")
		snapshot = app.settle()
		connect.AssertEqual(t, "not_running:p0555", app.names())
		connect.AssertEqual(t, 600, snapshot.Count)
		connect.AssertEqual(t, 1, snapshot.Found)

		app.vc.SetSearch("")
		app.vc.SetFilter(SidecarProgramNotRunning, "", "")
		snapshot = app.settle()
		connect.AssertEqual(t, 480, snapshot.Found)
		// the other groups keep their counts beside the filter
		connect.AssertEqual(t, 2, snapshot.Groups.Len())
		connect.AssertEqual(t, 120, snapshot.Groups.Get(0).Count)

		// one that begins to work leaves the filter
		source.tellStatus(testStatusOf(600, "working"))
		snapshot = app.settle()
		connect.AssertEqual(t, 479, snapshot.Found)
		connect.AssertEqual(t, 121, snapshot.Groups.Get(0).Count)

		app.vc.SetSearch("nothing has this")
		snapshot = app.settle()
		connect.AssertEqual(t, 0, snapshot.Found)
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, "nothing has this", snapshot.Search)

		// to the end of the list and back, a window at a time
		app.vc.SetSearch("")
		app.vc.SetFilter("", "", "")
		app.settle()
		for range 20 {
			app.vc.LoadOlder()
			app.settle()
		}
		connect.AssertEqual(t, true, strings.HasSuffix(app.names(), "not_running:p0599"))
		for range 20 {
			app.vc.LoadNewer()
			app.settle()
		}
		connect.AssertEqual(t, true, strings.HasPrefix(app.names(), "active:p0001"))
	})
}
