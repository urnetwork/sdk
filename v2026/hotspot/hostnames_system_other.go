//go:build !darwin && (!linux || android)

package hotspot

// hostnames_system_other.go -- a system that keeps no lease file an app can
// read: android, windows and the rest. Their devices show their addresses.

import (
	"net/netip"
)

func systemHotspotHostNames() map[netip.Addr]string {
	return map[netip.Addr]string{}
}
