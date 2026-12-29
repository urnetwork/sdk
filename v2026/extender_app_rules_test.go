package sdk

import (
	"net/netip"
	"testing"
)

// The small app-facing rules of the extender work that the end-to-end tests
// exercise but never pin on their own (EXTENDER.md J4, K1, K3, K6).

// The two lists a grid point carries pair by index, so an app draws ring n in
// color n. An address that does not parse is dropped from BOTH, because a
// dropped color with a kept address is a ring drawn in the wrong extender's
// color (K1, K3).
func TestExtenderIpsAndColorHexesPairByIndex(t *testing.T) {
	cases := []struct {
		name               string
		extenderIps        []netip.Addr
		expectIps          string
		expectColorIndexes []string
	}{
		{name: "no extender", extenderIps: nil, expectIps: "", expectColorIndexes: nil},
		{
			name:               "one",
			extenderIps:        []netip.Addr{netip.MustParseAddr("192.0.2.1")},
			expectIps:          "192.0.2.1",
			expectColorIndexes: []string{"192.0.2.1"},
		},
		{
			// both families, which is what a transport migration looks like
			name: "two, in order",
			extenderIps: []netip.Addr{
				netip.MustParseAddr("192.0.2.1"),
				netip.MustParseAddr("2001:db8::1"),
			},
			expectIps:          "192.0.2.1,2001:db8::1",
			expectColorIndexes: []string{"192.0.2.1", "2001:db8::1"},
		},
		{
			// the canonical form is what the color is of, so an app never sees
			// two rings for one address
			name:               "v4 mapped",
			extenderIps:        []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.1")},
			expectIps:          "192.0.2.1",
			expectColorIndexes: []string{"192.0.2.1"},
		},
		{
			name: "an invalid address is dropped from both",
			extenderIps: []netip.Addr{
				{},
				netip.MustParseAddr("198.51.100.7"),
				{},
			},
			expectIps:          "198.51.100.7",
			expectColorIndexes: []string{"198.51.100.7"},
		},
		{
			name:               "every address invalid",
			extenderIps:        []netip.Addr{{}},
			expectIps:          "",
			expectColorIndexes: nil,
		},
	}
	for _, c := range cases {
		extenderIps, extenderColorHexes := extenderIpsAndColorHexes(c.extenderIps)
		if extenderIps != c.expectIps {
			t.Errorf("%s: ips = %q, expected %q", c.name, extenderIps, c.expectIps)
		}
		expectColorHexes := ""
		for i, ip := range c.expectColorIndexes {
			if 0 < i {
				expectColorHexes += ","
			}
			expectColorHexes += GetExtenderColorHex(ip)
		}
		if extenderColorHexes != expectColorHexes {
			t.Errorf(
				"%s: colors = %q, expected %q",
				c.name,
				extenderColorHexes,
				expectColorHexes,
			)
		}
	}
}

// A provider whose mode serves public peers dials the platform directly on
// every transport, so the platform observes the provider's own address (J4).
// Provide modes are an unordered set: only the public mode serves public
// peers, and the stream mode, which provides nothing publicly, keeps the
// shared strategy and declares no provide intent.
func TestProvideModeIncludesPublic(t *testing.T) {
	cases := []struct {
		provideMode ProvideMode
		expect      bool
	}{
		{provideMode: ProvideModeNone, expect: false},
		{provideMode: ProvideModeNetwork, expect: false},
		{provideMode: ProvideModeFriendsAndFamily, expect: false},
		{provideMode: ProvideModePublic, expect: true},
		{provideMode: ProvideModeStream, expect: false},
	}
	for _, c := range cases {
		if public := provideModeIncludesPublic(c.provideMode); public != c.expect {
			t.Errorf("mode %d: public = %v, expected %v", c.provideMode, public, c.expect)
		}
	}
}
