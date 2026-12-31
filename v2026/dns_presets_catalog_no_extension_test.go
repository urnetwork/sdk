//go:build !ios_extension

// The tests of dns_presets_catalog_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of dns_presets_catalog_test.go
// builds there.
package sdk

import (
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Every preset has a short, descriptive name of its own (owner, 2026-11-09),
// unique in the catalog, on every line that names the preset: the picker
// row, the provider list, the summary row, the status line and, under the
// Play-only catalog, the dropped notice of a hidden preset. DNS4EU's two
// family presets keep the names of decision 20. The lines that name the
// adblock provider keep its name, "AdGuard DNS" and "DNS4EU" included.
func TestDnsPresetNamesShowOnEveryLine(t *testing.T) {
	t.Cleanup(func() { SetDnsPresetsHideAdBlocking(false) })
	names := map[string]string{
		"adguard":             "AdGuard Ad Blocking",
		"controld-ads":        "Control D Ad Blocking",
		"dns4eu-noads":        "DNS4EU Ad Blocking",
		"cloudflare-security": "Cloudflare Malware Blocking",
		"dns4eu-protective":   "DNS4EU Malware Blocking",
		"quad9":               "Quad9 Malware Blocking",
		"adguard-family":      "AdGuard Family",
		"cloudflare-family":   "Cloudflare Family",
		"controld-family":     "Control D Family",
		"dns4eu-child":        "DNS4EU Child",
		"dns4eu-child-noads":  "DNS4EU Child, no ads",
		"adguard-personal":    "AdGuard Personal",
		"controld-personal":   "Control D Personal",
		"nextdns-personal":    "NextDNS Personal",
		"adguard-unfiltered":  "AdGuard No Filtering",
		"cloudflare":          "Cloudflare No Filtering",
		"controld-unfiltered": "Control D No Filtering",
		"dns4eu-unfiltered":   "DNS4EU No Filtering",
	}
	providerNames := map[string]string{
		"adguard":    "AdGuard DNS",
		"cloudflare": "Cloudflare",
		"controld":   "Control D",
		"dns4eu":     "DNS4EU",
		"nextdns":    "NextDNS",
		"quad9":      "Quad9",
	}
	// no two presets read alike, in a group or across groups
	namePresetIds := map[string]string{}
	for presetId, name := range names {
		if other, ok := namePresetIds[name]; ok {
			t.Errorf("%s and %s are both named %q", other, presetId, name)
		}
		namePresetIds[name] = presetId
	}

	// the picker rows and the provider list
	pickNames := map[string]string{}
	for _, pick := range GetDnsPicks("de").getAll() {
		if preset := pick.Preset; preset != nil {
			pickNames[preset.PresetId] = testingDnsPresetNameInEnglish(t, preset.NameKey, preset.NameProvider)
			connect.AssertEqual(t, preset.ProviderName, providerNames[preset.ProviderId])
			if pick.LabelKey != "" {
				t.Errorf("the preset pick %s has a label key %q", preset.PresetId, pick.LabelKey)
			}
		}
	}
	connect.AssertEqual(t, pickNames, names)
	listNames := map[string]string{}
	for _, provider := range GetDnsPresetProviders().getAll() {
		connect.AssertEqual(t, provider.Name, providerNames[provider.ProviderId])
		for _, preset := range provider.Presets.getAll() {
			listNames[preset.PresetId] = testingDnsPresetNameInEnglish(t, preset.NameKey, preset.NameProvider)
		}
	}
	connect.AssertEqual(t, listNames, names)

	// the summary row ("DNS: <name>") and the status line of each one
	// selected; the presets that block ads are kept for the Play-only notice
	adBlockingSettings := map[string]*DnsResolverSettings{}
	for presetId, name := range names {
		preset := GetDnsPreset(presetId)
		personalId := ""
		if preset.PersonalIdRequired {
			personalId = preset.PersonalIdExample
		}
		settings := DnsResolverSettingsWithPreset(nil, presetId, personalId)
		if settings == nil {
			t.Fatalf("%s cannot be selected", presetId)
		}
		summary := DescribeDnsResolverSettings(settings, "de")
		connect.AssertEqual(t,
			[]any{summary.SummaryKey, testingDnsPresetNameInEnglish(t, summary.NameKey, summary.NameProvider), summary.ProviderName},
			[]any{"dns_status_provider", name, providerNames[preset.ProviderId]})
		status := DescribeDnsResolverStatus(settings, nil)
		connect.AssertEqual(t,
			[]any{status.StatusKey, testingDnsPresetNameInEnglish(t, status.NameKey, status.NameProvider), status.ProviderName},
			[]any{"dns_status_provider", name, providerNames[preset.ProviderId]})
		if preset.BlocksAds {
			adBlockingSettings[presetId] = settings
		}
	}

	// the Play-only catalog hides the presets that block ads: each one's
	// notice names it as it showed
	SetDnsPresetsHideAdBlocking(true)
	for presetId, settings := range adBlockingSettings {
		dropped := DescribeDnsResolverSettings(settings, "de")
		connect.AssertEqual(t,
			[]any{dropped.Dropped, dropped.DroppedPresetId, testingDnsPresetNameInEnglish(t, dropped.DroppedNameKey, dropped.DroppedNameProvider)},
			[]any{true, presetId, names[presetId]})
	}
	connect.AssertEqual(t, len(adBlockingSettings), 6)
}

// RethinkDNS left the catalog (decision 17): no provider, preset, host or
// pin names it. A user can still enter it under Custom.
func TestDnsPresetCatalogLeavesOutRethinkDns(t *testing.T) {
	catalog := builtInDnsPresetCatalog()
	for _, provider := range catalog.providers {
		if strings.Contains(strings.ToLower(provider.providerId+provider.name+strings.Join(provider.domains, " ")), "rethink") {
			t.Errorf("provider %s names RethinkDNS", provider.providerId)
		}
	}
	for _, preset := range catalog.presets {
		if strings.Contains(strings.ToLower(preset.presetId+strings.Join(preset.dohUrlsIpv4, " ")), "rethink") {
			t.Errorf("preset %s names RethinkDNS", preset.presetId)
		}
	}
	for host := range catalog.hostPins {
		if strings.Contains(host, "rethink") {
			t.Errorf("host %s names RethinkDNS", host)
		}
	}
	if ValidateDnsPresetPersonalId("rethinkdns-unfiltered", "") != DnsPresetErrorUnknown {
		t.Error("a RethinkDNS preset id is selectable")
	}
}

// The picks in the screen's order (O9, F1): Default, Block ads and trackers,
// Block malware, Family, Use my account, No filtering, Custom, then Regional,
// providers alphabetical within each group; Regional only for a country with
// a recommendation.
func TestDnsPresetCatalogDisplayOrder(t *testing.T) {
	picks := func(exitCountryCode string) []string {
		ids := []string{}
		for _, pick := range GetDnsPicks(exitCountryCode).getAll() {
			ids = append(ids, pick.Kind+":"+pick.PresetId)
		}
		return ids
	}
	presetOrder := []string{
		"preset:adguard", "preset:controld-ads", "preset:dns4eu-noads",
		"preset:cloudflare-security", "preset:dns4eu-protective", "preset:quad9",
		"preset:adguard-family", "preset:cloudflare-family", "preset:controld-family", "preset:dns4eu-child", "preset:dns4eu-child-noads",
		"preset:adguard-personal", "preset:controld-personal", "preset:nextdns-personal",
		"preset:adguard-unfiltered", "preset:cloudflare", "preset:controld-unfiltered", "preset:dns4eu-unfiltered",
	}
	want := slices.Concat([]string{"default:default"}, presetOrder, []string{"custom:"})
	connect.AssertEqual(t, picks(""), want)
	connect.AssertEqual(t, picks("de"), want)
	connect.AssertEqual(t, picks("CN"), slices.Concat(want, []string{"regional:regional-cn"}))
}

// A Play-only catalog (O15, H4) hides exactly the presets that block ads:
// the four AdGuard and Control D presets and DNS4EU's two ad-blocking
// variants. Malware, family, no-filtering and personal presets stay.
func TestDnsPresetCatalogPlayOnlyHidesAdBlocking(t *testing.T) {
	t.Cleanup(func() { SetDnsPresetsHideAdBlocking(false) })
	all := map[string]bool{}
	for _, pick := range GetDnsPicks("").getAll() {
		if pick.Kind == DnsPickKindPreset {
			all[pick.PresetId] = true
		}
	}
	SetDnsPresetsHideAdBlocking(true)
	visible := map[string]bool{}
	for _, pick := range GetDnsPicks("").getAll() {
		if pick.Kind == DnsPickKindPreset {
			visible[pick.PresetId] = true
			if pick.Preset.BlocksAds {
				t.Errorf("the Play-only catalog shows %s", pick.PresetId)
			}
		}
	}
	for _, provider := range GetDnsPresetProviders().getAll() {
		for _, preset := range provider.Presets.getAll() {
			if preset.BlocksAds {
				t.Errorf("the Play-only providers list %s", preset.PresetId)
			}
		}
	}
	hidden := []string{}
	for id := range all {
		if !visible[id] {
			hidden = append(hidden, id)
		}
	}
	slices.Sort(hidden)
	connect.AssertEqual(t, hidden, []string{
		"adguard", "adguard-family", "controld-ads", "controld-family", "dns4eu-child-noads", "dns4eu-noads",
	})
	if GetDnsPreset("adguard") != nil || DnsResolverSettingsWithPreset(nil, "adguard", "") != nil {
		t.Error("a hidden preset can still be picked")
	}
	if GetDnsPreset("quad9") == nil || DnsResolverSettingsWithPreset(nil, "nextdns-personal", "abc123") == nil {
		t.Error("the Play-only catalog dropped a preset that blocks no ads")
	}
}

func testingErrorPersonalIdCases(t *testing.T, presetId string, cases []testingPersonalIdCase) {
	t.Helper()
	for _, c := range cases {
		if normalized := NormalizeDnsPresetPersonalId(presetId, c.input); normalized != c.normalized {
			t.Errorf("%s: %q normalized to %q, want %q", presetId, c.input, normalized, c.normalized)
		}
		if errorId := ValidateDnsPresetPersonalId(presetId, c.input); errorId != c.errorId {
			t.Errorf("%s: %q validated as %q, want %q", presetId, c.input, errorId, c.errorId)
		}
	}
}

func TestDnsPresetPersonalIdNextDns(t *testing.T) {
	testingErrorPersonalIdCases(t, "nextdns-personal", []testingPersonalIdCase{
		{input: "abc123", normalized: "abc123"},
		{input: "  ABC123\n", normalized: "abc123"},
		{input: "https://dns.nextdns.io/abc123", normalized: "abc123"},
		// a device name in the dashboard url is dropped (D6)
		{input: "https://dns.nextdns.io/abc123/Living-Room", normalized: "abc123"},
		{input: "https://DNS.NextDNS.io/ABC123/", normalized: "abc123"},
		{input: "abc123.dns.nextdns.io", normalized: "abc123"},
		{input: "Living-Room-abc123.dns.nextdns.io.", normalized: "abc123"},
		{input: "tls://abc123.dns.nextdns.io", normalized: "abc123"},
		{input: "", normalized: "", errorId: DnsPresetErrorPersonalIdRequired},
		{input: "abc12", normalized: "abc12", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abc1234", normalized: "abc1234", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "zzzzzz", normalized: "zzzzzz", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abc/23", normalized: "abc/23", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "../c123", normalized: "../c123", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abc%2F", normalized: "abc%2f", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abc?23", normalized: "abc?23", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abc#23", normalized: "abc#23", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abc12é", normalized: "abc12é", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abc 23", normalized: "abc 23", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: strings.Repeat("a", 70), normalized: strings.Repeat("a", 70), errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "https://dns.nextdns.io/abc123/name/extra", normalized: "https://dns.nextdns.io/abc123/name/extra", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "https://user@dns.nextdns.io/abc123", normalized: "https://user@dns.nextdns.io/abc123", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "http://dns.nextdns.io/abc123", normalized: "http://dns.nextdns.io/abc123", errorId: DnsPresetErrorPersonalIdInvalid},
		// another catalog provider's url or hostname
		{input: "https://dns.controld.com/abcd1234", normalized: "https://dns.controld.com/abcd1234", errorId: DnsPresetErrorPersonalIdOtherProvider},
		{input: "1a2b3c4d.d.adguard-dns.com", normalized: "1a2b3c4d.d.adguard-dns.com", errorId: DnsPresetErrorPersonalIdOtherProvider},
	})
}

func TestDnsPresetPersonalIdControlD(t *testing.T) {
	testingErrorPersonalIdCases(t, "controld-personal", []testingPersonalIdCase{
		{input: "abcd1234", normalized: "abcd1234"},
		{input: " ABCD1234 ", normalized: "abcd1234"},
		{input: "https://dns.controld.com/abcd1234", normalized: "abcd1234"},
		{input: "https://dns.controld.com/abcd1234/kitchen-tablet", normalized: "abcd1234"},
		{input: "abcd1234.dns.controld.com", normalized: "abcd1234"},
		{input: "abcd1234-kitchen-tablet.dns.controld.com", normalized: "abcd1234"},
		{input: "abc", normalized: "abc", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: strings.Repeat("a", 33), normalized: strings.Repeat("a", 33), errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abcd-1234", normalized: "abcd-1234", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "", normalized: "", errorId: DnsPresetErrorPersonalIdRequired},
		{input: "https://freedns.controld.com/p2", normalized: "https://freedns.controld.com/p2", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "https://dns.nextdns.io/abc123", normalized: "https://dns.nextdns.io/abc123", errorId: DnsPresetErrorPersonalIdOtherProvider},
	})
}

func TestDnsPresetPersonalIdAdGuard(t *testing.T) {
	testingErrorPersonalIdCases(t, "adguard-personal", []testingPersonalIdCase{
		{input: "1a2b3c4d", normalized: "1a2b3c4d"},
		{input: "1A2B3C4D", normalized: "1a2b3c4d"},
		{input: "https://d.adguard-dns.com/dns-query/1a2b3c4d", normalized: "1a2b3c4d"},
		{input: "1a2b3c4d.d.adguard-dns.com", normalized: "1a2b3c4d"},
		{input: "quic://1a2b3c4d.d.adguard-dns.com", normalized: "1a2b3c4d"},
		// an automatic-device id keeps its name part as typed
		{input: "IOS-1A2B3C4D-My-Phone", normalized: "ios-1a2b3c4d-My-Phone"},
		{input: "ios-1a2b3c4d-My---Phone", normalized: "ios-1a2b3c4d-My---Phone", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "abc-1a2b3c4d-phone", normalized: "abc-1a2b3c4d-phone", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "ios-1a2b3c4d-" + strings.Repeat("a", 51), normalized: "ios-1a2b3c4d-" + strings.Repeat("a", 51), errorId: DnsPresetErrorPersonalIdInvalid},
		// the server would take seven hex digits; a typo answers unfiltered
		{input: "1a2b3c4", normalized: "1a2b3c4", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "1a2b3c4g", normalized: "1a2b3c4g", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "https://dns.adguard-dns.com/dns-query", normalized: "https://dns.adguard-dns.com/dns-query", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "https://d.adguard-dns.com/dns-query/1a2b3c4d/extra", normalized: "https://d.adguard-dns.com/dns-query/1a2b3c4d/extra", errorId: DnsPresetErrorPersonalIdInvalid},
		{input: "", normalized: "", errorId: DnsPresetErrorPersonalIdRequired},
		{input: "abcd1234.dns.controld.com", normalized: "abcd1234.dns.controld.com", errorId: DnsPresetErrorPersonalIdOtherProvider},
	})
}

// A selection that takes no id refuses one; an unknown selection is unknown.
func TestDnsPresetPersonalIdNotAccepted(t *testing.T) {
	for _, presetId := range []string{"adguard", "quad9", DnsPresetIdDefault, "regional-cn"} {
		connect.AssertEqual(t, ValidateDnsPresetPersonalId(presetId, ""), "")
		connect.AssertEqual(t, ValidateDnsPresetPersonalId(presetId, "abc123"), DnsPresetErrorPersonalIdNotAccepted)
		if presetId != DnsPresetIdDefault && presetId != "regional-cn" {
			connect.AssertEqual(t, NormalizeDnsPresetPersonalId(presetId, " abc123 "), "abc123")
		}
	}
	connect.AssertEqual(t, ValidateDnsPresetPersonalId("no-such-preset", ""), DnsPresetErrorUnknown)
	connect.AssertEqual(t, ValidateDnsPresetPersonalId("", ""), DnsPresetErrorUnknown)
}
