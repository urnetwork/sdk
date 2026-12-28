//go:build !sidecar_page

package sdk

// The start history of a log directory: when each process that logged there
// started, kept in a small file beside the glog files, so the first lines of
// a process's log say how often this process kind started lately.
//
// A process the system ends leaves no crash of its own: the ios packet tunnel
// killed at its memory limit (jetsam) carries no diagnostic, and neither does
// an android process ended for an ANR or low memory. Log retention keeps the
// files of the newest processes only (logRetentionSettings.MaxProcessCount),
// so a restart loop's uploaded log holds its last few lives and not its pace.
// The history keeps the starts of the last day, bounded, and each start logs
// how many came before it within the recent windows and how long before it
// the latest ones were, so one uploaded log shows a restart loop and its pace
// (support monitor alert 226: the iOS 2026.11.28 windows that never retire).
//
// The file is not a glog file, so retention never removes it, and it never
// leaves the device: its summary rides in the glog line. It is read and
// rewritten once per process and directory, when glog is pointed at the
// directory (setLogDirWithRoot). A damaged line is skipped, and a failure to
// read or write it never fails the log setup. SetLogDirForProcess gives each
// process kind its own directory, so two processes never share one history.

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/glog"
)

// The file's name in a process's log directory. It is not a glog name, so
// retention never takes it for a log file.
const processStartsFileName = "process-starts.txt"

// The longest line the file holds: unix seconds and a pid, with room to spare.
// A longer line is damaged and skipped.
const processStartLineMaxByteCount = 64

// How much start history a log directory keeps, and what its line counts.
type processStartSettings struct {
	// The most starts the file keeps, the newest. A start every 5 s fills 256
	// in about 21 minutes. Non-positive keeps no history and writes no file.
	MaxStartCount int
	// Starts older than this before the newest are dropped. Non-positive keeps
	// every start the count allows.
	MaxAge time.Duration
	// The short window whose starts the line counts: a loop shows here.
	RecentWindow time.Duration
	// The long window whose starts the line counts.
	LongWindow time.Duration
	// The most earlier starts the line lists by how long before this one they
	// were, the newest first. Non-positive lists none.
	ListStartCount int
}

// A day of starts, a loop's 10-minute window and the hour, and the 12 latest
// starts listed, as many as log retention keeps the files of.
func defaultProcessStartSettings() *processStartSettings {
	return &processStartSettings{
		MaxStartCount:  256,
		MaxAge:         24 * time.Hour,
		RecentWindow:   10 * time.Minute,
		LongWindow:     time.Hour,
		ListStartCount: 12,
	}
}

// One recorded start.
type processStart struct {
	startTime time.Time
	pid       int
}

// What the history says at one start.
type processStartSummary struct {
	startTime time.Time
	pid       int
	settings  *processStartSettings
	// the kept earlier starts, the newest first; none after startTime
	earlierStarts []processStart
}

// Starts within window before this one, this one excluded.
func (self *processStartSummary) earlierCountWithin(window time.Duration) int {
	count := 0
	for _, start := range self.earlierStarts {
		if window <= 0 || self.startTime.Sub(start.startTime) <= window {
			count += 1
		}
	}
	return count
}

// The glog line: the earlier starts in each window, then the latest ones by
// how long before this start each was.
func (self *processStartSummary) String() string {
	var b strings.Builder
	fmt.Fprintf(
		&b,
		"[log]process start pid %d: %d earlier starts in the last %s, %d in the last %s, %d kept",
		self.pid,
		self.earlierCountWithin(self.settings.RecentWindow),
		self.settings.RecentWindow,
		self.earlierCountWithin(self.settings.LongWindow),
		self.settings.LongWindow,
		len(self.earlierStarts),
	)
	listCount := min(len(self.earlierStarts), max(0, self.settings.ListStartCount))
	if 0 < listCount {
		b.WriteString("; the latest before this one (pid -s):")
		for _, start := range self.earlierStarts[:listCount] {
			fmt.Fprintf(&b, " %d-%ds", start.pid, int64(self.startTime.Sub(start.startTime)/time.Second))
		}
	}
	return b.String()
}

// Records a start in logDir's history and returns what the history says at
// it. The file keeps the newest starts within the settings' bounds; starts
// after startTime (a clock set back) are dropped with the old ones.
func noteProcessStart(logDir string, startTime time.Time, pid int, settings *processStartSettings) (*processStartSummary, error) {
	if settings.MaxStartCount <= 0 {
		return &processStartSummary{
			startTime: startTime,
			pid:       pid,
			settings:  settings,
		}, nil
	}
	path := filepath.Join(logDir, processStartsFileName)

	starts := []processStart{}
	// a missing file is a first start; anything else unreadable starts over
	if f, err := os.Open(path); err == nil {
		func() {
			defer f.Close()
			// at most the lines the file may hold, so a damaged file stays
			// cheap to read
			reader := bufio.NewReaderSize(io.LimitReader(f, int64(settings.MaxStartCount+1)*processStartLineMaxByteCount), processStartLineMaxByteCount)
			for {
				line, isPrefix, err := reader.ReadLine()
				if err != nil {
					return
				}
				if isPrefix {
					// longer than any start: skip the rest of it
					for isPrefix && err == nil {
						_, isPrefix, err = reader.ReadLine()
					}
					continue
				}
				fields := bytes.Fields(line)
				if len(fields) != 2 {
					continue
				}
				startUnixSeconds, err := strconv.ParseInt(string(fields[0]), 10, 64)
				if err != nil {
					continue
				}
				startPid, err := strconv.Atoi(string(fields[1]))
				if err != nil {
					continue
				}
				starts = append(starts, processStart{
					startTime: time.Unix(startUnixSeconds, 0),
					pid:       startPid,
				})
			}
		}()
	}

	// the earlier starts this one keeps, the newest first
	slices.SortStableFunc(starts, func(a processStart, b processStart) int {
		return b.startTime.Compare(a.startTime)
	})
	earlierStarts := []processStart{}
	for _, start := range starts {
		if startTime.Before(start.startTime) {
			continue
		}
		if 0 < settings.MaxAge && settings.MaxAge < startTime.Sub(start.startTime) {
			continue
		}
		if settings.MaxStartCount-1 <= len(earlierStarts) {
			break
		}
		earlierStarts = append(earlierStarts, start)
	}

	// oldest first, this start last
	var b bytes.Buffer
	for i := len(earlierStarts) - 1; 0 <= i; i -= 1 {
		fmt.Fprintf(&b, "%d %d\n", earlierStarts[i].startTime.Unix(), earlierStarts[i].pid)
	}
	fmt.Fprintf(&b, "%d %d\n", startTime.Unix(), pid)
	err := os.WriteFile(path, b.Bytes(), LocalStorageFilePermissions)

	return &processStartSummary{
		startTime:     startTime,
		pid:           pid,
		settings:      settings,
		earlierStarts: earlierStarts,
	}, err
}

// The directories this process noted its start in, so a second
// setLogDirWithRoot for one directory does not count the process twice.
var processStartStateLock sync.Mutex
var processStartNotedLogDirs = map[string]bool{}

// Notes this process's start in logDir's history, once per directory, and
// logs the summary.
func noteProcessStartOnce(logDir string) {
	processStartStateLock.Lock()
	noted := processStartNotedLogDirs[logDir]
	processStartNotedLogDirs[logDir] = true
	processStartStateLock.Unlock()
	if noted {
		return
	}
	summary, err := noteProcessStart(logDir, time.Now(), os.Getpid(), defaultProcessStartSettings())
	if err != nil {
		glog.Infof("[log]the process start history was not kept: %v", err)
	}
	glog.Infof("%s", summary)
}
