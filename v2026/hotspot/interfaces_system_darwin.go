package hotspot

// interfaces_system_darwin.go -- the hotspot on macOS and ios: the sharing
// bridges (darwinHotspotInterfaces). Both read the interfaces from the
// system's interface list, which the packet tunnel extension and the system
// extension can read as any process can.

func systemHotspotInterfaces() []hotspotProxyInterface {
	return darwinHotspotInterfaces(listSystemInterfaces())
}
