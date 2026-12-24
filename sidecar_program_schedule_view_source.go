//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_schedule_view_source.go -- a program's schedule on this device's
// core or its daemon, and on the core of ur.io's page.

import (
	"context"
)

type sidecarProgramScheduleCoreSource struct {
	sidecarViewMember
	sidecarCoreDisclosures
	programs  *SidecarPrograms
	programId string
}

func newSidecarProgramScheduleSource(owner *Sidecar, api *Api, programId string) sidecarProgramScheduleSource {
	return &sidecarProgramScheduleCoreSource{
		sidecarViewMember:      newSidecarViewMember(owner, api),
		sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner},
		programs:               owner.Programs(),
		programId:              programId,
	}
}

func (self *sidecarProgramScheduleCoreSource) page(ctx context.Context) ([]byte, error) {
	encoded, err := self.programs.showWithCtx(ctx, self.programId)
	if err != nil {
		return nil, sidecarProgramsReadError(err)
	}
	return []byte(encoded), nil
}

func (self *sidecarProgramScheduleCoreSource) runners(ctx context.Context) ([]*SidecarProgramRunner, error) {
	devices := sidecarProgramDevices(self.owner)
	if devices == nil {
		return nil, &sidecarReadError{}
	}
	_, remote := self.owner.backends()
	runners := []*SidecarProgramRunner{}
	for _, device := range devices.getAll() {
		if device.SidecarId != nil {
			runners = append(runners, newSidecarProgramRunner(device, remote != nil))
		}
	}
	return runners, nil
}

func (self *sidecarProgramScheduleCoreSource) review(ctx context.Context, options []byte) ([]byte, error) {
	encoded, err := self.programs.reviewScheduleWithCtx(ctx, self.programId, string(options))
	if err != nil {
		return nil, sidecarProgramsReadError(err)
	}
	return []byte(encoded), nil
}

func (self *sidecarProgramScheduleCoreSource) act(ctx context.Context, token string) ([]byte, error) {
	encoded, err := self.programs.Schedule(token)
	if err != nil {
		return nil, sidecarProgramsReadError(err)
	}
	return []byte(encoded), nil
}
