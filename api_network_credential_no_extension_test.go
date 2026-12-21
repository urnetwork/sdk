//go:build !ios_extension

// The tests of api_network_credential_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_network_credential_test.go
// builds there.
package sdk

import (
	"context"

	"github.com/urnetwork/connect"
)

// The cases of apiCredentialCases whose calls the iOS network extension's
// binding (ios_extension) leaves out: crash reports, the Protocol leaderboard,
// Top 200 claims, the claim relay and the payout wallet disconnect.
func apiCredentialNoExtensionCases() []apiCredentialCase {
	// the agent key calls' cases are with their tests
	// (api_agent_key_calls_test.go)
	return append([]apiCredentialCase{
		// a crash or hang report the user chose to send
		// (crash_report_view_controller.go): a Client route on the server
		{"sendCrashReport", "POST /client/crash-reports", "/client/crash-reports", sendsCurrent, func(ctx context.Context, api *Api) error {
			return api.sendCrashReport(ctx, []byte("{}"))
		}},
		// the Protocol leaderboard: public with optional auth, and the
		// caller's detail
		{"SnTop", "GET /sn/top", "/sn/top", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnTopResult]) {
				api.SnTop(&SnTopArgs{Limit: 50, Filter: SnTopFilterAll}, cb)
			})
		}},
		{"SnTopMe", "GET /sn/top/me", "/sn/top/me", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnTopMeResult]) { api.SnTopMe(cb) })
		}},
		// a device's own part of a Top 200 claim (sn_fleet_api.go), whose
		// handlers take a client token only
		{"snFleetDeviceWork", "GET /sn/fleet/device", "/sn/fleet/device", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetDeviceWork(ctx, false)
			return err
		}},
		{"snFleetDeviceWorkNeedConsent", "GET /sn/fleet/device", "/sn/fleet/device", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.snFleetDeviceWork(ctx, true)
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
		// the claim relay (sn_claim_relay.go): the network's coldkeys, which
		// its claims only ever pay. The apps show it and tap Claim now on a
		// device
		{"SnClaimRelay", "GET /sn/claim-relay", "/sn/claim-relay", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnClaimRelayResult]) { api.SnClaimRelay(cb) })
		}},
		{"SnClaimRelaySyncWithContext", "GET /sn/claim-relay", "/sn/claim-relay", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.SnClaimRelaySyncWithContext(ctx)
			return err
		}},
		{"SnClaimRelayClaimNow", "POST /sn/claim-relay/claim-now", "/sn/claim-relay/claim-now", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnClaimRelayClaimNowResult]) {
				api.SnClaimRelayClaimNow(&SnClaimRelayClaimNowArgs{}, cb)
			})
		}},
		{"SnClaimRelayClaimNowSyncWithContext", "POST /sn/claim-relay/claim-now", "/sn/claim-relay/claim-now", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.SnClaimRelayClaimNowSyncWithContext(ctx, &SnClaimRelayClaimNowArgs{})
			return err
		}},
		// the payout wallet disconnect (api_sn_wallet_disconnect.go): network
		// credential only
		{"SnWalletDisconnectCode", "POST /sn/wallet/disconnect-code", "/sn/wallet/disconnect-code", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnWalletDisconnectCodeResult]) { api.SnWalletDisconnectCode(cb) })
		}},
		{"SnWalletDisconnectCodeSyncWithContext", "POST /sn/wallet/disconnect-code", "/sn/wallet/disconnect-code", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.SnWalletDisconnectCodeSyncWithContext(ctx)
			return err
		}},
		{"SnWalletDisconnect", "POST /sn/wallet/disconnect", "/sn/wallet/disconnect", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnWalletDisconnectResult]) { api.SnWalletDisconnect("123456", cb) })
		}},
		{"SnWalletDisconnectSyncWithContext", "POST /sn/wallet/disconnect", "/sn/wallet/disconnect", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.SnWalletDisconnectSyncWithContext(ctx, "123456")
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
	}, apiAgentKeyCredentialCases()...)
}
