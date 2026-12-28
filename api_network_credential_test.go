package sdk

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

// The SDK's API call map (AUTHZ-CLIENT.md): every call, the route it requests,
// and the credential the request carries while a device holds its client token
// beside the network credential. A route of the App admin or Network only class
// (server api/route_authz.go) carries the network credential. Every other route
// carries the API's current credential, the device's client token, unless the
// call sends none or names its own.

type sentCredential int

const (
	// the API's current credential: the device's client token
	sendsCurrent sentCredential = iota
	// the network credential
	sendsNetwork
	// no credential
	sendsNone
	// the credential the caller passed (credentialTestExplicitByJwt)
	sendsExplicit
	// the network credential when the API holds one, else none: never the
	// client token (apiSessionRenewingRoutes)
	sendsNetworkIfHeld
	// the captured member's own sign-in, on a route that takes any credential
	// and answers by who asks: never the client token, and refused without a
	// sign-in as an admin call is
	sendsSignIn
)

type apiCredentialCase struct {
	name string
	// the route as route_authz.go keys it, with the path as the SDK formats it
	route string
	// the path of the request the call sends
	path  string
	sends sentCredential
	call  func(ctx context.Context, api *Api) error
}

// Runs one asynchronous API call and returns its callback error.
func awaitApiCall[R any](start func(callback connect.ApiCallback[R])) error {
	done := make(chan error, 1)
	start(connect.NewApiCallback[R](func(result R, err error) {
		done <- err
	}))
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		return errors.New("the api call did not complete")
	}
}

func credentialTestRegistrationArgs() *RegisterNetworkClientArgs {
	return &RegisterNetworkClientArgs{
		Schema:            NetworkClientRegistrationSchema,
		RegistrationId:    strings.Repeat("1", 64),
		ScopeSha256:       strings.Repeat("2", 64),
		DeviceDescription: "credential test",
	}
}

type recordedApiRequest struct {
	method string
	path   string
	// the bearer, or "" for none
	byJwt string
}

// An API on a local server that records the credential of every request.
func newCredentialRecordingApi(t *testing.T) (context.Context, *Api, chan recordedApiRequest) {
	t.Helper()
	requests := make(chan recordedApiRequest, 64)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- recordedApiRequest{
			method: r.Method,
			path:   r.URL.Path,
			byJwt:  strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	ctx, api := newTestApi(t, handler)
	return ctx, api, requests
}

// The request a completed call sent. The handler records a request before it
// answers, so a completed call's request is already in the channel.
func takeRecordedRequest(t *testing.T, requests chan recordedApiRequest) (recordedApiRequest, bool) {
	t.Helper()
	select {
	case request := <-requests:
		return request, true
	default:
		return recordedApiRequest{}, false
	}
}

// the network's sign-in token: no client_id
func credentialTestNetworkJwt(t *testing.T, networkId string) string {
	return credentialTestJwt(t, gojwt.MapClaims{
		"network_id":   networkId,
		"user_id":      credentialTestUserId,
		"network_name": "credential-test",
	})
}

// a device's client token. The marker tells refreshed tokens apart.
func credentialTestClientJwt(t *testing.T, networkId string, marker string) string {
	return credentialTestJwt(t, gojwt.MapClaims{
		"network_id":   networkId,
		"user_id":      credentialTestUserId,
		"network_name": "credential-test",
		"client_id":    credentialTestClientId,
		"device_id":    credentialTestDeviceId,
		"marker":       marker,
	})
}

// Installs a device's client token the way DeviceLocal and DeviceRemote do:
// prepare under the auth locks, then publish the device as the owner.
func installTestDeviceByJwt(t *testing.T, api *Api, localState *LocalState, clientJwt string, instanceId *Id) *deviceAuthPublicationGate {
	t.Helper()
	owner := newDeviceAuthPublicationGate()
	prepared, err := api.prepareDeviceAuth(localState, clientJwt, instanceId, time.Now(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.setDeviceByJwt(prepared, owner, connect.DefaultLogger()); err != nil {
		t.Fatal(err)
	}
	return owner
}

func (self sentCredential) byJwt(networkJwt string, currentJwt string) string {
	switch self {
	case sendsNetwork, sendsNetworkIfHeld, sendsSignIn:
		return networkJwt
	case sendsCurrent:
		return currentJwt
	case sendsExplicit:
		return credentialTestExplicitByJwt
	default:
		return ""
	}
}

// With no credential at all an admin call is refused too, rather than sent
// without one.
func TestAdminCallsAreRefusedWithoutAnyCredential(t *testing.T) {
	_, api, requests := newCredentialRecordingApi(t)
	connect.AssertEqual(t, api.HasNetworkCredential(), false)
	err := awaitApiCall(func(cb connect.ApiCallback[*NetworkDeleteResult]) { api.NetworkDelete(cb) })
	if !errors.Is(err, ErrNetworkCredentialRequired) {
		t.Fatalf("err = %v, want ErrNetworkCredentialRequired", err)
	}
	if request, sent := takeRecordedRequest(t, requests); sent {
		t.Fatalf("an admin request was sent with no credential: %+v", request)
	}
}

// An API that holds only the network credential (a sign-in before the device
// starts, an account page, a backend) sends it on every route, as before.
func TestNetworkCredentialAloneIsSentOnEveryRoute(t *testing.T) {
	ctx, api, requests := newCredentialRecordingApi(t)
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(networkJwt)
	for _, call := range []func() error{
		func() error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkDeleteResult]) { api.NetworkDelete(cb) })
		},
		func() error {
			return awaitApiCall(func(cb connect.ApiCallback[*SubscriptionBalanceResult]) { api.SubscriptionBalance(cb) })
		},
		func() error {
			_, err := api.AuthNetworkClientSyncWithContext(ctx, &AuthNetworkClientArgs{})
			return err
		},
	} {
		_ = call()
		request, ok := takeRecordedRequest(t, requests)
		if !ok {
			t.Fatal("no request was sent")
		}
		connect.AssertEqual(t, request.byJwt, networkJwt)
	}
}

// An API key is a network credential: kept beside the device's client token
// and sent on the admin routes.
func TestApiKeyIsKeptAsTheNetworkCredential(t *testing.T) {
	_, api, requests := newCredentialRecordingApi(t)
	apiKey := apiKeyPrefix + "credential-test-key"
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	api.SetByJwt(apiKey)
	installTestDeviceByJwt(t, api, nil, clientJwt, nil)

	_ = awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) { api.GetNetworkClients(cb) })
	request, ok := takeRecordedRequest(t, requests)
	if !ok {
		t.Fatal("no request was sent")
	}
	connect.AssertEqual(t, request.byJwt, apiKey)
}

// An add-sign-in's verify (POST /auth/verify) renews the sign-in's session
// when it carries the sign-in: the server reads the optional bearer
// (2026-11-18), where one sent with the device's client token, or none, had a
// session signed in that nothing used, counted against the account's cap. So
// the verify carries the network credential the API holds, and otherwise
// none: never a client token, which is not the account's sign-in. A sign-in's
// own verify, signed out, carries nothing.
func TestAuthVerifyCarriesTheSignInItRenewsNeverAClientToken(t *testing.T) {
	verify := func(api *Api) error {
		return awaitApiCall(func(cb connect.ApiCallback[*AuthVerifyResult]) {
			api.AuthVerify(&AuthVerifyArgs{UserAuth: "person@example.com", VerifyCode: "123456"}, cb)
		})
	}
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")

	for _, c := range []struct {
		name  string
		setup func(api *Api)
		want  string
	}{
		{"a device with the account's sign-in", func(api *Api) {
			api.SetByJwt(networkJwt)
			installTestDeviceByJwt(t, api, nil, clientJwt, nil)
		}, networkJwt},
		{"the account's sign-in alone", func(api *Api) { api.SetByJwt(networkJwt) }, networkJwt},
		{"a device without the account's sign-in", func(api *Api) {
			installTestDeviceByJwt(t, api, nil, clientJwt, nil)
		}, ""},
		{"signed out", func(api *Api) {}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, api, requests := newCredentialRecordingApi(t)
			c.setup(api)
			if err := verify(api); err != nil {
				t.Fatal(err)
			}
			request, ok := takeRecordedRequest(t, requests)
			if !ok {
				t.Fatal("no request was sent")
			}
			connect.AssertEqual(t, request.path, "/auth/verify")
			connect.AssertEqual(t, request.byJwt, c.want)
		})
	}
}

func apiCredentialCases() []apiCredentialCase {
	keyClientId, err := ParseId(credentialTestKeyClientId)
	if err != nil {
		panic(err)
	}
	return append([]apiCredentialCase{
		// sign-in and public routes
		{"AuthLogin", "POST /auth/login", "/auth/login", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthLoginResult]) { api.AuthLogin(&AuthLoginArgs{}, cb) })
		}},
		{"AuthWalletChallenge", "POST /auth/wallet-challenge", "/auth/wallet-challenge", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthWalletChallengeResult]) {
				api.AuthWalletChallenge(&AuthWalletChallengeArgs{}, cb)
			})
		}},
		{"AuthWalletChallengeSyncWithContext", "POST /auth/wallet-challenge", "/auth/wallet-challenge", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.AuthWalletChallengeSyncWithContext(ctx, &AuthWalletChallengeArgs{})
			return err
		}},
		{"AuthLoginWithPassword", "POST /auth/login-with-password", "/auth/login-with-password", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthLoginWithPasswordResult]) {
				api.AuthLoginWithPassword(&AuthLoginWithPasswordArgs{}, cb)
			})
		}},
		{"AuthLoginWithPasswordSyncWithContext", "POST /auth/login-with-password", "/auth/login-with-password", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.AuthLoginWithPasswordSyncWithContext(ctx, &AuthLoginWithPasswordArgs{})
			return err
		}},
		{"AuthVerify", "POST /auth/verify", "/auth/verify", sendsNetworkIfHeld, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthVerifyResult]) { api.AuthVerify(&AuthVerifyArgs{}, cb) })
		}},
		{"AuthPasswordReset", "POST /auth/password-reset", "/auth/password-reset", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthPasswordResetResult]) {
				api.AuthPasswordReset(&AuthPasswordResetArgs{}, cb)
			})
		}},
		{"AuthVerifySend", "POST /auth/verify-send", "/auth/verify-send", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthVerifySendResult]) {
				api.AuthVerifySend(&AuthVerifySendArgs{}, cb)
			})
		}},
		{"GetSignInMethods", "GET /auth/sign-in-methods", "/auth/sign-in-methods", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SignInMethodsResult]) { api.GetSignInMethods(cb) })
		}},
		{"NetworkCheck", "POST /auth/network-check", "/auth/network-check", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkCheckResult]) { api.NetworkCheck(&NetworkCheckArgs{}, cb) })
		}},
		{"NetworkCreate", "POST /auth/network-create", "/auth/network-create", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkCreateResult]) { api.NetworkCreate(&NetworkCreateArgs{}, cb) })
		}},
		{"AuthCodeLogin", "POST /auth/code-login", "/auth/code-login", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthCodeLoginResult]) { api.AuthCodeLogin(&AuthCodeLoginArgs{}, cb) })
		}},
		{"AuthCodeLoginSyncWithContext", "POST /auth/code-login", "/auth/code-login", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.AuthCodeLoginSyncWithContext(ctx, &AuthCodeLoginArgs{})
			return err
		}},
		{"GetProviderLocations", "GET /network/provider-locations", "/network/provider-locations", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*FindLocationsResult]) { api.GetProviderLocations(cb) })
		}},
		{"FindProviderLocations", "POST /network/find-provider-locations", "/network/find-provider-locations", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*FindLocationsResult]) {
				api.FindProviderLocations(&FindLocationsArgs{}, cb)
			})
		}},
		// public on the server (route_authz.go: an aggregate of carriers with at
		// least five providers in a location), as the provider location routes
		{"FindProviderCarriers", "POST /network/find-provider-carriers", "/network/find-provider-carriers", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*FindProviderCarriersResult]) {
				api.FindProviderCarriers(&FindProviderCarriersArgs{}, cb)
			})
		}},
		{"FindProviders2", "POST /network/find-providers2", "/network/find-providers2", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*FindProviders2Result]) {
				api.FindProviders2(&FindProviders2Args{}, cb)
			})
		}},
		{"FindProviders2SyncWithContext", "POST /network/find-providers2", "/network/find-providers2", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.FindProviders2SyncWithContext(ctx, &FindProviders2Args{})
			return err
		}},
		{"ValidateReferralCode", "POST /referral-code/validate", "/referral-code/validate", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ValidateReferralCodeResult]) {
				api.ValidateReferralCode(&ValidateReferralCodeArgs{}, cb)
			})
		}},
		{"GetPointsLeaderboard", "POST /stats/points-leaderboard", "/stats/points-leaderboard", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*PointsLeaderboardResult]) {
				api.GetPointsLeaderboard(&GetPointsLeaderboardArgs{}, cb)
			})
		}},
		{"OnboardingClick", "POST /onboarding/click", "/onboarding/click", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*OnboardingClickResult]) {
				api.OnboardingClick(&OnboardingClickArgs{}, cb)
			})
		}},
		{"OnboardingFeedbackToken", "GET /onboarding/feedback/%s", "/onboarding/feedback/token-1", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*OnboardingFeedbackTokenResult]) {
				api.OnboardingFeedbackToken("token-1", 0, "", cb)
			})
		}},
		{"SnEpoch", "GET /sn/epoch", "/sn/epoch", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnEpochResult]) { api.SnEpoch(cb) })
		}},
		{"SnEpochSyncWithContext", "GET /sn/epoch", "/sn/epoch", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.SnEpochSyncWithContext(ctx)
			return err
		}},
		{"GetClientKeySyncWithContext", "GET /key/%s", "/key/" + credentialTestKeyClientId, sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.GetClientKeySyncWithContext(ctx, &GetClientKeyArgs{ClientId: keyClientId})
			return err
		}},
		{"VerifyKeysSyncWithContext", "GET /verify/keys", "/verify/keys", sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.VerifyKeysSyncWithContext(ctx)
			return err
		}},
		{"SnValidateWallet", "POST /sn/wallet/validate", "/sn/wallet/validate", sendsNone, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnValidateWalletResult]) { api.SnValidateWallet("coldkey", cb) })
		}},
		{"SnValidateWalletSyncWithContext", "POST /sn/wallet/validate", "/sn/wallet/validate", sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.SnValidateWalletSyncWithContext(ctx, "coldkey")
			return err
		}},
		// the compute model routes, public, which read no credential and are sent none (CSRV-M11-01)
		{"ComputeModelIndex", "GET /compute/models/%s/index", "/compute/models/" + credentialTestModelSha256 + "/index", sendsNone, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[[]byte]) { api.ComputeModelIndex(credentialTestModelSha256, cb) })
		}},
		{"ComputeModelIndexSyncWithContext", "GET /compute/models/%s/index", "/compute/models/" + credentialTestModelSha256 + "/index", sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeModelIndexSyncWithContext(ctx, credentialTestModelSha256)
			return err
		}},
		{"ComputeModelChunk", "GET /compute/models/%s/chunks/%d", "/compute/models/" + credentialTestModelSha256 + "/chunks/3", sendsNone, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[[]byte]) { api.ComputeModelChunk(credentialTestModelSha256, 3, cb) })
		}},
		{"ComputeModelChunkSyncWithContext", "GET /compute/models/%s/chunks/%d", "/compute/models/" + credentialTestModelSha256 + "/chunks/3", sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeModelChunkSyncWithContext(ctx, credentialTestModelSha256, 3)
			return err
		}},
		// the api compute routes, a sidecar's or the network credential's, Client in the route table (CSRV-M12-04)
		{"ComputeBalance", "GET /compute/balance", "/compute/balance", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputeBalance(cb) })
		}},
		{"ComputeBalanceSyncWithContext", "GET /compute/balance", "/compute/balance", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeBalanceSyncWithContext(ctx)
			return err
		}},
		// computeSignInFor's read of whether api takes the owner's sign-in, sent with the refused client token
		{"computeSignInFor", "GET /compute/tiers", "/compute/tiers", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.getHttpGetRaw()(ctx, api.apiUrl+"/compute/tiers", api.GetByJwt())
			return err
		}},
		{"ComputeCheckout", "POST /compute/checkout", "/compute/checkout", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) {
				api.ComputeCheckout(&ComputeApiArgs{Json: `{"credits":10}`}, cb)
			})
		}},
		{"ComputeCheckoutSyncWithContext", "POST /compute/checkout", "/compute/checkout", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeCheckoutSyncWithContext(ctx, &ComputeApiArgs{Json: `{"credits":10}`})
			return err
		}},
		{"ComputePaygo", "GET /compute/paygo", "/compute/paygo", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputePaygo(cb) })
		}},
		{"ComputePaygoSyncWithContext", "GET /compute/paygo", "/compute/paygo", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputePaygoSyncWithContext(ctx)
			return err
		}},
		{"ComputeCharges", "GET /compute/charges", "/compute/charges", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputeCharges("", cb) })
		}},
		{"ComputeChargesSyncWithContext", "GET /compute/charges", "/compute/charges", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeChargesSyncWithContext(ctx, "next")
			return err
		}},
		{"ComputeStatement", "GET /compute/statement", "/compute/statement", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputeStatement("2026-11", cb) })
		}},
		{"ComputeStatementSyncWithContext", "GET /compute/statement", "/compute/statement", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeStatementSyncWithContext(ctx, "2026-11")
			return err
		}},
		{"ComputeSpend", "GET /compute/spend", "/compute/spend", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputeSpend("model", cb) })
		}},
		{"ComputeSpendSyncWithContext", "GET /compute/spend", "/compute/spend", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeSpendSyncWithContext(ctx, "")
			return err
		}},
		{"ComputeRefund", "POST /compute/refund", "/compute/refund", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputeRefund(&ComputeApiArgs{}, cb) })
		}},
		{"ComputeRefundSyncWithContext", "POST /compute/refund", "/compute/refund", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeRefundSyncWithContext(ctx, &ComputeApiArgs{})
			return err
		}},
		{"ComputePromoRedeem", "POST /compute/promo/redeem", "/compute/promo/redeem", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputePromoRedeem(&ComputeApiArgs{}, cb) })
		}},
		{"ComputePromoRedeemSyncWithContext", "POST /compute/promo/redeem", "/compute/promo/redeem", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputePromoRedeemSyncWithContext(ctx, &ComputeApiArgs{})
			return err
		}},
		{"ComputeTerms", "GET /compute/terms", "/compute/terms", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputeTerms(cb) })
		}},
		{"ComputeTermsSyncWithContext", "GET /compute/terms", "/compute/terms", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeTermsSyncWithContext(ctx)
			return err
		}},
		{"ComputeAcceptTerms", "POST /compute/terms", "/compute/terms", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ComputeApiResult]) { api.ComputeAcceptTerms(&ComputeApiArgs{}, cb) })
		}},
		{"ComputeAcceptTermsSyncWithContext", "POST /compute/terms", "/compute/terms", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.ComputeAcceptTermsSyncWithContext(ctx, &ComputeApiArgs{})
			return err
		}},

		// client routes: the caller's own client, what every installation
		// shows, or something the caller pays for
		{"RefreshJwt", "GET /auth/refresh", "/auth/refresh", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RefreshJwtResult]) { api.RefreshJwt(cb) })
		}},
		{"GetLeaderboard", "POST /stats/leaderboard", "/stats/leaderboard", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*LeaderboardResult]) { api.GetLeaderboard(&GetLeaderboardArgs{}, cb) })
		}},
		{"WalletValidateAddress", "POST /wallet/validate-address", "/wallet/validate-address", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*WalletValidateAddressResult]) {
				api.WalletValidateAddress(&WalletValidateAddressArgs{}, cb)
			})
		}},
		{"SubscriptionDetails", "GET /subscription/details", "/subscription/details", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SubscriptionDetailsResult]) {
				api.SubscriptionDetails(SubscriptionDetailsCallback(cb))
			})
		}},
		{"SubscriptionBalance", "GET /subscription/balance", "/subscription/balance", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SubscriptionBalanceResult]) { api.SubscriptionBalance(cb) })
		}},
		{"SubscriptionBalanceForStorefront", "GET /subscription/balance", "/subscription/balance", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SubscriptionBalanceResult]) {
				api.SubscriptionBalanceForStorefront("US", cb)
			})
		}},
		{"SubscriptionCreatePaymentId", "POST /subscription/create-payment-id", "/subscription/create-payment-id", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SubscriptionCreatePaymentIdResult]) {
				api.SubscriptionCreatePaymentId(&SubscriptionCreatePaymentIdArgs{}, cb)
			})
		}},
		{"GetNetworkReferralCode", "GET /account/referral-code", "/account/referral-code", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetNetworkReferralCodeResult]) { api.GetNetworkReferralCode(cb) })
		}},
		{"GetReferralNetwork", "GET /account/referral-network", "/account/referral-network", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetReferralNetworkResult]) { api.GetReferralNetwork(cb) })
		}},
		{"SendFeedback", "POST /feedback/send-feedback", "/feedback/send-feedback", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*FeedbackSendResult]) { api.SendFeedback(&FeedbackSendArgs{}, cb) })
		}},
		{"postLogsZip", "POST /log/%s/upload", "/log/feedback-1/upload", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*UploadLogsResult]) {
				api.postLogsZip("feedback-1", strings.NewReader("logs"), nil, cb)
			})
		}},
		{"AccountPreferencesGet", "GET /preferences", "/preferences", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AccountPreferencesGetResult]) { api.AccountPreferencesGet(cb) })
		}},
		{"GetTransferStats", "GET /transfer/stats", "/transfer/stats", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*TransferStatsResult]) { api.GetTransferStats(cb) })
		}},
		{"GetNetworkLeaderboardRanking", "GET /network/ranking", "/network/ranking", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetNetworkRankingResult]) { api.GetNetworkLeaderboardRanking(cb) })
		}},
		{"GetAccountPoints", "GET /account/points", "/account/points", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AccountPointsResult]) { api.GetAccountPoints(cb) })
		}},
		{"GetNetworkBlockedLocations", "GET /network/blocked-locations", "/network/blocked-locations", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetNetworkBlockedLocationsResult]) {
				api.GetNetworkBlockedLocations(cb)
			})
		}},
		{"GetNetworkReliability", "GET /network/reliability", "/network/reliability", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetNetworkReliabilityResult]) { api.GetNetworkReliability(cb) })
		}},
		{"GetProviderStatus", "GET /network/provider-status", "/network/provider-status", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetProviderStatusResult]) { api.GetProviderStatus(cb) })
		}},
		{"CreateSolanaPaymentIntent", "POST /solana/payment-intent", "/solana/payment-intent", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SolanaPaymentIntentResult]) {
				api.CreateSolanaPaymentIntent(&SolanaPaymentIntentArgs{}, cb)
			})
		}},
		// crypto invoices: only the signed-in intent carries a credential; the
		// public routes carry none, so a code bought without a sign-in never
		// arrives with the device's network
		{"GetCryptoPaymentAssets", "GET /pay/crypto/assets", "/pay/crypto/assets", sendsNone, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CryptoPaymentAssetsResult]) { api.GetCryptoPaymentAssets(cb) })
		}},
		{"CreateCryptoPaymentIntent", "POST /pay/crypto/intent", "/pay/crypto/intent", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CryptoPaymentIntentResult]) {
				api.CreateCryptoPaymentIntent(&CreateCryptoPaymentIntentArgs{}, cb)
			})
		}},
		{"CreateDataCryptoPaymentIntent", "POST /pay/data/crypto-intent", "/pay/data/crypto-intent", sendsNone, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CryptoPaymentIntentResult]) {
				api.CreateDataCryptoPaymentIntent(&CreateDataCryptoPaymentIntentArgs{}, cb)
			})
		}},
		{"GetCryptoPaymentStatus", "POST /pay/crypto/status", "/pay/crypto/status", sendsNone, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CryptoPaymentStatusResult]) {
				api.GetCryptoPaymentStatus(&CryptoPaymentStatusArgs{}, cb)
			})
		}},
		{"RequoteCryptoPayment", "POST /pay/crypto/requote", "/pay/crypto/requote", sendsNone, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CryptoPaymentIntentResult]) {
				api.RequoteCryptoPayment(&CryptoPaymentStatusArgs{}, cb)
			})
		}},
		{"CreateStripePaymentIntent", "POST /stripe/payment-intent", "/stripe/payment-intent", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*StripeCreatePaymentIntentResult]) {
				api.CreateStripePaymentIntent(&StripeCreatePaymentIntentArgs{}, cb)
			})
		}},
		{"CreateStripeCheckoutSession", "POST /stripe/create-checkout-session", "/stripe/create-checkout-session", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*StripeCreateCheckoutSessionResult]) {
				api.CreateStripeCheckoutSession(&StripeCreateCheckoutSessionArgs{}, cb)
			})
		}},
		{"RedeemBalanceCode", "POST /subscription/redeem-balance-code", "/subscription/redeem-balance-code", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RedeemBalanceCodeResult]) {
				api.RedeemBalanceCode(&RedeemBalanceCodeArgs{}, cb)
			})
		}},
		{"CheckBalanceCode", "POST /subscription/check-balance-code", "/subscription/check-balance-code", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CheckBalanceCodeResult]) {
				api.CheckBalanceCode(&CheckBalanceCodeArgs{}, cb)
			})
		}},
		{"VerifyPlayPurchase", "POST /subscription/verify-play-purchase", "/subscription/verify-play-purchase", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*VerifyStorePurchaseResult]) {
				api.VerifyPlayPurchase(&VerifyPlayPurchaseArgs{}, cb)
			})
		}},
		{"VerifyPlayPurchaseSyncWithContext", "POST /subscription/verify-play-purchase", "/subscription/verify-play-purchase", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.VerifyPlayPurchaseSyncWithContext(ctx, &VerifyPlayPurchaseArgs{})
			return err
		}},
		{"VerifyAppleTransaction", "POST /subscription/verify-apple-transaction", "/subscription/verify-apple-transaction", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*VerifyStorePurchaseResult]) {
				api.VerifyAppleTransaction(&VerifyAppleTransactionArgs{}, cb)
			})
		}},
		{"VerifyAppleTransactionSyncWithContext", "POST /subscription/verify-apple-transaction", "/subscription/verify-apple-transaction", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.VerifyAppleTransactionSyncWithContext(ctx, &VerifyAppleTransactionArgs{})
			return err
		}},
		{"VerifyStripeCheckout", "POST /subscription/verify-stripe-checkout", "/subscription/verify-stripe-checkout", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*VerifyStorePurchaseResult]) {
				api.VerifyStripeCheckout(&VerifyStripeCheckoutArgs{}, cb)
			})
		}},
		{"VerifyStripeCheckoutSyncWithContext", "POST /subscription/verify-stripe-checkout", "/subscription/verify-stripe-checkout", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.VerifyStripeCheckoutSyncWithContext(ctx, &VerifyStripeCheckoutArgs{})
			return err
		}},
		{"OnboardingOfferIssue", "POST /onboarding/offer/issue", "/onboarding/offer/issue", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*OnboardingOfferIssueResult]) {
				api.OnboardingOfferIssue(&OnboardingOfferIssueArgs{}, cb)
			})
		}},
		{"StripePaymentSheet", "POST /subscription/stripe/payment-sheet", "/subscription/stripe/payment-sheet", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*StripePaymentSheetResult]) {
				api.StripePaymentSheet(&StripePaymentSheetArgs{}, cb)
			})
		}},
		{"StripeTrialAnswer", "POST /subscription/stripe/trial-answer", "/subscription/stripe/trial-answer", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*StripeTrialAnswerResult]) {
				api.StripeTrialAnswer(&StripeTrialAnswerArgs{}, cb)
			})
		}},
		{"SubscriptionPlanChangePreview", "POST /subscription/stripe/plan-change/preview", "/subscription/stripe/plan-change/preview", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SubscriptionPlanChangePreviewResult]) {
				api.SubscriptionPlanChangePreview(&SubscriptionPlanChangePreviewArgs{}, cb)
			})
		}},
		{"SubscriptionPlanChange", "POST /subscription/stripe/plan-change", "/subscription/stripe/plan-change", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SubscriptionPlanChangeResult]) {
				api.SubscriptionPlanChange(&SubscriptionPlanChangeArgs{}, cb)
			})
		}},
		{"StripePrices", "GET /subscription/stripe/prices", "/subscription/stripe/prices", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*StripePricesResult]) { api.StripePrices("", cb) })
		}},
		{"ClientEventsSend", "POST /client/events", "/client/events", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ClientEventsSendResult]) {
				api.ClientEventsSend(&ClientEventsSendArgs{}, cb)
			})
		}},
		{"AccountEpochs", "GET /account/epochs", "/account/epochs", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AccountEpochsResult]) { api.AccountEpochs(cb) })
		}},
		{"SnHead", "GET /sn/head", "/sn/head", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnHeadResult]) { api.SnHead(cb) })
		}},
		{"SnPoolClaimSyncWithContext", "GET /sn/pool/claim", "/sn/pool/claim", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.SnPoolClaimSyncWithContext(ctx, &SnPoolClaimArgs{Epoch: 7})
			return err
		}},

		// own-client routes: the server limits a client token to its own
		// client and the clients it created
		{"AuthNetworkClient", "POST /network/auth-client", "/network/auth-client", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthNetworkClientResult]) {
				api.AuthNetworkClient(&AuthNetworkClientArgs{}, cb)
			})
		}},
		{"AuthNetworkClientSyncWithContext", "POST /network/auth-client", "/network/auth-client", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.AuthNetworkClientSyncWithContext(ctx, &AuthNetworkClientArgs{})
			return err
		}},
		{"DeviceSetName", "POST /device/set-name", "/device/set-name", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*DeviceSetNameResult]) { api.DeviceSetName(&DeviceSetNameArgs{}, cb) })
		}},
		{"RemoveNetworkClient", "POST /network/remove-client", "/network/remove-client", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RemoveNetworkClientResult]) {
				api.RemoveNetworkClient(&RemoveNetworkClientArgs{}, cb)
			})
		}},
		{"RemoveNetworkClientSyncWithContext", "POST /network/remove-client", "/network/remove-client", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.RemoveNetworkClientSyncWithContext(ctx, &RemoveNetworkClientArgs{})
			return err
		}},
		{"RemoveNetworkClientSyncWithContextAndJwt", "POST /network/remove-client", "/network/remove-client", sendsExplicit, func(ctx context.Context, api *Api) error {
			_, err := api.RemoveNetworkClientSyncWithContextAndJwt(ctx, &RemoveNetworkClientArgs{}, credentialTestExplicitByJwt)
			return err
		}},
		// rotating a unique-exit proxy administers the network's proxies, like
		// GET /network/proxies
		{"RotateProxyExit", "POST /network/proxy/rotate-exit", "/network/proxy/rotate-exit", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RotateProxyExitResult]) {
				api.RotateProxyExit(&RotateProxyExitArgs{}, cb)
			})
		}},
		{"RotateProxyExitSync", "POST /network/proxy/rotate-exit", "/network/proxy/rotate-exit", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.RotateProxyExitSync(&RotateProxyExitArgs{})
			return err
		}},
		// so does giving a WireGuard proxy a new config
		{"CreateProxyWgConfig", "POST /network/proxy/wg-config", "/network/proxy/wg-config", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CreateProxyWgConfigResult]) {
				api.CreateProxyWgConfig(&CreateProxyWgConfigArgs{}, cb)
			})
		}},
		{"CreateProxyWgConfigSync", "POST /network/proxy/wg-config", "/network/proxy/wg-config", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.CreateProxyWgConfigSync(&CreateProxyWgConfigArgs{})
			return err
		}},
		// and giving a proxy a new OpenVPN profile, or revoking its profiles
		{"CreateProxyOpenVpnProfile", "POST /network/proxy/openvpn-profile", "/network/proxy/openvpn-profile", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CreateProxyOpenVpnProfileResult]) {
				api.CreateProxyOpenVpnProfile(&CreateProxyOpenVpnProfileArgs{}, cb)
			})
		}},
		{"CreateProxyOpenVpnProfileSync", "POST /network/proxy/openvpn-profile", "/network/proxy/openvpn-profile", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.CreateProxyOpenVpnProfileSync(&CreateProxyOpenVpnProfileArgs{})
			return err
		}},
		{"RevokeProxyOpenVpnProfiles", "POST /network/proxy/openvpn-profile/revoke", "/network/proxy/openvpn-profile/revoke", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RevokeProxyOpenVpnProfilesResult]) {
				api.RevokeProxyOpenVpnProfiles(&RevokeProxyOpenVpnProfilesArgs{}, cb)
			})
		}},
		{"RevokeProxyOpenVpnProfilesSync", "POST /network/proxy/openvpn-profile/revoke", "/network/proxy/openvpn-profile/revoke", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.RevokeProxyOpenVpnProfilesSync(&RevokeProxyOpenVpnProfilesArgs{})
			return err
		}},

		// own-client payout routes: a provider client's subnet wallet. The
		// server refuses a client token here only for an Embed network, whose
		// backend never sends one; everywhere else they take the provider's
		// own client token
		{"SnWalletMappingChallengeSyncWithContext", "POST /sn/wallet/consent", "/sn/wallet/consent", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.SnWalletMappingChallengeSyncWithContext(ctx, &SnWalletMappingChallengeArgs{})
			return err
		}},
		{"SnSetWallet", "POST /sn/wallet", "/sn/wallet", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnSetWalletResult]) { api.SnSetWallet(&SnSetWalletArgs{}, cb) })
		}},
		{"SnSetWalletSyncWithContext", "POST /sn/wallet", "/sn/wallet", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.SnSetWalletSyncWithContext(ctx, &SnSetWalletArgs{})
			return err
		}},
		{"SnGetWallet", "GET /sn/wallet", "/sn/wallet", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SnGetWalletResult]) { api.SnGetWallet(cb) })
		}},
		{"SnGetWalletSyncWithContext", "GET /sn/wallet", "/sn/wallet", sendsCurrent, func(ctx context.Context, api *Api) error {
			_, err := api.SnGetWalletSyncWithContext(ctx)
			return err
		}},

		// App admin routes: the apps sent these with the device's client token
		{"GetNetworkSessions", "GET /network/sessions", "/network/sessions", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkSessionsResult]) { api.GetNetworkSessions(cb) })
		}},
		{"RevokeNetworkSession", "POST /network/revoke-session", "/network/revoke-session", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SessionOperationResult]) {
				api.RevokeNetworkSession(&RevokeNetworkSessionArgs{SessionId: keyClientId, OperationId: keyClientId}, cb)
			})
		}},
		{"RevokeOtherNetworkSessions", "POST /network/revoke-other-sessions", "/network/revoke-other-sessions", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SessionOperationResult]) {
				api.RevokeOtherNetworkSessions(&RevokeOtherNetworkSessionsArgs{OperationId: keyClientId}, cb)
			})
		}},
		{"GetNetworkSessionOperation", "GET /network/session-operations/{operation_id}", "/network/session-operations/" + credentialTestKeyClientId, sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SessionOperationResult]) { api.GetNetworkSessionOperation(keyClientId, cb) })
		}},
		{"NetworkDelete", "POST /auth/network-delete", "/auth/network-delete", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkDeleteResult]) { api.NetworkDelete(cb) })
		}},
		{"TeamDelete", "POST /network/team-delete", "/network/team-delete", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkDeleteResult]) {
				api.TeamDelete(credentialTestNetworkId, "credential-test", credentialTestUserId, cb)
			})
		}},
		{"teamLeave", "POST /network/member-leave", "/network/member-leave", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*apiTeamLeaveResult]) {
				api.teamLeave(&teamDeletionConfirmation{NetworkId: credentialTestNetworkId, NetworkName: "credential-test", MemberId: credentialTestUserId}, cb)
			})
		}},
		{"AuthCodeCreate", "POST /auth/code-create", "/auth/code-create", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthCodeCreateResult]) { api.AuthCodeCreate(&AuthCodeCreateArgs{}, cb) })
		}},
		{"AddAuth", "POST /auth/add-auth", "/auth/add-auth", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AddAuthResult]) { api.AddAuth(&AddAuthArgs{}, cb) })
		}},
		{"RemoveAuth", "POST /auth/remove-auth", "/auth/remove-auth", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RemoveAuthResult]) { api.RemoveAuth(&RemoveAuthArgs{}, cb) })
		}},
		// the account email change (api_email_change.go): network credential only
		{"AuthEmailChange", "POST /auth/email-change", "/auth/email-change", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthEmailChangeResult]) {
				api.AuthEmailChange(&AuthEmailChangeArgs{NewEmail: "new@example.com"}, cb)
			})
		}},
		{"AuthEmailChangeSyncWithContext", "POST /auth/email-change", "/auth/email-change", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.AuthEmailChangeSyncWithContext(ctx, &AuthEmailChangeArgs{NewEmail: "new@example.com"})
			return err
		}},
		{"AuthEmailChangeStatus", "GET /auth/email-change", "/auth/email-change", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthEmailChangeStatusResult]) { api.AuthEmailChangeStatus(cb) })
		}},
		{"AuthEmailChangeConfirm", "POST /auth/email-change/confirm", "/auth/email-change/confirm", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthEmailChangeConfirmResult]) {
				api.AuthEmailChangeConfirm(&AuthEmailChangeConfirmArgs{CurrentCode: "123456"}, cb)
			})
		}},
		{"AuthEmailChangeConfirmSyncWithContext", "POST /auth/email-change/confirm", "/auth/email-change/confirm", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.AuthEmailChangeConfirmSyncWithContext(ctx, &AuthEmailChangeConfirmArgs{NewCode: "123456"})
			return err
		}},
		{"AuthEmailChangeCancel", "POST /auth/email-change/cancel", "/auth/email-change/cancel", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AuthEmailChangeCancelResult]) { api.AuthEmailChangeCancel(cb) })
		}},
		{"GenerateSeedphrase", "POST /auth/generate-seedphrase", "/auth/generate-seedphrase", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GenerateSeedphraseResult]) {
				api.GenerateSeedphrase(&GenerateSeedphraseArgs{}, cb)
			})
		}},
		{"RegenerateSeedphrase", "POST /auth/regenerate-seedphrase", "/auth/regenerate-seedphrase", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RegenerateSeedphraseResult]) {
				api.RegenerateSeedphrase(&RegenerateSeedphraseArgs{}, cb)
			})
		}},
		{"GetNetworkClients", "GET /network/clients", "/network/clients", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) { api.GetNetworkClients(cb) })
		}},
		{"GetNetworkClient", "GET /network/clients", "/network/clients", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkClientsResult]) { api.GetNetworkClient(NewId(), cb) })
		}},
		{"GetNetworkUser", "GET /network/user", "/network/user", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetNetworkUserResult]) { api.GetNetworkUser(cb) })
		}},
		{"SetNetworkLeaderboardPublic", "POST /network/ranking-visibility", "/network/ranking-visibility", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SetNetworkRankingPublicResult]) {
				api.SetNetworkLeaderboardPublic(&SetNetworkRankingPublicArgs{}, cb)
			})
		}},
		{"SetPointsLeaderboardPublic", "POST /network/points-ranking-visibility", "/network/points-ranking-visibility", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SetPointsLeaderboardPublicResult]) {
				api.SetPointsLeaderboardPublic(&SetPointsLeaderboardPublicArgs{}, cb)
			})
		}},
		{"SetEmojiTag", "POST /network/emoji", "/network/emoji", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SetEmojiTagResult]) { api.SetEmojiTag(&SetEmojiTagArgs{}, cb) })
		}},
		{"NetworkBlockLocation", "POST /network/block-location", "/network/block-location", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkBlockLocationResult]) {
				api.NetworkBlockLocation(&NetworkBlockLocationArgs{}, cb)
			})
		}},
		{"NetworkUnblockLocation", "POST /network/unblock-location", "/network/unblock-location", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkUnblockLocationResult]) {
				api.NetworkUnblockLocation(&NetworkUnblockLocationArgs{}, cb)
			})
		}},
		{"AccountPreferencesUpdate", "POST /preferences/set-preferences", "/preferences/set-preferences", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*AccountPreferencesSetResult]) {
				api.AccountPreferencesUpdate(&AccountPreferencesSetArgs{}, cb)
			})
		}},
		{"EpochEarningsEmailGet", "GET /preferences/epoch-earnings-email", "/preferences/epoch-earnings-email", sendsCurrent, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*EpochEarningsEmailResult]) { api.EpochEarningsEmailGet(cb) })
		}},
		{"EpochEarningsEmailUpdate", "POST /preferences/set-epoch-earnings-email", "/preferences/set-epoch-earnings-email", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*EpochEarningsEmailSetResult]) {
				api.EpochEarningsEmailUpdate(&EpochEarningsEmailSetArgs{}, cb)
			})
		}},
		{"StripeCreateCustomerPortal", "POST /stripe/customer-portal", "/stripe/customer-portal", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*StripeCreateCustomerPortalResult]) {
				api.StripeCreateCustomerPortal(&StripeCreateCustomerPortalArgs{}, cb)
			})
		}},
		{"CreateAccountWallet", "POST /account/wallet", "/account/wallet", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CreateAccountWalletResult]) {
				api.CreateAccountWallet(&CreateAccountWalletArgs{}, cb)
			})
		}},
		{"GetAccountWallets", "GET /account/wallets", "/account/wallets", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetAccountWalletsResult]) { api.GetAccountWallets(cb) })
		}},
		{"RemoveWallet", "POST /account/wallets/remove", "/account/wallets/remove", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*RemoveWalletResult]) { api.RemoveWallet(&RemoveWalletArgs{}, cb) })
		}},
		{"VerifySeekerHolder", "POST /account/wallets/verify-seeker", "/account/wallets/verify-seeker", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*VerifySeekerNftHolderResult]) {
				api.VerifySeekerHolder(&VerifySeekerNftHolderArgs{}, cb)
			})
		}},
		{"GetAccountPayments", "GET /account/payments", "/account/payments", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetNetworkAccountPaymentsResult]) { api.GetAccountPayments(cb) })
		}},
		{"UnlinkReferralNetwork", "GET /account/unlink-referral-network", "/account/unlink-referral-network", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*UnlinkReferralNetworkResult]) { api.UnlinkReferralNetwork(cb) })
		}},
		{"SetNetworkReferral", "POST /account/set-referral", "/account/set-referral", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*SetNetworkReferralResult]) {
				api.SetNetworkReferral(&SetNetworkReferralArgs{}, cb)
			})
		}},
		{"ChangeNetworkName", "POST /account/change-name", "/account/change-name", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ChangeNetworkNameResult]) {
				api.ChangeNetworkName(&ChangeNetworkNameArgs{}, cb)
			})
		}},
		{"ClaimNetworkName", "POST /account/claim-name", "/account/claim-name", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ClaimNetworkNameResult]) {
				api.ClaimNetworkName(&ClaimNetworkNameArgs{}, cb)
			})
		}},
		{"GetNetworkRedeemedBalanceCodes", "GET /account/balance-codes", "/account/balance-codes", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*GetNetworkRedeemedBalanceCodesResult]) {
				api.GetNetworkRedeemedBalanceCodes(cb)
			})
		}},

		// Network only routes
		{"WalletCircleInit", "POST /wallet/circle-init", "/wallet/circle-init", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*WalletCircleInitResult]) { api.WalletCircleInit(cb) })
		}},
		{"WalletBalance", "GET /wallet/balance", "/wallet/balance", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*WalletBalanceResult]) { api.WalletBalance(cb) })
		}},
		{"WalletCircleTransferOut", "POST /wallet/circle-transfer-out", "/wallet/circle-transfer-out", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*WalletCircleTransferOutResult]) {
				api.WalletCircleTransferOut(NewWalletCircleTransferOutArgs("address", 1, true), cb)
			})
		}},
		{"NetworkUserUpdate", "POST /network/user/update", "/network/user/update", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*NetworkUserUpdateResult]) {
				api.NetworkUserUpdate(&NetworkUserUpdateArgs{}, cb)
			})
		}},
		{"CreateApiKey", "POST /account/api-key", "/account/api-key", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*CreateApiKeyResult]) { api.CreateApiKey(&CreateApiKeyArgs{}, cb) })
		}},
		{"ListApiKeys", "GET /account/api-keys", "/account/api-keys", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*ListApiKeysResult]) { api.ListApiKeys(cb) })
		}},
		{"DeleteApiKey", "POST /account/api-key/remove", "/account/api-key/remove", sendsNetwork, func(ctx context.Context, api *Api) error {
			return awaitApiCall(func(cb connect.ApiCallback[*DeleteApiKeyResult]) { api.DeleteApiKey(&DeleteApiKeyArgs{}, cb) })
		}},
		{"SnNetworkWalletMappingChallengeSyncWithContext", "POST /sn/wallet/network-consent", "/sn/wallet/network-consent", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.SnNetworkWalletMappingChallengeSyncWithContext(ctx, &SnNetworkWalletMappingChallengeArgs{})
			return err
		}},
		{"RegisterNetworkClientSyncWithContext", "POST /network/register-client-v1", "/network/register-client-v1", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.RegisterNetworkClientSyncWithContext(ctx, credentialTestRegistrationArgs())
			return err
		}},
		// the renewal of the network credential (api_network_credential_renewal.go)
		{"NetworkRefreshSyncWithContextAndJwt", "POST /auth/network-refresh", "/auth/network-refresh", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.NetworkRefreshSyncWithContextAndJwt(ctx, api.networkCredential())
			return err
		}},
		// §7.5-§7.11's team routes, §12.8's read and §20.14's usage and checkout, which SidecarTeam sends (api_team.go)
		{"teamCreate", "POST /network/team-create", "/network/team-create", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamCreate(ctx, []byte("{}"))
			return err
		}},
		{"teamCheckout", "POST /network/team-checkout", "/network/team-checkout", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamCheckout(ctx, []byte("{}"))
			return err
		}},
		{"teamBilling", "GET /network/team-billing", "/network/team-billing", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamBilling(ctx)
			return err
		}},
		{"teamSeatsQuote", "POST /network/team-seats-quote", "/network/team-seats-quote", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamSeatsQuote(ctx, []byte("{}"))
			return err
		}},
		{"teamSeats", "POST /network/team-seats", "/network/team-seats", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamSeats(ctx, []byte("{}"))
			return err
		}},
		{"teamCharges", "GET /network/team-charges", "/network/team-charges", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamCharges(ctx, api.captureTeamMemberSession(), nil)
			return err
		}},
		{"teamChargesChange", "POST /network/team-charges", "/network/team-charges", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamCharges(ctx, api.captureTeamMemberSession(), []byte("{}"))
			return err
		}},
		{"teamNetworkSwitch", "POST /auth/network-switch", "/auth/network-switch", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamNetworkSwitch(ctx, []byte("{}"))
			return err
		}},
		{"teamNetworkSwitchFor", "POST /auth/network-switch", "/auth/network-switch", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamNetworkSwitchFor(ctx, api.captureTeamMemberSession(), []byte("{}"))
			return err
		}},
		// AN-12's two Network only reads (server api/route_authz.go): the person's own networks for A3's switcher and
		// the team's settings, which SidecarTeam reads with the network credential its call captured
		// (apiTeamMemberSession) and never the client token
		{"teamNetworksFor", "GET /account/networks", "/account/networks", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamNetworksFor(ctx, api.captureTeamMemberSession())
			return err
		}},
		{"teamSettingsFor", "GET /network/team-settings", "/network/team-settings", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamSettingsFor(ctx, api.captureTeamMemberSession())
			return err
		}},
		{"teamMembers", "GET /network/members", "/network/members", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamMembers(ctx, credentialTestUserId)
			return err
		}},
		{"teamInvite", "POST /network/member-invite", "/network/member-invite", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamInvite(ctx, []byte("{}"))
			return err
		}},
		{"teamInviteAccept", "POST /network/member-invite-accept", "/network/member-invite-accept", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamInviteAccept(ctx, []byte("{}"))
			return err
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
		{"teamInviteJoins", "GET /network/member-invite-joins", "/network/member-invite-joins", sendsSignIn, func(ctx context.Context, api *Api) error {
			_, err := api.teamInviteJoins(ctx, credentialTestUserId, api.captureTeamMemberSession())
			return err
		}},
		{"teamMemberRemove", "POST /network/member-remove", "/network/member-remove", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamMemberRemove(ctx, []byte("{}"))
			return err
		}},
		{"teamMemberSuspend", "POST /network/member-suspend", "/network/member-suspend", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamMemberSuspend(ctx, []byte("{}"))
			return err
		}},
		{"teamMemberRestore", "POST /network/member-restore", "/network/member-restore", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamMemberRestore(ctx, []byte("{}"))
			return err
		}},
		{"teamAuthKeys", "GET /network/auth-keys", "/network/auth-keys", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamAuthKeys(ctx)
			return err
		}},
		{"teamAuthKeyCreate", "POST /network/auth-keys", "/network/auth-keys", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamAuthKeyCreate(ctx, []byte("{}"))
			return err
		}},
		{"teamAuthKeyRevoke", "POST /network/auth-key-revoke", "/network/auth-key-revoke", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamAuthKeyRevoke(ctx, []byte("{}"))
			return err
		}},
		{"teamOauthClients", "GET /network/oauth-clients", "/network/oauth-clients", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamOauthClients(ctx)
			return err
		}},
		{"teamOauthClientCreate", "POST /network/oauth-clients", "/network/oauth-clients", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamOauthClientCreate(ctx, []byte("{}"))
			return err
		}},
		{"teamOauthClientRevoke", "POST /network/oauth-client-revoke", "/network/oauth-client-revoke", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamOauthClientRevoke(ctx, []byte("{}"))
			return err
		}},
		{"teamIdpCreate", "POST /network/idp", "/network/idp", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamIdpCreate(ctx, []byte("{}"))
			return err
		}},
		{"teamIdpSecret", "POST /network/idp-secret", "/network/idp-secret", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamIdpSecret(ctx, []byte("{}"))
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
		{"teamIdpRemove", "POST /network/idp-remove", "/network/idp-remove", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamIdpRemove(ctx, []byte("{}"))
			return err
		}},
		{"teamSsoRequired", "POST /network/sso-required", "/network/sso-required", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamSsoRequired(ctx, []byte(`{"required":true}`))
			return err
		}},
		{"teamMemberReadmit", "POST /network/member-readmit", "/network/member-readmit", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamMemberReadmit(ctx, []byte("{}"))
			return err
		}},
		{"teamSsoDiscover", "POST /auth/sso-discover", "/auth/sso-discover", sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.teamSsoDiscover(ctx, []byte("{}"))
			return err
		}},
		{"teamSsoSignIn", "POST /auth/sso-sign-in", "/auth/sso-sign-in", sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.teamSsoSignIn(ctx, []byte("{}"), "")
			return err
		}},
		{"teamRepairCall", "POST /auth/team-repair", "/auth/team-repair", sendsNone, func(ctx context.Context, api *Api) error {
			_, err := api.teamRepairCall(ctx, []byte("{}"))
			return err
		}},
		{"teamScimToken", "POST /network/scim-token", "/network/scim-token", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamScimToken(ctx, []byte("{}"))
			return err
		}},
		{"teamScimChanges", "GET /network/scim-changes", "/network/scim-changes", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamScimChanges(ctx, "")
			return err
		}},
		{"teamDomains", "GET /network/domains", "/network/domains", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamDomains(ctx)
			return err
		}},
		{"teamDomainAdd", "POST /network/domain-add", "/network/domain-add", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamDomainAdd(ctx, []byte("{}"))
			return err
		}},
		{"teamDomainVerify", "POST /network/domain-verify", "/network/domain-verify", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamDomainVerify(ctx, []byte("{}"))
			return err
		}},
		{"teamDomainRemove", "POST /network/domain-remove", "/network/domain-remove", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamDomainRemove(ctx, []byte("{}"))
			return err
		}},
		{"teamDns", "GET /network/dns", "/network/dns", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamDns(ctx)
			return err
		}},
		{"teamAdminEvents", "GET /network/admin-events", "/network/admin-events", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamAdminEvents(ctx, 7, 100)
			return err
		}},
		{"teamAuditWebhook", "POST /network/audit-webhook", "/network/audit-webhook", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamAuditWebhook(ctx, []byte("{}"))
			return err
		}},
		{"teamUsage", "GET /network/usage", "/network/usage", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamUsage(ctx, 1)
			return err
		}},
		// the network's devices for the team's state, GET /network/clients of the App admin class
		{"teamClients", "GET /network/clients", "/network/clients", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamClients(ctx)
			return err
		}},
		{"teamConnectedClients", "GET /network/clients", "/network/clients", sendsNetwork, func(ctx context.Context, api *Api) error {
			_, err := api.teamConnectedClients(ctx, "")
			return err
		}},
	}, apiCredentialNoExtensionCases()...)
}

// Every SDK call on an API that holds both credentials, as the apps' does once
// their device starts: the admin routes carry the network credential and
// never the client token; every other route carries the client token and never
// the network credential.
func TestEveryApiCallSendsTheCredentialItsRouteNeeds(t *testing.T) {
	ctx, api, requests := newCredentialRecordingApi(t)
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	api.SetByJwt(networkJwt)
	installTestDeviceByJwt(t, api, nil, clientJwt, nil)
	connect.AssertEqual(t, api.GetByJwt(), clientJwt)
	connect.AssertEqual(t, api.HasNetworkCredential(), true)

	for _, c := range apiCredentialCases() {
		t.Run(c.name, func(t *testing.T) {
			method, _, _ := strings.Cut(c.route, " ")
			admin := apiRouteAccessFor(method, c.path) != apiRouteAccessClient
			if admin != (c.sends == sendsNetwork) {
				t.Fatalf("%s %s: the route table says admin=%t, the case sends %d", method, c.path, admin, c.sends)
			}

			err := c.call(ctx, api)
			if errors.Is(err, ErrNetworkCredentialRequired) {
				t.Fatalf("refused while the network credential is held: %v", err)
			}
			request, ok := takeRecordedRequest(t, requests)
			if !ok {
				t.Fatalf("no request was sent (err = %v)", err)
			}
			connect.AssertEqual(t, request.method, method)
			connect.AssertEqual(t, request.path, c.path)
			connect.AssertEqual(t, request.byJwt, c.sends.byJwt(networkJwt, clientJwt))
			if admin && request.byJwt == clientJwt {
				t.Fatal("an admin route carried the client token")
			}
			if !admin && c.sends != sendsNetworkIfHeld && c.sends != sendsSignIn && request.byJwt == networkJwt {
				t.Fatal("a client route carried the network credential")
			}
			if c.sends == sendsNetworkIfHeld && request.byJwt == clientJwt {
				t.Fatal("a session-renewing route carried the client token")
			}
			if extra, ok := takeRecordedRequest(t, requests); ok {
				t.Fatalf("unexpected extra request %+v", extra)
			}
		})
	}
}

// A device that an embed backend provisioned holds only its client token. No
// admin call is sent at all: each fails with ErrNetworkCredentialRequired and
// never falls back to the client token. A keyed call fails with the refusal as
// it is: nothing was sent, so its operation neither retries it as an unknown
// outcome nor reports a call that may have taken effect. Every other call
// works as before.
func TestAdminCallsAreRefusedWithoutTheNetworkCredential(t *testing.T) {
	ctx, api, requests := newCredentialRecordingApi(t)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "embed")
	installTestDeviceByJwt(t, api, nil, clientJwt, nil)
	connect.AssertEqual(t, api.HasNetworkCredential(), false)

	for _, c := range apiCredentialCases() {
		t.Run(c.name, func(t *testing.T) {
			method, _, _ := strings.Cut(c.route, " ")
			err := c.call(ctx, api)
			request, sent := takeRecordedRequest(t, requests)
			if c.sends == sendsNetwork || c.sends == sendsSignIn {
				if !errors.Is(err, ErrNetworkCredentialRequired) {
					t.Fatalf("err = %v, want ErrNetworkCredentialRequired", err)
				}
				if errors.Is(err, connect.ErrIdempotentOperationFailed) {
					t.Fatalf("the refusal before sending was reported as an operation that may have taken effect: %v", err)
				}
				if !strings.Contains(err.Error(), method+" "+c.path) {
					t.Fatalf("the refusal does not name the route: %v", err)
				}
				if sent {
					t.Fatalf("an admin request was sent without the network credential: %+v", request)
				}
				return
			}
			if !sent {
				t.Fatalf("no request was sent (err = %v)", err)
			}
			connect.AssertEqual(t, request.path, c.path)
			connect.AssertEqual(t, request.byJwt, c.sends.byJwt("", clientJwt))
		})
	}
}

// §7.4's stage 2 routes are network administration: an app holding its network
// credential beside its device's client token reaches them with the network
// credential, and a device that holds only a client token sends nothing there
// (TEAM-M3-01).
func TestStage2RoutesCarryTheNetworkCredential(t *testing.T) {
	stage2Routes := []string{
		"POST /auth/code-create",
		"POST /auth/add-auth",
		"POST /auth/remove-auth",
		"POST /auth/regenerate-seedphrase",
		"POST /auth/generate-seedphrase",
		"POST /auth/network-delete",
		"POST /network/team-delete",
	}
	for _, route := range stage2Routes {
		method, path, _ := strings.Cut(route, " ")
		if access := apiRouteAccessFor(method, path); access != apiRouteAccessNetwork {
			t.Errorf("%s is class %d, not network", route, access)
		}
	}

	ctx, api, requests := newCredentialRecordingApi(t)
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	api.SetByJwt(networkJwt)
	installTestDeviceByJwt(t, api, nil, clientJwt, nil)
	for _, c := range apiCredentialCases() {
		if !slices.Contains(stage2Routes, c.route) {
			continue
		}
		if err := c.call(ctx, api); errors.Is(err, ErrNetworkCredentialRequired) {
			t.Fatalf("%s refused while the app holds its network credential", c.route)
		}
		request, ok := takeRecordedRequest(t, requests)
		if !ok {
			t.Fatalf("%s sent nothing", c.route)
		}
		connect.AssertEqual(t, request.byJwt, networkJwt)
	}
}

// Sends a request through the seam an sdk call of its method uses, with the
// credential such a call reads, the API's current one. DELETE has no seam, so
// its request only selects its credential (requestByJwt).
func sendCredentialTestRequest(ctx context.Context, api *Api, method string, requestUrl string) (string, error) {
	switch method {
	case http.MethodGet:
		_, err := api.getHttpGetRaw()(ctx, requestUrl, api.GetByJwt())
		return "", err
	case http.MethodPost:
		_, err := api.getHttpPostRaw()(ctx, requestUrl, []byte("{}"), api.GetByJwt())
		return "", err
	default:
		return api.requestByJwt(method, requestUrl, api.GetByJwt())
	}
}

// The server's Network only routes that no sdk call sends yet: the consent
// page's answers to §7.8's device grant, §12.8's record writes, §15.15's
// direct MX, §14.14's and §21.16's appeals and cases, and the Team launch
// notice preference. §7.17's team routes, §12.8's GET /network/dns and
// §20.14's usage and checkout have SidecarTeam's calls in apiCredentialCases
// (api_team.go). TestApiAdminRoutesMatchTheServer
// holds their class to the server's, and this holds what the class does. While
// a device holds its client token beside the network credential, a request to
// one carries the network credential, a query or not; where the API holds only
// the client token it is refused before it is sent and never carried by the
// client token. The device routes beside them, its mail, smtp and abuse
// status, its limits and its label, keep carrying the client token.
func TestServerNetworkRoutesWithoutAnSdkCallCarryTheNetworkCredential(t *testing.T) {
	networkRoutes := []string{
		"POST /oauth/device_consent",
		"POST /oauth/device_approve",
		"POST /compute/paygo",
		"POST /network/dns/connect",
		"POST /network/dns/dmarc-manage",
		"POST /network/dns/records",
		"POST /network/dns/label-reclaim",
		"POST /network/dns/alias-claim",
		"POST /network/dns/alias-release",
		"POST /network/dns/custom-host-add",
		"POST /network/dns/custom-host-remove",
		"POST /mail/disable",
		"POST /mail/enable-again",
		"POST /mail/direct-mx",
		"DELETE /mail/direct-mx",
		"POST /smtp/appeal",
		"GET /abuse/cases",
		"POST /abuse/appeal",
		"POST /team-launch/notice",
		"GET /network/name",
		"POST /network/name/x-start",
		"POST /network/name/x-finish",
		"POST /network/name/claim",
		"POST /network/name/claim-cancel",
		"POST /network/name/hand-over",
		"POST /network/name/object",
		"POST /network/name/show-handle",
	}
	deviceRoutes := []string{
		"GET /compute/tiers",
		"POST /compute/request",
		"POST /compute/credits/crypto",
		"GET /mail/records",
		"POST /mail/records/check",
		"POST /mail/records/repair",
		"POST /mail/enable",
		"GET /mail/status",
		"GET /smtp/status",
		"GET /abuse/status",
		"GET /sidecar/limits",
		"GET /sidecar/label",
	}

	ctx, api, requests := newCredentialRecordingApi(t)
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	api.SetByJwt(networkJwt)
	installTestDeviceByJwt(t, api, nil, clientJwt, nil)
	connect.AssertEqual(t, api.GetByJwt(), clientJwt)

	for _, route := range networkRoutes {
		method, path, _ := strings.Cut(route, " ")
		if access := apiRouteAccessFor(method, path); access != apiRouteAccessNetwork {
			t.Errorf("%s is class %d, not network", route, access)
		}
		for _, requestUrl := range []string{api.apiUrl + path, api.apiUrl + path + "?after=1"} {
			selected, err := api.requestByJwt(method, requestUrl, clientJwt)
			if err != nil {
				t.Errorf("%s %s: %v", method, requestUrl, err)
			} else if selected != networkJwt {
				t.Errorf("%s %s selected a credential other than the network credential", method, requestUrl)
			}
		}
		selected, err := sendCredentialTestRequest(ctx, api, method, api.apiUrl+path)
		if err != nil {
			t.Errorf("%s: %v", route, err)
			continue
		}
		if method == http.MethodGet || method == http.MethodPost {
			request, ok := takeRecordedRequest(t, requests)
			if !ok {
				t.Errorf("%s sent nothing", route)
				continue
			}
			connect.AssertEqual(t, request.method, method)
			connect.AssertEqual(t, request.path, path)
			selected = request.byJwt
		}
		if selected != networkJwt {
			t.Errorf("%s carried a credential other than the network credential", route)
		}
	}

	for _, route := range deviceRoutes {
		method, path, _ := strings.Cut(route, " ")
		if access := apiRouteAccessFor(method, path); access != apiRouteAccessClient {
			t.Errorf("%s is class %d, not client", route, access)
		}
		if _, err := sendCredentialTestRequest(ctx, api, method, api.apiUrl+path); err != nil {
			t.Errorf("%s: %v", route, err)
			continue
		}
		request, ok := takeRecordedRequest(t, requests)
		if !ok {
			t.Errorf("%s sent nothing", route)
			continue
		}
		connect.AssertEqual(t, request.path, path)
		if request.byJwt != clientJwt {
			t.Errorf("%s carried a credential other than the device's client token", route)
		}
	}
	if extra, ok := takeRecordedRequest(t, requests); ok {
		t.Fatalf("unexpected extra request %+v", extra)
	}

	// a device that an embed backend provisioned: only its client token
	deviceCtx, deviceApi, deviceRequests := newCredentialRecordingApi(t)
	installTestDeviceByJwt(t, deviceApi, nil, credentialTestClientJwt(t, credentialTestNetworkId, "embed"), nil)
	connect.AssertEqual(t, deviceApi.HasNetworkCredential(), false)
	for _, route := range networkRoutes {
		method, path, _ := strings.Cut(route, " ")
		_, err := sendCredentialTestRequest(deviceCtx, deviceApi, method, deviceApi.apiUrl+path+"?after=1")
		if !errors.Is(err, ErrNetworkCredentialRequired) {
			t.Errorf("%s: err = %v, want ErrNetworkCredentialRequired", route, err)
		} else if !strings.Contains(err.Error(), route) {
			t.Errorf("the refusal does not name %s: %v", route, err)
		}
		if request, sent := takeRecordedRequest(t, deviceRequests); sent {
			t.Errorf("%s was sent without the network credential: %+v", route, request)
		}
	}
}
