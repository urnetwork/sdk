//go:build !ios_extension && !js

package sdk

// local_state_kept_purchases_test.go -- the purchases under way on a device's disk: whose
// they are before and after a Sidecar, over a Team and over a sign-out, what a write that
// is cut off leaves, and what the deletion of a network or an account takes.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

// Each step opens the disk anew, as the app does after it was closed. What was deleted is
// remembered until then alone: nobody signs in to it again.
func TestKeptPurchasesOnTheDisk(t *testing.T) {
	home := t.TempDir()
	testKeptPurchaseStore(t, func() keptPurchaseStore { return newLocalState(t.Context(), home).keptPurchases() })
}

func testKeptFiles(t *testing.T, localState *LocalState) (names []string) {
	t.Helper()
	entries, err := os.ReadDir(localState.localStorageDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), keptPurchaseFilePrefix) {
			names = append(names, entry.Name())
		}
	}
	return names
}

// A payment's write that fails leaves the one before it whole and says so. What the app's
// end left of a write is no payment, and goes.
func TestKeptPurchaseIsWholeOrNotThere(t *testing.T) {
	localState := newLocalState(t.Context(), t.TempDir())
	store := localState.keptPurchases()
	first, second := keptPurchase{text: `{"until_millis":1}`}, keptPurchase{text: `{"until_millis":2}`}
	if ok, err := store.swap(testKeptOwner, "compute-1", "", first); !ok || err != nil {
		t.Fatal(ok, err)
	}
	localState.testingBeforePreferenceCommit = func(string) error { return errTestKeptFull }
	for _, name := range []string{"compute-1", "compute-2"} {
		was := map[string]string{"compute-1": first.text}[name]
		if ok, err := store.swap(testKeptOwner, name, was, second); ok || !errors.Is(err, errTestKeptFull) {
			t.Fatalf("%s: %t %v", name, ok, err)
		}
	}
	localState.testingBeforePreferenceCommit = nil
	left := filepath.Join(localState.localStorageDir, keptPurchaseNameFor(keptPurchaseFilePrefix, testKeptOwner, "draft")+".tmp")
	if err := os.WriteFile(left, []byte("half a dra"), LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
	kept, err := store.read(testKeptOwner)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, kept, map[string]string{"compute-1": first.text})
	connect.AssertEqual(t, len(testKeptFiles(t, localState)), 1)
	if info, err := os.Stat(filepath.Join(localState.localStorageDir, testKeptFiles(t, localState)[0])); err != nil || info.Mode().Perm() != LocalStorageFilePermissions {
		t.Fatalf("others can read it: %v %v", info, err)
	}
}

// An account's sign-in, an Api of its own as each start has one, over one disk.
func testKeptApi(t *testing.T, localState *LocalState, claims gojwt.MapClaims) *Api {
	t.Helper()
	_, api, _ := newCredentialRecordingApi(t)
	api.setKeptPurchaseStore(localState.keptPurchases())
	api.SetByJwt(credentialTestJwt(t, claims))
	return api
}

// One rule says whose a payment is. The person finds theirs before their Sidecar opened and
// after it, when the network became a Team and they a member of it, and after they left
// another Team, signed out and in again. Nobody else does, on the same device or in the
// same network.
func TestKeptPurchaseIsFoundByThePersonAlone(t *testing.T) {
	home := t.TempDir()
	mine := gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": credentialTestUserId}
	localState := newLocalState(t.Context(), home)
	purchases := newSidecarKeptPurchases(testKeptApi(t, localState, mine))
	ok, err := purchases.hold("compute-1", sidecarKeptComputePayment, newSidecarKeptPurchase(purchases.head(0, 0)), func(string) bool { return true })
	connect.AssertEqual(t, []any{ok, err}, []any{true, nil})
	finds := func(when string, wanted bool, claims gojwt.MapClaims) {
		t.Helper()
		found, err := newSidecarKeptPurchases(testKeptApi(t, newLocalState(t.Context(), home), claims)).found()
		if _, ok := found["compute-1"]; ok != wanted || err != nil {
			t.Fatalf("%s: %v %v", when, found, err)
		}
	}
	finds("at the next start", true, mine)
	finds("with a Sidecar, as a client of the device", true, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "client_id": credentialTestKeyClientId, "device_id": credentialTestDeviceId,
	})
	finds("as the Owner of a Team", true, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": credentialTestKeyClientId, "client_id": NewId().String(),
	})
	finds("with a new membership of it", true, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": NewId().String(),
	})
	finds("in another Team that they joined", false, gojwt.MapClaims{
		"network_id": credentialTestOtherNetworkId, "user_id": credentialTestUserId, "member_id": NewId().String(),
	})
	finds("after they left that one", true, mine)
	finds("as a mate of the same network", false, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": NewId().String(), "member_id": NewId().String(),
	})

	connect.AssertEqual(t, localState.Logout(), nil)
	finds("after a sign-out and a sign-in", true, mine)
	connect.AssertEqual(t, len(testKeptFiles(t, localState)), 1)
	if purchases := newSidecarKeptPurchases(testKeptApi(t, localState, gojwt.MapClaims{"network_id": credentialTestNetworkId})); purchases != nil {
		t.Fatal("kept for a sign-in that names nobody")
	}
}

// The service's yes to a deletion takes what is kept of the network, and of all networks of
// the person with their account. A refusal and an answer that didn't come take nothing, and
// neither goes what is another person's.
func TestKeptPurchasesGoWithTheDeletion(t *testing.T) {
	otherUserId := credentialTestKeyClientId
	owners := map[string]keptPurchaseOwner{
		"here":      {networkId: credentialTestNetworkId, userId: credentialTestUserId},
		"elsewhere": {networkId: credentialTestOtherNetworkId, userId: credentialTestUserId},
		"mate":      {networkId: credentialTestNetworkId, userId: otherUserId},
	}
	for _, test := range []struct {
		name   string
		team   bool
		answer string
		err    error
		left   []string
	}{
		{name: "the account", answer: `{"deleted_network_id":"` + credentialTestNetworkId + `"}`, left: []string{"mate"}},
		{name: "the Team", team: true, answer: "{}", left: []string{"elsewhere", "mate"}},
		{name: "a refusal", answer: `{"error":{"message":"retry"}}`, left: []string{"here", "elsewhere", "mate"}},
		{name: "a refusal of the Team", team: true, answer: `{"error":{"message":"retry"}}`, left: []string{"here", "elsewhere", "mate"}},
		{name: "no answer", err: errors.New("the line was cut"), left: []string{"here", "elsewhere", "mate"}},
	} {
		localState := newLocalState(t.Context(), t.TempDir())
		store := localState.keptPurchases()
		for name, owner := range owners {
			for _, purchase := range []string{"compute-1", "team-1", "seats", "draft", "suggestion"} {
				if ok, err := store.swap(owner, purchase, "", keptPurchase{text: `{"member_id":""}`}); !ok || err != nil {
					t.Fatal(name, ok, err)
				}
			}
		}
		claims := gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": credentialTestUserId}
		if test.team {
			claims["member_id"] = credentialTestKeyClientId
		}
		api := testKeptApi(t, localState, claims)
		api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) { return []byte(test.answer), test.err })
		callback, results := connect.NewBlockingApiCallback[*NetworkDeleteResult](t.Context())
		if test.team {
			api.TeamDelete(credentialTestNetworkId, "confirmed-team", credentialTestKeyClientId, callback)
		} else {
			api.NetworkDelete(callback)
		}
		select {
		case <-results:
		case <-t.Context().Done():
			t.Fatal("no answer")
		}
		left := map[string]bool{}
		for _, name := range test.left {
			left[name] = true
		}
		for name, owner := range owners {
			kept, err := store.read(owner)
			if want := map[bool]int{true: 5}[left[name]]; err != nil || len(kept) != want {
				t.Fatalf("%s: %d are kept %s, not %d: %v", test.name, len(kept), name, want, err)
			}
			ok, err := store.swap(owner, "compute-late", "", keptPurchase{text: `{"member_id":""}`})
			if ok != left[name] || (err == nil) != left[name] {
				t.Fatalf("%s: a page that was still open kept one %s: %t %v", test.name, name, ok, err)
			}
		}
	}
}
