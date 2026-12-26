//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar/tuning"
)

// A page has no daemon.
func (self *sidecarTuningBackend) poll(ctx context.Context, params *tuning.Params) (read func() (*tuning.StatusView, error), closePoll func()) {
	return func() (*tuning.StatusView, error) { return nil, &sidecarReadError{state: SidecarReadUnavailable} }, func() {}
}
