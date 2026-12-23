//go:build js && sidecar_page

// sidecar_programs_device.go in ur.io's page Worker, whose core has no figures of a device and no key of the member.
package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func sidecarProgramPageJson(ctx context.Context, list *sidecar.ProgramList, id sidecar.Id) (string, error) {
	return sidecarProgramsJson(list.Show(ctx, id))
}

func sidecarProgramScheduleReviewJson(ctx context.Context, schedules *sidecar.ProgramSchedules, id sidecar.Id, draft *sidecar.ProgramPageScheduleRequest) (string, error) {
	if draft.CheapestBy {
		return "", errSidecarProgramsRequest
	}
	return sidecarProgramsJson(schedules.Review(ctx, id, draft))
}

// A page only says how a program's runs are refined.
const sidecarProgramRefines = false

func sidecarProgramRefine(ctx context.Context, local *sidecar.Sidecar, origin *sidecar.MemberHarnessConfigUpdateArgs, args *sidecar.ProgramRefineArgs) (string, error) {
	return "", errSidecarProgramsNoCore
}
