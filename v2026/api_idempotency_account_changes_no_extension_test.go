//go:build !ios_extension

// The tests of api_idempotency_account_changes_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_idempotency_account_changes_test.go
// builds there.
package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The calls of apiIdempotencyAccountChangeTestCalls that the iOS network
// extension's binding (ios_extension) leaves out: the wallet disconnect.
func apiIdempotencyAccountChangeNoExtensionTestCalls(t *testing.T) []*apiIdempotencyMessageTestCall {
	return []*apiIdempotencyMessageTestCall{
		{
			name:   "wallet disconnect",
			path:   "/sn/wallet/disconnect",
			answer: `{"disconnected":true}`,
			call: func(ctx context.Context, api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*SnWalletDisconnectResult](ctx)
				api.SnWalletDisconnect("123456", callback)
				return apiIdempotencyMessageTestAwait(t, results)
			},
		},
		{
			name:   "wallet disconnect with a context",
			path:   "/sn/wallet/disconnect",
			answer: `{"disconnected":true}`,
			call: func(ctx context.Context, api *Api) error {
				_, err := api.SnWalletDisconnectSyncWithContext(ctx, "123456")
				return err
			},
		},
	}
}
