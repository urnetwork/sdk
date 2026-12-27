//go:build !ios_extension

// The tests of local_state_dns_default_servers_v3_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of local_state_dns_default_servers_v3_test.go
// builds there.
package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// An app's copy of "default" from the version 2 release, its lists the
// version 2 defaults, is that release's derivation, not an edit: it seeds the
// app's own LocalState copy, a device and the rpc as "default" with today's
// lists, and its summary reads as URnetwork's default. A preset-aware version
// 2 record of the selection loads the same way. Before version 3 the edit rule
// knew no version 2 lists, so the copy dropped out of "default" into Custom.
func TestVersion2DefaultSelectionSeedsAsTheSelection(t *testing.T) {
	copyOfDefault := testingVersion2DefaultDnsResolverSettings(false)
	copyOfDefault.PresetId = DnsPresetIdDefault
	today := testingDnsResolverSettingsValue(testingTodaysDefaultSelection(false))

	summary := DescribeDnsResolverSettings(copyOfDefault, "de")
	connect.AssertEqual(t, []string{summary.Kind, summary.PresetId}, []string{DnsPickKindDefault, DnsPresetIdDefault})

	mirror := &LocalState{localStorageDir: t.TempDir()}
	if err := mirror.SetDnsResolverSettings(copyOfDefault); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, testingDnsResolverSettingsValue(mirror.GetDnsResolverSettings()), today)

	record := &LocalState{localStorageDir: t.TempDir()}
	testingWritePresetEraVersion2DnsResolverSettings(t, record.localStorageDir, copyOfDefault)
	connect.AssertEqual(t, testingDnsResolverSettingsValue(record.GetDnsResolverSettings()), today)

	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testing_loadedBlockDevice(t, fixture.networkSpace)
	device.SetDnsResolverSettings(copyOfDefault)
	connect.AssertEqual(t, testingDnsResolverSettingsValue(device.GetDnsResolverSettings()), today)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deviceLocal, deviceRemote := testing_newSyncedDeviceLocalRemote(t, ctx)
	deviceRemote.SetDnsResolverSettings(copyOfDefault)
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, testingDnsResolverSettingsValue(deviceLocal.GetDnsResolverSettings()), today)
	connect.AssertEqual(t, testingDnsResolverSettingsValue(deviceRemote.GetDnsResolverSettings()), today)
}

// Each Google-only kz recommendation, v4 alone (2026-07-10 to 2026-09-11) and
// with its v6 address (2026-09-11 to 2026-11-08), in a record of any earlier
// version, loads as today's kz pick: "regional-kz", with the lists today's kz
// recommendation derives and no Google, and the fallback choice and mask it
// had. Version 0 is the Google era, version 1 the record a version 1 sdk wrote
// back as saved, and version 2 that of an sdk before the presets and of a
// preset-aware sdk, as Custom.
func TestGoogleKzRecommendationLoadsAsTodaysKzPick(t *testing.T) {
	writers := []struct {
		name  string
		write func(t *testing.T, localStorageDir string, settings *DnsResolverSettings)
	}{
		{name: "version 0", write: testingWriteGoogleEraDnsResolverSettings},
		{name: "version 1", write: testingWriteOpenDnsEraDnsResolverSettings},
		{name: "version 2", write: testingWriteVersion2DnsResolverSettings},
		{name: "version 2, preset-aware", write: testingWritePresetEraVersion2DnsResolverSettings},
	}
	variants := []struct {
		name           string
		ipv6           bool
		enableFallback bool
		mask           string
	}{
		{name: "v4 alone, no mask", ipv6: false, enableFallback: false, mask: ""},
		{name: "with v6", ipv6: true, enableFallback: true, mask: connect.DefaultDnsUpgradeMaskAddress},
	}
	for _, writer := range writers {
		for _, variant := range variants {
			name := writer.name + ", " + variant.name
			localState := &LocalState{localStorageDir: t.TempDir()}
			writer.write(t, localState.localStorageDir, testingGoogleKzRecommendation(variant.ipv6, variant.enableFallback, variant.mask))
			loaded := localState.GetDnsResolverSettings()
			if loaded == nil {
				t.Errorf("%s: the record did not load", name)
				continue
			}
			testingErrorGoogleDns(t, name, loaded)
			connect.AssertEqual(t, []string{loaded.PresetId, loaded.PresetPersonalId}, []string{"regional-kz", ""})
			connect.AssertEqual(t, []bool{loaded.EnableRemoteDoh, loaded.EnableLocalDoh, loaded.EnableRemoteDns, loaded.EnableLocalDns}, []bool{false, false, true, false})
			connect.AssertEqual(t, testingStringsOf(loaded.RemoteDnsIpv4), []string{"1.1.1.1", "9.9.9.10"})
			connect.AssertEqual(t, testingStringsOf(loaded.RemoteDnsIpv6), []string{"2606:4700:4700::1111", "2620:fe::10"})
			connect.AssertEqual(t, loaded.EnableFallback, variant.enableFallback)
			connect.AssertEqual(t, loaded.DnsUpgradeMaskAddress, connect.DefaultDnsUpgradeMaskAddress)
			summary := DescribeDnsResolverSettings(loaded, "kz")
			connect.AssertEqual(t, []string{summary.Kind, summary.PresetId}, []string{DnsPickKindRegional, "regional-kz"})
		}
	}
}
