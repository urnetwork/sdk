//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_apps_source.go -- the Go apps of the core in this process, or of
// the daemon that owns it.
//
// TODO This isn't available yet: the core has no Go apps. The bridge brings them
// (DESIGN-COMPUTE.md §58.5 and §58.6), and this file is where its calls go. Until
// then every read says so, and nothing can be asked for.

import (
	"context"
)

type sidecarGoAppsNoSource struct {
	sidecarViewMember
}

func newSidecarGoAppsSource(owner *Sidecar, api *Api) sidecarGoAppsSource {
	return sidecarGoAppsNoSource{sidecarViewMember: newSidecarViewMember(owner, api)}
}

func (self sidecarGoAppsNoSource) apps(ctx context.Context) ([]*sidecarGoApp, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) makeApp(ctx context.Context, name string) (string, error) {
	return "", errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) follow(changed func(key string, logOnly bool)) Sub {
	return newSub(func() {})
}

func (self sidecarGoAppsNoSource) page(ctx context.Context, key string) (*sidecarGoAppPage, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) logPage(ctx context.Context, key string, deviceId string, search string, request *sidecarPageRequest[SidecarGoAppLogRow]) (*sidecarPage[SidecarGoAppLogRow], error) {
	return nil, errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) build(ctx context.Context, key string, addModules bool) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) cancelBuild(ctx context.Context, key string) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) prepare(ctx context.Context, key string) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) compilerKept(ctx context.Context) (int64, error) {
	return 0, errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) removeCompilerKept(ctx context.Context) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) review(ctx context.Context, key string) (*sidecarGoAppReview, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) run(ctx context.Context, key string, digest string, permissionKeys []string) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) answer(ctx context.Context, key string, questionKey string, digest string, answer *sidecarGoAppAnswer) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) stop(ctx context.Context, key string, deviceId string) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) keep(ctx context.Context, key string, deviceId string) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) withdraw(ctx context.Context, key string, permissionKey string) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) setDayBudget(ctx context.Context, key string, nanoUsd int64) error {
	return errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) places(ctx context.Context, key string) (*sidecarGoAppPlaces, error) {
	return nil, errSidecarViewNotBuilt()
}

func (self sidecarGoAppsNoSource) runOn(ctx context.Context, key string, deviceId string, digest string) error {
	return errSidecarViewNotBuilt()
}
