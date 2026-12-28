//go:build !sidecar_page

package sdk

// provider_speed_rules.go -- when a tested provider is slow or does not work,
// and which goes first. One set of rules for the Advanced editor's "Remove
// slow and legacy providers" (provider_speed_check.go, which tells them in
// full) and for Optimize (device_optimize.go). Optimize runs in the device's
// process, on iOS the packet tunnel, whose build leaves the view controllers
// out, so the rules live here.

import (
	"math"
	"slices"
)

// Slow: a latency over this many times the median latency, or a speed under
// this fraction of the median speed.
const (
	speedCheckSlowLatencyFactor = 2.0
	speedCheckSlowSpeedFactor   = 0.5
)

// What the rules read of one provider's test.
type providerSpeedMeasure struct {
	// a ProviderSpeedState* value
	state         string
	hasLatency    bool
	latencyMillis float64
	hasSpeed      bool
	// the test's download when testedSpeed, else the goodput it carried
	speedBytesPerSecond int64
	testedSpeed         bool
	// it does not serve the speed test
	legacy bool
}

// The medians the rules compare with, and whether any provider has the test's
// download, which decides whose speeds compare (speedJudged).
type providerSpeedMedians struct {
	latencyMillis       float64
	speedBytesPerSecond float64
	anyTested           bool
}

func providerSpeedMeasureMedians(measures []providerSpeedMeasure) providerSpeedMedians {
	medians := providerSpeedMedians{
		anyTested: slices.ContainsFunc(measures, func(measure providerSpeedMeasure) bool {
			return measure.testedSpeed
		}),
	}
	latencies := []float64{}
	speeds := []float64{}
	for _, measure := range measures {
		if measure.hasLatency {
			latencies = append(latencies, measure.latencyMillis)
		}
		if measure.speedJudged(medians) {
			speeds = append(speeds, float64(measure.speedBytesPerSecond))
		}
	}
	medians.latencyMillis = median(latencies)
	medians.speedBytesPerSecond = median(speeds)
	return medians
}

// Whether its speed compares with the rest: once any provider has the test's
// download, only downloads do.
func (self providerSpeedMeasure) speedJudged(medians providerSpeedMedians) bool {
	return self.hasSpeed && (self.testedSpeed || !medians.anyTested)
}

// Whether its test is done with no download speed and it is not legacy: the
// download was cut off, measured too little, or timed out after it connected.
func (self providerSpeedMeasure) zeroSpeed() bool {
	return self.state == ProviderSpeedStateDone && !self.testedSpeed && !self.legacy
}

// Whether it does not work: it answered no ping, or its test is done with no
// download speed.
func (self providerSpeedMeasure) notWorking() bool {
	return self.state == ProviderSpeedStateNoAnswer || self.zeroSpeed()
}

// Whether it is slow: it does not work, or it is slower than the rest by a
// factor. A legacy provider is not slow.
func (self providerSpeedMeasure) slow(medians providerSpeedMedians, slowLatencyFactor float64, slowSpeedFactor float64) bool {
	return !self.legacy && (self.notWorking() ||
		(self.hasLatency && slowLatencyFactor*medians.latencyMillis < self.latencyMillis) ||
		(self.speedJudged(medians) && float64(self.speedBytesPerSecond) < slowSpeedFactor*medians.speedBytesPerSecond))
}

// How far past the rules it is, the most first to go: no answer, then legacy
// and no speed, then the latency over its median, or the speed under its
// median.
func (self providerSpeedMeasure) slowness(medians providerSpeedMedians) float64 {
	switch {
	case self.state == ProviderSpeedStateNoAnswer:
		return math.Inf(1)
	case self.legacy, self.zeroSpeed():
		return math.MaxFloat64
	}
	value := 0.0
	if self.hasLatency && 0 < medians.latencyMillis {
		value = max(value, self.latencyMillis/medians.latencyMillis)
	}
	if self.speedJudged(medians) && 0 < self.speedBytesPerSecond {
		value = max(value, medians.speedBytesPerSecond/float64(self.speedBytesPerSecond))
	}
	return value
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
