//go:build !ios_extension && !js

package sdk

// What the device role adds to an iPhone's network extension, which the system ends past about 50 MB (owner decision
// 100, §22.9; R-BRIDGE-9): the heap at rest with a network's rules in force, and of links to its devices at rest, moving
// data and with a reader that has stopped. In a process of the test's own, under the extension's collector pace, on the
// settings the extension builds (iosPacketTunnelMemoryTargetByteCount, 32 MiB). Both ends of a link are this device's
// kind and share nothing, so a link's figure is half of the pair's.
//
//	go test -run TestTheRoleFitsAnIphonesExtension -v .

import (
	"context"
	"runtime"
	"runtime/debug"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
	"github.com/urnetwork/sidecar/sidecartest/forwardcell"
)

// The live heap once the collector has run twice.
func testingRoleHeap() int64 {
	runtime.GC()
	runtime.GC()
	stats := &runtime.MemStats{}
	runtime.ReadMemStats(stats)
	return int64(stats.HeapAlloc)
}

// The device role of an iPhone's extension as a Forwarder's sink.
type testingRoleSink struct {
	bridge deviceBridgeOwned
}

var _ sidecar.ForwarderSink = (*testingRoleSink)(nil)

func (self *testingRoleSink) SetPending(pending *bridge.Pending) error {
	return self.bridge.SetPending(pending)
}

func (self *testingRoleSink) SetState(state *bridge.BridgeState, log *sidecar.BridgeStateLog) error {
	return self.bridge.SetState(state, devicePostureLogOf(log))
}

func (self *testingRoleSink) ApplyDeltas(log *sidecar.BridgeStateLog) error {
	return self.bridge.ApplyDeltas(devicePostureLogOf(log))
}

func (self *testingRoleSink) SetFork(fork bool) error {
	return self.bridge.SetFork(fork)
}

func (self *testingRoleSink) DropState(from uint64) error {
	return self.bridge.DropState(from)
}

func (self *testingRoleSink) Decision() sidecar.BridgeSinkDecision {
	return deviceForwardSinkDecisionOf(self.bridge.Decision(), time.Hour)
}

// The live heap that a role holds with a network of deviceCount devices in force, its compile over.
func testingRoleAtRest(t *testing.T, deviceCount int) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testingWaitGuard(t, 2*time.Minute))
	defer cancel()
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
	network, err := forwardcell.NewNetwork(deviceCount, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := newSdkPostureStore(t.TempDir(), connect.Id(network.NetworkId))
	if err != nil {
		t.Fatal(err)
	}
	role, err := newDeviceBridge(ctx, store, deviceLocalBridgeSettingsFor(settings, "ios"))
	if err != nil {
		t.Fatal(err)
	}
	defer role.Close()
	if err := role.SetPending(network.Pending()); err != nil {
		t.Fatal(err)
	}
	before := testingRoleHeap()
	func() {
		run, err := network.Start(ctx, &forwardcell.RunArgs{Store: testingLinkCellForwarderStore(t), Sink: &testingRoleSink{bridge: role}})
		if err != nil {
			t.Fatal(err)
		}
		defer run.Close()
		if result, err := run.Compile(ctx); err != nil || result.State == nil {
			t.Fatalf("%d devices did not compile: %+v, %v", deviceCount, result, err)
		}
	}()
	held := testingRoleHeap() - before
	if decision := role.Decision(); !decision.State.Enforcing() {
		t.Fatalf("%d devices: the role is %v", deviceCount, decision.State)
	}
	runtime.KeepAlive(network)
	return held
}

// One end of the links: the client settings of an iPhone's links, and the memory they share.
func testingRoleLinkEnd(target connect.Id) (func() *connect.ClientSettings, *deviceLocalTransferMemory) {
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
	memory := newDeviceLocalTransferMemoryForPlatform(settings, true)
	configureDeviceLocalClientMemoryForPlatform(settings, memory, true)
	device := &DeviceLocal{settings: settings, transferMemory: memory, log: connect.NewNoopLogger()}
	webRtcReceiveBufferByteCount, webRtcBudget := deviceBridgeLinkWebRtcBudget(settings)
	return func() *connect.ClientSettings {
		client := device.bridgeLinkClientSettings("", nil, target, webRtcReceiveBufferByteCount, webRtcBudget)
		// as the rig's window client: the platform's key api is outside the bubble, whose clock starts in 2000
		client.SkipClientKeyPublication = true
		client.ControlPingTimeout = 0
		client.ContractManagerSettings.NetworkEventTimeEnableContracts = time.Unix(0, 0)
		encryption := *client.EncryptionSettings
		encryption.Mode = connect.EncryptionModeRequired
		encryption.EncryptionControlUseCompanion = false
		encryption.NewPeerClientPublicKeyFetcher = nil
		encryption.NewPeerClientKeyHistoryFetcher = nil
		encryption.NewPeerClientKeyHistoryResultFetcher = nil
		encryption.NewPeerClientKeyListingFetcher = nil
		client.EncryptionSettings = &encryption
		return client
	}, memory
}

// What linkCount links cost one end, by the end's live heap: open and at rest, with data moving both ways on all of them
// at once, and with a tunnel that takes nothing while every device sends all it may.
type testingRoleLinks struct {
	rest, moving, held int64
	// what the end's pools hold with the tunnel stopped, of what they may
	pooled, poolTotal connect.ByteCount
}

func testingRoleLinkMemory(t *testing.T, linkCount int) *testingRoleLinks {
	t.Helper()
	links := &testingRoleLinks{}
	synctest.Test(t, func(t *testing.T) {
		own, memory := testingRoleLinkEnd(connect.NewId())
		theirs, _ := testingRoleLinkEnd(connect.NewId())
		before := testingRoleHeap()
		pairs := []*scratchTransferPair{}
		for range linkCount {
			pair := newScratchTransferPairOf(t, own(), memory, theirs())
			pair.establish()
			pairs = append(pairs, pair)
		}
		links.rest = (testingRoleHeap() - before) / 2
		send := func(count int) (sent int) {
			for _, pair := range pairs {
				for range count {
					frame := pair.peerFrame()
					if ok, _ := pair.peer.SendWithTimeoutDetailed(frame, pair.device.ClientId(), pair.peerAckCallback, 0); !ok {
						connect.MessagePoolReturn(frame.MessageBytes)
						break
					}
					sent += 1
				}
			}
			return sent
		}
		for range 32 {
			send(64)
			for _, pair := range pairs {
				for range 64 {
					if frame := pair.deviceFrame(); !pair.deviceSend(frame, true, 0) {
						connect.MessagePoolReturn(frame.MessageBytes)
						break
					}
				}
			}
			links.moving = max(links.moving, (testingRoleHeap()-before)/2)
			for _, pair := range pairs {
				pair.settle(10*time.Millisecond, 2)
			}
		}
		hold := make(chan struct{})
		for _, pair := range pairs {
			pair.tunHold.Store(&hold)
		}
		for range 64 {
			send(64)
			for _, pair := range pairs {
				pair.settle(10*time.Millisecond, 1)
			}
		}
		links.held = (testingRoleHeap() - before) / 2
		links.pooled, links.poolTotal = memory.root.UsedByteCount(), memory.root.TotalByteCount()
		for _, pair := range pairs {
			pair.tunHold.Store(nil)
		}
		close(hold)
		for _, pair := range pairs {
			pair.settle(10*time.Millisecond, 10)
		}
	})
	return links
}

func TestTheRoleFitsAnIphonesExtension(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	previousGcPercent := debug.SetGCPercent(gcPercentForPlatform("ios"))
	defer debug.SetGCPercent(previousGcPercent)
	for _, deviceCount := range []int{6, 100, 1_000} {
		rest := testingRoleAtRest(t, deviceCount)
		t.Logf("role at rest, %d devices: %d KiB", deviceCount, rest/1024)
		if memoryBoundIosUnledgeredByteCount < rest {
			t.Errorf("the role holds %d bytes with %d devices", rest, deviceCount)
		}
	}
	scratchTransferSetIosProcess(t)
	for _, linkCount := range []int{1, 2, 4, 8} {
		links := testingRoleLinkMemory(t, linkCount)
		t.Logf("%d links, one end: at rest %d KiB, moving %d KiB, the tunnel stopped %d KiB, its pools holding %d of %d KiB",
			linkCount, links.rest/1024, links.moving/1024, links.held/1024, links.pooled/1024, links.poolTotal/1024)
		// what LinkMemoryMax counts on: about 1 MiB a link, with a half more for the machine this runs on
		if most := int64(linkCount)*1536*1024 + 1024*1024; most < max(links.rest, links.moving, links.held) {
			t.Errorf("%d links hold more than %d bytes", linkCount, most)
		}
	}
}
