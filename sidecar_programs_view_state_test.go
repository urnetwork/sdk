//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

const (
	testProgramMigration = "00000000-0000-4000-8000-000000000101"
	testProgramWeekly    = "00000000-0000-4000-8000-000000000102"
)

func testProgramList(t *testing.T, encoded string, withStatus bool) *sidecarProgramList {
	t.Helper()
	list, ok := newSidecarProgramList([]byte(encoded), withStatus, testWorkNow)
	if !ok {
		t.Fatal("no list")
	}
	return list
}

func TestProgramListHoldsEachProgramOnceInItsFirstSection(t *testing.T) {
	encoded, err := os.ReadFile("testdata/app/programs/list-status.json")
	if err != nil {
		t.Fatal(err)
	}
	list, ok := newSidecarProgramList(encoded, true, time.UnixMilli(1_797_336_000_000))
	if !ok {
		t.Fatal("no list")
	}
	shown := []string{}
	for _, row := range list.rows {
		shown = append(shown, row.section+" "+row.Name)
	}
	connect.AssertEqual(t, []string{"running Repo migration", "favorites Weekly report", "recent Support mail", "other Nightly review"}, shown)
	// the core that gave this answer read every source, so nothing is missing; one without schedules says so
	connect.AssertEqual(t, false, list.partial)
	answer := map[string]json.RawMessage{}
	if err := json.Unmarshal(encoded, &answer); err != nil {
		t.Fatal(err)
	}
	answer["unavailable"] = json.RawMessage(`[{"source":"schedules","reason":"unavailable"}]`)
	unread, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	part := testProgramList(t, string(unread), true)
	connect.AssertEqual(t, true, part.partial)
	connect.AssertEqual(t, len(list.rows), len(part.rows))
	connect.AssertEqual(t, 4, len(list.statuses))

	running := list.rows[0]
	connect.AssertEqual(t, testProgramMigration, running.Key)
	connect.AssertEqual(t, SidecarProgramKindPrompt, running.Kind)
	connect.AssertEqual(t, SidecarProgramPlace{Kind: SidecarProgramPlaceThisDevice, RunningCount: 1}, *running.Places.Get(0))
	connect.AssertEqual(t, true, running.HasSpendToday && running.SpendTodayNanoUsd == 0)
	connect.AssertEqual(t, true, running.CanStop && running.CanSchedule)
	connect.AssertEqual(t, true, list.rows[1].Favorite)

	row := running.shown(list.statuses[testProgramMigration], SidecarProgramGroupingActivity)
	connect.AssertEqual(t, testWorkRunId, row.RunId)
	connect.AssertEqual(t, SidecarProgramNeedsYou, row.Group)
	groups := []string{}
	for _, row := range list.rows {
		groups = append(groups, row.shown(list.statuses[row.Key], SidecarProgramGroupingActivity).Group)
	}
	connect.AssertEqual(t, []string{SidecarProgramNeedsYou, SidecarProgramNotRunning, SidecarProgramIdle, SidecarProgramNotRunning}, groups)
}

func TestProgramListLeavesOutARowThatContradictsItself(t *testing.T) {
	rows := []string{
		`{"id":"not-an-id","name":"A","agents_running":0,"agents_total":0}`,
		`{"id":"00000000-0000-0000-0000-000000000000","name":"B","agents_running":0,"agents_total":0}`,
		`{"id":"` + testProgramMigration + `","name":"  ","agents_running":0,"agents_total":0}`,
		`{"id":"` + testProgramMigration + `","name":"C","agents_total":1}`,
		`{"id":"` + testProgramMigration + `","name":"D","agents_running":2,"agents_total":1}`,
		`{"id":"0F5B4A96-8B12-4ECF-9A7B-5C6D7E8F90A1","name":"E","agents_running":0,"agents_total":0}`,
	}
	list := testProgramList(t, `{"all":[`+strings.Join(rows, ",")+`]}`, false)
	connect.AssertEqual(t, 0, len(list.rows))
	for _, encoded := range []string{``, `[]`, `null`, `{"all":`} {
		if _, ok := newSidecarProgramList([]byte(encoded), true, testWorkNow); ok {
			t.Fatalf("a list of %q", encoded)
		}
	}
}

func TestProgramListSaysUnavailableForAStatusItDoesNotHave(t *testing.T) {
	row := func(id string, more string) string {
		return `{"id":"` + id + `","name":"Weekly\u0000 report","agents_running":0,"agents_total":1` + more + `}`
	}
	other := `,"spend_today_nano_usd":null,"problem_count":-1,"status":{"v":1,"program":"` + testProgramMigration + `","run":null}`
	list := testProgramList(t, `{"all":[`+row(testProgramWeekly, other)+`],"unavailable":[{"source":"agents","reason":"unavailable"}]}`, true)
	connect.AssertEqual(t, true, list.partial)
	connect.AssertEqual(t, "Weekly report", list.rows[0].Name)
	connect.AssertEqual(t, false, list.rows[0].HasSpendToday)
	connect.AssertEqual(t, int64(0), list.rows[0].ProblemCount)
	// another program's status is not this one's
	connect.AssertEqual(t, SidecarWorkUnavailable, list.statuses[testProgramWeekly].status.State)
	// a list that was not asked for them says nothing of the statuses
	plain := testProgramList(t, `{"all":[`+row(testProgramWeekly, "")+`]}`, false)
	connect.AssertEqual(t, 0, len(plain.statuses))
	connect.AssertEqual(t, SidecarWorkLoading, plain.rows[0].shown(plain.statuses[testProgramWeekly], SidecarProgramGroupingSection).Status.State)
}

func TestProgramRowSaysWhereItCameFromAndWhatApplies(t *testing.T) {
	row := func(more string) *SidecarProgramRow {
		list := testProgramList(t, `{"recent":[{"id":"`+testProgramWeekly+`","name":"Weekly","agents_running":0,"agents_total":1,`+more+`}]}`, false)
		return list.rows[0]
	}
	for _, test := range []struct {
		more, kind, source string
		canSchedule        bool
	}{
		{more: `"kind":"prompt","trusted":true`, kind: SidecarProgramKindPrompt, canSchedule: true},
		{more: `"kind":"prompt"`, kind: SidecarProgramKindPrompt},
		{more: `"kind":"imported","source":"weekly.agentx","trusted":true`, kind: SidecarProgramKindImport, source: "weekly.agentx", canSchedule: true},
		{more: `"kind":"import","source":"acme/skills","trusted":true`, kind: SidecarProgramKindImport, source: "acme/skills"},
		{more: `"kind":"derived","parent":"` + testProgramMigration + `"`, kind: SidecarProgramKindDerived, source: testProgramMigration},
		{more: `"kind":"template","template_origin":"Tests, 1.2"`, kind: SidecarProgramKindTemplate, source: "Tests, 1.2"},
		{more: `"kind":"later","source":"x"`, kind: SidecarProgramKindUnknown},
	} {
		shown := row(test.more)
		if shown.Kind != test.kind || shown.Source != test.source || shown.CanSchedule != test.canSchedule || shown.CanStop {
			t.Fatalf("%s: %+v", test.more, shown)
		}
	}
	// a schedule with no next run carries the zero time
	connect.AssertEqual(t, int64(0), row(`"schedule":{"next_run":"0001-01-01T00:00:00Z","paused":true}`).NextRunAtMillis)
	scheduled := row(`"schedule":{"next_run":"2026-12-15T12:00:00Z"}`)
	connect.AssertEqual(t, int64(1_797_336_000_000), scheduled.NextRunAtMillis)
	connect.AssertEqual(t, false, scheduled.SchedulePaused)
}

func TestProgramQueryLooksInNamesAndGoals(t *testing.T) {
	list := testProgramList(t, fmt.Sprintf(`{"recent":[{"id":%q,"name":"Weekly Report","agents_running":1,"agents_total":1,"kind":"prompt",
		"places":[{"kind":"enclave","name":"ops","running":1}]}]}`, testProgramWeekly), false)
	status := newSidecarProgramStatus(testWorkObject(map[string]any{"progress.goal": "Answer the mail"}), testWorkNow)
	row := list.rows[0].shown(status, SidecarProgramGroupingSection)
	for query, matches := range map[sidecarProgramQuery]bool{
		{}:                                       true,
		{search: " report "}:                     true,
		{search: "ANSWER"}:                       true,
		{search: "migration"}:                    false,
		{activityGroup: SidecarProgramActive}:    true,
		{activityGroup: SidecarProgramIdle}:      false,
		{kind: SidecarProgramKindPrompt}:         true,
		{kind: SidecarProgramKindImport}:         false,
		{place: SidecarProgramPlaceEnclave}:      true,
		{place: SidecarProgramPlaceDevice}:       false,
		{search: "mail", place: "this_device"}:   false,
		{search: "mail", place: "enclave"}:       true,
		{search: "mail", kind: "prompt"}:         true,
		{search: "mail", activityGroup: "other"}: false,
	} {
		if query.matches(row) != matches {
			t.Fatalf("%+v: %t", query, !matches)
		}
	}
}

func TestSizeTiers(t *testing.T) {
	for count, size := range map[int]string{0: SidecarSizeSmall, 12: SidecarSizeSmall, 13: SidecarSizeMedium, 100: SidecarSizeMedium, 101: SidecarSizeLarge} {
		connect.AssertEqual(t, size, sidecarSizeOf(count))
	}
}
