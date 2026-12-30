//go:build !ios_extension

// The tests of local_state_dns_regional_v4_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of local_state_dns_regional_v4_test.go
// builds there.
package sdk

import (
	"slices"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Each earlier ir, tr and tm recommendation, in either order, in a record of
// every version that can hold it as the recommendation, loads as today's pick
// of its country with the fallback choice and mask it had: ir with today's
// list, and tr and tm, which have no recommendation, with URnetwork's default
// and the summary saying the pick dropped out, never with remote plain dns on
// and no server. Before version 4 they loaded as Custom with the servers that
// cannot answer an exit.
func TestEarlierRegionalRecommendationsLoadAsTodaysPick(t *testing.T) {
	if got := connect.RegionalDnsServerIps("ir"); !slices.Equal(got, []string{"178.22.122.100", "78.157.42.100"}) {
		t.Fatalf("connect's ir recommendation = %v", got)
	}
	for _, countryCode := range []string{"tr", "tm"} {
		if got := connect.RegionalDnsResolverSettings(countryCode); got != nil {
			t.Fatalf("connect recommends %+v for %s, want none", got, countryCode)
		}
	}
	for _, recommendation := range testingEarlierRegionalRecommendations {
		for _, version := range recommendation.versions {
			for i, write := range testingEarlierRecordWriters(version) {
				for _, enableFallback := range []bool{false, true} {
					name := recommendation.name
					localState := &LocalState{localStorageDir: t.TempDir()}
					write(t, localState.localStorageDir, testingEarlierRegionalRecommendation(recommendation.ipv4, recommendation.ipv6, enableFallback, connect.DefaultDnsUpgradeMaskAddress))
					loaded := localState.GetDnsResolverSettings()
					if loaded == nil {
						t.Errorf("%s, version %d writer %d: the record did not load", name, version, i)
						continue
					}
					if got, want := testingDnsResolverSettingsValue(loaded), testingTodaysRegionalPick(recommendation.countryCode, enableFallback); !testingDnsResolverSettingsComparableEqual(got, want) {
						t.Errorf("%s, version %d writer %d, fallback %t: loaded as %+v, want today's pick %+v", name, version, i, enableFallback, got, want)
					}
					testingErrorGoogleDns(t, name, loaded)
					if loaded.EnableRemoteDns && len(testingStringsOf(loaded.RemoteDnsIpv4)) == 0 && len(testingStringsOf(loaded.RemoteDnsIpv6)) == 0 {
						t.Errorf("%s, version %d: loaded with remote plain dns on and no server", name, version)
					}
					summary := DescribeDnsResolverSettings(loaded, recommendation.countryCode)
					if connect.RegionalDnsResolverSettings(recommendation.countryCode) == nil {
						if summary.Kind != DnsPickKindDefault || !summary.Dropped || summary.DroppedPresetId != DnsPresetIdRegionalPrefix+recommendation.countryCode {
							t.Errorf("%s, version %d: summary = %+v, want the default with the %s pick dropped", name, version, summary, recommendation.countryCode)
						}
					} else if summary.Kind != DnsPickKindRegional || summary.PresetId != DnsPresetIdRegionalPrefix+recommendation.countryCode {
						t.Errorf("%s, version %d: summary = %+v, want the %s pick", name, version, summary, recommendation.countryCode)
					}
				}
			}
		}
	}
}

// What the sdk shows the apps follows connect's recommendations of
// 2026-11-11: the regional server list, the recommendation and its pick, and
// the connection regions with their plain fallback servers name ir's Shecan
// and Electro, tr and tm have none and are no connection region, and no view
// names a server that cannot answer an exit.
func TestRegionalDnsViewsShowTodaysRecommendations(t *testing.T) {
	unable := []string{"10.202.10.10", "195.175.39.39", "195.175.39.40", "212.252.114.8", "217.174.238.141"}
	servers := GetRegionalDnsServers()
	for i := range servers.Len() {
		server := servers.Get(i)
		if server.CountryCode == "tr" || server.CountryCode == "tm" {
			t.Errorf("the regional servers name %s's %s %s", server.CountryCode, server.Name, server.Ipv4)
		}
		if slices.Contains(unable, server.Ipv4) {
			t.Errorf("the regional servers name %s %s %s, which cannot answer an exit", server.CountryCode, server.Name, server.Ipv4)
		}
	}
	for countryCode, want := range map[string]bool{"ir": true, "tr": false, "tm": false} {
		if got := HasRegionalDnsRecommendation(countryCode); got != want {
			t.Errorf("%s has a recommendation: %t, want %t", countryCode, got, want)
		}
	}
	for _, countryCode := range []string{"tr", "tm"} {
		if recommended := GetRecommendedDnsResolverSettings(countryCode); recommended != nil {
			t.Errorf("%s recommendation = %+v, want none", countryCode, recommended)
		}
		if slices.Contains(IngressCountryCodes().getAll(), countryCode) {
			t.Errorf("%s is a connection region: %v", countryCode, IngressCountryCodes().getAll())
		}
	}
	ir := GetRecommendedDnsResolverSettings("ir")
	if ir == nil || ir.PresetId != "regional-ir" || !ir.EnableRemoteDns || ir.EnableRemoteDoh {
		t.Fatalf("ir recommendation = %+v, want the ir pick with remote plain dns", ir)
	}
	connect.AssertEqual(t, testingStringsOf(ir.RemoteDnsIpv4), []string{"178.22.122.100", "78.157.42.100"})
	for countryCode, want := range map[string][]string{
		"ir": {"178.22.122.100", "78.157.42.100"},
		"tr": {},
		"tm": {},
	} {
		if got := IngressPlainDnsServers(countryCode).getAll(); !slices.Equal(got, want) {
			t.Errorf("%s connection region plain servers = %v, want %v", countryCode, got, want)
		}
	}
}
