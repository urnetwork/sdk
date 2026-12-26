package sdk

import (
	"net/netip"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The sdk half of EXTENDER.md K1 and K3: the extender addresses of a provider
// event reach the grid point with their colors, over a local device and over
// the device rpc, and the color itself is pinned so every app can test its own
// binding against the same values.

// The pinned colors. An app's own test asserts these exact strings against its
// binding, so a change here is a change every app has to see. FNV-1a 32 over
// the canonical address, hue the hash modulo 360, saturation 70 percent,
// lightness 55 percent. Documentation addresses only (CODESTYLE).
var testExtenderColorHexes = map[string]string{
	"192.0.2.1":    "3cdd67",
	"192.0.2.2":    "dd3cba",
	"198.51.100.7": "3cdd49",
	"203.0.113.42": "3c4fdd",
	"2001:db8::1":  "dd4f3c",
}

func TestGetExtenderColorHex(t *testing.T) {
	for ip, colorHex := range testExtenderColorHexes {
		if got := GetExtenderColorHex(ip); got != colorHex {
			t.Errorf("%s = %q, expected %q", ip, got, colorHex)
		}
	}
	// the color is of the CANONICAL address, so the same address written two
	// ways is one ring rather than two
	for _, c := range []struct {
		written   string
		canonical string
	}{
		{written: "2001:DB8::1", canonical: "2001:db8::1"},
		{written: "2001:db8:0:0:0:0:0:1", canonical: "2001:db8::1"},
		{written: "::ffff:192.0.2.1", canonical: "192.0.2.1"},
		{written: "  192.0.2.1  ", canonical: "192.0.2.1"},
	} {
		if got := GetExtenderColorHex(c.written); got != testExtenderColorHexes[c.canonical] {
			t.Errorf("%s = %q, expected the color of %s", c.written, got, c.canonical)
		}
	}
	// every color is six hex digits with no leading marker, whatever the input
	for _, ip := range []string{"192.0.2.1", "2001:db8::1", "not-an-address", ""} {
		colorHex := GetExtenderColorHex(ip)
		if len(colorHex) != 6 {
			t.Errorf("%q = %q, expected six hex digits", ip, colorHex)
		}
		for _, c := range colorHex {
			switch {
			case '0' <= c && c <= '9', 'a' <= c && c <= 'f':
			default:
				t.Errorf("%q = %q, expected lower case hex", ip, colorHex)
			}
		}
	}
}

// gob must be able to compile the whole mirror type, not only the fields a
// fixture happened to fill: a nil `ExtenderIps` and an empty one both have to
// encode, because most provider events carry no extender at all.
func TestProviderEventGobCarriesEmptyExtenderIps(t *testing.T) {
	clientId := connect.NewId()
	for _, extenderIps := range [][]netip.Addr{nil, {}} {
		event := &connect.ProviderEvent{
			ClientId:    clientId,
			State:       connect.ProviderStateAdded,
			ExtenderIps: extenderIps,
		}
		wired := gobRoundTrip(t, event)
		if 0 < len(wired.ExtenderIps) {
			t.Fatalf("extender ips = %v, expected none", wired.ExtenderIps)
		}
	}
}
