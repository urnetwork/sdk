//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_revoke_keep.go -- the notes and settings that a removed device wrote last (the core's identity_revoke_keep.go).
// They count no more once it is removed, so the person is asked before whether to keep them, never of a device that is
// lost or stolen. The core of ur.io's page can't keep them: it answers that there is nothing to ask.

import (
	"context"
	"slices"

	"github.com/urnetwork/sidecar"
)

// When the device last changed the member's notes and settings that count now, 0 for one that stands the same without
// it.
type sidecarRevokeKeep struct {
	notesAtMillis    int64
	settingsAtMillis int64
}

// nil where neither has anything to keep.
func newSidecarRevokeKeep(notesAtMillis int64, settingsAtMillis int64) *sidecarRevokeKeep {
	if notesAtMillis <= 0 && settingsAtMillis <= 0 {
		return nil
	}
	return &sidecarRevokeKeep{notesAtMillis: max(notesAtMillis, 0), settingsAtMillis: max(settingsAtMillis, 0)}
}

// What a removal kept, as the core says it (DeviceRevokeKept).
type sidecarRevokeKept struct {
	hasNotes    bool
	hasSettings bool
	isSaving    bool
	// the settings that weren't kept, since they are looser than what counts without the device
	setAgain []string
}

// A SidecarRevokeKept* value.
func (self *sidecarRevokeKept) id() string {
	switch {
	case self == nil:
		return SidecarRevokeKeptNone
	case self.isSaving:
		return SidecarRevokeKeptSaving
	case self.hasNotes && self.hasSettings:
		return SidecarRevokeKeptAll
	}
	return SidecarRevokeKeptNot
}

func sidecarCoreRevokeKeep(ctx context.Context, core *sidecar.Sidecar, planId sidecar.Id) (*sidecarRevokeKeep, error) {
	keep, err := core.DeviceRevokeKeep(ctx, planId)
	if err != nil || keep == nil {
		return nil, err
	}
	return newSidecarRevokeKeep(keep.MemoryMillis, keep.ConfigMillis), nil
}

// Removes the plan's device as the person confirmed it, under the app's presence check, with what it wrote where isKept.
func sidecarCoreRevoke(ctx context.Context, core *sidecar.Sidecar, planId sidecar.Id, keyIds [][]byte, isKept bool, check sidecar.SidecarPresenceCheck) (*sidecarRevokeOutcome, error) {
	if !isKept {
		revocation, err := core.RevokeDevicePlan(ctx, planId, keyIds, sidecar.SidecarActConfirmed, check)
		return sidecarRevokeOutcomeOf(revocation), err
	}
	revocation, err := core.RevokeDeviceKeeping(ctx, planId, keyIds, sidecar.SidecarActConfirmed, check)
	outcome := sidecarRevokeOutcomeOf(revocation)
	if outcome != nil && revocation.Kept != nil {
		kept := revocation.Kept
		outcome.kept = &sidecarRevokeKept{hasNotes: kept.Memory, hasSettings: kept.Config, isSaving: kept.Saving, setAgain: slices.Clone(kept.SetAgain)}
	}
	return outcome, err
}

// devices, marked with what the core still saves of removed ones and what it couldn't keep. What can't be read marks
// none.
func sidecarDevicesWithRevokes(core *sidecar.Sidecar, devices []*SidecarDevice) []*SidecarDevice {
	saving, _ := core.DeviceRevokesSaving()
	notKept, _ := core.DeviceRevokesNotKept()
	return sidecarDevicesMarked(devices, saving, notKept)
}

func sidecarDevicesMarked(devices []*SidecarDevice, saving []sidecar.Id, notKept []sidecar.Id) []*SidecarDevice {
	for _, device := range devices {
		if device == nil || device.SidecarId == nil {
			continue
		}
		id := sidecar.Id(device.SidecarId.id)
		device.KeepSaving = slices.Contains(saving, id)
		device.NotKept = slices.Contains(notKept, id)
	}
	return devices
}

func sidecarControlIdsOf(ids []*Id) []sidecar.Id {
	read := []sidecar.Id{}
	for _, id := range ids {
		if id != nil {
			read = append(read, sidecar.Id(id.id))
		}
	}
	return read
}
