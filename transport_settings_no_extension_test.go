//go:build !ios_extension

// The tests of transport_settings_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of transport_settings_test.go
// builds there.
package sdk

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func TestDeviceLocalTransportSettingsChangeListeners(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	device := testing_newBlockDeviceWithNetworkSpace(t, networkSpace, byJwt, false)
	defer testingCloseAndJoin(t, "device", device)
	listener := newTestingTransportSettingsChangeListener()
	clientSub := device.AddTransportSettingsChangeListener(listener)
	providerSub := device.AddProviderTransportSettingsChangeListener(listener)

	clientSettings := testingTransportSettings(
		TransportModeH1,
		&TransportModePriority{Mode: TransportModeH3, Priority: 1},
		&TransportModePriority{Mode: TransportModeH1, Priority: 1},
	)
	providerSettings := testingTransportSettings(
		TransportModeDns,
		&TransportModePriority{Mode: TransportModeDns, Priority: 1},
	)
	device.SetTransportSettings(clientSettings)
	device.SetProviderTransportSettings(providerSettings)

	clientValues := listener.waitForCount(t, false, 1)
	providerValues := listener.waitForCount(t, true, 1)
	assertTransportSettings(t, clientValues[0], clientSettings, false)
	assertTransportSettings(t, providerValues[0], providerSettings, true)

	// Callers and listeners receive detached graphs. Mutating either cannot
	// rewrite the effective device policy.
	clientSettings.Mode = TransportModeDnsPump
	clientValues[0].Mode = TransportModeH3
	providerSettings.Mode = TransportModeH1
	providerValues[0].Mode = TransportModeH3
	connect.AssertEqual(t, device.GetTransportSettings().Mode, TransportModeH1)
	connect.AssertEqual(t, device.GetProviderTransportSettings().Mode, TransportModeDns)

	// Canonically equal writes are not changes and do not fire listeners.
	device.SetTransportSettings(device.GetTransportSettings().Clone())
	device.SetProviderTransportSettings(device.GetProviderTransportSettings().Clone())
	connect.AssertEqual(t, len(listener.values(false)), 1)
	connect.AssertEqual(t, len(listener.values(true)), 1)

	clientSub.Close()
	providerSub.Close()
	device.SetTransportSettings(testingTransportSettings(
		TransportModeH3,
		&TransportModePriority{Mode: TransportModeH3, Priority: 1},
	))
	device.SetProviderTransportSettings(testingTransportSettings(
		TransportModeH1,
		&TransportModePriority{Mode: TransportModeH1, Priority: 1},
	))
	connect.AssertEqual(t, len(listener.values(false)), 1)
	connect.AssertEqual(t, len(listener.values(true)), 1)
}

func TestDeviceRemoteTransportSettingsChangeListenersOfflineAndRpc(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)
	clientId := connect.NewId()
	instanceId := NewId()

	// Start the remote before a service exists so listener registration and
	// setter notification exercise the real offline queue.
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "remote device", deviceRemote)

	listener := newTestingTransportSettingsChangeListener()
	clientSub := deviceRemote.AddTransportSettingsChangeListener(listener)
	defer clientSub.Close()
	providerSub := deviceRemote.AddProviderTransportSettingsChangeListener(listener)
	defer providerSub.Close()

	clientOffline := testingTransportSettings(
		TransportModeH1,
		&TransportModePriority{Mode: TransportModeH1, Priority: 1},
	)
	providerOffline := testingTransportSettings(
		TransportModeDns,
		&TransportModePriority{Mode: TransportModeDns, Priority: 1},
	)
	deviceRemote.SetTransportSettings(clientOffline)
	deviceRemote.SetProviderTransportSettings(providerOffline)
	assertTransportSettings(t, listener.waitForCount(t, false, 1)[0], clientOffline, false)
	assertTransportSettings(t, listener.waitForCount(t, true, 1)[0], providerOffline, true)

	// A repeated offline write still stays queued for synchronization but does
	// not report a setting change.
	deviceRemote.SetTransportSettings(clientOffline.Clone())
	deviceRemote.SetProviderTransportSettings(providerOffline.Clone())
	connect.AssertEqual(t, len(listener.values(false)), 1)
	connect.AssertEqual(t, len(listener.values(true)), 1)

	localSettings := testDeviceLocalSettingsRpc()
	localSettings.DisableLogging = true
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		localSettings,
		clientId,
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "local device", deviceLocal)

	deviceRemote.Sync()
	connect.AssertEqual(t, deviceRemote.waitForSync(10*time.Second), true)
	// SyncReverse publishes one level event for every registered listener so a
	// cold app process immediately sees the extension's authoritative state.
	assertTransportSettings(t, listener.waitForCount(t, false, 2)[1], clientOffline, false)
	assertTransportSettings(t, listener.waitForCount(t, true, 2)[1], providerOffline, true)

	clientFromLocal := testingTransportSettings(
		TransportModeH3,
		&TransportModePriority{Mode: TransportModeH3, Priority: 1},
	)
	providerFromLocal := testingTransportSettings(
		TransportModeDnsPump,
		&TransportModePriority{Mode: TransportModeDnsPump, Priority: 1},
	)
	deviceLocal.SetTransportSettings(clientFromLocal)
	deviceLocal.SetProviderTransportSettings(providerFromLocal)
	assertTransportSettings(t, listener.waitForCount(t, false, 3)[2], clientFromLocal, false)
	assertTransportSettings(t, listener.waitForCount(t, true, 3)[2], providerFromLocal, true)

	clientFromRemote := DefaultTransportSettings()
	providerFromRemote := testingTransportSettings(
		TransportModeH1,
		&TransportModePriority{Mode: TransportModeH1, Priority: 1},
	)
	deviceRemote.SetTransportSettings(clientFromRemote)
	deviceRemote.SetProviderTransportSettings(providerFromRemote)
	clientValues := listener.waitForCount(t, false, 4)
	providerValues := listener.waitForCount(t, true, 4)
	assertTransportSettings(t, clientValues[3], clientFromRemote, false)
	assertTransportSettings(t, providerValues[3], providerFromRemote, true)

	// Reverse RPC payloads are detached from DeviceRemote's cached state.
	clientValues[3].Mode = TransportModeDns
	providerValues[3].Mode = TransportModeDnsPump
	assertTransportSettings(t, deviceRemote.GetTransportSettings(), clientFromRemote, false)
	assertTransportSettings(t, deviceRemote.GetProviderTransportSettings(), providerFromRemote, true)
}
