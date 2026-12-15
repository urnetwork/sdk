package sdk

import (
	"runtime"

	"github.com/urnetwork/connect"
)

// The low profile's per-device target: the hosted proxies' and an iOS device
// made without one. The iOS packet tunnel passes its own, 28 MiB (apple
// TunnelDeviceMemoryTarget.iosByteCount), inside the same tier. Runtime memory
// limits and allocator pools remain separate process-owned resources.
const LowMemoryDeviceTargetByteCount int64 = 32 * 1024 * 1024

// The most flows the tunnel nat of a device in the low-memory tier holds
// (connect NewTunnelNatWithMaxFlowCount): 4,096 at 288 bytes a flow, about
// 1.13 MiB, a twenty-eighth of the tier's 32-MiB target, where connect's
// default of 16,384 would take 4.5 MiB, a seventh of it. A phone's apps hold a few
// hundred flows at once; an answered DNS query leaves the table 30 s after
// its last packet, and a full table evicts the cheapest sixteenth, never a
// live TCP connection.
const lowMemoryTunnelNatMaxFlowCount = 4 * 1024

// The tunnel nat's flow cap for a device's memory profile:
// lowMemoryTunnelNatMaxFlowCount in the low-memory tier at or below
// LowMemoryDeviceTargetByteCount, the iOS extension's 28 MiB and the hosted
// proxies' 32 MiB, and connect's default elsewhere, Android's 64-MiB target and the desktop
// included.
func tunnelNatMaxFlowCountForProfile(memoryTargetByteCount ByteCount, lowMemoryProfile bool) int {
	if lowMemoryProfile && 0 < memoryTargetByteCount && memoryTargetByteCount <= LowMemoryDeviceTargetByteCount {
		return lowMemoryTunnelNatMaxFlowCount
	}
	return connect.TunnelNatMaxFlowCount
}

// Select the low-memory ownership and queue policy on any host without
// changing its Go runtime, allocator pools, or mobile-only sampling.
func DefaultLowMemoryDeviceLocalSettings() *DeviceLocalSettings {
	return defaultDeviceLocalSettingsWithProfile(LowMemoryDeviceTargetByteCount, true)
}

// Platform defaults select policy, not a process-wide memory limit.
func DefaultDeviceLocalSettings() *DeviceLocalSettings {
	return defaultDeviceLocalSettingsForPlatform(runtime.GOOS)
}

// Android retains its existing default; the Android app's explicit 64-MiB
// target is rederived at device construction using the same scaled policy.
func defaultDeviceLocalSettingsForPlatform(goos string) *DeviceLocalSettings {
	if goos == "ios" {
		return DefaultLowMemoryDeviceLocalSettings()
	}
	mobile := goos == "android"
	return defaultDeviceLocalSettingsWithProfile(
		defaultDeviceLocalMemoryTargetByteCountForPlatform(mobile), mobile,
	)
}

// The explicit host-facing constructor chooses its final low-profile target
// before any process-derived default is captured. Other profiles preserve
// their historical provisional defaults and targetless compatibility.
func defaultDeviceLocalSettingsWithMemoryTargetForPlatform(memoryTargetByteCount ByteCount, goos string) *DeviceLocalSettings {
	settings := defaultDeviceLocalSettingsForPlatform(goos)
	if settings.LowMemoryProfile && 0 < memoryTargetByteCount {
		return defaultDeviceLocalSettingsWithProfile(memoryTargetByteCount, true)
	}
	settings.MemoryTargetByteCount = memoryTargetByteCount
	return settings
}

// Keep platform selection at the public constructor boundary.
func defaultDeviceLocalSettingsWithMemoryTarget(memoryTargetByteCount ByteCount) *DeviceLocalSettings {
	return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(memoryTargetByteCount, runtime.GOOS)
}
