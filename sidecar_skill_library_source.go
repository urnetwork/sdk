//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skill_library_source.go -- the skills and the report of missing commands
// where neither a core nor a daemon answers for them: every read says so, and
// nothing can be asked for.

import (
	"context"
)

type sidecarSkillLibraryNoSource struct {
	sidecarViewMember
}

func (self sidecarSkillLibraryNoSource) skills(ctx context.Context) (*sidecarSkillLibraryRead, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self sidecarSkillLibraryNoSource) setLibraryOn(ctx context.Context, on bool) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarSkillLibraryNoSource) setKept(ctx context.Context, kept bool) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarSkillLibraryNoSource) update(ctx context.Context) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarSkillLibraryNoSource) removeOwn(ctx context.Context, name string) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarSkillLibraryNoSource) missing(ctx context.Context) (*sidecarMissingCommandsRead, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self sidecarSkillLibraryNoSource) setMissingOn(ctx context.Context, on bool) error {
	return errSidecarViewNotBuilt()
}
