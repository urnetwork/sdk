//go:build linux && !android

package hotspot

// interfaces_system_linux.go -- the hotspot on linux: the interfaces
// NetworkManager shares (linuxHotspotInterfaces). For each shared interface
// NetworkManager runs a dnsmasq whose pid file names the interface, which the
// daemon, running as root, reads from the runtime directory. The default
// routes come from the kernel's route tables.

import (
	"os"
	"path/filepath"
)

// The runtime directories NetworkManager writes its dnsmasq pid files to:
// /run, and /var/run on systems where that is not a link to it.
var networkManagerRunDirectories = []string{"/run", "/var/run"}

func systemHotspotInterfaces() []hotspotProxyInterface {
	pidFilePaths := []string{}
	for _, runDirectory := range networkManagerRunDirectories {
		matches, err := filepath.Glob(filepath.Join(runDirectory, networkManagerDnsmasqPidFilePattern))
		if err == nil {
			pidFilePaths = append(pidFilePaths, matches...)
		}
	}
	defaultRouteNames := map[string]bool{}
	if routes, err := os.ReadFile("/proc/net/route"); err == nil {
		for name := range procNetRouteDefaultNames(string(routes)) {
			defaultRouteNames[name] = true
		}
	}
	if routes, err := os.ReadFile("/proc/net/ipv6_route"); err == nil {
		for name := range procNetIpv6RouteDefaultNames(string(routes)) {
			defaultRouteNames[name] = true
		}
	}
	return linuxHotspotInterfaces(
		listSystemInterfaces(),
		networkManagerSharedNames(pidFilePaths),
		defaultRouteNames,
	)
}
