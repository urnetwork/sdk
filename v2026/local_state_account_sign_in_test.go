package sdk

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A device signed in on dir whose LocalState an earlier sdk left with one
// client token as both credentials: each refresh stored the refreshed client
// token as by_client_jwt and as by_jwt, over the account's sign-in token.
// Returns the client token.
func storeOverwrittenAccountSignIn(t *testing.T, dir string) string {
	t.Helper()
	localState := newLocalState(context.Background(), dir)
	if err := localState.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId)); err != nil {
		t.Fatal(err)
	}
	client := credentialTestClientJwt(t, credentialTestNetworkId, "refreshed")
	if err := localState.SetByClientJwt(client); err != nil {
		t.Fatal(err)
	}
	if err := localState.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		state.ByJwt = client
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	return client
}

// Whether the account needs its sign-in on api, for a reason that names no
// other device: the Sessions screen's sign-in required state, and the cause of
// the notice.
func needsAccountSignIn(t *testing.T, api *Api) bool {
	t.Helper()
	rejected, cause := api.sessionSignInRejection()
	if cause != "" || api.GetAccountSignInRequiredCause() != "" {
		t.Fatalf("cause %q", cause)
	}
	return rejected
}

// An app updated from an sdk that stored refreshed client tokens over the
// account's sign-in token has no account credential any more. The API refuses
// every account call on the device then (ErrNetworkCredentialRequired), and
// nothing said why: the requirement was kept only for a sign-in the server
// rejected. Such a state now is a device whose account sign-in is required:
// the space's start and the device's report the notice, the Sessions screen
// needs a sign-in, and the device stays signed in on its client, whose token
// is never taken for the account's.
func TestOverwrittenAccountSignInIsRequired(t *testing.T) {
	dir := t.TempDir()
	client := storeOverwrittenAccountSignIn(t, dir)

	// before any device (a desktop app's start)
	{
		localState := newLocalState(context.Background(), dir)
		api := newApi(t.Context(), nil, "https://api.example")
		defer api.Close()
		api.adoptStoredAccountSignInRequired(localState)
		if !needsAccountSignIn(t, api) || !api.HasAccountSignInNotice() {
			t.Fatal("the space's start did not say that the account needs a sign-in")
		}
		snapshot, err := localState.GetAuthStateSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		if !snapshot.GetAccountSignInRequired() || snapshot.GetByClientJwt() != client {
			t.Fatal("the stored state is not a device signed in on its client that needs the account's sign-in")
		}
	}

	api, _ := restartAccountSignInTestDevice(t, dir, client)
	if !hearsAccountSignInNotice(api, 5*time.Second) {
		t.Fatal("the device's start did not report the notice")
	}
	if !needsAccountSignIn(t, api) {
		t.Fatal("the Sessions screen did not need a sign-in")
	}
	if api.GetByJwt() != client || api.HasNetworkCredential() {
		t.Fatal("the device did not stay signed in on its client alone")
	}
	err := awaitApiCall(func(callback connect.ApiCallback[*ListApiKeysResult]) {
		api.ListApiKeys(callback)
	})
	if !errors.Is(err, ErrNetworkCredentialRequired) {
		t.Fatalf("an account call without the account's credential: %v", err)
	}
}

// The notice of an overwritten account sign-in ends as any other: its
// dismissal outlives a restart while the account still needs the sign-in, a
// client token refresh changes neither, and the next sign-in ends both.
func TestOverwrittenAccountSignInNoticeEnds(t *testing.T) {
	dir := t.TempDir()
	client := storeOverwrittenAccountSignIn(t, dir)

	api, _ := restartAccountSignInTestDevice(t, dir, client)
	api.DismissAccountSignInNotice()

	api, localState := restartAccountSignInTestDevice(t, dir, client)
	if api.HasAccountSignInNotice() || hearsAccountSignInNotice(api, 200*time.Millisecond) {
		t.Fatal("a dismissed notice came back after a restart")
	}
	if !needsAccountSignIn(t, api) {
		t.Fatal("the dismissal ended the account's sign-in requirement")
	}

	refreshed := credentialTestClientJwt(t, credentialTestNetworkId, "refreshed again")
	if accepted, err := localState.replaceRefreshedByJwt(client, refreshed, localState.GetInstanceId()); err != nil || !accepted {
		t.Fatalf("the refreshed client token was not stored: %t, %v", accepted, err)
	}
	api, localState = restartAccountSignInTestDevice(t, dir, refreshed)
	if api.HasAccountSignInNotice() || !needsAccountSignIn(t, api) {
		t.Fatal("a client token refresh changed the notice or the requirement")
	}

	network := credentialTestNetworkJwt(t, credentialTestNetworkId)
	if err := localState.SetByJwt(network); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetByClientJwt(refreshed); err != nil {
		t.Fatal(err)
	}
	api, localState = restartAccountSignInTestDevice(t, dir, refreshed)
	if api.HasAccountSignInNotice() || needsAccountSignIn(t, api) || !api.HasNetworkCredential() {
		t.Fatal("the sign-in did not end the requirement")
	}
	if snapshot, err := localState.GetAuthStateSnapshot(); err != nil || snapshot.GetAccountSignInRequired() {
		t.Fatal("the stored state still needs the account's sign-in")
	}
}

// A device that keeps its account's sign-in, or an API key as it, needs none.
func TestKeptAccountSignInIsNotRequired(t *testing.T) {
	for name, network := range map[string]string{
		"sign-in token": credentialTestNetworkJwt(t, credentialTestNetworkId),
		"api key":       apiKeyPrefix + "synthetic",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			client := credentialTestClientJwt(t, credentialTestNetworkId, "device")
			localState := newLocalState(context.Background(), dir)
			if err := localState.SetByJwt(network); err != nil {
				t.Fatal(err)
			}
			if err := localState.SetByClientJwt(client); err != nil {
				t.Fatal(err)
			}
			api, _ := restartAccountSignInTestDevice(t, dir, client)
			if api.HasAccountSignInNotice() || needsAccountSignIn(t, api) || !api.HasNetworkCredential() {
				t.Fatal("a device with its account's sign-in needs another")
			}
		})
	}
}
