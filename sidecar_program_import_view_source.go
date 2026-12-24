//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
)

type sidecarProgramImportCoreSource struct {
	sidecarViewMember
	sidecarCoreDisclosures
	programs *SidecarPrograms
	files    sidecarProgramFiles
}

func newSidecarProgramImportSource(owner *Sidecar, api *Api) sidecarProgramImportSource {
	return &sidecarProgramImportCoreSource{
		sidecarViewMember:      newSidecarViewMember(owner, api),
		sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner},
		programs:               owner.Programs(),
		files:                  newSidecarProgramFiles(owner),
	}
}

func (self *sidecarProgramImportCoreSource) review(ctx context.Context, path string) ([]byte, error) {
	return self.files.review(ctx, path)
}

func (self *sidecarProgramImportCoreSource) act(ctx context.Context, token string, choices []byte) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.Import(token, string(choices)))
}

func (self *sidecarProgramImportCoreSource) close() {
	self.files.close()
}
