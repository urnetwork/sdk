//go:build js && sidecar_page

// sidecar_programs_device.go in ur.io's page Worker, whose core has no figures of a device and no key of the member.
package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// A program's page, JSON, with who reviews its runs.
func sidecarProgramPageJson(ctx context.Context, list *sidecar.ProgramList, id sidecar.Id) (string, error) {
	return list.ShowReviewedJSON(ctx, id)
}

// The terms of a schedule, JSON, by the page's own rules: it runs none itself.
func sidecarProgramScheduleReviewJson(ctx context.Context, schedules *sidecar.ProgramSchedules, id sidecar.Id, draft *sidecar.ProgramPageScheduleRequest) (string, error) {
	if draft.CheapestBy {
		return "", errSidecarProgramsRequest
	}
	return sidecarProgramsJson(schedules.ReviewForPage(ctx, id, draft))
}

// A page only says how a program's runs are refined.
const sidecarProgramRefines = false

func sidecarProgramRefine(ctx context.Context, local *sidecar.Sidecar, origin *sidecar.MemberHarnessConfigUpdateArgs, args *sidecar.ProgramRefineArgs) (string, error) {
	return "", errSidecarProgramsNoCore
}

// The member's devices, for the places a program runs on, from the Worker's own core. Nil when they could not be read.
func sidecarProgramDevices(owner *Sidecar) *SidecarDeviceList {
	local := owner.Programs().args.local
	if local == nil {
		return nil
	}
	devices, err := local.Devices()
	if err != nil {
		return nil
	}
	list := NewSidecarDeviceList()
	for _, device := range devices {
		list.Add(&SidecarDevice{
			SidecarId: newId([16]byte(device.SidecarId)),
			Name:      device.Name,
			This:      device.This,
			ReadOnly:  device.ReadOnly,
			Ephemeral: device.Ephemeral,
			State:     device.State,
		})
	}
	return list
}

func newSidecarProgramFiles(owner *Sidecar) sidecarProgramFiles {
	files := &sidecarProgramPageFiles{ctx: owner.ctx, files: owner.pageFiles.ofView()}
	if owner.core != nil {
		files.core = owner.core.ProgramPageHostArgs()
	}
	return files
}

// The Worker names the file it writes, and the page saves it.
const sidecarProgramFileHasPath = false
