package sdk

// binding_versions_test.go -- each value the apps keep that holds a list
// carries a version a change of the list alone moves, so the binding's equals
// tells the change apart (snapshot_versions.go). Each of these failed before
// the version: the two values were equal through bindingEqual.

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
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
			vc.devices = []*ManagedDevice{{ClientId: clientId, Name: name}}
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

// Each window the api answers carries its version: a change of its counts
// alone, the rest of the window the same, is a new window through the binding.
func TestReliabilityWindowVersionFollowsTheCounts(t *testing.T) {
	var answers atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		count := answers.Add(1)
		_, _ = w.Write([]byte(`{"reliability_window":{"mean_reliability_weight":0.5,"bucket_duration_seconds":60,` +
			`"client_counts":[` + string(rune('0'+count)) + `]}}`))
	})
	_, api := newTestApi(t, handler)
	window := func() *ReliabilityWindow {
		results := make(chan *GetNetworkReliabilityResult, 1)
		errs := make(chan error, 1)
		api.GetNetworkReliability(connect.NewApiCallback[*GetNetworkReliabilityResult](func(result *GetNetworkReliabilityResult, err error) {
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}))
		select {
		case result := <-results:
			if result.ReliabilityWindow == nil {
				t.Fatal("no window")
			}
			return result.ReliabilityWindow
		case err := <-errs:
			t.Fatal(err)
		case <-time.After(15 * time.Second):
			t.Fatal(errors.New("the window did not come"))
		}
		return nil
	}
	if bindingEqual(t, window(), window()) {
		t.Fatal("a change of the counts alone is the window before through the binding")
	}
}

// A change of the excused buckets alone, the rest of the window the same, is
// a new window through the binding: an app that kept the window before would
// draw a gap the server no longer reports, or miss one it does.
func TestReliabilityWindowVersionFollowsTheExcusedBuckets(t *testing.T) {
	var answers atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		excused := "false"
		if answers.Add(1) == 2 {
			excused = "true"
		}
		_, _ = w.Write([]byte(`{"reliability_window":{"mean_reliability_weight":0.5,"bucket_duration_seconds":60,` +
			`"reliability_weights":[0.5,0.5],"excused":[false,` + excused + `]}}`))
	})
	_, api := newTestApi(t, handler)
	window := func() *ReliabilityWindow {
		results := make(chan *GetNetworkReliabilityResult, 1)
		errs := make(chan error, 1)
		api.GetNetworkReliability(connect.NewApiCallback[*GetNetworkReliabilityResult](func(result *GetNetworkReliabilityResult, err error) {
			if err != nil {
				errs <- err
				return
			}
			results <- result
		}))
		select {
		case result := <-results:
			if result.ReliabilityWindow == nil {
				t.Fatal("no window")
			}
			return result.ReliabilityWindow
		case err := <-errs:
			t.Fatal(err)
		case <-time.After(15 * time.Second):
			t.Fatal(errors.New("the window did not come"))
		}
		return nil
	}
	first := window()
	second := window()
	if second.Excused == nil || !second.Excused.Get(1) {
		t.Fatal("the window does not carry the excused bucket the api answered")
	}
	if bindingEqual(t, first, second) {
		t.Fatal("a change of the excused buckets alone is the window before through the binding")
	}
}
