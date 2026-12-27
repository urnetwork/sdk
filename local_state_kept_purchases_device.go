//go:build !js && !sidecar_page

package sdk

// Only a page keeps purchases without a network space's local state.
func pageKeptPurchaseStore() keptPurchaseStore {
	return nil
}
