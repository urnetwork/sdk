//go:build js

// The browser's binding (js) builds no crash reports and no Top 200 claims, so
// the api tests' tables have none of their cases there. Every other build but
// the iOS network extension's takes them from api_no_js_cases_test.go.
package sdk

import (
	"context"
)

func apiCredentialNoJsCases() []apiCredentialCase {
	return nil
}

func apiMoneyOperationNoJsTestCases(ctx context.Context) []apiMoneyOperationTestCase {
	return nil
}
