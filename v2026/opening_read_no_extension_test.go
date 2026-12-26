//go:build !ios_extension

// A change that lands while a screen first reads the device stays: the
// transports shown as allowed, the blocked traffic and its counts, the DNS
// lookups, the hotspot's devices and status, the extender status, the
// connected providers, and the connection the speed check and the connect
// pills show. The older answer used to replace it until the next change.
package sdk

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A device that reports a change from inside a read and then answers what was
// before it. Each report is made once, by the first read of its value.
type testingReportDuringReadDevice struct {
	*DeviceLocal

	transportSettings                 *TransportSettings
	transportSettingsListener         TransportSettingsChangeListener
	providerTransportSettings         *TransportSettings
	providerTransportSettingsListener ProviderTransportSettingsChangeListener

	blockActions         *BlockActionWindow
	blockActionsListener BlockActionWindowChangeListener
	blockStats           *BlockStats
	blockStatsListener   BlockStatsChangeListener
	overrides            *BlockActionOverrideList
	overridesListener    BlockActionOverridesChangeListener

	dnsLookups         *DnsLookupWindow
	dnsLookupsListener DnsLookupWindowChangeListener

	extenderStatus         *ExtenderStatus
	extenderStatusListener ExtenderStatusChangeListener

	hotspotDevices         *HotspotProxyDevices
	hotspotDevicesListener HotspotProxyDevicesChangeListener
	hotspotStatus          *HotspotProxyStatus
	hotspotStatusReported  bool
	hotspotStatusListener  HotspotProxyStatusChangeListener

	locations         *ConnectedProviderLocationList
	locationsReported bool
	locationsListener ConnectedProviderLocationChangeListener
}

func newTestingReportDuringReadDevice(t *testing.T) *testingReportDuringReadDevice {
	return &testingReportDuringReadDevice{DeviceLocal: testingSplitDevice(t)}
}

// Reports the value from inside its first read.
func testingReportOnce[T any](value **T, report func(value *T)) {
	if reported := *value; reported != nil {
		*value = nil
		report(reported)
	}
}

func testingNoSub() Sub {
	return newSub(func() {})
}

func (self *testingReportDuringReadDevice) AddTransportSettingsChangeListener(listener TransportSettingsChangeListener) Sub {
	self.transportSettingsListener = listener
	return testingNoSub()
}

func (self *testingReportDuringReadDevice) GetTransportSettings() *TransportSettings {
	testingReportOnce(&self.transportSettings, self.transportSettingsListener.TransportSettingsChanged)
	return self.DeviceLocal.GetTransportSettings()
}

func (self *testingReportDuringReadDevice) AddProviderTransportSettingsChangeListener(listener ProviderTransportSettingsChangeListener) Sub {
	self.providerTransportSettingsListener = listener
	return testingNoSub()
}

func (self *testingReportDuringReadDevice) GetProviderTransportSettings() *TransportSettings {
	testingReportOnce(&self.providerTransportSettings, self.providerTransportSettingsListener.ProviderTransportSettingsChanged)
	return self.DeviceLocal.GetProviderTransportSettings()
}

func (self *testingReportDuringReadDevice) AddBlockActionWindowChangeListener(listener BlockActionWindowChangeListener) Sub {
	self.blockActionsListener = listener
	return testingNoSub()
}

func (self *testingReportDuringReadDevice) GetBlockActions() *BlockActionWindow {
	testingReportOnce(&self.blockActions, self.blockActionsListener.BlockActionWindowChanged)
	return &BlockActionWindow{BlockActions: NewBlockActionList()}
}

func (self *testingReportDuringReadDevice) AddBlockStatsChangeListener(listener BlockStatsChangeListener) Sub {
	self.blockStatsListener = listener
	return testingNoSub()
}

func (self *testingReportDuringReadDevice) GetBlockStats() *BlockStats {
	testingReportOnce(&self.blockStats, self.blockStatsListener.BlockStatsChanged)
	return &BlockStats{}
}

func (self *testingReportDuringReadDevice) AddBlockActionOverridesChangeListener(listener BlockActionOverridesChangeListener) Sub {
	self.overridesListener = listener
	return testingNoSub()
}

func (self *testingReportDuringReadDevice) GetBlockActionOverrides() *BlockActionOverrideList {
	testingReportOnce(&self.overrides, self.overridesListener.BlockActionOverridesChanged)
	return NewBlockActionOverrideList()
}

func (self *testingReportDuringReadDevice) AddDnsLookupWindowChangeListener(listener DnsLookupWindowChangeListener) Sub {
	self.dnsLookupsListener = listener
	return testingNoSub()
}

func (self *testingReportDuringReadDevice) GetDnsLookups() *DnsLookupWindow {
	testingReportOnce(&self.dnsLookups, self.dnsLookupsListener.DnsLookupWindowChanged)
	return &DnsLookupWindow{DnsLookups: NewDnsLookupList()}
}

func (self *testingReportDuringReadDevice) AddExtenderStatusChangeListener(listener ExtenderStatusChangeListener) Sub {
	self.extenderStatusListener = listener
	return testingNoSub()
}

func (self *testingReportDuringReadDevice) GetExtenderStatus() *ExtenderStatus {
	testingReportOnce(&self.extenderStatus, self.extenderStatusListener.ExtenderStatusChanged)
	return &ExtenderStatus{FeedIp: "192.0.2.1"}
}

func (self *testingReportDuringReadDevice) AddHotspotProxyDevicesChangeListener(listener HotspotProxyDevicesChangeListener) Sub {
	self.hotspotDevicesListener = listener
	return testingNoSub()
}

func (self *testingReportDuringReadDevice) GetHotspotProxyDevices() *HotspotProxyDevices {
	if self.hotspotDevicesListener != nil {
		testingReportOnce(&self.hotspotDevices, self.hotspotDevicesListener.HotspotProxyDevicesChanged)
	}
	return newEmptyHotspotProxyDevices()
}

func (self *testingReportDuringReadDevice) AddHotspotProxyStatusChangeListener(listener HotspotProxyStatusChangeListener) Sub {
	self.hotspotStatusListener = listener
	return testingNoSub()
}

// The listener asks again, from inside the first read, and hears the change.
func (self *testingReportDuringReadDevice) GetHotspotProxyStatus() *HotspotProxyStatus {
	if self.hotspotStatus == nil || self.hotspotStatusReported {
		return self.hotspotStatus
	}
	self.hotspotStatusReported = true
	self.hotspotStatusListener.HotspotProxyStatusChanged()
	return newUnavailableHotspotProxyStatus()
}

func (self *testingReportDuringReadDevice) AddConnectedProviderLocationChangeListener(listener ConnectedProviderLocationChangeListener) Sub {
	self.locationsListener = listener
	return testingNoSub()
}

// The listener asks again, from inside the first read, and hears the change.
func (self *testingReportDuringReadDevice) GetConnectedProviderLocations() *ConnectedProviderLocationList {
	if self.locations == nil || self.locationsReported {
		return self.locations
	}
	self.locationsReported = true
	self.locationsListener.ConnectedProviderLocationsChanged()
	return NewConnectedProviderLocationList()
}

// Only H3: other than the default settings, which the device answers.
func testingChangedTransportSettings() (*TransportSettings, map[TransportType]bool) {
	settings := &TransportSettings{Mode: TransportModeH3, AutoModePriorities: NewTransportModePriorityList()}
	enabled := map[TransportType]bool{}
	for _, transportType := range settings.enabledTransportTypes() {
		enabled[transportType] = true
	}
	return settings, enabled
}

func TestTransportSettingsChangedAsTheStatsOpenAreShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	settings, enabled := testingChangedTransportSettings()
	device.transportSettings = settings
	vc := newContractViewController(t.Context(), device)
	defer vc.Close()

	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	connect.AssertEqual(t, vc.enabledTransportTypes, enabled)
}

func TestProviderTransportSettingsChangedAsTheStatsOpenAreShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	settings, enabled := testingChangedTransportSettings()
	device.providerTransportSettings = settings
	vc := newContractViewController(t.Context(), device)
	defer vc.Close()

	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	connect.AssertEqual(t, vc.enabledProviderTransportTypes, enabled)
}

func TestBlockedTrafficChangedAsItsPageOpensIsShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	blockActions := NewBlockActionList()
	blockActions.Add(testingSplitAction(true, false, []string{"blocked.example"}, nil))
	blockActions.Get(0).Time = time.Now().UnixMilli()
	device.blockActions = &BlockActionWindow{BlockActions: blockActions}
	vc := newBlockActionViewController(t.Context(), device)
	defer vc.Close()
	connect.AssertEqual(t, vc.GetBlockActions().Len(), 1)
}

func TestBlockCountsChangedAsTheirPageOpensAreShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	device.blockStats = &BlockStats{BlockedCount: 7}
	vc := newBlockActionViewController(t.Context(), device)
	defer vc.Close()

	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	connect.AssertEqual(t, vc.blockStats.BlockedCount, 7)
}

func TestAppRuleChangedAsTheBlockedTrafficPageOpensIsShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	device.overrides = testingSplitOverrides(NewSplitAppRule("com.example.chat", SplitAppIdKindAndroidPackage, SplitModeBypass))
	vc := newBlockActionViewController(t.Context(), device)
	defer vc.Close()

	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	connect.AssertEqual(t, vc.localOverrideAppIds.Included.getAll(), []string{"com.example.chat"})
}

func TestDnsLookupMadeAsItsPageOpensIsShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	dnsLookups := NewDnsLookupList()
	dnsLookups.Add(&DnsLookup{DnsLookupId: NewId(), Name: "lookup.example", Time: time.Now().UnixMilli()})
	device.dnsLookups = &DnsLookupWindow{DnsLookups: dnsLookups}
	vc := newDnsLookupViewController(t.Context(), device)
	defer vc.Close()
	connect.AssertEqual(t, vc.GetDnsLookups().Len(), 1)
}

func TestConnectedProviderChangedAsTheProvidersOpenIsShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	device.locations = NewConnectedProviderLocationList()
	providerId := NewId()
	device.locations.Add(&ConnectedProviderLocation{ClientId: providerId})
	vc := newProviderLocationsViewController(t.Context(), device)
	defer vc.Close()
	connect.AssertEqual(t, vc.GetProviderLocations().Len(), 1)
	connect.AssertEqual(t, vc.GetSelectedClientId(), providerId.String())
}

// Returns once the controller has followed Start: it runs its queued actions
// after that.
func testingProxyFollowed(t *testing.T, vc *ProxyViewController) {
	t.Helper()
	followed := make(chan struct{})
	vc.queueAction(func() {
		close(followed)
	})
	select {
	case <-followed:
	case <-time.After(10 * time.Second):
		t.Fatal("the hotspot page did not follow the device")
	}
}

func TestHotspotDevicesChangedAsTheirPageOpensAreShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	device.hotspotDevices = newEmptyHotspotProxyDevices()
	device.hotspotDevices.MaxDeviceCount = 7
	vc := newProxyViewController(t.Context(), device)
	defer vc.Close()
	vc.Start()
	testingProxyFollowed(t, vc)

	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	connect.AssertEqual(t, vc.devices.MaxDeviceCount, 7)
}

func TestHotspotTurnedOnAsItsPageOpensIsShown(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	device.hotspotStatus = newUnavailableHotspotProxyStatus()
	device.hotspotStatus.Enabled = true
	vc := newProxyViewController(t.Context(), device)
	defer vc.Close()
	testingProxyFollowed(t, vc)

	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	connect.AssertEqual(t, vc.status.Enabled, true)
}

type testingExtenderStatusRecorder struct {
	feedIps []string
	heard   func()
}

func (self *testingExtenderStatusRecorder) ExtenderStatusChanged(status *ExtenderStatus) {
	self.feedIps = append(self.feedIps, status.FeedIp)
	if heard := self.heard; heard != nil {
		self.heard = nil
		heard()
	}
}

func TestExtenderStatusChangedAsItsPageOpensIsToldLast(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	device.extenderStatus = &ExtenderStatus{FeedIp: "192.0.2.2"}
	vc := newExtenderViewController(t.Context(), device)
	defer vc.Close()
	recorder := &testingExtenderStatusRecorder{}
	defer vc.AddStatusListener(recorder).Close()
	vc.Start()
	connect.AssertEqual(t, recorder.feedIps, []string{"192.0.2.2"})
}

// A status that comes while one listener is told the one before it: the
// others hear the newer one last too.
func TestExtenderStatusChangedWhileAnotherIsToldIsToldLast(t *testing.T) {
	device := newTestingReportDuringReadDevice(t)
	vc := newExtenderViewController(t.Context(), device)
	defer vc.Close()
	first := &testingExtenderStatusRecorder{}
	first.heard = func() {
		vc.ExtenderStatusChanged(&ExtenderStatus{FeedIp: "192.0.2.2"})
	}
	second := &testingExtenderStatusRecorder{}
	defer vc.AddStatusListener(first).Close()
	defer vc.AddStatusListener(second).Close()
	vc.Start()
	if len(second.feedIps) == 0 || second.feedIps[len(second.feedIps)-1] != "192.0.2.2" {
		t.Fatalf("the statuses told: %v, want the newer one last", second.feedIps)
	}
}

// A connected device that disconnects from inside one read of its connection,
// which still answers "connected".
type testingDisconnectDuringReadDevice struct {
	*testingSpeedCheckDevice
	disconnect func()
}

func (self *testingDisconnectDuringReadDevice) GetConnectEnabled() bool {
	connected := self.testingSpeedCheckDevice.GetConnectEnabled()
	if disconnect := self.disconnect; disconnect != nil {
		self.disconnect = nil
		disconnect()
	}
	return connected
}

func TestDisconnectAsTheSpeedCheckOpensIsShown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	device := &testingDisconnectDuringReadDevice{testingSpeedCheckDevice: newTestingSpeedCheckDevice(NewId())}
	device.disconnect = func() {
		device.setConnected(false)
	}
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	defer vc.AddListener(listener).Close()
	testingSpeedCheckUntil(t, listener, "the disconnect", func() bool { return !vc.GetConnected() })
}

// Two reads of the connection that overlap: the later one's answer stays.
func TestSpeedCheckKeepsTheLaterConnectionRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	device := &testingDisconnectDuringReadDevice{testingSpeedCheckDevice: newTestingSpeedCheckDevice(NewId())}
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	device.disconnect = func() {
		device.stateLock.Lock()
		device.connected = false
		device.stateLock.Unlock()
		vc.connectChanged()
	}
	vc.connectChanged()
	connect.AssertEqual(t, vc.GetConnected(), false)
}

// Two status changes whose reads overlap: the later one's answer stays.
func TestConnectPillsKeepTheLaterStatusRead(t *testing.T) {
	_, connectViewController, vc, _, _ := newTestingConnectPillStack(t)
	vc.testingConnectRead = func() {
		vc.testingConnectRead = nil
		connectViewController.setConnectionStatusForGeneration(Connected, connectViewController.generation)
	}
	vc.connectChanged()

	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	connect.AssertEqual(t, vc.inputs.connected, true)
}
