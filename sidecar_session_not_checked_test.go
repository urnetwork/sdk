//go:build !ios_extension && (!js || sidecar_page)

package sdk

// What nobody checked (DESIGN.md owner decision 1125): a session that goes on from a removed device's entry is refused
// by that device's name, with the last entry that was checked offered as a press of its own; and a thread says it once
// for each such device, with a hidden entry's own word.

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A refusal of the source as the core's own is read (sidecar_sessions_source.go).
func testSessionNotChecked(last bool) *sidecarSessionNotCheckedError {
	refused := &sidecarSessionNotCheckedError{deviceId: testSessionsElsewhere}
	if last {
		refused.last = &SidecarSessionChecked{TimeMillis: 1_700_000_000_000, start: sidecarSessionStart{runId: "r0", nodeId: "n7"}}
	}
	return refused
}

func TestSidecarSessionGoesOnFromTheLastCheckedByAPressOfItsOwn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1, func(run *sidecarSessionRun) { run.notChecked = true }))
		source.planned = testSessionPlan()
		source.planErr = testSessionNotChecked(true)
		source.agentId = "a9"
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.calls("read")
		if !screen.row("a").NotChecked {
			t.Error("the row says nothing of what nobody checked")
		}
		screen.choose("a")
		screen.calls("plan a")
		switching := screen.settled().Switching
		if switching.State != SidecarSessionSwitchRefused || switching.CanSwitch || switching.ErrorId != SidecarSessionErrorNotChecked ||
			switching.NotCheckedDeviceId != testSessionsElsewhere || switching.NotCheckedDeviceName != "desk" ||
			switching.LastChecked == nil || switching.LastChecked.TimeMillis != 1_700_000_000_000 || switching.FromLastChecked {
			t.Fatalf("the refusal: %+v", *switching)
		}
		// nothing starts from there by itself, nor by the press that went on with the session
		screen.ConfirmSwitch(switching.Plan)
		screen.calls("")
		source.set(func(source *testSessionsSource) { source.planErr = nil })
		screen.PlanFromLastChecked()
		screen.PlanFromLastChecked()
		screen.calls("plan r0 n7")
		planned := screen.settled().Switching
		if planned.State != SidecarSessionSwitchPlanned || !planned.CanSwitch || !planned.FromLastChecked || planned.ErrorId != "" {
			t.Fatalf("the plan from there: %+v", *planned)
		}
		screen.ConfirmSwitch(switching.Plan)
		screen.calls("")
		screen.ConfirmSwitch(planned.Plan)
		screen.calls("continue r0 n7, read")
		if snapshot := screen.settled(); snapshot.Switching != nil || snapshot.OpenAgentId != "a9" {
			t.Fatalf("after it: %+v", *snapshot)
		}
	})
}

// Where nothing before it was checked there is nothing to start from, and a device with no name is told by its id.
func TestSidecarSessionWithNothingCheckedStartsNowhere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1))
		source.planned = testSessionPlan()
		refused := testSessionNotChecked(false)
		refused.deviceId = "33333333-3333-3333-3333-333333333333"
		source.planErr = refused
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.settled()
		screen.choose("a")
		switching := screen.settled().Switching
		if switching.ErrorId != SidecarSessionErrorNotChecked || switching.LastChecked != nil || switching.NotCheckedDeviceName != "33333333" {
			t.Fatalf("the refusal: %+v", *switching)
		}
		source.take()
		screen.PlanFromLastChecked()
		screen.calls("")
	})
}

// A run that became one nobody checked between the plan and the press is refused then, with the same offer.
func TestSidecarSessionRefusedAtTheSendOffersTheLastChecked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1))
		source.planned = testSessionPlan()
		source.sendErr = testSessionNotChecked(true)
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.settled()
		screen.choose("a")
		screen.ConfirmSwitch(screen.settled().Switching.Plan)
		switching := screen.settled().Switching
		if switching.State != SidecarSessionSwitchRefused || switching.CanSwitch || switching.ErrorId != SidecarSessionErrorNotChecked || switching.LastChecked == nil {
			t.Fatalf("the refusal: %+v", *switching)
		}
	})
}

// A thread names each removed device once with how many of its entries nobody checked, however many pages were read; a
// row is told apart without a mark; and one that such a device's erasure hides says whose.
func TestSidecarThreadSaysOnceWhatNobodyChecked(t *testing.T) {
	const phone, tablet = "0d000000-0000-4000-8000-000000000001", "0e000000-0000-4000-8000-000000000002"
	phoneId, err := sidecar.ParseId(phone)
	if err != nil {
		t.Fatal(err)
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 40)
		nodes := thread.runNodes[sidecarTestThreadRunId]
		for _, node := range nodes[len(nodes)-4:] {
			node.unchecked = true
		}
		// a message of the person's, some before them
		erased := nodes[33]
		erased.item, erased.gone, erased.hiddenById = nil, SidecarThreadGoneHidden, tablet
		settings, listSettings := defaultSidecarThreadSettings(), defaultSidecarThreadListSettings()
		smallSidecarThread(settings, listSettings)
		app := newSidecarTestThreadAppOf(t, newSidecarSessionThreadViewController(ownerCtx, testUncheckedThreadSource{
			sidecarTestThreadSource: sidecarTestThreadSource{thread}, deviceId: phone, names: map[sidecar.Id]string{phoneId: "Dana's phone"},
		}, sidecarTestThreadAgentId, "", settings, defaultSidecarViewSettings(), listSettings, nil))
		app.Start()
		sidecarViewSettle()
		marked, unmarked, hidden := 0, 0, 0
		for _, row := range app.holder.rows {
			switch {
			case row.Gone == SidecarThreadGoneHidden:
				hidden += 1
				if row.GoneDevice != tablet[:8] || row.EntryIds != erased.entryId {
					t.Errorf("the hidden row: %+v", *row)
				}
			case row.NotChecked:
				marked += 1
			default:
				unmarked += 1
			}
		}
		if marked == 0 || unmarked == 0 || hidden != 1 {
			t.Errorf("%d rows nobody checked, %d others, %d hidden", marked, unmarked, hidden)
		}
		app.scrollBack(t)
		notChecked := app.GetSnapshot().NotChecked
		if notChecked.Len() != 1 || *notChecked.Get(0) != (SidecarThreadNotChecked{DeviceId: phone, DeviceName: "Dana's phone", EntryCount: 4}) {
			t.Fatalf("not checked: %d devices, %+v", notChecked.Len(), notChecked.getAll())
		}
		app.Close()
	})
}

// The thread whose pages say how much of the run is a removed device's, and that knows the devices' names.
type testUncheckedThreadSource struct {
	sidecarTestThreadSource
	deviceId string
	names    map[sidecar.Id]string
}

func (self testUncheckedThreadSource) page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error) {
	page, err := self.sidecarTestThreadSource.page(ctx, request)
	if err == nil {
		page.uncheckedFromId, page.uncheckedCount = self.deviceId, 4
	}
	return page, err
}

func (self testUncheckedThreadSource) deviceNames(ctx context.Context) (map[sidecar.Id]string, error) {
	return self.names, nil
}
