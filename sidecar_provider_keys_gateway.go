//go:build !js && !ios && !android && !sdk_mobile_bind && !ios_extension

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// A computer whose core runs in this process has its gateway here
// (DESIGN-THIRD-PASS §56.10).
func init() {
	sidecarProviderKeyAllow = func(ctx context.Context, core *sidecar.Sidecar, slug string, harness string, warning string) error {
		_, err := core.SetProviderKeyGateway(ctx, &sidecar.DaemonProviderKeyGatewayParams{
			Slug: slug, Harness: harness, On: warning != "", Warning: warning,
		}, sidecar.SidecarActConfirmed)
		return err
	}
}
