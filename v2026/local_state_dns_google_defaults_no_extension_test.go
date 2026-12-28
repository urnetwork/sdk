//go:build !ios_extension

// The tests of local_state_dns_google_defaults_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of local_state_dns_google_defaults_test.go
// builds there.
package sdk

import (
	"slices"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The tm recommendation as an older sdk applied it: Turkmentelecom and Google
// in the remote plain v4 list, and Google's tm v6 address (none before
// 2026-09-11). Held exactly, in either order and either era, it loads as the
// tm pick ("regional-tm"). tm has no recommendation since 2026-11-11, so the
// pick applies URnetwork's default, with neither Google nor Turkmentelecom,
// and its summary says the selection dropped out. Until then the record
// loaded with the current tm list as Custom, which with no tm list left
// remote plain dns on with no server.
func TestGoogleEraTmRecommendationLoadsAsTheTmPick(t *testing.T) {
	if tm := connect.RegionalDnsResolverSettings("tm"); tm != nil {
		t.Fatalf("connect recommends %+v for tm, want none", tm)
	}
	defaults := testingDnsResolverSettingsLists(dnsResolverSettingsFromConnect(defaultDnsResolver()))
	cases := []struct {
		name  string
		ipv4  []string
		ipv6  []string
		empty bool
	}{
		{name: "dual stack", ipv4: []string{"217.174.238.141", "8.8.4.4"}, ipv6: []string{"2001:4860:4860::8844"}},
		{name: "v4 only era", ipv4: []string{"217.174.238.141", "8.8.4.4"}, empty: true},
		{name: "reordered", ipv4: []string{"8.8.4.4", "217.174.238.141"}, ipv6: []string{"2001:4860:4860::8844"}},
	}
	for _, c := range cases {
		localState := &LocalState{localStorageDir: t.TempDir()}
		recommended := &DnsResolverSettings{
			EnableRemoteDns:       true,
			DnsUpgradeMaskAddress: connect.DefaultDnsUpgradeMaskAddress,
			RemoteDnsIpv4:         testing_stringList(c.ipv4...),
		}
		if !c.empty {
			recommended.RemoteDnsIpv6 = testing_stringList(c.ipv6...)
		}
		testingWriteGoogleEraDnsResolverSettings(t, localState.localStorageDir, recommended)
		persisted := localState.GetDnsResolverSettings()
		if persisted == nil {
			t.Errorf("%s: old tm recommendation did not load", c.name)
			continue
		}
		testingErrorGoogleDns(t, "old tm recommendation "+c.name, persisted)
		if persisted.PresetId != "regional-tm" {
			t.Errorf("%s: selection = %q, want the tm pick", c.name, persisted.PresetId)
		}
		if !persisted.EnableRemoteDoh || persisted.EnableRemoteDns {
			t.Errorf("%s: toggles = %+v, want the default's", c.name, persisted)
		}
		for name, list := range testingDnsResolverSettingsLists(persisted) {
			if !slices.Equal(list, defaults[name]) {
				t.Errorf("%s: %s = %v, want the default %v", c.name, name, list, defaults[name])
			}
		}
		summary := DescribeDnsResolverSettings(persisted, "tm")
		if summary.Kind != DnsPickKindDefault || !summary.Dropped || summary.DroppedPresetId != "regional-tm" {
			t.Errorf("%s: summary = %+v, want the default with the tm pick dropped", c.name, summary)
		}
	}
}
