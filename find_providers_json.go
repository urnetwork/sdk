//go:build !sidecar_page

// Decodes the providers of a find-providers answer, whose speeds are 64-bit
// numbers on the wire and an int in the bindings.
package sdk

import (
	"encoding/json"
	"math"
)

// A provider's speed past the largest int reads as the largest int, whatever the
// size of one, so a single provider's figure never fails the whole list. Declared
// for the list, whose embedded list has the method already, so no binding changes.
func (self *FindProvidersProviderList) UnmarshalJSON(b []byte) error {
	// the same fields without the provider's methods
	type providerFields FindProvidersProvider
	wireProviders := []*struct {
		providerFields
		EstimatedBytesPerSecond int64 `json:"estimated_bytes_per_second"`
	}{}
	if err := json.Unmarshal(b, &wireProviders); err != nil {
		return err
	}
	var providers []*FindProvidersProvider
	if wireProviders != nil {
		providers = make([]*FindProvidersProvider, len(wireProviders))
	}
	for i, wireProvider := range wireProviders {
		if wireProvider == nil {
			continue
		}
		provider := FindProvidersProvider(wireProvider.providerFields)
		provider.EstimatedBytesPerSecond = int(clampToIntSize(wireProvider.EstimatedBytesPerSecond, math.MaxInt))
		providers[i] = &provider
	}
	self.values = providers
	return nil
}

// The value within an int whose largest value is maxInt.
func clampToIntSize(value int64, maxInt int64) int64 {
	return max(-maxInt-1, min(maxInt, value))
}
