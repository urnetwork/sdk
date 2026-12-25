//go:build !sidecar_page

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

// The settings of a device's tunnel nat. Its flows are counted in the
// device's tunnel nat share (deviceLocalTransferMemory.tunnelNatBudget), at
// what each measurably holds (connect TunnelNatSettings), never refused for it
// (owner 2026-12-19: count all, limit the big), and its cap, a plain count,
// is what the share holds: 1,169 flows at the iOS packet tunnel's and the
// hosted proxies' 32 MiB (512 KiB, less an open's 576 bytes, at 448 bytes a
// flow), 2,339 at Android's 64 MiB. The window multi client's flow table
// takes the same cap. The same rule on every platform, sized from the
// target; a device with no share (no target, or off the low-memory policy as
// the desktop is) keeps connect's count cap of 16,384. A phone's apps hold a few hundred flows at
// once; an answered DNS query leaves the table 30 s after its last packet,
// and a full table evicts the cheapest sixteenth, never a live TCP
// connection.
func deviceTunnelNatSettings(transferMemory *deviceLocalTransferMemory, log connect.Logger) *connect.TunnelNatSettings {
	settings := connect.DefaultTunnelNatSettings()
	settings.MemoryBudget = transferMemory.tunnelNatBudget()
	settings.Log = log
	return settings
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
// (applyIosDeviceLocalSettings: the 14-MiB runtime reserve and the footprint
// brake), and returns the previous setting. The Android app's debug iOS
// surrogate profile (ios-memory-audit-v4) calls it at startup, before its
// first device, so the phones can measure the iOS memory budget; it then
// gives each device a footprint source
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

// DefaultDeviceLocalSettingsWithMemoryTarget returns the settings used by
// NewDeviceLocalWithMemoryTarget, for callers that also configure other options.
func DefaultDeviceLocalSettingsWithMemoryTarget(memoryTargetByteCount int64) *DeviceLocalSettings {
	return defaultDeviceLocalSettingsWithMemoryTarget(memoryTargetByteCount)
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
// Its connect ledger is every platform's, a thirty-second of the target out of
// the transfer root (DeviceLocalSettings.connectLedgerTargetFraction): 1 MiB
// at 32/32, the fixed 1 MiB the iOS defaults had until 2026-12-17 (a
// sixteenth, 2 MiB, took another MiB out of the root, and the host's startup
// throughput fell; owner 2026-12-18). Every operation of the control plane is
// counted there at its measured cost while it runs (owner 2026-12-17: "the
// budget can't work if it doesn't count the real memory usage"), and only the
// large ones are admitted against it and wait for it (owner 2026-12-19:
// count all, limit the big): a carrier dial its handshake's allocation and
// stacks, 400 KiB for h1 and 448 KiB for h3, and 224 KiB more for a second h1
// handshake after an ECH rejection (connect PlatformTransportSettings), so
// the ledger holds two h1 or two h3 dials at once, or an h1 dial retried
// after an ECH rejection beside another h1 dial; and in the API share, half of
// it (connect ClientStrategySettings.ResponseBodyLedgerFraction), 512 KiB,
// the answers' bodies as they are read and the exits' setups (320 KiB each),
// one at a time in a room of the share's size, so the dials always keep 512
// KiB, one h1 or h3 dial. Past the half one answer at a time reads on
// (connect's overflow turn, net_http_body_ledger.go) while the others wait.
// The requests (64 KiB each), their copies, the window discoveries and the
// post-quantum derivations are counted in the share and never wait for it;
// what bounds the requests is their concurrency limit, 32 at once at 32/32
// (connect ClientStrategySettings.ApiRequestConcurrencyLedgerMultiple), and a
// request's copy on another route starts at once outside it. Over the
// measured memory backstop's line (memory_backstop.go, 25 MiB of heap objects
// and stacks at 32/32) the ledger's dials, the API requests, the exits'
// setups and a request's copies go one at a time.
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
// MiB: dns 1.33 (with each DNS flight and DoH request counted at its measured
// cost there), transfer root 7.17 (3.58 with the brake engaged) beside the
// 1-MiB connect ledger and the window multi client's 512-KiB flows' ledger
// (flowMemoryTargetFraction), both taken out of it, carriers 8.0 (at 28/32 dns
// 1.47, root 8.22 beside a 0.875-MiB connect ledger, which holds two h1 or
// two h3 dials, or one exit setup in its 448-KiB API share, and a 448-KiB
// flows' ledger, carriers 7.0). Inside the root the tunnel nat's flows count
// in a 512-KiB share (tunnelNatMemoryTargetFraction), which sizes their cap. The receive backing stays on, its physical leaf 7 MiB at
// 2/7 beside a logical credit of 2 MiB, and the H1 depth 256: the transfer data
// must keep more room than that leaf, and a root of 6.67 MiB cut the host's
// startup requests to a fraction of main's (owner 2026-12-18).
// While the device does not provide, its provider runs one carrier and the
// carriers' 8 MiB withhold the other two family carriers' h1 claims, 1.32
// MiB (owner 2026-12-17): the windows keep their 9 carriers, and the ledger
// admits 16.68 MiB, the rest left to the runtime beside its reserve.
//
// Each live send sequence of its clients is charged 50 KiB to the transfer
// root (connect SendBufferSettings.SequenceMemoryByteCount), its heap alone,
// not connect's 96 KiB, which adds the goroutine's grown stack: the runtime
// reserve above already holds goroutine stacks, so charging them again would
// count them twice (owner 2026-12-16). The host measured 50.7 to 51.3 kB of
// heap per live sequence, 256 sequences at an iOS client's queue depths (16
// packs, 64 acknowledgements) in each of six runs; their 49.6-KiB mean
// rounds up to 50 KiB. The phone's 21 steady and 36 peak sequences then hold
// 1.0 and 1.8 MiB of the 7.17-MiB root.
//
// Its clients' resend budget, a ceiling inside the root, is three sevenths of
// its pair, 3.71 MiB while the device does not provide (the client and
// provider shares, 8.67 MiB) and 2.57 MiB of the client share alone, as main
// sized it. Each unacknowledged Pack is charged what it holds once its wire is
// built, 2.84 KB a 1400-B packet, rather than its 12.9-KB admission, so the
// whole budget may hold more Packs than it did; it follows the root's live
// limit, so the memory brake's measured headroom cap shrinks it in proportion
// under pressure, down to half at the root's floor, wherever the cap is on: in
// the startup window, and after it where the process's limit is the device's
// own (deviceLocalResendBudgetWithParent; owner 2026-12-19: follow the
// measured cap, not a fixed cut, which held an h1 upload over 200 ms at 58-63%
// of main's rate).
//
// Its memory brake engages at a 42-MiB phys_footprint and releases after 10 s
// at or below 38 MiB (memory_brake.go). 42 leaves 8 MiB below the kill for the
// burst in flight when it engages; the field's extensions ran at 34-39 MiB
// and peaked at 42-50 before they were killed (2026.12.13 jetsam reports), so
// 38 releases inside the running range, 4 MiB under the threshold. Its first
// 30 s are the startup window every platform has, sized from the 32-MiB Go
// soft limit: 50-ms samples, and the brake engaged at a 32-MiB Go total or a
// 36-MiB footprint. In the window, and after it in a process whose soft
// limit is the device's own (the packet tunnel hands its limit to the sdk,
// SetMemoryLimit), as on every platform, the root is capped at the measured
// headroom under that soft limit, at least half of it (memory_brake.go,
// memory_brake_headroom.go).
//
// Its traffic windows, which no ledger charges and which fill whether or not
// a screen listens, keep 256 block actions and 256 dns lookups (the screens
// show the newest 200), an action at most 16 addresses and 16 names of its
// destination's cluster and a lookup at most 8 addresses of its answer: about
// 0.3 MB a window at worst, where 1024 entries of large clusters held 14.5 MB
// and of full udp answers 3.9 MB (owner 2026-12-17).
//
// The Android iOS surrogate takes the same policy on Android under the
// testing switch (SetIosMemoryPolicyForTesting).
func applyIosDeviceLocalSettings(settings *DeviceLocalSettings) {
	settings.RuntimeReserveByteCount = 14 * 1024 * 1024
	// the packet tunnel's Go soft limit (apple TunnelDeviceMemoryTarget)
	settings.RuntimeSoftLimitByteCount = 32 * 1024 * 1024
	settings.SendSequenceMemoryByteCount = 50 * 1024
	if settings.memoryBrake == nil {
		settings.memoryBrake = defaultMemoryBrakeSettings()
	}
	settings.memoryBrake.EngageByteCount = 42 * 1024 * 1024
	settings.memoryBrake.ReleaseByteCount = 38 * 1024 * 1024
	settings.BlockActionWindowMaxCount = 256
	settings.blockActionMaxIpCount = 16
	settings.blockActionMaxHostCount = 16
	settings.dnsLookupMaxAddrCount = 8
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
