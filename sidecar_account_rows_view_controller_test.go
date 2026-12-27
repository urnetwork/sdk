//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_account_rows_view_controller_test.go -- what Account's rows say: a
// value that was read, and nothing in its place. The place's rules are those of
// the Android app's AccountLeaderboardRankModelTest, carried over with its code.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const testAccountTeamName = "North Fleet"

// Whose list it is, until they leave. Safe for concurrent use.
type testAccountRowsMember struct {
	left atomic.Bool
}

func (self *testAccountRowsMember) current() bool {
	return !self.left.Load()
}

func (self *testAccountRowsMember) leave() {
	self.left.Store(true)
}

// The place, and a Sidecar's part of the rows, which a test sets. Safe for
// concurrent use.
type testAccountRowsSource struct {
	member testAccountRowsMember

	stateLock sync.Mutex
	// the place is answered once it closes
	hold         chan struct{}
	placed       int64
	placeErr     error
	placeReads   int
	devices      int64
	deviceErr    error
	deviceReads  int
	teamNow      *sidecarAccountTeam
	areasNow     map[string]sidecarAccountArea
	nextId       int
	teamMoved    map[int]func()
	devicesMoved map[int]func()
	areasMoved   map[int]func()
	waiting      map[int]func(count int64)
}

func newTestAccountRowsSource() *testAccountRowsSource {
	return &testAccountRowsSource{
		teamMoved:    map[int]func(){},
		devicesMoved: map[int]func(){},
		areasMoved:   map[int]func(){},
		waiting:      map[int]func(count int64){},
	}
}

func (self *testAccountRowsSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// How many still listen.
func (self *testAccountRowsSource) subs() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.teamMoved) + len(self.devicesMoved) + len(self.areasMoved) + len(self.waiting)
}

func (self *testAccountRowsSource) position(ctx context.Context) (int64, error) {
	hold := func() chan struct{} {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.placeReads += 1
		return self.hold
	}()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.placed, self.placeErr
}

func (self *testAccountRowsSource) current() bool {
	return self.member.current()
}

func (self *testAccountRowsSource) team() *sidecarAccountTeam {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.teamNow
}

func (self *testAccountRowsSource) listenTeam(changed func()) Sub {
	return testAccountListen(self, self.teamMoved, changed)
}

func (self *testAccountRowsSource) listenWaiting(waiting func(count int64)) Sub {
	return testAccountListen(self, self.waiting, waiting)
}

func (self *testAccountRowsSource) deviceCount(ctx context.Context) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deviceReads += 1
	return self.devices, self.deviceErr
}

func (self *testAccountRowsSource) listenDevices(changed func()) (Sub, error) {
	return testAccountListen(self, self.devicesMoved, changed), nil
}

func (self *testAccountRowsSource) areas() (map[string]sidecarAccountArea, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.areasNow, nil
}

func (self *testAccountRowsSource) listenAreas(changed func()) Sub {
	return testAccountListen(self, self.areasMoved, changed)
}

func testAccountListen[F any](source *testAccountRowsSource, listeners map[int]F, listener F) Sub {
	source.stateLock.Lock()
	defer source.stateLock.Unlock()
	source.nextId += 1
	id := source.nextId
	listeners[id] = listener
	return newSub(func() {
		source.stateLock.Lock()
		defer source.stateLock.Unlock()
		delete(listeners, id)
	})
}

// The listeners now, to be called with no lock held.
func testAccountListeners[F any](source *testAccountRowsSource, listeners map[int]F) []F {
	source.stateLock.Lock()
	defer source.stateLock.Unlock()
	return slices.Collect(maps.Values(listeners))
}

func testAccountTell(source *testAccountRowsSource, listeners map[int]func()) {
	for _, changed := range testAccountListeners(source, listeners) {
		changed()
	}
}

// Another read of the team ends.
func (self *testAccountRowsSource) readTeam(team sidecarAccountTeam) {
	team.networkId, team.networkName = "network", testAccountTeamName
	self.set(func() { self.teamNow = &team })
	testAccountTell(self, self.teamMoved)
}

func (self *testAccountRowsSource) wait(count int64) {
	for _, waiting := range testAccountListeners(self, self.waiting) {
		waiting(count)
	}
}

type testAccountRowsListener func()

func (self testAccountRowsListener) AccountRowsChanged() {
	self()
}

func openTestAccountRows(ownerCtx context.Context, source *testAccountRowsSource) (*SidecarAccountRowsViewController, *testAccountRowsMember) {
	member := &testAccountRowsMember{}
	view := newSidecarAccountRowsViewController(ownerCtx, SidecarAccountAppLinux, source, member, defaultSidecarAccountRowsSettings())
	view.attach(source)
	view.Start()
	return view, member
}

// The rows as an app says them, with a bar between the groups.
func testAccountRows(view *SidecarAccountRowsViewController) string {
	shown, groupId := "", ""
	for _, row := range view.GetSnapshot().Rows.getAll() {
		switch groupId {
		case "":
		case row.GroupId:
			shown += ", "
		default:
			shown += " | "
		}
		groupId = row.GroupId
		text := row.Id
		switch row.ValueId {
		case "":
		case SidecarAccountValueTeamName:
			text += "=" + row.Name
		case SidecarAccountValueLoading, SidecarAccountValueCreateTeam:
			text += "=" + row.ValueId
		default:
			text += fmt.Sprintf("=%d %s", row.Count, row.ValueId)
		}
		shown += text
	}
	return shown
}

const testAccountRowsEnd = ", connected_apps, plans, storage | network, earnings, settings"

// The one list, in its groups and its order, with what each app has of it.
func TestSidecarAccountRowsOfEachApp(t *testing.T) {
	const accountRows = "account, leaderboard, compute_balance, team, bridge, connected_apps, plans, storage"
	const personRows = "profile, sessions, api_keys, referrals"
	const appRows = " | network, earnings, settings"
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, each := range []struct {
			appId    string
			app      string
			advanced string
		}{
			// a phone and a Mac have Developer always
			{SidecarAccountAppAndroid, appRows + ", developer", appRows + ", developer"},
			{SidecarAccountAppIos, appRows + ", developer", appRows + ", developer"},
			{SidecarAccountAppMac, appRows + ", developer", appRows + ", developer"},
			{SidecarAccountAppWindows, appRows, appRows + ", developer"},
			{SidecarAccountAppLinux, appRows, appRows + ", developer"},
			{SidecarAccountAppWeb, " | earnings, settings", " | earnings, settings"},
		} {
			// before a Sidecar, a sign-in and the list's first appearance
			view := newSidecarAccountRowsViewController(ownerCtx, each.appId, newTestAccountRowsSource(), nil, defaultSidecarAccountRowsSettings())
			if shown := testAccountRows(view); shown != accountRows+each.app {
				t.Fatalf("%s: %s", each.appId, shown)
			}
			for _, row := range view.GetSnapshot().Rows.getAll() {
				// on ur.io/app none is ever attached
				if !row.Enabled || row.ReasonId != "" {
					t.Fatalf("%s, with no Sidecar: %+v", each.appId, row)
				}
			}
			page := []string{}
			for _, row := range view.GetSnapshot().PageRows.getAll() {
				page = append(page, row.Id)
			}
			if shown := strings.Join(page, ", "); shown != personRows {
				t.Fatalf("%s, Account's page: %s", each.appId, shown)
			}
			view.SetDeveloperOptions(true)
			view.SetBeta(true)
			synctest.Wait()
			if shown := testAccountRows(view); shown != accountRows+", beta"+each.advanced {
				t.Fatalf("%s in advanced mode with early access: %s", each.appId, shown)
			}
			view.SetPreview(true)
			synctest.Wait()
			if shown := testAccountRows(view); shown != "leaderboard" {
				t.Fatalf("%s in the preview: %s", each.appId, shown)
			}
			view.Close()
		}
	})
}

// The row that is selected while a page shows.
func TestSidecarAccountRowForPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, each := range []struct {
			appId  string
			pageId string
			want   string
		}{
			{SidecarAccountAppLinux, "sessions", "account"},
			{SidecarAccountAppAndroid, "sessions", "account"},
			{SidecarAccountAppWeb, "balance_codes", "settings"},
			{SidecarAccountAppIos, "extenders", "settings"},
			{SidecarAccountAppLinux, "team", "team"},
			{SidecarAccountAppAndroid, "survey", "settings"},
			{SidecarAccountAppAndroid, "developer", "developer"},
			// outside advanced mode the list has none
			{SidecarAccountAppLinux, "developer", "settings"},
			{SidecarAccountAppAndroid, "", ""},
			{SidecarAccountAppAndroid, "burner", ""},
		} {
			view := newSidecarAccountRowsViewController(ownerCtx, each.appId, newTestAccountRowsSource(), nil, defaultSidecarAccountRowsSettings())
			if rowId := view.RowForPage(each.pageId); rowId != each.want {
				t.Fatalf("%s, %q: %q", each.appId, each.pageId, rowId)
			}
			view.Close()
		}
	})
}

// A Sidecar's values are there while it is attached, and those of the person's
// enrollment on it alone. The team keeps the rows in their places without it.
func TestSidecarAccountRowsFollowTheSidecar(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAccountRowsSource()
		source.placed, source.devices = 9, 5
		source.areasNow = map[string]sidecarAccountArea{"bridge": {notBuilt: true, reasonId: "not_registered"}, "compute": {reasonId: "locked"}}
		view, _ := openTestAccountRows(ownerCtx, source)
		// it listens once it has started
		sidecarViewSettle()
		source.readTeam(sidecarAccountTeam{isTeam: true, tier: "team"})
		source.wait(2)
		sidecarViewSettle()
		const attached = "account, team=2 waiting, bridge=5 devices, leaderboard=9 projected, compute_balance" + testAccountRowsEnd
		if shown := testAccountRows(view); shown != attached {
			t.Fatalf("attached: %s", shown)
		}
		row := func(id string) *SidecarAccountRow {
			for _, row := range view.GetSnapshot().Rows.getAll() {
				if row.Id == id {
					return row
				}
			}
			t.Fatalf("no row %s", id)
			return nil
		}
		if bridge, compute := row("bridge"), row("compute_balance"); bridge.Enabled || bridge.ReasonId != "not_registered" || !compute.Enabled || compute.ReasonId != "locked" {
			t.Fatalf("bridge %+v, compute %+v", bridge, compute)
		}
		moved := slices.Concat(testAccountListeners(source, source.teamMoved), testAccountListeners(source, source.devicesMoved), testAccountListeners(source, source.areasMoved))
		waiting := testAccountListeners(source, source.waiting)
		if len(moved) != 3 || len(waiting) != 1 {
			t.Fatalf("%d and %d listen", len(moved), len(waiting))
		}
		view.attach(nil)
		sidecarViewSettle()
		const alone = "account, team=" + testAccountTeamName + ", bridge, leaderboard=9 projected, compute_balance" + testAccountRowsEnd
		if shown := testAccountRows(view); shown != alone || !row("bridge").Enabled || source.subs() != 0 {
			t.Fatalf("without a Sidecar, %d subscriptions: %s", source.subs(), shown)
		}
		// what the last one still says is nobody's
		waiting[0](7)
		for _, each := range moved {
			each()
		}
		sidecarViewSettle()
		if shown := testAccountRows(view); shown != alone {
			t.Fatalf("after a word of the last Sidecar: %s", shown)
		}
		later := newTestAccountRowsSource()
		later.devices = 3
		later.member.leave()
		view.attach(later)
		sidecarViewSettle()
		if shown := testAccountRows(view); shown != alone {
			t.Fatalf("on an enrollment that ended: %s", shown)
		}
		view.attach(source)
		view.Stop()
		sidecarViewSettle()
		if source.subs() != 0 {
			t.Fatalf("%d subscriptions while hidden", source.subs())
		}
		view.Start()
		sidecarViewSettle()
		source.wait(7)
		sidecarViewSettle()
		if shown := testAccountRows(view); !strings.HasPrefix(shown, "account, team=7 waiting, bridge=5 devices, ") {
			t.Fatalf("shown again: %s", shown)
		}
	})
}

func TestSidecarAccountRowsSayWhatWasRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAccountRowsSource()
		source.placed, source.devices = 173, 5
		source.hold = make(chan struct{})
		view, _ := openTestAccountRows(ownerCtx, source)
		synctest.Wait()
		if shown := testAccountRows(view); shown != "account, leaderboard=loading, compute_balance, team, bridge=5 devices"+testAccountRowsEnd {
			t.Fatalf("before an answer: %s", shown)
		}
		close(source.hold)
		source.readTeam(sidecarAccountTeam{tier: "pro"})
		sidecarViewSettle()
		if shown := testAccountRows(view); shown != "account, leaderboard=173 projected, compute_balance, team=create_team, bridge=5 devices"+testAccountRowsEnd {
			t.Fatalf("a person's: %s", shown)
		}
		// Team and Bridge lead those of a team, and what waits comes before its name
		source.readTeam(sidecarAccountTeam{isTeam: true, tier: "team"})
		sidecarViewSettle()
		if shown := testAccountRows(view); shown != "account, team="+testAccountTeamName+", bridge=5 devices, leaderboard=173 projected, compute_balance"+testAccountRowsEnd {
			t.Fatalf("a team's: %s", shown)
		}
		// a read that says nothing of the plan moves no row, and a refusal takes the team off
		for _, each := range []struct {
			team sidecarAccountTeam
			want string
		}{
			{sidecarAccountTeam{}, "account, team=" + testAccountTeamName + ", bridge=5 devices, leaderboard=173 projected, compute_balance" + testAccountRowsEnd},
			{sidecarAccountTeam{refused: true}, "account, leaderboard=173 projected, compute_balance, team, bridge=5 devices" + testAccountRowsEnd},
			{sidecarAccountTeam{}, "account, leaderboard=173 projected, compute_balance, team, bridge=5 devices" + testAccountRowsEnd},
			{sidecarAccountTeam{isTeam: true, tier: "team"}, "account, team=" + testAccountTeamName + ", bridge=5 devices, leaderboard=173 projected, compute_balance" + testAccountRowsEnd},
		} {
			source.readTeam(each.team)
			sidecarViewSettle()
			if shown := testAccountRows(view); shown != each.want {
				t.Fatalf("after %+v: %s", each.team, shown)
			}
		}
		// a team's name with a line break is one line of its row
		source.set(func() {
			source.teamNow = &sidecarAccountTeam{networkId: "network", networkName: "North\nFleet\n", isTeam: true, tier: "team"}
		})
		testAccountTell(source, source.teamMoved)
		sidecarViewSettle()
		if shown := testAccountRows(view); !strings.HasPrefix(shown, "account, team=North Fleet, ") {
			t.Fatalf("a team's name with a line break: %q", shown)
		}
		source.wait(3)
		sidecarViewSettle()
		if shown := testAccountRows(view); !strings.HasPrefix(shown, "account, team=3 waiting, ") {
			t.Fatalf("while some wait: %s", shown)
		}
	})
}

// Account's page has the person's own domains, which a team has in Team, and only
// once it is known which the network is.
func TestSidecarAccountPageHasTheOwnDomains(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAccountRowsSource()
		view, _ := openTestAccountRows(ownerCtx, source)
		sidecarViewSettle()
		for _, each := range []struct {
			team sidecarAccountTeam
			want string
		}{
			{sidecarAccountTeam{}, "profile, sessions, api_keys, referrals"},
			{sidecarAccountTeam{tier: "free"}, "profile, sessions, api_keys, domains, referrals"},
			// a read that says nothing of the plan moves no row
			{sidecarAccountTeam{}, "profile, sessions, api_keys, domains, referrals"},
			{sidecarAccountTeam{refused: true}, "profile, sessions, api_keys, referrals"},
			{sidecarAccountTeam{isTeam: true, tier: "team"}, "profile, sessions, api_keys, referrals"},
		} {
			source.readTeam(each.team)
			sidecarViewSettle()
			page := []string{}
			for _, row := range view.GetSnapshot().PageRows.getAll() {
				page = append(page, row.Id)
			}
			if shown := strings.Join(page, ", "); shown != each.want {
				t.Fatalf("after %+v: %s", each.team, shown)
			}
		}
		if rowId := view.RowForPage(SidecarAccountRowDomains); rowId != SidecarAccountRowAccount {
			t.Fatalf("beside the domains' page %q is marked", rowId)
		}
	})
}

// A value that could not be read is not there, and one that was shown stays when
// a later read of it fails.
func TestSidecarAccountRowsKeepAPlaceThatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAccountRowsSource()
		source.placeErr, source.deviceErr = errors.New("offline"), errors.New("offline")
		view, member := openTestAccountRows(ownerCtx, source)
		sidecarViewSettle()
		place := func() string {
			for _, row := range view.GetSnapshot().Rows.getAll() {
				if row.Id == SidecarAccountRowLeaderboard {
					return fmt.Sprint(row.ValueId, row.Count)
				}
			}
			return ""
		}
		if place() != "0" || strings.Contains(testAccountRows(view), "devices") {
			t.Fatalf("with no answer: %s", testAccountRows(view))
		}
		appear := func(placed int64, err error) {
			view.Stop()
			source.set(func() { source.placed, source.placeErr = placed, err })
			view.Start()
			sidecarViewSettle()
		}
		for _, each := range []struct {
			placed int64
			err    error
			want   string
		}{
			{173, nil, "projected173"}, {0, errors.New("offline"), "projected173"}, {168, nil, "projected168"}, {0, nil, "0"}, {-1, nil, "0"},
		} {
			if appear(each.placed, each.err); place() != each.want {
				t.Fatalf("after %d, %v: %s", each.placed, each.err, place())
			}
		}
		if source.placeReads != 6 {
			t.Fatalf("%d reads for 6 appearances", source.placeReads)
		}
		appear(9, nil)
		member.leave()
		sidecarViewSettle()
		if shown := testAccountRows(view); strings.Contains(shown, "=") {
			t.Fatalf("after the sign-out: %s", shown)
		}
	})
}

// A burst of the devices' changes is counted once more, and told in a few calls.
func TestSidecarAccountRowsCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAccountRowsSource()
		source.placed, source.devices = 1, 1
		view, _ := openTestAccountRows(ownerCtx, source)
		calls := 0
		view.AddListener(testAccountRowsListener(func() { calls += 1 }))
		synctest.Wait()
		if source.placeReads != 1 || source.deviceReads != 1 {
			t.Fatalf("%d and %d reads to open", source.placeReads, source.deviceReads)
		}
		for i := range 1000 {
			source.set(func() { source.devices = int64(i) })
			testAccountTell(source, source.devicesMoved)
		}
		sidecarViewSettle()
		if 3 < source.deviceReads || 4 < calls || !strings.Contains(testAccountRows(view), "bridge=999 devices") {
			t.Fatalf("%d reads and %d calls: %s", source.deviceReads, calls, testAccountRows(view))
		}
		calls = 0
		time.Sleep(time.Hour)
		synctest.Wait()
		if calls != 0 || source.placeReads != 1 {
			t.Fatalf("%d calls with nothing changed", calls)
		}
	})
}
