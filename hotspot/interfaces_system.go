package hotspot

// interfaces_system.go -- where the hotspot is on a platform that does not
// report it itself (StartHotspotProxy): apple, windows and linux. Each system
// has its own facts that mark an interface as a sharing downstream, read by
// its own file (interfaces_system_<os>.go); the rules that turn the facts into
// a report are here, so they are tested on every host. The report then meets
// the same bind rules as a platform's own report (hotspotProxyBindAddresses):
// only a private IPv4 address of a downstream that carries none of the
// device's own networks is ever bound.

import (
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// One interface as the system lists it.
type systemInterface struct {
	name string
	// the interface's addresses in prefix form, e.g. 192.168.2.1/24
	addresses []string
}

// The system's interfaces with their addresses. An interface whose addresses
// cannot be read is listed without them.
func listSystemInterfaces() []systemInterface {
	netInterfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	systemInterfaces := []systemInterface{}
	for _, netInterface := range netInterfaces {
		if netInterface.Flags&net.FlagUp == 0 || netInterface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses := []string{}
		if addrs, err := netInterface.Addrs(); err == nil {
			for _, addr := range addrs {
				if ipNet, ok := addr.(*net.IPNet); ok {
					if prefix, ok := netipPrefix(ipNet); ok {
						addresses = append(addresses, prefix.String())
					}
				}
			}
		}
		systemInterfaces = append(systemInterfaces, systemInterface{
			name:      netInterface.Name,
			addresses: addresses,
		})
	}
	return systemInterfaces
}

// An IPv4 address keeps an IPv4 prefix length, also when the system hands it
// over in the IPv6-mapped form with a 16-byte mask.
func netipPrefix(ipNet *net.IPNet) (netip.Prefix, bool) {
	addr, ok := netip.AddrFromSlice(ipNet.IP)
	if !ok {
		return netip.Prefix{}, false
	}
	addr = addr.Unmap()
	ones, maskBits := ipNet.Mask.Size()
	if addr.Is4() && maskBits == 8*net.IPv6len {
		ones -= 8 * (net.IPv6len - net.IPv4len)
	}
	prefix := netip.PrefixFrom(addr, ones)
	if !prefix.IsValid() {
		return netip.Prefix{}, false
	}
	return prefix, true
}

// The bridges that macOS Internet Sharing, ios Personal Hotspot and the
// macOS virtual machine networks (vmnet shared and host-only) create are
// bridge100 and up. A bridge below 100 is one the owner made, such as the
// Thunderbolt Bridge, which can carry the Mac's own network. Compiled on first
// use, so it is not carried from init (the ios network extension's memory
// budget).
var darwinSharingBridgeName = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^bridge([0-9]+)$`)
})

const darwinFirstSharingBridgeNumber = 100

// Apple: a sharing bridge is a downstream. Each carries only the devices or
// virtual machines that share the Mac's or the phone's connection; the
// device's own networks (wi-fi, ethernet, cellular, the tunnel) are never
// on one.
func darwinHotspotInterfaces(systemInterfaces []systemInterface) []hotspotProxyInterface {
	interfaces := []hotspotProxyInterface{}
	for _, systemInterface := range systemInterfaces {
		match := darwinSharingBridgeName().FindStringSubmatch(systemInterface.name)
		if match == nil {
			continue
		}
		bridgeNumber, err := strconv.Atoi(match[1])
		if err != nil || bridgeNumber < darwinFirstSharingBridgeNumber {
			continue
		}
		interfaces = append(interfaces, hotspotProxyInterface{
			name:      systemInterface.name,
			addresses: systemInterface.addresses,
			tethered:  true,
			upstream:  false,
		})
	}
	return interfaces
}

// Linux: an interface NetworkManager shares (ipv4.method shared, which is
// also what its wi-fi hotspot uses) is a downstream; an interface that holds a
// default route carries the device's own network, even if shared.
func linuxHotspotInterfaces(
	systemInterfaces []systemInterface,
	sharedNames map[string]bool,
	defaultRouteNames map[string]bool,
) []hotspotProxyInterface {
	interfaces := []hotspotProxyInterface{}
	for _, systemInterface := range systemInterfaces {
		if !sharedNames[systemInterface.name] {
			continue
		}
		interfaces = append(interfaces, hotspotProxyInterface{
			name:      systemInterface.name,
			addresses: systemInterface.addresses,
			tethered:  true,
			upstream:  defaultRouteNames[systemInterface.name],
		})
	}
	return interfaces
}

// The pid file NetworkManager's dnsmasq keeps for each shared interface,
// nm-dnsmasq-<interface>.pid, in the runtime directory.
const (
	networkManagerDnsmasqPidFilePrefix  = "nm-dnsmasq-"
	networkManagerDnsmasqPidFileSuffix  = ".pid"
	networkManagerDnsmasqPidFilePattern = networkManagerDnsmasqPidFilePrefix + "*" + networkManagerDnsmasqPidFileSuffix
)

// The interfaces named by NetworkManager's dnsmasq pid files.
func networkManagerSharedNames(pidFilePaths []string) map[string]bool {
	names := map[string]bool{}
	for _, pidFilePath := range pidFilePaths {
		name, ok := strings.CutPrefix(filepath.Base(pidFilePath), networkManagerDnsmasqPidFilePrefix)
		if !ok {
			continue
		}
		name, ok = strings.CutSuffix(name, networkManagerDnsmasqPidFileSuffix)
		if !ok || name == "" {
			continue
		}
		names[name] = true
	}
	return names
}

// The interfaces with an IPv4 default route in /proc/net/route: a row whose
// destination and mask are both zero. Its columns are Iface, Destination,
// Gateway, Flags, RefCnt, Use, Metric, Mask, ...; the first row is the header.
func procNetRouteDefaultNames(routes string) map[string]bool {
	names := map[string]bool{}
	for i, line := range strings.Split(routes, "\n") {
		fields := strings.Fields(line)
		if i == 0 || len(fields) < 8 {
			continue
		}
		if fields[1] == "00000000" && fields[7] == "00000000" {
			names[fields[0]] = true
		}
	}
	return names
}

// The interfaces with an IPv6 default route in /proc/net/ipv6_route: a row
// whose destination is zero with a zero prefix length. Its columns are the
// destination, its prefix length, the source, its prefix length, the next
// hop, the metric, the reference count, the use count, the flags and the
// interface; there is no header.
func procNetIpv6RouteDefaultNames(routes string) map[string]bool {
	names := map[string]bool{}
	for _, line := range strings.Split(routes, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}
		if fields[0] == strings.Repeat("0", 32) && fields[1] == "00" && fields[9] != "lo" {
			names[fields[9]] = true
		}
	}
	return names
}

// The address windows connection sharing gives the shared side, which the
// mobile hotspot uses, when its ScopeAddress setting is not set.
var windowsDefaultSharingAddress = netip.MustParseAddr("192.168.137.1")

// The connection sharing address from its ScopeAddress setting: the default
// when the setting is missing or is not one IPv4 address.
func windowsSharingAddress(scopeAddress string) netip.Addr {
	addr, err := netip.ParseAddr(strings.TrimSpace(scopeAddress))
	if err != nil || !addr.Is4() {
		return windowsDefaultSharingAddress
	}
	return addr
}

// Windows: the adapter that holds the connection sharing address is the
// shared side, which the mobile hotspot uses; an adapter with a default
// gateway carries the device's own network, even if it holds that address.
// Only that address of the adapter is reported.
func windowsHotspotInterfaces(
	systemInterfaces []systemInterface,
	sharingAddress netip.Addr,
	gatewayNames map[string]bool,
) []hotspotProxyInterface {
	interfaces := []hotspotProxyInterface{}
	if !sharingAddress.IsValid() {
		return interfaces
	}
	for _, systemInterface := range systemInterfaces {
		sharingAddresses := []string{}
		for _, address := range systemInterface.addresses {
			prefix, err := netip.ParsePrefix(address)
			if err != nil {
				continue
			}
			if prefix.Addr().Unmap() == sharingAddress {
				sharingAddresses = append(sharingAddresses, address)
			}
		}
		if len(sharingAddresses) == 0 {
			continue
		}
		interfaces = append(interfaces, hotspotProxyInterface{
			name:      systemInterface.name,
			addresses: sharingAddresses,
			tethered:  true,
			upstream:  gatewayNames[systemInterface.name],
		})
	}
	return interfaces
}
