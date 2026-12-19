//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A paired test channel carrying a single opaque view and an exact
// remote session. Any ordinary daemon agent fallback is a test failure.
type testManagedHarness struct {
	sidecarBackend
	lock      sync.Mutex
	row       sidecar.HarnessManageAgent
	handle    string
	launched  string
	commands  []string
	mutations int
	wrong     bool
	refuse    bool
}

// Bound by the paired daemon, not by launch input.
func (self *testManagedHarness) network() string { return "example" }

// Match the ordinary UI adapter's closed operations.
func (self *testManagedHarness) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	p, ok := params.(*sidecar.HarnessRemoteParams)
	if !ok || method != sidecar.HarnessDaemonMethodRemote || !confirmed || p.Network != "example" || p.Harness != "enclave:studio" || p.View != "" && p.View != self.handle {
		self.wrong = true
		return sidecar.ErrHarnessRpcRefused
	}
	response := result.(*sidecar.HarnessRemoteReply)
	switch p.Operation {
	case "manage", "attach":
		if self.refuse {
			return sidecar.ErrHarnessRpcRefused
		}
		if p.Operation == "attach" {
			var requested struct {
				Session string `json:"session"`
			}
			if json.Unmarshal(p.Body, &requested) != nil || requested.Session != self.row.Run.String() {
				return sidecar.ErrHarnessRpcRefused
			}
			response.Agent = self.row.Id.String()
		}
		response.View = self.handle
		response.Agents = []sidecar.HarnessManageAgent{self.row}
	case "launch":
		var spec sidecar.HarnessRemoteLaunch
		if p.View == "" || json.Unmarshal(p.Body, &spec) != nil || spec.Budget == nil || spec.Budget.RunNanoUsd != 125000000 {
			return sidecar.ErrHarnessRpcRefused
		}
		self.mutations++
		response.Agent = self.launched
	case "command":
		var command sidecar.HarnessRemoteCommand
		if p.View == "" || json.Unmarshal(p.Body, &command) != nil || command.Agent != self.row.Id.String() && command.Agent != self.launched {
			return sidecar.ErrHarnessRpcRefused
		}
		self.commands = append(self.commands, command.Mode)
		if self.refuse {
			return sidecar.ErrHarnessRpcRefused
		}
	case "unmanage", "watch", "events":
		if p.View == "" {
			self.wrong = true
			return sidecar.ErrHarnessRpcRefused
		}
	default:
		self.wrong = true
		return sidecar.ErrHarnessRpcRefused
	}
	return nil
}

// A person can open a real typed management adapter, launch and direct
// existing agents. The adapter never upgrades a failed command or
// recycles an expired id into a new local agent route.
func TestSidecarHarnessManagementLease(t *testing.T) {
	backend := &testManagedHarness{row: sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}, handle: sidecar.NewId().String(), launched: sidecar.NewId().String()}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	const target = "enclave:studio"
	agent := backend.row.Id.String()
	if err := view.Manage(target); err != nil {
		t.Fatal(err)
	}
	if _, err := view.Attach(target, sidecar.NewId().String()); err == nil {
		t.Fatal("attached to unrelated session")
	}
	if err := view.Prompt(agent, "review"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"name":"x","model":"m","instructions":"x","parent":"other"}`, `{"name":"x","model":"m","instructions":"x","budget":{"run":-1}}`, `{"name":"x","model":"m","instructions":"x","budget":{"day":1e-20}}`, `{"name":"x","model":"m","instructions":"x","budget":{"run":1e40}}`} {
		if _, err := view.Launch(target, bad); !errors.Is(err, errSidecarHarnessRequest) {
			t.Fatalf("launch: %v", err)
		}
	}
	const spec = `{"name":"review","model":"local-example","instructions":"review","budget":{"run":0.125}}`
	launched, err := view.Launch(target, spec)
	if err != nil || launched != backend.launched {
		t.Fatal(err)
	}
	if err := view.Steer(launched, "more"); err != nil {
		t.Fatal(err)
	}
	if err := view.FollowUp(agent, "again"); err != nil {
		t.Fatal(err)
	}
	view.Abort(agent)
	backend.refuse = true
	if view.Manage(target) == nil || view.Prompt(agent, "once") == nil {
		t.Fatal("stale link")
	}
	backend.refuse = false
	if id, err := view.Attach(target, backend.row.Run.String()); err != nil || id != agent {
		t.Fatalf("%v %v", id, err)
	}
	if _, err := view.Launch(target, spec); !errors.Is(err, errSidecarHarnessAgent) {
		t.Fatal("launched from session")
	}
	if err := view.Watch(target, `{"agents":[]}`); !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatal("empty selection")
	}
	if err := view.Watch(target, `{"level":"status"}`); err != nil {
		t.Fatal(err)
	}
	view.Unmanage(target)
	if view.Prompt(agent, "late") == nil || view.Close(agent) == nil || view.SetModel(agent, "other") == nil || view.Steer(launched, "stale") == nil {
		t.Fatal("managed id reused")
	}
	backend.lock.Lock()
	defer backend.lock.Unlock()
	if backend.wrong || backend.mutations != 1 || !slices.Equal(backend.commands, []string{"prompt", "steer", "follow_up", "abort", "prompt"}) {
		t.Fatalf("commands=%v launched=%d fallback=%v", backend.commands, backend.mutations, backend.wrong)
	}
}

// A device-key opt-in has neither an agent target nor a view id.
type testManagedHarnessKey struct {
	sidecarBackend
	t     *testing.T
	calls int
	allow bool
}

// The selected hosted network is fixed before the action.
func (self *testManagedHarnessKey) network() string { return "example" }

// Preserve the exact reference, selected network and decision.
func (self *testManagedHarnessKey) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	p := params.(*sidecar.HarnessRemoteParams)
	if method != sidecar.HarnessDaemonMethodRemote || !confirmed || p.Network != "example" || p.Harness != "" || p.View != "" {
		self.t.Fatal("device action left the person's control")
	}
	self.calls++
	if self.calls == 1 && p.Operation == "register_key_preview" && len(p.Body) == 0 {
		result.(*sidecar.HarnessRemoteReply).Key = &sidecar.HarnessRemoteKeyPreview{Reference: "one-use", Network: "verified-network", Device: "this-device", Purpose: "ssh", Fingerprint: "SHA256:example"}
		return nil
	}
	var confirmation sidecar.HarnessRemoteKeyConfirmation
	if self.calls != 2 || p.Operation != "register_key" || json.Unmarshal(p.Body, &confirmation) != nil || confirmation.Reference != "one-use" || confirmation.Confirmed != self.allow {
		self.t.Fatal("changed or replayed confirmation")
	}
	if !self.allow {
		return sidecar.ErrHarnessRpcRefused
	}
	return nil
}

// Both decisions consume a reference. Neither path retries a failed
// request or changes the opaque identity returned by the daemon.
func TestSidecarHarnessDeviceKey(t *testing.T) {
	for _, allow := range []bool{true, false} {
		backend := &testManagedHarnessKey{t: t, allow: allow}
		view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
		raw, err := view.PreviewRemoteKey()
		var key sidecar.HarnessRemoteKeyPreview
		if err != nil || json.Unmarshal([]byte(raw), &key) != nil || key.Device != "this-device" || key.Network != "verified-network" || key.Purpose != "ssh" || key.Fingerprint != "SHA256:example" || key.Reference != "one-use" {
			t.Fatalf("preview: %q %v", raw, err)
		}
		if err := view.RegisterRemoteKey(key.Reference, allow); (err == nil) != allow || backend.calls != 2 {
			t.Fatalf("decision: %v", err)
		}
	}
}
