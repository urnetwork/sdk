package sdk

// The dns selection in the saved record (connect ADBLOCK3RD E2, E3, E4, E5,
// E6, A7): PresetVersion and the migration of records from before the
// presets, on top of the DefaultServersVersion migrations; the selection's
// round trip, an older sdk's view of the record, a dropped preset, the
// refusals and the hosted device. The tests drive the real record files and
// the DeviceLocal load path, with no network.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A record exactly as an sdk before the presets wrote it at
// DefaultServersVersion 2: the whole settings object and both versions, with
// no selection.
func testingWriteVersion2DnsResolverSettings(t *testing.T, localStorageDir string, dnsResolverSettings *DnsResolverSettings) {
	t.Helper()
	legacy := copyDnsResolverSettings(dnsResolverSettings)
	data, err := json.Marshal(&struct {
		EnableRemoteDoh       bool
		EnableLocalDoh        bool
		EnableRemoteDns       bool
		EnableLocalDns        bool
		EnableFallback        bool
		DnsUpgradeMaskAddress string
		RemoteDohUrlsIpv4     *StringList
		RemoteDohUrlsIpv6     *StringList
		LocalDohUrlsIpv4      *StringList
		LocalDohUrlsIpv6      *StringList
		RemoteDnsIpv4         *StringList
		RemoteDnsIpv6         *StringList
		LocalDnsIpv4          *StringList
		LocalDnsIpv6          *StringList
		FallbackOptInVersion  int
		DefaultServersVersion int
	}{
		EnableRemoteDoh:       legacy.EnableRemoteDoh,
		EnableLocalDoh:        legacy.EnableLocalDoh,
		EnableRemoteDns:       legacy.EnableRemoteDns,
		EnableLocalDns:        legacy.EnableLocalDns,
		EnableFallback:        legacy.EnableFallback,
		DnsUpgradeMaskAddress: legacy.DnsUpgradeMaskAddress,
		RemoteDohUrlsIpv4:     legacy.RemoteDohUrlsIpv4,
		RemoteDohUrlsIpv6:     legacy.RemoteDohUrlsIpv6,
		LocalDohUrlsIpv4:      legacy.LocalDohUrlsIpv4,
		LocalDohUrlsIpv6:      legacy.LocalDohUrlsIpv6,
		RemoteDnsIpv4:         legacy.RemoteDnsIpv4,
		RemoteDnsIpv6:         legacy.RemoteDnsIpv6,
		LocalDnsIpv4:          legacy.LocalDnsIpv4,
		LocalDnsIpv6:          legacy.LocalDnsIpv6,
		FallbackOptInVersion:  1,
		DefaultServersVersion: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localStorageDir, ".dns_resolver_settings"), data, LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
}

// The settings as a comparable value, an absent list the same as an empty
// one, as the record and the apps read them.
type testingDnsResolverSettingsComparable struct {
	PresetId              string
	PresetPersonalId      string
	EnableRemoteDoh       bool
	EnableLocalDoh        bool
	EnableRemoteDns       bool
	EnableLocalDns        bool
	EnableFallback        bool
	DnsUpgradeMaskAddress string
	Lists                 map[string][]string
}

func testingDnsResolverSettingsValue(settings *DnsResolverSettings) *testingDnsResolverSettingsComparable {
	if settings == nil {
		return nil
	}
	lists := map[string][]string{}
	for name, list := range testingDnsResolverSettingsLists(settings) {
		lists[name] = append([]string{}, list...)
	}
	return &testingDnsResolverSettingsComparable{
		PresetId:              settings.PresetId,
		PresetPersonalId:      settings.PresetPersonalId,
		EnableRemoteDoh:       settings.EnableRemoteDoh,
		EnableLocalDoh:        settings.EnableLocalDoh,
		EnableRemoteDns:       settings.EnableRemoteDns,
		EnableLocalDns:        settings.EnableLocalDns,
		EnableFallback:        settings.EnableFallback,
		DnsUpgradeMaskAddress: settings.DnsUpgradeMaskAddress,
		Lists:                 lists,
	}
}
