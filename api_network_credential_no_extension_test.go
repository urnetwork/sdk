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
		{"teamLeave", "POST /network/member-leave", "/network/member-leave", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*apiTeamLeaveResult]) {
				api.teamLeave(&teamDeletionConfirmation{NetworkId: credentialTestNetworkId, NetworkName: "credential-test", MemberId: credentialTestUserId}, cb)
			})
		}},
		{"teamInviteRead", "POST /network/member-invite-read", "/network/member-invite-read", sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.teamInviteRead(ctx, []byte("{}"))
			return err
		}},
		{"teamOpenInvites", "GET /network/member-invites", "/network/member-invites", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamOpenInvites(ctx, credentialTestUserId, api.captureTeamMemberSession())
			return err
		}},
		{"teamInviteRevoke", "POST /network/member-invite-revoke", "/network/member-invite-revoke", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamInviteRevoke(ctx, []byte("{}"), api.captureTeamMemberSession())
			return err
		}},
		{"teamIdpKey", "POST /network/idp-key", "/network/idp-key", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamIdpKey(ctx, []byte("{}"))
			return err
		}},
		{"teamIdpKeyUse", "POST /network/idp-key-use", "/network/idp-key-use", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamIdpKeyUse(ctx, []byte("{}"))
			return err
		}},
		// somebody signed in, or not, and never a device
		{"nameRights", "POST /names/claim", "/names/claim", sendsNetworkIfHeld, func(ctx context.Context, api *Api) error {
			_, err := (&sidecarNameFormApi{api: api}).rights(ctx, &nameApiRightsArgs{})
			return err
		}},
		{"nameReport", "POST /names/report", "/names/report", sendsNetworkIfHeld, func(ctx context.Context, api *Api) error {
			return (&sidecarNameFormApi{api: api}).report(ctx, &nameApiReportArgs{})
		}},
		{"nameCase", "POST /names/case", "/names/case", sendsNetworkIfHeld, func(ctx context.Context, api *Api) error {
			_, err := nameApiPost(ctx, api, nameRouteCase, &nameApiCaseArgs{}, &nameApiCaseResult{})
			return err
		}},
		{"nameCaseAct", "POST /names/case-act", "/names/case-act", sendsNetworkIfHeld, func(ctx context.Context, api *Api) error {
			_, err := nameApiPost(ctx, api, nameRouteCaseAct, &nameApiCaseActArgs{}, &nameApiCaseResult{})
			return err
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
	}, append(apiAgentKeyCredentialCases(), apiCredentialNoJsCases()...)...)
}
