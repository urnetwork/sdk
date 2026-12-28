//go:build !ios_extension

package sdk

// The menu's rows (network_menu_rows.go): the cases Linux's
// NetworkMenuPresentationTest held, which every desktop draws.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// Each row as its section, line and fields; --- for a separator.
func testNetworkMenuLines(snapshot *NetworkMenuSnapshot, sectionId string) (lines []string) {
	lines = []string{}
	for _, row := range networkMenuRowsOf(snapshot) {
		if row.SectionId != sectionId {
			continue
		}
		if row.KindId == NetworkMenuRowSeparator {
			lines = append(lines, "---")
			continue
		}
		line := []string{row.KindId, row.LineId}
		for _, field := range []string{row.Name, row.Detail, row.BadgeId, row.Rule} {
			if field != "" {
				line = append(line, field)
			}
		}
		if row.Paired {
			line = append(line, "paired")
		}
		if row.Count != 0 {
			line = append(line, fmt.Sprint(row.Count))
		}
		if row.ScreenId != "" {
			line = append(line, "> "+row.ScreenId+row.TargetId)
		}
		lines = append(lines, strings.Join(line, " "))
	}
	return
}

func testNetworkMenuSnapshot(change func(snapshot *NetworkMenuSnapshot)) *NetworkMenuSnapshot {
	snapshot := &NetworkMenuSnapshot{
		Loaded:         true,
		Peers:          NewNetworkMenuDeviceList(),
		ListenersState: NetworkMenuListenersUnavailable,
		ListenerGroups: NewNetworkMenuListenerGroupList(),
		ProgramsState:  NetworkMenuProgramsUnavailable,
		Programs:       NewNetworkMenuProgramList(),
	}
	change(snapshot)
	return snapshot
}

func TestNetworkMenuRowsDevices(t *testing.T) {
	device := func(name string, platform string, online bool, paired bool) *NetworkMenuDevice {
		return &NetworkMenuDevice{Name: name, Platform: platform, Online: online, Paired: paired, CopyText: "id-" + name}
	}
	shown := testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
		snapshot.ThisDevice = device("Desk", "Linux", true, false)
		snapshot.Peers.addAll(device("Laptop", "macOS", true, true), device("Phone\nof\u202e Sam", "", true, false), device("Tablet", "iPadOS", false, false))
		snapshot.PeerOverflowCount = 3
	})
	connect.AssertEqual(t, testNetworkMenuLines(shown, NetworkMenuSectionTop), []string{"label this_device", "copy device Desk Linux"})
	connect.AssertEqual(t, testNetworkMenuLines(shown, NetworkMenuSectionDevices), []string{
		"copy device Laptop macOS paired", "copy device Phone of Sam", "---", "label offline", "copy device Tablet iPadOS", "---", "label more 3",
	})
	connect.AssertEqual(t, networkMenuRowsOf(shown)[1].CopyText, "id-Desk")

	// a network whose devices are all offline has no line over the first
	shown = testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
		snapshot.Peers.Add(device("Tablet", "", false, false))
		snapshot.ShowPairDevice = true
	})
	connect.AssertEqual(t, testNetworkMenuLines(shown, NetworkMenuSectionDevices), []string{
		"label offline", "copy device Tablet", "---", "open pair_device > paired_devices",
	})

	for _, c := range []struct {
		errorId string
		loaded  bool
		line    string
	}{
		{line: "label loading"},
		{errorId: NetworkMenuErrorSignInRequired, line: "label sign_in_required"},
		{errorId: NetworkMenuErrorLoadFailed, line: "label devices_failed"},
		// what was read stays when a later read fails
		{errorId: NetworkMenuErrorLoadFailed, loaded: true, line: "label none"},
	} {
		snapshot := testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) { snapshot.Loaded, snapshot.ErrorId = c.loaded, c.errorId })
		connect.AssertEqual(t, testNetworkMenuLines(snapshot, NetworkMenuSectionDevices), []string{c.line})
		connect.AssertEqual(t, len(testNetworkMenuLines(snapshot, NetworkMenuSectionTop)), 0)
	}
}

func TestNetworkMenuRowsListeners(t *testing.T) {
	lines := func(state string, change func(snapshot *NetworkMenuSnapshot)) []string {
		return testNetworkMenuLines(testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
			snapshot.ListenersState = state
			change(snapshot)
		}), NetworkMenuSectionListeners)
	}
	none := func(snapshot *NetworkMenuSnapshot) {}
	connect.AssertEqual(t, lines(NetworkMenuListenersUnavailable, none), []string{})
	connect.AssertEqual(t, lines(NetworkMenuListenersLoading, none), []string{"label loading"})
	connect.AssertEqual(t, lines(NetworkMenuListenersReviewInApp, none), []string{"open review_in_app > bridge"})
	connect.AssertEqual(t, lines(NetworkMenuListenersFailed, none), []string{"open review_in_app > bridge"})
	connect.AssertEqual(t, lines(NetworkMenuListenersShown, none), []string{"label none"})
	connect.AssertEqual(t, lines(NetworkMenuListenersShown, func(snapshot *NetworkMenuSnapshot) {
		group := func(name string, entries ...*NetworkMenuListenerEntry) *NetworkMenuListenerGroup {
			group := &NetworkMenuListenerGroup{DeviceName: name, Entries: NewNetworkMenuListenerEntryList()}
			group.Entries.addAll(entries...)
			return group
		}
		desk, phone := group("desk"), group("phone")
		desk.ThisDevice, desk.ReviewInApp = true, true
		phone.Badge = NetworkMenuBadgeWaiting
		laptop := group("laptop",
			&NetworkMenuListenerEntry{Kind: "socket", Address: "192.0.2.20:5432", ListenerDescription: "postgres", Badge: NetworkMenuBadgeReachable, Rule: "all", CopyText: "192.0.2.20:5432"},
			&NetworkMenuListenerEntry{Kind: "ssh", Address: "198.51.100.7:22", Badge: NetworkMenuBadgeBlocked, Rule: "grant ssh-admins", CopyText: "198.51.100.7:22"},
			&NetworkMenuListenerEntry{Kind: "tls", Address: "one.example:443", ListenerDescription: "one", Badge: NetworkMenuBadgeSharedPort, CopyText: "one.example:443"},
		)
		snapshot.ListenerGroups.addAll(desk, phone, laptop)
		snapshot.ListenerOverflowCount = 1
	}), []string{
		"label this_device", "open review_in_app > bridge", "---",
		"label group phone waiting", "---",
		"label group laptop", "copy listener 192.0.2.20:5432 postgres", "copy listener 198.51.100.7:22 blocked grant ssh-admins", "copy listener one.example:443 shared_port",
		"---", "label more 1",
	})
}

func TestNetworkMenuRowsPrograms(t *testing.T) {
	lines := func(state string, overflowCount int, names ...string) []string {
		return testNetworkMenuLines(testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
			snapshot.ProgramsState, snapshot.ProgramOverflowCount = state, overflowCount
			for _, name := range names {
				snapshot.Programs.Add(&NetworkMenuProgram{ProgramId: "-" + name, Name: name, Busy: NetworkMenuProgramGroupWorking})
			}
		}), NetworkMenuSectionPrograms)
	}
	connect.AssertEqual(t, lines(NetworkMenuProgramsUnavailable, 0), []string{})
	connect.AssertEqual(t, lines(NetworkMenuProgramsSignedOut, 0), []string{})
	connect.AssertEqual(t, lines(NetworkMenuProgramsLoading, 0), []string{"label loading"})
	connect.AssertEqual(t, lines(NetworkMenuProgramsEmpty, 0), []string{"label programs_empty"})
	connect.AssertEqual(t, lines(NetworkMenuProgramsFailed, 0), []string{"label programs_failed"})
	connect.AssertEqual(t, lines(NetworkMenuProgramsShown, 2, "b", "a"), []string{
		"open program b > program-b", "open program a > program-a", "---", "open more 2 > programs",
	})
}

func TestNetworkMenuRowsTop(t *testing.T) {
	rows := networkMenuRowsOf(testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
		snapshot.ShowSyncStatus, snapshot.SyncHolder, snapshot.SyncOffline, snapshot.SyncWaitingCount = true, "island", true, 4
	}))
	connect.AssertEqual(t, *rows[0], NetworkMenuRow{
		Key: rows[0].Key, SectionId: NetworkMenuSectionTop, KindId: NetworkMenuRowOpen, LineId: NetworkMenuLineSync,
		HolderId: "island", Offline: true, Count: 4, ScreenId: NetworkMenuScreenStorage,
	})

	leftOpen := func(state string, version int64, questionCount int, workCount int) []string {
		return testNetworkMenuLines(testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
			snapshot.ThreadsState, snapshot.ThreadVersion, snapshot.ThreadQuestions, snapshot.ThreadWork = state, version, questionCount, workCount
		}), NetworkMenuSectionLeftOpen)
	}
	connect.AssertEqual(t, leftOpen("", 0, 0, 0), []string{})
	connect.AssertEqual(t, leftOpen(NetworkMenuThreadsLoading, 0, 0, 0), []string{"label left_open_loading"})
	connect.AssertEqual(t, leftOpen(NetworkMenuThreadsUnavailable, 1, 0, 0), []string{"label left_open_unavailable"})
	connect.AssertEqual(t, leftOpen(NetworkMenuThreadsReady, 0, 2, 0), []string{"label left_open_unavailable"})
	connect.AssertEqual(t, leftOpen(NetworkMenuThreadsReady, 1, -1, 0), []string{"label left_open_unavailable"})
	// zero counts alone are no word that nothing is left behind
	connect.AssertEqual(t, leftOpen(NetworkMenuThreadsReady, 1, 0, 0), []string{"open left_open_other > threads"})
	connect.AssertEqual(t, leftOpen(NetworkMenuThreadsReady, 1, 2, 1), []string{"open left_open > threads"})
}

// The menu says that nothing is left behind only where the counts, the kept folders and the messages that wait were read
// and there is nothing, and tells of unsaved work whatever was read (owner decision 1273).
func TestNetworkMenuRowsKeptWork(t *testing.T) {
	for _, at := range []struct {
		state     string
		workCount int
		kept      string
		held      bool
		want      string
	}{
		{NetworkMenuThreadsReady, 0, SidecarLeftOpenKeptNone, false, "open left_open_none > threads"},
		{NetworkMenuThreadsReady, 0, SidecarLeftOpenKeptWork, false, "open left_open_kept > threads"},
		{NetworkMenuThreadsReady, 0, SidecarLeftOpenKeptUnread, false, "open left_open_kept_unread > threads"},
		{NetworkMenuThreadsReady, 0, SidecarLeftOpenKeptUnknown, false, "open left_open_other > threads"},
		{NetworkMenuThreadsReady, 0, SidecarLeftOpenKeptNone, true, "open left_open_other > threads"},
		{NetworkMenuThreadsReady, 1, SidecarLeftOpenKeptNone, false, "open left_open > threads"},
		{NetworkMenuThreadsReady, 1, SidecarLeftOpenKeptWork, false, "open left_open > threads"},
		{NetworkMenuThreadsUnavailable, 0, SidecarLeftOpenKeptNone, false, "label left_open_unavailable"},
		{NetworkMenuThreadsUnavailable, 0, SidecarLeftOpenKeptWork, false, "open left_open_kept > threads"},
		{NetworkMenuThreadsLoading, 0, SidecarLeftOpenKeptNone, false, "label left_open_loading"},
		{NetworkMenuThreadsLoading, 0, SidecarLeftOpenKeptWork, false, "open left_open_kept > threads"},
	} {
		threads := networkMenuThreads{state: at.state, work: at.workCount, keptId: at.kept, noneHeld: !at.held}
		if at.kept == SidecarLeftOpenKeptWork {
			threads.keptCount = 2
		}
		snapshot := testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
			snapshot.ThreadsState, snapshot.ThreadVersion, snapshot.ThreadWork = threads.state, 1, threads.work
			snapshot.KeptId, snapshot.KeptCount, snapshot.NothingLeft = threads.keptId, threads.keptCount, threads.nothingLeft()
		})
		connect.AssertEqual(t, testNetworkMenuLines(snapshot, NetworkMenuSectionLeftOpen), []string{at.want})
		for _, row := range networkMenuRowsOf(snapshot) {
			if row.SectionId == NetworkMenuSectionLeftOpen && row.KindId == NetworkMenuRowOpen && (row.KeptId != at.kept || row.KeptCount != int64(threads.keptCount)) {
				t.Errorf("%v: the row says %q, %d", at, row.KeptId, row.KeptCount)
			}
		}
	}
}

// A click on a row that is gone does nothing, whatever stands in its place.
func TestNetworkMenuRowKeys(t *testing.T) {
	key := func(programId string, threadVersion int64) (programKey string, leftOpenKey string) {
		rows := networkMenuRowsOf(testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
			snapshot.ProgramsState, snapshot.ThreadsState, snapshot.ThreadVersion = NetworkMenuProgramsShown, NetworkMenuThreadsReady, threadVersion
			snapshot.NothingLeft = true
			snapshot.Programs.Add(&NetworkMenuProgram{ProgramId: programId, Name: "nightly"})
			for range 2 {
				snapshot.Peers.Add(&NetworkMenuDevice{Name: "a", CopyText: "id", Online: true})
			}
		}))
		keys := map[string]bool{}
		for _, row := range rows {
			if keys[row.Key] {
				t.Errorf("two rows have the key %s", row.Key)
			}
			keys[row.Key] = true
		}
		return rows[len(rows)-2].Key, rows[len(rows)-1].Key
	}
	program, leftOpen := key("one", 1)
	sameProgram, laterLeftOpen := key("one", 2)
	otherProgram, _ := key("two", 2)
	connect.AssertEqual(t, sameProgram, program)
	connect.AssertEqual(t, otherProgram == program, false)
	connect.AssertEqual(t, laterLeftOpen == leftOpen, false)
}

func TestNetworkMenuGetRow(t *testing.T) {
	vc := newTestingNetworkMenuApi(t, NewId(), "").OpenNetworkMenuViewController()
	connect.AssertEqual(t, vc.GetRow("") == nil, true)
	row := vc.GetSnapshot().Rows.Get(0)
	connect.AssertEqual(t, vc.GetRow(row.Key).LineId, row.LineId)
	connect.AssertEqual(t, vc.GetRow(row.Key+"|") == nil, true)
	vc.Close()
	connect.AssertEqual(t, vc.GetRow(row.Key) == nil, true)
}

// The largest menu: 25 devices, 50 listeners and 20 programs.
func TestNetworkMenuRowsPerf(t *testing.T) {
	snapshot := testNetworkMenuSnapshot(func(snapshot *NetworkMenuSnapshot) {
		snapshot.ListenersState, snapshot.ProgramsState = NetworkMenuListenersShown, NetworkMenuProgramsShown
		group := &NetworkMenuListenerGroup{DeviceName: "laptop", Entries: NewNetworkMenuListenerEntryList()}
		snapshot.ListenerGroups.Add(group)
		for i := range 50 {
			group.Entries.Add(&NetworkMenuListenerEntry{Address: fmt.Sprintf("192.0.2.20:%d", 5000+i), CopyText: fmt.Sprint(i)})
		}
		for i := range 25 {
			snapshot.Peers.Add(&NetworkMenuDevice{Name: fmt.Sprint(i), CopyText: fmt.Sprint(i), Online: true})
		}
		for i := range 20 {
			snapshot.Programs.Add(&NetworkMenuProgram{ProgramId: fmt.Sprint(i), Name: fmt.Sprint(i)})
		}
	})
	connect.AssertEqual(t, len(networkMenuRowsOf(snapshot)), 96)
	if allocations := testing.AllocsPerRun(20, func() { networkMenuRowsOf(snapshot) }); 700 < allocations {
		t.Errorf("the menu's rows make %.0f allocations", allocations)
	}
}
