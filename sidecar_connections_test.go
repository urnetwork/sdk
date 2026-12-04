//go:build !ios_extension && !js

package sdk

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A native SDK call passes through the core's identity check. The test opens an unenrolled Sidecar.
func TestSidecarConnectionsListRequiresLocalIdentity(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	if data, err := local.Connections().List(); data != "" || !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Errorf("an unenrolled Sidecar got %q, %v", data, err)
	}
}

// An unavailable backend answers a typed error without sending a method to the daemon.
func TestSidecarConnectionsListRequiresLocalBackend(t *testing.T) {
	daemon := newTestComputeDaemon(nil)
	for _, sdk := range []*Sidecar{{}, {remote: daemon}} {
		if data, err := sdk.Connections().List(); data != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
			t.Errorf("a Sidecar without a local core got %q, %v", data, err)
		}
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Errorf("unexpected connection list calls: %+v", calls)
	}
}
