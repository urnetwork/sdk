//go:build js

// The browser's binding (js) builds no crash reports and no Top 200 claims, so
// the api tests' tables have none of their cases there, and one of its own. Every other build but
// the iOS network extension's takes them from api_no_js_cases_test.go.
package sdk

import (
	"context"
)

func apiCredentialNoJsCases() []apiCredentialCase {
	return []apiCredentialCase{
		// the move of the network's storage as ur.io reads it (sidecar_storage_move_page_js.go)
		{"storageServedMoves", "GET /network/storage/move", "/network/storage/move", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.storageServedMoves(ctx)
			return err
		}},
	}
}

func apiMoneyOperationNoJsTestCases(ctx context.Context) []apiMoneyOperationTestCase {
	return nil
}
