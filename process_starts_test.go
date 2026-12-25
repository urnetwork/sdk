package sdk

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A restart loop's starts show in the line of the next start: the earlier
// starts in each window and the latest ones by how long before it they were.
func TestProcessStartsCountTheEarlierStartsOfTheDirectory(t *testing.T) {
	logDir := t.TempDir()
	settings := defaultProcessStartSettings()
	startTime := time.Unix(1_700_000_000, 0)

	// a life every 5 s for 2 minutes, an older one 30 minutes back, and one
	// 3 hours back
	pid := 100
	starts := []time.Time{
		startTime.Add(-3 * time.Hour),
		startTime.Add(-30 * time.Minute),
	}
	for i := 24; 1 <= i; i -= 1 {
		starts = append(starts, startTime.Add(-time.Duration(i)*5*time.Second))
	}
	for _, start := range starts {
		pid += 1
		if _, err := noteProcessStart(logDir, start, pid, settings); err != nil {
			t.Fatalf("noting a start: %v", err)
		}
	}

	summary, err := noteProcessStart(logDir, startTime, 999, settings)
	if err != nil {
		t.Fatalf("noting the start: %v", err)
	}
	if count := summary.earlierCountWithin(settings.RecentWindow); count != 24 {
		t.Errorf("earlier starts in the recent window = %d, want 24", count)
	}
	if count := summary.earlierCountWithin(settings.LongWindow); count != 25 {
		t.Errorf("earlier starts in the long window = %d, want 25", count)
	}
	if count := len(summary.earlierStarts); count != 26 {
		t.Errorf("earlier starts kept = %d, want 26", count)
	}
	line := summary.String()
	for _, want := range []string{
		"process start pid 999: 24 earlier starts in the last 10m0s, 25 in the last 1h0m0s, 26 kept",
		// the newest first, by pid and seconds before this start
		"the latest before this one (pid -s): 126-5s 125-10s 124-15s",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("line %q lacks %q", line, want)
		}
	}
	// ListStartCount bounds the list
	_, list, _ := strings.Cut(line, "(pid -s):")
	if count := len(strings.Fields(list)); count != settings.ListStartCount {
		t.Errorf("line %q lists %d starts, want %d", line, count, settings.ListStartCount)
	}
}

// The file keeps the newest MaxStartCount starts within MaxAge, so a long
// restart loop never grows it.
func TestProcessStartsKeepTheFileBounded(t *testing.T) {
	logDir := t.TempDir()
	settings := defaultProcessStartSettings()
	settings.MaxStartCount = 8
	settings.MaxAge = time.Hour
	startTime := time.Unix(1_700_000_000, 0)

	for i := range 50 {
		if _, err := noteProcessStart(logDir, startTime.Add(time.Duration(i)*time.Second), 1000+i, settings); err != nil {
			t.Fatalf("noting a start: %v", err)
		}
	}
	data, err := os.ReadFile(filepath.Join(logDir, processStartsFileName))
	if err != nil {
		t.Fatalf("reading the history: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != settings.MaxStartCount {
		t.Fatalf("history holds %d starts, want %d: %q", len(lines), settings.MaxStartCount, data)
	}
	// oldest first, the last start last
	if want := fmt.Sprintf("%d %d", startTime.Add(49*time.Second).Unix(), 1049); lines[len(lines)-1] != want {
		t.Errorf("last line %q, want %q", lines[len(lines)-1], want)
	}
	if want := fmt.Sprintf("%d %d", startTime.Add(42*time.Second).Unix(), 1042); lines[0] != want {
		t.Errorf("first line %q, want %q", lines[0], want)
	}

	// a start two hours on drops every start older than MaxAge
	summary, err := noteProcessStart(logDir, startTime.Add(2*time.Hour), 2000, settings)
	if err != nil {
		t.Fatalf("noting a start: %v", err)
	}
	if count := len(summary.earlierStarts); count != 0 {
		t.Errorf("earlier starts kept = %d, want 0", count)
	}
}

// A damaged line, a start after this one (the clock set back) and an
// oversized file are skipped; the history goes on.
func TestProcessStartsSkipDamagedLines(t *testing.T) {
	logDir := t.TempDir()
	settings := defaultProcessStartSettings()
	startTime := time.Unix(1_700_000_000, 0)

	content := strings.Join([]string{
		"not a start",
		fmt.Sprintf("%d", startTime.Add(-20*time.Second).Unix()),
		fmt.Sprintf("%d 41", startTime.Add(-10*time.Second).Unix()),
		fmt.Sprintf("%d x", startTime.Add(-9*time.Second).Unix()),
		strings.Repeat("9", 2*processStartLineMaxByteCount),
		fmt.Sprintf("%d 43", startTime.Add(time.Hour).Unix()),
		fmt.Sprintf("%d 42", startTime.Add(-5*time.Second).Unix()),
	}, "\n")
	if err := os.WriteFile(filepath.Join(logDir, processStartsFileName), []byte(content), LocalStorageFilePermissions); err != nil {
		t.Fatalf("writing the history: %v", err)
	}

	summary, err := noteProcessStart(logDir, startTime, 50, settings)
	if err != nil {
		t.Fatalf("noting the start: %v", err)
	}
	pids := []int{}
	for _, start := range summary.earlierStarts {
		pids = append(pids, start.pid)
	}
	if fmt.Sprint(pids) != "[42 41]" {
		t.Errorf("earlier starts' pids = %v, want [42 41]", pids)
	}
}

// Non-positive MaxStartCount keeps no history.
func TestProcessStartsOffWritesNoFile(t *testing.T) {
	logDir := t.TempDir()
	settings := defaultProcessStartSettings()
	settings.MaxStartCount = 0

	summary, err := noteProcessStart(logDir, time.Unix(1_700_000_000, 0), 7, settings)
	if err != nil {
		t.Fatalf("noting the start: %v", err)
	}
	if _, err := os.Stat(filepath.Join(logDir, processStartsFileName)); !os.IsNotExist(err) {
		t.Errorf("history file exists with the history off: %v", err)
	}
	if !strings.Contains(summary.String(), "0 kept") {
		t.Errorf("line %q, want no earlier starts", summary.String())
	}
}

// Glog's retention never takes the history for a log file.
func TestProcessStartsSurviveLogRetention(t *testing.T) {
	logDir := t.TempDir()
	if _, err := noteProcessStart(logDir, time.Unix(1_700_000_000, 0), 7, defaultProcessStartSettings()); err != nil {
		t.Fatalf("noting the start: %v", err)
	}
	clearOldLogsWithSettings(logDir, &logRetentionSettings{MaxProcessCount: 1, MaxByteCount: 1})
	if _, err := os.Stat(filepath.Join(logDir, processStartsFileName)); err != nil {
		t.Errorf("history removed by retention: %v", err)
	}
}
