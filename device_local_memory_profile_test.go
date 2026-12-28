package sdk

import (
	"reflect"
	"runtime/metrics"
	"testing"

	"github.com/urnetwork/connect"
)

// Freeze capacity/policy values, never pointer identities or asynchronously
// sampled usage, for exact platform-profile parity.
func lowMemorySettingsSnapshot(settings *DeviceLocalSettings) []int64 {
	send, receive, webRtc := settings.SendBufferSettings, settings.ReceiveBufferSettings, settings.WebRtcSettings
	return []int64{
		settings.MemoryTargetByteCount, int64(settings.SequenceBufferSize),
		int64(send.SequenceBufferSize), int64(send.AckBufferSize), send.ResendQueueMaxByteCount,
		send.ResendQueueBudget.TotalByteCount(), int64(receive.SequenceBufferSize),
		int64(receive.H1SequenceBufferSize), receive.SequenceBufferByteCount, receive.H1SequenceBufferByteCount,
		int64(receive.AdvertisedReceiveWindowBudgetScaleNumerator), int64(receive.AdvertisedReceiveWindowBudgetScaleDenominator),
		receive.ReceiveQueueBudget.TotalByteCount(), receive.PackQueueBudget.TotalByteCount(),
		webRtc.ReceiveBufferSize, webRtc.MemoryBudget.TotalByteCount(),
	}
}

func TestDefaultDeviceLocalSettingsWithMemoryTargetParity(t *testing.T) {
	const target = 64 * 1024 * 1024
	type limits struct {
		targetBytes  int64
		resendBytes  int64
		receiveBytes int64
		peerCount    int
	}
	readLimits := func(settings *DeviceLocalSettings) limits {
		return limits{
			targetBytes:  settings.MemoryTargetByteCount,
			resendBytes:  settings.SendBufferSettings.ResendQueueMaxByteCount,
			receiveBytes: settings.ReceiveBufferSettings.ReceiveQueueMaxByteCount,
			peerCount:    settings.WebRtcSettings.MaxPeerConnectionCount,
		}
	}

	t.Run("constructors", func(t *testing.T) {
		fixture := testingAuthClientShapeSpace(t)
		device, err := NewDeviceLocalWithMemoryTarget(
			fixture.networkSpace, fixture.initialJwt, "memory-target", "test", "0", fixture.instanceId, false, nil, target,
		)
		if err != nil {
			t.Fatal(err)
		}
		want := readLimits(device.settings)
		testingCloseAndJoin(t, "memory-target device", device)

		settings := DefaultDeviceLocalSettingsWithMemoryTarget(target)
		settings.ForwardStateDir = t.TempDir()
		settings.DisableLogging = true
		configured, err := NewDeviceLocalWithForwardKeyStore(
			fixture.networkSpace, fixture.initialJwt, "memory-target", "test", "0", fixture.instanceId, settings, nil,
		)
		if err != nil {
			t.Fatal(err)
		}
		defer testingCloseAndJoin(t, "settings-based device", configured)
		if got := readLimits(configured.settings); got != want {
			t.Fatalf("settings-based device limits = %+v, memory-target device limits = %+v", got, want)
		}
	})

	t.Run("android", func(t *testing.T) {
		seeded := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(target, "android")
		overridden := defaultDeviceLocalSettingsForPlatform("android")
		overridden.MemoryTargetByteCount = target
		for _, settings := range []*DeviceLocalSettings{seeded, overridden} {
			memory := newDeviceLocalTransferMemoryForPlatform(settings, true)
			configureDeviceLocalClientMemoryForPlatform(settings, memory, true)
		}
		got, fallback := readLimits(seeded), readLimits(overridden)
		if got.targetBytes != target || got.resendBytes <= fallback.resendBytes ||
			got.receiveBytes <= fallback.receiveBytes || got.peerCount <= fallback.peerCount {
			t.Fatalf("Android 64 MiB limits = %+v, defaults rescaled after setting the target = %+v", got, fallback)
		}
	})
}

// iOS and explicit hosted low settings have one target; Android's default and
// explicit 64-MiB override preserve their existing calibration.
func TestLowMemoryProfileDefaultsAndAndroid64RemainDistinct(t *testing.T) {
	ios := defaultDeviceLocalSettingsForPlatform("ios")
	hosted := DefaultLowMemoryDeviceLocalSettings()
	if LowMemoryDeviceTargetByteCount != 32*1024*1024 ||
		!ios.LowMemoryProfile || !hosted.LowMemoryProfile ||
		!reflect.DeepEqual(lowMemorySettingsSnapshot(ios), lowMemorySettingsSnapshot(hosted)) {
		t.Fatal("iOS and hosted low defaults diverged")
	}
	android := defaultDeviceLocalSettingsForPlatform("android")
	if android.MemoryTargetByteCount != mobileSteadyMemoryTargetByteCount || !android.LowMemoryProfile {
		t.Fatal("Android default/calibration changed")
	}
	android.MemoryTargetByteCount = 64 * 1024 * 1024
	for _, goos := range []string{"linux", "darwin", "windows"} {
		legacy := defaultDeviceLocalSettingsForPlatform(goos)
		if legacy.LowMemoryProfile || legacy.MemoryTargetByteCount != defaultDeviceLocalMemoryTargetByteCount {
			t.Fatalf("%s desktop default silently opted into low policy", goos)
		}
	}
	fixture := testingAuthClientShapeSpace(t)
	for _, settings := range []*DeviceLocalSettings{ios, hosted, android} {
		settings.HostedIncompatible = true
		settings.AllowProvider = false
		settings.DisableLogging = true
	}
	iosDevice := newSettingsOwnershipDevice(t, fixture, ios, true)
	hostedDevice := newSettingsOwnershipDevice(t, fixture, hosted, false)
	androidDevice := newSettingsOwnershipDevice(t, fixture, android, true)
	// iOS is the shared low profile with its own policy on top (its dial
	// ledger and runtime reserve, applyIosDeviceLocalSettings): the shared
	// profile with that policy builds the same queues
	iosPolicyHosted := DefaultLowMemoryDeviceLocalSettings()
	applyIosDeviceLocalSettings(iosPolicyHosted)
	iosPolicyHosted.HostedIncompatible = true
	iosPolicyHosted.AllowProvider = false
	iosPolicyHosted.DisableLogging = true
	iosPolicyHostedDevice := newSettingsOwnershipDevice(t, fixture, iosPolicyHosted, false)
	if !reflect.DeepEqual(lowMemorySettingsSnapshot(iosDevice.settings), lowMemorySettingsSnapshot(iosPolicyHostedDevice.settings)) {
		t.Fatal("actual iOS and hosted device queue policies diverged")
	}
	for _, device := range []*DeviceLocal{iosDevice, hostedDevice, androidDevice} {
		memory := device.transferMemory
		_, clientShare, _, providerShare := deviceMemoryShares(device.settings)
		// the iOS dial ledger comes out of the root, beside it
		dialByteCount := ByteCount(0)
		if dial := memory.dialBudget(); dial != nil {
			dialByteCount = dial.TotalByteCount()
		}
		// and the flows' ledger beside it
		flowByteCount := ByteCount(0)
		if flows := memory.flowBudget(); flows != nil {
			flowByteCount = flows.TotalByteCount()
		}
		if memory == nil || memory.root.TotalByteCount()+dialByteCount+flowByteCount != clientShare+providerShare ||
			memory.client.Parent() != memory.root || memory.provider.Parent() != memory.root ||
			memory.nat.Parent() != memory.root ||
			device.settings.ReceiveBufferSettings.PackQueueBudget.Parent() != memory.client ||
			!device.settings.SendBufferSettings.ResendQueueRetainedByteAccounting ||
			!device.settings.ReceiveBufferSettings.ReceiveQueueRetainedByteAccounting {
			t.Fatal("profile lost the shared retained-byte ownership topology")
		}
		if providerShare != 0 || memory.client.TotalByteCount() != clientShare+providerShare {
			t.Fatal("provider-disabled capacity did not fold into the client")
		}
		if got := device.platformTransportBudget.Stats().TotalByteCount; got != device.settings.MemoryTargetByteCount/4 {
			t.Fatalf("carrier budget = %d", got)
		}
	}
	if iosDevice.memorySampler == nil || androidDevice.memorySampler == nil ||
		hostedDevice.memorySampler != nil || hostedDevice.mobilePacketPressure != nil {
		t.Fatal("per-device profile changed actual-platform sampling/packet pressure selection")
	}
	if androidDevice.settings.ReceiveBufferSettings.H1SequenceBufferSize != 512 ||
		hostedDevice.settings.ReceiveBufferSettings.H1SequenceBufferSize != 256 ||
		androidDevice.settings.ReceiveBufferSettings.PackQueueBudget.TotalByteCount() <=
			hostedDevice.settings.ReceiveBufferSettings.PackQueueBudget.TotalByteCount() {
		t.Fatal("Android64 lost its existing larger scaled handoff capacity")
	}
}

// The iOS packet tunnel's device at the 32 MiB target its extension passes
// NewDeviceLocalWithMemoryTarget (apple TunnelDeviceMemoryTarget.iosByteCount)
// inside the same 32 MiB Go soft limit: 32/32 (owner 2026-12-17, back from
// 28/32), with the iOS memory policy kept (the 14-MiB runtime reserve, the
// footprint brake) and every platform's 1-MiB connect ledger (a thirty-second
// of the target), providing off as in the MEMSTEADY
// sessions. Every share, budget and depth the target sizes, as literal
// receipts. The ledger is the soft limit less the reserve, 18 MiB; the
// windows, the receive backing and its depth are the 32 MiB profile's.
func TestLowMemoryProfileIos32PacketTunnelSizing(t *testing.T) {
	if iosPacketTunnelMemoryTargetByteCount != 32*1024*1024 {
		t.Fatalf("the iOS packet tunnel's target is %d, want 32 MiB (32/32)", iosPacketTunnelMemoryTargetByteCount)
	}
	lowMemoryProfileIosPacketTunnelSizing(t, iosPacketTunnelMemoryTargetByteCount, []lowMemoryProfileReceipt{
		// shares of the target (2/20 dns, 9/20 client, 4/20 provider, 5/20
		// carriers), the runtime reserve taken out of the first three: all
		// 14 MiB of it, the target meeting the 32-MiB soft limit
		{"dns share", 1398101},
		// the connect ledger, 1 MiB, a thirty-second of the target, and the
		// flows' ledger, 512 KiB, a sixty-fourth, come out of the root
		{"transfer root", 7514793},
		{"client parent, providing off", 9087657},
		{"carrier budget", 8388608},
		// the receive leaf: logical credit, its retained-byte backing, and the wire units
		{"receive leaf, logical (head)", 2097152},
		{"receive leaf, physical", 7340032},
		{"advertised numerator", 2},
		{"advertised denominator", 7},
		{"per-sequence logical ceiling", 2796202},
		{"pack handoff", 2097152},
		{"H1 receive depth", 256},
		{"H1 receive slot bytes", 174762},
		{"receive sequence depth", 21},
		// the send side
		// 3/7 of the client and provider shares, whole, as main sized it; it
		// follows the root's live limit (deviceLocalResendBudgetWithParent)
		{"resend budget", 3894710},
		{"send sequence buffers", 21},
		{"ack buffers", 85},
		{"unreliable flight bytes", 174762},
		{"p2p budget", 1048576},
		// the tunnel nat share, 512 KiB, less an open, at 448 bytes a flow
		{"tunnel nat flows", 1169},
		// what the ledger holds beside the 14-MiB runtime reserve
		{"ledger", 18 * 1024 * 1024},
	}, lowMemoryProfileIosWindows{quality: 5, speed: 1, limited: 2, h1Lanes: 10})
}

// The iOS packet tunnel's device at the 28 MiB target it had from 2026-12-15
// to 2026-12-17 (28/32), which the receive backing still opens at, providing
// off as in the MEMSTEADY sessions. The consumer RX keeps the 7/2 retained
// backing of the 32 MiB profile: before, backing began at 32 MiB, and 28 fell
// back to the unbacked leaf (1,908,408 physical bytes) at H1 depth 74, below
// the 85 that failed strict zero-loss on 2026-11-11.
func TestLowMemoryProfileIos28PacketTunnelSizing(t *testing.T) {
	lowMemoryProfileIosPacketTunnelSizing(t, 28*1024*1024, []lowMemoryProfileReceipt{
		// shares of the target (2/20 dns, 9/20 client, 4/20 provider, 5/20
		// carriers), the runtime reserve taken out of the first three: 14 MiB
		// against the 32-MiB soft limit, 10 of them from the 28-MiB target
		{"dns share", 1537910},
		// the connect ledger, 0.875 MiB, a thirty-second of the target, and
		// the flows' ledger, 448 KiB, a sixty-fourth, come out of the root
		{"transfer root", 8620166},
		{"client parent, providing off", 9996422},
		{"carrier budget", 7340032},
		// the receive leaf: logical credit, its retained-byte backing, and the wire units
		{"receive leaf, logical (head)", 1835008},
		{"receive leaf, physical", 6422528},
		{"advertised numerator", 2},
		{"advertised denominator", 7},
		{"per-sequence logical ceiling", 2446677},
		{"pack handoff", 1835008},
		{"H1 receive depth", 224},
		{"H1 receive slot bytes", 152917},
		{"receive sequence depth", 18},
		// the send side
		// 3/7 of the client and provider shares, whole
		{"resend budget", 4284180},
		{"send sequence buffers", 18},
		{"ack buffers", 74},
		{"unreliable flight bytes", 152917},
		{"p2p budget", 1048576},
		// the tunnel nat share, 448 KiB, less an open, at 448 bytes a flow
		{"tunnel nat flows", 1022},
		{"ledger", 18 * 1024 * 1024},
	}, lowMemoryProfileIosWindows{quality: 4, speed: 1, limited: 2, h1Lanes: 9})
}

type lowMemoryProfileReceipt struct {
	name string
	want int64
}

type lowMemoryProfileIosWindows struct {
	quality, speed, limited int
	// the logical lanes an explicit H1 window client asks for, 8T/24
	h1Lanes int
}

// Builds the iOS packet tunnel's device through the iOS constructor at the
// target and checks each receipt by name, the windows Auto keeps and an
// explicit H1 window client.
func lowMemoryProfileIosPacketTunnelSizing(
	t *testing.T,
	target ByteCount,
	receipts []lowMemoryProfileReceipt,
	windows lowMemoryProfileIosWindows,
) {
	t.Helper()
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(target, "ios")
	if !settings.LowMemoryProfile || settings.MemoryTargetByteCount != target || !settings.AllowProvider {
		t.Fatal("the iOS constructor did not select the low profile at its explicit target")
	}
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	if device.provider != nil {
		device.provider.platformTransport.Close()
	}
	settings = device.settings
	send, receive := settings.SendBufferSettings, settings.ReceiveBufferSettings
	memory := device.transferMemory
	if memory == nil {
		t.Fatal("the iOS device has no transfer root")
	}
	numerator, denominator := privateH1RetainedScale(receive)
	got := map[string]int64{
		"dns share":                    device.dnsMemoryTarget.Capacity(),
		"transfer root":                memory.root.TotalByteCount(),
		"client parent, providing off": memory.client.TotalByteCount(),
		"carrier budget":               device.platformTransportBudget.Stats().TotalByteCount,
		"receive leaf, logical (head)": receive.ReceiveHeadRecoveryBudget.TotalByteCount(),
		"receive leaf, physical":       receive.ReceiveQueueBudget.TotalByteCount(),
		"advertised numerator":         int64(numerator),
		"advertised denominator":       int64(denominator),
		"per-sequence logical ceiling": receive.ReceiveQueueMaxByteCount,
		"pack handoff":                 receive.PackQueueBudget.TotalByteCount(),
		"H1 receive depth":             int64(receive.H1SequenceBufferSize),
		"H1 receive slot bytes":        receive.H1SequenceBufferByteCount,
		"receive sequence depth":       int64(receive.SequenceBufferSize),
		"resend budget":                send.ResendQueueBudget.TotalByteCount(),
		"send sequence buffers":        int64(send.SequenceBufferSize),
		"ack buffers":                  int64(send.AckBufferSize),
		"unreliable flight bytes":      send.UnreliableMaximumFlightByteCount,
		"p2p budget":                   settings.WebRtcSettings.MemoryBudget.TotalByteCount(),
		"tunnel nat flows":             int64(device.tunnelNat.MaxFlowCount()),
		// the dns share, the root, the dial ledger beside it and the carriers,
		// to the byte or two the shares round down
		"ledger": runtimeReserveTestLedgerByteCount(device),
	}
	for _, receipt := range receipts {
		value, ok := got[receipt.name]
		if !ok {
			t.Fatalf("no receipt %q", receipt.name)
		}
		if receipt.name == "ledger" {
			if value < receipt.want-4 || receipt.want < value {
				t.Errorf("ledger = %d, want %d less a byte or two of rounding", value, receipt.want)
			}
			continue
		}
		if value != receipt.want {
			t.Errorf("%s = %d, want %d", receipt.name, value, receipt.want)
		}
	}

	// the windows Auto keeps: quality 4T/24, speed T/24, limited half the larger
	multiClientSettings := connect.DefaultMultiClientSettings()
	applyMobileLowMemoryMultiClientSettingsForPlatform(multiClientSettings, target, true)
	applyMobileLimitedWindowSettingsForPlatform(multiClientSettings,
		settings.lowMemoryLimitedWindowSizeMax, settings.lowMemoryLimitedWindowSizeFraction, target, true)
	quality := multiClientSettings.WindowSizes[connect.WindowTypeQuality]
	speed := multiClientSettings.WindowSizes[connect.WindowTypeSpeed]
	limited := int(multiClientSettings.LimitedWindowSizeFraction * float64(max(quality.WindowSizeMax, speed.WindowSizeMax)))
	if quality.WindowSizeMax != windows.quality || quality.WindowSizeHardMax != windows.quality ||
		speed.WindowSizeMax != windows.speed || limited != windows.limited {
		t.Errorf("windows quality %d (hard %d), speed %d, limited %d, want %d, %d, %d",
			quality.WindowSizeMax, quality.WindowSizeHardMax, speed.WindowSizeMax, limited,
			windows.quality, windows.speed, windows.limited)
	}

	// an explicit H1 window client asks for 8T/24 logical lanes and keeps the backed depth
	device.SetTransportSettings(&TransportSettings{Mode: TransportModeH1})
	upgrade := connect.DefaultUpgradeMuxSettings()
	upgrade.Dns = nil
	device.SetUpgradeMuxSettings(upgrade)
	device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})
	device.stateLock.Lock()
	generator := device.apiMultiClientGenerator
	device.stateLock.Unlock()
	if generator == nil {
		t.Fatal("the iOS device built no window settings factory")
	}
	window := generator.NewClientSettings()
	if window.SendBufferSettings.LogicalDataLaneCount != windows.h1Lanes ||
		window.ReceiveBufferSettings.H1SequenceBufferSize != receive.H1SequenceBufferSize ||
		window.ReceiveBufferSettings.ReceiveQueueBudget != receive.ReceiveQueueBudget {
		t.Errorf("H1 window client: lanes %d, H1 depth %d, shared RX %t, want %d, %d, true",
			window.SendBufferSettings.LogicalDataLaneCount, window.ReceiveBufferSettings.H1SequenceBufferSize,
			window.ReceiveBufferSettings.ReceiveQueueBudget == receive.ReceiveQueueBudget,
			windows.h1Lanes, receive.H1SequenceBufferSize)
	}
	device.SetConnectLocation(nil)
	privateH1RetainedSizingClose(t, device)
}

// The actual destination/reconnect factory must use the selected owner policy,
// not runtime.GOOS. Caller-selected performance profiles still reach the owner.
func TestLowMemoryProfileDestinationGenerationsAndCustomProfile(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.HostedIncompatible = true
	settings.AllowProvider = false
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, fixture, settings, false)
	device.SetTransportSettings(&TransportSettings{Mode: TransportModeH1})
	profile := &PerformanceProfile{
		WindowType:  WindowTypeSpeed,
		WindowSize:  &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 2, WindowSizeHardMax: 2, WindowSizeReconnectScale: 1},
		AllowDirect: true,
	}
	device.SetPerformanceProfile(profile)
	want := clonePerformanceProfile(profile)
	want.AllowDirect = false
	if !reflect.DeepEqual(device.GetPerformanceProfile(), want) || !profile.AllowDirect {
		t.Fatal("low profile replaced caller performance settings or hosted direct restriction")
	}
	upgrade := connect.DefaultUpgradeMuxSettings()
	upgrade.Dns = nil
	device.SetUpgradeMuxSettings(upgrade)
	var previous *connect.ApiMultiClientGenerator
	for range 2 {
		device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})
		device.stateLock.Lock()
		generator := device.apiMultiClientGenerator
		device.stateLock.Unlock()
		if generator == nil || generator == previous {
			t.Fatal("real destination factory did not create a fresh generation")
		}
		client := generator.NewClientSettings()
		if client.ReceiveBufferSettings.PackQueueBudget != device.settings.ReceiveBufferSettings.PackQueueBudget ||
			client.SendBufferSettings.ResendQueueBudget != device.settings.SendBufferSettings.ResendQueueBudget ||
			!client.SendBufferSettings.ResendQueueRetainedByteAccounting ||
			!client.ReceiveBufferSettings.ReceiveQueueRetainedByteAccounting ||
			client.ReceiveBufferSettings.H1SequenceBufferSize != 256 ||
			client.ReceiveBufferSettings.AdvertisedReceiveWindowBudgetScaleNumerator != 2 || client.ReceiveBufferSettings.AdvertisedReceiveWindowBudgetScaleDenominator != 7 ||
			client.SendBufferSettings.LogicalDataLaneCount != 10 {
			t.Fatal("reconnect factory escaped its low-profile owner policy")
		}
		if !reflect.DeepEqual(device.GetPerformanceProfile(), want) {
			t.Fatal("reconnect discarded the custom profile")
		}
		previous = generator
		device.SetConnectLocation(nil)
	}
}

// Provider carriers use the same profile as destination carriers, including
// on a non-mobile host; this leaves the current H3 window policy unchanged.
func TestLowMemoryProfileProviderCarrierAndWindowParity(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, fixture, settings, false)
	if device.provider == nil {
		t.Fatal("provider-capable fixture did not create its actual provider")
	}
	device.provider.platformTransport.Close()
	provider := device.provider.platformTransportSettings
	want := newDeviceLocalPlatformTransportSettingsForProfile(settings.MemoryTargetByteCount,
		device.platformTransportBudget, nil, "", "", true, nil)
	if provider.PlatformTransportBudget != device.platformTransportBudget ||
		provider.H1AckPriorityBufferSize != want.H1AckPriorityBufferSize ||
		provider.H3BudgetByteCount != want.H3BudgetByteCount ||
		provider.H3MaxStreamReceiveWindowByteCount != want.H3MaxStreamReceiveWindowByteCount ||
		provider.H3MaxConnectionReceiveWindowByteCount != want.H3MaxConnectionReceiveWindowByteCount {
		t.Fatal("provider carrier used a different low-memory policy")
	}
	iosWindow, serverWindow := connect.DefaultMultiClientSettings(), connect.DefaultMultiClientSettings()
	applyMobileLowMemoryMultiClientSettingsForPlatform(iosWindow, LowMemoryDeviceTargetByteCount, true)
	applyMobileLowMemoryMultiClientSettingsForPlatform(serverWindow, device.settings.MemoryTargetByteCount, device.settings.LowMemoryProfile)
	if !reflect.DeepEqual(iosWindow.WindowSizes, serverWindow.WindowSizes) ||
		serverWindow.WindowSizes[connect.WindowTypeQuality].WindowSizeMin != 5 ||
		serverWindow.WindowSizes[connect.WindowTypeSpeed].WindowSizeMin != 1 ||
		!serverWindow.StrictWindowSizeHardMax || serverWindow.StandingReserve ||
		serverWindow.PacketGroupMaxPacketCount != 16 || serverWindow.PacketGroupMaxByteCount != 24*1024 {
		t.Fatal("shared profile changed the existing calibrated topology")
	}
}

// Host low devices own only admission budgets; process Go pacing and all
// allocator free-list capacities must survive construction and joined close.
func TestLowMemoryProfileLeavesHostProcessLimitsUnchanged(t *testing.T) {
	readRuntime := func() []uint64 {
		samples := []metrics.Sample{{Name: "/gc/gomemlimit:bytes"}, {Name: "/gc/gogc:percent"}}
		metrics.Read(samples)
		return []uint64{samples[0].Value.Uint64(), samples[1].Value.Uint64()}
	}
	poolCapacities := func() map[int]int {
		values := map[int]int{}
		for _, stats := range connect.GetMessagePoolClassStats() {
			values[stats.Size] = stats.Capacity
		}
		return values
	}
	beforeRuntime, beforePools, beforeBudget := readRuntime(), poolCapacities(), connect.MemoryBudget()
	settings := DefaultLowMemoryDeviceLocalSettings()
	assertDeviceLocalSettingsOwnerIndependence(t, settings, false)
	if !reflect.DeepEqual(beforeRuntime, readRuntime()) ||
		!reflect.DeepEqual(beforePools, poolCapacities()) || beforeBudget != connect.MemoryBudget() {
		t.Fatal("per-device low profile changed process-owned limits")
	}
}

// Cloning is deliberately not defaulting/auth installation. Explicit lower
// caller caps and callbacks retain their identity until the existing client
// boundary applies its own documented defaults.
func TestLowMemoryProfileCloneAndConfiguredTargetCompatibility(t *testing.T) {
	partial := &connect.ClientSettings{}
	cloned := cloneDeviceClientSettings(partial)
	if !reflect.DeepEqual(partial, cloned) || cloneDeviceClientSettings(nil) != nil {
		t.Fatal("clone-only boundary installed defaults or callbacks")
	}
	fixture := testingAuthClientShapeSpace(t)
	for _, target := range []int64{0, 48 * 1024 * 1024} {
		settings := DefaultLowMemoryDeviceLocalSettings()
		settings.MemoryTargetByteCount = target
		settings.HostedIncompatible = true
		settings.AllowProvider = false
		settings.DisableLogging = true
		settings.SendBufferSettings.SequenceBufferSize = 3
		device := newSettingsOwnershipDevice(t, fixture, settings, false)
		if device.MemoryUsed().TargetByteCount != target || device.settings.SendBufferSettings.SequenceBufferSize != 3 {
			t.Fatal("low constructor discarded a configured target or smaller caller cap")
		}
		if (device.transferMemory == nil) != (target == 0) {
			t.Fatal("zero target no longer preserves legacy opt-out")
		}
	}
}
