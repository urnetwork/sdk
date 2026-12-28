//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An app over the daemon follows the children its agent launches, as one in process does: each child is listed and its
// own events reach the listener, until it closes. The agent the person opened stays listed, on the model its run moved to.
func TestSidecarHarnessFollowsRemoteChildren(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	lead, child, gone, away := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	spawned := func(childId sidecar.Id, name, where string) *sidecar.HarnessAgentLink {
		return &sidecar.HarnessAgentLink{ChildId: childId, Name: name, Model: "fixture-model", Where: where, RunId: sidecar.NewId()}
	}
	kept, dropped := spawned(child, "kept", sidecar.HarnessLaunchWhereLocal), spawned(gone, "dropped", sidecar.HarnessLaunchWhereLocal)
	stamped := func(agentId sidecar.Id, seq uint64, event *sidecar.HarnessEvent) json.RawMessage {
		event.Agent, event.Seq = agentId.String(), seq
		encoded, err := event.Json()
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	leadEvents := []json.RawMessage{
		stamped(lead, 1, sidecar.NewHarnessAgentSpawnedEvent(spawned(away, "away", "enclave:studio"))),
		stamped(lead, 2, sidecar.NewHarnessAgentSpawnedEvent(dropped)),
		stamped(lead, 3, sidecar.NewHarnessAgentExitedEvent(dropped, sidecar.HarnessStopEnded)),
		stamped(lead, 4, sidecar.NewHarnessAgentSpawnedEvent(kept)),
	}
	usage := sidecar.NewHarnessUsageEvent(&sidecar.HarnessUsage{Model: "fixture-model"})
	usage.SetField("providerMove", "the second answered: the first was busy")
	childEvents := []json.RawMessage{stamped(child, 1, usage)}
	closeChild := make(chan struct{})
	// what the daemon lists: the agents open on this computer, so neither the one on an enclave nor the one that closed
	open := func() []*sidecar.HarnessAgentState {
		agents := []*sidecar.HarnessAgentState{{Agent: lead.String(), Name: "lead", Model: "fixture-backup"}}
		select {
		case <-closeChild:
		default:
			agents = append(agents, &sidecar.HarnessAgentState{Agent: child.String(), Name: "kept", Model: "fixture-model"})
		}
		return agents
	}
	// a daemon that is too old to list its agents leaves the view the ones it knows of
	var old atomic.Bool
	polled := make(chan string, 64)
	backend := newSidecarRemoteBackend(ctx, func(context.Context) (sidecarControlChannel, error) {
		return &tool1ControlProbe{invoke: func(callCtx context.Context, method string, params any, confirmed bool, result any) error {
			switch method {
			case sidecarControlMethodHarnessAgent:
				*result.(*sidecarControlHarnessAgentReply) = sidecarControlHarnessAgentReply{Agent: lead.String(), Name: "lead", Model: "fixture-model"}
				return nil
			case sidecar.HarnessDaemonMethodAgents:
				if old.Load() {
					return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no such method"}
				}
				*result.(*sidecar.HarnessAgentsReply) = sidecar.HarnessAgentsReply{Agents: open()}
				return nil
			case sidecarControlMethodHarnessEvents:
			default:
				return errors.New("unexpected fixture control method")
			}
			args, reply := params.(*sidecarControlHarnessEventsParams), result.(*sidecarControlHarnessEventsReply)
			polled <- args.Agent
			switch {
			case args.Agent == lead.String() && args.After == 0:
				*reply = sidecarControlHarnessEventsReply{Events: leadEvents, Next: 4, Model: "fixture-backup"}
			case args.Agent == child.String() && args.After == 0:
				*reply = sidecarControlHarnessEventsReply{Events: childEvents, Next: 1}
			case args.Agent == child.String():
				select {
				case <-closeChild:
					*reply = sidecarControlHarnessEventsReply{Next: args.After, Closed: true}
				case <-callCtx.Done():
					return callCtx.Err()
				}
			case args.Agent == gone.String():
				return &sidecarControlError{Message: "no such agent"}
			default:
				<-callCtx.Done()
				return callCtx.Err()
			}
			return nil
		}}, nil
	}, defaultSidecarRemoteSettings(), nil, nil)
	defer backend.close()
	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: ctx, remote: backend}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := view.NewAgent(`{"name":"lead"}`); err != nil {
		t.Fatal(err)
	}
	listener := newSidecarHarnessTestListener()
	subscription := view.AddListener(listener)
	defer subscription.Close()

	events, raws := listener.until(t, sidecar.HarnessEventUsage)
	last := &sidecar.HarnessEvent{}
	move := ""
	if err := json.Unmarshal([]byte(raws[len(raws)-1]), last); err != nil || events[len(events)-1].Agent != child.String() ||
		!last.Decode("providerMove", &move) || move == "" {
		t.Fatalf("the listener heard %s of the child: %v", raws[len(raws)-1], err)
	}
	followed := func() map[string]string {
		names := map[string]string{}
		for _, state := range view.agentStates() {
			names[state.Agent] = state.Name + " on " + state.Model
		}
		return names
	}
	old.Store(true)
	if names := followed(); names[child.String()] != "kept on fixture-model" || names[lead.String()] != "lead on fixture-backup" || names[away.String()] != "" {
		t.Fatalf("the view follows %v", names)
	}
	old.Store(false)
	encoded, err := view.Agents()
	states := []sidecarHarnessAgentState{}
	if err != nil || json.Unmarshal([]byte(encoded), &states) != nil || len(states) != 2 || states[0].Agent != lead.String() || states[1].Agent != child.String() {
		t.Fatalf("the agents are %s: %v", encoded, err)
	}
	old.Store(true)
	close(closeChild)
	// the poll forgets a child as it ends, also one that the daemon listed since, which nothing outside it hears
	for names := followed(); len(names) != 1 || names[lead.String()] == ""; names = followed() {
		select {
		case <-ctx.Done():
			t.Fatalf("the view still follows %v once its children closed", names)
		case <-time.After(time.Millisecond):
		}
	}
	for range len(polled) {
		if agentId := <-polled; agentId == away.String() {
			t.Fatal("the view asked this daemon for a child that runs on an enclave")
		}
	}
}
