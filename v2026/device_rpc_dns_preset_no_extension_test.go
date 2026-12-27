//go:build !ios_extension

// The tests of device_rpc_dns_preset_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_rpc_dns_preset_test.go
// builds there.
package sdk

import (
	"context"
	"testing"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect/v2026"
)

// The device rpc sets and reads the selection, the status and the count; a
// refused selection is answered with the fixed refusal, the rpc keeps serving
// and the previous settings stay; a sync that carries one completes, skips it
// and applies the rest.
func TestDeviceLocalRpcDnsPreset(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testing_loadedBlockDevice(t, fixture.networkSpace)
	_, counter := testingDnsResolverFakeMux(device)
	_, client := testingPreferenceRpc(t, device)

	selected := testingPresetSettings(t, "gamma-personal", "abc123")
	var void RpcVoid
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.SetDnsResolverSettings",
		&DeviceRemoteDnsResolverSettings{DnsResolverSettings: newDnsResolverSettingsRpc(selected)}, &void); err != nil {
		t.Fatal(err)
	}
	var current *DeviceRemoteDnsResolverSettings
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.GetDnsResolverSettings", RpcNoArg(0), &current); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, testingDnsResolverSettingsValue(current.DnsResolverSettings.toDnsResolverSettings()), testingDnsResolverSettingsValue(selected))

	counter.set(17)
	var status *DnsResolverStatus
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.GetDnsResolverStatus", RpcNoArg(0), &status); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, []any{status.PresetId, status.State, status.BlockedCount}, []any{"gamma-personal", DnsResolverStateUnknown, int64(17)})
	var count int64
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.GetDnsBlockedCount", RpcNoArg(0), &count); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, count, int64(17))

	refused := &DnsResolverSettings{PresetId: "gamma-personal", PresetPersonalId: "not-an-id"}
	err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.SetDnsResolverSettings",
		&DeviceRemoteDnsResolverSettings{DnsResolverSettings: newDnsResolverSettingsRpc(refused)}, &void)
	if err == nil || err.Error() != "invalid dns-resolver-settings" {
		t.Fatalf("the rpc did not report the refusal: %v", err)
	}
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.GetDnsResolverSettings", RpcNoArg(0), &current); err != nil {
		t.Fatalf("the rpc stopped serving after the refusal: %v", err)
	}
	connect.AssertEqual(t, current.DnsResolverSettings.PresetPersonalId, "abc123")

	request := &DeviceRemoteSyncRequest{InstanceId: device.instanceId, RpcVersion: DeviceRpcVersion}
	request.State.DnsResolverSettings.Set(newDnsResolverSettingsRpc(refused))
	// applied after the dns settings, so it shows the rest of the sync still runs
	request.State.BlockerEnabled.Set(true)
	syncResponse := &DeviceRemoteSyncResponse{}
	if err := testingPreferenceRpcCall(t, client, "DeviceLocalRpc.Sync", request, syncResponse); err != nil {
		t.Fatalf("a sync carrying a refused selection failed: %v", err)
	}
	if syncResponse.Error != "" || !device.GetBlockerEnabled() {
		t.Fatalf("the sync stopped at the refused selection: %q", syncResponse.Error)
	}
	connect.AssertEqual(t, device.GetDnsResolverSettings().PresetPersonalId, "abc123")
}

// A remote sets and reads the local device's selection, reads its status and
// count, and hears its status changes; with the device gone it reads the last
// status and no count (C5, I3).
func TestDeviceRemoteDnsPresetOverTheRpc(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deviceLocal, deviceRemote := testing_newSyncedDeviceLocalRemote(t, ctx)
	upgradeMux, counter := testingDnsResolverFakeMux(deviceLocal)
	deviceLocal.testingDnsResolverProbe = func(ctx context.Context, upgradeMux *connect.UpgradeMux, name string) []connect.DnsResolverProbeResult {
		return []connect.DnsResolverProbeResult{testingProbeResult(dnsmessage.RCodeSuccess, []string{"0.0.0.0"})}
	}
	listener := newTestingDnsResolverStatusListener()
	sub := deviceRemote.AddDnsResolverStatusChangeListener(listener)
	defer sub.Close()

	selected := testingPresetSettings(t, "alpha-ads", "")
	deviceRemote.SetDnsResolverSettings(selected)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, deviceLocal.GetDnsResolverSettings().PresetId, "alpha-ads")
	connect.AssertEqual(t, testingDnsResolverSettingsValue(deviceRemote.GetDnsResolverSettings()), testingDnsResolverSettingsValue(selected))
	listener.next(t, "of the selection over the rpc", func(status *DnsResolverStatus) bool { return status.PresetId == "alpha-ads" })

	deviceLocal.dnsResolverHealthChanged(upgradeMux, connect.DnsResolverHealth{State: connect.DnsResolverHealthOk})
	confirmed := listener.next(t, "confirmed over the rpc", func(status *DnsResolverStatus) bool {
		return status.State == DnsResolverStateOk && status.Verification == DnsResolverVerificationConfirmed
	})
	connect.AssertEqual(t, confirmed.PresetId, "alpha-ads")
	counter.set(9)
	// the getters answer the device once their reads in the background land
	// (device_remote_getter_read.go)
	connect.AssertEqual(t, testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetDnsBlockedCount), int64(9))
	remoteStatus := testingDeviceRemoteGetAfterRead(t, deviceRemote, deviceRemote.GetDnsResolverStatus)
	connect.AssertEqual(t, []any{remoteStatus.State, remoteStatus.Verification, remoteStatus.BlockedCount},
		[]any{DnsResolverStateOk, DnsResolverVerificationConfirmed, int64(9)})

	deviceLocal.Close()
	testWaitRemoteDisconnected(t, deviceRemote)
	connect.AssertEqual(t, deviceRemote.GetDnsBlockedCount(), int64(0))
	cached := deviceRemote.GetDnsResolverStatus()
	connect.AssertEqual(t, []any{cached.State, cached.Verification}, []any{DnsResolverStateOk, DnsResolverVerificationConfirmed})
}
