package sdk

// The network extension's memory report (memory_report.go): it answers the
// owner's checks of a memory profile from the files "send feedback with logs"
// carries, stays bounded with every ring full, keeps its peaks with their
// times, says how the previous process ended, survives the upload's mask and
// leads the upload.

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const memoryReportTestMib = int64(1024 * 1024)

// A reporter writing into dir, on a clock the test moves, with fixed Go
// totals and a host that reports the values given.
type memoryReportTestFixture struct {
	reporter *extensionMemoryReporter
	now      time.Time
	host     memoryReportHost
}

func newMemoryReportTestFixture(t *testing.T, settings *memoryReportSettings, dir string) *memoryReportTestFixture {
	t.Helper()
	fixture := &memoryReportTestFixture{
		now: time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC),
		host: memoryReportHost{
			AppVersion:              "2026.12.16-1126789500",
			OsVersion:               "18.2.1",
			DeviceModel:             "iPhone15,2",
			Network:                 "wifi",
			FootprintByteCount:      -1,
			KernelPeakByteCount:     45 * memoryReportTestMib,
			LimitRemainingByteCount: 5 * memoryReportTestMib,
		},
	}
	host := func() string {
		encoded, err := json.Marshal(fixture.host)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	reporter := newExtensionMemoryReporter(settings, dir, host, connect.NewNoopLogger())
	reporter.now = func() time.Time { return fixture.now }
	reporter.processStart = fixture.now
	reporter.readStats = func() *MemoryStats {
		return &MemoryStats{
			TotalRuntimeByteCount: 24 * memoryReportTestMib,
			HeapLiveByteCount:     9 * memoryReportTestMib,
			MemoryLimitByteCount:  32 * memoryReportTestMib,
			StackInuseByteCount:   5 * memoryReportTestMib,
			GoroutineCount:        555,
		}
	}
	// the tests' placeholder devices are not running devices: each reads as
	// a released brake with a session's profile
	reporter.readDevice = func(device *DeviceLocal) memoryReportDeviceView {
		return memoryReportDeviceView{
			Profile: memoryReportProfile{DeviceTargetByteCount: 32 * memoryReportTestMib},
			Brake:   memoryBrakeReport{Enabled: true, State: "released", Events: []memoryBrakeEvent{}},
		}
	}
	fixture.reporter = reporter
	return fixture
}

func (self *memoryReportTestFixture) advance(duration time.Duration) time.Time {
	self.now = self.now.Add(duration)
	return self.now
}

func memoryReportTestRead(t *testing.T, dir string) (*memoryReport, string) {
	t.Helper()
	encoded, err := os.ReadFile(filepath.Join(dir, memoryReportFileName))
	if err != nil {
		t.Fatalf("the report was not written: %v", err)
	}
	var report memoryReport
	if err := json.Unmarshal(encoded, &report); err != nil {
		t.Fatalf("the report is not JSON: %v", err)
	}
	summary, err := os.ReadFile(filepath.Join(dir, memoryReportSummaryFileName))
	if err != nil {
		t.Fatalf("the summary was not written: %v", err)
	}
	return &report, string(summary)
}

// A session on the iOS packet tunnel's device: the report names its 32/32
// profile, its ledger and brake, the host's context, and the summary answers
// each of the owner's checks.
func TestMemoryReportAnswersTheProfileChecksForTheSessionDevice(t *testing.T) {
	dir := t.TempDir()
	fixture := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	reporter := fixture.reporter
	reporter.takePrevious()

	shape := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(32*memoryReportTestMib, "ios")
	settings.HostedIncompatible = true
	settings.AllowProvider = false
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, shape, settings, true)
	reporter.readDevice = func(device *DeviceLocal) memoryReportDeviceView {
		return device.memoryReportView()
	}

	if session, changed := reporter.setDevice(fixture.advance(time.Second), device); session != 1 || !changed {
		t.Fatalf("the first device made session %d (changed %t), want 1", session, changed)
	}
	reporter.noteFootprint(fixture.advance(time.Second), 36*memoryReportTestMib)
	reporter.noteEvent(fixture.now, "tunnel-started", 36*memoryReportTestMib)
	reporter.write("periodic", true)

	report, summary := memoryReportTestRead(t, dir)
	profile := report.Profile
	if profile.DeviceTargetByteCount != 32*memoryReportTestMib || profile.GoSoftLimitByteCount != 32*memoryReportTestMib ||
		profile.RuntimeReserveByteCount != 14*memoryReportTestMib || profile.RuntimeSoftLimitByteCount != 32*memoryReportTestMib ||
		profile.DialLedgerByteCount != memoryReportTestMib || profile.BrakeEngageByteCount != 42*memoryReportTestMib ||
		profile.BrakeReleaseByteCount != 38*memoryReportTestMib || profile.FootprintLimitByteCount != 50*memoryReportTestMib {
		t.Fatalf("the profile is %+v", profile)
	}
	if !report.Ledger.Known || report.Ledger.TargetByteCount != 32*memoryReportTestMib || report.Ledger.TransferRootBudgetByteCount <= 0 ||
		report.Ledger.DialLedgerBudgetByteCount != memoryReportTestMib {
		t.Fatalf("the ledger is %+v", report.Ledger)
	}
	if !report.Brake.Enabled || report.Brake.State != "released" || report.Brake.RootFullByteCount <= 0 {
		t.Fatalf("the brake is %+v", report.Brake)
	}
	if report.Process.Sequence != 1 || report.Process.SessionCount != 1 || report.Process.DeviceClosed ||
		report.Process.SessionStartUnixMillis <= 0 {
		t.Fatalf("the process is %+v", report.Process)
	}
	if report.Host.AppVersion != "2026.12.16-1126789500" || report.Host.DeviceModel != "iPhone15,2" ||
		report.Footprint.KernelPeakByteCount != 45*memoryReportTestMib || report.Footprint.SessionPeak.ByteCount != 36*memoryReportTestMib {
		t.Fatalf("the host and footprint are %+v %+v", report.Host, report.Footprint)
	}
	if report.Build.GoVersion == "" || report.Runtime.GoroutineCount != 555 || len(report.Timeline) != 1 {
		t.Fatalf("the build, runtime and timeline are %+v %+v %+v", report.Build, report.Runtime, report.Timeline)
	}
	for _, want := range []string{
		"1. memory profile",
		"device target 32.0 MiB, Go soft limit 32.0 MiB: target within the soft limit yes",
		"footprint brake engages at 42.0 MiB and releases at or below 38.0 MiB",
		"2. footprint (phys_footprint)",
		"session 1 peak 36.0 MiB at 2026-12-17T08:00:02Z",
		"kernel lifetime peak 45.0 MiB",
		"highest peak 45.0 MiB under the 50.0 MiB kill: yes, margin 5.0 MiB",
		"3. footprint brake",
		"4. windows",
		"5. context",
		"app 2026.12.16-1126789500",
		"on iPhone15,2, network wifi",
		"tunnel-started 1",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("the summary lacks %q:\n%s", want, summary)
		}
	}
}

// The windows' configured sizes are the ones the multi client was built
// with: at the iOS packet tunnel's 32 MiB, quality 5, speed 1 and a limited
// window of half the quality window.
func TestMemoryReportWindowSizesAreTheBuiltMultiClientSettings(t *testing.T) {
	settings := connect.DefaultMultiClientSettings()
	applyMobileLowMemoryMultiClientSettingsForPlatform(settings, 32*memoryReportTestMib, true)
	applyMobileLimitedWindowSettingsForPlatform(settings, 0, 0.5, 32*memoryReportTestMib, true)
	sizes := memoryReportWindowSizesOf(settings)
	if sizes.QualitySize != 5 || sizes.SpeedSize != 1 || sizes.LimitedSizeFraction != 0.5 {
		t.Fatalf("the window sizes at 32 MiB are %+v", sizes)
	}
}

// The footprint's peaks keep their times: the session's starts again with
// each device, the process's does not, and each timeline point holds the
// highest sample since the point before.
func TestMemoryReportKeepsThePeaksWithTheirTimes(t *testing.T) {
	dir := t.TempDir()
	fixture := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	reporter := fixture.reporter
	reporter.takePrevious()
	first := &DeviceLocal{}
	second := &DeviceLocal{}

	reporter.setDevice(fixture.now, first)
	reporter.noteFootprint(fixture.advance(10*time.Second), 30*memoryReportTestMib)
	processPeakTime := fixture.advance(10 * time.Second)
	reporter.noteFootprint(processPeakTime, 47*memoryReportTestMib)
	reporter.noteFootprint(fixture.advance(10*time.Second), 33*memoryReportTestMib)
	firstPoint := reporter.report("periodic", true)

	reporter.setDevice(fixture.advance(time.Minute), second)
	sessionPeakTime := fixture.advance(10 * time.Second)
	reporter.noteFootprint(sessionPeakTime, 41*memoryReportTestMib)
	reporter.noteFootprint(fixture.advance(10*time.Second), 31*memoryReportTestMib)
	report := reporter.report("periodic", true)

	if report.Footprint.ProcessPeak != (memoryReportPeak{ByteCount: 47 * memoryReportTestMib, UnixMillis: processPeakTime.UnixMilli()}) {
		t.Errorf("the process peak is %+v", report.Footprint.ProcessPeak)
	}
	if report.Footprint.SessionPeak != (memoryReportPeak{ByteCount: 41 * memoryReportTestMib, UnixMillis: sessionPeakTime.UnixMilli()}) {
		t.Errorf("the second session's peak is %+v", report.Footprint.SessionPeak)
	}
	if report.Footprint.ByteCount != 31*memoryReportTestMib || report.Process.SessionCount != 2 || report.Footprint.SampleCount != 5 {
		t.Errorf("the footprint is %+v in session %d", report.Footprint, report.Process.SessionCount)
	}
	if len(firstPoint.Timeline) != 1 || firstPoint.Timeline[0].PhysPeakByteCount != 47*memoryReportTestMib ||
		firstPoint.Timeline[0].PhysByteCount != 33*memoryReportTestMib || firstPoint.Timeline[0].Session != 1 {
		t.Errorf("the first point is %+v", firstPoint.Timeline)
	}
	if len(report.Timeline) != 2 || report.Timeline[1].PhysPeakByteCount != 41*memoryReportTestMib || report.Timeline[1].Session != 2 {
		t.Errorf("the second point is %+v", report.Timeline)
	}
	// a point with no sample since the one before holds the last footprint
	if quiet := reporter.report("periodic", true); quiet.Timeline[2].PhysPeakByteCount != 31*memoryReportTestMib {
		t.Errorf("a quiet point is %+v", quiet.Timeline[2])
	}
}

// The brake's transitions are counted across sessions, each kept with its
// session, and each asks the report's goroutine for a write.
func TestMemoryReportCountsTheBrakeAcrossSessions(t *testing.T) {
	fixture := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), t.TempDir())
	reporter := fixture.reporter
	reporter.setDevice(fixture.now, &DeviceLocal{})
	engage := memoryBrakeEvent{Sequence: 1, Transition: "engage", State: "engaged", UnixMillis: 1, FootprintByteCount: 43 * memoryReportTestMib}
	reporter.noteBrakeTransition(engage)
	select {
	case <-reporter.wake:
	default:
		t.Fatal("a transition did not ask for a write")
	}
	reporter.setDevice(fixture.now, &DeviceLocal{})
	for step := 1; step <= 3; step += 1 {
		reporter.noteBrakeTransition(memoryBrakeEvent{Sequence: int64(1 + step), Transition: "restore-step", State: "restoring", RestoreStep: step})
	}
	reporter.noteBrakeTransition(memoryBrakeEvent{Sequence: 5, Transition: "release", State: "released", RestoreStep: 4})
	reporter.noteBrakeTransition(engage)

	brake := reporter.report("periodic", false).Brake
	if brake.EngageCount != 2 || brake.RestoreStepCount != 4 || brake.ReleaseCount != 1 || brake.TransitionCount != 6 ||
		len(brake.Events) != 6 || brake.Events[0].Session != 1 || brake.Events[5].Session != 2 ||
		brake.Events[0].memoryBrakeEvent != engage {
		t.Fatalf("the brake is %+v", brake)
	}
}

// Every ring is full and every host string is as long as it may be: the
// rings keep their newest, count what they dropped, and the files stay small.
func TestMemoryReportStaysBoundedWithEveryRingFull(t *testing.T) {
	dir := t.TempDir()
	settings := defaultMemoryReportSettings()
	fixture := newMemoryReportTestFixture(t, settings, dir)
	reporter := fixture.reporter
	long := strings.Repeat("9", 4*settings.HostStringMaxLength)
	fixture.host.AppVersion, fixture.host.OsVersion, fixture.host.DeviceModel = long, long, long
	fixture.host.Network, fixture.host.LastStopReason = long, long
	reporter.takePrevious()
	reporter.setDevice(fixture.now, &DeviceLocal{})

	for i := range 4 * settings.EventNameCapacity {
		reporter.noteEvent(fixture.advance(time.Second), fmt.Sprintf("event-%d-%s", i, long), int64(30+i%20)*memoryReportTestMib)
	}
	transitionCount := 4 * settings.BrakeEventCapacity
	for i := range transitionCount {
		reporter.noteBrakeTransition(memoryBrakeEvent{
			Sequence: int64(1 + i), Transition: "restore-step", State: "restoring", UnixMillis: fixture.now.UnixMilli(),
			FootprintByteCount: 49 * memoryReportTestMib, RootByteCount: 7 * memoryReportTestMib, RestoreStep: 3,
		})
	}
	pointCount := 3 * settings.TimelineCapacity
	for i := range pointCount {
		reporter.noteFootprint(fixture.advance(settings.Interval), int64(30+i%20)*memoryReportTestMib)
		reporter.write("periodic", true)
	}

	report, summary := memoryReportTestRead(t, dir)
	if len(report.Timeline) != settings.TimelineCapacity || report.TimelineDroppedCount != int64(pointCount-settings.TimelineCapacity) {
		t.Errorf("the timeline kept %d points and dropped %d", len(report.Timeline), report.TimelineDroppedCount)
	}
	if len(report.Brake.Events) != settings.BrakeEventCapacity ||
		report.Brake.DroppedEventCount != int64(transitionCount-settings.BrakeEventCapacity) ||
		report.Brake.Events[len(report.Brake.Events)-1].Sequence != int64(transitionCount) {
		t.Errorf("the brake kept %d transitions and dropped %d", len(report.Brake.Events), report.Brake.DroppedEventCount)
	}
	if len(report.Events) != settings.EventNameCapacity+1 || report.Events[len(report.Events)-1].Name != "other" ||
		report.Events[len(report.Events)-1].Count != int64(3*settings.EventNameCapacity) {
		t.Errorf("the events are %d, the last %+v", len(report.Events), report.Events[len(report.Events)-1])
	}
	for _, name := range []string{report.Host.AppVersion, report.Host.OsVersion, report.Host.DeviceModel, report.Host.Network, report.Host.LastStopReason} {
		if len(name) != settings.HostStringMaxLength {
			t.Errorf("a host string kept %d characters, want %d", len(name), settings.HostStringMaxLength)
		}
	}
	for _, event := range report.Events {
		if memoryReportEventNameMaxLength < len(event.Name) {
			t.Errorf("an event name kept %d characters", len(event.Name))
		}
	}
	encoded, err := os.ReadFile(filepath.Join(dir, memoryReportFileName))
	if err != nil {
		t.Fatal(err)
	}
	if 64*1024 < len(encoded) {
		t.Errorf("the full report is %d bytes, over 64 KiB", len(encoded))
	}
	if 16*1024 < len(summary) {
		t.Errorf("the full summary is %d bytes, over 16 KiB", len(summary))
	}
}

// The host's strings are cut to plain characters, and its unknown fields
// left out.
func TestMemoryReportCutsTheHostsStrings(t *testing.T) {
	host := parseMemoryReportHost(
		`{"app_version":"2026.12.16-1\n[memory] forged","device_model":"iPhone15,2\u0000","account":"secret","kernel_peak_bytes":-7}`,
		64,
	)
	if host.AppVersion != "2026.12.16-1memory forged" || host.DeviceModel != "iPhone15,2" || host.KernelPeakByteCount != -1 {
		t.Fatalf("the host is %+v", host)
	}
	if parseMemoryReportHost("not json", 64) != (memoryReportHost{}) {
		t.Fatal("a host that is not JSON gave values")
	}
	if name := memoryReportEventName("Tunnel Started!"); name != "tunnelstarted" {
		t.Fatalf("the event name is %q", name)
	}
	if name := memoryReportEventName("\u00e9"); name != "other" {
		t.Fatalf("the event name of nothing plain is %q", name)
	}
}

// The lifecycle edges write the report at once; the others wait for the
// interval.
func TestMemoryReportWritesAtTheLifecycleEdges(t *testing.T) {
	fixture := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), t.TempDir())
	for _, name := range []string{"tunnel-started", "tunnel-stopped", "network-changed", "deinit"} {
		if !fixture.reporter.noteEvent(fixture.now, name, 0) {
			t.Errorf("%s does not write the report", name)
		}
	}
	for _, name := range []string{"periodic", "sleep", "pressure-before-free"} {
		if fixture.reporter.noteEvent(fixture.now, name, 0) {
			t.Errorf("%s writes the report", name)
		}
	}
}

// A process killed while running leaves its last report: the next process
// keeps it beside its own, numbers itself after it and says it ended while
// running. One that stopped its tunnel last says so.
func TestMemoryReportSaysHowThePreviousProcessEnded(t *testing.T) {
	dir := t.TempDir()
	killed := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	killed.reporter.takePrevious()
	killed.reporter.setDevice(killed.now, &DeviceLocal{})
	peakTime := killed.advance(time.Minute)
	killed.reporter.noteFootprint(peakTime, 49*memoryReportTestMib)
	killed.reporter.noteBrakeTransition(memoryBrakeEvent{Sequence: 1, Transition: "engage", State: "engaged"})
	killed.reporter.write("periodic", true)

	next := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	next.reporter.takePrevious()
	next.reporter.write("process-start", false)
	report, summary := memoryReportTestRead(t, dir)
	previous := report.Previous
	if previous == nil || !previous.Readable || previous.Stopped || previous.ProcessSequence != 1 ||
		previous.ProcessPeak != (memoryReportPeak{ByteCount: 49 * memoryReportTestMib, UnixMillis: peakTime.UnixMilli()}) ||
		previous.BrakeEngageCount != 1 || previous.KernelPeakByteCount != 45*memoryReportTestMib || report.Process.Sequence != 2 {
		t.Fatalf("the report is process %d with previous %+v", report.Process.Sequence, previous)
	}
	if _, err := os.Stat(filepath.Join(dir, memoryReportPreviousFileName)); err != nil {
		t.Fatalf("the previous report was not kept: %v", err)
	}
	if !strings.Contains(summary, "previous extension process 1:") || !strings.Contains(summary, "it recorded no stop after its last report") {
		t.Fatalf("the summary does not say the previous process ended while running:\n%s", summary)
	}

	next.host.LastStopReason = "user-disabled"
	next.reporter.noteEvent(next.now, "tunnel-stopped", 0)
	next.reporter.write("tunnel-stopped", false)
	third := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	third.reporter.takePrevious()
	third.reporter.write("process-start", false)
	report, summary = memoryReportTestRead(t, dir)
	if report.Previous == nil || !report.Previous.Stopped || report.Previous.LastStopReason != "user-disabled" || report.Process.Sequence != 3 {
		t.Fatalf("the report is process %d with previous %+v", report.Process.Sequence, report.Previous)
	}
	if !strings.Contains(summary, "it ended after its tunnel stopped (last stop reason user-disabled)") {
		t.Fatalf("the summary does not say the previous process stopped:\n%s", summary)
	}

	if err := os.WriteFile(filepath.Join(dir, memoryReportFileName), []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	unreadable := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	unreadable.reporter.takePrevious()
	if report := unreadable.reporter.report("process-start", false); report.Previous == nil || report.Previous.Readable || report.Process.Sequence != 1 {
		t.Fatalf("after an unreadable report the report is process %d with previous %+v", report.Process.Sequence, report.Previous)
	}
}

// The upload masks every line it carries (logRedactor.maskLogLine). The
// report holds nothing the mask takes, so the files arrive as written.
func TestMemoryReportFilesSurviveTheUploadMask(t *testing.T) {
	dir := t.TempDir()
	fixture := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	fixture.host.LastStopReason = "user-disabled"
	reporter := fixture.reporter
	reporter.takePrevious()
	reporter.setDevice(fixture.now, &DeviceLocal{})
	reporter.noteEvent(fixture.advance(time.Second), "network-changed", 38*memoryReportTestMib)
	reporter.noteBrakeTransition(memoryBrakeEvent{Sequence: 1, Transition: "engage", State: "engaged", UnixMillis: fixture.now.UnixMilli(), FootprintByteCount: 42 * memoryReportTestMib})
	for range 10 {
		reporter.noteFootprint(fixture.advance(time.Minute), 41*memoryReportTestMib)
		reporter.write("periodic", true)
	}

	redactor, err := newLogRedactor()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{memoryReportFileName, memoryReportSummaryFileName} {
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasSuffix(content, []byte("\n")) {
			t.Errorf("%s does not end its last line, which the upload leaves out", name)
		}
		for _, line := range strings.SplitAfter(string(content), "\n") {
			if masked := redactor.maskLogLine(line); masked != line {
				t.Errorf("the upload masks %s's line\n%q\nto\n%q", name, line, masked)
			}
		}
	}
}

// The extension's upload, made from the shared log root, carries the report,
// its summary first of all, and the previous process's report.
func TestMemoryReportLeadsTheUpload(t *testing.T) {
	restoreTestingLogDir(t)
	root := t.TempDir()
	modTime := time.Now().Add(-time.Hour)
	extensionName := "urnetwork.host.user.log.INFO.20261217-000000.202"
	writeTestingUploadLogFile(t, filepath.Join(root, "extension"), extensionName, "extension line\n", modTime)
	writeTestingUploadLogFile(t, filepath.Join(root, "app"), "exit-diagnostics.txt", "an exit\n", modTime.Add(time.Minute))
	if err := SetLogDirForProcess(root, "extension"); err != nil {
		t.Fatalf("SetLogDirForProcess: %v", err)
	}
	dir := filepath.Join(root, "extension")
	first := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	first.reporter.takePrevious()
	first.reporter.write("periodic", false)
	second := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), dir)
	second.reporter.takePrevious()
	second.reporter.write("upload-logs", false)

	zipPath, err := zipUploadLogs(uploadLogsMaxByteCount, nil, connect.DefaultLogger())
	if err != nil {
		t.Fatalf("zipUploadLogs = %v", err)
	}
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zipReader, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	entryNames := []string{}
	for _, file := range zipReader.File {
		entryNames = append(entryNames, file.Name)
	}
	if len(entryNames) == 0 || entryNames[0] != "extension/"+memoryReportSummaryFileName {
		t.Fatalf("the upload's entries are %v, want the summary first", entryNames)
	}
	for _, want := range []string{
		"extension/" + memoryReportFileName,
		"extension/" + memoryReportPreviousFileName,
		"app/exit-diagnostics.txt",
	} {
		if !slices.Contains(entryNames, want) {
			t.Errorf("the upload lacks %s: %v", want, entryNames)
		}
	}
	for _, name := range entryNames {
		if strings.HasSuffix(name, ".tmp") {
			t.Errorf("the upload carries a write in progress, %s", name)
		}
	}
}

// The brake's transition reaches the process's reporter through its hook.
func TestMemoryReportHearsTheBrakeThroughItsHook(t *testing.T) {
	fixture := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), t.TempDir())
	if !activeExtensionMemoryReporter.CompareAndSwap(nil, fixture.reporter) {
		t.Fatal("another reporter is active")
	}
	defer activeExtensionMemoryReporter.Store(nil)

	// the process's gauges, which the sample below also feeds
	previousCurrent, previousPeak := mobilePhysicalFootprintCurrent.Load(), mobilePhysicalFootprintPeak.Load()
	defer func() {
		mobilePhysicalFootprintCurrent.Store(previousCurrent)
		mobilePhysicalFootprintPeak.Store(previousPeak)
	}()

	brake := newMemoryBrake(memoryBrakeTestIosSettings(), connect.NewNoopLogger(), connect.NewTransferMemoryBudget(8*memoryReportTestMib), nil)
	footprint := 43*memoryReportTestMib + 12345
	brake.observe(time.Unix(1_000_000, 0), footprint)
	recordMobilePhysicalFootprint(footprint)

	report := fixture.reporter.report("periodic", false)
	if !slices.ContainsFunc(report.Brake.Events, func(event memoryReportBrakeEvent) bool {
		return event.Transition == "engage" && event.FootprintByteCount == footprint
	}) {
		t.Fatalf("the reporter did not hear the brake engage: %+v", report.Brake)
	}
	if report.Footprint.ProcessPeak.ByteCount < footprint {
		t.Fatalf("the reporter did not hear the footprint sample: %+v", report.Footprint)
	}
}

// The report never keeps a session's device alive: once the host lets the
// device go, the collector takes it, and the report reads the session as
// stopped with the profile it last read.
func TestMemoryReportDoesNotKeepTheDeviceAlive(t *testing.T) {
	fixture := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), t.TempDir())
	reporter := fixture.reporter
	func() {
		device := &DeviceLocal{}
		reporter.setDevice(fixture.now, device)
		if report := reporter.report("periodic", false); report.Process.DeviceClosed || report.Profile.DeviceTargetByteCount != 32*memoryReportTestMib {
			t.Fatalf("the live session reads %+v %+v", report.Process, report.Profile)
		}
	}()
	runtime.GC()
	runtime.GC()
	if reporter.device.Value() != nil {
		t.Fatal("the report kept the device alive")
	}
	report := reporter.report("periodic", false)
	if !report.Process.DeviceClosed || report.Process.SessionCount != 1 || report.Profile.DeviceTargetByteCount != 32*memoryReportTestMib {
		t.Fatalf("the session whose device is gone reads %+v %+v", report.Process, report.Profile)
	}
}

// A timeline point counts the brake's transitions since the point before, so
// a brake that engaged and released inside one interval still shows there.
func TestMemoryReportTimelineShowsTheBrakeInsideAnInterval(t *testing.T) {
	fixture := newMemoryReportTestFixture(t, defaultMemoryReportSettings(), t.TempDir())
	reporter := fixture.reporter
	reporter.setDevice(fixture.now, &DeviceLocal{})
	reporter.noteBrakeTransition(memoryBrakeEvent{Sequence: 1, Transition: "engage", State: "engaged"})
	reporter.noteBrakeTransition(memoryBrakeEvent{Sequence: 2, Transition: "release", State: "released", RestoreStep: 1})
	reporter.noteFootprint(fixture.advance(time.Minute), 43*memoryReportTestMib)
	reporter.report("periodic", true)
	reporter.noteFootprint(fixture.advance(time.Minute), 33*memoryReportTestMib)
	report := reporter.report("periodic", true)
	if len(report.Timeline) != 2 || report.Timeline[0].BrakeTransitionCount != 2 || report.Timeline[1].BrakeTransitionCount != 0 {
		t.Fatalf("the timeline is %+v", report.Timeline)
	}
	if summary := report.summary(reporter.settings); !strings.Contains(summary, " 43.0* ") && !strings.Contains(summary, " 43.0*\n") {
		t.Fatalf("the summary does not mark the interval the brake engaged in:\n%s", summary)
	}
}

// A reporter with its timeline full, a report's longest part, and the report
// written; the fixture is its last process's.
func memoryReportTestFullTimeline(t *testing.T, dir string) (*memoryReportTestFixture, int64) {
	t.Helper()
	settings := defaultMemoryReportSettings()
	fixture := newMemoryReportTestFixture(t, settings, dir)
	fixture.reporter.takePrevious()
	fixture.reporter.setDevice(fixture.now, &DeviceLocal{})
	for i := range settings.TimelineCapacity {
		fixture.reporter.noteFootprint(fixture.advance(settings.Interval), int64(30+i%20)*memoryReportTestMib)
		fixture.reporter.write("periodic", true)
	}
	info, err := os.Stat(filepath.Join(dir, memoryReportFileName))
	if err != nil {
		t.Fatal(err)
	}
	return fixture, info.Size()
}

// A process's start reads the previous process's report for a dozen fields.
// It allocates one buffer of the file's size and little beside it; it read
// the file into a buffer regrown to more than twice its size and decoded the
// whole timeline, 77 KiB for a 23-KiB report.
func TestMemoryReportPreviousReadCostsAboutTheFile(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	dir := t.TempDir()
	_, fileByteCount := memoryReportTestFullTimeline(t, dir)
	settings := defaultMemoryReportSettings()
	byteCount, _ := scratchDeviceAllocationsPerCall(50, func() {
		previous, found := readMemoryReportPrevious(filepath.Join(dir, memoryReportFileName), settings.PreviousMaxByteCount, settings.QuickDeathWindow)
		if !found || !previous.Readable {
			t.Fatal("the previous report did not read")
		}
	})
	t.Logf("reading a report of %d bytes allocates %.0f bytes", fileByteCount, byteCount)
	if 1.5*float64(fileByteCount) < byteCount {
		t.Errorf("reading a report of %d bytes allocates %.0f bytes", fileByteCount, byteCount)
	}
}

// A write streams the report into the file: beside building the report and
// its summary it allocates less than half the json's size. It allocated a copy
// of the json, and one of the summary.
func TestMemoryReportWriteCopiesNoJson(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	dir := t.TempDir()
	fixture, fileByteCount := memoryReportTestFullTimeline(t, dir)
	reporter := fixture.reporter
	const count = 50
	buildByteCount, _ := scratchDeviceAllocationsPerCall(count, func() {
		reporter.report("tunnel-started", false).summary(reporter.settings)
	})
	writeByteCount, _ := scratchDeviceAllocationsPerCall(count, func() {
		reporter.write("tunnel-started", false)
	})
	t.Logf("a write of %d bytes of json allocates %.0f bytes, %.0f of them to build the report and its summary", fileByteCount, writeByteCount, buildByteCount)
	if float64(fileByteCount)/2 < writeByteCount-buildByteCount {
		t.Errorf("a write of %d bytes of json allocates %.0f bytes beside the report and its summary", fileByteCount, writeByteCount-buildByteCount)
	}
}

// A write with encoding/json's pools empty, as a phone's collector leaves
// them between two writes (it runs many times a minute): beside building the
// report and its summary it allocates less than half the json's size, and the
// file holds json.Encoder's bytes. The write encoded the report in a pooled
// buffer, and with the pool empty grew a new one to the json's size, 114 KB
// for 23 KB of json; under -race, whose pools drop a quarter of what is put
// back, the warm measure above saw that in about one write of four.
func TestMemoryReportWriteCopiesNoJsonWithThePoolsEmpty(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	dir := t.TempDir()
	fixture, fileByteCount := memoryReportTestFullTimeline(t, dir)
	reporter := fixture.reporter
	const count = 20
	before := scratchDeviceReadAllocProfile()
	for range count {
		// two collections empty every sync.Pool
		runtime.GC()
		runtime.GC()
		reporter.write("tunnel-started", false)
	}
	after := scratchDeviceReadAllocProfile()
	writeSites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)),
		"github.com/urnetwork/sdk/v2026.(*extensionMemoryReporter).write")
	besideSites := []*scratchDeviceAllocSite{}
	for _, site := range writeSites {
		if !scratchDeviceStackHas(site.functions,
			"github.com/urnetwork/sdk/v2026.(*extensionMemoryReporter).report",
			"github.com/urnetwork/sdk/v2026.(*memoryReport).summary",
		) {
			besideSites = append(besideSites, site)
		}
	}
	besideAllocBytes, _, _ := scratchDeviceSitesSum(besideSites)
	besideByteCount := float64(besideAllocBytes) / count
	t.Logf("with the pools empty a write of %d bytes of json allocates %.0f bytes beside the report and its summary; top call sites:\n%s",
		fileByteCount, besideByteCount, scratchDeviceTopCallSites(besideSites, 8))
	if float64(fileByteCount)/2 < besideByteCount {
		t.Errorf("with the pools empty a write of %d bytes of json allocates %.0f bytes beside the report and its summary", fileByteCount, besideByteCount)
	}

	// the bytes are json.Encoder's: v1's encoding of the report, and a newline
	encoded, err := os.ReadFile(filepath.Join(dir, memoryReportFileName))
	if err != nil {
		t.Fatal(err)
	}
	var report memoryReport
	if err := json.Unmarshal(encoded, &report); err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err := json.NewEncoder(&want).Encode(&report); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded, want.Bytes()) {
		t.Errorf("the report's file is not json.Encoder's bytes:\n%s\nwant\n%s", encoded, want.Bytes())
	}
}

// The report as json for the host (ExtensionMemoryReportJson), with
// encoding/json's pools empty as a phone's collector leaves them: beside
// building the report it allocates about the json once, its string, and the
// string is json.Marshal's. json.Marshal grew a pooled buffer from nothing to
// the json's size and copied the json out of it, and the string copied it
// again: 162 KB for 23 KB of json.
func TestMemoryReportJsonIsTheJsonOnceWithThePoolsEmpty(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	fixture, _ := memoryReportTestFullTimeline(t, t.TempDir())
	reporter := fixture.reporter
	const count = 20
	var encoded string
	before := scratchDeviceReadAllocProfile()
	for range count {
		// two collections empty every sync.Pool
		runtime.GC()
		runtime.GC()
		encoded = reporter.reportJson("query")
	}
	after := scratchDeviceReadAllocProfile()
	// report, and not reportJson, which its name starts
	const reportFunction = "github.com/urnetwork/sdk/v2026.(*extensionMemoryReporter).report"
	besideSites := []*scratchDeviceAllocSite{}
	for _, site := range scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)),
		"github.com/urnetwork/sdk/v2026.(*extensionMemoryReporter).reportJson") {
		if !slices.ContainsFunc(site.functions, func(function string) bool {
			return function == reportFunction || strings.HasPrefix(function, reportFunction+".")
		}) {
			besideSites = append(besideSites, site)
		}
	}
	besideAllocBytes, _, _ := scratchDeviceSitesSum(besideSites)
	besideByteCount := float64(besideAllocBytes) / count
	t.Logf("with the pools empty the report as %d bytes of json allocates %.0f bytes beside the report; top call sites:\n%s",
		len(encoded), besideByteCount, scratchDeviceTopCallSites(besideSites, 8))
	if 1.5*float64(len(encoded)) < besideByteCount {
		t.Errorf("with the pools empty the report as %d bytes of json allocates %.0f bytes beside the report", len(encoded), besideByteCount)
	}
	want, err := json.Marshal(reporter.report("query", false))
	if err != nil {
		t.Fatal(err)
	}
	if encoded != string(want) {
		t.Errorf("the report's json is not json.Marshal's:\n%s\nwant\n%s", encoded, want)
	}
}

// A report past PreviousMaxByteCount is not read whole: it is an unreadable
// previous report, as before.
func TestMemoryReportPreviousPastItsBoundIsUnreadable(t *testing.T) {
	dir := t.TempDir()
	_, fileByteCount := memoryReportTestFullTimeline(t, dir)
	path := filepath.Join(dir, memoryReportFileName)
	for _, c := range []struct {
		maxByteCount int64
		readable     bool
	}{
		{maxByteCount: fileByteCount, readable: true},
		{maxByteCount: fileByteCount / 2, readable: false},
		{maxByteCount: 0, readable: false},
		{maxByteCount: -1, readable: false},
	} {
		previous, found := readMemoryReportPrevious(path, c.maxByteCount, 0)
		if !found || previous.Readable != c.readable {
			t.Errorf("a report of %d bytes read up to %d: found %t, readable %t, want %t", fileByteCount, c.maxByteCount, found, previous.Readable, c.readable)
		}
	}
}
