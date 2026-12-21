//go:build !ios_extension

// The tests of api_idempotency_money_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_idempotency_money_test.go
// builds there.
package sdk

import (
	"context"
)

// The calls of TestApiMoneyOperationCarriesItsOwnKey that the iOS network
// extension's binding (ios_extension) leaves out: the claim relay's Claim now
// and a Top 200 claim's top-up.
func apiMoneyOperationNoExtensionTestCases(ctx context.Context) []apiMoneyOperationTestCase {
	return []apiMoneyOperationTestCase{
		{
			path: "/sn/claim-relay/claim-now",
			call: func(api *Api) error {
				_, err := api.SnClaimRelayClaimNowSyncWithContext(ctx, &SnClaimRelayClaimNowArgs{ColdkeySs58: "synthetic-coldkey"})
				return err
			},
		},
		{
			path: "/sn/fleet/top-up",
			call: func(api *Api) error {
				_, err := api.snFleetTopUp(ctx)
				return err
			},
		},
	}
}
