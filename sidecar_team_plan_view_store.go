//go:build !ios_extension && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The Team's products in the App Store and in Google Play, the month's first: what
// an app asks its store for at a read_store handoff.
func SidecarTeamStoreProductIds() *StringList {
	productIds := NewStringList()
	for _, product := range sidecar.TeamStoreProducts() {
		productIds.Add(product.ProductId)
	}
	return productIds
}

// Reports a store's proof of a Team's purchase with the app's own Api, as a
// compute plan's is.
func sidecarTeamStoreReport(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error) {
	answer, err := sidecarComputeStorePurchaseReport(ctx, api, market, purchaseJson)
	if err != nil {
		return "", "", err
	}
	return answer.Status, answer.Finalize, nil
}
