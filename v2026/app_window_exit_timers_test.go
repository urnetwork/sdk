//go:build !ios

// The exit timers of an app's windows (app_window_exit_timers.go). Against
// the owner's iOS logs of 2026-11-13 (15 exits that never acked held their
// flows for the whole 30 s send-ack lifetime, and four exits held a hole in
// their return stream for the whole 60 s gap timeout) the apps run short
// bounds; against the cellular reports of cellular-1210 §2.3 (a 9 s fade or a
// handover's re-dial at a 1.5 s round trip ended healthy exits on those short
// bounds) they run them only while the device's link delivers, and keep
// connect's full bounds otherwise. Connect pins what the timers do
// (TestNeverAckingExitIsEvictedAtTheWindowAckTimeoutAndItsFlowsRehome,
// TestGapWedgedExitIsEvictedAtTheGapTimeoutAndItsFlowsRehome,
// TestAppWindowExitSurvivesOurTwoWayBlackoutAtCellularRtt,
// TestAppWindowDeadProviderOnHealthyLinkLeavesAtTheShortLifetime); these pin
// the values every app platform builds its windows with, and that a hosted
// device keeps connect's.
package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The platforms whose apps build DeviceLocal windows.
var appWindowExitTimersTestPlatforms = []string{"ios", "android", "darwin", "windows", "linux"}

// MULTIFIX3's root cause: every app platform built its windows with
// connect's 30 s send-ack lifetime, so a never-acking exit held its flows for
// 30 s while the device's link delivered. Each builds them with the app's
// short 12 s, which ends an exit while the tunnel receives from others.
func TestAppWindowsRunTheShortSendAckLifetimeWhileTheLinkDelivers(t *testing.T) {
	for _, platform := range appWindowExitTimersTestPlatforms {
		settings := connect.DefaultMultiClientSettings()
		applyDeviceLocalWindowClientSettings(settings, defaultDeviceLocalSettingsForPlatform(platform))
		if settings.WarmAckTimeout != 12*time.Second {
			t.Errorf("%s windows run a %s short send-ack lifetime, want 12s", platform, settings.WarmAckTimeout)
		}
	}
}

// The cellular root cause: every app platform ran the 12 s lifetime on wall
// time, so a 9 s fade at a 1.5 s round trip ended the exit 12-22 s in. Each
// keeps connect's full 30 s for a silence nothing explains.
func TestAppWindowsKeepTheFullSendAckLifetimeForAnUnexplainedSilence(t *testing.T) {
	for _, platform := range appWindowExitTimersTestPlatforms {
		settings := connect.DefaultMultiClientSettings()
		applyDeviceLocalWindowClientSettings(settings, defaultDeviceLocalSettingsForPlatform(platform))
		if want := connect.DefaultMultiClientSettings().AckTimeout; settings.AckTimeout != want {
			t.Errorf("%s windows run a %s full send-ack lifetime, want connect's %s", platform, settings.AckTimeout, want)
		}
	}
}

// An app window's idle ping must wait past the full send-ack lifetime: an
// idle exit whose provider is gone, the only exit of a Fixed IP window among
// them, is convicted by that lifetime, which a shorter wait never sees
// (connect TestWindowIdleDeadExitLeavesAtItsPingsFullLifetime). Each app
// platform's ping wait outlasts the full lifetime.
func TestAppWindowsWaitForTheIdlePingsVerdict(t *testing.T) {
	for _, platform := range appWindowExitTimersTestPlatforms {
		settings := connect.DefaultMultiClientSettings()
		applyDeviceLocalWindowClientSettings(settings, defaultDeviceLocalSettingsForPlatform(platform))
		if settings.CPingTimeout <= settings.AckTimeout {
			t.Errorf("%s windows wait %s for an idle ping's answer, not past the %s send-ack lifetime", platform, settings.CPingTimeout, settings.AckTimeout)
		}
	}
}

// Guard: a hosted device (the proxy service) keeps connect's send-ack
// lifetimes. Passes before and after the change.
func TestHostedWindowsKeepTheConnectSendAckLifetime(t *testing.T) {
	hosted := DefaultLowMemoryDeviceLocalSettings()
	hosted.HostedIncompatible = true
	settings := connect.DefaultMultiClientSettings()
	applyDeviceLocalWindowClientSettings(settings, hosted)
	connect.AssertEqual(t, settings.AckTimeout, connect.DefaultMultiClientSettings().AckTimeout)
	connect.AssertEqual(t, settings.WarmAckTimeout, connect.DefaultMultiClientSettings().WarmAckTimeout)
	connect.AssertEqual(t, settings.CPingTimeout, connect.DefaultMultiClientSettings().CPingTimeout)
}

// The receive buffer settings of the window clients of a connected device, as
// its window generator builds them, and of the device's own client.
func appWindowExitTimersTestReceiveSettings(t *testing.T, hosted bool) (window *connect.ReceiveBufferSettings, provider *connect.ReceiveBufferSettings) {
	t.Helper()
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.ProviderDiscovery = newHostedWindowSelectorsTestDiscovery()
	settings.HostedIncompatible = hosted
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	requireLimitedWindowTestMulti(t, device)
	var generator *connect.ApiMultiClientGenerator
	func() {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		generator = device.apiMultiClientGenerator
	}()
	if generator == nil {
		t.Fatal("the device built no window generator")
	}
	return generator.NewClientSettings().ReceiveBufferSettings, device.settings.ClientSettings.ReceiveBufferSettings
}

// MULTIFIX3's second root cause and the cellular one: an app's window clients
// held a hole in an exit's return stream for connect's 60 s gap timeout, and
// then gave up at 15 s on wall time, inside a phone's outage. They give up at
// 15 s while the tunnel receives from other exits, which evicts the exit, and
// keep connect's 60 s for a silence nothing explains. The device's own
// provider client keeps connect's.
func TestAppWindowClientsRunTheShortGapTimeoutWhileTheLinkDelivers(t *testing.T) {
	window, provider := appWindowExitTimersTestReceiveSettings(t, false)
	if window.WarmGapTimeout != 15*time.Second {
		t.Errorf("app window clients run a %s short gap timeout, want 15s", window.WarmGapTimeout)
	}
	if want := connect.DefaultReceiveBufferSettings().GapTimeout; window.GapTimeout != want {
		t.Errorf("app window clients run a %s full gap timeout, want connect's %s", window.GapTimeout, want)
	}
	connect.AssertEqual(t, provider.GapTimeout, connect.DefaultReceiveBufferSettings().GapTimeout)
	connect.AssertEqual(t, provider.WarmGapTimeout, connect.DefaultReceiveBufferSettings().WarmGapTimeout)
}

// Guard: a hosted device's window clients keep connect's gap timeouts. Passes
// before and after the change.
func TestHostedWindowClientsKeepTheConnectGapTimeout(t *testing.T) {
	window, _ := appWindowExitTimersTestReceiveSettings(t, true)
	connect.AssertEqual(t, window.GapTimeout, connect.DefaultReceiveBufferSettings().GapTimeout)
	connect.AssertEqual(t, window.WarmGapTimeout, connect.DefaultReceiveBufferSettings().WarmGapTimeout)
}
