package sdk

import (
	"context"
	"errors"
	"math"
	"net"
	"runtime/debug"
	"testing"

	"github.com/urnetwork/connect"
)

// pinIosGcPacing pins the gc pacing to the ios setting for the duration of
// a memory measurement test: the sdk init sets gogc per-GOOS, and the
// (darwin) test host would otherwise measure desktop pacing, not the
// constrained-mobile configuration the regression ceilings guard. Keep the
// value in sync with the ios case of the sdk init.
func pinIosGcPacing(t *testing.T) {
	prev := debug.SetGCPercent(10)
	t.Cleanup(func() {
		debug.SetGCPercent(prev)
	})
}

// TestDeviceLocalSettingsMemoryTarget verifies the per-device memory target
// sizes the memory-dominant device defaults (see
// `DeviceLocalSettings.MemoryTargetByteCount`).
func TestDeviceLocalSettingsMemoryTarget(t *testing.T) {
	// the process budget scales the per-sequence caps; the target-derived
	// values are independent of it
	connect.SetMemoryBudget(24 * 1024 * 1024)
	defer connect.SetMemoryBudget(0)

	settings := DefaultDeviceLocalSettings()
	connect.AssertEqual(t, settings.MemoryTargetByteCount, connect.ByteCount(defaultDeviceLocalMemoryTargetByteCount))
	// one slot per 16 KiB of the client share (9/20 of the target),
	// capped at the unscaled default
	connect.AssertEqual(t, settings.SequenceBufferSize, 256)
	connect.AssertEqual(t, settings.ClientSettings.SendBufferSize, 256)
	connect.AssertEqual(t, settings.ClientSettings.SendBufferSettings.SequenceBufferSize, 256)
	// the per-sequence caps still scale from the process budget: 24/64 of 2 MiB
	connect.AssertEqual(t, settings.ClientSettings.SendBufferSettings.ResendQueueMaxByteCount, connect.ByteCount(768*1024))

	// the shared transfer queue budget pair is 3:4 of the client share. The
	// separate quarter-target carrier share keeps transport reservations from
	// escaping the DeviceLocal target.
	sendBudget := settings.ClientSettings.SendBufferSettings.ResendQueueBudget
	receiveBudget := settings.ClientSettings.ReceiveBufferSettings.ReceiveQueueBudget
	if sendBudget == nil || receiveBudget == nil {
		t.Fatalf("expected device transfer queue budgets to be set")
	}
	clientShare := connect.ByteCount(defaultDeviceLocalMemoryTargetByteCount) * deviceMemoryRatioClient / deviceMemoryRatioParts
	connect.AssertEqual(t, sendBudget.TotalByteCount(), clientShare*3/7)
	connect.AssertEqual(t, receiveBudget.TotalByteCount(), clientShare*4/7)
	// p2p admits against a DEDICATED budget, NOT the shared receive queue: a
	// shared budget let active transfer starve every peer-connection setup,
	// pinning peers on the WAN relay (PACKETRESEARCH1 §17). The dedicated
	// budget + phone-sized SCTP buffer must admit the mobile peer-count floor.
	webRtcBudget := settings.ClientSettings.WebRtcSettings.MemoryBudget
	if webRtcBudget == nil {
		t.Fatalf("expected a dedicated p2p webRtc budget")
	}
	if webRtcBudget == receiveBudget {
		t.Fatalf("p2p budget must not be the shared receive queue budget (starvation regression)")
	}
	connect.AssertEqual(t, webRtcBudget.TotalByteCount(), clientShare/8)
	connect.AssertEqual(t, settings.ClientSettings.WebRtcSettings.ReceiveBufferSize, deviceLocalP2pReceiveBufferByteCount)
	connect.AssertEqual(t, settings.ClientSettings.WebRtcSettings.UseEgressOnlyIceInterfaces, true)
	if webRtcBudget.TotalByteCount() < deviceLocalP2pMinPeerConnectionCount*settings.ClientSettings.WebRtcSettings.ReceiveBufferSize {
		t.Fatalf("p2p budget %d too small to admit %d peer connections of %d",
			webRtcBudget.TotalByteCount(),
			deviceLocalP2pMinPeerConnectionCount,
			settings.ClientSettings.WebRtcSettings.ReceiveBufferSize)
	}
	providerWebRtcBudget := deviceLocalWebRtcBudget(
		connect.ByteCount(defaultDeviceLocalMemoryTargetByteCount) *
			deviceMemoryRatioProvider / deviceMemoryRatioParts,
	)
	connect.AssertEqual(
		t,
		providerWebRtcBudget.TotalByteCount(),
		connect.ByteCount(deviceLocalP2pMinPeerConnectionCount)*deviceLocalP2pReceiveBufferByteCount,
	)

	// Public destinations keep the shared many-peer budget and 128 KiB
	// receive window. A trusted fixed network-peer destination gets its own
	// two-connection budget and the measured 512 KiB high-throughput window, so
	// it cannot consume or enlarge the public window pool.
	publicReceiveBuffer, publicWebRtcBudget := deviceLocalDestinationWebRtcSettings(
		settings.ClientSettings.WebRtcSettings,
		false,
	)
	connect.AssertEqual(t, publicReceiveBuffer, deviceLocalP2pReceiveBufferByteCount)
	if publicWebRtcBudget != webRtcBudget {
		t.Fatal("public destination must retain the device-shared webRtc budget")
	}
	networkPeerReceiveBuffer, networkPeerWebRtcBudget := deviceLocalDestinationWebRtcSettings(
		settings.ClientSettings.WebRtcSettings,
		true,
	)
	connect.AssertEqual(
		t,
		networkPeerReceiveBuffer,
		deviceLocalNetworkPeerP2pReceiveBufferByteCount,
	)
	if networkPeerWebRtcBudget == nil || networkPeerWebRtcBudget == webRtcBudget {
		t.Fatal("network peer must own a destination-local webRtc budget")
	}
	connect.AssertEqual(
		t,
		networkPeerWebRtcBudget.TotalByteCount(),
		connect.ByteCount(deviceLocalNetworkPeerP2pConnectionCount)*networkPeerReceiveBuffer,
	)
	selectedSettings := connect.DefaultWebRtcSettings()
	selectedPeerId := connect.NewId()
	applyDeviceLocalDestinationWebRtcSettings(
		selectedSettings,
		true,
		&selectedPeerId,
		networkPeerReceiveBuffer,
		networkPeerWebRtcBudget,
	)
	connect.AssertEqual(t, selectedSettings.ReceiveBufferSize, networkPeerReceiveBuffer)
	connect.AssertEqual(t, selectedSettings.NetworkPeerReceiveBufferSize, networkPeerReceiveBuffer)
	if selectedSettings.MemoryBudget != networkPeerWebRtcBudget ||
		selectedSettings.NetworkPeerMemoryBudget != networkPeerWebRtcBudget {
		t.Fatal("selected peer fallback and network admission must share one hard budget")
	}
	if len(selectedSettings.InitialNetworkPeerIds) != 1 ||
		selectedSettings.InitialNetworkPeerIds[0] != selectedPeerId {
		t.Fatal("selected peer was not trusted before initial p2p setup")
	}
	// floor below the borrow cap
	if settings.ClientSettings.SendBufferSettings.ResendQueueMaxByteCount < settings.ClientSettings.SendBufferSettings.ResendQueueMinByteCount {
		t.Errorf("send floor above the borrow cap")
	}

	// two devices get independent pools
	other := DefaultDeviceLocalSettings()
	if other.ClientSettings.SendBufferSettings.ResendQueueBudget == sendBudget {
		t.Errorf("expected per-device budgets, got a shared pool across devices")
	}

	// a zero target falls back to the process-budget scaled sizing:
	// 24/64 of the unscaled 6 MiB send / 8 MiB receive pools and channel depth
	zeroSendBudget, zeroReceiveBudget := deviceLocalTransferBudgets(connect.DefaultSendBufferSettings(), 0)
	connect.AssertEqual(t, zeroSendBudget.TotalByteCount(), connect.ByteCount(2304*1024))
	connect.AssertEqual(t, zeroReceiveBudget.TotalByteCount(), connect.ByteCount(3*1024*1024))
	connect.AssertEqual(t, deviceLocalSequenceBufferSize(0), 96)
}

// TestDeviceLocalPlatformTransportBudgetOwnership proves that every carrier
// inside one DeviceLocal shares its quarter-target budget while unrelated
// DeviceLocals receive different admission state. This is the regression for
// hosted proxy devices exhausting the process-global sixteen-carrier cap.
func TestDeviceLocalPlatformTransportBudgetOwnership(t *testing.T) {
	target := ByteCount(24 * 1024 * 1024)
	firstBudget := connect.NewPlatformTransportBudgetForMemoryTarget(target)
	firstWindow := newDeviceLocalPlatformTransportSettings(target, firstBudget, nil, "", "")
	firstProvider := newDeviceLocalPlatformTransportSettings(target, firstBudget, nil, "", "")
	secondBudget := connect.NewPlatformTransportBudgetForMemoryTarget(target)
	secondWindow := newDeviceLocalPlatformTransportSettings(target, secondBudget, nil, "", "")

	if firstWindow.PlatformTransportBudget != firstProvider.PlatformTransportBudget {
		t.Fatal("one DeviceLocal did not share its budget across window and provider carriers")
	}
	if firstWindow.PlatformTransportBudget == secondWindow.PlatformTransportBudget {
		t.Fatal("unrelated DeviceLocals shared one platform transport budget")
	}
	settings := DefaultDeviceLocalSettings()
	settings.MemoryTargetByteCount = target
	_, _, platformTransportShare, _ := deviceMemoryShares(settings)
	if got := firstBudget.Stats().TotalByteCount; got != platformTransportShare {
		t.Fatalf("platform carrier budget = %d, want target share %d", got, platformTransportShare)
	}
	if workingSet := firstWindow.H1MemoryReservationByteCount() + firstWindow.H3BudgetByteCount; firstBudget.Stats().TotalByteCount < workingSet {
		t.Fatalf("platform carrier budget cannot fit Auto H1+H3 working set %d", workingSet)
	}
}

// Actual profile construction supplies the priority lane and complete graph
// claim without changing the per-device target or borrowing a process budget.
func TestDeviceLocalH1RetainedGraphProfileComposition(t *testing.T) {
	for _, c := range []struct {
		target           ByteCount
		priority, window int
		graph            connect.ByteCount
	}{
		{target: 32 * 1024 * 1024, priority: 10, window: 6, graph: 697592},
		{target: 64 * 1024 * 1024, priority: 21, window: 12, graph: 1004924},
	} {
		root := connect.NewPlatformTransportBudgetForMemoryTarget(c.target)
		settings := newDeviceLocalPlatformTransportSettingsForProfile(c.target, root, nil, "", "", true, nil)
		if settings.PlatformTransportBudget != root || settings.H1AckPriorityBufferSize != c.priority ||
			settings.TransportBufferSize != 32 || settings.H1MaxMessageByteCount != 16*1024 || settings.H1MemoryReservationByteCount() != c.graph {
			t.Fatalf("target=%d actual mobile H1 graph/priority mismatch: base=%d graph=%d ack=%d", c.target, settings.H1BudgetByteCount, settings.H1MemoryReservationByteCount(), settings.H1AckPriorityBufferSize)
		}
		// Three persistent control paths and one make-before-break owner share
		// the same root with the normal public client window.
		if workingSet := connect.ByteCount(c.window+3+1) * c.graph; root.Stats().TotalByteCount < workingSet || root.Stats().TotalByteCount != c.target/4 {
			t.Fatalf("target=%d retained H1 working set=%d does not fit unchanged carrier root=%d", c.target, workingSet, root.Stats().TotalByteCount)
		}
	}
}

func TestDeviceLocalMemoryUsageIncludesCarrierPreemptionTelemetry(t *testing.T) {
	usage := &DeviceLocalMemoryUsage{}
	applyPlatformTransportMemoryUsage(usage, connect.PlatformTransportBudgetStats{
		TotalByteCount:     6 * 1024 * 1024,
		UsedByteCount:      4 * 1024 * 1024,
		MaxTransportCount:  16,
		UsedTransportCount: 16,
		PendingH1ByteCount: 512 * 1024,
		PendingH1Count:     1,
		PreemptedH3Count:   23,
	})
	if usage.PlatformTransportBudgetByteCount != 6*1024*1024 ||
		usage.PlatformTransportUsedByteCount != 4*1024*1024 ||
		usage.PlatformTransportMaxCount != 16 ||
		usage.PlatformTransportUsedCount != 16 ||
		usage.PlatformTransportPendingH1Bytes != 512*1024 ||
		usage.PlatformTransportPendingH1Count != 1 ||
		usage.PlatformTransportPreemptedH3Count != 23 {
		t.Fatalf("platform carrier memory telemetry = %+v", usage)
	}
}

// Handoff state comes from the budget sample, not a process-wide policy flag;
// a new/reset sample overwrites every gauge instead of accumulating history.
func TestDeviceLocalMemoryUsageIncludesPrivateHandoffSnapshot(t *testing.T) {
	usage := &DeviceLocalMemoryUsage{}
	applyPlatformTransportMemoryUsage(usage, connect.PlatformTransportBudgetStats{
		PendingH1Count: 2, PendingH1ByteCount: 512 * 1024,
		PendingHandoffCount: 3, ActiveHandoffCount: 1,
		ActiveHandoffByteCount: 256 * 1024, ActiveHandoffTransportCount: 1,
		ReservedByteCount: 768 * 1024, ReleasedByteCount: 256 * 1024,
		ActiveHandoffID: 17, ActiveHandoffFromClass: "h1", ActiveHandoffToClass: "h3_explicit",
		ActiveHandoffH1ByteCount: 256 * 1024,
	})
	if usage.PlatformTransportPendingH1Count != 2 ||
		usage.PlatformTransportPendingHandoffCount != 3 ||
		usage.PlatformTransportActiveHandoffCount != 1 ||
		usage.PlatformTransportHandoffByteCount != 256*1024 ||
		usage.PlatformTransportHandoffCount != 1 ||
		usage.PlatformTransportReservedBytes != 768*1024 || usage.PlatformTransportReleasedBytes != 256*1024 ||
		usage.PlatformTransportHandoffID != 17 || usage.PlatformTransportHandoffFromClass != "h1" ||
		usage.PlatformTransportHandoffToClass != "h3_explicit" || usage.PlatformTransportHandoffH1ByteCount != 256*1024 {
		t.Fatalf("private handoff snapshot = %+v", usage)
	}
	applyPlatformTransportMemoryUsage(usage, connect.PlatformTransportBudgetStats{})
	if usage.PlatformTransportPendingHandoffCount != 0 ||
		usage.PlatformTransportActiveHandoffCount != 0 ||
		usage.PlatformTransportHandoffByteCount != 0 || usage.PlatformTransportHandoffCount != 0 ||
		usage.PlatformTransportReservedBytes != 0 || usage.PlatformTransportReleasedBytes != 0 ||
		usage.PlatformTransportHandoffID != 0 || usage.PlatformTransportHandoffFromClass != "" ||
		usage.PlatformTransportHandoffToClass != "" || usage.PlatformTransportHandoffH1ByteCount != 0 {
		t.Fatalf("reset retained handoff state: %+v", usage)
	}
}

func TestDeviceLocalMemoryUsageProviderWindowReadinessAndReset(t *testing.T) {
	usage := &DeviceLocalMemoryUsage{}
	for _, test := range []struct {
		name             string
		window           *connect.WindowExpandEvent
		known, satisfied bool
	}{
		{"missing", nil, false, false},
		{"unsatisfied", &connect.WindowExpandEvent{}, true, false},
		{"satisfied", &connect.WindowExpandEvent{MinSatisfied: true}, true, true},
		{"reset", nil, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			applyProviderWindowMemoryUsage(usage, test.window)
			if usage.ProviderWindowKnown != test.known || usage.ProviderWindowMinSatisfied != test.satisfied {
				t.Fatalf("readiness = known:%t satisfied:%t", usage.ProviderWindowKnown, usage.ProviderWindowMinSatisfied)
			}
		})
	}
}

// A headless provider's source identity must reach its QUIC packet endpoint,
// not only the TCP/UDP exit dialers. This reproduces the carrier omission that
// collapsed a thousand simulated miners onto one server rate-limit identity.
func TestDeviceLocalPlatformTransportCopiesProviderPacketConnFactory(t *testing.T) {
	called := 0
	dialContextSettings := &connect.DialContextSettings{
		PacketConnFactory: func(ctx context.Context) (net.PacketConn, error) {
			called++
			listenConfig := &net.ListenConfig{}
			return listenConfig.ListenPacket(ctx, "udp4", "127.0.0.1:0")
		},
	}
	settings := newDeviceLocalPlatformTransportSettings(
		24*1024*1024,
		connect.NewPlatformTransportBudgetForMemoryTarget(24*1024*1024),
		dialContextSettings,
		"",
		"127.0.1.7",
	)
	if settings.H3PacketConnFactory == nil {
		t.Fatal("provider packet endpoint was not copied into the H3 carrier")
	}
	packetConn, err := settings.H3PacketConnFactory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := packetConn.Close(); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("provider packet endpoint called %d times, want one", called)
	}
	if settings.DnsPumpHost != "127.0.1.7" {
		t.Fatalf("provider DNS pump host = %q, want rendered ingress", settings.DnsPumpHost)
	}
	ordinary := newDeviceLocalPlatformTransportSettings(
		24*1024*1024,
		connect.NewPlatformTransportBudgetForMemoryTarget(24*1024*1024),
		nil,
		"",
		"",
	)
	if ordinary.H3PacketConnFactory != nil {
		t.Fatal("ordinary device unexpectedly installed a custom H3 packet endpoint")
	}
	if ordinary.DnsPumpHost != connect.DefaultDnsPumpHost {
		t.Fatalf("ordinary DNS pump host = %q, want production default", ordinary.DnsPumpHost)
	}
}

func TestDeviceLocalMemorySizingDoesNotOverflowHostTarget(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.MemoryTargetByteCount = math.MaxInt64

	dnsShare, clientShare, platformTransportShare, providerShare := deviceMemoryShares(settings)
	target := ByteCount(math.MaxInt64)
	wantDns := target/deviceMemoryRatioParts*deviceMemoryRatioDns +
		target%deviceMemoryRatioParts*deviceMemoryRatioDns/deviceMemoryRatioParts
	wantClient := target/deviceMemoryRatioParts*deviceMemoryRatioClient +
		target%deviceMemoryRatioParts*deviceMemoryRatioClient/deviceMemoryRatioParts
	wantPlatformTransport := target/deviceMemoryRatioParts*deviceMemoryRatioPlatformTransport +
		target%deviceMemoryRatioParts*deviceMemoryRatioPlatformTransport/deviceMemoryRatioParts
	wantProvider := target/deviceMemoryRatioParts*deviceMemoryRatioProvider +
		target%deviceMemoryRatioParts*deviceMemoryRatioProvider/deviceMemoryRatioParts
	connect.AssertEqual(t, dnsShare, wantDns)
	connect.AssertEqual(t, clientShare, wantClient)
	connect.AssertEqual(t, platformTransportShare, wantPlatformTransport)
	connect.AssertEqual(t, providerShare, wantProvider)
	if dnsShare <= 0 || clientShare <= 0 || platformTransportShare <= 0 || providerShare <= 0 {
		t.Fatalf(
			"overflowed shares dns=%d client=%d transport=%d provider=%d",
			dnsShare,
			clientShare,
			platformTransportShare,
			providerShare,
		)
	}

	if got := deviceLocalSequenceBufferSize(clientShare); got != 256 {
		t.Fatalf("large-target sequence depth = %d, want capped 256", got)
	}

	resendBudget, receiveBudget := deviceLocalTransferBudgets(connect.DefaultSendBufferSettings(), clientShare)
	wantResend := clientShare/7*3 + clientShare%7*3/7
	wantReceive := clientShare/7*4 + clientShare%7*4/7
	connect.AssertEqual(t, resendBudget.TotalByteCount(), wantResend)
	connect.AssertEqual(t, receiveBudget.TotalByteCount(), wantReceive)

	providerSettings := connect.DefaultClientSettings()
	providerResend, providerReceive := configureDeviceLocalProviderMemory(
		providerSettings,
		providerShare,
	)
	pairTarget := providerShare / 2
	wantProviderResend := pairTarget/7*3 + pairTarget%7*3/7
	wantProviderReceive := pairTarget/7*4 + pairTarget%7*4/7
	connect.AssertEqual(t, providerResend.TotalByteCount(), wantProviderResend)
	connect.AssertEqual(t, providerReceive.TotalByteCount(), wantProviderReceive)

	settings.HostedIncompatible = true
	_, foldedClientShare, foldedPlatformTransportShare, foldedProviderShare :=
		deviceMemoryShares(settings)
	connect.AssertEqual(t, foldedClientShare, wantClient+wantProvider)
	connect.AssertEqual(t, foldedPlatformTransportShare, wantPlatformTransport)
	connect.AssertEqual(t, foldedProviderShare, ByteCount(0))
}

func TestProvideOffReallocatesBoundedPackHandoffHeadroom(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.MemoryTargetByteCount = mobileSteadyMemoryTargetByteCount
	_, clientShare, _, providerShare := deviceMemoryShares(settings)
	providerOnByteCount := mobilePackQueueBudgetByteCount(clientShare)
	packBudget := connect.NewTransferMemoryBudget(
		providerOnByteCount,
	)
	settings.ClientSettings.ReceiveBufferSettings.PackQueueBudget = packBudget
	device := &DeviceLocal{settings: settings}

	device.applyProvideMemorySharesWithLock(false)
	connect.AssertEqual(
		t,
		packBudget.TotalByteCount(),
		mobilePackQueueBudgetByteCount(clientShare+providerShare),
	)
	if packBudget.TotalByteCount() <= providerOnByteCount {
		t.Fatal("provide-off client did not receive the idle provider headroom")
	}
	if mobilePackQueueBudgetMaxByteCount < packBudget.TotalByteCount() {
		t.Fatal("provide-off pack headroom exceeded its mobile bound")
	}

	device.applyProvideMemorySharesWithLock(true)
	connect.AssertEqual(
		t,
		packBudget.TotalByteCount(),
		mobilePackQueueBudgetByteCount(clientShare),
	)
	if packBudget.TotalByteCount() >= mobilePackQueueBudgetMaxByteCount {
		t.Fatal("provide-on client retained the provider-off pack headroom")
	}
}

func TestConfigureDeviceLocalProviderMemoryUsesIndependentBoundedP2pPools(t *testing.T) {
	partial := &connect.ClientSettings{
		ForwardBufferSettings:   connect.DefaultForwardBufferSettings(),
		ContractManagerSettings: connect.DefaultContractManagerSettings(),
	}
	originalForward := partial.ForwardBufferSettings
	originalContract := partial.ContractManagerSettings
	settings := newDeviceClientSettings(partial, "", nil)
	if partial.SendBufferSettings != nil ||
		partial.ReceiveBufferSettings != nil ||
		partial.WebRtcSettings != nil {
		t.Fatal("completing partial provider settings mutated the caller")
	}
	if settings.ForwardBufferSettings == originalForward ||
		settings.ContractManagerSettings == originalContract {
		t.Fatal("nested ownership settings were not copied")
	}
	settings.ForwardBufferSettings.SequenceBufferSize += 1
	settings.ContractManagerSettings.SequenceBufferSize += 1
	if partial.ForwardBufferSettings.SequenceBufferSize != originalForward.SequenceBufferSize ||
		partial.ContractManagerSettings.SequenceBufferSize != originalContract.SequenceBufferSize {
		t.Fatal("derived settings mutated caller-owned nested settings")
	}

	const memoryTarget = ByteCount(8 * 1024 * 1024)
	resendBudget, receiveBudget := configureDeviceLocalProviderMemory(settings, memoryTarget)
	if resendBudget == nil || receiveBudget == nil {
		t.Fatal("provider transfer budgets were not configured")
	}
	if settings.SendBufferSettings.ResendQueueBudget != resendBudget ||
		settings.ReceiveBufferSettings.ReceiveQueueBudget != receiveBudget {
		t.Fatal("provider transfer settings did not retain their owned budgets")
	}

	webRtc := settings.WebRtcSettings
	if webRtc.MemoryBudget == nil || webRtc.NetworkPeerMemoryBudget == nil {
		t.Fatal("provider P2P pools were not configured")
	}
	if webRtc.MemoryBudget == receiveBudget {
		t.Fatal("public P2P admission shares the active transfer receive queue")
	}
	if webRtc.NetworkPeerMemoryBudget == webRtc.MemoryBudget ||
		webRtc.NetworkPeerMemoryBudget == receiveBudget {
		t.Fatal("network-peer P2P admission does not own an independent pool")
	}
	connect.AssertEqual(t, webRtc.ReceiveBufferSize, deviceLocalP2pReceiveBufferByteCount)
	connect.AssertEqual(
		t,
		webRtc.MemoryBudget.TotalByteCount(),
		deviceLocalWebRtcBudget(memoryTarget).TotalByteCount(),
	)
	connect.AssertEqual(
		t,
		webRtc.NetworkPeerReceiveBufferSize,
		deviceLocalNetworkPeerP2pReceiveBufferByteCount,
	)
	connect.AssertEqual(
		t,
		webRtc.NetworkPeerMemoryBudget.TotalByteCount(),
		connect.ByteCount(deviceLocalNetworkPeerP2pConnectionCount)*
			deviceLocalNetworkPeerP2pReceiveBufferByteCount,
	)

	// A zero target preserves the copied caller/default wiring.
	unchanged := newDeviceClientSettings(nil, "", nil)
	publicBudget := unchanged.WebRtcSettings.MemoryBudget
	resend, receive := configureDeviceLocalProviderMemory(unchanged, 0)
	if resend != nil || receive != nil {
		t.Fatal("zero memory target unexpectedly allocated provider budgets")
	}
	if unchanged.WebRtcSettings.MemoryBudget != publicBudget {
		t.Fatal("zero memory target changed P2P budget wiring")
	}
}

// TestDeviceLocalNetworkPeerP2pCapacityCoversReplacementPair prevents the
// fixed one-client network-peer path from losing make-before-break capacity or
// silently regrowing its bounded receive-window footprint.
func TestDeviceLocalNetworkPeerP2pCapacityCoversReplacementPair(t *testing.T) {
	connect.AssertEqual(t, deviceLocalNetworkPeerP2pConnectionCount, 2)
	connect.AssertEqual(
		t,
		connect.ByteCount(deviceLocalNetworkPeerP2pConnectionCount)*
			deviceLocalNetworkPeerP2pReceiveBufferByteCount,
		connect.ByteCount(1024*1024),
	)
}

// TestProviderLocalUserNatSettings verifies the provide exit nat bounds the
// per source and aggregate flow counts (the local-traffic nats stay
// unlimited), sized from the provider share of the device memory target.
func TestProviderLocalUserNatSettings(t *testing.T) {
	// the provider share (4/20) of the default 20 MB device target: half the
	// share sizes the nat, 60% udp / 40% tcp by bytes over the per-flow cost
	// model. Functional floors retain one real cold multi-origin page without
	// unbounding the aggregate tables.
	providerTarget := connect.ByteCount(4 * 1024 * 1024)
	settings := providerLocalUserNatSettings(providerTarget, connect.NewNoopLogger())
	connect.AssertEqual(t, settings.UdpBufferSettings.GlobalLimit, 614)
	connect.AssertEqual(t, settings.UdpBufferSettings.UserLimit, 256)
	connect.AssertEqual(t, settings.TcpBufferSettings.GlobalLimit, 512)
	connect.AssertEqual(t, settings.TcpBufferSettings.UserLimit, 256)

	// a zero target with a process budget keeps the legacy scaled caps
	// (24/64 of the unscaled limits)
	connect.SetMemoryBudget(24 * 1024 * 1024)
	defer connect.SetMemoryBudget(0)
	settings = providerLocalUserNatSettings(0, connect.NewNoopLogger())
	connect.AssertEqual(t, settings.UdpBufferSettings.UserLimit, 192)
	connect.AssertEqual(t, settings.UdpBufferSettings.GlobalLimit, 768)
	connect.AssertEqual(t, settings.TcpBufferSettings.UserLimit, 96)
	connect.AssertEqual(t, settings.TcpBufferSettings.GlobalLimit, 192)
	// the scaled per flow depths flow through from the connect defaults
	connect.AssertEqual(t, settings.UdpBufferSettings.SequenceBufferSize, 96)
	connect.AssertEqual(t, settings.TcpBufferSettings.SequenceBufferSize, 384)

	// an unbudgeted zero target keeps unlimited flow counts (server/desktop)
	connect.SetMemoryBudget(0)
	settings = providerLocalUserNatSettings(0, connect.NewNoopLogger())
	connect.AssertEqual(t, settings.UdpBufferSettings.UserLimit, 0)
	connect.AssertEqual(t, settings.UdpBufferSettings.GlobalLimit, 0)
	connect.AssertEqual(t, settings.TcpBufferSettings.UserLimit, 0)
	connect.AssertEqual(t, settings.TcpBufferSettings.GlobalLimit, 0)
}

func TestProviderLocalUserNatSettingsAppliesExitDialerOnlyToTCPAndUDP(t *testing.T) {
	dial := &connect.DialContextSettings{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("test dial")
	}}
	settings := providerLocalUserNatSettings(0, connect.NewNoopLogger(), dial)
	if settings.TcpBufferSettings.DialContextSettings != dial || settings.UdpBufferSettings.DialContextSettings != dial {
		t.Fatal("provider exit dialer was not applied to TCP and UDP")
	}
	plain := providerLocalUserNatSettings(0, connect.NewNoopLogger())
	if plain.TcpBufferSettings.DialContextSettings != nil || plain.UdpBufferSettings.DialContextSettings != nil {
		t.Fatal("ordinary provider settings unexpectedly install a custom dialer")
	}
}

// TestDeviceLocalProvideMemoryRealloc verifies the provider share of the
// device memory target follows the provide state: while providing is off it
// backs the client pair; enabling provide moves it to the provider pair and
// the egress nat, live.
func TestDeviceLocalProvideMemoryRealloc(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}

	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.Verbose = false
	device, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		NewId(),
		settings,
		connect.NewId(),
	)
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	defer testingCloseAndJoin(t, "device", device)
	connect.AssertEqual(
		t,
		device.provider.platformTransportSettings.PlatformTransportBudgetPriority,
		connect.PlatformTransportBudgetPriorityBackground,
	)

	target := connect.ByteCount(defaultDeviceLocalMemoryTargetByteCount)
	clientShare := target * deviceMemoryRatioClient / deviceMemoryRatioParts
	providerShare := target * deviceMemoryRatioProvider / deviceMemoryRatioParts
	clientResend := device.settings.ClientSettings.SendBufferSettings.ResendQueueBudget
	clientReceive := device.settings.ClientSettings.ReceiveBufferSettings.ReceiveQueueBudget
	providerResend, providerReceive := device.provider.transferBudgets()
	if providerResend == nil || providerReceive == nil {
		t.Fatal("expected the provider client to own its own budget pair")
	}

	// initial state: providing off, the provider share backs the client pair
	connect.AssertEqual(t, clientResend.TotalByteCount(), (clientShare+providerShare)*3/7)
	connect.AssertEqual(t, clientReceive.TotalByteCount(), (clientShare+providerShare)*4/7)
	connect.AssertEqual(t, providerResend.TotalByteCount(), connect.ByteCount(256*1024))
	connect.AssertEqual(t, providerReceive.TotalByteCount(), connect.ByteCount(384*1024))

	// provide on: the share moves to the provider pair (half; the other half
	// sizes the freshly built egress nat)
	device.SetProvideMode(ProvideModePublic)
	connect.AssertEqual(t, clientResend.TotalByteCount(), clientShare*3/7)
	connect.AssertEqual(t, clientReceive.TotalByteCount(), clientShare*4/7)
	connect.AssertEqual(t, providerResend.TotalByteCount(), providerShare/2*3/7)
	connect.AssertEqual(t, providerReceive.TotalByteCount(), providerShare/2*4/7)

	// provide off again: the share returns to the client pair
	device.SetProvideMode(ProvideModeNone)
	connect.AssertEqual(t, clientResend.TotalByteCount(), (clientShare+providerShare)*3/7)
	connect.AssertEqual(t, clientReceive.TotalByteCount(), (clientShare+providerShare)*4/7)
	connect.AssertEqual(t, providerResend.TotalByteCount(), connect.ByteCount(256*1024))
	connect.AssertEqual(t, providerReceive.TotalByteCount(), connect.ByteCount(384*1024))
}

// TestDeviceLocalMemoryCeiling drives the loopback echo load with the sdk
// configured for the ios packet tunnel budget (`SetMemoryLimit(32 MiB)`, the
// value the extension passes) and checks that the device keeps moving
// traffic under the soft limit and that the memory telemetry reads sanely. This
// guards the budget plumbing end to end: a regression that unhooks the
// budget from the settings or balloons the steady-state footprint shows up
// here.
//
// The quiesced heap is the process's, so the test runs in a process of its
// own: in the package's second pass under -count=2 it read 23.6 MiB, most of
// it what the first pass's tests had left, against the 16 MiB it allows, and
// alone it reads about 5 MiB.
func TestDeviceLocalMemoryCeiling(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping DeviceLocal memory ceiling test in -short mode")
	}
	if runIsolatedLoadTest(t) {
		return
	}

	const budgetByteCount = 32 * 1024 * 1024

	pinIosGcPacing(t)
	prevLimit := debug.SetMemoryLimit(-1)
	SetMemoryLimit(budgetByteCount)
	t.Cleanup(func() {
		connect.SetMemoryBudget(0)
		SetMessagePoolMemoryTargets(connect.InitialMessagePoolByteCount/2, connect.InitialMessagePoolByteCount/2)
		debug.SetMemoryLimit(prevLimit)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}
	echoAddr, closeEcho := startTcpEchoServer(t)
	defer closeEcho()

	// the device carries the default per-device memory target: the channel
	// depth derives from the client share (one slot per 16 KiB), capped at
	// the unscaled default
	device, tun, teardown := newLoopbackDeviceEnv(t, ctx, networkSpace, byJwt)
	defer teardown()
	connect.AssertEqual(t, device.settings.MemoryTargetByteCount, connect.ByteCount(defaultDeviceLocalMemoryTargetByteCount))
	connect.AssertEqual(t, device.settings.SequenceBufferSize, 256)

	// move real traffic under the budget
	const (
		rounds       = 8
		flows        = 2
		bytesPerFlow = 128 << 10
	)
	if err := runLoadIteration(ctx, tun, echoAddr, rounds, flows, bytesPerFlow); err != nil {
		skipOnRaceGvisorWedge(t, "load", err)
		t.Fatalf("load: %v", err)
	}

	stats := GetMemoryStats()
	t.Logf("memory stats: live=%s goal=%s total=%s limit=%s goroutines=%d pool taken=%d returned=%d created=%d",
		humanBytes(uint64(stats.HeapLiveByteCount)),
		humanBytes(uint64(stats.HeapGoalByteCount)),
		humanBytes(uint64(stats.TotalRuntimeByteCount)),
		humanBytes(uint64(stats.MemoryLimitByteCount)),
		stats.GoroutineCount,
		stats.PoolTakenCount, stats.PoolReturnedCount, stats.PoolCreatedCount)

	// the telemetry reads sanely
	connect.AssertEqual(t, stats.MemoryLimitByteCount, ByteCount(budgetByteCount))
	if stats.HeapLiveByteCount <= 0 {
		t.Errorf("heap live gauge not populated")
	}
	if stats.GoroutineCount <= 0 {
		t.Errorf("goroutine gauge not populated")
	}
	if stats.PoolTakenCount < stats.PoolReturnedCount {
		t.Errorf("pool returned (%d) exceeds taken (%d)", stats.PoolReturnedCount, stats.PoolTakenCount)
	}

	// the quiesced live set stays well inside the budget. the load moves
	// (rounds x flows x 128 KiB) through the full device stack, so a leak or
	// an unscaled queue ballooning past the budget fails here.
	_, quiescedHeap := sampleStable()
	t.Logf("quiesced heap: %s (budget %s)", humanBytes(quiescedHeap), humanBytes(uint64(budgetByteCount)))
	if uint64(budgetByteCount/2) < quiescedHeap {
		t.Errorf("quiesced heap %s exceeds half the %s budget", humanBytes(quiescedHeap), humanBytes(uint64(budgetByteCount)))
	}
}
