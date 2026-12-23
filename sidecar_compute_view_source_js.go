//go:build !ios_extension && js

package sdk

// sidecar_compute_view_source_js.go -- a browser has no compute balance of its
// own yet: the page says so.

import (
	"context"
)

type sidecarComputeViewJsSource struct {
	*sidecarComputePlansJsSource
}

func newSidecarComputeViewSource(owner *Sidecar, api *Api) sidecarComputeViewSource {
	return &sidecarComputeViewJsSource{sidecarComputePlansJsSource: &sidecarComputePlansJsSource{owner: owner}}
}

func (self *sidecarComputeViewJsSource) account(ctx context.Context) (*sidecarComputeAccount, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputeViewJsSource) spend(ctx context.Context, by string) (*sidecarComputeSpend, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputeViewJsSource) charges(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeChargeRow], error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputeViewJsSource) terms(ctx context.Context) (*sidecarComputeTerms, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputeViewJsSource) acceptTerms(ctx context.Context, version int64) error {
	return errSidecarComputePlansJs
}

func (self *sidecarComputeViewJsSource) redeem(ctx context.Context, code string) (*sidecarComputeRedemption, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarComputeViewJsSource) reserve(ctx context.Context, enclaveId string, on bool) (int64, error) {
	return 0, errSidecarComputePlansJs
}

func (self *sidecarComputeViewJsSource) listen(changed func()) Sub {
	return newSub(func() {})
}
