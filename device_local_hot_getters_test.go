package sdk

// A host reads the device's connect, provide, tunnel and contract state from
// its ui thread on every render, and reports network changes from it. A
// destination change holds stateLock while it builds the new window, so none
// of these may wait on stateLock: Play Android vitals (28 days to 12-01) had
// the Android main thread inside DeviceLocal.getConnectEnabled and
// DeviceLocal.networkChanged when the system declared it not responding.
//
// The destination change is held at its generator, which it calls with
// stateLock held, so each test reads while the lock is provably held. The
// timeouts only bound a failure; a fixed device answers at once.

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// How long a test waits before it declares a read or a delivery stuck. Only a
// failing build waits it out.
var hotGetterTestGuardTimeout = testingScaled(5 * time.Second)

// A connected device whose next destination change waits at its generator,
// stateLock held, until the test releases it.
type heldDestinationDevice struct {
	device           *DeviceLocal
	location         *ConnectLocation
	holdGenerator    atomic.Bool
	generatorEntered chan struct{}
	generatorRelease chan struct{}
}

func newHeldDestinationDevice(t *testing.T) *heldDestinationDevice {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}

	held := &heldDestinationDevice{
		location: &ConnectLocation{
			ConnectLocationId: &ConnectLocationId{BestAvailable: true},
			Name:              "the connected location",
		},
		generatorEntered: make(chan struct{}, 1),
		generatorRelease: make(chan struct{}),
	}
	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.AllowProvider = false
	settings.GeneratorFunc = func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
		if held.holdGenerator.Load() {
			held.generatorEntered <- struct{}{}
			<-held.generatorRelease
		}
		return &rpcLeakTestGenerator{}
	}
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
	held.device = device
	t.Cleanup(device.Close)

	upgradeMuxSettings := connect.DefaultUpgradeMuxSettings()
	upgradeMuxSettings.Dns = nil
	device.SetUpgradeMuxSettings(upgradeMuxSettings)

	device.SetConnectLocation(held.location)
	device.SetTunnelStarted(true)
	if !device.GetConnectEnabled() {
		t.Fatal("the device did not connect to its first location")
	}
	return held
}

// Starts a reconnect of the connected location, which rebuilds the window, and
// returns once it holds stateLock at the generator. The returned channel
// closes when the reconnect has finished, after release.
func (self *heldDestinationDevice) holdReconnect(t *testing.T) (release func(), done chan struct{}) {
	self.holdGenerator.Store(true)
	done = make(chan struct{})
	go func() {
		defer close(done)
		self.device.Reconnect(cloneConnectLocation(self.location))
	}()
	select {
	case <-self.generatorEntered:
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the reconnect never reached its generator")
	}
	released := false
	release = func() {
		if !released {
			released = true
			self.holdGenerator.Store(false)
			close(self.generatorRelease)
		}
	}
	t.Cleanup(release)
	return release, done
}

func TestDeviceLocalHotGettersAnswerWhileADestinationChangeHoldsStateLock(t *testing.T) {
	held := newHeldDestinationDevice(t)
	device := held.device
	release, reconnectDone := held.holdReconnect(t)

	type hotState struct {
		connectEnabled bool
		provideEnabled bool
		tunnelStarted  bool
		contractStatus *ContractStatus
	}
	answered := make(chan hotState, 1)
	go func() {
		answered <- hotState{
			connectEnabled: device.GetConnectEnabled(),
			provideEnabled: device.GetProvideEnabled(),
			tunnelStarted:  device.GetTunnelStarted(),
			contractStatus: device.GetContractStatus(),
		}
	}()
	select {
	case state := <-answered:
		// the connection being rebuilt is still the device's connection: a
		// reader never sees the gap between the old window and the new one
		if !state.connectEnabled {
			t.Fatal("connect enabled read false while the destination was rebuilt")
		}
		if !state.tunnelStarted {
			t.Fatal("tunnel started read false while the destination was rebuilt")
		}
		if state.provideEnabled {
			t.Fatal("provide enabled read true on a device that does not provide")
		}
		if state.contractStatus == nil {
			t.Fatal("contract status read nil while the destination was rebuilt")
		}
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the hot getters waited on stateLock while a destination change held it")
	}

	release()
	<-reconnectDone
	if !device.GetConnectEnabled() {
		t.Fatal("connect enabled read false after the reconnect")
	}
	device.SetTunnelStarted(false)
	if device.GetTunnelStarted() {
		t.Fatal("tunnel started read true after the tunnel stopped")
	}
	device.RemoveDestination()
	if device.GetConnectEnabled() {
		t.Fatal("connect enabled read true after the destination was removed")
	}
}

func TestDeviceLocalNetworkChangedReturnsWhileADestinationChangeHoldsStateLock(t *testing.T) {
	held := newHeldDestinationDevice(t)
	device := held.device

	networkChanges := make(chan struct{}, 8)
	unregister := connect.AddNetworkChangeListener(func() {
		select {
		case networkChanges <- struct{}{}:
		default:
		}
	})
	defer unregister()

	release, reconnectDone := held.holdReconnect(t)

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		device.NetworkChanged()
	}()
	select {
	case <-returned:
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("NetworkChanged waited on stateLock while a destination change held it")
	}

	release()
	<-reconnectDone
	// the device delivers the change on its own goroutine once it can
	select {
	case <-networkChanges:
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the network change was never delivered")
	}
}
