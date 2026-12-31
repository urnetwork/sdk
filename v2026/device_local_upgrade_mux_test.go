package sdk

// A connection whose upgrade mux can't be made is held and made again until its mux
// is there (device_local_upgrade_mux.go): it stays enabled with no provider, claims
// the tunnel's DNS, sends nothing on the local route, and recovers by itself.
//
// A real device and a real mux. Only the first muxes' failure is planted.

import (
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Counts the destinations asked of the test's generator, which has some.
type testingHeldGenerator struct {
	rpcLeakTestGenerator
	destinationCallCount atomic.Int64
}

func (self *testingHeldGenerator) NextDestinations(count int, excluded []connect.MultiHopId, rankMode string) (map[connect.MultiHopId]connect.DestinationStats, error) {
	self.destinationCallCount.Add(1)
	return self.rpcLeakTestGenerator.NextDestinations(count, excluded, rankMode)
}

// A device whose muxes fail while failing is set.
func testingUpgradeMuxHoldDevice(t *testing.T, settings *upgradeMuxHoldSettings) (device *DeviceLocal, failing *atomic.Bool, generator *testingHeldGenerator) {
	t.Helper()
	device = testingDnsOwnerDevice(t)
	device.SetUpgradeMuxSettings(testingDnsOwnerSettings())
	// the kill switch is off, so a packet without a connection would leave locally
	device.SetRouteLocal(true)
	failing = &atomic.Bool{}
	failing.Store(true)
	generator = &testingHeldGenerator{}
	func() {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		device.generatorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator { return generator }
		device.upgradeMuxHold.settings = settings
		device.upgradeMuxHold.failForTest = func() error {
			if failing.Load() {
				return errors.New("the test's failure")
			}
			return nil
		}
	}()
	return device, failing, generator
}

func testingUpgradeMuxHoldState(device *DeviceLocal) (hold upgradeMuxHold, generation int64) {
	device.stateLock.Lock()
	defer device.stateLock.Unlock()
	return device.upgradeMuxHold, device.connectionGeneration
}

func testingRequireHeldForUpgradeMux(t *testing.T, device *DeviceLocal, generator *testingHeldGenerator) {
	t.Helper()
	if !device.GetConnectEnabled() {
		t.Fatal("the held connection is not enabled: the platform would leave the tunnel")
	}
	if device.GetTunnelDnsInterceptorActive() {
		t.Fatal("a connection without a mux reports its interceptor")
	}
	if !device.GetTunnelDnsClaimed() {
		t.Fatal("the held connection leaves DNS to the local network's resolver")
	}
	packet := tunnelOnlyTestPacket(t)
	device.SendPacket(packet, int32(len(packet)))
	if localCount := device.localFallbackEgressPacketCount.Load(); localCount != 0 {
		t.Fatalf("the held connection sent %d packets on the local route", localCount)
	}
	if windowStatus := device.GetWindowStatus(); windowStatus.ProviderStateAdded != 0 {
		t.Fatalf("the held connection has %d providers", windowStatus.ProviderStateAdded)
	}
	if callCount := generator.destinationCallCount.Load(); callCount != 0 {
		t.Fatalf("the held connection asked for destinations %d times", callCount)
	}
}

func testingAwaitUpgradeMux(t *testing.T, device *DeviceLocal) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !device.GetTunnelDnsInterceptorActive() {
		if deadline.Before(time.Now()) {
			t.Fatal("the connection did not recover once its mux could be made")
		}
		time.Sleep(time.Millisecond)
	}
	hold, _ := testingUpgradeMuxHoldState(device)
	if hold.held || hold.retryInterval != 0 || hold.priorUpgradeMux != nil {
		t.Fatalf("the recovered connection is still held: %+v", hold)
	}
	if !device.GetTunnelDnsClaimed() {
		t.Fatal("the recovered connection does not claim DNS")
	}
}

func TestConnectionWaitsForItsUpgradeMuxAndRecovers(t *testing.T) {
	device, failing, generator := testingUpgradeMuxHoldDevice(t, &upgradeMuxHoldSettings{
		MinRetryInterval: 1 * time.Millisecond,
		MaxRetryInterval: 4 * time.Millisecond,
	})
	location := testingStoredLocation("held-for-its-mux")
	device.SetConnectLocation(location)
	testingRequireHeldForUpgradeMux(t, device, generator)
	deadline := time.Now().Add(30 * time.Second)
	for {
		if hold, _ := testingUpgradeMuxHoldState(device); 3 <= hold.failureCount {
			break
		}
		if deadline.Before(time.Now()) {
			t.Fatal("the held connection was not made again")
		}
		time.Sleep(time.Millisecond)
	}
	testingRequireHeldForUpgradeMux(t, device, generator)

	failing.Store(false)
	testingAwaitUpgradeMux(t, device)
	if connected := device.GetConnectLocation(); connected == nil || connected.ConnectLocationId.Cmp(location.ConnectLocationId) != 0 {
		t.Fatalf("the connection recovered to %+v, want the user's location", connected)
	}
}

// The last mux stays until the next one is made, however many tries that takes:
// the next takes the server names it learned.
func TestHeldConnectionKeepsItsLastUpgradeMux(t *testing.T) {
	device, failing, _ := testingUpgradeMuxHoldDevice(t, &upgradeMuxHoldSettings{
		MinRetryInterval: time.Hour,
		MaxRetryInterval: time.Hour,
	})
	currentUpgradeMux := func() *connect.UpgradeMux {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return device.upgradeMux
	}
	location := testingStoredLocation("held-for-its-mux")
	failing.Store(false)
	device.SetConnectLocation(location)
	first := currentUpgradeMux()
	if first == nil {
		t.Fatal("the first connection has no mux")
	}
	failing.Store(true)
	device.Reconnect(location)
	for range 3 {
		hold, generation := testingUpgradeMuxHoldState(device)
		if !hold.held || hold.priorUpgradeMux != first {
			t.Fatalf("after %d failures the last mux is not kept", hold.failureCount)
		}
		device.reconnectHeldForUpgradeMux(generation)
	}
	failing.Store(false)
	_, generation := testingUpgradeMuxHoldState(device)
	device.reconnectHeldForUpgradeMux(generation)
	testingAwaitUpgradeMux(t, device)
	if next := currentUpgradeMux(); next == nil || next == first {
		t.Fatal("the connection recovered without a new mux")
	}

	// the user's disconnect ends it with the connection
	failing.Store(true)
	device.Reconnect(location)
	device.RemoveDestination()
	if hold, _ := testingUpgradeMuxHoldState(device); hold.held || hold.priorUpgradeMux != nil {
		t.Fatal("a disconnected device keeps its last mux")
	}
}

// A destination that is no location, as a hosted device's, recovers too.
func TestConnectionWithoutALocationRecoversItsUpgradeMux(t *testing.T) {
	device, failing, generator := testingUpgradeMuxHoldDevice(t, &upgradeMuxHoldSettings{
		MinRetryInterval: 1 * time.Millisecond,
		MaxRetryInterval: 4 * time.Millisecond,
	})
	specs := NewProviderSpecList()
	specs.Add(&ProviderSpec{BestAvailable: true})
	specs.Add(&ProviderSpec{ClientId: NewId()})
	device.stateLock.Lock()
	before := device.destinationUserFingerprint
	device.stateLock.Unlock()
	if notify, err := device.applyDestination(nil, specs, false); err != nil {
		t.Fatal(err)
	} else if notify != nil {
		notify()
	}
	testingRequireHeldForUpgradeMux(t, device, generator)
	device.stateLock.Lock()
	want := device.destinationUserFingerprint
	device.stateLock.Unlock()
	if want == before {
		t.Fatal("the destination was not set")
	}

	failing.Store(false)
	testingAwaitUpgradeMux(t, device)
	device.stateLock.Lock()
	defer device.stateLock.Unlock()
	if device.destinationUserFingerprint != want {
		t.Fatal("the connection recovered to another destination")
	}
}

// The wait before each new try doubles up to the longest, and the user's own
// disconnect ends them.
func TestUpgradeMuxHoldWaitsDoubleAndEndWithTheConnection(t *testing.T) {
	device, _, generator := testingUpgradeMuxHoldDevice(t, nil)
	device.SetConnectLocation(testingStoredLocation("held-for-its-mux"))
	retryIntervals := []time.Duration{}
	for range 7 {
		hold, generation := testingUpgradeMuxHoldState(device)
		retryIntervals = append(retryIntervals, hold.retryInterval)
		// what the wait's end does; the device's own waits take a second and more
		device.reconnectHeldForUpgradeMux(generation)
	}
	if want := []time.Duration{
		1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 30 * time.Second, 30 * time.Second,
	}; !slices.Equal(retryIntervals, want) {
		t.Fatalf("waits = %v, want %v", retryIntervals, want)
	}
	testingRequireHeldForUpgradeMux(t, device, generator)

	heldState, heldGeneration := testingUpgradeMuxHoldState(device)
	device.RemoveDestination()
	device.reconnectHeldForUpgradeMux(heldGeneration)
	hold, _ := testingUpgradeMuxHoldState(device)
	if hold.held || hold.failureCount != heldState.failureCount || device.GetConnectEnabled() {
		t.Fatalf("after the user's disconnect: %+v, connected %t", hold, device.GetConnectEnabled())
	}
	if device.GetTunnelDnsClaimed() {
		t.Fatal("routing locally with no connection: the tunnel claims DNS")
	}
}
