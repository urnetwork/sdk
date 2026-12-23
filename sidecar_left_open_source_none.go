//go:build !ios_extension && js && sidecar_page

package sdk

// What is left open where no harness runs: its records are a device's, and this build has none to ask.

import (
	"context"
)

type sidecarLeftOpenNoSource struct{}

// What is left open for the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenLeftOpenViewController(api *Api) *SidecarLeftOpenViewController {
	return newSidecarLeftOpenViewController(self.ctx, sidecarLeftOpenNoSource{}, newSidecarViewMember(self, api), defaultSidecarLeftOpenSettings())
}

var errSidecarLeftOpenNoSource = &sidecarReadError{state: SidecarReadUnavailable}

func (self sidecarLeftOpenNoSource) watch(changed func()) Sub {
	changed()
	return newSub(func() {})
}

func (self sidecarLeftOpenNoSource) read(ctx context.Context) (*sidecarLeftOpenAnswer, error) {
	return nil, errSidecarLeftOpenNoSource
}

func (self sidecarLeftOpenNoSource) acknowledge(ctx context.Context, notice string) error {
	return errSidecarLeftOpenNoSource
}

func (self sidecarLeftOpenNoSource) preview(ctx context.Context, choice *sidecarLeftOpenChoice) (*sidecarLeftOpenPreview, error) {
	return nil, errSidecarLeftOpenNoSource
}

func (self sidecarLeftOpenNoSource) apply(ctx context.Context, choice *sidecarLeftOpenChoice, digest string) error {
	return errSidecarLeftOpenNoSource
}
