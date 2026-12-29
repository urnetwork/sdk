//go:build !ios_extension && (!js || sidecar_page)

// T14's two-phase owner action over the local vault or the authenticated control session.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Keep the mobile binding independent of the native daemon's build tags.
const sidecarControlMethodProgramRefine = "program.refine"

// The control method carries a model name and a preview digest, never a manifest override.
type sidecarControlProgramRefineParams struct {
	Network string `json:"network,omitempty"`
	Program string `json:"program"`
	On      *bool  `json:"on"`
	Model   string `json:"model,omitempty"`
	Review  string `json:"review,omitempty"`
}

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
		params := &sidecarControlProgramRefineParams{Network: sidecarSupportNetwork(remote), Program: id.String(), On: &on, Model: model, Review: review}
		var response json.RawMessage
		if err := remote.call(self.ctx(), sidecarControlMethodProgramRefine, params, review != "", &response); err != nil {
			return "", err
		}
		return string(response), nil
	})
}
