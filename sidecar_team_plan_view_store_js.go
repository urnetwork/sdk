//go:build !ios_extension && js && !sidecar_page

package sdk

import (
	"context"
)

// A browser has no store.
func sidecarTeamStoreReport(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error) {
	return "", "", errSidecarComputeNoDevice
}
