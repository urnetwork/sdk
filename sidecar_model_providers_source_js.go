//go:build !ios_extension && js

package sdk

// sidecar_model_providers_source_js.go -- a browser has no compute client, which
// the providers' state comes from: the page says that it can't show it.

import (
	"context"
)

type sidecarModelProvidersJsSource struct {
	*sidecarComputeApiMember
}

func newSidecarModelProvidersSource(owner *Sidecar, api *Api) sidecarModelProvidersSource {
	return &sidecarModelProvidersJsSource{sidecarComputeApiMember: newSidecarComputeApiMember(owner.ctx, api)}
}

func (self *sidecarModelProvidersJsSource) providers(ctx context.Context) (*sidecarModelProviders, error) {
	return nil, errSidecarComputeNoDevice
}

func (self *sidecarModelProvidersJsSource) overruns(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarModelOverrunRow], error) {
	return nil, errSidecarComputeNoDevice
}

func (self *sidecarModelProvidersJsSource) answer(ctx context.Context, answer sidecarModelProviderAnswer) error {
	return errSidecarComputeNoDevice
}

func (self *sidecarModelProvidersJsSource) listen(changed func(), overrun func(provider string)) Sub {
	return newSub(func() {})
}
