package sdk

import (
	"math/big"
	"net/netip"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar/tunhelper"
)

// The local destinations the owner asked to keep off the tunnel
// (2026-12-05), on every platform: the private networks, the shared address
// space, link-local, multicast and the limited broadcast address for IPv4, and
// link-local, unique local and multicast for IPv6. Before this list the apps
// excluded only the three private networks on IPv4, so link-local, multicast
// and broadcast went into the tunnel and local discovery and self-assigned
// links stopped working while connected.
func TestTunnelExcludedRoutesAreTheLocalDestinations(t *testing.T) {
	ipv4Routes := GetTunnelExcludedRoutesIpv4().getAll()
	wantIpv4Routes := []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"100.64.0.0/10",
		"169.254.0.0/16",
		"224.0.0.0/4",
		"255.255.255.255/32",
	}
	if !slices.Equal(ipv4Routes, wantIpv4Routes) {
		t.Fatalf("ipv4 excluded routes = %v, want %v", ipv4Routes, wantIpv4Routes)
	}
	ipv6Routes := GetTunnelExcludedRoutesIpv6().getAll()
	wantIpv6Routes := []string{
		"fe80::/10",
		"fc00::/7",
		"ff00::/8",
	}
	if !slices.Equal(ipv6Routes, wantIpv6Routes) {
		t.Fatalf("ipv6 excluded routes = %v, want %v", ipv6Routes, wantIpv6Routes)
	}
}

// The capture routes are exactly the complement of the excluded routes: each
// is an aligned prefix of the family, they are in address order, none
// overlaps another or an exclusion, together with the exclusions they cover
// the whole address space once, and no two of them could merge into one.
func TestTunnelCaptureRoutesTileTheSpaceWithTheExclusions(t *testing.T) {
	type family struct {
		bits             int
		captureRoutes    []string
		excludedPrefixes []netip.Prefix
	}
	families := []family{
		{bits: 32, captureRoutes: GetTunnelCaptureRoutesIpv4().getAll(), excludedPrefixes: tunnelExcludedRoutesIpv4},
		{bits: 128, captureRoutes: GetTunnelCaptureRoutesIpv6().getAll(), excludedPrefixes: tunnelExcludedRoutesIpv6},
	}
	for _, f := range families {
		capturePrefixes := []netip.Prefix{}
		for _, route := range f.captureRoutes {
			prefix, err := netip.ParsePrefix(route)
			if err != nil {
				t.Fatalf("capture route %q does not parse: %v", route, err)
			}
			if prefix.Addr().BitLen() != f.bits || prefix != prefix.Masked() || prefix.String() != route {
				t.Fatalf("capture route %q is not a canonical aligned /%d-bit prefix", route, f.bits)
			}
			capturePrefixes = append(capturePrefixes, prefix)
		}
		if len(capturePrefixes) == 0 {
			t.Fatalf("no capture routes for the %d-bit family", f.bits)
		}
		size := func(prefix netip.Prefix) *big.Int {
			return new(big.Int).Lsh(big.NewInt(1), uint(f.bits-prefix.Bits()))
		}
		overlaps := func(a netip.Prefix, b netip.Prefix) bool {
			return a.Contains(b.Addr()) || b.Contains(a.Addr())
		}
		covered := new(big.Int)
		for i, prefix := range capturePrefixes {
			covered.Add(covered, size(prefix))
			if 0 < i && capturePrefixes[i-1].Addr().Compare(prefix.Addr()) >= 0 {
				t.Errorf("capture routes out of address order at %v, %v", capturePrefixes[i-1], prefix)
			}
			for _, other := range capturePrefixes[i+1:] {
				if overlaps(prefix, other) {
					t.Errorf("capture routes %v and %v overlap", prefix, other)
				}
				if prefix.Bits() == other.Bits() && 0 < prefix.Bits() {
					parent, _ := prefix.Addr().Prefix(prefix.Bits() - 1)
					if parent.Contains(other.Addr()) {
						t.Errorf("capture routes %v and %v could merge into %v", prefix, other, parent)
					}
				}
			}
			for _, excludedPrefix := range f.excludedPrefixes {
				if overlaps(prefix, excludedPrefix) {
					t.Errorf("capture route %v overlaps the excluded %v", prefix, excludedPrefix)
				}
			}
		}
		for _, excludedPrefix := range f.excludedPrefixes {
			covered.Add(covered, size(excludedPrefix))
		}
		if all := new(big.Int).Lsh(big.NewInt(1), uint(f.bits)); covered.Cmp(all) != 0 {
			t.Errorf("the %d-bit capture and excluded routes cover %v addresses, want %v", f.bits, covered, all)
		}
	}
}

// Local destinations are in no capture route, and every other destination is
// in exactly one: public destinations (documentation addresses here), the
// neighbors of each excluded range, and the tunnel's own DNS stand-ins, so DNS
// keeps going to the tunnel resolver. The local probes are the ranges' own
// addresses: the router's, the cloud metadata address, the mdns, llmnr and
// ssdp groups, the broadcast address and the shared address space.
func TestTunnelCaptureRoutesKeepLocalDestinationsOffTheTunnel(t *testing.T) {
	localAddrs := []string{
		"10.0.0.1", "10.255.255.255", "172.16.0.1", "172.31.255.254", "192.168.1.1",
		"100.64.0.1", "100.127.255.254",
		"169.254.0.1", "169.254.169.254", "169.254.255.255",
		"224.0.0.1", "224.0.0.251", "224.0.0.252", "239.255.255.250", "239.255.255.255",
		"255.255.255.255",
		"fe80::1", "febf:ffff::1", "fc00::1", "fd00:7572:6e65::1", "fdff:ffff::1",
		"ff02::1", "ff02::fb", "ff02::1:3", "ff05::c", "ff0e::1",
	}
	capturedAddrs := []string{
		"192.0.2.1", "198.51.100.1", "203.0.113.1",
		"9.255.255.255", "11.0.0.0", "100.63.255.255", "100.128.0.0",
		"169.253.255.255", "169.255.0.0", "172.15.255.255", "172.32.0.0",
		"192.167.255.255", "192.169.0.0", "223.255.255.255", "240.0.0.1", "255.255.255.254",
		connect.DefaultDnsUpgradeMaskAddress,
		"2001:db8::1", "2001:db8:ffff::1", "64:ff9b::1",
		"fe00::1", "fec0::1", "fbff:ffff::1",
		DefaultTunnelDnsAddressIpv6,
	}
	captureRoutes := append(GetTunnelCaptureRoutesIpv4().getAll(), GetTunnelCaptureRoutesIpv6().getAll()...)
	containingRouteCount := func(addr netip.Addr) int {
		count := 0
		for _, route := range captureRoutes {
			if netip.MustParsePrefix(route).Contains(addr) {
				count += 1
			}
		}
		return count
	}
	for _, localAddr := range localAddrs {
		if count := containingRouteCount(netip.MustParseAddr(localAddr)); count != 0 {
			t.Errorf("local %s is in %d capture routes, want 0", localAddr, count)
		}
	}
	for _, capturedAddr := range capturedAddrs {
		if count := containingRouteCount(netip.MustParseAddr(capturedAddr)); count != 1 {
			t.Errorf("%s is in %d capture routes, want 1", capturedAddr, count)
		}
	}
	// the resolvers a device hands its platform by default
	for _, ipv6 := range []bool{false, true} {
		for _, dnsAddress := range tunnelDnsAddresses(nil, DefaultTunnelDnsSetting(), ipv6) {
			if count := containingRouteCount(netip.MustParseAddr(dnsAddress)); count != 1 {
				t.Errorf("tunnel dns %s is in %d capture routes, want 1", dnsAddress, count)
			}
		}
	}
}

// The shared address space 100.64.0.0/10 (RFC 6598) stays off the tunnel on
// every platform: the Cure53 audit found the tunnel capturing it, and the
// owner decided on 2026-12-05 that it must bypass. It is a carrier's nat or
// another overlay vpn on the device, so capturing it cut the device off from
// those. Before, the list left it out and every capture set claimed it.
func TestTunnelSharedAddressSpaceStaysOffTheTunnel(t *testing.T) {
	sharedAddressSpace := netip.MustParsePrefix("100.64.0.0/10")
	if !slices.Contains(GetTunnelExcludedRoutesIpv4().getAll(), sharedAddressSpace.String()) {
		t.Errorf("the excluded routes %v do not hold %v", GetTunnelExcludedRoutesIpv4().getAll(), sharedAddressSpace)
	}
	for _, route := range GetTunnelCaptureRoutesIpv4().getAll() {
		if prefix := netip.MustParsePrefix(route); prefix.Overlaps(sharedAddressSpace) {
			t.Errorf("capture route %v overlaps the shared address space %v", prefix, sharedAddressSpace)
		}
	}
	// its neighbors are public, and stay captured
	for _, neighbor := range []string{"100.63.255.255", "100.128.0.0"} {
		addr := netip.MustParseAddr(neighbor)
		captured := slices.ContainsFunc(GetTunnelCaptureRoutesIpv4().getAll(), func(route string) bool {
			return netip.MustParsePrefix(route).Contains(addr)
		})
		if !captured {
			t.Errorf("%s, beside the shared address space, is not captured", neighbor)
		}
	}
}

// The capture sets the platforms install, pinned: a change to the excluded
// routes changes every platform's route table, and the Windows and Linux apps
// keep a compile-time copy of these.
func TestTunnelCaptureRoutesArePinned(t *testing.T) {
	wantIpv4Routes := []string{
		"0.0.0.0/5", "8.0.0.0/7", "11.0.0.0/8", "12.0.0.0/6", "16.0.0.0/4", "32.0.0.0/3",
		"64.0.0.0/3", "96.0.0.0/6", "100.0.0.0/10", "100.128.0.0/9", "101.0.0.0/8",
		"102.0.0.0/7", "104.0.0.0/5", "112.0.0.0/4", "128.0.0.0/3", "160.0.0.0/5",
		"168.0.0.0/8", "169.0.0.0/9", "169.128.0.0/10", "169.192.0.0/11", "169.224.0.0/12",
		"169.240.0.0/13", "169.248.0.0/14", "169.252.0.0/15", "169.255.0.0/16", "170.0.0.0/7",
		"172.0.0.0/12", "172.32.0.0/11", "172.64.0.0/10", "172.128.0.0/9", "173.0.0.0/8",
		"174.0.0.0/7", "176.0.0.0/4", "192.0.0.0/9", "192.128.0.0/11", "192.160.0.0/13",
		"192.169.0.0/16", "192.170.0.0/15", "192.172.0.0/14", "192.176.0.0/12", "192.192.0.0/10",
		"193.0.0.0/8", "194.0.0.0/7", "196.0.0.0/6", "200.0.0.0/5", "208.0.0.0/4",
		"240.0.0.0/5", "248.0.0.0/6", "252.0.0.0/7", "254.0.0.0/8", "255.0.0.0/9",
		"255.128.0.0/10", "255.192.0.0/11", "255.224.0.0/12", "255.240.0.0/13", "255.248.0.0/14",
		"255.252.0.0/15", "255.254.0.0/16", "255.255.0.0/17", "255.255.128.0/18",
		"255.255.192.0/19", "255.255.224.0/20", "255.255.240.0/21", "255.255.248.0/22",
		"255.255.252.0/23", "255.255.254.0/24", "255.255.255.0/25", "255.255.255.128/26",
		"255.255.255.192/27", "255.255.255.224/28", "255.255.255.240/29",
		"255.255.255.248/30", "255.255.255.252/31", "255.255.255.254/32",
	}
	if ipv4Routes := GetTunnelCaptureRoutesIpv4().getAll(); !slices.Equal(ipv4Routes, wantIpv4Routes) {
		t.Errorf("ipv4 capture routes = %v, want %v", ipv4Routes, wantIpv4Routes)
	}
	wantIpv6Routes := []string{
		"::/1", "8000::/2", "c000::/3", "e000::/4", "f000::/5", "f800::/6", "fe00::/9", "fec0::/10",
	}
	if ipv6Routes := GetTunnelCaptureRoutesIpv6().getAll(); !slices.Equal(ipv6Routes, wantIpv6Routes) {
		t.Errorf("ipv6 capture routes = %v, want %v", ipv6Routes, wantIpv6Routes)
	}
}

// Each call returns a new list, so a platform that edits the list it got
// never changes what the next caller gets.
func TestTunnelRouteListsAreNewEachCall(t *testing.T) {
	for _, get := range []func() *StringList{
		GetTunnelExcludedRoutesIpv4,
		GetTunnelExcludedRoutesIpv6,
		GetTunnelCaptureRoutesIpv4,
		GetTunnelCaptureRoutesIpv6,
	} {
		first := get()
		want := first.getAll()
		first.Add("192.0.2.0/24")
		if got := get().getAll(); !slices.Equal(got, want) {
			t.Fatalf("a caller's change reached the next caller: %v, want %v", got, want)
		}
	}
}

// A small privileged helper has its own copy of the local list. Compare
// each range and both complements, including the single addresses.
func TestTunnelHelperUsesSdkRoutes(t *testing.T) {
	if got, want := tunhelper.LocalRoutes(), slices.Concat(tunnelExcludedRoutesIpv4, tunnelExcludedRoutesIpv6); !slices.Equal(got, want) {
		t.Fatalf("local routes %v, want %v", got, want)
	}
	if got := tunhelper.PublicRoutes(netip.MustParsePrefix("0.0.0.0/0")); !slices.Equal(got, tunnelCaptureRoutesIpv4) {
		t.Fatalf("IPv4 routes %v, want %v", got, tunnelCaptureRoutesIpv4)
	}
	if got := tunhelper.PublicRoutes(netip.MustParsePrefix("::/0")); !slices.Equal(got, tunnelCaptureRoutesIpv6) {
		t.Fatalf("IPv6 routes %v, want %v", got, tunnelCaptureRoutesIpv6)
	}
}
