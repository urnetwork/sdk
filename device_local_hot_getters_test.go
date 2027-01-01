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
	"fmt"
	"reflect"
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
	return newHeldDestinationDeviceWithProvider(t, false)
}

// As newHeldDestinationDevice, for a device that can provide when allowProvider.
func newHeldDestinationDeviceWithProvider(t *testing.T, allowProvider bool) *heldDestinationDevice {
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
	settings.AllowProvider = allowProvider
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
	firstGeneration := device.GetWindowStatus().ConnectionGeneration
	release, reconnectDone := held.holdReconnect(t)

	type hotState struct {
		connectEnabled  bool
		provideEnabled  bool
		tunnelStarted   bool
		contractStatus  *ContractStatus
		windowStatus    *WindowStatus
		connectLocation *ConnectLocation
	}
	answered := make(chan hotState, 1)
	go func() {
		// a change of the measured clock compares the window's status too, and
		// a reader must not wait behind it
		device.deviceClockChanged()
		answered <- hotState{
			connectEnabled:  device.GetConnectEnabled(),
			provideEnabled:  device.GetProvideEnabled(),
			tunnelStarted:   device.GetTunnelStarted(),
			contractStatus:  device.GetContractStatus(),
			windowStatus:    device.GetWindowStatus(),
			connectLocation: device.GetConnectLocation(),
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
		// the window of the connection being built, which has no provider yet
		if windowStatus := state.windowStatus; windowStatus.ConnectionGeneration != firstGeneration+1 ||
			windowStatus.ProviderStateAdded != 0 {
			t.Fatalf("the window status while the destination was rebuilt: %+v", *windowStatus)
		}
		if !connectLocationValuesEqual(state.connectLocation, held.location) {
			t.Fatalf("the connect location while the destination was rebuilt: %+v", state.connectLocation)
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
	if location := device.GetConnectLocation(); location != nil {
		t.Fatalf("the connect location after the destination was removed: %+v", location)
	}
	if generation := device.GetWindowStatus().ConnectionGeneration; generation != firstGeneration+2 {
		t.Fatalf("the window's generation after the destination was removed is %d, want %d", generation, firstGeneration+2)
	}
}

// The settings a host reads with the connection, for its vpn service, its
// provider card and its network callbacks. A read during a change answers the
// last finished write, and each later write is read at once.
func TestDeviceLocalHostSettingsAnswerWhileADestinationChangeHoldsStateLock(t *testing.T) {
	held := newHeldDestinationDeviceWithProvider(t, true)
	device := held.device
	type hostSettings struct {
		routeLocal         bool
		provideMode        ProvideMode
		provideControlMode ProvideControlMode
		provideNetworkMode ProvideNetworkMode
		showRatingDialog   bool
	}
	// every use is enough to be asked for a rating
	func() {
		device.stats.stateLock.Lock()
		defer device.stats.stateLock.Unlock()
		device.stats.successConnectDuration = 0
		device.stats.successByteCount = 0
	}()
	read := func() hostSettings {
		return hostSettings{
			routeLocal:         device.GetRouteLocal(),
			provideMode:        device.GetProvideMode(),
			provideControlMode: device.GetProvideControlMode(),
			provideNetworkMode: device.GetProvideNetworkMode(),
			showRatingDialog:   device.GetCanShowRatingDialog() && device.GetShouldShowRatingDialog(),
		}
	}
	for _, want := range []hostSettings{
		{routeLocal: true, provideMode: ProvideModePublic, provideControlMode: ProvideControlModeAlways, provideNetworkMode: ProvideNetworkModeAll, showRatingDialog: true},
		{routeLocal: false, provideMode: ProvideModeNetwork, provideControlMode: ProvideControlModeNetwork, provideNetworkMode: ProvideNetworkModeWiFi},
	} {
		device.SetRouteLocal(want.routeLocal)
		device.SetProvideControlMode(want.provideControlMode)
		device.SetProvideNetworkMode(want.provideNetworkMode)
		device.SetCanShowRatingDialog(want.showRatingDialog)
		if settings := read(); settings != want {
			t.Fatalf("the device reads %+v after the writes, want %+v", settings, want)
		}
	}
	// the provide mode on its own, which the manual control mode leaves as set
	device.SetProvideControlMode(ProvideControlModeManual)
	device.SetProvideMode(ProvideModeFriendsAndFamily)
	device.SetCanShowRatingDialog(true)
	want := hostSettings{
		routeLocal:         false,
		provideMode:        ProvideModeFriendsAndFamily,
		provideControlMode: ProvideControlModeManual,
		provideNetworkMode: ProvideNetworkModeWiFi,
		showRatingDialog:   true,
	}

	release, reconnectDone := held.holdReconnect(t)
	answered := make(chan hostSettings, 1)
	go func() {
		answered <- read()
	}()
	select {
	case settings := <-answered:
		if settings != want {
			t.Fatalf("the settings while the destination was rebuilt: %+v, want %+v", settings, want)
		}
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the settings waited on stateLock while a destination change held it")
	}
	release()
	<-reconnectDone
	if settings := read(); settings != want {
		t.Fatalf("the settings after the reconnect: %+v, want %+v", settings, want)
	}
}

// A host reads the provide modes and whether the device provides one after the
// other, without a lock. While a change of the mode builds its provider it reads
// the mode before it, and with the new mode what that turned on.
func TestDeviceLocalProvideModesShowOnceTheirProviderStands(t *testing.T) {
	device := newHeldDestinationDeviceWithProvider(t, true).device
	device.SetProvideControlMode(ProvideControlModeManual)
	device.SetProvideMode(ProvideModeNone)
	type provideState struct {
		controlMode ProvideControlMode
		mode        ProvideMode
		enabled     bool
	}
	read := func() provideState {
		return provideState{
			controlMode: device.GetProvideControlMode(),
			mode:        device.GetProvideMode(),
			enabled:     device.GetProvideEnabled(),
		}
	}
	before := provideState{controlMode: ProvideControlModeManual, mode: ProvideModeNone}
	if state := read(); state != before {
		t.Fatalf("the device begins with %+v, want %+v", state, before)
	}
	building := []provideState{}
	device.stateLock.Lock()
	device.newRemoteUserNatProviderForTest = func(
		client *connect.Client,
		localUserNat *connect.LocalUserNat,
		settings *connect.RemoteUserNatProviderSettings,
	) *connect.RemoteUserNatProvider {
		building = append(building, read())
		return connect.NewRemoteUserNatProvider(client, localUserNat, settings)
	}
	device.stateLock.Unlock()

	device.SetProvideControlMode(ProvideControlModeNetwork)
	if len(building) != 1 || building[0] != before {
		t.Fatalf("while the provider was built the device read %+v, want %+v once", building, before)
	}
	after := provideState{controlMode: ProvideControlModeNetwork, mode: ProvideModeNetwork, enabled: true}
	if state := read(); state != after {
		t.Fatalf("the device reads %+v after the change, want %+v", state, after)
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

// The host reports its own state from its ui thread: the physical network is
// gone or back, the platform's pause of providing, the tunnel is up or down.
// Play Android vitals, 60 days to 2026-12-03: the main thread inside
// DeviceLocal.setOffline, setProvidePaused and setTunnelStarted, from the
// network callbacks, as it had been inside networkChanged.
func TestDeviceLocalHostReportsReturnWhileADestinationChangeHoldsStateLock(t *testing.T) {
	held := newHeldDestinationDeviceWithProvider(t, true)
	device := held.device
	contractManager := device.providerClientSnapshot().ContractManager()
	// a device begins offline until its host reports a network
	device.SetOffline(false)
	if device.GetOffline() || device.GetProvidePaused() || contractManager.IsProvidePaused() {
		t.Fatal("the device began offline or paused")
	}

	release, reconnectDone := held.holdReconnect(t)
	type hostState struct {
		offline        bool
		providePaused  bool
		providerPaused bool
		tunnelStarted  bool
	}
	for _, c := range []struct {
		name   string
		report func()
		want   hostState
	}{
		{"SetOffline(true)", func() { device.SetOffline(true) }, hostState{offline: true, tunnelStarted: true}},
		{"SetProvidePaused(true)", func() { device.SetProvidePaused(true) }, hostState{offline: true, providePaused: true, providerPaused: true, tunnelStarted: true}},
		{"SetTunnelStarted(false)", func() { device.SetTunnelStarted(false) }, hostState{offline: true, providePaused: true, providerPaused: true}},
		{"SetOffline(false)", func() { device.SetOffline(false) }, hostState{providePaused: true, providerPaused: true}},
		{"SetProvidePaused(false)", func() { device.SetProvidePaused(false) }, hostState{}},
		{"SetPerformanceDegraded(true)", func() { device.SetPerformanceDegraded(true) }, hostState{}},
		{"ProbeAllExits", func() { device.ProbeAllExits() }, hostState{}},
	} {
		answered := make(chan hostState, 1)
		go func() {
			c.report()
			// the report holds at once for its reader, still without the lock
			answered <- hostState{
				offline:        device.GetOffline(),
				providePaused:  device.GetProvidePaused(),
				providerPaused: contractManager.IsProvidePaused(),
				tunnelStarted:  device.GetTunnelStarted(),
			}
		}()
		select {
		case state := <-answered:
			if state != c.want {
				t.Fatalf("%s: the device reads %+v, want %+v", c.name, state, c.want)
			}
		case <-time.After(hotGetterTestGuardTimeout):
			t.Fatalf("%s waited on stateLock while a destination change held it", c.name)
		}
	}
	release()
	<-reconnectDone
}

// A host's performance state holds for every window as it is reported: the one
// that is connected, and one that is being built when the report comes.
func TestDeviceLocalEveryWindowReadsThePerformanceState(t *testing.T) {
	held := newHeldDestinationDevice(t)
	device := held.device
	// what the current window reads for its probe timings
	windowDegraded := func() bool {
		window := reflect.ValueOf(device.activityMultiClient.Load()).Elem()
		degradedMode := window.FieldByName("settings").Elem().FieldByName("DegradedMode")
		return (*atomic.Bool)(degradedMode.UnsafePointer()).Load()
	}
	connect.AssertEqual(t, false, windowDegraded())
	device.SetPerformanceDegraded(true)
	connect.AssertEqual(t, true, windowDegraded())

	release, reconnectDone := held.holdReconnect(t)
	reported := make(chan struct{})
	go func() {
		defer close(reported)
		device.SetPerformanceDegraded(false)
	}()
	select {
	case <-reported:
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the performance state waited on stateLock while a destination change held it")
	}
	release()
	<-reconnectDone
	connect.AssertEqual(t, false, windowDegraded())
	device.SetPerformanceDegraded(true)
	connect.AssertEqual(t, true, windowDegraded())
}

// A report is told to its listeners once, and a repeat of it not at all.
func TestDeviceLocalHostReportsTellTheirListenersOnce(t *testing.T) {
	held := newHeldDestinationDeviceWithProvider(t, true)
	device := held.device
	device.SetOffline(false)
	events := &hostReportEvents{}
	defer device.AddOfflineChangeListener(events).Close()
	defer device.AddProvidePausedChangeListener(events).Close()
	defer device.AddTunnelChangeListener(events).Close()

	for range 2 {
		device.SetOffline(true)
		device.SetProvidePaused(true)
		device.SetTunnelStarted(false)
	}
	for range 2 {
		device.SetOffline(false)
		device.SetProvidePaused(false)
		device.SetTunnelStarted(true)
	}
	want := "offline true, paused true, tunnel false, offline false, paused false, tunnel true, "
	if events.told != want {
		t.Fatalf("the listeners were told %q, want %q", events.told, want)
	}
}

// What a device told its host state listeners, which are called on the
// reporter's goroutine.
type hostReportEvents struct {
	told string
}

func (self *hostReportEvents) OfflineChanged(offline bool, vpnInterfaceWhileOffline bool) {
	self.told += fmt.Sprintf("offline %t, ", offline)
}

func (self *hostReportEvents) ProvidePausedChanged(providePaused bool) {
	self.told += fmt.Sprintf("paused %t, ", providePaused)
}

func (self *hostReportEvents) TunnelChanged(tunnelStarted bool) {
	self.told += fmt.Sprintf("tunnel %t, ", tunnelStarted)
}
