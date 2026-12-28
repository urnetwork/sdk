//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

package sdk

// A person ends an agent of this device from an app: one that runs the core itself, opened as an app opens it, and one over a
// daemon, by the daemon's own method on its socket. The journeys in cgo/alone walk the same on each app's page.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarAgentsEndInBothWays(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	core := owner.local.Core()
	// a daemon that can't tell whether a harness runs the caller takes it for one, and ur daemon reads it from its process
	fromHarness := atomic.Bool{}
	methods := sidecar.DaemonAgentsMethods(&sidecar.DaemonAgentsBackends{
		UnderHarness: func(context.Context, *sidecar.DaemonCall) bool { return fromHarness.Load() },
	})
	index := slices.IndexFunc(methods, func(method *sidecar.DaemonMethod) bool { return method.Name == sidecarControlMethodAgentsEnd })
	if index < 0 {
		t.Fatal("the daemon has no method that ends an agent")
	}
	remote := newTestEnrolledDaemon(t, owner.local, methods[index])

	end := func(app *Sidecar, name string) *sidecarAgentsEndReply {
		t.Helper()
		answerJson, err := app.Agents().End(name)
		if err != nil {
			t.Fatalf("the end of %s: %v", name, err)
		}
		fields := map[string]any{}
		reply := &sidecarAgentsEndReply{}
		if err := errors.Join(json.Unmarshal([]byte(answerJson), &fields), json.Unmarshal([]byte(answerJson), reply)); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"name", "stopped", "retired", "error_id"} {
			if _, ok := fields[field]; !ok {
				t.Errorf("the answer has no %s: %s", field, answerJson)
			}
		}
		return reply
	}
	for way, app := range map[string]*Sidecar{"the app's own core": owner.local, "the daemon": remote} {
		name := "fix-own"
		if app == remote {
			name = "fix-daemon"
		}
		agentId, err := core.ResolveAgentId(name)
		if err != nil {
			t.Fatal(err)
		}
		stands := func(expected bool) {
			t.Helper()
			if ended, err := core.AgentRevoked(agentId); err != nil || ended == expected {
				t.Fatalf("%s: %s has a key: %t, %v", way, name, !ended, err)
			}
		}
		for _, other := range []string{"nobody", sidecar.AgentNameMe} {
			if reply := end(app, other); reply.ErrorId != SidecarAgentEndNotHere || string(reply.Name) != other || reply.Stopped != 0 || reply.Retired {
				t.Errorf("%s: the end of %s, which isn't here: %+v, %q", way, other, reply.AgentEnd, reply.ErrorId)
			}
		}
		stands(true)
		if app == remote {
			// without the person's yes, as another program would ask it
			var answer json.RawMessage
			err := remote.remote.call(ctx, sidecarControlMethodAgentsEnd, &sidecarControlAgentsEndParams{Name: name}, false, &answer)
			var refusal *sidecarControlError
			if !errors.As(err, &refusal) || errors.Is(sidecarRemoteKnown(err, sidecar.ErrAgentNotHere), sidecar.ErrAgentNotHere) {
				t.Fatalf("an end that no person confirmed: %v", err)
			}
			stands(true)
			// an app that an agent started says yes in nobody's name
			fromHarness.Store(true)
			if answerJson, err := app.Agents().End(name); err == nil {
				t.Fatalf("an end from under a harness: %s", answerJson)
			}
			fromHarness.Store(false)
			stands(true)
		}
		if reply := end(app, name); reply.ErrorId != SidecarAgentEndNone || string(reply.Name) != name {
			t.Errorf("%s: the end of %s: %+v, %q", way, name, reply.AgentEnd, reply.ErrorId)
		}
		stands(false)
		if reply := end(app, name); reply.ErrorId != SidecarAgentEndNotHere {
			t.Errorf("%s: %s ended twice: %+v", way, name, reply.AgentEnd)
		}
	}
	if _, err := newSidecarAgents(&sidecarComputeArgs{}).End("fix"); !errors.Is(err, errSidecarAgentsNoCore) {
		t.Errorf("a Sidecar with no core: %v", err)
	}
}
