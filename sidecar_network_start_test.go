//go:build !ios_extension && !js

package sdk

// sidecar_network_start_test.go -- the client an app's device starts its network
// on: who may ask for it, on which sign-in it is minted and what it is called.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

func TestSidecarNetworkStartNamesAreTheCores(t *testing.T) {
	connect.AssertEqual(t, SidecarNetworkStartAbsent, string(sidecar.SidecarNetworkStartAbsent))
	connect.AssertEqual(t, SidecarNetworkStartAsked, string(sidecar.SidecarNetworkStartAsked))
	connect.AssertEqual(t, SidecarNetworkStartReturn, string(sidecar.SidecarNetworkStartReturn))
}

// Only the same person's own sign-in may mint the client that starts the network.
func TestSidecarNetworkStartNeedsThePersonsSignIn(t *testing.T) {
	const otherId = "00000000-0000-0000-0000-00000000f001"
	const memberId = "00000000-0000-0000-0000-00000000e001"
	personal := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	team := credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": memberId, "client_id": credentialTestClientId,
	})
	for _, test := range []struct {
		name     string
		signIn   string
		device   string
		accepted bool
	}{
		{"the person's", credentialTestNetworkJwt(t, credentialTestNetworkId), personal, true},
		{"a team member's", credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": memberId}), team, true},
		{"none", "", personal, false},
		{"an API key", "ur-api-key-of-the-test", personal, false},
		{"a device's own token", personal, personal, false},
		{"another network's", credentialTestNetworkJwt(t, otherId), personal, false},
		{"another person's", credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": otherId}), personal, false},
		{"another member's", credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": otherId}), team, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			connect.AssertEqual(t, sidecarAccountSignInOf(test.signIn, test.device), test.accepted)
		})
	}
}

// Anybody may start their own network, and only an Owner a Team's.
func TestSidecarNetworkStartIsAnOwners(t *testing.T) {
	const memberId = "00000000-0000-0000-0000-00000000e001"
	member := credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": memberId})
	for _, test := range []struct {
		name   string
		signIn string
		status int
		role   string
		may    bool
		fails  bool
		asks   int
	}{
		{name: "personal", signIn: credentialTestNetworkJwt(t, credentialTestNetworkId), may: true},
		{name: "an Owner", signIn: member, status: http.StatusOK, role: "owner", may: true, asks: 1},
		{name: "an Admin", signIn: member, status: http.StatusOK, role: "admin", asks: 1},
		{name: "a Member", signIn: member, status: http.StatusOK, role: "member", asks: 1},
		{name: "a network that isn't listed", signIn: member, status: http.StatusOK, fails: true, asks: 1},
		{name: "no answer", signIn: member, status: http.StatusServiceUnavailable, fails: true, asks: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			asks := 0
			ctx, api := newTestApi(t, newTestSessionServer(func(request testSessionRequest) (int, any) {
				if request.path != "/account/networks" || request.authorization != "Bearer "+test.signIn {
					return http.StatusBadRequest, nil
				}
				asks += 1
				networks := []map[string]any{{"network_id": sidecar.NewId().String(), "role": "owner"}}
				if test.role != "" {
					networks = append(networks, map[string]any{"network_id": credentialTestNetworkId, "role": test.role})
				}
				return test.status, map[string]any{"networks": networks}
			}))
			api.SetByJwt(test.signIn)
			may, err := sidecarMayStartNetwork(ctx, api)
			if may != test.may || (err != nil) != test.fails || test.status == http.StatusOK && asks != test.asks {
				t.Fatalf("may start %t after %d asks: %v", may, asks, err)
			}
		})
	}
}

// The start binds a client of the account's own, named as the device is, in place of the device's child.
func TestSidecarStartNetworkMintsOnTheAccountsSignIn(t *testing.T) {
	core := httptest.NewServer(newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/sidecar/bind":
			var args struct{ Binding []byte }
			if err := json.Unmarshal(request.body, &args); err == nil {
				if binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding); err == nil {
					return http.StatusOK, map[string]int64{"generation": binding.Generation}
				}
			}
			return http.StatusBadRequest, nil
		case "/network/remove-client":
			return http.StatusOK, map[string]any{}
		case "/sidecar/limits":
			// a plan whose storage is hosted, so the network's store is there before its first device starts it
			return http.StatusOK, &sidecar.QuotaLimits{Tier: "pro", Limits: map[string]int64{}}
		}
		return http.StatusNotFound, nil
	}))
	t.Cleanup(core.Close)
	childId, firstId := sidecar.NewId(), sidecar.NewId()
	childToken := testSidecarChildToken(t, credentialTestNetworkId, childId.String(), 0)
	// a client of the account's own says in its token what it can't do
	firstToken := credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "client_id": firstId.String(), "device_id": credentialTestDeviceId,
		"admin_refused": true, "strict_exp": true, "declares_no_egress": true,
	})
	signIn, deviceToken := credentialTestNetworkJwt(t, credentialTestNetworkId), credentialTestClientJwt(t, credentialTestNetworkId, "device")
	refused, named := true, true
	mints := []*sidecarChildMintArgs{}
	device := newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/clients":
			if !named {
				return http.StatusServiceUnavailable, nil
			}
			return http.StatusOK, map[string]any{"clients": []map[string]any{
				{"client_id": sidecar.NewId(), "description": "Another device"},
				{"client_id": credentialTestClientId, "description": "Pixel", "device_name": "Dana's phone"},
			}}
		case "/network/auth-client":
			args := &sidecarChildMintArgs{}
			if err := json.Unmarshal(request.body, args); err != nil || !args.AdminRefused || !args.StrictExp || !args.DeclaresNoEgress {
				return http.StatusBadRequest, nil
			}
			reply := map[string]any{"admin_refused": true, "strict_exp": true, "declares_no_egress": true}
			switch {
			case args.SourceClientId != nil && request.authorization == "Bearer "+deviceToken:
				reply["by_client_jwt"], reply["client_id"] = childToken, childId
			case args.SourceClientId == nil && request.authorization == "Bearer "+signIn:
				mints = append(mints, args)
				if refused {
					return http.StatusOK, map[string]any{"error": map[string]any{"client_limit_exceeded": true}}
				}
				reply["by_client_jwt"], reply["client_id"] = firstToken, firstId
			default:
				return http.StatusForbidden, nil
			}
			return http.StatusOK, reply
		case "/auth/refresh":
			return http.StatusServiceUnavailable, nil
		}
		return http.StatusNotFound, nil
	})
	ctx, api := newTestApi(t, device)
	api.SetByJwt(signIn)
	api.mutex.Lock()
	api.byJwt, api.networkByJwt = deviceToken, signIn
	api.mutex.Unlock()
	world := newTestSidecarWorld(t)
	local := openTestEnrollingSidecar(t, world, core.URL)
	callback, results := testSidecarResultCallback()
	local.EnrollWithDevice(&testSidecarEnrollmentDevice{api: api}, callback)
	if result := <-results; !result.Ok {
		t.Fatalf("enrollment refused: %s", result.Message)
	}
	sidecarId := local.GetSidecarId().String()
	storeOpens := func() {
		t.Helper()
		for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(10 * time.Millisecond) {
			if _, open := local.Core().NetworkStartStore(); open {
				return
			}
			if time.Now().After(end) {
				t.Fatal("the network's store is not known to be there")
			}
		}
	}
	storeOpens()

	var refusal *sidecarChildMintRefusal
	if err := local.startNetwork(ctx, api); !errors.As(err, &refusal) || refusal.code == SidecarCodeNetworkStartSignIn {
		t.Fatalf("a refused client: %v", err)
	}
	if local.GetNetworkStart() != "" || local.GetSidecarId().String() != sidecarId {
		t.Fatalf("a refused start left %q", local.GetNetworkStart())
	}
	refused, named = false, false
	if err := local.startNetwork(ctx, api); err != nil {
		t.Fatal(err)
	}
	if local.GetNetworkStart() != SidecarNetworkStartAsked || local.GetSidecarId().String() != sidecarId {
		t.Fatalf("after the start: %q", local.GetNetworkStart())
	}
	if len(mints) != 2 || mints[0].Description != "Dana's phone" || mints[1].Description != sidecarChildDescription {
		t.Fatalf("minted %d clients of the account's own", len(mints))
	}
	// asked again, it goes on with the client it has
	if err := local.startNetwork(ctx, api); err != nil || len(mints) != 2 {
		t.Fatalf("asked again it minted %d: %v", len(mints), err)
	}

	api.mutex.Lock()
	api.networkByJwt = ""
	api.mutex.Unlock()
	if _, err := sidecarMayStartNetwork(ctx, api); !errors.As(err, &refusal) || refusal.code != SidecarCodeNetworkStartSignIn {
		t.Fatalf("without a sign-in: %v", err)
	}
	world.close(t, local)
	if err := local.startNetwork(context.Background(), api); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("a closed one: %v", err)
	}
}

// In a store of its own the network starts on the client the device has: nothing is minted, and the session that
// refreshes that client's token goes on, since the generation it serves does.
func TestSidecarStartNetworkInItsOwnStoreKeepsTheSession(t *testing.T) {
	// as an app's build links it with its engines
	sidecar.LinkStorageService()
	core := httptest.NewServer(newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/sidecar/bind":
			var args struct{ Binding []byte }
			if err := json.Unmarshal(request.body, &args); err == nil {
				if binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding); err == nil {
					return http.StatusOK, map[string]int64{"generation": binding.Generation}
				}
			}
			return http.StatusBadRequest, nil
		case "/sidecar/limits":
			// a plan whose storage is the network's devices' own
			return http.StatusOK, &sidecar.QuotaLimits{Tier: "free", Limits: map[string]int64{}}
		}
		return http.StatusNotFound, nil
	}))
	t.Cleanup(core.Close)
	childId := sidecar.NewId()
	childToken := testSidecarChildToken(t, credentialTestNetworkId, childId.String(), 0)
	signIn, deviceToken := credentialTestNetworkJwt(t, credentialTestNetworkId), credentialTestClientJwt(t, credentialTestNetworkId, "device")
	var mints atomic.Int64
	device := newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			mints.Add(1)
			return http.StatusOK, map[string]any{
				"admin_refused": true, "strict_exp": true, "declares_no_egress": true, "by_client_jwt": childToken, "client_id": childId,
			}
		case "/auth/refresh":
			return http.StatusServiceUnavailable, nil
		}
		return http.StatusNotFound, nil
	})
	ctx, api := newTestApi(t, device)
	api.SetByJwt(signIn)
	api.mutex.Lock()
	api.byJwt, api.networkByJwt = deviceToken, signIn
	api.mutex.Unlock()
	world := newTestSidecarWorld(t)
	local := world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.ApiUrl, settings.PlatformUrl = core.URL, "wss://127.0.0.1:1"
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
		storageEngines: func(*sidecar.SidecarStorageSettings) sidecar.SidecarStorageEngines {
			return func(*sidecar.ServiceHost) (sidecar.HttpEngine, sidecar.HttpEngine, error) {
				return testStorageNoEngine{}, testStorageNoEngine{}, nil
			}
		},
	})
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	callback, results := testSidecarResultCallback()
	local.EnrollWithDevice(&testSidecarEnrollmentDevice{api: api}, callback)
	if result := <-results; !result.Ok {
		t.Fatalf("enrollment refused: %s", result.Message)
	}
	for end := time.Now().Add(testSidecarTimeout); ; <-time.After(10 * time.Millisecond) {
		mode, open := local.Core().NetworkStartStore()
		if mode == sidecar.StorageModeIsland && open {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the device's own store is not known to be there: %q, open %t: %+v", mode, open, local.Core().StorageStatus())
		}
	}
	// what the core's generation follows, and what the next one would find
	source := local.host.TokenSource()
	if source == nil {
		t.Fatal("the enrolled device has no session")
	}

	if err := local.startNetwork(ctx, api); err != nil {
		t.Fatal(err)
	}
	if start := local.GetNetworkStart(); start != SidecarNetworkStartAsked {
		t.Fatalf("after the start: %q", start)
	}
	if minted := mints.Load(); minted != 1 {
		t.Fatalf("minted %d clients, want the enrollment's alone", minted)
	}
	if kept := local.host.TokenSource(); kept != source {
		t.Fatalf("the start put %v in place of the session", kept)
	}
	if byJwt, err := source.ByJwt(); err != nil || byJwt != childToken {
		t.Fatalf("the device's session holds its token no more: %v", err)
	}
}
