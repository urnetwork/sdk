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
const hotGetterTestGuardTimeout = 5 * time.Second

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

	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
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

// The profile a host reads as it draws its connection, and with each location
// list it opens. A read during a change answers the profile last set, as the
// caller's own copy, and each later profile is read at once.
func TestDeviceLocalPerformanceProfileAnswersWhileADestinationChangeHoldsStateLock(t *testing.T) {
	held := newHeldDestinationDevice(t)
	device := held.device
	if profile := device.GetPerformanceProfile(); !performanceProfileValuesEqual(profile, DefaultPerformanceProfile()) {
		t.Fatalf("a new device reads the profile %+v, want the default", profile)
	}
	want := &PerformanceProfile{
		WindowType: WindowTypeQuality,
		WindowSize: &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 4},
	}
	device.SetPerformanceProfile(want)

	release, reconnectDone := held.holdReconnect(t)
	type profileReads struct {
		first  *PerformanceProfile
		second *PerformanceProfile
	}
	answered := make(chan profileReads, 1)
	go func() {
		first := device.GetPerformanceProfile()
		if first != nil && first.WindowSize != nil {
			// the reader's own copy
			first.WindowSize.WindowSizeMin = 3
		}
		answered <- profileReads{first: first, second: device.GetPerformanceProfile()}
	}()
	select {
	case reads := <-answered:
		if reads.first == nil || reads.first.WindowType != want.WindowType || reads.first.PostQuantumEncryption {
			t.Fatalf("the profile while the destination was rebuilt: %+v, want %+v", reads.first, want)
		}
		if !performanceProfileValuesEqual(reads.second, want) {
			t.Fatalf("the profile after a reader changed its copy: %+v, want %+v", reads.second, want)
		}
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the profile waited on stateLock while a destination change held it")
	}
	release()
	<-reconnectDone
	if profile := device.GetPerformanceProfile(); !performanceProfileValuesEqual(profile, want) {
		t.Fatalf("the profile after the reconnect: %+v, want %+v", profile, want)
	}

	next := DefaultPerformanceProfile()
	next.StrictLocation = true
	device.SetPerformanceProfile(next)
	if profile := device.GetPerformanceProfile(); !performanceProfileValuesEqual(profile, next) {
		t.Fatalf("the profile after the next write: %+v, want %+v", profile, next)
	}
}

// What a device's listener reads from the device when it is told of a profile,
// beside what it was told.
type performanceProfileReader struct {
	device *DeviceLocal
	told   []*PerformanceProfile
	read   []*PerformanceProfile
}

func (self *performanceProfileReader) PerformanceProfileChanged(performanceProfile *PerformanceProfile) {
	self.told = append(self.told, performanceProfile)
	self.read = append(self.read, self.device.GetPerformanceProfile())
}

// A listener that is told a profile reads that profile from the device, and no
// profile, which a hosted device keeps, reads as none.
func TestDeviceLocalPerformanceProfileListenerReadsTheProfileItIsTold(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	settings.HostedIncompatible = true
	device := &DeviceLocal{
		settings:                          settings,
		performanceProfileChangeListeners: connect.NewCallbackList[PerformanceProfileChangeListener](),
	}
	if profile := device.GetPerformanceProfile(); profile != nil {
		t.Fatalf("a device with no profile reads %+v", profile)
	}
	reader := &performanceProfileReader{device: device}
	defer device.AddPerformanceProfileChangeListener(reader).Close()

	profiles := []*PerformanceProfile{
		{WindowType: WindowTypeSpeed, WindowSize: &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 4}},
		nil,
		{WindowType: WindowTypeQuality},
	}
	for _, profile := range profiles {
		device.SetPerformanceProfile(profile)
	}
	if len(reader.told) != len(profiles) {
		t.Fatalf("the listener was told %d profiles, want %d", len(reader.told), len(profiles))
	}
	for i, profile := range profiles {
		if !performanceProfileValuesEqual(reader.told[i], profile) || !performanceProfileValuesEqual(reader.read[i], profile) {
			t.Errorf("profile %d: told %+v and read %+v, want %+v", i, reader.told[i], reader.read[i], profile)
		}
	}
}

// A host opens a location list and the connect screen's pills from its ui
// thread as its main screen is set up, and each reads the device's profile as
// it opens.
func TestDeviceLocalProfileScreensOpenWhileADestinationChangeHoldsStateLock(t *testing.T) {
	held := newHeldDestinationDevice(t)
	device := held.device
	if !device.GetPerformanceProfile().PostQuantumEncryption {
		t.Fatal("the default profile has post-quantum encryption off, as a controller that read nothing")
	}
	connectViewController := device.OpenConnectViewController()
	defer device.CloseViewController(connectViewController)

	release, reconnectDone := held.holdReconnect(t)
	for _, c := range []struct {
		name string
		open func() error
	}{
		{"OpenLocationsViewController", func() error {
			vc := device.OpenLocationsViewController()
			defer device.CloseViewController(vc)
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			if !vc.requireModernProvider {
				return fmt.Errorf("the location list does not follow the profile's post quantum setting")
			}
			return nil
		}},
		{"OpenConnectPillStackViewController", func() error {
			vc := device.OpenConnectPillStackViewController(connectViewController)
			defer device.CloseViewController(vc)
			vc.stateLock.Lock()
			defer vc.stateLock.Unlock()
			if !vc.inputs.postQuantumEncryption {
				return fmt.Errorf("the connect pills do not follow the profile's post quantum setting")
			}
			return nil
		}},
	} {
		opened := make(chan error, 1)
		go func() {
			opened <- c.open()
		}()
		select {
		case err := <-opened:
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		case <-time.After(hotGetterTestGuardTimeout):
			t.Errorf("%s waited on stateLock while a destination change held it", c.name)
		}
	}
	release()
	<-reconnectDone
}

// What a host reads from its ui thread as its screens open beside the profile:
// the default location, the flags, the client limit and the carrier policies.
// Each answers the last finished write during a change, on its own, and each
// later write is read at once.
func TestDeviceLocalScreenSettingsAnswerWhileADestinationChangeHoldsStateLock(t *testing.T) {
	held := newHeldDestinationDeviceWithProvider(t, true)
	device := held.device
	set := func(on bool, name string, mode TransportMode, providerMode TransportMode) {
		device.SetCanPromptIntroFunnel(on)
		device.SetCanRefer(on)
		device.SetAllowForeground(on)
		device.SetDefaultLocation(&ConnectLocation{
			ConnectLocationId: &ConnectLocationId{BestAvailable: true},
			Name:              name,
		})
		device.SetTransportSettings(&TransportSettings{Mode: mode})
		device.SetProviderTransportSettings(&TransportSettings{Mode: providerMode})
	}
	enabledTransportTypes := func(mode TransportMode) string {
		enabled := map[TransportType]bool{}
		for _, transportType := range (&TransportSettings{Mode: mode}).enabledTransportTypes() {
			enabled[transportType] = true
		}
		return fmt.Sprint(enabled)
	}
	type screenRead struct {
		name string
		read func() string
		want string
	}
	screenReads := func(on bool, name string, mode TransportMode, providerMode TransportMode) []screenRead {
		return []screenRead{
			{"GetCanPromptIntroFunnel", func() string { return fmt.Sprint(device.GetCanPromptIntroFunnel()) }, fmt.Sprint(on)},
			{"GetCanRefer", func() string { return fmt.Sprint(device.GetCanRefer()) }, fmt.Sprint(on)},
			{"GetAllowForeground", func() string { return fmt.Sprint(device.GetAllowForeground()) }, fmt.Sprint(on)},
			{"GetDefaultLocation", func() string { return device.GetDefaultLocation().Name }, name},
			{"GetClientLimitStatus", func() string { return device.GetClientLimitStatus().Status }, ClientLimitStatusNone},
			{"GetTransportSettings", func() string { return device.GetTransportSettings().Mode }, mode},
			{"GetProviderTransportSettings", func() string { return device.GetProviderTransportSettings().Mode }, providerMode},
			{"OpenContractViewController", func() string {
				vc := device.OpenContractViewController()
				defer device.CloseViewController(vc)
				vc.stateLock.Lock()
				defer vc.stateLock.Unlock()
				return fmt.Sprint(vc.enabledTransportTypes) + fmt.Sprint(vc.enabledProviderTransportTypes)
			}, enabledTransportTypes(mode) + enabledTransportTypes(providerMode)},
		}
	}
	set(true, "the first default", TransportModeH1, TransportModeH3)

	release, reconnectDone := held.holdReconnect(t)
	for _, c := range screenReads(true, "the first default", TransportModeH1, TransportModeH3) {
		answered := make(chan string, 1)
		go func() {
			answered <- c.read()
		}()
		select {
		case value := <-answered:
			if value != c.want {
				t.Errorf("%s while the destination was rebuilt: %s, want %s", c.name, value, c.want)
			}
		case <-time.After(hotGetterTestGuardTimeout):
			t.Errorf("%s waited on stateLock while a destination change held it", c.name)
		}
	}
	release()
	<-reconnectDone

	set(false, "the next default", TransportModeH3, TransportModeH1)
	for _, c := range screenReads(false, "the next default", TransportModeH3, TransportModeH1) {
		if value := c.read(); value != c.want {
			t.Errorf("%s after the next write: %s, want %s", c.name, value, c.want)
		}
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
