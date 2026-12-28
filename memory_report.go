//go:build !sidecar_page

package sdk

// The network extension's memory report, for "send feedback with logs" (owner
// 2026-12-17: "please make it so that sending feedback with included logs
// gives you this info").
//
// The iOS packet tunnel was killed near a 50-MiB phys_footprint, and the owner
// checks each memory profile on a phone: that the device target sits within
// the Go soft limit, that the footprint's peak stays under the kill through
// storms, tunnel restarts and network switches, how often the footprint brake
// engaged, and that the quality window holds its exits. The glog lines say each
// of those somewhere, a sample at a time; the report says them in one place,
// with the peaks and when they were.
//
// The extension starts one reporter for its process
// (StartExtensionMemoryReport, memory_report_ios_extension.go) once its log
// directory is set. The reporter writes two files there: memory-report.json,
// the whole report, and memory-report.txt, a summary that answers the checks
// in order. It writes them every memoryReportSettings.Interval, at each
// transition of the brake, at the host's lifecycle events
// (memoryReportSettings.WriteEventNames) and before this process uploads the
// logs (DeviceLocal.UploadLogs) or the app reads them (the host's flush). Both
// are files of log_special_files.go, so either process's upload and the export
// carry them before the glog files. A process that is killed leaves its last
// report behind; the next one keeps it as memory-report-previous.json and says
// in its summary how that process ended.
//
// What it holds:
//   - the profile: the device target, the Go soft limit, the runtime reserve,
//     the dial ledger and the brake's thresholds
//   - the footprint: now, its peak this session (since the host set the
//     current device) and this process, each with its time, and the kernel's
//     lifetime peak and the limit remaining as the host reads them
//   - a timeline: one point per interval, the highest footprint sampled in it
//     (the brake samples 4 times a second) beside the Go total
//   - the Go runtime's totals (MemoryStats) and the device's ledger use
//   - the brake: its state, its engages, restore steps and releases this
//     process, and its last transitions
//   - the windows: their configured sizes and the exits in each
//   - the host's events (tunnel starts and stops, network changes, sleep,
//     pressure warnings), each counted with its last time and footprint
//   - the context: app, sdk and Go versions, the os version and device model,
//     uptimes, sessions, and the previous process
//
// Nothing in it names a person, an account, a peer or a destination: sizes,
// counts, times, version strings and the device model and os version, which
// the app sends the api already (its device spec). The host's strings are cut
// to plain characters and a bounded length, and the upload masks the files as
// it masks every file.
//
// Bounded: the timeline, the brake transitions and the event names are rings
// sized by the settings and allocated once, and a full report is tens of KiB,
// which a write streams to its file through a buffer of 4 KiB.
// The session's device is held weakly, so a closed device is never kept.
// A footprint sample, 4 times a second, costs a few atomic operations, and a
// lock only on a new peak.
//
// The reporter is safe for concurrent use. Its locks: writeLock orders whole
// writes and is taken first; stateLock guards the report's state and is held
// for no call out of the reporter. Neither is held while the reporter reads
// the device or the host.

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"github.com/urnetwork/connect"
)

// The report's files in the process's log directory. Not glog names, so log
// retention never removes them; log_special_files.go lists them by name.
const (
	memoryReportFileName         = "memory-report.json"
	memoryReportSummaryFileName  = "memory-report.txt"
	memoryReportPreviousFileName = "memory-report-previous.json"
)

// The report's format. A reader that finds another skips the fields it does
// not know.
const memoryReportSchema = 1

// The longest event name the report keeps (memoryReportEventName): the
// longest the extension uses is 20.
const memoryReportEventNameMaxLength = 32

// Tunes the extension's memory report.
type memoryReportSettings struct {
	// How often the report is written, closing a timeline point. 60 s: a
	// storm or a network switch shows within a minute, and a process that is
	// killed leaves a report at most this old. Non-positive writes only at
	// events.
	Interval time.Duration
	// The timeline's points, the oldest dropped first. 120, two hours at the
	// interval.
	TimelineCapacity int
	// The brake transitions kept, the oldest dropped first. 32, half the
	// brake's own history (memoryBrakeEventCapacity), across sessions.
	BrakeEventCapacity int
	// The brake transitions the summary lists, the newest. 10.
	SummaryBrakeEventCount int
	// The distinct host event names counted; any past them counts as one
	// "other". 24, twice the names the extension uses.
	EventNameCapacity int
	// The longest host string kept, such as a version or a model. 64.
	HostStringMaxLength int
	// The most bytes of the previous process's report read. 256 KiB, several
	// times a full report.
	PreviousMaxByteCount int64
	// The host events (RecordExtensionMemorySample) at which the report is
	// written at once rather than at the next interval: a tunnel start and
	// stop, a network change and the process's end, which the process may
	// not outlive by an interval.
	WriteEventNames []string
	// The footprint the summary measures the peaks against, the iOS packet
	// tunnel's kill. 50 MiB. Non-positive measures against none (macOS
	// reports no packet tunnel limit).
	FootprintLimitByteCount int64
	// A process that ends while running within this of its start is a quick
	// death, and the next one a repeat start (startup_trace.go). The report
	// is written once at this age (event startup-survived), so a process
	// that lived past it leaves a report at least this old. 10 s: the
	// restart loop's processes are killed within 3 s of their start.
	// Non-positive finds no quick death and writes nothing at an age.
	QuickDeathWindow time.Duration
}

func defaultMemoryReportSettings() *memoryReportSettings {
	return &memoryReportSettings{
		Interval:               60 * time.Second,
		TimelineCapacity:       120,
		BrakeEventCapacity:     32,
		SummaryBrakeEventCount: 10,
		EventNameCapacity:      24,
		HostStringMaxLength:    64,
		PreviousMaxByteCount:   256 * 1024,
		WriteEventNames: []string{
			"tunnel-started",
			"tunnel-stopped",
			"network-changed",
			"deinit",
		},
		FootprintLimitByteCount: 50 * 1024 * 1024,
		QuickDeathWindow:        10 * time.Second,
	}
}

// A ring of the newest values, sized once.
type memoryReportRing[T any] struct {
	values []T
	// the index of the oldest value
	head         int
	count        int
	droppedCount int64
}

func newMemoryReportRing[T any](capacity int) memoryReportRing[T] {
	return memoryReportRing[T]{values: make([]T, max(0, capacity))}
}

func (self *memoryReportRing[T]) add(value T) {
	if len(self.values) == 0 {
		self.droppedCount += 1
		return
	}
	if self.count < len(self.values) {
		self.values[(self.head+self.count)%len(self.values)] = value
		self.count += 1
		return
	}
	self.values[self.head] = value
	self.head = (self.head + 1) % len(self.values)
	self.droppedCount += 1
}

// The values, oldest first, in a new slice.
func (self *memoryReportRing[T]) all() []T {
	values := make([]T, 0, self.count)
	for i := range self.count {
		values = append(values, self.values[(self.head+i)%len(self.values)])
	}
	return values
}

// A footprint and when it was sampled.
type memoryReportPeak struct {
	ByteCount  int64 `json:"bytes"`
	UnixMillis int64 `json:"unix_millis"`
}

// One timeline point: the highest footprint sampled since the point before,
// the last one, the brake's transitions since the point before, and the Go
// total and the brake's state when the point closed.
type memoryReportPoint struct {
	UnixMillis           int64  `json:"unix_millis"`
	PhysPeakByteCount    int64  `json:"phys_peak_bytes"`
	PhysByteCount        int64  `json:"phys_bytes"`
	GoTotalByteCount     int64  `json:"go_total_bytes"`
	GoroutineCount       int    `json:"goroutines"`
	BrakeState           string `json:"brake"`
	BrakeTransitionCount int64  `json:"brake_transitions"`
	Session              int64  `json:"session"`
}

// One transition of the brake, with the session whose device made it.
type memoryReportBrakeEvent struct {
	Session int64 `json:"session"`
	memoryBrakeEvent
}

// How often the host reported one event, and the last time and footprint.
type memoryReportEventCount struct {
	Name              string `json:"name"`
	Count             int64  `json:"count"`
	LastUnixMillis    int64  `json:"last_unix_millis"`
	LastPhysByteCount int64  `json:"last_phys_bytes"`
}

type memoryReportProcess struct {
	// 1 for the first process with a report in this directory, else the
	// previous process's plus one
	Sequence        int64 `json:"sequence"`
	StartUnixMillis int64 `json:"start_unix_millis"`
	UptimeSeconds   int64 `json:"uptime_seconds"`
	// the devices the host set in this process, one per tunnel session
	SessionCount           int64 `json:"session_count"`
	SessionStartUnixMillis int64 `json:"session_start_unix_millis"`
	SessionUptimeSeconds   int64 `json:"session_uptime_seconds"`
	// the session's device has closed: its tunnel stopped
	DeviceClosed bool `json:"device_closed"`
}

type memoryReportBuild struct {
	SdkVersion string `json:"sdk_version"`
	GoVersion  string `json:"go_version"`
	Goos       string `json:"goos"`
	Goarch     string `json:"goarch"`
}

// What only the host knows, as it gave it (ExtensionMemoryReportHost). A byte
// count the host could not read is -1, and 0 when it gave none.
type memoryReportHost struct {
	AppVersion  string `json:"app_version"`
	OsVersion   string `json:"os_version"`
	DeviceModel string `json:"device_model"`
	// the kinds of interface the settled network path uses, such as "wifi"
	Network string `json:"network"`
	// why the host's last tunnel stop in this process was asked for
	LastStopReason string `json:"last_stop_reason"`
	// TASK_VM_INFO: phys_footprint now, the ledger's lifetime peak, which
	// holds every burst between samples, and the limit remaining
	FootprintByteCount      int64 `json:"footprint_bytes"`
	KernelPeakByteCount     int64 `json:"kernel_peak_bytes"`
	LimitRemainingByteCount int64 `json:"limit_remaining_bytes"`
}

type memoryReportProfile struct {
	DeviceTargetByteCount int64 `json:"device_target_bytes"`
	// the process's Go soft limit now (debug.SetMemoryLimit)
	GoSoftLimitByteCount    int64 `json:"go_soft_limit_bytes"`
	RuntimeReserveByteCount int64 `json:"runtime_reserve_bytes"`
	// the soft limit the device's policy assumes
	RuntimeSoftLimitByteCount int64 `json:"runtime_soft_limit_bytes"`
	DialLedgerByteCount       int64 `json:"dial_ledger_bytes"`
	SendSequenceByteCount     int64 `json:"send_sequence_bytes"`
	BrakeEngageByteCount      int64 `json:"brake_engage_bytes"`
	BrakeReleaseByteCount     int64 `json:"brake_release_bytes"`
	FootprintLimitByteCount   int64 `json:"footprint_limit_bytes"`
}

type memoryReportFootprint struct {
	ByteCount               int64            `json:"current_bytes"`
	SessionPeak             memoryReportPeak `json:"session_peak"`
	ProcessPeak             memoryReportPeak `json:"process_peak"`
	KernelPeakByteCount     int64            `json:"kernel_lifetime_peak_bytes"`
	LimitRemainingByteCount int64            `json:"limit_remaining_bytes"`
	SampleCount             int64            `json:"sample_count"`
}

// The Go runtime's totals (MemoryStats).
type memoryReportRuntime struct {
	TotalByteCount        int64 `json:"go_total_bytes"`
	HeapLiveByteCount     int64 `json:"heap_live_bytes"`
	HeapGoalByteCount     int64 `json:"heap_goal_bytes"`
	HeapInuseByteCount    int64 `json:"heap_inuse_bytes"`
	HeapUnusedByteCount   int64 `json:"heap_unused_bytes"`
	StackInuseByteCount   int64 `json:"stack_bytes"`
	GCSystemByteCount     int64 `json:"gc_sys_bytes"`
	OtherSystemByteCount  int64 `json:"other_sys_bytes"`
	MSpanInuseByteCount   int64 `json:"mspan_bytes"`
	PoolRetainedByteCount int64 `json:"pool_retained_bytes"`
	GoroutineCount        int   `json:"goroutines"`
	GCCycleCount          int64 `json:"gc_cycles"`
}

// The device's ledgers (DeviceLocal.MemoryUsed). Known is false without a
// device.
type memoryReportLedger struct {
	Known                            bool  `json:"known"`
	TargetByteCount                  int64 `json:"target_bytes"`
	TotalByteCount                   int64 `json:"total_bytes"`
	DnsByteCount                     int64 `json:"dns_bytes"`
	BlockerByteCount                 int64 `json:"blocker_bytes"`
	RpcQueueBudgetByteCount          int64 `json:"rpc_queue_budget_bytes"`
	RpcQueueUsedByteCount            int64 `json:"rpc_queue_used_bytes"`
	RpcQueuePeakByteCount            int64 `json:"rpc_queue_peak_bytes"`
	TrafficWindowByteCount           int64 `json:"traffic_window_bytes"`
	MemorySamplerByteCount           int64 `json:"memory_sampler_bytes"`
	TransferRootBudgetByteCount      int64 `json:"transfer_root_budget_bytes"`
	TransferRootUsedByteCount        int64 `json:"transfer_root_used_bytes"`
	DialLedgerBudgetByteCount        int64 `json:"dial_ledger_budget_bytes"`
	DialLedgerUsedByteCount          int64 `json:"dial_ledger_used_bytes"`
	PlatformTransportBudgetByteCount int64 `json:"carrier_budget_bytes"`
	PlatformTransportUsedByteCount   int64 `json:"carrier_used_bytes"`
	PlatformTransportUsedCount       int   `json:"carriers"`
	// what the process's pools hold free, and how often this device's memory
	// backstop emptied them (connect pool_retained.go)
	MessagePoolRetainedByteCount     int64 `json:"message_pool_free_bytes"`
	SendItemPoolRetainedByteCount    int64 `json:"send_item_pool_free_bytes"`
	DecodedPackPoolRetainedByteCount int64 `json:"decoded_pack_pool_free_bytes"`
	QuicFreeListRetainedByteCount    int64 `json:"quic_free_list_bytes"`
	// what API requests in flight hold between two devices' ledgers
	UnownedApiByteCount int64 `json:"unowned_api_bytes"`
	PoolTrimCount       int64 `json:"pool_trims"`
	// the backstop's line on the process's heap objects and goroutine stacks,
	// 0 without one; the highest reading it took of them; and the new flows
	// and DNS questions the device dropped while a reading was over the line
	// (memory_backstop.go)
	BackstopLineByteCount int64 `json:"backstop_line_bytes"`
	BackstopPeakByteCount int64 `json:"backstop_highest_bytes"`
	BackstopDropCount     int64 `json:"backstop_drops"`
	// and how often the process's brakes emptied them, at the Go soft limit
	// and at the headroom cap's floor (memory_brake_pool_trim.go)
	SoftLimitPoolTrimCount     int64 `json:"soft_limit_pool_trims"`
	HeadroomFloorPoolTrimCount int64 `json:"headroom_floor_pool_trims"`
	// how often they returned its idle memory at the cap's floor, and what
	// they returned (memory_brake_headroom_return.go)
	HeadroomReturnCount     int64 `json:"headroom_return_count"`
	HeadroomReturnByteCount int64 `json:"headroom_returned_bytes"`
	// what the space's extender directory holds
	ExtenderDirectoryByteCount int64 `json:"extender_directory_bytes"`
}

// The brake: the session's device's state and thresholds, and this process's
// counts and transitions across its sessions.
type memoryReportBrake struct {
	Enabled            bool                     `json:"enabled"`
	State              string                   `json:"state"`
	EngageByteCount    int64                    `json:"engage_bytes"`
	ReleaseByteCount   int64                    `json:"release_bytes"`
	RootByteCount      int64                    `json:"root_bytes"`
	RootFullByteCount  int64                    `json:"root_full_bytes"`
	SessionEngageCount int64                    `json:"session_engage_count"`
	EngageCount        int64                    `json:"engage_count"`
	RestoreStepCount   int64                    `json:"restore_step_count"`
	ReleaseCount       int64                    `json:"release_count"`
	TransitionCount    int64                    `json:"transition_count"`
	DroppedEventCount  int64                    `json:"dropped_event_count"`
	Events             []memoryReportBrakeEvent `json:"events"`
}

// The windows: the sizes the device built its multi client with, and the
// exits each holds now (connect MultiClientMemorySnapshot). Known is false
// without a multi client.
type memoryReportWindows struct {
	Known               bool    `json:"known"`
	QualitySize         int     `json:"quality_size"`
	SpeedSize           int     `json:"speed_size"`
	LimitedSizeFraction float64 `json:"limited_size_fraction"`
	LimitedSizeMax      int     `json:"limited_size_max"`
	LimitedTargetSize   int     `json:"limited_target_size"`
	CarrierCapacity     int     `json:"carrier_capacity"`
	QualityExitCount    int     `json:"quality_exits"`
	SpeedExitCount      int     `json:"speed_exits"`
	LimitedExitCount    int     `json:"limited_exits"`
	FlowCount           int     `json:"flows"`
	TargetSize          int     `json:"target_size"`
	MinSatisfied        bool    `json:"min_satisfied"`
}

// The window sizes a device built its multi client with
// (DeviceLocal.applyDestination).
type memoryReportWindowSizes struct {
	QualitySize         int
	SpeedSize           int
	LimitedSizeFraction float64
	LimitedSizeMax      int
}

func memoryReportWindowSizesOf(settings *connect.MultiClientSettings) memoryReportWindowSizes {
	return memoryReportWindowSizes{
		QualitySize:         settings.WindowSizes[connect.WindowTypeQuality].WindowSizeMax,
		SpeedSize:           settings.WindowSizes[connect.WindowTypeSpeed].WindowSizeMax,
		LimitedSizeFraction: settings.LimitedWindowSizeFraction,
		LimitedSizeMax:      settings.LimitedWindowSizeMax,
	}
}

// The previous process's last report, as this process found it.
type memoryReportPrevious struct {
	// false when its file could not be read as a report
	Readable               bool             `json:"readable"`
	ProcessSequence        int64            `json:"process_sequence"`
	ProcessStartUnixMillis int64            `json:"process_start_unix_millis"`
	LastReportUnixMillis   int64            `json:"last_report_unix_millis"`
	LastEvent              string           `json:"last_event"`
	SessionCount           int64            `json:"session_count"`
	ProcessPeak            memoryReportPeak `json:"process_peak"`
	KernelPeakByteCount    int64            `json:"kernel_lifetime_peak_bytes"`
	BrakeEngageCount       int64            `json:"brake_engage_count"`
	BrakeReleaseCount      int64            `json:"brake_release_count"`
	AppVersion             string           `json:"app_version"`
	SdkVersion             string           `json:"sdk_version"`
	LastStopReason         string           `json:"last_stop_reason"`
	// its last report was written as its tunnel stopped or the process
	// ended, so it did not end while running
	Stopped bool `json:"stopped"`
	// it ended while running within memoryReportSettings.QuickDeathWindow of
	// its start: its last report is younger than that, and it wrote none
	// as it stopped. This process is a repeat start.
	QuickDeath bool `json:"quick_death"`
}

type memoryReport struct {
	Schema                  int                      `json:"schema"`
	Event                   string                   `json:"event"`
	UnixMillis              int64                    `json:"unix_millis"`
	WriteCount              int64                    `json:"write_count"`
	Process                 memoryReportProcess      `json:"process"`
	Build                   memoryReportBuild        `json:"build"`
	Host                    memoryReportHost         `json:"host"`
	Profile                 memoryReportProfile      `json:"profile"`
	Footprint               memoryReportFootprint    `json:"footprint"`
	Runtime                 memoryReportRuntime      `json:"runtime"`
	Ledger                  memoryReportLedger       `json:"ledger"`
	Brake                   memoryReportBrake        `json:"brake"`
	Windows                 memoryReportWindows      `json:"windows"`
	Events                  []memoryReportEventCount `json:"events"`
	TimelineIntervalSeconds int64                    `json:"timeline_interval_seconds"`
	TimelineDroppedCount    int64                    `json:"timeline_dropped"`
	Timeline                []memoryReportPoint      `json:"timeline"`
	Previous                *memoryReportPrevious    `json:"previous"`
}

// What the report reads from the session's device.
type memoryReportDeviceView struct {
	Closed  bool
	Profile memoryReportProfile
	Ledger  memoryReportLedger
	Brake   memoryBrakeReport
	Windows memoryReportWindows
}

// The device's part of the report. Takes the device's locks one at a time,
// as its getters do.
func (self *DeviceLocal) memoryReportView() memoryReportDeviceView {
	settings := self.settings
	var remoteUserNatClient connect.UserNatClient
	var windowSizes memoryReportWindowSizes
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		remoteUserNatClient = self.remoteUserNatClient
		windowSizes = self.memoryReportWindowSizes
	}()

	view := memoryReportDeviceView{
		Closed: self.GetDone(),
		Brake:  self.memoryBrake.report(),
	}
	if settings != nil {
		view.Profile = memoryReportProfile{
			DeviceTargetByteCount:     settings.MemoryTargetByteCount,
			RuntimeReserveByteCount:   int64(settings.RuntimeReserveByteCount),
			RuntimeSoftLimitByteCount: int64(settings.RuntimeSoftLimitByteCount),
			DialLedgerByteCount:       int64(deviceConnectLedgerByteCount(settings)),
			SendSequenceByteCount:     int64(settings.SendSequenceMemoryByteCount),
		}
	}
	view.Profile.BrakeEngageByteCount = view.Brake.EngageByteCount
	view.Profile.BrakeReleaseByteCount = view.Brake.ReleaseByteCount

	usage := self.MemoryUsed()
	backstop := self.transferMemory.memoryBackstop().Stats()
	view.Ledger = memoryReportLedger{
		Known:                            true,
		TargetByteCount:                  usage.TargetByteCount,
		TotalByteCount:                   usage.TotalByteCount,
		DnsByteCount:                     usage.DnsByteCount,
		BlockerByteCount:                 usage.BlockerByteCount,
		RpcQueueBudgetByteCount:          usage.RpcQueueBudgetByteCount,
		RpcQueueUsedByteCount:            usage.RpcQueueUsedByteCount,
		RpcQueuePeakByteCount:            usage.RpcQueuePeakByteCount,
		TrafficWindowByteCount:           usage.TrafficWindowByteCount,
		MemorySamplerByteCount:           usage.MemorySamplerByteCount,
		TransferRootBudgetByteCount:      usage.TransferRootBudgetByteCount,
		TransferRootUsedByteCount:        usage.TransferRootUsedByteCount,
		DialLedgerBudgetByteCount:        usage.DialLedgerBudgetByteCount,
		DialLedgerUsedByteCount:          usage.DialLedgerUsedByteCount,
		PlatformTransportBudgetByteCount: usage.PlatformTransportBudgetByteCount,
		PlatformTransportUsedByteCount:   usage.PlatformTransportUsedByteCount,
		PlatformTransportUsedCount:       usage.PlatformTransportUsedCount,
		MessagePoolRetainedByteCount:     usage.MessagePoolRetainedByteCount,
		SendItemPoolRetainedByteCount:    usage.SendItemPoolRetainedByteCount,
		DecodedPackPoolRetainedByteCount: usage.DecodedPackPoolRetainedByteCount,
		QuicFreeListRetainedByteCount:    usage.QuicFreeListRetainedByteCount,
		UnownedApiByteCount:              usage.UnownedApiByteCount,
		ExtenderDirectoryByteCount:       usage.ExtenderDirectoryByteCount,
		PoolTrimCount:                    backstop.PoolTrimCount,
		BackstopLineByteCount:            int64(backstop.LineByteCount),
		BackstopPeakByteCount:            int64(backstop.PeakByteCount),
		BackstopDropCount:                self.flowOpenerLimiter.backstopDropped(),
		SoftLimitPoolTrimCount:           memoryBrakeSoftLimitPoolTrim.trimCount.Load(),
		HeadroomFloorPoolTrimCount:       memoryBrakeHeadroomFloorPoolTrim.trimCount.Load(),
		HeadroomReturnCount:              processMemoryBrakeHeadroomReturn.returnCount.Load(),
		HeadroomReturnByteCount:          processMemoryBrakeHeadroomReturn.returnByteCount.Load(),
	}

	if multi, ok := remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
		snapshot := multi.MemorySnapshot()
		view.Windows = memoryReportWindows{
			Known:               true,
			QualitySize:         windowSizes.QualitySize,
			SpeedSize:           windowSizes.SpeedSize,
			LimitedSizeFraction: multi.LimitedWindowSizeFraction(),
			LimitedSizeMax:      windowSizes.LimitedSizeMax,
			LimitedTargetSize:   multi.LimitedWindowTargetSize(),
			CarrierCapacity:     multi.WindowCarrierCapacity(),
			QualityExitCount:    snapshot.QualityClientCount,
			SpeedExitCount:      snapshot.SpeedClientCount,
			LimitedExitCount:    snapshot.LimitedClientCount,
			FlowCount:           snapshot.FlowCount,
		}
		if expand := multi.Monitor().WindowExpandEvent(); expand != nil {
			view.Windows.TargetSize = expand.TargetSize
			view.Windows.MinSatisfied = expand.MinSatisfied
		}
	}
	return view
}

// One process's memory report: its state between writes, and its writes.
type extensionMemoryReporter struct {
	settings *memoryReportSettings
	// the process's log directory, where the files go
	dir string
	log connect.Logger
	// the host's part of the report as JSON (memoryReportHost); nil for none
	host       func() string
	now        func() time.Time
	readStats  func() *MemoryStats
	readDevice func(device *DeviceLocal) memoryReportDeviceView

	processStart time.Time

	physByteCount         atomic.Int64
	physSampleCount       atomic.Int64
	intervalPeakByteCount atomic.Int64
	// the peaks' byte counts, read before taking stateLock for a new peak
	sessionPeakByteCount atomic.Int64
	processPeakByteCount atomic.Int64

	// a brake transition asks run for a write
	wake chan struct{}

	writeLock  sync.Mutex
	writeCount int64
	// the report's json encoder, made at its first use and kept with its
	// buffer, at most 4 KiB beside the longest value it wrote (write)
	encoder *jsontext.Encoder

	stateLock       sync.Mutex
	processSequence int64
	previous        *memoryReportPrevious
	// the session's device, held weakly: a closed device's memory is never
	// the report's to keep
	device weak.Pointer[DeviceLocal]
	// the session device's profile as last read, for a report after the
	// device is gone
	deviceProfile         memoryReportProfile
	sessionCount          int64
	sessionStart          time.Time
	sessionPeak           memoryReportPeak
	processPeak           memoryReportPeak
	points                memoryReportRing[memoryReportPoint]
	brakeEvents           memoryReportRing[memoryReportBrakeEvent]
	brakeEngageCount      int64
	brakeRestoreStepCount int64
	brakeReleaseCount     int64
	brakeTransitionCount  int64
	// brakeTransitionCount when the last point closed
	pointBrakeTransitionCount int64
	eventCounts               []memoryReportEventCount
	otherEventCount           memoryReportEventCount
}

func newExtensionMemoryReporter(
	settings *memoryReportSettings,
	dir string,
	host func() string,
	log connect.Logger,
) *extensionMemoryReporter {
	now := time.Now()
	return &extensionMemoryReporter{
		settings:  settings,
		dir:       dir,
		log:       log,
		host:      host,
		now:       time.Now,
		readStats: GetMemoryStats,
		readDevice: func(device *DeviceLocal) memoryReportDeviceView {
			return device.memoryReportView()
		},
		processStart: now,
		wake:         make(chan struct{}, 1),
		points:       newMemoryReportRing[memoryReportPoint](settings.TimelineCapacity),
		brakeEvents:  newMemoryReportRing[memoryReportBrakeEvent](settings.BrakeEventCapacity),
		eventCounts:  make([]memoryReportEventCount, 0, max(0, settings.EventNameCapacity)),
		otherEventCount: memoryReportEventCount{
			Name: "other",
		},
	}
}

// The reporter the process's hooks feed (recordMobilePhysicalFootprint, the
// brake, the host's events, the upload); nil until the extension starts one,
// and on every other platform.
var activeExtensionMemoryReporter atomic.Pointer[extensionMemoryReporter]

// Takes the previous process's report: keeps it as memory-report-previous.json
// and its summary in this one, and numbers this process after it. Call once,
// before the first write.
func (self *extensionMemoryReporter) takePrevious() *memoryReportPrevious {
	path := filepath.Join(self.dir, memoryReportFileName)
	previous, found := readMemoryReportPrevious(path, self.settings.PreviousMaxByteCount, self.settings.QuickDeathWindow)
	if !found {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.processSequence = 1
		}()
		return nil
	}
	if err := os.Rename(path, filepath.Join(self.dir, memoryReportPreviousFileName)); err != nil {
		self.log.Infof("[memory]report: the previous process's report was not kept: %s\n", memoryReportErrorText(err))
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.previous = previous
	self.processSequence = previous.ProcessSequence + 1
	return previous
}

// The report at path, the last one a process wrote, as the next process sees
// it; false when there is none. quickDeathWindow is
// memoryReportSettings.QuickDeathWindow. The read runs at the process's
// start, its tightest moment, so it costs about the file's size: one buffer of
// that size, and only the fields used here decoded, not the timeline and the
// brake's events that are most of a full report.
func readMemoryReportPrevious(path string, maxByteCount int64, quickDeathWindow time.Duration) (*memoryReportPrevious, bool) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return &memoryReportPrevious{}, true
	}
	content := make([]byte, max(0, min(info.Size(), maxByteCount)))
	if _, err := io.ReadFull(file, content); err != nil {
		return &memoryReportPrevious{}, true
	}
	var report struct {
		Event      string                `json:"event"`
		UnixMillis int64                 `json:"unix_millis"`
		Process    memoryReportProcess   `json:"process"`
		Build      memoryReportBuild     `json:"build"`
		Host       memoryReportHost      `json:"host"`
		Footprint  memoryReportFootprint `json:"footprint"`
		Brake      struct {
			EngageCount  int64 `json:"engage_count"`
			ReleaseCount int64 `json:"release_count"`
		} `json:"brake"`
	}
	if err := json.Unmarshal(content, &report); err != nil || report.Process.Sequence <= 0 {
		return &memoryReportPrevious{}, true
	}
	previous := &memoryReportPrevious{
		Readable:               true,
		ProcessSequence:        report.Process.Sequence,
		ProcessStartUnixMillis: report.Process.StartUnixMillis,
		LastReportUnixMillis:   report.UnixMillis,
		LastEvent:              report.Event,
		SessionCount:           report.Process.SessionCount,
		ProcessPeak:            report.Footprint.ProcessPeak,
		KernelPeakByteCount:    report.Footprint.KernelPeakByteCount,
		BrakeEngageCount:       report.Brake.EngageCount,
		BrakeReleaseCount:      report.Brake.ReleaseCount,
		AppVersion:             report.Host.AppVersion,
		SdkVersion:             report.Build.SdkVersion,
		LastStopReason:         report.Host.LastStopReason,
		Stopped:                report.Event == "tunnel-stopped" || report.Event == "deinit",
	}
	previous.QuickDeath = memoryReportQuickDeath(previous, quickDeathWindow)
	return previous, true
}

// The previous process ended while running within quickDeathWindow of its
// start: it wrote no report as it stopped, and none at that age
// (memoryReportSettings.QuickDeathWindow). A process of a release before
// that write, which lived longer than the window but wrote nothing after
// it, reads as a quick death too; its repeat start costs a census.
func memoryReportQuickDeath(previous *memoryReportPrevious, quickDeathWindow time.Duration) bool {
	if quickDeathWindow <= 0 || !previous.Readable || previous.Stopped || previous.ProcessStartUnixMillis <= 0 {
		return false
	}
	return previous.LastReportUnixMillis-previous.ProcessStartUnixMillis < quickDeathWindow.Milliseconds()
}

// The previous process ended while running in its first seconds: this start
// repeats it. The repeat-start line goes out, and tracer's next census is
// unconditional (startup_trace.go). Returns whether it was a repeat start.
func noteMemoryReportRepeatStart(previous *memoryReportPrevious, tracer *startupTracer) bool {
	if previous == nil || !previous.QuickDeath {
		return false
	}
	tracer.noteRepeatStart(memoryReportRepeatStartLine(previous))
	return true
}

// The [memory] line of a repeat start: what the previous process left.
func memoryReportRepeatStartLine(previous *memoryReportPrevious) string {
	return fmt.Sprintf(
		"[memory] event=repeat-start previous_process=%d previous_lived_at_least_ms=%d previous_last_event=%s previous_sessions=%d previous_phys_peak_kib=%d previous_kernel_peak_kib=%d previous_brake_engages=%d census=unconditional",
		previous.ProcessSequence,
		max(0, previous.LastReportUnixMillis-previous.ProcessStartUnixMillis),
		memoryReportEventName(previous.LastEvent),
		previous.SessionCount,
		startupTraceKib(previous.ProcessPeak.ByteCount),
		startupTraceKib(previous.KernelPeakByteCount),
		previous.BrakeEngageCount,
	)
}

// Writes the report every interval, and at each brake transition, until ctx
// ends.
func (self *extensionMemoryReporter) run(ctx context.Context) {
	interval := self.settings.Interval
	next := self.now().Add(interval)
	// the write at the quick-death window's end, once
	var survived <-chan time.Time
	if 0 < self.settings.QuickDeathWindow {
		survived = time.After(max(0, self.processStart.Add(self.settings.QuickDeathWindow).Sub(self.now())))
	}
	for {
		var tick <-chan time.Time
		if 0 < interval {
			tick = time.After(max(0, next.Sub(self.now())))
		}
		select {
		case <-ctx.Done():
			return
		case <-self.wake:
			self.write("brake", false)
		case <-survived:
			survived = nil
			self.write("startup-survived", false)
		case <-tick:
			next = next.Add(interval)
			if now := self.now(); next.Before(now) {
				// a process the system suspended starts the minute again
				next = now.Add(interval)
			}
			self.write("periodic", true)
		}
	}
}

// One footprint sample at now. The brake's samples come here 4 times a
// second (recordMobilePhysicalFootprint).
func (self *extensionMemoryReporter) noteFootprint(now time.Time, byteCount int64) {
	if byteCount <= 0 {
		return
	}
	self.physByteCount.Store(byteCount)
	self.physSampleCount.Add(1)
	for {
		peak := self.intervalPeakByteCount.Load()
		if byteCount <= peak || self.intervalPeakByteCount.CompareAndSwap(peak, byteCount) {
			break
		}
	}
	if byteCount <= self.sessionPeakByteCount.Load() && byteCount <= self.processPeakByteCount.Load() {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	peak := memoryReportPeak{ByteCount: byteCount, UnixMillis: now.UnixMilli()}
	if 0 < self.sessionCount && self.sessionPeak.ByteCount < byteCount {
		self.sessionPeak = peak
		self.sessionPeakByteCount.Store(byteCount)
	}
	if self.processPeak.ByteCount < byteCount {
		self.processPeak = peak
		self.processPeakByteCount.Store(byteCount)
	}
}

// The session's device, which the host sets at each tunnel start. A new
// device starts a session: its peak starts again.
func (self *extensionMemoryReporter) setDevice(now time.Time, device *DeviceLocal) (session int64, changed bool) {
	if device == nil {
		return 0, false
	}
	deviceRef := weak.Make(device)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if deviceRef == self.device {
		return self.sessionCount, false
	}
	self.device = deviceRef
	self.deviceProfile = memoryReportProfile{}
	self.sessionCount += 1
	self.sessionStart = now
	self.sessionPeak = memoryReportPeak{}
	self.sessionPeakByteCount.Store(0)
	return self.sessionCount, true
}

// One transition of the session's brake (memoryBrake.observe). Asks run for
// a write, without waiting.
func (self *extensionMemoryReporter) noteBrakeTransition(event memoryBrakeEvent) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.brakeTransitionCount += 1
		switch event.Transition {
		case memoryBrakeEngage.String():
			self.brakeEngageCount += 1
		case memoryBrakeRestoreStep.String():
			self.brakeRestoreStepCount += 1
		case memoryBrakeRelease.String():
			// the release is the last restore step
			self.brakeRestoreStepCount += 1
			self.brakeReleaseCount += 1
		}
		self.brakeEvents.add(memoryReportBrakeEvent{Session: self.sessionCount, memoryBrakeEvent: event})
	}()
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// One host event (RecordExtensionMemorySample) with the footprint the host
// read for it, 0 for none. Returns whether the report is to be written now
// (memoryReportSettings.WriteEventNames).
func (self *extensionMemoryReporter) noteEvent(now time.Time, name string, physByteCount int64) bool {
	name = memoryReportEventName(name)
	self.noteFootprint(now, physByteCount)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	count := &self.otherEventCount
	if index := slices.IndexFunc(self.eventCounts, func(eventCount memoryReportEventCount) bool {
		return eventCount.Name == name
	}); 0 <= index {
		count = &self.eventCounts[index]
	} else if len(self.eventCounts) < cap(self.eventCounts) {
		self.eventCounts = append(self.eventCounts, memoryReportEventCount{Name: name})
		count = &self.eventCounts[len(self.eventCounts)-1]
	}
	count.Count += 1
	count.LastUnixMillis = now.UnixMilli()
	if 0 < physByteCount {
		count.LastPhysByteCount = physByteCount
	}
	return slices.Contains(self.settings.WriteEventNames, name)
}

// An event name as the report keeps it: lower case letters, digits and
// dashes, at most memoryReportEventNameMaxLength of them; "other" when nothing
// is left.
func memoryReportEventName(name string) string {
	var builder strings.Builder
	for _, c := range name {
		if memoryReportEventNameMaxLength <= builder.Len() {
			break
		}
		switch {
		case 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-':
			builder.WriteRune(c)
		case 'A' <= c && c <= 'Z':
			builder.WriteRune(c + ('a' - 'A'))
		}
	}
	if builder.Len() == 0 {
		return "other"
	}
	return builder.String()
}

// A host string as the report keeps it: letters, digits, spaces and
// . , _ - + ( ), at most maxLength of them.
func memoryReportHostString(value string, maxLength int) string {
	var builder strings.Builder
	for _, c := range value {
		if maxLength <= builder.Len() {
			break
		}
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
			builder.WriteRune(c)
		case strings.ContainsRune(" .,_-+()", c):
			builder.WriteRune(c)
		}
	}
	return strings.TrimSpace(builder.String())
}

// The host's part of the report from its JSON: unknown fields left out,
// strings cut (memoryReportHostString), and a byte count below -1 read as -1.
func parseMemoryReportHost(hostJson string, maxLength int) memoryReportHost {
	var host memoryReportHost
	if hostJson == "" || json.Unmarshal([]byte(hostJson), &host) != nil {
		return memoryReportHost{}
	}
	host.AppVersion = memoryReportHostString(host.AppVersion, maxLength)
	host.OsVersion = memoryReportHostString(host.OsVersion, maxLength)
	host.DeviceModel = memoryReportHostString(host.DeviceModel, maxLength)
	host.Network = memoryReportHostString(host.Network, maxLength)
	host.LastStopReason = memoryReportHostString(host.LastStopReason, maxLength)
	host.FootprintByteCount = max(-1, host.FootprintByteCount)
	host.KernelPeakByteCount = max(-1, host.KernelPeakByteCount)
	host.LimitRemainingByteCount = max(-1, host.LimitRemainingByteCount)
	return host
}

// The report now, for event. closePoint closes the timeline's point: the
// interval's write does, the others do not.
func (self *extensionMemoryReporter) report(event string, closePoint bool) *memoryReport {
	hostJson := ""
	if self.host != nil {
		hostJson = self.host()
	}
	host := parseMemoryReportHost(hostJson, self.settings.HostStringMaxLength)
	now := self.now()
	// the host's read is the newest sample
	self.noteFootprint(now, host.FootprintByteCount)
	stats := self.readStats()
	device, sessionCount := func() (*DeviceLocal, int64) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.device.Value(), self.sessionCount
	}()
	var view memoryReportDeviceView
	if device != nil {
		view = self.readDevice(device)
	} else {
		view.Brake = (*memoryBrake)(nil).report()
		// a session whose device is gone has stopped
		view.Closed = 0 < sessionCount
	}

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if device != nil {
		self.deviceProfile = view.Profile
	} else {
		view.Profile = self.deviceProfile
	}
	physByteCount := self.physByteCount.Load()
	if closePoint {
		peakByteCount := self.intervalPeakByteCount.Swap(0)
		if peakByteCount <= 0 {
			peakByteCount = physByteCount
		}
		self.points.add(memoryReportPoint{
			UnixMillis:           now.UnixMilli(),
			PhysPeakByteCount:    peakByteCount,
			PhysByteCount:        physByteCount,
			GoTotalByteCount:     stats.TotalRuntimeByteCount,
			GoroutineCount:       stats.GoroutineCount,
			BrakeState:           view.Brake.State,
			BrakeTransitionCount: self.brakeTransitionCount - self.pointBrakeTransitionCount,
			Session:              self.sessionCount,
		})
		self.pointBrakeTransitionCount = self.brakeTransitionCount
	}

	report := &memoryReport{
		Schema:     memoryReportSchema,
		Event:      memoryReportEventName(event),
		UnixMillis: now.UnixMilli(),
		Process: memoryReportProcess{
			Sequence:        self.processSequence,
			StartUnixMillis: self.processStart.UnixMilli(),
			UptimeSeconds:   int64(now.Sub(self.processStart) / time.Second),
			SessionCount:    self.sessionCount,
			DeviceClosed:    view.Closed,
		},
		Build: memoryReportBuild{
			SdkVersion: Version,
			GoVersion:  runtime.Version(),
			Goos:       runtime.GOOS,
			Goarch:     runtime.GOARCH,
		},
		Host:    host,
		Profile: view.Profile,
		Footprint: memoryReportFootprint{
			ByteCount:               physByteCount,
			SessionPeak:             self.sessionPeak,
			ProcessPeak:             self.processPeak,
			KernelPeakByteCount:     host.KernelPeakByteCount,
			LimitRemainingByteCount: host.LimitRemainingByteCount,
			SampleCount:             self.physSampleCount.Load(),
		},
		Runtime: memoryReportRuntime{
			TotalByteCount:        stats.TotalRuntimeByteCount,
			HeapLiveByteCount:     stats.HeapLiveByteCount,
			HeapGoalByteCount:     stats.HeapGoalByteCount,
			HeapInuseByteCount:    stats.HeapInuseByteCount,
			HeapUnusedByteCount:   max(0, stats.HeapInuseByteCount-stats.HeapAllocByteCount),
			StackInuseByteCount:   stats.StackInuseByteCount,
			GCSystemByteCount:     stats.GCSystemByteCount,
			OtherSystemByteCount:  stats.OtherSystemByteCount,
			MSpanInuseByteCount:   stats.MSpanInuseByteCount,
			PoolRetainedByteCount: stats.PoolRetainedByteCount,
			GoroutineCount:        stats.GoroutineCount,
			GCCycleCount:          stats.GCCycleCount,
		},
		Ledger: view.Ledger,
		Brake: memoryReportBrake{
			Enabled:            view.Brake.Enabled,
			State:              view.Brake.State,
			EngageByteCount:    view.Brake.EngageByteCount,
			ReleaseByteCount:   view.Brake.ReleaseByteCount,
			RootByteCount:      view.Brake.RootByteCount,
			RootFullByteCount:  view.Brake.RootFullByteCount,
			SessionEngageCount: view.Brake.EngageCount,
			EngageCount:        self.brakeEngageCount,
			RestoreStepCount:   self.brakeRestoreStepCount,
			ReleaseCount:       self.brakeReleaseCount,
			TransitionCount:    self.brakeTransitionCount,
			DroppedEventCount:  self.brakeEvents.droppedCount,
			Events:             self.brakeEvents.all(),
		},
		Windows:                 view.Windows,
		Events:                  slices.Clone(self.eventCounts),
		TimelineIntervalSeconds: int64(self.settings.Interval / time.Second),
		TimelineDroppedCount:    self.points.droppedCount,
		Timeline:                self.points.all(),
		Previous:                self.previous,
	}
	report.Profile.GoSoftLimitByteCount = stats.MemoryLimitByteCount
	report.Profile.FootprintLimitByteCount = self.settings.FootprintLimitByteCount
	if 0 < self.sessionCount {
		report.Process.SessionStartUnixMillis = self.sessionStart.UnixMilli()
		report.Process.SessionUptimeSeconds = int64(now.Sub(self.sessionStart) / time.Second)
	}
	if 0 < self.otherEventCount.Count {
		report.Events = append(report.Events, self.otherEventCount)
	}
	return report
}

// The report now as JSON, neither written nor closing a timeline point: one
// string of the json's size, made through the reporter's encoder
// (memoryJsonString).
func (self *extensionMemoryReporter) reportJson(event string) string {
	self.writeLock.Lock()
	defer self.writeLock.Unlock()
	encoded, err := memoryJsonString(self.jsonEncoder(), self.report(event, false))
	if err != nil {
		return "{}"
	}
	return encoded
}

// The reporter's json encoder, made at its first use and kept with its
// buffer. Call with writeLock.
func (self *extensionMemoryReporter) jsonEncoder() *jsontext.Encoder {
	if self.encoder == nil {
		self.encoder = jsontext.NewEncoder(io.Discard, json.DefaultOptionsV1())
	}
	return self.encoder
}

// v as json.Marshal encodes it, in one string allocated at the json's size:
// v goes through encoder twice, once to count the json's bytes and once into
// the string. json.Marshal builds the json in encoding/json's pooled buffer,
// which two collections empty, so on a phone it grew a new buffer to the
// json's size, five times that size in all, then copied the json out of it,
// and the string was a third copy. encoder is left writing to io.Discard.
func memoryJsonString(encoder *jsontext.Encoder, v any) (string, error) {
	defer encoder.Reset(io.Discard)
	var byteCount memoryJsonByteCount
	encoder.Reset(&byteCount, json.DefaultOptionsV1())
	if err := jsonv2.MarshalEncode(encoder, v); err != nil {
		return "", err
	}
	var builder strings.Builder
	builder.Grow(int(byteCount))
	encoder.Reset(&builder, json.DefaultOptionsV1())
	if err := jsonv2.MarshalEncode(encoder, v); err != nil {
		return "", err
	}
	// the streaming encoder ends the value with a newline; json.Marshal
	// does not
	return strings.TrimSuffix(builder.String(), "\n"), nil
}

// Counts the bytes written to it (memoryJsonString).
type memoryJsonByteCount int

func (self *memoryJsonByteCount) Write(b []byte) (int, error) {
	*self += memoryJsonByteCount(len(b))
	return len(b), nil
}

// Writes the report and its summary for event, each through a new file
// renamed over the last. A failure leaves the last files and logs a line.
//
// The json streams into the file through the reporter's own encoder, whose
// buffer stops growing at 4 KiB and is kept from one write to the next, so a
// write costs the same whatever encoding/json's pools hold. json.Encoder and
// json.Marshal build the whole json in one pooled buffer first, and two
// collections empty the pool: on a phone, whose collector runs many times
// between two writes, each write grew a new buffer to the json's size, five
// times its size in all (114 KB for 23 KB of json). A pooled streaming
// encoder still grows its buffer from nothing after a collection, 8 KB.
func (self *extensionMemoryReporter) write(event string, closePoint bool) {
	self.writeLock.Lock()
	defer self.writeLock.Unlock()
	report := self.report(event, closePoint)
	self.writeCount += 1
	report.WriteCount = self.writeCount
	encoder := self.jsonEncoder()
	err := writeMemoryReportFile(filepath.Join(self.dir, memoryReportFileName), func(file *os.File) error {
		// v1's encoding, ended with a newline as json.Encoder ends a value,
		// which keeps the file's last line in the upload
		encoder.Reset(file, json.DefaultOptionsV1())
		// the encoder keeps no file between writes
		defer encoder.Reset(io.Discard)
		return jsonv2.MarshalEncode(encoder, report)
	})
	if err == nil {
		err = writeMemoryReportFile(filepath.Join(self.dir, memoryReportSummaryFileName), func(file *os.File) error {
			_, err := file.WriteString(report.summary(self.settings))
			return err
		})
	}
	if err != nil {
		self.log.Infof("[memory]report %s not written: %s\n", report.Event, memoryReportErrorText(err))
	}
}

// Writes path through a new file beside it, which write fills, renamed over
// it. The new file's name starts with a dot, so no upload or inventory reads
// it.
func writeMemoryReportFile(path string, write func(file *os.File) error) error {
	tempPath := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp")
	// a leftover of an earlier write, or anything else of that name, goes
	// first: the file written is always a new one, never one reached through
	// a link
	os.Remove(tempPath)
	file, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, LocalStorageFilePermissions)
	if err != nil {
		return err
	}
	err = write(file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tempPath, path)
	}
	if err != nil {
		os.Remove(tempPath)
	}
	return err
}

// An error as a log line may carry it: without the path, which holds the app
// group container's uuid on ios.
func memoryReportErrorText(err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Op + ": " + pathErr.Err.Error()
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return linkErr.Op + ": " + linkErr.Err.Error()
	}
	return err.Error()
}

// The [memory] line of a new session's profile: the device target beside the
// Go soft limit, and the policy's reserve, ledger and brake.
func memoryReportProfileLine(session int64, profile memoryReportProfile, goSoftLimitByteCount int64) string {
	return fmt.Sprintf(
		"[memory] event=profile session=%d device_target_bytes=%d go_limit_bytes=%d target_within_limit=%t runtime_reserve_bytes=%d dial_ledger_bytes=%d brake_engage_bytes=%d brake_release_bytes=%d",
		session,
		profile.DeviceTargetByteCount,
		goSoftLimitByteCount,
		0 < goSoftLimitByteCount && profile.DeviceTargetByteCount <= goSoftLimitByteCount,
		profile.RuntimeReserveByteCount,
		profile.DialLedgerByteCount,
		profile.BrakeEngageByteCount,
		profile.BrakeReleaseByteCount,
	)
}

// The hooks the process's samples, brake and events call. Each is one atomic
// read without a reporter.

func noteExtensionMemoryReportFootprint(byteCount int64) {
	if reporter := activeExtensionMemoryReporter.Load(); reporter != nil {
		reporter.noteFootprint(reporter.now(), byteCount)
	}
}

func noteExtensionMemoryReportBrakeTransition(event memoryBrakeEvent) {
	if reporter := activeExtensionMemoryReporter.Load(); reporter != nil {
		reporter.noteBrakeTransition(event)
	}
}

func noteExtensionMemoryReportEvent(event string, physByteCount int64) {
	if reporter := activeExtensionMemoryReporter.Load(); reporter != nil {
		if reporter.noteEvent(reporter.now(), event, physByteCount) {
			reporter.write(event, false)
		}
	}
}

// Writes the report now, for event, when the process has a reporter.
func writeExtensionMemoryReport(event string) {
	if reporter := activeExtensionMemoryReporter.Load(); reporter != nil {
		reporter.write(event, false)
	}
}
