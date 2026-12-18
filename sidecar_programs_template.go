//go:build !ios_extension && !js

// The program gallery and the person's preview, install and update over either backend.
// The app renders the preview and sends its digest with the person's choices.

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Lists this device's verified release, including while its daemon is unavailable.
func (self *SidecarPrograms) Templates() (string, error) {
	return traceWithReturnError(func() (string, error) { return sidecarProgramsJson(sidecar.ProgramTemplates(), nil) })
}

// Reads a repository snapshot without saving a program, filing an approval or running checks.
func (self *SidecarPrograms) Preview(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return self.templateRequest(requestJson, false) })
}

// Files the exact preview on a person's confirmation. A changed snapshot requires another preview.
func (self *SidecarPrograms) Install(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) { return self.templateRequest(requestJson, true) })
}

// Only a resolved network may provide the runner and repository.
func (self *SidecarPrograms) templateRequest(requestJson string, install bool) (string, error) {
	request := &sidecar.ProgramTemplateRequest{}
	if sidecarComputeDecode(requestJson, request) != nil || request.Template == "" || request.Network != "" || install && request.PreviewSha256 == "" {
		return "", errSidecarProgramsRequest
	}
	if local := self.args.local; local != nil {
		standing, err := local.ProgramStanding()
		if err != nil {
			return "", err
		}
		if install {
			return sidecarProgramsJson(standing.InstallTemplate(self.ctx(), request, true))
		}
		return sidecarProgramsJson(standing.PreviewTemplate(self.ctx(), request))
	}
	remote := self.args.remote
	if remote == nil {
		return "", errSidecarProgramsNoCore
	}
	method := "program.template.preview"
	if install {
		method = "program.template.install"
	}
	request.Network = sidecarSupportNetwork(remote)
	var result json.RawMessage
	if err := remote.call(self.ctx(), method, request, install, &result); err != nil {
		return "", err
	}
	return string(result), nil
}
