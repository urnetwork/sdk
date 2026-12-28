package sdk

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Writes the glog files one life of process pid leaves in dir, each of
// byteCount bytes, all last modified at modTime.
func writeTestingLogLife(t *testing.T, dir string, pid int, modTime time.Time, byteCount int, severities ...string) []string {
	t.Helper()
	names := []string{}
	for _, severity := range severities {
		name := fmt.Sprintf("URnetworkVPN.host.user.log.%s.%s.%d", severity, modTime.UTC().Format("20060102-150405"), pid)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, make([]byte, byteCount), 0600); err != nil {
			t.Fatalf("WriteFile(%q): %v", name, err)
		}
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatalf("Chtimes(%q): %v", name, err)
		}
		names = append(names, name)
	}
	return names
}

func testingLogFileExists(t *testing.T, dir string, name string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, name))
	if err == nil {
		return true
	}
	if !os.IsNotExist(err) {
		t.Fatalf("Stat(%q): %v", name, err)
	}
	return false
}

// The root cause of 2026-12-15's missing evidence: an iOS packet tunnel killed
// and restarted again and again leaves an INFO, a WARNING and an ERROR file a
// life, and retention that kept the 4 newest files left only the last life
// and a part of the one before. Every life of a short restart loop, and the
// long life before it, must survive the next start.
func TestClearOldLogsKeepsEveryLifeOfARestartLoop(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 15, 3, 54, 6, 0, time.UTC)

	kept := writeTestingLogLife(t, dir, 100, start, 64*1024, "INFO")
	for i := 1; i <= 5; i += 1 {
		kept = append(kept, writeTestingLogLife(
			t, dir, 100+i, start.Add(time.Duration(i)*20*time.Second), 4*1024,
			"INFO", "WARNING", "ERROR",
		)...)
	}
	// not a glog file: retention never takes it
	crashPath := filepath.Join(dir, goCrashFileName)
	if err := os.WriteFile(crashPath, []byte("fatal error: test\n"), 0600); err != nil {
		t.Fatalf("WriteFile(%q): %v", goCrashFileName, err)
	}

	clearOldLogs(dir)

	for _, name := range kept {
		if !testingLogFileExists(t, dir, name) {
			t.Errorf("%s was removed: retention dropped a life of the restart loop", name)
		}
	}
	if !testingLogFileExists(t, dir, goCrashFileName) {
		t.Errorf("%s was removed", goCrashFileName)
	}
}

// Past the process count, the oldest lives go whole, and the newest stay.
func TestClearOldLogsKeepsTheNewestProcesses(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC)

	lives := [][]string{}
	for i := 0; i < 8; i += 1 {
		lives = append(lives, writeTestingLogLife(
			t, dir, 200+i, start.Add(time.Duration(i)*time.Minute), 1024,
			"INFO", "ERROR",
		))
	}

	clearOldLogsWithSettings(dir, &logRetentionSettings{
		MaxProcessCount: 3,
	})

	for i, names := range lives {
		want := 5 <= i
		for _, name := range names {
			if got := testingLogFileExists(t, dir, name); got != want {
				t.Errorf("life %d: %s exists = %t, want %t", i, name, got, want)
			}
		}
	}
}

// Past the byte count, the oldest lives go whole; the newest stays whatever
// its size, and no older life is kept past a dropped one.
func TestClearOldLogsKeepsTheNewestProcessesWithinTheBytes(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC)

	byteCounts := []int{1024, 1024, 30 * 1024, 10 * 1024, 10 * 1024, 40 * 1024}
	lives := [][]string{}
	for i, byteCount := range byteCounts {
		lives = append(lives, writeTestingLogLife(
			t, dir, 300+i, start.Add(time.Duration(i)*time.Minute), byteCount,
			"INFO",
		))
	}

	clearOldLogsWithSettings(dir, &logRetentionSettings{
		MaxByteCount: 32 * 1024,
	})

	// newest first: 40 KiB is kept alone over the cap; the 10 KiB before it
	// would pass the cap, so it and every older life go, though the two 1 KiB
	// lives would fit
	wants := []bool{false, false, false, false, false, true}
	for i, names := range lives {
		for _, name := range names {
			if got := testingLogFileExists(t, dir, name); got != wants[i] {
				t.Errorf("life %d: %s exists = %t, want %t", i, name, got, wants[i])
			}
		}
	}
}
