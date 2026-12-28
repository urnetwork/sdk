//go:build !ios_extension && !js && !ios && !android

package sdk

// The purchases that a phone keeps go with the person's own state of the network, and what
// is another person's or another network's stays (sidecar_kept_purchases_erase.go).

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
)

const testKeptMateId = "01936f7a-0000-7000-8000-0000000000d1"

// What one phone keeps, by who left it: the person of testAppInstance, a mate in the same
// network, and the person in another network.
var testKeptPeople = map[string]struct {
	owner    keptPurchaseOwner
	memberId string
}{
	"mine":      {owner: keptPurchaseOwner{networkId: testAppNetworkId, userId: testKeptUserId}, memberId: testAppMemberId},
	"mate":      {owner: keptPurchaseOwner{networkId: testAppNetworkId, userId: testKeptMateId}, memberId: testAppOtherMemberId},
	"elsewhere": {owner: keptPurchaseOwner{networkId: testAppOtherNetworkId, userId: testKeptUserId}, memberId: testAppMemberId},
}

// Has store keep a payment, a draft and the suggestion of each of them.
func testKeepOfPeople(t *testing.T, store keptPurchaseStore) {
	t.Helper()
	for who, person := range testKeptPeople {
		purchases := newSidecarKeptPurchasesOf(store, person.owner, person.memberId)
		for _, name := range []string{"compute-1", "team-1", sidecarKeptSeats, sidecarKeptDraft, sidecarKeptSuggestion} {
			if ok, err := store.swap(person.owner, name, "", newSidecarKeptPurchase(purchases.head(0, 0))); !ok || err != nil {
				t.Fatalf("%s of %s: %t %v", name, who, ok, err)
			}
		}
	}
}

func testRequireKeptOf(t *testing.T, when string, store keptPurchaseStore, wanted ...string) {
	t.Helper()
	left := []string{}
	for _, who := range slices.Sorted(maps.Keys(testKeptPeople)) {
		kept, err := store.read(testKeptPeople[who].owner)
		if err != nil || len(kept) != 0 && len(kept) != 5 {
			t.Fatalf("%s: %d are kept of %s: %v", when, len(kept), who, err)
		}
		if len(kept) != 0 {
			left = append(left, who)
		}
	}
	slices.Sort(wanted)
	if !slices.Equal(left, wanted) {
		t.Fatalf("%s: kept of %v, not of %v", when, left, wanted)
	}
}

// The network space of an app with nobody signed in, whose purchases are in store.
func testKeptSpace(store keptPurchaseStore) *NetworkSpace {
	return &NetworkSpace{api: &Api{keptPurchases: store}}
}

// The deletion that was confirmed here takes them before the state, and once more at the next
// start where the app ended in between.
func TestSidecarAppHostErasesTheKeptPurchasesOfWhatWasDeletedHere(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		store := newTestKeptPurchases(t, "")
		testKeepOfPeople(t, store)
		sidecarViewSettle()
		host.device.space = testKeptSpace(store)
		host.SetDevice(host.device)
		role := host.front("online", "")
		testRequireKeptOf(t, "while they are signed in", store, "mine", "mate", "elsewhere")

		host.EraseDeletedNetwork(testAppNetworkId, nil)
		role.finishClose()
		erase := host.requireErases(1)[0]
		testRequireKeptOf(t, "as the state goes", store, "mate", "elsewhere")
		erase.answer <- errors.New("busy")
		sidecarViewSettle()

		// the app ended before the purchases went
		connect.AssertEqual(t, store.erase(func(keptPurchaseOwner, string, keptPurchaseHead) bool { return true }), nil)
		testKeepOfPeople(t, store)
		next := host.restart()
		next.SetDevice(next.device)
		next.SetUserUnlocked(true)
		next.SetForeground(true)
		sidecarViewSettle()
		testRequireKeptOf(t, "after the next start", store, "mate", "elsewhere")
	})
}

// A network that was deleted elsewhere takes nothing until the person says so on its page.
func TestSidecarAppHostKeepsPurchasesUntilTheYes(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		store := newTestKeptPurchases(t, "")
		testKeepOfPeople(t, store)
		sidecarViewSettle()
		host.device.space = testKeptSpace(store)
		host.SetDevice(host.device)
		role := host.front("online", "")
		page := host.deletedPage()
		host.platform.ends(host.device, AuthLogoutCauseNetworkDeleted)
		host.SetDevice(nil)
		role.finishClose()
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().StateId, SidecarDeletedNetworkOffer)
		testRequireKeptOf(t, "before the yes", store, "mine", "mate", "elsewhere")
		page.Erase(page.GetSnapshot().Key)
		sidecarViewSettle()
		host.requireErases(1)[0].answer <- nil
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().StateId, SidecarDeletedNetworkErased)
		testRequireKeptOf(t, "after the yes", store, "mate", "elsewhere")
	})
}

// "Erase this device's data" takes them with the networks that were left chosen, on the disk
// of the app with nobody signed in.
func TestSidecarAppHostErasesTheKeptPurchasesOfEarlierSignIns(t *testing.T) {
	phone := newTestAppPhone(t)
	signedOut := NewAsyncLocalState(t.TempDir())
	defer signedOut.Close()
	store := signedOut.GetLocalState().keptPurchases()
	nobody := testKeptSpace(store)
	nobody.asyncLocalState = signedOut
	testKeepOfPeople(t, store)
	instances := []string{}
	for _, memberId := range []string{testAppMemberId, testAppOtherMemberId} {
		phone.sidecarOf(testAppMemberClaims(memberId))
		instances = append(instances, phone.host.GetSnapshot().Instance)
		phone.signOut()
	}
	connect.AssertEqual(t, instances, []string{testAppInstance, testAppOtherMembersInstance})
	if left := phone.leftData(nobody); left.Networks.Len() != 2 {
		t.Fatalf("with nobody signed in: %+v", left)
	}
	testRequireKeptOf(t, "before the yes", store, "mine", "mate", "elsewhere")
	if result := phone.eraseLeftData(nobody, sidecarLeftId(instances[1], testAppNetworkId)); !result.Ok {
		t.Fatalf("the erase of the mate's: %+v", *result)
	}
	testRequireKeptOf(t, "after the mate's erase", store, "mine", "elsewhere")
	if result := phone.eraseLeftData(nobody); !result.Ok {
		t.Fatalf("the erase of the rest: %+v", *result)
	}
	testRequireKeptOf(t, "after the rest", store, "elsewhere")
}
