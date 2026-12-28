//go:build !ios_extension

package sdk

// Custom dns settings that name no resolver (factury alert 237): a custom
// editor saved with every resolver toggle off left the tunnel's dns with no
// server to ask, so the app showed connected while nothing loaded. Such
// settings apply as URnetwork's default, through the setter, a stored
// record's load and the summary, and custom settings with any resolver of the
// user's are kept as given (owner, 2026-12-15: a user's custom dns is always
// used). The tests drive the real DeviceLocal setter, record file and load
// path, with no network, and documentation addresses and .example names only.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The custom draft an editor starts from the settings in force
// (DnsResolverSettingsAsCustom), with every resolver toggle turned off and
// the lists kept, as the Linux sheet saved it.
func testingCustomDnsWithEveryToggleOff(base *DnsResolverSettings) *DnsResolverSettings {
	custom := DnsResolverSettingsAsCustom(base)
	custom.EnableRemoteDoh = false
	custom.EnableLocalDoh = false
	custom.EnableRemoteDns = false
	custom.EnableLocalDns = false
	return custom
}

// Custom settings that ask no one: every toggle off with the lists kept, a
// toggle on with an empty list, one with only blank entries, and a toggle on
// whose kind has no server while another kind's list is full.
func testingCustomDnsWithNoResolver() []*DnsResolverSettings {
	return []*DnsResolverSettings{
		testingCustomDnsWithEveryToggleOff(GetDefaultDnsResolverSettings()),
		{},
		{EnableRemoteDoh: true, EnableLocalDns: true},
		{EnableLocalDns: true, LocalDnsIpv4: testing_stringList(" "), LocalDnsIpv6: testing_stringList("")},
		{EnableLocalDoh: true, RemoteDohUrlsIpv4: testing_stringList("https://192.0.2.80/dns-query"), RemoteDnsIpv4: testing_stringList("192.0.2.53")},
	}
}

// Custom settings that name a resolver of the user's, each of one kind.
func testingCustomDnsWithAResolver() []*DnsResolverSettings {
	return []*DnsResolverSettings{
		// a router as the local dns server, as the alert's user chose
		{EnableLocalDns: true, LocalDnsIpv4: testing_stringList("192.0.2.1")},
		{EnableLocalDoh: true, LocalDohUrlsIpv4: testing_stringList("https://doh.user.example/dns-query")},
		{EnableRemoteDns: true, RemoteDnsIpv6: testing_stringList("2001:db8::53")},
		{EnableRemoteDoh: true, RemoteDohUrlsIpv6: testing_stringList("https://[2001:db8::80]/dns-query")},
	}
}

// URnetwork's default as the device reads it back, with a fallback choice and
// a mask.
func testingDefaultDnsWith(enableFallback bool, dnsUpgradeMaskAddress string) *DnsResolverSettings {
	settings := GetDefaultDnsResolverSettings()
	settings.EnableFallback = enableFallback
	if dnsUpgradeMaskAddress != "" {
		settings.DnsUpgradeMaskAddress = dnsUpgradeMaskAddress
	}
	return settings
}

// The resolver a device installed in its mux.
func testingInstalledDnsResolver(device *DeviceLocal) *connect.DnsResolverSettings {
	device.stateLock.Lock()
	defer device.stateLock.Unlock()
	return device.upgradeMuxSettings.Dns.Resolver
}

// The root cause: the setter took custom settings with every resolver toggle
// off and installed a resolver that asks no one. Each shape of a custom
// setting with no resolver now applies URnetwork's default, through the
// tunnel only, and the device saves the default, so a reload resolves too.
func TestDeviceLocalCustomDnsWithNoResolverAppliesTheDefault(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testing_loadedBlockDevice(t, fixture.networkSpace)
	defaultResolver := (&DnsResolverSettings{PresetId: DnsPresetIdDefault}).toConnect()

	for _, custom := range testingCustomDnsWithNoResolver() {
		// a custom resolver in force first, so each case changes the settings
		device.SetDnsResolverSettings(testingCustomDnsWithAResolver()[0])
		device.SetDnsResolverSettings(custom)
		connect.AssertEqual(t, testingDnsResolverSettingsValue(device.GetDnsResolverSettings()), testingDnsResolverSettingsValue(testingDefaultDnsWith(false, "")))
		connect.AssertEqual(t, testingInstalledDnsResolver(device), defaultResolver)
	}

	// the user's Fast DNS on connect choice and mask stay with the default
	device.SetDnsResolverSettings(&DnsResolverSettings{EnableFallback: true, DnsUpgradeMaskAddress: "192.0.2.53"})
	want := testingDefaultDnsWith(true, "192.0.2.53")
	connect.AssertEqual(t, testingDnsResolverSettingsValue(device.GetDnsResolverSettings()), testingDnsResolverSettingsValue(want))

	testingJoinPreferenceDevice(t, device)
	reloaded := testing_loadedBlockDevice(t, fixture.networkSpace)
	connect.AssertEqual(t, testingDnsResolverSettingsValue(reloaded.GetDnsResolverSettings()), testingDnsResolverSettingsValue(want))
	resolver := testingInstalledDnsResolver(reloaded)
	if !resolver.EnableRemoteDoh || resolver.EnableLocalDoh || resolver.EnableRemoteDns || resolver.EnableLocalDns {
		t.Fatalf("the reloaded default resolves off the tunnel's DoH: %+v", resolver)
	}
}

// A record an earlier release saved with every toggle off, at today's record
// versions, loads as URnetwork's default: on the device, so the tunnel
// resolves with no user action, and in the app's copy of the settings.
func TestDeviceLocalStoredCustomDnsWithNoResolverLoadsTheDefault(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	localState := fixture.networkSpace.GetAsyncLocalState().GetLocalState()
	data, err := encodeDnsResolverSettingsRecord(testingCustomDnsWithEveryToggleOff(GetDefaultDnsResolverSettings()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localState.localStorageDir, ".dns_resolver_settings"), data, LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
	want := testingDnsResolverSettingsValue(testingDefaultDnsWith(false, ""))

	connect.AssertEqual(t, testingDnsResolverSettingsValue(localState.GetDnsResolverSettings()), want)
	device := testing_loadedBlockDevice(t, fixture.networkSpace)
	connect.AssertEqual(t, testingDnsResolverSettingsValue(device.GetDnsResolverSettings()), want)
	connect.AssertEqual(t, testingInstalledDnsResolver(device), (&DnsResolverSettings{PresetId: DnsPresetIdDefault}).toConnect())
}

// The edit rule and the summary, which a remote device's queued settings and
// the screens read: custom settings with no resolver are URnetwork's
// default, and so are the settings an editor that keeps the read-back
// default as its draft makes by turning every toggle off.
func TestDnsResolverSettingsAsEditedAppliesNoResolverAsDefault(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	want := testingDnsResolverSettingsValue(testingDefaultDnsWith(false, ""))
	readBackDefault := GetDefaultDnsResolverSettings()
	readBackDefault.EnableRemoteDoh = false
	for _, settings := range append(testingCustomDnsWithNoResolver(), readBackDefault) {
		connect.AssertEqual(t, testingDnsResolverSettingsValue(dnsResolverSettingsAsEdited(settings)), want)
		connect.AssertEqual(t, testingDnsResolverSettingsValue(ownDnsResolverSettings(settings)), want)
		summary := DescribeDnsResolverSettings(settings, "")
		connect.AssertEqual(t, []string{summary.Kind, summary.PillKey}, []string{DnsPickKindDefault, ""})
	}
}

// Custom settings with any resolver of the user's are kept as given, by the
// edit rule, the device's own value, the summary and the installed resolver:
// the repair never replaces a user's own dns (with post quantum on, its
// lookups use it too: TestDnsCustomListUsesTheUsersPlainResolverWithPostQuantumOn).
func TestCustomDnsWithAResolverOfTheUsersIsKept(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	for _, custom := range testingCustomDnsWithAResolver() {
		if edited := dnsResolverSettingsAsEdited(custom); edited != custom {
			t.Errorf("%+v edited as %+v", custom, edited)
		}
		owned := ownDnsResolverSettings(custom)
		connect.AssertEqual(t, owned.PresetId, "")
		connect.AssertEqual(t, testingDnsResolverSettingsLists(owned), testingDnsResolverSettingsLists(dnsResolverSettingsFromConnect(custom.customToConnect())))
		connect.AssertEqual(t, DescribeDnsResolverSettings(custom, "").Kind, DnsPickKindCustom)
	}

	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testing_loadedBlockDevice(t, fixture.networkSpace)
	router := testingCustomDnsWithAResolver()[0]
	device.SetDnsResolverSettings(router)
	resolver := testingInstalledDnsResolver(device)
	if !resolver.EnableLocalDns || resolver.EnableRemoteDoh {
		t.Fatalf("the user's router resolves as %+v", resolver)
	}
	connect.AssertEqual(t, resolver.LocalDnsIpv4, []string{"192.0.2.1"})
	connect.AssertEqual(t, device.GetDnsResolverSettings().PresetId, "")
}

// The editors' Update rule: a selection always has a resolver, custom
// settings only with a toggle on and a server in its list.
func TestDnsResolverSettingsHasResolver(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	if DnsResolverSettingsHasResolver(nil) {
		t.Error("nil settings have a resolver")
	}
	for _, selection := range []*DnsResolverSettings{
		{PresetId: DnsPresetIdDefault},
		{PresetId: DnsPresetIdRegionalPrefix + "kz"},
		{PresetId: "alpha-ads"},
		GetDefaultDnsResolverSettings(),
	} {
		if !DnsResolverSettingsHasResolver(selection) {
			t.Errorf("the selection %q has no resolver", selection.PresetId)
		}
	}
	for _, custom := range testingCustomDnsWithNoResolver() {
		if DnsResolverSettingsHasResolver(custom) {
			t.Errorf("%+v has a resolver", custom)
		}
	}
	for _, custom := range testingCustomDnsWithAResolver() {
		if !DnsResolverSettingsHasResolver(custom) {
			t.Errorf("%+v has no resolver", custom)
		}
	}
}
