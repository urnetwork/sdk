package sdk

// What a process's logs keep, on disk and in memory, as lives and log lines
// pile up. On disk, retention (clearOldLogs) runs when a process points glog
// at its directory and keeps the files of the 12 newest processes within
// 32 MiB, the newest whatever its size (logRetentionSettings); within one
// life glog starts a new 16-MiB file each time one fills, and those stay until
// the next start, as uploadLogsMaxByteCount's comment has it. In memory, the
// log tails the apps show read at most logTailSettings.MaxByteCount of a file
// and keep at most MaxLineCount lines, whatever the file's size; glog's own
// buffers are fixed per severity file (glog logFileBufferSize).
//
// TestClearOldLogsKeepsTheNewestProcesses and
// TestClearOldLogsKeepsTheNewestProcessesWithinTheBytes pin each rule with
// small settings, and TestLogTailsReadOnlyTheEndOfAFile the tail's read;
// these tests run the default settings over a restart loop many times their
// count, and tails of files many times the read.

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A restart loop of 12, 96 and 480 lives, each leaving an INFO, a WARNING
// and an ERROR file, retention running at each start: the directory keeps the
// 12 newest lives, 36 files, whatever the number of lives. Then long lives of
// 10 MiB each (sparse files, so the test writes no data): the directory keeps
// at most 32 MiB beside the newest life.
func TestMemoryBoundLogRetentionKeepsTwelveLivesWithin32Mib(t *testing.T) {
	// retention logs a line per file it finds and removes; keep the hundreds
	// of lives' lines out of the test's output
	for name, value := range map[string]string{"alsologtostderr": "false", "stderrthreshold": "FATAL"} {
		previous := flag.Lookup(name).Value.String()
		flag.Set(name, value)
		t.Cleanup(func() { flag.Set(name, previous) })
	}
	dir := t.TempDir()
	settings := defaultLogRetentionSettings()
	start := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)

	// the glog files of dir, and the processes their pid suffixes name
	logFiles := func() (fileCount int, processCount int, byteCount int64) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		pids := map[string]bool{}
		for _, entry := range entries {
			if !strings.Contains(entry.Name(), ".log.") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				t.Fatal(err)
			}
			fileCount += 1
			byteCount += info.Size()
			pids[entry.Name()[strings.LastIndexByte(entry.Name(), '.')+1:]] = true
		}
		return fileCount, len(pids), byteCount
	}

	lives := 0
	for _, count := range []int{12, 96, 480} {
		for lives < count {
			writeTestingLogLife(t, dir, 1000+lives, start.Add(time.Duration(lives)*time.Second), 1024, "INFO", "WARNING", "ERROR")
			lives += 1
			// the next life's start
			clearOldLogs(dir)
		}
		fileCount, processCount, byteCount := logFiles()
		if processCount != settings.MaxProcessCount || fileCount != 3*settings.MaxProcessCount || settings.MaxByteCount < byteCount {
			t.Fatalf("after %d lives the directory keeps %d files of %d lives, %d bytes; want %d lives",
				lives, fileCount, processCount, byteCount, settings.MaxProcessCount)
		}
		// the newest life is among them
		if !testingLogFileExists(t, dir, fmt.Sprintf("URnetworkVPN.host.user.log.INFO.%s.%d",
			start.Add(time.Duration(lives-1)*time.Second).UTC().Format("20060102-150405"), 1000+lives-1)) {
			t.Fatalf("after %d lives the newest life's file is gone", lives)
		}
	}

	const longLifeByteCount = 10 * 1024 * 1024
	for i := range 3 * settings.MaxProcessCount {
		names := writeTestingLogLife(t, dir, 5000+i, start.Add(time.Duration(lives+i)*time.Second), 0, "INFO")
		if err := os.Truncate(filepath.Join(dir, names[0]), longLifeByteCount); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, names[0]), start.Add(time.Duration(lives+i)*time.Second), start.Add(time.Duration(lives+i)*time.Second)); err != nil {
			t.Fatal(err)
		}
		clearOldLogs(dir)
		_, processCount, byteCount := logFiles()
		if settings.MaxByteCount < byteCount || settings.MaxProcessCount < processCount {
			t.Fatalf("after %d long lives the directory keeps %d bytes of %d lives, past %d bytes", i+1, byteCount, processCount, settings.MaxByteCount)
		}
	}
	fileCount, processCount, byteCount := logFiles()
	t.Logf("%d short and %d long lives: %d files of %d lives, %d bytes kept", lives, 3*settings.MaxProcessCount, fileCount, processCount, byteCount)
}
