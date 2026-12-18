//go:build !ios_extension && !js

// T14's two-phase owner action over the local vault or the authenticated control session.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Preview with review empty, then pass the returned review only after the person confirms the
// model, disclosure, additional spend and approval behavior. The result is ProgramRefineView JSON.
func (self *SidecarPrograms) Refine(programId string, on bool, model string, review string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		if self.args != nil && self.args.local != nil {
			var origin *sidecar.MemberHarnessConfigUpdateArgs
			if review != "" {
				origin = &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}
			}
			return sidecarProgramsJson(self.args.local.RefineProgram(self.ctx(), origin, &sidecar.ProgramRefineArgs{Program: id, On: on, Model: model, Review: review}))
		}
		_, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote == nil {
			return "", errSidecarProgramsNoCore
		}
		params := &sidecar.DaemonProgramRefineParams{Network: sidecarSupportNetwork(remote), Program: id.String(), On: &on, Model: model, Review: review}
		var response json.RawMessage
		if err := remote.call(self.ctx(), sidecar.DaemonMethodProgramRefine, params, review != "", &response); err != nil {
			return "", err
		}
		return string(response), nil
	})
}
