//go:build sidecar_page

package sdk

import "context"

// A page reads no list of the account's devices.
func sidecarAccountDeviceName(ctx context.Context, api *Api) string {
	return ""
}
