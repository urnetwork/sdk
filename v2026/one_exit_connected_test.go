//go:build !ios_extension

package sdk

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// What the connect screen says of a connection whose window holds fewer exits
// than it looks for because the platform has no more (connect
// ip_remote_multi_client_search.go): through the device, its real windows and
// the screen's controller, on the bubble's clock.

var testingOneExitWindowTypes = []struct {
	name       string
	windowType string
}{
	{"web", WindowTypeQuality},
	{"streaming", WindowTypeSpeed},
}

// Runs body with a connected device's screen for each window type, on a
// platform that offers a window no provider it already has.
func testingOneExitRun(
	t *testing.T,
	body func(t *testing.T, windowType string, network *testingFixedIpNetwork, device *testingFixedIpDevice, screen *ConnectViewController),
) {
	for _, test := range testingOneExitWindowTypes {
		t.Run(test.name, func(t *testing.T) {
			testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
				network.offerOnce = true
				device := newTestingFixedIpDevice(t, network)
				screen := device.device.OpenConnectViewController()
				t.Cleanup(screen.Close)
				body(t, test.windowType, network, device, screen)
			})
		})
	}
}

func testingOneExitWaitDisplay(t *testing.T, what string, screen *ConnectViewController, displayState string, bound time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for screen.GetSnapshot().DisplayState != displayState {
		if bound < time.Since(start) {
			t.Fatalf("%s: the screen says %s after %s, want %s", what, screen.GetSnapshot().DisplayState, time.Since(start), displayState)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return time.Since(start)
}

// Requires that the screen says connected for all of duration.
func testingOneExitRequireConnected(t *testing.T, what string, screen *ConnectViewController, duration time.Duration) {
	t.Helper()
	for start := time.Now(); time.Since(start) < duration; time.Sleep(100 * time.Millisecond) {
		if displayState := screen.GetSnapshot().DisplayState; displayState != ConnectDisplayConnected {
			t.Fatalf("%s: the screen says %s after %s", what, displayState, time.Since(start))
		}
	}
	synctest.Wait()
}

// The user turns Fixed IP off where there is one exit to have. The screen said
// the connection was degraded, "reconnecting", from seven seconds later on and
// for good, while the exit carried everything.
func TestScreenStaysConnectedWithOneExitAsFixedIpTurnsOff(t *testing.T) {
	testingOneExitRun(t, func(t *testing.T, windowType string, network *testingFixedIpNetwork, device *testingFixedIpDevice, screen *ConnectViewController) {
		exit := network.addProvider()
		network.setDiscovered(exit)
		device.applyProfile(windowType, true)
		device.connect(t)
		testingOneExitWaitDisplay(t, "under Fixed IP", screen, ConnectDisplayConnected, 2*time.Minute)
		testingOneExitRequireConnected(t, "under Fixed IP", screen, time.Minute)

		device.applyProfile(windowType, false)
		testingOneExitRequireConnected(t, "Fixed IP off", screen, 10*time.Minute)
		device.waitConnectedToProviders(t, "Fixed IP off", time.Minute, exit)
	})
}

// The same without Fixed IP: the screen said it was finding providers for good.
func TestScreenConnectsWithTheOneExitThereIs(t *testing.T) {
	testingOneExitRun(t, func(t *testing.T, windowType string, network *testingFixedIpNetwork, device *testingFixedIpDevice, screen *ConnectViewController) {
		exit := network.addProvider()
		network.setDiscovered(exit)
		device.applyProfile(windowType, false)
		device.connect(t)
		elapsed := testingOneExitWaitDisplay(t, "one exit offered", screen, ConnectDisplayConnected, 2*time.Minute)
		t.Logf("connected after %s", elapsed)
		testingOneExitRequireConnected(t, "one exit offered", screen, 10*time.Minute)
		device.waitConnectedToProviders(t, "one exit offered", time.Minute, exit)
	})
}

// One of two exits is lost and there is no other: the screen stays connected
// on the one left.
func TestScreenStaysConnectedAsOneOfTwoExitsIsLost(t *testing.T) {
	testingOneExitRun(t, func(t *testing.T, windowType string, network *testingFixedIpNetwork, device *testingFixedIpDevice, screen *ConnectViewController) {
		lost := network.addProvider()
		kept := network.addProvider()
		network.setDiscovered(lost, kept)
		device.applyProfile(windowType, false)
		device.connect(t)
		device.waitConnectedToProviders(t, "both exits", time.Minute, lost, kept)
		testingOneExitWaitDisplay(t, "both exits", screen, ConnectDisplayConnected, 2*time.Minute)
		testingOneExitRequireConnected(t, "both exits", screen, time.Minute)

		network.killProvider(lost)
		testingOneExitRequireConnected(t, "one of two lost", screen, 10*time.Minute)
		device.waitConnectedToProviders(t, "one of two lost", time.Minute, kept)
	})
}

// The only exit is lost: the screen says so, and connected again once the
// platform offers another.
func TestScreenSaysTheOnlyExitIsLost(t *testing.T) {
	testingOneExitRun(t, func(t *testing.T, windowType string, network *testingFixedIpNetwork, device *testingFixedIpDevice, screen *ConnectViewController) {
		exit := network.addProvider()
		network.setDiscovered(exit)
		device.applyProfile(windowType, true)
		device.connect(t)
		testingOneExitWaitDisplay(t, "under Fixed IP", screen, ConnectDisplayConnected, 2*time.Minute)
		device.applyProfile(windowType, false)
		time.Sleep(time.Minute)

		network.killProvider(exit)
		testingOneExitWaitDisplay(t, "the only exit lost", screen, ConnectDisplayDegraded, 2*time.Minute)
		for deadline := time.Now().Add(testingFixedIpDeadExitBound()); 0 < len(device.connectedClientIds()); time.Sleep(100 * time.Millisecond) {
			if deadline.Before(time.Now()) {
				t.Fatal("the dead exit stays")
			}
		}
		for start := time.Now(); time.Since(start) < 5*time.Minute; time.Sleep(100 * time.Millisecond) {
			// the screen's hold covers the pass that publishes the removal
			if displayState := screen.GetSnapshot().DisplayState; 10*time.Second < time.Since(start) && displayState != ConnectDisplayDegraded {
				t.Fatalf("no exit: the screen says %s", displayState)
			}
		}
		others := []connect.Id{network.addProvider(), network.addProvider()}
		network.setDiscovered(others...)
		// a window whose searches found nothing asks again after up to two
		// minutes, and soon again once it found one
		elapsed := testingOneExitWaitDisplay(t, "other exits offered", screen, ConnectDisplayConnected, 5*time.Minute)
		t.Logf("connected again after %s", elapsed)
	})
}
