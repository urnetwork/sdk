//go:build !darwin && !windows && (!linux || android)

package hotspot

// interfaces_system_other.go -- a system with no rules of its own. Android
// reports its tethering downstreams itself (SetInterfaces), so its system
// report is empty, and so is any other system's: the proxy never listens on
// an interface no rule names.

func systemHotspotInterfaces() []hotspotProxyInterface {
	return nil
}
