//go:build !ios_extension

// The tests of hotspot_proxy_devices_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of hotspot_proxy_devices_test.go
// builds there.
package sdk

import (
	"testing"
	"time"
)

// The screen's controller answers its getters and returns from its actions
// while the device holds an action: the actions run in call order on the
// controller's own goroutine, and the result shows once the device has it.
func TestProxyViewControllerNeverBlocksItsCaller(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.Verbose = false
	device := newHotspotProxyTestDevice(t, settings)
	hotspotProxy := newTestingHotspotProxy(testingListeningHotspotProxyStatus())
	hotspotProxy.devices = testingHotspotProxyDevices()
	gate := make(chan struct{})
	hotspotProxy.disconnectGate = gate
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
	vc.Start()
	waitFor := func(what string, match func() bool) {
		t.Helper()
		timeout := time.After(10 * time.Second)
		for !match() {
			select {
			case <-changes:
			case <-timeout:
				t.Fatalf("the controller never showed %s", what)
			}
		}
	}
	waitFor("the devices", func() bool {
		return vc.GetDeviceCount() == 1 && vc.GetBlockedDevices().Len() == 1 && vc.GetStatus().Listening
	})
	if vc.GetTotalBytesUp() != 5200 || vc.GetTotalBytesDown() != 94000 || vc.GetTotalRateDown() != 2000 ||
		vc.GetMaxDeviceCount() != 64 || vc.GetDevices().Get(0).DisplayName != "laptop.example" {
		t.Fatalf("controller getters: up %d down %d rate %d max %d", vc.GetTotalBytesUp(), vc.GetTotalBytesDown(), vc.GetTotalRateDown(), vc.GetMaxDeviceCount())
	}

	// the device holds the disconnect: every call still returns at once
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		vc.DisconnectDevice(testingProxyDeviceIdA)
		vc.SetNotifyOnJoin(true)
		vc.SetDeviceLabel(testingProxyDeviceIdA, "Laptop")
		vc.GetDevices()
		vc.GetBlockedDevices()
		vc.GetStatus()
		vc.GetNotifyOnJoin()
		vc.Stop()
		vc.Start()
	}()
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		t.Fatal("a controller call waited on the device")
	}
	select {
	case call := <-hotspotProxy.deviceCalls:
		t.Fatalf("an action ran ahead of the held disconnect: %q", call)
	default:
	}
	if vc.GetNotifyOnJoin() {
		t.Fatal("the setting shows before the device has it")
	}

	close(gate)
	for _, want := range []string{
		"disconnect " + testingProxyDeviceIdA,
		"notify true",
		"label " + testingProxyDeviceIdA + " Laptop",
	} {
		if call := nextDeviceCall(t, hotspotProxy); call != want {
			t.Fatalf("action = %q, want %q in call order", call, want)
		}
	}
	waitFor("the setting", vc.GetNotifyOnJoin)
}

// The screen opened from a notification shows its device first, and warns
// while the setting is on and the system blocks notifications; each change
// tells the listeners.
func TestProxyViewControllerLinkFocusAndBlockedNotifications(t *testing.T) {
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
	waitForChange := func(what string) {
		t.Helper()
		select {
		case <-changes:
		case <-time.After(10 * time.Second):
			t.Fatalf("no change was told for %s", what)
		}
	}
	vc.Start()
	for vc.GetDeviceCount() != 1 {
		waitForChange("the devices")
	}
	// drain what the seed told
	select {
	case <-changes:
	default:
	}

	if vc.GetFocusDeviceId() != "" || vc.GetNotificationsBlocked() {
		t.Fatalf("a new controller: focus %q, blocked %t", vc.GetFocusDeviceId(), vc.GetNotificationsBlocked())
	}
	if !vc.OpenLink(HotspotProxyDeviceLink(testingProxyDeviceIdA)) {
		t.Fatal("the device link is not the screen's")
	}
	waitForChange("the focus")
	if vc.GetFocusDeviceId() != testingProxyDeviceIdA {
		t.Fatalf("focus = %q", vc.GetFocusDeviceId())
	}
	if vc.OpenLink("urnetwork://top200/sign") || vc.GetFocusDeviceId() != testingProxyDeviceIdA {
		t.Fatal("another screen's link changed the focus")
	}
	vc.SetFocusDeviceId("")
	waitForChange("the focus cleared")

	// blocked only while the setting is on
	vc.SetSystemNotificationsAllowed(false)
	waitForChange("notifications blocked")
	if vc.GetNotificationsBlocked() {
		t.Fatal("blocked with the setting off")
	}
	vc.SetNotifyOnJoin(true)
	for !vc.GetNotifyOnJoin() {
		waitForChange("the setting")
	}
	if !vc.GetNotificationsBlocked() {
		t.Fatal("not blocked with the setting on and the system blocking")
	}
	vc.SetSystemNotificationsAllowed(true)
	waitForChange("notifications allowed")
	if vc.GetNotificationsBlocked() {
		t.Fatal("blocked once the system allows notifications")
	}
}
