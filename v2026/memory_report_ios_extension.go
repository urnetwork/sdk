//go:build ios_extension && !android

// The network extension's memory report (memory_report.go) and the memory
// brake's state, in the reduced ios_extension binding only: neither the app's
// binding, Android's nor the c abi carries them.
package sdk

import (
	"context"
	"runtime"
	"runtime/debug"

	"github.com/urnetwork/connect/v2026"
)

// What only the extension's host knows for its memory report: its app
// version, the os version and device model, the kinds of interface its
// network path uses, why its last tunnel stop was asked for, and the kernel's
// footprint readings (TASK_VM_INFO phys_footprint, the ledger's lifetime peak
// and the limit remaining, -1 each when unavailable).
type ExtensionMemoryReportHost interface {
	// One JSON object: app_version, os_version, device_model, network,
	// last_stop_reason (strings), footprint_bytes, kernel_peak_bytes,
	// limit_remaining_bytes (integers). Called from the report's goroutine and
	// the host's own, at each write: it must be cheap, and must not call back
	// into the sdk.
	MemoryReportHostJson() string
}

// StartExtensionMemoryReport starts this process's memory report: from now
// on the files memory-report.json and memory-report.txt in this process's log
// directory (GetLogDir) hold it, written every minute, at each transition of
// the memory brake, at the host's lifecycle events
// (RecordExtensionMemorySample's tunnel-started, tunnel-stopped,
// network-changed and deinit), when the host asks (WriteExtensionMemoryReport)
// and before the device uploads the logs. The previous process's report is
// kept as memory-report-previous.json; when it ended while running within its
// first 10 s, this process is a repeat start: a [memory] event=repeat-start
// line says so, and the startup trace's census is unconditional. Call once
// per process, after SetLogDirForProcess and SetExtensionStartupTraceHost;
// later calls do nothing. host may be nil.
func StartExtensionMemoryReport(host ExtensionMemoryReportHost) {
	dir := GetLogDir()
	if dir == "" {
		return
	}
	settings := defaultMemoryReportSettings()
	if runtime.GOOS != "ios" {
		// macOS reports no packet tunnel limit
		settings.FootprintLimitByteCount = 0
	}
	var hostJson func() string
	if host != nil {
		hostJson = host.MemoryReportHostJson
	}
	reporter := newExtensionMemoryReporter(settings, dir, hostJson, connect.DefaultLogger())
	if !activeExtensionMemoryReporter.CompareAndSwap(nil, reporter) {
		return
	}
	noteMemoryReportRepeatStart(reporter.takePrevious(), processStartupTracer())
	reporter.write("process-start", false)
	go connect.HandleError(func() {
		// for the process's life
		reporter.run(context.Background())
	})
}

// SetExtensionMemoryReportDevice names the device of the tunnel session the
// memory report describes: its profile, ledgers, brake and windows. Each new
// device starts a session, whose peak starts again, and logs its profile as a
// [memory] line. Call when the session's device is built. The report holds
// the device weakly, never keeping a closed one's memory: a session whose
// device is gone reads as stopped until the next one.
func SetExtensionMemoryReportDevice(device *DeviceLocal) {
	reporter := activeExtensionMemoryReporter.Load()
	if reporter == nil || device == nil {
		return
	}
	session, changed := reporter.setDevice(reporter.now(), device)
	if !changed {
		return
	}
	reporter.log.Infof("%s\n", memoryReportProfileLine(session, reporter.readDevice(device).Profile, debug.SetMemoryLimit(-1)))
}

// WriteExtensionMemoryReport writes the memory report now, for event: the
// host asks before the app reads the logs (its flush).
func WriteExtensionMemoryReport(event string) {
	writeExtensionMemoryReport(event)
}

// ExtensionMemoryReportJson returns the memory report now as one JSON
// object, without writing it; "" before StartExtensionMemoryReport.
func ExtensionMemoryReportJson() string {
	reporter := activeExtensionMemoryReporter.Load()
	if reporter == nil {
		return ""
	}
	return reporter.reportJson("query")
}

// MemoryBrakeJson returns the device's memory brake as one JSON object (as
// the Android binding's): its state, thresholds, the transfer root's total now
// and in full, its counts and its last 64 transitions, oldest first.
func (self *DeviceLocal) MemoryBrakeJson() string {
	return self.memoryBrakeJson()
}

// MemoryBrakeState returns the brake's state now, one atomic read: released,
// engaged, restoring, or off for a device without a brake.
func (self *DeviceLocal) MemoryBrakeState() string {
	return self.memoryBrake.stateName()
}
