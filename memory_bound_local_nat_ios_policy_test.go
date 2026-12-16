package sdk

// Memory bounds of the local user nats of a device on the iOS packet tunnel's
// memory policy (applyIosDeviceLocalSettings at the tunnel's 28-MiB target
// and at 32, under the 32-MiB process sizing target the extension sets with
// SdkSetMemoryLimit). The extension is killed near a 50-MB footprint and runs
// for days, so a nat's flows must stay inside a bound the device's admission
// ledgers hold (dns, transfer root, dial, carriers: the soft limit less the
// runtime reserve, 18 MiB), however many flows its apps open.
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
//     drop the local security bypass routes locally. connect builds it from
//     DefaultLocalUserNatSettings, sized from the process target, with no
//     ledger (LocalUserNatSettings.MemoryBudget nil) and no per-source cap.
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
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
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
	// each dial's and each close's address; nil for none
	dials  chan string
	closes chan string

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
			for {
				if _, err := remote.Read(buffer); err != nil {
					return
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
// on the iOS policy at 28 and 32 MiB, share the device's nat ledger. Flows of
// each protocol go to once and four times each nat's global cap, alternating
// between the two nats, the fallback nat's from the device and the exit nat's
// from four remote sources. After every packet the nat ledger, and the
// transfer root above it, are within their totals, and those totals within
// the device's admission target. The ledger, not a flow cap, is what refuses
// flows: it fills to within one flow and its opening packet while every cap
// still has room, so what the nats hold is the same in every round however
// many flows were opened. Idle flows are reaped with every claim they held.
//
// The nats are rebuilt in a synctest bubble from the device's own settings
// with the device's constructor (providerLocalUserNatSettingsForProfile and
// the nat ledger as their MemoryBudget), and the real device's fallback nat is
// checked to hold the same fixed claim in its own nat ledger. One change: the
// udp readiness workers (SocketReadShardCount) are off, since an in-memory
// upstream has no descriptor to poll, a flow over one reads on its own
// worker either way, and a worker parked in the poller's system call is never
// idle to the bubble. No claim depends on it.
func TestMemoryBoundIosDeviceLocalNatEgressNatsStayInTheDeviceNatLedger(t *testing.T) {
	memoryBoundIosNatSetProcessTarget(t)
	fixture := testingAuthClientShapeSpace(t)
	for _, targetMib := range []ByteCount{28, 32} {
		target := targetMib * memoryBoundIosNatMib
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
			// no room for one more, with its opening packet, while every cap
			// has room
			flowClaim := (peakUsed - fixedByteCount) / ByteCount(openCountAtPeakUsed)
			if flowClaim <= 0 || flowClaim+memoryBoundIosNatPacketClaimByteCount <= natTotal-peakUsed {
				t.Fatalf("%s x%d: the nat ledger peaked at %d of %d with %d flows of %d each, want it filled to within one flow and its packet",
					c.name, scale, peakUsed, natTotal, openCountAtPeakUsed, flowClaim)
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
