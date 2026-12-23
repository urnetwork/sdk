//go:build !sidecar_page

package sdk

// tunnel_local_routes.go — the destinations the tunnel never captures: one
// list, in the sdk, that every app platform builds its routes from, so the
// local network (the router, printers, casting, a NAS) stays reachable while
// the tunnel is up. It holds in every mode that captures traffic: connected,
// per-app split tunnel and the kill switch. It is not a setting.
//
// The platforms read it in one of two shapes:
//   - the excluded routes, for a route builder that takes a default route
//     minus exclusions (Android 13+ `excludeRoute`, Apple's `excludedRoutes`);
//   - the capture routes, the exact complement as plain routes, for a route
//     table with no exclusions (Android before 13, Windows, Linux).
//
// DNS is unaffected: the tunnel's resolver stand-ins (connect's
// DefaultDnsUpgradeMaskAddress and DefaultTunnelDnsAddressIpv6) are public
// addresses inside the capture routes, so DNS still goes to the tunnel's
// resolver.
//
// The shared address space 100.64.0.0/10 (RFC 6598) is in the list (owner
// decision, 2026-12-05, on a finding of the Cure53 audit): it is the space of a
// carrier's nat and of the other overlay vpns on a device, never a public
// destination, so the tunnel leaves it to the device's own routes.

import (
	"net/netip"
)

// The IPv4 destinations the tunnel never captures, in this order on every
// platform.
var tunnelExcludedRoutesIpv4 = []netip.Prefix{
	// the private networks (RFC 1918): home and office lans
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	// the shared address space (RFC 6598): a carrier's nat and the other
	// overlay vpns on the device
	netip.MustParsePrefix("100.64.0.0/10"),
	// link-local (RFC 3927): self-assigned addresses and direct links
	netip.MustParsePrefix("169.254.0.0/16"),
	// multicast (RFC 5771): mdns, ssdp and the other local discovery
	netip.MustParsePrefix("224.0.0.0/4"),
	// the limited broadcast address
	netip.MustParsePrefix("255.255.255.255/32"),
}

// The IPv6 destinations the tunnel never captures, in this order on every
// platform. Loopback is not in the list: it never routes to a tunnel, and some
// platforms refuse a route to it.
var tunnelExcludedRoutesIpv6 = []netip.Prefix{
	// link-local: neighbor discovery and the router's own addresses
	netip.MustParsePrefix("fe80::/10"),
	// unique local (RFC 4193): a lan's own IPv6 space. The tunnel's own /64
	// is inside it and carries nothing but the tunnel host, so excluding it
	// costs nothing.
	netip.MustParsePrefix("fc00::/7"),
	// multicast: mdns, router advertisements and every other scope
	netip.MustParsePrefix("ff00::/8"),
}

// The complements of the excluded routes, computed once.
var tunnelCaptureRoutesIpv4 = tunnelCaptureRoutes(netip.MustParsePrefix("0.0.0.0/0"), tunnelExcludedRoutesIpv4)
var tunnelCaptureRoutesIpv6 = tunnelCaptureRoutes(netip.MustParsePrefix("::/0"), tunnelExcludedRoutesIpv6)

// Everything in `all` except the excluded prefixes, as the fewest aligned
// prefixes, in address order. A prefix that overlaps no exclusion is kept
// whole, one an exclusion covers is dropped, and one that strictly contains
// an exclusion is split into its two halves. The result and the exclusions
// cover `all` exactly once, and no two returned prefixes could merge into one.
func tunnelCaptureRoutes(all netip.Prefix, excludedPrefixes []netip.Prefix) []netip.Prefix {
	capturePrefixes := []netip.Prefix{}
	var split func(prefix netip.Prefix)
	split = func(prefix netip.Prefix) {
		containsExclusion := false
		for _, excludedPrefix := range excludedPrefixes {
			if excludedPrefix.Bits() <= prefix.Bits() && excludedPrefix.Contains(prefix.Addr()) {
				// covered by the exclusion
				return
			}
			if prefix.Bits() < excludedPrefix.Bits() && prefix.Contains(excludedPrefix.Addr()) {
				containsExclusion = true
			}
		}
		if !containsExclusion {
			capturePrefixes = append(capturePrefixes, prefix)
			return
		}
		// the high half sets the first bit past the prefix
		highBytes := prefix.Addr().AsSlice()
		highBytes[prefix.Bits()/8] |= 0x80 >> (prefix.Bits() % 8)
		highAddr, _ := netip.AddrFromSlice(highBytes)
		split(netip.PrefixFrom(prefix.Addr(), prefix.Bits()+1))
		split(netip.PrefixFrom(highAddr, prefix.Bits()+1))
	}
	split(all.Masked())
	return capturePrefixes
}

// A new list of the prefixes as "address/length" strings, so a caller's
// change to it never reaches the next caller.
func tunnelRouteList(prefixes []netip.Prefix) *StringList {
	routes := NewStringList()
	for _, prefix := range prefixes {
		routes.Add(prefix.String())
	}
	return routes
}

// GetTunnelExcludedRoutesIpv4 returns the IPv4 destinations the tunnel never
// captures, as "address/length" prefixes, for a platform that installs a
// default route with exclusions.
func GetTunnelExcludedRoutesIpv4() *StringList {
	return tunnelRouteList(tunnelExcludedRoutesIpv4)
}

// GetTunnelExcludedRoutesIpv6 is GetTunnelExcludedRoutesIpv4 for IPv6.
func GetTunnelExcludedRoutesIpv6() *StringList {
	return tunnelRouteList(tunnelExcludedRoutesIpv6)
}

// GetTunnelCaptureRoutesIpv4 returns the routes that capture every IPv4
// destination except the excluded routes, as "address/length" prefixes in
// address order, for a platform that installs plain routes only.
func GetTunnelCaptureRoutesIpv4() *StringList {
	return tunnelRouteList(tunnelCaptureRoutesIpv4)
}

// GetTunnelCaptureRoutesIpv6 is GetTunnelCaptureRoutesIpv4 for IPv6.
func GetTunnelCaptureRoutesIpv6() *StringList {
	return tunnelRouteList(tunnelCaptureRoutesIpv6)
}
