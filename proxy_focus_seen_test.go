//go:build !ios_extension

package sdk

import (
	"testing"
	"time"
)

// The join notification's mark on the devices screen clears by one rule, the
// controller's (owner 2026-12-08: "Fix now, through the SDK"): it lasts the
// showing in which the screen showed the device, and clears at the Stop that
// ends it. Android cleared it as the screen hid or the device's sheet opened,
// Apple 4 s after it showed, and Windows and Linux at once, keeping their own
// copy for the showing.
func TestProxyViewControllerFocusClearsAfterTheShowingThatShowedIt(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.Verbose = false
	device := newHotspotProxyTestDevice(t, settings)
	hotspotProxy := newTestingHotspotProxy(testingListeningHotspotProxyStatus())
	hotspotProxy.devices = testingHotspotProxyDevices()
	device.SetHotspotProxy(hotspotProxy)

	vc := device.OpenProxyViewController()
	defer device.CloseProxyViewController(vc)
	changes := make(chan struct{}, 1)
	sub := vc.AddProxyDevicesListener(testingProxyDevicesListener(func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	for vc.GetDeviceCount() != 1 || vc.GetBlockedDevices().Len() != 1 {
		select {
		case <-changes:
		case <-time.After(10 * time.Second):
			t.Fatal("the controller never showed the devices")
		}
	}

	// a link taken before the screen shows: not seen, so a Stop leaves it
	if !vc.OpenLink(HotspotProxyDeviceLink(testingProxyDeviceIdA)) {
		t.Fatal("the device link is not the screen's")
	}
	vc.Stop()
	if vc.GetFocusDeviceId() != testingProxyDeviceIdA {
		t.Fatalf("a focus never shown cleared: %q", vc.GetFocusDeviceId())
	}

	// the screen shows it, and the mark stays while the screen does
	vc.Start()
	if vc.GetFocusDeviceId() != testingProxyDeviceIdA {
		t.Fatalf("the focus cleared as the screen showed it: %q", vc.GetFocusDeviceId())
	}
	// the screen hides: seen, cleared
	vc.Stop()
	if vc.GetFocusDeviceId() != "" {
		t.Fatalf("the focus outlived the showing that showed it: %q", vc.GetFocusDeviceId())
	}

	// a blocked address is shown too
	vc.Start()
	vc.OpenLink(HotspotProxyDeviceLink(testingProxyDeviceIdB))
	vc.Stop()
	if vc.GetFocusDeviceId() != "" {
		t.Fatalf("a blocked focus outlived its showing: %q", vc.GetFocusDeviceId())
	}

	// a device that left before the screen showed it is not seen, and waits
	const leftDeviceId = "192.0.2.29"
	vc.Start()
	vc.OpenLink(HotspotProxyDeviceLink(leftDeviceId))
	vc.Stop()
	if vc.GetFocusDeviceId() != leftDeviceId {
		t.Fatalf("a focus the screen could not show cleared: %q", vc.GetFocusDeviceId())
	}

	// and "" clears at once, as before
	vc.SetFocusDeviceId("")
	if vc.GetFocusDeviceId() != "" {
		t.Fatal("clearing the focus left it")
	}
}
