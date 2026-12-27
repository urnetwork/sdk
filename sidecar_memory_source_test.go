//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A core's memory, whose edits are recorded.
type sidecarTestHarnessMemory struct {
	sidecarBackend
	memory sidecar.HarnessMemory
	err    error
	edits  []*sidecar.HarnessMemoryEdit
}

func (self *sidecarTestHarnessMemory) network() string {
	return "network"
}

func (self *sidecarTestHarnessMemory) call(ctx context.Context, method string, params any, confirmed bool, reply any) error {
	if self.err != nil {
		return self.err
	}
	if edit := params.(*sidecar.HarnessMemoryParams).Edit; edit != nil {
		self.edits = append(self.edits, edit)
	}
	*reply.(*sidecar.HarnessMemory) = self.memory
	return nil
}

func newSidecarTestHarnessMemorySource(memory *sidecarTestHarnessMemory) sidecarMemorySource {
	return newSidecarMemorySource(&Sidecar{remote: memory})
}

// Each entry of the member's file is a row, the oldest first, with only what a
// screen may draw of its texts.
func TestSidecarMemorySourceReads(t *testing.T) {
	limit := sidecar.DefaultHarnessSettings().MemoryPreferenceByteCount
	memory := &sidecarTestHarnessMemory{memory: sidecar.HarnessMemory{
		Vault:    sidecar.NewId(),
		Version:  7,
		Disabled: true,
		Entries: []sidecar.HarnessMemoryEntry{
			{Id: sidecar.NewId(), Run: sidecar.NewId(), Source: "0a1b2c3d", Kind: "repair", Text: "tests\u202e fail", How: "pin it", Ambiguous: true, TimeMillis: 2000},
			{Id: sidecar.NewId(), Run: sidecar.NewId(), Source: "0a1b2c3e", Kind: "preference", Text: "short", Why: "asked", TimeMillis: 1000},
		},
	}}
	answer, err := newSidecarTestHarnessMemorySource(memory).read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if answer.enabled || len(answer.rows) != 2 {
		t.Fatalf("%+v", *answer)
	}
	preference, repair := answer.rows[0], answer.rows[1]
	if preference.Kind != SidecarMemoryPreference || !preference.CanChange || preference.TextByteLimit != limit-len("asked") || !preference.Untrusted {
		t.Errorf("%+v", *preference)
	}
	if repair.Kind != SidecarMemoryRepair || repair.CanChange || repair.Text != "tests fail" || repair.How != "pin it" || !repair.Ambiguous ||
		repair.RunId != memory.memory.Entries[0].Run.String() || repair.MessageId != "0a1b2c3d" {
		t.Errorf("%+v", *repair)
	}
}

// An edit names the vault and the version that were shown, and one change alone.
func TestSidecarMemorySourceEdits(t *testing.T) {
	entry := sidecar.HarnessMemoryEntry{Id: sidecar.NewId(), Run: sidecar.NewId(), Source: "0a1b2c3d", Kind: "preference", Text: "short", TimeMillis: 1000}
	memory := &sidecarTestHarnessMemory{memory: sidecar.HarnessMemory{Vault: sidecar.NewId(), Version: 7, Entries: []sidecar.HarnessMemoryEntry{entry}}}
	source := newSidecarTestHarnessMemorySource(memory)
	answer, err := source.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	key := answer.rows[0].Key
	off := false
	for _, edit := range []*sidecarMemoryEdit{
		{enabled: &off},
		{changeKey: key, text: "shorter"},
		{eraseKey: key},
		{eraseAll: true},
	} {
		edit.revision = answer.revision
		if _, err := source.edit(t.Context(), edit); err != nil {
			t.Fatal(err)
		}
	}
	for _, edit := range memory.edits {
		if edit.Vault != memory.memory.Vault || edit.Version != 7 {
			t.Errorf("an edit of vault %s at %d", edit.Vault, edit.Version)
		}
	}
	enable, change, erase, eraseAll := memory.edits[0], memory.edits[1], memory.edits[2], memory.edits[3]
	if enable.Disable == nil || !*enable.Disable || enable.Entry != (sidecar.Id{}) || enable.RemoveAll {
		t.Errorf("%+v", *enable)
	}
	if change.Entry != entry.Id || change.Text == nil || *change.Text != "shorter" || change.Disable != nil {
		t.Errorf("%+v", *change)
	}
	if erase.Entry != entry.Id || erase.Text != nil || erase.RemoveAll {
		t.Errorf("%+v", *erase)
	}
	if !eraseAll.RemoveAll || eraseAll.Entry != (sidecar.Id{}) {
		t.Errorf("%+v", *eraseAll)
	}
	if _, err := source.edit(t.Context(), &sidecarMemoryEdit{eraseAll: true}); err == nil || len(memory.edits) != 4 {
		t.Error("an edit that names no revision was sent")
	}
}

// The page tells why there is no memory to show.
func TestSidecarMemorySourceErrors(t *testing.T) {
	memory := &sidecarTestHarnessMemory{}
	source := newSidecarTestHarnessMemorySource(memory)
	stateOf := func(err error) SidecarReadState {
		memory.err = err
		_, err = source.read(t.Context())
		read := sidecarRead{}
		read.fail(err, time.Time{})
		return *read.snapshot()
	}
	if state := stateOf(sidecar.ErrHarnessConfigNoVault); state.State != SidecarReadUnavailable {
		t.Errorf("with no vault: %+v", state)
	}
	if state := stateOf(sidecar.ErrHarnessConfigRefused); state.State != SidecarReadNotAllowed {
		t.Errorf("refused: %+v", state)
	}
	memory.err = nil
	if answer, err := source.read(t.Context()); err != nil || !answer.noVault || !answer.enabled || len(answer.rows) != 0 {
		t.Errorf("before the vault: %+v, %v", answer, err)
	}
	if state := stateOf(fmt.Errorf("the vault's head: %w", sidecar.ErrHarnessMemoryWaiting)); state.State != SidecarReadFailed || state.ErrorId != SidecarMemoryWaitingForDevice {
		t.Errorf("waiting for another device: %+v", state)
	}
	if state := stateOf(errors.Join(errSidecarRemoteOffline, errors.New("no socket"))); state.State != SidecarReadFailed || state.Stale != SidecarStaleOffline {
		t.Errorf("with no daemon: %+v", state)
	}
}
