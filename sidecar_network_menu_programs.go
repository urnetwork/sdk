//go:build !ios_extension && !js && !sidecar_http

package sdk

// Projects the signed-in person's program status for the desktop menu (D4).
// The view takes complete readouts from an authorized source for one opening.
// The program id addresses T14, and a positive overflow opens T13. The
// controller's Programs section (networkMenuPrograms) reads the source at
// each opening and after each change while the menu stays open.
//
// The source a desktop host attaches is a Sidecar's Programs()
// (sidecarNetworkMenuProgramsSource, through
// Api.OpenNetworkMenuViewControllerWithSidecar): one read of the list's All
// part with each program's v1 status object, on the local core or over ur
// daemon's program.list, and Subscribe("") as the change signal. It reads the
// sidecar module's program types, so it is a sidecar-role file
// (TestSdkImportsTheSidecarModuleByRole).

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Tunes the compact desktop list.
type networkMenuProgramsSettings struct {
	// D4's maximum number of rows before the overflow item.
	ProgramMaxCount int
	// The least time from the start of one read to the start of the next
	// while the menu stays open, so a burst of changes is one read.
	ReadMinInterval time.Duration
}

// D4 leaves further programs to the full Programs screen. Reads follow
// Subscribe's pace, at most twice a second (UI-27).
func defaultNetworkMenuProgramsSettings() networkMenuProgramsSettings {
	return networkMenuProgramsSettings{ProgramMaxCount: 20, ReadMinInterval: 500 * time.Millisecond}
}

// D4's groups in menu order. Needs you takes precedence over busy state.
type networkMenuProgramGroup int

const (
	networkMenuProgramNeedsYou networkMenuProgramGroup = iota
	networkMenuProgramWorking
	networkMenuProgramWaiting
	networkMenuProgramIdle
	networkMenuProgramOffline
)

// An aggregate for one program, from the authorized member's local readout.
// The source selects the run and supplies its measured activity and progress.
type networkMenuProgramStatus struct {
	programId       sidecar.Id
	name            string
	runningRunCount int
	busy            sidecar.AgentState
	lastActive      time.Time
	needsYouCount   int
	progress        *sidecar.AgentWorkProgress
}

// Localization inputs for the run's progress words.
type networkMenuProgramProgress struct {
	// An empty kind means progress is unavailable. The explicit none kind
	// means the run has no goal, with open counting its running agents.
	kind        sidecar.AgentWorkProgressKind
	finished    int64
	failed      int64
	open        int64
	total       int64
	unit        string
	done24h     int
	hasDone24h  bool
	timeLeftS   int64
	hasTimeLeft bool
	ended       sidecar.AgentWorkOutcome
}

// A read-only program row. The name and unit are displayed as plain text.
type networkMenuProgramRow struct {
	programId       sidecar.Id
	name            string
	group           networkMenuProgramGroup
	runningRunCount int
	busy            sidecar.AgentState
	lastActive      time.Time
	needsYouCount   int
	progress        networkMenuProgramProgress
}

// The states available to the desktop renderer.
type networkMenuProgramsState int

const (
	networkMenuProgramsClosed networkMenuProgramsState = iota
	networkMenuProgramsSignedOut
	networkMenuProgramsLoading
	networkMenuProgramsEmpty
	networkMenuProgramsFailed
	networkMenuProgramsShown
)

// The bounded readout for one menu opening.
type networkMenuProgramsSnapshot struct {
	state         networkMenuProgramsState
	rows          []networkMenuProgramRow
	overflowCount int
}

// Keeps the first eligible rows in menu order. The adapter supplies the
// complete view for the signed-in member and supported provider version,
// with unique program ids and the app's name comparison.
func networkMenuProgramsFrom(
	programs []networkMenuProgramStatus,
	compareNames func(a, b string) int,
) networkMenuProgramsSnapshot {
	if compareNames == nil {
		return networkMenuProgramsSnapshot{state: networkMenuProgramsFailed}
	}
	settings := defaultNetworkMenuProgramsSettings()
	limit := settings.ProgramMaxCount
	type rankedProgram struct {
		program networkMenuProgramStatus
		group   networkMenuProgramGroup
	}
	compare := func(a, b rankedProgram) int {
		if c := cmp.Compare(a.group, b.group); c != 0 {
			return c
		}
		if c := compareNames(a.program.name, b.program.name); c != 0 {
			return c
		}
		return a.program.programId.Cmp(b.program.programId)
	}
	rankedPrograms := make([]rankedProgram, 0, min(limit, len(programs)))
	eligibleCount := 0
	for _, program := range programs {
		if program.runningRunCount <= 0 && program.needsYouCount <= 0 {
			continue
		}
		if program.programId == (sidecar.Id{}) {
			return networkMenuProgramsSnapshot{state: networkMenuProgramsFailed}
		}
		var group networkMenuProgramGroup
		switch program.busy {
		case sidecar.AgentStateWorking:
			group = networkMenuProgramWorking
		case sidecar.AgentStateWaiting:
			group = networkMenuProgramWaiting
		case sidecar.AgentStateIdle:
			group = networkMenuProgramIdle
		case sidecar.AgentStateOffline:
			group = networkMenuProgramOffline
		default:
			return networkMenuProgramsSnapshot{state: networkMenuProgramsFailed}
		}
		if 0 < program.needsYouCount {
			group = networkMenuProgramNeedsYou
		}
		eligibleCount++
		candidate := rankedProgram{program: program, group: group}
		index, _ := slices.BinarySearchFunc(rankedPrograms, candidate, compare)
		if limit <= index {
			continue
		}
		if len(rankedPrograms) == limit {
			rankedPrograms = rankedPrograms[:limit-1]
		}
		rankedPrograms = slices.Insert(rankedPrograms, index, candidate)
	}
	if eligibleCount == 0 {
		return networkMenuProgramsSnapshot{state: networkMenuProgramsEmpty}
	}
	rows := make([]networkMenuProgramRow, 0, len(rankedPrograms))
	for _, ranked := range rankedPrograms {
		program := ranked.program
		rows = append(rows, networkMenuProgramRow{
			programId:       program.programId,
			name:            program.name,
			group:           ranked.group,
			runningRunCount: program.runningRunCount,
			busy:            program.busy,
			lastActive:      program.lastActive,
			needsYouCount:   program.needsYouCount,
			progress:        networkMenuProgramProgressFrom(program.progress),
		})
	}
	return networkMenuProgramsSnapshot{
		state:         networkMenuProgramsShown,
		rows:          rows,
		overflowCount: eligibleCount - len(rows),
	}
}

// Keeps the numbers for the menu's words. The provider measures and rounds ETA.
func networkMenuProgramProgressFrom(progress *sidecar.AgentWorkProgress) networkMenuProgramProgress {
	if progress == nil {
		return networkMenuProgramProgress{}
	}
	words := networkMenuProgramProgress{
		kind:     progress.Kind,
		finished: progress.Done + progress.Failed + progress.Skipped,
		failed:   progress.Failed,
		open:     progress.Open,
		total:    progress.Total,
		unit:     progress.Unit,
	}
	if progress.Done24h != nil {
		words.done24h, words.hasDone24h = *progress.Done24h, true
	}
	if progress.Ended != nil {
		words.ended = *progress.Ended
	} else if progress.TimeLeftS != nil &&
		(progress.Kind == sidecar.AgentWorkProgressSteps || progress.Kind == sidecar.AgentWorkProgressCount) {
		words.timeLeftS, words.hasTimeLeft = *progress.TimeLeftS, true
	}
	return words
}

// Owns one opening's cancellation and eventual subscription. Its identity
// also checks that a completion belongs to the current opening.
type networkMenuProgramsOpening struct {
	ctx             context.Context
	cancel          context.CancelFunc
	menu            *networkMenuOpening
	stopOnMenuClose func() bool
	stopOnCancel    func() bool
	subscription    Sub
	cleanup         func()
}

// Checks the owner's lifetime and the same opening deadline as the controller.
func (self *networkMenuProgramsOpening) active() bool {
	return self.ctx.Err() == nil && self.menu.active()
}

// Holds private submenu data for one opening. Safe for concurrent use.
type networkMenuProgramsView struct {
	stateLock sync.Mutex
	opening   *networkMenuProgramsOpening
	readout   networkMenuProgramsSnapshot
}

// Starts a lifetime for the current menu and verified member. A provider
// starts work only when both are active and this call returns a new token.
func (self *networkMenuProgramsView) open(menu *networkMenuOpening, ownerCtx context.Context) *networkMenuProgramsOpening {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if menu == nil || !menu.active() || ownerCtx == nil || ownerCtx.Err() != nil ||
		(self.opening != nil && self.opening.active()) {
		return nil
	}
	ctx, cancel := context.WithCancel(ownerCtx)
	opening := &networkMenuProgramsOpening{ctx: ctx, cancel: cancel, menu: menu}
	opening.stopOnMenuClose = context.AfterFunc(menu.ctx, cancel)
	opening.stopOnCancel = context.AfterFunc(ctx, func() {
		self.retire(opening)
	})
	self.opening = opening
	self.readout = networkMenuProgramsSnapshot{state: networkMenuProgramsLoading}
	return opening
}

// Clears the readout and detaches the opening. Run the returned cleanup
// outside controller locks so subscription shutdown can finish a callback.
func (self *networkMenuProgramsView) close(signedOut bool) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	opening := self.opening
	self.opening = nil
	state := networkMenuProgramsClosed
	if signedOut {
		state = networkMenuProgramsSignedOut
	}
	self.readout = networkMenuProgramsSnapshot{state: state}
	if opening == nil {
		return func() {}
	}
	return opening.detachWithLock()
}

// Ends an expired owner's opening, allowing a new owner to have opened the
// menu already. Each token owns its subscription even after replacement.
func (self *networkMenuProgramsView) retire(opening *networkMenuProgramsOpening) {
	cleanup := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.opening == opening {
			self.opening = nil
			self.readout = networkMenuProgramsSnapshot{state: networkMenuProgramsClosed}
		}
		return opening.detachWithLock()
	}()
	cleanup()
}

// Takes the subscription and shares one cleanup across explicit close and
// owner cancellation. Callers hold the view's state lock.
func (self *networkMenuProgramsOpening) detachWithLock() func() {
	if self.cleanup == nil {
		subscription := self.subscription
		self.subscription = nil
		self.cleanup = sync.OnceFunc(func() {
			self.stopOnMenuClose()
			self.stopOnCancel()
			self.cancel()
			if subscription != nil {
				subscription.Close()
			}
		})
	}
	return self.cleanup
}

// Reports whether the operation can still publish to the current opening.
func (self *networkMenuProgramsView) acceptsWithLock(opening *networkMenuProgramsOpening) bool {
	return opening != nil && self.opening == opening && opening.active()
}

// Takes ownership of the subscription, or returns it for the caller to close
// outside the lock if this opening has ended or already owns a subscription.
func (self *networkMenuProgramsView) attach(opening *networkMenuProgramsOpening, subscription Sub) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.acceptsWithLock(opening) || opening.subscription != nil {
		return subscription
	}
	opening.subscription = subscription
	return nil
}

// Takes ownership of the projected readout for the current opening. The
// caller reconciles the provider's List and Subscribe ordering before calling.
func (self *networkMenuProgramsView) update(opening *networkMenuProgramsOpening, snapshot networkMenuProgramsSnapshot) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.acceptsWithLock(opening) {
		return false
	}
	self.readout = snapshot
	return true
}

// Returns a value whose rows the recipient owns.
func (self *networkMenuProgramsView) snapshot() networkMenuProgramsSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.opening != nil && !self.opening.active() {
		return networkMenuProgramsSnapshot{state: networkMenuProgramsClosed}
	}
	snapshot := self.readout
	snapshot.rows = slices.Clone(snapshot.rows)
	return snapshot
}

// What the menu reads of the person's programs (DESIGN-UI D4): this device's
// local Programs() catalog, through its List and its Subscribe, never its
// acts. Both are local reads, so a program running on another device shows as
// this device already knows it (Q-UI-94).
type networkMenuProgramsSource interface {
	// The signed-in member's lifetime on this device. It ends at sign-out,
	// which retires the opening and leaves the section signed out. Called
	// with the controller's lock held, so it takes no lock of the
	// controller's.
	ownerContext() context.Context
	// Every program of the member's local catalog with its status, read at
	// the opening and again after each change. Program ids are unique.
	list(ctx context.Context) ([]networkMenuProgramStatus, error)
	// Calls changed at each change of a program's status until the Sub
	// closes. The opening subscribes before its first read, so a change at
	// admission reaches that read or a later one.
	subscribe(changed func()) (Sub, error)
}

// The controller's Programs section: one view over one source, read only
// while the menu is open. Safe for concurrent use.
type networkMenuPrograms struct {
	source   networkMenuProgramsSource
	settings networkMenuProgramsSettings
	view     networkMenuProgramsView
	// the order within a group
	compareNames func(a, b string) int
	// the wait before a read within ReadMinInterval of the last: time.After,
	// replaced only by tests
	after func(timeout time.Duration) <-chan time.Time

	// Called after each read has been applied or dropped, and after a failed
	// subscription; tests only, set before any opening.
	testingAfterRead func()
}

func newNetworkMenuPrograms(source networkMenuProgramsSource) *networkMenuPrograms {
	return &networkMenuPrograms{
		source:   source,
		settings: defaultNetworkMenuProgramsSettings(),
		// the order the menu's device rows use
		compareNames: func(a, b string) int {
			return strings.Compare(strings.ToLower(a), strings.ToLower(b))
		},
		after: time.After,
	}
}

// Starts the opening's reads on a goroutine of their own and returns at once.
// changed marks each readout this applies.
func (self *networkMenuPrograms) opened(menu *networkMenuOpening, changed func()) {
	ownerCtx := self.source.ownerContext()
	opening := self.view.open(menu, ownerCtx)
	if opening == nil {
		if ownerCtx == nil || ownerCtx.Err() != nil {
			// no member is signed in here: D1 has no Programs section
			self.view.close(true)()
			changed()
		}
		return
	}
	changed()
	go connect.HandleError(func() {
		self.follow(opening, ownerCtx, changed)
	})
}

// Subscribes, then reads at the opening and after each change, at most once a
// ReadMinInterval, until the opening ends. A failed read shows "Couldn't load
// your programs." until a read succeeds; after that a failed read tells
// nothing, as Subscribe's own failed reads tell nothing.
func (self *networkMenuPrograms) follow(
	opening *networkMenuProgramsOpening,
	ownerCtx context.Context,
	changed func(),
) {
	defer func() {
		if ownerCtx.Err() != nil {
			// sign-out retired the opening: the section ends signed out
			changed()
		}
	}()
	wake := make(chan struct{}, 1)
	subscription, err := self.source.subscribe(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	if err != nil {
		if self.view.update(opening, networkMenuProgramsSnapshot{state: networkMenuProgramsFailed}) {
			changed()
		}
		if self.testingAfterRead != nil {
			self.testingAfterRead()
		}
		return
	}
	if rejected := self.view.attach(opening, subscription); rejected != nil {
		rejected.Close()
		return
	}
	read := false
	for {
		readTime := opening.menu.now()
		programs, err := self.source.list(opening.ctx)
		applied := opening.active()
		if err == nil || !read {
			snapshot := networkMenuProgramsSnapshot{state: networkMenuProgramsFailed}
			if err == nil {
				snapshot = networkMenuProgramsFrom(programs, self.compareNames)
				read = true
			}
			applied = self.view.update(opening, snapshot)
			if applied {
				changed()
			}
		}
		if self.testingAfterRead != nil {
			self.testingAfterRead()
		}
		if !applied {
			return
		}
		select {
		case <-opening.ctx.Done():
			return
		case <-wake:
		}
		// changes within ReadMinInterval of the last read wait out the rest,
		// so they come to one read
		if rest := self.settings.ReadMinInterval - opening.menu.now().Sub(readTime); 0 < rest {
			select {
			case <-opening.ctx.Done():
				return
			case <-self.after(rest):
			}
		}
	}
}

// The section's readout, as the snapshot carries it. A closed menu shows
// nothing, and its next opening reads first.
func (self *networkMenuPrograms) readout() (state string, programs []*NetworkMenuProgram, overflowCount int) {
	snapshot := self.view.snapshot()
	switch snapshot.state {
	case networkMenuProgramsSignedOut:
		return NetworkMenuProgramsSignedOut, nil, 0
	case networkMenuProgramsClosed:
		if ownerCtx := self.source.ownerContext(); ownerCtx == nil || ownerCtx.Err() != nil {
			return NetworkMenuProgramsSignedOut, nil, 0
		}
		return NetworkMenuProgramsLoading, nil, 0
	case networkMenuProgramsLoading:
		return NetworkMenuProgramsLoading, nil, 0
	case networkMenuProgramsEmpty:
		return NetworkMenuProgramsEmpty, nil, 0
	case networkMenuProgramsShown:
		programs = make([]*NetworkMenuProgram, 0, len(snapshot.rows))
		for _, row := range snapshot.rows {
			programs = append(programs, networkMenuProgramOf(row))
		}
		return NetworkMenuProgramsShown, programs, snapshot.overflowCount
	default:
		return NetworkMenuProgramsFailed, nil, 0
	}
}

// A row as the app words it.
func networkMenuProgramOf(row networkMenuProgramRow) *NetworkMenuProgram {
	program := &NetworkMenuProgram{
		ProgramId:          row.programId.String(),
		Name:               row.name,
		Group:              networkMenuProgramGroupId(row.group),
		Busy:               string(row.busy),
		RunningRunCount:    row.runningRunCount,
		NeedsYouCount:      row.needsYouCount,
		ProgressKind:       string(row.progress.kind),
		ProgressFinished:   row.progress.finished,
		ProgressFailed:     row.progress.failed,
		ProgressOpen:       row.progress.open,
		ProgressTotal:      row.progress.total,
		ProgressUnit:       row.progress.unit,
		ProgressDone24h:    row.progress.done24h,
		HasProgressDone24h: row.progress.hasDone24h,
		TimeLeftSeconds:    row.progress.timeLeftS,
		HasTimeLeft:        row.progress.hasTimeLeft,
		Ended:              string(row.progress.ended),
	}
	if !row.lastActive.IsZero() {
		program.LastActiveTime = row.lastActive.UnixMilli()
	}
	return program
}

// A group as the snapshot names it.
func networkMenuProgramGroupId(group networkMenuProgramGroup) string {
	switch group {
	case networkMenuProgramNeedsYou:
		return NetworkMenuProgramGroupNeedsYou
	case networkMenuProgramWorking:
		return NetworkMenuProgramGroupWorking
	case networkMenuProgramWaiting:
		return NetworkMenuProgramGroupWaiting
	case networkMenuProgramIdle:
		return NetworkMenuProgramGroupIdle
	default:
		return NetworkMenuProgramGroupOffline
	}
}

// Opens the menu's view of the network on this api, as
// OpenNetworkMenuViewController does, with D4's Programs section over
// sidecarInstance's Programs(): the person's running programs and those that
// wait on them, read only while the menu is open. Closing the Sidecar, as the
// app does at sign-out, ends the section signed out. A nil Sidecar opens the
// menu with no Programs section. The listeners section stays unavailable
// until a listeners source is wired (M13a). The caller closes the controller;
// it ends with the api.
func (self *Api) OpenNetworkMenuViewControllerWithSidecar(sidecarInstance *Sidecar) *NetworkMenuViewController {
	var programs networkMenuProgramsSection
	if sidecarInstance != nil {
		programs = newNetworkMenuPrograms(newSidecarNetworkMenuProgramsSource(sidecarInstance.Programs()))
	}
	return newNetworkMenuViewController(self.ctx, self, nil, programs, defaultNetworkMenuSettings())
}

// A list read the menu cannot show: a program without its status object, a
// status of another program, or a program listed twice. The text names no
// value of the list.
var errNetworkMenuProgramsUnread = errors.New("network menu: the programs' statuses could not be read")

// The menu's source over a Sidecar's Programs(). The Sidecar's ctx is the
// member's lifetime on this device. Safe for concurrent use, as Programs() is.
type sidecarNetworkMenuProgramsSource struct {
	programs *SidecarPrograms
}

func newSidecarNetworkMenuProgramsSource(programs *SidecarPrograms) *sidecarNetworkMenuProgramsSource {
	return &sidecarNetworkMenuProgramsSource{programs: programs}
}

// The Sidecar's ctx, which its Close ends. Takes no lock.
func (self *sidecarNetworkMenuProgramsSource) ownerContext() context.Context {
	return self.programs.ctx()
}

// Every program of the member's list with its status object, from one read.
// A row the list could not give a status (it builds statuses on the agents'
// cards, and answers none where it could not read them) fails the read, so an
// outage never reads as nothing running. A program with no run seen has no
// progress.
func (self *sidecarNetworkMenuProgramsSource) list(ctx context.Context) ([]networkMenuProgramStatus, error) {
	list, remote, err := self.programs.backend()
	if err != nil {
		return nil, err
	}
	view := &sidecar.ProgramListView{}
	if remote != nil {
		params := &sidecarControlProgramListParams{
			Network: sidecarSupportNetwork(remote), Part: string(sidecar.ProgramListPartAll), Status: true,
		}
		if err := remote.call(ctx, sidecarControlMethodProgramList, params, false, view); err != nil {
			return nil, err
		}
	} else if view, err = list.List(ctx, &sidecar.ProgramListArgs{Part: sidecar.ProgramListPartAll, Status: true}); err != nil {
		return nil, err
	}
	if view == nil {
		return nil, errNetworkMenuProgramsUnread
	}
	programs := make([]networkMenuProgramStatus, 0, len(view.All))
	listed := map[sidecar.Id]bool{}
	for _, row := range view.All {
		if row == nil || row.Status == nil || row.Status.Program != row.Id || listed[row.Id] {
			return nil, errNetworkMenuProgramsUnread
		}
		listed[row.Id] = true
		status := row.Status
		program := networkMenuProgramStatus{
			programId:       row.Id,
			name:            row.Name,
			runningRunCount: status.RunsRunning,
			busy:            status.Busy,
			needsYouCount:   status.NeedsYou,
		}
		if status.LastActive != nil {
			program.lastActive = *status.LastActive
		}
		if status.Run != nil {
			program.progress = networkMenuAgentWorkProgressOf(status.Progress)
		}
		programs = append(programs, program)
	}
	return programs, nil
}

// Subscribe("") over every program: each program's object as it stands, then
// each change, at most twice a second. The menu reads the list again at each
// signal rather than patching a row, so a signal carries nothing.
func (self *sidecarNetworkMenuProgramsSource) subscribe(changed func()) (Sub, error) {
	return self.programs.Subscribe("", networkMenuProgramStatusChanged(changed))
}

// A status listener that only signals.
type networkMenuProgramStatusChanged func()

func (self networkMenuProgramStatusChanged) OnStatus(statusJson string) {
	self()
}

// A status object's progress, with the numbers the menu's words read
// (networkMenuProgramProgressFrom).
func networkMenuAgentWorkProgressOf(progress sidecar.ProgramStatusProgress) *sidecar.AgentWorkProgress {
	work := &sidecar.AgentWorkProgress{
		Kind:      progress.Kind,
		Done:      progress.Done,
		Failed:    progress.Failed,
		Skipped:   progress.Skipped,
		Open:      progress.Open,
		Total:     progress.Total,
		Done24h:   progress.Done24h,
		TimeLeftS: progress.TimeLeftS,
		Ended:     progress.Ended,
	}
	if progress.Unit != nil {
		work.Unit = *progress.Unit
	}
	return work
}
