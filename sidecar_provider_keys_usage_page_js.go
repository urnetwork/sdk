//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// The page Worker reads no record of the calls (sidecar_provider_keys_usage.go).
func (self *sidecarProviderKeysCoreSource) usage(ctx context.Context) ([]*sidecarProviderKeyUse, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}
