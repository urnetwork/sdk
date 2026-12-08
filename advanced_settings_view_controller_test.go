//go:build !ios_extension

package sdk

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The connect drawer's Advanced panel in one view controller
// (advanced_settings_view_controller.go): its snapshot of every source, one
// notification per change, the carrier asks, the speed check's rows and
// button, and nothing left subscribed once it closes.

// A device for the panel: the speed check's, with a connect location, an exit
// filter status and a performance profile the test sets, each telling its
// listeners. A read of the exit filter status waits while the test holds it.
type testingAdvancedSettingsDevice struct {
	*testingSpeedCheckDevice

	advancedLock     sync.Mutex
	connectLocation  *ConnectLocation
	exitFilterStatus string
	windowType       WindowType
	// held, a read of the exit filter status waits until it is released
	statusHold chan struct{}

	connectLocationListeners *connect.CallbackList[ConnectLocationChangeListener]
	exitFilterListeners      *connect.CallbackList[ExitFilterStatusChangeListener]
	profileListeners         *connect.CallbackList[PerformanceProfileChangeListener]
}

func newTestingAdvancedSettingsDevice(providerIds ...*Id) *testingAdvancedSettingsDevice {
	return &testingAdvancedSettingsDevice{
		testingSpeedCheckDevice:  newTestingSpeedCheckDevice(providerIds...),
		exitFilterStatus:         ExitFilterStatusNone,
		windowType:               WindowTypeQuality,
		connectLocationListeners: connect.NewCallbackList[ConnectLocationChangeListener](),
		exitFilterListeners:      connect.NewCallbackList[ExitFilterStatusChangeListener](),
		profileListeners:         connect.NewCallbackList[PerformanceProfileChangeListener](),
	}
}

func (self *testingAdvancedSettingsDevice) GetConnectLocation() *ConnectLocation {
	self.advancedLock.Lock()
	defer self.advancedLock.Unlock()
	return cloneConnectLocation(self.connectLocation)
}

func (self *testingAdvancedSettingsDevice) AddConnectLocationChangeListener(listener ConnectLocationChangeListener) Sub {
	callbackId := self.connectLocationListeners.Add(listener)
	return newSub(func() {
		self.connectLocationListeners.Remove(callbackId)
	})
}

func (self *testingAdvancedSettingsDevice) setConnectLocation(location *ConnectLocation) {
	func() {
		self.advancedLock.Lock()
		defer self.advancedLock.Unlock()
		self.connectLocation = cloneConnectLocation(location)
	}()
	for _, listener := range self.connectLocationListeners.Get() {
		listener.ConnectLocationChanged(location)
	}
}

func (self *testingAdvancedSettingsDevice) GetExitFilterStatus() string {
	self.advancedLock.Lock()
	hold := self.statusHold
	status := self.exitFilterStatus
	self.advancedLock.Unlock()
	if hold != nil {
		<-hold
	}
	return status
}

func (self *testingAdvancedSettingsDevice) AddExitFilterStatusChangeListener(listener ExitFilterStatusChangeListener) Sub {
	callbackId := self.exitFilterListeners.Add(listener)
	return newSub(func() {
		self.exitFilterListeners.Remove(callbackId)
	})
}

func (self *testingAdvancedSettingsDevice) setExitFilterStatus(status string) {
	func() {
		self.advancedLock.Lock()
		defer self.advancedLock.Unlock()
		self.exitFilterStatus = status
	}()
	for _, listener := range self.exitFilterListeners.Get() {
		listener.ExitFilterStatusChanged(status)
	}
}

// Holds every read of the exit filter status until the returned release, which
// may be called more than once.
func (self *testingAdvancedSettingsDevice) holdStatusReads() (release func()) {
	hold := make(chan struct{})
	self.advancedLock.Lock()
	self.statusHold = hold
	self.advancedLock.Unlock()
	releaseOnce := sync.Once{}
	return func() {
		releaseOnce.Do(func() {
			self.advancedLock.Lock()
			self.statusHold = nil
			self.advancedLock.Unlock()
			close(hold)
		})
	}
}

func (self *testingAdvancedSettingsDevice) GetPerformanceProfile() *PerformanceProfile {
	self.advancedLock.Lock()
	defer self.advancedLock.Unlock()
	return &PerformanceProfile{WindowType: self.windowType}
}

func (self *testingAdvancedSettingsDevice) AddPerformanceProfileChangeListener(listener PerformanceProfileChangeListener) Sub {
	callbackId := self.profileListeners.Add(listener)
	return newSub(func() {
		self.profileListeners.Remove(callbackId)
	})
}

func (self *testingAdvancedSettingsDevice) setWindowType(windowType WindowType) {
	func() {
		self.advancedLock.Lock()
		defer self.advancedLock.Unlock()
		self.windowType = windowType
	}()
	profile := self.GetPerformanceProfile()
	for _, listener := range self.profileListeners.Get() {
		listener.PerformanceProfileChanged(profile)
	}
}

// The listeners still subscribed to the device, its speed check's included.
func (self *testingAdvancedSettingsDevice) subscribedCount() int {
	return len(self.connectLocationListeners.Get()) +
		len(self.exitFilterListeners.Get()) +
		len(self.profileListeners.Get()) +
		len(self.listeners.Get()) +
		len(self.connectListeners.Get())
}

// One ask for the carriers, which the test answers.
type testingCarrierAsk struct {
	args     *FindProviderCarriersArgs
	callback FindProviderCarriersCallback
}

func (self *testingCarrierAsk) answer(carriers ...*ProviderCarrier) {
	list := NewProviderCarrierList()
	list.addAll(carriers...)
	self.callback.Result(&FindProviderCarriersResult{Carriers: list}, nil)
}

// The carrier asks the panel makes, in order.
type testingCarrierAsks struct {
	asked chan *testingCarrierAsk
}

func newTestingCarrierAsks() *testingCarrierAsks {
	return &testingCarrierAsks{asked: make(chan *testingCarrierAsk, 64)}
}

func (self *testingCarrierAsks) find(args *FindProviderCarriersArgs, callback FindProviderCarriersCallback) {
	self.asked <- &testingCarrierAsk{args: args, callback: callback}
}

func (self *testingCarrierAsks) next(t *testing.T) *testingCarrierAsk {
	t.Helper()
	select {
	case ask := <-self.asked:
		return ask
	case <-time.After(10 * time.Second):
		t.Fatal("no carrier ask")
		return nil
	}
}

// A listener that keeps every snapshot it hears, and fails a test that hears
// two at once.
type testingAdvancedSettingsListener struct {
	t         *testing.T
	snapshots chan *AdvancedSettingsSnapshot
	inFlight  atomic.Int32
	count     atomic.Int32
}

func newTestingAdvancedSettingsListener(t *testing.T) *testingAdvancedSettingsListener {
	return &testingAdvancedSettingsListener{t: t, snapshots: make(chan *AdvancedSettingsSnapshot, 1024)}
}

func (self *testingAdvancedSettingsListener) AdvancedSettingsChanged(snapshot *AdvancedSettingsSnapshot) {
	if self.inFlight.Add(1) != 1 {
		self.t.Errorf("two notifications at once")
	}
	defer self.inFlight.Add(-1)
	self.count.Add(1)
	self.snapshots <- snapshot
}

// The next snapshot heard.
func (self *testingAdvancedSettingsListener) next(t *testing.T, what string) *AdvancedSettingsSnapshot {
	t.Helper()
	select {
	case snapshot := <-self.snapshots:
		return snapshot
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: no notification", what)
		return nil
	}
}

// The first snapshot heard from now that the condition holds of.
func (self *testingAdvancedSettingsListener) until(t *testing.T, what string, condition func(snapshot *AdvancedSettingsSnapshot) bool) *AdvancedSettingsSnapshot {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case snapshot := <-self.snapshots:
			if condition(snapshot) {
				return snapshot
			}
		case <-deadline:
			t.Fatalf("%s did not come", what)
			return nil
		}
	}
}

// A panel over the device, a local state in a temporary directory and the
// carrier asks, with a listener; the panel closes with the test.
type testingAdvancedSettings struct {
	vc         *AdvancedSettingsViewController
	device     *testingAdvancedSettingsDevice
	localState *LocalState
	asks       *testingCarrierAsks
	listener   *testingAdvancedSettingsListener
}

func newTestingAdvancedSettings(t *testing.T, device *testingAdvancedSettingsDevice) *testingAdvancedSettings {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	panel := &testingAdvancedSettings{
		device:     device,
		localState: testingAdvancedLocalState(t),
		asks:       newTestingCarrierAsks(),
		listener:   newTestingAdvancedSettingsListener(t),
	}
	panel.vc = newAdvancedSettingsViewControllerWith(ctx, device, panel.localState, panel.asks.find, testingSpeedCheckSettings())
	t.Cleanup(panel.vc.Close)
	sub := panel.vc.AddListener(panel.listener)
	t.Cleanup(sub.Close)
	return panel
}

// Waits for the first read and answers the carrier ask it makes.
func (self *testingAdvancedSettings) load(t *testing.T, carriers ...*ProviderCarrier) *AdvancedSettingsSnapshot {
	t.Helper()
	self.asks.next(t).answer(carriers...)
	return self.listener.until(t, "the panel's first read", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.Loaded && !snapshot.CarriersLoading && len(snapshot.SpeedRows.getAll()) == len(self.device.GetConnectedProviderLocations().getAll())
	})
}

func testingAdvancedRow(snapshot *AdvancedSettingsSnapshot, providerId *Id) *AdvancedSpeedRow {
	for _, row := range snapshot.SpeedRows.getAll() {
		if row.ClientId.Cmp(providerId) == 0 {
			return row
		}
	}
	return nil
}

// The first read reads every source: the settings and their bounds, no chip,
// the carriers where the connect location draws, the exit filter status,
// whether Fixed IP's backup applies, and the speed check, ready to test.
func TestAdvancedSettingsReadsEverySource(t *testing.T) {
	a := NewId()
	device := newTestingAdvancedSettingsDevice(a)
	device.exitFilterStatus = ExitFilterStatusCarrierUnsupported
	locationId := NewId()
	device.connectLocation = &ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: locationId}, Name: "a place"}
	panel := newTestingAdvancedSettings(t, device)
	ask := panel.asks.next(t)
	if ask.args.LocationId == nil || ask.args.LocationId.Cmp(locationId) != 0 {
		t.Fatalf("the carriers were asked for %+v", ask.args)
	}
	ask.answer(&ProviderCarrier{CarrierId: "carrier-a", Name: "Carrier A", ProviderCount: 7})
	snapshot := panel.listener.until(t, "the first read", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.Loaded && !snapshot.CarriersLoading && len(snapshot.SpeedRows.getAll()) == 1
	})
	if snapshot.MinProviders != 2 || snapshot.MaxProviders != 4 || snapshot.MinProvidersLowerBound != 1 || snapshot.MaxProvidersLowerBound != 2 ||
		snapshot.MinProvidersUpperBound != panel.localState.GetMinProvidersUpperBound() || snapshot.MaxProvidersUpperBound != panel.localState.GetMaxProvidersUpperBound() {
		t.Fatalf("the providers: %+v", snapshot)
	}
	if len(snapshot.Chips.getAll()) != 0 || snapshot.ResidentialOnly || snapshot.UniqueIp || snapshot.CarrierId != "" || snapshot.FixedIpBackup != nil {
		t.Fatalf("not the defaults: %+v", snapshot)
	}
	carriers := snapshot.Carriers.getAll()
	if len(carriers) != 1 || carriers[0].CarrierId != "carrier-a" || carriers[0].Name != "Carrier A" || carriers[0].ProviderCount != 7 || carriers[0].Selected {
		t.Fatalf("the carriers: %+v", carriers)
	}
	if snapshot.ExitFilterStatus != ExitFilterStatusCarrierUnsupported || !snapshot.FixedIpBackupAvailable {
		t.Fatalf("the status %q, fixed ip backup available %t", snapshot.ExitFilterStatus, snapshot.FixedIpBackupAvailable)
	}
	if !snapshot.SpeedConnected || snapshot.SpeedRunning || snapshot.SpeedTested || snapshot.SpeedButton != ProviderSpeedButtonTest {
		t.Fatalf("the speed check: %+v", snapshot)
	}
	if row := testingAdvancedRow(snapshot, a); row.Place != "Somewhere" || !row.Removable || row.Indicator != ProviderSpeedIndicatorNone || row.Tone != ProviderSpeedToneFaint {
		t.Fatalf("a's row: %+v", row)
	}
}

// The settings follow the local state, whoever writes it: an action of the
// panel's and a write of the local state's own each read again, the chips and
// the carrier chosen with them.
func TestAdvancedSettingsFollowTheLocalState(t *testing.T) {
	panel := newTestingAdvancedSettings(t, newTestingAdvancedSettingsDevice())
	panel.load(t, &ProviderCarrier{CarrierId: "carrier-a", Name: "Carrier A", ProviderCount: 7})

	panel.vc.SetCarrier("carrier-a", "Carrier A")
	snapshot := panel.listener.next(t, "the carrier chosen")
	if snapshot.CarrierId != "carrier-a" || !snapshot.Carriers.getAll()[0].Selected {
		t.Fatalf("the carrier chosen: %+v", snapshot)
	}
	if kinds := testingSummaryKinds(snapshot.Chips); len(kinds) != 1 || kinds[0] != AdvancedSummaryKindCarrier {
		t.Fatalf("the chips: %v", kinds)
	}

	panel.vc.StepMaxProviders(1)
	if snapshot := panel.listener.next(t, "a step of the most"); snapshot.MaxProviders != 5 {
		t.Fatalf("the most after a step: %d", snapshot.MaxProviders)
	}

	// the local state's own write
	panel.localState.SetResidentialOnly(true)
	if snapshot := panel.listener.next(t, "residential only"); !snapshot.ResidentialOnly {
		t.Fatal("residential only was not read")
	}

	panel.vc.ResetToDefaults()
	snapshot = panel.listener.next(t, "the reset")
	if snapshot.CarrierId != "" || snapshot.MaxProviders != 4 || snapshot.ResidentialOnly || len(snapshot.Chips.getAll()) != 0 || snapshot.Carriers.getAll()[0].Selected {
		t.Fatalf("after the reset: %+v", snapshot)
	}
}

// The exit filter status follows the device's.
func TestAdvancedSettingsFollowTheExitFilterStatus(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)
	device.setExitFilterStatus(ExitFilterStatusUpgradeRequired)
	if snapshot := panel.listener.next(t, "the status"); snapshot.ExitFilterStatus != ExitFilterStatusUpgradeRequired {
		t.Fatalf("the status: %q", snapshot.ExitFilterStatus)
	}
}

// Whether Fixed IP's backup applies follows the device's performance profile,
// by the rule the profile is built with (CanUseFixedIp).
func TestAdvancedSettingsFollowThePerformanceProfile(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	if snapshot := panel.load(t); !snapshot.FixedIpBackupAvailable {
		t.Fatal("Fixed IP's backup does not apply to Web")
	}
	device.setWindowType(WindowType("a mode this build does not know"))
	if snapshot := panel.listener.next(t, "the mode"); snapshot.FixedIpBackupAvailable {
		t.Fatal("Fixed IP's backup applies to a mode it cannot use")
	}
	device.setWindowType(WindowTypeAuto)
	if snapshot := panel.listener.next(t, "Auto"); !snapshot.FixedIpBackupAvailable {
		t.Fatal("Fixed IP's backup does not apply to Auto")
	}
}

// A change of the connect location asks for its carriers: the old list goes
// while the ask is out, and the answer is the list.
func TestAdvancedSettingsAskForTheCarriersOfANewLocation(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t, &ProviderCarrier{CarrierId: "carrier-a", Name: "Carrier A", ProviderCount: 7})

	groupId := NewId()
	device.setConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationGroupId: groupId}, Name: "a collection"})
	ask := panel.asks.next(t)
	if ask.args.LocationGroupId == nil || ask.args.LocationGroupId.Cmp(groupId) != 0 {
		t.Fatalf("the carriers were asked for %+v", ask.args)
	}
	if snapshot := panel.listener.next(t, "the ask"); !snapshot.CarriersLoading || len(snapshot.Carriers.getAll()) != 0 {
		t.Fatalf("while the ask is out: %+v", snapshot)
	}
	ask.answer(&ProviderCarrier{CarrierId: "carrier-b", Name: "Carrier B", ProviderCount: 4})
	snapshot := panel.listener.next(t, "the answer")
	if carriers := snapshot.Carriers.getAll(); snapshot.CarriersLoading || len(carriers) != 1 || carriers[0].CarrierId != "carrier-b" {
		t.Fatalf("the answer: %+v", snapshot)
	}
}

// An answer to an ask a later ask replaced is dropped, whether it comes after
// the later answer or before it: the carriers are the latest location's.
func TestAdvancedSettingsDropAStaleCarrierAnswer(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)

	device.setConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, Name: "first"})
	first := panel.asks.next(t)
	panel.listener.next(t, "the first ask")
	device.setConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, Name: "second"})
	second := panel.asks.next(t)

	// the stale answer before the latest: dropped, the ask still out
	first.answer(&ProviderCarrier{CarrierId: "stale-before", Name: "Stale", ProviderCount: 3})
	second.answer(&ProviderCarrier{CarrierId: "latest", Name: "Latest", ProviderCount: 5})
	snapshot := panel.listener.until(t, "the latest answer", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.CarriersLoading
	})
	if carriers := snapshot.Carriers.getAll(); len(carriers) != 1 || carriers[0].CarrierId != "latest" {
		t.Fatalf("the carriers: %+v", carriers)
	}

	// the stale answer after the latest: dropped, so the next change heard is
	// the status, with the latest carriers
	first.answer(&ProviderCarrier{CarrierId: "stale-after", Name: "Stale", ProviderCount: 3})
	device.setExitFilterStatus(ExitFilterStatusUpgradeRequired)
	snapshot = panel.listener.next(t, "the status after the stale answer")
	if carriers := snapshot.Carriers.getAll(); snapshot.ExitFilterStatus != ExitFilterStatusUpgradeRequired || len(carriers) != 1 || carriers[0].CarrierId != "latest" {
		t.Fatalf("after the stale answer: %+v, carriers %+v", snapshot, carriers)
	}
}

// One change of a source is one notification: the change after it is the next
// one heard, with both changes in it.
func TestAdvancedSettingsNotifyOncePerChange(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)
	before := panel.listener.count.Load()

	panel.vc.SetResidentialOnly(true)
	if snapshot := panel.listener.next(t, "residential only"); !snapshot.ResidentialOnly {
		t.Fatal("residential only was not read")
	}
	device.setExitFilterStatus(ExitFilterStatusNoResidentialSupply)
	snapshot := panel.listener.next(t, "the status")
	if !snapshot.ResidentialOnly || snapshot.ExitFilterStatus != ExitFilterStatusNoResidentialSupply {
		t.Fatalf("the second change heard: %+v", snapshot)
	}
	if count := panel.listener.count.Load() - before; count != 2 {
		t.Fatalf("two changes made %d notifications", count)
	}
}

// Each speed check row draws its state through the panel: the ring at its
// measurement's progress, the spinner for a row of the running test, the dash
// for a row that joined it, and once every row of the test has a result,
// nothing on a normal line for one done, on a warning line for one with no
// answer, and on a faint line for the joiner, never tested. The place, the
// latency in whole milliseconds and the speed in whole megabits come with it.
func TestAdvancedSettingsSpeedRowsDrawEachState(t *testing.T) {
	a, b, joiner := NewId(), NewId(), NewId()
	device := newTestingAdvancedSettingsDevice(a, b)
	measuring := testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0)
	measuring.TestLatencyProgress = 0.4
	device.steps = [][]*Exit{{
		measuring,
		testingProgressExit(b, 200, ProviderSpeedStateWaiting, 0, 0),
	}}
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)

	panel.vc.TestConnectedProviders()
	snapshot := panel.listener.until(t, "a's latency", func(snapshot *AdvancedSettingsSnapshot) bool {
		row := testingAdvancedRow(snapshot, a)
		return row != nil && row.State == ProviderSpeedStateTestingLatency
	})
	if row := testingAdvancedRow(snapshot, a); row.Indicator != ProviderSpeedIndicatorRing || row.IndicatorProgress != 0.4 {
		t.Fatalf("a measuring: %+v", row)
	}
	if row := testingAdvancedRow(snapshot, b); row.Indicator != ProviderSpeedIndicatorSpinner || row.Tone != ProviderSpeedToneNormal {
		t.Fatalf("b waiting in the test: %+v", row)
	}

	device.setLocations(a, b, joiner)
	snapshot = panel.listener.until(t, "the joiner's row", func(snapshot *AdvancedSettingsSnapshot) bool {
		return testingAdvancedRow(snapshot, joiner) != nil
	})
	if row := testingAdvancedRow(snapshot, joiner); row.Indicator != ProviderSpeedIndicatorDash || row.Tone != ProviderSpeedToneFaint {
		t.Fatalf("the joiner: %+v", row)
	}

	device.setSteps([][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 41.6, 3_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateNoAnswer, 0, 0),
	}})
	snapshot = panel.listener.until(t, "the end of the test", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.SpeedRunning && snapshot.SpeedTested
	})
	if row := testingAdvancedRow(snapshot, a); row.Indicator != ProviderSpeedIndicatorNone || row.Tone != ProviderSpeedToneNormal ||
		!row.HasLatency || row.LatencyMillis != 42 || !row.HasSpeed || row.SpeedMbps != 24 || row.Place != "Somewhere" {
		t.Fatalf("a done: %+v", row)
	}
	if row := testingAdvancedRow(snapshot, b); row.Indicator != ProviderSpeedIndicatorNone || row.Tone != ProviderSpeedToneWarning || !row.Slow {
		t.Fatalf("b with no answer: %+v", row)
	}
	if row := testingAdvancedRow(snapshot, joiner); row.Indicator != ProviderSpeedIndicatorNone || row.Tone != ProviderSpeedToneFaint {
		t.Fatalf("the joiner after the test: %+v", row)
	}
	if !snapshot.SpeedHasSlowProviders {
		t.Fatal("no slow provider")
	}
}

// The button reads the owner's rule through the panel: disabled while not
// connected, test once connected with providers, stop while a test runs, test
// again the moment every row of the test has a result though a provider joined
// during it, and disabled once the device disconnects.
func TestAdvancedSettingsSpeedButtonFollowsTheTest(t *testing.T) {
	a, joiner := NewId(), NewId()
	device := newTestingAdvancedSettingsDevice()
	device.connected = false
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
	}}
	panel := newTestingAdvancedSettings(t, device)
	if snapshot := panel.load(t); snapshot.SpeedButton != ProviderSpeedButtonDisabled || snapshot.SpeedConnected {
		t.Fatalf("not connected: %+v", snapshot)
	}

	device.setConnected(true, a)
	panel.listener.until(t, "the connection with a provider", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.SpeedButton == ProviderSpeedButtonTest
	})
	panel.vc.TestConnectedProviders()
	panel.listener.until(t, "the test", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.SpeedButton == ProviderSpeedButtonStop && snapshot.SpeedRunning
	})
	device.setLocations(a, joiner)
	panel.listener.until(t, "the joiner's row", func(snapshot *AdvancedSettingsSnapshot) bool {
		return testingAdvancedRow(snapshot, joiner) != nil
	})
	device.setSteps([][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
	}})
	snapshot := panel.listener.until(t, "the end of the test", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.SpeedRunning
	})
	if snapshot.SpeedButton != ProviderSpeedButtonTest {
		t.Fatalf("every row of the test has a result: %s", snapshot.SpeedButton)
	}

	device.setConnected(false)
	panel.listener.until(t, "the disconnect", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.SpeedConnected && snapshot.SpeedButton == ProviderSpeedButtonDisabled
	})
}

// A remove takes the row off at once and asks the device to remove the
// provider; after a test, removing the slow providers takes theirs off.
func TestAdvancedSettingsRemovalUpdatesTheRows(t *testing.T) {
	a, b, silent := NewId(), NewId(), NewId()
	device := newTestingAdvancedSettingsDevice(a, b, silent)
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateDone, 32, 5_000_000),
		testingProgressExit(silent, 200, ProviderSpeedStateNoAnswer, 0, 0),
	}}
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)

	panel.vc.RemoveProvider(b.String())
	snapshot := panel.listener.until(t, "b's remove", func(snapshot *AdvancedSettingsSnapshot) bool {
		return testingAdvancedRow(snapshot, b) == nil
	})
	if len(snapshot.SpeedRows.getAll()) != 2 {
		t.Fatalf("rows after the remove: %d", len(snapshot.SpeedRows.getAll()))
	}
	if removed := device.removedIds(); len(removed) != 1 || removed[0] != b.String() {
		t.Fatalf("the device was asked to remove %v", removed)
	}

	panel.vc.TestConnectedProviders()
	panel.listener.until(t, "the end of the test", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.SpeedTested && !snapshot.SpeedRunning && snapshot.SpeedHasSlowProviders
	})
	panel.vc.RemoveSlowProviders()
	snapshot = panel.listener.until(t, "the slow provider's remove", func(snapshot *AdvancedSettingsSnapshot) bool {
		return testingAdvancedRow(snapshot, silent) == nil
	})
	if testingAdvancedRow(snapshot, a) == nil || snapshot.SpeedHasSlowProviders {
		t.Fatalf("rows after removing the slow: %+v", snapshot.SpeedRows.getAll())
	}
}

// An action and a read of the snapshot return at once, while the panel's own
// goroutine is held reading a source; the action runs once it is released.
func TestAdvancedSettingsNeverBlockTheCaller(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)

	release := device.holdStatusReads()
	defer release()
	device.setExitFilterStatus(ExitFilterStatusUpgradeRequired)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		panel.vc.SetUniqueIp(true)
		panel.vc.GetSnapshot()
		panel.vc.TestConnectedProviders()
	}()
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		t.Fatal("an action waited for the panel's goroutine")
	}
	release()
	panel.listener.until(t, "the held change and the action", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.UniqueIp && snapshot.ExitFilterStatus == ExitFilterStatusUpgradeRequired
	})
}

// Close ends every subscription before it returns, the speed check's too, and
// nothing is heard after it.
func TestAdvancedSettingsCloseLeavesNoListenerSubscribed(t *testing.T) {
	a := NewId()
	device := newTestingAdvancedSettingsDevice(a)
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)
	if device.subscribedCount() == 0 || len(panel.localState.advancedProviderSettingsListeners.Get()) == 0 {
		t.Fatal("the panel subscribed to nothing")
	}

	panel.vc.Close()
	if count := device.subscribedCount(); count != 0 {
		t.Fatalf("%d listeners of the device stayed subscribed", count)
	}
	if count := len(panel.localState.advancedProviderSettingsListeners.Get()); count != 0 {
		t.Fatalf("%d listeners of the local state stayed subscribed", count)
	}
	// an action after Close does nothing
	panel.vc.SetResidentialOnly(true)
	if panel.localState.GetResidentialOnly() {
		t.Fatal("an action ran after Close")
	}
}
