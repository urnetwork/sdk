//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// TestAutoApprovalsNativeBackend verifies the wrapper reaches the local core and declines bare calls.
func TestAutoApprovalsNativeBackend(t *testing.T) {
	approvals := (&Sidecar{}).AutoApprovals()
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("unavailable settings: %q, %v", data, err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("unavailable mode write: %v", err)
	}
	if data, err := approvals.History(); data != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("unavailable history: %q, %v", data, err)
	}

	owner := newTestSidecarWorld(t).open(t)
	approvals = owner.AutoApprovals()
	if err := approvals.SetSettings(`{"mode":"ask","mode":"auto"}`); !errors.Is(err, sidecar.ErrHarnessConfigEdit) {
		t.Fatalf("a local write with two modes: %v", err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, sidecar.ErrHarnessConfigUnavailable) {
		t.Fatalf("a local write before enrollment: %v", err)
	}
	if data, err := approvals.History(); data != "" || err == nil {
		t.Fatalf("a local history before enrollment: %q, %v", data, err)
	}
	owner.Close()
	if data, err := approvals.History(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a retained wrapper history after close: %q, %v", data, err)
	}
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a retained wrapper read after close: %q, %v", data, err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a retained wrapper write after close: %v", err)
	}
}

// TestAutoApprovalsRemoteBackend verifies remote mode reads through approvals.settings unconfirmed and writes through
// approvals.mode as the person's confirmed act, on the paired network, refusing a malformed switch before any call.
func TestAutoApprovalsRemoteBackend(t *testing.T) {
	settings := &sidecar.SafetyApprovalSettings{Preference: "ask", DisclosureVersion: 2, Acknowledged: true}
	history := &sidecar.SafetyHistory{Items: []*sidecar.SafetyHistoryItem{}, Complete: true}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodApprovalsSettings: settings,
		sidecarControlMethodApprovalsHistory:  history,
		sidecarControlMethodApprovalsMode:     settings,
	})
	approvals := (&Sidecar{remote: daemon}).AutoApprovals()
	data, err := approvals.Settings()
	if err != nil || data != `{"mode":"ask","disclosure_version":2,"acknowledged":true}` {
		t.Fatalf("the remote settings: %q, %v", data, err)
	}
	for _, malformed := range []string{`{"mode":"ask","mode":"auto"}`, `{"mode":"sometimes"}`, `{}`, `{"mode":"ask","kinds":{}}`, `[]`} {
		if err := approvals.SetSettings(malformed); !errors.Is(err, sidecar.ErrHarnessConfigEdit) {
			t.Fatalf("a remote write of %s: %v", malformed, err)
		}
	}
	if err := approvals.SetSettings(`{"mode":"auto"}`); err != nil {
		t.Fatal(err)
	}
	if data, err := approvals.History(); err != nil || data != `{"items":[],"complete":true}` {
		t.Fatalf("the remote history: %q, %v", data, err)
	}
	calls := daemon.taken()
	if len(calls) != 3 {
		t.Fatalf("the remote backend sent %d calls", len(calls))
	}
	read, write := calls[0], calls[1]
	if listed := calls[2]; listed.method != sidecarControlMethodApprovalsHistory || listed.confirmed ||
		string(listed.params) != `{"network":"the paired network"}` {
		t.Fatalf("the history read sent %s %s confirmed %t", listed.method, listed.params, listed.confirmed)
	}
	if read.method != sidecarControlMethodApprovalsSettings || read.confirmed || string(read.params) != `{"network":"the paired network"}` {
		t.Fatalf("the read sent %s %s confirmed %t", read.method, read.params, read.confirmed)
	}
	params := &sidecarControlApprovalsModeParams{}
	if write.method != sidecarControlMethodApprovalsMode || !write.confirmed || json.Unmarshal(write.params, params) != nil ||
		params.Network != "the paired network" || params.Mode != "auto" {
		t.Fatalf("the write sent %s %s confirmed %t", write.method, write.params, write.confirmed)
	}

	refusing := newTestComputeDaemon(nil)
	approvals = (&Sidecar{remote: refusing}).AutoApprovals()
	var controlErr *sidecarControlError
	if data, err := approvals.Settings(); data != "" || !errors.As(err, &controlErr) {
		t.Fatalf("a daemon without the method answered %q, %v", data, err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.As(err, &controlErr) {
		t.Fatalf("a daemon without the mode method answered %v", err)
	}
}
