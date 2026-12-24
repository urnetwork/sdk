//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_memory_source.go -- the memory page's rows, from the member's vault on
// this device's core or through its daemon.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/urnetwork/sidecar"
)

// An edit that names no revision or row the source gave.
var errSidecarMemoryEdit = errors.New("the memory edit names nothing that was read")

type sidecarHarnessMemorySource struct {
	owner *Sidecar
}

func newSidecarMemorySource(owner *Sidecar) sidecarMemorySource {
	return &sidecarHarnessMemorySource{owner: owner}
}

func (self *sidecarHarnessMemorySource) read(ctx context.Context) (*sidecarMemoryAnswer, error) {
	return self.memory(ctx, nil, nil)
}

func (self *sidecarHarnessMemorySource) edit(ctx context.Context, edit *sidecarMemoryEdit) (*sidecarMemoryAnswer, error) {
	coreEdit, err := sidecarHarnessMemoryEditOf(edit)
	if err != nil {
		return nil, err
	}
	return self.memory(ctx, coreEdit, &edit.asked)
}

func (self *sidecarHarnessMemorySource) memory(ctx context.Context, edit *sidecar.HarnessMemoryEdit, asked *bool) (*sidecarMemoryAnswer, error) {
	var memory *sidecar.HarnessMemory
	var err error
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil && edit == nil:
		memory, err = core.HarnessMemory(ctx)
	case core != nil:
		args := self.owner.harnessSaveArgs()
		if presence := args.Presence; presence != nil {
			args.Presence = func(ctx context.Context, save sidecar.HarnessSave) sidecar.SidecarPresenceCheck {
				*asked = true
				return presence(ctx, save)
			}
		}
		memory, err = core.EditHarnessMemory(ctx, args, edit)
	case remote != nil:
		memory, err = sidecarDaemonCall[sidecar.HarnessMemory](ctx, remote, sidecar.HarnessDaemonMethodMemory, true, func(network string) any {
			return &sidecar.HarnessMemoryParams{Network: network, Edit: edit}
		})
	default:
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	if err != nil && core != nil && core.Status().State == sidecar.SidecarStateLocked {
		return nil, &sidecarReadError{state: SidecarReadLocked}
	}
	if err != nil {
		return nil, sidecarHarnessMemoryError(err)
	}
	return sidecarMemoryAnswerOf(memory, sidecar.DefaultHarnessSettings().MemoryPreferenceByteCount), nil
}

// What the page tells apart: the core's errors by themselves, and a daemon's by their code alone. The rest is a failed
// read.
func sidecarHarnessMemoryError(err error) error {
	code := 0
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		code = refusal.Code
	}
	switch {
	case code == sidecarControlCodeNotAllowed, errors.Is(err, sidecar.ErrHarnessConfigRefused), errors.Is(err, sidecar.ErrHarnessPersonOnly):
		return &sidecarReadError{state: SidecarReadNotAllowed}
	case code == sidecarControlCodeNotAvailable, errors.Is(err, sidecar.ErrHarnessConfigNoVault):
		return &sidecarReadError{state: SidecarReadUnavailable}
	case code == sidecarControlCodeWaiting, errors.Is(err, sidecar.ErrHarnessMemoryWaiting):
		return &sidecarReadError{id: SidecarMemoryWaitingForDevice}
	}
	return err
}

func sidecarMemoryAnswerOf(memory *sidecar.HarnessMemory, preferenceByteLimit int) *sidecarMemoryAnswer {
	answer := &sidecarMemoryAnswer{
		revision: fmt.Sprintf("%s.%d", memory.Vault, memory.Version),
		enabled:  !memory.Disabled,
		noVault:  memory.Vault == sidecar.Id{},
		rows:     make([]*SidecarMemoryRow, 0, len(memory.Entries)),
	}
	for i := range memory.Entries {
		entry := &memory.Entries[i]
		row := &SidecarMemoryRow{
			Key:         entry.Id.String(),
			Kind:        entry.Kind,
			Text:        sidecarShownText(entry.Text),
			Why:         sidecarShownText(entry.Why),
			How:         sidecarShownText(entry.How),
			PassedCheck: sidecarShownText(entry.PassedCheck),
			Untrusted:   true,
			Ambiguous:   entry.Ambiguous,
			RunId:       entry.Run.String(),
			MessageId:   sidecarShownText(entry.Source),
			TimeMillis:  entry.TimeMillis,
		}
		if entry.Kind == SidecarMemoryPreference {
			row.CanChange = true
			row.TextByteLimit = max(preferenceByteLimit-len(entry.Why)-len(entry.How), 0)
		}
		answer.rows = append(answer.rows, row)
	}
	slices.SortFunc(answer.rows, func(a *SidecarMemoryRow, b *SidecarMemoryRow) int {
		return sidecarCompareRows(compareSidecarMemoryRows, a, b)
	})
	return answer
}

func sidecarHarnessMemoryEditOf(edit *sidecarMemoryEdit) (*sidecar.HarnessMemoryEdit, error) {
	vaultText, versionText, ok := strings.Cut(edit.revision, ".")
	vault, vaultErr := sidecar.ParseId(vaultText)
	version, versionErr := strconv.ParseUint(versionText, 10, 64)
	if !ok || vaultErr != nil || versionErr != nil {
		return nil, errSidecarMemoryEdit
	}
	coreEdit := &sidecar.HarnessMemoryEdit{Vault: vault, Version: version, RemoveAll: edit.eraseAll}
	if edit.enabled != nil {
		disable := !*edit.enabled
		coreEdit.Disable = &disable
	}
	if key := edit.changeKey + edit.eraseKey; key != "" {
		id, err := sidecar.ParseId(key)
		if err != nil {
			return nil, errSidecarMemoryEdit
		}
		coreEdit.Entry = id
	}
	if edit.changeKey != "" {
		coreEdit.Text = &edit.text
	}
	return coreEdit, nil
}
