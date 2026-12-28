//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skill_view_source.go -- the skills and imports of this device's core or
// its daemon.

import (
	"context"
)

type sidecarSkillCoreSource struct {
	sidecarViewMember
	sidecarCoreDisclosures
	programs *SidecarPrograms
	files    sidecarProgramFiles
}

func newSidecarSkillCoreSource(owner *Sidecar, api *Api) *sidecarSkillCoreSource {
	return &sidecarSkillCoreSource{
		sidecarViewMember:      newSidecarViewMember(owner, api),
		sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner},
		programs:               owner.Programs(),
		files:                  newSidecarProgramFiles(owner),
	}
}

func newSidecarSkillsSource(owner *Sidecar, api *Api) sidecarSkillsSource {
	return newSidecarSkillCoreSource(owner, api)
}

func newSidecarSkillGetSource(owner *Sidecar, api *Api) sidecarSkillGetSource {
	return newSidecarSkillCoreSource(owner, api)
}

func newSidecarSkillImportSource(owner *Sidecar, api *Api) sidecarSkillImportSource {
	return newSidecarSkillCoreSource(owner, api)
}

// The programs with their calls ended by ctx.
func (self *sidecarSkillCoreSource) with(ctx context.Context) *SidecarPrograms {
	args := *self.programs.args
	args.ctx = ctx
	return &SidecarPrograms{args: &args, settings: self.programs.settings}
}

func (self *sidecarSkillCoreSource) installState(ctx context.Context) (string, error) {
	return self.programs.importInstallState(ctx)
}

func (self *sidecarSkillCoreSource) featured(ctx context.Context) ([]byte, error) {
	return sidecarProgramsAnswer(self.with(ctx).Featured(""))
}

func (self *sidecarSkillCoreSource) installed(ctx context.Context, name string) ([]byte, error) {
	return sidecarProgramsAnswer(self.with(ctx).InstalledPacks(name))
}

func (self *sidecarSkillCoreSource) warning(ctx context.Context, name string) ([]byte, error) {
	return sidecarProgramsAnswer(self.with(ctx).PackWarning(name))
}

func (self *sidecarSkillCoreSource) detect(ctx context.Context, request []byte) ([]byte, error) {
	encoded, err := self.with(ctx).Detect(string(request))
	return sidecarInstallAnswer(ctx, self.programs.importInstallState, false, encoded, err)
}

func (self *sidecarSkillCoreSource) file(ctx context.Context, path string) ([]byte, error) {
	encoded, err := self.files.review(ctx, path)
	return sidecarInstallAnswer(ctx, self.programs.importInstallState, false, string(encoded), err)
}

func (self *sidecarSkillCoreSource) close() {
	self.files.close()
}

func (self *sidecarSkillCoreSource) get(ctx context.Context, request []byte) ([]byte, error) {
	encoded, err := self.programs.Get(string(request))
	return sidecarInstallAnswer(ctx, self.programs.importInstallState, true, encoded, err)
}

func (self *sidecarSkillCoreSource) reviewUpdate(ctx context.Context, request []byte) ([]byte, error) {
	encoded, err := self.with(ctx).ReviewPackUpdate(string(request))
	return sidecarInstallAnswer(ctx, self.programs.importInstallState, false, encoded, err)
}

func (self *sidecarSkillCoreSource) reviewRemoval(ctx context.Context, name string) ([]byte, error) {
	encoded, err := self.with(ctx).ReviewPackRemoval(name)
	return sidecarInstallAnswer(ctx, self.programs.importInstallState, false, encoded, err)
}

func (self *sidecarSkillCoreSource) update(ctx context.Context, request []byte) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.Update(string(request)))
}

func (self *sidecarSkillCoreSource) control(ctx context.Context, request []byte) ([]byte, error) {
	return sidecarProgramsAnswer(self.programs.ControlPack(string(request)))
}

func (self *sidecarSkillCoreSource) remove(ctx context.Context, request []byte) error {
	return sidecarProgramsActed(self.programs.Remove(string(request)))
}

func (self *sidecarSkillCoreSource) keep(ctx context.Context, request []byte) error {
	return sidecarProgramsActed(self.programs.KeepPack(string(request)))
}
