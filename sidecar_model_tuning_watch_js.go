//go:build js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar/tuning"
)

// A page in a browser runs no tuning and reaches no computer that does.
func (self *sidecarTuningBackend) watch(ctx context.Context, tell func(status *tuning.StatusView)) {}
