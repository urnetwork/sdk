//go:build !ios_extension && !js

// The cases of the api tests' tables whose calls neither the iOS network
// extension's binding (ios_extension) nor the browser's (js) builds: crash
// reports (crash_report_view_controller.go) and Top 200 claims
// (sn_fleet_api.go). The js build takes none (api_no_js_cases_js_test.go).
package sdk

import (
	"context"
)

// The cases of apiCredentialNoExtensionCases that the js build leaves out.
func apiCredentialNoJsCases() []apiCredentialCase {
	return []apiCredentialCase{
		// a crash or hang report the user chose to send
		// (crash_report_view_controller.go): a Client route on the server
		{"sendCrashReport", "POST /client/crash-reports", "/client/crash-reports", sendsCurrent, func(ctx context.Context, api *Api) error {
			return api.sendCrashReport(ctx, []byte("{}"))
		}},
		// a device's own part of a Top 200 claim (sn_fleet_api.go), whose
		// handlers take a client token only
		{"snFleetDeviceWork", "GET /sn/fleet/device", "/sn/fleet/device", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetDeviceWork(ctx, &snFleetDeviceWorkArgs{})
			return err
		}},
		{"snFleetDeviceWorkNeedConsent", "GET /sn/fleet/device", "/sn/fleet/device", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetDeviceWork(ctx, &snFleetDeviceWorkArgs{NeedConsent: true})
			return err
		}},
		{"snFleetDeviceSignature", "POST /sn/fleet/device/signature", "/sn/fleet/device/signature", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetDeviceSignature(ctx, &snFleetDeviceSignatureArgs{})
			return err
		}},
		{"snFleetDeviceBinding", "GET /sn/fleet/device/binding", "/sn/fleet/device/binding", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetDeviceBinding(ctx)
			return err
		}},
		{"snFleetDeviceLeave", "POST /sn/fleet/device/leave", "/sn/fleet/device/leave", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetDeviceLeave(ctx, &snFleetDeviceLeaveArgs{})
			return err
		}},
		// the network's own part of a Top 200 claim (sn_fleet_api.go)
		{"snFleetClaimStatus", "GET /sn/fleet/claim", "/sn/fleet/claim", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetClaimStatus(ctx)
			return err
		}},
		{"snFleetAuthorize", "POST /sn/fleet/authorization", "/sn/fleet/authorization", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetAuthorize(ctx, &snFleetAuthorizationArgs{})
			return err
		}},
		{"snFleetHotkeySignatures", "POST /sn/fleet/hotkey-signatures", "/sn/fleet/hotkey-signatures", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetHotkeySignatures(ctx, &snFleetHotkeySignaturesArgs{})
			return err
		}},
		{"snFleetTopUp", "POST /sn/fleet/top-up", "/sn/fleet/top-up", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetTopUp(ctx)
			return err
		}},
	}
}

// The call of apiMoneyOperationNoExtensionTestCases that the js build leaves
// out: a Top 200 claim's top-up.
func apiMoneyOperationNoJsTestCases(ctx context.Context) []apiMoneyOperationTestCase {
	return []apiMoneyOperationTestCase{
		{
			path: "/sn/fleet/top-up",
			call: func(api *Api) error {
				_, err := api.snFleetTopUp(ctx)
				return err
			},
		},
	}
}
