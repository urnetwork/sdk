//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// ctx, for the controllers of a Sidecar with this core: their reads know how far its start is
// (sidecar_view_starting.go).
func withSidecarStart(ctx context.Context, core *sidecar.Sidecar) context.Context {
	if core == nil {
		return ctx
	}
	return context.WithValue(ctx, sidecarViewCoreStartKey{}, func() *sidecarViewCoreStart {
		start := core.StartOf()
		return &sidecarViewCoreStart{
			changed: start.Changed(),
			of: func(err error) string {
				var starting *sidecar.SidecarStartingError
				switch {
				case !errors.As(start.Failure(err), &starting):
					return sidecarStartNone
				case starting.Waits:
					return sidecarStartWaits
				}
				return sidecarStartRuns
			},
		}
	})
}
