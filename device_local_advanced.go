//go:build !sidecar_page

package sdk

// device_local_advanced.go -- what a device applies of the user's advanced
// provider settings (advanced_provider_settings.go), which reach it on its
// performance profile (LocalState.BuildPerformanceProfile):
//
//   - Auto's window size limit: the smaller of the profile's
//     AutoWindowSizeLimit and the carrier capacity
//     (publicH3WindowSizeLimitWithLock), through the multi client's
//     SetWindowSizeLimit, which bounds only the default (Auto) windows. Web
//     and Streaming carry their sizes in the profile's window
//     (boundPerformanceProfileWindow).
//   - The exit filter of its discovery: residential exits only (find-providers2
//     exit class "residential", UR Pro) and one carrier. The generator stamps
//     it on every request (connect ApiMultiClientGenerator.SetExitFilter). A
//     change replaces the window's exits and asks at once with the new filter
//     (SyncExitFilter). There is no fallback to other exits.
//   - The opt-out of nearby locations (PerformanceProfile.StrictLocation), the
//     exit filter's Strict: with it, a chosen city or region without a provider
//     is not answered from its region or country. A change of it alone ends
//     only the exits outside the chosen location (SyncStrictLocation), and the
//     others keep their connections. Then the connection waits for a provider
//     there, as one that finds none does. It applies with Unique IP too, whose
//     exit is always in the chosen location.
//   - The exit filter status: what the server said about the filter, for the
//     apps to show (GetExitFilterStatus):
//     ExitFilterStatusUpgradeRequired: the server refused it, the network is
//     not on UR Pro (error.upgrade_required);
//     ExitFilterStatusCarrierUnsupported: the server answered without the
//     carrier filter, so the exits are not on the chosen carrier;
//     ExitFilterStatusNoResidentialSupply: residential exits only, the window
//     has no exit, and discovery found no residential exit for the
//     destination;
//     ExitFilterStatusNoLocationSupply: nearby locations are off, the window
//     has no exit, and discovery found no provider in the chosen location.
//     The latest answer decides; a change of the filter or of the destination
//     starts over at none. Unique IP's status (device_local_unique_exit.go)
//     stands over the filter's while it has one.
//   - Unique IP: the unique exit carries the exit class
//     (ClientExitArgs.ExitClass), so the device's discovery runs no exit
//     filter while the profile asks for Unique IP, and the carrier does not
//     apply.

import (
	"sync"

	"github.com/urnetwork/connect"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// nothing to say about the exit filter
	ExitFilterStatusNone = ""
	// the server refused the exit filter: residential exits only needs UR Pro
	ExitFilterStatusUpgradeRequired = "upgrade_required"
	// residential exits only, and no residential exit is available for the
	// destination right now
	ExitFilterStatusNoResidentialSupply = "no_residential_supply"
	// nearby locations are off, and no provider is available in the chosen
	// location right now
	ExitFilterStatusNoLocationSupply = "no_location_supply"
	// the server does not know the carrier filter yet, and its exits are not
	// filtered by carrier
	ExitFilterStatusCarrierUnsupported = "carrier_unsupported"
	// Unique IP is on, and the platform has no unique exit for the destination
	// right now: the device waits with no exit, or keeps the exit it holds
	ExitFilterStatusNoUniqueSupply = "no_unique_supply"
	// Unique IP is on, and the platform refuses the device a new exit for now
	// (one every 10 seconds, 200 a day; a rotation once a minute, 60 a day):
	// the device keeps the exit it holds and asks again
	ExitFilterStatusUniqueRateLimited = "unique_rate_limited"
)

// fires on every change of `Device.GetExitFilterStatus`, with the new status.
// Called with no lock held, on an sdk goroutine.
type ExitFilterStatusChangeListener interface {
	ExitFilterStatusChanged(exitFilterStatus string)
}

// The window size limit of the device's multi client: the smaller of the
// profile's Auto limit and the carrier capacity, either 0 for none. Only an
// Auto profile carries a limit; Web and Streaming size their windows from the
// profile itself, and so does Fixed IP in Auto, a window of one exit.
func deviceWindowSizeLimit(carrierLimit int, performanceProfile *PerformanceProfile) int {
	autoLimit := 0
	if performanceProfile != nil && 0 < performanceProfile.AutoWindowSizeLimit &&
		!IsFixedIpPerformanceProfile(performanceProfile) {
		switch performanceProfile.WindowType {
		case WindowTypeQuality, WindowTypeSpeed:
		default:
			autoLimit = performanceProfile.AutoWindowSizeLimit
		}
	}
	switch {
	case carrierLimit <= 0:
		return autoLimit
	case autoLimit <= 0:
		return carrierLimit
	default:
		return min(carrierLimit, autoLimit)
	}
}

// The exit filter the profile asks for: with Unique IP, whose exit carries the
// exit class itself, no class and no carrier.
func deviceExitFilter(performanceProfile *PerformanceProfile) connect.ExitFilter {
	if performanceProfile == nil {
		return connect.ExitFilter{}
	}
	exitFilter := connect.ExitFilter{Strict: performanceProfile.StrictLocation}
	if performanceProfile.UniqueIp {
		return exitFilter
	}
	exitFilter.Carrier = performanceProfile.CarrierId
	if performanceProfile.ResidentialOnly {
		exitFilter.ExitClass = connect.ExitClassResidential
	}
	return exitFilter
}

// The window size limit the device's multi client takes now (deviceWindowSizeLimit).
// Requires preferenceMutationLock, not stateLock, as
// publicH3WindowSizeLimitWithLock does.
func (self *DeviceLocal) windowSizeLimitWithLock() int {
	carrierLimit := self.publicH3WindowSizeLimitWithLock()
	self.stateLock.Lock()
	performanceProfile := self.performanceProfile
	self.stateLock.Unlock()
	return deviceWindowSizeLimit(carrierLimit, performanceProfile)
}

// The exit filter status and its listeners. The status follows one filter of
// one connection at a time (generation): an observation of another is dropped.
// Unique IP's status, which outlives a connection, stands over it.
// Safe for concurrent use; listeners are called with no lock held.
type deviceLocalExitFilterStatus struct {
	stateLock  sync.Mutex
	generation uint64
	filter     connect.ExitFilter
	// the latest answer's facts
	upgradeRequired bool
	carrierIgnored  bool
	noProviders     bool
	// the filter's status, and Unique IP's (setUniqueStatus)
	filterStatus string
	uniqueStatus string
	// what GetExitFilterStatus reports: Unique IP's status, else the filter's
	status    string
	listeners *connect.CallbackList[ExitFilterStatusChangeListener]
}

func newDeviceLocalExitFilterStatus() *deviceLocalExitFilterStatus {
	return &deviceLocalExitFilterStatus{
		listeners: connect.NewCallbackList[ExitFilterStatusChangeListener](),
	}
}

// Starts over at none for a new filter or a new connection, and returns the
// generation its observations carry.
func (self *deviceLocalExitFilterStatus) reset(filter connect.ExitFilter) (generation uint64, notify func()) {
	self.stateLock.Lock()
	self.generation += 1
	generation = self.generation
	self.filter = filter
	self.upgradeRequired = false
	self.carrierIgnored = false
	self.noProviders = false
	notify = self.setStatusWithLock(ExitFilterStatusNone)
	self.stateLock.Unlock()
	return generation, notify
}

// Takes one answer of a connection's discovery. connected reports whether the
// window holds an exit, which an empty discovery does not take away.
func (self *deviceLocalExitFilterStatus) observe(
	generation uint64,
	observation connect.ExitFilterObservation,
	connected func() bool,
) {
	// read before the lock: connected takes the device's state lock, which is
	// taken before this one where both are held (reset)
	windowConnected := false
	if observation.NoProviders && connected != nil &&
		(observation.Filter.ExitClass == connect.ExitClassResidential || observation.Filter.Strict) {
		windowConnected = connected()
	}
	var notify func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if generation != self.generation || observation.Filter != self.filter {
			return
		}
		self.upgradeRequired = observation.UpgradeRequired
		self.carrierIgnored = observation.CarrierIgnored
		self.noProviders = observation.NoProviders
		status := ExitFilterStatusNone
		switch {
		case self.upgradeRequired:
			status = ExitFilterStatusUpgradeRequired
		case self.carrierIgnored:
			status = ExitFilterStatusCarrierUnsupported
		case self.noProviders && self.filter.ExitClass == connect.ExitClassResidential && !windowConnected:
			status = ExitFilterStatusNoResidentialSupply
		case self.noProviders && self.filter.Strict && !windowConnected:
			status = ExitFilterStatusNoLocationSupply
		}
		notify = self.setStatusWithLock(status)
	}()
	if notify != nil {
		notify()
	}
}

// Sets Unique IP's status, ExitFilterStatusNone for none. Returns the
// listeners' notification when the reported status changed, to run with no
// lock held.
func (self *deviceLocalExitFilterStatus) setUniqueStatus(uniqueStatus string) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.uniqueStatus = uniqueStatus
	return self.setStatusWithLock(self.filterStatus)
}

// Sets the filter's status. Must be called with stateLock. Returns the
// listeners' notification when the reported status changed, to run once the
// lock is released.
func (self *deviceLocalExitFilterStatus) setStatusWithLock(filterStatus string) func() {
	self.filterStatus = filterStatus
	status := filterStatus
	if self.uniqueStatus != ExitFilterStatusNone {
		status = self.uniqueStatus
	}
	if self.status == status {
		return nil
	}
	self.status = status
	listeners := self.listeners.Get()
	return func() {
		// the status as it stands when the listeners hear of it, so the last
		// to run tells the current one whatever order they run in
		status := self.get()
		for _, listener := range listeners {
			connect.HandleError(func() {
				listener.ExitFilterStatusChanged(status)
			})
		}
	}
}

func (self *deviceLocalExitFilterStatus) get() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.status
}

// GetExitFilterStatus is what the server said about the exit filter of the
// connection: one of the ExitFilterStatus values, ExitFilterStatusNone with no
// filter, no connection, or nothing to say.
func (self *DeviceLocal) GetExitFilterStatus() string {
	if self.exitFilterStatus == nil {
		return ExitFilterStatusNone
	}
	return self.exitFilterStatus.get()
}

func (self *DeviceLocal) AddExitFilterStatusChangeListener(listener ExitFilterStatusChangeListener) Sub {
	if self.exitFilterStatus == nil {
		return newSub(func() {})
	}
	listeners := self.exitFilterStatus.listeners
	callbackId := listeners.Add(listener)
	return newSub(func() {
		listeners.Remove(callbackId)
	})
}

// Whether the connection's window holds an exit now.
func (self *DeviceLocal) windowHasActiveProvider() bool {
	monitor := self.windowMonitor()
	if monitor == nil {
		return false
	}
	for _, providerEvent := range windowMonitorProviderEvents(monitor) {
		if providerEvent != nil && providerEvent.State.IsActive() {
			return true
		}
	}
	return false
}

// Puts the profile's exit filter on a new connection's generator and observes
// it for the status, starting the status over. Called as the generator is
// built, with stateLock held; returns the status notification to run once
// every lock is released.
func (self *DeviceLocal) applyExitFilterToGeneratorWithLock(apiGenerator *connect.ApiMultiClientGenerator) func() {
	if self.exitFilterStatus == nil {
		return nil
	}
	exitFilter := deviceExitFilter(self.performanceProfile)
	generation, notify := self.exitFilterStatus.reset(exitFilter)
	apiGenerator.SetExitFilter(exitFilter)
	exitFilterStatus := self.exitFilterStatus
	apiGenerator.SetExitFilterObserver(func(observation connect.ExitFilterObservation) {
		exitFilterStatus.observe(generation, observation, self.windowHasActiveProvider)
	})
	return notify
}

// Applies a changed profile's exit filter to the live connection: the
// generator asks with it from its next request, the window replaces its exits
// so it holds only exits the filter admits, and the status starts over. A
// change of the opt-out of nearby locations alone replaces only the exits
// outside the chosen location. Called with no lock held.
func (self *DeviceLocal) applyExitFilter(
	apiGenerator *connect.ApiMultiClientGenerator,
	multiClient *connect.RemoteUserNatMultiClient,
	exitFilter connect.ExitFilter,
) {
	if apiGenerator == nil || self.exitFilterStatus == nil {
		return
	}
	previousExitFilter := apiGenerator.ExitFilter()
	if previousExitFilter == exitFilter {
		return
	}
	generation, notify := self.exitFilterStatus.reset(exitFilter)
	apiGenerator.SetExitFilter(exitFilter)
	exitFilterStatus := self.exitFilterStatus
	apiGenerator.SetExitFilterObserver(func(observation connect.ExitFilterObservation) {
		exitFilterStatus.observe(generation, observation, self.windowHasActiveProvider)
	})
	if notify != nil {
		notify()
	}
	if multiClient == nil {
		return
	}
	previousExitFilter.Strict = exitFilter.Strict
	if previousExitFilter == exitFilter {
		multiClient.SyncStrictLocation()
	} else {
		multiClient.SyncExitFilter()
	}
}
