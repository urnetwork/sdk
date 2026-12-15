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
		settings := DefaultLowMemoryDeviceLocalSettings()
		applyIosDeviceLocalSettings(settings)
		return settings
	}
	mobile := goos == "android"
	return defaultDeviceLocalSettingsWithProfile(
		defaultDeviceLocalMemoryTargetByteCountForPlatform(mobile), mobile,
	)
}

// The iOS packet tunnel's own policy beside the low-memory profile it shares
// with the hosted proxies. The tunnel is killed near a 50-MiB footprint, and
// its connect storms (a tunnel start's restored windows, a network change's
// kick of every carrier) were memory no ledger held (owner 2026-12-15).
//
// Its dial ledger is 1 MiB: four h1 dials (256 KiB each) or three h3 dials
// (320 KiB) in flight at their measured worst case, the hybrid post-quantum
// key share, a rejected ECH config's second handshake and the ML-DSA-87
// platform check included. Twelve carriers kicked at once dial four at a
// time; a burst of 20 unledgered h1 dials measured 1006 KiB at its peak. The
// API answers the device reads hold their bodies in the same ledger (64 KiB
// each without a Content-Length, exactly the length with one), together at
// most half of it (connect ClientStrategySettings.ResponseBodyLedgerFraction),
// so the dials always keep 512 KiB, two h1 dials. The ledger comes out of the
// transfer root.
//
// Its runtime reserve is 12 MiB. The tunnel runs its target at the Go soft
// limit (32/32), and the admission ledger alone could fill that limit, so the
// runtime's own memory pushed the heap over it, where the collector's CPU
// limiter lets it pass. A host census of the iOS-profile device at 32/32
// (three runs, 40 Mbit/s download, 10 s after start) measured, outside every
// ledger: metadata 3.9 MiB, goroutine stacks 2.3 (3.3 at a storm's peak),
// span slack 4.1, other runtime 1.0, 11.3 MiB in all, with 2.2 MiB of free
// heap the scavenger returns under the limit. 12 MiB is that rounded up. It
// comes out of the dns and transfer shares; the carriers keep their 8 MiB,
// which sizes the windows' exits (cut with the rest, the quality window fell
// from 6 exits to 2). The ledger is then 20 MiB of the 32: dns 1.6, transfer
// root 9.4 beside the 1-MiB dial ledger, carriers 8.0. The ledger in use at
// that point was 10.5, carriers' claims included.
//
// Its memory brake engages at a 42-MiB phys_footprint and releases after 10 s
// at or below 38 MiB (memory_brake.go). 42 leaves 8 MiB below the kill for the
// burst in flight when it engages; the field's extensions ran at 34-39 MiB
// and peaked at 42-50 before they were killed (2026.12.13 jetsam reports), so
// 38 releases inside the running range, 4 MiB under the threshold.
func applyIosDeviceLocalSettings(settings *DeviceLocalSettings) {
	settings.DialMemoryByteCount = 1024 * 1024
	settings.RuntimeReserveByteCount = 12 * 1024 * 1024
	if settings.memoryBrake == nil {
		settings.memoryBrake = defaultMemoryBrakeSettings()
	}
	settings.memoryBrake.EngageByteCount = 42 * 1024 * 1024
	settings.memoryBrake.ReleaseByteCount = 38 * 1024 * 1024
}

// The explicit host-facing constructor chooses its final low-profile target
// before any process-derived default is captured. Other profiles preserve
// their historical provisional defaults and targetless compatibility. The
// platform's own policy carries over to the re-derived profile.
func defaultDeviceLocalSettingsWithMemoryTargetForPlatform(memoryTargetByteCount ByteCount, goos string) *DeviceLocalSettings {
	settings := defaultDeviceLocalSettingsForPlatform(goos)
	if settings.LowMemoryProfile && 0 < memoryTargetByteCount {
		profileSettings := defaultDeviceLocalSettingsWithProfile(memoryTargetByteCount, true)
		if goos == "ios" {
			applyIosDeviceLocalSettings(profileSettings)
		}
		return profileSettings
	}
	settings.MemoryTargetByteCount = memoryTargetByteCount
	return settings
}

// Keep platform selection at the public constructor boundary.
func defaultDeviceLocalSettingsWithMemoryTarget(memoryTargetByteCount ByteCount) *DeviceLocalSettings {
	return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(memoryTargetByteCount, runtime.GOOS)
}
