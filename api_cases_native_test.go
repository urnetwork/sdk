//go:build !ios_extension && !js

// These tables follow the build tags of the crash reporter and fleet client.
// The same credential and retry checks exercise them as every shared route.
package sdk

import "context"

const apiTestsIncludeNativeCalls = true

var nativeApiCredentialCases = []apiCredentialCase{
	// a crash or hang report the user chose to send
	// (crash_report_view_controller.go): a Client route on the server
	{name: "sendCrashReport", route: "POST /client/crash-reports", path: "/client/crash-reports", sends: sendsCurrent, call: func(ctx context.Context, api *Api) error {
		return api.sendCrashReport(ctx, []byte("{}"))
	}},
	// a device's own part of a Top 200 claim (sn_fleet_api.go), whose
	// handlers take a client token only
	{name: "snFleetDeviceWork", route: "GET /sn/fleet/device", path: "/sn/fleet/device", sends: sendsCurrent, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetDeviceWork(ctx, false)
		return err
	}},
	{name: "snFleetDeviceWorkNeedConsent", route: "GET /sn/fleet/device", path: "/sn/fleet/device", sends: sendsCurrent, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetDeviceWork(ctx, true)
		return err
	}},
	{name: "snFleetDeviceSignature", route: "POST /sn/fleet/device/signature", path: "/sn/fleet/device/signature", sends: sendsCurrent, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetDeviceSignature(ctx, &snFleetDeviceSignatureArgs{})
		return err
	}},
	{name: "snFleetDeviceBinding", route: "GET /sn/fleet/device/binding", path: "/sn/fleet/device/binding", sends: sendsCurrent, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetDeviceBinding(ctx)
		return err
	}},
	{name: "snFleetDeviceLeave", route: "POST /sn/fleet/device/leave", path: "/sn/fleet/device/leave", sends: sendsCurrent, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetDeviceLeave(ctx, &snFleetDeviceLeaveArgs{})
		return err
	}},
	// the network's own part of a Top 200 claim (sn_fleet_api.go)
	{name: "snFleetClaimStatus", route: "GET /sn/fleet/claim", path: "/sn/fleet/claim", sends: sendsNetwork, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetClaimStatus(ctx)
		return err
	}},
	{name: "snFleetAuthorize", route: "POST /sn/fleet/authorization", path: "/sn/fleet/authorization", sends: sendsNetwork, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetAuthorize(ctx, &snFleetAuthorizationArgs{})
		return err
	}},
	{name: "snFleetHotkeySignatures", route: "POST /sn/fleet/hotkey-signatures", path: "/sn/fleet/hotkey-signatures", sends: sendsNetwork, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetHotkeySignatures(ctx, &snFleetHotkeySignaturesArgs{})
		return err
	}},
	{name: "snFleetTopUp", route: "POST /sn/fleet/top-up", path: "/sn/fleet/top-up", sends: sendsNetwork, call: func(ctx context.Context, api *Api) error {
		_, err := api.snFleetTopUp(ctx)
		return err
	}},
}

var nativeApiMoneyCases = []apiMoneyCase{
	{
		path: "/sn/fleet/top-up",
		call: func(api *Api) error {
			_, err := api.snFleetTopUp(context.Background())
			return err
		},
	},
}
