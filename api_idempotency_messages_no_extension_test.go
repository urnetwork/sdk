//go:build !ios_extension

// The tests of api_idempotency_messages_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_idempotency_messages_test.go
// builds there.
package sdk

import (
	"context"
)

// The calls of apiIdempotencyMessageTestCalls that the iOS network extension's
// binding (ios_extension) leaves out: the disconnect code.
func apiIdempotencyMessageNoExtensionTestCalls() []*apiIdempotencyMessageTestCall {
	return []*apiIdempotencyMessageTestCall{
		{
			name:   "disconnect code",
			path:   "/sn/wallet/disconnect-code",
			answer: `{"sent_to":["s…@example.com"],"expires_at_millis":1791244800000}`,
			call: func(ctx context.Context, api *Api) error {
				_, err := api.SnWalletDisconnectCodeSyncWithContext(ctx)
				return err
			},
		},
	}
}
