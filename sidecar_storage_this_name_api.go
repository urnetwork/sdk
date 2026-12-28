//go:build !ios_extension && !sidecar_page

package sdk

import (
	"cmp"
	"context"
)

// The name that the account's list has for this device, "" where it gives none.
func sidecarAccountDeviceName(ctx context.Context, api *Api) string {
	byJwt := api.GetByJwt()
	clientId, err := parseByJwtClientId(byJwt)
	if err != nil {
		return ""
	}
	clients, err := api.readNetworkClient(ctx, newId(clientId), byJwt)
	if err != nil || clients == nil {
		return ""
	}
	for _, client := range clients.Clients.getAll() {
		if client != nil && client.ClientId != nil && client.ClientId.id == clientId {
			return cmp.Or(client.DeviceName, client.DeviceDescription)
		}
	}
	return ""
}
