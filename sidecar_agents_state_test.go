//go:build !ios_extension && !js

package sdk

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Legacy replies carry only the visible rows from the bounded scan.
func TestSidecarAgentsStateRefusesLegacyDaemonLists(t *testing.T) {
	checks := []struct {
		name    string
		entries []*sidecar.AgentListEntry
	}{
		{
			name: "custom limit with a visible card",
			entries: []*sidecar.AgentListEntry{
				{Name: "builder", State: "working", Updated: "2026-12-01T10:00:00Z"},
			},
		},
		{name: "all scanned cards passed over", entries: []*sidecar.AgentListEntry{}},
	}
	for _, check := range checks {
		daemon := newTestComputeDaemon(map[string]any{
			sidecarControlMethodAgentsList: &sidecar.AgentList{Agents: check.entries},
		})
		if got, err := (&Sidecar{remote: daemon}).Agents().State(); got != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
			t.Errorf("%s gave %q, %v", check.name, got, err)
		}
		if calls := daemon.taken(); len(calls) != 0 {
			t.Errorf("%s sent %d daemon calls", check.name, len(calls))
		}
	}
}

// An unenrolled local Sidecar returns the core's refusal.
func TestSidecarAgentsStatePreservesLocalRefusal(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	if got, err := local.Agents().State(); got != "" || !errors.Is(err, sidecar.ErrAgentReposOff) ||
		!errors.Is(err, sidecar.ErrSidecarActNoAuthority) {
		t.Fatalf("the unenrolled core gave %q, %v", got, err)
	}
}
