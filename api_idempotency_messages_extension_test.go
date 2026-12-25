//go:build ios_extension

package sdk

// The calls of apiIdempotencyMessageTestCalls that the iOS network extension's
// binding (ios_extension) leaves out: none in that build. Every other build
// takes them from api_idempotency_messages_no_extension_test.go.
func apiIdempotencyMessageNoExtensionTestCalls() []*apiIdempotencyMessageTestCall {
	return nil
}
