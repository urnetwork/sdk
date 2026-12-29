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
	"github.com/urnetwork/sidecar"
)

const (
	testProgramVersion = "00000000-0000-4000-8000-000000000102"
	testProgramRunId   = "00000000-0000-4000-8000-000000000103"
)

// The page ProgramActionsTest had: an untrusted import at work, with a run that
// waits for the person.
func testProgramPage() map[string]any {
	return map[string]any{
		"program": map[string]any{
			"id": testProgramId(1), "name": "Report", "kind": "imported", "trusted": false, "agents_running": 1, "agents_total": 1, "favorite": false,
		},
		"entry":   "writer",
		"actions": []string{"favorite", "stop", "run", "export", "share", "trust"},
		"nodes": []any{
			map[string]any{"name": "writer", "role": "Writes", "model": "claude", "state": "working", "running": true, "place": map[string]any{"kind": "this_device", "running": 1}},
			map[string]any{"name": "reader", "running": false},
		},
		"edges": []any{
			map[string]any{"from": "writer", "to": "reader", "kind": "messages"},
			map[string]any{"from": "writer", "to": "someone", "kind": "messages"},
		},
		"inputs": []any{map[string]any{"name": "topic", "kind": "text", "prompt": "What about?"}, map[string]any{"name": "day", "kind": "date", "prompt": "Which day?"}},
		"runs": []any{map[string]any{
			"run_id": testProgramRunId, "entry": "writer", "running": true, "needs_you": 2, "started": "2026-12-22T09:00:00Z", "agents": []string{"writer"},
			"progress": map[string]any{"kind": "none"}, "spend_window_nano_usd": 7,
		}},
		"pick": map[string]any{"version": testProgramVersion, "task": "files", "id": "small+mentor:large", "single_attempt": false},
		"problems": []any{
			map[string]any{"id": strings.Repeat("0", 31) + "1", "kind": "problem", "message": testProgramId(1), "state": "open", "title": "No tools", "why": "No compiler",
				"problemRunIds": []string{testProgramRunId, testProgramVersion, testProgramVersion}},
			map[string]any{"id": strings.Repeat("0", 31) + "1", "kind": "problem", "message": testProgramId(1), "state": "open"},
			map[string]any{"id": strings.Repeat("0", 31) + "2", "kind": "problem", "message": testProgramVersion, "state": "open"},
			map[string]any{"id": strings.Repeat("0", 31) + "3", "kind": "problem", "message": testProgramId(1), "state": "finished"},
		},
		"shares": []any{
			map[string]any{"program_id": testProgramId(1), "share_id": "s1", "host": "studio", "audience": "anyone", "audience_now": "team", "warning": "none"},
			map[string]any{"program_id": testProgramVersion, "share_id": "s2", "host": "studio"},
		},
		"deadline_seconds": 600, "open_ended": false,
		"status": testProgramRunStatus(2),
	}
}

func testProgramRunStatus(needsYou int) map[string]any {
	return map[string]any{
		"program": testProgramId(1), "v": 1, "run": testProgramRunId, "runs_running": 1, "busy": "working", "needs_you": needsYou,
		"progress": map[string]any{"kind": "none", "agents_running": 1},
	}
}

func testProgramRefine(on bool, review string) string {
	return fmt.Sprintf(`{"program":%q,"enabled":%t,"model":"large","label":"A1","disclosure":"The provider could see the run.",`+
		`"terms":"harness2_estimate_v1","cost":"About 6 to 8 times a run's tokens.","approval":"It asks before every outward act.","review":%q}`, testProgramId(1), on, review)
}

// A program a test shows and changes. Safe for concurrent use.
type testProgramSource struct {
	stateLock sync.Mutex
	left      bool
	pageNow   map[string]any
	pageErr   error
	// what the next acts come to
	actErr   error
	actDelay time.Duration
	trusted  string
	refined  func(on bool, review string) string
	followed bool
	heard    func(encoded []byte)
	changed  func()
	// the device in hand, and the person's devices' names, read as often as namesCount says
	device     string
	names      map[string]string
	namesCount int
	// "Tell me when it finishes", and a core that doesn't have it
	notifiesNow bool
	notifiesErr error
	// the enclaves a run can be asked for
	placesNow []*SidecarProgramRunPlace
	placesErr error
	// closed once the page of the tiers is accepted, nil for never
	tiers chan struct{}

	pageCount int
	calls     []string
}

func newTestProgramSource() *testProgramSource {
	return &testProgramSource{
		pageNow: testProgramPage(),
		trusted: fmt.Sprintf(`{"program_id":%q,"version":%q,"trusted":false,"agents":[{"name":"writer","role":"Writes","model":"claude","instructions":"Write it.\u200b"}]}`,
			testProgramId(1), testProgramVersion),
		refined: testProgramRefine,
	}
}

func (self *testProgramSource) set(set func(source *testProgramSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testProgramSource) called() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.calls)
}

func (self *testProgramSource) pages() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pageCount
}

func (self *testProgramSource) tell(status map[string]any) {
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

func (self *testProgramSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testProgramSource) page(ctx context.Context) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pageCount += 1
	if self.pageErr != nil {
		return nil, self.pageErr
	}
	return json.Marshal(self.pageNow)
}

func (self *testProgramSource) deviceId() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.device
}

func (self *testProgramSource) deviceNames(ctx context.Context) map[string]string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.namesCount += 1
	return self.names
}

func (self *testProgramSource) follow(changed func(), heard func(encoded []byte)) (Sub, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changed = changed
	self.heard = heard
	self.followed = true
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.followed = false
	}), nil
}

func (self *testProgramSource) checks(ctx context.Context) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "checks")
	page := testTemplateChecks()
	page["program_id"] = testProgramId(1)
	return json.Marshal(page)
}

func (self *testProgramSource) notifies(ctx context.Context) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.notifiesNow, self.notifiesErr
}

func (self *testProgramSource) setNotifies(ctx context.Context, notifies bool) (bool, error) {
	if err := self.act(fmt.Sprintf("notify %t", notifies)); err != nil {
		return false, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.notifiesNow = notifies
	return notifies, nil
}

func (self *testProgramSource) act(call string) error {
	delay, err := func() (time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, call)
		return self.actDelay, self.actErr
	}()
	time.Sleep(delay)
	return err
}

func (self *testProgramSource) favorite(ctx context.Context, favorite bool) error {
	return self.act(fmt.Sprintf("favorite %t", favorite))
}

func (self *testProgramSource) stop(ctx context.Context) error {
	return self.act("stop")
}

func (self *testProgramSource) keep(ctx context.Context, version string, planModels map[string]string) error {
	encoded, err := json.Marshal(planModels)
	if err != nil {
		return err
	}
	return self.act("keep " + version + " " + string(encoded))
}

func (self *testProgramSource) unschedule(ctx context.Context) error {
	return self.act("unschedule")
}

func (self *testProgramSource) revoke(ctx context.Context, shareId string) error {
	return self.act("revoke " + shareId)
}

func (self *testProgramSource) narrow(ctx context.Context, shareId string) error {
	return self.act("narrow " + shareId)
}

func (self *testProgramSource) setSingleAttempt(ctx context.Context, version string, singleAttempt bool) error {
	return self.act(fmt.Sprintf("single %s %t", version, singleAttempt))
}

func (self *testProgramSource) places(ctx context.Context) ([]*SidecarProgramRunPlace, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.placesNow, self.placesErr
}

func (self *testProgramSource) waitModelTiers(ctx context.Context) (bool, error) {
	self.stateLock.Lock()
	tiers := self.tiers
	self.stateLock.Unlock()
	select {
	case <-tiers:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (self *testProgramSource) run(ctx context.Context, inputs map[string]string, due time.Time, place string) ([]byte, error) {
	encoded, err := json.Marshal(inputs)
	if err != nil {
		return nil, err
	}
	call := "run " + string(encoded)
	if !due.IsZero() {
		call += " " + due.UTC().Format(time.RFC3339)
	}
	if place != "" {
		call += " in " + place
	}
	return []byte(fmt.Sprintf(`{"program":%q,"run":%q}`, testProgramId(1), testProgramId(77))), self.act(call)
}

func (self *testProgramSource) reviewTrust(ctx context.Context) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "review trust")
	return []byte(self.trusted), nil
}

func (self *testProgramSource) trust(ctx context.Context, version string) error {
	return self.act("trust " + version)
}

func (self *testProgramSource) refine(ctx context.Context, on bool, model string, review string) ([]byte, error) {
	if review == "" {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, fmt.Sprintf("review refine %t %s", on, model))
		return []byte(self.refined(on, "digest")), nil
	}
	return []byte(testProgramRefine(on, "")), self.act(fmt.Sprintf("refine %t %s %s", on, model, review))
}

type testProgramApp struct {
	*sidecarTestApp[SidecarProgramSnapshot]
	vc *SidecarProgramViewController
}

func newTestProgramApp(t *testing.T, ownerCtx context.Context, source *testProgramSource) *testProgramApp {
	t.Helper()
	vc := newSidecarProgramViewController(
		ownerCtx, source, testProgramId(1),
		defaultSidecarViewSettings(), defaultSidecarListSettings(), defaultSidecarReviewSettings(), defaultSidecarProgramSettings(),
	)
	self := &testProgramApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarProgramSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarProgramSnapshot { return vc.GetSnapshotSince(version) },
		versionOf: func(snapshot *SidecarProgramSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testProgramApp) ProgramChanged() {
	self.changed()
}

func (self *testProgramApp) settle() *SidecarProgramSnapshot {
	self.t.Helper()
	testReviewSettle()
	return self.vc.GetSnapshot()
}

// A link is told of an audience that this version knows, now and as it was made, or
// of none: no app then says who can open it, or offers to change that.
func TestProgramPageNamesNoAudienceItDoesNotKnow(t *testing.T) {
	for _, c := range []struct{ audience, now, state, wantAudience, wantNow string }{
		{"anyone", "team", "", "anyone", "team"},
		{"team", "team", "", "team", "team"},
		{"anyone", "", "", "anyone", ""},
		{"partners", "partners", "", "", ""},
		{"partners", "team", "", "", ""},
		{"anyone", "partners", "", "", ""},
		{"", "team", "", "", ""},
		// a share that is off lets nobody in
		{"anyone", "anyone", sidecar.ProgramStateOffUnchecked, "anyone", ""},
		{"team", "team", "a later state", "team", ""},
	} {
		page := testProgramPage()
		page["shares"] = []any{map[string]any{"program_id": testProgramId(1), "share_id": "s1", "host": "studio", "audience": c.audience, "audience_now": c.now}}
		if c.state != "" {
			page["shares"].([]any)[0].(map[string]any)["state"] = c.state
		}
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		links := newSidecarProgramPage(encoded, testProgramId(1), time.Now()).Links
		if links.Len() != 1 || links.Get(0).Audience != c.wantAudience || links.Get(0).AudienceNow != c.wantNow {
			t.Errorf("%q, now %q, state %q: %+v", c.audience, c.now, c.state, links.getAll())
		}
	}
}

// The page is of its program alone: the graph has the program's own agents, and a
// problem or a link of another program is not shown.
func TestProgramPageHoldsItsProgram(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app := newTestProgramApp(t, ownerCtx, newTestProgramSource())
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		page := snapshot.Page
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, 1, page.Edges.Len())
		connect.AssertEqual(t, "reader", page.Edges.Get(0).To)
		connect.AssertEqual(t, 1, page.Problems.Len())
		connect.AssertEqual(t, 2, page.Problems.Get(0).RunCount)
		connect.AssertEqual(t, "No compiler", page.Problems.Get(0).Reason)
		connect.AssertEqual(t, 1, page.Links.Len())
		connect.AssertEqual(t, "s1", page.Links.Get(0).Key)
		connect.AssertEqual(t, []string{SidecarShareAnyone, SidecarShareTeam, SidecarShareNone},
			[]string{page.Links.Get(0).Audience, page.Links.Get(0).AudienceNow, page.Links.Get(0).Warning})
		connect.AssertEqual(t, testProgramRunId, page.HereRunId)
		connect.AssertEqual(t, []string{"small", "large", ""}, []string{page.Models.Worker, page.Models.Mentor, page.Models.Fallback})
		connect.AssertEqual(t, []bool{true, true, true, false, false, true}, []bool{page.CanRun, page.CanStop, page.CanTrust, page.CanSchedule, page.CanUnschedule, page.CanRunBy})
		connect.AssertEqual(t, 1, snapshot.RunCount)
		run := snapshot.Runs.Get(0)
		connect.AssertEqual(t, int64(2), run.Status.NeedsYou)
		connect.AssertEqual(t, SidecarWorkActivityWorking, run.Status.Activity)
		connect.AssertEqual(t, int64(7), run.SpendNanoUsd)

		other := testProgramPage()
		encoded, err := json.Marshal(other)
		if err != nil {
			t.Fatal(err)
		}
		if newSidecarProgramPage(encoded, testProgramVersion, time.Now()) != nil {
			t.Fatal("another program's page was shown")
		}
	})
}

// What may be done is what the core offers here, whatever else the page says.
func TestProgramPageOffersOnlyWhatTheCoreDoes(t *testing.T) {
	read := func(change func(page map[string]any)) *SidecarProgramPage {
		page := testProgramPage()
		change(page)
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		return newSidecarProgramPage(encoded, testProgramId(1), time.Now())
	}
	pick := func(page map[string]any) map[string]any { return page["pick"].(map[string]any) }
	tagged := read(func(page map[string]any) { page["actions"] = []string{"run", "stop"} })
	connect.AssertEqual(t, []bool{true, true, false, false, false, false}, []bool{tagged.CanRun, tagged.CanStop, tagged.CanExport, tagged.CanTrust, tagged.CanRefine, tagged.IsOwner})
	connect.AssertEqual(t, true, tagged.Models == nil)

	// an explicit value alone makes it a choice
	connect.AssertEqual(t, true, read(func(page map[string]any) {}).Models.ParallelAttempts)
	connect.AssertEqual(t, false, read(func(page map[string]any) { pick(page)["single_attempt"] = true }).Models.ParallelAttempts)
	connect.AssertEqual(t, false, read(func(page map[string]any) { delete(pick(page), "single_attempt") }).Models.HasAttempts)
	connect.AssertEqual(t, true, read(func(page map[string]any) { pick(page)["version"] = "old" }).Models == nil)

	// a run that goes on has no time to end by, whichever daemon says so
	connect.AssertEqual(t, false, read(func(page map[string]any) { page["open_ended"] = true }).CanRunBy)
	connect.AssertEqual(t, false, read(func(page map[string]any) { page["item_deadline_seconds"] = 300 }).CanRunBy)
	connect.AssertEqual(t, true, read(func(page map[string]any) { delete(page, "open_ended") }).CanRunBy)
	connect.AssertEqual(t, false, read(func(page map[string]any) { delete(page, "open_ended"); delete(page, "deadline_seconds") }).CanRunBy)

	// an input this version can't ask for
	connect.AssertEqual(t, false, read(func(page map[string]any) { page["inputs"] = []any{map[string]any{"name": "a", "kind": "camera"}} }).CanRun)
	connect.AssertEqual(t, false, read(func(page map[string]any) {
		page["unavailable"] = []any{map[string]any{"source": "refinement", "reason": "unavailable"}}
	}).CanRefine)
}

// Only the amount of the schedule shown, on the device that verified it.
func TestProgramSavingIsOfTheScheduleShown(t *testing.T) {
	saving := func(change func(page map[string]any, schedule map[string]any, listed map[string]any)) int64 {
		page := testProgramPage()
		program := page["program"].(map[string]any)
		program["trusted"], program["spend_today_nano_usd"] = true, 0
		page["actions"] = []string{"favorite", "schedule"}
		schedule, listed := map[string]any{}, map[string]any{}
		for _, one := range []map[string]any{schedule, listed} {
			one["schedule_id"], one["program_id"], one["runner"] = testProgramId(8), testProgramId(1), testProgramId(30)
			one["state"], one["zone"], one["trigger"], one["paused"] = "active", "UTC", "daily 07:00", false
		}
		schedule["saved_by_waiting_nano_usd"] = 900
		page["schedule"], program["schedule"] = schedule, listed
		change(page, schedule, listed)
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		return newSidecarProgramPage(encoded, testProgramId(1), time.Now()).Times.MonthSavingNanoUsd
	}
	connect.AssertEqual(t, int64(900), saving(func(page map[string]any, schedule map[string]any, listed map[string]any) {}))
	for name, change := range map[string]func(page map[string]any, schedule map[string]any, listed map[string]any){
		"another schedule": func(page map[string]any, schedule map[string]any, listed map[string]any) {
			listed["trigger"] = "daily 08:00"
		},
		"paused": func(page map[string]any, schedule map[string]any, listed map[string]any) {
			schedule["paused"], listed["paused"] = true, true
		},
		"not the owner": func(page map[string]any, schedule map[string]any, listed map[string]any) {
			page["actions"] = []string{"schedule"}
		},
		"no spend read": func(page map[string]any, schedule map[string]any, listed map[string]any) {
			page["program"].(map[string]any)["spend_today_nano_usd"] = nil
		},
		"below nothing": func(page map[string]any, schedule map[string]any, listed map[string]any) {
			schedule["saved_by_waiting_nano_usd"] = -1
		},
	} {
		if amount := saving(change); amount != 0 {
			t.Errorf("%s: %d was shown", name, amount)
		}
	}
}

// A page says that its schedule runs on the device in hand, once that device's own
// id is known and while the schedule names it.
func TestProgramPageSaysThatItsScheduleRunsHere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		runner := func(id string) {
			source.set(func(source *testProgramSource) {
				source.pageNow["schedule"] = map[string]any{
					"schedule_id": testProgramId(8), "program_id": testProgramId(1), "runner": id,
					"state": "active", "zone": "UTC", "trigger": "daily 07:00", "paused": false,
				}
			})
		}
		runner(testProgramId(30))
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, false, app.settle().Page.Times.OnThisDevice)

		source.set(func(source *testProgramSource) { source.device = testProgramId(30) })
		app.vc.Refresh()
		connect.AssertEqual(t, true, app.settle().Page.Times.OnThisDevice)

		runner(testProgramId(31))
		app.vc.Refresh()
		connect.AssertEqual(t, false, app.settle().Page.Times.OnThisDevice)
	})
}

// A page says when its schedule names the device in hand, and that device's app or
// daemon starts no schedules now: then there is no next run to wait for.
func TestProgramPageSaysThatItsScheduleDoesNotStartHere(t *testing.T) {
	for _, test := range []struct {
		name                string
		runner, state       string
		hosted              any
		notStarting, hasRun bool
	}{
		{name: "runs here", runner: testProgramId(30), state: "active", hosted: true, hasRun: true},
		{name: "not set up here", runner: testProgramId(30), state: "active", hosted: false, notStarting: true},
		{name: "not said", runner: testProgramId(30), state: "active", notStarting: true},
		{name: "paused here", runner: testProgramId(30), state: "paused", hosted: false, notStarting: true},
		{name: "off", runner: testProgramId(30), state: "off", hosted: false, hasRun: true},
		{name: "off since a removed device set it", runner: testProgramId(30), state: sidecar.ProgramStateOffUnchecked, hosted: false, hasRun: true},
		{name: "another device's", runner: testProgramId(31), state: "active", hosted: false, hasRun: true},
	} {
		page := testProgramPage()
		page["schedule"] = map[string]any{
			"schedule_id": testProgramId(8), "program_id": testProgramId(1), "runner": test.runner, "state": test.state,
			"zone": "UTC", "trigger": "daily 07:00", "paused": test.state == "paused", "next_run": "2026-12-25T07:00:00Z",
		}
		if test.hosted != nil {
			page["runs_schedules"] = test.hosted
		}
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		times := newSidecarProgramPage(encoded, testProgramId(1), time.Now()).Times
		times.setDevice(testProgramId(30))
		if times.NotStarting != test.notStarting || (times.NextRunAtMillis != 0) != test.hasRun {
			t.Errorf("%s: %+v", test.name, times)
		}
	}
}

// A page says which time was passed over, and why, while that is the last one that
// was due.
func TestProgramPageSaysWhichTimeWasSkipped(t *testing.T) {
	due := time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		outcome, state string
		at             any
		skipped        string
	}{
		{outcome: "skipped_late", state: "active", at: due, skipped: SidecarScheduleSkippedLate},
		{outcome: "skipped_running", state: "active", at: due, skipped: SidecarScheduleSkippedBusy},
		{outcome: "skipped_daily_limit", state: "active", at: due, skipped: SidecarScheduleSkippedLimit},
		{outcome: "completed", state: "active", at: due},
		{outcome: "stopped", state: "active", at: due},
		{outcome: "skipped_later_word", state: "active", at: due},
		{outcome: "skipped_late", state: "off", at: due},
		{outcome: "skipped_late", state: "active"},
	} {
		page := testProgramPage()
		schedule := map[string]any{
			"schedule_id": testProgramId(8), "program_id": testProgramId(1), "runner": testProgramId(30), "state": test.state,
			"zone": "UTC", "trigger": "daily 07:00", "paused": false, "last_outcome": test.outcome,
		}
		if test.at != nil {
			schedule["last_time"] = test.at
		}
		page["schedule"] = schedule
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		times := newSidecarProgramPage(encoded, testProgramId(1), time.Now()).Times
		at := int64(0)
		if test.skipped != "" {
			at = due.UnixMilli()
		}
		if times.Skipped != test.skipped || times.SkippedAtMillis != at {
			t.Errorf("%+v: %+v", test, times)
		}
	}
}

// A page says why the last run failed and that the next one comes, or what the
// person has to do before there is one. A run that ended with its app is neither.
func TestProgramPageSaysWhyItsScheduleFailedOrPaused(t *testing.T) {
	due := time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)
	failed := func(reason string) SidecarProgramTimes {
		return SidecarProgramTimes{Failed: reason, FailedAtMillis: due.UnixMilli()}
	}
	paused := func(reason string) SidecarProgramTimes {
		return SidecarProgramTimes{Paused: true, PausedFor: reason}
	}
	for _, test := range []struct {
		outcome, state, reason string
		shown                  SidecarProgramTimes
	}{
		{outcome: "stopped", state: "active", reason: "provider", shown: failed(SidecarScheduleFailedProvider)},
		{outcome: "stopped", state: "active", reason: "plan_limit", shown: failed(SidecarScheduleFailedPlanLimit)},
		{outcome: "stopped", state: "active", reason: "spend_limit", shown: failed(SidecarScheduleFailedSpendLimit)},
		{outcome: "paused_timeout", state: "active", reason: "unanswered", shown: failed(SidecarScheduleFailedUnanswered)},
		{outcome: "stopped", state: "active", reason: "unfinished", shown: failed(SidecarScheduleFailedUnfinished)},
		{outcome: "stopped", state: "active", reason: "a_later_word", shown: failed(SidecarScheduleFailedUnfinished)},
		{outcome: "stopped", state: "active", reason: "aborted"},
		{outcome: "completed", state: "active"},
		{outcome: "interrupted", state: "active", shown: SidecarProgramTimes{Interrupted: true}},
		{outcome: "stopped", state: "paused", reason: "approval", shown: paused(SidecarSchedulePausedApproval)},
		{outcome: "stopped", state: "paused", reason: "model", shown: paused(SidecarSchedulePausedModel)},
		{outcome: "stopped", state: "paused", reason: "budget", shown: paused(SidecarSchedulePausedBudget)},
		{outcome: "stopped", state: "paused", reason: "balance", shown: paused(SidecarSchedulePausedBalance)},
		{outcome: "stopped", state: "paused", reason: "program", shown: paused(SidecarSchedulePausedProgram)},
		{outcome: "stopped", state: "paused", reason: "a_later_word", shown: paused("")},
		{outcome: "stopped", state: "off", reason: "provider"},
	} {
		page := testProgramPage()
		schedule := map[string]any{
			"schedule_id": testProgramId(8), "program_id": testProgramId(1), "runner": testProgramId(30), "state": test.state,
			"zone": "UTC", "trigger": "daily 07:00", "paused": test.state == "paused", "last_outcome": test.outcome, "last_time": due,
		}
		if test.reason != "" {
			schedule["last_reason"] = test.reason
		}
		page["schedule"] = schedule
		encoded, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		times := newSidecarProgramPage(encoded, testProgramId(1), time.Now()).Times
		shown := SidecarProgramTimes{Paused: times.Paused, PausedFor: times.PausedFor, Failed: times.Failed, FailedAtMillis: times.FailedAtMillis,
			Interrupted: times.Interrupted, Skipped: times.Skipped}
		if shown != test.shown {
			t.Errorf("%s %s %s: %+v", test.state, test.outcome, test.reason, shown)
		}
	}
}

// The reasons this package names are the core's own.
func TestScheduleReasonsAreTheCores(t *testing.T) {
	connect.AssertEqual(t, []string{
		sidecar.ProgramScheduleReasonProvider, sidecar.ProgramScheduleReasonPlanLimit, sidecar.ProgramScheduleReasonSpendLimit,
		sidecar.ProgramScheduleReasonUnanswered, sidecar.ProgramScheduleReasonUnfinished,
	}, []string{
		SidecarScheduleFailedProvider, SidecarScheduleFailedPlanLimit, SidecarScheduleFailedSpendLimit,
		SidecarScheduleFailedUnanswered, SidecarScheduleFailedUnfinished,
	})
	connect.AssertEqual(t, []string{
		sidecar.ProgramScheduleReasonApproval, sidecar.ProgramScheduleReasonModel, sidecar.ProgramScheduleReasonBudget,
		sidecar.ProgramScheduleReasonBalance, sidecar.ProgramScheduleReasonProgram,
	}, []string{
		SidecarSchedulePausedApproval, SidecarSchedulePausedModel, SidecarSchedulePausedBudget,
		SidecarSchedulePausedBalance, SidecarSchedulePausedProgram,
	})
	connect.AssertEqual(t, []sidecar.ProgramFinishReason{sidecar.ProgramFinishReasonScheduleFailed, sidecar.ProgramFinishReasonSchedulePaused},
		[]sidecar.ProgramFinishReason{SidecarProgramNoticeScheduleFailed, SidecarProgramNoticeSchedulePaused})
}

// Each act is made once, one at a time, about what was shown, and is over when
// the page says what it came to.
func TestProgramActsAreMadeOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		source.actDelay = 5 * time.Second
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.SetFavorite(false)
		app.vc.Revoke("s2")
		app.vc.Unschedule("")
		app.vc.SetParallelAttempts(testProgramRunId, false)
		app.vc.SetParallelAttempts(testProgramVersion, true)
		app.vc.SetFavorite(true)
		app.vc.SetFavorite(true)
		app.vc.StopProgram()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarProgramActFavorite, snapshot.Making)
		connect.AssertEqual(t, true, snapshot.Page.Row.Favorite)
		connect.AssertEqual(t, []string{"favorite true"}, source.called())
		source.set(func(source *testProgramSource) { source.pageNow["program"].(map[string]any)["favorite"] = true })
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, "", snapshot.Making)
		connect.AssertEqual(t, true, snapshot.Page.Row.Favorite)

		// the switch shows what the core has, and an answer that never came is not
		// asked for again
		source.set(func(source *testProgramSource) { source.actErr = errors.New("the connection was lost") })
		app.vc.SetParallelAttempts(testProgramVersion, false)
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarProgramActAttempts, snapshot.Failed)
		connect.AssertEqual(t, true, snapshot.Page.Models.ParallelAttempts)
		connect.AssertEqual(t, []string{"favorite true", "single " + testProgramVersion + " true"}, source.called())

		source.set(func(source *testProgramSource) { source.actErr = nil })
		app.vc.Revoke("s1")
		connect.AssertEqual(t, "s1", app.settle().MakingKey)
		// the person leaves: it is made all the same, and nothing more
		source.set(func(source *testProgramSource) { source.left = true })
		app.vc.StopProgram()
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadNotAllowed, snapshot.Read.State)
		connect.AssertEqual(t, true, snapshot.Page == nil)
		connect.AssertEqual(t, 3, len(source.called()))
	})
}

// An act that takes the browser's own key says why nothing was saved, and the next act clears it.
func TestProgramActSaysThatTheKeyDidNotConfirmIt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		for _, current := range []struct {
			err    error
			reason string
		}{
			{fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner), SidecarSaveNoKey},
			{sidecar.ErrSidecarActPresence, SidecarSaveNotConfirmed},
			{errors.New("the connection was lost"), ""},
		} {
			source.set(func(source *testProgramSource) { source.actErr = current.err })
			app.vc.SetParallelAttempts(testProgramVersion, false)
			snapshot := app.settle()
			connect.AssertEqual(t, SidecarProgramActAttempts, snapshot.Failed)
			connect.AssertEqual(t, current.reason, snapshot.FailedReason)
		}
	})
}

// Only a link that is for any account can be left to the members, once.
func TestProgramNarrowsALinkForAnyAccount(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.Narrow("s2")
		app.settle()
		connect.AssertEqual(t, 0, len(source.called()))
		source.set(func(source *testProgramSource) {
			source.pageNow["shares"].([]any)[0].(map[string]any)["audience"] = "team"
		})
		app.vc.Narrow("s1")
		time.Sleep(time.Minute)
		snapshot := app.settle()
		connect.AssertEqual(t, []string{"narrow s1"}, source.called())
		connect.AssertEqual(t, []string{"", SidecarShareTeam}, []string{snapshot.Making, snapshot.Page.Links.Get(0).Audience})
		app.vc.Narrow("s1")
		app.settle()
		connect.AssertEqual(t, 1, len(source.called()))
	})
}

// A run starts once with whole inputs, and with the time the person gave or not at
// all.
func TestProgramRunStartsWithWhatWasGiven(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.StartRun()
		app.vc.OpenRun()
		form := app.settle().Form
		connect.AssertEqual(t, []bool{true, false}, []bool{form.Untrusted, form.CanStart})
		app.vc.SetInput("topic", "due")
		app.vc.SetInput("day", "tomorrow")
		app.vc.StartRun()
		connect.AssertEqual(t, false, app.settle().Form.CanStart)
		app.vc.SetInput("day", "2026-12-24")
		app.vc.SetDueAtMillis(time.Now().Add(-time.Minute).UnixMilli())
		app.vc.StartRun()
		connect.AssertEqual(t, false, app.settle().Form.DueFits)
		due := time.Now().Add(10 * time.Minute)
		app.vc.SetDueAtMillis(due.UnixMilli())
		connect.AssertEqual(t, true, app.settle().Form.CanStart)
		time.Sleep(11 * time.Minute)
		app.vc.StartRun()
		connect.AssertEqual(t, false, app.settle().Form.DueFits)
		connect.AssertEqual(t, 0, len(source.called()))

		// what the person typed stays as the page is read again
		source.changed()
		time.Sleep(time.Minute)
		due = time.Now().Add(10 * time.Minute)
		app.vc.SetDueAtMillis(due.UnixMilli())
		app.vc.StartRun()
		app.vc.StartRun()
		snapshot := app.settle()
		connect.AssertEqual(t, testProgramId(77), snapshot.StartedRunId)
		connect.AssertEqual(t, SidecarProgramSheetNone, snapshot.Sheet)
		connect.AssertEqual(t, []string{`run {"day":"2026-12-24","topic":"due"} ` + due.UTC().Format(time.RFC3339)}, source.called())
	})
}

// The person trusts the version read, after seeing every agent's words, and what
// can't be seen in them is counted.
func TestProgramTrustIsOfTheWordsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.Confirm(1)
		app.vc.ReviewTrust()
		snapshot := app.settle()
		connect.AssertEqual(t, "Write it.\u200b", snapshot.Trust.Get(0).Instructions)
		connect.AssertEqual(t, 1, snapshot.Trust.Get(0).HiddenCount)
		app.vc.Confirm(snapshot.Review.Version + 1)
		connect.AssertEqual(t, []string{"review trust"}, source.called())
		source.set(func(source *testProgramSource) { source.actErr = errors.New("a later version") })
		app.vc.Confirm(snapshot.Review.Version)
		app.vc.Confirm(snapshot.Review.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReviewProblemActFailed, snapshot.Review.Problem)
		connect.AssertEqual(t, true, snapshot.Trust == nil)
		connect.AssertEqual(t, []string{"review trust", "trust " + testProgramVersion}, source.called())

		source.set(func(source *testProgramSource) {
			source.actErr = nil
			source.trusted = strings.Replace(source.trusted, `"trusted":false`, `"trusted":true`, 1)
		})
		app.vc.ReviewTrust()
		connect.AssertEqual(t, SidecarReviewProblemRefused, app.settle().Review.Problem)
		source.set(func(source *testProgramSource) {
			source.trusted = strings.Replace(source.trusted, `"trusted":true`, `"trusted":false`, 1)
		})
		app.vc.ReviewTrust()
		snapshot = app.settle()
		source.set(func(source *testProgramSource) { source.pageNow["program"].(map[string]any)["trusted"] = true })
		app.vc.Confirm(snapshot.Review.Version)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarProgramSheetNone, snapshot.Sheet)
		connect.AssertEqual(t, true, snapshot.Page.Trusted)
	})
}

// Refined runs change only after their price and what a provider sees was shown,
// for the model shown.
func TestProgramRefineShowsItsPriceFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.ReviewRefine(false, "")
		app.vc.ReviewRefine(true, "")
		app.vc.ReviewRefine(true, "large")
		snapshot := app.settle()
		connect.AssertEqual(t, "The provider could see the run.", snapshot.Refine.Disclosure)
		connect.AssertEqual(t, "About 6 to 8 times a run's tokens.", snapshot.Refine.Cost)
		connect.AssertEqual(t, []string{"review refine true large"}, source.called())
		app.vc.Confirm(snapshot.Review.Version)
		connect.AssertEqual(t, SidecarProgramSheetNone, app.settle().Sheet)
		connect.AssertEqual(t, []string{"review refine true large", "refine true large digest"}, source.called())

		for _, taken := range []string{`"disclosure":"The provider could see the run."`, `"cost":"About 6 to 8 times a run's tokens."`, `"approval":"It asks before every outward act."`,
			`"review":"digest"`, `"label":"A1"`, `"enabled":true`} {
			field, _, _ := strings.Cut(taken, ":")
			empty := field + `:""`
			if field == `"enabled"` {
				empty = field + ":false"
			}
			source.set(func(source *testProgramSource) {
				source.refined = func(on bool, review string) string {
					return strings.Replace(testProgramRefine(on, review), taken, empty, 1)
				}
			})
			app.vc.ReviewRefine(true, "large")
			snapshot = app.settle()
			if snapshot.Refine != nil || snapshot.Review.Problem != SidecarReviewProblemRefused {
				t.Errorf("a review with no %s was shown", field)
			}
			app.vc.CloseSheet()
		}
	})
}

// A status shows as it is heard, and the page is read once for a burst of them. An
// older page does not take a newer status back.
func TestProgramFollowsItsRun(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		connect.AssertEqual(t, 1, source.pages())
		for i := range 200 {
			status := testProgramRunStatus(i)
			// the run's own row in the page stays behind
			source.set(func(source *testProgramSource) { source.pageNow["status"] = status })
			source.tell(status)
			time.Sleep(10 * time.Millisecond)
		}
		snapshot := app.settle()
		connect.AssertEqual(t, int64(199), snapshot.Page.Row.Status.NeedsYou)
		connect.AssertEqual(t, int64(199), snapshot.Runs.Get(0).Status.NeedsYou)
		time.Sleep(time.Minute)
		if pages := source.pages(); 3 < pages {
			t.Fatalf("%d reads of the page for one burst", pages)
		}

		app.vc.Stop()
		app.settle()
		connect.AssertEqual(t, false, func() bool {
			source.stateLock.Lock()
			defer source.stateLock.Unlock()
			return source.followed
		}())
		pages := source.pages()
		time.Sleep(time.Hour)
		connect.AssertEqual(t, pages, source.pages())
	})
}

// A template's page has the state of its checks beside it, read once for a look.
func TestProgramShowsItsTemplatesChecks(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		program := source.pageNow["program"].(map[string]any)
		program["kind"], program["trusted"], program["template_origin"] = "template", true, "Guardrails 1.9"
		source.pageNow["template_update"] = map[string]any{
			"entry_id": testProgramVersion, "template": "guardrails", "repository": "repo", "installed_version": "1.9", "version": "1.10", "proposal": false,
		}
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, "1.10", snapshot.Page.UpdateVersion)
		connect.AssertEqual(t, SidecarTemplateCheckPaused, snapshot.Checks.Rows.Get(0).State)
		source.changed()
		time.Sleep(time.Minute)
		connect.AssertEqual(t, []string{"checks"}, source.called())
	})
}

// 5,000 runs are held as one window, and a status changes one row of it, at the
// same cost whatever the program holds.
// The member's switch is of the core, and one that can't be read is not off.
func TestProgramTellsWhenItFinishes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		source.notifiesErr = errors.New("no harness here")
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, false, app.settle().CanNotify)
		app.vc.SetNotifies(true)
		app.settle()
		connect.AssertEqual(t, 0, len(source.called()))

		source.set(func(source *testProgramSource) { source.notifiesErr = nil })
		app.vc.Refresh()
		snapshot := app.settle()
		connect.AssertEqual(t, []bool{true, false}, []bool{snapshot.CanNotify, snapshot.Notifies})

		source.set(func(source *testProgramSource) { source.actDelay = 5 * time.Second })
		app.vc.SetNotifies(false)
		app.vc.SetNotifies(true)
		app.vc.SetNotifies(true)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarProgramActNotify, snapshot.Making)
		connect.AssertEqual(t, true, snapshot.Notifies)
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, "", snapshot.Making)
		connect.AssertEqual(t, true, snapshot.Notifies)
		connect.AssertEqual(t, []string{"notify true"}, source.called())

		// one that failed is as it was
		source.set(func(source *testProgramSource) { source.actErr = errors.New("the connection was lost") })
		app.vc.SetNotifies(false)
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarProgramActNotify, snapshot.Failed)
		connect.AssertEqual(t, true, snapshot.Notifies)
		connect.AssertEqual(t, []string{"notify true", "notify false"}, source.called())

		// and one whose answer alone was lost is as the core has it
		source.set(func(source *testProgramSource) { source.notifiesNow = false })
		app.vc.SetNotifies(false)
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarProgramActNotify, snapshot.Failed)
		connect.AssertEqual(t, false, snapshot.Notifies)
	})
}

// Gives the page runCount more runs, each an hour older than the one before it.
func (self *testProgramSource) addRuns(runCount int) {
	runs := self.pageNow["runs"].([]any)
	for i := range runCount {
		runs = append(runs, map[string]any{
			"run_id": testProgramId(1000 + i), "entry": "writer", "running": false, "agents": []string{"writer"},
			"started": time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC).Add(-time.Duration(i) * time.Hour).Format(time.RFC3339),
		})
	}
	self.pageNow["runs"] = runs
}

// An app that only asks for older runs has every run in the end, the newest first,
// and those that start meanwhile.
func TestProgramRunsKeepTheNewest(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		const runCount = 1000
		source := newTestProgramSource()
		source.addRuns(runCount)
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		for range runCount / defaultSidecarListSettings().PageRowCount {
			app.vc.LoadOlderRuns()
			app.settle()
		}
		snapshot := app.vc.GetSnapshot()
		connect.AssertEqual(t, runCount+1, snapshot.Runs.Len())
		connect.AssertEqual(t, testProgramRunId, snapshot.Runs.Get(0).Key)
		connect.AssertEqual(t, testProgramId(1000+runCount-1), snapshot.Runs.Get(runCount).Key)
		connect.AssertEqual(t, false, snapshot.RunsList.HasOlder)
		connect.AssertEqual(t, false, snapshot.RunsList.HasNewer)

		// more new runs than a page has, while the app is at the oldest
		newCount := defaultSidecarListSettings().PageRowCount + 10
		source.set(func(source *testProgramSource) {
			runs := source.pageNow["runs"].([]any)
			for i := range newCount {
				runs = append(runs, map[string]any{
					"run_id": testProgramId(5000 + i), "entry": "writer", "running": false, "agents": []string{"writer"},
					"started": time.Date(2027, 1, 1, i, 0, 0, 0, time.UTC).Format(time.RFC3339),
				})
			}
			source.pageNow["runs"] = runs
		})
		app.vc.Refresh()
		time.Sleep(time.Minute)
		snapshot = app.settle()
		connect.AssertEqual(t, testProgramId(5000+newCount-1), snapshot.Runs.Get(0).Key)
		connect.AssertEqual(t, false, snapshot.RunsList.HasNewer)
		app.vc.LoadOlderRuns()
		snapshot = app.settle()
		connect.AssertEqual(t, runCount+1+newCount, snapshot.Runs.Len())
	})
}

// A status costs what the runs shown cost, not what the program has had.
func TestProgramRunsCostLittle(t *testing.T) {
	cost := func(runCount int) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestProgramSource()
			source.addRuns(runCount)
			app := newTestProgramApp(t, ownerCtx, source)
			defer app.vc.Close()
			// the page's own reads are counted apart
			app.vc.settings.RefreshInterval = 24 * time.Hour
			app.vc.Start()
			snapshot := app.settle()
			connect.AssertEqual(t, runCount+1, snapshot.RunCount)
			connect.AssertEqual(t, testProgramRunId, snapshot.Runs.Get(0).Key)
			if held := snapshot.Runs.Len(); defaultSidecarListSettings().PageRowCount < held {
				t.Fatalf("%d runs are held before any older one is asked for", held)
			}
			cost = measureSidecarUpdate(t, func(i int) {
				source.tell(testProgramRunStatus(i + 3))
				sidecarViewSettle()
			})
		})
		return
	}
	checkSidecarUpdateCost(t, "a status", cost(200), cost(5000))
}
