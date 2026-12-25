//go:build !ios_extension

// The tests of device_local_network_retry_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_local_network_retry_test.go
// builds there.
package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The connect screen shows the device's retry as it shows Retry: the screen
// that showed the failure shows the new connect in progress. The screen does
// not retry on its own, so there is one retrier: with the device's window not
// failed, a screen that shows the failure retries nothing.
func TestDeviceNetworkRetryTheScreenFollows(t *testing.T) {
	retry := newTestingDeviceNetworkRetryFixture(t)
	controller := testingPreferenceController(t, retry.device)
	monitor := controller.testingWindowMonitor.(*testing_gridWindowMonitor)
	setWindow := func(windowExpandEvent connect.WindowExpandEvent, emit bool) {
		func() {
			monitor.mu.Lock()
			defer monitor.mu.Unlock()
			monitor.windowExpandEvent = windowExpandEvent
		}()
		if emit {
			monitor.emit(map[connect.Id]*connect.ProviderEvent{})
		}
	}

	controller.Connect(retry.location)
	setWindow(connect.WindowExpandEvent{TargetSize: 2, Failed: true}, true)
	if status := controller.GetConnectionStatus(); status != ConnectFailed {
		t.Fatalf("the failed window shows %s", status)
	}
	// only the screen saw the failure: nothing retries
	retry.qualityChanged(t)
	retry.requireNoRetry(t, time.Hour, "the screen retried on its own")
	if status := controller.GetConnectionStatus(); status != ConnectFailed {
		t.Fatalf("the screen shows %s, not the failure", status)
	}

	// the device's window gave up too: the device retries, and the screen
	// shows the new connect, whose window has not failed
	retry.fail()
	retry.qualityChanged(t)
	setWindow(connect.WindowExpandEvent{TargetSize: 2}, false)
	retry.requireRetry(t, defaultNetworkRetrySettleTimeout, "the network's quality changed")
	if status := controller.GetConnectionStatus(); status != DestinationSet && status != Connecting {
		t.Fatalf("the screen shows %s after the device's retry", status)
	}
}
