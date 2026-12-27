//go:build !ios_extension && !js

package sdk

// EnrollWithDevice end to end on a local Sidecar (SDK-M8-01): the device's Api mints the child on its own token, the
// core binds it, and the generation that starts hands its ClientKey's signer to the child token's session, whose
// first refresh carries the proof; then GetSidecarId, GetState and SetPushToken read and post through the core. A
// refused mint keeps nothing and leaves the host's session as it was. Two local servers stand in for api: the device's
// and the core's; the platform is a closed loopback port, so nothing leaves the machine.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The core's api: the binding at generation 1, the push token and the removal answered, every other route a 404.
func newTestCoreServer(t *testing.T) (*testSessionServer, string) {
	t.Helper()
	server := newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/sidecar/bind":
			return http.StatusOK, map[string]int64{"generation": 1}
		case "/sidecar/push-token", "/network/remove-client":
			return http.StatusOK, map[string]any{}
		}
		return http.StatusNotFound, map[string]string{"error": "not found"}
	})
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	return server, httpServer.URL
}

// A local Sidecar whose core reaches coreUrl, whose platform is a closed port, and whose host finds no readable
// network credential, on world.
func openTestEnrollingSidecar(t *testing.T, world *testSidecarWorld, coreUrl string) *Sidecar {
	t.Helper()
	local := world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.ApiUrl = coreUrl
			settings.PlatformUrl = "wss://127.0.0.1:1"
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore {
			return nil
		},
	})
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	return local
}

// A callback's one result.
func testSidecarResultCallback() (SidecarResultCallback, chan *SidecarResult) {
	results := make(chan *SidecarResult, 1)
	return connect.NewApiCallback[*SidecarResult](func(result *SidecarResult, err error) {
		if err != nil {
			result = &SidecarResult{Message: err.Error()}
		}
		results <- result
	}), results
}

// The auth-client route requires a client bearer to name itself as the new client's parent.
func testSidecarMintHasDeviceParent(request testSessionRequest) bool {
	var args struct {
		SourceClientId string `json:"source_client_id"`
	}
	return json.Unmarshal(request.body, &args) == nil && args.SourceClientId == credentialTestClientId
}

func TestEnrollWithDeviceHandsTheSessionTheCoreSigner(t *testing.T) {
	world := newTestSidecarWorld(t)
	coreServer, coreUrl := newTestCoreServer(t)
	childClientId := sidecar.NewId()
	child := testSidecarChildToken(t, credentialTestNetworkId, childClientId.String(), 0)
	refreshed := testSidecarChildToken(t, credentialTestNetworkId, childClientId.String(), 1)
	deviceServer := newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			if !testSidecarMintHasDeviceParent(request) {
				return http.StatusOK, map[string]any{"error": map[string]string{"message": "a client bearer must name its parent"}}
			}
			return http.StatusOK, map[string]any{"by_client_jwt": child, "client_id": childClientId.String(), "admin_refused": true, "strict_exp": true}
		case "/auth/refresh":
			return http.StatusOK, map[string]string{"by_jwt": refreshed}
		}
		return http.StatusNotFound, map[string]string{"error": "not found"}
	})
	ctx, deviceApi := newTestApi(t, deviceServer)
	deviceToken := dpopTestClientToken(t)
	deviceApi.SetByJwt(deviceToken)
	local := openTestEnrollingSidecar(t, world, coreUrl)

	callback, results := testSidecarResultCallback()
	go func() {
		value, err := local.enrollWithDeviceApi(ctx, deviceApi)
		callback.Result(sidecarResultOf(value, err), nil)
	}()
	var result *SidecarResult
	select {
	case result = <-results:
	case <-ctx.Done():
		t.Fatal("the enrollment did not answer")
	}
	if !result.Ok {
		t.Fatalf("the enrollment: %+v", result)
	}
	identity := local.Core().Identity()
	if identity == nil || result.Value != identity.SidecarId.String() || identity.ClientId != childClientId {
		t.Fatalf("the identity %+v for %s", identity, result.Value)
	}
	if got := local.GetSidecarId(); got == nil || got.String() != result.Value {
		t.Fatalf("GetSidecarId %v", got)
	}
	mint := deviceServer.seen()[0]
	if mint.path != "/network/auth-client" || mint.authorization != "Bearer "+deviceToken {
		t.Fatalf("the mint: %s on %q", mint.path, mint.authorization)
	}
	// the mint names the ClientKey the child binds, so a repeat after a lost answer is the same child's
	var minted struct {
		ClientPublicKey []byte `json:"client_public_key"`
	}
	if json.Unmarshal(mint.body, &minted) != nil || !bytes.Equal(minted.ClientPublicKey, identity.ClientPublicKey) {
		t.Fatal("the mint does not name the sidecar's own ClientKey")
	}
	// the generation handed the core's signer to the session: its first refresh carries the ClientKey's proof
	refresh := deviceServer.await(t, "/auth/refresh")
	requireDpopTestProof(t, refresh.proof, identity.ClientPublicKey, http.MethodGet, deviceApi.apiUrl+"/auth/refresh", child)
	if session := local.host.swapSession(nil); session == nil || session.api.networkByJwt != "" {
		t.Fatal("the host holds no session, or one with a network credential")
	} else {
		local.host.swapSession(session)
	}
	if state := local.GetState(); state != string(sidecar.SidecarStateOffline) && state != string(sidecar.SidecarStateOnline) {
		t.Fatalf("the state after enrollment: %s %s", state, local.GetStateReason())
	}

	// the push token goes through the core, on the child's token
	pushed, pushResults := testSidecarResultCallback()
	local.SetPushToken(SidecarPushPlatformApns, "push-token-canary-sdk", pushed)
	if result := <-pushResults; !result.Ok {
		t.Fatalf("the push token: %+v", result)
	}
	push := coreServer.await(t, "/sidecar/push-token")
	if push.authorization != "Bearer "+child && push.authorization != "Bearer "+refreshed {
		t.Fatal("the push token was not posted on the child's token")
	}
	for _, request := range coreServer.seen() {
		if request.authorization == "Bearer "+deviceToken {
			t.Fatalf("the device's token reached the core's api at %s", request.path)
		}
	}
}

// A mint whose answer lacks admin_refused keeps nothing: the core refuses and removes the child, the session made
// for it is dropped and the host's is as it was; a remote backend and a device with no token are refused before
// anything is sent.
func TestEnrollWithDeviceKeepsNothingFromARefusedMint(t *testing.T) {
	world := newTestSidecarWorld(t)
	_, coreUrl := newTestCoreServer(t)
	childClientId := sidecar.NewId()
	deviceServer := newTestSessionServer(func(request testSessionRequest) (int, any) {
		return http.StatusOK, map[string]any{
			"by_client_jwt": testSidecarChildToken(t, credentialTestNetworkId, childClientId.String(), 0),
			"client_id":     childClientId.String(),
			"strict_exp":    true,
		}
	})
	ctx, deviceApi := newTestApi(t, deviceServer)
	local := openTestEnrollingSidecar(t, world, coreUrl)

	// no device token: nothing is sent
	if _, err := local.enrollWithDeviceApi(ctx, deviceApi); err == nil || len(deviceServer.seen()) != 0 {
		t.Fatalf("an enrollment without a device token: %v, %d requests", err, len(deviceServer.seen()))
	}
	deviceApi.SetByJwt(dpopTestClientToken(t))
	if _, err := local.enrollWithDeviceApi(ctx, deviceApi); err == nil {
		t.Fatal("a child without admin_refused was enrolled")
	}
	if local.host.TokenSource() != nil || local.Core().Identity() != nil || len(local.instance.Networks()) != 0 {
		t.Fatal("a refused enrollment kept something")
	}
	if state := local.GetState(); state != string(sidecar.SidecarStateUnenrolled) {
		t.Fatalf("the state after a refused enrollment: %s", state)
	}

}

// The tap after one whose bind got no answer goes on with the child that tap minted, which no mint answers again: the
// session takes that child's token all the same, and refreshes on it, rather than run with no token at all.
func TestEnrollWithDeviceAfterALostBindHoldsTheChildsToken(t *testing.T) {
	world := newTestSidecarWorld(t)
	var lost atomic.Bool
	lost.Store(true)
	coreServer := httptest.NewServer(newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch {
		case request.path == "/sidecar/bind" && lost.Load():
			return http.StatusBadGateway, map[string]any{}
		case request.path == "/sidecar/bind":
			return http.StatusOK, map[string]int64{"generation": 1}
		}
		return http.StatusNotFound, map[string]string{"error": "not found"}
	}))
	t.Cleanup(coreServer.Close)
	childClientId := sidecar.NewId()
	child := testSidecarChildToken(t, credentialTestNetworkId, childClientId.String(), 0)
	var mintCount atomic.Int64
	deviceServer := newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			mintCount.Add(1)
			return http.StatusOK, map[string]any{"by_client_jwt": child, "client_id": childClientId.String(), "admin_refused": true, "strict_exp": true}
		case "/auth/refresh":
			return http.StatusOK, map[string]string{"by_jwt": child}
		}
		return http.StatusNotFound, map[string]string{"error": "not found"}
	})
	ctx, deviceApi := newTestApi(t, deviceServer)
	deviceApi.SetByJwt(dpopTestClientToken(t))
	local := openTestEnrollingSidecar(t, world, coreServer.URL)

	if _, err := local.enrollWithDeviceApi(ctx, deviceApi); err == nil {
		t.Fatal("an enrollment whose bind got no answer succeeded")
	}
	if local.host.TokenSource() != nil {
		t.Fatal("the enrollment that kept nothing left its session with the host")
	}
	lost.Store(false)
	if _, err := local.enrollWithDeviceApi(ctx, deviceApi); err != nil {
		t.Fatal(err)
	}
	if identity := local.Core().Identity(); identity == nil || identity.ClientId != childClientId || mintCount.Load() != 1 {
		t.Fatalf("the enrollment ended on %+v after %d mints", identity, mintCount.Load())
	}
	source := local.host.TokenSource()
	if source == nil {
		t.Fatal("the host holds no session")
	}
	if byJwt, err := source.ByJwt(); err != nil || byJwt != child {
		t.Fatalf("the session holds the child's token: %t, %v", byJwt == child, err)
	}
}

type testSidecarEnrollmentDevice struct {
	Device
	api *Api
}

func (self *testSidecarEnrollmentDevice) GetApi() *Api {
	return self.api
}

func TestEnrollWithDeviceReturnsApiRefusalDetails(t *testing.T) {
	world := newTestSidecarWorld(t)
	_, coreUrl := newTestCoreServer(t)
	local := openTestEnrollingSidecar(t, world, coreUrl)
	deviceToken := dpopTestClientToken(t)
	childToken := testSidecarChildToken(t, credentialTestNetworkId, sidecar.NewId().String(), 0)
	for _, test := range []struct {
		status  int
		wire    any
		refusal AuthNetworkClientError
		code    string
		message string
	}{
		{refusal: AuthNetworkClientError{Code: "not_preview", Message: "This network cannot hold sidecar clients yet."},
			code: "not_preview", message: "This network cannot hold sidecar clients yet."},
		{refusal: AuthNetworkClientError{Code: "upgrade_required", Message: "A plan upgrade is required."},
			code: "upgrade_required", message: "A plan upgrade is required."},
		{refusal: AuthNetworkClientError{Code: "client_limit_exceeded", Message: "This network holds too many clients."},
			code: "client_limit_exceeded", message: "This network holds too many clients."},
		{refusal: AuthNetworkClientError{Code: "future_refusal", Message: "A new API refusal.", UpgradeRequired: true},
			code: "future_refusal", message: "A new API refusal."},
		{refusal: AuthNetworkClientError{ClientLimitExceeded: true, UpgradeRequired: true, Message: "Upgrade to make room."},
			code: "upgrade_required", message: "Upgrade to make room."},
		{refusal: AuthNetworkClientError{ClientLimitExceeded: true},
			code: "client_limit_exceeded", message: "the network has no room for another client"},
		{refusal: AuthNetworkClientError{Message: "A refusal without a code."}, message: "A refusal without a code."},
		{refusal: AuthNetworkClientError{Code: deviceToken, Message: deviceToken}, message: "api refused the sidecar's client"},
		{status: http.StatusForbidden, refusal: AuthNetworkClientError{Code: "another_refusal", Message: "A forbidden mint."},
			code: "another_refusal", message: "A forbidden mint."},
		{status: http.StatusTooManyRequests, refusal: AuthNetworkClientError{ClientLimitExceeded: true, Message: "Try again later."},
			code: "client_limit_exceeded", message: "Try again later."},
		{status: http.StatusConflict, wire: map[string]string{"code": "session_limit_reached", "error": "Too many active sessions."},
			code: "session_limit_reached", message: "Too many active sessions."},
		{status: http.StatusPaymentRequired, wire: map[string]string{"error": "Upgrade to continue."},
			code: "upgrade_required", message: "Upgrade to continue."},
		{status: http.StatusPaymentRequired, wire: map[string]string{"error": "Cannot use " + childToken, "by_client_jwt": childToken},
			code: "upgrade_required", message: "the network is at its plan's client limit"},
		{status: http.StatusPaymentRequired, refusal: AuthNetworkClientError{Message: "This request needs an upgrade."},
			code: "upgrade_required", message: "This request needs an upgrade."},
		{status: http.StatusPaymentRequired, refusal: AuthNetworkClientError{ClientLimitExceeded: true, Message: "The cap still applies."},
			code: "client_limit_exceeded", message: "The cap still applies."},
		{status: http.StatusPaymentRequired, wire: "old payment required", code: "upgrade_required", message: "the network is at its plan's client limit"},
		{status: http.StatusServiceUnavailable, wire: map[string]string{"code": "session_state_unavailable", "error": "The session store is unavailable."},
			code: SidecarErrorNoAnswer, message: "api's server did not answer (HTTP 503)"},
		{status: http.StatusServiceUnavailable, refusal: AuthNetworkClientError{Code: "temporarily_unavailable", Message: "Please try again."},
			code: SidecarErrorNoAnswer, message: "api's server did not answer (HTTP 503)"},
		{status: http.StatusBadGateway, wire: deviceToken, code: SidecarErrorNoAnswer, message: "api's server did not answer (HTTP 502)"},
		{status: http.StatusNotFound, wire: deviceToken, message: "api refused the sidecar's client (HTTP 404)"},
	} {
		if test.status == 0 {
			test.status = http.StatusOK
		}
		if test.wire == nil {
			test.wire = &sidecarChildMintResult{Error: &test.refusal}
		}
		deviceServer := newTestSessionServer(func(request testSessionRequest) (int, any) {
			return test.status, test.wire
		})
		ctx, api := newTestApi(t, deviceServer)
		api.SetByJwt(deviceToken)
		callback, results := testSidecarResultCallback()
		local.EnrollWithDevice(&testSidecarEnrollmentDevice{api: api}, callback)
		select {
		case result := <-results:
			if result.Ok || result.Value != "" || result.Code != test.code || result.Message != test.message {
				t.Errorf("wrong refusal for expected code %q", test.code)
			}
		case <-ctx.Done():
			t.Fatalf("no callback for expected code %q", test.code)
		}
		if requests := deviceServer.seen(); len(requests) != 1 || requests[0].path != "/network/auth-client" {
			t.Fatal("a refused mint attempted another API action")
		}
	}
	if local.host.TokenSource() != nil || local.Core().Identity() != nil || len(local.instance.Networks()) != 0 {
		t.Fatal("a refused enrollment left state")
	}
}
