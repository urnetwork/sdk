//go:build !ios_extension

package sdk

// advanced_settings_view_controller.go -- the connect drawer's Advanced panel
// in one view controller (owner, 2026-12-08: "Yes, one view controller";
// CODESTYLE, SDK). The apps draw its snapshot with their own strings and call
// its actions; every rule of the panel is here:
//
//   - The advanced provider settings, each count with its stepper's bounds,
//     and the chips of the Advanced row (advanced_provider_settings.go,
//     advanced_provider_settings_summary.go), read from the account's local
//     state whenever its listener fires.
//   - The carriers where a connection to the connect location would draw
//     (Api.FindProviderCarriers), asked when the controller opens and again
//     whenever the connect location changes, each marked when it is the one
//     chosen. An answer to an ask a later ask replaced is dropped.
//   - Fixed IP's backup, and whether Fixed IP, and so its backup, applies to
//     the connection's mode: CanUseFixedIp on the window type of the device's
//     performance profile, the rule the profile is built with.
//   - The exit filter status (Device.GetExitFilterStatus).
//   - The speed check (provider_speed_check.go), which the controller holds:
//     its state, its button, and its rows as they draw.
//
// Nothing runs on the caller's thread but a copy: every source is read, and
// every action runs, on the controller's own goroutine, in the order made, and
// GetSnapshot returns what was read. Each change of the snapshot reaches the
// listeners once, on one goroutine of the controller's, never with its lock
// held; changes that come together may reach them as one. The local state's
// and the speed check's own APIs stay, so the apps can move one at a time.

import (
	"context"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
)

// A carrier the Carrier row offers.
type AdvancedCarrier struct {
	// opaque: SetCarrier saves it as it is
	CarrierId string
	// the carrier's name, as the row shows it
	Name string
	// how many providers are on it where the connection would draw
	ProviderCount int
	// the carrier chosen
	Selected bool
}

type AdvancedCarrierList struct {
	exportedList[*AdvancedCarrier]
}

func NewAdvancedCarrierList() *AdvancedCarrierList {
	return &AdvancedCarrierList{
		exportedList: *newExportedList[*AdvancedCarrier](),
	}
}

// One speed check row, ready to draw.
type AdvancedSpeedRow struct {
	// the provider: RemoveProvider names it by its string
	ClientId *Id
	// where it is: its city, region and country, those it has, joined by ", ";
	// empty when unknown, which the apps show as their "Location unknown"
	Place string
	// its state in the test, a ProviderSpeedState* value
	State string
	// its latency in whole milliseconds, once measured
	HasLatency    bool
	LatencyMillis int
	// its speed in whole megabits a second, once measured
	HasSpeed  bool
	SpeedMbps int
	// slow compared with the rest, once a test is done: RemoveSlowProviders
	// removes it
	Slow bool
	// whether RemoveProvider applies to it: a provider of the connection
	Removable bool
	// what it draws, as ProviderSpeedResult has it: a ProviderSpeedIndicator*
	// value, the ring's progress from 0 to 1, and a ProviderSpeedTone* value
	Indicator         string
	IndicatorProgress float64
	Tone              string
}

type AdvancedSpeedRowList struct {
	exportedList[*AdvancedSpeedRow]
}

func NewAdvancedSpeedRowList() *AdvancedSpeedRowList {
	return &AdvancedSpeedRowList{
		exportedList: *newExportedList[*AdvancedSpeedRow](),
	}
}

// One readout of the Advanced panel.
type AdvancedSettingsSnapshot struct {
	// whether the sources were read; until then every other field is zero
	Loaded bool

	// the fewest and the most providers Web and Streaming keep, each with its
	// stepper's bounds
	MinProviders           int
	MinProvidersLowerBound int
	MinProvidersUpperBound int
	MaxProviders           int
	MaxProvidersLowerBound int
	MaxProvidersUpperBound int
	// residential exits only and unique IP, both Pro
	ResidentialOnly bool
	UniqueIp        bool
	// the chips of the Advanced row: the settings that differ from their
	// defaults (LocalState.GetAdvancedSummary)
	Chips *AdvancedSummaryItemList

	// the carrier chosen, "" for any carrier, with its name as the list showed
	// it
	CarrierId   string
	CarrierName string
	// the carriers where a connection to the connect location would draw,
	// most providers first, each marked when it is the one chosen
	Carriers *AdvancedCarrierList
	// the carriers are being asked for
	CarriersLoading bool
	// the last ask failed; Carriers is empty
	CarriersFailed bool

	// Fixed IP's backup exit or place, nil for none, and whether Fixed IP and
	// so its backup applies to the connection's mode
	FixedIpBackup          *ConnectLocation
	FixedIpBackupAvailable bool

	// what the server said about the exit filter, an ExitFilterStatus* value
	ExitFilterStatus string

	// the speed check: whether the device is connected, a test runs, a test
	// has completed and found slow providers; its button, a ProviderSpeedButton*
	// value; and its rows, a row per connected provider in the speed check's
	// order
	SpeedConnected        bool
	SpeedRunning          bool
	SpeedTested           bool
	SpeedHasSlowProviders bool
	SpeedButton           string
	SpeedRows             *AdvancedSpeedRowList
}

// Hears each change of the snapshot, with the snapshot.
type AdvancedSettingsListener interface {
	AdvancedSettingsChanged(snapshot *AdvancedSettingsSnapshot)
}

// What the controller reads of a device and asks of it. DeviceLocal and
// DeviceRemote both have it.
type advancedSettingsDevice interface {
	providerSpeedCheckDevice
	GetConnectLocation() *ConnectLocation
	AddConnectLocationChangeListener(listener ConnectLocationChangeListener) Sub
	GetExitFilterStatus() string
	AddExitFilterStatusChangeListener(listener ExitFilterStatusChangeListener) Sub
	AddPerformanceProfileChangeListener(listener PerformanceProfileChangeListener) Sub
}

// compile check that both devices are what the panel reads
var _ advancedSettingsDevice = (*DeviceLocal)(nil)
var _ advancedSettingsDevice = (*DeviceRemote)(nil)

// The sources to read again.
type advancedSettingsDirty struct {
	settings   bool
	exitFilter bool
	fixedIp    bool
	speed      bool
	carriers   bool
}

func (self advancedSettingsDirty) any() bool {
	return self.settings || self.exitFilter || self.fixedIp || self.speed || self.carriers
}

// What the snapshot is made of, by value, so two can be compared.
type advancedSettingsState struct {
	loaded bool

	settings advancedSettingsValues

	carriers        []ProviderCarrier
	carriersLoading bool
	carriersFailed  bool

	fixedIpBackupAvailable bool
	exitFilterStatus       string

	speed advancedSpeedState
}

// The advanced provider settings as the local state has them.
type advancedSettingsValues struct {
	minProviders           int
	minProvidersLowerBound int
	minProvidersUpperBound int
	maxProviders           int
	maxProvidersLowerBound int
	maxProvidersUpperBound int
	residentialOnly        bool
	uniqueIp               bool
	chips                  []AdvancedSummaryItem
	carrierId              string
	carrierName            string
	fixedIpBackup          *ConnectLocation
}

type advancedSpeedState struct {
	connected        bool
	running          bool
	tested           bool
	hasSlowProviders bool
	button           string
	rows             []AdvancedSpeedRow
}

// The Advanced panel. Safe for concurrent use.
type AdvancedSettingsViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	device        advancedSettingsDevice
	localState    *LocalState
	findCarriers  func(args *FindProviderCarriersArgs, callback FindProviderCarriersCallback)
	speedSettings *providerSpeedCheckSettings

	listeners *connect.CallbackList[AdvancedSettingsListener]

	// the subscriptions, which Close ends, and the speed check, which it
	// closes; none is made once it closed
	subLock    sync.Mutex
	closed     bool
	subs       []Sub
	speedCheck *ProviderSpeedCheckViewController

	// the work: the actions in the order made, and the sources to read again
	workLock    sync.Mutex
	workMonitor *connect.Monitor
	actions     []func()
	dirty       advancedSettingsDirty

	stateLock    sync.Mutex
	stateMonitor *connect.Monitor
	stateVersion uint64
	state        advancedSettingsState
	// each ask for the carriers takes the next; an answer applies only to
	// the latest
	carriersGeneration uint64
}

func newAdvancedSettingsViewController(ctx context.Context, device Device) *AdvancedSettingsViewController {
	var advancedDevice advancedSettingsDevice
	var localState *LocalState
	var findCarriers func(args *FindProviderCarriersArgs, callback FindProviderCarriersCallback)
	if device != nil {
		advancedDevice, _ = device.(advancedSettingsDevice)
		if networkSpace := device.GetNetworkSpace(); networkSpace != nil {
			if asyncLocalState := networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
				localState = asyncLocalState.GetLocalState()
			}
		}
		if api := device.GetApi(); api != nil {
			findCarriers = api.FindProviderCarriers
		}
	}
	return newAdvancedSettingsViewControllerWith(ctx, advancedDevice, localState, findCarriers, defaultProviderSpeedCheckSettings())
}

// The Advanced panel of the device, its local state and its carrier asks. Any
// may be nil: a part with no source reads as its default.
func newAdvancedSettingsViewControllerWith(
	ctx context.Context,
	device advancedSettingsDevice,
	localState *LocalState,
	findCarriers func(args *FindProviderCarriersArgs, callback FindProviderCarriersCallback),
	speedSettings *providerSpeedCheckSettings,
) *AdvancedSettingsViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	self := &AdvancedSettingsViewController{
		ctx:           cancelCtx,
		cancel:        cancel,
		device:        device,
		localState:    localState,
		findCarriers:  findCarriers,
		speedSettings: speedSettings,
		listeners:     connect.NewCallbackList[AdvancedSettingsListener](),
		workMonitor:   connect.NewMonitor(),
		stateMonitor:  connect.NewMonitor(),
		// the first read reads everything
		dirty: advancedSettingsDirty{
			settings:   true,
			exitFilter: true,
			fixedIp:    true,
			speed:      true,
			carriers:   true,
		},
		state: advancedSettingsState{
			speed: advancedSpeedState{button: ProviderSpeedButtonDisabled},
		},
	}
	go connect.HandleError(self.run)
	go connect.HandleError(self.runPublish)
	return self
}

// Start and Stop do nothing: the panel follows its sources from when it opens
// until it closes.
func (self *AdvancedSettingsViewController) Start() {}

func (self *AdvancedSettingsViewController) Stop() {}

// Ends the controller without waiting for its goroutine: its subscriptions
// end before this returns, one its goroutine makes after ends at once, and its
// listeners hear nothing more. A test that runs keeps running on the device.
func (self *AdvancedSettingsViewController) Close() {
	subs, speedCheck := func() ([]Sub, *ProviderSpeedCheckViewController) {
		self.subLock.Lock()
		defer self.subLock.Unlock()
		if self.closed {
			return nil, nil
		}
		self.closed = true
		subs := self.subs
		self.subs = nil
		return subs, self.speedCheck
	}()
	self.cancel()
	for _, sub := range subs {
		sub.Close()
	}
	if speedCheck != nil {
		speedCheck.Close()
	}
}

func (self *AdvancedSettingsViewController) AddListener(listener AdvancedSettingsListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// The panel as it was last read. Never nil.
func (self *AdvancedSettingsViewController) GetSnapshot() *AdvancedSettingsSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return advancedSettingsSnapshotOf(&self.state)
}

// The actions. Each returns at once and runs on the controller's goroutine,
// in the order made; the snapshot follows from what it changed.

// Chooses the fewest providers (LocalState.SetMinProviders).
func (self *AdvancedSettingsViewController) SetMinProviders(minProviders int) {
	self.withLocalState(func(localState *LocalState) {
		localState.SetMinProviders(minProviders)
	})
}

// One more of the fewest providers, or one fewer with a step of -1, from the
// count when the step runs, so each tap counts.
func (self *AdvancedSettingsViewController) StepMinProviders(step int) {
	self.withLocalState(func(localState *LocalState) {
		localState.SetMinProviders(localState.GetMinProviders() + step)
	})
}

// Chooses the most providers (LocalState.SetMaxProviders).
func (self *AdvancedSettingsViewController) SetMaxProviders(maxProviders int) {
	self.withLocalState(func(localState *LocalState) {
		localState.SetMaxProviders(maxProviders)
	})
}

// One more of the most providers, or one fewer with a step of -1, from the
// count when the step runs.
func (self *AdvancedSettingsViewController) StepMaxProviders(step int) {
	self.withLocalState(func(localState *LocalState) {
		localState.SetMaxProviders(localState.GetMaxProviders() + step)
	})
}

func (self *AdvancedSettingsViewController) SetResidentialOnly(residentialOnly bool) {
	self.withLocalState(func(localState *LocalState) {
		localState.SetResidentialOnly(residentialOnly)
	})
}

func (self *AdvancedSettingsViewController) SetUniqueIp(uniqueIp bool) {
	self.withLocalState(func(localState *LocalState) {
		localState.SetUniqueIp(uniqueIp)
	})
}

// Chooses one carrier by its id, with its name; an empty id is any carrier.
func (self *AdvancedSettingsViewController) SetCarrier(carrierId string, carrierName string) {
	self.withLocalState(func(localState *LocalState) {
		localState.SetCarrier(carrierId, carrierName)
	})
}

// Chooses Fixed IP's backup, nil for none; a location that cannot be one
// (CanBeFixedIpBackup) changes nothing.
func (self *AdvancedSettingsViewController) SetFixedIpBackup(location *ConnectLocation) {
	location = cloneConnectLocation(location)
	self.withLocalState(func(localState *LocalState) {
		localState.SetFixedIpBackup(location)
	})
}

// Puts every advanced provider setting back to its default.
func (self *AdvancedSettingsViewController) ResetToDefaults() {
	self.withLocalState(func(localState *LocalState) {
		localState.ResetAdvancedToDefaults()
	})
}

// The speed check's Test connected providers.
func (self *AdvancedSettingsViewController) TestConnectedProviders() {
	self.withSpeedCheck(func(speedCheck *ProviderSpeedCheckViewController) {
		speedCheck.TestConnectedProviders()
	})
}

// The speed check's Stop testing.
func (self *AdvancedSettingsViewController) StopTest() {
	self.withSpeedCheck(func(speedCheck *ProviderSpeedCheckViewController) {
		speedCheck.StopTest()
	})
}

// Removes one provider from the connection, a row's remove; clientId is the
// row's ClientId as a string.
func (self *AdvancedSettingsViewController) RemoveProvider(clientId string) {
	self.withSpeedCheck(func(speedCheck *ProviderSpeedCheckViewController) {
		speedCheck.RemoveProvider(clientId)
	})
}

// Removes the slow providers, as the speed check decides.
func (self *AdvancedSettingsViewController) RemoveSlowProviders() {
	self.withSpeedCheck(func(speedCheck *ProviderSpeedCheckViewController) {
		speedCheck.RemoveSlowProviders()
	})
}

// Asks for the carriers again, as after a failed ask.
func (self *AdvancedSettingsViewController) ReloadCarriers() {
	self.markDirty(func(dirty *advancedSettingsDirty) {
		dirty.carriers = true
	})
}

func (self *AdvancedSettingsViewController) withLocalState(action func(localState *LocalState)) {
	self.enqueue(func() {
		if self.localState != nil {
			action(self.localState)
		}
	})
}

func (self *AdvancedSettingsViewController) withSpeedCheck(action func(speedCheck *ProviderSpeedCheckViewController)) {
	self.enqueue(func() {
		if speedCheck := self.currentSpeedCheck(); speedCheck != nil {
			action(speedCheck)
		}
	})
}

// Queues an action for the controller's goroutine.
func (self *AdvancedSettingsViewController) enqueue(action func()) {
	if self.ctx.Err() != nil {
		return
	}
	func() {
		self.workLock.Lock()
		defer self.workLock.Unlock()
		self.actions = append(self.actions, action)
	}()
	self.workMonitor.NotifyAll()
}

// Marks sources to read again, on the controller's goroutine.
func (self *AdvancedSettingsViewController) markDirty(mark func(dirty *advancedSettingsDirty)) {
	func() {
		self.workLock.Lock()
		defer self.workLock.Unlock()
		mark(&self.dirty)
	}()
	self.workMonitor.NotifyAll()
}

func (self *AdvancedSettingsViewController) currentSpeedCheck() *ProviderSpeedCheckViewController {
	self.subLock.Lock()
	defer self.subLock.Unlock()
	return self.speedCheck
}

// Keeps a subscription for Close, or ends it at once once the controller
// closed.
func (self *AdvancedSettingsViewController) keep(sub Sub) {
	kept := func() bool {
		self.subLock.Lock()
		defer self.subLock.Unlock()
		if self.closed {
			return false
		}
		self.subs = append(self.subs, sub)
		return true
	}()
	if !kept {
		sub.Close()
	}
}

// The controller's goroutine: subscribes to the sources, then runs the actions
// and reads what changed until it closes.
func (self *AdvancedSettingsViewController) run() {
	self.subscribe()
	for {
		notify := self.workMonitor.NotifyChannel()
		actions := func() []func() {
			self.workLock.Lock()
			defer self.workLock.Unlock()
			actions := self.actions
			self.actions = nil
			return actions
		}()
		for _, action := range actions {
			if self.ctx.Err() != nil {
				return
			}
			connect.HandleError(action)
		}
		// after the actions, so what an action changed is read with it
		dirty := func() advancedSettingsDirty {
			self.workLock.Lock()
			defer self.workLock.Unlock()
			dirty := self.dirty
			self.dirty = advancedSettingsDirty{}
			return dirty
		}()
		if self.ctx.Err() != nil {
			return
		}
		if dirty.any() {
			self.refresh(dirty)
		}
		if 0 < len(actions) || dirty.any() {
			continue
		}
		select {
		case <-self.ctx.Done():
			return
		case <-notify:
		}
	}
}

// Subscribes to each source, and opens the speed check over the device.
func (self *AdvancedSettingsViewController) subscribe() {
	if self.localState != nil {
		self.keep(self.localState.AddAdvancedProviderSettingsChangeListener(advancedSettingsLocalStateListener{self}))
	}
	if self.device == nil {
		return
	}
	self.keep(self.device.AddConnectLocationChangeListener(advancedSettingsConnectLocationListener{self}))
	self.keep(self.device.AddExitFilterStatusChangeListener(advancedSettingsExitFilterListener{self}))
	self.keep(self.device.AddPerformanceProfileChangeListener(advancedSettingsPerformanceProfileListener{self}))
	speedCheck := newProviderSpeedCheckViewControllerWithDevice(self.ctx, self.device, self.speedSettings)
	opened := func() bool {
		self.subLock.Lock()
		defer self.subLock.Unlock()
		if self.closed {
			return false
		}
		self.speedCheck = speedCheck
		return true
	}()
	if !opened {
		speedCheck.Close()
		return
	}
	self.keep(speedCheck.AddListener(advancedSettingsSpeedCheckListener{self}))
	// what the speed check read before its listener was there
	self.markDirty(func(dirty *advancedSettingsDirty) {
		dirty.speed = true
	})
}

// Reads the dirty sources and applies them in one change of the snapshot, then
// asks for the carriers when the connect location may have changed.
func (self *AdvancedSettingsViewController) refresh(dirty advancedSettingsDirty) {
	var settings *advancedSettingsValues
	if dirty.settings {
		settings = self.readSettings()
	}
	var exitFilterStatus *string
	if dirty.exitFilter {
		status := ExitFilterStatusNone
		if self.device != nil {
			status = self.device.GetExitFilterStatus()
		}
		exitFilterStatus = &status
	}
	var fixedIpBackupAvailable *bool
	if dirty.fixedIp {
		windowType := ""
		if self.device != nil {
			if profile := self.device.GetPerformanceProfile(); profile != nil {
				windowType = profile.WindowType
			}
		}
		available := CanUseFixedIp(windowType)
		fixedIpBackupAvailable = &available
	}
	var speed *advancedSpeedState
	if dirty.speed {
		speed = self.readSpeed()
	}
	var location *ConnectLocation
	if dirty.carriers && self.device != nil {
		location = self.device.GetConnectLocation()
	}
	askCarriers := dirty.carriers && self.findCarriers != nil

	var generation uint64
	self.changeState(func(state *advancedSettingsState) {
		state.loaded = true
		if settings != nil {
			state.settings = *settings
		}
		if exitFilterStatus != nil {
			state.exitFilterStatus = *exitFilterStatus
		}
		if fixedIpBackupAvailable != nil {
			state.fixedIpBackupAvailable = *fixedIpBackupAvailable
		}
		if speed != nil {
			state.speed = *speed
		}
		if dirty.carriers {
			// the carriers of the location asked for; none until they come
			self.carriersGeneration += 1
			generation = self.carriersGeneration
			state.carriers = nil
			state.carriersLoading = askCarriers
			state.carriersFailed = false
		}
	})
	if askCarriers {
		self.findCarriers(FindProviderCarriersArgsForLocation(location), advancedSettingsCarriersCallback{
			vc:         self,
			generation: generation,
		})
	}
}

// The settings of the local state, the defaults with none.
func (self *AdvancedSettingsViewController) readSettings() *advancedSettingsValues {
	localState := self.localState
	if localState == nil {
		settings := defaultAdvancedProviderSettingsSettings()
		var none advancedProviderSettings
		return &advancedSettingsValues{
			minProviders:           none.minProviders(settings),
			minProvidersLowerBound: advancedMinProvidersLowerBound,
			minProvidersUpperBound: settings.MaxProvidersUpperBound,
			maxProviders:           none.maxProviders(settings),
			maxProvidersLowerBound: advancedMaxProvidersLowerBound,
			maxProvidersUpperBound: settings.MaxProvidersUpperBound,
		}
	}
	chips := []AdvancedSummaryItem{}
	for _, item := range localState.GetAdvancedSummary().getAll() {
		if item != nil {
			chips = append(chips, *item)
		}
	}
	return &advancedSettingsValues{
		minProviders:           localState.GetMinProviders(),
		minProvidersLowerBound: localState.GetMinProvidersLowerBound(),
		minProvidersUpperBound: localState.GetMinProvidersUpperBound(),
		maxProviders:           localState.GetMaxProviders(),
		maxProvidersLowerBound: localState.GetMaxProvidersLowerBound(),
		maxProvidersUpperBound: localState.GetMaxProvidersUpperBound(),
		residentialOnly:        localState.GetResidentialOnly(),
		uniqueIp:               localState.GetUniqueIp(),
		chips:                  chips,
		carrierId:              localState.GetCarrierId(),
		carrierName:            localState.GetCarrierName(),
		fixedIpBackup:          localState.GetFixedIpBackup(),
	}
}

// The speed check as it draws.
func (self *AdvancedSettingsViewController) readSpeed() *advancedSpeedState {
	speedCheck := self.currentSpeedCheck()
	if speedCheck == nil {
		return &advancedSpeedState{button: ProviderSpeedButtonDisabled}
	}
	connected := speedCheck.GetConnected()
	speed := &advancedSpeedState{
		connected:        connected,
		running:          speedCheck.GetRunning(),
		tested:           speedCheck.GetTested(),
		hasSlowProviders: speedCheck.GetHasSlowProviders(),
		button:           speedCheck.GetButton(),
	}
	for _, result := range speedCheck.GetResults().getAll() {
		if result == nil || result.ClientId == nil {
			continue
		}
		row := AdvancedSpeedRow{
			ClientId:          result.ClientId,
			Place:             providerSpeedPlace(result),
			State:             result.State,
			HasLatency:        result.HasLatency,
			HasSpeed:          result.HasSpeed,
			Slow:              result.Slow,
			Removable:         connected,
			Indicator:         result.Indicator,
			IndicatorProgress: result.IndicatorProgress,
			Tone:              result.Tone,
		}
		if result.HasLatency {
			row.LatencyMillis = int(math.Round(result.LatencyMillis))
		}
		if result.HasSpeed {
			// bits a second over a million
			row.SpeedMbps = int(math.Round(float64(result.SpeedBytesPerSecond) * 8 / 1e6))
		}
		speed.rows = append(speed.rows, row)
	}
	return speed
}

// A row's place: its city, region and country, those it has, joined by ", ",
// as every app joined them.
func providerSpeedPlace(result *ProviderSpeedResult) string {
	parts := slices.DeleteFunc([]string{result.City, result.Region, result.Country}, func(part string) bool {
		return part == ""
	})
	return strings.Join(parts, ", ")
}

// Applies one change to the state; the listeners hear of it when it changed
// the snapshot.
func (self *AdvancedSettingsViewController) changeState(change func(state *advancedSettingsState)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	next := self.state
	change(&next)
	if reflect.DeepEqual(next, self.state) {
		return
	}
	self.state = next
	self.stateVersion += 1
	self.stateMonitor.NotifyAll()
}

// The answer to the ask of generation: the carriers, unless a later ask
// replaced it or the controller closed.
func (self *AdvancedSettingsViewController) carriersAnswered(generation uint64, result *FindProviderCarriersResult, err error) {
	if self.ctx.Err() != nil {
		return
	}
	carriers := []ProviderCarrier{}
	if err == nil && result != nil && result.Carriers != nil {
		for _, carrier := range result.Carriers.getAll() {
			if carrier != nil {
				carriers = append(carriers, *carrier)
			}
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if generation != self.carriersGeneration {
		// a later ask replaced it
		return
	}
	next := self.state
	next.carriers = carriers
	next.carriersLoading = false
	next.carriersFailed = err != nil
	if reflect.DeepEqual(next, self.state) {
		return
	}
	self.state = next
	self.stateVersion += 1
	self.stateMonitor.NotifyAll()
}

// Delivers each change of the snapshot to the listeners, in order and
// coalesced, never with a lock held.
func (self *AdvancedSettingsViewController) runPublish() {
	var deliveredVersion uint64
	for {
		var notify chan struct{}
		var snapshot *AdvancedSettingsSnapshot
		var version uint64
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			notify = self.stateMonitor.NotifyChannel()
			version = self.stateVersion
			if version != deliveredVersion {
				snapshot = advancedSettingsSnapshotOf(&self.state)
			}
		}()
		if snapshot != nil {
			deliveredVersion = version
			if self.ctx.Err() != nil {
				return
			}
			for _, listener := range self.listeners.Get() {
				connect.HandleError(func() {
					listener.AdvancedSettingsChanged(snapshot)
				})
			}
			continue
		}
		select {
		case <-self.ctx.Done():
			return
		case <-notify:
		}
	}
}

// The snapshot of a state, its own copy throughout.
func advancedSettingsSnapshotOf(state *advancedSettingsState) *AdvancedSettingsSnapshot {
	settings := &state.settings
	snapshot := &AdvancedSettingsSnapshot{
		Loaded:                 state.loaded,
		MinProviders:           settings.minProviders,
		MinProvidersLowerBound: settings.minProvidersLowerBound,
		MinProvidersUpperBound: settings.minProvidersUpperBound,
		MaxProviders:           settings.maxProviders,
		MaxProvidersLowerBound: settings.maxProvidersLowerBound,
		MaxProvidersUpperBound: settings.maxProvidersUpperBound,
		ResidentialOnly:        settings.residentialOnly,
		UniqueIp:               settings.uniqueIp,
		Chips:                  NewAdvancedSummaryItemList(),
		CarrierId:              settings.carrierId,
		CarrierName:            settings.carrierName,
		Carriers:               NewAdvancedCarrierList(),
		CarriersLoading:        state.carriersLoading,
		CarriersFailed:         state.carriersFailed,
		FixedIpBackup:          cloneConnectLocation(settings.fixedIpBackup),
		FixedIpBackupAvailable: state.fixedIpBackupAvailable,
		ExitFilterStatus:       state.exitFilterStatus,
		SpeedConnected:         state.speed.connected,
		SpeedRunning:           state.speed.running,
		SpeedTested:            state.speed.tested,
		SpeedHasSlowProviders:  state.speed.hasSlowProviders,
		SpeedButton:            state.speed.button,
		SpeedRows:              NewAdvancedSpeedRowList(),
	}
	for _, chip := range settings.chips {
		copied := chip
		copied.FixedIpBackup = cloneConnectLocation(chip.FixedIpBackup)
		snapshot.Chips.Add(&copied)
	}
	for _, carrier := range state.carriers {
		snapshot.Carriers.Add(&AdvancedCarrier{
			CarrierId:     carrier.CarrierId,
			Name:          carrier.Name,
			ProviderCount: carrier.ProviderCount,
			Selected:      carrier.CarrierId != "" && carrier.CarrierId == settings.carrierId,
		})
	}
	for _, row := range state.speed.rows {
		copied := row
		copied.ClientId = cloneId(row.ClientId)
		snapshot.SpeedRows.Add(&copied)
	}
	return snapshot
}

// The sources' listeners, each a mark of what to read again.

type advancedSettingsLocalStateListener struct {
	vc *AdvancedSettingsViewController
}

func (self advancedSettingsLocalStateListener) AdvancedProviderSettingsChanged() {
	self.vc.markDirty(func(dirty *advancedSettingsDirty) {
		dirty.settings = true
	})
}

type advancedSettingsConnectLocationListener struct {
	vc *AdvancedSettingsViewController
}

func (self advancedSettingsConnectLocationListener) ConnectLocationChanged(location *ConnectLocation) {
	self.vc.markDirty(func(dirty *advancedSettingsDirty) {
		dirty.carriers = true
	})
}

type advancedSettingsExitFilterListener struct {
	vc *AdvancedSettingsViewController
}

func (self advancedSettingsExitFilterListener) ExitFilterStatusChanged(exitFilterStatus string) {
	self.vc.markDirty(func(dirty *advancedSettingsDirty) {
		dirty.exitFilter = true
	})
}

type advancedSettingsPerformanceProfileListener struct {
	vc *AdvancedSettingsViewController
}

func (self advancedSettingsPerformanceProfileListener) PerformanceProfileChanged(performanceProfile *PerformanceProfile) {
	self.vc.markDirty(func(dirty *advancedSettingsDirty) {
		dirty.fixedIp = true
	})
}

type advancedSettingsSpeedCheckListener struct {
	vc *AdvancedSettingsViewController
}

func (self advancedSettingsSpeedCheckListener) ProviderSpeedCheckChanged() {
	self.vc.markDirty(func(dirty *advancedSettingsDirty) {
		dirty.speed = true
	})
}

type advancedSettingsCarriersCallback struct {
	vc         *AdvancedSettingsViewController
	generation uint64
}

func (self advancedSettingsCarriersCallback) Result(result *FindProviderCarriersResult, err error) {
	self.vc.carriersAnswered(self.generation, result, err)
}
