//go:build ios_extension

package sdk

import "testing"

// The calls of apiIdempotencyAccountChangeTestCalls that the iOS network
// extension's binding (ios_extension) leaves out: none in that build. Every
// other build takes them from
// api_idempotency_account_changes_no_extension_test.go.
func apiIdempotencyAccountChangeNoExtensionTestCalls(t *testing.T) []*apiIdempotencyMessageTestCall {
	return nil
}
