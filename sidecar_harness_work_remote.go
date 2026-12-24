//go:build !ios_extension && !js && !sidecar_http

package sdk

// A desktop app's view of a run's work and its compaction, over `ur daemon`'s methods (the root's
// harness_daemon_work.go). The JSON is the local view's.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Work opens the view for a pair returned by Agents. Reopened live runs
// use their recovered state. The view never follows an agent to a different run.
func (self *SidecarHarness) Work(agentId, runId string) (*SidecarHarnessWork, error) {
	return traceWithReturnError(func() (*SidecarHarnessWork, error) {
		agent, run, err := sidecarHarnessWorkIds(agentId, runId)
		if err != nil {
			return nil, err
		}
		work := &SidecarHarnessWork{ctx: self.ctx(), harness: self.harness, clock: self.clock, agentId: agent, runId: run}
		if self.args != nil && self.args.harnessWorkCtx != nil {
			work.ctx = self.args.harnessWorkCtx
			work.ownerClosed = self.args.harnessWorkClosed
		}
		if self.harness == nil {
			work.remote = &sidecarHarnessWorkRemote{
				backend: self.remote(), network: self.network(), settings: self.settings, agentId: agent, runId: run,
			}
		}
		return work.opened()
	})
}

// The work of a run that the bot's harness has: SidecarHarness.Work of the one that
// the app opened, unavailable before it has.
func (self *Sidecar) harnessWork(agentId string, runId string) (*SidecarHarnessWork, error) {
	harness := self.botHarness()
	if harness == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return harness.Work(agentId, runId)
}

// The events of an agent of another harness, by the open thread that shows it, nil for
// none. It opens no harness.
func (self *Sidecar) harnessLinkLog(agentId string) *sidecar.HarnessLinkLog {
	harness := self.botHarness()
	if harness == nil {
		return nil
	}
	return harness.management().threadLogOf(agentId)
}

// One run's work in the daemon.
type sidecarHarnessWorkRemote struct {
	backend  sidecarBackend
	network  string
	settings *sidecar.HarnessSettings
	agentId  sidecar.Id
	runId    sidecar.Id
}

// How long a call that waits in the daemon may take, with the wait inside it.
func sidecarHarnessWaitTimeout(remote sidecarBackend, settings *sidecar.HarnessSettings) time.Duration {
	callTimeout := defaultSidecarRemoteSettings().CallTimeout
	if backend, ok := remote.(*sidecarRemoteBackend); ok {
		callTimeout = backend.settings.CallTimeout
	}
	return settings.DaemonViewWait + callTimeout
}

// The daemon's refusal of an agent or a run it does not have, as the local view's.
func sidecarHarnessWorkError(err error) error {
	return sidecarRemoteKnown(err, sidecar.ErrHarnessAgentUnknown)
}

func (self *sidecarHarnessWorkRemote) stateParams() *sidecar.HarnessWorkStateParams {
	return &sidecar.HarnessWorkStateParams{Network: self.network, Agent: self.agentId, Run: self.runId}
}

// The run as it is now.
func (self *sidecarHarnessWorkRemote) state(ctx context.Context) (*sidecar.HarnessWorkView, error) {
	reply := &sidecar.HarnessWorkStateReply{}
	err := sidecarRemoteCall(ctx, self.backend, sidecar.HarnessDaemonMethodWorkState, self.stateParams(), true, reply)
	if err != nil {
		return nil, sidecarHarnessWorkError(err)
	}
	if reply.State == nil || reply.State.Agent != self.agentId || reply.State.Run != self.runId {
		return nil, errSidecarHarnessRequest
	}
	return reply.State, nil
}

func (self *sidecarHarnessWorkRemote) items(ctx context.Context, query sidecar.HarnessWorkItemQuery) (*sidecar.HarnessWorkItemPage, error) {
	page := &sidecar.HarnessWorkItemPage{}
	params := &sidecar.HarnessWorkItemsParams{
		Network: self.network,
		Agent:   self.agentId,
		Run:     self.runId,
		Step:    query.Step,
		State:   query.State,
		Search:  query.Search,
		Cursor:  query.Cursor,
	}
	if err := sidecarRemoteCall(ctx, self.backend, sidecar.HarnessDaemonMethodWorkItems, params, true, page); err != nil {
		return nil, sidecarHarnessWorkError(err)
	}
	return page, nil
}

// harness.work.earlier's params, as the root's harness_daemon.go names them: that file is not in a phone's build.
type sidecarControlHarnessWorkEarlierParams struct {
	Network string     `json:"network,omitempty"`
	Agent   sidecar.Id `json:"agent"`
	Run     sidecar.Id `json:"run"`
	Before  uint64     `json:"before,omitempty"`
}

const sidecarControlMethodHarnessWorkEarlier = "harness.work.earlier"

func (self *sidecarHarnessWorkRemote) earlierGoals(ctx context.Context, before uint64) (*sidecarHarnessWorkEarlier, error) {
	page := &sidecarHarnessWorkEarlier{}
	params := &sidecarControlHarnessWorkEarlierParams{Network: self.network, Agent: self.agentId, Run: self.runId, Before: before}
	if err := sidecarRemoteCall(ctx, self.backend, sidecarControlMethodHarnessWorkEarlier, params, true, page); err != nil {
		return nil, sidecarHarnessWorkError(err)
	}
	return page, nil
}

// Follows the run on a session of its own: the state now, which the caller waits for, then each newer one, then that
// the agent closed. The daemon sets the pace.
func (self *sidecarHarnessWorkRemote) subscribe(work *SidecarHarnessWork, listener SidecarHarnessWorkListener) (Sub, error) {
	if listener == nil {
		return nil, errSidecarHarnessRequest
	}
	if err := work.check(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(work.ctx)
	session := newSidecarRemoteSession(self.backend)
	first, err := self.next(ctx, session, 0)
	if err == nil && first.State == nil {
		err = errSidecarHarnessRequest
	}
	if err != nil {
		session.close()
		cancel()
		return nil, err
	}
	go func() {
		// the native bridge releases its capture once no call can come
		if observer, ok := listener.(interface{ HarnessWorkListenerDetached() }); ok {
			defer func() { _ = trace(observer.HarnessWorkListenerDetached) }()
		}
		defer cancel()
		defer session.close()
		// a callback's panic can hold private report text
		_ = trace(func() {
			self.follow(ctx, work, listener, session, first)
		})
	}()
	return newSub(cancel), nil
}

// The state past after, which the daemon waits for. A new session starts over.
func (self *sidecarHarnessWorkRemote) next(ctx context.Context, session *sidecarRemoteSession, after uint64) (*sidecar.HarnessWorkStateReply, error) {
	callCtx, cancel := context.WithTimeout(ctx, sidecarHarnessWaitTimeout(self.backend, self.settings))
	defer cancel()
	params := self.stateParams()
	if !session.dials() {
		params.After = after
	}
	params.WaitMs = self.settings.DaemonViewWait.Milliseconds()
	reply := &sidecar.HarnessWorkStateReply{}
	if err := session.call(callCtx, sidecar.HarnessDaemonMethodWorkState, params, true, reply); err != nil {
		return nil, sidecarHarnessWorkError(err)
	}
	return reply, nil
}

func (self *sidecarHarnessWorkRemote) follow(ctx context.Context, work *SidecarHarnessWork, listener SidecarHarnessWorkListener,
	session *sidecarRemoteSession, reply *sidecar.HarnessWorkStateReply) {
	deliver := func(value any) bool {
		encoded, err := work.json(value)
		if err != nil || ctx.Err() != nil {
			return false
		}
		listener.OnWorkState(encoded)
		return true
	}
	var shown *sidecar.HarnessWorkView
	failureCount := 0
	for {
		// a new session starts with a state that may be the one already shown
		if reply.State != nil && !shown.ShowsSame(reply.State) {
			if !deliver(reply.State) {
				return
			}
			shown = reply.State
		}
		if reply.Closed {
			deliver(&sidecarHarnessWorkClosed{
				Agent: self.agentId, Run: self.runId, Closed: true, FinalStateAvailable: reply.FinalStateAvailable,
			})
			return
		}
		answer, err := self.next(ctx, session, reply.Version)
		if ctx.Err() != nil {
			return
		}
		switch {
		case err == nil:
			failureCount = 0
			reply = answer
		case errors.Is(err, sidecar.ErrHarnessAgentUnknown):
			// it closed while no session followed it, so its last report is not known to be final
			reply = &sidecar.HarnessWorkStateReply{Closed: true}
		default:
			failureCount += 1
			reply = &sidecar.HarnessWorkStateReply{Version: reply.Version}
			if !self.wait(ctx, failureCount) {
				return
			}
		}
	}
}

// Waits before another try, longer after each failure in a row. False once the view ended.
func (self *sidecarHarnessWorkRemote) wait(ctx context.Context, failureCount int) bool {
	settings := self.settings
	wait := settings.ManageLinkReconnectBase
	for i := 1; i < failureCount && wait < settings.ManageLinkReconnectMax; i += 1 {
		wait *= 2
	}
	select {
	case <-ctx.Done():
		return false
	case <-connect.NewPacedReconnect(min(wait, settings.ManageLinkReconnectMax)).After():
		return true
	}
}

// Compacts an agent in the daemon and waits for its end, which is a model's and can take longer than one call may.
func (self *SidecarHarness) compactRemote(agentId string, instructions string) error {
	remote := self.remote()
	session := newSidecarRemoteSession(remote)
	defer session.close()
	params := &sidecar.HarnessCompactParams{
		Network:      self.network(),
		Agent:        agentId,
		Instructions: instructions,
		WaitMs:       self.settings.DaemonViewWait.Milliseconds(),
	}
	timeout := sidecarHarnessWaitTimeout(remote, self.settings)
	for {
		reply := &sidecar.HarnessCompactReply{}
		err := func() error {
			ctx, cancel := context.WithTimeout(self.ctx(), timeout)
			defer cancel()
			return sidecarHarnessWorkError(session.call(ctx, sidecar.HarnessDaemonMethodCompact, params, true, reply))
		}()
		if errors.Is(err, sidecar.ErrHarnessAgentUnknown) {
			return errSidecarHarnessAgent
		}
		if err != nil {
			return err
		}
		if reply.Done {
			return nil
		}
		params.Compaction = &reply.Compaction
		params.Instructions = ""
	}
}
