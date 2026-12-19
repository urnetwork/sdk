package sdk

import (
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// testingScheduler applies local notification plans the way every app's one
// scheduler does: cancel every key the plan names, then schedule each of its
// notifications under its key.
type testingScheduler struct {
	pending map[string]*LocalNotification
}

func newTestingScheduler() *testingScheduler {
	return &testingScheduler{pending: map[string]*LocalNotification{}}
}

func (self *testingScheduler) apply(plan *LocalNotificationPlan) {
	if plan == nil {
		// leave what is pending as it is
		return
	}
	for _, key := range plan.Keys.getAll() {
		delete(self.pending, key)
	}
	for _, notification := range plan.Notifications.getAll() {
		self.pending[notification.Key] = notification
	}
}

func (self *testingScheduler) keys() []string {
	keys := []string{}
	for key := range self.pending {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// The trial reminder as the shared plan's family: a schedule names the
// family's one key and the reminder with its trial and words, a cancel names
// the key alone, and none leaves what is pending.
func TestTrialReminderNotificationPlan(t *testing.T) {
	settings := defaultTrialReminderSettings()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	end := now.Add(14 * 24 * time.Hour)
	state := subscriptionStateTestTrial(end, true, "yearly", 39_990_000)

	schedule := trialReminderPlanFor(state, true, "", now, settings)
	plan := schedule.GetNotificationPlan()
	connect.AssertEqual(t, []string{TrialReminderNotificationKey}, plan.Keys.getAll())
	connect.AssertEqual(t, 1, plan.Notifications.Len())
	notification := plan.Notifications.getAll()[0]
	connect.AssertEqual(t, TrialReminderNotificationKey, notification.Key)
	connect.AssertEqual(t, LocalNotificationKindTrialReminder, notification.Kind)
	connect.AssertEqual(t, end.Add(-48*time.Hour).UnixMilli(), notification.FireAtUnixMillis)
	connect.AssertEqual(t, TrialReminderTitle, notification.TitleKey)
	connect.AssertEqual(t, TrialReminderBodyYearly, notification.BodyKey)
	connect.AssertEqual(t, int64(39_990_000), notification.Trial.PriceAmountMicros)
	connect.AssertEqual(t, end.UnixMilli(), notification.Trial.EndTimeMillis)
	// the trial family's fields belong to it alone
	connect.AssertEqual(t, 0, notification.Day)
	connect.AssertEqual(t, "", notification.Highlight)

	// the C ABI's form is the same plan
	viaFunction := TrialReminderNotificationPlan(schedule)
	connect.AssertEqual(t, plan.Keys.getAll(), viaFunction.Keys.getAll())
	connect.AssertEqual(t, plan.Notifications.getAll()[0].FireAtUnixMillis, viaFunction.Notifications.getAll()[0].FireAtUnixMillis)
	if TrialReminderNotificationPlan(nil) != nil {
		t.Fatal("a nil plan applies something")
	}

	// scheduled already: nothing to apply
	none := trialReminderPlanFor(state, true, schedule.Reminder.Id, now, settings)
	connect.AssertEqual(t, TrialReminderActionNone, none.Action)
	if none.GetNotificationPlan() != nil {
		t.Fatalf("a none plan applies %+v", none.GetNotificationPlan())
	}

	// converted, cancelled or refunded: the family's key, nothing to schedule
	ended := trialReminderPlanFor(&SubscriptionState{TrialKnown: true}, true, schedule.Reminder.Id, now, settings)
	connect.AssertEqual(t, TrialReminderActionCancel, ended.Action)
	cancel := ended.GetNotificationPlan()
	connect.AssertEqual(t, []string{TrialReminderNotificationKey}, cancel.Keys.getAll())
	connect.AssertEqual(t, 0, cancel.Notifications.Len())

	// the switch off cancels the same way
	off := trialReminderPlanFor(state, false, schedule.Reminder.Id, now, settings).GetNotificationPlan()
	connect.AssertEqual(t, []string{TrialReminderNotificationKey}, off.Keys.getAll())
	connect.AssertEqual(t, 0, off.Notifications.Len())
}

// One scheduler keeps both families: the trial reminder and the re-engagement
// reminders live under distinct keys, a plan of one family never cancels the
// other's, and dropping both families (sign-out) leaves nothing pending.
func TestTrialAndReengageRemindersShareOneScheduler(t *testing.T) {
	trialKeys := TrialReminderKeys().getAll()
	for _, key := range ReengageReminderKeys().getAll() {
		if slices.Contains(trialKeys, key) {
			t.Fatalf("the families share the key %q", key)
		}
	}

	h := testingNewReengage(t, EventPlatformAndroid, testingReengageStart)
	scheduler := newTestingScheduler()
	scheduler.apply(h.reengage.RecordConnected(true, 0))

	settings := defaultTrialReminderSettings()
	now := testingReengageStart
	end := now.Add(14 * 24 * time.Hour)
	state := subscriptionStateTestTrial(end, true, "monthly", 4_990_000)
	schedule := trialReminderPlanFor(state, true, "", now, settings)
	scheduler.apply(schedule.GetNotificationPlan())
	connect.AssertEqual(t, []string{"reengage.reminder.14", "reengage.reminder.30", TrialReminderNotificationKey}, scheduler.keys())
	connect.AssertEqual(t, LocalNotificationKindTrialReminder, scheduler.pending[TrialReminderNotificationKey].Kind)
	connect.AssertEqual(t, TrialReminderBodyMonthly, scheduler.pending[TrialReminderNotificationKey].BodyKey)

	// a connection replaces the re-engagement reminders and keeps the trial's
	h.clock.now = h.clock.now.Add(3 * testingDay)
	scheduler.apply(h.reengage.RecordConnected(true, 0))
	connect.AssertEqual(t, []string{"reengage.reminder.14", "reengage.reminder.30", TrialReminderNotificationKey}, scheduler.keys())
	connect.AssertEqual(t, schedule.Reminder.FireTimeMillis, scheduler.pending[TrialReminderNotificationKey].FireAtUnixMillis)

	// the trial converts: its reminder goes, the re-engagement ones stay
	converted := trialReminderPlanFor(&SubscriptionState{TrialKnown: true}, true, schedule.Reminder.Id, now, settings)
	scheduler.apply(converted.GetNotificationPlan())
	connect.AssertEqual(t, []string{"reengage.reminder.14", "reengage.reminder.30"}, scheduler.keys())

	// sign-out drops both families
	scheduler.apply(trialReminderPlanFor(state, true, "", now, settings).GetNotificationPlan())
	drop := &LocalNotificationPlan{Keys: NewStringList(), Notifications: NewLocalNotificationList()}
	drop.Keys.addAll(ReengageReminderKeys().getAll()...)
	drop.Keys.addAll(TrialReminderKeys().getAll()...)
	scheduler.apply(drop)
	connect.AssertEqual(t, []string{}, scheduler.keys())
}
