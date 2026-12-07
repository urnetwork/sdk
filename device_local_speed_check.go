package sdk

// device_local_speed_check.go -- the device side of the Advanced editor's
// speed check (provider_speed_check.go): one pass at a time of the multi
// client's exit measurement (connect RemoteUserNatMultiClient.MeasureExits),
// run in the background, its results kept by provider with the time the pass
// completed and reported on each exit of GetExits (Exit.Test*). The speed
// check view controller starts a pass and reads the exits until it completes,
// so a remote device needs only the start call and the exits it already reads.

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

type deviceSpeedCheckSettings struct {
	// The longest one pass may run. A full window measured four at a time,
	// five pings each of at most 5s, ends well inside a minute. Non-positive
	// bounds it by the device's lifetime only.
	PassTimeout time.Duration
	// The measurement of each exit (connect.DefaultExitMeasureSettings).
	ExitMeasureSettings *connect.ExitMeasureSettings
}

func defaultDeviceSpeedCheckSettings() *deviceSpeedCheckSettings {
	return &deviceSpeedCheckSettings{
		PassTimeout:         60 * time.Second,
		ExitMeasureSettings: connect.DefaultExitMeasureSettings(),
	}
}

// The passes of one device and the last one's results. Safe for concurrent
// use.
type deviceSpeedCheck struct {
	settings *deviceSpeedCheckSettings

	stateLock sync.Mutex
	running   bool
	// the last completed pass's measurements by provider client id, with the
	// time it completed
	measurements map[connect.Id]*connect.ExitMeasurement
	measuredTime time.Time
}

func newDeviceSpeedCheck(settings *deviceSpeedCheckSettings) *deviceSpeedCheck {
	return &deviceSpeedCheck{
		settings:     settings,
		measurements: map[connect.Id]*connect.ExitMeasurement{},
	}
}

// Claims the next pass; false while one runs.
func (self *deviceSpeedCheck) start() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.running {
		return false
	}
	self.running = true
	return true
}

// Keeps a pass's measurements, replacing the last pass's.
func (self *deviceSpeedCheck) finish(measurements []*connect.ExitMeasurement, measuredTime time.Time) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.running = false
	self.measurements = map[connect.Id]*connect.ExitMeasurement{}
	for _, measurement := range measurements {
		if measurement != nil {
			self.measurements[measurement.ProviderClientId] = measurement
		}
	}
	self.measuredTime = measuredTime
}

// Puts the last pass's measurement of each exit's provider on the exit.
func (self *deviceSpeedCheck) annotate(exits *ExitList) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.measuredTime.IsZero() {
		return
	}
	for _, exit := range exits.getAll() {
		if exit == nil || exit.ProviderClientId == nil {
			continue
		}
		measurement, ok := self.measurements[exit.ProviderClientId.toConnectId()]
		if !ok {
			continue
		}
		exit.TestedMillis = self.measuredTime.UnixMilli()
		exit.TestSampleCount = int32(measurement.SampleCount)
		exit.TestLostCount = int32(measurement.LostCount)
		exit.TestLatencyMillis = measurement.LatencyMillis
		exit.TestJitterMillis = measurement.JitterMillis
	}
}

// TestConnectedProviders starts one speed check pass over the connection's
// exits in the background and returns how many exits it measures: 0 while
// disconnected. While a pass runs it starts none and returns the exits that
// one measures. The pass's results arrive on GetExits (Exit.Test*), each
// exit's TestedMillis the time the pass completed.
func (self *DeviceLocal) TestConnectedProviders() int32 {
	multi, ok := self.multiClient()
	if !ok || self.speedCheck == nil {
		return 0
	}
	exitCount := int32(len(multi.Exits()))
	if exitCount == 0 || !self.speedCheck.start() {
		return exitCount
	}
	settings := self.speedCheck.settings
	go connect.HandleError(func() {
		ctx := self.ctx
		cancel := func() {}
		if 0 < settings.PassTimeout {
			ctx, cancel = context.WithTimeout(self.ctx, settings.PassTimeout)
		}
		defer cancel()
		measurements := multi.MeasureExits(ctx, settings.ExitMeasureSettings)
		self.speedCheck.finish(measurements, time.Now())
	}, func(err error) {
		// a pass that panicked is over, with no results
		self.speedCheck.finish(nil, time.Time{})
	})
	return exitCount
}
