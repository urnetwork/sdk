//go:build !sidecar_page

package sdk

// The startup trace's own files (startup_trace.go), in the process's log
// directory, which a killed process leaves behind.
//
// The iOS packet tunnel is killed inside the burst its tunnel's start makes.
// glog holds its lines until a flush, once a second then, so the burst's lines
// die with the process, and the host's os_log does not leave the phone in
// "send feedback with logs". Each line here is one write to the file, with no
// buffer of ours: the kernel holds it once the write returns, whatever happens
// to the process after. It is not synced to the disk, so a phone that itself
// crashes may lose the newest lines.
//
// One file holds one process. At its first line a process sets the file it
// finds aside:
//
//   - memory-trace.txt: the process that runs now
//   - memory-trace-killed.txt: the newest process that ended inside a trace,
//     the one the traces are for. Later processes that live do not replace it
//   - memory-trace-previous.txt: the process before this one, or in a restart
//     loop the killed one before the newest
//
// Every trace ends with an event=startup-trace-end line, at its window's end
// or at the tunnel's stop, so a file whose last trace has none is a process
// that ended inside it.
//
// Each file holds at most FileMaxByteCount. Either process's upload and the
// export carry them by name, masked (log_special_files.go): on ios the
// extension writes them under the log root it shares with the app.
//
// A line holds numbers and the sdk's and the host's own names for stages and
// events, after its time (UTC). The census's goroutine groups, which are Go
// function names, stay out: they go to glog, which the census flushes.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	startupTraceFileName         = "memory-trace.txt"
	startupTraceKilledFileName   = "memory-trace-killed.txt"
	startupTracePreviousFileName = "memory-trace-previous.txt"
)

// The time before each line: UTC, to the millisecond.
const startupTraceFileTimeLayout = "2006-01-02T15:04:05.000Z"

// This process's trace file. Safe for concurrent use: stateLock guards the
// file, and is held across its writes, which keeps the lines whole and in
// order.
type startupTraceFile struct {
	maxByteCount  int64
	tailByteCount int64
	// the process's log directory, "" before it has one
	dir func() string
	now func() time.Time

	stateLock sync.Mutex
	file      *os.File
	// no more is written: the file could not be opened or written
	failed    bool
	byteCount int64
	// the line being written, reused
	line []byte
}

// Writes line, after its time, in one write. The first line sets the files of
// the processes before aside and opens this one's. Writes nothing before the
// process has a log directory, past the file's bound, or after a failure,
// which it returns once.
func (self *startupTraceFile) write(line string) error {
	if self.maxByteCount <= 0 {
		return nil
	}
	now := self.now().UTC()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.failed {
		return nil
	}
	if self.file == nil {
		dir := self.dir()
		if dir == "" {
			return nil
		}
		file, err := openStartupTraceFile(dir, self.tailByteCount)
		if err != nil {
			self.failed = true
			return err
		}
		self.file = file
	}
	self.line = now.AppendFormat(self.line[:0], startupTraceFileTimeLayout)
	self.line = append(self.line, ' ')
	self.line = append(self.line, line...)
	self.line = append(self.line, '\n')
	if self.maxByteCount < self.byteCount+int64(len(self.line)) {
		return nil
	}
	n, err := self.file.Write(self.line)
	self.byteCount += int64(n)
	if err != nil {
		self.failed = true
		self.file.Close()
		self.file = nil
	}
	return err
}

// Sets the files of the processes before aside and opens a new file in dir.
// A file that cannot be set aside is not written over.
func openStartupTraceFile(dir string, tailByteCount int64) (*os.File, error) {
	path := filepath.Join(dir, startupTraceFileName)
	previousPath := filepath.Join(dir, startupTracePreviousFileName)
	killedPath := filepath.Join(dir, startupTraceKilledFileName)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", startupTraceFileName)
		}
		keptPath := previousPath
		if startupTraceFileEndsInTrace(path, tailByteCount) {
			if err := os.Rename(killedPath, previousPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			keptPath = killedPath
		}
		if err := os.Rename(path, keptPath); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, LocalStorageFilePermissions)
}

// Whether the process that wrote the file at path ended inside a trace: the
// last trace its last tailByteCount bytes hold a line of has no end there.
func startupTraceFileEndsInTrace(path string, tailByteCount int64) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false
	}
	tailByteCount = min(tailByteCount, info.Size())
	tail, err := io.ReadAll(io.NewSectionReader(file, info.Size()-tailByteCount, tailByteCount))
	if err != nil {
		return false
	}
	endedTraces := map[string]bool{}
	lines := strings.Split(string(tail), "\n")
	for i := len(lines) - 1; 0 <= i; i -= 1 {
		event := ""
		trace := ""
		for _, field := range strings.Fields(lines[i]) {
			if value, ok := strings.CutPrefix(field, "event="); ok {
				event = value
			} else if value, ok := strings.CutPrefix(field, "trace="); ok {
				trace = value
			}
		}
		switch event {
		case "startup-trace-end":
			endedTraces[trace] = true
		case "startup-trace":
			return !endedTraces[trace]
		}
	}
	return false
}
