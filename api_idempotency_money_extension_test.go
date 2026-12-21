//go:build ios_extension

package sdk

import "context"

// The calls of TestApiMoneyOperationCarriesItsOwnKey that the iOS network
// extension's binding (ios_extension) leaves out: none in that build. Every
// other build takes them from api_idempotency_money_no_extension_test.go.
func apiMoneyOperationNoExtensionTestCases(ctx context.Context) []apiMoneyOperationTestCase {
	return nil
}
