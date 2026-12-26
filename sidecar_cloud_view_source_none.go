//go:build !ios_extension && ((sidecar_http && !js) || (js && sidecar_page))

package sdk

// sidecar_cloud_view_source_none.go -- a build whose core sets up no cloud: the
// wizard is the apps' (DESIGN.md §18.5, owner decision 817).

import (
	"context"
)

// Opens the setup of a machine in the person's own cloud.
func (self *Sidecar) OpenCloudSetupViewController(api *Api, purposeId string, resourceKey string) *SidecarCloudSetupViewController {
	return newSidecarCloudSetupViewController(self.ctx, nil, sidecarCloudNoSource{}, purposeId, "", defaultSidecarViewSettings())
}

// Opens the machines in the person's own cloud that this device manages.
func (self *Sidecar) OpenCloudMachinesViewController(api *Api) *SidecarCloudMachinesViewController {
	return newSidecarCloudMachinesViewController(self.ctx, nil, sidecarCloudNoSource{}, defaultSidecarViewSettings())
}

// Opens the line that an unfinished enclave is left in the person's own cloud.
func (self *Sidecar) OpenCloudUnfinishedViewController(api *Api) *SidecarCloudUnfinishedViewController {
	return newSidecarCloudUnfinishedViewController(self.ctx, nil, sidecarCloudNoSource{}, defaultSidecarViewSettings())
}

type sidecarCloudNoSource struct{}

func (self sidecarCloudNoSource) reading(ctx context.Context) (*sidecarCloudSetupReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) signInCloudIds() []string {
	return nil
}

func (self sidecarCloudNoSource) signIn(ctx context.Context, paged func(open func() bool, opened bool)) (*sidecarCloudSignIn, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) leaveSignIn(signInId string) {
}

func (self sidecarCloudNoSource) pickProject(ctx context.Context, signInId string, projectId string) (string, error) {
	return "", errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) compares(choice SidecarCloudChoice) bool {
	return false
}

func (self sidecarCloudNoSource) regions(ctx context.Context, choice SidecarCloudChoice) ([]*SidecarCloudRegion, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) price(ctx context.Context, choice SidecarCloudChoice, services []string) (*sidecarCloudPriced, error) {
	return nil, errSidecarViewUnavailable
}

// Nothing is created here, so nothing waits for the page.
func (self sidecarCloudNoSource) askModelTiers(ctx context.Context) error {
	return nil
}

func (self sidecarCloudNoSource) waitModelTiers(ctx context.Context) (bool, error) {
	return false, errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) create(ctx context.Context, planId string, tell func(machine *SidecarCloudMachine)) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) resume(ctx context.Context, key string, tell func(machine *SidecarCloudMachine)) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) remove(ctx context.Context, key string) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) machines(ctx context.Context) ([]*SidecarCloudMachine, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) machine(ctx context.Context, key string) (*SidecarCloudMachine, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) signInTo(ctx context.Context, key string, paged func(open func() bool, opened bool)) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) start(ctx context.Context, key string) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) stop(ctx context.Context, key string) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) resize(ctx context.Context, key string, sizeId string, diskGib int64) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) delete(ctx context.Context, key string, withStore bool) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) deleteRemoved(ctx context.Context, key string, withStore bool) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) forget(ctx context.Context, key string) error {
	return errSidecarViewUnavailable
}

func (self sidecarCloudNoSource) unfinished(ctx context.Context) ([]*SidecarCloudMachine, error) {
	return nil, errSidecarViewUnavailable
}
