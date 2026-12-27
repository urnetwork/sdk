package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/connect"
)

// A reliability override is runtime state of the device process. That process
// can outlive the app that set the override: an app update replaces the app
// and leaves a running daemon alone. Nobody may stay on a setting the app no
// longer shows, so a new remote starts by clearing it.

// The first sync of a new remote carries the reset, which nothing the device
// holds can hide, and it is sent once.
func TestNewDeviceRemoteQueuesAReliabilityReset(t *testing.T) {
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	deviceRemote := testingReliabilityResetRemote(t, networkSpace, byJwt, false)

	first := deviceRemote.takeSyncRequest()
	if !first.State.ReliabilitySettings.IsSet {
		t.Fatal("the first sync leaves the device's override in place")
	}
	if first.State.ReliabilitySettings.Value != nil {
		t.Fatalf("the first sync sets an override: %+v", first.State.ReliabilitySettings.Value)
	}
	if next := deviceRemote.takeSyncRequest(); next.State.ReliabilitySettings.IsSet {
		t.Fatal("a later sync resets again")
	}
}

// A hosted device's host sets its own override, which its remotes leave alone.
func TestNewHostedDeviceRemoteQueuesNoReliabilityReset(t *testing.T) {
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	deviceRemote := testingReliabilityResetRemote(t, networkSpace, byJwt, true)

	if first := deviceRemote.takeSyncRequest(); first.State.ReliabilitySettings.IsSet {
		t.Fatal("a hosted device's override is reset by a new remote")
	}
}

// A remote with no device to reach, so its first sync request stays queued.
func testingReliabilityResetRemote(t *testing.T, networkSpace *NetworkSpace, byJwt string, hosted bool) *DeviceRemote {
	t.Helper()
	settings := defaultDeviceRpcSettings()
	settings.Address = requireRemoteAddress(testing_freeHostPort())
	settings.DisableHostedIncompatible = hosted
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		NewId(),
		settings,
		NewId().toConnectId(),
		testing_deviceRpcDialer(settings),
	)
	if err != nil {
		t.Fatalf("device remote: %v", err)
	}
	t.Cleanup(deviceRemote.Close)
	return deviceRemote
}

// The whole path: a device process with an override from an earlier app, then
// the app starts. The device is back on its defaults, in this window and in
// the next.
func TestAnEarlierAppsReliabilityOverrideEndsWithTheNextApp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)
	clientId := connect.NewId()
	instanceId := NewId()

	deviceLocal := testingNewReliabilityDeviceLocal(t, networkSpace, byJwt, instanceId, clientId)
	defer deviceLocal.Close()
	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("earlier app"))
	defaults := deviceLocal.GetReliabilitySettings()
	if defaults == nil {
		t.Fatal("no effective settings with a window")
	}
	weakened := *defaults
	weakened.ProviderProbe = !defaults.ProviderProbe
	weakened.UdpTeardownSignal = !defaults.UdpTeardownSignal
	weakened.HeartbeatIntervalMillis = 654321
	deviceLocal.SetReliabilitySettings(&weakened)
	connect.AssertEqual(t, *deviceLocal.GetReliabilitySettings(), weakened)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	connect.AssertEqual(t, err, nil)
	defer deviceRemote.Close()

	testingReliabilityWaitFor(t, "the device returns to its defaults", func() bool {
		effective := deviceLocal.GetReliabilitySettings()
		return effective != nil && *effective == *defaults
	})
	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("next window"))
	connect.AssertEqual(t, *deviceLocal.GetReliabilitySettings(), *defaults)
}

// The routing tier is a setting of its own. One set since the window was built
// lives only in the override, and a reset keeps it.
func TestResetReliabilitySettingsKeepsTheRoutingTier(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	deviceLocal := testingNewReliabilityDeviceLocal(t, networkSpace, byJwt, NewId(), connect.NewId())
	defer deviceLocal.Close()
	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("routing tier"))
	defaults := deviceLocal.GetReliabilitySettings()
	if defaults == nil {
		t.Fatal("no effective settings with a window")
	}
	deviceLocal.SetRoutingTier(RoutingTierLight)
	want := *defaults
	applyRoutingTierToReliabilitySettings(&want, RoutingTierLight)
	if want == *defaults {
		t.Fatal("the tier changes nothing, so the test shows nothing")
	}
	connect.AssertEqual(t, *deviceLocal.GetReliabilitySettings(), want)

	override := want
	override.HeartbeatIntervalMillis = 654321
	deviceLocal.SetReliabilitySettings(&override)
	deviceLocal.ResetReliabilitySettings()
	connect.AssertEqual(t, *deviceLocal.GetReliabilitySettings(), want)
}
