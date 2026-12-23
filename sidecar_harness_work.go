//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// SidecarHarnessWork is the person's work view of one agent and run, in this
// process, which ur.io's page Worker is too, or in the daemon
// (sidecar_harness_work_remote.go).
// The view is read-only and safe for concurrent use.
type SidecarHarnessWork struct {
	ctx         context.Context
	ownerClosed func() bool
	harness     *sidecar.Harness
	// The daemon's run, where harness is nil.
	remote  sidecarHarnessWorkDaemon
	clock   sidecar.Clock
	agentId sidecar.Id
	runId   sidecar.Id
}

// SidecarHarnessWorkListener receives the initial state and later snapshots
// in order on a Go thread. A closed notification may follow the last snapshot.
// Reported text is for the person's plain-text view.
type SidecarHarnessWorkListener interface {
	OnWorkState(stateJson string)
}

// A run of the daemon's. ur.io's page has none.
type sidecarHarnessWorkDaemon interface {
	state(ctx context.Context) (*sidecar.HarnessWorkView, error)
	items(ctx context.Context, query sidecar.HarnessWorkItemQuery) (*sidecar.HarnessWorkItemPage, error)
	earlierGoals(ctx context.Context, before uint64) (*sidecarHarnessWorkEarlier, error)
	subscribe(work *SidecarHarnessWork, listener SidecarHarnessWorkListener) (Sub, error)
}

// The ids of a view.
func sidecarHarnessWorkIds(agentId string, runId string) (agent sidecar.Id, run sidecar.Id, err error) {
	agent, agentErr := sidecar.ParseId(agentId)
	run, runErr := sidecar.ParseId(runId)
	if agentErr != nil || runErr != nil || agent == (sidecar.Id{}) || run == (sidecar.Id{}) {
		return sidecar.Id{}, sidecar.Id{}, errSidecarHarnessRequest
	}
	return agent, run, nil
}

// The view itself, once its Harness says that it has the run.
func (self *SidecarHarnessWork) opened() (*SidecarHarnessWork, error) {
	if err := self.check(); err != nil {
		return nil, err
	}
	if self.remote != nil {
		if _, err := self.remote.state(self.ctx); err != nil {
			return nil, err
		}
		return self, nil
	}
	if _, err := self.harness.WorkState(self.agentId, self.runId); err != nil {
		return nil, err
	}
	if err := self.check(); err != nil {
		return nil, err
	}
	return self, nil
}

// One state of the view, the same from either backend.
type sidecarHarnessWorkState = sidecar.HarnessWorkView

// The admitted agent finished closing. The last delivered report is final
// when the same agent's close observation certifies it.
type sidecarHarnessWorkClosed struct {
	Agent               sidecar.Id `json:"agent"`
	Run                 sidecar.Id `json:"run"`
	Closed              bool       `json:"closed"`
	FinalStateAvailable bool       `json:"final_state_available"`
}

// A page of the run's prior goals, newest first, as the daemon answers it
// (sidecar.HarnessWorkEarlierReply, which the page's core does not have).
type sidecarHarnessWorkEarlier struct {
	Goals      []*sidecar.AgentWorkSnapshot `json:"goals"`
	NextBefore uint64                       `json:"next_before,omitempty"`
}

// State reads the current plan, its measured progress and the agent's activity.
// Revision zero means no report. A null work field at a later revision is a clear.
func (self *SidecarHarnessWork) State() (string, error) {
	return traceWithReturnError(func() (string, error) {
		state, err := self.view()
		if err != nil {
			return "", err
		}
		return self.json(state)
	})
}

// The run as it is now, from either backend. Never nil without an error.
func (self *SidecarHarnessWork) view() (*sidecarHarnessWorkState, error) {
	if err := self.check(); err != nil {
		return nil, err
	}
	if self.remote != nil {
		return self.remote.state(self.ctx)
	}
	update, err := self.harness.WorkState(self.agentId, self.runId)
	if err != nil {
		return nil, err
	}
	return self.snapshot(update), nil
}

// Subscribe sends an initial state, then the latest accepted work updates.
// The report revision lets the view distinguish a plan update from a progress
// sample. The view also rereads the exact run at the Harness work cadence.
// Closing the subscription releases the Harness listener.
func (self *SidecarHarnessWork) Subscribe(listener SidecarHarnessWorkListener) (Sub, error) {
	return traceWithReturnError(func() (Sub, error) {
		if self.remote != nil {
			return self.remote.subscribe(self, listener)
		}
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
				self.follow(ctx, listener, updates, observation, state, initial, deliveredAt)
			}
		})
	}()
	return newSub(stop), nil
}

// Rereads live work and the admitted agent's final report at the same delivery
// cadence. The terminal signal follows the last available snapshot.
func (self *SidecarHarnessWork) follow(ctx context.Context, listener SidecarHarnessWorkListener,
	updates *sidecarHarnessWorkUpdates, observation *sidecar.HarnessWorkObservation, lastState *sidecarHarnessWorkState,
	last *sidecar.HarnessWorkUpdate, deliveredAt time.Time) {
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
		finalAvailable := final != nil && 0 <= sidecar.CompareHarnessWorkUpdates(final, last)
		available := update != nil
		if finalAvailable {
			update, available = final, true
		} else if !closed && observation.Live() {
			current, err := self.harness.WorkState(self.agentId, self.runId)
			if err == nil && observation.Live() && 0 <= sidecar.CompareHarnessWorkUpdates(current, update) {
				update, available = current, true
			}
		}
		if available && 0 <= sidecar.CompareHarnessWorkUpdates(update, last) {
			last = update
			state := self.observedSnapshot(observation, update)
			if !lastState.ShowsSame(state) {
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
		if self.remote != nil {
			page, err := self.remote.earlierGoals(self.ctx, revision)
			if err != nil {
				return "", err
			}
			return self.json(page)
		}
		goals, err := self.harness.EarlierWorkGoals(self.agentId, self.runId, revision)
		if err != nil {
			return "", err
		}
		page := &sidecarHarnessWorkEarlier{Goals: goals}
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
		readItems := func() (*sidecar.HarnessWorkItemPage, error) {
			return self.harness.WorkItems(self.agentId, self.runId, query)
		}
		if self.remote != nil {
			readItems = func() (*sidecar.HarnessWorkItemPage, error) {
				return self.remote.items(self.ctx, query)
			}
		}
		page, err := readItems()
		if err != nil {
			return "", err
		}
		return self.json(page)
	})
}

func (self *SidecarHarnessWork) check() error {
	if self.harness == nil && self.remote == nil || self.ctx == nil {
		return errSidecarHarnessNoCore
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

// Uses live samples only while the admitted agent still owns the view.
func (self *SidecarHarnessWork) observedSnapshot(observation *sidecar.HarnessWorkObservation, update *sidecar.HarnessWorkUpdate) *sidecarHarnessWorkState {
	if observation.Live() {
		state := self.snapshot(update)
		if observation.Live() {
			return state
		}
	}
	return sidecar.NewHarnessWorkView(self.agentId, self.runId, update)
}

// Adds current local activity and an independently sampled no-goal projection.
func (self *SidecarHarnessWork) snapshot(update *sidecar.HarnessWorkUpdate) *sidecarHarnessWorkState {
	return self.harness.WorkView(self.agentId, self.runId, update)
}

func (self *SidecarHarnessWork) json(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if err := self.check(); err != nil {
		return "", err
	}
	return string(encoded), nil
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
	if self.sealed || sidecar.CompareHarnessWorkUpdates(update, self.update) <= 0 {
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
