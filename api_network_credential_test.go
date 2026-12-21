package sdk

import (
	"context"
	"errors"
	"net/http"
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
)

const (
	credentialTestNetworkId      = "00000000-0000-0000-0000-00000000a001"
	credentialTestOtherNetworkId = "00000000-0000-0000-0000-00000000a002"
	credentialTestUserId         = "00000000-0000-0000-0000-00000000b001"
	credentialTestClientId       = "00000000-0000-0000-0000-00000000c001"
	credentialTestDeviceId       = "00000000-0000-0000-0000-00000000d001"
	credentialTestKeyClientId    = "00000000-0000-0000-0000-00000000e001"
	credentialTestExplicitByJwt  = "explicit-owner-credential"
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

func credentialTestJwt(t *testing.T, claims gojwt.MapClaims) string {
	t.Helper()
	now := time.Now()
	claims["iat"] = now.Unix()
	claims["exp"] = now.Add(30 * 24 * time.Hour).Unix()
	token, err := gojwt.NewWithClaims(gojwt.SigningMethodNone, claims).SignedString(gojwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	return token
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
	case sendsNetwork, sendsNetworkIfHeld:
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
