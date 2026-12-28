//go:build !ios_extension

// The tests of binding_versions_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of binding_versions_test.go
// builds there.
package sdk

import (
	"context"
	"net/http"
	"testing"
)

// The versions are later on every change of the value read whole, its lists'
// contents included, and the same while nothing changed.
func TestSnapshotVersionsAreLaterOnEveryChange(t *testing.T) {
	var versions snapshotVersions
	withSubscription := func(store string) *AccountDeletionSnapshot {
		subscriptions := NewAccountDeletionSubscriptionList()
		subscriptions.Add(&AccountDeletionSubscription{Store: store})
		return &AccountDeletionSnapshot{ShowWarning: true, Subscriptions: subscriptions}
	}
	first := versions.of(withSubscription("store-a"))
	if again := versions.of(withSubscription("store-a")); again != first {
		t.Fatalf("the same value has version %d after %d", again, first)
	}
	changed := versions.of(withSubscription("store-b"))
	if changed <= first {
		t.Fatalf("a change of the list alone has version %d after %d", changed, first)
	}
	if back := versions.of(withSubscription("store-a")); back <= changed {
		t.Fatalf("a change back has version %d after %d", back, changed)
	}
}

func TestAccountDeletionSnapshotVersionFollowsTheSubscriptions(t *testing.T) {
	// A warning with subscriptions belongs to its opening sign-in.
	api := newTestingAccountDeletionApi(t, testingAccountDeletionNetworkJwt)
	vc := newAccountDeletionViewController(t.Context(), api, defaultAccountDeletionSettings())
	defer vc.Close()
	answered := func(periodEndTime int64) *AccountDeletionSnapshot {
		func() {
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			vc.answered = true
			vc.subscriptions = []*AccountDeletionSubscription{{Store: "store-a", PeriodEndTime: periodEndTime}}
		}()
		return vc.GetSnapshot()
	}
	before := answered(1_000)
	after := answered(2_000)
	if bindingEqual(t, before, after) {
		t.Fatal("a change of the subscriptions alone is the snapshot before through the binding")
	}
	if !bindingEqual(t, after, vc.GetSnapshot()) {
		t.Fatal("a snapshot with nothing changed is a new one")
	}
}

func TestBlockedLocationsSnapshotVersionFollowsTheLists(t *testing.T) {
	vc := newBlockedLocationsViewController(context.Background(), nil)
	defer vc.Close()
	placeId := NewId()
	blocked := func(name string) *BlockedLocationsSnapshot {
		func() {
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			vc.blockedLocations = []*BlockedLocation{{LocationId: placeId, LocationName: name}}
		}()
		return vc.GetSnapshot()
	}
	if bindingEqual(t, blocked("Place A"), blocked("Place B")) {
		t.Fatal("a change of the blocked list alone is the snapshot before through the binding")
	}
}

func TestClientSessionSnapshotVersionFollowsTheSessions(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	vc := NewClientSessionViewControllerWithApi(ctx, api)
	defer vc.Close()
	withSession := func(kind string) *ClientSessionSnapshot {
		sessions := NewNetworkSessionInfoList()
		sessions.Add(&NetworkSessionInfo{SessionId: NewId(), Kind: kind})
		func() {
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			vc.state.Sessions = sessions
		}()
		return vc.GetSnapshot()
	}
	if bindingEqual(t, withSession("kind-a"), withSession("kind-b")) {
		t.Fatal("a change of the sessions alone is the snapshot before through the binding")
	}
}

func TestLocationsSnapshotVersionFollowsTheRows(t *testing.T) {
	vc := newLocationsViewController(context.Background(), nil)
	defer vc.Close()
	placeId := NewId()
	answered := func(name string) *LocationsSnapshot {
		countries := NewConnectLocationList()
		countries.Add(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: placeId}, Name: name})
		func() {
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			vc.nextFilterSequenceNumber = 1
			vc.filteredLocations = &FilteredLocations{Countries: countries}
			vc.filteredLocationsFilter = vc.filter
			vc.filteredLocationState = LocationsLoaded
		}()
		return vc.GetSnapshot()
	}
	before := answered("Place A")
	after := answered("Place B")
	if !before.ShowLocations || !after.ShowLocations {
		t.Fatal("the rows do not show")
	}
	if bindingEqual(t, before, after) {
		t.Fatal("a change of the rows alone is the snapshot before through the binding")
	}
}

func TestManageDevicesSnapshotVersionFollowsTheDevices(t *testing.T) {
	vc := newManageDevicesViewControllerWithApi(context.Background(), nil, defaultManageDevicesSettings())
	defer vc.Close()
	clientId := NewId()
	named := func(name string) *ManageDevicesSnapshot {
		func() {
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			vc.list = &manageDevicesList{pages: []*manageDevicesPage{{rows: []*managedDeviceRow{{ManagedDevice: ManagedDevice{ClientId: clientId, Name: name}}}}}}
		}()
		return vc.GetSnapshot()
	}
	if bindingEqual(t, named("Device A"), named("Device B")) {
		t.Fatal("a change of the devices alone is the snapshot before through the binding")
	}
}

func TestNetworkMenuSnapshotVersionFollowsThePeers(t *testing.T) {
	// a closed menu reads nothing of its api
	ctx, api := newTestApi(t, http.NotFoundHandler())
	vc := newNetworkMenuViewController(ctx, api, nil, nil, defaultNetworkMenuSettings())
	defer vc.Close()
	clientId := NewId()
	named := func(name string) *NetworkMenuSnapshot {
		func() {
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			vc.peers = []*NetworkMenuDevice{{ClientId: clientId, Name: name}}
			vc.changedWithLock()
		}()
		return vc.GetSnapshot()
	}
	if bindingEqual(t, named("Peer A"), named("Peer B")) {
		t.Fatal("a change of the peers alone is the snapshot before through the binding")
	}
}

// The account's sign-ins as the controller publishes the user: one added
// changes the auth types alone (an app's account screen kept the old ones).
func TestNetworkUserVersionFollowsTheSignIns(t *testing.T) {
	vc := NewNetworkUserViewControllerWithApi(context.Background(), nil)
	defer vc.Close()
	signedInWith := func(authTypes ...string) *NetworkUser {
		list := NewStringList()
		list.addAll(authTypes...)
		vc.setNetworkUser(&NetworkUser{UserName: "user-a", AuthTypes: list})
		return vc.GetNetworkUser()
	}
	before := signedInWith("email")
	after := signedInWith("email", "google")
	if bindingEqual(t, before, after) {
		t.Fatal("a change of the sign-ins alone is the user before through the binding")
	}
	if !bindingEqual(t, after, signedInWith("email", "google")) {
		t.Fatal("the same user again is a new one")
	}
}
