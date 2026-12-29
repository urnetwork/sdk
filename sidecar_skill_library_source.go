//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skill_library_source.go -- where the pages read this device's skills and its
// report of missing commands, and the source where neither a core nor a daemon answers
// for them: every read says so, and nothing can be asked for.

import (
	"context"
)

// The core here, or the daemon's. Each read and act runs off the view's goroutine.
type sidecarSkillLibraryAllSource interface {
	sidecarSkillLibrarySource
	sidecarAgentSkillLibrarySource
	sidecarLibrarySkillsSource
}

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

func (self sidecarSkillLibraryNoSource) sessionLibraryOn(ctx context.Context, runId string) (on bool, isHere bool, err error) {
	return false, false, nil
}

func (self sidecarSkillLibraryNoSource) setSessionLibraryOn(ctx context.Context, runId string, on bool) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarSkillLibraryNoSource) find(ctx context.Context, needed string, count int) (*sidecarLibrarySkills, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self sidecarSkillLibraryNoSource) copyToOwn(ctx context.Context, name string) error {
	return errSidecarViewNotBuilt()
}
