// A change the device reports while the app's next write is still queued
// reaches the listeners (device_remote_held_reports.go). The setters return at
// once and the remote's writer delivers their writes, so an app's connect tap
// has its provide mode write applied and reported while its connect write
// waits. The remote dropped such a report, for the next sync to replay, and no
// sync follows a delivered write: the listeners and the getters kept the value
// from before the tap.
//
// The device is a real one over its real rpc. The writer is held between two
// writes by a listener it tells, and also ahead of the first when the device
// reports it, so the second is queued before the device has the first. A report
// has landed once the remote hears a change the device made after it, so every
// ordering is a barrier, never a timing. Timers only bound a broken run.
package sdk

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Holds the goroutine that tells it route local until released, for each tell
// it is armed for: the writer's, as it ends the route local write the test
// makes next. Any other tell passes. A connection's sync replays route local to
// the remote, which tells a listener that registered since the last report
// (registering forgets what was told) on the goroutine that lands every report
// of that connection; held there, no report after it would land.
type testingWriterHold struct {
	stateLock sync.Mutex
	armed     int
	entered   chan struct{}
	release   chan struct{}
}

// The next route local tell is held.
func (self *testingWriterHold) arm() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.armed += 1
}

func (self *testingWriterHold) RouteLocalChanged(routeLocal bool) {
	hold := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.armed == 0 {
			return false
		}
		self.armed -= 1
		return true
	}()
	if !hold {
		return
	}
	self.entered <- struct{}{}
	<-self.release
}

// Hears each provide paused change the device makes.
type testingReportsLanded struct {
	landed chan bool
}

func (self *testingReportsLanded) ProvidePausedChanged(providePaused bool) {
	self.landed <- providePaused
}

// A device and a remote of it with a live rpc.
type testingHeldReports struct {
	deviceLocal  *DeviceLocal
	deviceRemote *DeviceRemote
	writerHold   *testingWriterHold
	landed       *testingReportsLanded
}

func newTestingHeldReports(t *testing.T) *testingHeldReports {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	deviceLocalSettings := testDeviceLocalSettingsRpc()
	deviceLocalSettings.DisableLogging = true
	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, deviceLocalSettings, clientId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceLocal.Close)
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	deviceRemote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, settings, clientId, testing_deviceRpcDialer(settings))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceRemote.Close)
	// the remote dials and syncs as it is made. A Sync on top would end that
	// connection for a new one, whose sync takes the writes the test queues
	if !deviceRemote.waitForSync(30 * time.Second) {
		t.Fatal("the remote did not sync")
	}

	self := &testingHeldReports{
		deviceLocal:  deviceLocal,
		deviceRemote: deviceRemote,
		writerHold: &testingWriterHold{
			entered: make(chan struct{}),
			release: make(chan struct{}),
		},
		landed: &testingReportsLanded{landed: make(chan bool, 16)},
	}
	holdSub := deviceRemote.AddRouteLocalChangeListener(self.writerHold)
	t.Cleanup(holdSub.Close)
	landedSub := deviceRemote.AddProvidePausedChangeListener(self.landed)
	t.Cleanup(landedSub.Close)
	self.reportsLanded(t)
	return self
}

// Returns once the remote has handled every report the device has queued: the
// device sends its reports in the order it queued them, and the remote handles
// them in the order they arrive.
func (self *testingHeldReports) reportsLanded(t *testing.T) {
	t.Helper()
	providePaused := !self.deviceLocal.GetProvidePaused()
	self.deviceLocal.SetProvidePaused(providePaused)
	for {
		select {
		case landed := <-self.landed.landed:
			if landed == providePaused {
				return
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the device's reports did not land")
		}
	}
}

// Makes the app's two writes and lands what the device reports between them:
// the device applied `first` and made `deviceChange`, and `second` is queued.
// Runs `whileQueued` there, then delivers `second` and lands what the device
// reports of it. Both writes are queued before the writer delivers `first`.
func (self *testingHeldReports) reportWhileWriteQueued(
	t *testing.T,
	first func(deviceRemote *DeviceRemote),
	deviceChange func(deviceLocal *DeviceLocal),
	second func(deviceRemote *DeviceRemote),
	whileQueued func(),
) {
	t.Helper()
	// a route local write the writer is held in as it ends
	holdWriter := func() {
		self.writerHold.arm()
		self.deviceRemote.SetRouteLocal(!self.deviceRemote.GetRouteLocal())
	}
	writerHeld := func() {
		select {
		case <-self.writerHold.entered:
		case <-time.After(30 * time.Second):
			t.Fatal("the writer did not reach the write ahead of the queued one")
		}
	}
	if first != nil {
		// the device reports `first` as soon as it has it, so the writer is
		// held ahead of it until `second` is queued too
		holdWriter()
		writerHeld()
		func() {
			// also when a check ends the test, so the writer joins
			defer func() { self.writerHold.release <- struct{}{} }()
			// the device's report of that route local write lands first. A
			// report lands as the device sends it, after the write ends, and
			// one that lands after the next route local write ends tells the
			// value from before it, which would be held in place of the
			// writer's tell
			self.reportsLanded(t)
			first(self.deviceRemote)
			holdWriter()
			second(self.deviceRemote)
		}()
	} else {
		holdWriter()
		second(self.deviceRemote)
	}
	writerHeld()
	func() {
		// also when a check ends the test, so the writer joins
		defer func() { self.writerHold.release <- struct{}{} }()
		if deviceChange != nil {
			deviceChange(self.deviceLocal)
		}
		self.reportsLanded(t)
		if whileQueued != nil {
			whileQueued()
		}
	}()
	testingDeviceRemoteWritesDelivered(t, self.deviceRemote)
	self.reportsLanded(t)
}

// The provide mode and provide enabled follow the connect and control mode
// writes too, so a connect write queued behind the write that changed them had
// the device's report of the change dropped.
func TestDeviceRemoteTellsAProvideChangeReportedWhileAConnectIsQueued(t *testing.T) {
	location := testingConnectStateLocation("first")
	otherLocation := testingConnectStateLocation("second")
	for _, testCase := range []struct {
		name string
		// the device's control and provide mode at the start
		controlMode ProvideControlMode
		provideMode ProvideMode
		first       func(deviceRemote *DeviceRemote)
		second      func(deviceRemote *DeviceRemote)
		// what the listeners heard last, and the device's state at the end
		wantProvideMode string
		wantProvide     bool
	}{
		{
			name:        "ProvideModeThenConnect",
			controlMode: ProvideControlModeManual,
			provideMode: ProvideModeNone,
			first: func(deviceRemote *DeviceRemote) {
				deviceRemote.SetProvideMode(ProvideModePublic)
			},
			second: func(deviceRemote *DeviceRemote) {
				deviceRemote.SetConnectLocation(location)
			},
			wantProvideMode: "public",
			wantProvide:     true,
		},
		{
			name:        "ControlModeThenConnect",
			controlMode: ProvideControlModeNever,
			provideMode: ProvideModeNone,
			first: func(deviceRemote *DeviceRemote) {
				deviceRemote.SetProvideControlMode(ProvideControlModeAlways)
			},
			second: func(deviceRemote *DeviceRemote) {
				deviceRemote.SetConnectLocation(location)
			},
			wantProvideMode: "public",
			wantProvide:     true,
		},
		{
			// the connect view controller's tap under the auto control mode
			name:        "AutoConnectTap",
			controlMode: ProvideControlModeAuto,
			provideMode: ProvideModeNetwork,
			first: func(deviceRemote *DeviceRemote) {
				deviceRemote.SetProvideMode(ProvideModePublic)
			},
			second: func(deviceRemote *DeviceRemote) {
				deviceRemote.Reconnect(location)
			},
			wantProvideMode: "public",
			wantProvide:     true,
		},
		{
			name:        "AutoConnectThenOtherLocation",
			controlMode: ProvideControlModeAuto,
			provideMode: ProvideModeNetwork,
			first: func(deviceRemote *DeviceRemote) {
				deviceRemote.SetConnectLocation(location)
			},
			second: func(deviceRemote *DeviceRemote) {
				deviceRemote.SetConnectLocation(otherLocation)
			},
			wantProvideMode: "public",
			wantProvide:     true,
		},
		{
			// the queued write changes the mode again: the latest is heard last
			name:        "AutoConnectThenDisconnect",
			controlMode: ProvideControlModeAuto,
			provideMode: ProvideModeNetwork,
			first: func(deviceRemote *DeviceRemote) {
				deviceRemote.SetConnectLocation(location)
			},
			second: func(deviceRemote *DeviceRemote) {
				deviceRemote.RemoveDestination()
			},
			wantProvideMode: "network",
			wantProvide:     true,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			held := newTestingHeldReports(t)
			held.deviceLocal.SetProvideControlMode(testCase.controlMode)
			held.deviceLocal.SetProvideMode(testCase.provideMode)
			held.reportsLanded(t)

			recorder := &testingSettingRecorder{}
			provideModeSub := held.deviceRemote.AddProvideModeChangeListener(recorder)
			defer provideModeSub.Close()
			provideSub := held.deviceRemote.AddProvideChangeListener(recorder)
			defer provideSub.Close()

			provideEvent := fmt.Sprintf("provide:%t", testCase.wantProvide)
			held.reportWhileWriteQueued(t, testCase.first, nil, testCase.second, func() {
				// a report made before the device had the queued write is not
				// told yet
				if events := recorder.get(); slices.Contains(events, provideEvent) {
					t.Errorf("with the connect write queued the listeners heard %v", events)
				}
			})

			events := recorder.get()
			lastProvideMode := ""
			lastProvide := ""
			for _, event := range events {
				if event == "provide:true" || event == "provide:false" {
					lastProvide = event
				} else {
					lastProvideMode = event
				}
			}
			if lastProvide != provideEvent {
				t.Errorf("the provide listeners last heard %q of %v, want %q", lastProvide, events, provideEvent)
			}
			if lastProvideMode != "provideMode:"+testCase.wantProvideMode {
				t.Errorf("the provide mode listeners last heard %q of %v, want %s", lastProvideMode, events, testCase.wantProvideMode)
			}
			// the getters answer at once, before any read of theirs lands
			if provideEnabled := held.deviceRemote.GetProvideEnabled(); provideEnabled != held.deviceLocal.GetProvideEnabled() {
				t.Errorf("provide enabled reads %t, the device's is %t", provideEnabled, !provideEnabled)
			}
			if provideMode := held.deviceRemote.GetProvideMode(); provideMode != held.deviceLocal.GetProvideMode() {
				t.Errorf(
					"the provide mode reads %s, the device's is %s",
					testingProvideModeName(provideMode), testingProvideModeName(held.deviceLocal.GetProvideMode()),
				)
			}
		})
	}
}

// The offline listeners hear offline and the vpn interface while offline, which
// have a write each: the device's own change of one is told also when it
// reports it while a write of the other is queued.
func TestDeviceRemoteTellsAnOfflineChangeReportedWhileTheOtherHalfIsQueued(t *testing.T) {
	held := newTestingHeldReports(t)
	held.deviceLocal.SetOffline(false)
	held.deviceLocal.SetVpnInterfaceWhileOffline(false)
	recorder := &testingSettingRecorder{}
	offlineSub := held.deviceRemote.AddOfflineChangeListener(recorder)
	defer offlineSub.Close()
	held.reportsLanded(t)

	// the device goes offline while the app writes the value the device holds
	held.reportWhileWriteQueued(
		t,
		nil,
		func(deviceLocal *DeviceLocal) { deviceLocal.SetOffline(true) },
		func(deviceRemote *DeviceRemote) { deviceRemote.SetVpnInterfaceWhileOffline(false) },
		nil,
	)
	if last := recorder.last(); last != "offline:true/false" {
		t.Errorf("after the device went offline the listeners last heard %q of %v", last, recorder.get())
	}
	connect.AssertEqual(t, held.deviceRemote.GetOffline(), true)

	held.reportWhileWriteQueued(
		t,
		nil,
		func(deviceLocal *DeviceLocal) { deviceLocal.SetVpnInterfaceWhileOffline(true) },
		func(deviceRemote *DeviceRemote) { deviceRemote.SetOffline(true) },
		nil,
	)
	if last := recorder.last(); last != "offline:true/true" {
		t.Errorf("after the device kept its vpn interface the listeners last heard %q of %v", last, recorder.get())
	}
	connect.AssertEqual(t, held.deviceRemote.GetVpnInterfaceWhileOffline(), true)
}

// Records what the listeners of the value settings hear, spelled as
// testingValueSettings spells the values.
type testingValueSettingRecorder struct {
	testingSettingRecorder
}

func (self *testingValueSettingRecorder) PerformanceProfileChanged(performanceProfile *PerformanceProfile) {
	if testingPostQuantumOn(performanceProfile) {
		self.add("pq")
	} else {
		self.add("classical")
	}
}

func (self *testingValueSettingRecorder) ProvideNetworkModeChanged(provideNetworkMode ProvideNetworkMode) {
	self.add(provideNetworkMode)
}

func (self *testingValueSettingRecorder) CanShowRatingDialogChanged(canShowRatingDialog bool) {
	self.add(fmt.Sprintf("%t", canShowRatingDialog))
}

func (self *testingValueSettingRecorder) CanPromptIntroFunnelChanged(canPromptIntroFunnel bool) {
	self.add(fmt.Sprintf("%t", canPromptIntroFunnel))
}

func (self *testingValueSettingRecorder) CanReferChanged(canRefer bool) {
	self.add(fmt.Sprintf("%t", canRefer))
}

func (self *testingValueSettingRecorder) AllowForegroundChanged(allowForeground bool) {
	self.add(fmt.Sprintf("%t", allowForeground))
}

func (self *testingValueSettingRecorder) DefaultLocationChanged(location *ConnectLocation) {
	if location == nil {
		self.add("none")
	} else {
		self.add(location.Name)
	}
}

func (self *testingValueSettingRecorder) TransportSettingsChanged(transportSettings *TransportSettings) {
	self.add(testingValueSettingTransportValue(transportSettings))
}

func (self *testingValueSettingRecorder) ProviderTransportSettingsChanged(transportSettings *TransportSettings) {
	self.add(testingValueSettingTransportValue(transportSettings))
}

func (self *testingValueSettingRecorder) BlockActionOverridesChanged(overrides *BlockActionOverrideList) {
	self.add(testingValueSettingSplitRulesValue(overrides))
}

func (self *testingValueSettingRecorder) DnsResolverSettingsChanged(dnsResolverSettings *DnsResolverSettings) {
	self.add(testingValueSettingDnsValue(dnsResolverSettings))
}

// A value setting's listeners hear a delivered write from the device's report
// alone, and the device reports nothing of a write that changes nothing. So a
// device change reported while a write of the same value is queued, as the
// first of two equal writes is, has to be told by that write.
func TestDeviceRemoteTellsAValueSettingReportedWhileAnEqualWriteIsQueued(t *testing.T) {
	held := newTestingHeldReports(t)
	// the device holds another value of each at the start. A location and a rule
	// are the same one on the device and in the write
	defaultLocation := testingValueSettingLocation("chosen-location")
	splitRules := testingValueSettingSplitRules("new.example")
	for _, setting := range []struct {
		name        string
		value       string
		write       func(device Device)
		addListener func(recorder *testingValueSettingRecorder) Sub
	}{
		{
			name:  "PerformanceProfile",
			value: "classical",
			write: func(device Device) { device.SetPerformanceProfile(testingValueSettingProfile("classical")) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddPerformanceProfileChangeListener(recorder)
			},
		},
		{
			name:  "ProvideNetworkMode",
			value: ProvideNetworkModeAll,
			write: func(device Device) { device.SetProvideNetworkMode(ProvideNetworkModeAll) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddProvideNetworkModeChangeListener(recorder)
			},
		},
		{
			name:  "CanShowRatingDialog",
			value: "false",
			write: func(device Device) { device.SetCanShowRatingDialog(false) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddCanShowRatingDialogChangeListener(recorder)
			},
		},
		{
			name:  "CanPromptIntroFunnel",
			value: "false",
			write: func(device Device) { device.SetCanPromptIntroFunnel(false) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddCanPromptIntroFunnelChangeListener(recorder)
			},
		},
		{
			name:  "CanRefer",
			value: "true",
			write: func(device Device) { device.SetCanRefer(true) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddCanReferChangeListener(recorder)
			},
		},
		{
			name:  "AllowForeground",
			value: "true",
			write: func(device Device) { device.SetAllowForeground(true) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddAllowForegroundChangeListener(recorder)
			},
		},
		{
			name:  "DefaultLocation",
			value: "chosen-location",
			write: func(device Device) { device.SetDefaultLocation(defaultLocation) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddDefaultLocationChangeListener(recorder)
			},
		},
		{
			name:  "TransportSettings",
			value: string(TransportModeH3),
			write: func(device Device) { device.SetTransportSettings(&TransportSettings{Mode: TransportModeH3}) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddTransportSettingsChangeListener(recorder)
			},
		},
		{
			name:  "ProviderTransportSettings",
			value: string(TransportModeH3),
			write: func(device Device) { device.SetProviderTransportSettings(&TransportSettings{Mode: TransportModeH3}) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddProviderTransportSettingsChangeListener(recorder)
			},
		},
		{
			name:  "BlockActionOverrides",
			value: "new.example",
			write: func(device Device) { device.SetBlockActionOverrides(splitRules) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddBlockActionOverridesChangeListener(recorder)
			},
		},
		{
			name:  "DnsResolverSettings",
			value: "fallback",
			write: func(device Device) { device.SetDnsResolverSettings(testingValueSettingDns("fallback")) },
			addListener: func(recorder *testingValueSettingRecorder) Sub {
				return held.deviceRemote.AddDnsResolverSettingsChangeListener(recorder)
			},
		},
	} {
		recorder := &testingValueSettingRecorder{}
		sub := setting.addListener(recorder)
		held.reportWhileWriteQueued(
			t,
			nil,
			func(deviceLocal *DeviceLocal) { setting.write(deviceLocal) },
			func(deviceRemote *DeviceRemote) { setting.write(deviceRemote) },
			nil,
		)
		if last := recorder.last(); last != setting.value {
			t.Errorf("%s: the listeners last heard %q of %q, want %q", setting.name, last, recorder.get(), setting.value)
		}
		sub.Close()
	}
}

// A sync replays every value, so it forgets the report held before it: a write
// delivered on the next connection must not tell the value from the last one.
func TestDeviceRemoteSyncForgetsAHeldReport(t *testing.T) {
	deviceRemote := testingConnectStateRemoteWithoutListeners(t)
	recorder := &testingSettingRecorder{}
	provideModeSub := deviceRemote.AddProvideModeChangeListener(recorder)
	t.Cleanup(provideModeSub.Close)
	provideMode := testingRemoteSettingNamed(t, "ProvideMode")

	// a report lands while a connect waits for the next sync, which takes it
	deviceRemote.SetConnectLocation(testingConnectStateLocation("queued"))
	testingReportSetting(t, deviceRemote, provideMode, "network")
	deviceRemote.takeSyncRequest()
	testingReportSetting(t, deviceRemote, provideMode, "public")

	// a write delivered on the new connection
	device := testingNewSettingFakeDevice()
	device.set(provideMode.name, "public")
	testingInstallSettingFakeDevice(t, deviceRemote, device)
	deviceRemote.SetRouteLocal(!deviceRemote.GetRouteLocal())
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	if last := recorder.last(); last != "provideMode:public" {
		t.Errorf("the listeners last heard %q of %v, want the new connection's report", last, recorder.get())
	}
}
