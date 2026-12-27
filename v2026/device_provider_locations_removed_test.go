package sdk

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func testingProviderEvent(clientId connect.Id, state connect.ProviderState, eventTime time.Time) *connect.ProviderEvent {
	return &connect.ProviderEvent{
		ClientId:       clientId,
		EgressClientId: clientId,
		State:          state,
		EventTime:      eventTime,
	}
}

func testingLocationIds(locations *ConnectedProviderLocationList) []connect.Id {
	ids := []connect.Id{}
	for _, location := range locations.getAll() {
		ids = append(ids, location.ClientId.toConnectId())
	}
	return ids
}

// Support inbox 10222: a provider the user removed came back to the provider
// locations for a second or two. The window drops a removed client
// asynchronously, and its events still report the provider active until its
// Removed event, so a read in between, which the removal itself prompts,
// listed it again. A held provider stays out until the events report it gone,
// and a provider the connection dials again after that shows again.
func TestRemovedProviderStaysOutUntilItsRemovedEvent(t *testing.T) {
	now := time.Now()
	removed := connect.NewId()
	kept := connect.NewId()
	events := map[connect.Id]*connect.ProviderEvent{
		removed: testingProviderEvent(removed, connect.ProviderStateAdded, now.Add(-2*time.Minute)),
		kept:    testingProviderEvent(kept, connect.ProviderStateAdded, now.Add(-time.Minute)),
	}
	hold := newRemovedProviderHold(defaultRemovedProviderHoldSettings())
	if ids := testingLocationIds(hold.connectedProviderLocations(events, now)); !slices.Equal(ids, []connect.Id{removed, kept}) {
		t.Fatalf("before the removal: %v", ids)
	}

	hold.hold(removed, now)
	// the window has not dropped it yet: its event still reads active
	if ids := testingLocationIds(hold.connectedProviderLocations(events, now.Add(time.Second))); !slices.Equal(ids, []connect.Id{kept}) {
		t.Fatalf("a removed provider was listed before its Removed event: %v", ids)
	}

	// the Removed event releases it
	events[removed] = testingProviderEvent(removed, connect.ProviderStateRemoved, now.Add(2*time.Second))
	if ids := testingLocationIds(hold.connectedProviderLocations(events, now.Add(2*time.Second))); !slices.Equal(ids, []connect.Id{kept}) {
		t.Fatalf("after its Removed event: %v", ids)
	}
	// dialed again later, as a fixed destination redials its peer: listed
	events[removed] = testingProviderEvent(removed, connect.ProviderStateAdded, now.Add(10*time.Second))
	if ids := testingLocationIds(hold.connectedProviderLocations(events, now.Add(10*time.Second))); !slices.Equal(ids, []connect.Id{kept, removed}) {
		t.Fatalf("a provider dialed again after its removal stayed out: %v", ids)
	}
}

// A Removed event that never comes cannot hide a provider for good, and a new
// connection releases every held provider.
func TestRemovedProviderHoldEnds(t *testing.T) {
	now := time.Now()
	removed := connect.NewId()
	events := map[connect.Id]*connect.ProviderEvent{
		removed: testingProviderEvent(removed, connect.ProviderStateAdded, now.Add(-time.Minute)),
	}
	settings := defaultRemovedProviderHoldSettings()
	hold := newRemovedProviderHold(settings)
	hold.hold(removed, now)
	if hold.connectedProviderLocations(events, now.Add(settings.MaxHoldDuration-time.Second)).Len() != 0 {
		t.Fatal("released before the longest hold")
	}
	if hold.connectedProviderLocations(events, now.Add(settings.MaxHoldDuration)).Len() != 1 {
		t.Fatal("held past the longest hold")
	}

	hold.hold(removed, now)
	hold.releaseAll()
	if hold.connectedProviderLocations(events, now).Len() != 1 {
		t.Fatal("a new connection kept the old connection's removals")
	}
}

// Through a device remote, a removed provider leaves the list at once, before
// the device process acts on the removal, and the listeners are told.
func TestDeviceRemoteRemovedProviderLeavesTheListAtOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		NewId(),
		defaultDeviceRpcSettings(),
		connect.NewId(),
		testing_deviceRpcDialerDefault(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer deviceRemote.Close()

	removed := NewId()
	kept := NewId()
	func() {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		deviceRemote.lastConnectedProviderLocations = []*ConnectedProviderLocation{
			{ClientId: removed}, {ClientId: kept},
		}
	}()
	listener := &testing_connectedProviderLocationChangeListener{changed: make(chan struct{}, 1)}
	sub := deviceRemote.AddConnectedProviderLocationChangeListener(listener)
	defer sub.Close()

	// not listed: no change to tell
	deviceRemote.RemoveConnectedProvider(NewId())
	select {
	case <-listener.changed:
		t.Fatal("removing a provider that is not listed was told")
	default:
	}

	deviceRemote.RemoveConnectedProvider(removed)
	select {
	case <-listener.changed:
	default:
		t.Fatal("the removal was not told")
	}
	if ids := testingLocationIds(deviceRemote.GetConnectedProviderLocations()); !slices.Equal(ids, []connect.Id{kept.toConnectId()}) {
		t.Fatalf("the remote lists %v", ids)
	}
}
