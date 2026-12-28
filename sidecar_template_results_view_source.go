//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
)

type sidecarTemplateResultsCoreSource struct {
	sidecarViewMember
	programs *SidecarPrograms
}

func newSidecarTemplateResultsSource(owner *Sidecar, api *Api) sidecarTemplateResultsSource {
	return &sidecarTemplateResultsCoreSource{sidecarViewMember: newSidecarViewMember(owner, api), programs: owner.Programs()}
}

func (self *sidecarTemplateResultsCoreSource) checks(ctx context.Context, programId string) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.templateReviewWithCtx(ctx, programId, false, ""))
}

func (self *sidecarTemplateResultsCoreSource) report(ctx context.Context, programId string) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.templateReviewWithCtx(ctx, programId, true, ""))
}

func (self *sidecarTemplateResultsCoreSource) mark(ctx context.Context, request []byte) error {
	return sidecarProgramsActed(self.programs.TemplateFinding(string(request)))
}

func (self *sidecarTemplateResultsCoreSource) resume(ctx context.Context, request []byte) error {
	return sidecarProgramsActed(self.programs.ResumeTemplateCheck(string(request)))
}
