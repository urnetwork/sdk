package sdk

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The brake's report names every transition the brake made, in order, with
// the time of the sample that made it, that sample and the root's total after
// it: an engage, three restore steps and the release that is the last step.
// Before the report a run had only the footprint to infer them from.
func TestMemoryBrakeReportRecordsEveryTransitionInOrder(t *testing.T) {
	const rootByteCount = 8 * memoryBrakeTestMib
	root := connect.NewTransferMemoryBudget(rootByteCount)
	settings := memoryBrakeTestIosSettings()
	brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
	start := time.Unix(1_000_000, 0)

	if report := brake.report(); !report.Enabled || report.State != "released" || report.TransitionCount != 0 ||
		len(report.Events) != 0 || report.EngageByteCount != 42*memoryBrakeTestMib ||
		report.ReleaseByteCount != 38*memoryBrakeTestMib || report.RootByteCount != rootByteCount ||
		report.RootFullByteCount != rootByteCount {
		t.Fatalf("a brake that never engaged reports %+v", report)
	}

	brake.observe(start, 43*memoryBrakeTestMib)
	if report := brake.report(); report.State != "engaged" || report.EngageCount != 1 || report.RootByteCount != rootByteCount/2 {
		t.Fatalf("the engaged brake reports %+v", report)
	}
	quiet := start.Add(time.Second)
	brake.observe(quiet, 30*memoryBrakeTestMib)
	releasedAt := quiet.Add(settings.ReleaseHold)
	brake.observe(releasedAt, 31*memoryBrakeTestMib)
	for step := 1; step <= 3; step += 1 {
		brake.observe(releasedAt.Add(time.Duration(step)*settings.RestoreStepInterval), ByteCount(31+step)*memoryBrakeTestMib)
	}

	report := brake.report()
	if report.State != "released" || report.EngageCount != 1 || report.RestoreStepCount != 4 || report.ReleaseCount != 1 ||
		report.TransitionCount != 5 || report.DroppedEventCount != 0 || report.RootByteCount != rootByteCount {
		t.Fatalf("after a full release the brake reports %+v", report)
	}
	want := []memoryBrakeEvent{
		{Sequence: 1, Transition: "engage", State: "engaged", UnixMillis: start.UnixMilli(),
			FootprintByteCount: 43 * memoryBrakeTestMib, RootByteCount: rootByteCount / 2},
		{Sequence: 2, Transition: "restore-step", State: "restoring", UnixMillis: releasedAt.UnixMilli(),
			FootprintByteCount: 31 * memoryBrakeTestMib, RootByteCount: rootByteCount * 5 / 8, RestoreStep: 1},
		{Sequence: 3, Transition: "restore-step", State: "restoring", UnixMillis: releasedAt.Add(2 * time.Second).UnixMilli(),
			FootprintByteCount: 32 * memoryBrakeTestMib, RootByteCount: rootByteCount * 6 / 8, RestoreStep: 2},
		{Sequence: 4, Transition: "restore-step", State: "restoring", UnixMillis: releasedAt.Add(4 * time.Second).UnixMilli(),
			FootprintByteCount: 33 * memoryBrakeTestMib, RootByteCount: rootByteCount * 7 / 8, RestoreStep: 3},
		{Sequence: 5, Transition: "release", State: "released", UnixMillis: releasedAt.Add(6 * time.Second).UnixMilli(),
			FootprintByteCount: 34 * memoryBrakeTestMib, RootByteCount: rootByteCount, RestoreStep: 4},
	}
	if len(report.Events) != len(want) {
		t.Fatalf("the report kept %d transitions, want %d: %+v", len(report.Events), len(want), report.Events)
	}
	for index := range want {
		if report.Events[index] != want[index] {
			t.Fatalf("transition %d is %+v, want %+v", index+1, report.Events[index], want[index])
		}
	}
}

// The history is bounded: past 64 transitions the report keeps the last 64,
// oldest first, and counts what it dropped; the counters keep every one.
func TestMemoryBrakeReportKeepsTheLastTransitions(t *testing.T) {
	root := connect.NewTransferMemoryBudget(8 * memoryBrakeTestMib)
	settings := memoryBrakeTestIosSettings()
	// release at the first quiet sample, in one step
	settings.ReleaseHold, settings.RestoreStepCount = 0, 1
	brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
	start := time.Unix(1_000_000, 0)
	const cycles = 70
	for cycle := 0; cycle < cycles; cycle += 1 {
		brake.observe(start.Add(time.Duration(2*cycle)*time.Second), 42*memoryBrakeTestMib)
		brake.observe(start.Add(time.Duration(2*cycle+1)*time.Second), 30*memoryBrakeTestMib)
	}
	report := brake.report()
	if report.TransitionCount != 2*cycles || report.EngageCount != cycles || report.ReleaseCount != cycles ||
		report.RestoreStepCount != cycles || report.DroppedEventCount != 2*cycles-memoryBrakeEventCapacity ||
		len(report.Events) != memoryBrakeEventCapacity {
		t.Fatalf("after %d cycles the brake reports %d transitions, %d kept, %d dropped (%d/%d/%d)", cycles,
			report.TransitionCount, len(report.Events), report.DroppedEventCount, report.EngageCount, report.ReleaseCount, report.RestoreStepCount)
	}
	for index, event := range report.Events {
		sequence := int64(2*cycles-memoryBrakeEventCapacity+1) + int64(index)
		transition := "release"
		if sequence%2 == 1 {
			transition = "engage"
		}
		if event.Sequence != sequence || event.Transition != transition ||
			event.UnixMillis != start.Add(time.Duration(sequence-1)*time.Second).UnixMilli() {
			t.Fatalf("kept transition %d is %+v, want sequence %d %s", index, event, sequence, transition)
		}
	}
}

// A device whose settings leave the brake off reports it off, as JSON with
// an empty history, and its state reads off.
func TestMemoryBrakeReportOfADeviceWithoutABrake(t *testing.T) {
	device := &DeviceLocal{}
	var report memoryBrakeReport
	if err := json.Unmarshal([]byte(device.memoryBrakeJson()), &report); err != nil {
		t.Fatalf("the report is not JSON: %v", err)
	}
	if report.Enabled || report.State != "off" || report.Events == nil || len(report.Events) != 0 ||
		device.memoryBrake.stateName() != "off" {
		t.Fatalf("a device without a brake reports %+v", report)
	}
	if !strings.Contains(device.memoryBrakeJson(), `"events":[]`) {
		t.Fatalf("the report's history is not an empty list: %s", device.memoryBrakeJson())
	}
}

// Reports read while the brake's goroutine records transitions: every report
// is one consistent history, with each sequence after the one before.
func TestMemoryBrakeReportIsSafeWhileTheBrakeRuns(t *testing.T) {
	root := connect.NewTransferMemoryBudget(8 * memoryBrakeTestMib)
	settings := memoryBrakeTestIosSettings()
	settings.ReleaseHold, settings.RestoreStepCount = 0, 1
	brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
	start := time.Unix(1_000_000, 0)
	var wait sync.WaitGroup
	wait.Add(1)
	go func() {
		defer wait.Done()
		for cycle := 0; cycle < 500; cycle += 1 {
			brake.observe(start.Add(time.Duration(2*cycle)*time.Second), 42*memoryBrakeTestMib)
			brake.observe(start.Add(time.Duration(2*cycle+1)*time.Second), 30*memoryBrakeTestMib)
		}
	}()
	for read := 0; read < 200; read += 1 {
		report := brake.report()
		for index := 1; index < len(report.Events); index += 1 {
			if report.Events[index].Sequence != report.Events[index-1].Sequence+1 {
				t.Fatalf("a report mixed two histories: %+v", report.Events)
			}
		}
		if state := brake.stateName(); state != "engaged" && state != "released" {
			t.Fatalf("the brake's state read %q", state)
		}
	}
	wait.Wait()
}

// Stays parked until its goroutine profile has been written.
//
//go:noinline
func goroutineProfileFixture(started *sync.WaitGroup, release <-chan struct{}) {
	started.Done()
	<-release
}

// The goroutine profile counts the goroutines of each distinct stack (debug=1)
// into a private file that replaces any file there: three goroutines parked
// at one site are one record of three.
func TestWriteGoroutineProfileAggregatesByStack(t *testing.T) {
	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(3)
	for i := 0; i < 3; i += 1 {
		go goroutineProfileFixture(&started, release)
	}
	started.Wait()
	t.Cleanup(func() { close(release) })

	path := filepath.Join(t.TempDir(), "goroutines.txt")
	if err := os.WriteFile(path, []byte("stale"), 0o666); err != nil {
		t.Fatalf("write stale destination: %v", err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatalf("broaden stale destination: %v", err)
	}
	if err := writeGoroutineProfile(path); err != nil {
		t.Fatalf("writeGoroutineProfile: %v", err)
	}
	profile, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read profile: %v", err)
	}
	text := string(profile)
	if !strings.HasPrefix(text, "goroutine profile: total ") || strings.Contains(text, "stale") {
		t.Fatalf("the profile is not a fresh debug=1 goroutine profile: %.200q", text)
	}
	found := false
	for _, record := range strings.Split(text, "\n\n") {
		header := regexp.MustCompile(`(?m)^(\d+) @`).FindStringSubmatch(record)
		if header != nil && strings.Contains(record, "goroutineProfileFixture") {
			count, _ := strconv.Atoi(header[1])
			found = count == 3
		}
	}
	if !found {
		t.Fatalf("the three parked goroutines are not one record of three:\n%s", text)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the profile is not private: %v %v", info, err)
	}
	if err := writeGoroutineProfile(filepath.Join(t.TempDir(), "missing", "goroutines.txt")); !os.IsNotExist(err) {
		t.Fatalf("a missing directory returned %v, want not exist", err)
	}
}
