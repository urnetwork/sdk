//go:build !ios_extension && !js

package sdk

import (
	"context"
)

type sidecarProgramImportCoreSource struct {
	sidecarViewMember
	sidecarCoreDisclosures
	programs *SidecarPrograms
}

func newSidecarProgramImportSource(owner *Sidecar, api *Api) sidecarProgramImportSource {
	return &sidecarProgramImportCoreSource{
		sidecarViewMember:      newSidecarViewMember(owner, api),
		sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner},
		programs:               owner.Programs(),
	}
}

func (self *sidecarProgramImportCoreSource) review(ctx context.Context, path string) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.reviewImportWithCtx(ctx, path))
}

func (self *sidecarProgramImportCoreSource) act(ctx context.Context, token string, choices []byte) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.Import(token, string(choices)))
}
