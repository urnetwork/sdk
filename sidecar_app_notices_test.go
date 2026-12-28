//go:build !ios_extension && !js && !ios && !android

package sdk

// The kinds of a closed phone's notices, many in one, the person's own switches and the quiet hours.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

var testAppAllWanted = sidecarAppNotifications{approvals: true, mail: true, finishes: true, security: true}

func testAppIds(prefix string, count int) []string {
	ids := []string{}
	for index := range count {
		ids = append(ids, fmt.Sprintf("%s%d", prefix, index))
	}
	return ids
}

func testAppShown(record *sidecarAppToldRecord, notices []*SidecarWakeNotice) *sidecarAppToldRecord {
	next := record.clone()
	for _, notice := range notices {
		next.shown(notice.Key, sidecarAppOffer{kindId: notice.KindId, many: 1 < len(notice.members), members: notice.members})
	}
	return next
}

// More than a few new things of one kind are one notice with their number; the next few come one by one, and the next many
// take the last one's place. It goes once none of them waits.
func TestSidecarAppToldRecordManyAreOneNotice(t *testing.T) {
	ids := testAppIds("a", 9)
	waiting := func(ids ...string) *sidecarAppWaiting {
		return &sidecarAppWaiting{approvalIds: ids, approvalsWhole: true}
	}
	record := &sidecarAppToldRecord{}
	notices, ended, record := record.found(testAppInstance, waiting(ids[:4]...), testAppAllWanted, time.Now())
	connect.AssertEqual(t, len(notices), 1)
	connect.AssertEqual(t, len(ended), 0)
	first := notices[0]
	connect.AssertEqual(t, []any{first.KindId, first.Count, first.TargetId, first.Link}, []any{SidecarWakeNoticeApproval, 4, "", "approvals"})
	record = testAppShown(record, notices)

	// one more is a notice of its own
	notices, ended, record = record.found(testAppInstance, waiting(ids[:5]...), testAppAllWanted, time.Now())
	connect.AssertEqual(t, len(notices), 1)
	connect.AssertEqual(t, []any{notices[0].Count, notices[0].TargetId, notices[0].Link}, []any{1, "a4", "approval:a4"})
	connect.AssertEqual(t, len(ended), 0)
	record = testAppShown(record, notices)

	// one of the first four was answered, and four came
	notices, ended, record = record.found(testAppInstance, waiting(ids[1:]...), testAppAllWanted, time.Now())
	connect.AssertEqual(t, len(notices), 1)
	connect.AssertEqual(t, notices[0].Count, 7)
	connect.AssertEqual(t, slices.Contains(ended, first.Key), true)
	record = testAppShown(record, notices)
	connect.AssertEqual(t, len(record.Many), 1)

	// the one of its own still waits
	_, ended, record = record.found(testAppInstance, waiting("a4"), testAppAllWanted, time.Now())
	connect.AssertEqual(t, slices.Contains(ended, notices[0].Key), true)
	connect.AssertEqual(t, len(record.Many), 0)
	// each end is found once
	_, ended, _ = record.found(testAppInstance, waiting("a4"), testAppAllWanted, time.Now())
	connect.AssertEqual(t, len(ended), 0)
}

// Of what ended elsewhere the newest alone is news on a phone that never looked. What is old isn't, and what was told
// stays told when a device's file can't be read for a while.
func TestSidecarAppToldRecordOfFinishes(t *testing.T) {
	now := time.Now()
	deviceId, agentId, runId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	ends := sidecarAppWaitingEndsOf([]*sidecar.WakeEnd{
		{Kind: sidecar.WakeEndSession, TargetId: agentId, RunId: runId, Reason: sidecar.WakeEndReasonAnswered, TimeMs: now.UnixMilli(), SidecarId: deviceId},
		{Kind: sidecar.WakeEndProgram, TargetId: agentId, RunId: runId, Reason: string(sidecar.ProgramFinishReasonFailed), TimeMs: now.Add(-time.Hour).UnixMilli(), SidecarId: deviceId},
		{Kind: sidecar.WakeEndProgram, TargetId: runId, RunId: agentId, Reason: string(sidecar.ProgramFinishReasonGoalDone), TimeMs: now.Add(-25 * time.Hour).UnixMilli(), SidecarId: deviceId},
	})
	never := &sidecarAppToldRecord{}
	notices, _, _ := never.found(testAppInstance, &sidecarAppWaiting{ends: ends}, testAppAllWanted, now)
	connect.AssertEqual(t, len(notices), 1)
	connect.AssertEqual(t, []string{notices[0].KindId, notices[0].ReasonId, notices[0].PlaceId}, []string{"finish", "answered", "session"})
	connect.AssertEqual(t, notices[0].Link, "session:"+deviceId.String()+"/"+agentId.String()+"/"+runId.String())
	// the shell takes the link as it is
	landing := testShellOpen.landing(notices[0].Link)
	connect.AssertEqual(t, landing.screenIds, []string{SidecarShellScreenSession})

	record := &sidecarAppToldRecord{FinishesKnown: true}
	notices, _, record = record.found(testAppInstance, &sidecarAppWaiting{ends: ends}, testAppAllWanted, now)
	connect.AssertEqual(t, len(notices), 2)
	connect.AssertEqual(t, notices[1].Link, "program:"+agentId.String())
	record = testAppShown(record, notices)
	notices, _, record = record.found(testAppInstance, &sidecarAppWaiting{ends: []sidecarAppWaitingEnd{}}, testAppAllWanted, now)
	connect.AssertEqual(t, len(notices), 0)
	notices, _, _ = record.found(testAppInstance, &sidecarAppWaiting{ends: ends}, testAppAllWanted, now)
	connect.AssertEqual(t, len(notices), 0)
}

func TestSidecarAppQuietHours(t *testing.T) {
	night := sidecarAppNoticeSettings{QuietOn: true}
	for minute, quiet := range map[int]bool{0: true, 419: true, 420: false, 1319: false, 1320: true, 1439: true} {
		connect.AssertEqual(t, night.quietAt(minute), quiet)
	}
	noon := sidecarAppNoticeSettings{QuietOn: true, QuietFromMinute: 720, QuietToMinute: 780, QuietSet: true}
	for minute, quiet := range map[int]bool{719: false, 720: true, 779: true, 780: false} {
		connect.AssertEqual(t, noon.quietAt(minute), quiet)
	}
	always := sidecarAppNoticeSettings{QuietOn: true, QuietFromMinute: 60, QuietToMinute: 60, QuietSet: true}
	connect.AssertEqual(t, always.quietAt(0) && always.quietAt(60) && always.quietAt(1439), true)
	noon.QuietOn = false
	connect.AssertEqual(t, noon.quietAt(730), false)
}

// What the person turned off is neither held nor told, and a night's notice makes no sound but for the account's security.
func TestSidecarAppHostFollowsTheNoticeSettings(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(&SidecarNotificationsAllowed{Approvals: true, Security: true})
		// midnight on this phone, whatever the clock of the test says
		now := host.platform.now().UTC()
		host.SetTimeZone("no such zone", -(now.Hour()*3600 + now.Minute()*60))
		page := host.OpenNoticeSettingsViewController()
		defer page.Close()
		page.Start()
		host.SetDevice(newTestAppDevice())
		synctest.Wait()
		page.SetOn(SidecarNoticeRowMail, false)
		page.SetQuiet(true)
		synctest.Wait()
		time.Sleep(time.Second)
		snapshot := page.GetSnapshot()
		rows := []string{}
		for _, row := range snapshot.Rows.getAll() {
			rows = append(rows, fmt.Sprintf("%s %t %s", row.KindId, row.On, row.BlockedId))
		}
		connect.AssertEqual(t, rows, []string{"approval true ", "finish true os", "mail false os", "security true "})
		connect.AssertEqual(t, []any{snapshot.QuietOn, snapshot.QuietFromMinute, snapshot.QuietToMinute, snapshot.ErrorId}, []any{true, 1320, 420, ""})

		waiting := testAppApprovals("one")
		waiting.securityIds = []string{"device"}
		result := host.wokenToHolding(waiting, false, "hold-approvals-security")
		quiet := map[string]bool{}
		for _, notice := range result.Notices.getAll() {
			quiet[notice.KindId] = notice.Quiet
		}
		connect.AssertEqual(t, quiet, map[string]bool{SidecarWakeNoticeApproval: true, SidecarWakeNoticeSecurity: false})

		// another start of the app reads the choices from their file, which goes as the person signs out
		connect.AssertEqual(t, host.platform.phone.noticeSettings(testAppInstance), sidecarAppNoticeSettings{Off: []string{"mail"}, QuietOn: true})
		if _, err := host.platform.phone.finishSignOut(testAppSignOutRecord()); err != nil {
			t.Fatal(err)
		}
		connect.AssertEqual(t, host.platform.phone.noticeSettings(testAppInstance), sidecarAppNoticeSettings{})
	})
}

type testNoticeSettingsSource struct {
	now sidecarAppNoticeSettings
	err error
}

func (self *testNoticeSettingsSource) settings() (sidecarAppNoticeSettings, sidecarAppNotifications) {
	return self.now, testAppAllWanted
}

func (self *testNoticeSettingsSource) keep(settings sidecarAppNoticeSettings) error {
	if self.err == nil {
		self.now = settings
	}
	return self.err
}

func (self *testNoticeSettingsSource) listen(changed func()) (stop func()) { return func() {} }

// A choice that can't be written down shows as it was, and the page says so.
func TestSidecarNoticeSettingsTakesBackWhatIsNotSaved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testNoticeSettingsSource{}
		page := newSidecarNoticeSettingsViewController(ownerCtx, source)
		defer page.Close()
		page.Start()
		page.SetQuietHours(60, 120)
		page.SetQuietHours(-1, 120)
		page.SetQuietHours(60, 1440)
		page.SetOn("everything", false)
		sidecarViewSettle()
		snapshot := page.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.QuietOn, snapshot.QuietFromMinute, snapshot.QuietToMinute, snapshot.Rows.Len()}, []any{false, 60, 120, 4})
		source.err = errors.New("no room")
		page.SetOn(SidecarNoticeRowFinish, false)
		sidecarViewSettle()
		snapshot = page.GetSnapshot()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarNoticeErrorNotSaved)
		connect.AssertEqual(t, snapshot.Rows.Get(1).On, true)
		page.DismissError()
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().ErrorId, "")
	})
}
