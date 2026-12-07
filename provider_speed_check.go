//go:build !ios_extension

package sdk

// The Advanced editor's speed check (owner, 2026-12-07): "Test connected
// providers" measures each connected provider, and "Remove slow providers"
// disconnects the ones slow compared with the rest. The rules live here so
// every app shows the same rows and removes the same providers:
//
//   - A test is one pass of the device's measurement
//     (Device.TestConnectedProviders): timed pings through each exit, whose
//     median round trip is the provider's latency. The view controller starts
//     it and reads the device's exits until the pass's results arrive
//     (Exit.Test*), so a remote device needs no more than the exits it reads.
//   - A provider's speed is the test's download through its exit
//     (Exit.TestSpeedBytesPerSecond, device_local_speed_download.go); when
//     the download did not measure, what connect measured it carrying lately
//     (Exit.GoodputBytesPerSecond), and a provider that carried nothing has
//     no speed to show.
//   - Slow is relative to the set: a latency over SlowLatencyFactor (2) times
//     the median latency, or a speed under SlowSpeedFactor (0.5) times the
//     median speed. A provider with neither measured is never slow. Once any
//     provider has a download, only downloads compare: goodput measures what
//     an exit carried, not what it can, so a provider whose download did not
//     measure is judged by its latency alone.
//   - Removing keeps at least the connection's fewest providers: Web and
//     Streaming's minimum window, else the default fewest (2). The slowest go
//     first: the furthest above the latency median, then the furthest under
//     the speed median.
//
// Rows show where a provider is, never its carrier, address or network.

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// fires when the speed check starts, completes, or removes providers. Signal
// only: re-read GetRunning and GetResults. Called with no lock held.
type ProviderSpeedCheckListener interface {
	ProviderSpeedCheckChanged()
}

// One provider's row.
type ProviderSpeedResult struct {
	// the provider, as the provider list shows it
	ClientId *Id
	// where it is, as the provider list shows it; empty when unknown
	Country     string
	CountryCode string
	Region      string
	City        string
	// the median round trip of the test's pings, in milliseconds
	HasLatency    bool
	LatencyMillis float64
	// what it carried lately, in bytes per second
	HasSpeed            bool
	SpeedBytesPerSecond int64
	// slow compared with the rest: RemoveSlowProviders removes it
	Slow bool

	// whether the speed is the test's download rather than goodput
	testedSpeed bool
}

type ProviderSpeedResultList struct {
	exportedList[*ProviderSpeedResult]
}

func NewProviderSpeedResultList() *ProviderSpeedResultList {
	return &ProviderSpeedResultList{
		exportedList: *newExportedList[*ProviderSpeedResult](),
	}
}

type providerSpeedCheckSettings struct {
	// How often a running test reads the device's exits for its results. Half
	// a second shows the rows promptly at a small cost. Non-positive reads
	// every 100 ms.
	PollInterval time.Duration
	// The longest a test waits for the device's pass: past the device's own
	// bound on a pass (deviceSpeedCheckSettings.PassTimeout, two minutes), so
	// the device ends a pass before the view controller gives up on it.
	// Non-positive waits until the view controller closes.
	Timeout time.Duration
	// Slow: a latency over this many times the median latency.
	SlowLatencyFactor float64
	// Slow: a speed under this fraction of the median speed.
	SlowSpeedFactor float64
}

func defaultProviderSpeedCheckSettings() *providerSpeedCheckSettings {
	return &providerSpeedCheckSettings{
		PollInterval:      500 * time.Millisecond,
		Timeout:           135 * time.Second,
		SlowLatencyFactor: 2,
		SlowSpeedFactor:   0.5,
	}
}

// What the speed check reads of a device and asks of it. DeviceLocal and
// DeviceRemote both have it.
type providerSpeedCheckDevice interface {
	TestConnectedProviders() int32
	GetExits() *ExitList
	GetConnectedProviderLocations() *ConnectedProviderLocationList
	GetPerformanceProfile() *PerformanceProfile
	RemoveConnectedProvider(clientId *Id)
}

// The Advanced editor's speed check. Safe for concurrent use.
type ProviderSpeedCheckViewController struct {
	ctx      context.Context
	cancel   context.CancelFunc
	device   providerSpeedCheckDevice
	settings *providerSpeedCheckSettings

	stateLock sync.Mutex
	running   bool
	// whether a test has completed, and its rows
	tested  bool
	results []*ProviderSpeedResult

	listeners *connect.CallbackList[ProviderSpeedCheckListener]
}

func newProviderSpeedCheckViewController(
	ctx context.Context,
	device Device,
	settings *providerSpeedCheckSettings,
) *ProviderSpeedCheckViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	speedCheckDevice, _ := device.(providerSpeedCheckDevice)
	return &ProviderSpeedCheckViewController{
		ctx:       cancelCtx,
		cancel:    cancel,
		device:    speedCheckDevice,
		settings:  settings,
		listeners: connect.NewCallbackList[ProviderSpeedCheckListener](),
	}
}

func (self *ProviderSpeedCheckViewController) Start() {}

func (self *ProviderSpeedCheckViewController) Stop() {}

func (self *ProviderSpeedCheckViewController) Close() {
	self.cancel()
}

func (self *ProviderSpeedCheckViewController) AddListener(listener ProviderSpeedCheckListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

func (self *ProviderSpeedCheckViewController) changed() {
	for _, listener := range self.listeners.Get() {
		connect.HandleError(listener.ProviderSpeedCheckChanged)
	}
}

// Whether a test is running: the button reads "Testing…".
func (self *ProviderSpeedCheckViewController) GetRunning() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.running
}

// Whether a test has completed: before one the table shows "Run a test to see
// each provider here."
func (self *ProviderSpeedCheckViewController) GetTested() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.tested
}

// The last test's rows, in the provider list's order.
func (self *ProviderSpeedCheckViewController) GetResults() *ProviderSpeedResultList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	results := NewProviderSpeedResultList()
	for _, result := range self.results {
		cloned := *result
		cloned.ClientId = cloneId(result.ClientId)
		results.Add(&cloned)
	}
	return results
}

// Whether any row is slow: "Remove slow providers" has something to do.
func (self *ProviderSpeedCheckViewController) GetHasSlowProviders() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.ContainsFunc(self.results, func(result *ProviderSpeedResult) bool {
		return result.Slow
	})
}

// Starts a test, unless one runs: the "Test connected providers" button. With
// no connection it completes at once with no rows.
func (self *ProviderSpeedCheckViewController) TestConnectedProviders() {
	if self.device == nil {
		return
	}
	// the exits as they read before the pass: its results are newer
	var baselineMillis int64
	for _, exit := range self.device.GetExits().getAll() {
		if exit != nil {
			baselineMillis = max(baselineMillis, exit.TestedMillis)
		}
	}
	started := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.running || self.ctx.Err() != nil {
			return false
		}
		self.running = true
		return true
	}()
	if !started {
		return
	}
	self.changed()
	if self.device.TestConnectedProviders() == 0 {
		// nothing to measure: a completed test with no rows
		self.complete([]*Exit{}, baselineMillis)
		return
	}
	go connect.HandleError(func() {
		self.poll(baselineMillis)
	}, func() {
		self.complete(nil, baselineMillis)
	})
}

// Reads the exits until the pass's results arrive, the test times out or the
// view controller closes.
func (self *ProviderSpeedCheckViewController) poll(baselineMillis int64) {
	pollInterval := self.settings.PollInterval
	if pollInterval <= 0 {
		pollInterval = 100 * time.Millisecond
	}
	var timeout <-chan time.Time
	if 0 < self.settings.Timeout {
		timeout = time.After(self.settings.Timeout)
	}
	for {
		select {
		case <-self.ctx.Done():
			self.complete(nil, baselineMillis)
			return
		case <-timeout:
			self.complete(self.device.GetExits().getAll(), baselineMillis)
			return
		case <-time.After(pollInterval):
		}
		exits := self.device.GetExits().getAll()
		if slices.ContainsFunc(exits, func(exit *Exit) bool {
			return exit != nil && baselineMillis < exit.TestedMillis
		}) {
			self.complete(exits, baselineMillis)
			return
		}
	}
}

func (self *ProviderSpeedCheckViewController) complete(exits []*Exit, baselineMillis int64) {
	var results []*ProviderSpeedResult
	if exits != nil {
		results = providerSpeedResults(
			exits,
			baselineMillis,
			self.device.GetConnectedProviderLocations().getAll(),
			self.settings,
		)
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.running = false
		if exits != nil {
			self.tested = true
			self.results = results
		}
	}()
	self.changed()
}

// Disconnects the slow providers, the slowest first, keeping at least the
// connection's fewest providers, and returns how many it removed. The rows of
// the removed providers go.
func (self *ProviderSpeedCheckViewController) RemoveSlowProviders() int32 {
	if self.device == nil {
		return 0
	}
	minKeep := speedCheckMinKeep(self.device.GetPerformanceProfile())
	removeClientIds := func() []*Id {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		removeClientIds := slowProvidersToRemove(self.results, minKeep, self.settings)
		self.results = slices.DeleteFunc(self.results, func(result *ProviderSpeedResult) bool {
			return slices.ContainsFunc(removeClientIds, func(clientId *Id) bool {
				return clientId.Cmp(result.ClientId) == 0
			})
		})
		return removeClientIds
	}()
	for _, clientId := range removeClientIds {
		self.device.RemoveConnectedProvider(clientId)
	}
	if 0 < len(removeClientIds) {
		self.changed()
	}
	return int32(len(removeClientIds))
}

// The fewest providers a removal keeps: Web and Streaming's minimum window,
// else the default fewest.
func speedCheckMinKeep(performanceProfile *PerformanceProfile) int {
	if performanceProfile != nil && performanceProfile.WindowSize != nil {
		switch performanceProfile.WindowType {
		case WindowTypeQuality, WindowTypeSpeed:
			return max(1, performanceProfile.WindowSize.WindowSizeMin)
		}
	}
	return defaultAdvancedProviderSettingsSettings().DefaultMinProviders
}

// One row per provider, in the provider list's order, the providers the list
// does not hold after it: its latency when the pass newer than baselineMillis
// answered a ping of it, its speed when it carried traffic, and slow by the
// rule (see the file comment).
func providerSpeedResults(
	exits []*Exit,
	baselineMillis int64,
	locations []*ConnectedProviderLocation,
	settings *providerSpeedCheckSettings,
) []*ProviderSpeedResult {
	byProvider := map[connect.Id]*ProviderSpeedResult{}
	order := []connect.Id{}
	for _, exit := range exits {
		if exit == nil || exit.ProviderClientId == nil {
			continue
		}
		providerId := exit.ProviderClientId.toConnectId()
		result, ok := byProvider[providerId]
		if !ok {
			result = &ProviderSpeedResult{ClientId: cloneId(exit.ProviderClientId)}
			byProvider[providerId] = result
			order = append(order, providerId)
		}
		// one provider can hold an exit in more than one window
		if baselineMillis < exit.TestedMillis && 0 < exit.TestSampleCount &&
			(!result.HasLatency || exit.TestLatencyMillis < result.LatencyMillis) {
			result.HasLatency = true
			result.LatencyMillis = exit.TestLatencyMillis
		}
		if baselineMillis < exit.TestedMillis && 0 < exit.TestSpeedBytesPerSecond {
			// the test's download, over any goodput
			if !result.testedSpeed {
				result.SpeedBytesPerSecond = 0
			}
			result.testedSpeed = true
			result.HasSpeed = true
			result.SpeedBytesPerSecond = max(result.SpeedBytesPerSecond, exit.TestSpeedBytesPerSecond)
		} else if !result.testedSpeed && 0 < exit.GoodputBytesPerSecond {
			result.HasSpeed = true
			result.SpeedBytesPerSecond += exit.GoodputBytesPerSecond
		}
	}

	// the provider list's order, then the rest as the exits gave them
	listOrder := map[connect.Id]int{}
	for i, location := range locations {
		if location == nil || location.ClientId == nil {
			continue
		}
		providerId := location.ClientId.toConnectId()
		listOrder[providerId] = i
		if result, ok := byProvider[providerId]; ok {
			result.Country = location.Country
			result.CountryCode = location.CountryCode
			result.Region = location.Region
			result.City = location.City
		}
	}
	slices.SortStableFunc(order, func(a connect.Id, b connect.Id) int {
		aIndex, aListed := listOrder[a]
		bIndex, bListed := listOrder[b]
		switch {
		case aListed && bListed:
			return aIndex - bIndex
		case aListed:
			return -1
		case bListed:
			return 1
		default:
			return 0
		}
	})

	results := make([]*ProviderSpeedResult, 0, len(order))
	for _, providerId := range order {
		results = append(results, byProvider[providerId])
	}
	medianLatency, medianSpeed, anyTested := providerSpeedMedians(results)
	for _, result := range results {
		result.Slow = (result.HasLatency && settings.SlowLatencyFactor*medianLatency < result.LatencyMillis) ||
			(speedJudged(result, anyTested) && float64(result.SpeedBytesPerSecond) < settings.SlowSpeedFactor*medianSpeed)
	}
	return results
}

// The median latency and the median speed of the rows, and whether any row
// has the test's download, which decides whose speeds compare (speedJudged).
func providerSpeedMedians(results []*ProviderSpeedResult) (medianLatency float64, medianSpeed float64, anyTested bool) {
	anyTested = slices.ContainsFunc(results, func(result *ProviderSpeedResult) bool {
		return result.testedSpeed
	})
	latencies := []float64{}
	speeds := []float64{}
	for _, result := range results {
		if result.HasLatency {
			latencies = append(latencies, result.LatencyMillis)
		}
		if speedJudged(result, anyTested) {
			speeds = append(speeds, float64(result.SpeedBytesPerSecond))
		}
	}
	return median(latencies), median(speeds), anyTested
}

// Whether the row's speed compares with the rest: once any row has the test's
// download, only downloads do.
func speedJudged(result *ProviderSpeedResult, anyTested bool) bool {
	return result.HasSpeed && (result.testedSpeed || !anyTested)
}

// The slow providers to remove, the slowest first, leaving at least minKeep of
// the rows.
func slowProvidersToRemove(results []*ProviderSpeedResult, minKeep int, settings *providerSpeedCheckSettings) []*Id {
	slow := []*ProviderSpeedResult{}
	for _, result := range results {
		if result.Slow {
			slow = append(slow, result)
		}
	}
	medianLatency, medianSpeed, anyTested := providerSpeedMedians(results)
	// how far past the rule a row is: the latency over its median, else the
	// speed under its median
	slowness := func(result *ProviderSpeedResult) float64 {
		value := 0.0
		if result.HasLatency && 0 < medianLatency {
			value = max(value, result.LatencyMillis/medianLatency)
		}
		if speedJudged(result, anyTested) && 0 < result.SpeedBytesPerSecond {
			value = max(value, medianSpeed/float64(result.SpeedBytesPerSecond))
		}
		return value
	}
	slices.SortStableFunc(slow, func(a *ProviderSpeedResult, b *ProviderSpeedResult) int {
		aSlowness, bSlowness := slowness(a), slowness(b)
		switch {
		case bSlowness < aSlowness:
			return -1
		case aSlowness < bSlowness:
			return 1
		default:
			return 0
		}
	})
	removeCount := min(len(slow), max(0, len(results)-max(1, minKeep)))
	clientIds := make([]*Id, 0, removeCount)
	for _, result := range slow[:removeCount] {
		clientIds = append(clientIds, cloneId(result.ClientId))
	}
	return clientIds
}

// The median of values, 0 for none.
func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}
