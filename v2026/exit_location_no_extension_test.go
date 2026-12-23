//go:build !ios_extension

// The tests of exit_location_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of exit_location_test.go
// builds there.
package sdk

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Excluded exit locations are countries, regions and cities, kept newest
// first, once each, and removable; they survive a restart and go with a
// sign-out.
func TestExcludedExitLocationsAreKeptInTheLocalState(t *testing.T) {
	home := t.TempDir()
	places := testingNewExitPlaces()
	localState := newLocalState(context.Background(), home)

	for _, location := range []*ConnectLocation{places.region, places.otherCountry, places.region} {
		if err := localState.AddExcludedExitLocation(location); err != nil {
			t.Fatal(err)
		}
	}
	if got, expected := testingLocationNames(localState.GetExcludedExitLocations()), []string{"Region B", "Country D"}; !slices.Equal(got, expected) {
		t.Fatalf("excluded %v, expected %v", got, expected)
	}
	for _, location := range []*ConnectLocation{
		{ConnectLocationId: &ConnectLocationId{BestAvailable: true}},
		{ConnectLocationId: &ConnectLocationId{LocationGroupId: NewId()}},
		{ConnectLocationId: &ConnectLocationId{ClientId: NewId()}},
		nil,
	} {
		if err := localState.AddExcludedExitLocation(location); err == nil {
			t.Fatalf("%v could be excluded", location)
		}
	}
	if !localState.IsExcludedExitLocation(places.region) || localState.IsExcludedExitLocation(places.country) {
		t.Fatal("IsExcludedExitLocation disagrees with the list")
	}
	if got := localState.excludedExitLocationIds(); !idListsEqual(got, testingIdList(places.region.ConnectLocationId.LocationId, places.otherCountry.ConnectLocationId.LocationId)) {
		t.Fatalf("the connect carries %v", got)
	}
	localState.Close()

	// a restart reads them back
	restarted := newLocalState(context.Background(), home)
	defer restarted.Close()
	if err := restarted.RemoveExcludedExitLocation(places.otherCountry); err != nil {
		t.Fatal(err)
	}
	if got, expected := testingLocationNames(restarted.GetExcludedExitLocations()), []string{"Region B"}; !slices.Equal(got, expected) {
		t.Fatalf("after a restart and a removal: %v, expected %v", got, expected)
	}

	// the stored record keeps what describes the place, not live counts
	stored := restarted.GetExcludedExitLocations().Get(0)
	if stored.ProviderCount != 0 || stored.RegionLocationId.Cmp(places.region.ConnectLocationId.LocationId) != 0 {
		t.Fatalf("stored %+v", stored)
	}

	if err := restarted.Logout(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(restarted.localStorageDir, localExcludedExitLocationsFileName)); !os.IsNotExist(err) {
		t.Fatalf("the excluded exit locations outlived the sign-out: %v", err)
	}
}

// Favorites are places, collections and exits, the newest first; adding one
// again moves it to the front; best available cannot be one; an exit is a
// member's device.
func TestFavoriteLocationsAreKeptInTheLocalState(t *testing.T) {
	places := testingNewExitPlaces()
	localState := testingExitLocalState(t)
	collection := &ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationGroupId: NewId()}, Name: "Collection E"}
	exit := &ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: NewId()}, Name: "Exit F", ExtenderIp: "192.0.2.7"}

	for _, location := range []*ConnectLocation{places.city, collection, exit, places.city} {
		if err := localState.AddFavoriteLocation(location); err != nil {
			t.Fatal(err)
		}
	}
	if got, expected := testingLocationNames(localState.GetFavoriteLocations()), []string{"City C", "Exit F", "Collection E"}; !slices.Equal(got, expected) {
		t.Fatalf("favorites %v, expected %v", got, expected)
	}
	if err := localState.AddFavoriteLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}); err == nil {
		t.Fatal("best available became a favorite")
	}
	favoriteExit := localState.GetFavoriteLocations().Get(1)
	if !IsFavoriteExit(favoriteExit) || IsFavoriteExit(places.city) {
		t.Fatal("IsFavoriteExit must tell an exit from a place")
	}
	if favoriteExit.ExtenderIp != "192.0.2.7" {
		t.Fatal("a favorite exit must keep its extender pin")
	}
	if err := localState.RemoveFavoriteLocation(exit); err != nil {
		t.Fatal(err)
	}
	if localState.IsFavoriteLocation(exit) || !localState.IsFavoriteLocation(collection) {
		t.Fatal("IsFavoriteLocation disagrees with the list")
	}
	// removing what is not there changes nothing
	if err := localState.RemoveFavoriteLocation(places.otherCountry); err != nil {
		t.Fatal(err)
	}
	if got := localState.GetFavoriteLocations().Len(); got != 2 {
		t.Fatalf("%d favorites, expected 2", got)
	}
}

// The lists are bounded.
func TestFavoriteLocationsAreBounded(t *testing.T) {
	localState := testingExitLocalState(t)
	maxCount := defaultExitLocationPreferencesSettings().FavoriteMaxCount
	for i := 0; i < maxCount; i += 1 {
		if err := localState.AddFavoriteLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}}); err != nil {
			t.Fatalf("favorite %d: %v", i, err)
		}
	}
	if err := localState.AddFavoriteLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}}); err == nil {
		t.Fatal("a favorite past the bound was kept")
	}
	// one already kept still moves to the front
	first := localState.GetFavoriteLocations().Get(maxCount - 1)
	if err := localState.AddFavoriteLocation(first); err != nil {
		t.Fatal(err)
	}
}

// A connect carries the excluded exit locations as they stand, through the
// device rpc; a change of them reconnects a connection it affects, and not
// one it does not.
func TestConnectCarriesTheExcludedExitLocations(t *testing.T) {
	space := testingAuthClientShapeSpace(t)
	space.seedDistinctLogin(t)
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	dialer := &testingBlockedDeviceRpcDialer{
		entered: make(chan struct{}, 1024),
		release: make(chan struct{}),
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(
		space.networkSpace,
		space.localState.GetByClientJwt(),
		space.localState.GetInstanceId(),
		settings,
		connect.NewId(),
		dialer,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceRemote.Close)
	controller := newConnectViewController(context.Background(), deviceRemote)
	controller.testingWindowMonitor = newTestingGridWindowMonitor()
	t.Cleanup(controller.Close)
	device := &testingExitDevice{}
	testingInstallFakeDeviceService(t, deviceRemote, device)

	places := testingNewExitPlaces()
	if err := space.localState.AddExcludedExitLocation(places.region); err != nil {
		t.Fatal(err)
	}

	controller.Connect(places.country)
	// the connect's device writes, delivered in the background
	// (device_remote_write_queue.go)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	reconnects := device.getReconnects()
	if len(reconnects) != 1 {
		t.Fatalf("%d reconnects, expected 1", len(reconnects))
	}
	if got, expected := reconnects[0].ExcludeLocationIds, testingIdList(places.region.ConnectLocationId.LocationId); !idListsEqual(got, expected) {
		t.Fatalf("the connect carried %v, expected %v", got, expected)
	}

	// a change that affects the connection reconnects it with the new list
	if err := space.localState.AddExcludedExitLocation(places.otherCountry); err != nil {
		t.Fatal(err)
	}
	controller.ExcludedExitLocationsChanged()
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	reconnects = device.getReconnects()
	if len(reconnects) != 2 {
		t.Fatalf("%d reconnects after the change, expected 2", len(reconnects))
	}
	expected := testingIdList(places.otherCountry.ConnectLocationId.LocationId, places.region.ConnectLocationId.LocationId)
	if got := reconnects[1].ExcludeLocationIds; !idListsEqual(got, expected) {
		t.Fatalf("the reconnect carried %v, expected %v", got, expected)
	}

	// a pick inside the changed place is not affected by it
	controller.Connect(places.city)
	if err := space.localState.RemoveExcludedExitLocation(places.region); err != nil {
		t.Fatal(err)
	}
	controller.ExcludedExitLocationsChanged()
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	if got := len(device.getReconnects()); got != 3 {
		t.Fatalf("%d reconnects, expected 3: the change does not affect a pick inside the place", got)
	}
}
