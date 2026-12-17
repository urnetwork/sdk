package sdk

import (
	"runtime"
	"sync/atomic"

	"github.com/urnetwork/connect"
)

// The low profile's per-device target: the hosted proxies' and an iOS device
// made without one. The iOS packet tunnel passes its own
// (iosPacketTunnelMemoryTargetByteCount), the same 32 MiB. Runtime memory
// limits and allocator pools remain separate process-owned resources.
const LowMemoryDeviceTargetByteCount int64 = 32 * 1024 * 1024

// The target the iOS packet tunnel passes NewDeviceLocalWithMemoryTarget
// (apple TunnelDeviceMemoryTarget.iosByteCount), inside its 32-MiB Go soft
// limit: 32/32 (owner 2026-12-17, "With the other fixes I think 32/32 might
// be stable now", back from the 28/32 of 2026-12-15). The app's process never
// holds that device, so what the app offers it, the most providers
// (advancedProviderSettingsSettingsForPlatform), is sized from this, which
// must move with the extension's target.
const iosPacketTunnelMemoryTargetByteCount ByteCount = 32 * 1024 * 1024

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
// LowMemoryDeviceTargetByteCount, the iOS packet tunnel's and the hosted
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
	return defaultDeviceLocalSettingsForPlatformPolicy(runtime.GOOS, iosMemoryPolicyTestingEnabled.Load())
}

// Whether the Android devices the public constructors build take the iOS
// packet tunnel's memory policy (SetIosMemoryPolicyForTesting). Read once,
// where a public constructor selects its platform's defaults.
var iosMemoryPolicyTestingEnabled atomic.Bool

// SetIosMemoryPolicyForTesting is test only. It gives the Android devices the
// public constructors build after it the iOS packet tunnel's memory policy
// (applyIosDeviceLocalSettings: the 1-MiB connect ledger, the 12-MiB runtime
// reserve and the footprint brake), and returns the previous setting. The
// Android app's debug iOS surrogate profile (ios-memory-audit-v4) calls it at
// startup, before its first device, so the phones can measure the iOS memory
// budget; it then gives each device a footprint source
// (DeviceLocal.SetPhysicalFootprintSource), or the brake stays idle. Release
// apps never call it. Off by default; iOS has the policy whatever this says,
// and every other platform ignores it. A device already built keeps the
// policy it was built with.
func SetIosMemoryPolicyForTesting(enabled bool) bool {
	return iosMemoryPolicyTestingEnabled.Swap(enabled)
}

// Whether a platform's devices take the iOS memory policy: always on iOS, on
// Android only with the testing switch on, never elsewhere.
func iosMemoryPolicyOnPlatform(goos string, iosMemoryPolicyTesting bool) bool {
	return goos == "ios" || (goos == "android" && iosMemoryPolicyTesting)
}

// The platform's defaults without the testing switch.
func defaultDeviceLocalSettingsForPlatform(goos string) *DeviceLocalSettings {
	return defaultDeviceLocalSettingsForPlatformPolicy(goos, false)
}

// Android retains its existing default; the Android app's explicit 64-MiB
// target is rederived at device construction using the same scaled policy.
// With the testing switch on, Android keeps its own profile and takes the iOS
// policy on top, as iOS takes it on the shared low-memory profile.
func defaultDeviceLocalSettingsForPlatformPolicy(goos string, iosMemoryPolicyTesting bool) *DeviceLocalSettings {
	if goos == "ios" {
		settings := DefaultLowMemoryDeviceLocalSettings()
		applyIosDeviceLocalSettings(settings)
		return settings
	}
	mobile := goos == "android"
	settings := defaultDeviceLocalSettingsWithProfile(
		defaultDeviceLocalMemoryTargetByteCountForPlatform(mobile), mobile,
	)
	if iosMemoryPolicyOnPlatform(goos, iosMemoryPolicyTesting) {
		applyIosDeviceLocalSettings(settings)
	}
	return settings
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
// API answers the device reads reserve their bodies in the same ledger (64 KiB
// each without a Content-Length, exactly the length with one), together at
// most half of it (connect ClientStrategySettings.ResponseBodyLedgerFraction),
// so the dials always keep 512 KiB, two h1 dials. Past the half one answer at
// a time reads on (connect's overflow turn, net_http_body_ledger.go) while
// the others wait, so the answers being read hold at most the half and one
// answer of up to 2 MiB (MaxHttpResponseBodyBytes) beside it, 2.5 MiB. The
// ledger comes out of the transfer root.
//
// Its runtime reserve is 14 MiB, counted against the tunnel's 32-MiB Go soft
// limit (owner 2026-12-15): the ledger and the runtime together fit the soft
// limit, so the ledger holds at most 18 MiB. At the packet tunnel's 32-MiB
// target (apple TunnelDeviceMemoryTarget, 32/32, owner 2026-12-17) the target
// meets the limit, so all 14 MiB come out of the dns and transfer shares; at
// the 28-MiB target it had from 2026-12-15 (28/32) the 4 MiB between the
// target and the limit were the runtime's, and 10 came out. The surrogate
// phone storm at 32/32 (sdk main, a Galaxy on Wi-Fi, 5-s runtime/metrics
// samples) measured, outside the heap: goroutine stacks 4.9 MiB connected and
// 7.5 at the underlay switch's peak (555 goroutines), runtime metadata
// 6.1-6.4, span slack 3.3-4.9. About 1.4 MiB of that metadata is Android's:
// the page allocator's 1-MiB chunk index of a 48-bit heap (4 KiB on iOS's
// 40-bit heap) and the per-P allocation chunks of 8 Ps against an iPhone's 6,
// so on iOS about 14.4 MiB when connected, 14 rounded. The carriers keep their
// quarter of the target, which sizes the windows' exits (cut with the rest,
// the quality window fell from 6 exits to 2). At 32/32 the ledger is then 18
// MiB: dns 1.33, transfer root 7.67 (3.83 with the brake engaged) beside the
// 1-MiB dial ledger, carriers 8.0 (at 28/32 dns 1.47, root 8.53, carriers
// 7.0). The receive backing stays on, its physical leaf 7 MiB at 2/7 beside a
// logical credit of 2 MiB, and the H1 depth 256.
//
// Its memory brake engages at a 42-MiB phys_footprint and releases after 10 s
// at or below 38 MiB (memory_brake.go). 42 leaves 8 MiB below the kill for the
// burst in flight when it engages; the field's extensions ran at 34-39 MiB
// and peaked at 42-50 before they were killed (2026.12.13 jetsam reports), so
// 38 releases inside the running range, 4 MiB under the threshold.
//
// The Android iOS surrogate takes the same policy on Android under the
// testing switch (SetIosMemoryPolicyForTesting).
func applyIosDeviceLocalSettings(settings *DeviceLocalSettings) {
	settings.DialMemoryByteCount = 1024 * 1024
	settings.RuntimeReserveByteCount = 14 * 1024 * 1024
	// the packet tunnel's Go soft limit (apple TunnelDeviceMemoryTarget)
	settings.RuntimeSoftLimitByteCount = 32 * 1024 * 1024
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
	return defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(memoryTargetByteCount, goos, false)
}

// As defaultDeviceLocalSettingsWithMemoryTargetForPlatform, with the testing
// switch's value (SetIosMemoryPolicyForTesting).
func defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(
	memoryTargetByteCount ByteCount,
	goos string,
	iosMemoryPolicyTesting bool,
) *DeviceLocalSettings {
	settings := defaultDeviceLocalSettingsForPlatformPolicy(goos, iosMemoryPolicyTesting)
	if settings.LowMemoryProfile && 0 < memoryTargetByteCount {
		profileSettings := defaultDeviceLocalSettingsWithProfile(memoryTargetByteCount, true)
		if iosMemoryPolicyOnPlatform(goos, iosMemoryPolicyTesting) {
			applyIosDeviceLocalSettings(profileSettings)
		}
		return profileSettings
	}
	settings.MemoryTargetByteCount = memoryTargetByteCount
	return settings
}

// Keep platform selection, and the read of the testing switch, at the public
// constructor boundary.
func defaultDeviceLocalSettingsWithMemoryTarget(memoryTargetByteCount ByteCount) *DeviceLocalSettings {
	return defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(
		memoryTargetByteCount, runtime.GOOS, iosMemoryPolicyTestingEnabled.Load(),
	)
}
