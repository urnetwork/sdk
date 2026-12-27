package sdk

// The account's sign-in beside a device that stays signed in (api_account_sign_in.go; §18.7, D-SDK-11).

import (
	"context"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect"
)

// An app started again: its store holds the device's client alone, and its device runs.
func newAccountSignInTestApp(t *testing.T, home string, sessionOnly bool, clientJwt string) (*renewalTestApi, *LocalState) {
	t.Helper()
	localState := newTestSealedLocalState(t, home, nil, sessionOnly)
	if err := localState.SetByClientJwt(clientJwt); err != nil {
		t.Fatal(err)
	}
	r := newRenewalTestApi(t)
	r.startDevice(t, localState, clientJwt)
	connect.AssertEqual(t, r.api.HasNetworkCredential(), false)
	return r, localState
}

func TestAccountSignInIsKeptForTheSession(t *testing.T) {
	home := t.TempDir()
	now := renewalTestBaseTime
	networkJwt := renewalTestNetworkJwt(t, now, now.Add(30*24*time.Hour), "again")
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	r, localState := newAccountSignInTestApp(t, home, true, clientJwt)
	instanceId := localState.GetInstanceId().String()

	connect.AssertEqual(t, r.api.keepAccountSignIn(networkJwt, localState), AccountSignInKept)
	connect.AssertEqual(t, r.api.HasNetworkCredential(), true)
	// the device is the one it was
	connect.AssertEqual(t, r.api.GetByJwt(), clientJwt)
	connect.AssertEqual(t, localState.GetByClientJwt(), clientJwt)
	connect.AssertEqual(t, localState.GetInstanceId().String(), instanceId)
	r.requireNoLogout(t)
	// a program that reads the file reads no sign-in
	connect.AssertEqual(t, localState.GetByJwt(), "")
	requireNoSecretInAuthStateFile(t, testAuthStateFile(t, home), networkJwt)

	// the account's calls go, with the sign-in
	done := make(chan error, 1)
	go func() {
		done <- awaitApiCall(func(cb connect.ApiCallback[*NetworkDeleteResult]) { r.api.NetworkDelete(cb) })
	}()
	admin := r.transport.take(t)
	connect.AssertEqual(t, admin.path, "/auth/network-delete")
	connect.AssertEqual(t, admin.byJwt, networkJwt)
	admin.answer("{}")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Before a device runs, the store's client says whose the sign-in must be.
func TestAccountSignInBeforeTheDeviceStarts(t *testing.T) {
	home := t.TempDir()
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	localState := newTestSealedLocalState(t, home, nil, true)
	if err := localState.SetByClientJwt(clientJwt); err != nil {
		t.Fatal(err)
	}
	r := newRenewalTestApi(t)
	connect.AssertEqual(t, r.api.keepAccountSignIn(networkJwt, localState), AccountSignInKept)
	r.startDevice(t, localState, clientJwt)
	connect.AssertEqual(t, r.api.HasNetworkCredential(), true)
	connect.AssertEqual(t, r.api.GetByJwt(), clientJwt)
	connect.AssertEqual(t, localState.GetByJwt(), "")
}

// Between two runs of the device the API's calls carry the client, and the sign-in made since the start stays for the
// next one. A stored network credential goes first, and somebody else's sign-in goes away.
func TestAuthorizationIsRestoredWithoutADevice(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")

	launched := newRenewalTestApi(t)
	signedOut := newTestSealedLocalState(t, t.TempDir(), nil, true)
	launched.api.restoreAuthorization(signedOut)
	connect.AssertEqual(t, launched.api.GetByJwt(), "")
	if err := signedOut.SetByClientJwt(clientJwt); err != nil {
		t.Fatal(err)
	}
	launched.api.restoreAuthorization(signedOut)
	connect.AssertEqual(t, launched.api.GetByJwt(), clientJwt)
	connect.AssertEqual(t, launched.api.HasNetworkCredential(), false)

	localState := signedOut
	owner := launched.startDevice(t, localState, clientJwt)
	connect.AssertEqual(t, launched.api.keepAccountSignIn(networkJwt, localState), AccountSignInKept)
	launched.api.closeDeviceOwner(owner)
	connect.AssertEqual(t, launched.api.GetByJwt(), "")
	launched.api.restoreAuthorization(localState)
	connect.AssertEqual(t, launched.api.GetByJwt(), clientJwt)
	connect.AssertEqual(t, launched.api.HasNetworkCredential(), true)
	launched.startDevice(t, localState, clientJwt)
	connect.AssertEqual(t, launched.api.HasNetworkCredential(), true)
	launched.requireNoLogout(t)

	stored := newTestSealedLocalState(t, t.TempDir(), nil, false)
	if err := stored.SetByJwt(networkJwt); err != nil {
		t.Fatal(err)
	}
	if err := stored.SetByClientJwt(clientJwt); err != nil {
		t.Fatal(err)
	}
	relaunched := newRenewalTestApi(t)
	relaunched.api.restoreAuthorization(stored)
	connect.AssertEqual(t, relaunched.api.GetByJwt(), networkJwt)

	// a stored one that the server refused isn't taken up again, now or by the next device
	refused := newRenewalTestApi(t)
	refused.api.networkByJwtRejected = networkJwt
	refused.api.restoreAuthorization(stored)
	connect.AssertEqual(t, refused.api.GetByJwt(), clientJwt)
	connect.AssertEqual(t, refused.api.HasNetworkCredential(), false)
	refused.startDevice(t, stored, clientJwt)
	connect.AssertEqual(t, refused.api.HasNetworkCredential(), false)

	for name, claims := range map[string]gojwt.MapClaims{
		"another network":           {"network_id": credentialTestOtherNetworkId, "user_id": credentialTestUserId},
		"another person of the one": {"network_id": credentialTestNetworkId, "user_id": NewId().String()},
	} {
		claims["client_id"], claims["device_id"] = credentialTestClientId, credentialTestDeviceId
		otherClientJwt := credentialTestJwt(t, claims)
		other := newTestSealedLocalState(t, t.TempDir(), nil, true)
		if err := other.SetByClientJwt(otherClientJwt); err != nil {
			t.Fatal(err)
		}
		api := newRenewalTestApi(t).api
		connect.AssertEqual(t, api.keepAccountSignIn(networkJwt, localState), AccountSignInKept)
		api.restoreAuthorization(other)
		if api.GetByJwt() != otherClientJwt || api.HasNetworkCredential() {
			t.Errorf("%s: the sign-in of before stayed", name)
		}
	}
}

// Another account, and what is no person's sign-in, change nothing.
func TestAccountSignInOfSomebodyElseIsRefused(t *testing.T) {
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	otherUserId := NewId().String()
	for _, c := range []struct {
		name  string
		byJwt string
		want  string
	}{
		{"another network", credentialTestNetworkJwt(t, credentialTestOtherNetworkId), AccountSignInOtherAccount},
		{"another person of the network", credentialTestJwt(t, gojwt.MapClaims{
			"network_id": credentialTestNetworkId, "user_id": otherUserId, "network_name": "credential-test",
		}), AccountSignInOtherAccount},
		{"another member of the team", credentialTestJwt(t, gojwt.MapClaims{
			"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": otherUserId,
			"network_name": "credential-test",
		}), AccountSignInOtherAccount},
		{"a device's client", credentialTestClientJwt(t, credentialTestNetworkId, "other"), AccountSignInNotUsable},
		{"an API key", "urn_synthetic", AccountSignInNotUsable},
		{"nothing", "", AccountSignInNotUsable},
	} {
		home := t.TempDir()
		r, localState := newAccountSignInTestApp(t, home, true, clientJwt)
		before := string(testAuthStateFile(t, home))
		if got := r.api.keepAccountSignIn(c.byJwt, localState); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if r.api.HasNetworkCredential() || r.api.GetByJwt() != clientJwt || string(testAuthStateFile(t, home)) != before {
			t.Errorf("%s: the refused sign-in changed something", c.name)
		}
	}

	// an app that isn't signed in takes its ordinary sign-in
	signedOut := newTestSealedLocalState(t, t.TempDir(), nil, true)
	r := newRenewalTestApi(t)
	connect.AssertEqual(t, r.api.keepAccountSignIn(credentialTestNetworkJwt(t, credentialTestNetworkId), signedOut), AccountSignInNotUsable)
	connect.AssertEqual(t, r.api.HasNetworkCredential(), false)
}

// A store that keeps the sign-in, sealed or not, stores the new one beside the same client, and the notice that asked
// for it ends.
func TestAccountSignInIsStoredWhereTheStoreKeepsIt(t *testing.T) {
	home := t.TempDir()
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	localState := newTestSealedLocalState(t, home, nil, false)
	if err := localState.SetByClientJwt(clientJwt); err != nil {
		t.Fatal(err)
	}
	if err := localState.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		state.setAccountSignInRequired(true, "")
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	r := newRenewalTestApi(t)
	r.startDevice(t, localState, clientJwt)
	connect.AssertEqual(t, r.api.HasAccountSignInNotice(), true)

	connect.AssertEqual(t, r.api.keepAccountSignIn(networkJwt, localState), AccountSignInKept)
	connect.AssertEqual(t, r.api.HasAccountSignInNotice(), false)
	connect.AssertEqual(t, localState.GetByJwt(), networkJwt)
	connect.AssertEqual(t, localState.GetByClientJwt(), clientJwt)

	relaunched := newRenewalTestApi(t)
	relaunchedState := newTestSealedLocalState(t, home, nil, false)
	relaunched.startDevice(t, relaunchedState, clientJwt)
	connect.AssertEqual(t, relaunched.api.HasNetworkCredential(), true)
	connect.AssertEqual(t, relaunched.api.HasAccountSignInNotice(), false)
}

// An update that turns the rule on finds a sign-in from an earlier run. It goes once the server says that the account
// has a sign-in method, and works on until the app ends. A guest network's stays, or its person could never come back.
func TestStoredSignInEndsOnlyWithAWayBack(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	for _, c := range []struct {
		name   string
		answer string
		stored string
	}{
		{"an account", `{}`, ""},
		{"a guest network", `{"guest":true}`, networkJwt},
	} {
		home := t.TempDir()
		before := newTestSealedLocalState(t, home, nil, false)
		if err := before.SetByJwt(networkJwt); err != nil {
			t.Fatal(err)
		}
		if err := before.SetByClientJwt(clientJwt); err != nil {
			t.Fatal(err)
		}
		localState := newTestSealedLocalState(t, home, nil, true)
		// nothing has answered yet
		connect.AssertEqual(t, localState.GetByJwt(), networkJwt)

		_, api := newTestApiForURL(t, renewalTestApiUrl)
		asked := make(chan string, 4)
		api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
			asked <- requestUrl + " " + byJwt
			return []byte(c.answer), nil
		})
		installTestDeviceByJwt(t, api, localState, clientJwt, localState.GetInstanceId())
		connect.AssertEqual(t, <-asked, renewalTestApiUrl+"/subscription/balance "+clientJwt)
		for deadline := time.Now().Add(renewalTestStepLimit); localState.storedSignInSettling.Load(); time.Sleep(time.Millisecond) {
			if deadline.Before(time.Now()) {
				t.Fatalf("%s: the read did not end", c.name)
			}
		}
		if got := localState.GetByJwt(); got != c.stored {
			t.Errorf("%s: the store holds %q, want %q", c.name, got, c.stored)
		}
		if !api.HasNetworkCredential() || api.GetByJwt() != clientJwt || localState.GetByClientJwt() != clientJwt {
			t.Errorf("%s: the running app lost its sign-in", c.name)
		}
	}
}
