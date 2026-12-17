//go:build !ios_extension && !js && !sidecar_http

package sdk

// Exercises the D4 projection and opening with synthetic provider values.

import (
	"context"
	"errors"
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

// A stand-in for the member's local Programs catalog: what List answers, and
// the change callback of the one subscription open.
type testingNetworkMenuProgramsSource struct {
	stateLock      sync.Mutex
	ownerCtx       context.Context
	programs       []networkMenuProgramStatus
	listErr        error
	subscribeErr   error
	listCount      int
	subscribeCount int
	subscription   *int
	changed        func()
	// one value at each subscription's close
	closes chan struct{}
}

func newTestingNetworkMenuProgramsSource(ownerCtx context.Context, programs []networkMenuProgramStatus) *testingNetworkMenuProgramsSource {
	return &testingNetworkMenuProgramsSource{ownerCtx: ownerCtx, programs: programs, closes: make(chan struct{}, 16)}
}

func (self *testingNetworkMenuProgramsSource) ownerContext() context.Context {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.ownerCtx
}

func (self *testingNetworkMenuProgramsSource) list(ctx context.Context) ([]networkMenuProgramStatus, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.listCount++
	if self.listErr != nil {
		return nil, self.listErr
	}
	return slices.Clone(self.programs), nil
}

func (self *testingNetworkMenuProgramsSource) subscribe(changed func()) (Sub, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.subscribeErr != nil {
		return nil, self.subscribeErr
	}
	self.subscribeCount++
	subscription := new(int)
	self.subscription, self.changed = subscription, changed
	return newSub(func() {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.subscription == subscription {
				self.subscription, self.changed = nil, nil
			}
		}()
		self.closes <- struct{}{}
	}), nil
}

// Sets what List answers, then tells the open subscription, if any.
func (self *testingNetworkMenuProgramsSource) change(programs []networkMenuProgramStatus, listErr error) {
	changed := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.programs, self.listErr = programs, listErr
		return self.changed
	}()
	if changed != nil {
		changed()
	}
}

func (self *testingNetworkMenuProgramsSource) counts() (listCount int, subscribeCount int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.listCount, self.subscribeCount
}

func (self *testingNetworkMenuProgramsSource) closed(t *testing.T) {
	t.Helper()
	select {
	case <-self.closes:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the programs subscription did not close")
	}
}

// A controller with a Programs section over the stand-in. Each read and each
// wait of the section is the test's.
type testingNetworkMenuProgramsMenu struct {
	*testingNetworkMenu
	source       *testingNetworkMenuProgramsSource
	programReads chan struct{}
	programWaits chan chan time.Time
}

func newTestingNetworkMenuProgramsMenu(t *testing.T, source *testingNetworkMenuProgramsSource) *testingNetworkMenuProgramsMenu {
	t.Helper()
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	menu := &testingNetworkMenuProgramsMenu{
		source:       source,
		programReads: make(chan struct{}, 64),
		programWaits: make(chan chan time.Time, 64),
	}
	programs := newNetworkMenuPrograms(source)
	programs.testingAfterRead = func() {
		menu.programReads <- struct{}{}
	}
	programs.after = func(time.Duration) <-chan time.Time {
		wait := make(chan time.Time, 1)
		menu.programWaits <- wait
		return wait
	}
	menu.testingNetworkMenu = newTestingNetworkMenuWithPrograms(t, api, nil, programs)
	return menu
}

// waits for one read of the programs to be applied or dropped
func (self *testingNetworkMenuProgramsMenu) programsRead(t *testing.T) {
	t.Helper()
	select {
	case <-self.programReads:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("no read of the programs finished")
	}
}

// lets the read after a change start, once the section waits for it
func (self *testingNetworkMenuProgramsMenu) releaseRead(t *testing.T) {
	t.Helper()
	select {
	case wait := <-self.programWaits:
		wait <- time.Time{}
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("a change did not wait to be read")
	}
}

func (self *testingNetworkMenuProgramsMenu) shown(t *testing.T, message string, count int) *NetworkMenuSnapshot {
	t.Helper()
	return self.listener.until(t, message, func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsShown && snapshot.Programs.Len() == count
	})
}

func testingNetworkMenuProgramIds(programs *NetworkMenuProgramList) []string {
	ids := []string{}
	for _, program := range programs.getAll() {
		ids = append(ids, program.ProgramId)
	}
	return ids
}

// The menu reads the catalog when it opens and after each change while it
// stays open, at most once a ReadMinInterval, and shows D4's rows in order
// with the numbers and states the app words; closed, it reads nothing and
// shows nothing.
func TestNetworkMenuProgramsReadsWhileOpen(t *testing.T) {
	lastActive := time.Date(2026, 12, 1, 11, 59, 0, 0, time.UTC)
	timeLeft := int64(600)
	done24h := 3
	building := networkMenuProgramStatus{
		programId: sidecar.Id{1}, name: "Builds", runningRunCount: 1, busy: sidecar.AgentStateWorking, lastActive: lastActive,
		progress: &sidecar.AgentWorkProgress{
			Kind: sidecar.AgentWorkProgressSteps, Done: 10, Failed: 1, Skipped: 1, Open: 8, Total: 20, TimeLeftS: &timeLeft,
		},
	}
	archive := networkMenuProgramStatus{programId: sidecar.Id{2}, name: "Archive", busy: sidecar.AgentStateIdle, needsYouCount: 1}
	finished := networkMenuProgramStatus{programId: sidecar.Id{3}, name: "Finished", busy: sidecar.AgentStateIdle}
	crawler := networkMenuProgramStatus{
		programId: sidecar.Id{4}, name: "crawler", runningRunCount: 2, busy: sidecar.AgentStateWaiting,
		progress: &sidecar.AgentWorkProgress{Kind: sidecar.AgentWorkProgressOpenEnded, Open: 5, Done24h: &done24h},
	}
	source := newTestingNetworkMenuProgramsSource(t.Context(), []networkMenuProgramStatus{building, archive, finished, crawler})
	menu := newTestingNetworkMenuProgramsMenu(t, source)

	if snapshot := menu.vc.GetSnapshot(); snapshot.ProgramsState != NetworkMenuProgramsLoading || snapshot.Programs.Len() != 0 {
		t.Fatalf("a menu not yet opened showed programs: %+v", snapshot)
	}
	if listCount, subscribeCount := source.counts(); listCount != 0 || subscribeCount != 0 {
		t.Fatal("a closed menu read the programs")
	}

	menu.vc.MenuOpened()
	menu.programsRead(t)
	snapshot := menu.shown(t, "the opening did not show the programs", 3)
	want := []string{archive.programId.String(), building.programId.String(), crawler.programId.String()}
	if got := testingNetworkMenuProgramIds(snapshot.Programs); !slices.Equal(got, want) || snapshot.ProgramOverflowCount != 0 {
		t.Fatalf("D4 order: got %v with %d more, want %v", got, snapshot.ProgramOverflowCount, want)
	}
	needsYou, working, waiting := snapshot.Programs.Get(0), snapshot.Programs.Get(1), snapshot.Programs.Get(2)
	if needsYou.Group != NetworkMenuProgramGroupNeedsYou || needsYou.Busy != string(sidecar.AgentStateIdle) ||
		needsYou.NeedsYouCount != 1 || needsYou.Name != "Archive" || needsYou.ProgressKind != "" || needsYou.LastActiveTime != 0 {
		t.Fatalf("the program that needs you: %+v", needsYou)
	}
	if working.Group != NetworkMenuProgramGroupWorking || working.Busy != string(sidecar.AgentStateWorking) ||
		working.RunningRunCount != 1 || working.LastActiveTime != lastActive.UnixMilli() ||
		working.ProgressKind != string(sidecar.AgentWorkProgressSteps) || working.ProgressFinished != 12 ||
		working.ProgressFailed != 1 || working.ProgressOpen != 8 || working.ProgressTotal != 20 ||
		!working.HasTimeLeft || working.TimeLeftSeconds != 600 || working.Ended != "" {
		t.Fatalf("the working program's words: %+v", working)
	}
	if waiting.Group != NetworkMenuProgramGroupWaiting || waiting.RunningRunCount != 2 ||
		waiting.ProgressKind != string(sidecar.AgentWorkProgressOpenEnded) || waiting.ProgressOpen != 5 ||
		!waiting.HasProgressDone24h || waiting.ProgressDone24h != 3 || waiting.HasTimeLeft {
		t.Fatalf("the open-ended program's words: %+v", waiting)
	}
	if listCount, subscribeCount := source.counts(); listCount != 1 || subscribeCount != 1 {
		t.Fatalf("the opening read %d times over %d subscriptions", listCount, subscribeCount)
	}

	finished.runningRunCount, finished.busy = 1, sidecar.AgentStateWorking
	source.change([]networkMenuProgramStatus{building, archive, finished, crawler}, nil)
	source.change([]networkMenuProgramStatus{building, archive, finished, crawler}, nil)
	menu.releaseRead(t)
	menu.programsRead(t)
	snapshot = menu.shown(t, "a change did not reach the open menu", 4)
	if got := testingNetworkMenuProgramIds(snapshot.Programs); got[2] != finished.programId.String() {
		t.Fatalf("the changed program is not among the working ones by name: %v", got)
	}
	if listCount, _ := source.counts(); listCount != 2 {
		t.Fatalf("two changes in a burst read %d times in all", listCount)
	}

	menu.vc.MenuClosed()
	source.closed(t)
	source.change([]networkMenuProgramStatus{archive}, nil)
	if listCount, subscribeCount := source.counts(); listCount != 2 || subscribeCount != 1 {
		t.Fatalf("the closed menu read again: %d reads, %d subscriptions", listCount, subscribeCount)
	}
	if snapshot := menu.vc.GetSnapshot(); snapshot.ProgramsState != NetworkMenuProgramsLoading || snapshot.Programs.Len() != 0 {
		t.Fatalf("the closed menu kept its programs: %+v", snapshot)
	}

	menu.vc.MenuOpened()
	menu.programsRead(t)
	snapshot = menu.shown(t, "the next opening did not read again", 1)
	if listCount, subscribeCount := source.counts(); listCount != 3 || subscribeCount != 2 ||
		snapshot.Programs.Get(0).ProgramId != archive.programId.String() {
		t.Fatalf("the next opening: %d reads, %d subscriptions, %+v", listCount, subscribeCount, snapshot.Programs.Get(0))
	}
}

// Past 20 programs the menu says how many more there are, for "N more".
func TestNetworkMenuProgramsCountsTheMore(t *testing.T) {
	programs := []networkMenuProgramStatus{}
	for i := 1; i <= 23; i++ {
		programs = append(programs, networkMenuProgramStatus{
			programId: sidecar.Id{byte(i)}, name: fmt.Sprintf("Program %02d", i), runningRunCount: 1, busy: sidecar.AgentStateIdle,
		})
	}
	source := newTestingNetworkMenuProgramsSource(t.Context(), programs)
	menu := newTestingNetworkMenuProgramsMenu(t, source)
	menu.vc.MenuOpened()
	menu.programsRead(t)
	snapshot := menu.shown(t, "the programs were not shown", 20)
	if snapshot.ProgramOverflowCount != 3 || snapshot.Programs.Get(19).Name != "Program 20" {
		t.Fatalf("past the cap: %d more, last %+v", snapshot.ProgramOverflowCount, snapshot.Programs.Get(19))
	}
}

// A failed read shows the failure until a read succeeds, and then tells
// nothing; with nothing running and nothing waiting the menu says so.
func TestNetworkMenuProgramsFailsUntilARead(t *testing.T) {
	running := networkMenuProgramStatus{programId: sidecar.Id{1}, name: "Running", runningRunCount: 1, busy: sidecar.AgentStateWorking}
	idle := networkMenuProgramStatus{programId: sidecar.Id{2}, name: "Idle", busy: sidecar.AgentStateIdle}
	source := newTestingNetworkMenuProgramsSource(t.Context(), nil)
	source.listErr = errors.New("synthetic catalog failure")
	menu := newTestingNetworkMenuProgramsMenu(t, source)

	menu.vc.MenuOpened()
	menu.programsRead(t)
	menu.listener.until(t, "the failed read was not shown", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsFailed && snapshot.Programs.Len() == 0
	})

	source.change([]networkMenuProgramStatus{running, idle}, nil)
	menu.releaseRead(t)
	menu.programsRead(t)
	menu.shown(t, "a read after the failure did not show the programs", 1)

	source.change(nil, errors.New("synthetic catalog failure"))
	menu.releaseRead(t)
	menu.programsRead(t)
	if snapshot := menu.vc.GetSnapshot(); snapshot.ProgramsState != NetworkMenuProgramsShown || snapshot.Programs.Len() != 1 {
		t.Fatalf("a failed read replaced what was shown: %+v", snapshot)
	}

	source.change([]networkMenuProgramStatus{idle}, nil)
	menu.releaseRead(t)
	menu.programsRead(t)
	menu.listener.until(t, "the empty catalog was not shown", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsEmpty && snapshot.Programs.Len() == 0
	})
}

// A subscription the catalog refuses shows the failure and reads nothing.
func TestNetworkMenuProgramsFailsWithoutASubscription(t *testing.T) {
	source := newTestingNetworkMenuProgramsSource(t.Context(), nil)
	source.subscribeErr = errors.New("synthetic subscription failure")
	menu := newTestingNetworkMenuProgramsMenu(t, source)
	menu.vc.MenuOpened()
	menu.programsRead(t)
	menu.listener.until(t, "the refused subscription was not shown", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsFailed
	})
	if listCount, _ := source.counts(); listCount != 0 {
		t.Fatalf("the menu read %d times without a subscription", listCount)
	}
}

// Signed out, the menu has no Programs section: an opening reads nothing, and
// a sign-out while the menu is open ends its subscription and its rows.
func TestNetworkMenuProgramsSignedOut(t *testing.T) {
	ownerCtx, signOut := context.WithCancel(t.Context())
	defer signOut()
	running := networkMenuProgramStatus{programId: sidecar.Id{1}, name: "Running", runningRunCount: 1, busy: sidecar.AgentStateWorking}
	source := newTestingNetworkMenuProgramsSource(ownerCtx, []networkMenuProgramStatus{running})
	menu := newTestingNetworkMenuProgramsMenu(t, source)

	menu.vc.MenuOpened()
	menu.programsRead(t)
	menu.shown(t, "the signed-in opening did not show the programs", 1)
	signOut()
	source.closed(t)
	menu.listener.until(t, "the sign-out did not end the Programs section", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsSignedOut && snapshot.Programs.Len() == 0
	})

	menu.vc.MenuClosed()
	menu.vc.MenuOpened()
	menu.listener.until(t, "a signed-out opening showed a Programs section", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsSignedOut
	})
	if listCount, subscribeCount := source.counts(); listCount != 1 || subscribeCount != 1 {
		t.Fatalf("signed out, the menu read again: %d reads, %d subscriptions", listCount, subscribeCount)
	}
}

// A Sidecar whose Programs() is the local backend's over a world's program
// list (sidecar_programs_test.go), owned by ownerCtx, as an app's Sidecar is
// until it closes at sign-out. The status feed's wake and every wait of at
// most SubscribeMinInterval are the test's; the longer periodic reads never
// come, so only the feed drives the subscription.
type testingNetworkMenuSidecar struct {
	owner     *Sidecar
	programs  *SidecarPrograms
	feedLock  sync.Mutex
	feed      func()
	feedEnded chan struct{}
	waits     chan chan time.Time
}

func newTestingNetworkMenuSidecar(ownerCtx context.Context, world *testProgramsWorld, waits chan chan time.Time) *testingNetworkMenuSidecar {
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: ownerCtx})
	programs.localList = world.list
	self := &testingNetworkMenuSidecar{owner: &Sidecar{ctx: ownerCtx}, programs: programs, feedEnded: make(chan struct{}, 16),
		waits: waits}
	programs.localStatusWatch = func(changed func()) (func(), error) {
		self.feedLock.Lock()
		defer self.feedLock.Unlock()
		self.feed = changed
		return func() { self.feedEnded <- struct{}{} }, nil
	}
	programs.after = func(d time.Duration) <-chan time.Time {
		if programs.settings.SubscribeMinInterval < d {
			return nil
		}
		wait := make(chan time.Time, 1)
		waits <- wait
		return wait
	}
	// Programs() answers the wrapper already made
	self.owner.programs = programs
	return self
}

// tells the subscription that a program's status may have changed
func (self *testingNetworkMenuSidecar) wake(t *testing.T) {
	t.Helper()
	feed := func() func() {
		self.feedLock.Lock()
		defer self.feedLock.Unlock()
		return self.feed
	}()
	if feed == nil {
		t.Fatal("no status subscription is open")
	}
	feed()
}

func (self *testingNetworkMenuSidecar) feedClosed(t *testing.T) {
	t.Helper()
	select {
	case <-self.feedEnded:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the status subscription did not end")
	}
}

// Replaces a measured agent of the world with a changed copy under the world's
// lock. The world's local agents are shared pointers the core reads outside
// that lock, so a read in flight while the menu is open keeps the agent it
// took rather than racing a change in place (testProgramsWorld.measure).
func testingNetworkMenuReplaceMeasured(
	world *testProgramsWorld,
	agent *sidecar.ProgramLocalAgent,
	change func(member *sidecar.AgentWorkMember),
) *sidecar.ProgramLocalAgent {
	world.stateLock.Lock()
	defer world.stateLock.Unlock()
	member := *agent.Measured
	change(&member)
	replaced := *agent
	replaced.Measured = &member
	for i, local := range world.local {
		if local == agent {
			world.local[i] = &replaced
		}
	}
	return &replaced
}

// A controller opened by the exported entry over a Sidecar, the devices read
// from the in-process stand-in, with the Programs section's reads and short
// waits the test's.
type testingNetworkMenuOverSidecar struct {
	vc       *NetworkMenuViewController
	listener *testingNetworkMenuListener
	reads    chan struct{}
	waits    chan chan time.Time
}

func newTestingNetworkMenuOverSidecar(t *testing.T, owner *Sidecar, waits chan chan time.Time) *testingNetworkMenuOverSidecar {
	t.Helper()
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	menu := &testingNetworkMenuOverSidecar{listener: newTestingNetworkMenuListener(), reads: make(chan struct{}, 64), waits: waits}
	menu.vc = api.OpenNetworkMenuViewControllerWithSidecar(owner)
	t.Cleanup(menu.vc.Close)
	section, ok := menu.vc.programs.(*networkMenuPrograms)
	if !ok {
		t.Fatalf("the menu opened over a Sidecar has no Programs section: %T", menu.vc.programs)
	}
	source, ok := section.source.(*sidecarNetworkMenuProgramsSource)
	if !ok || source.programs != owner.Programs() {
		t.Fatalf("the Programs section does not read the Sidecar's Programs(): %T", section.source)
	}
	section.testingAfterRead = func() {
		menu.reads <- struct{}{}
	}
	section.after = func(time.Duration) <-chan time.Time {
		wait := make(chan time.Time, 1)
		waits <- wait
		return wait
	}
	sub := menu.vc.AddNetworkMenuChangeListener(menu.listener)
	t.Cleanup(sub.Close)
	return menu
}

// Lets the menu and the subscription run, releasing each short wait, until a
// snapshot satisfies done. The subscription tells each program's object as it
// stands when it opens, so an opening reads once or twice before it settles.
func (self *testingNetworkMenuOverSidecar) until(t *testing.T, message string, done func(*NetworkMenuSnapshot) bool) *NetworkMenuSnapshot {
	t.Helper()
	for {
		select {
		case snapshot := <-self.listener.snapshots:
			if done(snapshot) {
				return snapshot
			}
		case wait := <-self.waits:
			wait <- time.Time{}
		case <-self.reads:
		case <-time.After(testingScaled(30 * time.Second)):
			t.Fatal(message)
			return nil
		}
	}
}

// The first path: the menu opened by OpenNetworkMenuViewControllerWithSidecar
// reads the Sidecar's Programs() on the local core, the list's rows with
// their v1 status objects, and shows the running program with the numbers the
// app words, never an idle one with no run; a change of a program's status
// while the menu is open reaches it through Subscribe; a closed menu holds no
// subscription; and closing the Sidecar ends the section signed out.
func TestNetworkMenuProgramsFromASidecarsPrograms(t *testing.T) {
	world := newTestProgramsWorld()
	migration := world.program("Repo migration", "migrator")
	migrator := world.measuredAgent("migrator", migration.Id, sidecar.AgentStateWorking)
	world.program("Weekly report", "entry")
	ownerCtx, closeSidecar := context.WithCancel(t.Context())
	defer closeSidecar()
	waits := make(chan chan time.Time, 64)
	owner := newTestingNetworkMenuSidecar(ownerCtx, world, waits)
	menu := newTestingNetworkMenuOverSidecar(t, owner.owner, waits)

	if snapshot := menu.vc.GetSnapshot(); snapshot.ProgramsState != NetworkMenuProgramsLoading || snapshot.Programs.Len() != 0 {
		t.Fatalf("a menu not yet opened showed programs: %+v", snapshot)
	}

	menu.vc.MenuOpened()
	snapshot := menu.until(t, "the opening did not show the running program", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsShown
	})
	if snapshot.Programs.Len() != 1 || snapshot.ProgramOverflowCount != 0 {
		t.Fatalf("the menu listed %v with %d more; only the running program belongs", testingNetworkMenuProgramIds(snapshot.Programs),
			snapshot.ProgramOverflowCount)
	}
	row := snapshot.Programs.Get(0)
	if row.ProgramId != migration.Id.String() || row.Name != "Repo migration" || row.Group != NetworkMenuProgramGroupWorking ||
		row.Busy != string(sidecar.AgentStateWorking) || row.RunningRunCount != 1 || row.NeedsYouCount != 0 ||
		row.LastActiveTime != world.now.UnixMilli() {
		t.Fatalf("the running program's row: %+v", row)
	}
	if row.ProgressKind != string(sidecar.AgentWorkProgressSteps) || row.ProgressFinished != 1 || row.ProgressFailed != 0 ||
		row.ProgressOpen != 1 || row.ProgressTotal != 2 || row.HasTimeLeft || row.HasProgressDone24h || row.Ended != "" {
		t.Fatalf("the running program's progress words: %+v", row)
	}

	// a question for the person while the menu is open moves the program to Needs you
	testingNetworkMenuReplaceMeasured(world, migrator, func(member *sidecar.AgentWorkMember) {
		member.Busy = sidecar.AgentStateWaiting
		member.Attention = []sidecar.AgentWorkAttention{{Kind: sidecar.AgentWorkAttentionQuestion, Id: "question-1", At: member.LastActive}}
	})
	owner.wake(t)
	snapshot = menu.until(t, "the status change did not reach the open menu", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsShown && snapshot.Programs.Len() == 1 &&
			snapshot.Programs.Get(0).Group == NetworkMenuProgramGroupNeedsYou
	})
	if row := snapshot.Programs.Get(0); row.NeedsYouCount != 1 || row.Busy != string(sidecar.AgentStateWaiting) {
		t.Fatalf("the program that needs you: %+v", row)
	}

	// a closed menu ends its subscription and shows nothing
	menu.vc.MenuClosed()
	owner.feedClosed(t)
	if snapshot := menu.vc.GetSnapshot(); snapshot.ProgramsState != NetworkMenuProgramsLoading || snapshot.Programs.Len() != 0 {
		t.Fatalf("the closed menu kept its programs: %+v", snapshot)
	}

	// the Sidecar's close, the app's sign-out, ends an open menu's section signed out
	menu.vc.MenuOpened()
	menu.until(t, "the next opening did not read again", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsShown
	})
	closeSidecar()
	owner.feedClosed(t)
	menu.until(t, "the Sidecar's close did not end the Programs section", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsSignedOut && snapshot.Programs.Len() == 0
	})
	menu.vc.MenuClosed()
	menu.vc.MenuOpened()
	menu.until(t, "an opening after the close showed a Programs section", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsSignedOut
	})
}

// Where the list could not read the agents' cards its statuses are built on,
// its rows carry none, and the menu says it couldn't load the programs rather
// than that nothing runs; once the cards read again, a status change shows
// them.
func TestNetworkMenuProgramsFromASidecarFailClosedWithoutStatuses(t *testing.T) {
	world := newTestProgramsWorld()
	migration := world.program("Repo migration", "migrator")
	world.measuredAgent("migrator", migration.Id, sidecar.AgentStateWorking)
	world.agentsErr = errors.New("synthetic agents repo failure")
	waits := make(chan chan time.Time, 64)
	owner := newTestingNetworkMenuSidecar(t.Context(), world, waits)
	menu := newTestingNetworkMenuOverSidecar(t, owner.owner, waits)

	source := newSidecarNetworkMenuProgramsSource(owner.programs)
	if programs, err := source.list(t.Context()); !errors.Is(err, errNetworkMenuProgramsUnread) || programs != nil {
		t.Fatalf("rows without statuses read as %+v, %v", programs, err)
	}

	menu.vc.MenuOpened()
	menu.until(t, "rows without statuses did not fail the section", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsFailed && snapshot.Programs.Len() == 0
	})

	world.stateLock.Lock()
	world.agentsErr = nil
	world.stateLock.Unlock()
	owner.wake(t)
	snapshot := menu.until(t, "the statuses' return did not show the program", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsShown
	})
	if snapshot.Programs.Len() != 1 || snapshot.Programs.Get(0).ProgramId != migration.Id.String() {
		t.Fatalf("after the statuses returned: %v", testingNetworkMenuProgramIds(snapshot.Programs))
	}
}

// A Sidecar with no core fails the section, an api's menu opened with no
// Sidecar has no Programs section, and a program with no run seen has no
// progress, its status object's none kind notwithstanding.
func TestNetworkMenuProgramsFromASidecarEdges(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	bare := api.OpenNetworkMenuViewControllerWithSidecar(nil)
	defer bare.Close()
	if bare.programs != nil || bare.GetSnapshot().ProgramsState != NetworkMenuProgramsUnavailable {
		t.Fatalf("a menu opened with no Sidecar has a Programs section: %+v", bare.GetSnapshot())
	}

	waits := make(chan chan time.Time, 64)
	noCore := &Sidecar{ctx: t.Context()}
	menu := newTestingNetworkMenuOverSidecar(t, noCore, waits)
	menu.vc.MenuOpened()
	menu.until(t, "a Sidecar with no core did not fail the section", func(snapshot *NetworkMenuSnapshot) bool {
		return snapshot.ProgramsState == NetworkMenuProgramsFailed
	})

	world := newTestProgramsWorld()
	world.program("Weekly report", "entry")
	owner := newTestingNetworkMenuSidecar(t.Context(), world, waits)
	programs, err := newSidecarNetworkMenuProgramsSource(owner.programs).list(t.Context())
	if err != nil || len(programs) != 1 || programs[0].name != "Weekly report" || programs[0].progress != nil ||
		programs[0].runningRunCount != 0 || programs[0].busy != sidecar.AgentStateIdle {
		t.Fatalf("a program with no run read as %+v, %v", programs, err)
	}
}
