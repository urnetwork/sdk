package sdk

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The in-app re-engagement rules (reengage_in_app.go) on an injected clock and
// a temporary state dir, with the events captured.

type testingReengageClock struct {
	now time.Time
}

func (self *testingReengageClock) Now() time.Time {
	return self.now
}

func (self *testingReengageClock) advance(d time.Duration) {
	self.now = self.now.Add(d)
}

type testingReengage struct {
	clock     *testingReengageClock
	events    []*ClientEvent
	reengage  *ReengageInApp
	statePath string
}

// testingNewReengage makes a ReengageInApp for platform whose clock starts at
// start (UTC), persisting to a fresh temporary dir.
func testingNewReengage(t *testing.T, platform string, start time.Time) *testingReengage {
	statePath := filepath.Join(t.TempDir(), reengageStateFileName)
	return testingOpenReengage(platform, start, statePath)
}

func testingOpenReengage(platform string, start time.Time, statePath string) *testingReengage {
	harness := &testingReengage{
		clock:     &testingReengageClock{now: start},
		statePath: statePath,
	}
	harness.reengage = newReengageInApp(
		defaultReengageInAppSettings(),
		statePath,
		platform,
		harness.clock.Now,
		func(event *ClientEvent) {
			harness.events = append(harness.events, event)
		},
		true,
	)
	return harness
}

func (self *testingReengage) eventNames() []string {
	names := []string{}
	for _, event := range self.events {
		names = append(names, event.Name)
	}
	return names
}

func (self *testingReengage) eventsNamed(name string) []*ClientEvent {
	out := []*ClientEvent{}
	for _, event := range self.events {
		if event.Name == name {
			out = append(out, event)
		}
	}
	return out
}

func testingEventProps(t *testing.T, event *ClientEvent) map[string]any {
	props := map[string]any{}
	connect.AssertEqual(t, nil, json.Unmarshal([]byte(event.PropsJson()), &props))
	return props
}

func testingPlanFireTimes(plan *LocalNotificationPlan) map[int]time.Time {
	fireTimes := map[int]time.Time{}
	for _, notification := range plan.Notifications.getAll() {
		fireTimes[notification.Day] = time.UnixMilli(notification.FireAtUnixMillis).UTC()
	}
	return fireTimes
}

func testingPlanResult(variant string, highlights ...*ReengageHighlight) *SubscriptionBalanceResult {
	result := &SubscriptionBalanceResult{}
	if variant != "" {
		experiments := NewExperimentAssignmentList()
		experiments.Add(&ExperimentAssignment{
			Surface:      ExperimentSurfaceReengageReminder,
			ExperimentId: "reengage_reminder_test",
			Variant:      variant,
		})
		result.Experiments = experiments
	}
	if highlights != nil {
		list := NewReengageHighlightList()
		list.addAll(highlights...)
		result.ReengageHighlights = list
	}
	return result
}

var testingReengageStart = time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

const testingDay = 24 * time.Hour

func writeTestingFile(path string, content string) error {
	return os.WriteFile(path, []byte(content), 0600)
}

// A connection schedules one pending reminder per reminder day, at 14 and 30
// days after it, under the two reminder keys.
func TestReengageReminderPlanSchedulesDay14AndDay30(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	plan := h.reengage.RecordConnected(true, 0)

	connect.AssertEqual(t, []string{"reengage.reminder.14", "reengage.reminder.30"}, plan.Keys.getAll())
	connect.AssertEqual(t, []string{"reengage.reminder.14", "reengage.reminder.30"}, ReengageReminderKeys().getAll())
	connect.AssertEqual(t, 2, plan.Notifications.Len())
	fireTimes := testingPlanFireTimes(plan)
	connect.AssertEqual(t, testingReengageStart.Add(14*testingDay), fireTimes[14])
	connect.AssertEqual(t, testingReengageStart.Add(30*testingDay), fireTimes[30])
	for _, notification := range plan.Notifications.getAll() {
		connect.AssertEqual(t, LocalNotificationKindReengageReminder, notification.Kind)
		connect.AssertEqual(t, "", notification.Highlight)
	}
}

// A device never seen connected keeps nothing pending (and the plan still
// names the keys to cancel).
func TestReengageReminderPlanNeverConnectedSchedulesNothing(t *testing.T) {
	h := testingNewReengage(t, EventPlatformIos, testingReengageStart)
	plan := h.reengage.GetReminderPlan(true, 0)
	connect.AssertEqual(t, 2, plan.Keys.Len())
	connect.AssertEqual(t, 0, plan.Notifications.Len())
	connect.AssertEqual(t, -1, h.reengage.GetQuietDays())
	connect.AssertEqual(t, 0, len(h.events))
}

// Every connection cancels and reschedules: the pending reminders move to 14
// and 30 days after the newest connection.
func TestReengageReminderRescheduledOnEveryConnection(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.RecordConnected(true, 0)
	h.clock.advance(10 * testingDay)
	plan := h.reengage.RecordConnected(true, 0)
	reconnectedAt := testingReengageStart.Add(10 * testingDay)
	fireTimes := testingPlanFireTimes(plan)
	connect.AssertEqual(t, reconnectedAt.Add(14*testingDay), fireTimes[14])
	connect.AssertEqual(t, reconnectedAt.Add(30*testingDay), fireTimes[30])
	connect.AssertEqual(t, 0, h.reengage.GetQuietDays())

	// a start without a connection keeps the same schedule
	h.clock.advance(3 * testingDay)
	connect.AssertEqual(t, fireTimes, testingPlanFireTimes(h.reengage.GetReminderPlan(true, 0)))
	connect.AssertEqual(t, 3, h.reengage.GetQuietDays())
}

// The 14 and 30 day boundaries: a reminder that has fired leaves the plan, and
// after day 30 nothing is pending until the next connection.
func TestReengageReminderPlanBoundaries(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.RecordConnected(true, 0)

	h.clock.advance(14*testingDay - time.Millisecond)
	connect.AssertEqual(t, 2, h.reengage.GetReminderPlan(true, 0).Notifications.Len())
	h.clock.advance(time.Millisecond)
	plan := h.reengage.GetReminderPlan(true, 0)
	connect.AssertEqual(t, 1, plan.Notifications.Len())
	connect.AssertEqual(t, 30, plan.Notifications.Get(0).Day)

	h.clock.advance(16*testingDay - time.Millisecond)
	connect.AssertEqual(t, 1, h.reengage.GetReminderPlan(true, 0).Notifications.Len())
	h.clock.advance(time.Millisecond)
	plan = h.reengage.GetReminderPlan(true, 0)
	connect.AssertEqual(t, 0, plan.Notifications.Len())
	connect.AssertEqual(t, 2, plan.Keys.Len())
	connect.AssertEqual(t, 30, h.reengage.GetQuietDays())
}

// TakeDueReminder hands out the day 14 reminder from the end of its stretch
// (within the early slack) until the day 30 one is due, and the day 30 one
// from its own boundary.
func TestReengageTakeDueReminderBoundaries(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.RecordConnected(true, 0)

	h.clock.advance(14*testingDay - 6*time.Minute)
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(14, true))
	h.clock.advance(2 * time.Minute)
	reminder := h.reengage.TakeDueReminder(14, true)
	connect.AssertEqual(t, true, reminder != nil)
	connect.AssertEqual(t, 14, reminder.Day)
	connect.AssertEqual(t, "reengage.reminder.14", reminder.Key)
	// once per stretch
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(14, true))
	// the day 30 one is not due yet
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(30, true))

	h.clock.now = testingReengageStart.Add(30 * testingDay)
	reminder = h.reengage.TakeDueReminder(30, true)
	connect.AssertEqual(t, true, reminder != nil)
	connect.AssertEqual(t, 30, reminder.Day)
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(30, true))
	// days that are not reminder days
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(7, true))
}

// A day 14 reminder that comes due only after day 30 gives way to the day 30
// one: one notification, never two.
func TestReengageTakeDueReminderLateDay14GivesWay(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.RecordConnected(true, 0)
	h.clock.advance(30 * testingDay)
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(14, true))
	connect.AssertEqual(t, 30, h.reengage.TakeDueReminder(30, true).Day)
}

// A connection after the schedule cancels the reminder even when the
// platform's work still runs at the old time: the stretch moved.
func TestReengageTakeDueReminderCancelledByConnection(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.RecordConnected(true, 0)
	h.clock.advance(5 * testingDay)
	h.reengage.RecordConnected(true, 0)
	h.clock.now = testingReengageStart.Add(14 * testingDay)
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(14, true))

	// the new stretch's day 14 is due on its own boundary, once
	h.clock.now = testingReengageStart.Add(19 * testingDay)
	connect.AssertEqual(t, 14, h.reengage.TakeDueReminder(14, true).Day)
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(14, true))
}

// A reminder due outside the local daytime window moves to the window's next
// start, by the device's offset.
func TestReengageReminderFiresInsideTheLocalDaytimeWindow(t *testing.T) {
	offset := 2 * 60 * 60
	zone := time.FixedZone("", offset)

	// connected at 02:00 local: due at 02:00 local, moved to 09:00 that day
	early := time.Date(2026, 12, 1, 2, 0, 0, 0, zone)
	h := testingNewReengage(t, EventPlatformAndroid, early.UTC())
	fireTimes := testingPlanFireTimes(h.reengage.RecordConnected(true, offset))
	connect.AssertEqual(t, time.Date(2026, 12, 15, 9, 0, 0, 0, zone).UTC(), fireTimes[14])
	connect.AssertEqual(t, time.Date(2026, 12, 31, 9, 0, 0, 0, zone).UTC(), fireTimes[30])

	// connected at 22:30 local: moved to 09:00 the next day
	late := time.Date(2026, 12, 1, 22, 30, 0, 0, zone)
	h = testingNewReengage(t, EventPlatformAndroid, late.UTC())
	fireTimes = testingPlanFireTimes(h.reengage.RecordConnected(true, offset))
	connect.AssertEqual(t, time.Date(2026, 12, 16, 9, 0, 0, 0, zone).UTC(), fireTimes[14])

	// connected at 20:59 local: inside the window, unchanged
	evening := time.Date(2026, 12, 1, 20, 59, 0, 0, zone)
	h = testingNewReengage(t, EventPlatformAndroid, evening.UTC())
	fireTimes = testingPlanFireTimes(h.reengage.RecordConnected(true, offset))
	connect.AssertEqual(t, evening.Add(14*testingDay).UTC(), fireTimes[14])
}

// The Settings switch defaults on; off schedules nothing and hands out
// nothing, and a change is reported once.
func TestReengageSwitchDefaultsOnAndOffSchedulesNothing(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	connect.AssertEqual(t, true, h.reengage.GetRemindersEnabled())

	h.reengage.SetRemindersEnabled(false)
	h.reengage.SetRemindersEnabled(false)
	connect.AssertEqual(t, false, h.reengage.GetRemindersEnabled())
	plan := h.reengage.RecordConnected(true, 0)
	connect.AssertEqual(t, 0, plan.Notifications.Len())
	connect.AssertEqual(t, 2, plan.Keys.Len())
	h.clock.advance(14 * testingDay)
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(14, true))

	h.reengage.SetRemindersEnabled(true)
	connect.AssertEqual(t, 1, h.reengage.GetReminderPlan(true, 0).Notifications.Len())

	changes := h.eventsNamed(EventReengageReminderSettingChanged)
	connect.AssertEqual(t, 2, len(changes))
	connect.AssertEqual(t, `{"enabled":false}`, changes[0].PropsJson())
	connect.AssertEqual(t, `{"enabled":true}`, changes[1].PropsJson())
}

// Without notification permission nothing is scheduled or handed out.
func TestReengageNoPermissionSchedulesNothing(t *testing.T) {
	h := testingNewReengage(t, EventPlatformIos, testingReengageStart)
	connect.AssertEqual(t, 0, h.reengage.RecordConnected(false, 0).Notifications.Len())
	h.clock.advance(14 * testingDay)
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(14, false))
	connect.AssertEqual(t, 14, h.reengage.TakeDueReminder(14, true).Day)
}

// The test's holdout arm schedules nothing but reports its virtual schedule on
// the same clock; any other arm, and no assignment, schedules the reminders.
func TestReengageHoldoutArmSchedulesNothingButReports(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.SetPlan(testingPlanResult(ExperimentVariantHoldout))
	plan := h.reengage.RecordConnected(true, 0)
	connect.AssertEqual(t, 0, plan.Notifications.Len())
	h.clock.advance(14 * testingDay)
	connect.AssertEqual(t, (*LocalNotification)(nil), h.reengage.TakeDueReminder(14, true))

	scheduled := h.eventsNamed(EventReengageReminderScheduled)
	connect.AssertEqual(t, 1, len(scheduled))
	props := testingEventProps(t, scheduled[0])
	connect.AssertEqual(t, "reengage_reminder_test", props["experiment"])
	connect.AssertEqual(t, ExperimentVariantHoldout, props["variant"])
	connect.AssertEqual(t, 14.0, props["day"])
	connect.AssertEqual(t, float64(14*24*60*60), props["fire_in_s"])

	control := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	control.reengage.SetPlan(testingPlanResult("control"))
	connect.AssertEqual(t, 2, control.reengage.RecordConnected(true, 0).Notifications.Len())
	connect.AssertEqual(t, "control", testingEventProps(t, control.eventsNamed(EventReengageReminderScheduled)[0])["variant"])

	unassigned := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	connect.AssertEqual(t, 2, unassigned.reengage.RecordConnected(true, 0).Notifications.Len())
	_, hasVariant := testingEventProps(t, unassigned.eventsNamed(EventReengageReminderScheduled)[0])["variant"]
	connect.AssertEqual(t, false, hasVariant)
}

// A plan response without the surface clears a held arm (the test stopped);
// one without the items keeps the last items (an older server).
func TestReengageSetPlanFollowsTheLatestAssignment(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.SetPlan(testingPlanResult(ExperimentVariantHoldout, &ReengageHighlight{
		Id:         ReengageHighlightConnectionFixes,
		Platform:   EventPlatformAndroid,
		ReleasedAt: "2026-12-05T00:00:00Z",
	}))
	connect.AssertEqual(t, 0, h.reengage.RecordConnected(true, 0).Notifications.Len())

	h.reengage.SetPlan(testingPlanResult(""))
	connect.AssertEqual(t, 2, h.reengage.GetReminderPlan(true, 0).Notifications.Len())

	h.clock.now = time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)
	connect.AssertEqual(t, ReengageHighlightConnectionFixes, h.reengage.TakeDueReminder(14, true).Highlight)

	// the same list again writes nothing
	info, err := os.Stat(h.statePath)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, nil, os.Chtimes(h.statePath, info.ModTime().Add(-time.Hour), info.ModTime().Add(-time.Hour)))
	h.reengage.SetPlan(testingPlanResult("", &ReengageHighlight{
		Id:         ReengageHighlightConnectionFixes,
		Platform:   EventPlatformAndroid,
		ReleasedAt: "2026-12-05T00:00:00Z",
	}))
	unchanged, err := os.Stat(h.statePath)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, info.ModTime().Add(-time.Hour), unchanged.ModTime())

	// an empty list replaces the items
	h.reengage.SetPlan(testingPlanResult("", []*ReengageHighlight{}...))
	h.reengage.SetPlan(&SubscriptionBalanceResult{ReengageHighlights: NewReengageHighlightList()})
	h.clock.now = time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	connect.AssertEqual(t, "", h.reengage.TakeDueReminder(30, true).Highlight)
}

// The schedule is reported at most once per connection day, in either arm,
// with the permission and the switch.
func TestReengageScheduleReportedOncePerConnectionDay(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.SetPlan(testingPlanResult("control"))
	h.reengage.RecordConnected(true, 0)
	h.clock.advance(2 * time.Hour)
	h.reengage.RecordConnected(true, 0)
	h.reengage.GetReminderPlan(true, 0)
	connect.AssertEqual(t, 1, len(h.eventsNamed(EventReengageReminderScheduled)))

	h.clock.advance(testingDay)
	h.reengage.SetRemindersEnabled(false)
	h.reengage.RecordConnected(false, 0)
	scheduled := h.eventsNamed(EventReengageReminderScheduled)
	connect.AssertEqual(t, 2, len(scheduled))
	props := testingEventProps(t, scheduled[1])
	connect.AssertEqual(t, false, props["permission"])
	connect.AssertEqual(t, false, props["enabled"])
	connect.AssertEqual(t, 14.0, props["day"])
	for _, event := range h.events {
		connect.AssertEqual(t, nil, checkClientEvent(event))
	}
}

// The reminder names a change released for the device's platform after its
// last connection, as known when it comes due; the plan made at the
// connection can know none yet.
func TestReengageReminderNamesAChangeReleasedSinceTheLastConnection(t *testing.T) {
	highlights := []*ReengageHighlight{
		{Id: ReengageHighlightConnectionFixes, Platform: EventPlatformAndroid, ReleasedAt: "2026-12-05T00:00:00Z"},
		{Id: ReengageHighlightPostQuantum, Platform: EventPlatformWindows, ReleasedAt: "2026-12-05T00:00:00Z"},
		{Id: "outages", Platform: "*", ReleasedAt: "2026-12-05T00:00:00Z"},
	}
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.SetPlan(testingPlanResult("", highlights...))
	plan := h.reengage.RecordConnected(true, 0)
	connect.AssertEqual(t, "", plan.Notifications.Get(0).Highlight)

	h.clock.now = testingReengageStart.Add(14 * testingDay)
	connect.AssertEqual(t, ReengageHighlightConnectionFixes, h.reengage.TakeDueReminder(14, true).Highlight)
	// an app start after the release schedules the named change
	connect.AssertEqual(t, ReengageHighlightConnectionFixes, h.reengage.GetReminderPlan(true, 0).Notifications.Get(0).Highlight)

	// another platform: not its change; the unknown id is ignored
	ios := testingNewReengage(t, EventPlatformIos, testingReengageStart)
	ios.reengage.SetPlan(testingPlanResult("", highlights...))
	ios.reengage.RecordConnected(true, 0)
	ios.clock.now = testingReengageStart.Add(14 * testingDay)
	connect.AssertEqual(t, "", ios.reengage.TakeDueReminder(14, true).Highlight)
}

// A change released before the last connection is not news; one released
// after now is not yet true.
func TestReengageHighlightMustFallBetweenLastConnectionAndNow(t *testing.T) {
	h := testingNewReengage(t, EventPlatformLinux, testingReengageStart)
	h.reengage.SetPlan(testingPlanResult("",
		&ReengageHighlight{Id: ReengageHighlightConnectionFixes, Platform: EventPlatformLinux, ReleasedAt: "2026-11-30T00:00:00Z"},
		&ReengageHighlight{Id: ReengageHighlightPostQuantum, Platform: EventPlatformLinux, ReleasedAt: "2027-01-01T00:00:00Z"},
	))
	h.reengage.RecordConnected(true, 0)
	h.clock.advance(14 * testingDay)
	connect.AssertEqual(t, "", h.reengage.TakeDueReminder(14, true).Highlight)
}

// A platform's own entry decides for it; "*" stands in for a platform without
// one. Country-scoped items need the device's region.
func TestReengageHighlightPlatformAndRegion(t *testing.T) {
	countries := NewStringList()
	countries.Add("CN")
	highlights := []*ReengageHighlight{
		// every platform on 12-05, but android only on 12-20
		{Id: ReengageHighlightConnectionFixes, Platform: "*", ReleasedAt: "2026-12-05"},
		{Id: ReengageHighlightConnectionFixes, Platform: EventPlatformAndroid, ReleasedAt: "2026-12-20"},
		{Id: ReengageHighlightConnectionRegion, Platform: "*", ReleasedAt: "2026-12-05", Countries: countries},
	}
	at := testingReengageStart.Add(14 * testingDay)

	macos := testingNewReengage(t, EventPlatformMacos, testingReengageStart)
	macos.reengage.SetPlan(testingPlanResult("", highlights...))
	macos.reengage.RecordConnected(true, 0)
	macos.clock.now = at
	connect.AssertEqual(t, ReengageHighlightConnectionFixes, macos.reengage.TakeDueReminder(14, true).Highlight)

	android := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	android.reengage.SetPlan(testingPlanResult("", highlights...))
	android.reengage.RecordConnected(true, 0)
	android.clock.now = at
	connect.AssertEqual(t, "", android.reengage.TakeDueReminder(14, true).Highlight)

	region := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	region.reengage.SetPlan(testingPlanResult("", highlights...))
	region.reengage.SetDeviceRegion("cn")
	region.reengage.RecordConnected(true, 0)
	region.clock.now = at
	connect.AssertEqual(t, ReengageHighlightConnectionRegion, region.reengage.TakeDueReminder(14, true).Highlight)
}

// An item bounded to last connections in [from, to) is news only to those.
func TestReengageHighlightLastConnectionBounds(t *testing.T) {
	bounded := &ReengageHighlight{
		Id:              ReengageHighlightConnectionFixes,
		Platform:        "*",
		ReleasedAt:      "2026-12-10",
		LastConnectFrom: "2026-11-01",
		LastConnectTo:   "2026-12-01",
	}
	h := testingNewReengage(t, EventPlatformWindows, testingReengageStart)
	h.reengage.SetPlan(testingPlanResult("", bounded))
	h.reengage.RecordConnected(true, 0)
	h.clock.advance(14 * testingDay)
	// last connected 12-01 15:00, at or after the bound
	connect.AssertEqual(t, "", h.reengage.TakeDueReminder(14, true).Highlight)

	inside := testingNewReengage(t, EventPlatformWindows, time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	inside.reengage.SetPlan(testingPlanResult("", bounded))
	inside.reengage.RecordConnected(true, 0)
	inside.clock.advance(14 * testingDay)
	connect.AssertEqual(t, ReengageHighlightConnectionFixes, inside.reengage.TakeDueReminder(14, true).Highlight)
}

// The welcome-back sheet: never on a fresh install, from the first start after
// 30 quiet days, at most once per 90 days, with up to three changes.
func TestReengageWelcomeBackEligibility(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	connect.AssertEqual(t, (*ReengageWelcomeBack)(nil), h.reengage.GetWelcomeBack())
	h.clock.advance(400 * testingDay)
	connect.AssertEqual(t, (*ReengageWelcomeBack)(nil), h.reengage.GetWelcomeBack())

	connectedAt := h.clock.now
	h.reengage.SetPlan(testingPlanResult("",
		&ReengageHighlight{Id: ReengageHighlightPostQuantum, Platform: "*", ReleasedAt: connectedAt.Add(2 * testingDay).Format(time.RFC3339)},
		&ReengageHighlight{Id: ReengageHighlightConnectionFixes, Platform: EventPlatformAndroid, ReleasedAt: connectedAt.Add(3 * testingDay).Format(time.RFC3339)},
	))
	h.reengage.RecordConnected(true, 0)
	h.clock.advance(30*testingDay - time.Millisecond)
	connect.AssertEqual(t, (*ReengageWelcomeBack)(nil), h.reengage.GetWelcomeBack())
	h.clock.advance(time.Millisecond)
	welcomeBack := h.reengage.GetWelcomeBack()
	connect.AssertEqual(t, true, welcomeBack != nil)
	connect.AssertEqual(t, 30, welcomeBack.QuietDays)
	// in the program's order, not the release order
	connect.AssertEqual(t, []string{ReengageHighlightConnectionFixes, ReengageHighlightPostQuantum}, welcomeBack.Highlights.getAll())

	// asking does not use it up; showing does
	connect.AssertEqual(t, true, h.reengage.GetWelcomeBack() != nil)
	h.reengage.WelcomeBackShown()
	connect.AssertEqual(t, (*ReengageWelcomeBack)(nil), h.reengage.GetWelcomeBack())
	shown := h.eventsNamed(EventReengageWelcomeBackShown)
	connect.AssertEqual(t, 1, len(shown))
	connect.AssertEqual(t, `{"highlights":2,"quiet_days":30}`, shown[0].PropsJson())
	h.reengage.WelcomeBackDismissed()
	connect.AssertEqual(t, `{"quiet_days":30}`, h.eventsNamed(EventReengageWelcomeBackDismissed)[0].PropsJson())

	// quiet again for 30 days, but within 90 days of the last sheet
	h.reengage.RecordConnected(true, 0)
	h.clock.advance(59*testingDay + time.Hour)
	connect.AssertEqual(t, (*ReengageWelcomeBack)(nil), h.reengage.GetWelcomeBack())
	h.clock.advance(31 * testingDay)
	welcomeBack = h.reengage.GetWelcomeBack()
	connect.AssertEqual(t, true, welcomeBack != nil)
	connect.AssertEqual(t, 0, welcomeBack.Highlights.Len())
	h.reengage.WelcomeBackShown()
	h.reengage.WelcomeBackConnect()
	connect.AssertEqual(t, 1, len(h.eventsNamed(EventReengageWelcomeBackConnect)))
	for _, event := range h.events {
		connect.AssertEqual(t, nil, checkClientEvent(event))
	}
}

// The five answers are R2's, in its order; anything else is refused unsent.
func TestReengageStopReasons(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	connect.AssertEqual(t, []string{"stopped", "slow", "not_needed", "switched", "other"}, ReengageReasons().getAll())
	for _, reason := range ReengageReasons().getAll() {
		connect.AssertEqual(t, true, h.reengage.SubmitStopReason(reason))
	}
	connect.AssertEqual(t, false, h.reengage.SubmitStopReason("too_slow"))
	connect.AssertEqual(t, false, h.reengage.SubmitStopReason(""))
	submitted := h.eventsNamed(EventReengageReasonSubmitted)
	connect.AssertEqual(t, 5, len(submitted))
	connect.AssertEqual(t, `{"reason":"stopped","surface":"welcome_back"}`, submitted[0].PropsJson())
	for _, event := range submitted {
		connect.AssertEqual(t, nil, checkClientEvent(event))
	}
}

// The auto-connect offer: only after a connection, once per device, not where
// the platform has none, and never when it is already on.
func TestReengageAutoConnectOfferedOnce(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	connect.AssertEqual(t, false, h.reengage.ShouldOfferAutoConnect(true, false))
	h.reengage.RecordConnected(true, 0)
	// unavailable does not settle it
	connect.AssertEqual(t, false, h.reengage.ShouldOfferAutoConnect(false, false))
	connect.AssertEqual(t, true, h.reengage.ShouldOfferAutoConnect(true, false))
	// asking does not use it up; showing does
	connect.AssertEqual(t, true, h.reengage.ShouldOfferAutoConnect(true, false))
	h.reengage.AutoConnectOfferShown(ReengageAutoConnectAlwaysOn)
	h.reengage.AutoConnectOfferAccepted(ReengageAutoConnectAlwaysOn)
	connect.AssertEqual(t, false, h.reengage.ShouldOfferAutoConnect(true, false))
	connect.AssertEqual(t, []string{EventReengageAutoConnectShown, EventReengageAutoConnectAccepted}, h.eventNames()[1:])
	connect.AssertEqual(t, `{"kind":"always_on"}`, h.events[1].PropsJson())

	on := testingNewReengage(t, EventPlatformMacos, testingReengageStart)
	on.reengage.RecordConnected(true, 0)
	connect.AssertEqual(t, false, on.reengage.ShouldOfferAutoConnect(true, true))
	// already on settles it for good
	connect.AssertEqual(t, false, on.reengage.ShouldOfferAutoConnect(true, false))
}

// The state is the file: another instance on the same dir (another process)
// sees every change, and a corrupt file reads as the default state.
func TestReengageStatePersistsAcrossInstances(t *testing.T) {
	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	h.reengage.SetRemindersEnabled(false)
	h.reengage.RecordConnected(true, 0)

	other := testingOpenReengage(EventPlatformAndroid, testingReengageStart.Add(3*testingDay), h.statePath)
	connect.AssertEqual(t, false, other.reengage.GetRemindersEnabled())
	connect.AssertEqual(t, 3, other.reengage.GetQuietDays())
	other.reengage.SetRemindersEnabled(true)
	connect.AssertEqual(t, true, h.reengage.GetRemindersEnabled())

	connect.AssertEqual(t, nil, writeTestingFile(h.statePath, "{not json"))
	connect.AssertEqual(t, true, h.reengage.GetRemindersEnabled())
	connect.AssertEqual(t, -1, h.reengage.GetQuietDays())
}

// Without a local state dir the state is kept in memory.
func TestReengageWithoutStateDirKeepsStateInMemory(t *testing.T) {
	h := testingOpenReengage(EventPlatformWindows, testingReengageStart, "")
	h.reengage.RecordConnected(true, 0)
	h.reengage.SetRemindersEnabled(false)
	h.clock.advance(2 * testingDay)
	connect.AssertEqual(t, 2, h.reengage.GetQuietDays())
	connect.AssertEqual(t, false, h.reengage.GetRemindersEnabled())
}

// The apple app and its packet tunnel open one shared dir: a connection the
// tunnel records while the app is closed restarts the stretch for the app
// too (no reminder fires during it, no false welcome back), the tunnel, with
// no event queue, leaves the schedule report to the app, and Reset clears the
// dir at sign-out.
func TestReengageInDirSharesTheTunnelsConnections(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "group", "reengage")
	clock := &testingReengageClock{now: testingReengageStart}
	app := NewReengageInAppInDir(dir, EventPlatformIos, nil)
	app.now = clock.Now
	appEvents := []*ClientEvent{}
	app.emit = func(event *ClientEvent) { appEvents = append(appEvents, event) }
	app.reports = true
	tunnel := NewReengageInAppInDir(dir, EventPlatformIos, nil)
	tunnel.now = clock.Now

	app.RecordConnected(true, 0)
	connect.AssertEqual(t, 1, len(appEvents))

	// the tunnel stays up for 20 days with the app closed, and records it
	clock.advance(20 * testingDay)
	plan := tunnel.RecordConnected(true, 0)
	connect.AssertEqual(t, clock.now.Add(14*testingDay), time.UnixMilli(plan.Notifications.Get(0).FireAtUnixMillis).UTC())

	// the app's next start: quiet since the tunnel's connection, no sheet,
	// and it reports the stretch the tunnel left unreported
	clock.advance(29 * testingDay)
	connect.AssertEqual(t, 29, app.GetQuietDays())
	connect.AssertEqual(t, (*ReengageWelcomeBack)(nil), app.GetWelcomeBack())
	app.GetReminderPlan(true, 0)
	connect.AssertEqual(t, 2, len(appEvents))
	props := testingEventProps(t, appEvents[1])
	connect.AssertEqual(t, 30.0, props["day"])

	app.Reset()
	connect.AssertEqual(t, -1, tunnel.GetQuietDays())
	connect.AssertEqual(t, 0, app.GetReminderPlan(true, 0).Notifications.Len())
}
