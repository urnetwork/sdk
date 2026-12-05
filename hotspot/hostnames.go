package hotspot

// hostnames.go -- a device's host name, where the system that runs the
// hotspot keeps it cheaply: the dhcp server that serves the hotspot writes a
// lease file naming each client. The proxy reads it as a device joins, never
// on the data path. Each system reads its own file
// (hostnames_system_<os>.go); the formats are parsed here, so they are tested
// on every host:
//   - linux, NetworkManager's shared connections: dnsmasq's lease files;
//   - macOS Internet Sharing: bootpd's lease file, where the process may read
//     it (the ios extension's sandbox cannot);
//   - android, ios and windows keep none an app can read, so the device shows
//     its address.
//
// A lease's name is what the client sent, so it is cleaned before it is
// shown: printable characters only, and no longer than a dns name.

import (
	"net/netip"
	"strings"
	"unicode"
)

// The longest dns name, in bytes.
const maxHotspotHostNameLength = 253

// The host names of dnsmasq's lease files: one lease a line, "expiry mac
// address name client-id", the name "*" when the client sent none. The ipv6
// lines name no ipv4 address and are skipped.
func parseDnsmasqLeases(leases string) map[netip.Addr]string {
	hostNames := map[netip.Addr]string{}
	for _, line := range strings.Split(leases, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		address, ok := parseHotspotProxyDeviceAddress(fields[2])
		if !ok {
			continue
		}
		if hostName := cleanHotspotHostName(fields[3]); hostName != "" && hostName != "*" {
			hostNames[address] = hostName
		}
	}
	return hostNames
}

// The host names of bootpd's lease file: one lease a block between "{" and
// "}", with name= and ip_address= lines.
func parseBootpdLeases(leases string) map[netip.Addr]string {
	hostNames := map[netip.Addr]string{}
	name := ""
	address := netip.Addr{}
	for _, line := range strings.Split(leases, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "{":
			name = ""
			address = netip.Addr{}
		case line == "}":
			if hostName := cleanHotspotHostName(name); hostName != "" && address.IsValid() {
				hostNames[address] = hostName
			}
		case strings.HasPrefix(line, "name="):
			name = strings.TrimPrefix(line, "name=")
		case strings.HasPrefix(line, "ip_address="):
			if leaseAddress, ok := parseHotspotProxyDeviceAddress(strings.TrimPrefix(line, "ip_address=")); ok {
				address = leaseAddress
			}
		}
	}
	return hostNames
}

// The name with every character that is not printable removed, cut to a dns
// name's length.
func cleanHotspotHostName(name string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, strings.TrimSpace(name))
	if maxHotspotHostNameLength < len(cleaned) {
		cleaned = strings.ToValidUTF8(cleaned[:maxHotspotHostNameLength], "")
	}
	return strings.TrimSpace(cleaned)
}
