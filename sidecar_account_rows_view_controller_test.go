//go:build !ios_extension

package sdk

// sidecar_account_rows_view_controller_test.go -- what Account's rows say: a
// value that was read, and nothing in its place. The place's rules are those of
// the Android app's AccountLeaderboardRankModelTest, carried over with its code.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The place, and a Sidecar's part of the rows, which a test sets.
type testAccountRowsSource struct {
	*testTeamSource
	placed       int64
	placeErr     error
	placeReads   int
	devices      int64
	deviceErr    error
	deviceReads  int
	devicesMoved func()
	areasNow     map[string]sidecarAccountArea
	areasMoved   func()
	member       testTeamMember
	subs         int
}

func (self *testAccountRowsSource) position(ctx context.Context) (int64, error) {
	if err := self.held(ctx); err != nil {
		return 0, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.placeReads += 1
	return self.placed, self.placeErr
}

func (self *testAccountRowsSource) current() bool {
	return self.member.current()
}

func (self *testAccountRowsSource) deviceCount(ctx context.Context) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deviceReads += 1
	return self.devices, self.deviceErr
}

func (self *testAccountRowsSource) listenDevices(changed func()) (Sub, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.devicesMoved = changed
	return self.subWithLock(), nil
}

func (self *testAccountRowsSource) areas() (map[string]sidecarAccountArea, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.areasNow, nil
}

func (self *testAccountRowsSource) listenAreas(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.areasMoved = changed
	return self.subWithLock()
}

func (self *testAccountRowsSource) subWithLock() Sub {
	self.subs += 1
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.subs -= 1
	})
}

type testAccountRowsListener func()

func (self testAccountRowsListener) AccountRowsChanged() {
	self()
}

func openTestAccountRows(ownerCtx context.Context, source *testAccountRowsSource) (*SidecarAccountRowsViewController, *testTeamMember) {
	member := &testTeamMember{}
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

// Each app's list, in its groups and its order: one for every app that is
// installed, and ur.io/app's.
func TestSidecarAccountRowsOfEachApp(t *testing.T) {
	const sidecarRows = "leaderboard, compute_balance, team, bridge, connected_apps, plans, storage"
	const personRows = "profile, sessions, api_keys, referrals"
	lists := map[string]string{
		SidecarAccountAppWeb: sidecarRows + ", " + personRows + ", provider, blocked_locations, balance_codes, embed | earnings, settings",
	}
	pages := map[string]string{SidecarAccountAppAndroid: personRows, SidecarAccountAppIos: personRows, SidecarAccountAppMac: personRows}
	for _, appId := range []string{
		SidecarAccountAppAndroid, SidecarAccountAppIos, SidecarAccountAppMac, SidecarAccountAppWindows, SidecarAccountAppLinux,
	} {
		lists[appId] = "account, " + sidecarRows + " | network, earnings, settings"
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for appId, list := range lists {
			// before a Sidecar, a sign-in and the list's first appearance
			view := newSidecarAccountRowsViewController(ownerCtx, appId, &testAccountRowsSource{testTeamSource: newTestTeamSource()}, nil, defaultSidecarAccountRowsSettings())
			if shown := testAccountRows(view); shown != list {
				t.Fatalf("%s: %s", appId, shown)
			}
			page := []string{}
			for _, row := range view.GetSnapshot().PageRows.getAll() {
				page = append(page, row.Id)
			}
			if shown := strings.Join(page, ", "); shown != pages[appId] {
				t.Fatalf("%s, Account's page: %s", appId, shown)
			}
			view.SetDeveloperOptions(true)
			view.SetBeta(true)
			synctest.Wait()
			if shown := testAccountRows(view); shown != strings.Replace(list, "storage", "storage, beta", 1)+", developer" {
				t.Fatalf("%s with developer options and early access: %s", appId, shown)
			}
			view.SetPreview(true)
			synctest.Wait()
			if shown := testAccountRows(view); shown != "leaderboard" {
				t.Fatalf("%s in the preview: %s", appId, shown)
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
			{SidecarAccountAppWeb, "sessions", "sessions"},
			{SidecarAccountAppIos, "extenders", "settings"},
			{SidecarAccountAppLinux, "team", "team"},
			{SidecarAccountAppAndroid, "survey", "settings"},
			// it opens from Settings while the list has no Developer
			{SidecarAccountAppAndroid, "developer", "settings"},
			{SidecarAccountAppAndroid, "", ""},
			{SidecarAccountAppAndroid, "burner", ""},
		} {
			view := newSidecarAccountRowsViewController(ownerCtx, each.appId, &testAccountRowsSource{testTeamSource: newTestTeamSource()}, nil, defaultSidecarAccountRowsSettings())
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
		source := &testAccountRowsSource{testTeamSource: newTestTeamSource(), placed: 9, devices: 5}
		source.areasNow = map[string]sidecarAccountArea{"bridge": {notBuilt: true, reasonId: "not_registered"}, "compute": {reasonId: "locked"}}
		view, _ := openTestAccountRows(ownerCtx, source)
		source.read(func(facts *sidecarTeamFacts) { facts.team, facts.tier = true, "team" })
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
		view.attach(nil)
		sidecarViewSettle()
		const alone = "account, team=" + testTeamName + ", bridge, leaderboard=9 projected, compute_balance" + testAccountRowsEnd
		if shown := testAccountRows(view); shown != alone || !row("bridge").Enabled || source.subs != 0 {
			t.Fatalf("without a Sidecar, %d subscriptions: %s", source.subs, shown)
		}
		// what the last one still says is nobody's
		source.wait(7)
		source.devicesMoved()
		source.areasMoved()
		sidecarViewSettle()
		if shown := testAccountRows(view); shown != alone {
			t.Fatalf("after a word of the last Sidecar: %s", shown)
		}
		later := &testAccountRowsSource{testTeamSource: newTestTeamSource(), devices: 3}
		later.member.leave()
		view.attach(later)
		sidecarViewSettle()
		if shown := testAccountRows(view); shown != alone {
			t.Fatalf("on an enrollment that ended: %s", shown)
		}
		view.attach(source)
		view.Stop()
		sidecarViewSettle()
		if source.subs != 0 {
			t.Fatalf("%d subscriptions while hidden", source.subs)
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
		source := &testAccountRowsSource{testTeamSource: newTestTeamSource(), placed: 173, devices: 5}
		source.now = nil
		source.hold = make(chan struct{})
		view, _ := openTestAccountRows(ownerCtx, source)
		synctest.Wait()
		if shown := testAccountRows(view); shown != "account, leaderboard=loading, compute_balance, team, bridge=5 devices"+testAccountRowsEnd {
			t.Fatalf("before an answer: %s", shown)
		}
		close(source.hold)
		source.read(func(facts *sidecarTeamFacts) { facts.team, facts.tier = false, "pro" })
		sidecarViewSettle()
		if shown := testAccountRows(view); shown != "account, leaderboard=173 projected, compute_balance, team=create_team, bridge=5 devices"+testAccountRowsEnd {
			t.Fatalf("a person's: %s", shown)
		}
		// Team and Bridge lead those of a team, and what waits comes before its name
		source.read(func(facts *sidecarTeamFacts) { facts.team, facts.tier = true, "team" })
		sidecarViewSettle()
		if shown := testAccountRows(view); shown != "account, team="+testTeamName+", bridge=5 devices, leaderboard=173 projected, compute_balance"+testAccountRowsEnd {
			t.Fatalf("a team's: %s", shown)
		}
		source.wait(3)
		sidecarViewSettle()
		if shown := testAccountRows(view); !strings.HasPrefix(shown, "account, team=3 waiting, ") {
			t.Fatalf("while some wait: %s", shown)
		}
	})
}

// A value that could not be read is not there, and one that was shown stays when
// a later read of it fails.
func TestSidecarAccountRowsKeepAPlaceThatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAccountRowsSource{testTeamSource: newTestTeamSource(), placeErr: errors.New("offline"), deviceErr: errors.New("offline")}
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
			source.set(func(*testTeamSource) { source.placed, source.placeErr = placed, err })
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
		source := &testAccountRowsSource{testTeamSource: newTestTeamSource(), placed: 1, devices: 1}
		view, _ := openTestAccountRows(ownerCtx, source)
		calls := 0
		view.AddListener(testAccountRowsListener(func() { calls += 1 }))
		synctest.Wait()
		if source.placeReads != 1 || source.deviceReads != 1 {
			t.Fatalf("%d and %d reads to open", source.placeReads, source.deviceReads)
		}
		for i := range 1000 {
			source.set(func(*testTeamSource) { source.devices = int64(i) })
			source.devicesMoved()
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
