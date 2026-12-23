//go:build !ios_extension && js

package sdk

// sidecar_model_providers_source_js.go -- a browser has no compute client, which
// the providers' state comes from: the page says that it can't show it.

import (
	"context"
)

type sidecarModelProvidersJsSource struct {
	*sidecarComputePlansJsSource
}

func newSidecarModelProvidersSource(owner *Sidecar, api *Api) sidecarModelProvidersSource {
	return &sidecarModelProvidersJsSource{sidecarComputePlansJsSource: &sidecarComputePlansJsSource{owner: owner}}
}

func (self *sidecarModelProvidersJsSource) providers(ctx context.Context) (*sidecarModelProviders, error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarModelProvidersJsSource) overruns(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarModelOverrunRow], error) {
	return nil, errSidecarComputePlansJs
}

func (self *sidecarModelProvidersJsSource) answer(ctx context.Context, answer sidecarModelProviderAnswer) error {
	return errSidecarComputePlansJs
}

func (self *sidecarModelProvidersJsSource) listen(changed func(), overrun func(provider string)) Sub {
	return newSub(func() {})
}
