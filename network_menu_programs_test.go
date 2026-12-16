//go:build !ios_extension && !js && !sidecar_http

package sdk

// Exercises the D4 projection and opening with synthetic provider values.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

func TestNetworkMenuProgramsGroups(t *testing.T) {
	lastActive := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	programs := []networkMenuProgramStatus{
		{programId: sidecar.Id{1}, name: "A", runningRunCount: 1, busy: sidecar.AgentStateIdle},
		{programId: sidecar.Id{2}, name: "Z", runningRunCount: 1, busy: sidecar.AgentStateWorking, needsYouCount: 1},
		{programId: sidecar.Id{3}, name: "A", busy: sidecar.AgentStateOffline, needsYouCount: 2, lastActive: lastActive},
		{programId: sidecar.Id{4}, name: "B", runningRunCount: 1, busy: sidecar.AgentStateWaiting},
		{programId: sidecar.Id{6}, name: "same", runningRunCount: 2, busy: sidecar.AgentStateWorking},
		{programId: sidecar.Id{5}, name: "Same", runningRunCount: 1, busy: sidecar.AgentStateWorking},
		{programId: sidecar.Id{7}, name: "Completed", busy: sidecar.AgentStateIdle},
		{programId: sidecar.Id{8}, name: "Offline", runningRunCount: 1, busy: sidecar.AgentStateOffline},
	}
	names := collate.New(language.English, collate.IgnoreCase)
	snapshot := networkMenuProgramsFrom(programs, names.CompareString)
	var ids []sidecar.Id
	for _, row := range snapshot.rows {
		ids = append(ids, row.programId)
	}
	want := []sidecar.Id{{3}, {2}, {5}, {6}, {4}, {1}, {8}}
	if snapshot.state != networkMenuProgramsShown || snapshot.overflowCount != 0 || !slices.Equal(ids, want) {
		t.Fatalf("group placement yielded state %d, overflow %d, ids %v, want %v", snapshot.state, snapshot.overflowCount, ids, want)
	}
	if row := snapshot.rows[0]; row.busy != sidecar.AgentStateOffline || row.needsYouCount != 2 || !row.lastActive.Equal(lastActive) {
		t.Fatalf("attention row lost measured state: %+v", row)
	}
	if row := snapshot.rows[3]; row.programId != (sidecar.Id{6}) || row.runningRunCount != 2 {
		t.Fatalf("program's running count changed: %+v", row)
	}
}

func TestNetworkMenuProgramsUsesNameComparison(t *testing.T) {
	programs := []networkMenuProgramStatus{
		{programId: sidecar.Id{1}, name: "Ångström", runningRunCount: 1, busy: sidecar.AgentStateWorking},
		{programId: sidecar.Id{2}, name: "Zulu", runningRunCount: 1, busy: sidecar.AgentStateWorking},
	}
	for _, test := range []struct {
		locale language.Tag
		first  sidecar.Id
	}{
		{locale: language.Swedish, first: sidecar.Id{2}},
		{locale: language.English, first: sidecar.Id{1}},
	} {
		names := collate.New(test.locale)
		got := networkMenuProgramsFrom(programs, names.CompareString)
		if len(got.rows) != 2 || got.rows[0].programId != test.first {
			t.Errorf("%s name order: %+v", test.locale, got.rows)
		}
	}
}

func TestNetworkMenuProgramsCap(t *testing.T) {
	programs := []networkMenuProgramStatus{
		{programId: sidecar.Id{23}, name: "Completed", busy: sidecar.AgentStateIdle},
		{programId: sidecar.Id{20}, name: "An offline program", runningRunCount: 1, busy: sidecar.AgentStateOffline},
	}
	for i := 19; 0 < i; i-- {
		programs = append(programs, networkMenuProgramStatus{
			programId:       sidecar.Id{byte(i)},
			name:            fmt.Sprintf("Program %02d", i),
			runningRunCount: 1,
			busy:            sidecar.AgentStateIdle,
		})
	}
	snapshot := networkMenuProgramsFrom(programs, strings.Compare)
	if len(snapshot.rows) != 20 || snapshot.overflowCount != 0 {
		t.Fatalf("at cap got %d rows and %d overflow", len(snapshot.rows), snapshot.overflowCount)
	}
	if snapshot.rows[19].programId != (sidecar.Id{20}) {
		t.Fatalf("offline program should follow Idle: %+v", snapshot.rows[19])
	}
	programs = append(programs, networkMenuProgramStatus{
		programId: sidecar.Id{21}, name: "Needs you", needsYouCount: 1, busy: sidecar.AgentStateOffline,
	})
	snapshot = networkMenuProgramsFrom(programs, strings.Compare)
	if len(snapshot.rows) != 20 || snapshot.overflowCount != 1 {
		t.Fatalf("past cap got %d rows and %d overflow", len(snapshot.rows), snapshot.overflowCount)
	}
	if snapshot.rows[0].programId != (sidecar.Id{21}) || snapshot.rows[19].programId != (sidecar.Id{19}) {
		t.Fatalf("cap retained the wrong programs: %+v", snapshot.rows)
	}
}

func TestNetworkMenuProgramsAbsentInputs(t *testing.T) {
	if snapshot := networkMenuProgramsFrom(nil, strings.Compare); snapshot.state != networkMenuProgramsEmpty {
		t.Fatalf("successful empty list: %+v", snapshot)
	}
	if snapshot := networkMenuProgramsFrom(nil, nil); snapshot.state != networkMenuProgramsFailed {
		t.Fatalf("missing name comparison: %+v", snapshot)
	}
}

func TestNetworkMenuProgramsProgressWords(t *testing.T) {
	eta := int64(600)
	zero := 0
	stopped := sidecar.AgentWorkOutcomeStopped
	for _, test := range []struct {
		input *sidecar.AgentWorkProgress
		want  networkMenuProgramProgress
	}{
		{
			input: &sidecar.AgentWorkProgress{
				Kind: sidecar.AgentWorkProgressSteps, Done: 10, Failed: 1, Skipped: 1, Open: 8, Total: 20, TimeLeftS: &eta,
			},
			want: networkMenuProgramProgress{
				kind: sidecar.AgentWorkProgressSteps, finished: 12, failed: 1, open: 8, total: 20, timeLeftS: 600, hasTimeLeft: true,
			},
		},
		{
			input: &sidecar.AgentWorkProgress{
				Kind: sidecar.AgentWorkProgressCount, Done: 250, Open: 250, Total: 500, Unit: "items", Ended: &stopped, TimeLeftS: &eta,
			},
			want: networkMenuProgramProgress{
				kind: sidecar.AgentWorkProgressCount, finished: 250, open: 250, total: 500, unit: "items", ended: stopped,
			},
		},
		{
			input: &sidecar.AgentWorkProgress{Kind: sidecar.AgentWorkProgressOpenEnded, Open: 5, Done24h: &zero, TimeLeftS: &eta},
			want:  networkMenuProgramProgress{kind: sidecar.AgentWorkProgressOpenEnded, open: 5, hasDone24h: true},
		},
		{
			input: &sidecar.AgentWorkProgress{Kind: sidecar.AgentWorkProgressNone, Open: 2},
			want:  networkMenuProgramProgress{kind: sidecar.AgentWorkProgressNone, open: 2},
		},
		{input: nil, want: networkMenuProgramProgress{}},
	} {
		if got := networkMenuProgramProgressFrom(test.input); got != test.want {
			t.Errorf("progress words: got %+v, want %+v", got, test.want)
		}
	}
}

func TestNetworkMenuProgramsOpeningLifecycle(t *testing.T) {
	var view networkMenuProgramsView
	menu := &networkMenuOpening{ctx: t.Context(), now: time.Now}
	ownerCtx, cancelOwner := context.WithCancel(t.Context())
	defer cancelOwner()
	view.close(true)()
	if view.open(menu, nil) != nil || view.snapshot().state != networkMenuProgramsSignedOut {
		t.Fatal("signed-out menu admitted a read")
	}
	first := view.open(menu, ownerCtx)
	if first == nil || view.snapshot().state != networkMenuProgramsLoading || view.open(menu, ownerCtx) != nil {
		t.Fatal("expected one initial read for the opening")
	}
	if !view.update(first, networkMenuProgramsSnapshot{state: networkMenuProgramsFailed}) ||
		view.snapshot().state != networkMenuProgramsFailed {
		t.Fatal("expected the current read failure to replace Loading")
	}
	firstCloseCount := 0
	if rejected := view.attach(first, newSub(func() { firstCloseCount++ })); rejected != nil {
		t.Fatal("first opening rejected its subscription")
	}
	closeFirst := view.close(false)
	if view.snapshot().state != networkMenuProgramsClosed || firstCloseCount != 0 {
		t.Fatal("close should clear the readout before cleaning up the subscription")
	}
	second := view.open(menu, ownerCtx)
	if second == nil || second == first || view.update(first, networkMenuProgramsSnapshot{state: networkMenuProgramsEmpty}) {
		t.Fatal("a prior opening's result reached the new opening")
	}
	lateCloseCount := 0
	late := view.attach(first, newSub(func() { lateCloseCount++ }))
	if late == nil {
		t.Fatal("accepted a late subscription from a closed opening")
	}
	late.Close()
	closeFirst()
	if firstCloseCount != 1 || lateCloseCount != 1 || first.ctx.Err() == nil || second.ctx.Err() != nil || ownerCtx.Err() != nil {
		t.Fatal("cleanup failed to release the old opening independently")
	}

	secondClosed := make(chan struct{})
	if rejected := view.attach(second, newSub(func() { close(secondClosed) })); rejected != nil {
		t.Fatal("new opening rejected its subscription")
	}
	if !view.update(second, networkMenuProgramsSnapshot{
		state: networkMenuProgramsShown, rows: []networkMenuProgramRow{{programId: sidecar.Id{1}, name: "Current"}},
	}) {
		t.Fatal("new opening rejected its readout")
	}
	view.snapshot().rows[0].name = "Changed by recipient"
	if view.snapshot().rows[0].name != "Current" {
		t.Fatal("snapshot recipient shared the menu's rows")
	}
	cancelOwner()
	if view.update(second, networkMenuProgramsSnapshot{state: networkMenuProgramsEmpty}) {
		t.Fatal("expired owner admitted another readout")
	}
	if closed := view.snapshot(); closed.state != networkMenuProgramsClosed || len(closed.rows) != 0 {
		t.Fatal("expired owner exposed cached rows")
	}
	select {
	case <-secondClosed:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("owner cancellation failed to close the subscription")
	}
	view.stateLock.Lock()
	retired := view.opening == nil && len(view.readout.rows) == 0 && second.subscription == nil
	view.stateLock.Unlock()
	if !retired {
		t.Fatal("owner cancellation retained private backing state")
	}
	fresh := view.open(menu, t.Context())
	if fresh == nil || view.snapshot().state != networkMenuProgramsLoading {
		t.Fatal("a fresh owner could not open after cancellation")
	}
	view.close(true)()
	if signedOut := view.snapshot(); signedOut.state != networkMenuProgramsSignedOut || len(signedOut.rows) != 0 ||
		signedOut.overflowCount != 0 || view.open(menu, ownerCtx) != nil {
		t.Fatalf("sign-out retained the opening: %+v", signedOut)
	}
}

func TestNetworkMenuProgramsRetirementKeepsReplacement(t *testing.T) {
	var view networkMenuProgramsView
	menu := &networkMenuOpening{ctx: t.Context(), now: time.Now}
	ownerCtx, cancelOwner := context.WithCancel(t.Context())
	defer cancelOwner()
	first := view.open(menu, ownerCtx)
	var closeCount atomic.Int32
	if first == nil || view.attach(first, newSub(func() { closeCount.Add(1) })) != nil {
		t.Fatal("could not attach the first owner's subscription")
	}
	cancelOwner()
	replacement := view.open(menu, t.Context())
	if replacement == nil || replacement == first {
		t.Fatal("the canceled owner prevented a replacement opening")
	}
	defer func() { view.close(false)() }()
	// Deliver the old cancellation after the replacement is installed.
	view.retire(first)
	if replacement.ctx.Err() != nil || !view.update(replacement, networkMenuProgramsSnapshot{state: networkMenuProgramsEmpty}) ||
		view.snapshot().state != networkMenuProgramsEmpty || closeCount.Load() != 1 {
		t.Fatal("the old owner cancellation affected its replacement")
	}
}

func TestNetworkMenuProgramsSubscriptionCleanupRunsOnce(t *testing.T) {
	var view networkMenuProgramsView
	opening := view.open(&networkMenuOpening{ctx: t.Context(), now: time.Now}, t.Context())
	var closeCount atomic.Int32
	if opening == nil || view.attach(opening, newSub(func() { closeCount.Add(1) })) != nil {
		t.Fatal("could not attach the opening's subscription")
	}
	cleanup := view.close(false)
	var cleanups sync.WaitGroup
	starting := make(chan struct{})
	for range 2 {
		cleanups.Go(func() {
			<-starting
			cleanup()
		})
	}
	close(starting)
	cleanups.Wait()
	cleanup()
	if count := closeCount.Load(); count != 1 || opening.ctx.Err() == nil {
		t.Fatalf("cleanup closed the subscription %d times with context error %v", count, opening.ctx.Err())
	}
}

// A real controller close invalidates the owner's menu view before the
// asynchronous subscription cleanup, and a new opening starts without rows.
func TestNetworkMenuProgramsFollowsControllerOpening(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)
	var view networkMenuProgramsView
	defer func() { view.close(false)() }()
	ownerCtx := t.Context()
	if view.open(menu.vc.open.Value(), ownerCtx) != nil {
		t.Fatal("the closed controller admitted a program read")
	}

	menu.vc.MenuOpened()
	firstMenu := menu.vc.open.Value()
	first := view.open(firstMenu, ownerCtx)
	closed := make(chan struct{})
	shown := networkMenuProgramsSnapshot{
		state: networkMenuProgramsShown,
		rows:  []networkMenuProgramRow{{programId: sidecar.Id{1}, name: "Owner's program"}},
	}
	if first == nil || view.attach(first, newSub(func() { close(closed) })) != nil || !view.update(first, shown) {
		t.Fatal("the first opening did not admit its owner view")
	}
	menu.vc.MenuClosed()
	if snapshot := view.snapshot(); snapshot.state != networkMenuProgramsClosed || len(snapshot.rows) != 0 {
		t.Fatalf("the menu close exposed cached programs: %+v", snapshot)
	}
	if view.update(first, shown) || view.open(firstMenu, ownerCtx) != nil {
		t.Fatal("the old menu still admitted program data")
	}

	menu.vc.MenuOpened()
	replacement := view.open(menu.vc.open.Value(), ownerCtx)
	if replacement == nil || replacement == first || view.update(first, shown) {
		t.Fatal("the replacement admitted data from the old opening")
	}
	select {
	case <-closed:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the old menu did not release its program subscription")
	}
	if snapshot := view.snapshot(); snapshot.state != networkMenuProgramsLoading || len(snapshot.rows) != 0 {
		t.Fatalf("the new menu did not start with an empty loading state: %+v", snapshot)
	}
}

// The clock can reach the deadline before the controller receives its timer.
// The old owner view loses access at the deadline itself.
func TestNetworkMenuProgramsRejectsElapsedOpeningBeforeTimer(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	menu := newTestingNetworkMenu(t, api, nil)
	var view networkMenuProgramsView
	defer func() { view.close(false)() }()

	menu.vc.MenuOpened()
	menuOpening := menu.vc.open.Value()
	timer := menu.clock.armed(t)
	opening := view.open(menuOpening, t.Context())
	shown := networkMenuProgramsSnapshot{
		state: networkMenuProgramsShown,
		rows:  []networkMenuProgramRow{{programId: sidecar.Id{1}, name: "Owner's program"}},
	}
	if opening == nil || !view.update(opening, shown) {
		t.Fatal("the menu did not admit its owner before the deadline")
	}

	menu.clock.advance(menu.vc.settings.OpenMaxDuration)
	if menuOpening.ctx.Err() != nil {
		t.Fatal("the test timer closed the menu before it was delivered")
	}
	var newView networkMenuProgramsView
	defer func() { newView.close(false)() }()
	if newView.open(menuOpening, t.Context()) != nil {
		t.Fatal("the elapsed menu admitted a new owner view")
	}
	if snapshot := view.snapshot(); snapshot.state != networkMenuProgramsClosed || len(snapshot.rows) != 0 {
		t.Fatalf("the elapsed menu exposed cached programs: %+v", snapshot)
	}
	if view.update(opening, shown) {
		t.Fatal("the elapsed menu admitted another readout")
	}
	late := newSub(func() {})
	if rejected := view.attach(opening, late); rejected != late {
		t.Fatal("the elapsed menu admitted a late subscription")
	}
	late.Close()

	timer <- menu.clock.now()
	select {
	case <-menuOpening.ctx.Done():
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the menu timer did not retire the opening")
	}
}
