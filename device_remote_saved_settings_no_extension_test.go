//go:build !ios_extension

// The tests of device_remote_saved_settings_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_remote_saved_settings_test.go
// builds there.
package sdk

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Custom servers, with Fast DNS on connect off.
func newSavedSettingsTestCustomDnsSettings() *DnsResolverSettings {
	settings := DnsResolverSettingsAsCustom(GetDefaultDnsResolverSettings())
	settings.RemoteDohUrlsIpv4 = testing_stringList("https://192.0.2.80/dns-query")
	settings.RemoteDohUrlsIpv6 = testing_stringList("https://[2001:db8::80]/dns-query")
	settings.EnableFallback = false
	return settings
}

// support inbox 8227, for the dns settings: a personal adblock preset, its id,
// custom servers and Fast DNS on connect came back as the defaults after a
// restart. The new device the remote synced with was given none of the
// settings the app had saved.
func TestDeviceRemoteQueuesTheSavedDnsSettingsForItsDevice(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	for _, c := range []struct {
		name     string
		settings func() *DnsResolverSettings
	}{
		{name: "personal preset with fast dns on connect", settings: func() *DnsResolverSettings { return newSavedSettingsTestPresetDnsSettings(t) }},
		{name: "custom servers without fast dns on connect", settings: newSavedSettingsTestCustomDnsSettings},
	} {
		networkSpace, byJwt := newSavedSettingsTestSpace(t)
		localState := networkSpace.GetAsyncLocalState().GetLocalState()
		if err := localState.SetDnsResolverSettings(c.settings()); err != nil {
			t.Fatalf("%s: save: %v", c.name, err)
		}
		saved := localState.GetDnsResolverSettings()

		deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)

		if !sameSavedSettingsTestDnsSettings(deviceRemote.GetDnsResolverSettings(), saved) {
			t.Errorf("%s: the dns settings with the tunnel down are not the saved ones", c.name)
			continue
		}
		syncRequest := deviceRemote.takeSyncRequest()
		if !syncRequest.State.DnsResolverSettings.IsSet ||
			!sameSavedSettingsTestDnsSettings(syncRequest.State.DnsResolverSettings.Value.toDnsResolverSettings(), saved) {
			t.Errorf("%s: the first sync does not give the new device the saved dns settings", c.name)
		}
	}
}

// Dns settings the device reports while the app's are queued predate them:
// the next sync applies the queued ones over them.
func TestDeviceRemoteDoesNotSaveADnsReportThatPredatesAQueuedWrite(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()

	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	deviceRemote.SetDnsResolverSettings(newSavedSettingsTestPresetDnsSettings(t))
	queued := deviceRemote.GetDnsResolverSettings()
	reportSavedSettingsTestDnsSettings(t, deviceRemote, ownDnsResolverSettings(newSavedSettingsTestCustomDnsSettings()))
	waitForSavedSettingsTestSaves(t, networkSpace)

	if !sameSavedSettingsTestDnsSettings(localState.GetDnsResolverSettings(), queued) {
		t.Fatal("the saved dns settings are not the queued ones")
	}
}

// A hosted device's dns settings and blocker are its own, not the app's.
func TestHostedDeviceRemoteNeitherQueuesNorSavesTheDnsSettingsOrBlocker(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	if err := localState.SetDnsResolverSettings(newSavedSettingsTestPresetDnsSettings(t)); err != nil {
		t.Fatalf("save: %v", err)
	}
	saved := localState.GetDnsResolverSettings()

	settings := defaultDeviceRpcSettings()
	settings.Address = requireRemoteAddress(testing_freeHostPort())
	settings.DisableHostedIncompatible = true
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

	syncRequest := deviceRemote.takeSyncRequest()
	if syncRequest.State.DnsResolverSettings.IsSet || syncRequest.State.BlockerEnabled.IsSet {
		t.Fatal("the app's dns settings or blocker were queued for a hosted device")
	}
	reportSavedSettingsTestDnsSettings(t, deviceRemote, ownDnsResolverSettings(newSavedSettingsTestCustomDnsSettings()))
	reportSavedSettingsTestBlocker(t, deviceRemote, true)
	deviceRemote.SetBlockerEnabled(true)
	waitForSavedSettingsTestSaves(t, networkSpace)
	if !sameSavedSettingsTestDnsSettings(localState.GetDnsResolverSettings(), saved) {
		t.Fatal("the hosted device's dns settings replaced the app's")
	}
	if savedSettingsTestBlockerSaved(localState) {
		t.Fatal("the hosted device's blocker was saved as the app's")
	}
}

// A sync that carries the device's own dns settings leaves its resolvers
// alone. Every remote now queues the app's saved settings, also on an attach
// to a running device, and applying them again installed them anew, which
// restarts a live device's resolvers.
func TestDeviceLocalRpcSyncLeavesTheDevicesOwnDnsSettingsAlone(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testing_loadedBlockDevice(t, fixture.networkSpace)
	_, client := testingPreferenceRpc(t, device)

	var void RpcVoid
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.SetDnsResolverSettings",
		&DeviceRemoteDnsResolverSettings{DnsResolverSettings: newDnsResolverSettingsRpc(newSavedSettingsTestPresetDnsSettings(t))}, &void); err != nil {
		t.Fatal(err)
	}
	installed := testingSavedSettingsInstalledMuxSettings(device)
	saveSequence := device.GetLastLocalStateSaveResult().GetSequence()

	sync := func(settings *DnsResolverSettings) {
		t.Helper()
		request := &DeviceRemoteSyncRequest{InstanceId: device.instanceId, RpcVersion: DeviceRpcVersion}
		// queued as a remote queues them (DeviceRemote.SetDnsResolverSettings)
		request.State.DnsResolverSettings.Set(newDnsResolverSettingsRpc(dnsResolverSettingsAsEdited(settings)))
		response := &DeviceRemoteSyncResponse{}
		if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.Sync", request, response); err != nil {
			t.Fatalf("sync: %v", err)
		}
		if response.Error != "" {
			t.Fatalf("sync: %s", response.Error)
		}
	}

	// the app's copy of what the device has, as a new remote queues it
	sync(device.GetDnsResolverSettings())
	if testingSavedSettingsInstalledMuxSettings(device) != installed {
		t.Fatal("the sync installed the device's own dns settings again, restarting its resolvers")
	}
	if device.GetLastLocalStateSaveResult().GetSequence() != saveSequence {
		t.Fatal("the sync saved the device's own dns settings again")
	}

	// other settings still apply
	custom := newSavedSettingsTestCustomDnsSettings()
	sync(custom)
	if testingSavedSettingsInstalledMuxSettings(device) == installed ||
		!sameSavedSettingsTestDnsSettings(device.GetDnsResolverSettings(), ownDnsResolverSettings(dnsResolverSettingsAsEdited(custom))) {
		t.Fatal("the sync did not apply dns settings that differ from the device's")
	}
}

// A personal adblock preset with its id, and Fast DNS on connect on.
func newSavedSettingsTestPresetDnsSettings(t *testing.T) *DnsResolverSettings {
	t.Helper()
	settings := testingPresetSettings(t, "gamma-personal", savedSettingsTestPersonalId)
	settings.EnableFallback = true
	return settings
}

// The dns settings the app set through the remote were given only to the
// device, which did not keep them, and were gone after a restart.
func TestDeviceRemoteSavesTheDnsSettingsTheAppSetsForTheNextDevice(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()

	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	deviceRemote.SetDnsResolverSettings(newSavedSettingsTestPresetDnsSettings(t))
	waitForSavedSettingsTestSaves(t, networkSpace)

	saved := localState.GetDnsResolverSettings()
	if saved == nil || !sameSavedSettingsTestDnsSettings(saved, deviceRemote.GetDnsResolverSettings()) {
		t.Fatal("the dns settings the app set were not saved")
	}
	// the next launch, or the next tunnel session, gives its device them
	syncRequest := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt).takeSyncRequest()
	if !syncRequest.State.DnsResolverSettings.IsSet ||
		!sameSavedSettingsTestDnsSettings(syncRequest.State.DnsResolverSettings.Value.toDnsResolverSettings(), saved) {
		t.Fatal("the next device is not given the dns settings the app set")
	}
}

// The device's own dns settings are the whole value: a remote that never had
// any saved keeps the ones its device reports.
func TestDeviceRemoteSavesTheDnsSettingsItsDeviceReports(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()

	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	reported := ownDnsResolverSettings(newSavedSettingsTestPresetDnsSettings(t))
	reportSavedSettingsTestDnsSettings(t, deviceRemote, reported)
	waitForSavedSettingsTestSaves(t, networkSpace)

	if !sameSavedSettingsTestDnsSettings(localState.GetDnsResolverSettings(), reported) {
		t.Fatal("the dns settings the device reported were not saved")
	}
}

// Signing out wipes the account's local settings (LocalState.Logout). A save
// after it must not bring its dns settings or blocker back for the next
// account.
func TestDeviceRemoteDropsDnsAndBlockerSavesAfterSignOut(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()

	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	if err := localState.Logout(); err != nil {
		t.Fatalf("logout: %v", err)
	}
	deviceRemote.SetDnsResolverSettings(newSavedSettingsTestPresetDnsSettings(t))
	deviceRemote.SetBlockerEnabled(true)
	waitForSavedSettingsTestSaves(t, networkSpace)

	if localState.GetDnsResolverSettings() != nil {
		t.Fatal("dns settings were saved after the sign-out")
	}
	if savedSettingsTestBlockerSaved(localState) {
		t.Fatal("the blocker was saved after the sign-out")
	}
}

// A failed save logs which setting failed and nothing of its value: the dns
// settings carry a personal id, which the failure's own error text names here.
func TestDeviceRemoteNeverLogsTheDnsPersonalId(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	// the commit fails with an error that names the id
	localState.testingBeforePreferenceCommit = func(name string) error {
		return errors.New("refused commit for " + savedSettingsTestPersonalId)
	}
	logger := &testingSavedSettingsLogger{}
	settings := defaultDeviceRpcSettings()
	settings.Address = requireRemoteAddress(testing_freeHostPort())
	settings.ClientSettings.Log = logger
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

	deviceRemote.SetDnsResolverSettings(newSavedSettingsTestPresetDnsSettings(t))
	waitForSavedSettingsTestSaves(t, networkSpace)

	personalId := regexp.MustCompile(`\b` + savedSettingsTestPersonalId + `\b`)
	failureLogged := false
	for _, line := range logger.allLines() {
		if personalId.MatchString(line) || strings.Contains(line, "refused commit") || strings.Contains(line, "id.gamma.example") {
			t.Fatal("a log line carries the personal id")
		}
		if strings.Contains(line, "save dns settings failed") {
			failureLogged = true
		}
	}
	if !failureLogged {
		t.Fatal("the failed dns settings save was not logged")
	}
}

// Whether two dns settings are the same, compared without printing them.
func sameSavedSettingsTestDnsSettings(a *DnsResolverSettings, b *DnsResolverSettings) bool {
	return reflect.DeepEqual(testingDnsResolverSettingsValue(a), testingDnsResolverSettingsValue(b))
}
