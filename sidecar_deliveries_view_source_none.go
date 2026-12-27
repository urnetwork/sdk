//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// The deliveries of a page, which is no device that approves one: unavailable.
type sidecarDeliveriesNoSource struct{}

func newSidecarDeliveriesSource(owner *Sidecar, api *Api) sidecarDeliveriesSource {
	return sidecarDeliveriesNoSource{}
}

func (self sidecarDeliveriesNoSource) current() bool {
	return true
}

func (self sidecarDeliveriesNoSource) deliveries(ctx context.Context) ([]*sidecarHeldDelivery, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarDeliveriesNoSource) decide(ctx context.Context, delivery *sidecarHeldDelivery, send bool) error {
	return &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarDeliveriesNoSource) follow(changed func()) Sub {
	return newSub(func() {})
}
