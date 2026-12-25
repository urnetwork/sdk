//go:build !ios_extension

// The tests of extender_lifecycle_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of extender_lifecycle_test.go
// builds there.
package sdk

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The controller is owned by the view controller manager like every other one,
// so an app that opens it and closes the device leaks nothing (K5).
func TestOpenExtenderViewControllerIsManaged(t *testing.T) {
	device := newViewControllerCloseTestDevice(t)

	vc := device.OpenExtenderViewController()
	if vc == nil {
		t.Fatal("OpenExtenderViewController returned nil")
	}
	if count := openedViewControllerCount(device); count != 1 {
		t.Fatalf("opened view controllers = %d, want 1", count)
	}
	// the `test` space keys no extender network, so the controller answers the
	// empty surface rather than failing
	if status := vc.GetStatus(); status == nil || status.Extenders == nil {
		t.Fatal("the controller reported no status at all")
	}
	if settings := vc.GetSettings(); settings.NetworkHost != "" {
		t.Fatalf("network host = %q, expected none for a space that keys no network", settings.NetworkHost)
	}
	if share := vc.BuildShare(false); share.Text != "" || share.Count != 0 {
		t.Fatalf("share = %+v, expected nothing to share", share)
	}

	device.CloseViewController(vc)
	requireNoOwnedViewControllers(t, device)
}

// The controller subscribes on Start, releases on Stop, and Close leaves
// nothing subscribed however the app got there (K5).
func TestExtenderViewControllerStartStopAndClose(t *testing.T) {
	vc, networkSpace, _ := testExtenderViewController(t)
	// the subscription is lock-guarded state of the controller, so it is read
	// the way the controller reads it
	subscription := func() Sub {
		vc.stateLock.Lock()
		defer vc.stateLock.Unlock()
		return vc.extenderStatusChangedSub
	}

	statuses := make(chan *ExtenderStatus, 16)
	vc.AddStatusListener(extenderViewControllerListenerFunc(func(status *ExtenderStatus) {
		select {
		case statuses <- status:
		default:
		}
	}))

	// nothing is subscribed before Start, so a directory change reaches no ui
	networkSpace.extenderDirectory.AddBootstrap(
		netip.MustParseAddr("198.51.100.10"),
		connect.ExtenderSourceDns,
	)

	vc.Start()
	// Start seeds the ui with the current state rather than waiting for the
	// next change, which is what an app renders on open
	select {
	case status := <-statuses:
		if status.KnownCount != 1 {
			t.Fatalf("seeded status known = %d, expected the current directory", status.KnownCount)
		}
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("Start did not seed the ui with the current status")
	}
	if subscription() == nil {
		t.Fatal("Start did not subscribe to the device")
	}
	// Start twice keeps the one subscription rather than stacking a second
	started := subscription()
	vc.Start()
	if subscription() != started {
		t.Fatal("a second Start replaced the subscription")
	}

	// re-published until a callback arrives, for the reason above: the space's
	// watch is armed on its own goroutine
	serial := 0
	networkSpace.extenderDirectory.AddBootstrap(
		netip.MustParseAddr("198.51.100.11"),
		connect.ExtenderSourceDns,
	)
	deadline := time.Now().Add(testingScaled(60 * time.Second))
	for reported := 0; reported < 2; {
		select {
		case status := <-statuses:
			reported = status.KnownCount
		case <-time.After(1 * time.Second):
			if deadline.Before(time.Now()) {
				t.Fatal("a directory change did not reach the controller's listeners")
			}
			serial += 1
			networkSpace.extenderDirectory.AddBootstrap(
				netip.MustParseAddr(fmt.Sprintf("203.0.113.%d", serial)),
				connect.ExtenderSourceDns,
			)
		}
	}

	vc.Stop()
	if subscription() != nil {
		t.Fatal("Stop left the device subscription in place")
	}
	// Stop twice is the app closing a screen it already closed
	vc.Stop()

	// and Close after a Start releases it too
	vc.Start()
	if subscription() == nil {
		t.Fatal("Start after Stop did not subscribe again")
	}
	vc.Close()
	if subscription() != nil {
		t.Fatal("Close left the device subscription in place")
	}
}
