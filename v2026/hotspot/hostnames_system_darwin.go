package hotspot

// hostnames_system_darwin.go -- the host names of the devices on macOS
// Internet Sharing: bootpd, its dhcp server, writes its leases to one file
// (parseBootpdLeases). A process whose sandbox cannot read it, such as the ios
// packet tunnel extension, knows no names, and its devices show their
// addresses.

import (
	"net/netip"
	"os"
)

const bootpdLeasesPath = "/var/db/dhcpd_leases"

func systemHotspotHostNames() map[netip.Addr]string {
	leases, err := os.ReadFile(bootpdLeasesPath)
	if err != nil {
		return map[netip.Addr]string{}
	}
	return parseBootpdLeases(string(leases))
}
