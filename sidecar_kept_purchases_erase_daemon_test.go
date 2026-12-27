//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

// The purchases that a computer keeps go with the network, whoever of it left them: its one
// state doesn't say whose it is.

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Has the daemon's app keep a payment of two people in each of networkIds.
func testKeepOnComputer(t *testing.T, hold *SidecarDaemon, networkIds ...sidecar.Id) (requireKept func(when string, wanted ...sidecar.Id)) {
	t.Helper()
	hold.localState = newLocalState(t.Context(), t.TempDir())
	store := hold.localState.keptPurchases()
	people := []string{testKeptUserId, testKeptMemberId}
	for _, networkId := range networkIds {
		for _, userId := range people {
			owner := keptPurchaseOwner{networkId: networkId.String(), userId: userId}
			if ok, err := store.swap(owner, "compute-1", "", keptPurchase{text: `{"member_id":""}`}); !ok || err != nil {
				t.Fatal(ok, err)
			}
		}
	}
	return func(when string, wanted ...sidecar.Id) {
		t.Helper()
		left := map[string]int{}
		if err := store.erase(func(owner keptPurchaseOwner, _ string, _ keptPurchaseHead) bool {
			left[owner.networkId] += 1
			return false
		}); err != nil {
			t.Fatal(err)
		}
		for _, networkId := range wanted {
			if left[networkId.String()] != len(people) {
				t.Fatalf("%s: %v are kept", when, left)
			}
		}
		if len(left) != len(wanted) {
			t.Fatalf("%s: %v are kept", when, left)
		}
	}
}

func TestSidecarDaemonErasesTheKeptPurchasesOfEarlierSignIns(t *testing.T) {
	api := testingSidecarDaemonApi(t)
	test := newTestingSidecarDaemon(t, api, &SidecarDaemonSettings{InApp: true})
	defer test.hold.Close()
	host := &testingLeftHost{testingSignOutHost: &testingSignOutHost{testingSidecarDaemonHost: test.host}}
	host.some.Store(true)
	host.both.Store(true)
	test.hold.host = host
	requireKept := testKeepOnComputer(t, test.hold, testingLeftNetworkId, testingLeftOtherId)
	erase := func(networkId sidecar.Id) *SidecarResult {
		callback, results := testSidecarResultCallback()
		test.hold.EraseLeftData(sidecarStringListOf([]string{sidecarLeftId(test.hold.instance(), networkId.String())}), callback)
		return <-results
	}
	if result := erase(testingLeftNetworkId); result.Ok {
		t.Fatal("erased while somebody is signed in")
	}
	requireKept("while somebody is signed in", testingLeftNetworkId, testingLeftOtherId)
	api.SetByJwt("")
	host.other.Store(true)
	if result := erase(testingLeftNetworkId); result.Ok {
		t.Fatal("erased while an ur of somebody's runs")
	}
	requireKept("while an ur of somebody's runs", testingLeftNetworkId, testingLeftOtherId)
	host.other.Store(false)
	if result := erase(testingLeftNetworkId); !result.Ok {
		t.Fatalf("the erase: %+v", *result)
	}
	requireKept("after the chosen one", testingLeftOtherId)
	// the page of the sign-in form
	page := &sidecarDaemonLeftSource{daemon: func(context.Context) *SidecarDaemon { return test.hold }}
	if err := page.eraseLeftData(t.Context(), sidecarStringListOf([]string{sidecarLeftId(test.hold.instance(), testingLeftOtherId.String())})); err != nil {
		t.Fatal(err)
	}
	requireKept("after the other")
}

func TestSidecarDaemonErasesTheKeptPurchasesOfADeletedNetwork(t *testing.T) {
	test := newTestingDeletedDaemon(t, false)
	defer test.close()
	networkId, otherId := test.daemon.networkId, sidecar.NewId()
	requireKept := testKeepOnComputer(t, test.hold, networkId, otherId)
	page := test.open(networkId.String())
	defer page.Close()
	test.untilShown(page, SidecarDeletedNetworkOffer)
	test.eventually("the erase may be asked", func() bool { return page.GetSnapshot().CanErase })
	requireKept("before the yes", networkId, otherId)
	page.Erase(networkId.String())
	test.eventually("the services stop", func() bool { return test.host.stops.Load() == 1 })
	requireKept("after the yes", otherId)
}
