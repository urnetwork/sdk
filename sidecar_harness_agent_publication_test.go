//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

type tool1HarnessPublicationGate struct {
	wireDone chan struct{}
	release  chan struct{}
}

func newTool1HarnessPublicationGate() *tool1HarnessPublicationGate {
	return &tool1HarnessPublicationGate{wireDone: make(chan struct{}), release: make(chan struct{})}
}

func (self *tool1HarnessPublicationGate) wait(ctx context.Context) error {
	close(self.wireDone)
	select {
	case <-self.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// The real SDK backend has finished the call and released its ordinary wire lock
// before this gate lets the app's successful reply reach the view.
type tool1HarnessPublicationBackend struct {
	*sidecarRemoteBackend
	model               *tool1HarnessPublicationGate
	named               *tool1HarnessPublicationGate
	fresh               *tool1HarnessPublicationGate
	closingContinue     *tool1HarnessPublicationGate
	closingContinueFrom sidecar.Id
}

func (self *tool1HarnessPublicationBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if err := self.sidecarRemoteBackend.call(ctx, method, params, confirmed, result); err != nil {
		return err
	}
	return self.publish(ctx, method, params)
}

// An act with a session of its own passes the same gates.
func (self *tool1HarnessPublicationBackend) dialOwn(ctx context.Context) (sidecarControlChannel, error) {
	channel, err := self.sidecarRemoteBackend.dialOwn(ctx)
	if err != nil {
		return nil, err
	}
	return &tool1HarnessPublicationChannel{sidecarControlChannel: channel, backend: self}, nil
}

type tool1HarnessPublicationChannel struct {
	sidecarControlChannel
	backend *tool1HarnessPublicationBackend
}

func (self *tool1HarnessPublicationChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if err := self.sidecarControlChannel.call(ctx, method, params, confirmed, result); err != nil {
		return err
	}
	return self.backend.publish(ctx, method, params)
}

// Holds a reply that came back at its gate, where it has one.
func (self *tool1HarnessPublicationBackend) publish(ctx context.Context, method string, params any) error {
	switch method {
	case sidecarControlMethodHarnessAgent:
		args := params.(*sidecarControlHarnessAgentParams)
		if args.Agent != "" && args.Model != "" {
			return self.model.wait(ctx)
		}
		if args.Name == "fixture-existing" && args.Model != "" {
			return self.named.wait(ctx)
		}
	case sidecarControlMethodHarnessContinue:
		if params.(*sidecarControlHarnessContinueParams).RunId == self.closingContinueFrom {
			return self.closingContinue.wait(ctx)
		}
		return self.fresh.wait(ctx)
	}
	return nil
}

// A successful same-ID reply cannot resurrect a view agent closed during its publication gap.
// A different agent actually created by a concurrent Continue is not affected by that close.
func TestSidecarHarnessLateRepliesDoNotResurrectClosedAgent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	oldAgent, oldRun := sidecar.NewId(), sidecar.NewId()
	freshAgent, freshRun := sidecar.NewId(), sidecar.NewId()
	closingAgent, closingRun, closingFrom := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	pollFresh := make(chan struct{}, 1)
	pollFreshClosed := make(chan struct{})
	var oldClosed atomic.Bool
	// the daemon lists the continued agent
	var freshOpen atomic.Bool
	var stalePolls atomic.Int64
	backend := &tool1HarnessPublicationBackend{
		model:               newTool1HarnessPublicationGate(),
		named:               newTool1HarnessPublicationGate(),
		fresh:               newTool1HarnessPublicationGate(),
		closingContinue:     newTool1HarnessPublicationGate(),
		closingContinueFrom: closingFrom,
	}
	backend.sidecarRemoteBackend = newSidecarRemoteBackend(ctx, func(context.Context) (sidecarControlChannel, error) {
		var watchingFresh atomic.Bool
		return &tool1ControlProbe{
			stop: func() {
				if watchingFresh.Load() {
					close(pollFreshClosed)
				}
			},
			invoke: func(callCtx context.Context, method string, params any, confirmed bool, result any) error {
				if !confirmed {
					return errors.New("fixture control requires the confirmed app act")
				}
				switch method {
				case sidecar.HarnessDaemonMethodAgents:
					reply := sidecar.HarnessAgentsReply{Agents: []*sidecar.HarnessAgentState{}}
					if !oldClosed.Load() {
						reply.Agents = append(reply.Agents, &sidecar.HarnessAgentState{Agent: oldAgent.String(), Run: oldRun.String()})
					}
					if freshOpen.Load() {
						reply.Agents = append(reply.Agents, &sidecar.HarnessAgentState{Agent: freshAgent.String(), Run: freshRun.String()})
					}
					*result.(*sidecar.HarnessAgentsReply) = reply
					return nil
				case sidecarControlMethodHarnessAgent:
					if oldClosed.Load() {
						return errors.New("the original fixture agent is closed")
					}
					*result.(*sidecarControlHarnessAgentReply) = sidecarControlHarnessAgentReply{
						Agent: oldAgent.String(), Run: oldRun.String(), Name: "fixture-existing",
					}
					return nil
				case sidecarControlMethodHarnessContinue:
					if params.(*sidecarControlHarnessContinueParams).RunId == closingFrom {
						*result.(*sidecar.SessionContinued) = sidecar.SessionContinued{
							AgentId: closingAgent, NewRunId: closingRun, Name: "fixture-close-before-publication",
						}
						return nil
					}
					*result.(*sidecar.SessionContinued) = sidecar.SessionContinued{
						AgentId: freshAgent, NewRunId: freshRun, Name: "fixture-fresh",
					}
					return nil
				case sidecarControlMethodHarnessClose:
					args := params.(*sidecarControlHarnessCloseParams)
					agent, err := sidecar.ParseId(args.Agent)
					if err != nil || (agent != oldAgent && agent != freshAgent && agent != closingAgent) {
						return errors.New("unexpected agent closed")
					}
					if agent == oldAgent {
						oldClosed.Store(true)
					}
					if agent == freshAgent {
						freshOpen.Store(false)
					}
					return nil
				case sidecarControlMethodHarnessEvents:
					args := params.(*sidecarControlHarnessEventsParams)
					switch args.Agent {
					case oldAgent.String(), closingAgent.String():
						stalePolls.Add(1)
						*result.(*sidecarControlHarnessEventsReply) = sidecarControlHarnessEventsReply{Closed: true}
						return nil
					case freshAgent.String():
						watchingFresh.Store(true)
						pollFresh <- struct{}{}
						<-callCtx.Done()
						return callCtx.Err()
					default:
						return errors.New("unexpected view agent polled")
					}
				default:
					return errors.New("unexpected fixture control method")
				}
			},
		}, nil
	}, defaultSidecarRemoteSettings(), nil, nil)
	defer backend.close()

	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: ctx, remote: backend}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	initial, err := view.NewAgent(`{"name":"fixture-existing"}`)
	if err != nil || initial != oldAgent.String() {
		t.Fatalf("could not open the fixture agent (%v)", err)
	}

	type result struct {
		id  string
		err error
	}
	model := make(chan error, 1)
	named := make(chan result, 1)
	fresh := make(chan result, 1)
	closedContinue := make(chan result, 1)
	go func() { model <- view.SetModel(oldAgent.String(), "fixture-model") }()
	tool1AwaitProbe(t, ctx, backend.model.wireDone, "successful model reply outside the wire lock")
	go func() {
		id, err := view.NewAgent(`{"name":"fixture-existing","model":"fixture-model"}`)
		named <- result{id, err}
	}()
	tool1AwaitProbe(t, ctx, backend.named.wireDone, "successful named-agent reply outside the wire lock")
	go func() {
		id, err := view.Continue(`{"run":"` + oldRun.String() + `"}`)
		fresh <- result{id, err}
	}()
	tool1AwaitProbe(t, ctx, backend.fresh.wireDone, "fresh continuation reply outside the wire lock")
	go func() {
		id, err := view.Continue(`{"run":"` + closingFrom.String() + `"}`)
		closedContinue <- result{id, err}
	}()
	tool1AwaitProbe(t, ctx, backend.closingContinue.wireDone, "soon-closed continuation reply outside the wire lock")
	if err := view.Close(oldAgent.String()); err != nil || !oldClosed.Load() {
		t.Fatalf("the confirmed close did not complete while prior replies were held (%v)", err)
	}
	if err := view.Close(strings.ReplaceAll(closingAgent.String(), "-", "")); err != nil {
		t.Fatal(err)
	}
	if agents, err := view.Agents(); err != nil || agents != "[]" {
		t.Fatal("the view kept the closed agent before publication was released")
	}
	listener := view.AddListener(make(tool1HarnessProbeListener, 4))
	defer listener.Close()

	close(backend.model.release)
	close(backend.named.release)
	close(backend.fresh.release)
	close(backend.closingContinue.release)
	modelErr := tool1AwaitProbe(t, ctx, model, "stale model publication")
	namedReply := tool1AwaitProbe(t, ctx, named, "stale named-agent publication")
	freshReply := tool1AwaitProbe(t, ctx, fresh, "fresh continuation publication")
	closedReply := tool1AwaitProbe(t, ctx, closedContinue, "same-identity closed continuation publication")
	if !errors.Is(modelErr, errSidecarHarnessAgent) || !errors.Is(namedReply.err, errSidecarHarnessAgent) || namedReply.id != "" {
		t.Fatal("a held successful reply did not get refused after the agent was closed")
	}
	if freshReply.err != nil || freshReply.id != freshRun.String() {
		t.Fatal("closing one agent suppressed a different newly continued run")
	}
	if !errors.Is(closedReply.err, errSidecarHarnessAgent) || closedReply.id != "" {
		t.Fatal("a continuation published an agent already closed by its other valid ID spelling")
	}
	tool1AwaitProbe(t, ctx, pollFresh, "legitimate new agent poll")
	freshOpen.Store(true)
	agentsJson, err := view.Agents()
	var agents []*sidecarHarnessAgentState
	if err != nil || json.Unmarshal([]byte(agentsJson), &agents) != nil || len(agents) != 1 ||
		agents[0].Agent != freshAgent.String() || stalePolls.Load() != 0 {
		t.Fatal("the closed agent was published or polled after its close")
	}
	if err := view.Close(strings.ReplaceAll(freshAgent.String(), "-", "")); err != nil {
		t.Fatal(err)
	}
	if agents, err := view.Agents(); err != nil || agents != "[]" {
		t.Fatal("closing by the daemon's other valid ID spelling kept the canonical agent")
	}
	select {
	case <-pollFreshClosed:
	default:
		t.Fatal("closing the view agent returned before its own poll session was closed")
	}
}
