//go:build !ios_extension

package sdk

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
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
	rotationState    string
	// how many rotations were asked for, and whether the device refuses to ask
	rotations       int
	rotationRefused bool
	windowType      WindowType
	// set, the profile the device has in place of one of windowType alone
	profile *PerformanceProfile
	// held, a read of the exit filter status waits until it is released
	statusHold chan struct{}
	// a hosted device, which always runs without post-quantum encryption
	hosted bool

	connectLocationListeners *connect.CallbackList[ConnectLocationChangeListener]
	exitFilterListeners      *connect.CallbackList[ExitFilterStatusChangeListener]
	rotationListeners        *connect.CallbackList[UniqueIpRotationStateChangeListener]
	profileListeners         *connect.CallbackList[PerformanceProfileChangeListener]
}

func newTestingAdvancedSettingsDevice(providerIds ...*Id) *testingAdvancedSettingsDevice {
	return &testingAdvancedSettingsDevice{
		testingSpeedCheckDevice:  newTestingSpeedCheckDevice(providerIds...),
		exitFilterStatus:         ExitFilterStatusNone,
		windowType:               WindowTypeQuality,
		connectLocationListeners: connect.NewCallbackList[ConnectLocationChangeListener](),
		exitFilterListeners:      connect.NewCallbackList[ExitFilterStatusChangeListener](),
		rotationListeners:        connect.NewCallbackList[UniqueIpRotationStateChangeListener](),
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

func (self *testingAdvancedSettingsDevice) RotateUniqueIp() bool {
	self.advancedLock.Lock()
	defer self.advancedLock.Unlock()
	if self.rotationRefused {
		return false
	}
	self.rotations += 1
	return true
}

func (self *testingAdvancedSettingsDevice) GetUniqueIpRotationState() string {
	self.advancedLock.Lock()
	defer self.advancedLock.Unlock()
	return self.rotationState
}

func (self *testingAdvancedSettingsDevice) AddUniqueIpRotationStateChangeListener(listener UniqueIpRotationStateChangeListener) Sub {
	callbackId := self.rotationListeners.Add(listener)
	return newSub(func() {
		self.rotationListeners.Remove(callbackId)
	})
}

func (self *testingAdvancedSettingsDevice) setRotationState(state string) {
	func() {
		self.advancedLock.Lock()
		defer self.advancedLock.Unlock()
		self.rotationState = state
	}()
	for _, listener := range self.rotationListeners.Get() {
		listener.UniqueIpRotationStateChanged(state)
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
	if self.profile != nil {
		profile := *self.profile
		return &profile
	}
	return &PerformanceProfile{WindowType: self.windowType}
}

func (self *testingAdvancedSettingsDevice) AddPerformanceProfileChangeListener(listener PerformanceProfileChangeListener) Sub {
	callbackId := self.profileListeners.Add(listener)
	return newSub(func() {
		self.profileListeners.Remove(callbackId)
	})
}

func (self *testingAdvancedSettingsDevice) postQuantumEncryptionAvailable() bool {
	return !self.hosted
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
		len(self.rotationListeners.Get()) +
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
	// the snapshot read right after the open
	opened *AdvancedSettingsSnapshot
}

func newTestingAdvancedSettings(t *testing.T, device *testingAdvancedSettingsDevice) *testingAdvancedSettings {
	t.Helper()
	return newTestingAdvancedSettingsOver(t, device, testingAdvancedLocalState(t))
}

// A panel over a local state the test set up first, so the panel's first read
// is of it. The first read waits in its read of the exit filter status until
// the open's snapshot is read and the listener is in, so the listener hears
// every change after the open. Without the wait a first read applied before
// the open's read could still reach the listener added after it, and load,
// with nothing to tell apart, left that notification for the next change's.
func newTestingAdvancedSettingsOver(t *testing.T, device *testingAdvancedSettingsDevice, localState *LocalState) *testingAdvancedSettings {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	panel := &testingAdvancedSettings{
		device:     device,
		localState: localState,
		asks:       newTestingCarrierAsks(),
		listener:   newTestingAdvancedSettingsListener(t),
	}
	releaseFirstRead := device.holdStatusReads()
	t.Cleanup(releaseFirstRead)
	panel.vc = newAdvancedSettingsViewControllerWith(ctx, device, panel.localState, panel.asks.find, testingSpeedCheckSettings())
	panel.opened = panel.vc.GetSnapshot()
	t.Cleanup(panel.vc.Close)
	sub := panel.vc.AddListener(panel.listener)
	t.Cleanup(sub.Close)
	releaseFirstRead()
	return panel
}

// Waits for the first read and answers the carrier ask it makes.
// Waits until the panel's reads have been applied count times in all.
func (self *testingAdvancedSettings) waitRefreshes(t *testing.T, count uint64) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		refreshes, changed := self.vc.refreshes.Get()
		if count <= refreshes {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("the panel read its sources %d times, want %d", refreshes, count)
		}
	}
}

// How many times the panel's reads have been applied.
func (self *testingAdvancedSettings) refreshCount() uint64 {
	return self.vc.refreshes.Value()
}

// Waits for the panel's first read of every source, and for the notification
// it made when it changed what the open read, so the next one heard is the
// next change's.
func (self *testingAdvancedSettings) load(t *testing.T) *AdvancedSettingsSnapshot {
	t.Helper()
	self.waitRefreshes(t, 1)
	current := self.vc.GetSnapshot()
	if !reflect.DeepEqual(current, self.opened) {
		self.listener.until(t, "the first read's notification", func(snapshot *AdvancedSettingsSnapshot) bool {
			return reflect.DeepEqual(snapshot, current)
		})
	}
	if rows := len(current.SpeedRows.getAll()); rows != len(self.device.GetConnectedProviderLocations().getAll()) {
		t.Fatalf("the first read has %d rows", rows)
	}
	return current
}

// The panel's first read, and the carriers it asks for once they are wanted,
// answered.
func (self *testingAdvancedSettings) loadWithCarriers(t *testing.T, carriers ...*ProviderCarrier) *AdvancedSettingsSnapshot {
	t.Helper()
	self.load(t)
	self.vc.SetCarriersWanted(true)
	self.asks.next(t).answer(carriers...)
	return self.listener.until(t, "the carriers", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.CarriersLoading && len(snapshot.Carriers.getAll()) == len(carriers)
	})
}

// No carrier ask is out.
func (self *testingAdvancedSettings) requireNoAsk(t *testing.T, what string) {
	t.Helper()
	select {
	case ask := <-self.asks.asked:
		t.Fatalf("%s: the carriers were asked for %+v", what, ask.args)
	default:
	}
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
	panel.load(t)
	panel.vc.SetCarriersWanted(true)
	ask := panel.asks.next(t)
	if ask.args.LocationId == nil || ask.args.LocationId.Cmp(locationId) != 0 {
		t.Fatalf("the carriers were asked for %+v", ask.args)
	}
	ask.answer(&ProviderCarrier{CarrierId: "carrier-a", Name: "Carrier A", ProviderCount: 7})
	snapshot := panel.listener.until(t, "the carriers", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.CarriersLoading && len(snapshot.Carriers.getAll()) == 1
	})
	if snapshot.MinProviders != 2 || snapshot.MaxProviders != 4 || snapshot.MinProvidersLowerBound != 1 || snapshot.MaxProvidersLowerBound != 2 ||
		snapshot.MinProvidersUpperBound != panel.localState.GetMinProvidersUpperBound() || snapshot.MaxProvidersUpperBound != panel.localState.GetMaxProvidersUpperBound() {
		t.Fatalf("the providers: %+v", snapshot)
	}
	if len(snapshot.Chips.getAll()) != 0 || snapshot.ResidentialOnly || snapshot.UniqueIp || snapshot.CarrierId != "" || snapshot.FixedIpBackup != nil ||
		!snapshot.UseNearbyLocations {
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
	panel.loadWithCarriers(t, &ProviderCarrier{CarrierId: "carrier-a", Name: "Carrier A", ProviderCount: 7})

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

// The nearby locations switch: on when the panel opens, with a local state or
// without one, off and on by the panel's action or the local state's own
// write, and on again after the reset.
func TestAdvancedSettingsNearbyLocations(t *testing.T) {
	panel := newTestingAdvancedSettings(t, newTestingAdvancedSettingsDevice())
	if !panel.opened.UseNearbyLocations || !panel.load(t).UseNearbyLocations {
		t.Fatal("nearby locations are not on by default")
	}

	panel.vc.SetUseNearbyLocations(false)
	snapshot := panel.listener.next(t, "nearby locations off")
	if snapshot.UseNearbyLocations || panel.localState.GetUseNearbyLocations() {
		t.Fatal("the switch did not turn nearby locations off")
	}
	if kinds := testingSummaryKinds(snapshot.Chips); !reflect.DeepEqual(kinds, []string{AdvancedSummaryKindNearbyLocationsOff}) {
		t.Fatalf("with nearby locations off the chips are %v", kinds)
	}
	if err := panel.localState.SetUseNearbyLocations(true); err != nil {
		t.Fatal(err)
	}
	if snapshot := panel.listener.next(t, "nearby locations on"); !snapshot.UseNearbyLocations || snapshot.Chips.Len() != 0 {
		t.Fatal("the local state's own write was not read")
	}

	panel.vc.SetUseNearbyLocations(false)
	panel.listener.next(t, "nearby locations off again")
	panel.vc.ResetToDefaults()
	if snapshot := panel.listener.next(t, "the reset"); !snapshot.UseNearbyLocations {
		t.Fatal("the reset left nearby locations off")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newAdvancedSettingsViewControllerWith(ctx, nil, nil, nil, testingSpeedCheckSettings())
	defer vc.Close()
	if !vc.GetSnapshot().UseNearbyLocations {
		t.Fatal("with no local state nearby locations read off")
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

// A change of the connect location, the carriers wanted, asks for its
// carriers: the old list goes while the ask is out, and the answer is the list.
func TestAdvancedSettingsAskForTheCarriersOfANewLocation(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.loadWithCarriers(t, &ProviderCarrier{CarrierId: "carrier-a", Name: "Carrier A", ProviderCount: 7})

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
	panel.loadWithCarriers(t)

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

	measured := testingProgressExit(a, 200, ProviderSpeedStateDone, 41.6, 3_000_000)
	measured.TestSpeedAtLeast = true
	device.setSteps([][]*Exit{{
		measured,
		testingProgressExit(b, 200, ProviderSpeedStateNoAnswer, 0, 0),
	}})
	snapshot = panel.listener.until(t, "the end of the test", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.SpeedRunning && snapshot.SpeedTested
	})
	if row := testingAdvancedRow(snapshot, a); row.Indicator != ProviderSpeedIndicatorNone || row.Tone != ProviderSpeedToneNormal ||
		!row.HasLatency || row.LatencyMillis != 42 || !row.HasSpeed || row.SpeedMbps != 24 || !row.SpeedAtLeast || row.Place != "Somewhere" {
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

	// a row is one in both spellings of its provider's id
	panel.vc.RemoveProvider(idDigitsOf(b.String()))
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

// Sets the device's performance profile and tells its listeners.
func (self *testingAdvancedSettingsDevice) setProfile(profile *PerformanceProfile) {
	func() {
		self.advancedLock.Lock()
		defer self.advancedLock.Unlock()
		copied := *profile
		self.profile = &copied
	}()
	for _, listener := range self.profileListeners.Get() {
		listener.PerformanceProfileChanged(profile)
	}
}

// The backup row picks only with Fixed IP on and Unique IP off, in every mode,
// and the carrier row only with Unique IP off; a greyed row carries its reason,
// Unique IP's first (owner, 2026-12-08: the backup row shows in every mode).
// Each combination is a panel's first read of the device's profile, as the
// connect drawer builds it, and of the local state. Before, the snapshot said
// only whether the mode could use Fixed IP at all, which every mode can since
// Fixed IP came to Auto, so the backup row read as usable with Fixed IP off.
func TestAdvancedSettingsRowsForEveryFixedIpAndUniqueIp(t *testing.T) {
	cases := []struct {
		mode           WindowType
		fixedIp        bool
		uniqueIp       bool
		backupEnabled  bool
		backupReason   string
		carrierEnabled bool
		carrierReason  string
	}{
		{mode: WindowTypeAuto, fixedIp: false, uniqueIp: false, backupEnabled: false, backupReason: AdvancedRowReasonFixedIpOff, carrierEnabled: true, carrierReason: AdvancedRowReasonNone},
		{mode: WindowTypeAuto, fixedIp: false, uniqueIp: true, backupEnabled: false, backupReason: AdvancedRowReasonUniqueIp, carrierEnabled: false, carrierReason: AdvancedRowReasonUniqueIp},
		{mode: WindowTypeAuto, fixedIp: true, uniqueIp: false, backupEnabled: true, backupReason: AdvancedRowReasonNone, carrierEnabled: true, carrierReason: AdvancedRowReasonNone},
		{mode: WindowTypeAuto, fixedIp: true, uniqueIp: true, backupEnabled: false, backupReason: AdvancedRowReasonUniqueIp, carrierEnabled: false, carrierReason: AdvancedRowReasonUniqueIp},
		{mode: WindowTypeQuality, fixedIp: false, uniqueIp: false, backupEnabled: false, backupReason: AdvancedRowReasonFixedIpOff, carrierEnabled: true, carrierReason: AdvancedRowReasonNone},
		{mode: WindowTypeQuality, fixedIp: false, uniqueIp: true, backupEnabled: false, backupReason: AdvancedRowReasonUniqueIp, carrierEnabled: false, carrierReason: AdvancedRowReasonUniqueIp},
		{mode: WindowTypeQuality, fixedIp: true, uniqueIp: false, backupEnabled: true, backupReason: AdvancedRowReasonNone, carrierEnabled: true, carrierReason: AdvancedRowReasonNone},
		{mode: WindowTypeQuality, fixedIp: true, uniqueIp: true, backupEnabled: false, backupReason: AdvancedRowReasonUniqueIp, carrierEnabled: false, carrierReason: AdvancedRowReasonUniqueIp},
		{mode: WindowTypeSpeed, fixedIp: false, uniqueIp: false, backupEnabled: false, backupReason: AdvancedRowReasonFixedIpOff, carrierEnabled: true, carrierReason: AdvancedRowReasonNone},
		{mode: WindowTypeSpeed, fixedIp: false, uniqueIp: true, backupEnabled: false, backupReason: AdvancedRowReasonUniqueIp, carrierEnabled: false, carrierReason: AdvancedRowReasonUniqueIp},
		{mode: WindowTypeSpeed, fixedIp: true, uniqueIp: false, backupEnabled: true, backupReason: AdvancedRowReasonNone, carrierEnabled: true, carrierReason: AdvancedRowReasonNone},
		{mode: WindowTypeSpeed, fixedIp: true, uniqueIp: true, backupEnabled: false, backupReason: AdvancedRowReasonUniqueIp, carrierEnabled: false, carrierReason: AdvancedRowReasonUniqueIp},
	}
	for _, rowCase := range cases {
		localState := testingAdvancedLocalState(t)
		if err := localState.SetUniqueIp(rowCase.uniqueIp); err != nil {
			t.Fatal(err)
		}
		device := newTestingAdvancedSettingsDevice()
		device.profile = localState.BuildPerformanceProfile(rowCase.mode, rowCase.fixedIp, false, false)
		panel := newTestingAdvancedSettingsOver(t, device, localState)
		snapshot := panel.load(t)
		if snapshot.UniqueIp != rowCase.uniqueIp ||
			snapshot.FixedIpBackupEnabled != rowCase.backupEnabled || snapshot.FixedIpBackupReason != rowCase.backupReason ||
			snapshot.CarrierEnabled != rowCase.carrierEnabled || snapshot.CarrierReason != rowCase.carrierReason {
			t.Errorf("%s, fixed ip %t, unique ip %t: backup %t %q, carrier %t %q; want backup %t %q, carrier %t %q",
				rowCase.mode, rowCase.fixedIp, rowCase.uniqueIp,
				snapshot.FixedIpBackupEnabled, snapshot.FixedIpBackupReason, snapshot.CarrierEnabled, snapshot.CarrierReason,
				rowCase.backupEnabled, rowCase.backupReason, rowCase.carrierEnabled, rowCase.carrierReason)
		}
		panel.vc.Close()
	}
}

// The rows follow Unique IP and the Fixed IP switch as they change, each change
// one notification: Unique IP on greys both rows with its reason, off again
// lets them pick, and Fixed IP off greys the backup row alone.
func TestAdvancedSettingsRowsFollowFixedIpAndUniqueIp(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	device := newTestingAdvancedSettingsDevice()
	device.profile = localState.BuildPerformanceProfile(WindowTypeQuality, true, false, false)
	panel := newTestingAdvancedSettingsOver(t, device, localState)
	if snapshot := panel.load(t); !snapshot.FixedIpBackupEnabled || !snapshot.CarrierEnabled {
		t.Fatalf("Fixed IP on, Unique IP off: %+v", snapshot)
	}

	panel.vc.SetUniqueIp(true)
	snapshot := panel.listener.next(t, "Unique IP on")
	if snapshot.FixedIpBackupEnabled || snapshot.FixedIpBackupReason != AdvancedRowReasonUniqueIp ||
		snapshot.CarrierEnabled || snapshot.CarrierReason != AdvancedRowReasonUniqueIp {
		t.Fatalf("Unique IP on: %+v", snapshot)
	}
	panel.vc.SetUniqueIp(false)
	if snapshot := panel.listener.next(t, "Unique IP off"); !snapshot.FixedIpBackupEnabled || !snapshot.CarrierEnabled {
		t.Fatalf("Unique IP off: %+v", snapshot)
	}

	device.setProfile(localState.BuildPerformanceProfile(WindowTypeQuality, false, false, false))
	snapshot = panel.listener.next(t, "Fixed IP off")
	if snapshot.FixedIpBackupEnabled || snapshot.FixedIpBackupReason != AdvancedRowReasonFixedIpOff ||
		!snapshot.CarrierEnabled || snapshot.CarrierReason != AdvancedRowReasonNone {
		t.Fatalf("Fixed IP off: %+v", snapshot)
	}
}

// The carriers are asked for only once the app wants them: none at the open,
// none for a change of the connect location while they are not wanted, which
// forgets the last location's, and one for the location when they become
// wanted (owner, 2026-12-08: a controller kept open with the connect screen
// must not cost an API call at app open).
func TestAdvancedSettingsAskForNoCarriersUntilWanted(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)
	panel.requireNoAsk(t, "opened")

	locationId := NewId()
	refreshes := panel.refreshCount()
	device.setConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: locationId}, Name: "a place"})
	panel.waitRefreshes(t, refreshes+1)
	panel.requireNoAsk(t, "a new location, the carriers not wanted")

	panel.vc.SetCarriersWanted(true)
	ask := panel.asks.next(t)
	if ask.args.LocationId == nil || ask.args.LocationId.Cmp(locationId) != 0 {
		t.Fatalf("the carriers were asked for %+v", ask.args)
	}
	ask.answer(&ProviderCarrier{CarrierId: "carrier-a", Name: "Carrier A", ProviderCount: 7})
	snapshot := panel.listener.until(t, "the carriers", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.CarriersLoading && len(snapshot.Carriers.getAll()) == 1
	})
	if snapshot.Carriers.getAll()[0].CarrierId != "carrier-a" {
		t.Fatalf("the carriers: %+v", snapshot.Carriers.getAll())
	}
}

// A change of the connect location asks again only while the carriers are
// wanted: once they are not, a change asks nothing and forgets the list, and
// wanted again they are asked for at once.
func TestAdvancedSettingsAskOnALocationChangeOnlyWhileWanted(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.loadWithCarriers(t, &ProviderCarrier{CarrierId: "carrier-a", Name: "Carrier A", ProviderCount: 7})

	device.setConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, Name: "wanted"})
	panel.asks.next(t).answer(&ProviderCarrier{CarrierId: "carrier-b", Name: "Carrier B", ProviderCount: 4})
	panel.listener.until(t, "the new location's carriers", func(snapshot *AdvancedSettingsSnapshot) bool {
		carriers := snapshot.Carriers.getAll()
		return !snapshot.CarriersLoading && len(carriers) == 1 && carriers[0].CarrierId == "carrier-b"
	})

	panel.vc.SetCarriersWanted(false)
	refreshes := panel.refreshCount()
	device.setConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, Name: "not wanted"})
	panel.waitRefreshes(t, refreshes+1)
	panel.requireNoAsk(t, "a new location, the carriers no longer wanted")
	if snapshot := panel.vc.GetSnapshot(); len(snapshot.Carriers.getAll()) != 0 || snapshot.CarriersLoading {
		t.Fatalf("the last location's carriers stayed: %+v", snapshot.Carriers.getAll())
	}

	panel.vc.SetCarriersWanted(true)
	panel.asks.next(t)
}

// A snapshot read right after the open already carries the stored settings,
// their bounds and chips, and is loaded: they are local reads (owner,
// 2026-12-08: Android drew an empty sheet until the first notification).
func TestAdvancedSettingsSnapshotRightAfterOpenHasTheStoredSettings(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetMaxProviders(6); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetResidentialOnly(true); err != nil {
		t.Fatal(err)
	}
	device := newTestingAdvancedSettingsDevice()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newAdvancedSettingsViewControllerWith(ctx, device, localState, newTestingCarrierAsks().find, testingSpeedCheckSettings())
	defer vc.Close()
	snapshot := vc.GetSnapshot()
	if !snapshot.Loaded || snapshot.MaxProviders != 6 || snapshot.MinProviders != 2 || !snapshot.ResidentialOnly ||
		snapshot.MinProvidersLowerBound != 1 || snapshot.MaxProvidersUpperBound != localState.GetMaxProvidersUpperBound() {
		t.Fatalf("right after the open: %+v", snapshot)
	}
	if kinds := testingSummaryKinds(snapshot.Chips); len(kinds) != 2 || kinds[0] != AdvancedSummaryKindProviders || kinds[1] != AdvancedSummaryKindResidentialOnly {
		t.Fatalf("the chips right after the open: %v", kinds)
	}
}

// The first snapshot heard from now that the condition holds of. Each one heard
// on the way is a change from the one before it, from drawn on, through a
// binding's generated equals (bindingEqual): an app that keeps the snapshot it
// holds when the next one is equal to it, as Android's Compose state does,
// draws every change.
func (self *testingAdvancedSettingsListener) untilChange(
	t *testing.T,
	what string,
	drawn *AdvancedSettingsSnapshot,
	condition func(snapshot *AdvancedSettingsSnapshot) bool,
) *AdvancedSettingsSnapshot {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case snapshot := <-self.snapshots:
			if bindingEqual(t, drawn, snapshot) {
				t.Fatalf("%s: the binding takes %s for the %s before it", what, testingAdvancedDrawn(snapshot), testingAdvancedDrawn(drawn))
			}
			drawn = snapshot
			if condition(snapshot) {
				return snapshot
			}
		case <-deadline:
			t.Fatalf("%s did not come", what)
			return nil
		}
	}
}

// What a snapshot draws, in short, for a failure's message.
func testingAdvancedDrawn(snapshot *AdvancedSettingsSnapshot) string {
	rows := []string{}
	for _, row := range snapshot.SpeedRows.getAll() {
		rows = append(rows, fmt.Sprintf("%s/%s/%.2f/%d", row.State, row.Indicator, row.IndicatorProgress, row.LatencyMillis))
	}
	return fmt.Sprintf(
		"version %d (providers %d to %d, chips %v, running %t, rows %v)",
		snapshot.Version, snapshot.MinProviders, snapshot.MaxProviders,
		testingSummaryKinds(snapshot.Chips), snapshot.SpeedRunning, rows,
	)
}

// Each step of a running test reaches an app that tells a change by the
// snapshot's equals, a row's ring and then its latency while the test runs.
// Without the snapshot's version a change of the rows alone was equal through
// gomobile's equals to the snapshot before, and Android drew every row waiting
// until the test ended, then every result at once (owner's phone, 2026-12-08).
func TestAdvancedSettingsSpeedRowsReachTheBindingAsTheTestRuns(t *testing.T) {
	a, b := NewId(), NewId()
	device := newTestingAdvancedSettingsDevice(a, b)
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateWaiting, 0, 0),
		testingProgressExit(b, 200, ProviderSpeedStateWaiting, 0, 0),
	}}
	panel := newTestingAdvancedSettings(t, device)
	drawn := panel.load(t)

	panel.vc.TestConnectedProviders()
	drawn = panel.listener.untilChange(t, "the test, every row waiting", drawn, func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.SpeedRunning && testingAdvancedRow(snapshot, a) != nil &&
			testingAdvancedRow(snapshot, a).Indicator == ProviderSpeedIndicatorSpinner
	})

	measuring := testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0)
	measuring.TestLatencyProgress = 0.4
	device.setSteps([][]*Exit{{measuring, testingProgressExit(b, 200, ProviderSpeedStateWaiting, 0, 0)}})
	drawn = panel.listener.untilChange(t, "a's ring", drawn, func(snapshot *AdvancedSettingsSnapshot) bool {
		row := testingAdvancedRow(snapshot, a)
		return row != nil && row.State == ProviderSpeedStateTestingLatency
	})
	if row := testingAdvancedRow(drawn, a); !drawn.SpeedRunning || row.Indicator != ProviderSpeedIndicatorRing || row.IndicatorProgress != 0.4 {
		t.Fatalf("a's ring: %s", testingAdvancedDrawn(drawn))
	}

	latency := testingProgressExit(a, 200, ProviderSpeedStateTestingSpeed, 41.6, 0)
	latency.TestLatencyProgress = 1
	latency.TestSpeedProgress = 0.5
	device.setSteps([][]*Exit{{latency, testingProgressExit(b, 200, ProviderSpeedStateWaiting, 0, 0)}})
	drawn = panel.listener.untilChange(t, "a's latency", drawn, func(snapshot *AdvancedSettingsSnapshot) bool {
		row := testingAdvancedRow(snapshot, a)
		return row != nil && row.HasLatency
	})
	if row := testingAdvancedRow(drawn, a); !drawn.SpeedRunning || row.LatencyMillis != 42 {
		t.Fatalf("a's latency before the test ends: %s", testingAdvancedDrawn(drawn))
	}

	device.setSteps([][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 41.6, 3_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateDone, 80, 1_000_000),
	}})
	panel.listener.untilChange(t, "the end of the test", drawn, func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.SpeedRunning && snapshot.SpeedTested
	})
}

// The chip clears whenever the values return to their defaults: the most
// stepped up and back down, and Reset to defaults after a step (owner,
// 2026-12-08: "the chip must clear when values return to defaults"). A most
// back at 4 had stayed a choice, the chip "2–4 providers" over the editor's
// defaults. Each change reaches an app that tells one by the snapshot's
// equals.
func TestAdvancedSettingsChipClearsWhenTheValuesReturnToTheirDefaults(t *testing.T) {
	panel := newTestingAdvancedSettings(t, newTestingAdvancedSettingsDevice())
	drawn := panel.load(t)
	if kinds := testingSummaryKinds(drawn.Chips); len(kinds) != 0 {
		t.Fatalf("chips before a change: %v", kinds)
	}

	stepped := func(what string, step int, maxProviders int) {
		t.Helper()
		panel.vc.StepMaxProviders(step)
		drawn = panel.listener.untilChange(t, what, drawn, func(snapshot *AdvancedSettingsSnapshot) bool {
			return snapshot.MaxProviders == maxProviders
		})
	}
	stepped("the most up", 1, 5)
	if items := drawn.Chips.getAll(); len(items) != 1 || items[0].Kind != AdvancedSummaryKindProviders ||
		items[0].MinProviders != 2 || items[0].MaxProviders != 5 {
		t.Fatalf("the most up: %s", testingAdvancedDrawn(drawn))
	}
	stepped("the most back down", -1, 4)
	if kinds := testingSummaryKinds(drawn.Chips); len(kinds) != 0 {
		t.Fatalf("the most back at its default: %s", testingAdvancedDrawn(drawn))
	}

	stepped("the most up again", 1, 5)
	panel.vc.ResetToDefaults()
	drawn = panel.listener.untilChange(t, "the reset", drawn, func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.MaxProviders == 4
	})
	if kinds := testingSummaryKinds(drawn.Chips); len(kinds) != 0 {
		t.Fatalf("after the reset: %s", testingAdvancedDrawn(drawn))
	}
}

// A change of the chips alone, an excluded location added and removed,
// reaches an app that tells a change by the snapshot's equals. Without the
// snapshot's version it was equal there to the snapshot before: Android kept a
// chip a reset had cleared until a cold start (owner's phone, 2026-12-08).
func TestAdvancedSettingsAChangeOfTheChipsAloneReachesTheBinding(t *testing.T) {
	panel := newTestingAdvancedSettings(t, newTestingAdvancedSettingsDevice())
	drawn := panel.load(t)
	place := testingNewExitPlaces().region

	if err := panel.localState.AddExcludedExitLocation(place); err != nil {
		t.Fatal(err)
	}
	drawn = panel.listener.untilChange(t, "the excluded location's chip", drawn, func(snapshot *AdvancedSettingsSnapshot) bool {
		return len(snapshot.Chips.getAll()) == 1
	})
	if items := drawn.Chips.getAll(); items[0].Kind != AdvancedSummaryKindExcludedLocations || items[0].Count != 1 {
		t.Fatalf("the excluded location's chip: %s", testingAdvancedDrawn(drawn))
	}

	if err := panel.localState.RemoveExcludedExitLocation(place); err != nil {
		t.Fatal(err)
	}
	panel.listener.untilChange(t, "no chip", drawn, func(snapshot *AdvancedSettingsSnapshot) bool {
		return len(snapshot.Chips.getAll()) == 0
	})
}

// A legacy provider's row reaches the panel: Legacy, done with its latency and
// no speed, in the warning tone, and the panel's Remove slow and legacy
// providers has it to remove.
func TestAdvancedSettingsSpeedRowsCarryLegacy(t *testing.T) {
	a, legacy := NewId(), NewId()
	device := newTestingAdvancedSettingsDevice(a, legacy)
	legacyExit := testingProgressExit(legacy, 200, ProviderSpeedStateDone, 35, 0)
	legacyExit.TestLegacy = true
	legacyExit.TestSpeedProgress = 1
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 3_000_000),
		legacyExit,
	}}
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)

	panel.vc.TestConnectedProviders()
	snapshot := panel.listener.until(t, "the end of the test", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.SpeedRunning && snapshot.SpeedTested
	})
	if row := testingAdvancedRow(snapshot, legacy); !row.Legacy || row.Slow || row.HasSpeed || !row.HasLatency ||
		row.LatencyMillis != 35 || row.Tone != ProviderSpeedToneWarning || row.Indicator != ProviderSpeedIndicatorNone {
		t.Fatalf("the legacy row: %+v", row)
	}
	if row := testingAdvancedRow(snapshot, a); row.Legacy || !row.HasSpeed {
		t.Fatalf("a provider that answered: %+v", row)
	}
	if !snapshot.SpeedHasSlowProviders {
		t.Fatal("nothing for Remove slow and legacy providers")
	}
}

// The Advanced editor's post-quantum switch: on by default with no chip, off
// with the chip after the others, and on again with "Reset to defaults", each
// one change of the snapshot. The value is the saved profile's, whose other
// options stay.
func TestAdvancedSettingsPostQuantumSwitch(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetPerformanceProfile(localState.BuildPerformanceProfile(WindowTypeSpeed, true, true, true)); err != nil {
		t.Fatal(err)
	}
	panel := newTestingAdvancedSettingsOver(t, newTestingAdvancedSettingsDevice(), localState)
	drawn := panel.load(t)
	if !drawn.PostQuantumEncryption || !drawn.PostQuantumEncryptionAvailable || len(drawn.Chips.getAll()) != 0 {
		t.Fatalf("by default: %+v", drawn)
	}

	panel.vc.SetResidentialOnly(true)
	drawn = panel.listener.next(t, "residential only")
	panel.vc.SetPostQuantumEncryption(false)
	drawn = panel.listener.next(t, "the switch off")
	if drawn.PostQuantumEncryption || !drawn.PostQuantumEncryptionAvailable {
		t.Fatalf("the switch off: %+v", drawn)
	}
	if kinds := testingSummaryKinds(drawn.Chips); !reflect.DeepEqual(kinds, []string{AdvancedSummaryKindResidentialOnly, AdvancedSummaryKindPostQuantumOff}) {
		t.Fatalf("the chips with the switch off: %v", kinds)
	}
	saved := localState.GetPerformanceProfile()
	if saved.PostQuantumEncryption || saved.WindowType != WindowTypeSpeed || !saved.AllowDirect || !IsFixedIpPerformanceProfile(saved) {
		t.Fatalf("the saved profile with the switch off: %+v", saved)
	}

	panel.vc.ResetToDefaults()
	drawn = panel.listener.next(t, "the reset")
	if !drawn.PostQuantumEncryption || drawn.ResidentialOnly || len(drawn.Chips.getAll()) != 0 {
		t.Fatalf("after the reset: %+v", drawn)
	}
	saved = localState.GetPerformanceProfile()
	if !saved.PostQuantumEncryption || saved.WindowType != WindowTypeSpeed || !saved.AllowDirect || !IsFixedIpPerformanceProfile(saved) {
		t.Fatalf("the saved profile after the reset: %+v", saved)
	}
}

// Someone who turned post-quantum encryption off keeps it off: the panel opens
// with the switch off and its chip, and opening it writes nothing.
func TestAdvancedSettingsKeepPostQuantumOff(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto}); err != nil {
		t.Fatal(err)
	}
	panel := newTestingAdvancedSettingsOver(t, newTestingAdvancedSettingsDevice(), localState)
	for _, snapshot := range []*AdvancedSettingsSnapshot{panel.opened, panel.load(t)} {
		if snapshot.PostQuantumEncryption || !snapshot.PostQuantumEncryptionAvailable {
			t.Fatalf("the switch of a saved off: %+v", snapshot)
		}
		if kinds := testingSummaryKinds(snapshot.Chips); !reflect.DeepEqual(kinds, []string{AdvancedSummaryKindPostQuantumOff}) {
			t.Fatalf("the chips of a saved off: %v", kinds)
		}
	}
	if localState.GetPostQuantumEncryption() {
		t.Fatal("the open turned the saved value on")
	}
}

// The switch follows the saved profile, whoever saves it: the local state's
// own write, and a device that saves its profile and tells of it.
func TestAdvancedSettingsPostQuantumFollowsTheSavedProfile(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	panel := newTestingAdvancedSettings(t, device)
	panel.load(t)

	if err := panel.localState.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeQuality}); err != nil {
		t.Fatal(err)
	}
	if snapshot := panel.listener.next(t, "a profile saved without it"); snapshot.PostQuantumEncryption {
		t.Fatal("the switch did not follow a saved profile")
	}

	// written as the device's preference catalog writes it, with no listener
	// of the local state told
	profile := &PerformanceProfile{WindowType: WindowTypeQuality, PostQuantumEncryption: true}
	data, err := encodePerformanceProfileRecord(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeLocalStateFile(filepath.Join(panel.localState.localStorageDir, performanceProfileFileName), data); err != nil {
		t.Fatal(err)
	}
	device.setProfile(profile)
	if snapshot := panel.listener.next(t, "a profile the device saved"); !snapshot.PostQuantumEncryption {
		t.Fatal("the switch did not follow the device's profile")
	}
}

// With no device, the panel over a space's saved settings, which a desktop app
// with no session opens: each setting is read and saved, Fixed IP and the
// carriers' place are the saved ones, and there is nothing to test the speed
// of.
func TestAdvancedSettingsWithNoDevice(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	place := testingNewExitPlaces().region
	if err := localState.SetConnectLocation(place); err != nil {
		t.Fatal(err)
	}
	asks := newTestingCarrierAsks()
	vc := newAdvancedSettingsViewControllerWith(context.Background(), nil, localState, asks.find, testingSpeedCheckSettings())
	defer vc.Close()
	panel := &testingAdvancedSettings{
		vc:         vc,
		localState: localState,
		asks:       asks,
		listener:   newTestingAdvancedSettingsListener(t),
	}
	sub := vc.AddListener(panel.listener)
	defer sub.Close()
	opened := vc.GetSnapshot()
	if !opened.PostQuantumEncryption || !opened.PostQuantumEncryptionAvailable || opened.SpeedConnected || opened.FixedIpBackupEnabled {
		t.Fatalf("by default: %+v", opened)
	}
	// the first read of every source changes nothing the open read
	panel.waitRefreshes(t, 1)
	if first := vc.GetSnapshot(); !reflect.DeepEqual(first, opened) {
		t.Fatalf("the first read: %+v, opened with %+v", first, opened)
	}

	vc.SetPostQuantumEncryption(false)
	if drawn := panel.listener.next(t, "the switch off"); drawn.PostQuantumEncryption {
		t.Fatalf("the switch off: %+v", drawn)
	}
	if localState.GetPostQuantumEncryption() {
		t.Fatal("the switch was not saved")
	}

	// the drawer's Fixed IP, saved with no device either
	if _, err := localState.SaveConnectOptionsPerformanceProfile(WindowTypeAuto, true, false); err != nil {
		t.Fatal(err)
	}
	if drawn := panel.listener.next(t, "Fixed IP saved"); !drawn.FixedIpBackupEnabled || drawn.PostQuantumEncryption {
		t.Fatalf("with Fixed IP saved: %+v", drawn)
	}

	vc.SetCarriersWanted(true)
	if ask := asks.next(t); !reflect.DeepEqual(ask.args, FindProviderCarriersArgsForLocation(localState.GetConnectLocation())) {
		t.Fatalf("asked for the carriers of %+v", ask.args)
	}

	vc.Close()
	if count := len(localState.performanceProfileListeners.Get()); count != 0 {
		t.Fatalf("the closed panel left %d listeners on the saved profile", count)
	}
}

// A hosted device always runs without post-quantum encryption: its panel has
// neither the row nor the chip.
func TestAdvancedSettingsHostedDeviceHasNoPostQuantumRow(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetPostQuantumEncryption(false); err != nil {
		t.Fatal(err)
	}
	device := newTestingAdvancedSettingsDevice()
	device.hosted = true
	panel := newTestingAdvancedSettingsOver(t, device, localState)
	if snapshot := panel.load(t); snapshot.PostQuantumEncryptionAvailable || snapshot.PostQuantumEncryption || len(snapshot.Chips.getAll()) != 0 {
		t.Fatalf("a hosted device's panel: %+v", snapshot)
	}

	for _, hosted := range []bool{false, true} {
		local := &DeviceLocal{settings: &DeviceLocalSettings{HostedIncompatible: hosted}}
		remote := &DeviceRemote{settings: &deviceRpcSettings{DisableHostedIncompatible: hosted}}
		if local.postQuantumEncryptionAvailable() == hosted || remote.postQuantumEncryptionAvailable() == hosted {
			t.Fatalf("hosted %t: local %t, remote %t", hosted, local.postQuantumEncryptionAvailable(), remote.postQuantumEncryptionAvailable())
		}
	}
}
