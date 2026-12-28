package sdk

// Memory bounds of the local user nats of a device on the iOS packet tunnel's
// memory policy (applyIosDeviceLocalSettings at the tunnel's 32-MiB target,
// iosPacketTunnelMemoryTargetByteCount, under the 32-MiB process sizing target
// the extension sets with SdkSetMemoryLimit). The extension is killed near a
// 50-MB footprint and runs for days, so a nat's flows must stay inside a
// bound the device's admission ledgers hold (dns, transfer root, dial,
// carriers: the soft limit less the runtime reserve, 18 MiB), however many
// flows its apps open.
//
// A device on that policy holds up to three local user nats:
//
//   - the fallback nat (newDeviceLocalProvider): the device's local route
//     while no window is up, built with the device whether or not it
//     provides. providerLocalUserNatSettingsForProfile sizes its flow caps from
//     the provider share, and its ledger is the device's nat ledger
//     (deviceLocalTransferMemory.nat, half the provider share, under the
//     transfer root);
//   - the provider exit nat (DeviceLocal.ensureRemoteUserNatProviderWithLock):
//     only while the device provides. The same settings and the same nat
//     ledger;
//   - the multi client's local nat (connect NewRemoteUserNatMultiClient): the
//     local route of a connected device, for a route-local rule or a safety
//     drop the local security bypass routes locally. The device passes it the
//     fallback nat's settings and the same nat ledger
//     (deviceMultiClientLocalUserNatSettings, connect
//     MultiClientSettings.LocalUserNatSettings). Before, connect built it from
//     DefaultLocalUserNatSettings, sized from the process target, with no
//     ledger, so only its flow caps bound it.
//
// The tunnel nat, the multi client's flow table and the upgrade mux's stack
// are not local user nats; their bounds are tested in connect.
//
// The flows run over in-memory upstreams through the dial seams the device
// passes its nats (LocalDialContextSettings, ProviderDialContextSettings). ICMP
// echo is not driven: its backend has no seam outside connect. A nat with a
// ledger charges its echo flows to the same ledger (connect
// boundedNatMemorySettings).

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

const memoryBoundIosNatMib = 1024 * 1024

// The packet tunnel's process sizing target (apple
// TunnelDeviceMemoryTarget.processBudgetByteCount), which SdkSetMemoryLimit
// hands connect before the device exists. connect's default nat settings are
// sized from it.
const memoryBoundIosNatProcessTargetByteCount = ByteCount(32 * 1024 * 1024)

// A bound on the claim of a flow's opening packet, which a nat takes beside
// the flow's own: the packet's pooled root, 2 KiB at most for the packets
// these tests send, and its queue item.
const memoryBoundIosNatPacketClaimByteCount = ByteCount(4 * 1024)

// Sets the extension's process sizing target for the test, as
// SdkSetMemoryLimit does, without its runtime limit and pool changes.
func memoryBoundIosNatSetProcessTarget(t *testing.T) {
	t.Helper()
	previous := connect.MemoryBudget()
	connect.SetMemoryBudget(memoryBoundIosNatProcessTargetByteCount)
	t.Cleanup(func() { connect.SetMemoryBudget(previous) })
}

// The in-memory upstreams the nats dial, counted by destination host and by
// network. Each source sends to its own host, so a host count is a per-source
// count. Safe for concurrent use.
type memoryBoundIosNatUpstreams struct {
	// the host whose reads are reported on anchorPayloads; empty for none
	anchorHost     string
	anchorPayloads chan string
	// each dial's and each close's address, and the address of each other
	// upstream on its first read; nil for none
	dials    chan string
	closes   chan string
	openings chan string

	stateLock         sync.Mutex
	hostOpenCounts    map[string]int
	networkOpenCounts map[string]int
	openCount         int
}

// Upstreams that report nothing, for a synctest bubble.
func newMemoryBoundIosNatUpstreams() *memoryBoundIosNatUpstreams {
	return &memoryBoundIosNatUpstreams{
		hostOpenCounts:    map[string]int{},
		networkOpenCounts: map[string]int{},
	}
}

// Upstreams that report every dial and close, what anchorHost reads, and the
// first read of every other upstream, for a test on real time. eventCount
// bounds the events the test leaves unread.
func newMemoryBoundIosNatReportingUpstreams(anchorHost string, eventCount int) *memoryBoundIosNatUpstreams {
	upstreams := newMemoryBoundIosNatUpstreams()
	upstreams.anchorHost = anchorHost
	upstreams.anchorPayloads = make(chan string, eventCount)
	upstreams.dials = make(chan string, eventCount)
	upstreams.closes = make(chan string, eventCount)
	upstreams.openings = make(chan string, eventCount)
	return upstreams
}

// Counts one upstream open, and returns its idempotent close.
func (self *memoryBoundIosNatUpstreams) open(network string, address string, host string) func() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.hostOpenCounts[host] += 1
		self.networkOpenCounts[network] += 1
		self.openCount += 1
	}()
	if self.dials != nil {
		self.dials <- address
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.hostOpenCounts[host] -= 1
				if self.hostOpenCounts[host] == 0 {
					delete(self.hostOpenCounts, host)
				}
				self.networkOpenCounts[network] -= 1
				self.openCount -= 1
			}()
			if self.closes != nil {
				self.closes <- address
			}
		})
	}
}

// The open upstreams, the most open to one host, and the open udp and tcp
// upstreams.
func (self *memoryBoundIosNatUpstreams) counts() (openCount int, maxHostOpenCount int, udpOpenCount int, tcpOpenCount int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, hostOpenCount := range self.hostOpenCounts {
		maxHostOpenCount = max(maxHostOpenCount, hostOpenCount)
	}
	return self.openCount, maxHostOpenCount, self.networkOpenCounts["udp"], self.networkOpenCounts["tcp"]
}

// The dial seam: an in-memory upstream whose far end discards what the flow
// writes, or reports it for the anchor host.
func (self *memoryBoundIosNatUpstreams) dial(ctx context.Context, network string, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	local, remote := net.Pipe()
	if host == self.anchorHost {
		go func() {
			defer remote.Close()
			// one write of the flow is one datagram
			buffer := make([]byte, 2048)
			for {
				n, err := remote.Read(buffer)
				if err != nil {
					return
				}
				self.anchorPayloads <- string(buffer[:n])
			}
		}()
	} else {
		go func() {
			defer remote.Close()
			// a small buffer, so a parked upstream adds little to a heap
			// measure (io.Discard would park 8 KiB)
			buffer := make([]byte, 64)
			opening := self.openings != nil
			for {
				if _, err := remote.Read(buffer); err != nil {
					return
				}
				if opening {
					opening = false
					self.openings <- address
				}
			}
		}()
	}
	return &memoryBoundIosNatConn{
		Conn:    local,
		release: self.open(network, address, host),
	}, nil
}

// An upstream that uncounts itself when the flow closes it.
type memoryBoundIosNatConn struct {
	net.Conn
	release func()
}

func (self *memoryBoundIosNatConn) Close() error {
	err := self.Conn.Close()
	self.release()
	return err
}

// The packet that opens one flow of a protocol, from sourceIp:sourcePort to
// destinationIp:destinationPort.
type memoryBoundIosNatPacket func(sourceIp net.IP, sourcePort int, destinationIp net.IP, destinationPort int) []byte

func memoryBoundIosNatUdpPacket(sourceIp net.IP, sourcePort int, destinationIp net.IP, destinationPort int) []byte {
	return craftIpv4Packet(connect.IpProtocolUdp, sourceIp, sourcePort, destinationIp, destinationPort, false, []byte("ping"))
}

func memoryBoundIosNatTcpPacket(sourceIp net.IP, sourcePort int, destinationIp net.IP, destinationPort int) []byte {
	return craftIpv4Packet(connect.IpProtocolTcp, sourceIp, sourcePort, destinationIp, destinationPort, true, nil)
}

// The fallback nat and the provider exit nat, built as the device builds them
// on the iOS policy at the tunnel's 32-MiB target and at 28 MiB, the floor of
// the receive-backed tier (deviceLocalReceiveBackingEnabled) and a target
// below the 32-MiB soft limit, share the device's nat ledger. Flows of each
// protocol go to once and four times each nat's global cap, alternating
// between the two nats, the fallback nat's from the device and the exit nat's
// from four remote sources. After every packet the nat ledger, and the
// transfer root above it, are within their totals, and those totals within
// the device's admission target. The ledger, not a flow cap, is what refuses
// flows: it fills to within one flow and its opening packet of the room new
// flows leave for data while every cap still has room, so what the nats hold is
// the same in every round however many flows were opened. Idle flows are reaped
// with every claim they held.
//
// The nats are rebuilt in a synctest bubble from the device's own settings
// with the device's constructor (providerLocalUserNatSettingsForProfile and
// the nat ledger as their MemoryBudget), and the real device's fallback nat is
// checked to hold the same fixed claim in its own nat ledger. One change: the
// udp readiness workers (SocketReadShardCount) are off, since an in-memory
// upstream has no descriptor to poll, a flow over one reads on its own
// worker either way, and a worker parked in the poller's system call is never
// idle to the bubble. No claim depends on it.
//
// Here the exit nat's connections are held in the nat ledger too. The device
// gives them a ledger of their own (DeviceLocalSettings.exitFlowMemoryTargetFraction,
// TestSharingPhoneHasRoomForOthersPages).
func TestMemoryBoundIosDeviceLocalNatEgressNatsStayInTheDeviceNatLedger(t *testing.T) {
	memoryBoundIosNatSetProcessTarget(t)
	fixture := testingAuthClientShapeSpace(t)
	for _, target := range []ByteCount{28 * memoryBoundIosNatMib, iosPacketTunnelMemoryTargetByteCount} {
		targetMib := target / memoryBoundIosNatMib
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(target, "android", true)
		settings.DisableLogging = true
		device := newSettingsOwnershipDevice(t, fixture, settings, true)
		memory := device.transferMemory
		if memory == nil || memory.dialBudget() == nil || device.provider == nil || device.provider.LocalUserNat() == nil {
			t.Fatalf("at %d MiB the iOS policy built no transfer root, dial ledger or fallback nat", targetMib)
		}
		// the device's fallback nat holds its fixed claim in the nat ledger
		natFixedByteCount := memory.nat.UsedByteCount()
		if natFixedByteCount <= 0 {
			t.Fatalf("at %d MiB the device's fallback nat holds nothing in the nat ledger", targetMib)
		}
		softLimit := ByteCount(device.settings.RuntimeSoftLimitByteCount)
		runtimeReserve := ByteCount(device.settings.RuntimeReserveByteCount)
		admissionTarget := softLimit - runtimeReserve
		ledgerTotal := device.dnsMemoryTarget.Capacity() + memory.root.TotalByteCount() +
			memory.dialBudget().TotalByteCount() + device.platformTransportBudget.Stats().TotalByteCount
		if softLimit <= 0 || runtimeReserve <= 0 || admissionTarget < ledgerTotal ||
			memory.root.TotalByteCount() < memory.nat.TotalByteCount() {
			t.Fatalf("at %d MiB the ledgers allow %d (root %d, nat %d), past the admission target %d (soft limit %d less reserve %d)",
				targetMib, ledgerTotal, memory.root.TotalByteCount(), memory.nat.TotalByteCount(), admissionTarget, softLimit, runtimeReserve)
		}
		synctest.Test(t, func(t *testing.T) {
			testMemoryBoundIosDeviceEgressNats(t, device, natFixedByteCount)
		})
	}
}

// One protocol's flows through the device's two egress nats.
type memoryBoundIosEgressNatProtocol struct {
	name        string
	userLimit   int
	globalLimit int
	idleTimeout time.Duration
	packet      memoryBoundIosNatPacket
}

// The bubble half of TestMemoryBoundIosDeviceLocalNatEgressNatsStayInTheDeviceNatLedger.
func testMemoryBoundIosDeviceEgressNats(t *testing.T, device *DeviceLocal, natFixedByteCount ByteCount) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	upstreams := newMemoryBoundIosNatUpstreams()
	dialContextSettings := &connect.DialContextSettings{DialContext: upstreams.dial}
	// a ledger tree like the device's, owned by the bubble
	memory := newDeviceLocalTransferMemoryForPlatform(device.settings, device.settings.LowMemoryProfile)
	if memory.nat.TotalByteCount() != device.transferMemory.nat.TotalByteCount() ||
		memory.root.TotalByteCount() != device.transferMemory.root.TotalByteCount() {
		t.Fatalf("the rebuilt ledgers (nat %d, root %d) are not the device's (nat %d, root %d)",
			memory.nat.TotalByteCount(), memory.root.TotalByteCount(),
			device.transferMemory.nat.TotalByteCount(), device.transferMemory.root.TotalByteCount())
	}
	natTotal := memory.nat.TotalByteCount()
	_, _, _, providerShare := deviceMemoryShares(device.settings)

	// as newDeviceLocalProvider (fallback) and
	// ensureRemoteUserNatProviderWithLock (exit) build them
	var natSettings *connect.LocalUserNatSettings
	newNat := func(tag string, exit bool) *connect.LocalUserNat {
		settings := providerLocalUserNatSettingsForProfile(
			providerShare,
			device.settings.MemoryTargetByteCount,
			mobileRuntime() || device.transferMemory != nil,
			connect.NewNoopLogger(),
			dialContextSettings,
		)
		if exit {
			applyProviderExitEgress(settings, device.networkSpace, dialContextSettings)
		}
		settings.MemoryBudget = memory.nat
		settings.UdpBufferSettings.SocketReadShardCount = 0
		nat, err := connect.TryNewLocalUserNat(ctx, tag, settings)
		if err != nil {
			t.Fatalf("the %s nat was refused: %v", tag, err)
		}
		natSettings = settings
		return nat
	}
	fallback := newNat("fallback", false)
	exit := newNat("exit", true)
	if used := memory.nat.UsedByteCount(); used != 2*natFixedByteCount {
		t.Fatalf("the two nats hold %d bytes, want two fixed claims of %d, the device's own fallback nat's", used, natFixedByteCount)
	}
	fixedByteCount := 2 * natFixedByteCount
	defer func() {
		cancel()
		for _, nat := range []*connect.LocalUserNat{fallback, exit} {
			if err := nat.CloseAndWait(context.Background()); err != nil {
				t.Errorf("nat close: %v", err)
			}
		}
		if used := memory.nat.UsedByteCount(); used != 0 {
			t.Errorf("the closed nats hold %d bytes", used)
		}
		if stats := memory.nat.Stats(); stats.ReservedByteCount != stats.ReleasedByteCount {
			t.Errorf("the nat ledger reserved %d and released %d", stats.ReservedByteCount, stats.ReleasedByteCount)
		}
	}()

	// the fallback nat's flows come from the device, the exit nat's from
	// remote sources; each source sends to its own host
	const exitSourceCount = 4
	deviceSource := connect.SourceId(device.clientId)
	exitSources := make([]connect.TransferPath, exitSourceCount)
	for s := range exitSources {
		exitSources[s] = connect.SourceId(connect.NewId())
	}
	sourceIp := net.IPv4(192, 0, 2, 10).To4()
	destinationIpOf := func(s int) net.IP {
		return net.IPv4(203, 0, 113, byte(1+s)).To4()
	}

	for _, c := range []memoryBoundIosEgressNatProtocol{
		{
			name:        "udp",
			userLimit:   natSettings.UdpBufferSettings.UserLimit,
			globalLimit: natSettings.UdpBufferSettings.GlobalLimit,
			idleTimeout: natSettings.UdpBufferSettings.IdleTimeout,
			packet:      memoryBoundIosNatUdpPacket,
		},
		{
			name:        "tcp",
			userLimit:   natSettings.TcpBufferSettings.UserLimit,
			globalLimit: natSettings.TcpBufferSettings.GlobalLimit,
			idleTimeout: natSettings.TcpBufferSettings.IdleTimeout,
			packet:      memoryBoundIosNatTcpPacket,
		},
	} {
		if c.userLimit <= 0 || c.globalLimit <= 0 || c.idleTimeout <= 0 {
			t.Fatalf("%s: the egress nats have caps %d and %d and idle %v, want caps", c.name, c.userLimit, c.globalLimit, c.idleTimeout)
		}
		peakOpenCounts := []int{}
		for _, scale := range []int{1, 4} {
			flowCount := scale * c.globalLimit
			peakOpenCount := 0
			peakHostOpenCount := 0
			peakUsed := ByteCount(0)
			openCountAtPeakUsed := 0
			for i := range flowCount {
				nat := fallback
				source := deviceSource
				s := 0
				if i%2 == 1 {
					nat = exit
					s = 1 + (i/2)%exitSourceCount
					source = exitSources[s-1]
				}
				// the network relationship: the exit's destination guard
				// refuses the documentation addresses to the public one, and no
				// claim depends on the relationship
				packet := connect.MessagePoolCopy(c.packet(sourceIp, 10000+i, destinationIpOf(s), 443))
				if !nat.SendPacket(source, protocol.ProvideMode_Network, packet, time.Second) {
					connect.MessagePoolReturn(packet)
					t.Fatalf("%s x%d flow %d: the nat refused the packet", c.name, scale, i)
				}
				synctest.Wait()

				openCount, maxHostOpenCount, _, _ := upstreams.counts()
				used := memory.nat.UsedByteCount()
				if natTotal < used || memory.root.TotalByteCount() < memory.root.UsedByteCount() {
					t.Fatalf("%s x%d flow %d: the nat ledger holds %d of %d, the root %d of %d",
						c.name, scale, i, used, natTotal, memory.root.UsedByteCount(), memory.root.TotalByteCount())
				}
				if 2*c.globalLimit < openCount || c.userLimit < maxHostOpenCount {
					t.Fatalf("%s x%d flow %d: %d upstreams open, %d for one source, over the caps %d and %d",
						c.name, scale, i, openCount, maxHostOpenCount, 2*c.globalLimit, c.userLimit)
				}
				peakOpenCount = max(peakOpenCount, openCount)
				peakHostOpenCount = max(peakHostOpenCount, maxHostOpenCount)
				if peakUsed < used {
					peakUsed = used
					openCountAtPeakUsed = openCount
				}
			}
			if openCountAtPeakUsed <= 0 || flowCount <= peakOpenCount {
				t.Fatalf("%s x%d: %d flows held at most %d open, want the ledger to refuse some", c.name, scale, flowCount, peakOpenCount)
			}
			// every flow of one protocol claims the same, and the ledger holds
			// no room for one more, with its opening packet, beside what new
			// flows leave for data, while every cap has room; that much stays
			// free
			dataRoomByteCount := connect.NatFlowDataRoomByteCount()
			flowClaim := (peakUsed - fixedByteCount) / ByteCount(openCountAtPeakUsed)
			if flowClaim <= 0 || flowClaim+memoryBoundIosNatPacketClaimByteCount+dataRoomByteCount <= natTotal-peakUsed {
				t.Fatalf("%s x%d: the nat ledger peaked at %d of %d with %d flows of %d each, want it filled to within one flow and its packet beside the %d they leave for data",
					c.name, scale, peakUsed, natTotal, openCountAtPeakUsed, flowClaim, dataRoomByteCount)
			}
			if natTotal-peakUsed < dataRoomByteCount {
				t.Fatalf("%s x%d: %d flows leave the nat ledger %d of %d free, want the %d new flows leave for data",
					c.name, scale, openCountAtPeakUsed, natTotal-peakUsed, natTotal, dataRoomByteCount)
			}
			if c.userLimit <= peakHostOpenCount || c.globalLimit <= peakOpenCount {
				t.Fatalf("%s x%d: peak %d upstreams and %d for one source reached the caps %d and %d, want the ledger to bind first",
					c.name, scale, peakOpenCount, peakHostOpenCount, c.globalLimit, c.userLimit)
			}
			peakOpenCounts = append(peakOpenCounts, peakOpenCount)
			t.Logf("%s x%d (%d flows): peak %d upstreams, %d for one source; nat ledger %d of %d (fixed %d, %d a flow); the caps alone (%d a nat, %d a source) allow %.1f MiB",
				c.name, scale, flowCount, peakOpenCount, peakHostOpenCount, peakUsed, natTotal, fixedByteCount, flowClaim,
				c.globalLimit, c.userLimit, float64(fixedByteCount+ByteCount(2*c.globalLimit)*flowClaim)/memoryBoundIosNatMib)

			// idle flows are reaped with every claim they held
			time.Sleep(2 * c.idleTimeout)
			synctest.Wait()
			if openCount, _, _, _ := upstreams.counts(); openCount != 0 {
				t.Fatalf("%s x%d: %d upstreams still open after the idle timeout", c.name, scale, openCount)
			}
			if used := memory.nat.UsedByteCount(); used != fixedByteCount {
				t.Fatalf("%s x%d: the idle nats hold %d bytes, want their fixed claims %d", c.name, scale, used, fixedByteCount)
			}
		}
		for _, peakOpenCount := range peakOpenCounts[1:] {
			if peakOpenCount != peakOpenCounts[0] {
				t.Fatalf("%s: peak upstreams by round %v grew with the input", c.name, peakOpenCounts)
			}
		}
	}
}

// The multi client's local nat profile at the process target, as connect
// builds it (NewRemoteUserNatMultiClient: DefaultLocalUserNatSettings with no
// per-source cap): its global caps, and the claim connect charges one udp and
// one tcp flow of it once a nat of the profile has a ledger.
type memoryBoundIosNatMultiClientProfile struct {
	udpGlobalLimit  int
	tcpGlobalLimit  int
	icmpGlobalLimit int
	udpClaim        ByteCount
	tcpClaim        ByteCount
}

// Measures the profile on a nat of it given a probe ledger, in a synctest
// bubble.
func memoryBoundIosNatMultiClientProfileOf(t *testing.T) memoryBoundIosNatMultiClientProfile {
	t.Helper()
	var profile memoryBoundIosNatMultiClientProfile
	// the message pools start their process-long stats worker on first use,
	// which must not be the bubble's
	connect.MessagePoolReturn(connect.MessagePoolCopy([]byte{0}))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		upstreams := newMemoryBoundIosNatUpstreams()
		dialContextSettings := &connect.DialContextSettings{DialContext: upstreams.dial}
		settings := connect.DefaultLocalUserNatSettings()
		settings.UdpBufferSettings.UserLimit = 0
		settings.TcpBufferSettings.UserLimit = 0
		settings.Log = connect.NewNoopLogger()
		settings.UdpBufferSettings.DialContextSettings = dialContextSettings
		settings.TcpBufferSettings.DialContextSettings = dialContextSettings
		profile.udpGlobalLimit = settings.UdpBufferSettings.GlobalLimit
		profile.tcpGlobalLimit = settings.TcpBufferSettings.GlobalLimit
		profile.icmpGlobalLimit = settings.IcmpBufferSettings.GlobalLimit
		if profile.udpGlobalLimit <= 0 || profile.tcpGlobalLimit <= 0 {
			t.Fatalf("the multi client's nat profile has udp cap %d and tcp cap %d at the process target", profile.udpGlobalLimit, profile.tcpGlobalLimit)
		}

		probe := connect.NewTransferMemoryBudget(64 * memoryBoundIosNatMib)
		settings.MemoryBudget = probe
		nat, err := connect.TryNewLocalUserNat(ctx, "probe", settings)
		if err != nil {
			t.Fatal(err)
		}
		fixedByteCount := probe.UsedByteCount()
		source := connect.SourceId(connect.NewId())
		sourceIp := net.IPv4(192, 0, 2, 10).To4()
		destinationIp := net.IPv4(203, 0, 113, 1).To4()
		send := func(packet []byte) {
			packet = connect.MessagePoolCopy(packet)
			if !nat.SendPacket(source, protocol.ProvideMode_Network, packet, time.Second) {
				connect.MessagePoolReturn(packet)
				t.Fatal("the probe nat refused the packet")
			}
			synctest.Wait()
		}
		send(memoryBoundIosNatUdpPacket(sourceIp, 10000, destinationIp, 443))
		profile.udpClaim = probe.UsedByteCount() - fixedByteCount
		send(memoryBoundIosNatTcpPacket(sourceIp, 10001, destinationIp, 443))
		profile.tcpClaim = probe.UsedByteCount() - fixedByteCount - profile.udpClaim
		if _, _, udpOpenCount, tcpOpenCount := upstreams.counts(); udpOpenCount != 1 || tcpOpenCount != 1 ||
			profile.udpClaim <= 0 || profile.tcpClaim <= 0 {
			t.Fatalf("the probe nat opened %d udp and %d tcp upstreams with claims %d and %d", udpOpenCount, tcpOpenCount, profile.udpClaim, profile.tcpClaim)
		}

		cancel()
		if err := nat.CloseAndWait(context.Background()); err != nil {
			t.Errorf("probe nat close: %v", err)
		}
	})
	return profile
}

// The multi client's local nat of a connected device on the iOS policy at the
// tunnel's 32-MiB target, the local route of everything a route-local rule
// matches. Through the real device and the multi client it builds, with an
// empty generator (nothing egresses to a provider) and a route-local rule for
// every IPv4 destination, new flows go to that nat: udp to a quarter past its
// global cap, then tcp to a quarter past its own. The flows it holds must be
// charged to the device's transfer root, as the fallback and exit nats' are to
// the nat ledger under it, and so stay within the device's admission target.
//
// Each new flow is followed by a datagram on an anchor flow. The nat admits
// packets on one dispatch shard in order, so the anchor's upstream reading
// that datagram orders the test after the nat's admission of the new flow,
// though not after a udp flow's open, which is on a goroutine of its own. A
// flow the nat holds reads its opening datagram on its upstream; a flow its
// ledger refused, at admission or as its open grew its claim, is in the nat's
// ledger refusal count and holds no upstream. A nat without a ledger refuses
// no flow, its caps evict the least recently active one, never the anchor,
// which every new flow refreshes. The waits are on those events, with a
// failsafe.
//
// The reference claims are connect's own for a flow of the nat's profile,
// taken from a nat of that profile given a ledger
// (memoryBoundIosNatMultiClientProfileOf). ICMP, whose echo backend has no
// seam outside connect, is not driven; its cap is reported.
//
// The upgrade mux is off, as the proxy service builds its devices: it claims
// dns and http, which these flows are not, and forwards the rest to the multi
// client.
//
// The root cause: the nat charged no ledger, and MultiClientSettings had no
// field for one. Every flow was admitted and it plateaued at its caps, 1,024
// udp and 256 tcp flows (icmp 256), 42.6 MiB at connect's claims (about 49
// with icmp's), while the transfer root was charged nothing for them. With
// the device's nat ledger the nat holds what that ledger admits, about 28 udp
// flows at 32 MiB beside the fallback nat, and refuses the rest.
func TestMemoryBoundIosDeviceLocalNatMultiClientLocalRouteStaysInTheDeviceLedger(t *testing.T) {
	memoryBoundIosNatSetProcessTarget(t)
	profile := memoryBoundIosNatMultiClientProfileOf(t)
	udpFlowCount := profile.udpGlobalLimit + profile.udpGlobalLimit/4
	tcpFlowCount := profile.tcpGlobalLimit + profile.tcpGlobalLimit/4

	anchorIp := net.IPv4(198, 51, 100, 1).To4()
	udpDestinationIp := net.IPv4(203, 0, 113, 10).To4()
	tcpDestinationIp := net.IPv4(203, 0, 113, 11).To4()
	upstreams := newMemoryBoundIosNatReportingUpstreams(anchorIp.String(), 4*(1+udpFlowCount+tcpFlowCount))

	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "android", true)
	settings.DisableLogging = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return &testingDnsOwnerGenerator{}
	}
	settings.LocalDialContextSettings = &connect.DialContextSettings{DialContext: upstreams.dial}
	// the flows go past the nat's caps one barrier at a time, faster than the
	// flow opener rate admits them (device_local_flow_opener.go); this test is
	// of the ledger the nat charges, not of the admission before it
	settings.flowOpenerRate = nil
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, fixture.initialJwt, "ios-local-nat", "test", "0",
		fixture.instanceId, settings, connect.NewId(), true,
	)
	if err != nil {
		t.Fatalf("build the device: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := device.CloseAndWait(ctx); err != nil {
			t.Errorf("join the device: %v", err)
		}
	})
	memory := device.transferMemory
	if memory == nil || memory.dialBudget() == nil {
		t.Fatal("the iOS policy built no transfer root or dial ledger")
	}
	admissionTarget := ByteCount(device.settings.RuntimeSoftLimitByteCount - device.settings.RuntimeReserveByteCount)
	device.SetUpgradeMuxSettings(nil)
	hosts := NewStringList()
	hosts.Add("0.0.0.0/0")
	overrides := NewBlockActionOverrideList()
	overrides.Add(NewRouteLocallyOverride(NewId(), hosts))
	device.SetBlockActionOverrides(overrides)
	device.SetConnectLocation(testingStoredLocation("ios-local-nat"))

	tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()
	if tunIp == nil {
		t.Fatalf("the device's tun address %q is not IPv4", device.TunnelLocalAddress())
	}
	send := func(packet []byte) {
		t.Helper()
		if !device.SendPacket(packet, int32(len(packet))) {
			t.Fatal("the device did not take a packet")
		}
	}
	const eventTimeout = 30 * time.Second
	waitEvent := func(events chan string, want string, what string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("%s: got %s, want %s", what, got, want)
			}
		case <-time.After(eventTimeout):
			t.Fatalf("%s: nothing after %v", what, eventTimeout)
		}
	}
	markerCount := 0
	barrier := func() {
		t.Helper()
		markerCount += 1
		marker := fmt.Sprintf("marker-%d", markerCount)
		send(craftIpv4Packet(connect.IpProtocolUdp, tunIp, 29999, anchorIp, 443, false, []byte(marker)))
		waitEvent(upstreams.anchorPayloads, marker, "the anchor")
	}

	var heapBefore runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&heapBefore)
	rootBefore := memory.root.UsedByteCount()
	// the first marker opens the anchor, whose admission shows whether the nat
	// charges a ledger
	barrier()
	waitEvent(upstreams.dials, net.JoinHostPort(anchorIp.String(), "443"), "the anchor's dial")
	ledgered := profile.udpClaim/2 <= memory.root.UsedByteCount()-rootBefore

	// A held flow holds its upstream once that upstream has read the flow's
	// opening datagram, for udp, or has been dialed, for tcp, whose syn
	// carries nothing. The nat refuses a tcp flow when it admits it. A udp
	// flow of a nat with readiness workers (the fallback nat's profile) opens
	// on a goroutine of its own, and over an in-memory upstream, which the
	// workers cannot poll, grows its claim there to its own reader's and runs
	// it on that upstream (connect UdpSequence.openSharedSocket), so the
	// ledger may refuse it after the anchor's datagram, and after its dial;
	// the nat closes that upstream before it counts the refusal. Each flow
	// has its own address, so an event for another address is a udp flow's
	// dial seen in the tcp round.
	waitHeldOrRefused := func(events chan string, want string, refusals func() uint64, refusedBefore uint64, what string) bool {
		t.Helper()
		poll := time.NewTicker(time.Millisecond)
		defer poll.Stop()
		failsafe := time.After(eventTimeout)
		for {
			if refusedBefore < refusals() {
				return false
			}
			select {
			case got := <-events:
				if got == want {
					return true
				}
			case <-poll.C:
			case <-failsafe:
				t.Fatalf("%s: neither open nor refused after %v", what, eventTimeout)
			}
		}
	}
	udpRefusals := func() uint64 {
		stats, _ := device.localRouteNatStats()
		return stats.UdpFlowLedgerRefusalCount
	}
	tcpRefusals := func() uint64 {
		stats, _ := device.localRouteNatStats()
		return stats.TcpFlowLedgerRefusalCount
	}
	drive := func(name string, flowCount int, packet memoryBoundIosNatPacket, opened chan string, refusals func() uint64, sourcePortBase int, destinationIp net.IP, destinationPortBase int) int {
		t.Helper()
		admittedCount := 0
		for i := range flowCount {
			refusedBefore := refusals()
			destinationPort := destinationPortBase + i
			send(packet(tunIp, sourcePortBase+i, destinationIp, destinationPort))
			barrier()
			if waitHeldOrRefused(opened, net.JoinHostPort(destinationIp.String(), fmt.Sprint(destinationPort)), refusals, refusedBefore, fmt.Sprintf("%s flow %d's upstream", name, i)) {
				admittedCount += 1
			}
		}
		return admittedCount
	}
	// the anchor is one of the udp flows
	admittedUdpCount := 1 + drive("udp", udpFlowCount, memoryBoundIosNatUdpPacket, upstreams.openings, udpRefusals, 30000, udpDestinationIp, 10000)
	admittedTcpCount := drive("tcp", tcpFlowCount, memoryBoundIosNatTcpPacket, upstreams.dials, tcpRefusals, 40000, tcpDestinationIp, 20000)

	// past a cap each new flow evicted one; wait for their upstreams to close
	heldUdpCount := min(profile.udpGlobalLimit, admittedUdpCount)
	heldTcpCount := min(profile.tcpGlobalLimit, admittedTcpCount)
	for i := range (admittedUdpCount - heldUdpCount) + (admittedTcpCount - heldTcpCount) {
		select {
		case <-upstreams.closes:
		case <-time.After(eventTimeout):
			t.Fatalf("eviction %d: no upstream closed after %v", i, eventTimeout)
		}
	}
	barrier()
	_, _, udpOpenCount, tcpOpenCount := upstreams.counts()
	if udpOpenCount != heldUdpCount || tcpOpenCount != heldTcpCount {
		t.Fatalf("%d udp and %d tcp flows admitted hold %d and %d upstreams open, want %d and %d (caps %d and %d)",
			admittedUdpCount, admittedTcpCount, udpOpenCount, tcpOpenCount, heldUdpCount, heldTcpCount, profile.udpGlobalLimit, profile.tcpGlobalLimit)
	}

	charged := memory.root.UsedByteCount() - rootBefore
	claimed := ByteCount(heldUdpCount)*profile.udpClaim + ByteCount(heldTcpCount)*profile.tcpClaim
	var heapAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&heapAfter)
	heldCount := int64(heldUdpCount + heldTcpCount)
	t.Logf("ledgered %t: %d of %d udp and %d of %d tcp flows admitted, %d and %d held (the default profile's caps udp %d, tcp %d, icmp %d); transfer root %d of %d, %d charged for them; connect's claims %d a udp flow, %d a tcp flow, %.1f MiB for the held flows; heap +%.1f MiB, stacks +%.1f MiB (%d and %d bytes a held flow)",
		ledgered, admittedUdpCount, 1+udpFlowCount, admittedTcpCount, tcpFlowCount, heldUdpCount, heldTcpCount,
		profile.udpGlobalLimit, profile.tcpGlobalLimit, profile.icmpGlobalLimit,
		memory.root.UsedByteCount(), memory.root.TotalByteCount(), charged,
		profile.udpClaim, profile.tcpClaim, float64(claimed)/memoryBoundIosNatMib,
		float64(int64(heapAfter.HeapAlloc)-int64(heapBefore.HeapAlloc))/memoryBoundIosNatMib,
		float64(int64(heapAfter.StackInuse)-int64(heapBefore.StackInuse))/memoryBoundIosNatMib,
		(int64(heapAfter.HeapAlloc)-int64(heapBefore.HeapAlloc))/heldCount,
		(int64(heapAfter.StackInuse)-int64(heapBefore.StackInuse))/heldCount)
	// within one flow's claim, for what the device's other owners move
	if charged+profile.udpClaim < claimed {
		t.Fatalf("the multi client's local nat holds %d udp and %d tcp flows, and the device's transfer root holds %d bytes for them: at connect's claims (%d a udp flow, %d a tcp flow) they hold %.1f MiB that no device ledger charges, past the %.1f-MiB root and the %.0f-MiB admission target",
			heldUdpCount, heldTcpCount, charged, profile.udpClaim, profile.tcpClaim,
			float64(claimed)/memoryBoundIosNatMib, float64(memory.root.TotalByteCount())/memoryBoundIosNatMib,
			float64(admissionTarget)/memoryBoundIosNatMib)
	}
}
