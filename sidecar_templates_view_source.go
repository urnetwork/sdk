//go:build !ios_extension && !js

package sdk

import (
	"context"
)

type sidecarTemplatesCoreSource struct {
	sidecarViewMember
	sidecarCoreDisclosures
	programs *SidecarPrograms
}

func newSidecarTemplatesSource(owner *Sidecar, api *Api) sidecarTemplatesSource {
	return &sidecarTemplatesCoreSource{
		sidecarViewMember:      newSidecarViewMember(owner, api),
		sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner},
		programs:               owner.Programs(),
	}
}

func (self *sidecarTemplatesCoreSource) installState(ctx context.Context) (string, error) {
	return self.programs.installStateWithCtx(ctx)
}

func (self *sidecarTemplatesCoreSource) templates(ctx context.Context) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.Templates())
}

func (self *sidecarTemplatesCoreSource) page(ctx context.Context, programId string) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.showWithCtx(ctx, programId))
}

func (self *sidecarTemplatesCoreSource) preview(ctx context.Context, request []byte) ([]byte, error) {
	encoded, err := self.programs.previewWithCtx(ctx, string(request))
	return self.programs.installAnswer(ctx, false, encoded, err)
}

func (self *sidecarTemplatesCoreSource) install(ctx context.Context, request []byte) ([]byte, error) {
	encoded, err := self.programs.Install(string(request))
	return self.programs.installAnswer(ctx, true, encoded, err)
}
