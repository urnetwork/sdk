package sdk

import (
	"testing"
)

// A region change alone applies in place.
func TestOnlyInPlaceValuesChangedIncludesIngressCountry(t *testing.T) {
	key := NewNetworkSpaceKey("space.example", "main")
	previous := NetworkSpaceValues{ApiUrl: "https://api.space.example"}
	next := previous
	next.IngressCountryCode = "cn"
	if !onlyInPlaceValuesChanged(key, &previous, &next) {
		t.Fatal("a region change alone must apply in place")
	}
	unknown := previous
	unknown.IngressCountryCode = "us"
	if inPlaceValuesChanged(key, &previous, &unknown) {
		t.Fatal("an unknown region is undisclosed, no change")
	}
}
