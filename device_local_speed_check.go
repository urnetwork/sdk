package sdk

// device_local_speed_check.go -- the device side of the Advanced editor's
// speed check (provider_speed_check.go): one pass at a time, run in the
// background, of the multi client's latency measurement of every exit
// (connect RemoteUserNatMultiClient.MeasureExits), then a download through
// each exit in turn (device_local_speed_download.go). Its results are kept by
// provider with the time the pass completed and reported on each exit of
// GetExits (Exit.Test*). The speed check view controller starts a pass and
// reads the exits until it completes, so a remote device needs only the start
// call and the exits it already reads.

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

type deviceSpeedCheckSettings struct {
	// The longest one pass may run. The latency of a full window, measured
	// four exits at a time, takes seconds; each download at most
	// speedDownloadSettings.Timeout, one exit at a time. Two minutes covers a
	// window of a dozen exits. Non-positive bounds it by the device's lifetime
	// only.
	PassTimeout time.Duration
	// The latency measurement of each exit (connect.DefaultExitMeasureSettings).
	ExitMeasureSettings *connect.ExitMeasureSettings
	// The download through each exit (defaultSpeedDownloadSettings).
	DownloadSettings *speedDownloadSettings
}

func defaultDeviceSpeedCheckSettings() *deviceSpeedCheckSettings {
	return &deviceSpeedCheckSettings{
		PassTimeout:         120 * time.Second,
		ExitMeasureSettings: connect.DefaultExitMeasureSettings(),
		DownloadSettings:    defaultSpeedDownloadSettings(),
	}
}

// The passes of one device and the last one's results. Safe for concurrent
// use.
type deviceSpeedCheck struct {
	settings *deviceSpeedCheckSettings

	stateLock sync.Mutex
	running   bool
	// the last completed pass's measurements by provider client id, its
	// download speeds in bytes per second, and the time it completed
	measurements map[connect.Id]*connect.ExitMeasurement
	speeds       map[connect.Id]float64
	measuredTime time.Time
}

func newDeviceSpeedCheck(settings *deviceSpeedCheckSettings) *deviceSpeedCheck {
	return &deviceSpeedCheck{
		settings:     settings,
		measurements: map[connect.Id]*connect.ExitMeasurement{},
		speeds:       map[connect.Id]float64{},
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

// Keeps a pass's measurements and download speeds, replacing the last pass's.
func (self *deviceSpeedCheck) finish(measurements []*connect.ExitMeasurement, speeds map[connect.Id]float64, measuredTime time.Time) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.running = false
	self.measurements = map[connect.Id]*connect.ExitMeasurement{}
	for _, measurement := range measurements {
		if measurement != nil {
			self.measurements[measurement.ProviderClientId] = measurement
		}
	}
	self.speeds = map[connect.Id]float64{}
	for providerClientId, speed := range speeds {
		self.speeds[providerClientId] = speed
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
		exit.TestSpeedBytesPerSecond = int64(self.speeds[exit.ProviderClientId.toConnectId()])
	}
}

// Downloads through each measured exit in turn and returns the speeds by
// provider client id, in bytes per second. An exit with no provider to pin, or
// that answered no ping, is skipped, and one whose download fails has no
// speed. pin is connect RemoteUserNatMultiClient.PinDestinationExit; now is
// the clock.
func speedDownloadExits(
	ctx context.Context,
	measurements []*connect.ExitMeasurement,
	pin func(destination netip.Addr, providerClientId connect.Id) func(),
	dial func(ctx context.Context, address string) (net.Conn, error),
	settings *speedDownloadSettings,
	now func() time.Time,
	log connect.Logger,
) map[connect.Id]float64 {
	speeds := map[connect.Id]float64{}
	for i, measurement := range measurements {
		address, ok := speedDownloadAddress(i)
		if !ok || ctx.Err() != nil {
			break
		}
		if measurement == nil || measurement.ProviderClientId == (connect.Id{}) || measurement.SampleCount == 0 {
			continue
		}
		providerClientId := measurement.ProviderClientId
		pinExit := func(address netip.Addr) func() {
			return pin(address, providerClientId)
		}
		speed, err := speedDownload(ctx, pinExit, dial, address, settings, now)
		if err != nil {
			if log != nil && log.V(1).Enabled() {
				log.Infof("[speed]download provider=%s err=%v\n", providerClientId, err)
			}
			continue
		}
		speeds[providerClientId] = speed
	}
	return speeds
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
		speeds := map[connect.Id]float64{}
		if settings.DownloadSettings != nil {
			sockets := self.newSpeedDownloadSockets()
			speeds = speedDownloadExits(ctx, measurements, multi.PinDestinationExit, sockets.dial, settings.DownloadSettings, time.Now, self.log)
			sockets.close()
		}
		self.speedCheck.finish(measurements, speeds, time.Now())
	}, func(err error) {
		// a pass that panicked is over, with no results
		self.speedCheck.finish(nil, nil, time.Time{})
	})
	return exitCount
}
