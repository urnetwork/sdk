//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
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
	ctx     context.Context
	harness *sidecar.Harness
	agentId sidecar.Id
	runId   sidecar.Id
}

// SidecarHarnessWorkListener receives the initial state and later snapshots
// in order on a Go thread. Reported text is for the person's plain-text view.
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
		work := &SidecarHarnessWork{ctx: self.ctx(), harness: self.harness, agentId: agent, runId: run}
		if err := work.ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := work.harness.WorkState(agent, run); err != nil {
			return nil, err
		}
		if err := work.ctx.Err(); err != nil {
			return nil, err
		}
		return work, nil
	})
}

// The plan and numeric progress share the report's revision. Activity is a
// separate Harness measurement and can be absent after the agent closes.
type sidecarHarnessWorkState struct {
	Agent            sidecar.Id                 `json:"agent"`
	Run              sidecar.Id                 `json:"run"`
	Revision         uint64                     `json:"revision"`
	ProgressRevision uint64                     `json:"progress_revision"`
	Work             *sidecar.AgentWorkSnapshot `json:"work"`
	Progress         *sidecar.AgentWorkProgress `json:"progress,omitempty"`
	Activity         *sidecar.AgentWorkActivity `json:"activity,omitempty"`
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
// sample. Closing the subscription releases the Harness listener.
func (self *SidecarHarnessWork) Subscribe(listener SidecarHarnessWorkListener) (Sub, error) {
	return traceWithReturnError(func() (Sub, error) {
		if listener == nil {
			return nil, errSidecarHarnessRequest
		}
		if err := self.check(); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithCancel(self.ctx)
		updates := &sidecarHarnessWorkUpdates{wake: make(chan struct{}, 1)}
		initial, unsubscribe, err := self.harness.SubscribeWork(self.agentId, self.runId, func(event *sidecar.HarnessEvent) {
			if ctx.Err() == nil && event.Enclave == "" {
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
		if err := ctx.Err(); err != nil {
			stop()
			return nil, err
		}
		initialState, err := self.json(self.snapshot(initial))
		if err != nil {
			stop()
			return nil, err
		}
		go func() {
			defer stop()
			// Do not log a callback panic. The listener may include private report text in it.
			_ = trace(func() {
				if ctx.Err() != nil {
					return
				}
				listener.OnWorkState(initialState)
				last := sidecarHarnessWorkCursorOf(initial)
				for ctx.Err() == nil {
					select {
					case <-ctx.Done():
						return
					case <-updates.wake:
					}
					update := updates.take()
					cursor := sidecarHarnessWorkCursorOf(update)
					if cursor.compare(last) <= 0 {
						continue
					}
					state, err := self.json(self.snapshot(update))
					if err != nil || ctx.Err() != nil {
						return
					}
					last = cursor
					listener.OnWorkState(state)
				}
			})
		}()
		return newSub(stop), nil
	})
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
	return self.ctx.Err()
}

func (self *SidecarHarnessWork) snapshot(update *sidecar.HarnessWorkUpdate) *sidecarHarnessWorkState {
	state := &sidecarHarnessWorkState{Agent: self.agentId, Run: self.runId}
	if update != nil {
		state.Revision, state.ProgressRevision = update.Revision, update.ProgressRevision
		if update.Work != nil {
			work := *update.Work
			state.Progress, work.Progress = work.Progress, nil
			state.Work = &work
		}
	}
	if state.Work == nil {
		// A later report may have arrived since the no-goal snapshot. Only
		// use a measurement for the no-goal state described by this update.
		if progress, err := self.harness.WorkProgress(self.agentId, self.runId); err == nil && progress.Kind == sidecar.AgentWorkProgressNone {
			state.Progress = &progress
		}
	}
	if activity, err := self.harness.WorkActivity(self.agentId, self.runId); err == nil {
		state.Activity = &activity
	}
	return state
}

func (self *SidecarHarnessWork) json(value any) (string, error) {
	encoded, err := sidecarHarnessJson(value)
	if err != nil {
		return "", err
	}
	if err := self.ctx.Err(); err != nil {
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
}

func (self *sidecarHarnessWorkUpdates) offer(update *sidecar.HarnessWorkUpdate) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if sidecarHarnessWorkCursorOf(update).compare(sidecarHarnessWorkCursorOf(self.update)) <= 0 {
		return
	}
	self.update = update
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

func (self *sidecarHarnessWorkUpdates) take() *sidecar.HarnessWorkUpdate {
	self.lock.Lock()
	defer self.lock.Unlock()
	update := self.update
	self.update = nil
	return update
}
