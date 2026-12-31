//go:build !sidecar_page

package sdk

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"

	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	// "os"
	// "syscall"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

type emptyWindowMonitor struct {
}

func (self *emptyWindowMonitor) AddMonitorEventCallback(monitorEventCallback connect.MonitorEventFunction) func() {
	return func() {}
}

func (self *emptyWindowMonitor) Events() (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent) {
	return &connect.WindowExpandEvent{}, map[connect.Id]*connect.ProviderEvent{}
}

type fixedWindowMonitor struct {
	clientIds []connect.Id
	// createTime approximates connected-since for the fixed destination: the
	// monitor is created when the fixed client connects (see
	// cachedWindowMonitorWithLock, one instance per remoteUserNatClient value)
	createTime time.Time
}

func newFixedWindowMonitor(clientIds []connect.Id) *fixedWindowMonitor {
	return &fixedWindowMonitor{
		clientIds:  clientIds,
		createTime: time.Now(),
	}
}

func (self *fixedWindowMonitor) AddMonitorEventCallback(monitorEventCallback connect.MonitorEventFunction) func() {
	go connect.HandleError(func() {
		windowExpandEvent, providerEvents := self.Events()
		monitorEventCallback(windowExpandEvent, providerEvents, true)
	})
	return func() {}
}

func (self *fixedWindowMonitor) Events() (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent) {
	windowExpandEvent := &connect.WindowExpandEvent{
		TargetSize:   len(self.clientIds),
		MinSatisfied: true,
	}
	providerEvents := map[connect.Id]*connect.ProviderEvent{}
	for _, clientId := range self.clientIds {
		providerEvents[clientId] = &connect.ProviderEvent{
			EventTime: self.createTime,
			ClientId:  clientId,
			State:     connect.ProviderStateAdded,
			// each fixed destination id is its own provider dot; there is no
			// separate window client id. Location stays nil (no discovery).
			EgressClientId: clientId,
		}
	}
	return windowExpandEvent, providerEvents
}

// defaultDeviceLocalMemoryTargetByteCount preserves the established
// desktop/server default. iOS and explicitly selected low-profile hosts use
// the shared 32-MiB target; Android defaults are selected separately. Hosts
// which know their process/container budget should still pass an explicit
// value where the device is created (NewDeviceLocalWithMemoryTarget).
const defaultDeviceLocalMemoryTargetByteCount = 20 * 1024 * 1024

// Base device shares, in parts of `deviceMemoryRatioParts`, are DNS 2, client
// 9, platform carriers 5, and provider 4. A mobile or explicit low-profile device puts
// the client and provider shares behind one stable 13-part transfer/topology
// root; its client, provider, and NAT children are overlapping admission
// ceilings rather than additive pools. The platform share is the same
// quarter-target carrier policy used by Connect, but it is owned by this
// DeviceLocal instead of a process global. The provider role controls the
// child ceilings (see applyProvideMemorySharesWithLock), and when the device
// can never provide the provider base share folds statically into the client
// share (see deviceMemoryShares).
const (
	deviceMemoryRatioDns               = 2
	deviceMemoryRatioClient            = 9
	deviceMemoryRatioPlatformTransport = 5
	deviceMemoryRatioProvider          = 4
	deviceMemoryRatioParts             = 20
)

// byteCountFraction returns floor(byteCount*numerator/denominator) without
// multiplying the full byte count first. Memory targets enter through a
// host-facing int64 API; multiplication-before-division can wrap even though
// every resulting share is no larger than the original target.
//
// All callers use 0 <= numerator <= denominator and small constant ratios.
func byteCountFraction(
	byteCount ByteCount,
	numerator ByteCount,
	denominator ByteCount,
) ByteCount {
	if byteCount <= 0 || numerator <= 0 {
		return 0
	}
	if denominator <= 0 || denominator < numerator {
		panic("invalid byte-count fraction")
	}
	return byteCount/denominator*numerator +
		byteCount%denominator*numerator/denominator
}

// The part of the device memory target left to the Go runtime's own memory
// (DeviceLocalSettings.RuntimeReserveByteCount): span slack, metadata and
// goroutine stacks, which no ledger can hold. The reserve counts against the
// soft limit the device runs under (RuntimeSoftLimitByteCount): the gap
// between the target and the soft limit is the runtime's already, and only
// what the reserve needs past it comes out of the dns, client and provider
// shares, at most two thirds of them, so a third stays for the ledger. The
// carrier share keeps its quarter, which sizes the windows' carriers and so
// their exits. Policy sized by the target itself, such as the receive backing
// and its depth, keeps the target.
func deviceRuntimeReserveByteCount(settings *DeviceLocalSettings) ByteCount {
	target := settings.MemoryTargetByteCount
	if target <= 0 || settings.RuntimeReserveByteCount <= 0 {
		return 0
	}
	reserve := ByteCount(settings.RuntimeReserveByteCount)
	if softLimit := ByteCount(settings.RuntimeSoftLimitByteCount); 0 < softLimit {
		reserve -= max(0, softLimit-target)
	}
	if reserve <= 0 {
		return 0
	}
	shareByteCount := target - byteCountFraction(target, deviceMemoryRatioPlatformTransport, deviceMemoryRatioParts)
	return min(reserve, byteCountFraction(shareByteCount, 2, 3))
}

// deviceMemoryShares splits the device memory target into the dns, client,
// and provider shares, folding the provider share into the client share
// when the device cannot provide. The runtime reserve
// (deviceRuntimeReserveByteCount) comes out of the dns, client and provider
// shares in proportion. A zero target returns zero shares (legacy
// process-budget scaling everywhere).
func deviceMemoryShares(
	settings *DeviceLocalSettings,
) (
	dnsByteCount ByteCount,
	clientByteCount ByteCount,
	platformTransportByteCount ByteCount,
	providerByteCount ByteCount,
) {
	target := settings.MemoryTargetByteCount
	if target <= 0 {
		return 0, 0, 0, 0
	}
	dnsByteCount = byteCountFraction(target, deviceMemoryRatioDns, deviceMemoryRatioParts)
	clientByteCount = byteCountFraction(target, deviceMemoryRatioClient, deviceMemoryRatioParts)
	platformTransportByteCount = byteCountFraction(
		target,
		deviceMemoryRatioPlatformTransport,
		deviceMemoryRatioParts,
	)
	providerByteCount = byteCountFraction(target, deviceMemoryRatioProvider, deviceMemoryRatioParts)
	if reserve := deviceRuntimeReserveByteCount(settings); 0 < reserve {
		shareByteCount := dnsByteCount + clientByteCount + providerByteCount
		dnsByteCount = byteCountFraction(dnsByteCount, shareByteCount-reserve, shareByteCount)
		clientByteCount = byteCountFraction(clientByteCount, shareByteCount-reserve, shareByteCount)
		providerByteCount = byteCountFraction(providerByteCount, shareByteCount-reserve, shareByteCount)
	}
	if settings.HostedIncompatible || !settings.AllowProvider {
		clientByteCount += providerByteCount
		providerByteCount = 0
	}
	return
}

// newDeviceLocalPlatformTransportSettings applies one DeviceLocal target to
// every carrier-local memory setting and then installs the budget shared only
// by that DeviceLocal's provider and window transports.
//
// The space's alt url goes with it (EXTENDER.md L4): the H3, dns and pump
// carriers then send their packets to alt while the sni, the quic
// authentication and the H1 websocket stay on the platform url. A space with
// no alt url leaves every carrier on the platform host, which is where they
// have always been.
func newDeviceLocalPlatformTransportSettings(
	memoryTargetByteCount ByteCount,
	platformTransportBudget *connect.PlatformTransportBudget,
	dialContextSettings *connect.DialContextSettings,
	altUrl string,
	dnsPumpHost string,
) *connect.PlatformTransportSettings {
	return newDeviceLocalPlatformTransportSettingsForProfile(memoryTargetByteCount,
		platformTransportBudget, dialContextSettings, altUrl, dnsPumpHost, mobileRuntime(), nil)
}

// Every provider and destination carrier uses its owner's explicit policy;
// the actual host still controls runtime sampling and process-wide resources.
func newDeviceLocalPlatformTransportSettingsForProfile(
	memoryTargetByteCount ByteCount,
	platformTransportBudget *connect.PlatformTransportBudget,
	dialContextSettings *connect.DialContextSettings,
	altUrl string,
	dnsPumpHost string,
	lowMemoryProfile bool,
	moveDecline func() bool,
) *connect.PlatformTransportSettings {
	settings := connect.DefaultPlatformTransportSettingsWithMemoryTarget(
		memoryTargetByteCount,
	)
	applyMobileLowMemoryPlatformTransportSettingsForPlatform(
		settings, memoryTargetByteCount, lowMemoryProfile,
	)
	settings.PlatformTransportBudget = platformTransportBudget
	if altUrl = strings.TrimSpace(altUrl); altUrl != "" {
		settings.AltUrl = altUrl
		// the pump destination is only where this device's own packets go, so
		// it derives from the alt url rather than from the fixed `whodis` name
		// (L3). An embedder that named one still wins, below.
		settings.DnsPumpHost = ""
	}
	if dnsPumpHost = strings.TrimSpace(dnsPumpHost); dnsPumpHost != "" {
		settings.DnsPumpHost = dnsPumpHost
	}
	if dialContextSettings != nil {
		settings.H3PacketConnFactory = dialContextSettings.PacketConnFactory
	}
	// the device's own decline of the platform's advisory moves: a mobile app
	// in the background or on a metered network (device_local_move.go). The
	// other move settings keep connect's defaults.
	settings.MoveDecline = moveDecline
	return settings
}

// The platform transport settings of each window client the device's
// generator builds: the device's carrier policy, its shared receive and H1
// statistics, its decline of the platform's advisory moves, and the edge
// placement and ping spread of a device the platform hosts.
func (self *DeviceLocal) windowPlatformTransportSettings() *connect.PlatformTransportSettings {
	settings := newDeviceLocalPlatformTransportSettingsForProfile(
		self.settings.MemoryTargetByteCount,
		self.platformTransportBudget,
		nil,
		self.networkSpace.GetAltUrl(),
		self.settings.DnsPumpHost,
		self.settings.LowMemoryProfile,
		self.moveDeclineHook(),
	)
	settings.Placement = self.settings.PlatformPlacement
	// every carrier dial of the device takes its turn in the device's ledger,
	// one at a time over the backstop's line
	settings.DialMemoryBudget = self.transferMemory.dialBudget()
	settings.MemoryBackstop = self.transferMemory.memoryBackstop()
	settings.ReceiveStats = self.platformTransportReceiveStats
	settings.H1ConnectionStats = &self.h1ConnectionStats
	// a phone that naps keeps its connections (connect
	// PlatformTransportSettings.HostSleepPingTimeout)
	settings.SchedulerPauseDetector = self.settings.SchedulerPauseDetector
	// a hosted device's host runs the window transports of many devices, and
	// pings on the shared wall-clock boundaries leave it as one burst. Each
	// transport pings at its own offset in the ping interval instead (connect
	// PlatformTransportSettings.PingJitter); apps keep the aligned pings,
	// which share a phone's radio wakeups.
	if self.settings.HostedIncompatible {
		settings.PingJitter = settings.PingTimeout
	}
	return settings
}

// deviceLocalSequenceBufferSize derives the sequence channel depth from the
// client share of the device memory target (one slot per 16 KiB — the depth
// pins in-flight pool buffers under sustained backpressure, outside the byte
// budgets), within the historical working range. A zero share keeps the
// process-budget scaled default.
func deviceLocalSequenceBufferSize(clientShareByteCount ByteCount) int {
	if clientShareByteCount <= 0 {
		return connect.MemoryScaledCount(256, 32)
	}
	// Clamp while the value is still int64. Converting an untrusted
	// host-supplied target before min() can wrap on 32-bit app targets.
	return max(32, int(min(ByteCount(256), clientShareByteCount/(16*1024))))
}

// deviceLocalTransferBudgets creates the device's shared transfer queue
// budget pair from the client share of the device memory target (3:4
// send:receive with working floors), or the legacy process-budget scaled
// sizes for a zero share. The resend budget keeps its whole part, 2.57 MiB of a 6-MiB client
// share (the iOS device at 32/32), and with a parent follows the transfer
// root's live limit (deviceLocalResendBudgetWithParent): whole while memory
// is free, in proportion as the memory brake's measured cap lowers the root.
// Per-sequence queues borrow above their floor from these pools, so the
// aggregate queue memory stays flat as the window grows.
func deviceLocalTransferBudgets(clientShareByteCount ByteCount, parents ...*connect.TransferMemoryBudget) (resendQueueBudget *connect.TransferMemoryBudget, receiveQueueBudget *connect.TransferMemoryBudget) {
	resendQueueByteCount := connect.MemoryScaledByteCount(6*1024*1024, 1024*1024)
	receiveQueueByteCount := connect.MemoryScaledByteCount(8*1024*1024, 1536*1024)
	if 0 < clientShareByteCount {
		resendQueueByteCount = max(byteCountFraction(clientShareByteCount, 3, 7), 1024*1024)
		receiveQueueByteCount = max(byteCountFraction(clientShareByteCount, 4, 7), 1536*1024)
	}
	return deviceLocalResendBudgetWithParent(resendQueueByteCount, parents...),
		deviceLocalTransferBudgetWithParent(receiveQueueByteCount, parents...)
}

// deviceLocalP2pReceiveBufferByteCount is the per-peer-connection SCTP receive
// buffer (and therefore the per-connection budget reservation) for the
// many-peer public/automatic mobile windows. It deliberately trades
// single-connection throughput for a quarter of the historical 512 KiB
// footprint so a modest dedicated budget admits several concurrent peer
// connections. Explicit fixed network-peer destinations use the larger
// measured window below. The 512 KiB default previously starved p2p when it
// was admitted against the shared transfer queue. See PACKETRESEARCH1 §17.
const deviceLocalP2pReceiveBufferByteCount = ByteCount(128 * 1024)
const deviceLocalP2pMinPeerConnectionCount = 8

// A user-selected network destination is fixed to one window client:
// ApiMultiClientGenerator.FixedDestinationSize returns one for its single
// ClientId spec, so the normal 6-quality + 2-speed auto-window maxima do not
// apply. Pion advertises this value as SCTP a_rwnd. Three controlled 50 ms runs
// put a 512 KiB window at 9.28-9.53 MiB/s, comfortably above the measured
// physical peer path (4.8-5.9 MiB/s), while using one quarter of the former
// 2 MiB per association.
//
// Reserve two associations so resident migration/reform can connect a
// replacement before closing the old stream. This gives the selected-peer
// WebRTC manager a predictable 1 MiB ceiling; browser DNS and TCP flows
// multiplex over that one client/association rather than consuming one P2P
// connection each.
const deviceLocalNetworkPeerP2pReceiveBufferByteCount = ByteCount(512 * 1024)
const deviceLocalNetworkPeerP2pConnectionCount = 2

func deviceLocalDestinationWebRtcSettings(
	settings *connect.WebRtcSettings,
	networkPeer bool,
) (receiveBufferByteCount ByteCount, memoryBudget *connect.TransferMemoryBudget) {
	receiveBufferByteCount = settings.ReceiveBufferSize
	memoryBudget = settings.MemoryBudget
	if !networkPeer {
		return
	}
	receiveBufferByteCount = max(
		receiveBufferByteCount,
		deviceLocalNetworkPeerP2pReceiveBufferByteCount,
	)
	var parent *connect.TransferMemoryBudget
	if memoryBudget != nil {
		parent = memoryBudget.Parent()
	}
	memoryBudget = connect.NewTransferMemoryBudgetWithParent(
		deviceLocalNetworkPeerP2pConnectionCount*receiveBufferByteCount,
		parent,
	)
	return
}

// applyDeviceLocalDestinationWebRtcSettings configures one window client. A
// selected peer uses one destination-local pool for both the fallback and
// trusted-Network admission views: the peer is proactively marked before its
// first P2P offer, while sharing the pool keeps the hard ceiling at two 512 KiB
// associations instead of silently summing two pools.
func applyDeviceLocalDestinationWebRtcSettings(
	settings *connect.WebRtcSettings,
	networkPeer bool,
	networkPeerId *connect.Id,
	receiveBufferByteCount ByteCount,
	memoryBudget *connect.TransferMemoryBudget,
) {
	settings.ReceiveBufferSize = receiveBufferByteCount
	settings.MemoryBudget = memoryBudget
	if networkPeer {
		settings.NetworkPeerReceiveBufferSize = receiveBufferByteCount
		settings.NetworkPeerMemoryBudget = memoryBudget
		if networkPeerId != nil {
			settings.InitialNetworkPeerIds = []connect.Id{*networkPeerId}
		}
	}
}

// deviceLocalWebRtcBudget creates the DEDICATED p2p peer-connection admission
// budget for a memory share. p2p must not share the transfer receive-queue
// budget: an active download legitimately consumes the receive queue, so a
// shared budget refused every peer-connection setup exactly while traffic
// flowed — the moment p2p is needed — pinning the flow on the WAN relay
// forever (PACKETRESEARCH1 §17). A dedicated budget breaks that catch-22. It
// gates admission only; the SCTP buffer memory a formed connection uses is the
// same either way, so this adds no steady-state footprint beyond connections
// that actually establish. The original four-buffer floor was below the normal
// quality+speed window demand and was observed saturated indefinitely on both
// physical Android peers (thousands of refused retries). Eight buffers keep the
// provider-side floor aligned with connect's mobile peer-count floor; larger
// client shares still scale above it. A zero share keeps p2p unbudgeted
// (desktop/server).
func deviceLocalWebRtcBudget(shareByteCount ByteCount, parents ...*connect.TransferMemoryBudget) *connect.TransferMemoryBudget {
	if shareByteCount <= 0 {
		return nil
	}
	return deviceLocalTransferBudgetWithParent(max(
		shareByteCount/8,
		deviceLocalP2pMinPeerConnectionCount*deviceLocalP2pReceiveBufferByteCount,
	), parents...)
}

// Construct fresh provisional budgets; device construction rederives them
// after target/provider overrides and never mutates a reusable caller value.
func defaultDeviceLocalSettingsWithProfile(memoryTargetByteCount ByteCount, lowMemoryProfile bool) *DeviceLocalSettings {
	// provisional sizing from the unfolded client share; device construction
	// re-derives from the final settings (target overrides, provider fold)
	clientShareByteCount := memoryTargetByteCount * deviceMemoryRatioClient / deviceMemoryRatioParts
	bufferSize := deviceLocalSequenceBufferSize(clientShareByteCount)
	clientSettings := newDeviceLocalDefaultClientSettings(bufferSize, memoryTargetByteCount, lowMemoryProfile)
	// A VPN device needs only the current physical/default-route addresses.
	// Enumerating every bridge, stale tunnel, AWDL, and VM interface makes
	// ICE check a local×remote candidate cross-product for every window
	// client, producing avoidable CPU bursts and setup pauses on macOS.
	clientSettings.WebRtcSettings.UseEgressOnlyIceInterfaces = true
	// one transfer queue budget pair shared across all of the device's
	// clients (the provider client plus every window client): the provider
	// client replaces it with its own pair from the provider share; the
	// window client generator stamps the same pointers. these are resized
	// from the final settings value at device construction (see
	// newDeviceLocalWithOverrides), so a caller override of
	// MemoryTargetByteCount after this constructor takes effect.
	resendQueueBudget, receiveQueueBudget := deviceLocalTransferBudgets(clientShareByteCount)
	clientSettings.SendBufferSettings.ResendQueueBudget = resendQueueBudget
	clientSettings.ReceiveBufferSettings.ReceiveQueueBudget = receiveQueueBudget
	clientSettings.ReceiveBufferSettings.PackQueueBudget =
		packQueueBudgetForTarget(memoryTargetByteCount, clientShareByteCount)
	// p2p peer connections admit against a DEDICATED budget (see
	// deviceLocalWebRtcBudget) with a phone-sized SCTP buffer, not the shared
	// receive queue that active transfer starves. Only on a memory-targeted
	// device (mobile); a zero share (desktop/server) keeps the connect
	// defaults (512 KiB buffer, unbudgeted).
	if 0 < clientShareByteCount {
		clientSettings.WebRtcSettings.ReceiveBufferSize = deviceLocalP2pReceiveBufferByteCount
		clientSettings.WebRtcSettings.MemoryBudget = deviceLocalWebRtcBudget(clientShareByteCount)
	}
	return &DeviceLocalSettings{
		MemoryTargetByteCount: memoryTargetByteCount,
		LowMemoryProfile:      lowMemoryProfile,
		// the steady brake off until a platform's defaults engage it; the
		// startup window on for every platform
		memoryBrake: defaultMemoryBrakeSettings(),
		// every platform, sized from the target
		flowOpenerRate: defaultFlowOpenerRateSettings(),
		// every platform, sized from the target (see the fields)
		connectLedgerTargetFraction:   1.0 / 32,
		flowMemoryTargetFraction:      1.0 / 64,
		tunnelNatMemoryTargetFraction: 1.0 / 64,
		exitFlowMemoryTargetFraction:  1.0 / 8,
		// every platform with a soft limit, sized from it
		memoryBackstop: defaultMemoryBackstopSettings(),
		// the steady-memory gate has not failed: the limited window follows
		// connect's fraction (D11.5; set 1 here if it fails)
		lowMemoryLimitedWindowSizeMax: 0,
		// the 32-MiB tier keeps half its quality window while connect's
		// default is the full size (see the field)
		lowMemoryLimitedWindowSizeFraction: 0.5,
		defaultH1ReceiveCount:              clientSettings.ReceiveBufferSettings.H1SequenceBufferSize,
		hasDefaultH1ReceiveCount:           true,
		// a strict window hands a drained slot to its replacement instead of
		// building candidates its hard max refuses (see the field)
		StrictWindowHandover: true,
		// this works with the `SequenceBufferSize` to control packet loss during back pressure
		SendTimeout:        5 * time.Second,
		SequenceBufferSize: bufferSize,
		// ClientDrainTimeout: 30 * time.Second,

		NetContractStatusDuration: 10 * time.Second,
		NetContractStatusCount:    10,
		contractErrorLogInterval:  60 * time.Second,

		BlockActionWindowDuration: 300 * time.Second,
		BlockActionWindowMaxCount: 1024,

		ContractStatsEpoch: 1 * time.Second,

		NetworkPeersEpoch: 1 * time.Second,

		DefaultRouteLocal: true,
		// the ad/tracker blocker is opt-in; the apps expose the toggle
		DefaultBlockerEnabled:      false,
		DefaultCanShowRatingDialog: true,
		DefaultCanShowIntroFunnel:  true,

		DefaultProvideControlMode:       ProvideControlModeManual,
		DefaultProvideNetworkMode:       ProvideNetworkModeWiFi,
		DefaultCanRefer:                 false,
		DefaultAllowForeground:          false,
		DefaultOffline:                  true,
		DefaultVpnInterfaceWhileOffline: false,
		DefaultTunnelStarted:            false,

		// EXPERIMENT (temporary): default ON so the random 10.x tunnel address is
		// used without extra wiring. Set false to restore the 169.254/16 pool
		// allocator. See newDeviceLocalWithOverrides.
		UseExperimentalTunnelAddress: true,

		AllowProvider:                         true,
		ProviderCarrierRebuildRetryTimeout:    1 * time.Minute,
		ProviderCarrierRebuildRetryMaxTimeout: 30 * time.Minute,
		// the provider extender role follows providing by default (G1), and
		// the setting is on until the user turns it off (F3)
		ProvideExtenderEnabled: true,
		DefaultProvideExtender: true,
		// every app binds the extender's dns carrier on 4053 alone; the sn
		// miner opts in to 53 (L2)
		ProvideExtenderDnsPrivilegedPort: false,
		// the peer-to-peer webrtc carrier, so a host behind nat extends
		// (EXTENDER.md S8)
		ProvideExtenderWebRtc: true,
		// no app asks the router to open a port until its user turns it on;
		// the sn miner turns it on (owner, 2026-11-11; connect EXTENDER.md S10)
		DefaultProvideExtenderPortMapping: false,
		// Security-policy monitoring clones diagnostic maps and, for a
		// DeviceRemote, performs synchronous RPC. Keep it opt-in so an app
		// object never owns background polling.
		Verbose: false,
		// a mobile device declines the platform's advisory moves while
		// backgrounded or metered (D11)
		MoveDeclineBackgroundOrMetered: true,

		// the window transports measure their connections (connect/DELAY.md
		// §10), with the thresholds of the calibration report until the
		// shadow trial sets them (§13)
		EnableTransportDelay:                true,
		TransportDelayWindowCount:           defaultTransportDelayWindowCount,
		TransportDelayWindowTimeout:         defaultTransportDelayWindowTimeout,
		TransportDelayGoodUpBitsPerSecond:   defaultTransportDelayGoodUpBitsPerSecond,
		TransportDelayBadUpBitsPerSecond:    defaultTransportDelayBadUpBitsPerSecond,
		TransportDelayGoodDownBitsPerSecond: defaultTransportDelayGoodDownBitsPerSecond,
		TransportDelayBadDownBitsPerSecond:  defaultTransportDelayBadDownBitsPerSecond,
		TransportDelayGoodUpQueueDelay:      defaultTransportDelayGoodUpQueueDelay,
		TransportDelayGoodDownQueueDelay:    defaultTransportDelayGoodDownQueueDelay,
		TransportDelayBadUpQueueDelay:       defaultTransportDelayBadUpQueueDelay,
		TransportDelayBadDownQueueDelay:     defaultTransportDelayBadDownQueueDelay,
		TransportDelayQualityStep:           defaultTransportDelayQualityStep,
		TransportDelayQualityHysteresis:     defaultTransportDelayQualityHysteresis,
		// and how promptly they connect (transport_connect.go), on the window
		// transports' own connect timing
		TransportDelayGoodConnectStall:     defaultTransportDelayGoodConnectStall,
		TransportDelayBadConnectStall:      defaultTransportDelayBadConnectStall,
		TransportDelayPromptConnectTimeout: defaultTransportDelayPromptConnectTimeout,
		transportDelaySuspendTimeout:       defaultTransportDelaySuspendTimeout,

		// a user's retry after acting on the client limit prompt dials at most
		// this often (DeviceLocal.RetryClientLimit)
		ClientLimitRetryMinInterval: 30 * time.Second,

		// a preset is verified again after a resolver generation change at most
		// this often: a phone that walks between networks changes generation
		// often, and an exit that stops filtering is rare enough that minutes
		// of a stale verification cost less than a probe at every change
		DnsResolverVerifyMinInterval: 5 * time.Minute,

		postQuantumSupply: defaultPostQuantumSupplySettings(),

		ClientSettings: *clientSettings,
	}
}

// DeviceLocalSettings carries every device option, including what were
// previously constructor variant parameters. Construct with
// `DefaultDeviceLocalSettings` and override fields before passing to
// `NewDeviceLocal`.
//
// logger resolves the configured device logger
func (self *DeviceLocalSettings) logger() connect.Logger {
	if self.DisableLogging {
		return connect.NewNoopLogger()
	}
	if self.ClientSettings.Log != nil {
		return self.ClientSettings.Log
	}
	return connect.DefaultLogger()
}

// ---- millisecond accessors for the time.Duration tunables ----------------
//
// Go always uses time.Duration; these exist purely as the Sdk translation,
// because gomobile cannot bind time.Duration and the fields were therefore
// silently unsettable from android/apple on a type apps do construct. The
// bound name drops the redundant "Duration"/reads as "<thing>Millis", matching
// BusyProbeBudgetMillis and friends elsewhere in the sdk.
//
// Millisecond granularity is not a narrowing in practice: every default here
// is whole milliseconds (5s, 10s, 300s, 1s, 1s, 20s, 500ms, 2.5s). A
// sub-millisecond value set from Go still round-trips through the Go field
// untouched — only the bound view truncates.

func (self *DeviceLocalSettings) GetSendTimeoutMillis() int64 {
	return self.SendTimeout.Milliseconds()
}

func (self *DeviceLocalSettings) SetSendTimeoutMillis(millis int64) {
	self.SendTimeout = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetNetContractStatusMillis() int64 {
	return self.NetContractStatusDuration.Milliseconds()
}

func (self *DeviceLocalSettings) SetNetContractStatusMillis(millis int64) {
	self.NetContractStatusDuration = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetBlockActionWindowMillis() int64 {
	return self.BlockActionWindowDuration.Milliseconds()
}

func (self *DeviceLocalSettings) SetBlockActionWindowMillis(millis int64) {
	self.BlockActionWindowDuration = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetContractStatsEpochMillis() int64 {
	return self.ContractStatsEpoch.Milliseconds()
}

func (self *DeviceLocalSettings) SetContractStatsEpochMillis(millis int64) {
	self.ContractStatsEpoch = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetNetworkPeersEpochMillis() int64 {
	return self.NetworkPeersEpoch.Milliseconds()
}

func (self *DeviceLocalSettings) SetNetworkPeersEpochMillis(millis int64) {
	self.NetworkPeersEpoch = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetTransportDelayWindowTimeoutMillis() int64 {
	return self.TransportDelayWindowTimeout.Milliseconds()
}

func (self *DeviceLocalSettings) SetTransportDelayWindowTimeoutMillis(millis int64) {
	self.TransportDelayWindowTimeout = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetTransportDelayGoodUpQueueDelayMillis() int64 {
	return self.TransportDelayGoodUpQueueDelay.Milliseconds()
}

func (self *DeviceLocalSettings) SetTransportDelayGoodUpQueueDelayMillis(millis int64) {
	self.TransportDelayGoodUpQueueDelay = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetTransportDelayGoodDownQueueDelayMillis() int64 {
	return self.TransportDelayGoodDownQueueDelay.Milliseconds()
}

func (self *DeviceLocalSettings) SetTransportDelayGoodDownQueueDelayMillis(millis int64) {
	self.TransportDelayGoodDownQueueDelay = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetTransportDelayBadUpQueueDelayMillis() int64 {
	return self.TransportDelayBadUpQueueDelay.Milliseconds()
}

func (self *DeviceLocalSettings) SetTransportDelayBadUpQueueDelayMillis(millis int64) {
	self.TransportDelayBadUpQueueDelay = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetTransportDelayBadDownQueueDelayMillis() int64 {
	return self.TransportDelayBadDownQueueDelay.Milliseconds()
}

func (self *DeviceLocalSettings) SetTransportDelayBadDownQueueDelayMillis(millis int64) {
	self.TransportDelayBadDownQueueDelay = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetTransportDelayGoodConnectStallMillis() int64 {
	return self.TransportDelayGoodConnectStall.Milliseconds()
}

func (self *DeviceLocalSettings) SetTransportDelayGoodConnectStallMillis(millis int64) {
	self.TransportDelayGoodConnectStall = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetTransportDelayBadConnectStallMillis() int64 {
	return self.TransportDelayBadConnectStall.Milliseconds()
}

func (self *DeviceLocalSettings) SetTransportDelayBadConnectStallMillis(millis int64) {
	self.TransportDelayBadConnectStall = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetTransportDelayPromptConnectTimeoutMillis() int64 {
	return self.TransportDelayPromptConnectTimeout.Milliseconds()
}

func (self *DeviceLocalSettings) SetTransportDelayPromptConnectTimeoutMillis(millis int64) {
	self.TransportDelayPromptConnectTimeout = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetClientLimitRetryMinIntervalMillis() int64 {
	return self.ClientLimitRetryMinInterval.Milliseconds()
}

func (self *DeviceLocalSettings) SetClientLimitRetryMinIntervalMillis(millis int64) {
	self.ClientLimitRetryMinInterval = time.Duration(millis) * time.Millisecond
}

func (self *DeviceLocalSettings) GetDnsResolverVerifyMinIntervalMillis() int64 {
	return self.DnsResolverVerifyMinInterval.Milliseconds()
}

func (self *DeviceLocalSettings) SetDnsResolverVerifyMinIntervalMillis(millis int64) {
	self.DnsResolverVerifyMinInterval = time.Duration(millis) * time.Millisecond
}

// DeviceLocalSettings is BOUND and app-facing, despite what a
// `//gomobile:noexport` on this type used to claim: gobind emits the class
// with ~50 working members, and Sdk exposes both defaultDeviceLocalSettings()
// and newDeviceLocal(..., settings). Apps construct and mutate it.
//
// What gobind does drop is a handful of individual fields — the embedded
// connect.ClientSettings, GeneratorFunc (a func value),
// MultiClientIdentityStore (a foreign interface), the internal memory
// budgets and the time.Duration tunables. Those carry their own field-level markers below. The durations
// are reachable through the *Millis accessor pairs at the end of this file,
// so an app can set them. The rest are Go-construction only.
//
// The c abi carries the settings as json (urnet_default_device_local_settings
// and urnet_new_device_local). The json form is every field below but the ones
// tagged `json:"-"`: the Go-only authorities and seams, which json cannot
// encode, the key material, which crosses the c abi as a handle
// (urnet_new_device_local_with_provide_extender), and the embedded client
// settings. A duration is its integer count of nanoseconds. The c abi decodes
// a settings json over DefaultDeviceLocalSettings, so a field the json omits
// keeps its default and a NULL json is the defaults.
type DeviceLocalSettings struct {
	// Explicit platform-owned authorities. Nil retains the application HTTP
	// path. These are captured per device and never installed on a shared API.
	//gomobile:noexport Go-only local control authorities.
	ClientCredentials connect.NetworkClientCredentials `json:"-"`
	//gomobile:noexport Go-only local control authority.
	ClientControl connect.NetworkClientControl `json:"-"`
	//gomobile:noexport Go-only local discovery authority.
	ProviderDiscovery connect.NetworkProviderDiscovery `json:"-"`
	//gomobile:noexport Go-only private API authority.
	LocalApi localDeviceApi `json:"-"`
	// Chooses the edge each window transport dials, for a device the platform
	// hosts, which reads the platform's edge load (connect
	// platform_placement.go). A platform device has no provider, so only the
	// windows are placed. Nil resolves the platform host.
	//gomobile:noexport Go-only platform placement authority.
	PlatformPlacement connect.PlatformPlacement `json:"-"`
	// Diagnostic-only injection of the existing allocator-error return path.
	testingTakeLocalAddress func() (netip.Addr, bool)
	// Chooses the 10/8 tunnel address from the prefixes it must avoid, in place
	// of connect.TunnelLocalIpv4, so a test sees the avoid list. Nil is the real
	// one.
	testingTunnelLocalIpv4 func(avoid []netip.Prefix) netip.Addr
	// the native resolver of the split tunnel bypass (connect SplitBypass);
	// nil uses the platform's
	testingNativeLookup connect.NativeLookupFunction
	// The device's lans for the experimental tunnel address, in place of the
	// host's interfaces, so a test can place a device on a given network.
	testingLocalIpv4Networks func() []netip.Prefix
	// Constructor seams observe admission ordering without creating a client.
	testingBeforePeerPinStoreAdmission func(*deviceLocalTransferMemory)
	testingBeforeProviderConstruction  func()
	// Called on the memory brake's goroutine after each of its samples, with
	// the sample and the transfer root's total after it.
	testingMemoryBrakeSampled func(sample memoryBrakeSample, rootTotalByteCount ByteCount)
	// In place of runtime/metrics, the process's Go total and Go soft limit
	// the memory brake reads (memoryBrake.readProcessMemory).
	testingProcessMemory func() (totalByteCount ByteCount, softLimitByteCount ByteCount)
	// testingAfterRpcStart, when set, runs on the constructor's goroutine just
	// after the device starts its rpc manager, the first moment a remote can
	// call the device. A test lands a remote's call there; production never
	// sets it. It takes the device as a Device: a remote's settings hold these
	// too, and a type they name keeps its methods in every program that has a
	// remote.
	testingAfterRpcStart func(device Device)
	// MemoryTargetByteCount is this device's memory target. A targeted mobile
	// or explicitly low-profile device uses DNS 2 parts, one shared 13-part
	// transfer/topology root with
	// overlapping client/provider/NAT children, and 5 parts for every H1/H3
	// platform carrier. The 13-part root is seeded from the 9-part client and
	// 4-part provider base shares returned by deviceMemoryShares; when the
	// device cannot provide, the provider base share folds into the client
	// share. Per device, so a
	// multi-device process (the cloud proxy) gives each instance independent
	// admission and sizing state; the message pools are the process-global complement
	// (SetMemoryLimit / SetMessagePoolMemoryTargets). 0 disables the
	// per-device target (legacy process-budget scaling). Hosts set this
	// explicitly where the device is created; the default keeps a plain
	// construction bounded.
	MemoryTargetByteCount int64

	// Per-device retained accounting, queue caps, and window topology shared
	// by iOS and hosted proxies. This never selects mobile runtime sampling
	// or changes the process Go limit/message pools. Zero target still opts
	// out of per-device sizing; actual mobile hosts retain their policy.
	LowMemoryProfile bool
	// The device's connect ledger (connect transport_dial_memory.go,
	// net_http_body_ledger.go), taken out of the transfer root: each window
	// and provider carrier dial reserves its measured worst case from it
	// before it starts, and each API answer the device's strategy reads holds
	// its body there while it reads, the answers together at most half of it
	// (connect ClientStrategySettings.ResponseBodyLedgerFraction) so the dials
	// keep room; both wait their turn while it is full. Past the half one
	// answer at a time reads on, held beside the ledger (connect's overflow
	// turn).
	// Non-positive: connectLedgerTargetFraction of the target sizes it.
	// Go-only for now.
	//gomobile:noexport Go-only dial ledger size.
	DialMemoryByteCount deviceMemoryByteCount `json:"-"`
	// The share of the memory target the connect ledger takes when
	// DialMemoryByteCount does not size it, at most a quarter of the transfer
	// root (newDeviceLocalTransferMemoryForPlatform). Every operation of the
	// control plane is charged there at its measured cost while it runs: a
	// carrier dial (connect PlatformTransportSettings: an h1 dial 400 KiB, an
	// h3 dial 448 KiB, and 224 KiB more for an h1 dial's second handshake
	// after an ECH rejection), and the API work (connect ClientStrategy), in
	// at most half of it, the API share: a request 64 KiB, an exit's setup
	// 320 KiB. A thirty-second: 1 MiB at the iOS packet tunnel's and the
	// hosted proxies' 32 MiB, which holds two h1 or two h3 dials at once, or
	// an h1 dial retried after an ECH rejection beside another h1 dial; its
	// API share, 512 KiB, one exit setup or 8 requests at once, and the dials
	// keep the other 512 KiB, one dial. 2 MiB at Android's 64. A sixteenth,
	// 2 MiB at 32 MiB, took another MiB out of the transfer root, and the
	// host's startup throughput fell (owner 2026-12-18: back to a
	// thirty-second, still out of the root). Non-positive: no ledger.
	connectLedgerTargetFraction float64
	// The share of the memory target the window multi client's flows hold, a
	// ledger of its own taken out of the transfer root as the connect ledger
	// is (connect MultiClientSettings.FlowMemoryBudget): each flow generation
	// counts its measured state while the table holds it, and each race of a
	// new flow across the window's exits, SYN retry, probe and stats path its
	// measured state while it lives. Its own root, so a root full of a
	// download's held data never refuses a new flow, and the flows never take
	// the transfer data's room. On the host's startup harness (32/32, the 2x
	// flood, no ballast) flows charged in the root's shared room starved the
	// page loads (0-24 requests completed where main completed 29-131), room
	// the root keeps for them inside its total left the receivers promising
	// what it no longer admitted (7-38), and a slice of 1 MiB or more taken
	// from the root left the transfer data under the receive leaf's 7 MiB
	// (1-30); a sixty-fourth taken out kept them near main (20-37 where main
	// completed 30-88 in the same runs). The flows' state is counted here and
	// never refused for it (owner 2026-12-19: count all, limit the big): the
	// flow table's cap is a plain count, the tunnel nat's (1,169 at 32 MiB),
	// past which the cheapest flow (one done, then the least recently active
	// of the unanswered and the idle) is retired for a new one, and the
	// memory backstop stops new flows when the process nears its line. Once
	// the flows hold more than the ledger, the exits' stats windows give way.
	// 1/64: 512 KiB at 32 MiB. Non-positive: the flows count nothing.
	flowMemoryTargetFraction float64
	// The share of the memory target the tunnel nat's flows may hold in the
	// transfer root (connect TunnelNatSettings.MemoryBudget): each flow
	// counts its measured state while the nat holds it, never refused for it,
	// and the nat's cap, a plain count, is this over a flow's count. 1/64: 512
	// KiB at 32 MiB. Non-positive: the nat counts nothing and keeps its count
	// cap.
	tunnelNatMemoryTargetFraction float64
	// The share of the memory target that the connections of the device's exit
	// nat may hold in the transfer root (connect
	// LocalUserNatSettings.FlowMemoryBudget), at least as much as the nat's
	// ledger, which then holds the data they move, and otherwise at most half
	// of what the root's other parts leave the device's own traffic. A ceiling
	// under the root, whose limit is unchanged. With both in the nat's ledger,
	// the runtime reserve left the connections of others' pages next to no
	// room. Non-positive: the nat's ledger holds both.
	exitFlowMemoryTargetFraction float64
	// The measured memory backstop (memory_backstop.go): while the process's
	// heap objects and goroutine stacks are over a line sized from the soft
	// limit and the runtime reserve, new flows and DNS questions are dropped,
	// and dials and API requests go one at a time. On for every platform with
	// a soft limit; nil is off. The sdk's own, like the brake's.
	memoryBackstop *memoryBackstopSettings
	// In place of runtime/metrics, the process's heap objects and goroutine
	// stacks the memory backstop reads.
	testingMemoryBackstopMeasure func() ByteCount
	// The Go runtime's own memory, which no ledger holds: span slack,
	// metadata and goroutine stacks. With RuntimeSoftLimitByteCount the ledger
	// and the reserve together fit the soft limit: the reserve takes the gap
	// between the target and the soft limit first, and what that gap falls
	// short of comes out of the dns, client and provider shares, at most two
	// thirds of them (deviceRuntimeReserveByteCount); the carrier share keeps
	// its quarter. Without a soft limit the whole reserve comes out of the
	// shares. Non-positive: no reserve. Off by default; the iOS defaults set
	// it (applyIosDeviceLocalSettings). Go-only for now.
	//gomobile:noexport Go-only runtime reserve.
	RuntimeReserveByteCount deviceMemoryByteCount `json:"-"`
	// The Go soft memory limit the host runs the device under (SetMemoryLimit),
	// which the runtime reserve is counted against. Non-positive: none, and
	// the whole reserve comes out of the target. The iOS defaults set the
	// packet tunnel's (applyIosDeviceLocalSettings). Go-only for now.
	//gomobile:noexport Go-only runtime soft limit.
	RuntimeSoftLimitByteCount deviceMemoryByteCount `json:"-"`
	// The memory envelope each live send sequence of the device's clients
	// (its provider and every window client) is charged to its transfer node
	// (connect SendBufferSettings.SequenceMemoryByteCount). Non-positive:
	// connect's default, 96 KiB, a sequence's heap and its goroutine's grown
	// stack. The iOS defaults set the heap alone, since their runtime reserve
	// already holds the stacks (applyIosDeviceLocalSettings). Go-only for now.
	//gomobile:noexport Go-only send sequence envelope.
	SendSequenceMemoryByteCount deviceMemoryByteCount `json:"-"`
	// The memory brake (memory_brake.go), a backstop on the process's
	// footprint: past a threshold the transfer root shrinks until the
	// footprint falls again. The steady brake is off by default; the iOS
	// defaults engage it (applyIosDeviceLocalSettings). Its startup window,
	// the first 30 s with fast samples, lines and a root cap sized from the
	// process's Go soft limit, is on for every platform. Nil is off. The sdk's
	// own: neither the C ABI nor the mobile bindings carry it (the brake
	// settings are Go-only, owner 2026-12-15).
	memoryBrake *memoryBrakeSettings
	// The flow opener rate (device_local_flow_opener.go): the first packet of
	// each new flow is admitted at a rate taken from MemoryTargetByteCount,
	// and dropped over it for its sender to retry. On by default on every
	// platform; nil, or a non-positive rate, admits every opener. The sdk's
	// own, like the brake's: neither the C ABI nor the mobile bindings carry
	// it.
	flowOpenerRate *flowOpenerRateSettings
	// The most clients the limited window holds under the low-memory policy
	// (server FP2-PROTOCOL.md §7.4, D11.5). The steady-memory gate decides it
	// before each client release, with every window filled against the
	// device's memory target: 0 while the gate has not failed, which leaves
	// the window to connect's fraction of the largest normal window, and 1
	// once it fails. Non-positive is no bound. Unexported, so the bound
	// settings and the c abi json do not change.
	lowMemoryLimitedWindowSizeMax int
	// The limited window's fraction of the largest normal window under the
	// low-memory policy at or below LowMemoryDeviceTargetByteCount: the iOS
	// packet tunnel's and the hosted proxies' 32-MiB target. Connect's
	// default is 1, the normal window's size (server FP2-PROTOCOL.md D8,
	// 2026-11-13); this tier keeps 0.5, 2 limited clients beside a quality
	// window of 5 at 32 MiB, until the owner decides (hold of
	// 2026-11-13). At 32/32 MiB its iOS extension ran its Go heap at the
	// soft limit and 35-40 MiB of phys_footprint with 8 window clients, under
	// frequent memory-pressure frees, and the full size would have made 11. A
	// larger target, Android's 64 MiB, and desktop take connect's.
	// Non-positive takes connect's everywhere. A developer-menu fraction
	// overrides it. Unexported, like the bound.
	lowMemoryLimitedWindowSizeFraction float64
	// Preserve constructor provenance when a caller overrides the target.
	// A different H1 count is an explicit caller cap, including zero.
	defaultH1ReceiveCount    int
	hasDefaultH1ReceiveCount bool

	// time to give up (drop) sending a packet to a destination
	//
	//gomobile:noexport time.Duration — bound as GetSendTimeoutMillis/SetSendTimeoutMillis
	SendTimeout time.Duration
	// ClientDrainTimeout time.Duration
	SequenceBufferSize int

	//gomobile:noexport time.Duration — bound as GetNetContractStatusMillis/SetNetContractStatusMillis
	NetContractStatusDuration time.Duration
	NetContractStatusCount    int

	// The least time between two `[contract]error` lines of one kind while
	// the contract status keeps that kind (contractErrorLogThrottle). Under
	// sustained contract refusals every status update reports the error, and
	// the line made up most of an app's logs. One minute, as connect's log
	// throttles. Non-positive logs every error. Unexported, so the bound
	// settings and the c abi json do not change.
	contractErrorLogInterval time.Duration

	// the time window and max count of retained block actions, and of the
	// retained dns lookups (dns_lookup.go): the owner asked for the dns lookup
	// window to keep exactly the local traffic window's bounds (2026-12-01).
	// Both windows fill whether or not a screen listens, packed while none does
	// (device_local_traffic_window_memory.go); the iOS defaults keep 256 of
	// each (applyIosDeviceLocalSettings), above the 200 the screens show
	//
	//gomobile:noexport time.Duration — bound as GetBlockActionWindowMillis/SetBlockActionWindowMillis
	BlockActionWindowDuration time.Duration
	BlockActionWindowMaxCount int
	// The most addresses a block action keeps of its destination's cluster,
	// the addresses an override matched first (BlockAction.MatchedIps, then
	// Ips), and likewise the most names (MatchedHosts, then Hosts). A cluster
	// can hold the ip association's MaxComponentNodeCount (256) members, each
	// copied into a string of the action's own, so a window of large clusters
	// held 14.5 MB at 1024 actions. The action counts the rest
	// (BlockAction.OmittedIpCount, OmittedHostCount). Non-positive keeps
	// every one, the default; the iOS defaults keep 16 of each. Unexported, so
	// the bound settings and the c abi json do not change.
	blockActionMaxIpCount   int
	blockActionMaxHostCount int
	// The most addresses a dns lookup keeps of its answer (DnsLookup.Addrs),
	// the first in the answer's order, each copied into a string of the
	// lookup's own; AnswerCount still counts every record. A full udp answer
	// carries 73 A records and a tcp answer about ten times as many.
	// Non-positive keeps every one, the default; the iOS defaults keep 8.
	// Unexported, so the bound settings and the c abi json do not change.
	dnsLookupMaxAddrCount int

	// the contract stats/details listeners emit at most once per epoch across
	// all window clients (a close event always emits)
	//
	//gomobile:noexport time.Duration — bound as GetContractStatsEpochMillis/SetContractStatsEpochMillis
	ContractStatsEpoch time.Duration

	// the network peers change listeners emit at most once per epoch
	//
	//gomobile:noexport time.Duration — bound as GetNetworkPeersEpochMillis/SetNetworkPeersEpochMillis
	NetworkPeersEpoch time.Duration

	DefaultRouteLocal          bool
	DefaultBlockerEnabled      bool
	DefaultCanShowRatingDialog bool
	DefaultCanShowIntroFunnel  bool

	DefaultProvideControlMode       ProvideControlMode
	DefaultProvideNetworkMode       ProvideNetworkMode
	DefaultCanRefer                 bool
	DefaultAllowForeground          bool
	DefaultOffline                  bool
	DefaultVpnInterfaceWhileOffline bool
	DefaultTunnelStarted            bool

	// options folded from the old constructor variants

	// AllowProvider creates the provider client and its local user nat.
	// The app constructors default this to true; the platform constructors
	// set false (the device is embedded inside the platform).
	AllowProvider bool
	// How long after a rebuild of the provider's carriers across the provide
	// line kept the old ones, because the new ones did not connect within the
	// migrate timeout, the provider tries the rebuild again; each retry of a
	// row waits twice the one before, up to
	// ProviderCarrierRebuildRetryMaxTimeout. One minute: a provider that
	// started providing offline, or on a network that refused the family
	// names, proves its families within about two minutes of the network
	// coming back, and a rebuild that keeps failing settles at one attempt
	// every half hour beside the carrier that keeps working. Non-positive
	// never retries: the next migration the platform asks for rebuilds them.
	ProviderCarrierRebuildRetryTimeout time.Duration
	// The longest wait between two of those retries. Non-positive does not
	// cap the doubling.
	ProviderCarrierRebuildRetryMaxTimeout time.Duration
	// ProvideExtenderEnabled allows this device to run the provider extender
	// role while it provides (EXTENDER.md G1, G2). Default on, which is what
	// DefaultDeviceLocalSettings sets; an embedder that runs many providers in
	// one process turns it off, since one host can hold only one extender
	// identity and bind the carrier ports once. It is the embedder's hard
	// switch: off, the role never runs, whatever the user's provider extender
	// setting of F3 says (DefaultProvideExtender has the whole order).
	ProvideExtenderEnabled bool
	// DefaultProvideExtender is the provider extender setting of F3 this
	// device uses until the user sets one: while the space's local state
	// stores no `.provide_extender`, and, on a space that keeps no local
	// state, until SetProvideExtender sets a value the device then holds for
	// its life. Default on, which is what DefaultDeviceLocalSettings sets; an
	// embedder that wants the role only on the user's explicit opt-in turns
	// it off. While the device provides, the role runs in this order of
	// precedence: never with ProvideExtenderEnabled off; else as the user's
	// setting says, when there is one; else as this default says.
	DefaultProvideExtender bool
	// ProvideExtenderDnsPrivilegedPort also binds the provider extender
	// role's dns carrier on udp 53, beside the udp 4053 every extender binds
	// (EXTENDER.md L2). Default off, which is what every app runs with on
	// every platform; the sn miner, a service that can take 53, turns it on.
	// The 53 bind is never required: a failure leaves the carrier serving on
	// 4053, and the status's DnsPorts lists what bound. A client tries both
	// ports on every extender whatever this is. A plain boolean, so gomobile
	// binds it and the c abi settings json carries it.
	ProvideExtenderDnsPrivilegedPort bool
	// ProvideExtenderWebRtc serves the provider extender role's peer-to-peer
	// webrtc carrier (EXTENDER.md S, S8; C2a): offers that reach this device's
	// client through the exchange signaling are answered with the extender
	// server, the activation offers the carrier, and a role that cannot bind
	// tcp 443 runs on the carrier instead of staying off (G2), which is how a
	// host behind nat extends. On by default (owner, 2026-11-11), on every
	// platform that carries the role; an embedder turns it off to keep the
	// role on public tcp alone. A plain boolean, so gomobile binds it and the
	// c abi settings json carries it.
	ProvideExtenderWebRtc bool
	// DefaultProvideExtenderPortMapping is the router port mapping setting
	// this device uses until the user sets one (connect EXTENDER.md S10,
	// DeviceLocal.SetProvideExtenderPortMapping): whether the provider
	// extender role asks the router, by PCP, NAT-PMP or UPnP, to forward its
	// own ports -- tcp 443, udp 443 and udp 4053 -- to this device, so that a
	// device behind a home router can be reached. Default off, which is what
	// every app runs with until its user turns the setting on (owner,
	// 2026-11-11); the sn miner turns it on. A device with a public address
	// maps nothing either way. A plain boolean, so gomobile binds it and the
	// c abi settings json carries it.
	DefaultProvideExtenderPortMapping bool
	// ProvideShareStorageDir is the directory the provide share limits and
	// this month's shared data are kept in (provide_share.go) on a space that
	// keeps no local state: the sn miner's state directory. Empty keeps them
	// for the life of the device. A space with local state keeps them there
	// and ignores this. A plain string, so gomobile binds it and the c abi
	// settings json carries it.
	ProvideShareStorageDir string
	// providerExtenderSettings, when set, adjusts the provider extender role's
	// settings before it is built (EXTENDER.md G2). Tests bind ephemeral
	// carrier ports and point the activation at an in-process operator through
	// it; production takes the fixed carrier ports and the space's own urls.
	providerExtenderSettings func(settings *deviceLocalExtenderSettings)
	// blockerUpdateSettings, when set, replaces the blocker's network update
	// settings (connect DefaultBlockerUpdateSettings). Tests trust a test key
	// through it; production trusts only the key compiled into connect.
	blockerUpdateSettings *connect.BlockerUpdateSettings
	// providerPingReporterSettings, when set, adjusts the settings of the
	// reporter the provider's attested probes go to before it is built
	// (GEOMAP §2.5). Tests read the url, credential and strategy it posts with
	// through it; production posts to the space's api url.
	providerPingReporterSettings func(settings *connect.ExtenderPingReporterSettings)
	// testingBeforeExtenderProvideWatch, when set, runs in the provider
	// extender status watch's goroutine before the watch waits on anything. A
	// test holds it to land a change before the watch runs; production never
	// sets it.
	testingBeforeExtenderProvideWatch func()
	// testingBeforeExtenderProvideApply, when set, runs each time the
	// provider extender role's wanted state is about to be handed to the
	// provider, with that state, in the goroutine that hands it over. A test
	// lands a newer change inside that window through it; production never
	// sets it.
	testingBeforeExtenderProvideApply func(enabled bool)
	// the tunables of the post-quantum notice's supply check
	// (device_local_post_quantum.go); nil takes the defaults
	postQuantumSupply *postQuantumSupplySettings
	// testingPostQuantumSupplyChecked, when set, runs after each check of the
	// post-quantum notice answers, on its goroutine; production never sets it.
	testingPostQuantumSupplyChecked func()
	// testingPostQuantumWindowStatus, when set, is the window status the
	// post-quantum notice's connected rule reads, in place of the device's,
	// so a test can connect a window without providers; the device's window
	// status listeners still wake it. Production never sets it.
	testingPostQuantumWindowStatus func() *WindowStatus
	// Verbose opts into periodic, summarized security-policy diagnostics. It
	// is disabled by default because a DeviceRemote poll performs RPC and app
	// foreground/background polling belongs to view controllers.
	Verbose bool
	// Declines the platform's advisory connection moves
	// (server/connect/MOVE.md D11) while the app reports it is in the
	// background (SetAppBackgrounded) or that the active network is metered
	// (SetNetworkMetered). A compulsory move still applies. On by default;
	// off accepts advisory moves in either state.
	MoveDeclineBackgroundOrMetered bool
	// EnableTransportDelay offers the delay header on every window transport,
	// which then measures its connection, and reports the transport quality
	// (Device.GetTransportDelay, connect/DELAY.md §10). On by default. Off,
	// nothing is offered or measured and the quality reads normal operation;
	// a hosted device turns it off, since its transports run between data
	// centers and never cross the user's link. Settings are not sent over the
	// device rpc, so these are set where the device is built.
	EnableTransportDelay bool
	// the window: each direction scores the second-worst of its newest
	// TransportDelayWindowCount sampled seconds, none older than
	// TransportDelayWindowTimeout (transport_delay.go)
	TransportDelayWindowCount int
	//gomobile:noexport time.Duration — bound as GetTransportDelayWindowTimeoutMillis/SetTransportDelayWindowTimeoutMillis
	TransportDelayWindowTimeout time.Duration
	// the link throughput where a direction's quality reaches 0 (at or above
	// good) and 1 (at or below bad), in bits per second (§10.2)
	TransportDelayGoodUpBitsPerSecond   int64
	TransportDelayBadUpBitsPerSecond    int64
	TransportDelayGoodDownBitsPerSecond int64
	TransportDelayBadDownBitsPerSecond  int64
	// the standing queue where a direction's quality reaches 0 (at or below
	// good) and 1 (at or above bad)
	//
	//gomobile:noexport time.Duration — bound as GetTransportDelayGoodUpQueueDelayMillis/SetTransportDelayGoodUpQueueDelayMillis
	TransportDelayGoodUpQueueDelay time.Duration
	//gomobile:noexport time.Duration — bound as GetTransportDelayGoodDownQueueDelayMillis/SetTransportDelayGoodDownQueueDelayMillis
	TransportDelayGoodDownQueueDelay time.Duration
	//gomobile:noexport time.Duration — bound as GetTransportDelayBadUpQueueDelayMillis/SetTransportDelayBadUpQueueDelayMillis
	TransportDelayBadUpQueueDelay time.Duration
	//gomobile:noexport time.Duration — bound as GetTransportDelayBadDownQueueDelayMillis/SetTransportDelayBadDownQueueDelayMillis
	TransportDelayBadDownQueueDelay time.Duration
	// the reported quality is a multiple of the step. A worse level is
	// reported at once; a better one once the quality is the hysteresis
	// below the level's band (§10.3)
	TransportDelayQualityStep       float64
	TransportDelayQualityHysteresis float64
	// the connect stall, how long the window goes without a transport
	// connecting while it is trying to connect, where both directions'
	// quality reaches 0 (at or below good) and 1 (at or above bad)
	// (transport_connect.go)
	//
	//gomobile:noexport time.Duration — bound as GetTransportDelayGoodConnectStallMillis/SetTransportDelayGoodConnectStallMillis
	TransportDelayGoodConnectStall time.Duration
	//gomobile:noexport time.Duration — bound as GetTransportDelayBadConnectStallMillis/SetTransportDelayBadConnectStallMillis
	TransportDelayBadConnectStall time.Duration
	// a transport that connects within this long of starting its attempt
	// clears the stalls that ended before the attempt; zero or less clears
	// none early
	//
	//gomobile:noexport time.Duration — bound as GetTransportDelayPromptConnectTimeoutMillis/SetTransportDelayPromptConnectTimeoutMillis
	TransportDelayPromptConnectTimeout time.Duration
	// How long a gap between two readings of a stall is a pause of the process,
	// as the device slept, which is no time spent connecting
	// (transport_connect.go). During a stall they are a second apart. Non-positive
	// counts every gap. Unexported, so the bound settings and the c abi json do
	// not change.
	transportDelaySuspendTimeout time.Duration
	// the least time between two client limit holds RetryClientLimit ends.
	// Each retry is one dial the platform judges again, and a refusal starts a
	// new hold of at least 15 minutes, so this bounds the dials an app or a
	// user's repeated taps can make against the limit. The floor doubles with
	// each retry in a row, up to the platform's shortest hold. Zero or less
	// does not limit.
	//
	//gomobile:noexport time.Duration — bound as GetClientLimitRetryMinIntervalMillis/SetClientLimitRetryMinIntervalMillis
	ClientLimitRetryMinInterval time.Duration
	// the least time between two verification probes of the selected dns
	// preset on one connection (ADBLOCK3RD C6): the device probes after the
	// preset is applied and the tunnel resolver has answered or failed, and
	// again after a resolver generation change (a network change) at most
	// this often. A new selection or a new connection probes at once. Zero
	// or less probes at every generation change.
	//
	//gomobile:noexport time.Duration — bound as GetDnsResolverVerifyMinIntervalMillis/SetDnsResolverVerifyMinIntervalMillis
	DnsResolverVerifyMinInterval time.Duration
	// GeneratorFunc, when set, builds the multi client generator instead of
	// the default api generator
	//
	//gomobile:noexport func value — gomobile cannot bind funcs (only interfaces).
	// Go/headless hosts only; apps get the default api generator.
	GeneratorFunc func(specs []*connect.ProviderSpec) connect.MultiClientGenerator `json:"-"`
	// MultiClientIdentityStore, when set, persists the api generator's
	// window client identities so a process restart reuses them against the
	// same destinations — keeping provider-side NAT flows resumable
	// (PROXYDRAIN1.md §3.5). Only applies to the default api generator.
	//
	//gomobile:noexport connect.MultiClientIdentityStore is an interface from
	// another package, which gomobile does not bind. Go/headless hosts only.
	MultiClientIdentityStore connect.MultiClientIdentityStore `json:"-"`
	// SchedulerPauseDetector, when set, is the one scheduler-pause detector
	// the device's multi clients share with the other devices of their host,
	// instead of each running its own
	// (`connect.MultiClientSettings.SchedulerPauseDetector`). A host that runs
	// many devices in one process (the proxy service) sets one on all of them.
	// Nil makes the device one of its own. The device's window and provider
	// transports share it too, and are told by it when the host slept
	// (`connect.PlatformTransportSettings.SchedulerPauseDetector`).
	//
	//gomobile:noexport a pointer to another package's struct, which gomobile
	// does not bind. Go/headless hosts only.
	SchedulerPauseDetector *connect.SchedulerPauseDetector `json:"-"`
	// When set, the process's counters of what the device's windows do with
	// their window clients
	// (`connect.MultiClientSettings.WindowClientStats`). A host that runs many
	// devices in one process (the proxy service) sets one instance on all of
	// them and exports it. Nil counts nothing.
	//
	//gomobile:noexport a pointer to another package's struct, which gomobile
	// does not bind. Go/headless hosts only.
	WindowClientStats *connect.WindowClientStats `json:"-"`
	// Turns on a strict window's handover
	// (`connect.MultiClientSettings.StrictWindowHandover`) for every multi
	// client of the device: a window at its hard max builds no candidate the
	// hard max refuses, and a drained client hands its slot to its
	// replacement. On by default for every host (CPUOPT3 D2: the owner turned
	// it on for apps). It acts only on strict windows, which the low-memory
	// profile gives iOS, Android and the hosted proxy devices; other windows
	// plan as before either way. A host turns it off for an emergency:
	// gomobile hosts with setStrictWindowHandover(false) on
	// Sdk.defaultDeviceLocalSettings() and Sdk.newDeviceLocal, c abi hosts
	// with "StrictWindowHandover": false in the settings json, and the proxy
	// service with proxy.yml window_strict_handover: false.
	StrictWindowHandover bool
	// Keeps every window client's identity key local: the client sends no
	// `ClientKey` control (`connect.ClientSettings.SkipClientKeyPublication`),
	// so the platform writes no signed registration for it. A discovery window
	// builds a new client with a new key for each candidate, so a host that
	// runs many devices pays one stored registration per candidate. Only
	// for a host whose window clients' keys have no reader: encryption off and
	// no close-report domain, as on a hosted device. A reader that turns up
	// outranks this: a post-quantum performance profile raises the window
	// client's sessions to required, and connect publishes anyway. The device's
	// provider client doesn't read this and keeps publishing. Off by default and
	// out of the settings json. Only the proxy service sets it; gobind binds it
	// like any bool, and apps leave it off.
	KeepWindowClientKeysLocal bool `json:"-"`
	// Holds a discovery window's refill while the payer's balance refuses its
	// contracts (`connect.MultiClientSettings.OutOfBalanceRefillProbe`): after
	// a refusal with InsufficientBalance, each expansion step sends one
	// contract probe under the device's own credential instead of building
	// window clients, and a granted contract resumes the refill at once. Off
	// by default and out of the settings json. Only the proxy service sets it
	// (server CPUOPT4.md, Part B #1); gobind binds it like any bool, and apps
	// leave it off.
	OutOfBalanceRefillProbe bool `json:"-"`
	// Holds the refill of a discovery window whose device has had no user
	// activity for this long (`connect.MultiClientSettings.IdleRefillHold`):
	// its expansion builds nothing until the next user activity, which
	// expands it at once. Zero (the default, and what apps keep) refills
	// whether or not the user is active. Out of the settings json; only the
	// proxy service sets it.
	//gomobile:noexport Go-only hosted-device refill policy.
	IdleRefillHold time.Duration `json:"-"`
	// The host's own record of user activity on the device
	// (`connect.MultiClientSettings.UserActivitySince`), which the windows
	// read instead of the device's packets; the host calls
	// DeviceLocal.NoteUserActivity when it records activity. Nil reads the
	// device's packets. Only the proxy service sets it, because its hosted
	// devices' tuns send their own upkeep (DoH keepalive pings) through the
	// device.
	//gomobile:noexport Go-only host activity reader.
	UserActivitySince func(since time.Time) bool `json:"-"`
	// The host's record of whether the device has carried user traffic since
	// it opened (`connect.MultiClientSettings.UserTrafficCarried`): until it
	// has, the device's discovery windows hold one exit between them (the
	// cold hold), and the host calls DeviceLocal.NoteUserActivity at the
	// first traffic, which expands them at once. Nil, as apps keep it, forms
	// the windows in full from the start. Only the proxy service sets it, for
	// its hosted devices, many of which are opened and never carry a byte.
	//gomobile:noexport Go-only host traffic reader.
	UserTrafficCarried func() bool `json:"-"`
	// The exits that the host's held devices may add between them when a
	// device's first connection gets no answer
	// (`connect.MultiClientSettings.SilentExitHedgeBudget`). Nil, as apps keep
	// it, adds none. Out of the settings json; only the proxy service sets it,
	// one for all of its devices.
	//gomobile:noexport a pointer to another package's struct. Go hosts only.
	SilentExitHedgeBudget *connect.SilentExitHedgeBudget `json:"-"`
	// Counts how the devices that share it start
	// (`connect.MultiClientSettings.ColdStartStats`). Nil, as apps keep it,
	// counts nothing. Out of the settings json; only the proxy service sets it.
	//gomobile:noexport a pointer to another package's struct. Go hosts only.
	ColdStartStats *connect.ColdStartStats `json:"-"`
	// The capabilities the device's normal windows ask find-providers2 for
	// (`connect.MultiClientSettings.NormalWindowSelectors`). Nil keeps
	// connect's default, dualstack and dualproto, which apps keep. The proxy
	// service sets ipv4 and any for its hosted devices: their windows take
	// every provider by rank alone and build no limited window (owner,
	// 2026-11-13). Out of the settings json.
	//gomobile:noexport a pointer to another package's struct, which gomobile
	// does not bind. Go/headless hosts only.
	NormalWindowSelectors *connect.ProviderSelectors `json:"-"`
	// Gives the device's multi clients no limited window: a fraction of 0
	// (`connect.MultiClientSettings.LimitedWindowSizeFraction`) in place of
	// connect's default, which the developer override
	// (SetLimitedWindowSizeFraction, ResetLimitedWindowSizeFraction) does not
	// change. Off by default, as apps keep it. The proxy service turns it on
	// beside NormalWindowSelectors ipv4 and any. Out of the settings json.
	//gomobile:noexport Go-only hosted window policy.
	DisableLimitedWindow bool `json:"-"`
	// The size of the device's quality window
	// (`connect.MultiClientSettings.WindowSizes`), in place of the one its
	// memory profile gives it. Nil keeps the profile's, as apps keep it. A
	// performance profile that fixes a window sizes that window itself. The
	// proxy service sets a smaller one for the hosted devices of networks on
	// the free plan. Out of the settings json.
	//gomobile:noexport a pointer to another package's struct, which gomobile
	// does not bind. Go/headless hosts only.
	QualityWindowSize *connect.WindowSizeSettings `json:"-"`
	// The size of the device's speed window, as QualityWindowSize is the
	// quality window's. Out of the settings json.
	//gomobile:noexport a pointer to another package's struct, which gomobile
	// does not bind. Go/headless hosts only.
	SpeedWindowSize *connect.WindowSizeSettings `json:"-"`
	// ProviderDialContextSettings, when set, is applied to the provider carrier
	// and the exit NAT's TCP and UDP sockets. Headless integration harnesses use
	// it to bind every path of each provider to one distinct loopback source
	// identity while exercising the real tunnel stack on one host. Ordinary
	// applications leave it nil. A device whose space egresses through a proxy
	// (an sn miner's proxy slot) needs nothing here: its exit takes the space's
	// proxy and packet endpoint either way (applyProviderExitEgress).
	//
	//gomobile:noexport Go-only network dial seam.
	ProviderDialContextSettings *connect.DialContextSettings `json:"-"`
	// LocalDialContextSettings, when set, is applied to the TCP and UDP sockets
	// of the local route: what the device sends outside the tunnel, with route
	// local on, to an un-blocked destination, or over SMTP. Tests keep that
	// traffic in the process with it. Ordinary applications leave it nil. A
	// hosted device has no local route (HostedIncompatible); its host may
	// refuse every dial here as well, as the proxy service does.
	//
	//gomobile:noexport Go-only network dial seam.
	LocalDialContextSettings *connect.DialContextSettings `json:"-"`
	// DnsPumpHost overrides the public UDP/53 destination used by the DNS-pump
	// carrier. Integration hosts with a private or loopback Connect endpoint
	// must set this to their provisioned pump ingress; sending that endpoint's
	// TLS SNI through the production pump cannot route back to the private
	// server. Empty retains connect's production default.
	DnsPumpHost string
	// FIXME remove EnableRpc. Turn on RPC when RPC connections are set (receive net.Conn, send net.Conn)
	EnableRpc bool
	// KeyMaterial, when set, is applied to `ClientSettings` at construction
	KeyMaterial *DeviceLocalKeyMaterial `json:"-"`
	// DisableLogging silences the device and all nested components and
	// clients, for hosts embedding many devices in one process.
	// It overrides `ClientSettings.Log`.
	DisableLogging bool

	// HostedIncompatible, when true, hard-guards the setters that must never
	// change on a hosted (platform-embedded) device: route local, provide and
	// transport settings, plus the identity/rpc setters that only make sense
	// for a locally-owned device. The guarded setters become no-ops; their
	// getters and change listeners keep working. Hosted transport is pinned to
	// H1. This is defense in depth alongside
	// `DeviceLocalRpc.DisableHostedIncompatible`, which stops the
	// same operations at the rpc layer — either alone is sufficient, both
	// together mean nothing reachable can flip these on a hosted device.
	// A hosted device also refuses every endpoint a user names, since each is
	// dialed from the host and a cloud host must never dial a server a user
	// names: its private client strategy takes none of the space's VLESS
	// server, custom extender, manual extender addresses or bootstrap DoH
	// servers and refuses any added later (newHostedClientStrategy), no rpc
	// carries them, and its dns resolver settings, whose servers the host would
	// query, are guarded like the setters above. It keeps the built-in DoH
	// servers and the extenders a signed record verifies. Its host runs many
	// devices, so its window transports spread their pings over the ping
	// interval (windowPlatformTransportSettings).
	HostedIncompatible bool

	// What of the device role this device is built without: nothing but in a test
	// (device_sidecar_parts.go).
	bridgeWithout deviceBridgeParts
	// Builds the device role's bridge in place of device.NewBridge. Nil builds
	// the real one.
	testingNewDeviceBridge deviceBridgeConstructor
	// The VPN component's own container directory, absolute, where its
	// forwarding roles keep their sealed stores (sidecar §18.6's posture row,
	// DESIGN-DETAILS 4.2.2): the extension's own container on Apple, never the
	// app group; the VPN service's files on Android; the app service's state
	// directory on Windows and Linux. Empty, or with no forwarding key store
	// (SetForwardKeyStore), the device sets no forwarding up and keeps the
	// device role's store under the network space's storage path.
	ForwardStateDir string
	// The VPN component's forwarding key store (device_sidecar_forward_keys.go),
	// set by SetForwardKeyStore.
	forwardKeyStore SidecarForwardKeyStore
	// The forwarding roles' tunables; nil takes the defaults.
	forwardingSettings *deviceForwardingSettings
	// Adjusts what the forwarding roles' Forwarders are built over (a test's
	// transport and urls). Nil adjusts nothing.
	testingForwardingDeps func(deps *deviceForwardingDeps)
	// A test's count of the bridge status notifications, called at each before
	// any listener is looked up. Nil counts none.
	testingBridgeStatusNotify func()

	// HostedSmtpAttempt, when set on a hosted device, is called when one of its
	// multi clients refuses a packet to SMTP's port 25 (connect
	// NeverLocalSmtpAttempt): at most once per
	// MultiClientSettings.NeverLocalSmtpAttemptInterval (a minute by default)
	// per multi client, so a host hears a repeat after its first warning. The
	// call carries nothing of the packet: no address, port or content. It runs
	// on the send path and must not block.
	//
	//gomobile:noexport Go-only host hook.
	HostedSmtpAttempt func() `json:"-"`
	// SpeedCheckGate, when set, is asked before each test of the connected
	// providers: an Optimize run, once for all of its passes, or the Advanced
	// editor's test. allowed false starts none. release gives an allowed one
	// back when it has ended, and may be nil. A host of many devices bounds
	// here how often a device tests, and how many test at once. It must not
	// block. nil allows every one.
	//
	//gomobile:noexport Go-only host hook.
	SpeedCheckGate func() (release func(), allowed bool) `json:"-"`
	// FixedConnectLocation, when set on a hosted device, is the location the
	// device keeps: a remote can disconnect it and connect it again, and
	// change nothing else of its destination (device_local_fixed_location.go).
	// The host sets the location itself, and answers the new one here before
	// it moves the device. A nil answer lets no remote connect it. It runs
	// under the device's locks and must not block.
	//
	//gomobile:noexport Go-only host hook.
	FixedConnectLocation func() *ConnectLocation `json:"-"`

	// UseExperimentalTunnelAddress, when set, assigns the TUN interface the
	// 10.a.b.150 (RFC1918, DHCP-shaped) address of connect.TunnelLocalIpv4
	// instead of drawing from connect's 169.254/16 pool. 10.x is private, so the
	// browser's mDNS obfuscation masks it in WebRTC peer discovery. The host is
	// the same on every device, so an app that carries the address in its
	// payloads, where no nat reaches, cannot mark the device by it. Providers
	// never read it: packets leave from the tunnel nat's entries
	// (connect tunnel_nat.go).
	// EXPERIMENT: defaults true for now (testing).
	UseExperimentalTunnelAddress bool

	//gomobile:noexport connect.ClientSettings is a struct from another package,
	// which gomobile does not bind — the whole embedded block (and every
	// field promoted from it) is absent on android/apple. Apps configure the
	// client through the constructors and the setters on DeviceLocal instead.
	connect.ClientSettings `json:"-"`

	// Deprecated: has no effect any more. Removed with the next module path.
	ProviderSendBorrowByteCount int64
	// Deprecated: has no effect any more. Removed with the next module path.
	ProviderFamilyTransportsWhileNotProviding bool
}

// compile check that DeviceLocal conforms to Device, device, and ViewControllerManager
var _ Device = (*DeviceLocal)(nil)
var _ device = (*DeviceLocal)(nil)
var _ ViewControllerManager = (*DeviceLocal)(nil)

type deviceMultiClientGenerator interface {
	CloseAndWait(context.Context) error
}

type DeviceLocal struct {
	peerKeyPinStore *boundedPeerClientKeyPinStore
	sockets         deviceSockets
	// The sockets that leave only through the remote route
	// (socket_tunnel_only.go), with their own private tun, and the packets
	// their pump dropped because the route had no remote.
	tunnelOnlySockets         deviceSockets
	tunnelOnlyDropPacketCount atomic.Int64

	networkSpace *NetworkSpace
	// api is the credential session used by this device. Ordinary app devices
	// use the NetworkSpace API directly. Hosted devices own both a credential
	// session and a control strategy, so neither authentication nor dial/DoH
	// admission can cross device boundaries.
	api                *Api
	ownsApi            bool
	ownsClientStrategy bool

	ctx    context.Context
	cancel context.CancelFunc

	byJwt string
	// why the server ended this device's sign-in, set before its AuthLogout
	// listeners run (GetAuthLogoutCause)
	authLogoutCause string
	// The network of the client this device was built for, empty when its
	// credential names none. Fixed at construction: the identity the device
	// makes belongs to this network (DeviceLocalKeyMaterial).
	networkId        string
	apiJwtRefreshSub Sub
	apiAuthLogoutSub Sub
	// Releases this device's binding of the space's gated release fetch to
	// its client token (extender_release_space.go). Set at construction.
	extenderReleaseUnbind func()
	authPublication       *deviceAuthPublicationGate
	// Explicit key saves are separate from preference autosave. Capture and
	// commit one current value at a time without holding callback/native locks.
	providerKeySaveLock sync.Mutex
	// Serializes the hand-over of the provide mode to the provider, each
	// reading the mode afresh, so the last hand-over carries the mode as it is
	// now and a stale one never lands after it: the provider's attestor
	// follows what it is handed. Always taken before stateLock.
	providerProvideModeLock sync.Mutex
	// Test-only barriers surround the final owner admission and real commit.
	// The former is outside auth locks; the latter runs under paired locks.
	testingBeforeProviderKeySaveAdmission func(string)
	testingAfterProviderKeySaveCommit     func(string)
	// Explicit preference operations serialize storage and live application.
	// Observers run after this lock is released and may reenter the device.
	preferenceMutationLock  sync.Mutex
	autoSave                bool
	preferenceSaveSequence  int64
	lastLocalStateSave      *DeviceLocalSaveResult
	localStateSaveListeners *connect.CallbackList[LocalStateSaveListener]
	// Tests pause checked observations before the final owner admission.
	testingBeforePreferenceApply func()
	// Observes H3 composition outside stateLock; preference serialization remains held.
	testingBeforeH3WindowComposition func()
	// Holds only the shared scalar publication before its final owner check.
	testingBeforeGlobalPreferenceApply func(string)
	// Holds an upload before it zips the log files.
	testingBeforeUploadLogs func()
	// platformUrl string
	// apiUrl      string

	deviceDescription string
	deviceSpec        string
	appVersion        string

	settings *DeviceLocalSettings
	log      connect.Logger

	clientId   connect.Id
	instanceId connect.Id

	// tunnelLocalAddress is the address the platform assigns to the TUN interface.
	// The 10.a.b.150 (RFC1918, DHCP-shaped) of connect.TunnelLocalIpv4 when
	// settings.UseExperimentalTunnelAddress is set (default on for now), the
	// same on every device on the same kind of network; otherwise reserved from
	// connect's shared local-address pool at construction (released in Close)
	// so it never collides with an IpMux-reserved address. The IPv6 counterpart
	// is one address for every device (tunnel_address_ipv6.go). Providers
	// never read either: packets leave from tunnelNat's entries.
	tunnelLocalAddress netip.Addr
	// tunnelNat shows the providers of the device's windows, for each
	// connection of its tuns, an entry of connect's reserved list drawn for
	// that connection (connect tunnel_nat.go), and drops a packet from an
	// address it does not hold. Every multi client the device builds shares
	// it. The platform tun's addresses are held for the device's life, every
	// other tun's from its creation to its close.
	tunnelNat *connect.TunnelNat
	// upgradeMuxTunnelNatUnmap releases the upgrade mux tun's addresses
	// (closeUpgradeMuxWithLock).
	upgradeMuxTunnelNatUnmap func()

	// tunnelDnsSetting is the DNS config the platform applies to the TUN. It
	// defaults to the URnetwork-owned plain-DNS identity: UpgradeMux claims :53
	// before that address is reached, and Android does not recognize it as a
	// public resolver to opportunistically encrypt around the mux.
	tunnelDnsSetting *TunnelDnsSetting

	clientStrategy *connect.ClientStrategy

	generatorFunc             func(specs []*connect.ProviderSpec) connect.MultiClientGenerator
	apiMultiClientGenerator   *connect.ApiMultiClientGenerator
	ownedMultiClientGenerator deviceMultiClientGenerator
	provider                  *deviceLocalProvider
	// provider, for a reader that must not wait on stateLock (SetProvidePaused):
	// set at construction and cleared by close, with it
	currentProvider atomic.Pointer[deviceLocalProvider]
	// the enabled subprotocols and their listeners (device_local_subprotocol.go)
	subprotocols *deviceLocalSubprotocols

	stats *DeviceStats

	deviceLocalRpcManager *deviceLocalRpcManager
	securityPolicyMonitor *securityPolicyMonitor
	// current listener config, so SetRpcServer is a no-op (no rebind that would
	// drop live connections) when the same server is re-applied
	rpcHostPort      string
	rpcServerPem     string
	rpcClientCertPem string

	stateLock sync.Mutex
	closeOnce sync.Once
	closed    bool

	// Constructor workers are admitted before publication. Later retirement is
	// admitted under stateLock before close() releases it with closed=true;
	// Close starts its join only after closeOnce.Do returns. Destination setters
	// check closed under that same lock, so their Add cannot race a zero Wait.
	// The memory sampler and the blocker updater are joined on their own done
	// channels instead (waitLifecycleWorkers).
	lifecycleWorkers  sync.WaitGroup
	lifecycleJoinOnce sync.Once
	lifecycleDone     chan struct{}
	// stateLockGoid atomic.Int64

	// reconnects when launched. Replaced, never changed in place, under
	// stateLock (setConnectLocationWithLock)
	connectLocation *ConnectLocation
	// connectLocation for GetConnectLocation, which reads it without stateLock
	connectLocationValue atomic.Pointer[ConnectLocation]
	defaultLocation      *ConnectLocation // persisting the location after the client has disconnected
	// SetDestination is also used by app/extension state synchronization.
	// Keep the installed transport identity so an equivalent sync does not
	// close and recreate the entire mux + multi-client provider window.
	destinationInitialized      bool
	destinationSpecsFingerprint string
	// the user's own specs of the installed destination, which Unique IP's
	// pin replaces on the connection (device_local_unique_exit.go). Guarded by
	// stateLock
	destinationUserSpecs *ProviderSpecList
	// the fingerprint of the user's own specs of the installed destination,
	// whatever Unique IP pins (device_local_removed_providers.go). Guarded by
	// stateLock
	destinationUserFingerprint string
	// the providers the user removed from this connection, and the
	// destination they were removed from, kept out of a rebuilt connection to
	// the same destination (device_local_removed_providers.go). Guarded by
	// stateLock
	connectionRemovedProviders   map[connect.Id]time.Time
	connectionRemovedFingerprint string
	// orders the stores of the removals, and whether the kept ones were
	// loaded. Guarded by stateLock
	connectionRemovedGeneration uint64
	removedProvidersLoaded      bool
	// how long removals hold and how many are kept, and their clock
	removedProvidersSettings *removedProvidersSettings
	removedProvidersNow      func() time.Time
	// set while the automatic network retry rebuilds the connection, which is
	// the same connection again. Guarded by preferenceMutationLock
	networkRetryRebuilding bool
	// Changes only when SetDestination actually replaces the destination
	// transport. An equivalent state replay leaves it untouched; an explicit
	// Reconnect advances it even when the location is the same. Guarded by
	// stateLock and surfaced with every WindowStatus.
	connectionGeneration int64

	performanceProfile *PerformanceProfile
	// The post quantum setting of performanceProfile, which the device's DoH
	// lookups read at each lookup without the state lock: the mux's
	// (DnsUpgradeSettings.PostQuantumRequired) and the sockets'. Set under
	// stateLock with performanceProfile.
	postQuantumEncryption atomic.Bool
	// Fixed-ring primitive telemetry for memory-targeted mobile devices. Nil
	// outside the mobile policy; its goroutine follows self.ctx, and
	// memorySamplerDone closes when it has ended (waitLifecycleWorkers).
	memorySampler                 *mobileMemorySampler
	memorySamplerDone             <-chan struct{}
	platformTransportReceiveStats *connect.PlatformTransportReceiveStats
	// Shared by every outbound window/generation, separate from provider H1.
	h1ConnectionStats connect.H1ConnectionStats
	// the app's rpc connections open now, and accepted for the device's
	// life, whichever rpc manager served them (deviceLocalRpcManager.run);
	// the startup trace reads them (startup_trace.go)
	appRpcConnectionCount atomic.Int64
	appRpcAcceptedCount   atomic.Int64
	// transferDiagStats is the shared p2p data-plane counter set of the
	// build-time transfer diagnostic seam (transfer_diag.go); nil unless on.
	transferDiagStats *connect.P2pDataPlaneStats
	// transferDiagAllowDirect, when set, overrides direct (p2p) mode for the
	// next window (a relay-only control for the rig); nil leaves the
	// performance profile and the same-network force in charge.
	transferDiagAllowDirect *bool
	// transferDiagDeferTimeoutResend overrides FLIGHTGATEFIX §13.5's setting
	// for clients built after it is set; nil leaves the build's default.
	transferDiagDeferTimeoutResend *bool
	// Aggregate packet ownership is the remaining active-load risk after
	// per-flow queue bounds. This gate exists on memory-targeted mobile devices;
	// server/default paths retain their original admission and hot path.
	mobilePacketPressure           *mobilePacketPressureGate
	mobilePacketPressureDropCount  atomic.Int64
	mobilePacketPressureDropBytes  atomic.Int64
	mobilePacketPressureAckAdmits  atomic.Int64
	mobilePacketPressureAckDrops   atomic.Int64
	mobilePacketPressureOtherDrops atomic.Int64
	// The flow opener rate at the packet entry (device_local_flow_opener.go),
	// sized from the memory target. nil with no target: every opener passes.
	flowOpenerLimiter *flowOpenerLimiter

	// when nil, packets get routed to the local user nat
	remoteUserNatClient connect.UserNatClient
	// The current multi client, for NoteUserActivity, which the host calls on
	// its traffic path without the state lock. Set and cleared with
	// remoteUserNatClient.
	activityMultiClient atomic.Pointer[connect.RemoteUserNatMultiClient]
	contractStatusSub   func()
	windowMonitorSub    func()
	// the delay stats of the current multi client generation
	// (device_local_transport_delay.go)
	transportDelayStatsSub func()
	// the window of those stats, guarded by its own lock so a transport
	// goroutine never takes stateLock, and the wake of watchTransportDelay
	transportDelay       *transportDelayWindow
	transportDelayNotify chan struct{}
	// the connect state of the current generation's window transports, which
	// the generator reports as it builds them (transport_connect.go). Guarded
	// by its own lock, so the generator's setup path never takes stateLock
	transportConnect *transportConnectWindow

	// a stable windowMonitor instance per remoteUserNatClient for the
	// fixed/empty monitor types (see cachedWindowMonitorWithLock). Guarded by
	// its own leaf lock, which windowMonitor() takes inside stateLock.
	windowMonitorCacheLock   sync.Mutex
	windowMonitorCacheClient connect.UserNatClient
	windowMonitorCache       windowMonitor

	// upgradeMux interposes on `remoteUserNatClient` (the exit/egress path) to
	// intercept and upgrade plaintext DNS (UDP/53) and HTTP (TCP/80). It is created and
	// torn down with `remoteUserNatClient`. When set, the send path runs through it (it
	// claims DNS/HTTP, else forwards to `remoteUserNatClient`) and the multi-client's
	// receive callback is the mux's `Receive`. nil => no interposition.
	upgradeMux         *connect.UpgradeMux
	upgradeMuxSettings *connect.UpgradeMuxSettings
	// The settings actually applied to the selected mux. A nil future setting
	// disables the mux only on rebuild, not the still-live packet interceptor.
	upgradeMuxLiveSettings *connect.UpgradeMuxSettings
	// The dns selection the mux settings derive from, and the status of the
	// resolver and its verification (dns_resolver_status.go). Guarded by
	// stateLock.
	dnsResolver dnsResolverStatusTracker
	// When set, replaces the live mux's ProbeDnsResolver for the
	// verification probe. Production never sets it.
	testingDnsResolverProbe func(ctx context.Context, upgradeMux *connect.UpgradeMux, name string) []connect.DnsResolverProbeResult

	// dnsMemoryTarget is the dns share of the device memory target: one live
	// byte budget shared by the device's resolver caches across mux rebuilds
	// (in-flight accounting carries over). stamped into the mux settings at
	// mux construction.
	dnsMemoryTarget *connect.MemoryTarget

	// platformTransportBudget is shared by every provider and destination
	// carrier owned by this DeviceLocal, and by no other DeviceLocal. Its size
	// is derived from MemoryTargetByteCount.
	platformTransportBudget *connect.PlatformTransportBudget
	// what one window carrier and one provider carrier claim of it, for the
	// transport statuses (transport_status.go)
	windowTransportStatusClaims   deviceTransportStatusClaims
	providerTransportStatusClaims deviceTransportStatusClaims
	transferMemory                *deviceLocalTransferMemory
	// the budgets of the rpc queues, which every rpc server of the device
	// shares (device_rpc_queue_memory.go); nil without a memory target
	rpcQueueMemory *deviceRpcQueueMemory
	// Shrinks the transfer root while the process's footprint nears its
	// limit (memory_brake.go). Nil when the settings leave it off.
	// Immutable after construction.
	memoryBrake *memoryBrake
	// The window sizes the multi client was last built with, for the
	// extension's memory report (memory_report.go). Guarded by stateLock.
	memoryReportWindowSizes memoryReportWindowSizes
	// At most one deferred constructor waits for shared root space. Its channel
	// joins that admission worker without waiting on unrelated device work.
	// Guarded by stateLock; nil means no admission worker is pending.
	remoteUserNatProviderMemoryWaitDone <-chan struct{}

	// dohServerScoresSeed is the per-DoH-server success ordering carried into
	// each mux build: loaded from local storage at construction (the last
	// session's experience) and refreshed from the live mux at teardown —
	// which also persists it for the next session. Guarded by stateLock.
	dohServerScoresSeed map[string]float64

	// performanceDegraded is the host's degraded-performance state (low power
	// mode, thermal throttling, constrained network), reported by the apps
	// via SetPerformanceDegraded; carried into each window build and
	// forwarded live so the liveness probe timings ease on a slow device.
	performanceDegraded atomic.Bool

	// The network changes NetworkChanged admits, at most one pending. The
	// device delivers each on its own goroutine (deliverNetworkChanges): a
	// host reports them from its ui thread, and a delivery takes stateLock
	// and closes pooled connections. A change admitted while one is pending
	// rides on it, since a delivery acts on the state it finds.
	networkChangeRequests chan struct{}

	// the app and network state the apps report, which declines the
	// platform's advisory moves (device_local_move.go). Shared with the
	// provider and every window transport.
	moveDecline *deviceLocalMoveDecline

	// windowIdentityStore, when the device owns its storage (not hosted, not
	// host-provided), persists the window client identities so a relaunch
	// that reconnects to the same destination after a process restart can
	// reuse them (see window_identity_store.go). Each generator receives an
	// immutable connect-spec scope. nil when unavailable.
	windowIdentityStore            *localStateWindowIdentityStore
	windowIdentityStoreGenerations *windowIdentityStoreGenerations

	// sendRoute is an immutable snapshot of the routing fields read on the
	// per-packet send path (`remoteUserNatClient`, `routeLocal`, `provider`).
	// it is rebuilt under `stateLock` (via `updateSendRouteWithLock`) whenever
	// any of those change, and read lock-free by `sendPacket`, so the hot path
	// does not take `stateLock` once per packet just to read rarely-changing
	// configuration. GetConnectEnabled reads it too: it is published once at
	// the end of a destination change, so a reader never sees the gap between
	// the window that closes and the one that replaces it.
	sendRoute atomic.Pointer[deviceLocalSendRoute]

	// the keyless device role (device_sidecar.go): its owner, set at
	// construction and never nil, and under `stateLock` the bridge the send
	// route holds, nil off, in legacy and once closed, the zone each mux holds
	// for it, and the routes it exports with the number of the read they came
	// from
	bridgeOwner            *deviceLocalBridgeOwner
	bridge                 deviceBridge
	bridgeZone             connect.LocalZone
	bridgeRoutes           []netip.Prefix
	bridgeRoutesReadNumber uint64
	// the bridge status listeners (device_sidecar_channel.go), made at the first
	bridgeStatusListenersOnce   sync.Once
	bridgeStatusChangeListeners *connect.CallbackList[BridgeStatusChangeListener]
	// numbers each read of a bridge's routes, so an older read never replaces
	// a newer one
	bridgeReadNumber atomic.Uint64

	// the exit NAT, which egresses other clients' flows, and the device role's
	// bridge whose hook it holds, nil while it holds none
	// (device_sidecar_exit.go); both under `stateLock`, and they change
	// together
	remoteUserNatProviderLocalUserNat *connect.LocalUserNat
	remoteUserNatProviderEgressBridge deviceBridge
	remoteUserNatProvider             *connect.RemoteUserNatProvider
	// Whether remoteUserNatProvider is set, written beside it under stateLock
	// and read by GetProvideEnabled without it.
	provideEnabled atomic.Bool
	// A saturation rotation detaches its provider before joining it. Keep the
	// retiring pointer in packet-stat snapshots until its final cumulative
	// value is folded into the base, and block replacement until both old NAT
	// layers have joined.
	retiringRemoteUserNatProvider           *connect.RemoteUserNatProvider
	remoteUserNatProviderGeneration         uint64
	remoteUserNatProviderRotationPending    bool
	remoteUserNatProviderRotationGeneration uint64
	// Test-only rotation barriers and final counter seam. Nil is a production
	// no-op; hooks always run outside stateLock.
	beforeRemoteUserNatProviderRotationJoinForTest func()
	beforeRemoteUserNatProviderPacketStatsForTest  func()
	remoteUserNatProviderFinalPacketStatsForTest   func(*connect.RemoteUserNatProvider) *connect.PacketStats
	remoteUserNatProviderCloseFinalStatsForTest    func(*connect.RemoteUserNatProvider) *connect.PacketStats
	newRemoteUserNatProviderForTest                func(
		*connect.Client,
		*connect.LocalUserNat,
		*connect.RemoteUserNatProviderSettings,
	) *connect.RemoteUserNatProvider

	// the ad/tracker blocker, shared by the upgrade mux (dns hostnames) and
	// the multi client (ips and reverse-index hostnames). a stable field:
	// the mux and multi client are torn down and rebuilt on every
	// destination change, and the blocker (with its enabled state) survives
	// the rebuilds and is re-wired into the fresh instances.
	blocker connect.Blocker
	// the split tunnel bypass (connect split_bypass.go): native DNS for the
	// names a host bypass decides, and the bypass while the kill switch holds
	// traffic with no window. Nil on a hosted device, which never routes
	// locally. Lives as long as the device
	splitBypass *connect.SplitBypass
	// keeps the blocker's data set current from the network while the
	// blocker is enabled (device_local_blocker_update.go). nil on a hosted
	// device, on a space without local state, and while connect has no
	// production signing key
	blockerUpdater *connect.BlockerUpdater

	routeLocal           bool
	canShowRatingDialog  bool
	canPromptIntroFunnel bool
	canRefer             bool
	allowForeground      bool

	provideMode        ProvideMode
	provideControlMode ProvideControlMode // auto, always, network, never
	provideNetworkMode ProvideNetworkMode // wifi, cellular
	// routeLocal and the provide modes for their getters, which read them
	// without stateLock. Set under stateLock whenever one of them changes
	// (updateHostSettingsWithLock).
	hostSettings atomic.Pointer[deviceLocalHostSettings]
	// The host's own state, reported from its ui thread, which must not wait on
	// stateLock: a destination change holds it while it builds its window.
	// Read and written without it.
	offline                  atomic.Bool
	vpnInterfaceWhileOffline atomic.Bool
	tunnelStarted            atomic.Bool
	// always use extenders (device_local_extender_always.go): the value this
	// device last applied to its strategy, read with no lock
	alwaysUseExtenders atomic.Bool
	// whether the host ever called SetOffline. Before that, offline is only
	// DefaultOffline and says nothing about the network (noNetwork)
	offlineReported atomic.Bool
	// the network changes the host reports, for the device's own components
	// (device_network_change.go)
	networkChangeListeners *connect.CallbackList[networkChangeListener]
	// retries a failed connect when the network changes
	// (device_local_network_retry.go). Set by the constructor
	networkRetry *networkRetry
	// the tests' stand-in for whether the window gave up; nil reads the
	// window's status
	testingNetworkRetryWindowFailed atomic.Pointer[func() bool]
	// The provider extender setting on a space that keeps no local state
	// (F3): set by SetProvideExtender and held for the life of the device,
	// with settings.DefaultProvideExtender in force until it is set. A space
	// with local state stores the setting there instead.
	provideExtenderSet bool
	provideExtender    bool
	// The lag.dev measurements setting on a space that keeps no local state
	// (lag.dev/PLAN.md C4): set by SetMeasurementsEnabled and held for the
	// life of the device, on until it is set. A space with local state stores
	// the setting there instead.
	measurementsEnabledSet bool
	measurementsEnabled    bool
	// The router port mapping setting on a space that keeps no local state
	// (connect EXTENDER.md S10): set by SetProvideExtenderPortMapping and held
	// for the life of the device, with settings.DefaultProvideExtenderPortMapping
	// in force until it is set. A space with local state stores it there.
	provideExtenderPortMappingSet bool
	provideExtenderPortMapping    bool

	orderedContractStatusUpdates []*contractStatusUpdate
	// Never nil once the device is built. Replaced, never changed in place,
	// under stateLock, and read by GetContractStatus without it.
	netContractStatus atomic.Pointer[ContractStatus]
	// rate-limit the `[contract]error` lines, one throttle per kind
	insufficientBalanceLogThrottle contractErrorLogThrottle
	noPermissionLogThrottle        contractErrorLogThrottle
	// the WindowStatus the listeners and the readers both know last: the one
	// dispatched to listeners, or nil once GetWindowStatus answered another. the
	// monitor fires an event for transitions that do not change the derived
	// status — notably a terminal provider state for a client that was never
	// added, whose delete is a no-op — so the emit is gated on an actual change.
	// an ungated emit re-sends an identical snapshot, and on the remote device
	// path each one also crosses the rpc boundary. GetWindowStatus reads the
	// window as it is, ahead of an event still on its way: a reader can see a
	// window with no provider, and the event then find the window back as the
	// listeners were last told. gated on what they were told alone, the emit
	// left that reader waiting for a change that had come. guarded by
	// windowStatusLock, which spans the read of the window and the compare, so
	// an event after a reader's answer is judged against it. stateLock is
	// never taken under windowStatusLock, so a reader doesn't wait for a
	// destination change, and it is held across no listener call
	windowStatusLock sync.Mutex
	lastWindowStatus *WindowStatus
	// The window a WindowStatus is read from, and its connection's generation,
	// read together without stateLock. Set under stateLock whenever either
	// changes (updateWindowSourceWithLock).
	windowSource atomic.Pointer[deviceLocalWindowSource]
	// The device's measure of the platform's clock (connect platform_clock.go):
	// the provider client, every window client and their control answers
	// measure into it, and every one of them judges signed deadlines on it, so
	// the provider judges the contracts it is handed on what the windows
	// measured. WindowStatus carries its skew to the app (device_clock.go).
	platformClock *connect.PlatformClock
	// ends the skew listener at close
	platformClockSkewUnsub func()

	// insertion ordered, unique by override id
	blockActionOverrides []*BlockActionOverride
	// the platform flow-owner resolver for per-app pinning; re-applied to
	// every multi client the device builds, filtered to the pinned apps
	// (pinnedOnlyFlowOwnerLookup)
	flowOwnerLookup FlowOwnerLookup
	// the pinned app ids the installed lookup answers for, from the
	// overrides; the lookup is installed only while this is non-empty
	flowOwnerPinnedAppIds []string
	// Client and provider carrier policies are restored before either side
	// constructs a platform transport. They survive destination rebuilds and
	// are cloned at every public boundary.
	transportSettings         *TransportSettings
	providerTransportSettings *TransportSettings
	// the runtime reliability override, nil when none is set; re-applied to
	// every multi client the device builds. The override lives on the multi
	// client, which is rebuilt on every connect, so without this copy a
	// developer-menu experiment set before connecting -- or simply surviving
	// a reconnect -- would evaporate silently
	reliabilitySettings *connect.ReliabilitySettings
	// the runtime limited window fraction, nil when none is set; built into
	// every multi client's settings for the same reason as the reliability
	// override (SetLimitedWindowSizeFraction)
	limitedWindowSizeFraction *float64
	// routingTier is the persisted RoutingTier dial (off/light/full, see
	// routing_tier.go), stored as a bare int for the same reason
	// SetRoutingTier takes one. Zero value is RoutingTierOff, so a device that
	// never restores a persisted tier (fresh install) gets legacy behavior.
	// Baked into settings at every window build (see SetDestination) and
	// pushed live via SetReliabilitySettings on SetRoutingTier
	routingTier int
	// the recent routing decisions, newest last, gated by
	// `BlockActionWindowDuration`/`BlockActionWindowMaxCount`, packed while
	// none listens (device_local_traffic_window_memory.go)
	blockActions []blockActionEntry
	// the recent dns lookups, oldest first, gated by the same two settings
	// (dns_lookup.go), and the removal of the live mux's lookup callback
	dnsLookups   dnsLookupRing
	dnsLookupSub func()
	// what the two windows above hold, set with stateLock at each change of
	// either (trafficWindowChangedWithLock)
	trafficWindowByteCount atomic.Int64
	// packet stats accumulated from closed clients. the live client's
	// stats are added on top
	packetStatsBase                    connect.PacketStats
	mobileMemoryClientTrafficByteCount ByteCount
	netBlockStats                      BlockStats
	// contracts of the current client. the contracts die with the client
	contracts *deviceContractTracker

	// provider packet stats accumulated from closed provider user nats
	// (provide disabled). the live provider user nat's stats are added on top
	providerPacketStatsBase              connect.PacketStats
	mobileMemoryProviderTrafficByteCount ByteCount
	// the remote bytes of the provider packet stats last fed to the share
	// meter, the data the device carried for others (provide_share.go)
	provideShareRemoteByteCount ByteCount
	// the share limits the provider runs under, nil without a provider
	// (device_local_provide_share.go). Set at construction.
	provideShare *deviceLocalProvideShare
	// the pause the platform asked for (SetProvidePaused): the battery and
	// power policy. The provider is paused while this or the share budget
	// holds (applyProvidePaused).
	// Read and written without stateLock, as offline.
	platformProvidePaused atomic.Bool
	// contracts of the provider client, which lives as long as the device
	providerContracts *deviceContractTracker
	// shared by both trackers: signaled when an update leaves something for
	// `runContractStatsFlush` to carry out, so the settled loop can park
	contractStatsFlushWake chan struct{}
	// Observes each pass of `runContractStatsFlush`. Nil in production.
	contractStatsFlushPassForTest atomic.Pointer[func()]

	// packet counts on the fallback local route (no remote client)
	localFallbackEgressPacketCount  atomic.Int64
	localFallbackEgressByteCount    atomic.Int64
	localFallbackIngressPacketCount atomic.Int64
	localFallbackIngressByteCount   atomic.Int64

	blockActionSub        func()
	packetStatsSub        func()
	contractStatsEventSub func()
	peerIdentitySub       func()

	providerPacketStatsSub        func()
	providerContractStatsEventSub func()

	receiveCallbacks            *connect.CallbackList[connect.ReceivePacketFunction]
	receivePacketsCallbacks     *connect.CallbackList[connect.ReceivePacketsFunction]
	receivePacketBatchCallbacks *connect.CallbackList[receivePacketBatchFunction]

	// probeSuiteState owns the in-app test suite. It pumps its own userspace
	// tun through this device, so probes take the same exits as real traffic
	// -- see probe_suite.go for why an ordinary http client cannot.
	probeSuiteState *probeSuite

	canShowRatingDialogChangeListeners       *connect.CallbackList[CanShowRatingDialogChangeListener]
	canPromptIntroFunnelChangeListeners      *connect.CallbackList[CanPromptIntroFunnelChangeListener]
	sn                                       *deviceSn
	allowForegroundChangeListeners           *connect.CallbackList[AllowForegroundChangeListener]
	canReferChangeListeners                  *connect.CallbackList[CanReferChangeListener]
	provideModeChangeListeners               *connect.CallbackList[ProvideModeChangeListener]
	provideChangeListeners                   *connect.CallbackList[ProvideChangeListener]
	provideControlModeChangeListeners        *connect.CallbackList[ProvideControlModeChangeListener]
	performanceProfileChangeListeners        *connect.CallbackList[PerformanceProfileChangeListener]
	providerIdentityChangeListeners          *connect.CallbackList[ProviderIdentityChangeListener]
	connectedProviderLocationChangeListeners *connect.CallbackList[ConnectedProviderLocationChangeListener]
	providePausedChangeListeners             *connect.CallbackList[ProvidePausedChangeListener]
	provideNetworkModeChangeListeners        *connect.CallbackList[ProvideNetworkModeChangeListener]
	offlineChangeListeners                   *connect.CallbackList[OfflineChangeListener]
	vpnInterfaceWhileOfflineChangeListeners  *connect.CallbackList[VpnInterfaceWhileOfflineChangeListener]
	connectChangeListeners                   *connect.CallbackList[ConnectChangeListener]
	routeLocalChangeListeners                *connect.CallbackList[RouteLocalChangeListener]
	blockerEnabledChangeListeners            *connect.CallbackList[BlockerEnabledChangeListener]
	connectLocationChangeListeners           *connect.CallbackList[ConnectLocationChangeListener]
	defaultLocationChangeListeners           *connect.CallbackList[DefaultLocationChangeListener]
	provideSecretKeysListeners               *connect.CallbackList[ProvideSecretKeysListener]
	tunnelChangeListeners                    *connect.CallbackList[TunnelChangeListener]
	contractStatusChangeListeners            *connect.CallbackList[ContractStatusChangeListener]
	windowStatusChangeListeners              *connect.CallbackList[WindowStatusChangeListener]
	extenderProvideStatusChangeListeners     *connect.CallbackList[ExtenderProvideStatusChangeListener]
	// closed and replaced when the provider extender role starts, stops or its
	// setting changes, which is what the status watch waits on beside the
	// role's own monitor (F3)
	extenderProvideMonitor *connect.Monitor
	jwtRefreshListeners    *connect.CallbackList[JwtRefreshListener]
	authLogoutListeners    *connect.CallbackList[AuthLogoutListener]
	// fed by watchClientLimitStatus from the provider's client limit hold
	clientLimitStatusChangeListeners *connect.CallbackList[ClientLimitStatusChangeListener]
	// the hotspot proxy the device's process attached, and the listeners of
	// its status (device_local_hotspot_proxy.go)
	hotspotProxy *deviceLocalHotspotProxy
	// the plan the client limit prompt follows: the pro and
	// client_limit_upgrade claims of the client jwt, set at construction and on
	// every applied refresh (device_local_client_limit.go)
	clientLimitPlanValue *connect.MonitorValue[clientLimitPlan]
	// fed by watchTransportDelay from the window transports' delay stats
	transportDelayChangeListeners *connect.CallbackList[TransportDelayChangeListener]
	// fed by watchProviderConnected from the provider's transport generations
	providerConnectedChangeCallbacks *connect.CallbackList[func(providerConnected bool)]
	// the notice that the selected location has no post-quantum exits, with
	// its listeners (device_local_post_quantum.go). Always set; its checks run
	// only on a device that is not hosted
	postQuantumNotice *deviceLocalPostQuantumNotice
	// what the server said about the profile's exit filter, with its listeners
	// (device_local_advanced.go). Always set by the constructor
	exitFilterStatus *deviceLocalExitFilterStatus
	// whether the unique exit can be rotated and what the last rotation came
	// to, with its listeners (device_local_unique_exit_rotation.go). Always set
	// by the constructor
	uniqueIpRotationState *deviceLocalUniqueIpRotationState
	// the providers the user removed, left out of the connected provider
	// locations until the window reports them gone (device_provider_locations.go).
	// Always set by the constructor
	removedProviders *removedProviderHold
	// what the listeners of the provider identities, the connected provider
	// locations and the network peers know of them (device_local_told_list.go).
	// The network peers are one value, with their disconnected count
	toldProviderIdentities         toldList[*ProviderIdentity]
	toldConnectedProviderLocations toldList[*ConnectedProviderLocation]
	toldNetworkPeers               toldList[*NetworkPeers]
	// the speed check's passes and the last one's results
	// (device_local_speed_check.go). Always set by the constructor
	speedCheck *deviceSpeedCheck
	// tests the exits of each new window and replaces the slow ones
	// (device_optimize.go). Always set by the constructor
	optimize *deviceOptimizeNotes
	// Unique IP's requests, pin and status (device_local_unique_exit.go). nil
	// on a hosted device
	uniqueExit *deviceUniqueExit

	// fed by updateDnsLookups once per epoch while lookups arrive
	dnsLookupWindowChangeListeners *connect.CallbackList[DnsLookupWindowChangeListener]

	blockActionWindowChangeListeners         *connect.CallbackList[BlockActionWindowChangeListener]
	blockStatsChangeListeners                *connect.CallbackList[BlockStatsChangeListener]
	blockActionOverridesChangeListeners      *connect.CallbackList[BlockActionOverridesChangeListener]
	transportSettingsChangeListeners         *connect.CallbackList[TransportSettingsChangeListener]
	providerTransportSettingsChangeListeners *connect.CallbackList[ProviderTransportSettingsChangeListener]
	transportStatusChangeListeners           *connect.CallbackList[TransportStatusChangeListener]
	providerTransportStatusChangeListeners   *connect.CallbackList[ProviderTransportStatusChangeListener]
	packetStatsChangeListeners               *connect.CallbackList[PacketStatsChangeListener]
	egressContractStatsChangeListeners       *connect.CallbackList[ContractStatsChangeListener]
	egressContractDetailsChangeListeners     *connect.CallbackList[ContractDetailsChangeListener]
	ingressContractStatsChangeListeners      *connect.CallbackList[ContractStatsChangeListener]
	ingressContractDetailsChangeListeners    *connect.CallbackList[ContractDetailsChangeListener]
	dnsResolverSettingsChangeListeners       *connect.CallbackList[DnsResolverSettingsChangeListener]
	dnsResolverStatusChangeListeners         *connect.CallbackList[DnsResolverStatusChangeListener]
	networkPeersChangeListeners              *connect.CallbackList[NetworkPeersChangeListener]

	providerPacketStatsChangeListeners            *connect.CallbackList[PacketStatsChangeListener]
	providerEgressContractStatsChangeListeners    *connect.CallbackList[ContractStatsChangeListener]
	providerEgressContractDetailsChangeListeners  *connect.CallbackList[ContractDetailsChangeListener]
	providerIngressContractStatsChangeListeners   *connect.CallbackList[ContractStatsChangeListener]
	providerIngressContractDetailsChangeListeners *connect.CallbackList[ContractDetailsChangeListener]

	localUserNatSub func()

	clientSecurityPolicyGenerator   func(context.Context, *connect.SecurityPolicyStatsCollector) connect.SecurityPolicy
	providerSecurityPolicyGenerator func(context.Context, *connect.SecurityPolicyStatsCollector) connect.SecurityPolicy

	viewControllerManager
}

// FIXME remove enableRpc. Turn on RPC when RPC connections are set (receive net.Conn, send net.Conn)
func NewDeviceLocalWithDefaults(
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	enableRpc bool,
) (*DeviceLocal, error) {
	settings := DefaultDeviceLocalSettings()
	settings.EnableRpc = enableRpc
	return NewDeviceLocal(
		networkSpace,
		byJwt,
		deviceDescription,
		deviceSpec,
		appVersion,
		instanceId,
		settings,
	)
}

func NewDeviceLocalWithKeyMaterial(
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	enableRpc bool,
	keyMaterial *DeviceLocalKeyMaterial,
) (*DeviceLocal, error) {
	settings := DefaultDeviceLocalSettings()
	settings.EnableRpc = enableRpc
	settings.KeyMaterial = keyMaterial
	return NewDeviceLocal(
		networkSpace,
		byJwt,
		deviceDescription,
		deviceSpec,
		appVersion,
		instanceId,
		settings,
	)
}

// NewDeviceLocalWithMemoryTarget creates a device with an explicit
// per-device memory target (see DeviceLocalSettings.MemoryTargetByteCount):
// DNS 2 parts, a shared 13-part transfer/topology root with overlapping
// client/provider/NAT children, and 5 parts for platform carriers. This is the
// host-facing constructor for sizing a device's memory where it is created;
// keyMaterial may be nil.
func NewDeviceLocalWithMemoryTarget(
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	enableRpc bool,
	keyMaterial *DeviceLocalKeyMaterial,
	memoryTargetByteCount int64,
) (*DeviceLocal, error) {
	settings := defaultDeviceLocalSettingsWithMemoryTarget(memoryTargetByteCount)
	settings.EnableRpc = enableRpc
	settings.KeyMaterial = keyMaterial
	return NewDeviceLocal(
		networkSpace,
		byJwt,
		deviceDescription,
		deviceSpec,
		appVersion,
		instanceId,
		settings,
	)
}

// NewDeviceLocalWithProvideExtender creates a device with the two device
// controls of the provider extender role (EXTENDER.md G1, F3):
// provideExtenderEnabled is the embedder's hard switch
// (DeviceLocalSettings.ProvideExtenderEnabled), and defaultProvideExtender the
// setting the device uses until the user sets one
// (DeviceLocalSettings.DefaultProvideExtender). NewDeviceLocalWithKeyMaterial
// is this with both on. keyMaterial may be nil.
//
// This is the host-facing constructor for the two controls where a host cannot
// build a DeviceLocalSettings: the c abi and the language bindings over it,
// whose settings json carries neither the key material nor the client
// settings. Go and gomobile hosts may set the same fields on the settings of
// NewDeviceLocal instead.
func NewDeviceLocalWithProvideExtender(
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	enableRpc bool,
	keyMaterial *DeviceLocalKeyMaterial,
	provideExtenderEnabled bool,
	defaultProvideExtender bool,
) (*DeviceLocal, error) {
	settings := DefaultDeviceLocalSettings()
	settings.EnableRpc = enableRpc
	settings.KeyMaterial = keyMaterial
	settings.ProvideExtenderEnabled = provideExtenderEnabled
	settings.DefaultProvideExtender = defaultProvideExtender
	return NewDeviceLocal(
		networkSpace,
		byJwt,
		deviceDescription,
		deviceSpec,
		appVersion,
		instanceId,
		settings,
	)
}

// NewDeviceLocal creates a device with all options carried on `settings`
// (see `DeviceLocalSettings`). Construct the settings with
// DefaultDeviceLocalSettings and override fields. gomobile binds this
// (Sdk.newDeviceLocal), so a mobile host reaches every bound settings field
// through it.
func NewDeviceLocal(
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	settings *DeviceLocalSettings,
) (*DeviceLocal, error) {
	return traceWithReturnError(
		func() (*DeviceLocal, error) {
			return newDeviceLocal(
				networkSpace,
				byJwt,
				deviceDescription,
				deviceSpec,
				appVersion,
				instanceId,
				settings,
			)
		},
	)
}

// A device as NewDeviceLocal builds it on settings, with forwardKeyStore as the VPN component's forwarding key
// store (sidecar §18.6's Setup, DESIGN-DETAILS 4.2.2; owner decision 197; QD-844): the constructor of a host that
// cannot call DeviceLocalSettings.SetForwardKeyStore, which is the c abi and the language bindings over it, whose
// settings cross as json, so the Windows and Linux app services give their VPN component its key store here. The
// store crosses the c abi as function pointers. gomobile binds this too, beside the setter.
//
// forwardKeyStore is the device's store whatever settings held: nil is no store, and a device with no store, or
// with no absolute settings.ForwardStateDir, sets no forwarding up (newDeviceLocalForwardingHost). The caller's
// settings are left as they were.
func NewDeviceLocalWithForwardKeyStore(
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	settings *DeviceLocalSettings,
	forwardKeyStore SidecarForwardKeyStore,
) (*DeviceLocal, error) {
	return traceWithReturnError(
		func() (*DeviceLocal, error) {
			settingsWithKeyStore := *settings
			settingsWithKeyStore.SetForwardKeyStore(forwardKeyStore)
			return newDeviceLocal(
				networkSpace,
				byJwt,
				deviceDescription,
				deviceSpec,
				appVersion,
				instanceId,
				&settingsWithKeyStore,
			)
		},
	)
}

//gomobile:noexport
func NewPlatformDeviceLocalWithDefaults(
	generatorFunc func(specs []*connect.ProviderSpec) connect.MultiClientGenerator,
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
) (*DeviceLocal, error) {
	return NewPlatformDeviceLocal(
		generatorFunc,
		networkSpace,
		byJwt,
		deviceDescription,
		deviceSpec,
		appVersion,
		instanceId,
		DefaultDeviceLocalSettings(),
	)
}

//gomobile:noexport
func NewPlatformDeviceLocalWithKeyMaterial(
	generatorFunc func(specs []*connect.ProviderSpec) connect.MultiClientGenerator,
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	keyMaterial *DeviceLocalKeyMaterial,
) (*DeviceLocal, error) {
	settings := DefaultDeviceLocalSettings()
	settings.KeyMaterial = keyMaterial
	return NewPlatformDeviceLocal(
		generatorFunc,
		networkSpace,
		byJwt,
		deviceDescription,
		deviceSpec,
		appVersion,
		instanceId,
		settings,
	)
}

// a local device that does not use the default platform transport
// this device is typically embedded inside the platform
//
//gomobile:noexport
func NewPlatformDeviceLocal(
	generatorFunc func(specs []*connect.ProviderSpec) connect.MultiClientGenerator,
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	settings *DeviceLocalSettings,
) (*DeviceLocal, error) {
	settings.AllowProvider = false
	settings.Verbose = false
	settings.GeneratorFunc = generatorFunc
	// FIXME change rpc to set connections. Embedded devices will set RPC connection when there is a control connection
	settings.EnableRpc = false
	return newDeviceLocal(
		networkSpace,
		byJwt,
		deviceDescription,
		deviceSpec,
		appVersion,
		instanceId,
		settings,
	)
}

func newDeviceLocal(
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	settings *DeviceLocalSettings,
) (*DeviceLocal, error) {
	clientId, err := parseByJwtClientId(byJwt)
	if err != nil {
		return nil, err
	}
	return newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		deviceDescription,
		deviceSpec,
		appVersion,
		instanceId,
		settings,
		clientId,
	)
}

func newDeviceLocalWithOverrides(
	networkSpace *NetworkSpace,
	byJwt string,
	deviceDescription string,
	deviceSpec string,
	appVersion string,
	instanceId *Id,
	settings *DeviceLocalSettings,
	clientId connect.Id,
) (*DeviceLocal, error) {
	return newDeviceLocalWithOverridesForPlatform(networkSpace, byJwt, deviceDescription, deviceSpec,
		appVersion, instanceId, settings, clientId, mobileRuntime())
}

func newDeviceLocalWithOverridesForPlatform(
	networkSpace *NetworkSpace, byJwt, deviceDescription, deviceSpec, appVersion string,
	instanceId *Id, settings *DeviceLocalSettings, clientId connect.Id, mobile bool,
) (*DeviceLocal, error) {
	// Runtime-owned stores must not leak into a reusable caller settings value.
	settingsCopy := *settings
	settings = &settingsCopy
	settings.ClientSettings = *cloneDeviceClientSettings(&settings.ClientSettings)
	if settings.memoryBrake != nil {
		brakeSettings := *settings.memoryBrake
		settings.memoryBrake = &brakeSettings
	}
	if settings.flowOpenerRate != nil {
		openerRateSettings := *settings.flowOpenerRate
		settings.flowOpenerRate = &openerRateSettings
	}
	if settings.memoryBackstop != nil {
		backstopSettings := *settings.memoryBackstop
		settings.memoryBackstop = &backstopSettings
	}
	if settings.postQuantumSupply == nil {
		settings.postQuantumSupply = defaultPostQuantumSupplySettings()
	} else {
		postQuantumSupply := *settings.postQuantumSupply
		settings.postQuantumSupply = &postQuantumSupply
	}
	settings.LowMemoryProfile = settings.LowMemoryProfile || mobile
	if settings.LocalApi != nil && !settings.HostedIncompatible {
		return nil, errors.New("local device API requires an isolated hosted session")
	}
	if settings.LocalApi != nil && settings.AllowProvider {
		return nil, errors.New("local device API supports hosted source devices only")
	}
	// resolve the device logger. all nested components and clients follow it.
	log := settings.logger()
	settings.ClientSettings.Log = log

	if settings.KeyMaterial != nil && !settings.KeyMaterial.belongsToNetworkOf(byJwt) {
		// another network's identity, kept across a sign-out: this network
		// starts on a new one (DeviceLocalKeyMaterial)
		log.Infof("[device]the stored identity belongs to another network, so this device starts on a new identity\n")
		settings.KeyMaterial = nil
	}
	if settings.KeyMaterial != nil {
		applyDeviceLocalKeyMaterial(&settings.ClientSettings, settings.KeyMaterial)
		// the extender identity belongs to the space, not to the client
		// settings: the space's member node and the provider extender role
		// both present it (B1, G2)
		networkSpace.setExtenderKeySeed(settings.KeyMaterial.GetExtenderKeySeed())
		networkSpace.setExtenderMeasurementKeyFile(settings.KeyMaterial.GetExtenderMeasurementKeyFile())
	}
	dnsShareByteCount, _, _, providerShareByteCount := deviceMemoryShares(settings)
	dnsMemoryTarget := connect.NewMemoryTarget(dnsShareByteCount)

	// Prepare client auth without changing the serving device or durable store.
	// Daemons commit their empty store only when construction can succeed; a
	// hosted tenant must never claim the shared host's auth storage.
	var localState *LocalState
	var authLocalState *LocalState
	api := networkSpace.GetApi()
	authPublication := newDeviceAuthPublicationGate()
	if asyncLocalState := networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
		localState = asyncLocalState.GetLocalState()
		if !settings.HostedIncompatible && byJwt != "" {
			authLocalState = localState
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	// ctx, cancel := api.ctx, api.cancel
	// apiUrl := networkSpace.apiUrl
	clientStrategy := networkSpace.clientStrategy
	ownsApi := false
	ownedClientStrategyTransferred := false
	if settings.HostedIncompatible {
		// Proxy devices share immutable network metadata, not mutable API
		// credentials or control-plane dial/DoH admission limits.
		clientStrategy = networkSpace.newHostedClientStrategy(dnsMemoryTarget)
		// the private strategy refuses the endpoints the space's user named
		spaceValues := networkSpace.valuesCopy()
		spaceControlDohUrlsIpv4, spaceControlDohUrlsIpv6 := spaceControlDohUrls(&spaceValues)
		if 0 < len(networkSpace.clientStrategy.VlessConfigs()) {
			log.Infof("[device]hosted incompatible: VLESS ignored\n")
		}
		if spaceValues.NetExtender != nil || 0 < len(ExtenderHosts(&spaceValues)) {
			log.Infof("[device]hosted incompatible: manual extenders ignored\n")
		}
		if 0 < len(spaceControlDohUrlsIpv4)+len(spaceControlDohUrlsIpv6) {
			log.Infof("[device]hosted incompatible: bootstrap DoH servers ignored\n")
		}
		api = api.newSessionWithStrategy(ctx, clientStrategy)
		if settings.LocalApi != nil {
			api.setHttpGetRaw(settings.LocalApi.Get)
			api.setHttpPostRaw(settings.LocalApi.Post)
		}
		ownsApi = true
		defer func() {
			if !ownedClientStrategyTransferred {
				clientStrategy.Close()
			}
		}()
	}

	ctx = api.clientInfoContext(ctx)
	preparedAuth, err := api.prepareDeviceAuth(authLocalState, byJwt, instanceId, time.Now(), authPublication)
	if err != nil {
		cancel()
		if ownsApi {
			_ = api.CloseAndWait(context.Background())
		}
		return nil, fmt.Errorf("prepare device client auth: %w", err)
	}
	byJwt = preparedAuth.byJwt
	if authLocalState != nil {
		// Preparation already checked every identity claim. Providers and
		// generators must use the selected credential's client identity.
		selectedIdentity, _ := parseStartupClientJwt(byJwt)
		clientId = selectedIdentity.clientId
	}

	transportSettings := DefaultTransportSettings()
	providerTransportSettings := DefaultProviderTransportSettings()
	if settings.HostedIncompatible {
		transportSettings = hostedTransportSettings()
		providerTransportSettings = hostedTransportSettings()
	}

	// (re)size the device's shared transfer budget pair and p2p admission
	// from the final per-device memory shares: the settings constructor
	// sized them from its default, and the caller may have overridden
	// MemoryTargetByteCount (or disabled providing, folding the provider
	// share into the client share) since
	platformTransportBudget := connect.NewPlatformTransportBudgetForMemoryTarget(
		settings.MemoryTargetByteCount,
	)
	if mobileMemoryPolicyEnabledForPlatform(settings.MemoryTargetByteCount, settings.LowMemoryProfile) {
		// a phone's carriers are small enough that its carrier slots must
		// not bind before its bytes do (server LBALTOPT2 R20)
		platformTransportBudget = connect.NewMobilePlatformTransportBudgetForMemoryTarget(
			settings.MemoryTargetByteCount,
		)
	}
	transferMemory := newDeviceLocalTransferMemoryForPlatform(settings, settings.LowMemoryProfile)
	configureDeviceLocalClientMemoryForPlatform(settings, transferMemory, settings.LowMemoryProfile)
	// the measured backstop behind the device's ledgers (memory_backstop.go)
	if transferMemory != nil {
		transferMemory.backstop = newDeviceMemoryBackstop(settings)
	}
	// the footprint backstop over the root this device owns, with its
	// startup window (memory_brake.go)
	var memoryBrake *memoryBrake
	if transferMemory != nil {
		memoryBrake = newMemoryBrake(settings.memoryBrake, log, transferMemory.root, func(byteCount int64) {
			// the process's footprint gauges and quiet reclaim, as the host's
			// RecordExtensionPhysicalFootprint feeds them
			recordMobilePhysicalFootprint(byteCount)
		})
	}
	if memoryBrake != nil {
		// the headroom cap's untracked memory is the Go total less what the
		// device's own ledgers hold (memory_brake_headroom.go) with what
		// small work counts in them (connect TransferMemoryBudget.HeldByteCount)
		root, dial, flows := transferMemory.root, transferMemory.dial, transferMemory.flows
		memoryBrake.chargedByteCount = func() ByteCount {
			charged := root.HeldByteCount() + dnsMemoryTarget.Used() + platformTransportBudget.Stats().UsedByteCount
			if dial != nil {
				charged += dial.HeldByteCount()
			}
			if flows != nil {
				charged += flows.HeldByteCount()
			}
			// what the process's pools hold free, the API requests no device's
			// ledger has, and what the space's extender directory holds, as
			// MemoryUsed counts them
			return charged + connect.GetPoolRetainedStats().TotalByteCount() + connect.UnownedApiMemoryByteCount() +
				networkSpace.extenderDirectoryByteCount()
		}
		// and its samples read the backstop too, so a crossing of its line
		// empties the pools though no new work asks (memory_backstop.go)
		memoryBrake.backstop = transferMemory.memoryBackstop()
		// the cap stays on after the window where the process's limit is
		// this device's own
		memoryBrake.processMemoryLimitOwned = processMemoryLimitOwned
		memoryBrake.testingSampled = settings.testingMemoryBrakeSampled
		if settings.testingProcessMemory != nil {
			memoryBrake.processMemory = settings.testingProcessMemory
		}
	}
	if settings.testingBeforePeerPinStoreAdmission != nil {
		settings.testingBeforePeerPinStoreAdmission(transferMemory)
	}
	var peerKeyPinStore *boundedPeerClientKeyPinStore
	pinStoreTransferred := false
	defer func() {
		if !pinStoreTransferred {
			peerKeyPinStore.Close()
		}
	}()
	if settings.ClientSettings.EncryptionSettings == nil {
		settings.ClientSettings.EncryptionSettings = connect.DefaultEncryptionSettings()
	}
	if !settings.HostedIncompatible && localState != nil && settings.ClientSettings.EncryptionSettings.PeerClientKeyPinStore == nil {
		encryption := *settings.ClientSettings.EncryptionSettings
		if transferMemory != nil {
			var pinOwner *deviceAuthPublicationGate
			if authLocalState != nil {
				pinOwner = authPublication
			}
			peerKeyPinStore, err = prepareBoundedPeerClientKeyPinStore(localState, pinOwner, transferMemory.peerKeyPins)
			if err != nil {
				cancel()
				if ownsApi {
					_ = api.CloseAndWait(context.Background())
				}
				return nil, fmt.Errorf("admit peer identity pin store: %w", err)
			}
			encryption.PeerClientKeyPinStore = peerKeyPinStore
		} else {
			encryption.PeerClientKeyPinStore = localState.peerClientKeyPinStore()
		}
		settings.ClientSettings.EncryptionSettings = &encryption
	}

	// one measure of the platform's clock for every client of the device,
	// before the provider's settings are copied from these
	if settings.ClientSettings.PlatformClock == nil {
		settings.ClientSettings.PlatformClock = connect.NewPlatformClock(nil)
	}
	platformClock := settings.ClientSettings.PlatformClock

	// one pause detector for all that the device runs, before the provider
	// starts its transports. Its timer rests while nothing is connected
	if settings.SchedulerPauseDetector == nil {
		settings.SchedulerPauseDetector = connect.NewSchedulerPauseDetector(ctx)
	}

	// Acceptance-only counters must be present before provider/window settings
	// are copied into live clients. The default path allocates nothing.
	transferDiagStats := prepareTransferDiag(&settings.ClientSettings)
	// the app and network state that declines the platform's advisory moves,
	// shared by the provider and every window (device_local_move.go)
	moveDecline := newDeviceLocalMoveDecline(settings.MoveDeclineBackgroundOrMetered)
	// the keyless device role's posture, restored here, synchronously, so what
	// was in force is in force before the device's first packet (sidecar
	// §18.6, DP1), and before the tunnel address, which avoids its routes; hosted,
	// of no network or with no storage, an owner that refuses
	bridgeOwner, err := newDeviceLocalBridgeOwner(ctx, networkSpace, byJwtNetworkId(byJwt), settings, log)
	if err != nil {
		cancel()
		if ownsApi {
			_ = api.CloseAndWait(context.Background())
		}
		return nil, fmt.Errorf("restore the device role: %w", err)
	}

	// EXPERIMENT: when UseExperimentalTunnelAddress is set (default on for now),
	// assign the TUN interface a 10.a.b.150 address (minimum free /24, a host
	// DHCP seldom leases) instead of reserving from connect's
	// 169.254/16 pool. 10.0.0.0/8 is RFC1918, which libwebrtc classifies as
	// private, so the browser's mDNS obfuscation rewrites the host candidate to
	// <hash>.local and the tunnel address does not leak in WebRTC peer discovery.
	// The host is the same on every device (connect.TunnelLocalIpv4), and
	// providers read in its place the tunnel nat's entry drawn for each
	// connection; the /24 avoids a real local subnet, and the restored device
	// role's block and routes (sidecar §17.7, device_sidecar_exit.go), read once
	// here, so a later change applies to the next tunnel address and never moves
	// this one. Not from the pool -> not returned in Close.
	//
	// Chosen before the provider starts its transports: they probe the address
	// families at once, and the interface table read here answers them
	// (connect.LocalIpv4Networks). After them, the two raced and the table was
	// read twice.
	var tunnelLocalAddress netip.Addr
	if settings.UseExperimentalTunnelAddress {
		tunnelLocalAddress = deviceLocalTunnelAddress(settings, bridgeOwner)
	}

	var provider *deviceLocalProvider
	if settings.AllowProvider {
		if settings.testingBeforeProviderConstruction != nil {
			settings.testingBeforeProviderConstruction()
		}
		providerTransportMode, providerModePreferences := toConnectTransportPolicy(providerTransportSettings, true)
		provider, err = newDeviceLocalProviderWithOverrides(
			ctx,
			networkSpace,
			byJwt,
			appVersion,
			instanceId.toConnectId(),
			&settings.ClientSettings,
			clientId,
			// the provider share of the device memory target
			providerShareByteCount,
			settings.MemoryTargetByteCount,
			platformTransportBudget,
			providerTransportMode,
			providerModePreferences,
			settings.ProviderDialContextSettings,
			settings.LocalDialContextSettings,
			settings.DnsPumpHost,
			transferMemory,
			moveDecline.hook(),
			bridgeOwner.hostingOn,
			settings.SchedulerPauseDetector,
			settings.ProviderCarrierRebuildRetryTimeout,
			settings.ProviderCarrierRebuildRetryMaxTimeout,
			api,
		)
		if err != nil {
			cancel()
			bridgeOwner.close()
			if ownsApi {
				_ = api.CloseAndWait(context.Background())
			}
			return nil, fmt.Errorf("create device provider: %w", err)
		}
	}

	defaultRouteLocal := settings.DefaultRouteLocal
	defaultProvideControlMode := settings.DefaultProvideControlMode
	if provider == nil {
		defaultRouteLocal = false
		defaultProvideControlMode = ProvideControlModeNever
	}
	// an app device starts with the default profile, post-quantum on, until
	// Load or a setter replaces it; a hosted device starts with none, auto
	// without post-quantum encryption (hostedSafePerformanceProfile)
	var defaultPerformanceProfile *PerformanceProfile
	if !settings.HostedIncompatible {
		defaultPerformanceProfile = DefaultPerformanceProfile()
	}

	// The blocker outlives mux/client rebuilds. Construction uses the caller's
	// defaults; explicit Load owns checked restoration of user preferences.
	blocker := connect.NewBlockerWithDefaults()
	blocker.SetEnabled(settings.DefaultBlockerEnabled)

	// a hosted device never sends its own traffic from the host (CODESTYLE
	// "Hosted devices"), so it has no bypass
	var splitBypass *connect.SplitBypass
	if !settings.HostedIncompatible {
		splitBypassSettings := connect.DefaultSplitBypassSettings()
		splitBypassSettings.NativeLookup = settings.testingNativeLookup
		splitBypass = connect.NewSplitBypass(ctx, splitBypassSettings)
	}

	if !settings.UseExperimentalTunnelAddress {
		var ok bool
		takeLocalAddress := connect.TakeLocalIpv4Address
		if settings.testingTakeLocalAddress != nil {
			takeLocalAddress = settings.testingTakeLocalAddress
		}
		tunnelLocalAddress, ok = takeLocalAddress()
		if !ok {
			cancel()
			bridgeOwner.close()
			if ownsApi {
				_ = api.CloseAndWait(context.Background())
			}
			return nil, fmt.Errorf("no local tunnel address available")
		}
	}

	// the platform tun sends from these addresses for the device's life, so
	// they are held before any packet and never released: the nat closes with
	// the device (releaseTrafficState). The table's flows are charged to the
	// device's tunnel nat share, which caps it, and the nat's line of a tun
	// that sends before its Map goes to the device's log
	tunnelNat := connect.NewTunnelNatWithSettings(deviceTunnelNatSettings(transferMemory, log))
	if _, err := tunnelNat.Map([]netip.Addr{tunnelLocalAddress, tunnelLocalAddressIpv6}); err != nil {
		if !settings.UseExperimentalTunnelAddress {
			connect.ReturnLocalIpv4Address(tunnelLocalAddress)
		}
		cancel()
		bridgeOwner.close()
		if ownsApi {
			_ = api.CloseAndWait(context.Background())
		}
		return nil, err
	}

	deviceLocal := &DeviceLocal{
		platformClock:      platformClock,
		networkSpace:       networkSpace,
		api:                api,
		ownsApi:            ownsApi,
		ownsClientStrategy: settings.HostedIncompatible,
		ctx:                ctx,
		cancel:             cancel,
		byJwt:              byJwt,
		networkId:          byJwtNetworkId(byJwt),
		subprotocols:       newDeviceLocalSubprotocols(ctx, log),
		bridgeOwner:        bridgeOwner,
		// apiUrl:            apiUrl,
		deviceDescription:  deviceDescription,
		deviceSpec:         deviceSpec,
		appVersion:         appVersion,
		settings:           settings,
		transferDiagStats:  transferDiagStats,
		peerKeyPinStore:    peerKeyPinStore,
		log:                log,
		clientId:           clientId,
		instanceId:         instanceId.toConnectId(),
		tunnelLocalAddress: tunnelLocalAddress,
		tunnelNat:          tunnelNat,
		tunnelDnsSetting:   DefaultTunnelDnsSetting(),
		clientStrategy:     clientStrategy,
		lifecycleDone:      make(chan struct{}),
		// Identity persistence bridges a process restart. Destination
		// generators overlap during asynchronous retirement, so this owner
		// gives each one a generation-bound store view and permits restoration
		// only for the first generation in this process.
		windowIdentityStoreGenerations: newWindowIdentityStoreGenerations(),
		// the dns share of the device memory target; one live budget for the
		// life of the device (see the field doc)
		dnsMemoryTarget:           dnsMemoryTarget,
		platformTransportBudget:   platformTransportBudget,
		transferMemory:            transferMemory,
		rpcQueueMemory:            newDeviceRpcQueueMemory(settings.MemoryTargetByteCount),
		memoryBrake:               memoryBrake,
		generatorFunc:             settings.GeneratorFunc,
		provider:                  provider,
		moveDecline:               moveDecline,
		transportSettings:         cloneTransportSettings(transportSettings),
		providerTransportSettings: cloneTransportSettings(providerTransportSettings),
		// contractManager: contractManager,
		// routeManager: routeManager,
		stats:                                    newDeviceStats(),
		performanceProfile:                       defaultPerformanceProfile,
		connectLocation:                          nil,
		defaultLocation:                          nil,
		remoteUserNatClient:                      nil,
		upgradeMux:                               nil,
		upgradeMuxSettings:                       connect.DefaultUpgradeMuxSettings(),
		dnsResolver:                              newDnsResolverStatusTracker(),
		remoteUserNatProviderLocalUserNat:        nil,
		remoteUserNatProvider:                    nil,
		blocker:                                  blocker,
		splitBypass:                              splitBypass,
		routeLocal:                               defaultRouteLocal,
		canShowRatingDialog:                      settings.DefaultCanShowRatingDialog,
		canPromptIntroFunnel:                     settings.DefaultCanShowIntroFunnel,
		canRefer:                                 settings.DefaultCanRefer,
		allowForeground:                          settings.DefaultAllowForeground,
		provideMode:                              ProvideModeNone,
		provideControlMode:                       defaultProvideControlMode,
		provideNetworkMode:                       settings.DefaultProvideNetworkMode,
		orderedContractStatusUpdates:             []*contractStatusUpdate{},
		networkChangeRequests:                    make(chan struct{}, 1),
		contracts:                                newDeviceContractTracker(),
		providerContracts:                        newDeviceContractTracker(),
		contractStatsFlushWake:                   make(chan struct{}, 1),
		receiveCallbacks:                         connect.NewCallbackList[connect.ReceivePacketFunction](),
		receivePacketsCallbacks:                  connect.NewCallbackList[connect.ReceivePacketsFunction](),
		receivePacketBatchCallbacks:              connect.NewCallbackList[receivePacketBatchFunction](),
		probeSuiteState:                          &probeSuite{},
		canShowRatingDialogChangeListeners:       connect.NewCallbackList[CanShowRatingDialogChangeListener](),
		canPromptIntroFunnelChangeListeners:      connect.NewCallbackList[CanPromptIntroFunnelChangeListener](),
		sn:                                       newDeviceSn(),
		allowForegroundChangeListeners:           connect.NewCallbackList[AllowForegroundChangeListener](),
		canReferChangeListeners:                  connect.NewCallbackList[CanReferChangeListener](),
		provideModeChangeListeners:               connect.NewCallbackList[ProvideModeChangeListener](),
		provideChangeListeners:                   connect.NewCallbackList[ProvideChangeListener](),
		provideControlModeChangeListeners:        connect.NewCallbackList[ProvideControlModeChangeListener](),
		performanceProfileChangeListeners:        connect.NewCallbackList[PerformanceProfileChangeListener](),
		providerIdentityChangeListeners:          connect.NewCallbackList[ProviderIdentityChangeListener](),
		connectedProviderLocationChangeListeners: connect.NewCallbackList[ConnectedProviderLocationChangeListener](),
		removedProviders:                         newRemovedProviderHold(defaultRemovedProviderHoldSettings()),
		speedCheck:                               newDeviceSpeedCheck(defaultDeviceSpeedCheckSettings()),
		providePausedChangeListeners:             connect.NewCallbackList[ProvidePausedChangeListener](),
		provideNetworkModeChangeListeners:        connect.NewCallbackList[ProvideNetworkModeChangeListener](),
		offlineChangeListeners:                   connect.NewCallbackList[OfflineChangeListener](),
		networkChangeListeners:                   connect.NewCallbackList[networkChangeListener](),
		vpnInterfaceWhileOfflineChangeListeners:  connect.NewCallbackList[VpnInterfaceWhileOfflineChangeListener](),
		connectChangeListeners:                   connect.NewCallbackList[ConnectChangeListener](),
		routeLocalChangeListeners:                connect.NewCallbackList[RouteLocalChangeListener](),
		blockerEnabledChangeListeners:            connect.NewCallbackList[BlockerEnabledChangeListener](),
		connectLocationChangeListeners:           connect.NewCallbackList[ConnectLocationChangeListener](),
		defaultLocationChangeListeners:           connect.NewCallbackList[DefaultLocationChangeListener](),
		provideSecretKeysListeners:               connect.NewCallbackList[ProvideSecretKeysListener](),
		contractStatusChangeListeners:            connect.NewCallbackList[ContractStatusChangeListener](),
		tunnelChangeListeners:                    connect.NewCallbackList[TunnelChangeListener](),
		windowStatusChangeListeners:              connect.NewCallbackList[WindowStatusChangeListener](),
		extenderProvideStatusChangeListeners:     connect.NewCallbackList[ExtenderProvideStatusChangeListener](),
		extenderProvideMonitor:                   connect.NewMonitor(),
		clientLimitStatusChangeListeners:         connect.NewCallbackList[ClientLimitStatusChangeListener](),
		exitFilterStatus:                         newDeviceLocalExitFilterStatus(),
		uniqueIpRotationState:                    newDeviceLocalUniqueIpRotationState(),
		hotspotProxy:                             newDeviceLocalHotspotProxy(),
		clientLimitPlanValue:                     connect.NewMonitorValue(clientLimitPlanClaims(byJwt)),
		transportDelayChangeListeners:            connect.NewCallbackList[TransportDelayChangeListener](),
		transportDelay:                           newTransportDelayWindow(settings),
		transportDelayNotify:                     make(chan struct{}, 1),
		providerConnectedChangeCallbacks:         connect.NewCallbackList[func(providerConnected bool)](),
		jwtRefreshListeners:                      connect.NewCallbackList[JwtRefreshListener](),
		authLogoutListeners:                      connect.NewCallbackList[AuthLogoutListener](),
		authPublication:                          authPublication,
		blockActionWindowChangeListeners:         connect.NewCallbackList[BlockActionWindowChangeListener](),
		dnsLookupWindowChangeListeners:           connect.NewCallbackList[DnsLookupWindowChangeListener](),
		blockStatsChangeListeners:                connect.NewCallbackList[BlockStatsChangeListener](),
		blockActionOverridesChangeListeners:      connect.NewCallbackList[BlockActionOverridesChangeListener](),
		transportSettingsChangeListeners:         connect.NewCallbackList[TransportSettingsChangeListener](),
		providerTransportSettingsChangeListeners: connect.NewCallbackList[ProviderTransportSettingsChangeListener](),
		transportStatusChangeListeners:           connect.NewCallbackList[TransportStatusChangeListener](),
		providerTransportStatusChangeListeners:   connect.NewCallbackList[ProviderTransportStatusChangeListener](),
		packetStatsChangeListeners:               connect.NewCallbackList[PacketStatsChangeListener](),
		egressContractStatsChangeListeners:       connect.NewCallbackList[ContractStatsChangeListener](),
		egressContractDetailsChangeListeners:     connect.NewCallbackList[ContractDetailsChangeListener](),
		ingressContractStatsChangeListeners:      connect.NewCallbackList[ContractStatsChangeListener](),
		ingressContractDetailsChangeListeners:    connect.NewCallbackList[ContractDetailsChangeListener](),
		dnsResolverSettingsChangeListeners:       connect.NewCallbackList[DnsResolverSettingsChangeListener](),
		dnsResolverStatusChangeListeners:         connect.NewCallbackList[DnsResolverStatusChangeListener](),
		networkPeersChangeListeners:              connect.NewCallbackList[NetworkPeersChangeListener](),

		providerPacketStatsChangeListeners:            connect.NewCallbackList[PacketStatsChangeListener](),
		providerEgressContractStatsChangeListeners:    connect.NewCallbackList[ContractStatsChangeListener](),
		providerEgressContractDetailsChangeListeners:  connect.NewCallbackList[ContractDetailsChangeListener](),
		providerIngressContractStatsChangeListeners:   connect.NewCallbackList[ContractStatsChangeListener](),
		providerIngressContractDetailsChangeListeners: connect.NewCallbackList[ContractDetailsChangeListener](),
	}
	deviceLocal.currentProvider.Store(provider)
	// not published yet, so no reader and no lock
	deviceLocal.updateHostSettingsWithLock()
	// the default profile's post quantum setting until Load or a setter
	// replaces it (applyPerformanceProfileWithLock), which the mux settings
	// carry from here, as every later mux settings do
	deviceLocal.postQuantumEncryption.Store(defaultPerformanceProfile != nil && defaultPerformanceProfile.PostQuantumEncryption)
	deviceLocal.upgradeMuxSettings.Dns.PostQuantumRequired = deviceLocal.postQuantumEncryption.Load
	deviceLocal.offline.Store(settings.DefaultOffline)
	deviceLocal.vpnInterfaceWhileOffline.Store(settings.DefaultVpnInterfaceWhileOffline)
	// always use extenders is the account's saved setting, else off, from
	// before anything of this device dials (device_local_extender_always.go)
	deviceLocal.applyStoredAlwaysUseExtenders(localState)
	deviceLocal.tunnelStarted.Store(settings.DefaultTunnelStarted)
	deviceLocal.netContractStatus.Store(&ContractStatus{})
	// a connect change wakes the transport delay watch, which reads both
	deviceLocal.transportConnect = newTransportConnectWindow(ctx, settings, deviceLocal.notifyTransportDelay)
	deviceLocal.networkRetry = deviceLocal.newNetworkRetry()
	// a change of the device clock's measured skew reaches the app with the
	// window status (device_clock.go)
	deviceLocal.platformClockSkewUnsub = platformClock.AddSkewListener(func(connect.PlatformClockSkew) {
		deviceLocal.deviceClockChanged()
	})
	// the removed providers of the user's destination, kept for the day
	// (device_local_removed_providers.go)
	deviceLocal.removedProvidersSettings = defaultRemovedProvidersSettings()
	deviceLocal.removedProvidersNow = time.Now
	// Unique IP (device_local_unique_exit.go); a hosted device has none
	if !settings.HostedIncompatible {
		var uniqueExitHeldStore uniqueExitHeldStore
		if localState != nil {
			uniqueExitHeldStore = localState
		}
		deviceLocal.uniqueExit = newDeviceUniqueExit(
			ctx,
			defaultDeviceUniqueExitSettings(),
			&deviceUniqueExitApi{device: deviceLocal},
			uniqueExitHeldStore,
			deviceLocal.reapplyUniqueExitPin,
			deviceLocal.uniqueExitStatusChanged,
			deviceLocal.uniqueExitRotationStateChanged,
		)
	}
	deviceLocal.postQuantumNotice = newDeviceLocalPostQuantumNotice(
		ctx,
		deviceLocal,
		settings.postQuantumSupply,
		settings.testingPostQuantumWindowStatus,
		settings.testingPostQuantumSupplyChecked,
	)
	// the enabled subprotocols follow the device's own client
	if provider != nil {
		deviceLocal.attachSubprotocolsToClient(provider.Client())
	}
	// Learned caches have an independent lifecycle, not user preference intent.
	if localState != nil {
		// seed the DoH fan-out order from the last session's per-server scores,
		// so the first lookups after launch pick the known-fastest server
		deviceLocal.dohServerScoresSeed = localState.getDohServerScores()
		// window identity persistence: a relaunch that reconnects to the same
		// destination reuses the last session's window client identities —
		// skipping an auth api round trip per window client during formation
		// (see window_identity_store.go). Only when no store was provided and
		// the device is locally owned (a hosted device's store comes from the
		// embedding host).
		if !settings.HostedIncompatible && settings.MultiClientIdentityStore == nil {
			deviceLocal.windowIdentityStore = newLocalStateWindowIdentityStore(localState, clientId)
		}
	}
	// the blocker's network updates, on an app device with local state; the
	// device's close ends them and joins them
	deviceLocal.startBlockerUpdater(ctx, settings, localState, log)

	// the restored device role's bridge joins the first send route, and its
	// rejects and resolver replies enter the tun through the device's receive;
	// each held bridge's hook goes on the exit NAT (device_sidecar_exit.go)
	bridgeOwner.attach(deviceLocal.holdBridgeOnExitNat, deviceLocal.bridgeChanged, deviceLocal.receive)

	// publish the initial send-route snapshot so `sendPacket` always has a
	// non-nil snapshot to read
	deviceLocal.updateSendRouteWithLock()
	deviceLocal.viewControllerManager = *newViewControllerManager(ctx, deviceLocal)

	var logout func(string, uint64, string) (bool, error)
	if networkSpace.asyncLocalState != nil && !settings.HostedIncompatible {
		logout = func(rejectedJwt string, generation uint64, publishedByJwt string) (bool, error) {
			return api.logoutRejectedDeviceClient(
				networkSpace.asyncLocalState.localState, rejectedJwt, generation,
				publishedByJwt, instanceId, authPublication,
			)
		}
	} else {
		// do nothing
		logout = func(string, uint64, string) (bool, error) {
			return true, nil
		}
	}

	// Api is the credential owner. DeviceLocal subscribes to apply rotations
	// to persistence and connect transports, while keeping its established
	// device-level listener contract for the applications.
	deviceLocal.apiJwtRefreshSub = api.AddJwtRefreshListener(
		jwtRefreshListenerFunc(deviceLocal.applyApiRefreshedByJwt),
	)
	deviceLocal.apiAuthLogoutSub = api.AddAuthLogoutListener(
		authLogoutListenerFunc(func() {
			release := deviceLocal.authPublication.Begin()
			if release == nil {
				return
			}
			defer release()
			rejectedJwt, cause, generation, current := api.deviceRejectedJwt(authPublication)
			if !current {
				return
			}
			if authPublication.testingBeforePersistence != nil {
				authPublication.testingBeforePersistence()
			}
			deviceLocal.stateLock.Lock()
			publishedByJwt := deviceLocal.byJwt
			deviceLocal.stateLock.Unlock()
			accepted, err := logout(rejectedJwt, generation, publishedByJwt)
			if err != nil {
				log.Errorf("failed to clear local auth state: %v", err)
			}
			if !accepted {
				return
			}
			deviceLocal.handleApiAuthLogout(cause)
		}),
	)
	preparedAuth.peerKeyPinStore = peerKeyPinStore
	if err := api.setDeviceByJwt(preparedAuth, deviceLocal.authPublication, log); err != nil {
		_ = deviceLocal.CloseAndWait(context.Background())
		return nil, fmt.Errorf("publish device client auth: %w", err)
	}
	pinStoreTransferred = true
	api.StartJwtRefresh()

	// set up with nil destination
	if provider != nil {
		// the share limits are in force before the first provide change builds
		// a provider (ensureRemoteUserNatProviderWithLock), and a month that
		// already reached its budget pauses on the loop's first step
		deviceLocal.provideShare = newDeviceLocalProvideShareWithoutRun(
			ctx,
			defaultDeviceLocalProvideShareSettings(),
			deviceLocal.provideShareStoreForSettings(settings),
			time.UTC,
			deviceLocal.log,
			func(bool) {
				deviceLocal.applyProvidePaused()
			},
			time.Now,
			time.After,
		)
		deviceLocal.lifecycleWorkers.Add(1)
		go connect.HandleError(func() {
			defer deviceLocal.lifecycleWorkers.Done()
			deviceLocal.provideShare.run()
		})
		// the extender role is built on the first provide change, which is
		// after this device exists, so its device setting and the test seam
		// are installed here (G2, L2)
		provider.extenderDnsPrivilegedPort = settings.ProvideExtenderDnsPrivilegedPort
		provider.extenderWebRtc = settings.ProvideExtenderWebRtc
		provider.extenderSettingsConfigure = settings.providerExtenderSettings
		provider.extenderRoleChanged = func() {
			deviceLocal.extenderProvideMonitor.NotifyAll()
		}
		// the role reads the measurements setting as it starts, and a change
		// reaches a running role through applyExtenderMeasurementsEnabled
		// (lag.dev/PLAN.md C4)
		provider.extenderMeasurementsEnabled = deviceLocal.GetMeasurementsEnabled
		// the role reads the router port mapping setting as it starts, and a
		// change replaces a running role (connect EXTENDER.md S10)
		provider.extenderPortMapping = deviceLocal.GetProvideExtenderPortMapping
		localUserNatSub := provider.LocalUserNat().AddReceivePacketCallback(deviceLocal.localFallbackReceive)
		deviceLocal.localUserNatSub = localUserNatSub
		// the provider client lives as long as the device, so its contract
		// stats subscription does too
		deviceLocal.providerContractStatsEventSub = provider.Client().ContractManager().AddContractStatsCallback(deviceLocal.updateProviderContractStatsEvents)
		// the network peers are tracked by the provider client. Grab the
		// monitor channel synchronously here (before any peer update can be
		// delivered) so watchNetworkPeers never misses the first change.
		networkPeersNotify := provider.Client().PeerManager().PeersMonitor().NotifyChannel()
		deviceLocal.lifecycleWorkers.Add(1)
		go connect.HandleError(func() {
			defer deviceLocal.lifecycleWorkers.Done()
			deviceLocal.watchNetworkPeers(networkPeersNotify)
		})
		// the client limit hold of the provider's transports and the plan its
		// prompt follows, armed here for the same reason
		_, clientLimitUpdate := provider.clientLimitStatus()
		_, clientLimitPlanUpdate := deviceLocal.clientLimitPlanValue.Get()
		deviceLocal.lifecycleWorkers.Add(1)
		go connect.HandleError(func() {
			defer deviceLocal.lifecycleWorkers.Done()
			deviceLocal.watchClientLimitStatus(provider, clientLimitUpdate, clientLimitPlanUpdate)
		})
		// the connected state of the provider's transports. The watch arms
		// itself before its first read, so it needs nothing armed here
		deviceLocal.lifecycleWorkers.Add(1)
		go connect.HandleError(func() {
			defer deviceLocal.lifecycleWorkers.Done()
			deviceLocal.watchProviderConnected(provider)
		})
	}

	// the network changes the host reports, delivered off its thread
	deviceLocal.lifecycleWorkers.Add(1)
	go connect.HandleError(func() {
		defer deviceLocal.lifecycleWorkers.Done()
		deviceLocal.deliverNetworkChanges()
	})

	// the API answers the device's strategy reads hold their memory in the
	// device's connect ledger, beside its carrier dials (connect
	// net_http_body_ledger.go)
	if dial := transferMemory.dialBudget(); dial != nil {
		clientStrategy.SetResponseBodyBudget(dial)
	}
	// and its API requests go one at a time over the backstop's line
	if backstop := transferMemory.memoryBackstop(); backstop != nil {
		clientStrategy.SetMemoryBackstop(backstop)
	}

	// the memory brake samples and decides on its own goroutine
	if memoryBrake != nil {
		deviceLocal.lifecycleWorkers.Add(1)
		go connect.HandleError(func() {
			defer deviceLocal.lifecycleWorkers.Done()
			memoryBrake.run(deviceLocal.ctx)
		})
	}

	// the retry of a failed connect decides off the host's thread too
	deviceLocal.lifecycleWorkers.Add(1)
	go connect.HandleError(func() {
		defer deviceLocal.lifecycleWorkers.Done()
		deviceLocal.networkRetry.Run(deviceLocal.ctx)
	})

	// Optimize follows the window from its first change, on a hosted device from
	// its first listener
	deviceLocal.optimize = newDeviceOptimizeNotes(deviceLocal)
	deviceLocal.speedCheck.changed = deviceLocal.optimize.wake
	if !deviceLocal.settings.HostedIncompatible {
		deviceLocal.optimize.need().start()
	}

	// the provider extender status, coalesced to one callback per second (F3).
	// The wake is armed here, before the goroutine exists, so a provide or
	// setting change made the instant the constructor returns wakes the watch
	// instead of closing a channel it has not armed yet
	extenderProvideUpdate := deviceLocal.extenderProvideMonitor.NotifyChannel()
	deviceLocal.lifecycleWorkers.Add(1)
	go connect.HandleError(func() {
		defer deviceLocal.lifecycleWorkers.Done()
		if hook := deviceLocal.settings.testingBeforeExtenderProvideWatch; hook != nil {
			hook()
		}
		deviceLocal.watchExtenderProvideStatus(extenderProvideUpdate)
	})

	// the notice that the selected location has no post-quantum exits, on its
	// own goroutine, which subscribes before it first reads the device. A
	// hosted device runs without post-quantum encryption, so it never checks
	if !settings.HostedIncompatible {
		deviceLocal.lifecycleWorkers.Add(1)
		go connect.HandleError(func() {
			defer deviceLocal.lifecycleWorkers.Done()
			deviceLocal.postQuantumNotice.run()
		})
	}

	// the transport quality of the window transports. The wake is made with
	// the device, so a sample that lands the instant the constructor returns
	// still wakes the watch
	if settings.EnableTransportDelay {
		deviceLocal.lifecycleWorkers.Add(1)
		go connect.HandleError(func() {
			defer deviceLocal.lifecycleWorkers.Done()
			deviceLocal.watchTransportDelay()
		})
	}

	// the trailing edge of the contract stats epoch gate: carries out the last
	// batch of a transfer, which lands inside the gate and would otherwise never
	// be emitted, and decays the bit rate of idle contracts
	deviceLocal.contracts.flushWake = deviceLocal.contractStatsFlushWake
	deviceLocal.providerContracts.flushWake = deviceLocal.contractStatsFlushWake
	deviceLocal.lifecycleWorkers.Add(1)
	go connect.HandleError(func() {
		defer deviceLocal.lifecycleWorkers.Done()
		deviceLocal.runContractStatsFlush()
	})

	// initial allocation: providing starts off (provide mode none), so the
	// provider share backs the client pair until SetProvideMode enables it
	deviceLocal.applyProvideMemorySharesWithLock(false)
	deviceLocal.mobilePacketPressure = newMobilePacketPressureGateForPlatform(
		settings.MemoryTargetByteCount,
		mobile,
	)
	deviceLocal.flowOpenerLimiter = newFlowOpenerLimiter(
		settings.flowOpenerRate,
		settings.MemoryTargetByteCount,
	)
	// a new flow over the backstop's line is dropped as one over the rate is
	deviceLocal.flowOpenerLimiter.setMemoryBackstop(transferMemory.memoryBackstop())
	if backstop := transferMemory.memoryBackstop(); backstop != nil {
		deviceLocal.flowOpenerLimiter.setDropLog(newFlowDropLog(settings.memoryBackstop.DropLog, backstop, log))
	}
	deviceLocal.updateMobilePacketPerformanceModeWithLock()
	if deviceLocal.mobilePacketPressure != nil {
		deviceLocal.platformTransportReceiveStats =
			&connect.PlatformTransportReceiveStats{}
		deviceLocal.memorySampler = newMobileMemorySampler()
		deviceLocal.memorySamplerDone = deviceLocal.memorySampler.start(deviceLocal.ctx, deviceLocal.memorySample)
	}
	deviceLocal.startTransferDiag()

	// a providing device attests its measured distance to the extenders it
	// probes and reports those measurements itself (connect/DESIGNNOTES4.md
	// §1, connect/GEOMAP.md §2.5). A device that does not provide never
	// identifies itself to an extender, so the provider installs the attestor
	// only when its provide mode leaves none, and clears it when the mode
	// returns to none or the provider closes: a device built with a provider
	// but provide mode none -- what every app build is -- probes to rank only.
	// A hosted device enables none: it never provides, and its space is shared
	// across unrelated customers, whose probes it would attest -- and report --
	// in this tenant's name. Every other provider attests, each under its own
	// key (B5), the space choosing where so that its probes take its own
	// path: a device in a space on an extender host attests on the host's
	// network client when the two dial alike, and through a runner of its
	// own space when they do not (extenderProbeAttestationPath).
	if provider != nil && !settings.HostedIncompatible {
		provider.enableProbeAttestor(log, settings.providerPingReporterSettings)
	}

	// the space's gated release is keyed by this device's client token
	// (connect/EXTENDER-UPDATE2.md §1.1). A hosted device never binds: its
	// space is shared by unrelated customers.
	deviceLocal.extenderReleaseUnbind = func() {}
	if !settings.HostedIncompatible {
		deviceLocal.extenderReleaseUnbind = networkSpace.bindExtenderRelease(api.GetByJwt)
	}

	// the VPN component's Forwarders, each following its network on its own forwarding client (sidecar §18.6), once
	// the device is whole, since each calls into the send route from its own goroutine
	deviceLocal.startForwarding()

	// the carrier policies the device starts on, logged before a saved
	// preference or a remote's sync can change them, so with the line of every
	// change after (logTransportPolicy) the log names the policy in force
	deviceLocal.logTransportPolicy(false, transportSettings, "built")
	deviceLocal.logTransportPolicy(true, providerTransportSettings, "built")

	// the space's policy follows this device from here, past every return
	// of a failed construction, and before an rpc sync can apply a profile
	deviceLocal.syncSpacePostQuantumEncryption()

	// The rpc manager starts last. From then on a remote can call the device:
	// on ios the app's DeviceRemote redials the listener until it answers, and
	// its first sync sets the provide mode and the transport settings under
	// stateLock. The setup above runs without the lock, which is safe only
	// while no remote can call in. Started before that setup, the manager let
	// the sync race the unlocked updateMobilePacketPerformanceModeWithLock, and
	// the provide-off applyProvideMemorySharesWithLock(false) overwrote the
	// shares of a provide mode the sync had set.
	if settings.EnableRpc {
		deviceLocal.deviceLocalRpcManager = newDeviceLocalRpcManagerWithDefaults(ctx, deviceLocal)
		if settings.testingAfterRpcStart != nil {
			settings.testingAfterRpcStart(deviceLocal)
		}
	} else {
		deviceLocal.securityPolicyMonitor = newSecurityPolicyMonitor(ctx, deviceLocal, settings.Verbose)
	}

	// the startup trace reads this device's ledgers and counters, and a
	// device's creation starts a trace when none runs (startup_trace.go). A
	// hosted device runs on a server for a user elsewhere, and starts none.
	if !settings.HostedIncompatible {
		noteStartupTraceDevice(deviceLocal)
	}

	ownedClientStrategyTransferred = true
	return deviceLocal, nil
}

//gomobile:noexport
func (self *DeviceLocal) Ctx() context.Context {
	return self.ctx
}

// conforms to `device`
func (self *DeviceLocal) logger() connect.Logger {
	return self.log
}

// TunnelLocalAddress returns the IPv4 address the platform assigns to the TUN
// interface. When settings.UseExperimentalTunnelAddress is set (default on for
// now) this is the 10.a.b.150 of connect.TunnelLocalIpv4 (RFC1918,
// DHCP-shaped), the same on every device on the same kind of network, so it is
// private and the browser's mDNS obfuscation masks it in WebRTC peer
// discovery; otherwise it is drawn from connect's shared 169.254/16 allocator
// (no IpMux collision). Providers never read it: packets leave from an entry
// of connect's reserved list (connect tunnel_nat.go).
func (self *DeviceLocal) TunnelLocalAddress() string {
	return self.tunnelLocalAddress.String()
}

// MapTunnelNatAddresses maps a host's own tun or peer addresses, at most one
// per family, through the device's tunnel nat (connect tunnel_nat.go): their
// packets leave from entries of the reserved list, and returns are restored
// before delivery. Map before the first packet. unmap is idempotent. Errors,
// mapping nothing, for an address of the reserved list, an invalid or zoned
// address, or two of one family.
//
//gomobile:noexport Go-only host authority.
func (self *DeviceLocal) MapTunnelNatAddresses(localAddresses []netip.Addr) (unmap func(), err error) {
	return self.tunnelNat.Map(localAddresses)
}

// TunnelDnsSetting returns the DNS configuration the platform should apply to the
// TUN. With no explicit server, DeviceLocal advertises the resolver's dedicated
// upgrade-mask address; plain DNS is required for the UpgradeMux to intercept and
// upgrade :53 traffic.
func (self *DeviceLocal) TunnelDnsSetting() *TunnelDnsSetting {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.tunnelDnsSetting
}

// SetTunnelDnsSetting overrides the platform DNS configuration. Each use case
// sets its own (apps use the default URnetwork-owned identity; server/proxy may
// differ). A non-empty Server narrows the tunnel to that single identity.
func (self *DeviceLocal) SetTunnelDnsSetting(setting *TunnelDnsSetting) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.tunnelDnsSetting = setting
}

// TunnelDnsAddressesIpv4 returns the plain-DNS IPv4 server IPs the platform should
// apply to the TUN interface (Android `addDnsServer`), sourced from the device at
// tunnel-build time like TunnelLocalAddress: the dns resolver settings'
// unencrypted local servers when set, otherwise DnsUpgradeMaskAddress. The mask
// must differ from TunnelLocalAddress: an OS treats its assigned interface
// address as a local host destination, so DNS sent there never reaches the TUN
// packet reader. Plain :53 keeps the UpgradeMux able to intercept and upgrade
// the query before the stand-in address is reached.
func (self *DeviceLocal) TunnelDnsAddressesIpv4() *StringList {
	return self.tunnelDnsAddressList(false)
}

// TunnelDnsAddressesIpv6 is TunnelDnsAddressesIpv4 for IPv6: the resolver
// settings' unencrypted local IPv6 servers when set, otherwise the IPv6
// upgrade-mask stand-in (DefaultTunnelDnsAddressIpv6), which the UpgradeMux
// claims on :53 exactly like the IPv4 mask.
func (self *DeviceLocal) TunnelDnsAddressesIpv6() *StringList {
	return self.tunnelDnsAddressList(true)
}

func (self *DeviceLocal) tunnelDnsAddressList(ipv6 bool) *StringList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	var resolver *connect.DnsResolverSettings
	if self.upgradeMuxSettings != nil && self.upgradeMuxSettings.Dns != nil {
		resolver = self.upgradeMuxSettings.Dns.Resolver
	}
	dnsAddresses := tunnelDnsAddresses(resolver, self.tunnelDnsSetting, ipv6)
	if self.tunnelLocalAddress.IsValid() {
		filteredAddresses := make([]string, 0, len(dnsAddresses))
		for _, dnsAddress := range dnsAddresses {
			address, err := netip.ParseAddr(dnsAddress)
			if err == nil && address.Unmap() == self.tunnelLocalAddress.Unmap() {
				continue
			}
			filteredAddresses = append(filteredAddresses, dnsAddress)
		}
		dnsAddresses = filteredAddresses
	}
	// A persisted/custom mask or explicit resolver can accidentally equal the
	// assigned TUN address. Never emit an empty resolver list for that collision:
	// fall back to the separately owned, routable-through-TUN mask identity.
	if len(dnsAddresses) == 0 && self.tunnelDnsSetting != nil {
		dnsAddresses = defaultTunnelDnsServers(ipv6)
	}
	addresses := NewStringList()
	addresses.addAll(dnsAddresses...)
	return addresses
}

// tunnelDnsAddresses derives the plain-dns tunnel resolver ips of one address
// family with the context-free fallback.
func tunnelDnsAddresses(resolver *connect.DnsResolverSettings, tunnelDnsSetting *TunnelDnsSetting, ipv6 bool) []string {
	return tunnelDnsAddressesWithDefault(
		resolver,
		tunnelDnsSetting,
		defaultTunnelDnsServers(ipv6),
		ipv6,
	)
}

// tunnelDnsAddressesWithDefault derives the platform DNS addresses for one
// family. Explicit local DNS remains an actual resolver override. Otherwise an
// explicit TunnelDnsSetting server wins, then the resolver's
// DnsUpgradeMaskAddress, then defaultServers. The mask is the platform-facing
// stand-in for UpgradeMux, not an upstream resolver. Entries that do not parse
// as IPs are dropped so the platform never applies a bad address.
func tunnelDnsAddressesWithDefault(
	resolver *connect.DnsResolverSettings,
	tunnelDnsSetting *TunnelDnsSetting,
	defaultServers []string,
	ipv6 bool,
) []string {
	family := func(servers []string) []string {
		out := []string{}
		for _, server := range servers {
			server = strings.TrimSpace(server)
			// `Is4() != ipv6` keeps v4 when !ipv6 and v6 when ipv6
			if addr, err := netip.ParseAddr(server); err == nil && addr.Unmap().Is4() != ipv6 {
				out = append(out, server)
			}
		}
		return out
	}
	if resolver != nil && resolver.EnableLocalDns {
		// family-classify the union so a misfiled entry still lands correctly
		servers := family(append(append([]string{}, resolver.LocalDnsIpv4...), resolver.LocalDnsIpv6...))
		if 0 < len(servers) {
			return servers
		}
	}
	if tunnelDnsSetting != nil {
		// Preserve the older explicit per-tunnel override.
		if server := strings.TrimSpace(tunnelDnsSetting.Server); server != "" {
			return family([]string{server})
		}
	}
	if tunnelDnsSetting != nil {
		if resolver != nil {
			if servers := family([]string{resolver.DnsUpgradeMaskAddress}); 0 < len(servers) {
				return servers
			}
		}
		return family(defaultServers)
	}
	return []string{}
}

// SetUpgradeMuxSettings sets how the interposed mux resolves DNS and upgrades HTTP.
// It takes effect when the remote client is next (re)created. nil disables the mux
// (direct pass-through to the exit). gomobile:noexport until a platform-friendly
// settings surface lands with the per-use-case defaults.
//
// Settings given here name their resolver directly, so they read back as
// custom dns settings (an empty PresetId).
//
//gomobile:noexport
func (self *DeviceLocal) SetUpgradeMuxSettings(settings *connect.UpgradeMuxSettings) {
	if self.setUpgradeMuxSettingsWithSelection(settings, "", "") {
		self.dnsResolverStatusChanged()
	}
}

// Installs the mux settings together with the dns selection they were derived
// from, so the read-back never pairs one with the other's predecessor. A
// changed selection starts the live mux's blocked-lookups count over, so the
// count always names the selected provider (ADBLOCK3RD I3), and starts its
// verification anew. Returns whether the dns resolver status changed, which
// the caller publishes after this returns.
func (self *DeviceLocal) setUpgradeMuxSettingsWithSelection(
	settings *connect.UpgradeMuxSettings,
	presetId string,
	personalId string,
) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if settings != nil && settings.Dns != nil {
		// the device's dns byte budget always rides the mux settings (the
		// caller does not own memory sizing), as does the learned DoH server
		// ordering, and the device's post quantum setting
		settings.Dns.MemoryTarget = self.dnsMemoryTarget
		settings.Dns.ServerStatsSeed = self.dohServerScoresSeed
		settings.Dns.PostQuantumRequired = self.postQuantumEncryption.Load
	}
	self.upgradeMuxSettings = settings
	selectionChanged := self.dnsResolver.setSelection(presetId, personalId)
	self.sockets.setResolver(self.dnsResolverSettingsWithLock())
	self.tunnelOnlySockets.setResolver(self.dnsResolverSettingsWithLock())
	// apply to the live mux immediately when non-nil (rebuilds its DohCache); nil takes
	// effect on the next client recreation, which then creates no mux
	if self.upgradeMux != nil && settings != nil {
		self.upgradeMux.SetSettings(settings)
		self.upgradeMuxLiveSettings = settings
	}
	if blockedCounter := self.dnsResolver.blockedCounter; selectionChanged && blockedCounter != nil {
		// a Fast DNS toggle keeps the selection, and so the count
		blockedCounter.ResetDnsBlockedCount()
	}
	return selectionChanged
}

// Reports current ownership of the tunnel DNS interceptor, not successful
// upstream resolution or provider health. The selected packet route must own
// a live mux with DNS interception enabled. Native owners must still serialize
// adoption of this observation with their own destination lifecycle.
func (self *DeviceLocal) GetTunnelDnsInterceptorActive() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.tunnelDnsInterceptorActiveWithLock()
}

// must be called with `stateLock`
func (self *DeviceLocal) tunnelDnsInterceptorActiveWithLock() bool {
	if self.closed || self.ctx.Err() != nil || self.upgradeMux == nil {
		return false
	}
	route := self.sendRoute.Load()
	settings := self.upgradeMuxLiveSettings
	return route != nil && route.upgradeMux == self.upgradeMux &&
		route.remoteUserNatClient != nil && settings != nil &&
		settings.Dns != nil && settings.Dns.Resolver != nil
}

// Whether a platform tunnel that captures traffic (TunnelCapturesTraffic)
// claims the device's DNS with its resolver stand-ins for every domain: while
// the interceptor is active (GetTunnelDnsInterceptorActive), and while the
// kill switch holds traffic with no window (route local off, no remote
// client), when the device drops every captured packet and a query to a
// stand-in is held in the tunnel like the rest. Not while the device routes
// locally with no window (the kill switch off): its packets leave through the
// local nat, which cannot answer a stand-in, so the platform's own resolvers
// keep answering.
//
// The root cause it closes (the support inbox 10136 sweep, apple): a tunnel
// that claimed DNS only while the interceptor was active installed the default
// routes with no DNS while the kill switch held traffic. The system kept the
// local network's resolver, which the local destinations leave outside the
// tunnel, so every lookup went to the local network in the clear while the
// kill switch blocked everything else.
func (self *DeviceLocal) GetTunnelDnsClaimed() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.tunnelDnsInterceptorActiveWithLock() {
		return true
	}
	if self.closed || self.ctx.Err() != nil {
		return false
	}
	return !self.routeLocal && self.remoteUserNatClient == nil
}

// Whether the platform's packet tunnel takes the device's own traffic: its
// default routes, and its dns once the interceptor is active. connectIntended
// is a connect the platform intends that this device may not hold yet, such as
// a saved connect a restarted tunnel has still to restore.
//
// A tunnel that is up only to provide (no connect intended, no destination,
// route local on, so the kill switch off) takes nothing. The device's traffic
// keeps its native network path, and the provider keeps running in the
// tunnel's process. Taking that traffic into a tunnel with no exit left the
// ios device with no working traffic while it provided with connect off.
// Android stopped taking it on 2026-08-18 (escape mode, android
// VpnPacketFlowConfiguration.kt), and every platform decides it here.
//
// A connect intended or a destination takes the traffic, so it waits in the
// tunnel for the exit rather than leaving in the clear while the exit comes
// up. Route local off (the kill switch) takes it with no exit at all, which is
// that setting's purpose.
func (self *DeviceLocal) TunnelCapturesTraffic(connectIntended bool) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return connectIntended ||
		self.connectLocation != nil ||
		self.remoteUserNatClient != nil ||
		!self.routeLocal
}

// DeviceLocalMemoryUsage is a point-in-time sample of the device's tracked
// memory accounting versus its target (see
// `DeviceLocalSettings.MemoryTargetByteCount`). Tracked usage covers the
// live budget accounting: in-flight dns resolution, client and provider
// transfer queues, and platform carrier reservations. With mobile or explicit
// low-profile policy, the shared transfer root also includes P2P receive-window
// admission and exact egress
// NAT ownership. Legacy non-low-profile NATs retain flow-count-only accounting.
type DeviceLocalMemoryUsage struct {
	// The fixed peer-pin child is included in the client/transfer root, not
	// additive to TotalByteCount. Counts/rejections contain no peer identities.
	// Logical pin counters are a separately sampled diagnostic;
	// root/child byte fields below remain one coherent admission snapshot.
	PeerKeyPinBudgetByteCount     int64
	PeerKeyPinUsedByteCount       int64
	PeerKeyPinReservedByteCount   int64
	PeerKeyPinReleasedByteCount   int64
	PeerKeyPinCount               int
	PeerKeyPinCapacityRefusals    int64
	PeerKeyPinEvictions           int64
	PeerKeyPinPersistenceFailures int64
	PeerKeyPinRollbackRefusals    int64
	PeerKeyPinStateFailures       int64
	TargetByteCount               int64
	DnsByteCount                  int64
	// The blocker's applied network update (connect
	// BlockerUpdater.HeldByteCount): one copy of its signed file while the
	// blocker is on, zero with the built-in list, which is read-only data of
	// the binary. Part of TotalByteCount.
	BlockerByteCount int64
	// The queues of the device rpc, between this process and its apps, both
	// directions together (device_rpc_queue_memory.go): the bound, what they
	// hold now, and the sum of the most each direction held at once. The use
	// is part of TotalByteCount; zero without a memory target.
	RpcQueueBudgetByteCount int64
	RpcQueueUsedByteCount   int64
	RpcQueuePeakByteCount   int64
	// The recent block actions and dns lookups the device keeps for the
	// screens that list them (device_local_traffic_window_memory.go). Part of
	// TotalByteCount.
	TrafficWindowByteCount int64
	// The memory sampler's ring of samples and its runtime reader
	// (memory_sampler.go), on a mobile device with a memory target. Its ring
	// is released when the device closes, and the samples it held then are
	// kept until taken. Part of TotalByteCount.
	MemorySamplerByteCount int64
	// What the pools of the process hold free for reuse (connect
	// GetPoolRetainedStats): the message pools' buffers, the send items, the
	// decoded Packs, and quic-go's packet buffers and frames. What is in use
	// is its user's ledger's. The pools are the process's, so every device of
	// one counts the same bytes. Part of TotalByteCount.
	MessagePoolRetainedByteCount     int64
	SendItemPoolRetainedByteCount    int64
	DecodedPackPoolRetainedByteCount int64
	QuicFreeListRetainedByteCount    int64
	// What API requests in flight hold that outlived the device whose connect
	// ledger they were in, until the next device's takes them over (connect
	// UnownedApiMemoryByteCount). The process's, as the pools are. Part of
	// TotalByteCount.
	UnownedApiByteCount int64
	// What the extender directory of the device's network space holds: its
	// records, addresses and indexes (connect
	// ExtenderDirectory.HeldByteCount). The directory is the space's, so every
	// open device on one space counts the same bytes, and a closed device
	// counts none of them. Part of TotalByteCount.
	ExtenderDirectoryByteCount int64

	ClientSendByteCount    int64
	ClientReceiveByteCount int64
	// Shared consumer-head recovery is included once in ClientReceiveByteCount.
	ClientReceiveHeadRecoveryBudgetByteCount   int64
	ClientReceiveHeadRecoveryUsedByteCount     int64
	ClientReceiveHeadRecoveryReservedByteCount int64
	ClientReceiveHeadRecoveryReleasedByteCount int64
	// PackQueue* isolates the device-wide aggregate decoded-pack handoff
	// budget already included in ClientReceiveByteCount. It is shared by the
	// control client, window clients, and provider so diagnostics can distinguish
	// active queue pressure from allocator or message-pool retention.
	PackQueueUsedByteCount     int64
	PackQueueCapacityByteCount int64
	ProviderSendByteCount      int64
	ProviderReceiveByteCount   int64
	// Shared provider-head recovery is included once in ProviderReceiveByteCount.
	ProviderReceiveHeadRecoveryBudgetByteCount   int64
	ProviderReceiveHeadRecoveryUsedByteCount     int64
	ProviderReceiveHeadRecoveryReservedByteCount int64
	ProviderReceiveHeadRecoveryReleasedByteCount int64
	// The root includes client/provider queues, the shared Pack queue once,
	// all P2P generations, and both NATs. Child samples are diagnostic subsets,
	// not additional memory. Root and group fields share one coherent snapshot.
	TransferRootBudgetByteCount int64
	TransferRootUsedByteCount   int64
	// What small work counts in the root beside what it admits (connect
	// TransferMemoryBudget.Count): the tunnel nat's flows. Never refused, and
	// part of TotalByteCount (owner 2026-12-19: count all, limit the big).
	TransferRootCountedByteCount int64
	// The connect ledger of carrier dials in flight and API answers being
	// read, taken out of the root (DeviceLocalSettings.DialMemoryByteCount).
	// Its use is part of TotalByteCount; zero without a ledger.
	DialLedgerBudgetByteCount int64
	DialLedgerUsedByteCount   int64
	// What the API work counts in the connect ledger beside what it admits:
	// its requests, their copies, the window discoveries, the exits' setups
	// and the post-quantum key derivations (connect net_http_api_memory.go).
	// Part of TotalByteCount; zero without a ledger.
	DialLedgerCountedByteCount int64
	// The window multi client's flows' ledger, taken out of the root
	// (DeviceLocalSettings.flowMemoryTargetFraction), and what its flows,
	// races, SYN retries, probes and stats paths count in it (connect
	// ip_remote_multi_client_flow_memory.go). Part of TotalByteCount; zero
	// without a ledger.
	FlowLedgerBudgetByteCount  int64
	FlowLedgerCountedByteCount int64
	// The capacity the API answers read into the ledger held past their
	// reservations, read anyway, one answer at a time (connect
	// ClientStrategy.ResponseBodyOverflowByteCount).
	// Cumulative for the device's strategy; zero without a ledger.
	DialLedgerResponseBodyOverflowByteCount int64
	// What the connections of the exit nat hold for their lifetime, in the root
	// beside the data they move (DeviceLocalSettings.exitFlowMemoryTargetFraction).
	// Zero when the nat's ledger holds both.
	NatFlowBudgetByteCount int64
	NatFlowUsedByteCount   int64

	TransferRootReservedByteCount    int64
	TransferRootReleasedByteCount    int64
	ClientTransferBudgetByteCount    int64
	ClientTransferUsedByteCount      int64
	ProviderTransferBudgetByteCount  int64
	ProviderTransferUsedByteCount    int64
	NatBudgetByteCount               int64
	NatUsedByteCount                 int64
	NatReservedByteCount             int64
	NatReleasedByteCount             int64
	PlatformTransportBudgetByteCount int64
	PlatformTransportUsedByteCount   int64
	PlatformTransportMaxCount        int
	PlatformTransportUsedCount       int
	PlatformTransportPendingH1Count  int
	PlatformTransportPendingH1Bytes  int64
	PlatformTransportReservedBytes   int64
	PlatformTransportReleasedBytes   int64
	// Handoff fields come from the same private-budget Stats call as pending
	// admission. Window readiness is sampled from this DeviceLocal's current
	// client under stateLock, not from a process-wide ingress readiness flag.
	// The budget and window own separate locks: this is a same-owner sample,
	// not proof of event-time ordering or of one reservation's lifetime.
	PlatformTransportPendingHandoffCount int
	PlatformTransportActiveHandoffCount  int
	PlatformTransportHandoffByteCount    int64
	PlatformTransportHandoffCount        int
	PlatformTransportHandoffID           int64
	PlatformTransportHandoffFromClass    string
	PlatformTransportHandoffToClass      string
	PlatformTransportHandoffH1ByteCount  int64
	ProviderWindowKnown                  bool
	ProviderWindowMinSatisfied           bool
	// PlatformTransportPreemptedH3Count is the lifetime count for this
	// DeviceLocal's private carrier budget. Embedders aggregate it without
	// exporting device identity so a repeated H1/H3 handoff loop remains
	// observable without customer labels.
	PlatformTransportPreemptedH3Count int64
	TotalByteCount                    int64
}

// What the process's pools hold free, of the total.
func (self *DeviceLocalMemoryUsage) poolRetainedByteCount() int64 {
	return self.MessagePoolRetainedByteCount + self.SendItemPoolRetainedByteCount +
		self.DecodedPackPoolRetainedByteCount + self.QuicFreeListRetainedByteCount
}

// What the device reports of its space's extender directory: all it holds while
// the device is open, and nothing from its close on, since the directory is the
// space's and goes on without it.
func (self *DeviceLocal) extenderDirectoryByteCount() int64 {
	if self.networkSpace == nil || self.GetDone() {
		return 0
	}
	return self.networkSpace.extenderDirectoryByteCount()
}

// MemoryUsed samples the tracked memory accounting of this device's areas
func (self *DeviceLocal) MemoryUsed() *DeviceLocalMemoryUsage {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	usage := &DeviceLocalMemoryUsage{
		TargetByteCount:  self.settings.MemoryTargetByteCount,
		DnsByteCount:     self.dnsMemoryTarget.Used(),
		BlockerByteCount: int64(self.blockerUpdater.HeldByteCount()),
	}
	usage.RpcQueueUsedByteCount, usage.RpcQueuePeakByteCount, usage.RpcQueueBudgetByteCount = self.rpcQueueMemory.stats()
	usage.TrafficWindowByteCount = self.trafficWindowByteCount.Load()
	usage.MemorySamplerByteCount = self.memorySampler.byteCount()
	pools := connect.GetPoolRetainedStats()
	usage.MessagePoolRetainedByteCount = int64(pools.MessagePoolByteCount)
	usage.SendItemPoolRetainedByteCount = int64(pools.SendItemPoolByteCount)
	usage.DecodedPackPoolRetainedByteCount = int64(pools.DecodedPackPoolByteCount)
	usage.QuicFreeListRetainedByteCount = int64(pools.QuicFreeListByteCount)
	usage.UnownedApiByteCount = int64(connect.UnownedApiMemoryByteCount())
	usage.ExtenderDirectoryByteCount = self.extenderDirectoryByteCount()
	if self.peerKeyPinStore != nil {
		pins := self.peerKeyPinStore.Stats()
		usage.PeerKeyPinCount = pins.PeerCount
		usage.PeerKeyPinCapacityRefusals = int64(pins.CapacityRefusals)
		usage.PeerKeyPinEvictions = int64(pins.Evictions)
		usage.PeerKeyPinPersistenceFailures = int64(pins.PersistenceFailures)
		usage.PeerKeyPinRollbackRefusals = int64(pins.RollbackRefusals)
		usage.PeerKeyPinStateFailures = int64(pins.StateFailures)
	}
	var packQueueBudget *connect.TransferMemoryBudget
	if sendBufferSettings := self.settings.ClientSettings.SendBufferSettings; sendBufferSettings != nil && sendBufferSettings.ResendQueueBudget != nil {
		usage.ClientSendByteCount = sendBufferSettings.ResendQueueBudget.UsedByteCount()
	}
	if receiveBufferSettings := self.settings.ClientSettings.ReceiveBufferSettings; receiveBufferSettings != nil {
		if receiveBufferSettings.ReceiveQueueBudget != nil {
			usage.ClientReceiveByteCount = receiveBufferSettings.ReceiveQueueBudget.UsedByteCount()
		}
		if recovery := receiveBufferSettings.ReceiveHeadRecoveryBudget; recovery != nil {
			stats := recovery.Stats()
			usage.ClientReceiveHeadRecoveryBudgetByteCount = stats.TotalByteCount
			usage.ClientReceiveHeadRecoveryUsedByteCount = stats.UsedByteCount
			usage.ClientReceiveHeadRecoveryReservedByteCount = stats.ReservedByteCount
			usage.ClientReceiveHeadRecoveryReleasedByteCount = stats.ReleasedByteCount
			usage.ClientReceiveByteCount += stats.UsedByteCount
		}
		if receiveBufferSettings.PackQueueBudget != nil {
			packQueueBudget = receiveBufferSettings.PackQueueBudget
			usage.PackQueueUsedByteCount = receiveBufferSettings.PackQueueBudget.UsedByteCount()
			usage.PackQueueCapacityByteCount = receiveBufferSettings.PackQueueBudget.TotalByteCount()
			usage.ClientReceiveByteCount += usage.PackQueueUsedByteCount
		}
	}
	if self.provider != nil {
		// a nil pair means the provider shares the device client budgets
		// (already counted above)
		if resendQueueBudget, receiveQueueBudget := self.provider.transferBudgets(); resendQueueBudget != nil {
			usage.ProviderSendByteCount = resendQueueBudget.UsedByteCount()
			usage.ProviderReceiveByteCount = receiveQueueBudget.UsedByteCount()
		}
	}
	platformTransportStats := self.platformTransportBudget.Stats()
	applyPlatformTransportMemoryUsage(usage, platformTransportStats)
	applyDeviceLocalTransferMemoryUsage(usage, self.transferMemory, packQueueBudget)
	switch client := self.remoteUserNatClient.(type) {
	case *connect.RemoteUserNatClient:
		// Fixed destinations have the same readiness semantics as GetWindowStatus.
		applyProviderWindowMemoryUsage(usage, &connect.WindowExpandEvent{MinSatisfied: true})
	case *connect.RemoteUserNatMultiClient:
		// Do not copy provider maps or identities merely to sample readiness.
		applyProviderWindowMemoryUsage(usage, client.Monitor().WindowExpandEvent())
	}
	usage.TotalByteCount = usage.DnsByteCount + usage.BlockerByteCount +
		usage.RpcQueueUsedByteCount + usage.TrafficWindowByteCount + usage.MemorySamplerByteCount +
		usage.poolRetainedByteCount() + usage.UnownedApiByteCount + usage.ExtenderDirectoryByteCount +
		usage.ClientSendByteCount + usage.ClientReceiveByteCount +
		usage.ProviderSendByteCount + usage.ProviderReceiveByteCount +
		usage.PlatformTransportUsedByteCount
	if self.transferMemory != nil {
		// the flows' ledger is beside the root, as the connect ledger is;
		// each holds what it admits and what small work counts in it. A
		// device whose flows have no share has no flows' ledger
		// (flowMemoryTargetFraction).
		flowLedgerUsedByteCount := int64(0)
		if flows := self.transferMemory.flowBudget(); flows != nil {
			flowLedgerUsedByteCount = int64(flows.UsedByteCount())
		}
		usage.TotalByteCount = usage.DnsByteCount + usage.BlockerByteCount +
			usage.RpcQueueUsedByteCount + usage.TrafficWindowByteCount + usage.MemorySamplerByteCount +
			usage.poolRetainedByteCount() + usage.UnownedApiByteCount + usage.ExtenderDirectoryByteCount +
			usage.TransferRootUsedByteCount + usage.TransferRootCountedByteCount +
			usage.DialLedgerUsedByteCount + usage.DialLedgerCountedByteCount +
			flowLedgerUsedByteCount + usage.FlowLedgerCountedByteCount +
			usage.PlatformTransportUsedByteCount
	}
	if dial := self.transferMemory.dialBudget(); dial != nil && self.clientStrategy != nil && self.clientStrategy.ResponseBodyBudget() == dial {
		usage.DialLedgerResponseBodyOverflowByteCount = self.clientStrategy.ResponseBodyOverflowByteCount()
	}
	return usage
}

func applyPlatformTransportMemoryUsage(
	usage *DeviceLocalMemoryUsage,
	platformTransportStats connect.PlatformTransportBudgetStats,
) {
	usage.PlatformTransportBudgetByteCount = platformTransportStats.TotalByteCount
	usage.PlatformTransportUsedByteCount = platformTransportStats.UsedByteCount
	usage.PlatformTransportMaxCount = platformTransportStats.MaxTransportCount
	usage.PlatformTransportUsedCount = platformTransportStats.UsedTransportCount
	usage.PlatformTransportPendingH1Count = platformTransportStats.PendingH1Count
	usage.PlatformTransportPendingH1Bytes = platformTransportStats.PendingH1ByteCount
	usage.PlatformTransportReservedBytes = platformTransportStats.ReservedByteCount
	usage.PlatformTransportReleasedBytes = platformTransportStats.ReleasedByteCount
	usage.PlatformTransportPendingHandoffCount = platformTransportStats.PendingHandoffCount
	usage.PlatformTransportActiveHandoffCount = platformTransportStats.ActiveHandoffCount
	usage.PlatformTransportHandoffByteCount = platformTransportStats.ActiveHandoffByteCount
	usage.PlatformTransportHandoffCount = platformTransportStats.ActiveHandoffTransportCount
	usage.PlatformTransportHandoffID = int64(min(platformTransportStats.ActiveHandoffID, uint64(1<<63-1)))
	usage.PlatformTransportHandoffFromClass = platformTransportStats.ActiveHandoffFromClass
	usage.PlatformTransportHandoffToClass = platformTransportStats.ActiveHandoffToClass
	usage.PlatformTransportHandoffH1ByteCount = platformTransportStats.ActiveHandoffH1ByteCount
	if platformTransportStats.PreemptedH3Count > uint64(1<<63-1) {
		usage.PlatformTransportPreemptedH3Count = 1<<63 - 1
	} else {
		usage.PlatformTransportPreemptedH3Count = int64(platformTransportStats.PreemptedH3Count)
	}
}

// The window policy the host chose for every multi client of the device: the
// process counters its windows count into, whether its strict windows hand
// drained slots over, whether its windows hold their refill while the payer is
// out of balance or while no user is active, whose record of user activity
// they read, whether they hold one exit until the device's first user traffic
// (the cold hold), which providers its normal windows ask for, whether it has a
// limited window, and the sizes of its quality and speed windows. Applied
// after the developer override of the limited window's fraction, so a host's
// DisableLimitedWindow outranks it, and after the memory profile sized the
// windows, so the host's sizes replace the profile's. The sizes go into a map
// of the settings' own, so settings that shared the profile's map keep it. A
// hosted device's multi client has no local route.
func applyDeviceLocalWindowClientSettings(settings *connect.MultiClientSettings, deviceLocalSettings *DeviceLocalSettings) {
	// a hosted device never routes locally: its local route would leave from
	// the host's own address and network. Its multi client blocks what a rule
	// would route locally instead, an allowed safety drop and port 25 included
	// (connect MultiClientSettings.NeverRouteLocally)
	if deviceLocalSettings.HostedIncompatible {
		settings.NeverRouteLocally = true
		// the host learns of a refused port 25 packet, with nothing of it
		settings.NeverLocalSmtpAttempt = deviceLocalSettings.HostedSmtpAttempt
		// the host runs the exits of many devices, and pings on the shared
		// wall-clock boundaries leave it as one burst. Each exit pings at its
		// own offset in the rest interval instead (connect
		// MultiClientSettings.CPingJitter), as its transports do
		// (windowPlatformTransportSettings); apps keep the aligned pings
		settings.CPingJitter = settings.CPingRestTimeout
	}
	// a device's connections say their own receive window from the start, an
	// app's as a hosted device's (connect
	// MultiClientSettings.DownloadStartWindowByteCount)
	settings.DownloadStartWindowByteCount = 0
	// an app's windows leave a stalled exit in seconds while the device's
	// link delivers (app_window_exit_timers.go)
	applyAppWindowAckTimeout(settings, deviceLocalSettings)
	settings.WindowClientStats = deviceLocalSettings.WindowClientStats
	settings.StrictWindowHandover = deviceLocalSettings.StrictWindowHandover
	settings.OutOfBalanceRefillProbe = deviceLocalSettings.OutOfBalanceRefillProbe
	settings.IdleRefillHold = deviceLocalSettings.IdleRefillHold
	settings.UserActivitySince = deviceLocalSettings.UserActivitySince
	settings.UserTrafficCarried = deviceLocalSettings.UserTrafficCarried
	settings.SilentExitHedgeBudget = deviceLocalSettings.SilentExitHedgeBudget
	settings.ColdStartStats = deviceLocalSettings.ColdStartStats
	if deviceLocalSettings.NormalWindowSelectors != nil {
		settings.NormalWindowSelectors = *deviceLocalSettings.NormalWindowSelectors
	}
	if deviceLocalSettings.DisableLimitedWindow {
		settings.LimitedWindowSizeFraction = 0
	}
	if deviceLocalSettings.QualityWindowSize != nil || deviceLocalSettings.SpeedWindowSize != nil {
		windowSizes := maps.Clone(settings.WindowSizes)
		if windowSizes == nil {
			windowSizes = map[connect.WindowType]connect.WindowSizeSettings{}
		}
		if deviceLocalSettings.QualityWindowSize != nil {
			windowSizes[connect.WindowTypeQuality] = *deviceLocalSettings.QualityWindowSize
		}
		if deviceLocalSettings.SpeedWindowSize != nil {
			windowSizes[connect.WindowTypeSpeed] = *deviceLocalSettings.SpeedWindowSize
		}
		settings.WindowSizes = windowSizes
	}
}

// Keeps an absent/reset window unknown instead of manufacturing readiness.
func applyProviderWindowMemoryUsage(usage *DeviceLocalMemoryUsage, window *connect.WindowExpandEvent) {
	usage.ProviderWindowKnown = window != nil
	usage.ProviderWindowMinSatisfied = window != nil && window.MinSatisfied
}

// SetClientSecurityPolicyGenerator sets the multi-client (the device's own traffic) security policy.
//
//gomobile:noexport
func (self *DeviceLocal) SetClientSecurityPolicyGenerator(g func(context.Context, *connect.SecurityPolicyStatsCollector) connect.SecurityPolicy) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.clientSecurityPolicyGenerator = g
}

// SetProviderSecurityPolicyGenerator sets the provider (egressing remote clients' traffic) security
// policy. Defaults to the reversed client policy (connect.DefaultProviderSecurityPolicyWithStats).
//
//gomobile:noexport
func (self *DeviceLocal) SetProviderSecurityPolicyGenerator(g func(context.Context, *connect.SecurityPolicyStatsCollector) connect.SecurityPolicy) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.providerSecurityPolicyGenerator = g
}

func (self *DeviceLocal) RefreshToken(attempt int) error {
	self.GetApi().RequestJwtRefresh()
	return nil
}

// Limits a profile on the way into a hosted device's stored state, so
// `GetPerformanceProfile` is truthful and the input profile is not mutated in
// place. Every profile write passes through here (the preference catalog's
// normalize and apply).
//
// Direct mode (`AllowDirect`) is forced off. Direct mode on a hosted device
// would leak that the device is hosted, and where it is hosted, via the host
// addresses in the direct connection setup. Defense in depth alongside the
// equivalent hard limit on the live multi client
// (`connect.MultiClientSettings.OverrideAllowDirect` = false).
//
// Post-quantum encryption (`PostQuantumEncryption`) is forced off, so a hosted
// device's window clients run no per-peer session, as a hosted window without
// it always has: no required sessions, no wait for a processed key
// registration, and no post-quantum-only provider pool. A device that is not
// hosted, every app's, keeps the setting.
func (self *DeviceLocal) hostedSafePerformanceProfile(performanceProfile *PerformanceProfile) *PerformanceProfile {
	if !self.settings.HostedIncompatible {
		return performanceProfile
	}
	if performanceProfile == nil || !performanceProfile.AllowDirect && !performanceProfile.PostQuantumEncryption {
		return performanceProfile
	}
	limited := *performanceProfile
	limited.AllowDirect = false
	limited.PostQuantumEncryption = false
	return &limited
}

// Whether post-quantum encryption is a choice on this device: not on a hosted
// one, which always runs without it (hostedSafePerformanceProfile).
func (self *DeviceLocal) postQuantumEncryptionAvailable() bool {
	return !self.settings.HostedIncompatible
}

// The profile the device stores for one a caller sets, never the caller's
// pointer. On an app device no profile is the default profile
// (DefaultPerformanceProfile), so a caller that passes nil for "the default"
// keeps post-quantum encryption on; a hosted device's limits apply
// (hostedSafePerformanceProfile), and it keeps nil as nil.
func (self *DeviceLocal) ownPerformanceProfile(performanceProfile *PerformanceProfile) *PerformanceProfile {
	if performanceProfile == nil && !self.settings.HostedIncompatible {
		return DefaultPerformanceProfile()
	}
	return clonePerformanceProfile(self.hostedSafePerformanceProfile(performanceProfile))
}

// nil sets the default profile on an app device (ownPerformanceProfile).
func (self *DeviceLocal) SetPerformanceProfile(performanceProfile *PerformanceProfile) {
	_ = self.setLocalCatalogPreference("performance-profile", performanceProfile)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyPerformanceProfileWithLock(performanceProfile *PerformanceProfile) (func(), error) {
	if limited := self.hostedSafePerformanceProfile(performanceProfile); limited != performanceProfile {
		self.log.Infof(
			"[device]hosted incompatible: forced off AllowDirect=%t PostQuantumEncryption=%t\n",
			performanceProfile.AllowDirect,
			performanceProfile.PostQuantumEncryption,
		)
		performanceProfile = limited
	}
	// Own the stored value. App presentation layers commonly retain and mutate
	// their model objects; retaining the caller's pointer would let those
	// mutations silently change transport policy without change detection,
	// callbacks, or a corresponding multi-client update.
	performanceProfile = clonePerformanceProfile(performanceProfile)
	var remoteUserNatClient connect.UserNatClient
	var multiClient *connect.RemoteUserNatMultiClient
	var apiGenerator *connect.ApiMultiClientGenerator
	storedChanged := false
	behaviorChanged := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		storedChanged = !performanceProfileValuesEqual(self.performanceProfile, performanceProfile)
		if storedChanged {
			behaviorChanged = !performanceProfilesEqual(self.performanceProfile, performanceProfile)
			self.performanceProfile = performanceProfile
			// the next DoH lookup holds to it
			self.postQuantumEncryption.Store(performanceProfile != nil && performanceProfile.PostQuantumEncryption)
			if behaviorChanged {
				remoteUserNatClient = self.remoteUserNatClient
			}
			multiClient, _ = self.remoteUserNatClient.(*connect.RemoteUserNatMultiClient)
			apiGenerator = self.apiMultiClientGenerator
		}
	}()
	if !storedChanged {
		// Presentation layers reconstruct value objects when they resume.
		// An exactly equal value changes neither public state nor behavior.
		return nil, nil
	}
	if multiClient != nil {
		// Auto's limit (device_local_advanced.go); a limit that did not
		// change changes nothing
		multiClient.SetWindowSizeLimit(self.windowSizeLimitWithLock())
	}
	// the exit filter of the live connection, when it changed
	self.applyExitFilter(apiGenerator, multiClient, deviceExitFilter(performanceProfile))
	// Unique IP on, off, or for another exit class (device_local_unique_exit.go)
	uniqueExitNotify := self.updateUniqueExitForProfile()
	if remoteUserNatClient != nil {
		switch v := remoteUserNatClient.(type) {
		case *connect.RemoteUserNatClient:
			// pqe applies to the multi client window clients only; the
			// single client path carries just the direct-mode setting
			if performanceProfile != nil {
				v.SetAllowDirect(performanceProfile.AllowDirect)
			} else {
				v.SetAllowDirect(false)
			}
		case *connect.RemoteUserNatMultiClient:
			// every stored profile passed validatePerformanceProfile, the
			// multi client's own validation, so the multi client takes it
			_ = v.SetPerformanceProfile(self.installedPerformanceProfile(performanceProfile))
		}
	}
	// Preserve the public value contract even when this was only a
	// representation change (for example nil -> explicit auto). Listeners and
	// getters see what was set, while the live transport above remains
	// untouched unless installed behavior changed.
	return func() {
		if uniqueExitNotify != nil {
			uniqueExitNotify()
		}
		// the space's dials and lookups follow the setting from their next
		self.syncSpacePostQuantumEncryption()
		self.performanceProfileChanged(performanceProfile)
	}, nil
}

// Hands the device's post quantum setting to its space, whose key exchange
// policy holds the platform dials and the control-name lookups to it
// (NetworkSpace.setDevicePostQuantumEncryption). A hosted device, whose profile
// is always without it, leaves the shared space to its default. Called with no
// lock held.
func (self *DeviceLocal) syncSpacePostQuantumEncryption() {
	if self.settings.HostedIncompatible {
		return
	}
	self.networkSpace.setDevicePostQuantumEncryption(self, self.postQuantumEncryption.Load())
}

// The device's own profile, which it always knows (see
// DeviceRemote.knownPerformanceProfile).
func (self *DeviceLocal) knownPerformanceProfile() (*PerformanceProfile, bool) {
	return self.GetPerformanceProfile(), true
}

func (self *DeviceLocal) GetPerformanceProfile() *PerformanceProfile {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return clonePerformanceProfile(self.performanceProfile)
}

// GetPublicIdentityKey returns a copy of the provider client's long-lived
// public identity key, or nil when the device has no provider
func (self *DeviceLocal) GetPublicIdentityKey() []byte {
	client := self.providerClientSnapshot()
	if client == nil {
		return nil
	}
	// `ClientKeyManager.PublicKey` returns a fresh copy
	return []byte(client.ClientKeyManager().PublicKey())
}

func (self *DeviceLocal) GetPublicIdentityKeyHash() string {
	publicKey := self.GetPublicIdentityKey()
	if len(publicKey) == 0 {
		return ""
	}
	return PublicIdentityKeyHash(publicKey)
}

// NoteUserActivity tells the device's windows that the host recorded user
// activity (DeviceLocalSettings.UserActivitySince, UserTrafficCarried): a
// window whose refill waits for a user, or that the cold hold keeps at one
// exit until the device's first user traffic, wakes and expands. Lock-free,
// so the host may call it on its traffic path; a device with no multi client
// ignores it.
//
//gomobile:noexport
func (self *DeviceLocal) NoteUserActivity() {
	if multi := self.activityMultiClient.Load(); multi != nil {
		multi.NoteUserActivity()
	}
}

// GetProviderIdentities returns the providers with an established,
// identity-verified e2e session. Empty (never nil) when disconnected
func (self *DeviceLocal) GetProviderIdentities() *ProviderIdentityList {
	providerIdentities := self.providerIdentities()
	self.toldProviderIdentities.answered(sortedProviderIdentities(providerIdentities))
	return providerIdentities
}

// The identities in client id order: they are a set, which two readings may
// list in another order.
func sortedProviderIdentities(providerIdentities *ProviderIdentityList) []*ProviderIdentity {
	sorted := providerIdentities.getAll()
	slices.SortFunc(sorted, func(a *ProviderIdentity, b *ProviderIdentity) int {
		return a.ClientId.Cmp(b.ClientId)
	})
	return sorted
}

// What GetProviderIdentities answers.
func (self *DeviceLocal) providerIdentities() *ProviderIdentityList {
	var remoteUserNatClient connect.UserNatClient
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		remoteUserNatClient = self.remoteUserNatClient
	}()

	providerIdentities := NewProviderIdentityList()
	if multi, ok := remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
		for _, peerIdentity := range multi.PeerIdentities() {
			providerIdentities.Add(&ProviderIdentity{
				ClientId:            newId(peerIdentity.PeerId),
				PublicKey:           bytes.Clone(peerIdentity.PublicKey),
				PostQuantumVerified: peerIdentity.IdentityMode == connect.PeerIdentityModeHybrid,
				PostQuantumKeyHash:  bytes.Clone(peerIdentity.PostQuantumKeyHash),
			})
		}
	}
	return providerIdentities
}

// GetConnectedProviderLocations returns the currently connected
// (routing-eligible) window providers with their locations, sorted
// oldest-connected first. Empty (never nil) when disconnected
func (self *DeviceLocal) GetConnectedProviderLocations() *ConnectedProviderLocationList {
	locations := self.connectedProviderLocations()
	self.toldConnectedProviderLocations.answered(locations.getAll())
	return locations
}

// What GetConnectedProviderLocations answers.
func (self *DeviceLocal) connectedProviderLocations() *ConnectedProviderLocationList {
	monitor := self.windowMonitor()
	if monitor == nil {
		return NewConnectedProviderLocationList()
	}
	providerEvents := windowMonitorProviderEvents(monitor)
	if self.removedProviders == nil {
		return deriveConnectedProviderLocations(providerEvents)
	}
	// a provider the user removed stays out until the window reports it gone
	return self.removedProviders.connectedProviderLocations(providerEvents, time.Now())
}

func performanceProfilesEqual(a *PerformanceProfile, b *PerformanceProfile) bool {
	allowDirect := func(profile *PerformanceProfile) bool {
		return profile != nil && profile.AllowDirect
	}
	postQuantumEncryption := func(profile *PerformanceProfile) bool {
		return profile != nil && profile.PostQuantumEncryption
	}
	if allowDirect(a) != allowDirect(b) ||
		postQuantumEncryption(a) != postQuantumEncryption(b) {
		return false
	}

	// the window type the profile installs (toConnectPerformanceProfile):
	// Fixed IP in Auto runs in the quality window
	windowType := func(profile *PerformanceProfile) WindowType {
		if profile == nil {
			return WindowTypeAuto
		}
		switch profile.WindowType {
		case WindowTypeQuality, WindowTypeSpeed:
			return profile.WindowType
		default:
			if IsFixedIpPerformanceProfile(profile) {
				return WindowTypeQuality
			}
			return WindowTypeAuto
		}
	}
	aWindowType := windowType(a)
	bWindowType := windowType(b)
	if aWindowType != bWindowType {
		return false
	}
	if aWindowType == WindowTypeAuto {
		// Auto mode ignores WindowSize; nil, unset, and explicit auto install
		// the same transport behavior.
		return true
	}
	return windowSizeSettingsEqual(a.WindowSize, b.WindowSize) &&
		fixedIpBackupSpecsEqual(installedFixedIpBackup(a), installedFixedIpBackup(b))
}

// performanceProfileValuesEqual compares the exact public value rather than
// installed transport behavior. It deliberately distinguishes nil, unset,
// and explicit auto so Set/Get and listener round trips preserve app state.
func performanceProfileValuesEqual(a *PerformanceProfile, b *PerformanceProfile) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.WindowType != b.WindowType ||
		a.AllowDirect != b.AllowDirect ||
		a.PostQuantumEncryption != b.PostQuantumEncryption ||
		a.AutoWindowSizeLimit != b.AutoWindowSizeLimit ||
		a.ResidentialOnly != b.ResidentialOnly ||
		a.CarrierId != b.CarrierId ||
		a.StrictLocation != b.StrictLocation ||
		!fixedIpBackupSpecsEqual(a.FixedIpBackup, b.FixedIpBackup) ||
		a.UniqueIp != b.UniqueIp {
		return false
	}
	if a.WindowSize == nil || b.WindowSize == nil {
		return a.WindowSize == nil && b.WindowSize == nil
	}
	return *a.WindowSize == *b.WindowSize
}

func fixedIpBackupSpecsEqual(a *FixedIpBackupSpec, b *FixedIpBackupSpec) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func clonePerformanceProfile(performanceProfile *PerformanceProfile) *PerformanceProfile {
	if performanceProfile == nil {
		return nil
	}
	cloned := *performanceProfile
	if performanceProfile.WindowSize != nil {
		windowSize := *performanceProfile.WindowSize
		cloned.WindowSize = &windowSize
	}
	if performanceProfile.FixedIpBackup != nil {
		fixedIpBackup := *performanceProfile.FixedIpBackup
		cloned.FixedIpBackup = &fixedIpBackup
	}
	return &cloned
}

func windowSizeSettingsEqual(a *WindowSizeSettings, b *WindowSizeSettings) bool {
	effective := func(settings *WindowSizeSettings) WindowSizeSettings {
		if settings != nil {
			return *settings
		}
		// Mirrors connect.DefaultWindowSizeSettings, which is what
		// toConnectWindowSize installs for an omitted fixed window.
		return WindowSizeSettings{
			WindowSizeMin:            1,
			WindowSizeMax:            1,
			WindowSizeHardMax:        4,
			WindowSizeReconnectScale: 1.0,
			KeepHealthiestCount:      1,
		}
	}
	aEffective := effective(a)
	bEffective := effective(b)
	return aEffective == bEffective
}

func connectLocationsEqual(a *ConnectLocation, b *ConnectLocation) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equals(b)
}

func connectLocationTransportEqual(a *ConnectLocation, b *ConnectLocation) bool {
	if !connectLocationsEqual(a, b) {
		return false
	}
	if a == nil {
		return true
	}
	// NetworkPeer changes admission, receive-buffer sizing, and the provider
	// mode used by this destination, an extender pin changes how the
	// destination is dialed (K10), and the excluded locations change which
	// providers it uses (exit_location_exclusion.go). The other descriptive
	// location fields do not affect the installed transport.
	return a.NetworkPeer == b.NetworkPeer &&
		a.ExtenderIp == b.ExtenderIp &&
		idListsEqual(a.ExcludeLocationIds, b.ExcludeLocationIds)
}

// The extender pin of a stayed-on exit (K10) as the transport hint of the
// location's one fixed spec, which hands it to that destination's window
// clients. A location without a client id, or without a pin that parses,
// leaves the specs as they are. The hint is not part of the fingerprint.
func setConnectLocationTransportHint(location *ConnectLocation, specs []*connect.ProviderSpec) {
	if location == nil || location.ConnectLocationId == nil || location.ConnectLocationId.ClientId == nil {
		return
	}
	extenderIp, err := netip.ParseAddr(strings.TrimSpace(location.ExtenderIp))
	if err != nil {
		return
	}
	clientId := location.ConnectLocationId.ClientId.toConnectId()
	for _, spec := range specs {
		if spec != nil && spec.ClientId != nil && *spec.ClientId == clientId {
			spec.TransportHint = &connect.TransportHint{ExtenderIp: extenderIp.Unmap()}
		}
	}
}

// GetSupportsExtenderPin reports that this device keeps a stayed-on exit on
// its extender (K10). A hosted device never dials an extender (K8), so it has
// none to keep.
func (self *DeviceLocal) GetSupportsExtenderPin() bool {
	return self.settings == nil || !self.settings.HostedIncompatible
}

func idsEqual(a *Id, b *Id) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Cmp(b) == 0
}

func connectLocationValuesEqual(a *ConnectLocation, b *ConnectLocation) bool {
	if !connectLocationsEqual(a, b) {
		return false
	}
	if a == nil {
		return true
	}
	return a.Name == b.Name &&
		a.ProviderCount == b.ProviderCount &&
		a.Promoted == b.Promoted &&
		a.MatchDistance == b.MatchDistance &&
		a.LocationType == b.LocationType &&
		a.City == b.City &&
		a.Region == b.Region &&
		a.Country == b.Country &&
		a.CountryCode == b.CountryCode &&
		idsEqual(a.CityLocationId, b.CityLocationId) &&
		idsEqual(a.RegionLocationId, b.RegionLocationId) &&
		idsEqual(a.CountryLocationId, b.CountryLocationId) &&
		a.Stable == b.Stable &&
		a.StrongPrivacy == b.StrongPrivacy &&
		a.NetworkPeer == b.NetworkPeer &&
		a.ExtenderIp == b.ExtenderIp &&
		idListsEqual(a.ExcludeLocationIds, b.ExcludeLocationIds)
}

func cloneId(id *Id) *Id {
	if id == nil {
		return nil
	}
	cloned := *id
	return &cloned
}

func cloneConnectLocation(location *ConnectLocation) *ConnectLocation {
	if location == nil {
		return nil
	}
	cloned := *location
	if location.ConnectLocationId != nil {
		connectLocationId := *location.ConnectLocationId
		connectLocationId.ClientId = cloneId(location.ConnectLocationId.ClientId)
		connectLocationId.LocationId = cloneId(location.ConnectLocationId.LocationId)
		connectLocationId.LocationGroupId = cloneId(location.ConnectLocationId.LocationGroupId)
		cloned.ConnectLocationId = &connectLocationId
	}
	cloned.CityLocationId = cloneId(location.CityLocationId)
	cloned.RegionLocationId = cloneId(location.RegionLocationId)
	cloned.CountryLocationId = cloneId(location.CountryLocationId)
	cloned.ExcludeLocationIds = cloneIdList(location.ExcludeLocationIds)
	return &cloned
}

func cloneProviderSpec(spec *ProviderSpec) *ProviderSpec {
	if spec == nil {
		return nil
	}
	cloned := *spec
	cloned.LocationId = cloneId(spec.LocationId)
	cloned.LocationGroupId = cloneId(spec.LocationGroupId)
	cloned.ClientId = cloneId(spec.ClientId)
	return &cloned
}

func cloneProviderSpecs(specs []*ProviderSpec) []*ProviderSpec {
	if specs == nil {
		return nil
	}
	cloned := make([]*ProviderSpec, 0, len(specs))
	for _, spec := range specs {
		cloned = append(cloned, cloneProviderSpec(spec))
	}
	return cloned
}

func sdkProviderSpecsFingerprint(specs []*ProviderSpec) string {
	connectSpecs := make([]*connect.ProviderSpec, 0, len(specs))
	for _, spec := range specs {
		if spec != nil {
			connectSpecs = append(connectSpecs, spec.toConnectProviderSpec())
		}
	}
	return providerSpecsFingerprint(connectSpecs)
}

// func (self *DeviceLocal) lock() {
// 	goid := goid()
// 	lockGoid := self.stateLockGoid.Load()
// 	if goid == lockGoid {
// 		panic(fmt.Errorf("Recursive lock"))
// 	}
// 	self.stateLock.Lock()
// 	self.stateLockGoid.Store(goid)
// }

// func (self *DeviceLocal) unlock() {
// 	self.stateLockGoid.Store(0)
// 	self.stateLock.Unlock()
// }

// func (self *DeviceLocal) assertNotLockOwner() {
// 	goid := goid()
// 	lockGoid := self.stateLockGoid.Load()
// 	if goid == lockGoid {
// 		debug.PrintStack()
// 	}
// }

func (self *DeviceLocal) providerClient() *connect.Client {
	if self.provider == nil {
		return nil
	}
	return self.provider.Client()
}

// The provider's client, without waiting on stateLock; nil without a provider.
func (self *DeviceLocal) currentProviderClient() *connect.Client {
	provider := self.currentProvider.Load()
	if provider == nil {
		return nil
	}
	return provider.Client()
}

func (self *DeviceLocal) providerClientSnapshot() *connect.Client {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.providerClient()
}

// A device-owned explicit replacement persists and installs its API token in
// one auth transaction before publishing to transports and app listeners.
func (self *DeviceLocal) SetByJwt(byJwt string) {
	release := self.authPublication.Begin()
	if release == nil {
		return
	}
	defer release()

	api := self.GetApi()
	var localState *LocalState
	if self.networkSpace.asyncLocalState != nil && !self.ownsApi {
		localState = self.networkSpace.asyncLocalState.localState
	}
	accepted, err := api.replaceDeviceByJwt(self.authPublication, byJwt, localState, newId(self.instanceId))
	if err != nil {
		self.log.Errorf("failed to persist refreshed JWT: %v", err)
		return
	}
	if !accepted {
		return
	}

	// snapshot self.provider under stateLock, synchronizing with Close()'s
	// self.provider = nil write, and store byJwt in the same critical section.
	// provider.SetByJwt runs on the snapshot outside the lock (it only sets the
	// platform transport auth, which has its own locking).
	var provider *deviceLocalProvider
	var apiGenerator *connect.ApiMultiClientGenerator
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		provider = self.provider
		apiGenerator = self.apiMultiClientGenerator
		self.byJwt = byJwt
	}()

	if provider != nil {
		provider.SetByJwt(byJwt)
	}
	if apiGenerator != nil {
		apiGenerator.SetByJwt(byJwt)
	}

	// fire listeners
	self.jwtRefreshed(byJwt)
}

// Applies only the refresh generation still owned by this live device. API
// refresh has already installed byJwt before invoking the callback; persisted
// compare-and-swap and the callback lease reject logout, replacement, and late
// callbacks captured before Close.
func (self *DeviceLocal) applyApiRefreshedByJwt(byJwt string) {
	release := self.authPublication.Begin()
	if release == nil {
		return
	}
	defer release()

	api := self.GetApi()
	if !api.deviceOwnsByJwt(self.authPublication, byJwt) {
		return
	}
	self.stateLock.Lock()
	previousByJwt := self.byJwt
	self.stateLock.Unlock()
	if self.networkSpace.asyncLocalState != nil && !self.ownsApi {
		accepted, err := self.networkSpace.asyncLocalState.localState.replaceOwnedClientJwt(
			previousByJwt,
			byJwt,
			newId(self.instanceId),
			self.authPublication,
		)
		if err != nil {
			self.log.Errorf("failed to persist refreshed JWT: %v", err)
			return
		}
		if !accepted {
			return
		}
	}
	if !api.deviceOwnsByJwt(self.authPublication, byJwt) {
		return
	}

	var provider *deviceLocalProvider
	var apiGenerator *connect.ApiMultiClientGenerator
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		provider = self.provider
		apiGenerator = self.apiMultiClientGenerator
		self.byJwt = byJwt
	}()
	if provider != nil {
		provider.SetByJwt(byJwt)
	}
	if apiGenerator != nil {
		apiGenerator.SetByJwt(byJwt)
	}
	// the client limit prompt follows the refreshed plan
	self.clientLimitPlanValue.Set(clientLimitPlanClaims(byJwt))
	self.jwtRefreshed(byJwt)
}

// The cause is the rejection's, read with the rejected credential.
func (self *DeviceLocal) handleApiAuthLogout(cause string) {
	var provider *deviceLocalProvider
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.byJwt = ""
		self.authLogoutCause = cause
		provider = self.provider
	}()
	if provider != nil {
		provider.SetByJwt("")
	}
	self.authLogout()
}

type contractStatusUpdate struct {
	updateTime     time.Time
	contractStatus *connect.ContractStatus
}

// Rate-limits the line updateContractStatus logs for one kind of contract
// error. Under sustained contract refusals every status update reports the
// error, several a second from a VPN window, and the line flooded the log.
//
// An error of a kind the device's contract status does not have logs at once:
// the first one, and the first after the status clears or moves to another
// kind. While the status keeps the kind, its errors log at most once per
// interval. A line carries the count of the errors of its kind suppressed since
// the line before, a count that a clear does not reset.
//
// Guarded by the device's stateLock.
type contractErrorLogThrottle struct {
	logTime         time.Time
	suppressedCount int64
}

// Reports whether an error logs a line at now and, when it does, how many
// errors of the kind were suppressed since the previous line. A repeat is an
// error of a kind the device's contract status already has. A non-positive
// interval logs every error.
func (self *contractErrorLogThrottle) allow(now time.Time, interval time.Duration, repeat bool) (bool, int64) {
	if repeat && 0 < interval && now.Sub(self.logTime) < interval {
		self.suppressedCount += 1
		return false, 0
	}
	suppressedCount := self.suppressedCount
	self.logTime = now
	self.suppressedCount = 0
	return true, suppressedCount
}

func (self *DeviceLocal) updateContractStatus(contractStatus *connect.ContractStatus) {
	event := false
	// at most one error line per update, logged after the lock is released
	logLine := ""
	var logSuppressedCount int64
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		// track last n status updates and use all updates newer than M seconds.
		// i walks up to the first update to KEEP: start past the count overflow
		// (leaving room for the one appended below), then skip anything that
		// aged out of the duration window. keep [i:] — slicing [:i] instead
		// would retain exactly the updates that were meant to expire, which
		// latches a stale error state forever and grows the slice
		// without bound
		now := time.Now()
		windowStartTime := now.Add(-self.settings.NetContractStatusDuration)
		i := max(
			0,
			len(self.orderedContractStatusUpdates)-(self.settings.NetContractStatusCount-1),
		)
		for i < len(self.orderedContractStatusUpdates) && self.orderedContractStatusUpdates[i].updateTime.Before(windowStartTime) {
			i += 1
		}
		self.orderedContractStatusUpdates = self.orderedContractStatusUpdates[i:]
		update := &contractStatusUpdate{
			updateTime:     now,
			contractStatus: contractStatus,
		}
		self.orderedContractStatusUpdates = append(self.orderedContractStatusUpdates, update)

		// summarize the update window
		netContractStatus := &ContractStatus{}
		for _, contractStatusUpdate := range self.orderedContractStatusUpdates {
			contractStatus := contractStatusUpdate.contractStatus
			if contractStatus.Error != nil {
				switch *contractStatus.Error {
				case protocol.ContractError_InsufficientBalance:
					netContractStatus.InsufficientBalance = true
				case protocol.ContractError_NoPermission:
					netContractStatus.NoPermission = true
				}
			} else {
				// reset the error state
				netContractStatus.InsufficientBalance = false
				netContractStatus.NoPermission = false
			}
		}
		// a result that says nothing about the account (setup, reliability, trust,
		// a malformed contract) leaves its error as it stood. A refusal aged out of
		// the window is still the last word on the balance when such a result
		// pushes it out: clearing it there withdrew the app's out of balance alert,
		// and reads to a desktop tunnel's failsafe as the balance having come back
		previousNetContractStatus := self.netContractStatus.Load()
		if contractStatus.Error != nil &&
			*contractStatus.Error != protocol.ContractError_InsufficientBalance &&
			*contractStatus.Error != protocol.ContractError_NoPermission &&
			previousNetContractStatus != nil {
			netContractStatus.InsufficientBalance = previousNetContractStatus.InsufficientBalance
			netContractStatus.NoPermission = previousNetContractStatus.NoPermission
		}

		// only the new update's error is logged. The summary above visits
		// every update still in the window, and logging there repeated each
		// error up to NetContractStatusCount times. The status before this
		// update tells a repeat from a new error
		if contractStatus.Error != nil {
			priorContractStatus := ContractStatus{}
			if previousNetContractStatus != nil {
				priorContractStatus = *previousNetContractStatus
			}
			allowLog := func(throttle *contractErrorLogThrottle, repeat bool, line string) {
				if allowed, suppressedCount := throttle.allow(now, self.settings.contractErrorLogInterval, repeat); allowed {
					logLine = line
					logSuppressedCount = suppressedCount
				}
			}
			switch *contractStatus.Error {
			case protocol.ContractError_InsufficientBalance:
				allowLog(&self.insufficientBalanceLogThrottle, priorContractStatus.InsufficientBalance, "[contract]error insufficent balance")
			case protocol.ContractError_NoPermission:
				allowLog(&self.noPermissionLogThrottle, priorContractStatus.NoPermission, "[contract]error no permission")
			}
		}

		if previousNetContractStatus == nil || *previousNetContractStatus != *netContractStatus {
			self.netContractStatus.Store(netContractStatus)
			event = true
		}
	}()
	if logLine != "" {
		// the message text is unchanged for log searches; a count is a suffix
		if 0 < logSuppressedCount {
			self.log.Infof("%s (%d suppressed)\n", logLine, logSuppressedCount)
		} else {
			self.log.Infof("%s\n", logLine)
		}
	}
	if event {
		self.contractStatusChanged(self.GetContractStatus())
	}
}

// Never waits on stateLock, as SetOffline.
func (self *DeviceLocal) SetTunnelStarted(tunnelStarted bool) {
	if self.hostedIncompatibleGuarded("SetTunnelStarted") {
		return
	}
	if self.tunnelStarted.Swap(tunnelStarted) != tunnelStarted {
		self.tunnelChanged(self.GetTunnelStarted())
	}
}

// Never waits on stateLock: a host reads it from its ui thread, and stateLock
// is held across a destination change.
func (self *DeviceLocal) GetTunnelStarted() bool {
	return self.tunnelStarted.Load()
}

// Never waits on stateLock, as GetTunnelStarted. A new status replaces the old
// one; none is changed after it is published.
func (self *DeviceLocal) GetContractStatus() *ContractStatus {
	return self.netContractStatus.Load()
}

func (self *DeviceLocal) GetClientId() *Id {
	return newId(self.clientId)
}

func (self *DeviceLocal) GetInstanceId() *Id {
	return newId(self.instanceId)
}

func (self *DeviceLocal) GetApi() *Api {
	return self.api
}

// Returns this provider device's published client credential, not the shared
// API slot that a concurrent admin login may temporarily own. Startup callers
// must use this value rather than republishing their stale constructor input.
func (self *DeviceLocal) GetClientJwt() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.byJwt
}

func (self *DeviceLocal) GetNetworkSpace() *NetworkSpace {
	return self.networkSpace
}

func (self *DeviceLocal) GetStats() *DeviceStats {
	return self.stats
}

func (self *DeviceLocal) GetLicenses(app string) *LicenseInfoList {
	return GetLicenses(app)
}

func (self *DeviceLocal) GetShouldShowRatingDialog() bool {
	if !self.stats.GetUserSuccess() {
		return false
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.canShowRatingDialog
}

func (self *DeviceLocal) GetCanShowRatingDialog() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.canShowRatingDialog
}

func (self *DeviceLocal) SetCanShowRatingDialog(canShowRatingDialog bool) {
	_ = self.setLocalCatalogPreference("can-show-rating-dialog", canShowRatingDialog)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyCanShowRatingDialogWithLock(canShowRatingDialog bool) (func(), error) {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.canShowRatingDialog != canShowRatingDialog {
			self.canShowRatingDialog = canShowRatingDialog
			changed = true
		}
	}()
	return func() {
		if changed {
			self.canShowRatingDialogChanged(canShowRatingDialog)
		}
	}, nil
}

/**
 * Prompt Intro tunnel
 */
func (self *DeviceLocal) GetCanPromptIntroFunnel() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.canPromptIntroFunnel
}

func (self *DeviceLocal) SetCanPromptIntroFunnel(canPrompt bool) {
	_ = self.setLocalCatalogPreference("can-prompt-intro-funnel", canPrompt)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyCanPromptIntroFunnelWithLock(canPrompt bool) (func(), error) {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.canPromptIntroFunnel != canPrompt {
			self.canPromptIntroFunnel = canPrompt
			changed = true
		}
	}()
	return func() {
		if changed {
			self.canPromptIntroFunnelChanged(canPrompt)
		}
	}, nil
}

/**
 * Get provide network mode.
 * for example, auto, always, never
 */
func (self *DeviceLocal) GetProvideControlMode() ProvideControlMode {
	return self.readHostSettings().provideControlMode
}

// The settings a host reads from its ui thread, at each change of the
// connection or the network. stateLock is held across a destination change, so
// their getters never wait on it. While a change runs they answer the last
// finished write: a mode shows once what it turns on or off is, so that a host
// that then reads GetProvideEnabled reads that mode's.
type deviceLocalHostSettings struct {
	routeLocal         bool
	provideMode        ProvideMode
	provideControlMode ProvideControlMode
	provideNetworkMode ProvideNetworkMode
}

func (self *DeviceLocal) readHostSettings() deviceLocalHostSettings {
	if hostSettings := self.hostSettings.Load(); hostSettings != nil {
		return *hostSettings
	}
	return deviceLocalHostSettings{}
}

// must be called with `stateLock`, in the same hold as the write and after what
// follows from it
func (self *DeviceLocal) updateHostSettingsWithLock() {
	self.hostSettings.Store(&deviceLocalHostSettings{
		routeLocal:         self.routeLocal,
		provideMode:        self.provideMode,
		provideControlMode: self.provideControlMode,
		provideNetworkMode: self.provideNetworkMode,
	})
}

/**
 * Set provide network mode.
 * auto, always, never
 */
func (self *DeviceLocal) SetProvideControlMode(provideControlMode ProvideControlMode) {
	_ = self.setLocalCatalogPreference("provide-control-mode", provideControlMode)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyProvideControlModeWithLock(provideControlMode ProvideControlMode) (func(), error) {
	if self.hostedIncompatibleGuarded("SetProvideControlMode") {
		return nil, nil
	}
	provideChanged := false
	provideControlModeChanged := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.provideControlMode != provideControlMode {
			self.provideControlMode = provideControlMode
			provideControlModeChanged = true
		}

		// enforce the control mode's provide mapping even when the control mode
		// value is unchanged: the provide mode may have been set independently
		// (e.g. a stale persisted mode applied at init), and the control mode
		// owns the provide mode. `setProvideModeWithLock` no-ops when already
		// consistent, so redundant calls are cheap.
		switch self.provideControlMode {
		case ProvideControlModeAuto:
			if self.remoteUserNatClient != nil {
				// if user is connected, provide publicly
				provideChanged = self.setProvideModeWithLock(ProvideModePublic)
			} else {
				// if not connected, keep providing to same-network peers so this
				// device stays reachable/discoverable as a peer even when idle
				provideChanged = self.setProvideModeWithLock(ProvideModeNetwork)
			}
		case ProvideControlModeAlways:
			provideChanged = self.setProvideModeWithLock(ProvideModePublic)
		case ProvideControlModeNetwork:
			// the private provider: always on, but only for same-network peers
			provideChanged = self.setProvideModeWithLock(ProvideModeNetwork)
		case ProvideControlModeManual:
			// manual: the explicitly set provide mode is the truth — the
			// control mode enforces nothing
		default:
			// never (and any unknown mode, conservatively): no providing
			provideChanged = self.setProvideModeWithLock(ProvideModeNone)
		}
		if provideControlModeChanged {
			self.updateHostSettingsWithLock()
		}
	}()

	return func() {
		if provideControlModeChanged {
			self.provideControlModeChanged(provideControlMode)
		}
		if provideChanged {
			self.provideModeChanged(self.GetProvideMode())
			self.provideChanged(self.GetProvideEnabled())
		}
	}, nil
}

/**
 * Get provide network mode.
 * for example, wifi, cellular
 */
func (self *DeviceLocal) GetProvideNetworkMode() ProvideNetworkMode {
	return self.readHostSettings().provideNetworkMode
}

func (self *DeviceLocal) SetProvideNetworkMode(mode ProvideNetworkMode) {
	_ = self.setLocalCatalogPreference("provide-network-mode", mode)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyProvideNetworkModeWithLock(mode ProvideNetworkMode) (func(), error) {
	if self.hostedIncompatibleGuarded("SetProvideNetworkMode") {
		return nil, nil
	}
	set := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.provideNetworkMode != mode {
			self.provideNetworkMode = mode
			self.updateHostSettingsWithLock()
			set = true
		}
	}()
	return func() {
		if set {
			self.log.Infof("Set provide network mode: %s", mode)
			self.provideNetworkModeChanged(mode)
		}
	}, nil
}

func (self *DeviceLocal) GetCanRefer() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.canRefer
}

func (self *DeviceLocal) SetCanRefer(canRefer bool) {
	_ = self.setLocalCatalogPreference("can-refer", canRefer)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyCanReferWithLock(canRefer bool) (func(), error) {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.canRefer != canRefer {
			self.canRefer = canRefer
			changed = true
		}
	}()
	return func() {
		if changed {
			self.canReferChanged(canRefer)
		}
	}, nil
}

func (self *DeviceLocal) GetAllowForeground() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.allowForeground
}

func (self *DeviceLocal) SetAllowForeground(allowForeground bool) {
	_ = self.setLocalCatalogPreference("allow-foreground", allowForeground)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyAllowForegroundWithLock(allowForeground bool) (func(), error) {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.allowForeground != allowForeground {
			self.allowForeground = allowForeground
			changed = true
		}
	}()
	return func() {
		if changed {
			self.allowForegroundChanged(allowForeground)
		}
	}, nil
}

// hostedIncompatibleGuarded reports whether a setter that must not run on a
// hosted device should be skipped. It logs the skip for visibility. A skipped
// setter reached through the rpc answers success with no report, see
// DeviceLocalRpc.hostedIncompatibleRpcGuarded.
func (self *DeviceLocal) hostedIncompatibleGuarded(name string) bool {
	if self.settings.HostedIncompatible {
		self.log.Infof("[device]hosted incompatible: %s ignored\n", name)
		return true
	}
	return false
}

func (self *DeviceLocal) SetRouteLocal(routeLocal bool) {
	_ = self.setLocalCatalogPreference("route-local", routeLocal)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyRouteLocalWithLock(routeLocal bool) (func(), error) {
	if self.hostedIncompatibleGuarded("SetRouteLocal") {
		return nil, nil
	}
	set := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.routeLocal != routeLocal {
			self.routeLocal = routeLocal
			set = true

			if self.remoteUserNatClient != nil {
				self.remoteUserNatClient.SetLocalSecurityBypass(routeLocal)
			}
			self.updateSendRouteWithLock()
			self.updateHostSettingsWithLock()
		}
	}()
	return func() {
		if set {
			self.routeLocalChanged(routeLocal)
		}
	}, nil
}

func (self *DeviceLocal) GetRouteLocal() bool {
	return self.readHostSettings().routeLocal
}

func (self *DeviceLocal) SetBlockerEnabled(blockerEnabled bool) {
	_ = self.setLocalCatalogPreference("blocker-enabled", blockerEnabled)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyBlockerEnabledWithLock(blockerEnabled bool) (func(), error) {
	set := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.blocker.Enabled() != blockerEnabled {
			// the blocker is shared with the live mux and multi client, so
			// this takes effect immediately, and it survives their rebuilds
			self.blocker.SetEnabled(blockerEnabled)
			set = true
		}
	}()
	return func() {
		if set {
			self.blockerEnabledChanged(blockerEnabled)
		}
	}, nil
}

func (self *DeviceLocal) GetBlockerEnabled() bool {
	return self.blocker.Enabled()
}

// The monitor of the current destination's window. Its callers hold no lock
// of this device (the provider locations, the connect view's grid, the
// device's rpc under its own lock), and a destination change replaces
// remoteUserNatClient under stateLock, closing the old client first, so the
// client is read under stateLock: a caller sees the client before a change or
// after it, never a torn interface value or the nil in between. The monitor
// getters it calls under the lock are plain reads.
func (self *DeviceLocal) windowMonitor() windowMonitor {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	switch v := self.remoteUserNatClient.(type) {
	case *connect.RemoteUserNatClient:
		return self.cachedWindowMonitorWithLock(self.remoteUserNatClient, func() windowMonitor {
			return newFixedWindowMonitor(v.DestinationIds())
		})
	case *connect.RemoteUserNatMultiClient:
		// the multi client's monitor is already a stable instance
		return v.Monitor()
	default:
		// an empty window monitor to be consistent with the device remote behavior
		return self.cachedWindowMonitorWithLock(self.remoteUserNatClient, func() windowMonitor {
			return &emptyWindowMonitor{}
		})
	}
}

// A stable windowMonitor instance per remoteUserNatClient value, so callers
// that detect monitor changes by identity (DeviceLocalRpc.updateWindowMonitor)
// do not see a spurious change on every call for the fixed/empty monitor types.
// Called with stateLock, which also keeps two callers from caching monitors of
// different clients in turn.
func (self *DeviceLocal) cachedWindowMonitorWithLock(client connect.UserNatClient, create func() windowMonitor) windowMonitor {
	self.windowMonitorCacheLock.Lock()
	defer self.windowMonitorCacheLock.Unlock()
	if self.windowMonitorCacheClient != client || self.windowMonitorCache == nil {
		self.windowMonitorCache = create()
		self.windowMonitorCacheClient = client
	}
	return self.windowMonitorCache
}

type deviceLocalEgressSecurityPolicy struct {
	deviceLocal *DeviceLocal
}

func newDeviceLocalEgressSecurityPolicy(deviceLocal *DeviceLocal) *deviceLocalEgressSecurityPolicy {
	return &deviceLocalEgressSecurityPolicy{
		deviceLocal: deviceLocal,
	}
}

func (self *deviceLocalEgressSecurityPolicy) Stats(reset bool) connect.SecurityPolicyStats {
	return self.deviceLocal.egressSecurityPolicyStats(reset)
}

func (self *deviceLocalEgressSecurityPolicy) Reasons(reset bool) connect.SecurityPolicyReasonStats {
	return self.deviceLocal.egressSecurityPolicyReasons(reset)
}

// func (self *deviceLocalEgressSecurityPolicy) ResetStats() {
// 	self.deviceLocal.resetEgressSecurityPolicyStats()
// }

type deviceLocalIngressSecurityPolicy struct {
	deviceLocal *DeviceLocal
}

func newDeviceLocalIngressSecurityPolicy(deviceLocal *DeviceLocal) *deviceLocalIngressSecurityPolicy {
	return &deviceLocalIngressSecurityPolicy{
		deviceLocal: deviceLocal,
	}
}

func (self *deviceLocalIngressSecurityPolicy) Stats(reset bool) connect.SecurityPolicyStats {
	return self.deviceLocal.ingressSecurityPolicyStats(reset)
}

func (self *deviceLocalIngressSecurityPolicy) Reasons(reset bool) connect.SecurityPolicyReasonStats {
	return self.deviceLocal.ingressSecurityPolicyReasons(reset)
}

func (self *DeviceLocal) egressSecurityPolicyReasons(reset bool) connect.SecurityPolicyReasonStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if reasons, ok := self.remoteUserNatClient.(connectSecurityPolicyReasons); ok {
		return reasons.SecurityPolicyReasons(reset)
	}
	return connect.SecurityPolicyReasonStats{}
}

func (self *DeviceLocal) ingressSecurityPolicyReasons(reset bool) connect.SecurityPolicyReasonStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.remoteUserNatProvider != nil {
		return self.remoteUserNatProvider.SecurityPolicyReasons(reset)
	}
	return connect.SecurityPolicyReasonStats{}
}

// func (self *deviceLocalIngressSecurityPolicy) ResetStats() {
// 	self.deviceLocal.resetIngressSecurityPolicyStats()
// }

func (self *DeviceLocal) egressSecurityPolicy() securityPolicy {
	return &deviceLocalEgressSecurityPolicy{
		deviceLocal: self,
	}
}

func (self *DeviceLocal) ingressSecurityPolicy() securityPolicy {
	return &deviceLocalIngressSecurityPolicy{
		deviceLocal: self,
	}
}

func (self *DeviceLocal) egressSecurityPolicyStats(reset bool) connect.SecurityPolicyStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.remoteUserNatClient != nil {
		return self.remoteUserNatClient.SecurityPolicyStats(reset)
	} else {
		return connect.SecurityPolicyStats{}
	}
}

// func (self *DeviceLocal) resetEgressSecurityPolicyStats() {
// 	self.stateLock.Lock()
// 	defer self.stateLock.Unlock()

// 	if self.remoteUserNatClient != nil {
// 		self.remoteUserNatClient.ResetSecurityPolicyStats()
// 	}
// }

func (self *DeviceLocal) ingressSecurityPolicyStats(reset bool) connect.SecurityPolicyStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.remoteUserNatProvider != nil {
		return self.remoteUserNatProvider.SecurityPolicyStats(reset)
	} else {
		return connect.SecurityPolicyStats{}
	}
}

// func (self *DeviceLocal) resetIngressSecurityPolicyStats() {
// 	self.stateLock.Lock()
// 	defer self.stateLock.Unlock()

// 	if self.remoteUserNatProvider != nil {
// 		self.remoteUserNatProvider.ResetSecurityPolicyStats()
// 	}
// }

func (self *DeviceLocal) AddProvideChangeListener(listener ProvideChangeListener) Sub {
	callbackId := self.provideChangeListeners.Add(listener)
	return newSub(func() {
		self.provideChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddCanShowRatingDialogChangeListener(listener CanShowRatingDialogChangeListener) Sub {
	callbackId := self.canShowRatingDialogChangeListeners.Add(listener)
	return newSub(func() {
		self.canShowRatingDialogChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddCanPromptIntroFunnelChangeListener(listener CanPromptIntroFunnelChangeListener) Sub {
	callbackId := self.canPromptIntroFunnelChangeListeners.Add(listener)
	return newSub(func() {
		self.canPromptIntroFunnelChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddAllowForegroundChangeListener(listener AllowForegroundChangeListener) Sub {
	callbackId := self.allowForegroundChangeListeners.Add(listener)
	return newSub(func() {
		self.allowForegroundChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddCanReferChangeListener(listener CanReferChangeListener) Sub {
	callbackId := self.canReferChangeListeners.Add(listener)
	return newSub(func() {
		self.canReferChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProvideModeChangeListener(listener ProvideModeChangeListener) Sub {
	callbackId := self.provideModeChangeListeners.Add(listener)
	return newSub(func() {
		self.provideModeChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProvideControlModeChangeListener(listener ProvideControlModeChangeListener) Sub {
	callbackId := self.provideControlModeChangeListeners.Add(listener)
	return newSub(func() {
		self.provideControlModeChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddPerformanceProfileChangeListener(listener PerformanceProfileChangeListener) Sub {
	callbackId := self.performanceProfileChangeListeners.Add(listener)
	return newSub(func() {
		self.performanceProfileChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProviderIdentityChangeListener(listener ProviderIdentityChangeListener) Sub {
	callbackId := self.providerIdentityChangeListeners.Add(listener)
	return newSub(func() {
		self.providerIdentityChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddConnectedProviderLocationChangeListener(listener ConnectedProviderLocationChangeListener) Sub {
	callbackId := self.connectedProviderLocationChangeListeners.Add(listener)
	return newSub(func() {
		self.connectedProviderLocationChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddJwtRefreshListener(listener JwtRefreshListener) Sub {
	callbackId := self.jwtRefreshListeners.Add(listener)
	return newSub(func() {
		self.jwtRefreshListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddAuthLogoutListener(listener AuthLogoutListener) Sub {
	callbackId := self.authLogoutListeners.Add(listener)
	return newSub(func() {
		self.authLogoutListeners.Remove(callbackId)
	})
}

// Why the server ended this device's sign-in when its AuthLogout fired:
// an AuthLogoutCause or "" (Device.GetAuthLogoutCause).
func (self *DeviceLocal) GetAuthLogoutCause() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.authLogoutCause
}

func (self *DeviceLocal) authLogout() {
	// a sign-out is an account change to the gated release
	self.networkSpace.extenderReleaseCredentialChanged()
	for _, listener := range self.authLogoutListeners.Get() {
		connect.HandleError(func() {
			listener.AuthLogout()
		})
	}
}

func (self *DeviceLocal) jwtRefreshed(jwt string) {
	// a token of another identity is an account change to the gated release
	self.networkSpace.extenderReleaseCredentialChanged()
	for _, listener := range self.jwtRefreshListeners.Get() {
		connect.HandleError(func() {
			listener.JwtRefreshed(jwt)
		})
	}
}

func (self *DeviceLocal) AddProvidePausedChangeListener(listener ProvidePausedChangeListener) Sub {
	callbackId := self.providePausedChangeListeners.Add(listener)
	return newSub(func() {
		self.providePausedChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProvideNetworkModeChangeListener(listener ProvideNetworkModeChangeListener) Sub {
	callbackId := self.provideNetworkModeChangeListeners.Add(listener)
	return newSub(func() {
		self.provideNetworkModeChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddOfflineChangeListener(listener OfflineChangeListener) Sub {
	callbackId := self.offlineChangeListeners.Add(listener)
	return newSub(func() {
		self.offlineChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddVpnInterfaceWhileOfflineChangeListener(listener VpnInterfaceWhileOfflineChangeListener) Sub {
	callbackId := self.vpnInterfaceWhileOfflineChangeListeners.Add(listener)
	return newSub(func() {
		self.vpnInterfaceWhileOfflineChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddConnectChangeListener(listener ConnectChangeListener) Sub {
	callbackId := self.connectChangeListeners.Add(listener)
	return newSub(func() {
		self.connectChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddRouteLocalChangeListener(listener RouteLocalChangeListener) Sub {
	callbackId := self.routeLocalChangeListeners.Add(listener)
	return newSub(func() {
		self.routeLocalChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddBlockerEnabledChangeListener(listener BlockerEnabledChangeListener) Sub {
	callbackId := self.blockerEnabledChangeListeners.Add(listener)
	return newSub(func() {
		self.blockerEnabledChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddConnectLocationChangeListener(listener ConnectLocationChangeListener) Sub {
	callbackId := self.connectLocationChangeListeners.Add(listener)
	return newSub(func() {
		self.connectLocationChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddDefaultLocationChangeListener(listener DefaultLocationChangeListener) Sub {
	callbackId := self.defaultLocationChangeListeners.Add(listener)
	return newSub(func() {
		self.defaultLocationChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProvideSecretKeysListener(listener ProvideSecretKeysListener) Sub {
	callbackId := self.provideSecretKeysListeners.Add(listener)
	return newSub(func() {
		self.provideSecretKeysListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddContractStatusChangeListener(listener ContractStatusChangeListener) Sub {
	callbackId := self.contractStatusChangeListeners.Add(listener)
	return newSub(func() {
		self.contractStatusChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddTunnelChangeListener(listener TunnelChangeListener) Sub {
	callbackId := self.tunnelChangeListeners.Add(listener)
	return newSub(func() {
		self.tunnelChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddWindowStatusChangeListener(listener WindowStatusChangeListener) Sub {
	callbackId := self.windowStatusChangeListeners.Add(listener)
	return newSub(func() {
		self.windowStatusChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) canShowRatingDialogChanged(canShowRatingDialog bool) {
	for _, listener := range self.canShowRatingDialogChangeListeners.Get() {
		connect.HandleError(func() {
			listener.CanShowRatingDialogChanged(canShowRatingDialog)
		})
	}
}

func (self *DeviceLocal) canPromptIntroFunnelChanged(canPromptIntroFunnel bool) {
	for _, listener := range self.canPromptIntroFunnelChangeListeners.Get() {
		connect.HandleError(func() {
			listener.CanPromptIntroFunnelChanged(canPromptIntroFunnel)
		})
	}
}

func (self *DeviceLocal) allowForegroundChanged(allowForeground bool) {
	for _, listener := range self.allowForegroundChangeListeners.Get() {
		connect.HandleError(func() {
			listener.AllowForegroundChanged(allowForeground)
		})
	}
}

func (self *DeviceLocal) canReferChanged(canRefer bool) {
	for _, listener := range self.canReferChangeListeners.Get() {
		connect.HandleError(func() {
			listener.CanReferChanged(canRefer)
		})
	}
}

func (self *DeviceLocal) provideModeChanged(provideMode ProvideMode) {
	// self.assertNotLockOwner()
	// the provider's transports and its attestor follow the mode: a public
	// provider dials the platform on its own egress, through no extender
	// (EXTENDER.md J4), and only a providing one attests its probes
	// (connect/DESIGNNOTES4.md §1)
	self.updateProviderProvideMode()
	for _, listener := range self.provideModeChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ProvideModeChanged(provideMode)
		})
	}
}

// Hands the provide mode as it is now to the provider, which rebuilds its
// transports when the public flag flips (J4) and attests only while the mode
// is not none (connect/DESIGNNOTES4.md §1). The mode is read here rather than
// taken from the change that prompted the hand-over, since two changes may
// deliver out of order. Never called with the device lock held.
func (self *DeviceLocal) updateProviderProvideMode() {
	self.providerProvideModeLock.Lock()
	defer self.providerProvideModeLock.Unlock()

	var provider *deviceLocalProvider
	var closed bool
	var provideMode ProvideMode
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		provider = self.provider
		closed = self.closed
		provideMode = self.provideMode
	}()
	if closed || provider == nil {
		return
	}
	provider.setProvideMode(provideMode)
}

func (self *DeviceLocal) provideChanged(provideEnabled bool) {
	// self.assertNotLockOwner()
	// the extender role is the provider's spare capacity, so it follows
	// provide exactly (G2)
	self.updateExtenderProvide()
	for _, listener := range self.provideChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ProvideChanged(provideEnabled)
		})
	}
}

func (self *DeviceLocal) providePausedChanged(providePaused bool) {
	// self.assertNotLockOwner()
	for _, listener := range self.providePausedChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ProvidePausedChanged(providePaused)
		})
	}
}

func (self *DeviceLocal) provideControlModeChanged(provideControlMode ProvideControlMode) {
	for _, listener := range self.provideControlModeChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ProvideControlModeChanged(provideControlMode)
		})
	}
}

func (self *DeviceLocal) performanceProfileChanged(performanceProfile *PerformanceProfile) {
	for _, listener := range self.performanceProfileChangeListeners.Get() {
		connect.HandleError(func() {
			// Each callback receives an owned snapshot. One app listener must
			// not be able to mutate the device state or another listener's
			// observation through a shared gomobile pointer.
			listener.PerformanceProfileChanged(clonePerformanceProfile(performanceProfile))
		})
	}
}

// Tells the listeners when the identities read otherwise than they know them.
// Connect reports that the set may have changed at the end of every session and
// of every window client, the candidates that never proved an identity among
// them. Called with no lock held.
func (self *DeviceLocal) providerIdentitiesChanged() {
	listeners := self.providerIdentityChangeListeners.Get()
	if len(listeners) == 0 {
		self.toldProviderIdentities.forget()
		return
	}
	if !self.toldProviderIdentities.tell(sortedProviderIdentities(self.providerIdentities())) {
		return
	}
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.ProviderIdentitiesChanged()
		})
	}
}

// Tells the listeners when the locations read otherwise than they know them.
// The window reports every candidate it evaluates, fails or passes over, and
// none of those is a connected provider. Called with no lock held.
func (self *DeviceLocal) connectedProviderLocationsChanged() {
	listeners := self.connectedProviderLocationChangeListeners.Get()
	if len(listeners) == 0 {
		self.toldConnectedProviderLocations.forget()
		return
	}
	if !self.toldConnectedProviderLocations.tell(self.connectedProviderLocations().getAll()) {
		return
	}
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.ConnectedProviderLocationsChanged()
		})
	}
}

func (self *DeviceLocal) provideNetworkModeChanged(provideNetworkMode ProvideNetworkMode) {

	for _, listener := range self.provideNetworkModeChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ProvideNetworkModeChanged(provideNetworkMode)
		})
	}
}

func (self *DeviceLocal) offlineChanged(offline bool, vpnInterfaceWhileOffline bool) {
	// self.assertNotLockOwner()
	for _, listener := range self.offlineChangeListeners.Get() {
		connect.HandleError(func() {
			listener.OfflineChanged(offline, vpnInterfaceWhileOffline)
		})
	}
}

func (self *DeviceLocal) vpnInterfaceWhileOfflineChanged(vpnInterfaceWhileOffline bool) {
	for _, listener := range self.vpnInterfaceWhileOfflineChangeListeners.Get() {
		connect.HandleError(func() {
			listener.VpnInterfaceWhileOfflineChanged(vpnInterfaceWhileOffline)
		})
	}
}

func (self *DeviceLocal) connectChanged(connectEnabled bool) {
	// self.assertNotLockOwner()
	for _, listener := range self.connectChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ConnectChanged(connectEnabled)
		})
	}
}

func (self *DeviceLocal) routeLocalChanged(routeLocal bool) {
	// self.assertNotLockOwner()
	for _, listener := range self.routeLocalChangeListeners.Get() {
		connect.HandleError(func() {
			listener.RouteLocalChanged(routeLocal)
		})
	}
}

func (self *DeviceLocal) blockerEnabledChanged(blockerEnabled bool) {
	// self.assertNotLockOwner()
	for _, listener := range self.blockerEnabledChangeListeners.Get() {
		connect.HandleError(func() {
			listener.BlockerEnabledChanged(blockerEnabled)
		})
	}
}

func (self *DeviceLocal) connectLocationChanged(location *ConnectLocation) {
	// self.assertNotLockOwner()
	for _, listener := range self.connectLocationChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ConnectLocationChanged(cloneConnectLocation(location))
		})
	}
}

func (self *DeviceLocal) defaultLocationChanged(location *ConnectLocation) {
	for _, listener := range self.defaultLocationChangeListeners.Get() {
		connect.HandleError(func() {
			listener.DefaultLocationChanged(cloneConnectLocation(location))
		})
	}
}

func (self *DeviceLocal) provideSecretKeysChanged(provideSecretKeyList *ProvideSecretKeyList) {
	// self.assertNotLockOwner()
	for _, listener := range self.provideSecretKeysListeners.Get() {
		connect.HandleError(func() {
			listener.ProvideSecretKeysChanged(provideSecretKeyList)
		})
	}
}

func (self *DeviceLocal) contractStatusChanged(contractStatus *ContractStatus) {
	// self.assertNotLockOwner()
	for _, contractStatusChangeListener := range self.contractStatusChangeListeners.Get() {
		connect.HandleError(func() {
			contractStatusChangeListener.ContractStatusChanged(contractStatus)
		})
	}
}

func (self *DeviceLocal) tunnelChanged(tunnelStarted bool) {
	// self.assertNotLockOwner()
	for _, tunnelChangeListener := range self.tunnelChangeListeners.Get() {
		connect.HandleError(func() {
			tunnelChangeListener.TunnelChanged(tunnelStarted)
		})
	}
}

func (self *DeviceLocal) windowStatusChanged(windowStatus *WindowStatus) {
	// self.assertNotLockOwner()
	if self.optimize != nil {
		self.optimize.noteWindow(windowStatus)
	}
	for _, listener := range self.windowStatusChangeListeners.Get() {
		connect.HandleError(func() {
			listener.WindowStatusChanged(windowStatus)
		})
	}
}

// `ReceivePacketFunction`
func (self *DeviceLocal) receive(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
	// self.assertNotLockOwner()
	// deviceLog("GOT A PACKET %d", len(packet))
	// These are final device-TUN adapters. They intentionally run inline so
	// Connect acknowledges a borrowed packet only after native injection has
	// accepted it, the narrow exception documented in connect/CODESTYLE.md.
	packetStorage := [1][]byte{packet}
	self.receivePacketBatch(packetStorage[:])
	for _, receivePacketsCallback := range self.receivePacketsCallbacks.Get() {
		receivePacketsCallback(source, provideMode, ipPath, packetStorage[:])
	}
	for _, receiveCallback := range self.receiveCallbacks.Get() {
		receiveCallback(source, provideMode, ipPath, packet)
	}
}

// A common remote burst crosses the app boundary once. Singular observers
// still receive every packet because callback subscriptions are independent.
func (self *DeviceLocal) receivePackets(
	source connect.TransferPath,
	provideMode protocol.ProvideMode,
	ipPath *connect.IpPath,
	packets [][]byte,
) {
	// Batched form of the synchronous final-injection boundary above.
	self.receivePacketBatch(packets)
	for _, receivePacketsCallback := range self.receivePacketsCallbacks.Get() {
		receivePacketsCallback(source, provideMode, ipPath, packets)
	}
	for _, receiveCallback := range self.receiveCallbacks.Get() {
		for _, packet := range packets {
			receiveCallback(source, provideMode, ipPath, packet)
		}
	}
}

const (
	devicePacketBatchMaxPacketCount = 64
	devicePacketBatchMaxByteCount   = 96 * 1024
)

// withEncodedPacketBatches validates the complete burst before emitting any
// borrowed buffers, then splits it by both packet count and encoded byte count.
// This keeps native-bridge copies bounded without dropping a valid MTU-sized
// packet merely because it arrived at the edge of a burst.
func withEncodedPacketBatches(packets [][]byte, callback func([]byte)) bool {
	for _, packet := range packets {
		if len(packet) == 0 || 65535 < len(packet) {
			return false
		}
	}
	if len(packets) == 0 {
		return false
	}

	for packetStart := 0; packetStart < len(packets); {
		packetEnd := packetStart
		packetBatchByteCount := 0
		for packetEnd < len(packets) && packetEnd-packetStart < devicePacketBatchMaxPacketCount {
			encodedByteCount := 2 + len(packets[packetEnd])
			if 0 < packetBatchByteCount && devicePacketBatchMaxByteCount < packetBatchByteCount+encodedByteCount {
				break
			}
			packetBatchByteCount += encodedByteCount
			packetEnd += 1
		}

		func() {
			packetBatchBytes := connect.MessagePoolGet(packetBatchByteCount)
			defer connect.MessagePoolReturn(packetBatchBytes)
			offset := 0
			for _, packet := range packets[packetStart:packetEnd] {
				binary.BigEndian.PutUint16(
					packetBatchBytes[offset:offset+2],
					uint16(len(packet)),
				)
				offset += 2
				copy(packetBatchBytes[offset:offset+len(packet)], packet)
				offset += len(packet)
			}
			callback(packetBatchBytes)
		}()
		packetStart = packetEnd
	}
	return true
}

// Native adapters receive one borrowed buffer rather than crossing the ABI
// once per packet. Framing matches SendPacketBatch in the reverse direction.
func (self *DeviceLocal) receivePacketBatch(packets [][]byte) {
	callbacks := self.receivePacketBatchCallbacks.Get()
	if len(callbacks) == 0 {
		return
	}
	withEncodedPacketBatches(packets, func(packetBatchBytes []byte) {
		for _, callback := range callbacks {
			callback(packetBatchBytes)
		}
	})
}

// return traffic on the fallback local route (no remote client)
func (self *DeviceLocal) localFallbackReceive(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
	self.localFallbackIngressPacketCount.Add(1)
	self.localFallbackIngressByteCount.Add(int64(len(packet)))
	self.receive(source, provideMode, ipPath, packet)
}

// The keys are a set, one for each provide mode, listed in mode order, so the
// same keys always list the same.
func (self *DeviceLocal) GetProvideSecretKeys() *ProvideSecretKeyList {
	provideSecretKeyList := NewProvideSecretKeyList()
	// snapshot reads self.provider under stateLock, synchronizing with Close()'s
	// write; the unlocked providerClient() would race a concurrent teardown
	if client := self.providerClientSnapshot(); client != nil {
		provideSecretKeys := client.ContractManager().GetProvideSecretKeys()
		for _, provideMode := range slices.Sorted(maps.Keys(provideSecretKeys)) {
			provideSecretKeyList.Add(&ProvideSecretKey{
				ProvideMode:      ProvideMode(provideMode),
				ProvideSecretKey: string(provideSecretKeys[provideMode]),
			})
		}
	}
	return provideSecretKeyList
}

func (self *DeviceLocal) LoadProvideSecretKeys(provideSecretKeyList *ProvideSecretKeyList) {
	if client := self.providerClientSnapshot(); client != nil {
		provideSecretKeys := map[protocol.ProvideMode][]byte{}
		for i := 0; i < provideSecretKeyList.Len(); i += 1 {
			provideSecretKey := provideSecretKeyList.Get(i)
			provideMode := protocol.ProvideMode(provideSecretKey.ProvideMode)
			provideSecretKeys[provideMode] = []byte(provideSecretKey.ProvideSecretKey)
		}
		client.ContractManager().LoadProvideSecretKeys(provideSecretKeys)

		self.provideSecretKeysChanged(self.GetProvideSecretKeys())
	}
}

func (self *DeviceLocal) InitProvideSecretKeys() {
	if client := self.providerClientSnapshot(); client != nil {
		client.ContractManager().InitProvideSecretKeys()

		self.provideSecretKeysChanged(self.GetProvideSecretKeys())
	}
}

// GetClientKeySeed returns the 32-byte Ed25519 seed for the provider
// client's long-lived identity key. Persist it in caller-owned local
// storage and pass it back with NewDeviceLocalWithKeyMaterial on the next
// process start so the client's published ClientKey stays stable. Returns
// nil when no provider client exists or key initialization failed.
func (self *DeviceLocal) GetClientKeySeed() []byte {
	client := self.providerClientSnapshot()
	if client == nil {
		return nil
	}
	keyManager := client.ClientKeyManager()
	if keyManager == nil {
		return nil
	}
	return bytes.Clone(keyManager.Seed())
}

// GetProvideTlsCertificatePem returns the PEM-encoded TLS server
// certificate chain that the provider client publishes via
// `EncryptedKey`. Concatenated PEM blocks, leaf first. Pair with
// `GetProvideTlsPrivateKeyPem` and pass back with
// NewDeviceLocalWithKeyMaterial to keep the cert commitment stable across
// restarts. Returns nil when no provider client exists or encryption is
// disabled.
func (self *DeviceLocal) GetProvideTlsCertificatePem() []byte {
	client := self.providerClientSnapshot()
	if client == nil {
		return nil
	}
	manager := client.EncryptionSessionManager()
	if manager == nil {
		return nil
	}
	return bytes.Clone(manager.ProvideTlsCertificatePem())
}

// GetProvideTlsPrivateKeyPem returns the PEM-encoded PKCS#8 private
// key matching the leaf of `GetProvideTlsCertificatePem()`. Returns
// nil when no provider client exists, encryption is disabled, or
// the cert was supplied with no exposed private key.
func (self *DeviceLocal) GetProvideTlsPrivateKeyPem() []byte {
	client := self.providerClientSnapshot()
	if client == nil {
		return nil
	}
	manager := client.EncryptionSessionManager()
	if manager == nil {
		return nil
	}
	return bytes.Clone(manager.ProvideTlsPrivateKeyPem())
}

// GetExtenderKeySeed returns the extender identity seed of this device's
// space (EXTENDER.md B1, G2), creating it on first use. It is what the space's
// mesh peer id is derived from and what the operator signs this host's
// extender records for, so an embedder that persists it and passes it back
// keeps one extender identity across restarts.
//
// Nil when the space persists its own: a space with local state keeps
// `.extender_key` and that always wins, so there is nothing for the caller to
// save.
func (self *DeviceLocal) GetExtenderKeySeed() []byte {
	if self.networkSpace == nil || self.networkSpace.asyncLocalState != nil {
		return nil
	}
	return self.networkSpace.extenderIdentityKeySeed()
}

// GetKeyMaterial returns the provider client's persisted identity
// material. Persist it in caller-owned local storage and pass it back to
// NewDeviceLocalWithKeyMaterial on the next process start.
//
// The material names this device's network, so a device for another network's
// client never takes it.
func (self *DeviceLocal) GetKeyMaterial() *DeviceLocalKeyMaterial {
	keyMaterial := NewDeviceLocalKeyMaterial(
		self.GetClientKeySeed(),
		self.GetProvideTlsCertificatePem(),
		self.GetProvideTlsPrivateKeyPem(),
	)
	keyMaterial.SetExtenderKeySeed(self.GetExtenderKeySeed())
	if self.networkSpace != nil {
		keyMaterial.SetExtenderMeasurementKeyFile(self.networkSpace.suppliedExtenderMeasurementKeyFile())
	}
	keyMaterial.networkId = self.networkId
	return keyMaterial
}

// SetKeyMaterial applies provider-client identity material to this device and
// emits ProvideSecretKeysChanged so callers can persist the resulting local
// state through the existing provide-secret-keys listener path.
func (self *DeviceLocal) SetKeyMaterial(keyMaterial *DeviceLocalKeyMaterial) {
	if self.hostedIncompatibleGuarded("SetKeyMaterial") {
		return
	}
	if keyMaterial == nil || keyMaterial.IsEmpty() {
		return
	}
	if keyMaterial.networkId != "" && self.networkId != "" && keyMaterial.networkId != self.networkId {
		// another network's identity: this device keeps its own
		self.log.Infof("[device]refused a stored identity that belongs to another network\n")
		return
	}

	client := func() *connect.Client {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		applyDeviceLocalKeyMaterial(&self.settings.ClientSettings, keyMaterial)
		return self.providerClient()
	}()
	if self.networkSpace != nil {
		// the extender identity lives on the space; a role already running
		// keeps the identity it activated with until it restarts (G2)
		self.networkSpace.setExtenderKeySeed(keyMaterial.GetExtenderKeySeed())
		self.networkSpace.setExtenderMeasurementKeyFile(keyMaterial.GetExtenderMeasurementKeyFile())
	}

	if client != nil {
		if seed := keyMaterial.GetClientKeySeed(); 0 < len(seed) {
			keyManager := client.ClientKeyManager()
			if keyManager != nil {
				if err := keyManager.SetSeed(seed); err != nil {
					self.log.Errorf("[device]failed to set client key seed: %s\n", err)
				}
			}
		}

		certPem := keyMaterial.GetProvideTlsCertificatePem()
		privateKeyPem := keyMaterial.GetProvideTlsPrivateKeyPem()
		if 0 < len(certPem) && 0 < len(privateKeyPem) {
			encryptionManager := client.EncryptionSessionManager()
			if encryptionManager != nil {
				if err := encryptionManager.SetProvideTlsKeyMaterial(certPem, privateKeyPem); err != nil {
					self.log.Errorf("[device]failed to set provide TLS key material: %s\n", err)
				}
			}
		}
	}

	self.provideSecretKeysChanged(self.GetProvideSecretKeys())
}

// Never waits on stateLock: a host reads it from its ui thread, and stateLock
// is held across a provider rebuild.
func (self *DeviceLocal) GetProvideEnabled() bool {
	return self.provideEnabled.Load()
}

// Reports whether the provider's current platform carrier has a registered
// route. This is the headless readiness signal; object construction alone does
// not mean the provider can be discovered or carry traffic.
func (self *DeviceLocal) GetProviderConnected() bool {
	self.stateLock.Lock()
	provider := self.provider
	closed := self.closed
	self.stateLock.Unlock()
	return !closed && provider != nil && provider.IsConnected()
}

// GetProviderFamilyTransportStatus reads the current provider generation's
// transport group. Snapshots the provider under stateLock like
// GetProviderConnected so a concurrent Close cannot hand back a stale one.
func (self *DeviceLocal) GetProviderFamilyTransportStatus() *ProviderFamilyTransportStatus {
	self.stateLock.Lock()
	provider := self.provider
	closed := self.closed
	self.stateLock.Unlock()
	if closed || provider == nil {
		return unknownProviderFamilyTransportStatus()
	}
	return provider.familyTransportStatus()
}

// GetExtenderStatus reads this device's network space (K5). A hosted device
// reports the empty status: its space is shared across unrelated customers, so
// its directory -- the proxy host's own extenders and their live connection
// counts -- is not this tenant's to see.
func (self *DeviceLocal) GetExtenderStatus() *ExtenderStatus {
	if self.settings.HostedIncompatible {
		return emptyExtenderStatus()
	}
	return self.networkSpace.GetExtenderStatus()
}

// AddExtenderStatusChangeListener subscribes to the space's coalesced extender
// status (F2, K5). A hosted device reports nothing to listen to, and returns a
// sub that is already inert rather than nil.
func (self *DeviceLocal) AddExtenderStatusChangeListener(
	listener ExtenderStatusChangeListener,
) Sub {
	if self.settings.HostedIncompatible {
		return newSub(func() {})
	}
	return self.networkSpace.AddExtenderStatusChangeListener(listener)
}

// Never waits on stateLock: a host reads it from its ui thread, and stateLock
// is held across a destination change. It reads the send route a destination
// change publishes as it ends, so a rebuilt connection never reads as off.
func (self *DeviceLocal) GetConnectEnabled() bool {
	sendRoute := self.sendRoute.Load()
	return sendRoute != nil && sendRoute.remoteUserNatClient != nil
}

// applyProvideMemorySharesWithLock reallocates the transfer budget
// capacities between the client and provider pairs for the provide state:
// while providing is off, the provider share backs the client pair instead
// of idling, and the provider pair drops to its working floor. The dns
// share is unaffected. Applies live — queues admit against the new
// capacities immediately (a shrunken pool admits nothing new above its new
// total until it drains). Called under stateLock, and once by the
// constructor with the initial off state, before its rpc manager starts.
func (self *DeviceLocal) applyProvideMemorySharesWithLock(provideActive bool) {
	_, clientShareByteCount, _, providerShareByteCount := deviceMemoryShares(self.settings)
	if clientShareByteCount <= 0 {
		// no target: legacy static sizing
		return
	}
	self.transferMemory.setProvideActive(provideActive)
	clientPairByteCount := clientShareByteCount
	providerPairByteCount := ByteCount(0)
	if provideActive {
		// half the provider share backs the provider client's pair; the
		// other half sizes the egress nat flow caps (rebuilt on provide-on)
		providerPairByteCount = providerShareByteCount / 2
	} else {
		clientPairByteCount += providerShareByteCount
	}
	// a resend budget keeps its whole part, as at construction, and follows
	// the root's live limit from it (deviceLocalTransferBudgets,
	// configureDeviceLocalProviderMemory)
	if resendQueueBudget := self.settings.ClientSettings.SendBufferSettings.ResendQueueBudget; resendQueueBudget != nil {
		resendQueueBudget.SetTotalByteCount(max(byteCountFraction(clientPairByteCount, 3, 7), 1024*1024))
	}
	if receiveQueueBudget := self.settings.ClientSettings.ReceiveBufferSettings.ReceiveQueueBudget; receiveQueueBudget != nil {
		mobile := mobileRuntime() || self.transferMemory != nil
		logicalReceiveBytes := mobileReceiveQueueBudgetForPlatform(self.settings.MemoryTargetByteCount, clientPairByteCount, mobile)
		receiveQueueBudget.SetTotalByteCount(deviceLocalPhysicalReceiveBytes(logicalReceiveBytes, self.settings.MemoryTargetByteCount, mobile))
		if recovery := self.settings.ClientSettings.ReceiveBufferSettings.ReceiveHeadRecoveryBudget; recovery != nil {
			recovery.SetTotalByteCount(logicalReceiveBytes)
		}
	}
	if packQueueBudget := self.settings.ClientSettings.ReceiveBufferSettings.PackQueueBudget; packQueueBudget != nil {
		packQueueBudget.SetTotalByteCount(
			mobilePackQueueBudgetByteCountForTarget(clientPairByteCount, self.settings.MemoryTargetByteCount),
		)
	}
	if self.provider != nil {
		if resendQueueBudget, receiveQueueBudget := self.provider.transferBudgets(); resendQueueBudget != nil {
			// the floors keep the idle provider client's control sequences
			// working while its pool is reallocated
			resendQueueBudget.SetTotalByteCount(max(byteCountFraction(providerPairByteCount, 3, 7), 256*1024))
			receiveQueueBudget.SetTotalByteCount(max(byteCountFraction(providerPairByteCount, 4, 7), 384*1024))
			if self.transferMemory != nil && self.transferMemory.providerHeadRecovery != nil {
				self.transferMemory.providerHeadRecovery.SetTotalByteCount(receiveQueueBudget.TotalByteCount())
			}
		}
	}
}

// Must be called with stateLock, or by the constructor before its rpc manager
// starts. The ACK reserve is a provider-off H1 performance spend; H3/Auto and
// provider-on states keep the measured 1-MiB packet-root byte ceiling.
func (self *DeviceLocal) updateMobilePacketPerformanceModeWithLock() {
	h1ProviderOff := self.provideMode == ProvideModeNone &&
		self.transportSettings != nil &&
		self.transportSettings.Mode == TransportModeH1
	self.mobilePacketPressure.setH1AckReserveEnabled(h1ProviderOff)
}

// Sizes both device egress nats from the provider share. A disabled device
// target retains legacy process-budget caps and the short udp idle reap;
// without either budget it uses connect's unlimited provider profile.
func providerLocalUserNatSettings(
	memoryTargetByteCount ByteCount,
	log connect.Logger,
	dialContextSettings ...*connect.DialContextSettings,
) *connect.LocalUserNatSettings {
	return providerLocalUserNatSettingsForProfile(memoryTargetByteCount, 0, false, log, dialContextSettings...)
}

// Low-profile owners retain the phone's full NAT defaults on an unscaled host.
// The provider share still owns flow counts; it is not the device sizing target.
func providerLocalUserNatSettingsForProfile(
	memoryTargetByteCount ByteCount,
	deviceMemoryTargetByteCount ByteCount,
	lowMemoryProfile bool,
	log connect.Logger,
	dialContextSettings ...*connect.DialContextSettings,
) *connect.LocalUserNatSettings {
	var localUserNatSettings *connect.LocalUserNatSettings
	if lowMemoryProfile && 0 < memoryTargetByteCount && 0 < deviceMemoryTargetByteCount {
		localUserNatSettings = connect.DefaultProviderLocalUserNatSettingsWithMemoryTargets(memoryTargetByteCount, deviceMemoryTargetByteCount)
	} else if memoryTargetByteCount <= 0 && 0 < connect.MemoryBudget() {
		// DeviceLocal promises process-budget sizing when its target is off.
		// The connect targetless provider profile serves independent server
		// callers and deliberately does not infer flow caps from that budget.
		localUserNatSettings = connect.DefaultLocalUserNatSettings()
		localUserNatSettings.UdpBufferSettings.UserLimit = connect.MemoryScaledCount(512, 64)
		localUserNatSettings.UdpBufferSettings.GlobalLimit = connect.MemoryScaledCount(2048, 256)
		localUserNatSettings.TcpBufferSettings.UserLimit = connect.MemoryScaledCount(256, 32)
		localUserNatSettings.TcpBufferSettings.GlobalLimit = connect.MemoryScaledCount(512, 64)
		localUserNatSettings.IcmpBufferSettings.UserLimit = connect.MemoryScaledCount(128, 16)
		localUserNatSettings.IcmpBufferSettings.GlobalLimit = connect.MemoryScaledCount(256, 32)
	} else {
		localUserNatSettings = connect.DefaultProviderLocalUserNatSettingsWithMemoryTarget(memoryTargetByteCount)
	}
	localUserNatSettings.Log = log
	if len(dialContextSettings) != 0 && dialContextSettings[0] != nil {
		// Both protocols must expose the same address identity. ICMP uses a
		// platform-specific packet backend and is not involved in /verify.
		localUserNatSettings.TcpBufferSettings.DialContextSettings = dialContextSettings[0]
		localUserNatSettings.UdpBufferSettings.DialContextSettings = dialContextSettings[0]
	}
	return localUserNatSettings
}

// Puts a provider's exit on the provider's egress. When the device's space
// egresses through a proxy (NetworkSpace.egressProxy), the exit nat's tcp goes
// through the proxy, its udp only through the space's packet endpoint, which
// connect requires of a datagram dial through a proxy, and its icmp echo not at
// all (connect net_proxy_packet_path.go). So no exit flow leaves from this
// host, and the exit leaves where the provider's platform transports place the
// provider (connect#227, owner 2026-11-18, "route through the proxy"). The
// device's own dial seam (DeviceLocalSettings.ProviderDialContextSettings), when
// set, stays the exit's, ahead of the proxy as connect takes them; without one
// the exit takes the space's seam, which carries the space's packet endpoint.
// An exit of a space whose egress is this host keeps its settings.
func applyProviderExitEgress(
	localUserNatSettings *connect.LocalUserNatSettings,
	networkSpace *NetworkSpace,
	providerDialContextSettings *connect.DialContextSettings,
) {
	proxySettings, spaceDialContextSettings := networkSpace.egressProxy()
	if proxySettings == nil {
		return
	}
	dialContextSettings := providerDialContextSettings
	if dialContextSettings == nil {
		dialContextSettings = spaceDialContextSettings
	}
	localUserNatSettings.TcpBufferSettings.ProxySettings = proxySettings
	localUserNatSettings.TcpBufferSettings.DialContextSettings = dialContextSettings
	localUserNatSettings.UdpBufferSettings.ProxySettings = proxySettings
	localUserNatSettings.UdpBufferSettings.DialContextSettings = dialContextSettings
}

// A mode that includes public also decides how the provider reaches the
// platform: a public provider dials on its egress on every transport, the
// standby included -- through no extender, and through its space's proxy when
// it has one -- so the platform observes the address the provider's exit
// leaves from, and places it there (EXTENDER.md J4). A network or
// friends-and-family provider keeps the shared strategy and its extender
// dialers, since network peers carry no location metadata. A change that flips
// that rebuilds the provider transports make-before-break.
func (self *DeviceLocal) SetProvideMode(provideMode ProvideMode) {
	_ = self.setLocalCatalogPreference("provide-mode", provideMode)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyProvideModeWithLock(provideMode ProvideMode) (func(), error) {
	if self.hostedIncompatibleGuarded("SetProvideMode") {
		return nil, nil
	}
	self.log.Infof("[device]provide = %d\n", provideMode)

	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}

		changed = self.setProvideModeWithLock(provideMode)
	}()
	return func() {
		if changed {
			self.provideModeChanged(provideMode)
			self.provideChanged(self.GetProvideEnabled())
		}
	}, nil
}

func (self *DeviceLocal) setProvideModeWithLock(provideMode ProvideMode) (changed bool) {
	if client := self.providerClient(); client != nil {
		if self.provideMode != provideMode {
			self.provideMode = provideMode
			changed = true
			self.updateMobilePacketPerformanceModeWithLock()

			// reallocate the provider share of the memory target between the
			// client and provider pairs for the new provide state
			self.applyProvideMemorySharesWithLock(provideMode != ProvideModeNone)

			if provideMode != ProvideModeNone {
				self.ensureRemoteUserNatProviderWithLock()
			} else {
				self.closeRemoteUserNatProviderWithLock()
			}

			client.ContractManager().SetProvideModesWithReturnTraffic(deviceProvideModes(provideMode))
			self.updateHostSettingsWithLock()
		}
	}
	return
}

// The contract provide modes a device provide mode registers: each mode
// includes the narrower relationships, and a stream mode or none registers
// nothing.
func deviceProvideModes(provideMode ProvideMode) map[protocol.ProvideMode]bool {
	provideModes := map[protocol.ProvideMode]bool{}
	switch provideMode {
	case ProvideModePublic:
		provideModes[protocol.ProvideMode_Public] = true
		provideModes[protocol.ProvideMode_FriendsAndFamily] = true
		provideModes[protocol.ProvideMode_Network] = true
	case ProvideModeFriendsAndFamily:
		provideModes[protocol.ProvideMode_FriendsAndFamily] = true
		provideModes[protocol.ProvideMode_Network] = true
	case ProvideModeNetwork:
		provideModes[protocol.ProvideMode_Network] = true
	}
	return provideModes
}

// Whether a device provide mode provides for discovery: it registers public
// or network, the modes for which the platform records a client's address
// facts and keeps its family proof (server providesForDiscovery). The
// provider builds its family transport group, a v4 and a v6 pinned carrier
// beside a standby (connect/IPV6.md A4), only then (owner 2026-12-17, "one
// carrier, keep windows"). Otherwise it runs one family-agnostic carrier,
// which carries its control and contract traffic, and the device withholds
// the claims of the pinned carriers from its carrier budget: its windows keep
// the carriers they have beside the whole group, and what the pinned carriers
// claimed is memory nothing takes (deviceLocalProvider.familyCarrierClaims).
// A provide mode change across that line rebuilds the provider's carriers
// make-before-break. The rule is the same on every platform; what it frees
// follows each tier's memory target.
func provideModeProvidesForDiscovery(provideMode ProvideMode) bool {
	provideModes := deviceProvideModes(provideMode)
	return provideModes[protocol.ProvideMode_Public] || provideModes[protocol.ProvideMode_Network]
}

func (self *DeviceLocal) GetProvideMode() ProvideMode {
	return self.readHostSettings().provideMode
}

// Without a provider there is nothing to pause, and the write is dropped with
// no report; through the rpc it still answers success
// (device_remote_setting_state.go).
//
// This is the platform's pause, the battery and power policy. The provider
// also pauses while the month's shared data is at the owner's budget
// (device_local_provide_share.go); the two compose (applyProvidePaused), and
// this setter and its getter and listeners carry the platform's value alone,
// so a round trip of the platform's value never carries the budget.
//
// Never waits on stateLock, as SetOffline.
func (self *DeviceLocal) SetProvidePaused(providePaused bool) {
	if self.hostedIncompatibleGuarded("SetProvidePaused") {
		return
	}
	if self.currentProviderClient() == nil {
		return
	}
	changed := self.platformProvidePaused.Swap(providePaused) != providePaused
	self.applyProvidePaused()
	if changed {
		self.log.Infof("[device]provide paused = %t\n", providePaused)
		self.providePausedChanged(providePaused)
	}
}

// The platform's pause (SetProvidePaused), false without a provider. Whether
// the share budget pauses providing too is GetProvideShareStatus().BudgetReached.
func (self *DeviceLocal) GetProvidePaused() bool {
	return self.currentProviderClient() != nil && self.platformProvidePaused.Load()
}

// Never waits on stateLock: a host reports it from its ui thread, in its
// network callbacks, and stateLock is held across a destination change.
//
// offline true says the OS has no network for the device: airplane mode, no
// signal. From the host's first report on, the transport delay's NoNetwork and
// the connect screen's retry follow it (device_network_change.go).
func (self *DeviceLocal) SetOffline(offline bool) {
	firstReport := !self.offlineReported.Swap(true)
	if self.offline.Swap(offline) != offline {
		self.log.Infof("[device]offline = %t\n", offline)
		self.offlineChanged(self.GetOffline(), self.GetVpnInterfaceWhileOffline())
		self.networkAvailabilityChanged(offline)
	} else if firstReport {
		// the default was already this value; NoNetwork follows it from now
		self.notifyTransportDelay()
	}
}

func (self *DeviceLocal) GetOffline() bool {
	return self.offline.Load()
}

func (self *DeviceLocal) SetVpnInterfaceWhileOffline(vpnInterfaceWhileOffline bool) {
	_ = self.setLocalCatalogPreference("vpn-interface-while-offline", vpnInterfaceWhileOffline)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyVpnInterfaceWhileOfflineWithLock(vpnInterfaceWhileOffline bool) (func(), error) {
	if self.hostedIncompatibleGuarded("SetVpnInterfaceWhileOffline") {
		return nil, nil
	}
	changed := self.vpnInterfaceWhileOffline.Swap(vpnInterfaceWhileOffline) != vpnInterfaceWhileOffline
	return func() {
		if changed {
			self.vpnInterfaceWhileOfflineChanged(vpnInterfaceWhileOffline)
			self.offlineChanged(self.GetOffline(), self.GetVpnInterfaceWhileOffline())
		}
	}, nil
}

func (self *DeviceLocal) GetVpnInterfaceWhileOffline() bool {
	return self.vpnInterfaceWhileOffline.Load()
}

func (self *DeviceLocal) RemoveDestination() {
	self.SetDestination(nil, nil)
}

// saveDohServerScoresWithLock captures a mux's learned per-DoH-server ordering into the
// in-session seed (so the next mux build starts from live experience) and persists it in the
// background for the next session's first lookups. Callers hold stateLock; the file write
// happens off the lock.
func (self *DeviceLocal) saveDohServerScoresWithLock(upgradeMux *connect.UpgradeMux) {
	scores := upgradeMux.DnsServerScores()
	if len(scores) == 0 {
		return
	}
	self.dohServerScoresSeed = scores
	if asyncLocalState := self.networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
		localState := asyncLocalState.GetLocalState()
		self.startLifecycleWorkerWithLock(func() {
			localState.setDohServerScores(scores)
		})
	}
}

// SetPerformanceDegraded reports the host's degraded-performance state: low
// power mode, thermal throttling, or a weak/constrained network. While set,
// the window clients' liveness probe timings are scaled up (default 3x) so a
// device that legitimately answers slowly is not misdiagnosed as a dead peer
// — a false removal (flow resets + reconnect churn) costs more than slower
// dead-peer detection. The idle keepalive rest stretches by the same factor,
// so an idle tunnel wakes the radio less often while the host is trying to
// save power. Apps call this from the OS signals (iOS low power mode /
// thermal state / constrained path; android power save mode / thermal
// status); cheap and safe to call on every change.
func (self *DeviceLocal) SetPerformanceDegraded(degraded bool) {
	self.performanceDegraded.Store(degraded)
	self.stateLock.Lock()
	remoteUserNatClient := self.remoteUserNatClient
	self.stateLock.Unlock()
	if multi, ok := remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
		multi.SetPerformanceDegraded(degraded)
	}
}

// NetworkChanged reacts to a host network path change (wifi<->cell, interface
// change): every platform transport closes its live connection and re-dials
// over the new path immediately — instead of discovering the dead socket via
// ping timeouts seconds later — and the mux drops its pooled DoH connections,
// treats the tunnel-DoH as unproven (short local fallback until it re-proves),
// and re-warms in the background. Apps call this from the OS path-update
// signal (NWPathMonitor / ConnectivityManager), often on their ui thread; it
// is cheap and safe to call on every update.
//
// It only admits the change and returns: the device delivers it on its own
// goroutine (deliverNetworkChanges), since the delivery waits on stateLock,
// which a destination change holds while it builds its window, and closes
// pooled connections, which can wait on a dead path. Play Android vitals (28
// days to 12-01) had the Android main thread inside this call when the system
// declared it not responding. Changes reported while one is pending are
// delivered together. A hosted device takes no report.
func (self *DeviceLocal) NetworkChanged() {
	if self.hostedIncompatibleGuarded("NetworkChanged") {
		return
	}
	select {
	case self.networkChangeRequests <- struct{}{}:
	default:
		// one is pending, and its delivery reads the state as it is then
	}
}

// Delivers the network changes NetworkChanged admits, one at a time, until
// the device closes.
func (self *DeviceLocal) deliverNetworkChanges() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.networkChangeRequests:
			self.applyNetworkChanged()
		}
	}
}

// What a network change does, on the caller's goroutine.
func (self *DeviceLocal) applyNetworkChanged() {
	// The multi-client owns the liveness epoch as well as the process-wide
	// transport kick. Routing through it avoids carrying stale pre-suspend
	// uplink clocks onto the recovered path. Provider-only/disconnected devices
	// still need the process-wide kick for their platform transports.
	if multi, ok := self.multiClient(); ok {
		multi.NotifyNetworkChanged()
	} else {
		connect.NetworkChanged()
	}
	self.networkChangedUpgradeMux()
	self.networkChangeReported(networkChangePath)
}

// NetworkQualityChanged reports a radio or path-quality change that does not
// require reconnecting a working transport. The transfer clients remeasure
// their adaptive pacing and notify active peers, including provider clients. A
// hosted device takes no report.
func (self *DeviceLocal) NetworkQualityChanged() {
	if self.hostedIncompatibleGuarded("NetworkQualityChanged") {
		return
	}
	connect.NetworkQualityChanged()
	self.networkChangeReported(networkChangeQuality)
}

func (self *DeviceLocal) networkChangedUpgradeMux() {
	self.stateLock.Lock()
	upgradeMux := self.upgradeMux
	self.stateLock.Unlock()
	if upgradeMux != nil {
		upgradeMux.NetworkChanged()
	}
}

// GetFirstLoadTimelineJson returns the current connect's first-load timeline samples (dns
// query→answer, tcp/443 syn→synack and first payload byte for the first flows after connect)
// as json, for diagnostics. Empty when not connected. See connect.FirstLoadSample.
func (self *DeviceLocal) GetFirstLoadTimelineJson() string {
	self.stateLock.Lock()
	upgradeMux := self.upgradeMux
	self.stateLock.Unlock()
	if upgradeMux == nil {
		return ""
	}
	if samplesBytes, err := json.Marshal(upgradeMux.FirstLoadSamples()); err == nil {
		return string(samplesBytes)
	}
	return ""
}

func (self *DeviceLocal) SetDestination(location *ConnectLocation, specs *ProviderSpecList) {
	self.setDestination(location, specs, false)
}

// setDestination installs the destination. An unchanged destination normally
// keeps the live connection — the same transport, multi client and window —
// because it is re-applied implicitly all the time (the rpc replays pending
// state, and callers persist and restore it). `rebuild` is the explicit user
// action asking for a fresh connection anyway: it tears the transport down and
// builds a new one, so the same location gets a NEW multi client and a new set
// of peers. See `Device.Reconnect`.
func (self *DeviceLocal) setDestination(
	location *ConnectLocation,
	specs *ProviderSpecList,
	rebuild bool,
) {
	_ = self.setDestinationChecked(location, specs, rebuild)
}

// Returns notification work so preference serialization never encloses an
// external listener. The actual transport lifecycle remains unchanged.
func (self *DeviceLocal) applyDestination(
	location *ConnectLocation,
	specs *ProviderSpecList,
	rebuild bool,
) (func(), error) {
	location = cloneConnectLocation(location)
	connectSpecs := []*connect.ProviderSpec{}
	if specs != nil {
		for i := 0; i < specs.Len(); i += 1 {
			if spec := specs.Get(i); spec != nil {
				connectSpecs = append(connectSpecs, spec.toConnectProviderSpec())
			}
		}
	}
	// Unique IP connects through its exit's provider, or holds the connection
	// until there is one (device_local_unique_exit.go)
	userSpecs := cloneProviderSpecList(specs)
	// the user's own destination, whatever the connection pins: the providers
	// removed from it stay out of it (device_local_removed_providers.go)
	userSpecsFingerprint := providerSpecsFingerprint(toConnectProviderSpecs(userSpecs))
	uniqueIpWant, uniqueIpPin := self.uniqueExitPinFor(connectSpecs)
	connectSpecs, specsFingerprint := uniqueExitConnectSpecs(location, uniqueIpPin, connectSpecs)
	windowSizeLimit := 0
	windowCarrierCapacity := 0
	if 0 < len(connectSpecs) {
		windowSizeLimit = self.publicH3WindowSizeLimitWithLock()
		windowCarrierCapacity = self.windowCarrierCapacityWithLock()
	}

	provideChanged := false
	sameTransport := false
	locationChanged := false
	closed := false
	contractStatusChanged := false
	// the exit filter status of the new connection starts over
	// (applyExitFilterToGeneratorWithLock)
	var exitFilterNotify func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || (self.ctx != nil && self.ctx.Err() != nil) {
			closed = true
			return
		}

		if !rebuild &&
			self.destinationInitialized &&
			self.destinationSpecsFingerprint == specsFingerprint &&
			connectLocationTransportEqual(self.connectLocation, location) {
			locationChanged = !connectLocationValuesEqual(self.connectLocation, location)
			self.setConnectLocationWithLock(location)
			self.destinationUserSpecs = userSpecs
			self.destinationUserFingerprint = userSpecsFingerprint
			sameTransport = true
			return
		}

		self.connectionGeneration += 1
		// the new connection has no window until it is built below
		self.updateWindowSourceWithLock(nil)
		self.destinationInitialized = true
		self.destinationSpecsFingerprint = specsFingerprint
		self.setConnectLocationWithLock(location)
		self.destinationUserSpecs = userSpecs
		self.destinationUserFingerprint = userSpecsFingerprint
		// the removed providers were the old connection's, and so was what
		// the server said about its exit filter (device_local_advanced.go)
		if self.removedProviders != nil {
			self.removedProviders.releaseAll()
		}
		if self.exitFilterStatus != nil {
			_, exitFilterNotify = self.exitFilterStatus.reset(connect.ExitFilter{})
		}

		if self.contractStatusSub != nil {
			self.contractStatusSub()
			self.contractStatusSub = nil
		}
		// the contract status summarizes the multi client being torn down, so
		// it goes with the subscription. Otherwise a latched error (e.g.
		// insufficient balance) outlives the connection that reported it, and
		// while disconnected no new contract result can ever clear it, so the
		// UI keeps asking to subscribe after the balance has been refreshed
		self.orderedContractStatusUpdates = []*contractStatusUpdate{}
		if netContractStatus := self.netContractStatus.Load(); netContractStatus == nil || *netContractStatus != (ContractStatus{}) {
			self.netContractStatus.Store(&ContractStatus{})
			contractStatusChanged = true
		}
		if self.windowMonitorSub != nil {
			self.windowMonitorSub()
			self.windowMonitorSub = nil
		}
		if self.transportDelayStatsSub != nil {
			self.transportDelayStatsSub()
			self.transportDelayStatsSub = nil
		}
		// the samples and levels are the retired multi client's. A sample one
		// of its transports publishes late is dropped from here on
		self.transportDelay.reset(self.connectionGeneration, nil)
		// so are its transports and connect stalls; the new generator reports
		// the new generation's transports from its first
		self.transportConnect.reset(self.connectionGeneration)
		// the prior mux is closed here but its learned IP→hostname names are carried
		// into the new mux below (AdoptServerNames): server names outlive the physical
		// connection, so a reconnect/location change must not blank the reverse index —
		// and the block-action host feed — for flows the OS keeps open (or dials from its
		// long-TTL DNS cache) across the rebuild. Close() cancels the ctx but leaves the
		// reverse map intact for the adopt.
		priorUpgradeMux := self.closeUpgradeMuxWithLock()
		self.closeRemoteUserNatClientWithLock()

		if 0 < len(connectSpecs) {
			remoteReceive := func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
				// self.log.Infof("[trace]receive packet\n")
				self.stats.UpdateRemoteReceive(ByteCount(len(packet)))
				self.receive(source, provideMode, ipPath, packet)
			}
			remoteReceivePackets := func(
				source connect.TransferPath,
				provideMode protocol.ProvideMode,
				ipPath *connect.IpPath,
				packets [][]byte,
			) {
				remoteReceiveByteCount := 0
				for _, packet := range packets {
					remoteReceiveByteCount += len(packet)
				}
				self.stats.UpdateRemoteReceive(ByteCount(remoteReceiveByteCount))
				self.receivePackets(source, provideMode, ipPath, packets)
			}
			networkPeerDestination := location != nil && location.NetworkPeer
			var networkPeerDestinationId *connect.Id
			if networkPeerDestination {
				for _, connectSpec := range connectSpecs {
					if connectSpec.ClientId != nil {
						peerId := *connectSpec.ClientId
						networkPeerDestinationId = &peerId
						break
					}
				}
			}
			webRtcReceiveBufferSize, webRtcMemoryBudget := deviceLocalDestinationWebRtcSettings(
				self.settings.WebRtcSettings,
				networkPeerDestination,
			)

			// if fixedDestinationSize && self.providerClient() == nil {
			// 	// a minimal efficient setup to send to fixed client id destinations
			// 	// the client id can be reused because there is no provider

			// 	// FIXME support custom security policies

			// 	apiUrl := self.networkSpace.apiUrl
			// 	clientStrategy := self.networkSpace.clientStrategy

			// 	clientOob := connect.NewApiOutOfBandControl(self.ctx, clientStrategy, self.byJwt, apiUrl)
			// 	client := connect.NewClient(
			// 		self.ctx,
			// 		self.clientId,
			// 		clientOob,
			// 		connect.DefaultClientSettings(),
			// 	)

			// 	auth := &connect.ClientAuth{
			// 		ByJwt:      self.byJwt,
			// 		InstanceId: self.instanceId,
			// 		AppVersion: self.appVersion,
			// 	}
			// 	platformTransport := connect.NewPlatformTransportWithDefaults(
			// 		client.Ctx(),
			// 		clientStrategy,
			// 		client.RouteManager(),
			// 		self.networkSpace.platformUrl,
			// 		auth,
			// 	)

			// 	var destinations []connect.MultiHopId
			// 	for _, clientId := range specClientIds {
			// 		destinations = append(destinations, connect.RequireMultiHopId(clientId))
			// 	}
			// 	nat := connect.NewRemoteUserNatClientWithClose(
			// 		client,
			// 		remoteReceive,
			// 		destinations,
			// 		protocol.ProvideMode_Public,
			// 		func() {
			// 			platformTransport.Close()
			// 			client.Close()
			// 		},
			// 	)
			// 	self.remoteUserNatClient = nat
			// } else {
			var generator connect.MultiClientGenerator
			if self.generatorFunc != nil {
				generator = self.generatorFunc(connectSpecs)
			} else {
				apiGeneratorSettings := connect.DefaultApiMultiClientGeneratorSettings()
				apiGeneratorSettings.ClientCredentials = self.settings.ClientCredentials
				apiGeneratorSettings.ClientControl = self.settings.ClientControl
				// the user's excluded exit locations that apply to this
				// destination leave their providers out of its window
				apiGeneratorSettings.ProviderDiscovery = destinationProviderDiscovery(
					location,
					self.settings.ProviderDiscovery,
					self.clientStrategy,
					self.networkSpace.apiUrl,
				)
				apiGeneratorSettings.PlatformTransportSettingsGenerator = self.windowPlatformTransportSettings
				// with always use extenders on, h1 stands in for a pinned h3
				// mode (device_local_extender_always.go)
				transportMode, modePreferences := windowTransportPolicy(self.transportSettings, self.alwaysUseExtenders.Load())
				apiGeneratorSettings.PlatformTransportMode = transportMode
				apiGeneratorSettings.PlatformTransportModePreferences = modePreferences
				// every window client's transports measure, and report how
				// promptly they connect
				self.applyWindowTransportDelaySettings(apiGeneratorSettings, self.connectionGeneration)
				apiGenerator := connect.NewApiMultiClientGenerator(
					self.ctx,
					connectSpecs,
					self.clientStrategy,
					// exclude self
					[]connect.Id{self.clientId},
					self.networkSpace.apiUrl,
					self.byJwt,
					self.networkSpace.platformUrl,
					self.deviceDescription,
					self.deviceSpec,
					self.appVersion,
					&self.clientId,
					// connect.DefaultClientSettingsNoNetworkEvents,
					func() *connect.ClientSettings {
						clientSettings := newDeviceClientSettings(
							newDeviceLocalDefaultClientSettings(self.settings.SequenceBufferSize, self.settings.MemoryTargetByteCount, self.settings.LowMemoryProfile),
							self.networkSpace.apiUrl,
							self.clientStrategy,
						)
						shareDevicePeerKeyPinStore(clientSettings, &self.settings.ClientSettings)
						applyLocalDeviceApiKeyFetchers(clientSettings, self.settings.LocalApi, self.networkSpace.apiUrl)
						clientSettings.SkipClientKeyPublication = self.settings.KeepWindowClientKeysLocal
						// the window clients measure the device's clock and
						// judge their contracts on it
						clientSettings.PlatformClock = self.platformClock
						// share the device budgets so every window client's
						// queues draw from the same pools. Stamped before the
						// mobile policy so the policy caps the receive hold
						// against the device pool it will be admitted against,
						// not against the connect default the settings
						// constructor attached (see
						// mobileReceiveQueueMaxByteCountForPool)
						clientSettings.SendBufferSettings.ResendQueueBudget = self.settings.SendBufferSettings.ResendQueueBudget
						clientSettings.ReceiveBufferSettings.ReceiveQueueBudget = self.settings.ReceiveBufferSettings.ReceiveQueueBudget
						clientSettings.ReceiveBufferSettings.ReceiveHeadRecoveryBudget = self.settings.ReceiveBufferSettings.ReceiveHeadRecoveryBudget
						clientSettings.ReceiveBufferSettings.PackQueueBudget = self.settings.ReceiveBufferSettings.PackQueueBudget
						clientSettings.ReceiveBufferSettings.SuccessorBudget = self.settings.ReceiveBufferSettings.SuccessorBudget
						// and the device's send sequence envelope with them
						// (configureDeviceLocalClientMemoryForPlatform)
						clientSettings.SendBufferSettings.SequenceMemoryByteCount = self.settings.SendBufferSettings.SequenceMemoryByteCount
						// and the device's connect ledger counts its stream
						// authorizations
						countDeviceStreamAuthorizationsIn(clientSettings, self.transferMemory.dialBudget())
						applyMobileLowMemoryClientSettingsForPlatform(
							clientSettings,
							self.settings.MemoryTargetByteCount,
							self.settings.LowMemoryProfile,
						)
						copyDeviceLocalReceiveSizingToWindow(clientSettings.ReceiveBufferSettings, self.settings)
						applyMobileH1PerformanceClientSettingsForPlatform(
							clientSettings,
							self.settings.MemoryTargetByteCount,
							self.settings.LowMemoryProfile,
							transportMode == connect.TransportModeH1,
						)
						clientSettings.Log = self.log
						self.attachTransferDiag(clientSettings)
						self.applyTransferDiagSettings(clientSettings)
						// every window client's p2p admits against the ONE
						// dedicated device webRtc budget with the phone-sized
						// SCTP buffer — never the receive queue that active
						// transfer starves (PACKETRESEARCH1 §17)
						applyDeviceLocalDestinationWebRtcSettings(
							clientSettings.WebRtcSettings,
							networkPeerDestination,
							networkPeerDestinationId,
							webRtcReceiveBufferSize,
							webRtcMemoryBudget,
						)
						clientSettings.WebRtcSettings.UseEgressOnlyIceInterfaces =
							self.settings.WebRtcSettings.UseEgressOnlyIceInterfaces
						// an app's windows leave a gap-wedged exit in seconds
						// while the device's link delivers
						// (app_window_exit_timers.go)
						applyAppWindowGapTimeout(clientSettings, self.settings)
						return clientSettings
					},
					apiGeneratorSettings,
				)
				// window identity persistence across a process restart, when the
				// embedding host provides a store (e.g. the proxy service,
				// PROXYDRAIN1.md §3.5)
				identityStore := self.settings.MultiClientIdentityStore
				if self.windowIdentityStore != nil {
					identityStore = self.windowIdentityStore.ForSpecsFingerprint(specsFingerprint)
				}
				if identityStore != nil {
					apiGenerator.SetIdentityStore(
						self.windowIdentityStoreGenerations.Next(identityStore),
					)
				}
				// the profile's exit filter rides every request of the new
				// connection (device_local_advanced.go)
				if notify := self.applyExitFilterToGeneratorWithLock(apiGenerator); notify != nil {
					exitFilterNotify = notify
				}
				// held until Unique IP's exit comes (device_local_unique_exit.go)
				apiGenerator.SetDestinationHold(uniqueIpPin.held())
				// the providers the user removed from this connection stay out
				// of it rebuilt (device_local_removed_providers.go)
				self.excludeRemovedProvidersWithLock(apiGenerator, userSpecsFingerprint, rebuild)
				self.apiMultiClientGenerator = apiGenerator
				generator = apiGenerator
			}
			if ownedGenerator, ok := generator.(deviceMultiClientGenerator); ok {
				self.ownedMultiClientGenerator = ownedGenerator
			}
			settings := connect.DefaultMultiClientSettings()
			applyMobileLowMemoryMultiClientSettingsForPlatform(
				settings,
				self.settings.MemoryTargetByteCount,
				self.settings.LowMemoryProfile,
			)
			applyMobileLimitedWindowSettingsForPlatform(
				settings,
				self.settings.lowMemoryLimitedWindowSizeMax,
				self.settings.lowMemoryLimitedWindowSizeFraction,
				self.settings.MemoryTargetByteCount,
				self.settings.LowMemoryProfile,
			)
			// the uploads fit what the packet gate lets out (mobile_packet_pressure.go)
			settings.EgressMaxOutstandingByteCount = self.mobilePacketPressure.maxByteCount()
			// a developer-menu fraction outlives the window it was set on
			// (SetLimitedWindowSizeFraction stores it here)
			if self.limitedWindowSizeFraction != nil {
				settings.LimitedWindowSizeFraction = *self.limitedWindowSizeFraction
			}
			// Auto's limit from the profile, under the carrier capacity
			// (device_local_advanced.go)
			settings.WindowSizeLimit = deviceWindowSizeLimit(windowSizeLimit, self.performanceProfile)
			// the carriers the windows share (device_local_window_carriers.go)
			settings.WindowCarrierCapacity = windowCarrierCapacity
			settings.Log = self.log
			// a platform-unreachable window on a device whose clock is
			// measured wrong says device-clock-wrong
			settings.PlatformClock = self.platformClock
			settings.LocalDialContextSettings = self.settings.LocalDialContextSettings
			// the local route's nat shares the device's nat ledger with the
			// fallback and exit nats (device_local_multi_client_nat.go)
			settings.LocalUserNatSettings = deviceMultiClientLocalUserNatSettings(
				self.settings, self.transferMemory, self.log,
			)
			settings.DefaultPerformanceProfile = self.installedPerformanceProfile(self.performanceProfile)
			// smart-routing tier (Phase 1): bake self.routingTier's knobs into
			// the constructed baseline so a fresh window -- the very first one
			// after a restart, or any later reconnect -- reflects the tier even
			// before SetRoutingTier is ever called again in this process. A
			// SetRoutingTier call while already connected pushes the same knobs
			// onto the CURRENT window immediately through SetReliabilitySettings
			// (see routing_tier.go); this is what the NEXT window is built
			// with. A developer-menu override set afterwards
			// (self.reliabilitySettings, re-applied below) supersedes this
			// baseline entirely, same as it already supersedes the six
			// always-on reliability fixes.
			applyRoutingTierToMultiClientSettings(settings, self.routingTier)
			// hosted hard limit: the hosted multi client must never allow
			// direct mode, superseding any performance profile and the
			// same-network force inside the multi client
			if override := self.transferDiagAllowDirect; override != nil {
				overrideAllowDirect := *override
				settings.OverrideAllowDirect = &overrideAllowDirect
			}
			if self.settings.HostedIncompatible {
				overrideAllowDirect := false
				settings.OverrideAllowDirect = &overrideAllowDirect
			}
			settings.SchedulerPauseDetector = self.settings.SchedulerPauseDetector
			applyDeviceLocalWindowClientSettings(settings, self.settings)
			// the sizes the memory report names beside the exits each holds
			self.memoryReportWindowSizes = memoryReportWindowSizesOf(settings)
			settings.TunnelNat = self.tunnelNat
			// the window's flows, races and stats paths are charged to the
			// device's flows share, which also sets the flow table's cap; nil
			// without one, which keeps MaxFlowCount's
			settings.FlowMemoryBudget = self.transferMemory.flowBudget()
			if self.clientSecurityPolicyGenerator != nil {
				settings.SecurityPolicyGenerator = self.clientSecurityPolicyGenerator
			}
			// interpose the upgrade mux on the exit path: the multi-client delivers to
			// the mux's Receive (mux-addressed replies terminate on its internal stack,
			// the rest flow on to remoteReceive), and the send path runs through the mux
			// (it claims DNS/HTTP, else forwards to the multi-client).
			muxReceive := connect.ReceivePacketFunction(remoteReceive)
			muxReceivePackets := connect.ReceivePacketsFunction(remoteReceivePackets)
			var upgradeMux *connect.UpgradeMux
			var upgradeMuxTunnelNatUnmap func()
			if self.upgradeMuxSettings != nil {
				if self.upgradeMuxSettings.Dns != nil {
					// the device's dns byte budget bounds this mux's
					// resolvers (persistent across mux rebuilds)
					self.upgradeMuxSettings.Dns.MemoryTarget = self.dnsMemoryTarget
					// carry the learned DoH server ordering into the fresh resolvers
					self.upgradeMuxSettings.Dns.ServerStatsSeed = self.dohServerScoresSeed
					// the resolvers hold to the device's post quantum setting,
					// read at each lookup
					self.upgradeMuxSettings.Dns.PostQuantumRequired = self.postQuantumEncryption.Load
				}
				m, err := connect.NewUpgradeMux(
					self.ctx,
					connect.SourceId(self.clientId),
					protocol.ProvideMode_Network,
					self.settings.SendTimeout,
					remoteReceive,
					self.upgradeMuxSettings,
					self.log,
				)
				if err != nil {
					self.log.Infof("[device]upgrade mux unavailable, passing through: %s\n", err)
				} else if unmap, err := self.tunnelNat.Map(m.LocalAddresses()); err != nil {
					// the device's tunnel nat would drop the mux's own
					// connections
					self.log.Warningf("[device]upgrade mux tun not held by the tunnel nat, passing through: %s\n", err)
					m.Close()
					self.startLifecycleWorkerWithLock(func() {
						_ = m.WaitForPump(context.Background())
					})
				} else {
					upgradeMux = m
					upgradeMuxTunnelNatUnmap = unmap
					// carry the prior mux's learned server names across the rebuild
					upgradeMux.AdoptServerNames(priorUpgradeMux)
					muxReceive = m.Receive
					muxReceivePackets = m.ReceivePackets
					m.AddPacketsReceiver(remoteReceivePackets)
				}
			}

			// A trusted same-network peer (the user tapped one of their own devices in
			// the peer list) egresses under ProvideMode_Network so the security
			// relationship is not downgraded to Public. This is explicit state from
			// the app (location.NetworkPeer), never inferred from the destination
			// shape — a fixed client id can also be a public exit.
			peerProvideMode := protocol.ProvideMode_Public
			if networkPeerDestination {
				peerProvideMode = protocol.ProvideMode_Network
			}
			multi := connect.NewRemoteUserNatMultiClient(
				self.ctx,
				generator,
				muxReceive,
				peerProvideMode,
				settings,
			)
			multi.SetReceivePacketsCallback(muxReceivePackets)
			// carry the host's degraded-performance state into the fresh window
			// (eases the liveness probe timings; see SetPerformanceDegraded)
			multi.SetPerformanceDegraded(self.performanceDegraded.Load())
			self.contractStatusSub = multi.AddContractStatusCallback(self.updateContractStatus)
			self.peerIdentitySub = multi.AddPeerIdentityChangeCallback(self.providerIdentitiesChanged)
			self.remoteUserNatClient = multi
			self.updateWindowSourceWithLock(multi)
			self.activityMultiClient.Store(multi)
			// whether this generation's window carries traffic: some exit is
			// added. The mux reads it on its own paths, so it is a plain atomic
			// the window monitor below keeps current, never the state lock
			tunnelReady := &atomic.Bool{}
			if upgradeMux != nil {
				upgradeMux.SetUpstreamBatchClient(multi)
				// the mux's DNS reverse index drives ServerName path affinity (point 4)
				multi.SetServerNameLookup(upgradeMux)
				// the mux blocks ad/tracker hostnames at the dns layer
				upgradeMux.SetBlocker(self.blocker)
				// and answers the device role's private names beside it; a new
				// mux holds no zone, so a rebuild puts it back here
				// (device_sidecar.go)
				upgradeMux.SetLocalZone(self.bridgeZone)
				// the names a host bypass decides resolve natively, never
				// through the tunnel's resolver (owner, 2026-12-21)
				if self.splitBypass != nil {
					upgradeMux.SetSplitBypass(self.splitBypass)
				}
				// while no exit can carry v6, AAAA answers empty so apps do not
				// blackhole on a v6 address the tunnel cannot route (IPV6.md B6)
				upgradeMux.SetIpv6Unroutable(multi.Ipv6Unroutable)
				// resolver failures count, and a preset's Fast DNS fallback races,
				// only by the window's readiness (ADBLOCK3RD C2, C7)
				upgradeMux.SetTunnelReady(tunnelReady.Load)
				self.upgradeMux = upgradeMux
				self.upgradeMuxTunnelNatUnmap = upgradeMuxTunnelNatUnmap
				self.upgradeMuxLiveSettings = self.upgradeMuxSettings
				// the dns resolver status follows this mux's resolver health
				self.dnsResolverMuxChangedWithLock(upgradeMux)
				// the dns lookup window takes this mux's lookups
				self.dnsLookupMuxChangedWithLock(upgradeMux)
				// pre-warm the DoH connections in the background: the tunnel dials park
				// until the window can carry traffic and complete at tunnel-up, so the
				// first lookup rides an already-open connection (see UpgradeMux.WarmDns)
				upgradeMux.WarmDns()
			}
			monitor := multi.Monitor()
			connectionGeneration := self.connectionGeneration
			windowMonitorEvent := func(windowExpandEvent *connect.WindowExpandEvent, providerEvents map[connect.Id]*connect.ProviderEvent, reset bool) {
				var windowStatus *WindowStatus
				changed := false
				current := false
				func() {
					self.windowStatusLock.Lock()
					defer self.windowStatusLock.Unlock()
					windowStatus = toWindowStatus(monitor)
					// the limited window is outside the monitor; read it as of
					// this normal-window change
					windowStatus.LimitedWindowSize = multi.LimitedWindowSize()
					windowStatus.ConnectionGeneration = connectionGeneration
					setWindowStatusDeviceClock(windowStatus, self.platformClock)

					// A monitor callback can already be in flight when a destination
					// replacement unsubscribes and closes its old window. Never let
					// that retired generation overwrite or emit the current status.
					if source := self.windowSource.Load(); source == nil ||
						source.connectionGeneration != connectionGeneration ||
						source.remoteUserNatClient != multi {
						return
					}
					current = true
					tunnelReady.Store(0 < windowStatus.ProviderStateAdded)
					if self.lastWindowStatus == nil || *self.lastWindowStatus != *windowStatus {
						self.lastWindowStatus = windowStatus
						changed = true
					}
				}()
				if current && changed {
					self.windowStatusChanged(windowStatus)
				}
				if current && 0 < windowStatus.ProviderStateAdded {
					self.networkRetryConnected()
				}
				// expand-only events (nil providerEvents) cannot change the
				// connected provider set
				if current && (reset || 0 < len(providerEvents)) {
					self.connectedProviderLocationsChanged()
				}
			}
			self.windowMonitorSub = monitor.AddMonitorEventCallback(windowMonitorEvent)
			if self.settings.EnableTransportDelay {
				// the window takes this generation's samples, from before its
				// first window client publishes one
				self.transportDelay.reset(connectionGeneration, multi)
				self.transportDelayStatsSub = multi.AddTransportDelayStatsCallback(func(stats *connect.TransportDelayStats) {
					self.updateTransportDelayStats(connectionGeneration, multi, stats)
				})
			}
			// }

			self.remoteUserNatClient.SetLocalSecurityBypass(self.routeLocal)

			// the multi client blocks ad/tracker ips and reverse-index
			// hostnames (the backstop under the mux's dns-layer blocking)
			multi.SetBlocker(self.blocker)

			multi.SetBlockActionOverrides(connectBlockActionOverrides(self.blockActionOverrides, self.settings.HostedIncompatible))
			// exclude the resolver endpoints from the override and association logic
			multi.SetBlockActionIgnoreHosts(dnsIgnoreHostValues(self.dnsResolverSettingsWithLock()))
			// re-apply the platform flow-owner resolver so per-app pinning
			// survives reconnects (SetFlowOwnerLookup stores it here for
			// exactly this moment)
			if lookup := pinnedOnlyFlowOwnerLookup(self.flowOwnerLookup, self.flowOwnerPinnedAppIds); lookup != nil {
				applyFlowOwnerLookup(multi, self.tunnelNat, lookup)
			}
			// re-apply the runtime reliability override for the same reason:
			// the override lives on the multi client, and this is a fresh
			// one. Without this a dev override set before connecting never
			// takes effect, and one set while connected dies at the next
			// reconnect -- the "mechanism with no field-observable signal"
			// failure class (SetReliabilitySettings stores it here)
			if self.reliabilitySettings != nil {
				multi.SetReliabilitySettings(self.reliabilitySettings)
			}
			self.blockActionSub = multi.AddBlockActionCallback(self.updateBlockActions)
			self.packetStatsSub = multi.AddPacketStatsCallback(self.updatePacketStats)
			self.contractStatsEventSub = multi.AddContractStatsCallback(self.updateContractStatsEvents)

			if self.provideControlMode == ProvideControlModeAuto {
				provideChanged = self.setProvideModeWithLock(ProvideModePublic)
			}
		} else {
			// a disconnect ends the connection, and its removed providers
			// with it (device_local_removed_providers.go)
			self.storeRemovedProviders(self.forgetRemovedProvidersWithLock())
			// else no specs, not an error. Auto stops providing publicly on
			// disconnect but keeps Network provide, so the device stays a
			// reachable/discoverable peer.
			if self.provideControlMode == ProvideControlModeAuto {
				provideChanged = self.setProvideModeWithLock(ProvideModeNetwork)
			}
		}
		self.updateSendRouteWithLock()
	}()
	if closed {
		return nil, errors.New(localPreferencesClosedMessage)
	}
	// Unique IP asks for the destination's exit, when it changed
	var uniqueExitNotify func()
	if self.uniqueExit != nil {
		uniqueExitNotify = self.uniqueExit.update(uniqueIpWant)
	}

	return func() {
		if uniqueExitNotify != nil {
			uniqueExitNotify()
		}
		if sameTransport {
			if locationChanged {
				self.connectLocationChanged(location)
			}
			return
		}
		if exitFilterNotify != nil {
			exitFilterNotify()
		}
		self.connectLocationChanged(self.GetConnectLocation())
		connectEnabled := self.GetConnectEnabled()
		self.stats.UpdateConnect(connectEnabled)
		self.connectChanged(connectEnabled)
		self.windowStatusChanged(self.GetWindowStatus())
		// the rebuild replaced the mux, and the dns resolver status with it
		self.dnsResolverStatusChanged()
		// the rebuild reset the window; the watch emits the reset levels if
		// they changed
		self.notifyTransportDelay()
		self.providerIdentitiesChanged()
		self.connectedProviderLocationsChanged()
		if contractStatusChanged {
			self.contractStatusChanged(self.GetContractStatus())
		}
		if provideChanged {
			self.provideModeChanged(self.GetProvideMode())
			self.provideChanged(self.GetProvideEnabled())
		}
	}, nil
}

// The window's status as it is now. A listener that reads it while it waits
// for a change is told of every status after this one, also one equal to the
// last the listeners heard (lastWindowStatus).
//
// Never waits on stateLock: a host reads it from its ui thread, and stateLock
// is held across a destination change. While a change runs it reads the new
// connection, with no provider until its window is built.
func (self *DeviceLocal) GetWindowStatus() *WindowStatus {
	self.windowStatusLock.Lock()
	defer self.windowStatusLock.Unlock()
	windowStatus := self.readWindowStatus()
	if self.lastWindowStatus != nil && *self.lastWindowStatus != *windowStatus {
		self.lastWindowStatus = nil
	}
	return windowStatus
}

// The window a device's status is read from. See `DeviceLocal.windowSource`.
type deviceLocalWindowSource struct {
	// nil while the connection has no window
	remoteUserNatClient  connect.UserNatClient
	connectionGeneration int64
}

// must be called with `stateLock`, with the client of the current generation,
// or nil when it has none
func (self *DeviceLocal) updateWindowSourceWithLock(remoteUserNatClient connect.UserNatClient) {
	self.windowSource.Store(&deviceLocalWindowSource{
		remoteUserNatClient:  remoteUserNatClient,
		connectionGeneration: self.connectionGeneration,
	})
}

// The client and its generation are read together, and the client is asked for
// its status with stateLock not held.
func (self *DeviceLocal) readWindowStatus() *WindowStatus {
	var remoteUserNatClient connect.UserNatClient
	var connectionGeneration int64
	if source := self.windowSource.Load(); source != nil {
		remoteUserNatClient = source.remoteUserNatClient
		connectionGeneration = source.connectionGeneration
	}

	var windowStatus *WindowStatus
	switch v := remoteUserNatClient.(type) {
	case *connect.RemoteUserNatClient:
		n := len(v.DestinationIds())
		windowStatus = &WindowStatus{
			TargetSize:         n,
			ProviderStateAdded: n,
			MinSatisfied:       true,
			// fixed destinations bypass discovery, so their category is
			// legacy, which reads as v4-only and dualproto
			ProviderV4OnlyCount: n,
			UdpAvailable:        0 < n,
			// and there is nothing more to come
			Filled: true,
		}
	case *connect.RemoteUserNatMultiClient:
		windowStatus = toWindowStatus(v.Monitor())
		windowStatus.LimitedWindowSize = v.LimitedWindowSize()
	default:
		windowStatus = &WindowStatus{}
	}
	windowStatus.ConnectionGeneration = connectionGeneration
	setWindowStatusDeviceClock(windowStatus, self.platformClock)
	return windowStatus
}

func toWindowStatus(monitor connect.MultiClientMonitor) *WindowStatus {
	windowExpandEvent, providerEvents := monitor.Events()
	windowStatus := &WindowStatus{
		TargetSize:    windowExpandEvent.TargetSize,
		MinSatisfied:  windowExpandEvent.MinSatisfied,
		StallReason:   windowExpandEvent.Reason,
		Failed:        windowExpandEvent.Failed,
		Ipv6Available: windowExpandEvent.Ipv6Available,
		UdpAvailable:  windowExpandEvent.UdpAvailable,
		Filled:        windowExpandEvent.Filled,
		// gomobile has no unsigned integers
		FormGeneration: int64(windowExpandEvent.FormGeneration),
	}
	for _, providerEvent := range providerEvents {
		switch providerEvent.State {
		case connect.ProviderStateInEvaluation:
			windowStatus.ProviderStateInEvaluation += 1
		case connect.ProviderStateEvaluationFailed:
			windowStatus.ProviderStateEvaluationFailed += 1
		case connect.ProviderStateNotAdded:
			windowStatus.ProviderStateNotAdded += 1
		case connect.ProviderStateAdded:
			windowStatus.ProviderStateAdded += 1
			switch ipFamilyValue(providerEvent.IpFamily) {
			case IpFamilyDualstack:
				windowStatus.ProviderDualstackCount += 1
			case IpFamilyV6Only:
				windowStatus.ProviderV6OnlyCount += 1
			default:
				windowStatus.ProviderV4OnlyCount += 1
			}
		case connect.ProviderStateRemoved:
			windowStatus.ProviderStateRemoved += 1
		}
	}
	return windowStatus
}

func (self *DeviceLocal) SetConnectLocation(location *ConnectLocation) {
	_ = self.SetConnectLocationChecked(location)
}

// Reconnect is `SetConnectLocation` for an explicit user action: it rebuilds
// the connection even when `location` is already the installed destination.
// See the `Device` interface.
func (self *DeviceLocal) Reconnect(location *ConnectLocation) {
	_ = self.ReconnectChecked(location)
}

func (self *DeviceLocal) setConnectLocation(location *ConnectLocation, rebuild bool) {
	_ = self.setConnectLocationChecked(location, rebuild)
}

// Never waits on stateLock: a host reads it from its ui thread, and stateLock
// is held across a destination change. While a change runs it reads the
// location being connected to.
func (self *DeviceLocal) GetConnectLocation() *ConnectLocation {
	return cloneConnectLocation(self.connectLocationValue.Load())
}

// must be called with `stateLock`
func (self *DeviceLocal) setConnectLocationWithLock(location *ConnectLocation) {
	self.connectLocation = location
	self.connectLocationValue.Store(location)
}

func (self *DeviceLocal) GetDefaultLocation() *ConnectLocation {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return cloneConnectLocation(self.defaultLocation)
}

func (self *DeviceLocal) SetDefaultLocation(location *ConnectLocation) {
	_ = self.SetDefaultLocationChecked(location)
}

// Applies one value without persistence; Load and checked mutations own the
// storage decision. The returned callback is invoked without preference locks.
func (self *DeviceLocal) applyDefaultLocation(location *ConnectLocation) (func(), error) {
	location = cloneConnectLocation(location)
	changed := false
	closed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || (self.ctx != nil && self.ctx.Err() != nil) {
			closed = true
			return
		}
		if !connectLocationValuesEqual(self.defaultLocation, location) {
			self.defaultLocation = location
			changed = true
		}
	}()
	if closed {
		return nil, errors.New(localPreferencesClosedMessage)
	}
	return func() {
		if changed {
			self.defaultLocationChanged(location)
		}
	}, nil
}

func (self *DeviceLocal) Shuffle() {
	var remoteUserNatClient connect.UserNatClient
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		remoteUserNatClient = self.remoteUserNatClient
	}()

	if remoteUserNatClient != nil {
		remoteUserNatClient.Shuffle()
	}
}

// RemoveConnectedProvider drops the provider from the connection window and
// excludes it from further discovery for the life of this connection. See the
// `Device` interface for the exclusion's lifetime.
func (self *DeviceLocal) RemoveConnectedProvider(clientId *Id) {
	if clientId == nil {
		return
	}
	// a provider removed during a speed check skips the rest of its test
	// (device_local_speed_check.go)
	if self.speedCheck != nil {
		self.speedCheck.skip(clientId.toConnectId())
	}
	// out of this connection for good, a rebuild of it included
	// (device_local_removed_providers.go)
	self.rememberRemovedProvider(clientId.toConnectId())

	var remoteUserNatClient connect.UserNatClient
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		remoteUserNatClient = self.remoteUserNatClient
	}()

	if multi, ok := remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
		// held out of the connected provider locations before the window
		// starts to drop it, so a read between now and its Removed event does
		// not bring the row back (support inbox 10222)
		if self.removedProviders != nil {
			self.removedProviders.hold(clientId.toConnectId(), time.Now())
		}
		if multi.RemoveProvider(clientId.toConnectId()) {
			// the window reaps the canceled client asynchronously; fire now so
			// the ui drops the row immediately rather than on the next event
			self.connectedProviderLocationsChanged()
		} else if self.removedProviders != nil {
			// not in the window: nothing to hide
			self.removedProviders.release(clientId.toConnectId())
		}
	}
}

func (self *DeviceLocal) SendPacket(packet []byte, n int32) bool {
	b := connect.MessagePoolCopy(packet[:n])
	success := self.sendPacket(b)
	if !success {
		MessagePoolReturn(b)
	}
	return success
}

func (self *DeviceLocal) SendPacketNoCopy(packet []byte, n int32) bool {
	return self.sendPacket(packet[:n])
}

// Go embedders hand over a complete pooled burst. The device consumes every
// packet regardless of whether its selected route accepts it.
//
//gomobile:noexport
func (self *DeviceLocal) SendPacketsNoCopy(packets [][]byte) int {
	return self.sendPacketsWithPolicy(packets, false)
}

// SendPacketBatch parses a compact sequence of uint16 length-prefixed packets
// and crosses the Go/native boundary once. Invalid framing is rejected before
// any packet is sent. The return value is the number accepted by the route.
func (self *DeviceLocal) SendPacketBatch(packetBatchBytes []byte) int32 {
	if devicePacketBatchMaxByteCount < len(packetBatchBytes) {
		return 0
	}
	var packetRanges [devicePacketBatchMaxPacketCount][2]int
	packetCount := 0
	offset := 0
	for offset < len(packetBatchBytes) {
		if len(packetBatchBytes)-offset < 2 || devicePacketBatchMaxPacketCount <= packetCount {
			return 0
		}
		packetByteCount := int(binary.BigEndian.Uint16(packetBatchBytes[offset : offset+2]))
		offset += 2
		if packetByteCount == 0 || len(packetBatchBytes)-offset < packetByteCount {
			return 0
		}
		packetRanges[packetCount] = [2]int{offset, offset + packetByteCount}
		packetCount += 1
		offset += packetByteCount
	}
	if packetCount == 0 {
		return 0
	}
	var packetStorage [devicePacketBatchMaxPacketCount][]byte
	packets := packetStorage[:packetCount]
	for packetIndex, packetRange := range packetRanges[:packetCount] {
		packets[packetIndex] = connect.MessagePoolCopy(
			packetBatchBytes[packetRange[0]:packetRange[1]],
		)
	}
	return int32(self.sendPacketsNoCopy(packets))
}

// deviceLocalSendRoute is an immutable snapshot of the routing fields read on
// the per-packet send path. see `DeviceLocal.sendRoute`.
type deviceLocalSendRoute struct {
	remoteUserNatClient connect.UserNatClient
	upgradeMux          *connect.UpgradeMux
	routeLocal          bool
	provider            *deviceLocalProvider
	// the device role's bridge past legacy, which routes each packet before
	// the mux; nil keeps today's route (device_sidecar.go)
	bridge deviceBridge
	// set while the kill switch holds traffic with no window (route local off,
	// no remote client): what a host bypass decides still leaves through the
	// provider's local nat, and every other packet stays held
	heldBypass *connect.SplitBypass
}

// Whether the route's upgrade mux answers DNS questions itself.
func (self *deviceLocalSendRoute) answersDns() bool {
	return self.upgradeMux != nil && self.upgradeMux.AnswersDns()
}

// must be called with `stateLock`
func (self *DeviceLocal) updateSendRouteWithLock() {
	var heldBypass *connect.SplitBypass
	if !self.routeLocal && self.remoteUserNatClient == nil && self.provider != nil {
		heldBypass = self.splitBypass
	}
	self.sendRoute.Store(&deviceLocalSendRoute{
		remoteUserNatClient: self.remoteUserNatClient,
		upgradeMux:          self.upgradeMux,
		routeLocal:          self.routeLocal,
		provider:            self.provider,
		bridge:              self.bridge,
		heldBypass:          heldBypass,
	})
}

func (self *DeviceLocal) sendPacket(packet []byte) bool {
	if self.mobilePacketPressure != nil {
		connect.MessagePoolMarkDeviceTunEgress(packet)
	}
	admitted, ackAdmitted := self.mobilePacketPressure.admitPacket(packet)
	if ackAdmitted {
		self.mobilePacketPressureAckAdmits.Add(1)
	}
	if !admitted {
		self.mobilePacketPressureDropCount.Add(1)
		self.mobilePacketPressureDropBytes.Add(int64(len(packet)))
		if connect.IsTcpAckOnlyPacket(packet) {
			self.mobilePacketPressureAckDrops.Add(1)
		} else {
			self.mobilePacketPressureOtherDrops.Add(1)
		}
		return false
	}
	source := connect.SourceId(self.clientId)

	// read the routing snapshot lock-free; it is rebuilt under `stateLock`
	// whenever the routing fields change
	route := self.sendRoute.Load()

	// the device role's bridge decides first, before the mux, so it claims no
	// bridged :53 or :80 (sidecar §17.5): a link, a reject or its resolver
	// takes the packet on success, a building link refuses it to the caller,
	// and nil leaves it to today's route
	if route.bridge != nil {
		if client := route.bridge.Route(packet); client != nil {
			return client.SendPacket(
				source,
				protocol.ProvideMode_Network,
				packet,
				self.settings.SendTimeout,
			)
		}
	}

	// a new flow's first packet over the rate drops; its sender retries
	if !self.flowOpenerLimiter.admitPacket(packet, route.answersDns()) {
		return false
	}

	if route.upgradeMux != nil {
		// the mux claims DNS/HTTP and forwards everything else to remoteUserNatClient
		self.stats.UpdateRemoteSend(ByteCount(len(packet)))
		return route.upgradeMux.SendPacket(
			source,
			protocol.ProvideMode_Network,
			packet,
			self.settings.SendTimeout,
		)
	} else if route.remoteUserNatClient != nil {
		self.stats.UpdateRemoteSend(ByteCount(len(packet)))
		return route.remoteUserNatClient.SendPacket(
			source,
			protocol.ProvideMode_Network,
			packet,
			self.settings.SendTimeout,
		)
	} else if route.routeLocal {
		var localUserNat *connect.LocalUserNat
		if route.provider != nil {
			localUserNat = route.provider.LocalUserNat()
		}
		if localUserNat != nil {
			// route locally. Use the same send timeout as the remote/mux paths:
			// LocalUserNat assumes a lossless, in-order source and implements no
			// retransmit, so a non-blocking (timeout 0) send that drops on a full
			// channel corrupts the flow's protocol state under backpressure. Blocking
			// up to SendTimeout applies backpressure to the caller instead of dropping.
			success := localUserNat.SendPacket(
				source,
				protocol.ProvideMode_Network,
				packet,
				self.settings.SendTimeout,
			)
			if success {
				self.localFallbackEgressPacketCount.Add(1)
				self.localFallbackEgressByteCount.Add(int64(len(packet)))
			}
			return success
		} else {
			return false
		}
	} else if route.heldBypass != nil {
		return self.sendHeldBypass(route, source, packet)
	} else {
		return false
	}
}

// Sends one packet while the kill switch holds traffic with no window (owner,
// 2026-12-21: the kill switch protects only traffic meant for the tunnel): a
// destination a host bypass decides leaves through the provider's local nat,
// a query for a bypassed name is answered natively, and the rest stays held.
// Takes the packet on success only, like the local nat.
func (self *DeviceLocal) sendHeldBypass(route *deviceLocalSendRoute, source connect.TransferPath, packet []byte) bool {
	switch route.heldBypass.ClassifyHeld(source, protocol.ProvideMode_Network, packet, self.receive) {
	case connect.SplitBypassHeldLocal:
		localUserNat := route.provider.LocalUserNat()
		if localUserNat == nil {
			return false
		}
		success := localUserNat.SendPacket(
			source,
			protocol.ProvideMode_Network,
			packet,
			self.settings.SendTimeout,
		)
		if success {
			self.localFallbackEgressPacketCount.Add(1)
			self.localFallbackEgressByteCount.Add(int64(len(packet)))
		}
		return success
	default:
		// held, or a query the bypass answers: the caller keeps the packet
		return false
	}
}

// The batch send owns every pooled packet on entry. Accepted packets transfer
// to the route; rejected packets are returned here. One immutable route and
// one stats update cover the whole burst.
func (self *DeviceLocal) sendPacketsNoCopy(packets [][]byte) int {
	return self.sendPacketsWithPolicy(packets, true)
}

// Takes every pooled original. Native packet readers use the optional remote
// ready-only capability; generic Go senders and local protocol owners still wait
// within SendTimeout. No refused original is retained behind the native reader.
func (self *DeviceLocal) sendPacketsWithPolicy(packets [][]byte, nativeIngress bool) int {
	return self.sendPacketsWithRoutePolicy(packets, nativeIngress, false)
}

// Takes every pooled original, like sendPacketsWithPolicy. A tunnel-only send
// leaves only through the remote route, the upgrade mux or the remote user nat
// client: with neither in the route snapshot the burst is returned to the pool
// and counted, and the local user nat never carries it, so a route that turns
// local under an open connection drops its packets rather than sending them
// outside the tunnel.
func (self *DeviceLocal) sendPacketsWithRoutePolicy(packets [][]byte, nativeIngress bool, tunnelOnly bool) int {
	if len(packets) == 0 {
		return 0
	}
	if self.mobilePacketPressure != nil {
		for _, packet := range packets {
			connect.MessagePoolMarkDeviceTunEgress(packet)
		}
	}
	admittedPacketCount, ackAdmittedPacketCount :=
		self.mobilePacketPressure.admitOwnedPacketBatch(packets)
	if 0 < ackAdmittedPacketCount {
		self.mobilePacketPressureAckAdmits.Add(int64(ackAdmittedPacketCount))
	}
	if admittedPacketCount < len(packets) {
		dropByteCount := int64(0)
		ackDropCount := int64(0)
		for _, packet := range packets[admittedPacketCount:] {
			dropByteCount += int64(len(packet))
			if connect.IsTcpAckOnlyPacket(packet) {
				ackDropCount++
			}
			connect.MessagePoolReturn(packet)
		}
		dropCount := int64(len(packets) - admittedPacketCount)
		self.mobilePacketPressureDropCount.Add(dropCount)
		self.mobilePacketPressureDropBytes.Add(dropByteCount)
		self.mobilePacketPressureAckDrops.Add(ackDropCount)
		self.mobilePacketPressureOtherDrops.Add(dropCount - ackDropCount)
		packets = packets[:admittedPacketCount]
	}
	if len(packets) == 0 {
		return 0
	}
	route := self.sendRoute.Load()
	// a tunnel-only send leaves only by the remote route, so the bridge, which
	// is neither that nor the local nat, never takes one
	if route.bridge != nil && !tunnelOnly {
		return self.sendPacketsWithBridge(route, packets, nativeIngress)
	}
	return self.sendPacketsOnRoute(route, packets, nativeIngress, tunnelOnly)
}

// Today's route for a burst: the mux, the multi client or the local NAT, with
// one stats update for the burst. Takes every packet. A tunnel-only burst with
// no remote route is returned to the pool and counted, as
// sendPacketsWithRoutePolicy says.
func (self *DeviceLocal) sendPacketsOnRoute(route *deviceLocalSendRoute, packets [][]byte, nativeIngress bool, tunnelOnly bool) int {
	if tunnelOnly && route.upgradeMux == nil && route.remoteUserNatClient == nil {
		for _, packet := range packets {
			connect.MessagePoolReturn(packet)
		}
		self.tunnelOnlyDropPacketCount.Add(int64(len(packets)))
		return 0
	}
	// new flows' first packets over the rate are returned to the pool, before
	// any route sets up work for them; their senders retry
	packets = self.flowOpenerLimiter.admitOwnedPacketBatch(packets, route.answersDns())
	if len(packets) == 0 {
		return 0
	}
	packetByteCount := 0
	for _, packet := range packets {
		packetByteCount += len(packet)
	}
	if route.upgradeMux != nil || route.remoteUserNatClient != nil {
		self.stats.UpdateRemoteSend(ByteCount(packetByteCount))
	}
	source := connect.SourceId(self.clientId)
	if route.upgradeMux != nil {
		if nativeIngress {
			return route.upgradeMux.SendNativePacketBatch(source, protocol.ProvideMode_Network, packets, self.settings.SendTimeout)
		}
		return route.upgradeMux.SendPacketBatch(
			source,
			protocol.ProvideMode_Network,
			packets,
			self.settings.SendTimeout,
		)
	}
	if route.remoteUserNatClient != nil {
		if nativeIngress {
			if nativeClient, ok := route.remoteUserNatClient.(connect.UserNatNativeBatchClient); ok {
				return nativeClient.SendNativePacketBatch(source, protocol.ProvideMode_Network, packets, self.settings.SendTimeout)
			}
		}
		if batchClient, ok := route.remoteUserNatClient.(connect.UserNatBatchClient); ok {
			return batchClient.SendPacketBatch(
				source,
				protocol.ProvideMode_Network,
				packets,
				self.settings.SendTimeout,
			)
		}
	}
	if !tunnelOnly && route.heldBypass != nil {
		// the kill switch holds traffic with no window: only what a host
		// bypass decides leaves (sendHeldBypass)
		sentPacketCount := 0
		for _, packet := range packets {
			if self.sendHeldBypass(route, source, packet) {
				sentPacketCount += 1
			} else {
				connect.MessagePoolReturn(packet)
			}
		}
		return sentPacketCount
	}
	if !tunnelOnly && route.routeLocal && route.provider != nil {
		if localUserNat := route.provider.LocalUserNat(); localUserNat != nil {
			sentPacketCount := localUserNat.SendPacketBatch(
				source,
				protocol.ProvideMode_Network,
				packets,
				self.settings.SendTimeout,
			)
			self.localFallbackEgressPacketCount.Add(int64(sentPacketCount))
			if sentPacketCount != len(packets) {
				// LocalUserNat consumes every root and reports an accepted prefix.
				// The caller still owns these slice headers; only their lengths
				// are read after transfer, never the pooled packet bytes.
				packetByteCount = 0
				for _, packet := range packets[:sentPacketCount] {
					packetByteCount += len(packet)
				}
			}
			self.localFallbackEgressByteCount.Add(int64(packetByteCount))
			return sentPacketCount
		}
	}

	// Compatibility fallback for a custom UserNatClient that implements only
	// the original singular send contract. Production routes implement the
	// batch capability above.
	sentPacketCount := 0
	for _, packet := range packets {
		sent := false
		switch {
		case route.remoteUserNatClient != nil:
			sent = route.remoteUserNatClient.SendPacket(
				source,
				protocol.ProvideMode_Network,
				packet,
				self.settings.SendTimeout,
			)
		}
		if sent {
			sentPacketCount += 1
		} else {
			connect.MessagePoolReturn(packet)
		}
	}
	return sentPacketCount
}

// Registers one final native device-TUN injector. The callback is inline and
// borrowed; it may perform the synchronous final injection but must not wait
// on unrelated work or send back through the shared receive path.
func (self *DeviceLocal) AddReceivePacket(receivePacket ReceivePacket) Sub {
	receive := func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
		packetStorage := [1][]byte{packet}
		packetBatch := PacketBatch{packets: packetStorage[:]}
		ipVersion := packetBatch.IpVersion(0)
		ipProtocol := packetBatch.IpProtocol(0)
		if ipPath != nil {
			ipVersion = ipPath.Version
			switch ipPath.Protocol {
			case connect.IpProtocolUdp:
				ipProtocol = IpProtocolUdp
			case connect.IpProtocolTcp:
				ipProtocol = IpProtocolTcp
			default:
				ipProtocol = IpProtocolUnknown
			}
		}

		receivePacket.ReceivePacket(ipVersion, ipProtocol, packet)
	}
	callbackId := self.receiveCallbacks.Add(receive)
	return newSub(func() {
		self.receiveCallbacks.Remove(callbackId)
	})
}

// A mobile final-injection callback receives one borrowed packet object per
// upstream burst under the same narrow synchronous device-TUN contract.
func (self *DeviceLocal) AddReceivePackets(receivePackets ReceivePackets) Sub {
	receive := func(
		source connect.TransferPath,
		provideMode protocol.ProvideMode,
		ipPath *connect.IpPath,
		packets [][]byte,
	) {
		receivePackets.ReceivePackets(&PacketBatch{packets: packets})
	}
	callbackId := self.receivePacketsCallbacks.Add(receive)
	return newSub(func() {
		self.receivePacketsCallbacks.Remove(callbackId)
	})
}

// A native final-injection callback receives the whole borrowed burst in
// compact framing under the same narrow synchronous device-TUN contract.
func (self *DeviceLocal) AddReceivePacketBatch(receivePacketBatch ReceivePacketBatch) Sub {
	callbackId := self.receivePacketBatchCallbacks.Add(receivePacketBatch.ReceivePacketBatch)
	return newSub(func() {
		self.receivePacketBatchCallbacks.Remove(callbackId)
	})
}

//gomobile:noexport
func (self *DeviceLocal) AddReceivePacketCallback(callback func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte)) func() {
	callbackId := self.receiveCallbacks.Add(callback)
	return func() {
		self.receiveCallbacks.Remove(callbackId)
	}
}

// Internal adapters avoid constructing a mobile PacketBatch wrapper.
//
//gomobile:noexport
func (self *DeviceLocal) AddReceivePacketsCallback(callback connect.ReceivePacketsFunction) func() {
	callbackId := self.receivePacketsCallbacks.Add(callback)
	return func() {
		self.receivePacketsCallbacks.Remove(callbackId)
	}
}

func (self *DeviceLocal) Cancel() {
	self.cancel()
}

func (self *DeviceLocal) Close() {
	self.closeOnce.Do(self.close)
	self.lifecycleJoinOnce.Do(func() {
		go func() {
			self.sockets.closeAndWait()
			self.tunnelOnlySockets.closeAndWait()
			if self.authPublication != nil {
				<-self.authPublication.Done()
			}
			self.waitLifecycleWorkers()
			self.windowIdentityStoreGenerations.close()
			self.releaseTrafficState()
			// Every provider/window encryption worker has joined before the
			// pin array and serialization owner surrender their root claim.
			self.peerKeyPinStore.Close()
			if self.ownsApi {
				_ = self.api.CloseAndWait(context.Background())
			}
			if self.ownsClientStrategy {
				self.clientStrategy.Close()
			}
			close(self.lifecycleDone)
		}()
	})
}

// Joins the device's lifecycle workers: those of lifecycleWorkers, then the
// memory sampler and the blocker updater, which end with the device's context
// and are joined on their own done channels, at the join, rather than through
// a goroutine each that waited on them for the device's life.
func (self *DeviceLocal) waitLifecycleWorkers() {
	self.lifecycleWorkers.Wait()
	if self.memorySamplerDone != nil {
		<-self.memorySamplerDone
	}
	if self.blockerUpdater != nil {
		<-self.blockerUpdater.Done()
	}
}

// Gives back what the device holds for the traffic it carried, once the
// workers that fill and read it have joined: the tunnel nat's flows and their
// tables, the traffic windows, and the update the blocker applied. Nothing
// reads any of it after the close (an app's screens read their view
// controllers' own copies, and the device rpc has ended), and an app can
// reference a closed device long after it has replaced it.
func (self *DeviceLocal) releaseTrafficState() {
	self.tunnelNat.Close()
	self.releaseTrafficWindows()
	self.blockerUpdater.ReleaseUpdate()
}

// WaitForClose gives mobile owners a bounded join after Close. A timeout is a
// failed lifecycle boundary: callers must not treat it as proof that delayed
// persistence or callbacks have stopped.
func (self *DeviceLocal) WaitForClose(timeoutMilliseconds int64) bool {
	if timeoutMilliseconds <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(
		context.Background(),
		time.Duration(timeoutMilliseconds)*time.Millisecond,
	)
	defer cancel()
	return self.CloseAndWait(ctx) == nil
}

// Joins the independently owned API session after callback-safe device
// cancellation. Hosted owners use this before replacing or releasing a device;
// callbacks running on the API refresh worker or internal mux pump must use
// Close and leave the join to an independent owner.
//
//gomobile:noexport
func (self *DeviceLocal) CloseAndWait(ctx context.Context) error {
	self.Close()
	select {
	case <-self.lifecycleDone:
		return nil
	default:
	}
	select {
	case <-self.lifecycleDone:
		return nil
	case <-ctx.Done():
		select {
		case <-self.lifecycleDone:
			return nil
		default:
			return ctx.Err()
		}
	}
}

func (self *DeviceLocal) close() {
	if self.platformClockSkewUnsub != nil {
		self.platformClockSkewUnsub()
	}
	if self.networkRetry != nil {
		self.networkRetry.close()
	}
	// The strategy's API work is no longer this device's: its answers no longer
	// read into the device's ledger, and what its requests in flight hold
	// leaves it now, for the next device's (connect
	// net_http_api_ledger_handover.go). Those that are this device's end with
	// its context; the space's own, and those the platform needs, go on.
	if dial := self.transferMemory.dialBudget(); dial != nil && self.clientStrategy != nil {
		self.clientStrategy.ReleaseResponseBodyBudget(dial)
	}
	if backstop := self.transferMemory.memoryBackstop(); backstop != nil && self.clientStrategy != nil {
		self.clientStrategy.ReleaseMemoryBackstop(backstop)
	}
	self.flowOpenerLimiter.close()
	// the space's policy no longer follows this device
	if !self.settings.HostedIncompatible {
		self.networkSpace.removeDevicePostQuantumEncryption(self)
	}
	// before any device lock: the unbind may wait on a release answer being
	// applied
	if self.extenderReleaseUnbind != nil {
		self.extenderReleaseUnbind()
	}
	if self.authPublication != nil {
		self.authPublication.Close()
	}
	if !self.ownsApi && self.authPublication != nil {
		if self.networkSpace.asyncLocalState != nil {
			self.networkSpace.asyncLocalState.localState.closeDeviceAuthOwner(self.authPublication)
		}
		self.api.closeDeviceOwner(self.authPublication)
	}
	// Controllers can hold device listeners and window monitor callbacks.
	// Release them before taking the device state lock so their transitive
	// Close methods can safely call back into the device.
	self.viewControllerManager.Close()

	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.closed = true
	self.cancel()
	if self.splitBypass != nil {
		splitBypass := self.splitBypass
		splitBypass.Close()
		self.startLifecycleWorkerWithLock(func() {
			_ = splitBypass.CloseAndWait(context.Background())
		})
	}

	// return the address to the pool only when it was drawn from it (i.e. the
	// experimental random 10.x address was not used); mirrors the allocation in
	// newDeviceLocalWithOverrides so a non-pool address never pollutes the free list.
	if !self.settings.UseExperimentalTunnelAddress {
		connect.ReturnLocalIpv4Address(self.tunnelLocalAddress)
	}

	if self.providerContractStatsEventSub != nil {
		self.providerContractStatsEventSub()
		self.providerContractStatsEventSub = nil
	}
	if self.provider != nil {
		provider := self.provider
		self.subprotocols.attach(nil)
		// the close also takes the provider's attestor off the space, so
		// nothing attests in its name once it is gone; the join closes its
		// reporter
		provider.Close()
		self.provider = nil
		self.currentProvider.Store(nil)
		self.startLifecycleWorkerWithLock(func() {
			_ = provider.CloseAndWait(context.Background())
		})
	}

	if self.contractStatusSub != nil {
		self.contractStatusSub()
		self.contractStatusSub = nil
	}
	if self.windowMonitorSub != nil {
		self.windowMonitorSub()
		self.windowMonitorSub = nil
	}
	if self.transportDelayStatsSub != nil {
		self.transportDelayStatsSub()
		self.transportDelayStatsSub = nil
	}
	self.transportDelay.reset(self.connectionGeneration, nil)
	// the send route lets go of the device role's bridge below, and its owner
	// ends it on a lifecycle worker, since ending it waits for the bridge's run,
	// which may be in a change callback waiting for this lock
	self.bridge = nil
	self.bridgeZone = nil
	self.bridgeRoutes = nil
	if self.bridgeOwner != nil {
		self.startLifecycleWorkerWithLock(self.bridgeOwner.close)
	}
	// the connect window takes no transport from here on; the join waits out
	// its transport watchers
	self.transportConnect.close()
	self.startLifecycleWorkerWithLock(self.transportConnect.wait)
	self.closeUpgradeMuxWithLock()
	self.closeRemoteUserNatClientWithLock()
	self.updateSendRouteWithLock()
	// self.localUserNat.RemoveReceivePacketCallback(self.receive)
	if self.localUserNatSub != nil {
		self.localUserNatSub()
		self.localUserNatSub = nil
	}
	self.closeRemoteUserNatProviderWithLock()

	// self.localUserNat.Close()

	if self.deviceLocalRpcManager != nil {
		deviceLocalRpcManager := self.deviceLocalRpcManager
		deviceLocalRpcManager.Close()
		self.deviceLocalRpcManager = nil
		self.startLifecycleWorkerWithLock(func() {
			_ = deviceLocalRpcManager.CloseAndWait(context.Background())
		})
	}
	if self.securityPolicyMonitor != nil {
		securityPolicyMonitor := self.securityPolicyMonitor
		securityPolicyMonitor.Close()
		self.securityPolicyMonitor = nil
		self.startLifecycleWorkerWithLock(func() {
			_ = securityPolicyMonitor.CloseAndWait(context.Background())
		})
	}

	if self.apiJwtRefreshSub != nil {
		self.apiJwtRefreshSub.Close()
		self.apiJwtRefreshSub = nil
	}
	if self.apiAuthLogoutSub != nil {
		self.apiAuthLogoutSub.Close()
		self.apiAuthLogoutSub = nil
	}

	if self.ownsApi {
		self.api.Close()
	} else if self.authPublication == nil {
		self.api.clearByJwt(self.byJwt)
	}
}

func (self *DeviceLocal) GetDone() bool {
	select {
	case <-self.ctx.Done():
		return true
	default:
		return false
	}
}

// SetRpcServer starts (or restarts) the rpc server listening on hostPort
// (e.g. "127.0.0.1:12042"), presenting the certificate/key in serverPem and,
// when clientCertPem is non-empty, requiring and pinning that client
// certificate for mTLS. An empty serverPem listens unencrypted. Apps call this
// after constructing the device with the per-session server key material and
// client certificate received from the remote.
func (self *DeviceLocal) SetRpcServer(serverPem string, clientCertPem string, hostPort string) error {
	if self.hostedIncompatibleGuarded("SetRpcServer") {
		return nil
	}
	address, err := parseDeviceRemoteAddress(hostPort)
	if err != nil {
		return err
	}

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return fmt.Errorf("device local is closed")
	}

	// idempotent: if the listener config is unchanged, do not rebind (which would
	// drop live connections and force the remote to resync). re-applying the same
	// server must be a no-op.
	if self.deviceLocalRpcManager != nil &&
		self.rpcHostPort == hostPort &&
		self.rpcServerPem == serverPem &&
		self.rpcClientCertPem == clientCertPem {
		return nil
	}

	self.log.Infof("[dlrpc]set rpc server %s (tls=%t mtls=%t)", address.HostPort(), len(serverPem) != 0, len(clientCertPem) != 0)

	settings := newDeviceLocalRpcSettings(self)
	settings.Address = address
	listener := NewWebsocketDeviceRpcListener(address, serverPem, clientCertPem, settings)

	// closing the old manager synchronously releases the previous listener's
	// port before the new listener binds (which may be the same port)
	if self.deviceLocalRpcManager != nil {
		deviceLocalRpcManager := self.deviceLocalRpcManager
		deviceLocalRpcManager.Close()
		self.startLifecycleWorkerWithLock(func() {
			_ = deviceLocalRpcManager.CloseAndWait(context.Background())
		})
	}
	self.deviceLocalRpcManager = newDeviceLocalRpcManager(self.ctx, self, settings, listener)
	self.rpcHostPort = hostPort
	self.rpcServerPem = serverPem
	self.rpcClientCertPem = clientCertPem
	return nil
}

// CloseRpcServer stops the rpc server SetRpcServer started and leaves the
// device running. The listener's port is released before this returns, so no
// remote can reach the device until a later SetRpcServer starts a new server.
// For a host that keeps one device across sessions and serves the rpc only
// while a session runs. A no-op without a server and after Close.
func (self *DeviceLocal) CloseRpcServer() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.deviceLocalRpcManager == nil {
		return
	}

	self.log.Infof("[dlrpc]close rpc server %s", self.rpcHostPort)

	deviceLocalRpcManager := self.deviceLocalRpcManager
	// closing synchronously releases the listener's port
	deviceLocalRpcManager.Close()
	self.deviceLocalRpcManager = nil
	self.startLifecycleWorkerWithLock(func() {
		_ = deviceLocalRpcManager.CloseAndWait(context.Background())
	})
	self.rpcHostPort = ""
	self.rpcServerPem = ""
	self.rpcClientCertPem = ""
}

// StartHostedRpc runs the rpc over a custom listener (rather than binding a
// localhost websocket server) and marks every rpc session as
// hosted-incompatible, so the remote cannot change route local or provide
// settings. deviceGeneration identifies this DeviceLocal instance; the host
// stamps a fresh value each time it recreates the device, so a DeviceRemote
// can detect the recreate across reconnects. Used by the platform proxy host,
// where the resident bridge feeds the listener.
func (self *DeviceLocal) StartHostedRpc(listener DeviceRpcListener, deviceGeneration string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return
	}

	settings := newDeviceLocalRpcSettings(self)
	settings.DisableHostedIncompatible = true
	settings.DeviceGeneration = deviceGeneration
	if hostedListener, ok := listener.(*HostedDeviceRpcListener); ok {
		// the muxes the hosted listener builds share the server's queue budgets
		hostedListener.setDeviceQueueBudgets(settings.muxDeviceSendBytes, settings.muxDeviceReceiveBytes)
	}

	if self.deviceLocalRpcManager != nil {
		deviceLocalRpcManager := self.deviceLocalRpcManager
		deviceLocalRpcManager.Close()
		self.startLifecycleWorkerWithLock(func() {
			_ = deviceLocalRpcManager.CloseAndWait(context.Background())
		})
	}
	// see the companion convention note in device_rpc_transport.go
	self.deviceLocalRpcManager = newDeviceLocalRpcManager(self.ctx, self, settings, listener.(deviceRpcListener))
}

// Sentinel for a jwt with NO client_id claim at all (a network member jwt).
// Callers that accept a network jwt (NewPlatformDeviceRemote) treat exactly
// this case as non-fatal; a PRESENT-but-malformed claim still fails loudly.
var errByJwtNoClientId = fmt.Errorf("byJwt does not contain claim client_id")

func parseByJwtClientId(byJwt string) (connect.Id, error) {
	claims := gojwt.MapClaims{}
	gojwt.NewParser().ParseUnverified(byJwt, claims)

	jwtClientId, ok := claims["client_id"]
	if !ok {
		return connect.Id{}, errByJwtNoClientId
	}
	switch v := jwtClientId.(type) {
	case string:
		return connect.ParseId(v)
	default:
		return connect.Id{}, fmt.Errorf("byJwt have invalid type for client_id: %T", v)
	}
}

/*
type WindowEvents struct {
	windowExpandEvent *connect.WindowExpandEvent
	providerEvents    map[connect.Id]*connect.ProviderEvent
}

func newWindowEvents(
	windowExpandEvent *connect.WindowExpandEvent,
	providerEvents map[connect.Id]*connect.ProviderEvent,
) *WindowEvents {
	return &WindowEvents{
		windowExpandEvent: windowExpandEvent,
		providerEvents:    providerEvents,
	}
}

func (self *WindowEvents) CurrentSize() int {
	count := 0
	for _, providerEvent := range self.providerEvents {
		if providerEvent.State.IsActive() {
			count += 1
		}
	}
	return count
}

func (self *WindowEvents) TargetSize() int {
	return self.windowExpandEvent.TargetSize
}

func (self *WindowEvents) InEvaluationClientCount() int {
	count := 0
	for _, providerEvent := range self.providerEvents {
		if providerEvent.State == connect.ProviderStateInEvaluation {
			count += 1
		}
	}
	return count
}

func (self *WindowEvents) AddedClientCount() int {
	count := 0
	for _, providerEvent := range self.providerEvents {
		if providerEvent.State == connect.ProviderStateAdded {
			count += 1
		}
	}
	return count
}

func (self *WindowEvents) NotAddedClientCount() int {
	count := 0
	for _, providerEvent := range self.providerEvents {
		if providerEvent.State == connect.ProviderStateNotAdded {
			count += 1
		}
	}
	return count
}

func (self *WindowEvents) EvaluationFailedClientCount() int {
	count := 0
	for _, providerEvent := range self.providerEvents {
		if providerEvent.State == connect.ProviderStateEvaluationFailed {
			count += 1
		}
	}
	return count
}
*/

// privacy block

// must be called with `stateLock`. tears down the client event subscriptions
// and folds the client's final packet counters into the device accumulators
// before closing it. the contracts die with the client
func (self *DeviceLocal) startLifecycleWorkerWithLock(work func()) {
	self.lifecycleWorkers.Add(1)
	go connect.HandleError(func() {
		defer self.lifecycleWorkers.Done()
		work()
	})
}

// Advances the provider-generation token without allowing zero, which is the
// uninitialized value in delayed callback fixtures.
func (self *DeviceLocal) nextRemoteUserNatProviderGenerationWithLock() uint64 {
	for {
		self.remoteUserNatProviderGeneration += 1
		if self.remoteUserNatProviderGeneration != 0 {
			return self.remoteUserNatProviderGeneration
		}
	}
}

// Builds the provider egress path for the current Client and current explicit
// provide intent. A saturation join owns the nil interval and must finish
// before this helper creates a replacement generation.
func (self *DeviceLocal) ensureRemoteUserNatProviderWithLock() error {
	if self.closed || self.provideMode == ProvideModeNone ||
		self.remoteUserNatProviderRotationPending ||
		self.remoteUserNatProvider != nil {
		return nil
	}
	client := self.providerClient()
	if client == nil {
		return nil
	}
	var capacityNotify <-chan struct{}
	if self.transferMemory != nil {
		capacityNotify = self.transferMemory.nat.CapacityNotify()
	}
	_, _, _, providerShareByteCount := deviceMemoryShares(self.settings)
	if self.remoteUserNatProviderLocalUserNat == nil {
		localUserNatSettings := providerLocalUserNatSettingsForProfile(
			providerShareByteCount,
			self.settings.MemoryTargetByteCount,
			mobileRuntime() || self.transferMemory != nil,
			self.log,
			self.settings.ProviderDialContextSettings,
		)
		// the exit leaves through the space's proxy, when it has one
		applyProviderExitEgress(localUserNatSettings, self.networkSpace, self.settings.ProviderDialContextSettings)
		if self.transferMemory != nil {
			localUserNatSettings.MemoryBudget = self.transferMemory.nat
			localUserNatSettings.FlowMemoryBudget = self.transferMemory.natFlows
		}
		// the held device role's hook, decided from its first flow; this NAT
		// alone takes it, never the fallback NAT built from the same settings,
		// which carries this device's own route-local flows
		// (device_sidecar_exit.go)
		localUserNatSettings.EgressHook = deviceBridgeExitHook(self.bridge)
		localUserNat, err := connect.TryNewLocalUserNat(
			client.Ctx(),
			self.clientId.String(),
			localUserNatSettings,
		)
		if err != nil {
			if errors.Is(err, connect.ErrNatMemoryBudget) {
				self.waitRemoteUserNatProviderMemoryWithLock(capacityNotify)
			}
			return err
		}
		self.remoteUserNatProviderLocalUserNat = localUserNat
		self.remoteUserNatProviderEgressBridge = self.bridge
	}
	providerSettings := connect.DefaultRemoteUserNatProviderSettingsWithMemoryTarget(
		providerShareByteCount,
	)
	if self.providerSecurityPolicyGenerator != nil {
		providerSettings.SecurityPolicyGenerator = self.providerSecurityPolicyGenerator
	}
	// the owner's sharing speed, whose rate changes reach this provider in
	// place (device_local_provide_share.go)
	if self.provideShare != nil {
		providerSettings.ShareLimiter = self.provideShare.limiter
	}
	generation := self.nextRemoteUserNatProviderGenerationWithLock()
	providerSettings.SourceLifecycleSaturated = func() {
		self.remoteUserNatProviderSourceLifecycleSaturated(generation)
	}
	var provider *connect.RemoteUserNatProvider
	var packetStatsSub func()
	var err error
	packetStatsCallback := func(provider *connect.RemoteUserNatProvider, packetStats *connect.PacketStats) {
		if self.beforeRemoteUserNatProviderPacketStatsForTest != nil {
			self.beforeRemoteUserNatProviderPacketStatsForTest()
		}
		self.updateProviderPacketStatsForGeneration(provider, generation, packetStats)
	}
	if self.newRemoteUserNatProviderForTest != nil {
		provider = self.newRemoteUserNatProviderForTest(client, self.remoteUserNatProviderLocalUserNat, providerSettings)
		if provider == nil {
			err = connect.ErrNatMemoryBudget
		} else {
			packetStatsSub, err = provider.TryAddPacketStatsCallback(func(stats *connect.PacketStats) { packetStatsCallback(provider, stats) })
			if err != nil {
				self.startLifecycleWorkerWithLock(provider.Close)
			}
		}
	} else {
		provider, packetStatsSub, err = connect.TryNewRemoteUserNatProviderWithPacketStats(client, self.remoteUserNatProviderLocalUserNat, providerSettings, packetStatsCallback)
	}
	if err != nil {
		if errors.Is(err, connect.ErrNatMemoryBudget) {
			self.waitRemoteUserNatProviderMemoryWithLock(capacityNotify)
		} else {
			// Permanent policy/configuration refusal cannot use this NAT and
			// must not strand its fixed claim or keep a capacity retry alive.
			localUserNat := self.remoteUserNatProviderLocalUserNat
			self.remoteUserNatProviderLocalUserNat = nil
			self.remoteUserNatProviderEgressBridge = nil
			if localUserNat != nil {
				localUserNat.Close()
				self.startLifecycleWorkerWithLock(func() { _ = localUserNat.CloseAndWait(context.Background()) })
			}
			if self.log != nil {
				self.log.Errorf("[device] provider construction refused: %v", err)
			}
		}
		return err
	}
	self.remoteUserNatProvider = provider
	self.provideEnabled.Store(true)
	self.providerPacketStatsSub = packetStatsSub
	return nil
}

// One worker retries both NAT and provider-graph admission. Capture notify
// before either attempt; a permanent policy error never starts/spins a retry.
func (self *DeviceLocal) waitRemoteUserNatProviderMemoryWithLock(capacityNotify <-chan struct{}) {
	if capacityNotify == nil || self.remoteUserNatProviderMemoryWaitDone != nil {
		return
	}
	workerDone := make(chan struct{})
	self.remoteUserNatProviderMemoryWaitDone = workerDone
	self.lifecycleWorkers.Add(1)
	go func() {
		defer self.lifecycleWorkers.Done()
		defer close(workerDone)
		for {
			select {
			case <-self.ctx.Done():
				self.stateLock.Lock()
				self.remoteUserNatProviderMemoryWaitDone = nil
				self.stateLock.Unlock()
				return
			case <-capacityNotify:
			}
			self.stateLock.Lock()
			capacityNotify = self.transferMemory.nat.CapacityNotify()
			err := self.ensureRemoteUserNatProviderWithLock()
			done := self.closed || self.provideMode == ProvideModeNone ||
				self.remoteUserNatProvider != nil || self.remoteUserNatProviderRotationPending ||
				(err != nil && !errors.Is(err, connect.ErrNatMemoryBudget))
			if done {
				self.remoteUserNatProviderMemoryWaitDone = nil
			}
			self.stateLock.Unlock()
			if done {
				return
			}
		}
	}()
}

// Schedules a generation-wide reset after the exact Connect source bound is
// exhausted. The callback performs only a token check, atomic detach, and one
// lifecycle-worker admission; it never joins the provider's status worker.
func (self *DeviceLocal) remoteUserNatProviderSourceLifecycleSaturated(
	generation uint64,
) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.provideMode == ProvideModeNone ||
		self.remoteUserNatProviderRotationPending ||
		self.remoteUserNatProvider == nil ||
		self.remoteUserNatProviderGeneration != generation {
		return
	}

	provider := self.remoteUserNatProvider
	localUserNat := self.remoteUserNatProviderLocalUserNat
	self.remoteUserNatProvider = nil
	self.provideEnabled.Store(false)
	self.remoteUserNatProviderLocalUserNat = nil
	self.remoteUserNatProviderEgressBridge = nil
	if self.providerPacketStatsSub != nil {
		self.providerPacketStatsSub()
		self.providerPacketStatsSub = nil
	}
	self.retiringRemoteUserNatProvider = provider
	self.remoteUserNatProviderRotationPending = true
	self.remoteUserNatProviderRotationGeneration = generation

	self.startLifecycleWorkerWithLock(func() {
		if self.log != nil {
			self.log.Infof("[device]provider part replaced: too many gone clients not cleaned up yet\n")
		}
		if self.beforeRemoteUserNatProviderRotationJoinForTest != nil {
			self.beforeRemoteUserNatProviderRotationJoinForTest()
		}
		provider.Close()
		if localUserNat != nil {
			localUserNat.Close()
			_ = localUserNat.CloseAndWait(context.Background())
		}
		finalPacketStats := provider.PacketStats()
		if self.remoteUserNatProviderFinalPacketStatsForTest != nil {
			finalPacketStats = self.remoteUserNatProviderFinalPacketStatsForTest(provider)
		}

		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.retiringRemoteUserNatProvider == provider {
			addConnectPacketStats(&self.providerPacketStatsBase, finalPacketStats)
			self.retiringRemoteUserNatProvider = nil
		}
		if !self.remoteUserNatProviderRotationPending ||
			self.remoteUserNatProviderRotationGeneration != generation {
			return
		}
		self.remoteUserNatProviderRotationPending = false
		self.remoteUserNatProviderRotationGeneration = 0
		// Resolve the Client only now. A legitimate owner replacement during
		// the join must recover against current state, not the retired Client.
		self.ensureRemoteUserNatProviderWithLock()
	})
}

// Detaches the provider egress path before asynchronously joining both NAT
// layers. The caller holds stateLock, so Close cannot start its Wait first.
func (self *DeviceLocal) closeRemoteUserNatProviderWithLock() {
	if self.remoteUserNatProvider != nil {
		self.nextRemoteUserNatProviderGenerationWithLock()
	}
	localUserNat := self.remoteUserNatProviderLocalUserNat
	self.remoteUserNatProviderLocalUserNat = nil
	self.remoteUserNatProviderEgressBridge = nil
	provider := self.remoteUserNatProvider
	self.remoteUserNatProvider = nil
	self.provideEnabled.Store(false)
	if self.providerPacketStatsSub != nil {
		self.providerPacketStatsSub()
		self.providerPacketStatsSub = nil
	}
	if localUserNat != nil {
		localUserNat.Close()
	}
	if provider != nil || localUserNat != nil {
		self.startLifecycleWorkerWithLock(func() {
			// A captured stats callback may already be waiting for stateLock.
			// Detach above makes it inert; never join it while holding that lock.
			if provider != nil {
				provider.Close()
			}
			if localUserNat != nil {
				_ = localUserNat.CloseAndWait(context.Background())
			}
			if provider != nil {
				finalPacketStats := provider.PacketStats()
				if self.remoteUserNatProviderCloseFinalStatsForTest != nil {
					finalPacketStats = self.remoteUserNatProviderCloseFinalStatsForTest(provider)
				}
				self.stateLock.Lock()
				addConnectPacketStats(&self.providerPacketStatsBase, finalPacketStats)
				self.stateLock.Unlock()
			}
		})
	}
}

// Retires the selected mux and admits its pump join under the device's existing
// close/admission lock. Close itself never waits for that pump, so a native
// callback may request Close. The returned map owner remains available for
// AdoptServerNames; this does not join the mux's other independent workers.
func (self *DeviceLocal) closeUpgradeMuxWithLock() *connect.UpgradeMux {
	upgradeMux := self.upgradeMux
	if upgradeMux == nil {
		return nil
	}
	self.saveDohServerScoresWithLock(upgradeMux)
	upgradeMux.Close()
	// a packet the pump still sends is from an address the device's tunnel
	// nat no longer holds, which it drops (connect TunnelNat.Egress)
	if self.upgradeMuxTunnelNatUnmap != nil {
		self.upgradeMuxTunnelNatUnmap()
		self.upgradeMuxTunnelNatUnmap = nil
	}
	self.upgradeMux = nil
	self.upgradeMuxLiveSettings = nil
	// no resolver until the next mux: the status reads unknown
	self.dnsResolverMuxChangedWithLock(nil)
	// the window keeps the lookups it has until they age out
	self.dnsLookupMuxChangedWithLock(nil)
	self.startLifecycleWorkerWithLock(func() {
		_ = upgradeMux.WaitForPump(context.Background())
	})
	return upgradeMux
}

// Detaches one destination generation and admits its complete asynchronous
// retirement before the caller can publish a replacement or closed device.
func (self *DeviceLocal) closeRemoteUserNatClientWithLock() {
	ownedGenerator := self.ownedMultiClientGenerator
	self.ownedMultiClientGenerator = nil
	self.apiMultiClientGenerator = nil
	if self.blockActionSub != nil {
		self.blockActionSub()
		self.blockActionSub = nil
	}
	if self.peerIdentitySub != nil {
		self.peerIdentitySub()
		self.peerIdentitySub = nil
	}
	if self.packetStatsSub != nil {
		self.packetStatsSub()
		self.packetStatsSub = nil
	}
	if self.contractStatsEventSub != nil {
		self.contractStatsEventSub()
		self.contractStatsEventSub = nil
	}
	remoteUserNatClient := self.remoteUserNatClient
	self.remoteUserNatClient = nil
	self.updateWindowSourceWithLock(nil)
	self.activityMultiClient.Store(nil)
	if remoteUserNatClient != nil {
		if multi, ok := remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
			addConnectPacketStats(&self.packetStatsBase, multi.PacketStats())
		}
		remoteUserNatClient.Close()
	}
	if remoteUserNatClient != nil || ownedGenerator != nil {
		self.startLifecycleWorkerWithLock(func() {
			if joiningClient, ok := remoteUserNatClient.(interface {
				CloseAndWait(context.Context) error
			}); ok {
				_ = joiningClient.CloseAndWait(context.Background())
			}
			if ownedGenerator != nil {
				_ = ownedGenerator.CloseAndWait(context.Background())
			}
		})
	}
	self.contracts.clear()
}

// SetTransportSettings applies the client carrier policy to future windows and
// make-before-break migrates every live built-in window. Custom generators do
// not expose a transport seam, so they receive the persisted policy only when
// their owner chooses to consume it.
func (self *DeviceLocal) SetTransportSettings(transportSettings *TransportSettings) {
	_ = self.setLocalCatalogPreference("transport-settings", transportSettings)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyTransportSettingsWithLock(transportSettings *TransportSettings) (func(), error) {
	if self.hostedIncompatibleGuarded("SetTransportSettings") {
		return nil, nil
	}
	transportSettings = normalizeTransportSettings(transportSettings, false)
	var apiGenerator *connect.ApiMultiClientGenerator
	var multiClient *connect.RemoteUserNatMultiClient
	changed := false
	self.stateLock.Lock()
	if !transportSettingsEqual(self.transportSettings, transportSettings, false) {
		self.transportSettings = cloneTransportSettings(transportSettings)
		self.updateMobilePacketPerformanceModeWithLock()
		apiGenerator = self.apiMultiClientGenerator
		multiClient, _ = self.remoteUserNatClient.(*connect.RemoteUserNatMultiClient)
		changed = true
	}
	self.stateLock.Unlock()
	if !changed {
		return nil, nil
	}
	windowSizeLimit := self.windowSizeLimitWithLock()
	windowCarrierCapacity := self.windowCarrierCapacityWithLock()
	if multiClient != nil {
		multiClient.SetWindowSizeLimit(windowSizeLimit)
		multiClient.SetWindowCarrierCapacity(windowCarrierCapacity)
	}
	if apiGenerator != nil {
		mode, preferences := windowTransportPolicy(transportSettings, self.alwaysUseExtenders.Load())
		apiGenerator.SetPlatformTransportPolicy(mode, preferences)
	}
	return func() {
		self.logTransportPolicy(false, transportSettings, "changed")
		self.transportSettingsChanged(transportSettings)
		self.transportStatusChanged(self.GetTransportStatus())
	}, nil
}

// Logs a carrier policy in force at default verbosity, the client's or the
// provider's, as the device was built with it or as it changed (support inbox
// 8667): which carriers a connect can dial is otherwise in no log, whether it
// came from a default, a saved preference, an app's setter or a remote's sync.
// The change paths run this after their locks are released. The line names
// only modes and priorities (transportPolicyLogText).
func (self *DeviceLocal) logTransportPolicy(provider bool, transportSettings *TransportSettings, cause string) {
	if self.log == nil {
		return
	}
	policyName := "transport policy"
	if provider {
		policyName = "provider transport policy"
	}
	self.log.Infof("[device]%s = %s (%s)\n", policyName, transportPolicyLogText(transportSettings, provider), cause)
}

func (self *DeviceLocal) GetTransportSettings() *TransportSettings {
	if self.settings.HostedIncompatible {
		return hostedTransportSettings()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return cloneTransportSettings(self.transportSettings)
}

func (self *DeviceLocal) AddTransportSettingsChangeListener(listener TransportSettingsChangeListener) Sub {
	if self.transportSettingsChangeListeners == nil {
		self.transportSettingsChangeListeners = connect.NewCallbackList[TransportSettingsChangeListener]()
	}
	callbackId := self.transportSettingsChangeListeners.Add(listener)
	return newSub(func() {
		self.transportSettingsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) transportSettingsChanged(transportSettings *TransportSettings) {
	if self.transportSettingsChangeListeners == nil {
		return
	}
	for _, listener := range self.transportSettingsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.TransportSettingsChanged(cloneTransportSettings(transportSettings))
		})
	}
}

func (self *DeviceLocal) GetTransportStatus() *TransportStatus {
	return self.carrierTransportStatus(self.GetTransportSettings(), false)
}

func (self *DeviceLocal) AddTransportStatusChangeListener(listener TransportStatusChangeListener) Sub {
	if self.transportStatusChangeListeners == nil {
		self.transportStatusChangeListeners = connect.NewCallbackList[TransportStatusChangeListener]()
	}
	callbackId := self.transportStatusChangeListeners.Add(listener)
	return newSub(func() {
		self.transportStatusChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) transportStatusChanged(status *TransportStatus) {
	if self.transportStatusChangeListeners == nil {
		return
	}
	for _, listener := range self.transportStatusChangeListeners.Get() {
		connect.HandleError(func() {
			listener.TransportStatusChanged(cloneTransportStatus(status))
		})
	}
}

// SetProviderTransportSettings applies the provider carrier policy through the
// provider's make-before-break transport replacement.
func (self *DeviceLocal) SetProviderTransportSettings(transportSettings *TransportSettings) {
	_ = self.setLocalCatalogPreference("provider-transport-settings", transportSettings)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyProviderTransportSettingsWithLock(transportSettings *TransportSettings) (func(), error) {
	if self.hostedIncompatibleGuarded("SetProviderTransportSettings") {
		return nil, nil
	}
	transportSettings = normalizeTransportSettings(transportSettings, true)
	var provider *deviceLocalProvider
	var multiClient *connect.RemoteUserNatMultiClient
	changed := false
	self.stateLock.Lock()
	if !transportSettingsEqual(self.providerTransportSettings, transportSettings, true) {
		self.providerTransportSettings = cloneTransportSettings(transportSettings)
		provider = self.provider
		multiClient, _ = self.remoteUserNatClient.(*connect.RemoteUserNatMultiClient)
		changed = true
	}
	self.stateLock.Unlock()
	if !changed {
		return nil, nil
	}
	windowSizeLimit := self.windowSizeLimitWithLock()
	windowCarrierCapacity := self.windowCarrierCapacityWithLock()
	if multiClient != nil {
		multiClient.SetWindowSizeLimit(windowSizeLimit)
		multiClient.SetWindowCarrierCapacity(windowCarrierCapacity)
	}
	if provider != nil {
		mode, preferences := toConnectTransportPolicy(transportSettings, true)
		provider.SetTransportPolicy(mode, preferences)
	}
	return func() {
		self.logTransportPolicy(true, transportSettings, "changed")
		self.providerTransportSettingsChanged(transportSettings)
		self.providerTransportStatusChanged(self.GetProviderTransportStatus())
	}, nil
}

func (self *DeviceLocal) AddProviderTransportSettingsChangeListener(listener ProviderTransportSettingsChangeListener) Sub {
	if self.providerTransportSettingsChangeListeners == nil {
		self.providerTransportSettingsChangeListeners = connect.NewCallbackList[ProviderTransportSettingsChangeListener]()
	}
	callbackId := self.providerTransportSettingsChangeListeners.Add(listener)
	return newSub(func() {
		self.providerTransportSettingsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) providerTransportSettingsChanged(transportSettings *TransportSettings) {
	if self.providerTransportSettingsChangeListeners == nil {
		return
	}
	for _, listener := range self.providerTransportSettingsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ProviderTransportSettingsChanged(cloneTransportSettings(transportSettings))
		})
	}
}

func (self *DeviceLocal) GetProviderTransportSettings() *TransportSettings {
	if self.settings.HostedIncompatible {
		return hostedTransportSettings()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return cloneTransportSettings(self.providerTransportSettings)
}

func (self *DeviceLocal) GetProviderTransportStatus() *TransportStatus {
	return self.carrierTransportStatus(self.GetProviderTransportSettings(), true)
}

func (self *DeviceLocal) AddProviderTransportStatusChangeListener(listener ProviderTransportStatusChangeListener) Sub {
	if self.providerTransportStatusChangeListeners == nil {
		self.providerTransportStatusChangeListeners = connect.NewCallbackList[ProviderTransportStatusChangeListener]()
	}
	callbackId := self.providerTransportStatusChangeListeners.Add(listener)
	return newSub(func() {
		self.providerTransportStatusChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) providerTransportStatusChanged(status *TransportStatus) {
	if self.providerTransportStatusChangeListeners == nil {
		return
	}
	for _, listener := range self.providerTransportStatusChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ProviderTransportStatusChanged(cloneTransportStatus(status))
		})
	}
}

func addConnectPacketStats(out *connect.PacketStats, add *connect.PacketStats) {
	if add == nil {
		return
	}
	out.RemoteEgressPacketCount += add.RemoteEgressPacketCount
	out.RemoteEgressByteCount += add.RemoteEgressByteCount
	out.RemoteIngressPacketCount += add.RemoteIngressPacketCount
	out.RemoteIngressByteCount += add.RemoteIngressByteCount
	out.LocalEgressPacketCount += add.LocalEgressPacketCount
	out.LocalEgressByteCount += add.LocalEgressByteCount
	out.LocalIngressPacketCount += add.LocalIngressPacketCount
	out.LocalIngressByteCount += add.LocalIngressByteCount
	out.BlockEgressPacketCount += add.BlockEgressPacketCount
	out.BlockEgressByteCount += add.BlockEgressByteCount
	out.BlockIngressPacketCount += add.BlockIngressPacketCount
	out.BlockIngressByteCount += add.BlockIngressByteCount
	out.TunnelNatUnheldIpv4DropPacketCount += add.TunnelNatUnheldIpv4DropPacketCount
	out.TunnelNatUnheldIpv6DropPacketCount += add.TunnelNatUnheldIpv6DropPacketCount
	out.TunnelNatUnheldOtherDropPacketCount += add.TunnelNatUnheldOtherDropPacketCount
	transportStats := map[connect.TransportType]*connect.PacketStats{}
	for transportType, stats := range out.TransportStats {
		if stats == nil {
			continue
		}
		statsCopy := *stats
		statsCopy.TransportStats = nil
		transportStats[transportType] = &statsCopy
	}
	for transportType, stats := range add.TransportStats {
		if stats == nil {
			continue
		}
		combined := transportStats[transportType]
		if combined == nil {
			combined = &connect.PacketStats{}
			transportStats[transportType] = combined
		}
		combined.RemoteEgressPacketCount += stats.RemoteEgressPacketCount
		combined.RemoteEgressByteCount += stats.RemoteEgressByteCount
		combined.RemoteIngressPacketCount += stats.RemoteIngressPacketCount
		combined.RemoteIngressByteCount += stats.RemoteIngressByteCount
	}
	out.TransportStats = transportStats
}

// overrides with no hosts (app id only) are applied by the platform,
// not the packet path.
//
// hostedIncompatible forces every RouteOverride to remote (Local=false). A
// hosted (platform-embedded, e.g. cloud proxy) device must never route any
// traffic locally: local egress leaves the host's real network interface,
// reaching the datacenter LAN, loopback, and the metadata endpoint. A local
// route override is the one client-reachable way to reach the multi client's
// LocalUserNat, so it is neutralized here — the single translation point every
// override source (rpc, sync-replay, persisted state, config) passes through on
// its way to the live client. Block overrides are unaffected, except the allow
// of a "Route locally" rule (NewRouteLocallyOverride): connect routes an
// allowed safety drop locally, and that allow exists only for the rule's local
// route, so it goes with the route.
//
// A host bypass carries the allow wherever it is stored without one (owner,
// 2026-12-21: "Kill switch ON: excluded apps and hosts GO OUT"): a plain local
// route, as the apps wrote bypass rules before split_tunnel_rule.go, routes
// its safety drops locally too, as the canonical bypass does, and its stored
// bytes never change. An explicit block on the rule is kept.
func connectBlockActionOverrides(overrides []*BlockActionOverride, hostedIncompatible bool) []*connect.BlockActionOverride {
	connectOverrides := []*connect.BlockActionOverride{}
	for _, override := range overrides {
		if override.OverrideId == nil || override.Hosts == nil || override.Hosts.Len() == 0 {
			continue
		}
		connectOverride := &connect.BlockActionOverride{
			OverrideId: override.OverrideId.toConnectId(),
			Hosts:      override.Hosts.getAll(),
		}
		if override.BlockOverride != nil && !(hostedIncompatible && isRouteLocallyOverride(override)) {
			connectOverride.BlockOverride = &connect.BlockOverride{Block: override.BlockOverride.Block}
		} else if override.BlockOverride == nil && !hostedIncompatible &&
			override.RouteOverride != nil && override.RouteOverride.Local {
			connectOverride.BlockOverride = &connect.BlockOverride{Block: false}
		}
		if override.RouteOverride != nil {
			local := override.RouteOverride.Local && !hostedIncompatible
			connectOverride.RouteOverride = &connect.RouteOverride{
				Local: local,
				Pin:   override.RouteOverride.Pin,
			}
		}
		connectOverrides = append(connectOverrides, connectOverride)
	}
	return connectOverrides
}

// must be called with `stateLock`
func (self *DeviceLocal) combinedConnectPacketStatsWithLock() *connect.PacketStats {
	combined := self.packetStatsBase
	if multi, ok := self.remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
		addConnectPacketStats(&combined, multi.PacketStats())
	}
	return &combined
}

func packetStatsFlatFromConnect(packetStats *connect.PacketStats) *PacketStats {
	return &PacketStats{
		RemoteEgressPacketCount:  packetStats.RemoteEgressPacketCount,
		RemoteEgressByteCount:    packetStats.RemoteEgressByteCount,
		RemoteIngressPacketCount: packetStats.RemoteIngressPacketCount,
		RemoteIngressByteCount:   packetStats.RemoteIngressByteCount,
		LocalEgressPacketCount:   packetStats.LocalEgressPacketCount,
		LocalEgressByteCount:     packetStats.LocalEgressByteCount,
		LocalIngressPacketCount:  packetStats.LocalIngressPacketCount,
		LocalIngressByteCount:    packetStats.LocalIngressByteCount,
		BlockEgressPacketCount:   packetStats.BlockEgressPacketCount,
		BlockEgressByteCount:     packetStats.BlockEgressByteCount,
		BlockIngressPacketCount:  packetStats.BlockIngressPacketCount,
		BlockIngressByteCount:    packetStats.BlockIngressByteCount,

		TunnelNatUnheldIpv4DropPacketCount:  packetStats.TunnelNatUnheldIpv4DropPacketCount,
		TunnelNatUnheldIpv6DropPacketCount:  packetStats.TunnelNatUnheldIpv6DropPacketCount,
		TunnelNatUnheldOtherDropPacketCount: packetStats.TunnelNatUnheldOtherDropPacketCount,
	}
}

func transportTypeFromConnect(transportType connect.TransportType) TransportType {
	switch transportType {
	case connect.TransportTypeH3:
		return TransportTypeH3
	case connect.TransportTypeH1:
		return TransportTypeH1
	case connect.TransportTypeH3Dns:
		return TransportTypeDns
	case connect.TransportTypeH3DnsPump:
		return TransportTypeDnsPump
	case connect.TransportTypeP2p:
		return TransportTypeP2p
	default:
		return TransportTypeUnknown
	}
}

func packetStatsFromConnect(packetStats *connect.PacketStats) *PacketStats {
	stats := packetStatsFlatFromConnect(packetStats)
	stats.TransportStats = NewTransportPacketStatsList()
	for _, connectTransportType := range connect.TransportTypes() {
		transportStats := packetStats.TransportStats[connectTransportType]
		if transportStats == nil {
			transportStats = &connect.PacketStats{}
		}
		stats.TransportStats.Add(&TransportPacketStats{
			TransportType: transportTypeFromConnect(connectTransportType),
			Stats:         packetStatsFlatFromConnect(transportStats),
		})
	}
	return stats
}

// the client route stats: the multi client counters plus the fallback local route
func (self *DeviceLocal) clientPacketStatsFromConnect(packetStats *connect.PacketStats) *PacketStats {
	stats := packetStatsFromConnect(packetStats)
	applyH1ConnectionStats(stats, self.h1ConnectionStats.Snapshot())
	stats.LocalEgressPacketCount += self.localFallbackEgressPacketCount.Load()
	stats.LocalEgressByteCount += ByteCount(self.localFallbackEgressByteCount.Load())
	stats.LocalIngressPacketCount += self.localFallbackIngressPacketCount.Load()
	stats.LocalIngressByteCount += ByteCount(self.localFallbackIngressByteCount.Load())
	return stats
}

// blocked includes incident-class drops (martians/malformed)
func (self *DeviceLocal) blockStatsFromConnect(packetStats *connect.PacketStats) *BlockStats {
	return &BlockStats{
		AllowedCount: int(packetStats.RemoteEgressPacketCount + packetStats.LocalEgressPacketCount + self.localFallbackEgressPacketCount.Load()),
		BlockedCount: int(packetStats.BlockEgressPacketCount + packetStats.BlockIngressPacketCount),
	}
}

func (self *DeviceLocal) GetBlockStats() *BlockStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.blockStatsFromConnect(self.combinedConnectPacketStatsWithLock())
}

func (self *DeviceLocal) GetPacketStats() *PacketStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.clientPacketStatsFromConnect(self.combinedConnectPacketStatsWithLock())
}

// the packet stats epoch callback from the multi client
func (self *DeviceLocal) updatePacketStats(packetStats *connect.PacketStats) {
	var netPacketStats *PacketStats
	var netBlockStats *BlockStats
	var trafficDelta ByteCount
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		combined := self.packetStatsBase
		addConnectPacketStats(&combined, packetStats)
		netPacketStats = self.clientPacketStatsFromConnect(&combined)
		trafficByteCount := packetStatsTrafficByteCount(netPacketStats)
		trafficDelta = packetStatsTrafficDelta(
			self.mobileMemoryClientTrafficByteCount,
			trafficByteCount,
		)
		self.mobileMemoryClientTrafficByteCount = trafficByteCount
		blockStats := self.blockStatsFromConnect(&combined)
		if *blockStats != self.netBlockStats {
			self.netBlockStats = *blockStats
			netBlockStats = blockStats
		}
	}()
	self.packetStatsChanged(netPacketStats)
	noteMobileMemoryActivity(trafficDelta)
	if netBlockStats != nil {
		self.blockStatsChanged(netBlockStats)
	}
}

// provider packet stats

// must be called with `stateLock`
func (self *DeviceLocal) combinedProviderConnectPacketStatsWithLock() *connect.PacketStats {
	combined := self.providerPacketStatsBase
	if self.remoteUserNatProvider != nil {
		addConnectPacketStats(&combined, self.remoteUserNatProvider.PacketStats())
	}
	if self.retiringRemoteUserNatProvider != nil {
		addConnectPacketStats(&combined, self.retiringRemoteUserNatProvider.PacketStats())
	}
	return &combined
}

// devices with the provider disabled have no provider packet stats
func (self *DeviceLocal) GetProviderPacketStats() *PacketStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.provider == nil {
		return nil
	}
	return self.providerPacketStatsFromConnect(self.combinedProviderConnectPacketStatsWithLock())
}

// Called with stateLock. The provider collector spans overlapping migration
// generations and is separate from outbound client connections.
func (self *DeviceLocal) providerPacketStatsFromConnect(packetStats *connect.PacketStats) *PacketStats {
	stats := packetStatsFromConnect(packetStats)
	if self.provider != nil {
		applyH1ConnectionStats(stats, self.provider.h1ConnectionStats.Snapshot())
	}
	return stats
}

// Applies a current provider epoch. A nonnil provider/generation pair makes
// delayed callbacks from detached generations observationally inert.
func (self *DeviceLocal) updateProviderPacketStatsForGeneration(
	provider *connect.RemoteUserNatProvider,
	generation uint64,
	packetStats *connect.PacketStats,
) {
	var netPacketStats *PacketStats
	var trafficDelta ByteCount
	var shareDelta ByteCount
	accepted := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if provider != nil && (self.closed ||
			self.remoteUserNatProvider != provider ||
			self.remoteUserNatProviderGeneration != generation) {
			return
		}
		combined := self.providerPacketStatsBase
		addConnectPacketStats(&combined, packetStats)
		netPacketStats = self.providerPacketStatsFromConnect(&combined)
		trafficByteCount := packetStatsTrafficByteCount(netPacketStats)
		trafficDelta = packetStatsTrafficDelta(
			self.mobileMemoryProviderTrafficByteCount,
			trafficByteCount,
		)
		self.mobileMemoryProviderTrafficByteCount = trafficByteCount
		// the data carried for others: the bytes from and to the clients
		// the provider serves, its remote counts in both directions
		shareByteCount := max(ByteCount(0), netPacketStats.RemoteEgressByteCount) +
			max(ByteCount(0), netPacketStats.RemoteIngressByteCount)
		shareDelta = packetStatsTrafficDelta(self.provideShareRemoteByteCount, shareByteCount)
		self.provideShareRemoteByteCount = max(self.provideShareRemoteByteCount, shareByteCount)
		accepted = true
	}()
	if !accepted {
		return
	}
	if self.provideShare != nil {
		self.provideShare.add(shareDelta)
	}
	self.providerPacketStatsChanged(netPacketStats)
	noteMobileMemoryActivity(trafficDelta)
}

// Test and internal synthetic updates without a live generation retain the
// historical direct aggregation path.
func (self *DeviceLocal) updateProviderPacketStats(packetStats *connect.PacketStats) {
	self.updateProviderPacketStatsForGeneration(nil, 0, packetStats)
}

func (self *DeviceLocal) AddProviderPacketStatsChangeListener(listener PacketStatsChangeListener) Sub {
	callbackId := self.providerPacketStatsChangeListeners.Add(listener)
	return newSub(func() {
		self.providerPacketStatsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) providerPacketStatsChanged(packetStats *PacketStats) {
	for _, listener := range self.providerPacketStatsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.PacketStatsChanged(packetStats)
		})
	}
}

// the block action epoch callback from the multi client. The window is
// trimmed in place, and the window the listeners share is built once, only
// when one listens: with none, an epoch allocates only its own actions,
// however full the window.
func (self *DeviceLocal) updateBlockActions(blockActions []*connect.BlockAction) {
	listeners := self.blockActionWindowChangeListeners.Get()
	var window *BlockActionWindow
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		// an epoch the multi client was handing over as the device closed,
		// which the join does not wait for
		if self.closed {
			return
		}
		for _, blockAction := range blockActions {
			entry := blockActionEntry{blockAction: self.blockActionFromConnectWithLock(blockAction)}
			entry.time = entry.blockAction.Time
			self.blockActions = append(self.blockActions, entry)
		}
		self.trimBlockActionsWithLock()
		// past the epoch's own, the entries are in this form already, unless
		// a listener came or left since the last one
		for i := range self.blockActions {
			if 0 < len(listeners) {
				self.blockActions[i].unpack()
			} else {
				self.blockActions[i].pack()
			}
		}
		if 0 < len(listeners) {
			window = self.blockActionWindowWithLock()
		}
		self.trafficWindowChangedWithLock()
	}()
	if window != nil {
		self.blockActionWindowChanged(window)
	}
}

// must be called with `stateLock`
func (self *DeviceLocal) blockActionFromConnectWithLock(blockAction *connect.BlockAction) *BlockAction {
	// the exact ips/hosts an override matched, disjoint from the others, and
	// kept first: at most blockActionMaxIpCount addresses and
	// blockActionMaxHostCount names in all, the rest counted
	matchedIps, ips, omittedIpCount := boundedBlockActionValues(
		blockAction.MatchedIps,
		blockAction.Ips,
		self.settings.blockActionMaxIpCount,
		netip.Addr.String,
	)
	matchedHosts, hosts, omittedHostCount := boundedBlockActionValues(
		blockAction.MatchedHosts,
		blockAction.Hosts,
		self.settings.blockActionMaxHostCount,
		func(host string) string { return host },
	)
	out := &BlockAction{
		BlockActionId:    NewId(),
		Time:             blockAction.Time.UnixMilli(),
		Ips:              ips,
		Hosts:            hosts,
		MatchedIps:       matchedIps,
		MatchedHosts:     matchedHosts,
		OmittedIpCount:   omittedIpCount,
		OmittedHostCount: omittedHostCount,
		Block:            blockAction.Block,
		Local:            blockAction.Local,
		PacketCount:      blockAction.PacketCount,
		ByteCount:        blockAction.ByteCount,
		Reason:           blockAction.Reason,
	}
	// resolve the applied overrides. when an override was removed since the
	// decision, reflect the decision itself
	if blockAction.BlockOverrideId != nil {
		out.OverrideId = newId(*blockAction.BlockOverrideId)
		out.BlockOverride = &BlockOverride{Block: blockAction.Block}
		if override := self.blockActionOverrideWithLock(*blockAction.BlockOverrideId); override != nil && override.BlockOverride != nil {
			out.BlockOverride = &BlockOverride{Block: override.BlockOverride.Block}
		}
	}
	if blockAction.RouteOverrideId != nil {
		// the block override's id wins when the decisions came from different overrides
		if out.OverrideId == nil {
			out.OverrideId = newId(*blockAction.RouteOverrideId)
		}
		out.RouteOverride = &RouteOverride{Local: blockAction.Local}
		if override := self.blockActionOverrideWithLock(*blockAction.RouteOverrideId); override != nil && override.RouteOverride != nil {
			out.RouteOverride = &RouteOverride{
				Local: override.RouteOverride.Local,
				Pin:   override.RouteOverride.Pin,
			}
		}
	}
	return out
}

// The string lists of a block action's matched and other values, at most
// maxCount values in the two together, the matched first, each in the
// cluster's order, and how many values neither keeps. Non-positive keeps every
// one.
func boundedBlockActionValues[T any](matched []T, others []T, maxCount int, format func(T) string) (*StringList, *StringList, int) {
	keep := func(values []T, keptCount int) []T {
		if maxCount <= 0 {
			return values
		}
		return values[:min(len(values), max(0, maxCount-keptCount))]
	}
	keptMatched := keep(matched, 0)
	keptOthers := keep(others, len(keptMatched))
	matchedList := NewStringList()
	for _, value := range keptMatched {
		matchedList.Add(format(value))
	}
	othersList := NewStringList()
	for _, value := range keptOthers {
		othersList.Add(format(value))
	}
	omittedCount := len(matched) - len(keptMatched) + len(others) - len(keptOthers)
	return matchedList, othersList, omittedCount
}

// must be called with `stateLock`
func (self *DeviceLocal) blockActionOverrideWithLock(overrideId connect.Id) *BlockActionOverride {
	for _, override := range self.blockActionOverrides {
		if override.OverrideId != nil && override.OverrideId.toConnectId() == overrideId {
			return override
		}
	}
	return nil
}

// Drops the actions past the window's age and count from the oldest end, in
// place: the list is the device's own (a window handed out is a copy), so the
// kept actions move down its slots and the freed slots let go of theirs. An
// epoch then appends into the slots it freed and allocates no list. A list
// that keeps less than half its slots (a window that expired, or an epoch of
// many actions dropped) moves to slots of its own size, and an empty one lets
// go of its slots, so the slots stay within twice the actions kept.
// must be called with `stateLock`
func (self *DeviceLocal) trimBlockActionsWithLock() {
	windowStartTime := time.Now().Add(-self.settings.BlockActionWindowDuration).UnixMilli()
	i := 0
	for i < len(self.blockActions) && self.blockActions[i].time < windowStartTime {
		i += 1
	}
	if d := len(self.blockActions) - i - self.settings.BlockActionWindowMaxCount; 0 < d {
		i += d
	}
	if 0 < i {
		keptCount := copy(self.blockActions, self.blockActions[i:])
		clear(self.blockActions[keptCount:])
		self.blockActions = self.blockActions[:keptCount]
	}
	switch {
	case len(self.blockActions) == 0:
		self.blockActions = nil
	case 2*len(self.blockActions) < cap(self.blockActions):
		self.blockActions = slices.Clone(self.blockActions)
	}
}

// The window the listeners and the getter share: a list of its own, sized
// once, sharing the unpacked actions, which are never changed.
// must be called with `stateLock`
func (self *DeviceLocal) blockActionWindowWithLock() *BlockActionWindow {
	blockActions := NewBlockActionList()
	if 0 < len(self.blockActions) {
		blockActions.values = make([]*BlockAction, len(self.blockActions))
		for i := range self.blockActions {
			blockActions.values[i] = self.blockActions[i].value()
		}
	}
	return &BlockActionWindow{
		BlockActions: blockActions,
	}
}

func (self *DeviceLocal) GetBlockActions() *BlockActionWindow {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.trimBlockActionsWithLock()
	self.trafficWindowChangedWithLock()
	return self.blockActionWindowWithLock()
}

// must be called with `stateLock`.
// applies the overrides to the live client, and installs the flow-owner
// lookup again when the pinned apps changed: installed only while an app is
// pinned, and answering only for the pinned apps
func (self *DeviceLocal) updateBlockActionOverridesWithLock() {
	pinnedAppIds := pinnedAppIdsOf(self.blockActionOverrides)
	pinnedChanged := !slices.Equal(pinnedAppIds, self.flowOwnerPinnedAppIds)
	self.flowOwnerPinnedAppIds = pinnedAppIds
	if self.splitBypass != nil {
		// the same rules as the multi client's, held or not
		self.splitBypass.SetBlockActionOverrides(connectBlockActionOverrides(self.blockActionOverrides, self.settings.HostedIncompatible))
	}
	if multi, ok := self.remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
		multi.SetBlockActionOverrides(connectBlockActionOverrides(self.blockActionOverrides, self.settings.HostedIncompatible))
		if pinnedChanged && self.flowOwnerLookup != nil {
			applyFlowOwnerLookup(multi, self.tunnelNat, pinnedOnlyFlowOwnerLookup(self.flowOwnerLookup, pinnedAppIds))
		}
	}
}

// must be called with `stateLock`
func (self *DeviceLocal) blockActionOverridesWithLock() *BlockActionOverrideList {
	overrides := NewBlockActionOverrideList()
	overrides.addAll(self.blockActionOverrides...)
	return overrides
}

// hostedSafeBlockActionOverride returns the override to store on this device. On a
// hosted (cloud proxy) device a local route override is neutralized to remote
// routing (Local=false), so neither the stored nor the applied state can ever
// route locally; block overrides are unaffected. Non-hosted devices store the
// override unchanged. This makes the stored state truthful; connectBlockActionOverrides
// applies the same strip as a backstop for paths that do not go through the setters
// (persisted-state load, multi client re-create).
func (self *DeviceLocal) hostedSafeBlockActionOverride(override *BlockActionOverride) *BlockActionOverride {
	if override == nil || !self.settings.HostedIncompatible {
		return override
	}
	if override.RouteOverride != nil && override.RouteOverride.Local {
		safe := *override
		// only the local half is unsafe on a hosted device; a pin is exit
		// placement and must survive the rewrite
		safe.RouteOverride = &RouteOverride{Local: false, Pin: override.RouteOverride.Pin}
		return &safe
	}
	return override
}

func (self *DeviceLocal) AddBlockActionOverride(override *BlockActionOverride) {
	_ = self.changeBlockActionOverride(override, nil)
}

// must be called with `stateLock`
func (self *DeviceLocal) removeBlockActionOverrideWithLock(overrideId *Id) bool {
	for i, override := range self.blockActionOverrides {
		if override.OverrideId != nil && override.OverrideId.Cmp(overrideId) == 0 {
			self.blockActionOverrides = append(
				self.blockActionOverrides[:i:i],
				self.blockActionOverrides[i+1:]...,
			)
			return true
		}
	}
	return false
}

func (self *DeviceLocal) RemoveBlockActionOverride(overrideId *Id) {
	_ = self.changeBlockActionOverride(nil, overrideId)
}

func (self *DeviceLocal) SetBlockActionOverrides(overrides *BlockActionOverrideList) {
	_ = self.setLocalCatalogPreference("block-action-overrides", overrides)
}

// Applies an owned, canonical list without an asynchronous storage writer.
func (self *DeviceLocal) applyBlockActionOverridesWithLock(overrides *BlockActionOverrideList) (func(), error) {
	var netOverrides *BlockActionOverrideList
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.blockActionOverrides = self.ownBlockActionOverrides(overrides).getAll()
		self.updateBlockActionOverridesWithLock()
		netOverrides = self.blockActionOverridesWithLock()
	}()
	return func() { self.blockActionOverridesChanged(netOverrides) }, nil
}

func (self *DeviceLocal) GetBlockActionOverrides() *BlockActionOverrideList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.blockActionOverridesWithLock()
}

// GetLocalOverrideAppIds derives the app include/exclude sets from the
// overrides with app ids. app rules are enforced by the platform's per-app
// tunnel routing, not the packet path. Kept for the apps that read it until
// they adopt the split tunnel plan (split_tunnel_plan.go), which every
// platform's adapter applies
func (self *DeviceLocal) GetLocalOverrideAppIds() *OverrideLocalAppIds {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return localOverrideAppIds(self.blockActionOverrides)
}

// The app include/exclude sets of `overrides` (GetLocalOverrideAppIds).
func localOverrideAppIds(overrides []*BlockActionOverride) *OverrideLocalAppIds {
	included := NewStringList()
	excluded := NewStringList()
	seen := map[string]bool{}
	for _, override := range overrides {
		if override.RouteOverride == nil || override.AppIds == nil {
			continue
		}
		if override.RouteOverride.Pin && !override.RouteOverride.Local {
			// a pin rule holds the app to one exit INSIDE the tunnel; it is
			// not a tunnel-membership rule. Counting it here would flip the
			// vpn into allowlist mode and route ONLY the pinned apps -- the
			// exact opposite of what pinning means.
			continue
		}
		for _, appId := range override.AppIds.getAll() {
			if seen[appId] {
				continue
			}
			seen[appId] = true
			if override.RouteOverride.Local {
				included.Add(appId)
			} else {
				excluded.Add(appId)
			}
		}
	}
	return &OverrideLocalAppIds{
		Included: included,
		Excluded: excluded,
	}
}

// GetPinnedAppIds lists the app ids held to one exit by pin rules -- the set
// the platform's FlowOwnerLookup implementation answers for.
func (self *DeviceLocal) GetPinnedAppIds() *StringList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	pinned := NewStringList()
	pinned.addAll(pinnedAppIdsOf(self.blockActionOverrides)...)
	return pinned
}

// The app ids pin rules hold to one exit, in rule order, each once.
func pinnedAppIdsOf(overrides []*BlockActionOverride) []string {
	var pinned []string
	seen := map[string]bool{}
	for _, override := range overrides {
		if override.RouteOverride == nil || !override.RouteOverride.Pin || override.AppIds == nil {
			continue
		}
		if override.RouteOverride.Local {
			// a local-routed app bypasses the tunnel entirely; there is no
			// exit to pin it to, and reporting it pinned would put a
			// bypassing app in the platform's allow-list union
			continue
		}
		for _, appId := range override.AppIds.getAll() {
			if !seen[appId] {
				seen[appId] = true
				pinned = append(pinned, appId)
			}
		}
	}
	return pinned
}

func (self *DeviceLocal) AddBlockActionWindowChangeListener(listener BlockActionWindowChangeListener) Sub {
	callbackId := self.blockActionWindowChangeListeners.Add(listener)
	return newSub(func() {
		self.blockActionWindowChangeListeners.Remove(callbackId)
		self.packUnwatchedBlockActions()
	})
}

func (self *DeviceLocal) AddBlockStatsChangeListener(listener BlockStatsChangeListener) Sub {
	callbackId := self.blockStatsChangeListeners.Add(listener)
	return newSub(func() {
		self.blockStatsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddBlockActionOverridesChangeListener(listener BlockActionOverridesChangeListener) Sub {
	callbackId := self.blockActionOverridesChangeListeners.Add(listener)
	return newSub(func() {
		self.blockActionOverridesChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddPacketStatsChangeListener(listener PacketStatsChangeListener) Sub {
	callbackId := self.packetStatsChangeListeners.Add(listener)
	return newSub(func() {
		self.packetStatsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) blockActionWindowChanged(blockActionWindow *BlockActionWindow) {
	for _, listener := range self.blockActionWindowChangeListeners.Get() {
		connect.HandleError(func() {
			listener.BlockActionWindowChanged(blockActionWindow)
		})
	}
}

func (self *DeviceLocal) blockStatsChanged(blockStats *BlockStats) {
	for _, listener := range self.blockStatsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.BlockStatsChanged(blockStats)
		})
	}
}

func (self *DeviceLocal) blockActionOverridesChanged(blockActionOverrides *BlockActionOverrideList) {
	for _, listener := range self.blockActionOverridesChangeListeners.Get() {
		connect.HandleError(func() {
			listener.BlockActionOverridesChanged(blockActionOverrides)
		})
	}
}

func (self *DeviceLocal) packetStatsChanged(packetStats *PacketStats) {
	for _, listener := range self.packetStatsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.PacketStatsChanged(packetStats)
		})
	}
}

// contract stats

// the state of an open contract, updated on the contract stats epoch
type deviceContractState struct {
	contractId        connect.Id
	path              connect.TransferPath
	usedByteCount     ByteCount
	transferByteCount ByteCount
	bitRate           int
	open              bool
	updateTime        time.Time
	// a closed contract is reported once as a Closed tombstone, then evicted on the
	// next emit; this flags that its one report has been made.
	closedReported bool
	// its details read otherwise than at the last emit, so the next one reports
	// them
	detailsChanged bool
}

// the open contracts of one connect client (the multi client or the provider
// client) and the listener dispatch gate.
// all methods must be called with the device `stateLock`
//
// Every update folds its events into the contract state, and every emit
// advances the contract lifecycle, whatever is listening: the getters build
// their reports from this state on demand. An emit builds only the reports
// that have a listener (deviceContractReports), so a device nobody watches,
// such as a hosted proxy device, builds none, and a listener gets the same
// reports whatever else is listening. The details report lists the contracts
// that changed since the last emit, since each one is a call of every listener
// and an rpc to an app in another process; a listener reads the contracts that
// stood still from the getters as it starts.
type deviceContractTracker struct {
	// egress (send) and ingress (receive) contracts, keyed by contract id
	egressContracts  map[connect.Id]*deviceContractState
	ingressContracts map[connect.Id]*deviceContractState
	// the highest consumed `ContractStatsEvent.Sequence` per contract id.
	// the producer assigns strictly increasing sequences per contract id
	// (the send and receive entries of a contract share one counter), so an
	// event at or below the recorded high-water mark is a reordered or
	// replayed delivery and is discarded — most importantly a stale
	// `Open=true` arriving after the final close, which must not resurrect
	// the contract. an entry is dropped once the contract's last state entry
	// is evicted, mirroring the producer's counter lifecycle (the producer
	// resets only after the final `Open=false`, so any post-reset straggler
	// is discarded here as stale while the tombstone is still tracked)
	lastSeenSequences map[connect.Id]uint64
	// gates the listener dispatch to the contract stats epoch
	lastEmitTime time.Time
	// set when an update was folded in but gated, so `flushPending` still
	// carries it out. the connect side only produces a batch while bytes are
	// moving, so the last batch of a transfer lands in the gate and no further
	// batch ever arrives to carry it — without the trailing flush the pushed
	// stats sit permanently below what the getters report
	pendingEmit bool
	// signaled without blocking when an update or clear leaves something for
	// the flush loop to carry out. nil for a bare tracker
	flushWake chan struct{}
}

// The reports of a tracker that have a listener, which an emit builds. A
// report without one is nil.
type deviceContractReports struct {
	egressStats    bool
	ingressStats   bool
	egressDetails  bool
	ingressDetails bool
}

func newDeviceContractTracker() *deviceContractTracker {
	return &deviceContractTracker{
		egressContracts:   map[connect.Id]*deviceContractState{},
		ingressContracts:  map[connect.Id]*deviceContractState{},
		lastSeenSequences: map[connect.Id]uint64{},
	}
}

func (self *deviceContractTracker) clear() {
	clear(self.egressContracts)
	clear(self.ingressContracts)
	// the torn-down client's contract ids are single-use and never reappear;
	// keeping their high-water marks would only leak
	clear(self.lastSeenSequences)
	// emit the cleared (zero) stats. otherwise the listeners keep reporting the
	// last pre-disconnect values while the getters, reading the now empty maps,
	// report zero — push and pull disagreeing until the next connect
	self.pendingEmit = true
	self.wakeFlush()
}

// wakeFlush resumes a parked flush loop. Called with the tracker's state
// changed, before the loop could have judged it settled.
func (self *deviceContractTracker) wakeFlush() {
	if self.flushWake == nil {
		return
	}
	select {
	case self.flushWake <- struct{}{}:
	default:
	}
}

// settled reports that `flushPending` has nothing left to do until the next
// update: no gated update to carry out, and no bit rate left to decay.
func (self *deviceContractTracker) settled() bool {
	if self.pendingEmit {
		return false
	}
	for _, contracts := range []map[connect.Id]*deviceContractState{self.egressContracts, self.ingressContracts} {
		for _, state := range contracts {
			if state.bitRate != 0 {
				return false
			}
		}
	}
	return true
}

// applies a contract stats event batch.
// each source client emits on its own epoch, so the listener dispatch is gated
// to at most once per `epoch` across all of them.
// a batch with a close event always dispatches, so the final report of a
// contract is never swallowed by the gate.
// returns nil reports when gated, and nil for each report not in `reports`
func (self *deviceContractTracker) update(
	events []*connect.ContractStatsEvent,
	epoch time.Duration,
	reports deviceContractReports,
) (egressStats *ContractStats, ingressStats *ContractStats, egressDetails *ContractDetailsList, ingressDetails *ContractDetailsList) {
	return self.updateAt(time.Now(), events, epoch, reports)
}

// update at `now`
func (self *deviceContractTracker) updateAt(
	now time.Time,
	events []*connect.ContractStatsEvent,
	epoch time.Duration,
	reports deviceContractReports,
) (egressStats *ContractStats, ingressStats *ContractStats, egressDetails *ContractDetailsList, ingressDetails *ContractDetailsList) {
	// whatever this folds in, the flush loop has a trailing edge or a decay to
	// carry out
	defer self.wakeFlush()
	hasClose := false
	for _, event := range events {
		if 0 < event.Sequence {
			// the producer's per-contract sequence contract: discard an
			// event at or below the last consumed sequence — a reordered or
			// replayed delivery (callbacks run outside the producer lock and
			// may further reorder across an rpc boundary). in particular a
			// stale `Open=true` delivered after the final close must be
			// ignored instead of resurrecting the contract.
			// (emitted events never carry Sequence 0; 0 means an
			// unsequenced source and bypasses the filter)
			if event.Sequence <= self.lastSeenSequences[event.ContractId] {
				continue
			}
			self.lastSeenSequences[event.ContractId] = event.Sequence
		}
		contracts := self.egressContracts
		if event.Receive {
			contracts = self.ingressContracts
		}
		state, ok := contracts[event.ContractId]
		if !ok {
			state = &deviceContractState{
				contractId: event.ContractId,
				path:       event.Path,
				updateTime: now,
				// never reported
				detailsChanged: true,
			}
			contracts[event.ContractId] = state
		}
		previousState := *state
		elapsed := now.Sub(state.updateTime)
		state.usedByteCount = event.UsedByteCount
		state.transferByteCount = event.TransferByteCount
		state.open = event.Open
		if !event.Open {
			hasClose = true
		}
		if ok && 0 < elapsed {
			state.bitRate = int(8 * float64(event.UsedByteCountDelta) / elapsed.Seconds())
		}
		state.updateTime = now
		if state.usedByteCount != previousState.usedByteCount ||
			state.transferByteCount != previousState.transferByteCount ||
			state.open != previousState.open ||
			state.bitRate != previousState.bitRate {
			state.detailsChanged = true
		}
	}
	if !hasClose && now.Sub(self.lastEmitTime) < epoch {
		// gated. fold the state in and mark it un-emitted; `flushPending` carries
		// it out once the epoch passes. this used to just drop it, on the premise
		// that "the next batch past the epoch emits it" — but batches only arrive
		// while bytes are moving, so the final batch of a transfer was stranded
		self.pendingEmit = true
		return
	}
	return self.emit(now, reports)
}

// emit builds the reports in `reports` and advances the contract lifecycle: a
// contract that closed is reported once as a Closed tombstone carrying its
// final byte counts, kept one more cycle so a coalesced getter read still sees
// it, then evicted on the next emit. The lifecycle advances the same whichever
// reports are built, so a listener added later, and every getter, sees what it
// would have had every report been built.
func (self *deviceContractTracker) emit(now time.Time, reports deviceContractReports) (egressStats *ContractStats, ingressStats *ContractStats, egressDetails *ContractDetailsList, ingressDetails *ContractDetailsList) {
	self.pendingEmit = false
	self.lastEmitTime = now

	// drop tombstones whose one Closed report was made on a previous cycle
	self.evictReportedClosed(self.egressContracts, self.ingressContracts)
	self.evictReportedClosed(self.ingressContracts, self.egressContracts)

	// the reports read the state and change nothing
	if reports.egressStats {
		egressStats = self.stats(false)
	}
	if reports.ingressStats {
		ingressStats = self.stats(true)
	}
	if reports.egressDetails {
		egressDetails = self.changedDetails(false)
	}
	if reports.ingressDetails {
		ingressDetails = self.changedDetails(true)
	}

	// the next details report starts from this emit, whichever reports it built
	self.clearDetailsChanged()

	// flag the Closed tombstones just reported; keep the settle loop alive while
	// any tombstone remains so the next emit evicts it. Both directions must be
	// finalized -- `a() || b()` would short-circuit past the ingress tombstones.
	egressRemaining := self.finalizeReported(self.egressContracts)
	ingressRemaining := self.finalizeReported(self.ingressContracts)
	if egressRemaining || ingressRemaining {
		self.pendingEmit = true
	}
	return
}

// evictReportedClosed removes closed contracts whose Closed tombstone was already
// emitted on a previous cycle. once no entry remains for a contract id in either
// direction, its sequence high-water mark is dropped with it (mirroring the
// producer, whose per-contract counter is dropped when its last entry closes),
// keeping `lastSeenSequences` bounded by the tracked contracts.
func (self *deviceContractTracker) evictReportedClosed(contracts map[connect.Id]*deviceContractState, siblingContracts map[connect.Id]*deviceContractState) {
	for contractId, state := range contracts {
		if !state.open && state.closedReported {
			delete(contracts, contractId)
			if _, ok := siblingContracts[contractId]; !ok {
				delete(self.lastSeenSequences, contractId)
			}
		}
	}
}

// finalizeReported flags each just-reported Closed tombstone (evicted next
// emit). Returns whether any tombstone remains pending eviction.
func (self *deviceContractTracker) finalizeReported(contracts map[connect.Id]*deviceContractState) (remaining bool) {
	for _, state := range contracts {
		if !state.open {
			state.closedReported = true
			remaining = true
		}
	}
	return
}

// decayBitRates zeroes the bit rate of contracts that have gone idle, reporting
// whether any changed. bitRate is a time derivative recomputed only when an
// event for the contract arrives, and the connect side only produces an event
// while the byte count moves — so when a transfer stops, no event is ever
// generated again and the contract would otherwise report its last rate (say
// "40 Mbps") forever, on both the listener and the getter paths.
func (self *deviceContractTracker) decayBitRates(now time.Time, epoch time.Duration) bool {
	decayed := false
	for _, contracts := range []map[connect.Id]*deviceContractState{self.egressContracts, self.ingressContracts} {
		for _, state := range contracts {
			if state.bitRate != 0 && epoch <= now.Sub(state.updateTime) {
				state.bitRate = 0
				state.detailsChanged = true
				decayed = true
			}
		}
	}
	return decayed
}

// flushPending carries out a gated update once the epoch has passed, and decays
// the bit rate of idle contracts. returns nil reports when there is nothing to
// report, and nil for each report not in `reports`. it settles: after the last
// real batch is emitted, one further emit zeroes the idle bit rates and then
// nothing more fires.
func (self *deviceContractTracker) flushPending(epoch time.Duration, reports deviceContractReports) (egressStats *ContractStats, ingressStats *ContractStats, egressDetails *ContractDetailsList, ingressDetails *ContractDetailsList) {
	return self.flushPendingAt(time.Now(), epoch, reports)
}

// flushPending at `now`
func (self *deviceContractTracker) flushPendingAt(now time.Time, epoch time.Duration, reports deviceContractReports) (egressStats *ContractStats, ingressStats *ContractStats, egressDetails *ContractDetailsList, ingressDetails *ContractDetailsList) {
	if now.Sub(self.lastEmitTime) < epoch {
		return
	}
	decayed := self.decayBitRates(now, epoch)
	if !self.pendingEmit && !decayed {
		return
	}
	return self.emit(now, reports)
}

// The client contract reports that have a listener now. A listener added
// after this read gets the next emit, as one added just after the dispatch
// always has.
func (self *DeviceLocal) contractReports() deviceContractReports {
	return deviceContractReports{
		egressStats:    0 < len(self.egressContractStatsChangeListeners.Get()),
		ingressStats:   0 < len(self.ingressContractStatsChangeListeners.Get()),
		egressDetails:  0 < len(self.egressContractDetailsChangeListeners.Get()),
		ingressDetails: 0 < len(self.ingressContractDetailsChangeListeners.Get()),
	}
}

// contractReports of the provider contracts
func (self *DeviceLocal) providerContractReports() deviceContractReports {
	return deviceContractReports{
		egressStats:    0 < len(self.providerEgressContractStatsChangeListeners.Get()),
		ingressStats:   0 < len(self.providerIngressContractStatsChangeListeners.Get()),
		egressDetails:  0 < len(self.providerEgressContractDetailsChangeListeners.Get()),
		ingressDetails: 0 < len(self.providerIngressContractDetailsChangeListeners.Get()),
	}
}

// Dispatches each client contract report an emit built, in the device's
// order: the stats, then the details, egress before ingress.
func (self *DeviceLocal) contractReportsChanged(egressStats *ContractStats, ingressStats *ContractStats, egressDetails *ContractDetailsList, ingressDetails *ContractDetailsList) {
	if egressStats != nil {
		self.egressContractStatsChanged(egressStats)
	}
	if ingressStats != nil {
		self.ingressContractStatsChanged(ingressStats)
	}
	if egressDetails != nil {
		self.egressContractDetailsChanged(egressDetails)
	}
	if ingressDetails != nil {
		self.ingressContractDetailsChanged(ingressDetails)
	}
}

// contractReportsChanged of the provider contracts
func (self *DeviceLocal) providerContractReportsChanged(egressStats *ContractStats, ingressStats *ContractStats, egressDetails *ContractDetailsList, ingressDetails *ContractDetailsList) {
	if egressStats != nil {
		self.providerEgressContractStatsChanged(egressStats)
	}
	if ingressStats != nil {
		self.providerIngressContractStatsChanged(ingressStats)
	}
	if egressDetails != nil {
		self.providerEgressContractDetailsChanged(egressDetails)
	}
	if ingressDetails != nil {
		self.providerIngressContractDetailsChanged(ingressDetails)
	}
}

// the contract stats epoch callback from the multi client
func (self *DeviceLocal) updateContractStatsEvents(events []*connect.ContractStatsEvent) {
	var egressStats *ContractStats
	var ingressStats *ContractStats
	var egressDetails *ContractDetailsList
	var ingressDetails *ContractDetailsList
	reports := self.contractReports()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		egressStats, ingressStats, egressDetails, ingressDetails = self.contracts.update(events, self.settings.ContractStatsEpoch, reports)
	}()
	self.contractReportsChanged(egressStats, ingressStats, egressDetails, ingressDetails)
}

// runContractStatsFlush carries out the trailing state of a gated contract stats
// update, and decays the bit rate of contracts that have gone idle.
//
// `deviceContractTracker.update` folds a gated batch into the tracker and emits
// nothing, on the assumption that a later batch will carry it. But the connect
// side only produces a batch while a contract's byte count is moving, so the
// final batch of a transfer lands inside the gate and no further batch ever
// arrives — the pushed stats then sit permanently below what the getters report,
// and a finished transfer keeps reporting its last bit rate. This loop is the
// trailing edge the gate needs.
//
// The loop arms one timer for its life. Once both trackers settle (nothing
// gated, no rate left to decay) it parks until an update wakes it, so an idle
// device costs no epoch wakeups.
func (self *DeviceLocal) runContractStatsFlush() {
	flushTimer := time.NewTimer(self.settings.ContractStatsEpoch)
	defer flushTimer.Stop()
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-flushTimer.C:
		}
		settled := self.flushContractStats()
		if pass := self.contractStatsFlushPassForTest.Load(); pass != nil {
			(*pass)()
		}
		if settled {
			select {
			case <-self.ctx.Done():
				return
			case <-self.contractStatsFlushWake:
			}
		}
		flushTimer.Reset(self.settings.ContractStatsEpoch)
	}
}

// flushContractStats returns whether both trackers settled. An update that
// lands after the judgement wakes the loop, so a parked loop never strands it.
func (self *DeviceLocal) flushContractStats() (settled bool) {
	var egressStats *ContractStats
	var ingressStats *ContractStats
	var egressDetails *ContractDetailsList
	var ingressDetails *ContractDetailsList
	var providerEgressStats *ContractStats
	var providerIngressStats *ContractStats
	var providerEgressDetails *ContractDetailsList
	var providerIngressDetails *ContractDetailsList
	reports := self.contractReports()
	providerReports := self.providerContractReports()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		egressStats, ingressStats, egressDetails, ingressDetails =
			self.contracts.flushPending(self.settings.ContractStatsEpoch, reports)
		providerEgressStats, providerIngressStats, providerEgressDetails, providerIngressDetails =
			self.providerContracts.flushPending(self.settings.ContractStatsEpoch, providerReports)
		settled = self.contracts.settled() && self.providerContracts.settled()
	}()
	self.contractReportsChanged(egressStats, ingressStats, egressDetails, ingressDetails)
	self.providerContractReportsChanged(providerEgressStats, providerIngressStats, providerEgressDetails, providerIngressDetails)
	return
}

// the contract stats epoch callback from the provider client
func (self *DeviceLocal) updateProviderContractStatsEvents(events []*connect.ContractStatsEvent) {
	var egressStats *ContractStats
	var ingressStats *ContractStats
	var egressDetails *ContractDetailsList
	var ingressDetails *ContractDetailsList
	reports := self.providerContractReports()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		egressStats, ingressStats, egressDetails, ingressDetails = self.providerContracts.update(events, self.settings.ContractStatsEpoch, reports)
	}()
	self.providerContractReportsChanged(egressStats, ingressStats, egressDetails, ingressDetails)
}

// the direction's own contracts fill the contract fields, and the opposite
// direction (the return path with the same peers) fills the companion fields
func (self *deviceContractTracker) stats(receive bool) *ContractStats {
	own := self.egressContracts
	other := self.ingressContracts
	if receive {
		own, other = other, own
	}
	stats := &ContractStats{}
	for _, state := range own {
		stats.ContractUsedByteCount += state.usedByteCount
		stats.ContractByteCount += state.transferByteCount
		stats.ContractBitRate += state.bitRate
	}
	for _, state := range other {
		stats.CompanionContractUsedByteCount += state.usedByteCount
		stats.CompanionContractByteCount += state.transferByteCount
		stats.CompanionContractBitRate += state.bitRate
	}
	return stats
}

// one entry per contract of the direction. Contracts are never paired with the
// opposite direction -- send and receive contracts are many-to-many per peer.
// The contracts are a set, listed in contract id order, so the same contracts
// always list the same: a reader that reads the list again when it changed
// (ContractDetailsViewController through DeviceRemote) stops once it has not.
func (self *deviceContractTracker) details(receive bool) *ContractDetailsList {
	return self.detailsWhere(receive, func(state *deviceContractState) bool {
		return true
	})
}

// The details of the contracts of the direction that changed since the last
// emit, in contract id order.
func (self *deviceContractTracker) changedDetails(receive bool) *ContractDetailsList {
	return self.detailsWhere(receive, func(state *deviceContractState) bool {
		return state.detailsChanged
	})
}

func (self *deviceContractTracker) clearDetailsChanged() {
	for _, contracts := range []map[connect.Id]*deviceContractState{self.egressContracts, self.ingressContracts} {
		for _, state := range contracts {
			state.detailsChanged = false
		}
	}
}

func (self *deviceContractTracker) detailsWhere(receive bool, include func(state *deviceContractState) bool) *ContractDetailsList {
	own := self.egressContracts
	if receive {
		own = self.ingressContracts
	}
	details := NewContractDetailsList()
	for _, state := range own {
		if !include(state) {
			continue
		}
		status := ContractStatusOpen
		if !state.open {
			status = ContractStatusClosed
		}
		details.Add(&ContractDetails{
			ContractId:            newId(state.contractId),
			ContractUsedByteCount: state.usedByteCount,
			ContractByteCount:     state.transferByteCount,
			ContractBitRate:       state.bitRate,
			ContractTransferPath:  fromConnect(state.path),
			Status:                status,
		})
	}
	// in contract id order, sorted in the list itself: the order allocates
	// nothing beside the list (a sorted copy of the map's keys made a keys
	// slice and its iterator on every call)
	slices.SortFunc(details.values, func(a *ContractDetails, b *ContractDetails) int {
		return a.ContractId.Cmp(b.ContractId)
	})
	return details
}

func (self *DeviceLocal) GetEgressContractStats() *ContractStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.contracts.stats(false)
}

func (self *DeviceLocal) GetEgressContractDetails() *ContractDetailsList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.contracts.details(false)
}

func (self *DeviceLocal) GetIngressContractStats() *ContractStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.contracts.stats(true)
}

func (self *DeviceLocal) GetIngressContractDetails() *ContractDetailsList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.contracts.details(true)
}

// devices with the provider disabled have no provider contracts

func (self *DeviceLocal) GetProviderEgressContractStats() *ContractStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.provider == nil {
		return nil
	}
	return self.providerContracts.stats(false)
}

func (self *DeviceLocal) GetProviderEgressContractDetails() *ContractDetailsList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.provider == nil {
		return nil
	}
	return self.providerContracts.details(false)
}

func (self *DeviceLocal) GetProviderIngressContractStats() *ContractStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.provider == nil {
		return nil
	}
	return self.providerContracts.stats(true)
}

func (self *DeviceLocal) GetProviderIngressContractDetails() *ContractDetailsList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.provider == nil {
		return nil
	}
	return self.providerContracts.details(true)
}

func (self *DeviceLocal) AddEgressContractStatsChangeListener(listener ContractStatsChangeListener) Sub {
	callbackId := self.egressContractStatsChangeListeners.Add(listener)
	return newSub(func() {
		self.egressContractStatsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddEgressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub {
	callbackId := self.egressContractDetailsChangeListeners.Add(listener)
	return newSub(func() {
		self.egressContractDetailsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddIngressContractStatsChangeListener(listener ContractStatsChangeListener) Sub {
	callbackId := self.ingressContractStatsChangeListeners.Add(listener)
	return newSub(func() {
		self.ingressContractStatsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddIngressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub {
	callbackId := self.ingressContractDetailsChangeListeners.Add(listener)
	return newSub(func() {
		self.ingressContractDetailsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProviderEgressContractStatsChangeListener(listener ContractStatsChangeListener) Sub {
	callbackId := self.providerEgressContractStatsChangeListeners.Add(listener)
	return newSub(func() {
		self.providerEgressContractStatsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProviderEgressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub {
	callbackId := self.providerEgressContractDetailsChangeListeners.Add(listener)
	return newSub(func() {
		self.providerEgressContractDetailsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProviderIngressContractStatsChangeListener(listener ContractStatsChangeListener) Sub {
	callbackId := self.providerIngressContractStatsChangeListeners.Add(listener)
	return newSub(func() {
		self.providerIngressContractStatsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) AddProviderIngressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub {
	callbackId := self.providerIngressContractDetailsChangeListeners.Add(listener)
	return newSub(func() {
		self.providerIngressContractDetailsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) egressContractStatsChanged(contractStats *ContractStats) {
	for _, listener := range self.egressContractStatsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ContractStatsChanged(contractStats)
		})
	}
}

func (self *DeviceLocal) egressContractDetailsChanged(contractDetails *ContractDetailsList) {
	for _, listener := range self.egressContractDetailsChangeListeners.Get() {
		connect.HandleError(func() {
			for _, details := range contractDetails.getAll() {
				listener.ContractDetailsChanged(details)
			}
		})
	}
}

func (self *DeviceLocal) ingressContractStatsChanged(contractStats *ContractStats) {
	for _, listener := range self.ingressContractStatsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ContractStatsChanged(contractStats)
		})
	}
}

func (self *DeviceLocal) ingressContractDetailsChanged(contractDetails *ContractDetailsList) {
	for _, listener := range self.ingressContractDetailsChangeListeners.Get() {
		connect.HandleError(func() {
			for _, details := range contractDetails.getAll() {
				listener.ContractDetailsChanged(details)
			}
		})
	}
}

func (self *DeviceLocal) providerEgressContractStatsChanged(contractStats *ContractStats) {
	for _, listener := range self.providerEgressContractStatsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ContractStatsChanged(contractStats)
		})
	}
}

func (self *DeviceLocal) providerEgressContractDetailsChanged(contractDetails *ContractDetailsList) {
	for _, listener := range self.providerEgressContractDetailsChangeListeners.Get() {
		connect.HandleError(func() {
			for _, details := range contractDetails.getAll() {
				listener.ContractDetailsChanged(details)
			}
		})
	}
}

func (self *DeviceLocal) providerIngressContractStatsChanged(contractStats *ContractStats) {
	for _, listener := range self.providerIngressContractStatsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ContractStatsChanged(contractStats)
		})
	}
}

func (self *DeviceLocal) providerIngressContractDetailsChanged(contractDetails *ContractDetailsList) {
	for _, listener := range self.providerIngressContractDetailsChangeListeners.Get() {
		connect.HandleError(func() {
			for _, details := range contractDetails.getAll() {
				listener.ContractDetailsChanged(details)
			}
		})
	}
}

// dns

func dnsResolverSettingsFromConnect(resolver *connect.DnsResolverSettings) *DnsResolverSettings {
	stringListOf := func(values []string) *StringList {
		list := NewStringList()
		list.addAll(values...)
		return list
	}
	return &DnsResolverSettings{
		EnableRemoteDoh:       resolver.EnableRemoteDoh,
		EnableLocalDoh:        resolver.EnableLocalDoh,
		EnableRemoteDns:       resolver.EnableRemoteDns,
		EnableLocalDns:        resolver.EnableLocalDns,
		DnsUpgradeMaskAddress: dnsUpgradeMaskAddress(resolver.DnsUpgradeMaskAddress),
		RemoteDohUrlsIpv4:     stringListOf(resolver.RemoteDohUrlsIpv4),
		RemoteDohUrlsIpv6:     stringListOf(resolver.RemoteDohUrlsIpv6),
		LocalDohUrlsIpv4:      stringListOf(resolver.LocalDohUrlsIpv4),
		LocalDohUrlsIpv6:      stringListOf(resolver.LocalDohUrlsIpv6),
		RemoteDnsIpv4:         stringListOf(resolver.RemoteDnsIpv4),
		RemoteDnsIpv6:         stringListOf(resolver.RemoteDnsIpv6),
		LocalDnsIpv4:          stringListOf(resolver.LocalDnsIpv4),
		LocalDnsIpv6:          stringListOf(resolver.LocalDnsIpv6),
	}
}

// The connect resolver the settings resolve with (ADBLOCK3RD A6): the explicit
// lists for custom settings, else the lists the selection derives
// (resolveDnsResolverSelection), with the user's mask either way. Every DoH
// url whose host the catalog knows gets the catalog's pins, so its host is
// never looked up (dnsResolverPins). The mux settings and the socket resolver
// both convert through here.
func (self *DnsResolverSettings) toConnect() *connect.DnsResolverSettings {
	selection := resolveDnsResolverSelection(self.PresetId, self.PresetPersonalId)
	var resolver *connect.DnsResolverSettings
	switch {
	case selection.custom():
		resolver = self.customToConnect()
	case selection.preset != nil:
		resolver = selection.preset.resolver(selection.personalId)
	case selection.regional():
		resolver = cloneConnectDnsResolverSettings(connect.RegionalDnsResolverSettings(selection.countryCode))
	default:
		// "default", and a selection that cannot apply (A7)
		resolver = defaultDnsResolver()
	}
	resolver.DnsUpgradeMaskAddress = dnsUpgradeMaskAddress(self.DnsUpgradeMaskAddress)
	resolver.DohServerHostAddrs = dnsResolverPins(resolver)
	return resolver
}

// The explicit lists, as every setting converted before the presets.
func (self *DnsResolverSettings) customToConnect() *connect.DnsResolverSettings {
	stringsOf := func(list *StringList) []string {
		if list == nil {
			return nil
		}
		return list.getAll()
	}
	return &connect.DnsResolverSettings{
		EnableRemoteDoh:       self.EnableRemoteDoh,
		EnableLocalDoh:        self.EnableLocalDoh,
		EnableRemoteDns:       self.EnableRemoteDns,
		EnableLocalDns:        self.EnableLocalDns,
		DnsUpgradeMaskAddress: dnsUpgradeMaskAddress(self.DnsUpgradeMaskAddress),
		RemoteDohUrlsIpv4:     stringsOf(self.RemoteDohUrlsIpv4),
		RemoteDohUrlsIpv6:     stringsOf(self.RemoteDohUrlsIpv6),
		LocalDohUrlsIpv4:      stringsOf(self.LocalDohUrlsIpv4),
		LocalDohUrlsIpv6:      stringsOf(self.LocalDohUrlsIpv6),
		RemoteDnsIpv4:         stringsOf(self.RemoteDnsIpv4),
		RemoteDnsIpv6:         stringsOf(self.RemoteDnsIpv6),
		LocalDnsIpv4:          stringsOf(self.LocalDnsIpv4),
		LocalDnsIpv6:          stringsOf(self.LocalDnsIpv6),
	}
}

// dnsUpgradeMaskAddress upgrades settings persisted by older SDKs, which did
// not carry the mask field. An empty value therefore means the safe default,
// not that the mux stand-in is disabled.
func dnsUpgradeMaskAddress(value string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return connect.DefaultDnsUpgradeMaskAddress
}

// upgradeMuxSettingsWithDnsResolverSettings builds the next upgrade mux settings
// with the resolver and the derived fallback applied, copy on write.
// returns nil when the mux is disabled (base nil)
//
// Fast DNS on connect races its fallback over the host network only during
// the connect window, while the window has no exit (FallbackUntilTunnelReady),
// for every selection: the setting says it answers "while the tunnel's DNS
// starts", and once connected every lookup resolves through the tunnel. Before,
// "default", custom and regional selections raced the host network for every
// query of the session, so a connected device sent a lookup the tunnel answered
// in more than a second (250 ms while cold) to the local network from the
// user's own address too: a DNS leak while connected (support inbox 10136,
// monitor alert 223).
//
// While a catalog preset is selected (ADBLOCK3RD decisions 3 and 5):
//   - an ad-blocking or no-filtering preset fails over to URnetwork's default
//     resolver through the tunnel; a family, malware or personal preset has
//     no failover and fails closed.
//   - Fast DNS on connect races URnetwork's default resolver over the host
//     network, never the preset, so the provider never sees the user's own
//     address and no unfiltered answer races the preset once connected.
//
// "default", custom and regional selections keep no failover, and their
// fallback is the host projection of the lists.
func upgradeMuxSettingsWithDnsResolverSettings(base *connect.UpgradeMuxSettings, dnsResolverSettings *DnsResolverSettings) *connect.UpgradeMuxSettings {
	if base == nil {
		return nil
	}
	nextSettings := *base
	var nextDns connect.DnsUpgradeSettings
	if nextSettings.Dns != nil {
		nextDns = *nextSettings.Dns
	} else {
		nextDns = *connect.DefaultUpgradeMuxSettings().Dns
	}
	resolver := dnsResolverSettings.toConnect()
	nextDns.Resolver = resolver
	selection := resolveDnsResolverSelection(dnsResolverSettings.PresetId, dnsResolverSettings.PresetPersonalId)
	if preset := selection.preset; preset != nil {
		if dnsResolverSettings.EnableFallback {
			nextDns.Fallback = dnsPresetFastDnsFallback()
		} else {
			nextDns.Fallback = nil
		}
		if preset.failover {
			nextDns.Failover = defaultDnsResolver()
		} else {
			nextDns.Failover = nil
		}
	} else {
		if dnsResolverSettings.EnableFallback {
			nextDns.Fallback = hostFallbackDnsResolverSettings(resolver)
		} else {
			// nil disables the fallback (see `connect.DnsUpgradeSettings`)
			nextDns.Fallback = nil
		}
		nextDns.Failover = nil
	}
	// the connect window only, for every selection (see above)
	nextDns.FallbackUntilTunnelReady = true
	nextSettings.Dns = &nextDns
	return &nextSettings
}

// hostFallbackDnsResolverSettings derives the fallback resolver, which bridges
// tunnel startup by resolving over the host network, as the host-side projection
// of the resolver: remote entries are host-dialed (remote doh urls become local
// doh urls, remote dns ips become local dns ips). The pins of the resolver's
// DoH hosts carry over, so a host-dialed DoH host the catalog knows is never
// looked up with the host's resolver.
func hostFallbackDnsResolverSettings(resolver *connect.DnsResolverSettings) *connect.DnsResolverSettings {
	union := func(locals []string, remotes []string) []string {
		var out []string
		seen := map[string]bool{}
		for _, value := range append(append([]string{}, locals...), remotes...) {
			if !seen[value] {
				seen[value] = true
				out = append(out, value)
			}
		}
		return out
	}
	fallback := &connect.DnsResolverSettings{
		EnableLocalDoh:   resolver.EnableLocalDoh || resolver.EnableRemoteDoh,
		EnableLocalDns:   resolver.EnableLocalDns || resolver.EnableRemoteDns,
		LocalDohUrlsIpv4: union(resolver.LocalDohUrlsIpv4, resolver.RemoteDohUrlsIpv4),
		LocalDohUrlsIpv6: union(resolver.LocalDohUrlsIpv6, resolver.RemoteDohUrlsIpv6),
		LocalDnsIpv4:     union(resolver.LocalDnsIpv4, resolver.RemoteDnsIpv4),
		LocalDnsIpv6:     union(resolver.LocalDnsIpv6, resolver.RemoteDnsIpv6),
	}
	if resolver.DohServerHostAddrs != nil {
		fallback.DohServerHostAddrs = map[string][]string{}
		for host, addrs := range resolver.DohServerHostAddrs {
			fallback.DohServerHostAddrs[host] = slices.Clone(addrs)
		}
	}
	return fallback
}

// SetDnsResolverSettings sets the mux tunnel resolver and the derived
// host-side fallback (used to bridge tunnel startup), persisted to local state.
// TLS/cert pinning is applied internally and is not part of this surface.
//
// The selection is the source of truth (ADBLOCK3RD E2): with a PresetId the
// device derives the lists, and with an empty one the given lists apply, as
// before. A selection no device can apply, an unknown preset id or a personal
// id that does not validate, is refused: neither saved nor applied, so the
// previous settings stay (validateDnsResolverSettingsSelection).
func (self *DeviceLocal) SetDnsResolverSettings(dnsResolverSettings *DnsResolverSettings) {
	_ = self.setLocalCatalogPreference("dns-resolver-settings", dnsResolverSettings)
}

// Applies without saving; its owning operation publishes notifications after
// unlock. A hosted device takes no resolver settings: the servers they name
// would be queried from its host.
func (self *DeviceLocal) applyDnsResolverSettingsWithLock(dnsResolverSettings *DnsResolverSettings) (func(), error) {
	if self.hostedIncompatibleGuarded("SetDnsResolverSettings") {
		return nil, nil
	}
	if dnsResolverSettings == nil {
		return nil, nil
	}
	// The caller owns this mutable gomobile settings object and may reuse it as
	// soon as this method returns. Retain an owned snapshot so later UI edits
	// cannot silently alter the installed resolver.
	dnsResolverSettings = ownDnsResolverSettings(dnsResolverSettings)
	var upgradeMuxSettings *connect.UpgradeMuxSettings
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		upgradeMuxSettings = upgradeMuxSettingsWithDnsResolverSettings(self.upgradeMuxSettings, dnsResolverSettings)
		// exclude the resolver endpoints from the override and association logic
		self.updateBlockActionIgnoreHostsWithLock(dnsResolverSettings)
	}()
	if upgradeMuxSettings == nil {
		// the mux is disabled. there is no resolver to configure
		return nil, nil
	}
	// applies to the live mux, if any, with the selection it derives from
	statusChanged := self.setUpgradeMuxSettingsWithSelection(
		upgradeMuxSettings,
		dnsResolverSettings.PresetId,
		dnsResolverSettings.PresetPersonalId,
	)
	return func() {
		self.dnsResolverSettingsChanged(self.GetDnsResolverSettings())
		if statusChanged {
			self.dnsResolverStatusChanged()
		}
	}, nil
}

// The value the device saves and applies for settings a caller gave (ADBLOCK3RD
// E2, E5): a deep copy of its own, with the lists, toggles and mask the
// settings resolve with, so the saved record carries the derived lists beside
// the selection for an older sdk, which ignores the selection. Custom settings
// keep their lists, as before, unless they name no resolver: those apply as
// URnetwork's default (dnsResolverSettingsWithResolver). A personal preset's
// id is normalized; a personal id given with a selection that takes none is
// dropped.
func ownDnsResolverSettings(dnsResolverSettings *DnsResolverSettings) *DnsResolverSettings {
	if dnsResolverSettings == nil {
		return nil
	}
	dnsResolverSettings = dnsResolverSettingsWithResolver(dnsResolverSettings)
	owned := dnsResolverSettingsFromConnect(dnsResolverSettings.toConnect())
	owned.EnableFallback = dnsResolverSettings.EnableFallback
	owned.PresetId = dnsResolverSettings.PresetId
	selection := resolveDnsResolverSelection(dnsResolverSettings.PresetId, dnsResolverSettings.PresetPersonalId)
	switch {
	case selection.preset != nil:
		owned.PresetPersonalId = selection.personalId
	case selection.unavailable:
		// kept as stored until the user picks again (A7)
		owned.PresetPersonalId = dnsResolverSettings.PresetPersonalId
	}
	return owned
}

// A deep copy of every field.
func copyDnsResolverSettings(dnsResolverSettings *DnsResolverSettings) *DnsResolverSettings {
	if dnsResolverSettings == nil {
		return nil
	}
	copyList := func(list *StringList) *StringList {
		if list == nil {
			return nil
		}
		copied := NewStringList()
		copied.addAll(list.getAll()...)
		return copied
	}
	return &DnsResolverSettings{
		PresetId:              dnsResolverSettings.PresetId,
		PresetPersonalId:      dnsResolverSettings.PresetPersonalId,
		EnableRemoteDoh:       dnsResolverSettings.EnableRemoteDoh,
		EnableLocalDoh:        dnsResolverSettings.EnableLocalDoh,
		EnableRemoteDns:       dnsResolverSettings.EnableRemoteDns,
		EnableLocalDns:        dnsResolverSettings.EnableLocalDns,
		EnableFallback:        dnsResolverSettings.EnableFallback,
		DnsUpgradeMaskAddress: dnsResolverSettings.DnsUpgradeMaskAddress,
		RemoteDohUrlsIpv4:     copyList(dnsResolverSettings.RemoteDohUrlsIpv4),
		RemoteDohUrlsIpv6:     copyList(dnsResolverSettings.RemoteDohUrlsIpv6),
		LocalDohUrlsIpv4:      copyList(dnsResolverSettings.LocalDohUrlsIpv4),
		LocalDohUrlsIpv6:      copyList(dnsResolverSettings.LocalDohUrlsIpv6),
		RemoteDnsIpv4:         copyList(dnsResolverSettings.RemoteDnsIpv4),
		RemoteDnsIpv6:         copyList(dnsResolverSettings.RemoteDnsIpv6),
		LocalDnsIpv4:          copyList(dnsResolverSettings.LocalDnsIpv4),
		LocalDnsIpv6:          copyList(dnsResolverSettings.LocalDnsIpv6),
	}
}

func (self *DeviceLocal) GetDnsResolverSettings() *DnsResolverSettings {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.dnsResolverSettingsWithLock()
}

// must be called with `stateLock`. The lists in force, read back from the mux
// settings, with the selection they were derived from.
func (self *DeviceLocal) dnsResolverSettingsWithLock() *DnsResolverSettings {
	if self.upgradeMuxSettings == nil || self.upgradeMuxSettings.Dns == nil || self.upgradeMuxSettings.Dns.Resolver == nil {
		return nil
	}
	dnsResolverSettings := dnsResolverSettingsFromConnect(self.upgradeMuxSettings.Dns.Resolver)
	dnsResolverSettings.EnableFallback = self.upgradeMuxSettings.Dns.Fallback != nil
	dnsResolverSettings.PresetId = self.dnsResolver.presetId
	dnsResolverSettings.PresetPersonalId = self.dnsResolver.personalId
	return dnsResolverSettings
}

// must be called with `stateLock`.
// applies the resolver endpoints to the live client's ignore list, so
// resolver traffic is never captured by user override rules or clustered
// with user traffic
func (self *DeviceLocal) updateBlockActionIgnoreHostsWithLock(dnsResolverSettings *DnsResolverSettings) {
	if multi, ok := self.remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
		multi.SetBlockActionIgnoreHosts(dnsIgnoreHostValues(dnsResolverSettings))
	}
}

// the host values (hostnames and ips) of the resolver endpoints,
// used to exclude resolver traffic from the override and association logic
func dnsIgnoreHostValues(dnsResolverSettings *DnsResolverSettings) []string {
	if dnsResolverSettings == nil {
		return nil
	}
	values := []string{}
	seen := map[string]bool{}
	add := func(value string) {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || seen[value] {
			return
		}
		seen[value] = true
		values = append(values, value)
	}
	addAll := func(list *StringList) {
		if list == nil {
			return
		}
		for _, value := range list.getAll() {
			add(value)
		}
	}
	// doh urls contribute their host (a hostname or a literal ip), and a host
	// the preset catalog knows its pins, which the dial goes to (ADBLOCK3RD A6)
	hostPins := currentDnsPresetCatalog().hostPins
	addUrlHosts := func(list *StringList) {
		if list == nil {
			return
		}
		for _, value := range list.getAll() {
			if u, err := url.Parse(strings.TrimSpace(value)); err == nil && u.Hostname() != "" {
				add(u.Hostname())
				for _, pin := range hostPins[strings.ToLower(u.Hostname())] {
					add(pin)
				}
			} else {
				add(value)
			}
		}
	}
	addUrlHosts(dnsResolverSettings.RemoteDohUrlsIpv4)
	addUrlHosts(dnsResolverSettings.RemoteDohUrlsIpv6)
	addUrlHosts(dnsResolverSettings.LocalDohUrlsIpv4)
	addUrlHosts(dnsResolverSettings.LocalDohUrlsIpv6)
	add(dnsUpgradeMaskAddress(dnsResolverSettings.DnsUpgradeMaskAddress))
	addAll(dnsResolverSettings.RemoteDnsIpv4)
	addAll(dnsResolverSettings.RemoteDnsIpv6)
	addAll(dnsResolverSettings.LocalDnsIpv4)
	addAll(dnsResolverSettings.LocalDnsIpv6)
	return values
}

func (self *DeviceLocal) AddDnsResolverSettingsChangeListener(listener DnsResolverSettingsChangeListener) Sub {
	callbackId := self.dnsResolverSettingsChangeListeners.Add(listener)
	return newSub(func() {
		self.dnsResolverSettingsChangeListeners.Remove(callbackId)
	})
}

func (self *DeviceLocal) dnsResolverSettingsChanged(dnsResolverSettings *DnsResolverSettings) {
	for _, listener := range self.dnsResolverSettingsChangeListeners.Get() {
		connect.HandleError(func() {
			listener.DnsResolverSettingsChanged(dnsResolverSettings)
		})
	}
}

// network peers

// devices with the provider disabled have no network peers
func (self *DeviceLocal) GetNetworkPeers() *NetworkPeers {
	networkPeers := self.networkPeers()
	self.toldNetworkPeers.answered([]*NetworkPeers{networkPeers})
	return networkPeers
}

// What GetNetworkPeers answers.
func (self *DeviceLocal) networkPeers() *NetworkPeers {
	client := self.providerClientSnapshot()
	if client == nil {
		return nil
	}
	connected, disconnectedCount := client.NetworkPeers()
	networkPeers := &NetworkPeers{
		Connected:         NewNetworkPeerList(),
		DisconnectedCount: disconnectedCount,
	}
	for _, peer := range connected {
		roles := NewStringList()
		roles.addAll(peer.Roles...)
		networkPeers.Connected.Add(&NetworkPeer{
			ClientId:       newId(peer.ClientId),
			ProvideEnabled: peer.ProvideEnabled,
			Principal:      peer.Principal,
			Roles:          roles,
			DeviceSpec:     peer.DeviceSpec,
			DeviceName:     peer.DeviceName,
		})
	}
	return networkPeers
}

func (self *DeviceLocal) AddNetworkPeersChangeListener(listener NetworkPeersChangeListener) Sub {
	callbackId := self.networkPeersChangeListeners.Add(listener)
	return newSub(func() {
		self.networkPeersChangeListeners.Remove(callbackId)
	})
}

// watchNetworkPeers fires the network peers change listeners when the
// provider client's peer state changes, at most once per epoch. `notify` is the
// monitor channel grabbed synchronously at construction (before any change can
// be injected), so the first change is never missed.
func (self *DeviceLocal) watchNetworkPeers(notify chan struct{}) {
	client := self.providerClientSnapshot()
	if client == nil {
		return
	}
	peersMonitor := client.PeerManager().PeersMonitor()
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-notify:
		}
		// coalesce changes within the epoch
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(self.settings.NetworkPeersEpoch):
		}
		// re-arm immediately before the snapshot, NOT before the coalescing
		// window. the emit below reads the complete current peer state, so every
		// change that lands during the window is already carried by it. arming
		// ahead of the window instead leaves that channel closed by those same
		// changes (`Monitor.NotifyAll` closes the live channel), so the next loop
		// iteration fires immediately and re-emits an identical snapshot one epoch
		// later — a duplicate emit that breaks the at-most-once-per-epoch contract.
		// arm before the read and never after: a change racing the snapshot then
		// triggers the next round rather than being lost.
		notify = peersMonitor.NotifyChannel()
		// contain panics to the tick: a failed snapshot or emit must never kill
		// the watch loop — the device would silently stop receiving peer
		// updates for the life of the tunnel (the same failure class as the
		// server-side peer listener death fixed 2026-07-15)
		connect.HandleError(func() {
			self.networkPeersChanged(self.networkPeers())
		})
	}
}

// Tells the listeners when the peers read otherwise than they know them. The
// platform announces the whole list again each time the provider's connection
// to it comes back, and connect reports each announcement.
func (self *DeviceLocal) networkPeersChanged(networkPeers *NetworkPeers) {
	listeners := self.networkPeersChangeListeners.Get()
	if len(listeners) == 0 {
		self.toldNetworkPeers.forget()
		return
	}
	if !self.toldNetworkPeers.tell([]*NetworkPeers{networkPeers}) {
		return
	}
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.NetworkPeersChanged(networkPeers)
		})
	}
}

// Uploads the log files this process can read to the feedback with feedbackId,
// through the device's api: one zip of the glog files of every process under
// the log root, else of this process's log directory, newest first up to the
// upload's cap (log_upload.go). On ios this runs in the network extension,
// whose sockets stay outside the tunnel, and the root is the app group's Logs,
// so the zip holds the app's logs as well as the extension's. Refused on a
// hosted device, where this tool is not available.
func (self *DeviceLocal) UploadLogs(feedbackId string, callback UploadLogsCallback) error {
	if self.hostedIncompatibleGuarded("UploadLogs") {
		return errUploadLogsHosted
	}
	if self.testingBeforeUploadLogs != nil {
		self.testingBeforeUploadLogs()
	}
	// the network extension's memory report as of now goes in the zip
	// (memory_report.go)
	writeExtensionMemoryReport("upload-logs")
	return uploadLogs(self.GetApi(), self.log, feedbackId, nil, self.uploadLogsMemory(), callback)
}

// UploadLogs, with the log files of another process (uploadLogsFiles) in the
// same zip, each as <Source>/<Name>, within the same cap: the newest files of
// every source that fit, oldest left out first.
//
// For a process that carries the upload for another one that logs in a
// directory of its own: on windows the service carries the app's logs, on
// linux urnetworkd the gui's. The files are borrowed (UploadLogsFile): they are
// read through duplicates before this returns, and the caller closes its
// descriptors once it has returned, whatever it returned. A file that is not a
// regular file with a glog name is left out, and the rest still go.
func (self *DeviceLocal) UploadLogsWithFiles(feedbackId string, uploadLogsFiles *UploadLogsFileList, callback UploadLogsCallback) error {
	if self.hostedIncompatibleGuarded("UploadLogsWithFiles") {
		return errUploadLogsHosted
	}
	if self.testingBeforeUploadLogs != nil {
		self.testingBeforeUploadLogs()
	}
	writeExtensionMemoryReport("upload-logs")
	var uploadLogsFileValues []*UploadLogsFile
	if uploadLogsFiles != nil {
		uploadLogsFileValues = uploadLogsFiles.getAll()
	}
	return uploadLogs(self.GetApi(), self.log, feedbackId, uploadLogsFileValues, self.uploadLogsMemory(), callback)
}

// DiagnosticManifestJson returns the device-side half of the exported bundle's
// manifest. It is kilobytes of json, which is why it crosses the rpc while the
// log files -- which would not fit the extension's memory target -- do not.
func (self *DeviceLocal) DiagnosticManifestJson() string {
	clientId := ""
	if id := self.GetClientId(); id != nil {
		clientId = id.String()
	}
	instanceId := ""
	if id := self.GetInstanceId(); id != nil {
		instanceId = id.String()
	}
	networkSpace := ""
	if space := self.GetNetworkSpace(); space != nil {
		networkSpace = space.GetHostName()
	}
	return buildDiagnosticManifestJson(diagnosticManifestInput{
		SdkVersion:      Version,
		ClientId:        clientId,
		InstanceId:      instanceId,
		NetworkSpace:    networkSpace,
		ConnectEnabled:  self.GetConnectEnabled(),
		ProvideEnabled:  self.GetProvideEnabled(),
		DeviceAvailable: true,
	})
}

// FlushGlog flushes this process's buffered glog output to disk, so a
// diagnostic bundle assembled in another process sees the most recent lines.
// Nothing on a hosted device, which has no log upload.
func (self *DeviceLocal) FlushGlog() {
	if self.hostedIncompatibleGuarded("FlushGlog") {
		return
	}
	FlushGlog()
}

// SetLogVerbosity sets the glog verbosity of the process this device runs in.
//
// On ios that is the network extension: the process that runs the transport
// and writes the [contract], [multi] and [s] lines the logs are being raised
// for. An app in another process reaches this through
// DeviceRemote.SetLogVerbosity, which sets both.
func (self *DeviceLocal) SetLogVerbosity(level int) {
	_ = self.setLocalCatalogPreference("log-verbosity", level)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyLogVerbosityWithLock(level int) (func(), error) {
	if self.hostedIncompatibleGuarded("SetLogVerbosity") {
		// a hosted device shares one process with unrelated customers'
		// devices, and the verbosity flag is process-global: it is not one
		// tenant's to raise
		return nil, nil
	}
	return nil, SetLogVerbosity(level)
}

// GetLogVerbosity returns the verbosity this device's process is logging at.
func (self *DeviceLocal) GetLogVerbosity() int {
	return GetLogVerbosity()
}

// SetControlIpFamilyPolicy sets the control-plane address family policy of the
// process this device runs in.
//
// On ios that is the network extension, which is the process that dials the
// api, the platform websocket and the h3 name path while the tunnel is up, so
// this is the copy that decides whether a stuck family is routed around. An
// app in another process reaches this through
// DeviceRemote.SetControlIpFamilyPolicy, which sets both.
func (self *DeviceLocal) SetControlIpFamilyPolicy(policy int) {
	_ = self.setLocalCatalogPreference("control-ip-family-policy", policy)
}

// Applies without saving; its owning operation publishes notifications after unlock.
func (self *DeviceLocal) applyControlIpFamilyPolicyWithLock(policy int) (func(), error) {
	if self.hostedIncompatibleGuarded("SetControlIpFamilyPolicy") {
		// a hosted device shares one process with unrelated customers'
		// devices, and the policy is process-global: it is not one tenant's to
		// force
		return nil, nil
	}
	clamped := clampIpFamilyPolicy(policy)
	SetControlIpFamilyPolicy(clamped)
	return nil, nil
}

// GetControlIpFamilyPolicy returns the policy this device's process is dialing
// the control plane under.
func (self *DeviceLocal) GetControlIpFamilyPolicy() int {
	return GetControlIpFamilyPolicy()
}

// GetControlIpFamilyStatus describes any family this device's process has
// demoted, and is empty when there is none.
//
// This process's own ledger, which is the whole point: on ios this is the
// network extension, the process that dials the control plane while the tunnel
// is up and therefore the only one that learns a demotion from it. The app
// reaches this through DeviceRemote.GetControlIpFamilyStatus.
func (self *DeviceLocal) GetControlIpFamilyStatus() string {
	return GetControlIpFamilyStatus()
}

// Writes one entry into an open zip. transform, when non-nil, rewrites the
// content line by line -- this is how redaction is applied
// without ever holding a whole log file in memory.
//
// fi, when non-nil, is the source file's os.FileInfo: the header is built
// from it via zip.FileInfoHeader so the entry keeps the file's real
// Modified time and permission bits, with only Name and Method overridden.
// fi is nil for synthetic entries with no backing file (manifest.json,
// README.txt, files under platform/), which instead get Modified set to
// time.Now() so they carry a real date rather than zip's 1979 zero-value
// sentinel.
func zipWriteEntry(zipWriter *zip.Writer, name string, r io.Reader, fi os.FileInfo, transform func(string) string) error {
	return zipWriteEntrySplit(zipWriter, name, r, fi, transform, bufio.ScanLines)
}

// zipWriteEntry for a log file, which a process may be writing as it is read:
// a transformed entry leaves out a last line without a newline. That line was
// cut off mid-write, and what is left of an id or an email in it matches no
// mask (client 01234567-89ab-cdef-0123-4567, synthetic.owner@exam).
func zipWriteLogFileEntry(zipWriter *zip.Writer, name string, r io.Reader, fi os.FileInfo, transform func(string) string) error {
	return zipWriteEntrySplit(zipWriter, name, r, fi, transform, scanCompleteLines)
}

// bufio.ScanLines without a last line that has no newline.
func scanCompleteLines(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && 0 < len(data) && bytes.IndexByte(data, '\n') < 0 {
		return len(data), nil, nil
	}
	return bufio.ScanLines(data, atEOF)
}

// zipWriteEntry, transforming the lines that split finds.
func zipWriteEntrySplit(zipWriter *zip.Writer, name string, r io.Reader, fi os.FileInfo, transform func(string) string, split bufio.SplitFunc) error {
	var hdr *zip.FileHeader
	if fi != nil {
		var err error
		hdr, err = zip.FileInfoHeader(fi)
		if err != nil {
			return err
		}
	} else {
		hdr = &zip.FileHeader{Modified: time.Now()}
	}
	hdr.Name = name
	hdr.Method = zip.Deflate

	w, err := zipWriter.CreateHeader(hdr)
	if err != nil {
		return err
	}
	if transform == nil {
		_, err = io.Copy(w, r)
		return err
	}
	scanner := bufio.NewScanner(r)
	scanner.Split(split)
	// glog caps a message at MaxLogMessageLen = 15000, but a line carrying a
	// backtrace can exceed the scanner's 64KiB default, and a truncated log is
	// a misleading one.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		if _, err := io.WriteString(w, transform(scanner.Text())+"\n"); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func toConnectPerformanceProfile(performanceProfile *PerformanceProfile) *connect.PerformanceProfile {
	if performanceProfile == nil {
		return nil
	}
	var connectWindowType connect.WindowType
	switch performanceProfile.WindowType {
	case WindowTypeQuality:
		connectWindowType = connect.WindowTypeQuality
	case WindowTypeSpeed:
		connectWindowType = connect.WindowTypeSpeed
	default:
		if IsFixedIpPerformanceProfile(performanceProfile) {
			// Fixed IP in Auto: one exit, chosen as Auto chooses the exit most
			// of its flows take first (https, udp and streaming; connect
			// selectWindowTypes), in the quality window
			connectWindowType = connect.WindowTypeQuality
		} else {
			// auto or unset: no fixed window type
			connectWindowType = connect.WindowTypeAuto
		}
	}
	p := &connect.PerformanceProfile{
		WindowType:            connectWindowType,
		WindowSize:            toConnectWindowSize(performanceProfile.WindowSize),
		AllowDirect:           performanceProfile.AllowDirect,
		PostQuantumEncryption: performanceProfile.PostQuantumEncryption,
		FixedIpBackup:         toConnectFixedIpBackup(installedFixedIpBackup(performanceProfile)),
	}
	return p
}

// The Fixed IP backup the profile installs: none with Unique IP, which keeps
// its unique exit rather than fall back to another, and none for a profile
// that is not Fixed IP (IsFixedIpPerformanceProfile), which has no fixed exit
// to fall back from: connect would ignore it, and a change of it would read as
// a change of the connection.
func installedFixedIpBackup(performanceProfile *PerformanceProfile) *FixedIpBackupSpec {
	if performanceProfile == nil || performanceProfile.UniqueIp || !IsFixedIpPerformanceProfile(performanceProfile) {
		return nil
	}
	return performanceProfile.FixedIpBackup
}

// Fixed IP's backup as connect's spec: its exit, else its place, else its
// collection. nil for none and for an id that does not parse.
func toConnectFixedIpBackup(backup *FixedIpBackupSpec) *connect.ProviderSpec {
	if backup == nil {
		return nil
	}
	parse := func(idStr string) *connect.Id {
		if idStr == "" {
			return nil
		}
		id, err := connect.ParseId(idStr)
		if err != nil {
			return nil
		}
		return &id
	}
	switch {
	case backup.ClientId != "":
		if clientId := parse(backup.ClientId); clientId != nil {
			return &connect.ProviderSpec{ClientId: clientId}
		}
	case backup.LocationId != "":
		if locationId := parse(backup.LocationId); locationId != nil {
			return &connect.ProviderSpec{LocationId: locationId}
		}
	case backup.LocationGroupId != "":
		if locationGroupId := parse(backup.LocationGroupId); locationGroupId != nil {
			return &connect.ProviderSpec{LocationGroupId: locationGroupId}
		}
	}
	return nil
}

// The connect profile the device installs for a profile: its Web or
// Streaming window held to the mobile memory policy (boundPerformanceProfileWindow).
// The device keeps and reports the profile as it was set.
func (self *DeviceLocal) installedPerformanceProfile(performanceProfile *PerformanceProfile) *connect.PerformanceProfile {
	if self.settings == nil {
		return toConnectPerformanceProfile(performanceProfile)
	}
	return toConnectPerformanceProfile(boundPerformanceProfileWindow(
		performanceProfile,
		self.settings.MemoryTargetByteCount,
		self.settings.LowMemoryProfile,
	))
}

// Holds a Web or Streaming window of a memory-targeted device to the providers
// the mobile memory policy gives Auto's quality window: 4 at the 24 MiB target
// and at iOS's 28, 5 at 32, 10 at 64 (mobileTargetScaledCount). The fewest
// follows the most down. Today's 2 to 4 and Fixed IP's one fit every target, so only a larger
// choice (LocalState.SetMaxProviders) is cut. Auto, a desktop and a server
// keep the profile as it is. Returns the profile itself when nothing is cut.
func boundPerformanceProfileWindow(
	performanceProfile *PerformanceProfile,
	memoryTargetByteCount ByteCount,
	mobile bool,
) *PerformanceProfile {
	if performanceProfile == nil || performanceProfile.WindowSize == nil ||
		!mobileMemoryPolicyEnabledForPlatform(memoryTargetByteCount, mobile) {
		return performanceProfile
	}
	switch performanceProfile.WindowType {
	case WindowTypeQuality, WindowTypeSpeed:
	default:
		return performanceProfile
	}
	bound := mobileTargetScaledCount(mobileQualityWindowSize, memoryTargetByteCount)
	windowSize := performanceProfile.WindowSize
	if windowSize.WindowSizeMax <= bound && windowSize.WindowSizeMin <= bound &&
		windowSize.WindowSizeHardMax <= bound {
		return performanceProfile
	}
	bounded := clonePerformanceProfile(performanceProfile)
	bounded.WindowSize.WindowSizeMax = min(windowSize.WindowSizeMax, bound)
	bounded.WindowSize.WindowSizeMin = min(windowSize.WindowSizeMin, bounded.WindowSize.WindowSizeMax)
	bounded.WindowSize.WindowSizeHardMax = min(windowSize.WindowSizeHardMax, bound)
	return bounded
}

func toConnectWindowSize(windowSize *WindowSizeSettings) connect.WindowSizeSettings {
	if windowSize == nil {
		return connect.DefaultWindowSizeSettings()
	}
	fixedWindowSize := 0
	if windowSize.WindowSizeMin == windowSize.WindowSizeMax {
		// fixed window size is a special mode that enforces a tigher window than just setting min=max
		// for simplicity, enable fixed window size in this case
		fixedWindowSize = windowSize.WindowSizeMin
	}
	return connect.WindowSizeSettings{
		WindowSizeMin:            windowSize.WindowSizeMin,
		WindowSizeMinP2pOnly:     windowSize.WindowSizeMinP2pOnly,
		WindowSizeMax:            windowSize.WindowSizeMax,
		WindowSizeHardMax:        windowSize.WindowSizeHardMax,
		FixedWindowSize:          fixedWindowSize,
		WindowSizeReconnectScale: windowSize.WindowSizeReconnectScale,
		KeepHealthiestCount:      windowSize.KeepHealthiestCount,
		Ulimit:                   windowSize.Ulimit,
	}
}

// The multi client's own check of the profile it would receive: no window
// size or count below zero, max at least min, and a fixed window with room for
// an exit. The device refuses any other profile before saving or applying it,
// so a caller's window size never reaches the connection. nil, the auto
// default, is valid.
func validatePerformanceProfile(performanceProfile *PerformanceProfile) error {
	if performanceProfile == nil {
		return nil
	}
	return toConnectPerformanceProfile(performanceProfile).Validate()
}

// Reads back a saved profile. Before the device refused them, a profile whose
// window the multi client cannot install could be saved from any caller. It
// reads back in auto mode, keeping its direct and post-quantum choices and the
// opt-out of nearby locations, instead of failing the load or reaching the
// connection.
func normalizeSavedPerformanceProfile(performanceProfile *PerformanceProfile) *PerformanceProfile {
	if validatePerformanceProfile(performanceProfile) == nil {
		return performanceProfile
	}
	return &PerformanceProfile{
		WindowType:            WindowTypeAuto,
		AllowDirect:           performanceProfile.AllowDirect,
		PostQuantumEncryption: performanceProfile.PostQuantumEncryption,
		StrictLocation:        performanceProfile.StrictLocation,
	}
}
