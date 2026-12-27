//go:build !ios_extension

// The tests of provider_status_provided_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of provider_status_provided_test.go
// builds there.
package sdk

import (
	"encoding/json"
	"testing"
)

// The controller publishes the network's unpaid data and each device's
// figure, and a later answer without figures clears them.
func TestProviderStatusViewControllerPublishesTheUnpaidData(t *testing.T) {
	vc, fetches, _, advance := newProviderStatusTestController(t)
	vc.Start()
	vc.step()
	result := &GetProviderStatusResult{}
	if err := json.Unmarshal([]byte(providerStatusProvidedTestJson()), result); err != nil {
		t.Fatal(err)
	}
	fetches.callback(0).Result(result, nil)
	if vc.GetProvidedEpoch() != 9 || vc.GetUnpaidByteCount() != 9007199254740993 {
		t.Fatalf("epoch %d unpaid %d", vc.GetProvidedEpoch(), vc.GetUnpaidByteCount())
	}
	if provided := vc.GetNetworkProvided(); provided == nil || provided.UsageByteCount != 9007199254743041 {
		t.Fatalf("network provided = %+v", provided)
	}
	if status := vc.GetProviderStatus(); status == nil || status.Provided == nil || status.Provided.Payout != ProviderStatusProvidedUnpaid {
		t.Fatalf("own status = %+v", status)
	}

	advance(defaultProviderStatusPollInterval)
	vc.step()
	fetches.callback(1).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 1), nil)
	if vc.GetNetworkProvided() != nil || vc.GetUnpaidByteCount() != 0 || vc.GetProvidedEpoch() != 0 {
		t.Fatal("an answer without figures kept the last ones")
	}
}

// A server that predates the figures answers none, which the controller
// reports as no settled epoch.
func TestProviderStatusViewControllerUnpaidDataWithoutFigures(t *testing.T) {
	vc, fetches, _, _ := newProviderStatusTestController(t)
	vc.Start()
	vc.step()
	fetches.callback(0).Result(newProviderStatusTestResult(t, ProviderStatusReasonNone, 1), nil)
	if vc.GetNetworkProvided() != nil || vc.GetUnpaidByteCount() != 0 || vc.GetProvidedEpoch() != 0 {
		t.Fatal("figures from a server that answered none")
	}
	if status := vc.GetProviderStatus(); status == nil || status.Provided != nil {
		t.Fatalf("own status = %+v, want no figure", status)
	}
}
