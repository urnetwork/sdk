//go:build !sidecar_page

package sdk

// tunnel_address_ipv6.go — the IPv6 address the platform assigns to the TUN
// interface (connect/IPV6.md C2). The apps pair it with a ::/0 route and the
// link-local, ULA, multicast and loopback exclusions.
//
// A ULA (fc00::/7) is used for the same reason the v4 address is RFC1918: it
// is private, so nothing on the internet can be confused with it, and
// libwebrtc classifies it as private so the browser's mDNS obfuscation masks
// it in peer discovery. The apps exclude fc00::/7 from the tunnel, which keeps
// a home network's own ULA traffic local; the interface's own /64 carries
// nothing but this host, so that exclusion costs nothing.
//
// Every device assigns the same address. It is the source of each packet the
// platform writes into the tunnel, and providers never read it: the multi
// client sends each connection from an address of connect's reserved list
// drawn for that connection (connect tunnel_nat.go), in subnet 1 of this /48,
// and restores the address on return.

import (
	"net/netip"

	"github.com/urnetwork/connect"
)

// The fixed /48 the tunnel address lives in. The hex spells "urne"
// (urnetwork) so the range is recognizable in a route table.
var tunnelLocalIpv6Prefix = netip.MustParsePrefix("fd00:7572:6e65::/48")

// The address every device assigns its tun, host 2 of the /48's first /64
// (connect tun.go TunnelLocalAddressIpv6).
var tunnelLocalAddressIpv6 = connect.TunnelLocalAddressIpv6

// TunnelLocalPrefixLengthIpv6 is the prefix length the platform assigns with
// the tunnel's IPv6 address.
const TunnelLocalPrefixLengthIpv6 = 64

// GetTunnelLocalPrefixLengthIpv6 is the gomobile-friendly form of
// TunnelLocalPrefixLengthIpv6.
func GetTunnelLocalPrefixLengthIpv6() int {
	return TunnelLocalPrefixLengthIpv6
}

// The IPv6 address the platform assigns to the TUN interface, the same on
// every device.
func (self *DeviceLocal) TunnelLocalAddressIpv6() string {
	return tunnelLocalAddressIpv6.String()
}
