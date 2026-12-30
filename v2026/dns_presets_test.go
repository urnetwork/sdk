package sdk

// The preset mechanisms (connect ADBLOCK3RD A6, A7, B3, C1, C7, E2), on a
// catalog of synthetic `.example` providers and documentation addresses
// installed for each test, so no fixture names a real resolver. With no
// network: the tests read the resolver settings the device would apply.

import (
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The synthetic catalog: one provider of each shape the shipped catalog has.
func testingDnsPresetCatalog() *dnsPresetCatalog {
	lowerCase := strings.ToLower
	return newDnsPresetCatalog(
		[]*dnsPresetProvider{
			{
				providerId: "alpha", name: "Alpha DNS", shortName: "Alpha", operator: "Alpha Operator", jurisdiction: "Exampleland",
				helpUrl: "https://help.alpha.example/", privacyUrl: "https://alpha.example/privacy",
				termsUrl: "https://alpha.example/terms", domains: []string{"alpha.example"},
			},
			{
				providerId: "beta", name: "Beta Resolver", operator: "Beta Operator", jurisdiction: "Sampleland",
				helpUrl: "https://beta.example/help", privacyUrl: "https://beta.example/privacy",
				domains: []string{"beta.example"},
			},
			{
				providerId: "gamma", name: "Gamma", operator: "Gamma Operator", jurisdiction: "Testland",
				helpUrl: "https://gamma.example/help", privacyUrl: "https://gamma.example/privacy",
				domains: []string{"gamma.example"},
			},
		},
		[]*dnsPreset{
			{
				presetId: "alpha-ads", providerId: "alpha", nameKey: "dns_preset_name_ad_blocking", group: DnsPresetGroupAdblock, blocksAds: true,
				copyKey:     "dns_preset_copy_ads_phishing",
				dohUrlsIpv4: []string{"https://dns.alpha.example/dns-query"},
				dohUrlsIpv6: []string{"https://dns.alpha.example/dns-query"},
				dohPinIpv4s: []string{"192.0.2.1", "192.0.2.2"}, dohPinIpv6s: []string{"2001:db8::1", "2001:db8::2"},
				blockAnswer: dnsPresetBlockAnswerNull, canaryName: "ads.canary.example", failover: true, checked: "2026-11-09",
			},
			{
				presetId: "alpha-family", providerId: "alpha", nameKey: "dns_preset_name_family", group: DnsPresetGroupFamily, blocksAds: true,
				copyKey:     "dns_preset_copy_ads_adult_safe_search",
				dohUrlsIpv4: []string{"https://family.alpha.example/dns-query"},
				dohUrlsIpv6: []string{"https://family.alpha.example/dns-query"},
				dohPinIpv4s: []string{"192.0.2.3"}, dohPinIpv6s: []string{"2001:db8::3"},
				blockAnswer: dnsPresetBlockAnswerNull, canaryName: "adult.canary.example", checked: "2026-11-09",
			},
			{
				presetId: "beta-security", providerId: "beta", nameKey: "dns_preset_name_malware_blocking", group: DnsPresetGroupSecurity,
				copyKey:     "dns_preset_copy_malware_phishing",
				dohUrlsIpv4: []string{"https://192.0.2.10/dns-query", "https://198.51.100.10/dns-query"},
				dohUrlsIpv6: []string{"https://[2001:db8::10]/dns-query", "https://[2001:db8:1::10]/dns-query"},
				blockAnswer: dnsPresetBlockAnswerNxdomain, canaryName: "malware.canary.example", checked: "2026-11-09",
			},
			{
				presetId: "beta-plain", providerId: "beta", nameKey: "dns_preset_name_malware_blocking", group: DnsPresetGroupSecurity,
				copyKey:     "dns_preset_copy_malware",
				dohUrlsIpv4: []string{"https://192.0.2.20/dns-query"},
				dohUrlsIpv6: []string{"https://[2001:db8::20]/dns-query"},
				blockAnswer: dnsPresetBlockAnswerNull, checked: "2026-11-09",
			},
			{
				presetId: "beta-unfiltered", providerId: "beta", nameKey: "dns_preset_name_no_filtering", group: DnsPresetGroupUnfiltered,
				copyKey:     "dns_preset_copy_nothing",
				dohUrlsIpv4: []string{"https://192.0.2.30/dns-query", "https://198.51.100.30/dns-query"},
				dohUrlsIpv6: []string{"https://[2001:db8::30]/dns-query", "https://[2001:db8:1::30]/dns-query"},
				failover:    true, checked: "2026-11-09",
			},
			{
				presetId: "gamma-personal", providerId: "gamma", nameKey: "dns_preset_name_personal", group: DnsPresetGroupPersonal,
				copyKey:     "dns_preset_copy_personal",
				dohUrlsIpv4: []string{"https://id.gamma.example/{id}"},
				dohUrlsIpv6: []string{"https://id.gamma.example/{id}"},
				dohPinIpv4s: []string{"203.0.113.1"}, dohPinIpv6s: []string{"2001:db8:2::1"},
				personalId: &dnsPresetPersonalId{
					dohUrlTemplate:     "https://id.gamma.example/{id}",
					dohUrlNameSegment:  true,
					dotHostnamePattern: newDnsPresetPattern(`^(?:.+-)?([0-9a-f]{6})\.dot\.gamma\.example\.?$`),
					idPatterns:         []*dnsPresetPattern{newDnsPresetPattern(`^[0-9a-f]{6}$`)},
					normalizeCase:      lowerCase,
					example:            "abc123",
					unknownIdAnswer:    dnsPresetUnknownIdRefused,
					idHelpUrl:          "https://gamma.example/dashboard",
					formatKey:          "dns_personal_id_format_nextdns",
					whereKey:           "dns_personal_id_where_nextdns",
					quotaNoteKey:       "dns_personal_id_quota_nextdns",
				},
				checked: "2026-11-09",
			},
			{
				presetId: "alpha-personal", providerId: "alpha", nameKey: "dns_preset_name_personal", group: DnsPresetGroupPersonal,
				copyKey:     "dns_preset_copy_personal",
				dohUrlsIpv4: []string{"https://d.alpha.example/dns-query/{id}"},
				dohUrlsIpv6: []string{"https://d.alpha.example/dns-query/{id}"},
				dohPinIpv4s: []string{"203.0.113.2"}, dohPinIpv6s: []string{"2001:db8:2::2"},
				personalId: &dnsPresetPersonalId{
					dohUrlTemplate:     "https://d.alpha.example/dns-query/{id}",
					dotHostnamePattern: newDnsPresetPattern(`^([a-z0-9-]{1,63})\.d\.alpha\.example\.?$`),
					idPatterns:         []*dnsPresetPattern{newDnsPresetPattern(`^[0-9a-f]{8}$`)},
					normalizeCase:      lowerCase,
					example:            "1a2b3c4d",
					unknownIdAnswer:    dnsPresetUnknownIdUnfilteredOrServfail,
					idHelpUrl:          "https://alpha.example/dashboard",
					formatKey:          "dns_personal_id_format_adguard",
					whereKey:           "dns_personal_id_where_adguard",
				},
				checked: "2026-11-09",
			},
		},
		map[string]dnsPresetReserved{
			"retired-preset": {
				name:         dnsPresetName{key: "dns_preset_name_ad_blocking", provider: "Retired"},
				providerName: "Retired DNS",
			},
		},
	)
}

// Installs the synthetic catalog for the test, with ad-blocking presets
// shown, and restores the shipped one after.
func testingWithDnsPresetCatalog(t *testing.T) *dnsPresetCatalog {
	t.Helper()
	catalog := testingDnsPresetCatalog()
	dnsPresetCatalogOverride.Store(catalog)
	SetDnsPresetsHideAdBlocking(false)
	t.Cleanup(func() {
		dnsPresetCatalogOverride.Store(nil)
		SetDnsPresetsHideAdBlocking(false)
	})
	return catalog
}

// A regional pick expands to exactly the country's recommendation, with the
// user's mask (6.3), and a country without one applies "default".
func TestDnsPresetRegionalPickExpandsToTheRecommendation(t *testing.T) {
	settings := &DnsResolverSettings{PresetId: "regional-cn", DnsUpgradeMaskAddress: connect.DefaultDnsUpgradeMaskAddress}
	connect.AssertEqual(t, settings.toConnect(), connect.RegionalDnsResolverSettings("cn"))
	nowhere := &DnsResolverSettings{PresetId: "regional-zz"}
	connect.AssertEqual(t, nowhere.toConnect(), (&DnsResolverSettings{PresetId: DnsPresetIdDefault}).toConnect())
}

// A stored selection that cannot apply resolves as URnetwork's default, with
// no failover and no preset rules: a preset a release dropped, an id the
// catalog never knew, a preset hidden from a Play-only catalog, and a
// personal id that no longer validates (A7, O8).
func TestDnsPresetUnavailableSelectionsApplyDefault(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	defaults := (&DnsResolverSettings{PresetId: DnsPresetIdDefault}).toConnect()
	base := connect.DefaultUpgradeMuxSettings()
	// the notice names the preset as it showed, and its provider
	check := func(presetId string, personalId string, name dnsPresetName, providerName string) {
		t.Helper()
		settings := &DnsResolverSettings{PresetId: presetId, PresetPersonalId: personalId, EnableFallback: true}
		connect.AssertEqual(t, settings.toConnect(), defaults)
		selection := resolveDnsResolverSelection(presetId, personalId)
		if !selection.unavailable || selection.preset != nil {
			t.Errorf("%q applies as %+v", presetId, selection)
		}
		connect.AssertEqual(t, []any{selection.unavailableName, selection.unavailableProviderName}, []any{name, providerName})
		dns := upgradeMuxSettingsWithDnsResolverSettings(base, settings).Dns
		if dns.Failover != nil {
			t.Errorf("%q applies preset rules", presetId)
		}
		connect.AssertEqual(t, dns.Fallback, hostFallbackDnsResolverSettings(defaults))
	}
	check("retired-preset", "", dnsPresetName{key: "dns_preset_name_ad_blocking", provider: "Retired"}, "Retired DNS")
	check("never-in-the-catalog", "", dnsPresetName{}, "")
	check("gamma-personal", "not-an-id", dnsPresetName{key: "dns_preset_name_personal", provider: "Gamma"}, "Gamma")
	SetDnsPresetsHideAdBlocking(true)
	check("alpha-ads", "", dnsPresetName{key: "dns_preset_name_ad_blocking", provider: "Alpha"}, "Alpha DNS")
	check("alpha-family", "", dnsPresetName{key: "dns_preset_name_family", provider: "Alpha"}, "Alpha DNS")
	SetDnsPresetsHideAdBlocking(false)
	if selection := resolveDnsResolverSelection("alpha-ads", ""); selection.unavailable {
		t.Fatal("a shown preset stays unavailable")
	}
}

// A setter refuses a selection no device can apply (E2), with a refusal that
// names no id; a dropped or hidden preset is accepted and applies as default.
func TestDnsPresetValidateSelection(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	for _, c := range []struct {
		presetId   string
		personalId string
		refused    bool
	}{
		{presetId: ""},
		{presetId: DnsPresetIdDefault},
		{presetId: "regional-cn"},
		{presetId: "regional-zz"},
		{presetId: "alpha-ads"},
		{presetId: "alpha-ads", personalId: "abc123"},
		{presetId: "retired-preset"},
		{presetId: "gamma-personal", personalId: "abc123"},
		{presetId: "gamma-personal", personalId: "https://id.gamma.example/ABC123"},
		{presetId: "gamma-personal", refused: true},
		{presetId: "gamma-personal", personalId: "abc12/", refused: true},
		{presetId: "gamma-personal", personalId: "https://dns.alpha.example/abc123", refused: true},
		{presetId: "no-such-preset", refused: true},
		{presetId: "regional-CN", refused: true},
		{presetId: "Default", refused: true},
	} {
		err := validateDnsResolverSettingsSelection(&DnsResolverSettings{PresetId: c.presetId, PresetPersonalId: c.personalId})
		if (err != nil) != c.refused {
			t.Errorf("%q %q: refused %v, want %t", c.presetId, c.personalId, err, c.refused)
		}
		if err != nil && c.personalId != "" && strings.Contains(err.Error(), c.personalId) {
			t.Errorf("the refusal names the personal id: %v", err)
		}
	}
	SetDnsPresetsHideAdBlocking(true)
	if err := validateDnsResolverSettingsSelection(&DnsResolverSettings{PresetId: "alpha-ads"}); err != nil {
		t.Errorf("a hidden preset kept by a Fast DNS toggle is refused: %v", err)
	}
}

// The id a template takes is parsed back into exactly its url (D4).
func TestDnsPresetPersonalIdUrlRebuild(t *testing.T) {
	personal := testingDnsPresetCatalog().preset("gamma-personal").personalId
	if built, ok := personal.dohUrl("abc123"); !ok || built != "https://id.gamma.example/abc123" {
		t.Fatalf("built %q, %t", built, ok)
	}
	for _, id := range []string{"abc/123", "abc?123", "abc#123", "abc%20", "..", "abc 123"} {
		if built, ok := personal.dohUrl(id); ok {
			t.Errorf("%q built %q", id, built)
		}
	}
}
