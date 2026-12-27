//go:build !sidecar_page

package sdk

// The memory report's summary, memory-report.txt (memory_report.go): the
// report as a person reads it, the owner's checks in order. Each line says
// what it measured and against what, so the file answers without the json
// beside it.

import (
	"fmt"
	"strings"
	"time"
)

// The summary of the report. Its lines end with a newline, as the upload
// carries only whole lines.
func (self *memoryReport) summary(settings *memoryReportSettings) string {
	var builder strings.Builder
	line := func(format string, a ...any) {
		fmt.Fprintf(&builder, format, a...)
		builder.WriteString("\n")
	}
	mib := func(byteCount int64) string {
		return fmt.Sprintf("%.1f MiB", float64(byteCount)/(1024*1024))
	}
	known := func(byteCount int64) string {
		if byteCount <= 0 {
			return "unavailable"
		}
		return mib(byteCount)
	}
	at := func(unixMillis int64) string {
		if unixMillis <= 0 {
			return "never"
		}
		return time.UnixMilli(unixMillis).UTC().Format("2006-01-02T15:04:05Z")
	}
	clock := func(unixMillis int64) string {
		return time.UnixMilli(unixMillis).UTC().Format("15:04")
	}
	seconds := func(count int64) string {
		return (time.Duration(max(0, count)) * time.Second).String()
	}
	yes := func(value bool) string {
		if value {
			return "yes"
		}
		return "no"
	}

	line("URnetwork network extension memory report, schema %d", self.Schema)
	line("written %s at event %s, write %d of extension process %d", at(self.UnixMillis), self.Event, self.WriteCount, self.Process.Sequence)
	line("the json report beside this file holds every value below, and the previous process's last report is kept beside it")
	line("")

	profile := self.Profile
	line("1. memory profile")
	if 0 < profile.DeviceTargetByteCount {
		line(
			"   device target %s, Go soft limit %s: target within the soft limit %s",
			mib(profile.DeviceTargetByteCount),
			known(profile.GoSoftLimitByteCount),
			yes(0 < profile.GoSoftLimitByteCount && profile.DeviceTargetByteCount <= profile.GoSoftLimitByteCount),
		)
		line(
			"   runtime reserve %s inside a soft limit of %s, dial ledger %s, send sequence %d KiB",
			mib(profile.RuntimeReserveByteCount),
			known(profile.RuntimeSoftLimitByteCount),
			mib(profile.DialLedgerByteCount),
			profile.SendSequenceByteCount/1024,
		)
	} else {
		line("   no tunnel session yet: Go soft limit %s", known(profile.GoSoftLimitByteCount))
	}
	if self.Brake.Enabled {
		line("   footprint brake engages at %s and releases at or below %s", mib(self.Brake.EngageByteCount), mib(self.Brake.ReleaseByteCount))
	} else {
		line("   footprint brake off")
	}
	line("")

	footprint := self.Footprint
	line("2. footprint (phys_footprint)")
	line("   now %s, %d samples", known(footprint.ByteCount), footprint.SampleCount)
	if 0 < footprint.SessionPeak.ByteCount {
		line(
			"   session %d peak %s at %s (session up %s)",
			self.Process.SessionCount,
			mib(footprint.SessionPeak.ByteCount),
			at(footprint.SessionPeak.UnixMillis),
			seconds(self.Process.SessionUptimeSeconds),
		)
	}
	line("   process peak %s at %s (process up %s)", known(footprint.ProcessPeak.ByteCount), at(footprint.ProcessPeak.UnixMillis), seconds(self.Process.UptimeSeconds))
	line("   kernel lifetime peak %s, every burst between samples included", known(footprint.KernelPeakByteCount))
	if 0 <= footprint.LimitRemainingByteCount {
		line("   limit remaining %s", mib(footprint.LimitRemainingByteCount))
	}
	highest := max(footprint.ProcessPeak.ByteCount, footprint.KernelPeakByteCount)
	if limit := settings.FootprintLimitByteCount; 0 < limit && 0 < highest {
		line(
			"   highest peak %s under the %s kill: %s, margin %s",
			mib(highest),
			mib(limit),
			yes(highest < limit),
			mib(limit-highest),
		)
	}
	if 0 < len(self.Timeline) {
		line(
			"   timeline, the highest sample of each %s, oldest first (UTC, MiB); * the brake changed or held:",
			seconds(self.TimelineIntervalSeconds),
		)
		if 0 < self.TimelineDroppedCount {
			line("   (%d older points dropped)", self.TimelineDroppedCount)
		}
		var row strings.Builder
		for index, point := range self.Timeline {
			mark := ""
			if 0 < point.BrakeTransitionCount ||
				point.BrakeState == memoryBrakeEngaged.String() || point.BrakeState == memoryBrakeRestoring.String() {
				mark = "*"
			}
			fmt.Fprintf(&row, " %s %.1f%s", clock(point.UnixMillis), float64(point.PhysPeakByteCount)/(1024*1024), mark)
			if index%8 == 7 || index == len(self.Timeline)-1 {
				line("  %s", row.String())
				row.Reset()
			}
		}
	}
	line("")

	brake := self.Brake
	line("3. footprint brake")
	line(
		"   now %s; this process: engages %d, restore steps %d, releases %d; this session: engages %d",
		brake.State,
		brake.EngageCount,
		brake.RestoreStepCount,
		brake.ReleaseCount,
		brake.SessionEngageCount,
	)
	if 0 < len(brake.Events) {
		events := brake.Events[max(0, len(brake.Events)-settings.SummaryBrakeEventCount):]
		line("   the last %d of %d transitions, oldest first:", len(events), brake.TransitionCount)
		for _, event := range events {
			line(
				"     %s session %d %s at %s, root %s",
				at(event.UnixMillis),
				event.Session,
				event.Transition,
				mib(event.FootprintByteCount),
				mib(event.RootByteCount),
			)
		}
	}
	line("")

	windows := self.Windows
	line("4. windows")
	if windows.Known {
		line(
			"   quality %d exits of %d, speed %d of %d, limited %d of %d (fraction %.2f); %d window carriers, %d flows",
			windows.QualityExitCount,
			windows.QualitySize,
			windows.SpeedExitCount,
			windows.SpeedSize,
			windows.LimitedExitCount,
			windows.LimitedTargetSize,
			windows.LimitedSizeFraction,
			windows.CarrierCapacity,
			windows.FlowCount,
		)
		line("   window target %d, minimum satisfied %s", windows.TargetSize, yes(windows.MinSatisfied))
	} else {
		line("   no windows: not connected through a location")
	}
	if self.Ledger.Known {
		line(
			"   ledger %s of target %s: transfer root %s of %s, dial ledger %s of %s, %d carriers %s of %s",
			mib(self.Ledger.TotalByteCount),
			mib(self.Ledger.TargetByteCount),
			mib(self.Ledger.TransferRootUsedByteCount),
			mib(self.Ledger.TransferRootBudgetByteCount),
			mib(self.Ledger.DialLedgerUsedByteCount),
			mib(self.Ledger.DialLedgerBudgetByteCount),
			self.Ledger.PlatformTransportUsedCount,
			mib(self.Ledger.PlatformTransportUsedByteCount),
			mib(self.Ledger.PlatformTransportBudgetByteCount),
		)
		if 0 < self.Ledger.BackstopLineByteCount {
			line(
				"   heap objects and stacks: highest reading %s of a %s line, %d new flows and dns questions dropped over it",
				known(self.Ledger.BackstopPeakByteCount),
				mib(self.Ledger.BackstopLineByteCount),
				self.Ledger.BackstopDropCount,
			)
		} else {
			line("   heap objects and stacks: no line, no new flow dropped for them")
		}
	}
	runtimeTotals := self.Runtime
	line(
		"   Go total %s: heap live %s, stacks %s, gc metadata %s, other %s, %d goroutines",
		mib(runtimeTotals.TotalByteCount),
		mib(runtimeTotals.HeapLiveByteCount),
		mib(runtimeTotals.StackInuseByteCount),
		mib(runtimeTotals.GCSystemByteCount),
		mib(runtimeTotals.OtherSystemByteCount),
		runtimeTotals.GoroutineCount,
	)
	line("")

	host := self.Host
	orUnknown := func(value string) string {
		if value == "" {
			return "unknown"
		}
		return value
	}
	line("5. context")
	line(
		"   app %s, sdk %s, %s %s %s",
		orUnknown(host.AppVersion),
		orUnknown(self.Build.SdkVersion),
		self.Build.GoVersion,
		self.Build.Goos,
		self.Build.Goarch,
	)
	line("   os %s on %s, network %s", orUnknown(host.OsVersion), orUnknown(host.DeviceModel), orUnknown(host.Network))
	tunnel := "no tunnel session"
	if 0 < self.Process.SessionCount {
		state := "running"
		if self.Process.DeviceClosed {
			state = "stopped"
		}
		tunnel = fmt.Sprintf("tunnel session %d %s, up %s", self.Process.SessionCount, state, seconds(self.Process.SessionUptimeSeconds))
	}
	line("   extension process %d started %s, up %s; %s", self.Process.Sequence, at(self.Process.StartUnixMillis), seconds(self.Process.UptimeSeconds), tunnel)
	if host.LastStopReason != "" {
		line("   last tunnel stop reason %s", host.LastStopReason)
	}
	if 0 < len(self.Events) {
		line("   events this process:")
		for _, event := range self.Events {
			line("     %s %d, last at %s with the footprint %s", event.Name, event.Count, at(event.LastUnixMillis), known(event.LastPhysByteCount))
		}
	}
	if previous := self.Previous; previous == nil {
		line("   previous extension process: none reported")
	} else if !previous.Readable {
		line("   previous extension process: its report could not be read")
	} else {
		line(
			"   previous extension process %d: started %s, last report %s at event %s, %d tunnel sessions",
			previous.ProcessSequence,
			at(previous.ProcessStartUnixMillis),
			at(previous.LastReportUnixMillis),
			previous.LastEvent,
			previous.SessionCount,
		)
		line(
			"     process peak %s at %s, kernel lifetime peak %s, brake engages %d and releases %d",
			known(previous.ProcessPeak.ByteCount),
			at(previous.ProcessPeak.UnixMillis),
			known(previous.KernelPeakByteCount),
			previous.BrakeEngageCount,
			previous.BrakeReleaseCount,
		)
		if previous.Stopped {
			line("     it ended after its tunnel stopped (last stop reason %s)", orUnknown(previous.LastStopReason))
		} else {
			line("     it recorded no stop after its last report: it ended while running, killed by the system (the memory limit among the causes) or crashed")
		}
		if previous.QuickDeath {
			line("     it ended within %s of its start: this process is a repeat start, and its startup census is unconditional (the startup-census lines of its log)", seconds(int64(settings.QuickDeathWindow/time.Second)))
		}
		if previous.AppVersion != "" && previous.AppVersion != host.AppVersion {
			line("     it ran app %s", previous.AppVersion)
		}
	}
	line("   why the app's own processes ended (MetricKit) is in the app folder's exit diagnostics; MetricKit reports nothing of the extension")
	return builder.String()
}
