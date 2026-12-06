//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// TestAutoApprovalsNativeBackend verifies the wrapper reaches the local core and declines remote and bare calls.
func TestAutoApprovalsNativeBackend(t *testing.T) {
	daemon := newTestComputeDaemon(nil)
	for _, owner := range []*Sidecar{{}, {remote: daemon}} {
		approvals := owner.AutoApprovals()
		if data, err := approvals.Settings(); data != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
			t.Fatalf("unavailable settings: %q, %v", data, err)
		}
		if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, ErrSidecarComputeNotBuilt) {
			t.Fatalf("unavailable mode write: %v", err)
		}
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Fatalf("approvals sent remote calls: %v", calls)
	}

	owner := newTestSidecarWorld(t).open(t)
	approvals := owner.AutoApprovals()
	if err := approvals.SetSettings(`{"mode":"ask","mode":"auto"}`); !errors.Is(err, sidecar.ErrHarnessConfigEdit) {
		t.Fatalf("a local write with two modes: %v", err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, sidecar.ErrHarnessConfigUnavailable) {
		t.Fatalf("a local write before enrollment: %v", err)
	}
	owner.Close()
	if data, err := approvals.Settings(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a retained wrapper read after close: %q, %v", data, err)
	}
	if err := approvals.SetSettings(`{"mode":"ask"}`); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a retained wrapper write after close: %v", err)
	}
}
