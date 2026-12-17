//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A daemon stub that can rebind while an operation is outstanding.
type harnessMemoryDaemon struct {
	sidecarBackend
	t        *testing.T
	selected string
	vault    sidecar.Id
	calls    int
	rebind   bool
}

// The currently selected network as observed before and after the reply.
func (self *harnessMemoryDaemon) network() string { return self.selected }

// Reply from a synthetic member view without opening any real vault.
func (self *harnessMemoryDaemon) call(ctx context.Context, method string, params any, confirmed bool, reply any) error {
	self.t.Helper()
	request, ok := params.(*sidecar.HarnessMemoryParams)
	if !ok || !confirmed || method != sidecar.HarnessDaemonMethodMemory || request.Network != self.selected {
		self.t.Fatal("memory request lost its confirmation or network")
	}
	self.calls++
	if request.Edit != nil && (!request.Edit.RemoveAll || request.Edit.Version != 3 || request.Edit.Vault != self.vault) {
		self.t.Fatal("memory edit lost its preconditions")
	}
	*reply.(*sidecar.HarnessMemory) = sidecar.HarnessMemory{Vault: self.vault, Version: 3, Entries: []sidecar.HarnessMemoryEntry{}}
	if self.rebind {
		self.selected = "next-network"
	}
	return nil
}

// Edits require the original view and a person's explicit act. The old
// network's reply cannot appear in the newly selected network.
func TestSidecarHarnessMemory(t *testing.T) {
	daemon := &harnessMemoryDaemon{t: t, selected: "fixture", vault: sidecar.NewId()}
	view := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	raw, err := view.Memory()
	var memory sidecar.HarnessMemory
	if err != nil || json.Unmarshal([]byte(raw), &memory) != nil || memory.Vault != daemon.vault || memory.Version != 3 {
		t.Fatalf("memory %s, %v", raw, err)
	}
	edit, err := json.Marshal(sidecar.HarnessMemoryEdit{Vault: memory.Vault, Version: memory.Version, RemoveAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := view.EditMemory(string(edit), false); !errors.Is(err, sidecar.ErrHarnessPersonOnly) {
		t.Fatalf("unconfirmed edit %v", err)
	}
	if _, err := view.EditMemory("{}", true); !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatalf("edit without vault %v", err)
	}
	if _, err := view.EditMemory(string(edit), true); err != nil || daemon.calls != 2 {
		t.Fatalf("confirmed edit %v, calls %d", err, daemon.calls)
	}
	daemon.rebind = true
	if raw, err := view.Memory(); raw != "" || !errors.Is(err, errSidecarHarnessSearchNetworkChanged) {
		t.Fatalf("rebound view %q, %v", raw, err)
	}
}
