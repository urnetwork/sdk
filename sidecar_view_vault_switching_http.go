//go:build !ios_extension && sidecar_http && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The core of this leg keeps no storage that could move.
func sidecarStorageFailureOfCore(core *sidecar.Sidecar, err error) error {
	return err
}

// Nor does it start anything that a controller reads.
func withSidecarStart(ctx context.Context, core *sidecar.Sidecar) context.Context {
	return ctx
}
