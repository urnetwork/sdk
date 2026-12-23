//go:build !ios_extension && js

package sdk

// sidecar_compute_plans_source_js.go -- the plan sheets in a browser: this build
// has no read of the plans yet, so they are unavailable, and no sheet offers
// what it can't sell. The web app reads its plans over its own session today.

import (
	"context"
)

type sidecarComputePlansJsSource struct {
	owner *Sidecar
}

func newSidecarComputePlansSource(owner *Sidecar, api *Api) sidecarComputePlansSource {
	return &sidecarComputePlansJsSource{owner: owner}
}

var errSidecarComputePlansJs = &sidecarReadError{state: SidecarReadUnavailable}

func (self *sidecarComputePlansJsSource) current() bool {
	return self.owner.ctx.Err() == nil
}

func (self *sidecarComputePlansJsSource) tiers(ctx context.Context) (*sidecarComputeCatalog, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) balance(ctx context.Context) (*sidecarComputeAmounts, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) prompt(catalog *sidecarComputeCatalog, build sidecarComputeBuild, action string, asked bool) sidecarComputePrompt {
	return sidecarComputePrompt{}
}

func (self *sidecarComputePlansJsSource) subscribe(ctx context.Context, shown *sidecarComputeCatalog, plan string) (*sidecarComputePage, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) buyCredits(ctx context.Context, credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
	return nil, nil, errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) request(ctx context.Context, action string) error {
	return errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) notNow(ctx context.Context, action string) error {
	return errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) storage(byteCount int64) *sidecarComputeStorageCost {
	return nil
}

func (self *sidecarComputePlansJsSource) report(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error) {
	return "", "", errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) listen(changed func(), needed func(action string), kept func(byteCount int64)) Sub {
	return newSub(func() {})
}

func (self *sidecarComputePlansJsSource) enclaves(ctx context.Context) ([]sidecarComputeEnclave, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) indexerShape(ctx context.Context) (string, error) {
	return "", errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) machines(ctx context.Context) ([]sidecarComputeMachine, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) clouds(ctx context.Context, role string, shape string) []sidecarComputeCloudOffer {
	return nil
}

func (self *sidecarComputePlansJsSource) launchPlan(ctx context.Context, spec sidecarComputeLaunchSpec) (*sidecarComputeLaunchPlan, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) launch(ctx context.Context, plan *sidecarComputeLaunchPlan) error {
	return errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) disclosure(ctx context.Context, member sidecarComputeMember, provider string, version int64) (*sidecarComputeDisclosure, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputePlansJsSource) markDisclosure(ctx context.Context, disclosure *sidecarComputeDisclosure, acknowledged bool) error {
	return errSidecarComputePlansJs
}
