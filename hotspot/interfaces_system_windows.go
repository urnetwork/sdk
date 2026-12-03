package hotspot

// interfaces_system_windows.go -- the hotspot on windows: the adapter that
// holds the connection sharing address (windowsHotspotInterfaces). The
// address is connection sharing's ScopeAddress setting, else its default;
// the adapters with a default gateway come from the adapter list. The service
// runs as LocalSystem, which reads both.

import (
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Where connection sharing keeps its settings.
const windowsSharingParametersKey = `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters`

func systemHotspotInterfaces() []hotspotProxyInterface {
	scopeAddress := ""
	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, windowsSharingParametersKey, registry.QUERY_VALUE); err == nil {
		if value, _, err := key.GetStringValue("ScopeAddress"); err == nil {
			scopeAddress = value
		}
		key.Close()
	}
	return windowsHotspotInterfaces(
		listSystemInterfaces(),
		windowsSharingAddress(scopeAddress),
		windowsGatewayAdapterNames(),
	)
}

// The friendly names of the adapters that have a default gateway, the names
// the interface list uses.
func windowsGatewayAdapterNames() map[string]bool {
	names := map[string]bool{}
	flags := uint32(windows.GAA_FLAG_INCLUDE_GATEWAYS | windows.GAA_FLAG_SKIP_ANYCAST |
		windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER)
	// the call says how much it needs when the buffer is too small; the list
	// can grow between calls, so it is asked a few times
	size := uint32(15 * 1024)
	for range 3 {
		buffer := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return names
		}
		for adapter := first; adapter != nil; adapter = adapter.Next {
			if adapter.FirstGatewayAddress != nil && adapter.FriendlyName != nil {
				names[windows.UTF16PtrToString(adapter.FriendlyName)] = true
			}
		}
		return names
	}
	return names
}
