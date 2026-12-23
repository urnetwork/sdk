//go:build !ios_extension && js

package sdk

// sidecar_personal_plans_source_js.go -- a browser holds no login of a plan:
// the page says that it can't show them.

import (
	"context"
)

type sidecarPersonalPlansJsSource struct {
	owner *Sidecar
}

func newSidecarPersonalPlansSource(owner *Sidecar, api *Api) sidecarPersonalPlansSource {
	return &sidecarPersonalPlansJsSource{owner: owner}
}

var errSidecarPersonalPlansJs = &sidecarReadError{state: SidecarReadUnavailable}

func (self *sidecarPersonalPlansJsSource) current() bool {
	return self.owner.ctx.Err() == nil
}

func (self *sidecarPersonalPlansJsSource) plans(ctx context.Context) (*sidecarPersonalPlans, error) {
	return nil, errSidecarPersonalPlansJs
}

func (self *sidecarPersonalPlansJsSource) machines(ctx context.Context) ([]*sidecarPlanMachine, error) {
	return nil, errSidecarPersonalPlansJs
}

func (self *sidecarPersonalPlansJsSource) acknowledge(ctx context.Context, disclosure *sidecarPlanDisclosure) error {
	return errSidecarPersonalPlansJs
}

func (self *sidecarPersonalPlansJsSource) signIn(ctx context.Context, plan string, replace bool, show func(ctx context.Context, page *sidecarPersonalPlanPage) (agreed bool, err error)) error {
	return errSidecarPersonalPlansJs
}

func (self *sidecarPersonalPlansJsSource) disconnect(ctx context.Context, plan string) error {
	return errSidecarPersonalPlansJs
}

func (self *sidecarPersonalPlansJsSource) setLimitWait(ctx context.Context, plan string, wait bool) error {
	return errSidecarPersonalPlansJs
}

func (self *sidecarPersonalPlansJsSource) setAllowed(ctx context.Context, plan string, harness string, allowed bool) error {
	return errSidecarPersonalPlansJs
}

func (self *sidecarPersonalPlansJsSource) machineAct(ctx context.Context, act string, machineId string, code string) (address string, err error) {
	return "", errSidecarPersonalPlansJs
}

func (self *sidecarPersonalPlansJsSource) listen(changed func()) Sub {
	return newSub(func() {})
}
