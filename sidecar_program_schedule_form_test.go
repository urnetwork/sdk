//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// The core's lines, and whether these controls hold them. What the core itself
// says of each is held to it in TestScheduleTriggersAreTheCores.
var testScheduleTriggers = map[string]bool{
	"daily 07:00":                        true,
	"daily 00:00 due 23:59":              true,
	"daily 23:55 due 00:20":              true,
	"weekly mon 23:55":                   true,
	"weekly mon,wed,sun 09:00 due 10:00": true,
	"every 1h":                           true,
	"every 24h due in 1440m":             true,
	"every 2h due in 1m":                 true,
	"once 2028-02-29 06:30":              true,
	"once 2026-12-31 23:00 due 01:00":    true,

	"":                            false,
	"daily":                       false,
	"daily 7:00":                  false,
	"daily 24:00":                 false,
	"daily 07:00 ":                false,
	"daily 07:00 due 07:00":       false,
	"daily 07:00 due in 5m":       false,
	"daily 07:00 due 08:00 due 9": false,
	"weekly 09:00":                false,
	"weekly mon,mon 09:00":        false,
	"weekly monday 09:00":         false,
	"every 0h":                    false,
	"every 25h":                   false,
	"every 01h":                   false,
	"every 1h due in 61m":         false,
	"every 1h due in 0m":          false,
	"every 1h due 10:00":          false,
	"once 2027-02-29 06:30":       false,
	"once 2026-1-1 06:30":         false,
	"hourly":                      false,
	"DAILY 07:00":                 false,
}

func TestScheduleTriggersReadAndWriteTheSame(t *testing.T) {
	for text, fits := range testScheduleTriggers {
		trigger, ok := parseSidecarProgramTrigger(text)
		if ok != fits {
			t.Errorf("%q: %t", text, ok)
			continue
		}
		if made, problem := trigger.text(); ok && (made != text || problem != "") {
			t.Errorf("%q made %q, %q", text, made, problem)
		}
	}
}

func TestScheduleTriggersSayWhatTheyNeed(t *testing.T) {
	need := func(problem string, change func(trigger *sidecarProgramTrigger)) {
		trigger := newSidecarProgramTrigger()
		change(&trigger)
		if _, found := trigger.text(); found != problem {
			t.Errorf("%q, not %q", found, problem)
		}
	}
	need("", func(trigger *sidecarProgramTrigger) {})
	need(SidecarScheduleNeedsDays, func(trigger *sidecarProgramTrigger) {
		trigger.every = SidecarScheduleWeekly
		trigger.days = [7]bool{}
	})
	need(SidecarScheduleNeedsDate, func(trigger *sidecarProgramTrigger) {
		trigger.every = SidecarScheduleOnce
		trigger.date = "2027-02-30"
	})
	need(SidecarScheduleNeedsDue, func(trigger *sidecarProgramTrigger) {
		trigger.due = true
		trigger.dueHour, trigger.dueMinute = trigger.hour, trigger.minute
	})
	need(SidecarScheduleNeedsDue, func(trigger *sidecarProgramTrigger) {
		trigger.every = SidecarScheduleHourly
		trigger.due = true
		trigger.dueMinutes = 61
	})
}

func TestUsdIsExactOrRefused(t *testing.T) {
	for text, want := range map[string]int64{
		"0.000000001": 1, "0.05": 50_000_000, " 12 ": 12_000_000_000, "1.5": 1_500_000_000, "9000000000": 9_000_000_000_000_000_000,
	} {
		if amount, ok := parseSidecarUsd(text); !ok || amount != want {
			t.Errorf("%q: %d %t", text, amount, ok)
		}
	}
	for _, text := range []string{"", "0", "0.000000000", "1,5", "1.", ".5", "1.0000000001", "-1", "+1", "1e3", "$1", "9999999999", "10000000000", "٣"} {
		if amount, ok := parseSidecarUsd(text); ok {
			t.Errorf("%q: %d", text, amount)
		}
	}
}

func testScheduleRunners() []*SidecarProgramRunner {
	return []*SidecarProgramRunner{
		{Key: testProgramId(90), Name: "phone", Unfit: SidecarRunnerThisDevice},
		{Key: testProgramId(91), Name: "studio"},
		{Key: testProgramId(92), Name: "burner", Unfit: SidecarRunnerTemporary},
	}
}

// The form says that the schedule runs on the device in hand while that is the
// runner picked, so that the app can say what it runs with.
func TestScheduleFormSaysThatItRunsOnThisDevice(t *testing.T) {
	draft := newSidecarProgramScheduleDraft(nil, []*SidecarProgramRunner{
		{Key: testProgramId(90), Name: "laptop", This: true},
		{Key: testProgramId(91), Name: "studio"},
	})
	connect.AssertEqual(t, []any{"", false}, []any{draft.form().Runner, draft.form().OnThisDevice})
	draft.runner = testProgramId(90)
	connect.AssertEqual(t, true, draft.form().OnThisDevice)
	draft.runner = testProgramId(91)
	connect.AssertEqual(t, false, draft.form().OnThisDevice)

	// the only one that fits is picked, this computer too
	alone := newSidecarProgramScheduleDraft(nil, []*SidecarProgramRunner{{Key: testProgramId(90), Name: "laptop", This: true}})
	connect.AssertEqual(t, []any{testProgramId(90), true}, []any{alone.form().Runner, alone.form().OnThisDevice})
}

// A schedule that is changed keeps its time, zone, runner and limits, and says
// that what it reaches is not known; one this version can't show is not
// replaced by another time.
func TestScheduleFormTakesTheScheduleAsItIs(t *testing.T) {
	page := newSidecarJsonObject([]byte(`{"schedule_id":"` + testProgramId(7) + `","trigger":"weekly tue 08:30 due 09:00","zone":"Europe/Lisbon",
		"runner":"` + testProgramId(91) + `","catch_up_minutes":15,"pause_limit_minutes":60}`))
	form := func(object sidecarJsonObject) *SidecarProgramScheduleForm {
		draft := newSidecarProgramScheduleDraft(object, testScheduleRunners())
		return draft.form()
	}
	kept := form(page)
	connect.AssertEqual(t, kept.Every, SidecarScheduleWeekly)
	connect.AssertEqual(t, kept.Days.getAll(), []string{"tue"})
	connect.AssertEqual(t, []int{kept.Hour, kept.Minute, kept.DueHour, kept.DueMinute}, []int{8, 30, 9, 0})
	connect.AssertEqual(t, []int64{kept.CatchUpMinutes, kept.PauseMinutes}, []int64{15, 60})
	connect.AssertEqual(t, []string{kept.TimeZone, kept.Runner}, []string{"Europe/Lisbon", testProgramId(91)})
	connect.AssertEqual(t, kept.ReachUnread, true)

	page["trigger"] = []byte(`"monthly 1 08:30"`)
	page["runner"] = []byte(`"` + testProgramId(92) + `"`)
	other := form(page)
	connect.AssertEqual(t, other.Every, "")
	connect.AssertEqual(t, other.Runner, "")
	connect.AssertEqual(t, other.Problems.getAll(), []string{
		SidecarScheduleNeedsTime, SidecarScheduleNeedsRunner, SidecarScheduleNeedsRunBudget, SidecarScheduleNeedsMonthBudget,
	})

	fresh := form(nil)
	connect.AssertEqual(t, fresh.Runner, testProgramId(91))
	connect.AssertEqual(t, fresh.ReachUnread, false)
	connect.AssertEqual(t, []int64{fresh.CatchUpMinutes, fresh.PauseMinutes}, []int64{360, 1440})
}

func TestScheduleReachTakesOnlyNamesOfItsKind(t *testing.T) {
	draft := newSidecarProgramScheduleDraft(nil, nil)
	for _, bad := range [][2]string{
		{SidecarScheduleReachRecipient, "example.com"},
		{SidecarScheduleReachRecipient, "a@b"},
		{SidecarScheduleReachRecipient, "a@b.com, c@d.com"},
		{SidecarScheduleReachDomain, "*.example.com"},
		{SidecarScheduleReachDomain, "a@example.com"},
		{SidecarScheduleReachSite, "https://example.com"},
		{SidecarScheduleReachSite, "example..com"},
		{SidecarScheduleReachTool, "read files"},
		{SidecarScheduleReachTool, "re\u202ead"},
		{SidecarScheduleReachTool, " "},
		{"calendar", "x"},
	} {
		if draft.addReach(bad[0], bad[1]) {
			t.Errorf("%q was taken", bad)
		}
	}
	before := draft
	for _, name := range []string{" Example.com ", "example.com", "docs.example.com"} {
		if !draft.addReach(SidecarScheduleReachSite, name) {
			t.Errorf("%q was refused", name)
		}
	}
	connect.AssertEqual(t, draft.sites, []string{"example.com", "docs.example.com"})
	connect.AssertEqual(t, len(before.sites), 0)
	draft.removeReach(SidecarScheduleReachSite, "example.com")
	connect.AssertEqual(t, draft.sites, []string{"docs.example.com"})
}

func testScheduleFinish() *SidecarProgramFinish {
	return &SidecarProgramFinish{
		Repository: "work/site", Branch: "bot/fixes", Target: "main", Remote: "origin", Destination: "https://git.example/work/site",
		Practice: SidecarFinishPullRequest,
	}
}

// A finish names one branch, never a pattern, an option or a place with a
// credential in it.
func TestScheduleFinishesAreLiteralAndInOneOrder(t *testing.T) {
	draft := newSidecarProgramScheduleDraft(nil, nil)
	if draft.addFinish(testScheduleFinish()) {
		t.Fatal("a finish was taken before they were allowed")
	}
	draft.allowsFinish = true
	for name, change := range map[string]func(finish *SidecarProgramFinish){
		"a pattern":          func(finish *SidecarProgramFinish) { finish.Branch = "bot/*" },
		"an option":          func(finish *SidecarProgramFinish) { finish.Branch = "--force" },
		"its own target":     func(finish *SidecarProgramFinish) { finish.Target = finish.Branch },
		"a lock":             func(finish *SidecarProgramFinish) { finish.Branch = "bot/a.lock" },
		"a revision":         func(finish *SidecarProgramFinish) { finish.Branch = "main~1" },
		"a parent folder":    func(finish *SidecarProgramFinish) { finish.Repository = "../site" },
		"a folder's end":     func(finish *SidecarProgramFinish) { finish.Repository = "work/" },
		"a remote's path":    func(finish *SidecarProgramFinish) { finish.Remote = "origin/x" },
		"a credential":       func(finish *SidecarProgramFinish) { finish.Destination = "https://me:pass@git.example/site" },
		"another protocol":   func(finish *SidecarProgramFinish) { finish.Destination = "file:///home/site" },
		"a query":            func(finish *SidecarProgramFinish) { finish.Destination = "https://git.example/site?x" },
		"an unknown ending":  func(finish *SidecarProgramFinish) { finish.Practice = "force" },
		"a hidden character": func(finish *SidecarProgramFinish) { finish.Branch = "bot/\u200bfixes" },
		"nothing":            func(finish *SidecarProgramFinish) { finish.Remote = "" },
	} {
		finish := testScheduleFinish()
		change(finish)
		if draft.addFinish(finish) {
			t.Errorf("%s was taken", name)
		}
	}
	for _, branch := range []string{"b", "a", "B"} {
		finish := testScheduleFinish()
		finish.Branch = branch
		if !draft.addFinish(finish) || draft.addFinish(finish) {
			t.Errorf("%q was refused, or taken twice", branch)
		}
	}
	order := ""
	for _, finish := range draft.finishes {
		order += finish.Branch
	}
	connect.AssertEqual(t, order, "Bab")
}

// A length of time set elsewhere is offered beside the fixed ones, and a due
// time never past the next run.
func TestScheduleOffersFixedLengthsAndTheOneSet(t *testing.T) {
	draft := newSidecarProgramScheduleDraft(nil, nil)
	draft.trigger.hours, draft.trigger.dueMinutes, draft.catchUp = 2, 45, 90
	form := draft.form()
	connect.AssertEqual(t, form.HourChoices.getAll(), []int64{1, 2, 3, 4, 6, 8, 12, 24})
	connect.AssertEqual(t, form.DueChoices.getAll(), []int64{15, 30, 45, 60, 120})
	connect.AssertEqual(t, form.CatchUpChoices.getAll(), []int64{0, 60, 90, 360, 720, 1440, 4320})
	connect.AssertEqual(t, form.PauseChoices.getAll(), []int64{60, 360, 1440, 4320, 10080})
}
