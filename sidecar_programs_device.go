//go:build !ios_extension && !js

// The three acts on a program that this device's own core adds to what every core has: the device's own figures on
// a program's page and on a schedule's review, and Refine, which the member's own signing key must sign.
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

// Whether this core can change how a program's runs are refined.
const sidecarProgramRefines = true

func sidecarProgramRefine(ctx context.Context, local *sidecar.Sidecar, origin *sidecar.MemberHarnessConfigUpdateArgs, args *sidecar.ProgramRefineArgs) (string, error) {
	return sidecarProgramsJson(local.RefineProgram(ctx, origin, args))
}
