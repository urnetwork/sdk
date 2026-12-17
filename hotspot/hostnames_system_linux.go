//go:build linux && !android

package hotspot

// hostnames_system_linux.go -- the host names of the devices on
// NetworkManager's shared connections: each shared connection's dnsmasq
// writes its leases to a file that names the interface, which the daemon,
// running as root, reads (parseDnsmasqLeases).

import (
	"net/netip"
	"os"
	"path/filepath"
)

// The lease files of NetworkManager's dnsmasq, one for each shared interface.
const networkManagerDnsmasqLeasesPattern = "/var/lib/NetworkManager/dnsmasq-*.leases"

func systemHotspotHostNames() map[netip.Addr]string {
	hostNames := map[netip.Addr]string{}
	paths, err := filepath.Glob(networkManagerDnsmasqLeasesPattern)
	if err != nil {
		return hostNames
	}
	for _, path := range paths {
		leases, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for address, hostName := range parseDnsmasqLeases(string(leases)) {
			hostNames[address] = hostName
		}
	}
	return hostNames
}
