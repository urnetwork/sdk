//go:build !ios_extension && !js && !sidecar_http

package sdk

// Projects the signed-in person's program status for the desktop menu (D4).
// The view takes complete readouts from an authorized source for one opening.
// The program id addresses T14, and a positive overflow opens T13.

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// Tunes the compact desktop list.
type networkMenuProgramsSettings struct {
	// D4's maximum number of rows before the overflow item.
	ProgramMaxCount int
}

// D4 leaves further programs to the full Programs screen.
func defaultNetworkMenuProgramsSettings() networkMenuProgramsSettings {
	return networkMenuProgramsSettings{ProgramMaxCount: 20}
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
