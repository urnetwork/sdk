//go:build js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar/tuning"
)

// A page in a browser runs no tuning.
type sidecarTuningHere struct {
	pauses bool
}

func (self *Sidecar) tuningHere() *sidecarTuningHere {
	return nil
}

func (self *sidecarTuningHere) call(ctx context.Context, method string, params *tuning.Params) (any, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}
