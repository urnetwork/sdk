//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

var errSidecarHarnessWorkLocal = errors.New("harness: work views require an in-process Harness")

// SidecarHarnessWork is the person's local work view of one agent and run.
// The view is read-only and safe for concurrent use.
type SidecarHarnessWork struct {
	ctx         context.Context
	ownerClosed func() bool
	harness     *sidecar.Harness
	clock       sidecar.Clock
	agentId     sidecar.Id
	runId       sidecar.Id
}

// SidecarHarnessWorkListener receives the initial state and later snapshots
// in order on a Go thread. A closed notification may follow the last snapshot.
// Reported text is for the person's plain-text view.
type SidecarHarnessWorkListener interface {
	OnWorkState(stateJson string)
}

// Work opens the local view for a pair returned by Agents. Reopened live runs
// use their recovered state. The view never follows an agent to a different run.
func (self *SidecarHarness) Work(agentId, runId string) (*SidecarHarnessWork, error) {
	return traceWithReturnError(func() (*SidecarHarnessWork, error) {
		if self.harness == nil {
			return nil, errSidecarHarnessWorkLocal
		}
		agent, agentErr := sidecar.ParseId(agentId)
		run, runErr := sidecar.ParseId(runId)
		if agentErr != nil || runErr != nil || agent == (sidecar.Id{}) || run == (sidecar.Id{}) {
			return nil, errSidecarHarnessRequest
		}
		work := &SidecarHarnessWork{ctx: self.ctx(), harness: self.harness, clock: self.clock, agentId: agent, runId: run}
		if self.args != nil && self.args.harnessWorkCtx != nil {
			work.ctx = self.args.harnessWorkCtx
			work.ownerClosed = self.args.harnessWorkClosed
		}
		if err := work.check(); err != nil {
			return nil, err
		}
		if _, err := work.harness.WorkState(agent, run); err != nil {
			return nil, err
		}
		if err := work.check(); err != nil {
			return nil, err
		}
		return work, nil
	})
}

// The plan and numeric progress share the report's revision. Activity is a
// separate Harness measurement and can be absent after the agent closes.
type sidecarHarnessWorkState struct {
	Jobs             []sidecar.HarnessRunningJob   `json:"jobs,omitempty"`
	Parallel         *sidecar.HarnessParallelMeter `json:"parallel,omitempty"`
	Parked           []*sidecar.HarnessParkedCall  `json:"parked,omitempty"`
	Agent            sidecar.Id                    `json:"agent"`
	Run              sidecar.Id                    `json:"run"`
	Revision         uint64                        `json:"revision"`
	ProgressRevision uint64                        `json:"progress_revision"`
	Work             *sidecar.AgentWorkSnapshot    `json:"work"`
	Progress         *sidecar.AgentWorkProgress    `json:"progress,omitempty"`
	Activity         *sidecar.AgentWorkActivity    `json:"activity,omitempty"`
}

// The admitted agent finished closing. The last delivered report is final
// when the same agent's close observation certifies it.
type sidecarHarnessWorkClosed struct {
	Agent               sidecar.Id `json:"agent"`
	Run                 sidecar.Id `json:"run"`
	Closed              bool       `json:"closed"`
	FinalStateAvailable bool       `json:"final_state_available"`
}

// State reads the current plan, its measured progress and the agent's activity.
// Revision zero means no report. A null work field at a later revision is a clear.
func (self *SidecarHarnessWork) State() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if err := self.check(); err != nil {
			return "", err
		}
		update, err := self.harness.WorkState(self.agentId, self.runId)
		if err != nil {
			return "", err
		}
		return self.json(self.snapshot(update))
	})
}

// Subscribe sends an initial state, then the latest accepted work updates.
// The report revision lets the view distinguish a plan update from a progress
// sample. The view also rereads the exact run at the Harness work cadence.
// Closing the subscription releases the Harness listener.
func (self *SidecarHarnessWork) Subscribe(listener SidecarHarnessWorkListener) (Sub, error) {
	return traceWithReturnError(func() (Sub, error) {
		return self.subscribe(listener, self.harness.ObserveWork)
	})
}

// Starts an observation after registering for live reports, including ones
// accepted while the initial snapshot is being read.
func (self *SidecarHarnessWork) subscribe(listener SidecarHarnessWorkListener,
	observeWork func(context.Context, sidecar.Id, sidecar.Id, func(*sidecar.HarnessEvent)) (*sidecar.HarnessWorkUpdate, *sidecar.HarnessWorkObservation, func(), error)) (Sub, error) {
	if listener == nil {
		return nil, errSidecarHarnessRequest
	}
	if err := self.check(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(self.ctx)
	updates := &sidecarHarnessWorkUpdates{wake: make(chan struct{}, 1)}
	initial, observation, unsubscribe, err := observeWork(ctx, self.agentId, self.runId, func(event *sidecar.HarnessEvent) {
		if event.Enclave == "" && self.check() == nil && ctx.Err() == nil {
			updates.offer(event.WorkUpdate())
		}
	})
	if err != nil {
		cancel()
		return nil, err
	}
	release := sync.OnceFunc(func() {
		cancel()
		unsubscribe()
	})
	stopOnClose := context.AfterFunc(self.ctx, release)
	stop := func() {
		stopOnClose()
		release()
	}
	state := self.observedSnapshot(observation, initial)
	encoded, err := self.json(state)
	if err != nil {
		stop()
		return nil, err
	}
	go func() {
		// The native bridge can release its capture after the worker stops.
		// This hook runs after subscription cleanup and the last admitted call.
		if observer, ok := listener.(interface{ HarnessWorkListenerDetached() }); ok {
			defer func() { _ = trace(observer.HarnessWorkListenerDetached) }()
		}
		defer stop()
		// A callback panic can contain private report text.
		_ = trace(func() {
			deliveredAt := self.clock.Now()
			if self.check() == nil && ctx.Err() == nil {
				listener.OnWorkState(encoded)
				self.follow(ctx, listener, updates, observation, state, sidecarHarnessWorkCursorOf(initial), deliveredAt)
			}
		})
	}()
	return newSub(stop), nil
}

// Rereads live work and the admitted agent's final report at the same delivery
// cadence. The terminal signal follows the last available snapshot.
func (self *SidecarHarnessWork) follow(ctx context.Context, listener SidecarHarnessWorkListener,
	updates *sidecarHarnessWorkUpdates, observation *sidecar.HarnessWorkObservation, lastState *sidecarHarnessWorkState,
	lastCursor sidecarHarnessWorkCursor, deliveredAt time.Time) {
	interval := max(self.harness.Settings().WorkUpdateMinInterval, sidecar.DefaultHarnessSettings().WorkUpdateMinInterval)
	nextDelivery := deliveredAt.Add(interval)
	tick := sidecar.ClockAfterAt(self.clock, nextDelivery)
	for self.check() == nil && ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-updates.wake:
		case <-tick:
			tick = self.clock.After(interval)
		}
		if self.check() != nil || ctx.Err() != nil {
			return
		}
		if self.clock.Now().Before(nextDelivery) {
			continue
		}
		final, closed := observation.Final()
		update := updates.take(closed)
		finalAvailable := final != nil && sidecarHarnessWorkCursorOf(final).compare(lastCursor) >= 0
		available := update != nil
		if finalAvailable {
			update, available = final, true
		} else if !closed && observation.Live() {
			current, err := self.harness.WorkState(self.agentId, self.runId)
			if err == nil && observation.Live() && sidecarHarnessWorkCursorOf(current).compare(sidecarHarnessWorkCursorOf(update)) >= 0 {
				update, available = current, true
			}
		}
		cursor := sidecarHarnessWorkCursorOf(update)
		if available && cursor.compare(lastCursor) >= 0 {
			lastCursor = cursor
			state := self.observedSnapshot(observation, update)
			if !reflect.DeepEqual(lastState.withoutSampleTimes(), state.withoutSampleTimes()) {
				encoded, err := self.json(state)
				if err != nil {
					return
				}
				lastState = state
				nextDelivery = self.clock.Now().Add(interval)
				if self.check() != nil || ctx.Err() != nil {
					return
				}
				listener.OnWorkState(encoded)
				continue
			}
		}
		if closed {
			state, err := self.json(&sidecarHarnessWorkClosed{
				Agent: self.agentId, Run: self.runId, Closed: true, FinalStateAvailable: finalAvailable,
			})
			if err == nil && self.check() == nil && ctx.Err() == nil {
				listener.OnWorkState(state)
			}
			return
		}
	}
}

// EarlierGoals pages the run's prior goals, including their last reported
// states and closure times. Pass "" to start or next_before for the next page.
func (self *SidecarHarnessWork) EarlierGoals(before string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if err := self.check(); err != nil {
			return "", err
		}
		var revision uint64
		if before != "" {
			value, err := strconv.ParseUint(before, 10, 64)
			if err != nil {
				return "", errSidecarHarnessRequest
			}
			revision = value
		}
		goals, err := self.harness.EarlierWorkGoals(self.agentId, self.runId, revision)
		if err != nil {
			return "", err
		}
		page := &sidecar.HarnessWorkEarlierReply{Goals: goals}
		settings := self.harness.Settings().Work
		if settings == nil {
			settings = sidecar.DefaultAgentWorkSettings()
		}
		if len(goals) != 0 && len(goals) == settings.EarlierGoalPageCount {
			last := goals[len(goals)-1].GoalRevision
			older, err := self.harness.EarlierWorkGoals(self.agentId, self.runId, last)
			if err != nil {
				return "", err
			}
			if len(older) != 0 {
				page.NextBefore = last
			}
		}
		return self.json(page)
	})
}

// Items pages a step's current list. The JSON names a step and may include
// state, search and cursor. Reuse a cursor only with the same list and filters.
func (self *SidecarHarnessWork) Items(queryJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if err := self.check(); err != nil {
			return "", err
		}
		query := sidecar.HarnessWorkItemQuery{}
		decoder := json.NewDecoder(strings.NewReader(queryJson))
		decoder.DisallowUnknownFields()
		var extra json.RawMessage
		if decoder.Decode(&query) != nil || query.Step == "" || decoder.Decode(&extra) != io.EOF {
			return "", errSidecarHarnessRequest
		}
		page, err := self.harness.WorkItems(self.agentId, self.runId, query)
		if err != nil {
			return "", err
		}
		return self.json(page)
	})
}

func (self *SidecarHarnessWork) check() error {
	if self.harness == nil || self.ctx == nil {
		return errSidecarHarnessWorkLocal
	}
	if err := self.ctx.Err(); err != nil {
		return err
	}
	// A concurrent Close can return after the owner marks itself closed
	// and before the first caller cancels its event context.
	if self.ownerClosed != nil && self.ownerClosed() {
		return context.Canceled
	}
	return nil
}

// Copies the agent's report without sampling live activity.
func (self *SidecarHarnessWork) reportSnapshot(update *sidecar.HarnessWorkUpdate) *sidecarHarnessWorkState {
	state := &sidecarHarnessWorkState{Agent: self.agentId, Run: self.runId}
	if update != nil {
		state.Revision, state.ProgressRevision = update.Revision, update.ProgressRevision
		if update.Work != nil {
			work := *update.Work
			state.Progress, work.Progress = work.Progress, nil
			state.Work = &work
		}
	}
	return state
}

// Uses live samples only while the admitted agent still owns the view.
func (self *SidecarHarnessWork) observedSnapshot(observation *sidecar.HarnessWorkObservation, update *sidecar.HarnessWorkUpdate) *sidecarHarnessWorkState {
	if observation.Live() {
		state := self.snapshot(update)
		if observation.Live() {
			return state
		}
	}
	return self.reportSnapshot(update)
}

// Adds current local activity and an independently sampled no-goal projection.
func (self *SidecarHarnessWork) snapshot(update *sidecar.HarnessWorkUpdate) *sidecarHarnessWorkState {
	state := self.reportSnapshot(update)
	if state.Work == nil {
		// A later report and clear can leave no goal again. Confirm this
		// is still the same report after sampling its no-goal progress.
		if progress, err := self.harness.WorkProgress(self.agentId, self.runId); err == nil && progress.Kind == sidecar.AgentWorkProgressNone {
			if current, err := self.harness.WorkState(self.agentId, self.runId); err == nil &&
				sidecarHarnessWorkCursorOf(current).revision == state.Revision {
				state.Progress = &progress
			}
		}
	}
	if observed, err := self.harness.RunActivityState(self.agentId, self.runId); err == nil {
		state.Activity, state.Parallel = observed.Activity, observed.Parallel
		state.Parked, state.Jobs = observed.Parked, observed.Jobs
	}
	return state
}

// A time sample alone does not change the visible progress. While Working,
// a new last-active timestamp merely records that the same work is ongoing.
func (self sidecarHarnessWorkState) withoutSampleTimes() sidecarHarnessWorkState {
	if self.Progress != nil {
		progress := *self.Progress
		progress.SampledAt = time.Time{}
		self.Progress = &progress
	}
	// Usage publishes the exact counters. A clock tick alone isn't a new
	// report, except when a wait crosses the next whole minute on its card.
	self.Parallel = nil
	if self.Activity != nil {
		activity := *self.Activity
		if self.Activity.Busy == sidecar.AgentStateWorking {
			activity.LastActive = time.Time{}
		}
		activity.Waits = append([]sidecar.HarnessWaitRecord(nil), self.Activity.Waits...)
		for i := range activity.Waits {
			activity.Waits[i].DurationMs -= activity.Waits[i].DurationMs % time.Minute.Milliseconds()
		}
		self.Activity = &activity
	}
	return self
}

func (self *SidecarHarnessWork) json(value any) (string, error) {
	encoded, err := sidecarHarnessJson(value)
	if err != nil {
		return "", err
	}
	if err := self.check(); err != nil {
		return "", err
	}
	return encoded, nil
}

type sidecarHarnessWorkCursor struct {
	revision         uint64
	progressRevision uint64
	sampledAt        time.Time
}

func sidecarHarnessWorkCursorOf(update *sidecar.HarnessWorkUpdate) sidecarHarnessWorkCursor {
	if update == nil {
		return sidecarHarnessWorkCursor{}
	}
	cursor := sidecarHarnessWorkCursor{revision: update.Revision, progressRevision: update.ProgressRevision}
	if update.Work != nil && update.Work.Progress != nil {
		cursor.sampledAt = update.Work.Progress.SampledAt
	}
	return cursor
}

func (self sidecarHarnessWorkCursor) compare(other sidecarHarnessWorkCursor) int {
	return cmp.Or(cmp.Compare(self.revision, other.revision),
		cmp.Compare(self.progressRevision, other.progressRevision), self.sampledAt.Compare(other.sampledAt))
}

// Keeps one pending snapshot, even when the app listener stops draining.
// The Harness's subscription callback only offers to this slot.
type sidecarHarnessWorkUpdates struct {
	lock   sync.Mutex
	update *sidecar.HarnessWorkUpdate
	wake   chan struct{}
	sealed bool
}

func (self *sidecarHarnessWorkUpdates) offer(update *sidecar.HarnessWorkUpdate) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.sealed || sidecarHarnessWorkCursorOf(update).compare(sidecarHarnessWorkCursorOf(self.update)) <= 0 {
		return
	}
	self.update = update
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Sealing and taking the last accepted snapshot share a lock boundary.
func (self *sidecarHarnessWorkUpdates) take(seal bool) *sidecar.HarnessWorkUpdate {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.sealed = self.sealed || seal
	update := self.update
	self.update = nil
	return update
}
