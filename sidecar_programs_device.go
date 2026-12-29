//go:build !ios_extension && !js

// What this device's own core adds to what every core has of a program: the device's own figures on a program's page
// and on a schedule's review, and the member's devices as the device list reads them.
package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// A program's page, JSON, with what this device saved and who reviews its runs.
func sidecarProgramPageJson(ctx context.Context, list *sidecar.ProgramList, id sidecar.Id) (string, error) {
	return list.ShowForDeviceJSON(ctx, id)
}

// The terms of a schedule, JSON, with what waiting for a cheaper time would save.
func sidecarProgramScheduleReviewJson(ctx context.Context, schedules *sidecar.ProgramSchedules, id sidecar.Id, draft *sidecar.ProgramPageScheduleRequest) (string, error) {
	return schedules.ReviewForDeviceJSON(ctx, id, draft)
}

// The member's devices, for the places a program runs on. Nil when they could not be read.
func sidecarProgramDevices(owner *Sidecar) *SidecarDeviceList {
	return owner.GetApprovals().GetDevices()
}

func newSidecarProgramFiles(owner *Sidecar) sidecarProgramFiles {
	return &sidecarProgramDiskFiles{programs: owner.Programs()}
}

// The app gives the place a file goes to.
const sidecarProgramFileHasPath = true
