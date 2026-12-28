//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// This paired backend allows the confirmed daemon method only. No
// generic prompt, management, launch or approval could pass unnoticed.
type testJoinedHarness struct {
	sidecarBackend
	stateLock  sync.Mutex
	member     sidecar.Id
	agent      sidecar.HarnessManageAgent
	handle     string
	operations []string
	unverified bool
	stale      bool
	wrong      bool
}

// The selected synthetic paired network.
func (self *testJoinedHarness) network() string { return "example" }

// Return the confirmed handle only on an exact match, and model a peer
// without support and a peer which subsequently loses the session.
func (self *testJoinedHarness) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	p, ok := params.(*sidecar.HarnessRemoteParams)
	refuse := func() error { self.wrong = true; return sidecar.ErrHarnessRpcRefused }
	if !ok || method != sidecar.HarnessDaemonMethodRemote || !confirmed || p.Network != "example" || p.Harness != "device:e9fdc6f6-4d5a-49b4-b24c-3aa26b879a2c" || p.View != "" && p.View != self.handle {
		return refuse()
	}
	if (p.View == "") != (p.ExpectedMemberId != nil) || p.ExpectedMemberId != nil && *p.ExpectedMemberId != self.member {
		return refuse()
	}
	reply := result.(*sidecar.HarnessRemoteReply)
	reply.Joined = !self.unverified
	if p.Operation != "events" {
		self.operations = append(self.operations, p.Operation)
	}
	switch p.Operation {
	case sidecar.HarnessRemotePermit:
		if len(p.Body) != 0 {
			return refuse()
		}
		reply.Joined = false
	case "join":
		expected, _ := json.Marshal(map[string]string{"session": self.agent.Run.String()})
		if string(expected) != string(p.Body) {
			return refuse()
		}
		reply.Agent, reply.View, reply.Agents = self.agent.Id.String(), self.handle, []sidecar.HarnessManageAgent{self.agent}
	case "command":
		var command sidecar.HarnessRemoteCommand
		if p.View == "" || json.Unmarshal(p.Body, &command) != nil || command.Agent != self.agent.Id.String() || command.Mode != sidecar.HarnessRpcPrompt || command.Text == "" {
			return refuse()
		}
		if self.stale {
			return sidecar.ErrHarnessRpcRefused
		}
	case "watch", "events", "unmanage":
		if p.View == "" {
			return refuse()
		}
	default:
		return refuse()
	}
	return nil
}

// The same typed prompt surface cannot steer, launch or stop a joined
// agent. A lost handle stays unusable even for ordinary prompts.
func TestSidecarHarnessJoinConfirmed(t *testing.T) {
	backend := &testJoinedHarness{member: sidecar.NewId(), agent: sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}, handle: sidecar.NewId().String(), unverified: true}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	const name = "device:e9fdc6f6-4d5a-49b4-b24c-3aa26b879a2c"
	run, agent := backend.agent.Run.String(), backend.agent.Id.String()
	join := func(name string, run string) (string, error) {
		return view.joinFor(t.Context(), &sidecarHarnessMember{id: backend.member}, name, run)
	}
	for _, alias := range []string{"device:desktop", "enclave:shell", name[7:], "device:00000000-0000-0000-0000-000000000000"} {
		if _, err := join(alias, run); err == nil {
			t.Fatal("admitted unbound holder selector")
		}
	}
	if _, err := join(name, ""); err == nil {
		t.Fatal("empty session")
	}
	if _, err := join(name, run); err == nil {
		t.Fatal("old peer")
	}
	backend.unverified = false
	for range 2 {
		id, err := join(name, run)
		if err != nil || id != agent {
			t.Fatal("join", err)
		}
	}
	if view.Manage(name) == nil {
		t.Fatal("replaced join with management")
	}
	if _, err := join(name, sidecar.NewId().String()); err == nil {
		t.Fatal("replaced held run on same view")
	}
	if _, err := view.Attach(name, run); err == nil {
		t.Fatal("promoted join to a full attachment")
	}
	if view.Steer(agent, "steer") == nil || view.FollowUp(agent, "follow") == nil || view.Prompt(agent, "") == nil || view.Close(agent) == nil || view.SetModel(agent, "other") == nil {
		t.Fatal("joined view obtained ordinary controls")
	}
	view.Abort(agent)
	if _, err := view.Launch(name, `{"name":"review","model":"local-example","instructions":"review"}`); err == nil {
		t.Fatal("launch")
	}
	if view.Watch(name, `{"agents":["other"]}`) == nil || view.Watch(name, `{"from":{"other":1}}`) == nil || view.Watch(name, `{"level":"status"}`) == nil {
		t.Fatal("another agent or level")
	}
	if err := view.Prompt(agent, "review"); err != nil {
		t.Fatal("prompt", err)
	}
	backend.stale = true
	if view.Prompt(agent, "late") == nil {
		t.Fatal("stale command retried")
	}
	backend.stale = false
	if err := view.Watch(name, "{}"); err != nil {
		t.Fatal("watch", err)
	}
	view.Unmanage(name)
	if view.Prompt(agent, "after release") == nil {
		t.Fatal("fallback to another agent")
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if backend.wrong || !slices.Equal(backend.operations, []string{"permit", "join", "permit", "join", "permit", "join", "permit", "command", "command", "watch", "unmanage"}) {
		t.Fatalf("incorrect operations %v", backend.operations)
	}
}

// The local UI without an installed verified transport cannot substitute
// an ordinary agent or a session-id-shaped local record for the holder.
func TestSidecarHarnessJoinLocalWithoutHolder(t *testing.T) {
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), local: &sidecar.Sidecar{}}, nil, &sidecarHarnessHost{}, nil)
	run := sidecar.NewId().String()
	if _, err := view.Join("device:"+sidecar.NewId().String(), run); err == nil {
		t.Fatal("unverified local substitute")
	}
}
