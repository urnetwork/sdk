package sdk

// Count caps the iOS policy leaves at connect's defaults. The packet tunnel is
// killed at about 50 MB and runs at about 34 MiB from its start; its ledgers
// hold the 18-MiB admission target (applyIosDeviceLocalSettings), so what no
// ledger charges comes out of the 14-MiB runtime reserve beside the heap the
// runtime itself needs. A count no ledger charges may hold at most
// memoryBoundIosUnledgeredByteCount there, whatever its input.
//
// Each test builds a client with the settings the iOS device gives it
// (defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy at the packet
// tunnel's 32-MiB target, iosPacketTunnelMemoryTargetByteCount, then the
// device's own factory steps), grows the input in rounds, each in its own
// synctest bubble, and reads two measures at the bubble's quiescence: the
// owners' counts (Client.MemoryOwnerCensus and the bubble's goroutines),
// which show the cap is what bounds them, and the bytes they retain (the live
// heap after two collections plus the goroutine stacks, in a process of the
// test's own), which give the bound the settings allow: the cap times what
// one owner retains.

import (
	"context"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// The most one count that no ledger charges may retain on the iOS policy: a
// seventh of the 14-MiB runtime reserve, which also carries the goroutine
// stacks (4.9 MiB connected, 7.5 at a storm's peak) and the runtime's
// metadata (about 6 MiB) of the surrogate phone storm.
const memoryBoundIosUnledgeredByteCount = 2 * 1024 * 1024

// The iOS packet tunnel's device settings, as its public constructor selects
// them on iOS for the target the tunnel passes it
// (iosPacketTunnelMemoryTargetByteCount, apple
// TunnelDeviceMemoryTarget.iosByteCount).
func memoryBoundIosDeviceSettings() *DeviceLocalSettings {
	return defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
}

// The provider client's settings as newDeviceLocalProviderWithOverrides builds
// them on the iOS device: the device's client settings under the mobile
// memory policy, a copy for the provider, opportunistic encryption, the
// provider's own queue budgets under the device's transfer root.
func memoryBoundIosProviderClientSettings() *connect.ClientSettings {
	settings := memoryBoundIosDeviceSettings()
	memory := newDeviceLocalTransferMemoryForPlatform(settings, true)
	configureDeviceLocalClientMemoryForPlatform(settings, memory, true)
	_, _, _, providerShare := deviceMemoryShares(settings)
	client := newDeviceClientSettings(&settings.ClientSettings, "", nil)
	client.EncryptionSettings.Mode = connect.EncryptionModeOpportunistic
	client.ProviderStreamPolicy = true
	configureDeviceLocalProviderMemory(client, providerShare, memory.provider)
	memory.configureProviderHeadRecovery(client)
	client.ControlPingTimeout = 0
	client.Log = connect.NewNoopLogger()
	return client
}

// What the process retains: the live heap after two collections and the
// goroutine stacks in use. Read at a synctest quiescence, in a process of the
// test's own, so only the bubble's owners move it.
type memoryBoundIosRetained struct {
	heapByteCount  int64
	stackByteCount int64
}

func readMemoryBoundIosRetained() memoryBoundIosRetained {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return memoryBoundIosRetained{
		heapByteCount:  int64(stats.HeapAlloc),
		stackByteCount: int64(stats.StackInuse),
	}
}

func (self memoryBoundIosRetained) since(before memoryBoundIosRetained) memoryBoundIosRetained {
	return memoryBoundIosRetained{
		heapByteCount:  self.heapByteCount - before.heapByteCount,
		stackByteCount: self.stackByteCount - before.stackByteCount,
	}
}

// The goroutines of the caller's synctest bubble (a goroutine's header names
// its bubble), so goroutines outside the bubble never count.
func memoryBoundIosBubbleGoroutineCount(t *testing.T) int {
	t.Helper()
	stacks := make([]byte, 1024*1024)
	for {
		n := runtime.Stack(stacks, true)
		if n < len(stacks) {
			stacks = stacks[:n]
			break
		}
		stacks = make([]byte, 2*len(stacks))
	}
	goroutines := strings.Split(string(stacks), "\n\n")
	// the first goroutine is the caller
	header, _, _ := strings.Cut(goroutines[0], "\n")
	start := strings.Index(header, "synctest bubble ")
	if start < 0 {
		t.Fatalf("goroutine scan outside a synctest bubble: %s", header)
	}
	bubble := header[start:]
	bubble = bubble[:strings.IndexAny(bubble, "],")]
	count := 0
	for _, goroutine := range goroutines {
		header, _, _ := strings.Cut(goroutine, "\n")
		if strings.Contains(header, bubble+"]") || strings.Contains(header, bubble+",") {
			count += 1
		}
	}
	return count
}

// One client on in-memory routes, owned by a synctest bubble: peers write head
// Packs to its receive route, the way the platform delivers the first Pack of
// each peer's sequence; the test drains what the client writes back.
type memoryBoundIosPeerFixture struct {
	t      *testing.T
	client *connect.Client
	in     connect.Route
	out    connect.Route
	frame  *protocol.Frame
}

const memoryBoundIosOfferBatchCount = 64

func newMemoryBoundIosPeerFixture(t *testing.T, settings *connect.ClientSettings) *memoryBoundIosPeerFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	fixture := &memoryBoundIosPeerFixture{
		t:      t,
		client: connect.NewClient(ctx, connect.NewId(), connect.NewNoContractClientOob(), settings),
		in:     make(connect.Route, memoryBoundIosOfferBatchCount),
		out:    make(connect.Route, 4*memoryBoundIosOfferBatchCount),
		frame:  connect.RequireToFrameWithDefaultProtocolVersion(&protocol.SimpleMessage{Content: "head"}),
	}
	fixture.client.RouteManager().UpdateTransport(connect.NewSendGatewayTransport(), []connect.Route{fixture.out})
	fixture.client.RouteManager().UpdateTransport(connect.NewReceiveGatewayTransport(), []connect.Route{fixture.in})
	t.Cleanup(func() {
		cancel()
		if err := fixture.client.CloseAndWait(context.Background()); err != nil {
			t.Errorf("close client: %v", err)
		}
		fixture.drain()
		connect.MessagePoolReturn(fixture.frame.MessageBytes)
	})
	synctest.Wait()
	fixture.drain()
	return fixture
}

func (self *memoryBoundIosPeerFixture) drain() {
	for _, route := range []connect.Route{self.in, self.out} {
		for len(route) != 0 {
			connect.MessagePoolReturn(<-route)
		}
	}
}

// Peers with a valid contract to the client (the platform forwards only those).
func (self *memoryBoundIosPeerFixture) addPeers(count int) []connect.Id {
	peers := make([]connect.Id, count)
	for i := range peers {
		peers[i] = connect.NewId()
		self.client.ContractManager().AddNoContractPeer(peers[i])
	}
	return peers
}

// Each peer writes the head Pack of a new sequence; returns at quiescence.
func (self *memoryBoundIosPeerFixture) offerHeads(peers []connect.Id) {
	self.t.Helper()
	for i, peer := range peers {
		wire, err := connect.ProtoMarshal(&protocol.TransferFrame{
			TransferPath: connect.TransferPath{SourceId: peer, DestinationId: self.client.ClientId()}.ToProtobuf(),
			Pack: &protocol.Pack{
				MessageId:  connect.NewId().Bytes(),
				SequenceId: connect.NewId().Bytes(),
				Head:       true,
				Frames:     []*protocol.Frame{self.frame},
			},
		})
		if err != nil {
			self.t.Fatal(err)
		}
		self.in <- wire
		if (i+1)%memoryBoundIosOfferBatchCount == 0 {
			synctest.Wait()
			self.drain()
		}
	}
	synctest.Wait()
	self.drain()
}

// One round's measures, taken in its bubble and judged outside it, so a round
// past the bound does not hide the rounds after it (synctest.Test ends the
// test when its bubble fails).
type memoryBoundIosRound struct {
	peerCount      int
	limit          int
	ownerCount     int64
	goroutineCount int
	retained       memoryBoundIosRetained
}

func (self memoryBoundIosRound) retainedByteCount() int64 {
	return self.retained.heapByteCount + self.retained.stackByteCount
}

func (self memoryBoundIosRound) perOwnerByteCount() int64 {
	return self.retainedByteCount() / max(1, self.ownerCount)
}

// Judges the rounds: the owners are exactly min(peers, limit), nothing bounds
// them earlier, and both what they retain and what the limit allows them to
// retain fit the unledgered allowance.
func judgeMemoryBoundIosRounds(t *testing.T, owner string, setting string, rounds []memoryBoundIosRound) {
	t.Helper()
	for _, round := range rounds {
		t.Logf("[memory-bound-ios] %s peers=%d limit=%d owners=%d goroutines=%d heap=%d stack=%d retained=%d per_owner=%d limit_bound=%d allowance=%d",
			owner, round.peerCount, round.limit, round.ownerCount, round.goroutineCount,
			round.retained.heapByteCount, round.retained.stackByteCount, round.retainedByteCount(),
			round.perOwnerByteCount(), int64(round.limit)*round.perOwnerByteCount(), memoryBoundIosUnledgeredByteCount)
	}
	for _, round := range rounds {
		if round.ownerCount != int64(min(round.peerCount, round.limit)) {
			t.Errorf("%d %s for %d peers under a cap of %d", round.ownerCount, owner, round.peerCount, round.limit)
		}
		if memoryBoundIosUnledgeredByteCount < round.retainedByteCount() {
			t.Errorf("%d peers' %s retain %d bytes, past the %d an unledgered count may hold on iOS",
				round.peerCount, owner, round.retainedByteCount(), memoryBoundIosUnledgeredByteCount)
		}
		if bound := int64(round.limit) * round.perOwnerByteCount(); memoryBoundIosUnledgeredByteCount < bound {
			t.Errorf("%s %d allows %d bytes of %s (%d each), past the %d an unledgered count may hold on iOS",
				setting, round.limit, bound, owner, round.perOwnerByteCount(), memoryBoundIosUnledgeredByteCount)
		}
	}
}

// The provider client of an iOS device receives from every client the platform
// routes to it, and opens one receive sequence (two goroutines, its channels
// and ack state) for each peer's head, before anything else is paid for. Only
// ReceiveBufferSettings.MaxPeerSequenceCount bounds how many, which connect
// derives for the device's 32-MiB target (40; its default is 4096): rounds of
// 64, 512 and 5120 peers hold exactly min(peers, MaxPeerSequenceCount)
// sequences, and what they retain must fit memoryBoundIosUnledgeredByteCount,
// as must the cap times what one sequence retains. Encryption is off here so
// the sessions each peer would also open stay out of the bytes; they have
// their own test.
func TestMemoryBoundIosProviderReceiveSequencesFitTheUnledgeredAllowance(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	connect.GetMessagePoolAggregateStats()
	rounds := []memoryBoundIosRound{}
	for _, peerCount := range []int{64, 512, 5120} {
		synctest.Test(t, func(t *testing.T) {
			settings := memoryBoundIosProviderClientSettings()
			settings.EncryptionSettings.Mode = connect.EncryptionModeOff
			fixture := newMemoryBoundIosPeerFixture(t, settings)
			peers := fixture.addPeers(peerCount)
			goroutineCount := memoryBoundIosBubbleGoroutineCount(t)
			before := readMemoryBoundIosRetained()
			fixture.offerHeads(peers)
			after := readMemoryBoundIosRetained()
			rounds = append(rounds, memoryBoundIosRound{
				peerCount:      peerCount,
				limit:          settings.ReceiveBufferSettings.MaxPeerSequenceCount,
				ownerCount:     fixture.client.MemoryOwnerCensus().ReceiveWorkers,
				goroutineCount: memoryBoundIosBubbleGoroutineCount(t) - goroutineCount,
				retained:       after.since(before),
			})
		})
	}
	judgeMemoryBoundIosRounds(t, "receive sequences", "MaxPeerSequenceCount", rounds)
}

// The same provider client opens an encryption session for each peer's
// receive sequence (newReceiveSequence's Acquire, before any handshake), and
// the session outlives the sequence by EncryptionSettings.IdleTimeout. Only
// EncryptionSettings.MaxSessionCount bounds how many, which connect derives
// for the device's 32-MiB target (32; its default is 4096), a new peer's
// session retiring an idle one at the limit. Rounds of 64, 512 and 5120 peers,
// in batches no larger than MaxPeerSequenceCount with each batch's sequences
// retired at their idle timeout: exactly min(peers, MaxSessionCount) sessions
// remain, and what they retain must fit memoryBoundIosUnledgeredByteCount, as
// must the cap times what one session retains. These are the cheapest
// sessions, with no handshake; an established one retains more.
//
// The process runs on one processor (scratchDeviceProcessorCount): the stacks
// that a batch's retired sequences leave in the processors' spans are no
// session's, and grow with the processors and the host's load. The 32 sessions
// of 5120 peers retained 1.3 MB on one, and 1.6 to 3.5 MB on 14 of a loaded
// host.
func TestMemoryBoundIosProviderEncryptionSessionsFitTheUnledgeredAllowance(t *testing.T) {
	if runIsolatedLoadTestWithEnv(t, "GOMAXPROCS="+strconv.Itoa(scratchDeviceProcessorCount)) {
		return
	}
	connect.GetMessagePoolAggregateStats()
	rounds := []memoryBoundIosRound{}
	for _, peerCount := range []int{64, 512, 5120} {
		synctest.Test(t, func(t *testing.T) {
			settings := memoryBoundIosProviderClientSettings()
			batchCount := settings.ReceiveBufferSettings.MaxPeerSequenceCount
			fixture := newMemoryBoundIosPeerFixture(t, settings)
			peers := fixture.addPeers(peerCount)
			goroutineCount := memoryBoundIosBubbleGoroutineCount(t)
			before := readMemoryBoundIosRetained()
			for start := 0; start < peerCount; start += batchCount {
				fixture.offerHeads(peers[start:min(peerCount, start+batchCount)])
				// the batch's sequences retire; their sessions stay
				time.Sleep(settings.ReceiveBufferSettings.IdleTimeout + time.Second)
				synctest.Wait()
				fixture.drain()
			}
			after := readMemoryBoundIosRetained()
			census := fixture.client.MemoryOwnerCensus()
			if census.ReceiveWorkers != 0 {
				t.Fatalf("%d receive sequences outlived their idle timeout", census.ReceiveWorkers)
			}
			rounds = append(rounds, memoryBoundIosRound{
				peerCount:      peerCount,
				limit:          settings.EncryptionSettings.MaxSessionCount,
				ownerCount:     census.EncryptionSessions,
				goroutineCount: memoryBoundIosBubbleGoroutineCount(t) - goroutineCount,
				retained:       after.since(before),
			})
		})
	}
	judgeMemoryBoundIosRounds(t, "encryption sessions", "MaxSessionCount", rounds)
}
