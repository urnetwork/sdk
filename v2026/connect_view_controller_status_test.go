//go:build !ios_extension

package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A location with fewer providers than the window minimum reads Connected once
// all of its providers are active, even though the window minimum is not met.
func TestConnectViewControllerLowProviderCountLocationConnected(t *testing.T) {
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	controller := testingPreferenceController(t, device)
	location := testingSpecificPreferenceLocation()
	location.ProviderCount = 2
	controller.Connect(location)

	monitor := controller.testingWindowMonitor.(*testing_gridWindowMonitor)
	monitor.mu.Lock()
	monitor.windowExpandEvent = connect.WindowExpandEvent{TargetSize: 4, MinSatisfied: false}
	monitor.mu.Unlock()

	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	if status := controller.GetConnectionStatus(); status != Connecting {
		t.Fatalf("one of two providers active: status %s, expected %s", status, Connecting)
	}

	providerIdB := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
		providerIdB: {ClientId: providerIdB, State: connect.ProviderStateAdded},
	})
	if status := controller.GetConnectionStatus(); status != Connected {
		t.Fatalf("both providers of the location active: status %s, expected %s", status, Connected)
	}
}
