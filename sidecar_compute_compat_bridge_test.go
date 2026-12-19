//go:build !ios_extension && !sidecar_http && !js

// Exercise the private fake daemon from external SDK tests without exporting production hooks.
package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// Supply a pre-tier peer and verify that no legacy billing action reaches it.
func NewLegacyComputeForTest(t *testing.T, mayBuy bool, salesOpen bool) (*SidecarCompute, func()) {
	t.Helper()
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeBalance:  testComputeBalance(mayBuy, salesOpen),
		"compute.packs":                     map[string]any{"packs": []any{map[string]int{"credits": 25}}},
		"compute.auto_renew.set":            &sidecar.ComputeAutoRenew{},
		sidecarControlMethodComputeCheckout: &sidecar.ComputeCheckout{Url: "https://checkout.example/test"},
	})
	client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})

	return client, func() {
		t.Helper()
		testComputeLegacyCheckoutRefused(t, client)
		calls := daemon.taken()
		if len(calls) == 0 {
			t.Fatal("missing membership read")
		}
		for _, call := range calls {
			if call.method != sidecarControlMethodComputeTiers || call.confirmed {
				t.Fatal("legacy peer received a billing action")
			}
		}
	}
}

// Count only unconfirmed tier reads. Any other call fails the test.
func NewRefusingComputeForTest(t *testing.T) (*SidecarCompute, func() int) {
	t.Helper()
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeTiers: &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: "not_built"}},
	})
	client := newSidecarCompute(&sidecarComputeArgs{remote: daemon})

	return client, func() int {
		t.Helper()
		calls := daemon.taken()
		for _, call := range calls {
			if call.method != sidecarControlMethodComputeTiers || call.confirmed {
				t.Fatalf("unexpected call %s, confirmed %v", call.method, call.confirmed)
			}
		}
		return len(calls)
	}
}
