//go:build !ios_extension

package sdk

// The post-quantum label of the dns screens (dns_post_quantum.go, owner
// 2026-12-09 "Keep it + mark presets"): the presets none of whose resolvers
// settles on a post-quantum key exchange are labeled in the picker, a DoH
// server a user names is labeled when its resolver is known to settle on a
// plain one, and every resolver this release ships has a measured key
// exchange. Like dns_presets_catalog_test.go these read the shipped catalog
// and lists; no address or name of theirs is copied here.

import (
	"slices"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The providers whose resolvers settled on a plain key exchange on
// 2026-12-09 (P-384), and those whose settled on X25519MLKEM768.
var (
	testingNotPostQuantumProviderIds = []string{"controld", "dns4eu", "quad9"}
	testingPostQuantumProviderIds    = []string{"adguard", "cloudflare", "nextdns"}
)

// Every DoH url of a catalog preset, its personal id filled with the
// provider's example.
func testingDnsPresetDohUrls(preset *dnsPreset) []string {
	personalId := ""
	if preset.personalId != nil {
		personalId = preset.personalId.example
	}
	resolver := preset.resolver(personalId)
	return slices.Concat(resolver.RemoteDohUrlsIpv4, resolver.RemoteDohUrlsIpv6)
}

// Installs the shipped catalog for the test, so the picks are the ones the
// apps get whatever another test installed before.
func testingInstallBuiltInDnsPresetCatalog(t *testing.T) *dnsPresetCatalog {
	t.Helper()
	catalog := builtInDnsPresetCatalog()
	dnsPresetCatalogOverride.Store(catalog)
	t.Cleanup(func() {
		dnsPresetCatalogOverride.Store(nil)
	})
	return catalog
}

// A preset pick carries its preset's label: the presets of the providers
// whose resolvers settle on a plain key exchange are labeled, the others are
// not, and so are none of the picks that are not presets.
func TestDnsPicksLabelThePresetsThatAreNotPostQuantum(t *testing.T) {
	catalog := testingInstallBuiltInDnsPresetCatalog(t)
	providerIds := map[string]bool{}
	for _, provider := range catalog.providers {
		providerIds[provider.providerId] = true
		if !slices.Contains(testingNotPostQuantumProviderIds, provider.providerId) && !slices.Contains(testingPostQuantumProviderIds, provider.providerId) {
			t.Errorf("provider %s has no measured key exchange in this test", provider.providerId)
		}
	}
	labeled := 0
	for _, pick := range GetDnsPicks("").getAll() {
		if pick.Kind != DnsPickKindPreset {
			if pick.PostQuantumKey != "" {
				t.Errorf("the %s pick is labeled %q", pick.Kind, pick.PostQuantumKey)
			}
			continue
		}
		want := ""
		if slices.Contains(testingNotPostQuantumProviderIds, pick.Preset.ProviderId) {
			want = dnsKeyNotPostQuantum
			labeled += 1
		}
		if pick.PostQuantumKey != want || pick.Preset.PostQuantumKey != want {
			t.Errorf("preset %s of %s: labeled %q, its preset %q, want %q", pick.PresetId, pick.Preset.ProviderId, pick.PostQuantumKey, pick.Preset.PostQuantumKey, want)
		}
	}
	if labeled == 0 {
		t.Error("no preset is labeled")
	}
	if preset := GetDnsPreset(catalog.presets[0].presetId); preset == nil {
		t.Error("the first preset is not offered")
	}
}

// A DoH server a user names is labeled when its resolver is known to settle
// on a plain key exchange: the servers of the labeled providers' presets, by
// address and by name, are; those of the other providers are not; nor is a
// server this release does not know, nor a url that does not parse.
func TestDnsResolverPostQuantumKeyOfUserNamedResolvers(t *testing.T) {
	catalog := builtInDnsPresetCatalog()
	for _, preset := range catalog.presets {
		want := ""
		if slices.Contains(testingNotPostQuantumProviderIds, preset.providerId) {
			want = dnsKeyNotPostQuantum
		}
		for _, dohUrl := range testingDnsPresetDohUrls(preset) {
			if key := GetDnsResolverPostQuantumKey(dohUrl); key != want {
				t.Errorf("preset %s url %s: labeled %q, want %q", preset.presetId, connect.DohUrlForLog(dohUrl), key, want)
			}
		}
	}
	for _, dohUrl := range []string{
		"https://192.0.2.53/dns-query",
		"https://[2001:db8::53]/dns-query",
		"https://doh.example/dns-query",
		"",
		"not a url",
	} {
		if key := GetDnsResolverPostQuantumKey(dohUrl); key != "" {
			t.Errorf("%q: labeled %q, want none", dohUrl, key)
		}
	}
}

// Every DoH server this release ships has a measured key exchange: the
// defaults, every ingress country's bootstrap servers and every preset. The
// defaults have a resolver that settles on a post-quantum key exchange in
// each family, so with post quantum on their lookups are post-quantum.
func TestEveryShippedDohServerHasAMeasuredKeyExchange(t *testing.T) {
	defaults := connect.DefaultDnsResolverSettings()
	for family, dohUrls := range map[string][]string{"ipv4": defaults.RemoteDohUrlsIpv4, "ipv6": defaults.RemoteDohUrlsIpv6} {
		postQuantumCount := 0
		for _, dohUrl := range dohUrls {
			postQuantum, known := dnsResolverPostQuantum(dohUrl)
			if !known {
				t.Errorf("default %s server %s has no measured key exchange", family, connect.DohUrlForLog(dohUrl))
			}
			if postQuantum {
				postQuantumCount += 1
			}
		}
		if postQuantumCount == 0 {
			t.Errorf("no default %s server settles on a post-quantum key exchange", family)
		}
	}
	for _, countryCode := range IngressCountryCodes().getAll() {
		for _, dohUrl := range IngressDohUrls(countryCode).getAll() {
			if _, known := dnsResolverPostQuantum(dohUrl); !known {
				t.Errorf("country %q bootstrap server %s has no measured key exchange", countryCode, connect.DohUrlForLog(dohUrl))
			}
		}
	}
	for _, preset := range builtInDnsPresetCatalog().presets {
		for _, dohUrl := range testingDnsPresetDohUrls(preset) {
			if _, known := dnsResolverPostQuantum(dohUrl); !known {
				t.Errorf("preset %s server %s has no measured key exchange", preset.presetId, connect.DohUrlForLog(dohUrl))
			}
		}
	}
}
