//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	testSessionsHere      = "11111111-1111-1111-1111-111111111111"
	testSessionsElsewhere = "22222222-2222-2222-2222-222222222222"
)

// A run nothing holds, on the other device, that ran at lastMillis.
func testSessionRun(runId string, lastMillis int64, change ...func(run *sidecarSessionRun)) sidecarSessionRun {
	run := sidecarSessionRun{runId: runId, deviceId: testSessionsElsewhere, lastMillis: lastMillis, claimKnown: true}
	for _, change := range change {
		change(&run)
	}
	return run
}

func testSessionContinues(runId string) func(run *sidecarSessionRun) {
	return func(run *sidecarSessionRun) {
		run.continuesRunId = runId
	}
}

func testSessionHeldBy(deviceId string) func(run *sidecarSessionRun) {
	return func(run *sidecarSessionRun) {
		run.holder = sidecarSessionHolderDevice + deviceId
	}
}

func testSessionsScope(agents ...sidecarSessionAgent) *sidecarSessionsScope {
	return &sidecarSessionsScope{
		settings:    defaultSidecarSessionsSettings(),
		agents:      agents,
		deviceId:    testSessionsHere,
		deviceNames: map[string]string{testSessionsHere: "phone", testSessionsElsewhere: "desk"},
	}
}

func testSessions(scope *sidecarSessionsScope, runs ...sidecarSessionRun) *sidecarSessions {
	return newSidecarSessions(scope, newSidecarSessionRuns(runs), "")
}

func testSessionKeys(sessions *sidecarSessions) string {
	keys := []string{}
	for i := range sessions.count() {
		keys = append(keys, sessions.row(i).Key)
	}
	return strings.Join(keys, " ")
}

func TestSidecarSessionsRowsAreTheNewestRunOfEachSession(t *testing.T) {
	agent := func(runId string) sidecarSessionAgent {
		return sidecarSessionAgent{agentId: "a-" + runId, runId: runId}
	}
	for _, test := range []struct {
		name   string
		agents []sidecarSessionAgent
		runs   []sidecarSessionRun
		keys   string
	}{
		{name: "none"},
		{
			name: "newest first, whatever order they came in",
			runs: []sidecarSessionRun{testSessionRun("a", 1), testSessionRun("c", 3), testSessionRun("b", 2)},
			keys: "c b a",
		},
		{
			name: "one conversation once",
			runs: []sidecarSessionRun{testSessionRun("c", 3, testSessionContinues("b")), testSessionRun("b", 2, testSessionContinues("a")),
				testSessionRun("a", 1)},
			keys: "c",
		},
		{
			name:   "an older run an agent here holds has its own row",
			agents: []sidecarSessionAgent{agent("a")},
			runs: []sidecarSessionRun{testSessionRun("c", 3, testSessionContinues("a")), testSessionRun("b", 2),
				testSessionRun("a", 1)},
			keys: "c b a",
		},
		{
			name: "and one another device holds",
			runs: []sidecarSessionRun{testSessionRun("b", 2, testSessionContinues("a")),
				testSessionRun("a", 1, testSessionHeldBy(testSessionsElsewhere))},
			keys: "b a",
		},
		{
			name:   "an agent whose run is not listed yet stands first",
			agents: []sidecarSessionAgent{agent("new"), {agentId: "idle"}},
			runs:   []sidecarSessionRun{testSessionRun("a", 1)},
			keys:   "new a",
		},
		{
			name: "a branched conversation has a row for each branch",
			runs: []sidecarSessionRun{testSessionRun("c", 3, testSessionContinues("a")), testSessionRun("b", 2, testSessionContinues("a")),
				testSessionRun("a", 1)},
			keys: "c b",
		},
	} {
		sessions := testSessions(testSessionsScope(test.agents...), test.runs...)
		if keys := testSessionKeys(sessions); keys != test.keys {
			t.Errorf("%s: the rows are %q, not %q", test.name, keys, test.keys)
		}
		for i := range sessions.count() {
			if index := sessions.indexOf(sessions.row(i).Key); index != i {
				t.Errorf("%s: row %d is found at %d", test.name, i, index)
			}
		}
	}
}

func TestSidecarSessionsARunIsInTheSessionOfItsNewestContinuation(t *testing.T) {
	sessions := testSessions(testSessionsScope(),
		testSessionRun("d", 4, testSessionContinues("a")),
		testSessionRun("c", 3, testSessionContinues("b")),
		testSessionRun("b", 2, testSessionContinues("a")),
		testSessionRun("a", 1, testSessionContinues("gone")),
		testSessionRun("loop2", 1, testSessionContinues("loop1")),
		testSessionRun("loop1", 1, testSessionContinues("loop2")),
	)
	for runId, key := range map[string]string{"a": "d", "b": "c", "c": "c", "d": "d", "gone": "d", "other": "", "": "", "loop1": ""} {
		index := sessions.sessionIndexOf(runId)
		found := ""
		if 0 <= index {
			found = sessions.row(index).Key
		}
		if found != key {
			t.Errorf("run %q is in session %q, not %q", runId, found, key)
		}
	}
}

// What a row offers is what the claims prove, and nothing else is ever free.
func TestSidecarSessionsActions(t *testing.T) {
	unknown := func(run *sidecarSessionRun) {
		run.claimKnown = false
	}
	idle := sidecarSessionAgent{agentId: "a1", runId: "r"}
	working := sidecarSessionAgent{agentId: "a1", runId: "r", running: true}
	waiting := sidecarSessionAgent{agentId: "a1", runId: "r", waits: true}
	for _, test := range []struct {
		name       string
		run        func(run *sidecarSessionRun)
		agent      *sidecarSessionAgent
		current    bool
		noDeviceId bool
		action     string
		holder     string
	}{
		{name: "free", action: SidecarSessionActionSwitch},
		{name: "not proven", run: unknown, action: SidecarSessionActionUnavailable},
		{name: "held by another", run: testSessionHeldBy(testSessionsElsewhere), action: SidecarSessionActionJoin, holder: testSessionsElsewhere},
		{name: "held by another, with an agent here", run: testSessionHeldBy(testSessionsElsewhere), agent: &idle,
			action: SidecarSessionActionUnavailable, holder: testSessionsElsewhere},
		{name: "held, on a device that is not known", run: testSessionHeldBy(testSessionsElsewhere), noDeviceId: true,
			action: SidecarSessionActionUnavailable, holder: testSessionsElsewhere},
		{name: "held here with no agent", run: testSessionHeldBy(testSessionsHere), action: SidecarSessionActionUnavailable},
		{name: "an agent here", agent: &idle, action: SidecarSessionActionOpen},
		{name: "an agent here, not proven", agent: &idle, run: unknown, action: SidecarSessionActionOpen},
		{name: "waits to go on here", agent: &waiting, action: SidecarSessionActionUnavailable},
		{name: "waits to go on here, and another has it", run: testSessionHeldBy(testSessionsElsewhere), agent: &waiting,
			action: SidecarSessionActionJoin, holder: testSessionsElsewhere},
		{name: "current", agent: &idle, current: true, action: SidecarSessionActionCompact},
		{name: "current and working", agent: &working, current: true, action: SidecarSessionActionWorking},
	} {
		scope := testSessionsScope()
		if test.agent != nil {
			scope.agents = []sidecarSessionAgent{*test.agent}
		}
		if test.current {
			scope.currentAgentId = "a1"
		}
		if test.noDeviceId {
			scope.deviceId = ""
		}
		run := testSessionRun("r", 1)
		if test.run != nil {
			test.run(&run)
		}
		row := testSessions(scope, run).row(0)
		if row.Action != test.action || row.HolderDeviceId != test.holder || row.Current != test.current || row.InUseHere != (test.agent != nil) ||
			row.AgentId != "" && test.agent.waits {
			t.Errorf("%s: %+v", test.name, *row)
		}
	}
	// a run named twice is one row, and no one is proven to hold it
	twice := testSessions(testSessionsScope(), testSessionRun("r", 2), testSessionRun("r", 2, testSessionHeldBy(testSessionsElsewhere)))
	if twice.count() != 1 || twice.row(0).Action != SidecarSessionActionUnavailable {
		t.Errorf("a run named twice: %d rows, %+v", twice.count(), *twice.row(0))
	}
}

// Only the session whose agent the app's close cut off says so.
func TestSidecarSessionsRowSaysThatItWasCutOff(t *testing.T) {
	sessions := testSessions(testSessionsScope(
		sidecarSessionAgent{agentId: "a1", runId: "r1", cutOff: true},
		sidecarSessionAgent{agentId: "a2", runId: "r2"},
	), testSessionRun("r1", 3), testSessionRun("r2", 2), testSessionRun("r3", 1))
	for i, cutOff := range []bool{true, false, false} {
		if row := sessions.row(i); row.CutOff != cutOff {
			t.Errorf("%s: %+v", row.Key, *row)
		}
	}
}

func TestSidecarSessionsRowSaysWhereItRanAndItsContext(t *testing.T) {
	scope := testSessionsScope(
		sidecarSessionAgent{agentId: "a1", name: "claude-code", runId: "r1", contextTokens: 180_000, contextWindow: 200_000},
		sidecarSessionAgent{agentId: "a2", name: "other", runId: "r2", contextTokens: 1, contextWindow: 2},
	)
	scope.currentAgentId = "a1"
	sessions := testSessions(scope,
		testSessionRun("r1", 9, func(run *sidecarSessionRun) {
			run.deviceId = testSessionsHere
		}),
		testSessionRun("r2", 8, func(run *sidecarSessionRun) {
			run.label = "limiter-fix"
		}),
		testSessionRun("r3", 7, func(run *sidecarSessionRun) {
			run.deviceId = "33333333-3333-3333-3333-333333333333"
		}),
	)
	current, second, third := sessions.row(0), sessions.row(1), sessions.row(2)
	if current.Label != "claude-code" || !current.Here || current.DeviceName != "phone" || current.LastMillis != 9 ||
		current.ContextPercent != 90 || !current.ContextNearFull || current.ContextTokens != 180_000 || current.ContextWindow != 200_000 {
		t.Errorf("the current row: %+v", *current)
	}
	// the context is the current session's alone, and the record's name goes before the agent's
	if second.Label != "limiter-fix" || second.Here || second.DeviceName != "desk" || second.ContextPercent != -1 || second.ContextNearFull {
		t.Errorf("the second row: %+v", *second)
	}
	if third.Label != "" || third.Here || third.DeviceName != "" {
		t.Errorf("the third row: %+v", *third)
	}
	// with no device known, nothing is said to be here
	scope = testSessionsScope()
	scope.deviceId = ""
	if row := testSessions(scope, testSessionRun("r", 1, func(run *sidecarSessionRun) {
		run.deviceId = ""
	})).row(0); row.Here {
		t.Errorf("a row of no known device is here: %+v", *row)
	}
}

func TestSidecarSessionsOfOtherHarnesses(t *testing.T) {
	desk := sidecarSessionElsewhere{harnessId: "device:" + testSessionsElsewhere, harnessName: "desk", deviceId: testSessionsElsewhere, agentId: "e1", name: "triage", runId: "r1"}
	box := sidecarSessionElsewhere{harnessId: "enclave:build-box", harnessName: "build-box", deviceId: "enclave:build-box", agentId: "e2", name: "release-notes", runId: "z"}
	scope := testSessionsScope(sidecarSessionAgent{agentId: "a1", runId: "r3"})
	scope.elsewhere = []sidecarSessionElsewhere{desk, box,
		// an agent here has this one open, and it is this device that knows
		{harnessId: "enclave:build-box", harnessName: "build-box", deviceId: "enclave:build-box", agentId: "e3", runId: "r3"}}
	sessions := testSessions(scope,
		// the record does not know yet that it is held
		testSessionRun("r1", 9),
		testSessionRun("r2", 8),
		testSessionRun("r3", 7),
	)
	// one that the record does not list is the newest, as one that is only starting
	if keys := testSessionKeys(sessions); keys != "z r1 r2 r3" {
		t.Fatalf("the rows are %s", keys)
	}
	row := sessions.row(0)
	if row.Action != SidecarSessionActionJoin || row.HarnessId != "enclave:build-box" || row.HarnessAgentId != "e2" || row.HolderName != "build-box" ||
		row.DeviceName != "build-box" || row.Label != "release-notes" || row.LastMillis != 0 || row.Here || row.InUseHere {
		t.Errorf("an enclave's session: %+v", *row)
	}
	row = sessions.row(1)
	if row.Action != SidecarSessionActionJoin || row.HarnessId != "device:"+testSessionsElsewhere || row.HarnessAgentId != "e1" ||
		row.HolderDeviceId != testSessionsElsewhere || row.HolderName != "desk" || row.LastMillis != 9 {
		t.Errorf("a session that its harness says is open: %+v", *row)
	}
	if row = sessions.row(2); row.Action != SidecarSessionActionSwitch || row.HarnessId != "" || row.HolderName != "" {
		t.Errorf("a session that nothing has open: %+v", *row)
	}
	if row = sessions.row(3); row.Action != SidecarSessionActionOpen || row.HarnessId != "" {
		t.Errorf("a session that an agent here has open: %+v", *row)
	}
	devices := []string{}
	for _, device := range sessions.devices().values {
		devices = append(devices, fmt.Sprintf("%s %d", device.Name, device.Count))
	}
	if text := strings.Join(devices, ", "); text != "desk 3, build-box 1" {
		t.Errorf("the places are %s", text)
	}
	alone := newSidecarSessions(scope, newSidecarSessionRuns([]sidecarSessionRun{testSessionRun("r1", 9)}).on("enclave:build-box"), "enclave:build-box")
	if keys := testSessionKeys(alone); keys != "z" {
		t.Errorf("the enclave's own rows are %s", keys)
	}
}

func TestSidecarPercentOf(t *testing.T) {
	for _, test := range []struct{ part, whole, percent int64 }{
		{0, 1, 0}, {29, 100, 29}, {1, 3, 33}, {999, 1000, 99}, {5, 5, 100}, {9, 5, 100},
		{1<<63 - 2, 1<<63 - 1, 99}, {1 << 62, 1<<63 - 1, 50},
	} {
		if percent := sidecarPercentOf(test.part, test.whole); percent != test.percent {
			t.Errorf("%d of %d is %d percent, not %d", test.part, test.whole, percent, test.percent)
		}
	}
}

func TestSidecarSessionsHeadings(t *testing.T) {
	scope := testSessionsScope(sidecarSessionAgent{agentId: "new", runId: "new"})
	scope.days = sidecarSessionDays{todayStartMillis: 1000, yesterdayStartMillis: 900, weekStartMillis: 300}
	groupsOf := func(times ...int64) string {
		runs := []sidecarSessionRun{}
		for i, at := range times {
			runs = append(runs, testSessionRun(fmt.Sprintf("r%02d", i), at))
		}
		sessions := testSessions(scope, runs...)
		text := ""
		for _, group := range sessions.groups().getAll() {
			text += fmt.Sprintf("%s=%d ", group.Period, group.Count)
		}
		// the headings and the rows' own periods say the same
		counts := map[string]int{}
		for i := range sessions.count() {
			counts[sessions.row(i).Period] += 1
		}
		for _, group := range sessions.groups().getAll() {
			if counts[group.Period] != group.Count {
				t.Errorf("%s stands over %d rows, and %d say it", group.Period, group.Count, counts[group.Period])
			}
		}
		return strings.TrimSpace(text)
	}
	times := []int64{2000, 1000, 999, 900, 899, 300, 299, 1, 1, 1, 1}
	if groups := groupsOf(times...); groups != "today=3 yesterday=2 past_week=2 earlier=5" {
		t.Errorf("twelve rows: %s", groups)
	}
	if groups := groupsOf(950); groups != "today=1 yesterday=1" {
		t.Errorf("a short list has no headings: %s", groups)
	}
	if groups := groupsOf(slices.Repeat([]int64{1}, 13)...); groups != "today=1 earlier=13" {
		t.Errorf("a heading with no rows shows: %s", groups)
	}
	scope.days = sidecarSessionDays{}
	if groups := groupsOf(slices.Repeat([]int64{1}, 13)...); groups != "" {
		t.Errorf("headings with no calendar: %s", groups)
	}
}

func TestSidecarSessionsDevices(t *testing.T) {
	here := func(run *sidecarSessionRun) {
		run.deviceId = testSessionsHere
	}
	scope := testSessionsScope(sidecarSessionAgent{agentId: "new", runId: "new"}, sidecarSessionAgent{agentId: "old", runId: "a"})
	runs := newSidecarSessionRuns([]sidecarSessionRun{
		testSessionRun("d", 4), testSessionRun("c", 3), testSessionRun("b", 2, testSessionContinues("a")), testSessionRun("a", 1, here),
	})
	devicesOf := func(sessions *sidecarSessions) string {
		text := ""
		for _, device := range sessions.devices().getAll() {
			text += fmt.Sprintf("%s here=%t %d, ", device.Name, device.Here, device.Count)
		}
		return text
	}
	for range 4 {
		if devices := devicesOf(newSidecarSessions(scope, runs, "")); devices != "phone here=true 2, desk here=false 3, " {
			t.Fatalf("the devices are %s", devices)
		}
	}
	for deviceId, keys := range map[string]string{testSessionsHere: "new a", testSessionsElsewhere: "d c b", "none": ""} {
		if shown := testSessionKeys(newSidecarSessions(scope, runs.on(deviceId), deviceId)); shown != keys {
			t.Errorf("the rows of %s are %q, not %q", deviceId, shown, keys)
		}
	}
}

func testSessionFiles(paths ...string) []SidecarSessionFile {
	files := []SidecarSessionFile{}
	for _, path := range paths {
		files = append(files, SidecarSessionFile{Path: path, AgentId: "agent"})
	}
	return files
}

func TestSidecarSessionsSearchRows(t *testing.T) {
	scope := testSessionsScope()
	all := testSessions(scope,
		testSessionRun("c", 3, testSessionContinues("b")), testSessionRun("b", 2), testSessionRun("a", 1, func(run *sidecarSessionRun) {
			run.deviceId = testSessionsHere
		}))
	found := all.matching([]sidecarSessionMatch{
		{run: testSessionRun("a", 1), files: testSessionFiles("src/x.go")},
		{run: testSessionRun("b", 2), files: testSessionFiles("src/y.go")},
		{run: testSessionRun("c", 3), files: testSessionFiles("src/y.go", "src/z.go")},
		{run: testSessionRun("unlisted", 9)},
	}, "")
	if keys := testSessionKeys(found); keys != "unlisted c a" {
		t.Fatalf("the search found %q", keys)
	}
	if files := found.row(1).Files; files.Len() != 2 || files.Get(0).Path != "src/y.go" || files.Get(1).Path != "src/z.go" ||
		files.Get(1).AgentId != "agent" {
		t.Errorf("the session's files are %+v", files)
	}
	// it is in no session that was read, so nothing says that it is free
	if row := found.row(0); row.Action != SidecarSessionActionUnavailable {
		t.Errorf("a run in no session: %+v", *row)
	}
	if row := found.row(1); row.Action != SidecarSessionActionSwitch {
		t.Errorf("a found session: %+v", *row)
	}
	if keys := testSessionKeys(all.matching([]sidecarSessionMatch{{run: testSessionRun("a", 1)}, {run: testSessionRun("b", 2)}}, testSessionsHere)); keys != "a" {
		t.Errorf("the search on this device found %q", keys)
	}
}

func TestSidecarSessionsPages(t *testing.T) {
	runs := []sidecarSessionRun{}
	for i := range 10 {
		// two of each time
		runs = append(runs, testSessionRun(fmt.Sprintf("r%d", i), int64(1+i/2)))
	}
	sessions := testSessions(testSessionsScope(sidecarSessionAgent{agentId: "new", runId: "new"}), runs...)
	row := func(key string) *SidecarSessionRow {
		if index := sessions.indexOf(key); 0 <= index {
			return sessions.row(index)
		}
		t.Fatalf("no row %s", key)
		return nil
	}
	for _, test := range []struct {
		name    string
		request sidecarPageRequest[SidecarSessionRow]
		keys    string
		more    bool
	}{
		{"the newest", sidecarPageRequest[SidecarSessionRow]{older: true, rowCount: 3}, "new r9 r8", true},
		{"all", sidecarPageRequest[SidecarSessionRow]{older: true, rowCount: 30}, "new r9 r8 r7 r6 r5 r4 r3 r2 r1 r0", false},
		{"older", sidecarPageRequest[SidecarSessionRow]{from: row("r8"), older: true, rowCount: 3}, "r7 r6 r5", true},
		{"older and itself", sidecarPageRequest[SidecarSessionRow]{from: row("r8"), inclusive: true, older: true, rowCount: 3}, "r8 r7 r6", true},
		{"the last", sidecarPageRequest[SidecarSessionRow]{from: row("r1"), older: true, rowCount: 3}, "r0", false},
		{"past the last", sidecarPageRequest[SidecarSessionRow]{from: row("r0"), older: true, rowCount: 3}, "", false},
		{"newer", sidecarPageRequest[SidecarSessionRow]{from: row("r5"), rowCount: 3}, "r8 r7 r6", true},
		{"newer and itself", sidecarPageRequest[SidecarSessionRow]{from: row("r9"), inclusive: true, rowCount: 3}, "new r9", false},
		{"the oldest", sidecarPageRequest[SidecarSessionRow]{rowCount: 2}, "r1 r0", true},
		// a row that went: those of its own time are not skipped
		{"older than one that went", sidecarPageRequest[SidecarSessionRow]{from: &SidecarSessionRow{Key: "x", LastMillis: 4}, older: true, rowCount: 2}, "r7 r6", true},
		{"newer than one that went", sidecarPageRequest[SidecarSessionRow]{from: &SidecarSessionRow{Key: "x", LastMillis: 4}, rowCount: 2}, "r9 r8", true},
	} {
		page := sessions.page(&test.request)
		keys := []string{}
		for _, row := range page.rows {
			keys = append(keys, row.Key)
		}
		if found := strings.Join(keys, " "); found != test.keys || page.more != test.more || page.totalCount != 11 {
			t.Errorf("%s: %q, more %t, of %d", test.name, found, page.more, page.totalCount)
		}
	}
}

func TestSidecarSessionFilePath(t *testing.T) {
	for path, offered := range map[string]bool{
		"src/limiter.go": true, "README": true, "ur://repo/src/a.go": true, "": false, " src/a.go": false, "src/a.go ": false,
		"/etc/passwd": false, "../a": false, "src/../a": false, "./a": false, "src//a": false, `src\a`: false, "C:/a": false,
		"https://example.com/a": false, "ur://net/repo@topic/b": true, "ur://net/repo/": false, "ur://net/repo/../x": false, "ur://repo": false, "ur://repo/a": false, "ur:///a/b": false, "a\u202eb": false, "a\nb": false,
	} {
		if sidecarSessionFilePath(path, true) != offered {
			t.Errorf("%q is offered: %t", path, !offered)
		}
	}
	// a name of a workspace is the agent's, and one with no agent has none
	if sidecarSessionFilePath("src/a.go", false) || !sidecarSessionFilePath("ur://repo/src/a.go", false) {
		t.Error("a run with no agent offers a workspace name, or refuses a repository's")
	}
}

// A harness is one harness in both spellings of its device's id, and a name that is no device's stays as it is.
func TestSidecarHarnessNameHasOneText(t *testing.T) {
	const dashed, digits = "0a9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b", "0a9f1c223b4d4e5f8a6b7c8d9e0f1a2b"
	if sidecarHarnessNameOf(sidecarSessionHolderDevice+digits) != sidecarSessionHolderDevice+dashed ||
		sidecarHarnessNameOf(sidecarSessionHolderDevice+dashed) != sidecarSessionHolderDevice+dashed {
		t.Fatal("the two spellings of a device's harness differ")
	}
	for _, name := range []string{"", digits, SidecarHarnessEnclave + ":" + digits, sidecarSessionHolderDevice + "laptop"} {
		if sidecarHarnessNameOf(name) != name {
			t.Fatalf("%q was changed", name)
		}
	}
}
