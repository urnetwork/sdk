//go:build !ios_extension && !js

package sdk

// crash_reports.go -- the app's recent crash and hang reports, kept on the
// device until the user answers whether to send them
// (crash_report_view_controller.go).
//
// Owner, 2026-12-08: "Store the recent crash reports by default, and then on
// next start if there are any stored, ask the user if they want to send."
//
// An app hands the store what its platform reports of the app's crashes and
// hangs. On Apple platforms that is MetricKit's diagnostic payloads
// (AddMetricKitDiagnosticPayload). On Android, Windows and Linux it is what the
// app left on the disk as it crashed (TakeCrashFiles, AddNativeCrash;
// crash_files.go). The store itself is platform neutral: a report is a
// crashReport, and each source adds its own (add).
//
// A report is kept as it would be sent, and only that: its kind (crash or
// hang), the app's version and build, the os version, the device's model, the
// cpu architecture, the bundle id of the process, the day it happened, the
// exception's type, code and signal, an objective-c exception's name and
// class, a sanitized termination reason (sanitizeExitDiagnosticsReason), a
// hang's duration, and the call stacks as binary names, binary uuids, offsets
// into the binaries and sample counts, or as function names with their source
// file's name and line. Never a time finer than the day, a
// memory address, a path, an id of the user, the network, the client or the
// device, the region, or free text without a bound. Nothing leaves the device
// until the user answers Send (CrashReportViewController).
//
// The store keeps at most MaxReportCount reports, and none older than MaxAge
// (crashReportSettings); past them the oldest go. A report the user answered,
// or that the bounds dropped, is remembered by its digest for
// HandledRetention, so MetricKit's past payloads, which it hands the app again
// at each start for days, never bring it back and it is never asked about
// again.
//
// The store's directory holds:
//   - crash-reports.json: the reports kept, whether the user agreed to send
//     each, and the digests handled
//   - crash-report-<report id>.json: one report, as it is sent
//
// Safe for concurrent use, also by two stores on one directory.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const (
	// the kinds of a report
	CrashReportKindCrash = "crash"
	CrashReportKindHang  = "hang"

	// the sources of a report
	crashReportSourceMetricKit = "metrickit"
)

// The bounds of the store and of a report, the upload's retries, and the
// controller's timing.
type crashReportSettings struct {
	// The most reports kept. Past it the oldest go.
	MaxReportCount int
	// The oldest report kept, by the time it happened. A report the user
	// agreed to send that could not be sent within it goes too.
	MaxAge time.Duration
	// The largest report, its json as sent, in bytes, within the server's
	// bound on what it stores of it (server model CrashReportSettings
	// MaxReportByteCount, 256 KiB). A larger one keeps the threads that fit,
	// those that say what happened first (crashReportCallStacks).
	ReportMaxByteCount int
	// A MetricKit payload larger than this, in bytes, is not read. One with
	// the call stacks of a crash is tens of KiB.
	PayloadMaxByteCount int
	// The most call stacks (threads) of a report, the most frames of all of
	// them, and the deepest frame. Past them the report says it was
	// truncated.
	MaxCallStackCount int
	MaxFrameCount     int
	MaxFrameDepth     int
	// The longest binary name a frame keeps, in bytes.
	BinaryNameMaxLength int
	// The longest function name a frame keeps, in bytes.
	FunctionNameMaxLength int
	// The most read of a crash file, in bytes, and how many of the go crash
	// file's first bytes tell it apart from one written after it was emptied
	// (crash_files.go).
	CrashFileMaxByteCount  int64
	CrashFileHeadByteCount int
	// The most digests remembered, and for how long. MetricKit keeps its past
	// payloads for 7 days and hands them to the app at each start.
	HandledMaxCount  int
	HandledRetention time.Duration
	// The largest state file read, in bytes; a larger one counts as none.
	StateMaxByteCount int64
	// A time further ahead of the clock than this counts as the clock.
	MaxAhead time.Duration
	// The upload: the attempts at each report each time it is tried (at the
	// answer, then at each start), the wait between them, and the bound of
	// each request.
	UploadAttemptCount int
	UploadRetryDelay   time.Duration
	UploadTimeout      time.Duration
	// How often the controller looks for a session while reports wait for
	// one: the upload needs the client's credential.
	CredentialPollInterval time.Duration
	// time.After, replaced only by tests
	after func(timeout time.Duration) <-chan time.Time
}

// A new value on every call, with the one default of each bound.
func defaultCrashReportSettings() *crashReportSettings {
	return &crashReportSettings{
		MaxReportCount: 10,
		MaxAge:         14 * 24 * time.Hour,
		// 1 KiB under the server's, which counts what it stores around a report
		ReportMaxByteCount:     255 * 1024,
		PayloadMaxByteCount:    16 * 1024 * 1024,
		MaxCallStackCount:      64,
		MaxFrameCount:          4096,
		MaxFrameDepth:          512,
		BinaryNameMaxLength:    128,
		FunctionNameMaxLength:  256,
		CrashFileMaxByteCount:  4 * 1024 * 1024,
		CrashFileHeadByteCount: 4 * 1024,
		HandledMaxCount:        512,
		HandledRetention:       14 * 24 * time.Hour,
		StateMaxByteCount:      256 * 1024,
		MaxAhead:               24 * time.Hour,
		UploadAttemptCount:     3,
		UploadRetryDelay:       15 * time.Second,
		UploadTimeout:          60 * time.Second,
		CredentialPollInterval: 5 * time.Second,
		after:                  time.After,
	}
}

// crashReport is one report as the store keeps it and the upload sends it
// (the server's controller/crash_report_controller.go reads the same json).
// Every field is in the allow list above; nothing else of a platform's
// report is kept.
type crashReport struct {
	// random, given when the store keeps the report: a retried upload is
	// stored once
	ReportId string `json:"report_id"`
	// the app's platform, an EventPlatform* value
	Platform string `json:"platform"`
	// where the report came from: metrickit, go, java or native
	Source string `json:"source"`
	// CrashReportKind*
	Kind string `json:"kind"`
	// the day it happened, utc, yyyy-mm-dd
	Day               string `json:"day,omitempty"`
	AppVersion        string `json:"app_version,omitempty"`
	AppBuild          string `json:"app_build,omitempty"`
	OsVersion         string `json:"os_version,omitempty"`
	DeviceType        string `json:"device_type,omitempty"`
	Architecture      string `json:"architecture,omitempty"`
	BundleId          string `json:"bundle_id,omitempty"`
	ExceptionType     *int   `json:"exception_type,omitempty"`
	ExceptionCode     string `json:"exception_code,omitempty"`
	Signal            *int   `json:"signal,omitempty"`
	ExceptionName     string `json:"exception_name,omitempty"`
	ExceptionClass    string `json:"exception_class,omitempty"`
	TerminationReason string `json:"termination_reason,omitempty"`
	HangDuration      string `json:"hang_duration,omitempty"`
	// a crash: one stack per thread; a hang: the main thread's samples as a
	// tree
	CallStackPerThread bool                    `json:"call_stack_per_thread"`
	CallStacks         []*crashReportCallStack `json:"call_stacks"`
	// call stacks or frames past the bounds were left out
	Truncated bool `json:"truncated,omitempty"`
}

type crashReportCallStack struct {
	// the thread the system attributes the crash or hang to
	ThreadAttributed bool                `json:"thread_attributed"`
	Frames           []*crashReportFrame `json:"frames"`
	// the main thread; not sent
	main bool
}

type crashReportFrame struct {
	BinaryName string `json:"binary_name,omitempty"`
	BinaryUuid string `json:"binary_uuid,omitempty"`
	// the frame's offset into its binary's text segment, which with the
	// binary's uuid symbolicates it
	Offset uint64 `json:"offset"`
	// in place of a binary and an offset, a function by its name, with its
	// source file's name and the line
	Function    string              `json:"function,omitempty"`
	File        string              `json:"file,omitempty"`
	Line        int                 `json:"line,omitempty"`
	SampleCount int                 `json:"sample_count,omitempty"`
	SubFrames   []*crashReportFrame `json:"sub_frames,omitempty"`
}

// Whether the report says anything of what happened: a fact of the exception,
// the signal or the termination, how long a hang took, or a frame of a binary.
// The app, the os and the device alone say where, and nothing can be done with
// that: the server refuses such a report (server model
// CrashReport.saysWhatHappened).
func (self *crashReport) saysWhatHappened() bool {
	if self.ExceptionType != nil || self.ExceptionCode != "" || self.Signal != nil ||
		self.ExceptionName != "" || self.ExceptionClass != "" ||
		self.TerminationReason != "" || self.HangDuration != "" {
		return true
	}
	return slices.ContainsFunc(self.CallStacks, func(callStack *crashReportCallStack) bool {
		return crashReportFramesNameAPlace(callStack.Frames)
	})
}

// Whether a frame names its function, or its binary by name or uuid: an offset
// alone is into nothing.
func crashReportFramesNameAPlace(frames []*crashReportFrame) bool {
	return slices.ContainsFunc(frames, func(frame *crashReportFrame) bool {
		return frame.Function != "" || frame.BinaryName != "" || frame.BinaryUuid != "" || crashReportFramesNameAPlace(frame.SubFrames)
	})
}

// The report's content without its id, which the store remembers to keep
// one report once.
func (self *crashReport) digest() string {
	withoutId := *self
	withoutId.ReportId = ""
	content, err := json.Marshal(&withoutId)
	if err != nil {
		return ""
	}
	return crashReportBytesDigest(content)
}

func crashReportBytesDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:16])
}

// The files of a store.
const (
	crashReportStateFileName    = "crash-reports.json"
	crashReportFileNamePrefix   = "crash-report-"
	crashReportFileNameSuffix   = ".json"
	crashReportIdHexLength      = 32
	crashReportDigestHexLength  = 32
	crashReportDayLayout        = "2006-01-02"
	crashReportStateFileVersion = 1
)

// What the store keeps of a report beside its file.
type crashReportEntry struct {
	ReportId string `json:"report_id"`
	Digest   string `json:"digest"`
	Kind     string `json:"kind"`
	// when it happened: the payload's end, or the clock when it had none
	HappenedMillis int64 `json:"happened_millis"`
	AddedMillis    int64 `json:"added_millis"`
	// the user answered Send, and the upload has not finished
	Approved bool `json:"approved,omitempty"`
}

// A digest the store will not keep again.
type crashReportHandled struct {
	Digest string `json:"digest"`
	Millis int64  `json:"millis"`
}

type crashReportState struct {
	Version int                   `json:"version"`
	Reports []*crashReportEntry   `json:"reports"`
	Handled []*crashReportHandled `json:"handled"`
	// how far the crash files were read (crash_files.go), nil before the first
	CrashFiles *crashFilesState `json:"crash_files,omitempty"`
}

func (self *crashReportState) handled(digest string) bool {
	for _, h := range self.Handled {
		if h.Digest == digest {
			return true
		}
	}
	return slices.ContainsFunc(self.Reports, func(entry *crashReportEntry) bool {
		return entry.Digest == digest
	})
}

func (self *crashReportState) remember(digest string, nowMillis int64) {
	if digest == "" {
		return
	}
	self.Handled = slices.DeleteFunc(self.Handled, func(h *crashReportHandled) bool {
		return h.Digest == digest
	})
	self.Handled = append(self.Handled, &crashReportHandled{Digest: digest, Millis: nowMillis})
}

// The locks of the store directories open in this process, so that two
// stores on one directory read and write its state one at a time.
var crashReportDirLocks = struct {
	sync.Mutex
	locks map[string]*sync.Mutex
}{locks: map[string]*sync.Mutex{}}

func crashReportDirLock(dir string) *sync.Mutex {
	crashReportDirLocks.Lock()
	defer crashReportDirLocks.Unlock()
	lock, ok := crashReportDirLocks.locks[dir]
	if !ok {
		lock = &sync.Mutex{}
		crashReportDirLocks.locks[dir] = lock
	}
	return lock
}

// CrashReportStore keeps the app's recent crash and hang reports in a
// directory of the app's own, which it keeps across launches. An app opens
// one at launch, on the same directory each time, hands it what its platform
// reports, and opens its CrashReportViewController on it.
type CrashReportStore struct {
	dir       string
	platform  string
	settings  *crashReportSettings
	now       func() time.Time
	log       connect.Logger
	listeners *connect.CallbackList[func()]
	// the last TakeCrashFiles took a go crash (isGoCrashSignal)
	goCrashTaken atomic.Bool
	// the app and the device the crashes it looked for are of
	crashedFacts atomic.Pointer[CrashReportFacts]
}

// NewCrashReportStore opens the store in dir, made when missing, for the
// app's platform, an EventPlatform* value (EventPlatformIos,
// EventPlatformMacos, EventPlatformAndroid, EventPlatformWindows,
// EventPlatformLinux).
func NewCrashReportStore(dir string, platform string) *CrashReportStore {
	return newCrashReportStore(dir, platform, defaultCrashReportSettings(), time.Now, connect.DefaultLogger())
}

func newCrashReportStore(
	dir string,
	platform string,
	settings *crashReportSettings,
	now func() time.Time,
	log connect.Logger,
) *CrashReportStore {
	return &CrashReportStore{
		dir:       filepath.Clean(dir),
		platform:  platform,
		settings:  settings,
		now:       now,
		log:       log,
		listeners: connect.NewCallbackList[func()](),
	}
}

// Calls changed after each change of the reports kept, on the goroutine that
// made it, never with the store's lock held.
func (self *CrashReportStore) addChangeListener(changed func()) func() {
	callbackId := self.listeners.Add(changed)
	return func() {
		self.listeners.Remove(callbackId)
	}
}

func (self *CrashReportStore) changed() {
	for _, changed := range self.listeners.Get() {
		connect.HandleError(changed)
	}
}

// Keeps the crash and hang diagnostics of one MetricKit diagnostic payload,
// the json of an MXDiagnosticPayload (jsonRepresentation), that the store does
// not have and has not handled. beginMillis and endMillis are the payload's
// timeStampBegin and timeStampEnd in unix milliseconds, or 0 to read them from
// the json. Returns the number of reports kept: 0 when they were all kept or
// handled before, when the payload has none or is not one, and when the store
// cannot be written.
//
// Never panics: a diagnostic must not be what breaks the app. MetricKit calls
// its subscriber on a background queue, which may call this directly. Not in
// the c abi (cgo/gen): there is no MetricKit on windows or linux.
func (self *CrashReportStore) AddMetricKitDiagnosticPayload(payloadJson string, beginMillis int64, endMillis int64) (count int) {
	defer func() {
		if r := recover(); r != nil {
			self.log.Errorf("[crash-reports]a MetricKit payload was not kept: %v", r)
			count = 0
		}
	}()
	if self.settings.PayloadMaxByteCount < len(payloadJson) {
		self.log.Infof("[crash-reports]a MetricKit payload of %d bytes was not read", len(payloadJson))
		return 0
	}
	reports, happenedMillis := metricKitCrashReports(payloadJson, beginMillis, endMillis, self.platform, self.now(), self.settings)
	return self.add(reports, happenedMillis)
}

// Keeps each report that says what happened (saysWhatHappened) and that the
// store does not have and has not handled, then holds the bounds.
// happenedMillis is when they happened; 0 for now. Returns the number kept.
func (self *CrashReportStore) add(reports []*crashReport, happenedMillis int64) int {
	reports = slices.DeleteFunc(slices.Clone(reports), func(report *crashReport) bool {
		return !report.saysWhatHappened()
	})
	if len(reports) == 0 {
		return 0
	}
	now := self.now()
	nowMillis := now.UnixMilli()
	if happenedMillis <= 0 || nowMillis+self.settings.MaxAhead.Milliseconds() < happenedMillis {
		happenedMillis = nowMillis
	}

	added := 0
	err := self.update(func(state *crashReportState) (bool, error) {
		changed := false
		for _, report := range reports {
			reportDigest := report.digest()
			if reportDigest == "" || state.handled(reportDigest) {
				continue
			}
			reportId, err := newCrashReportId()
			if err != nil {
				return changed, err
			}
			report.ReportId = reportId
			content, err := json.Marshal(report)
			if err != nil {
				return changed, err
			}
			// the report's file before the state that names it
			if err := writeCrashReportFile(self.reportPath(reportId), content); err != nil {
				return changed, err
			}
			state.Reports = append(state.Reports, &crashReportEntry{
				ReportId:       reportId,
				Digest:         reportDigest,
				Kind:           report.Kind,
				HappenedMillis: happenedMillis,
				AddedMillis:    nowMillis,
			})
			changed = true
			added += 1
		}
		addedIds := []string{}
		for _, entry := range state.Reports[len(state.Reports)-added:] {
			addedIds = append(addedIds, entry.ReportId)
		}
		if self.holdBoundsWithLock(state, nowMillis) {
			changed = true
		}
		// a report the bounds dropped at once (too old) was not kept
		added = 0
		for _, entry := range state.Reports {
			if slices.Contains(addedIds, entry.ReportId) {
				added += 1
			}
		}
		return changed, nil
	})
	if err != nil {
		self.log.Infof("[crash-reports]reports were not kept: %s", exitDiagnosticsErrorText(err))
		return 0
	}
	if 0 < added {
		self.log.Infof("[crash-reports]kept %d reports", added)
		self.changed()
	}
	return added
}

// Drops the reports past the store's bounds, the oldest first, and forgets
// the digests past theirs. Returns whether the state changed.
func (self *CrashReportStore) holdBoundsWithLock(state *crashReportState, nowMillis int64) bool {
	changed := false
	drop := func(entry *crashReportEntry) {
		state.remember(entry.Digest, nowMillis)
		changed = true
	}
	oldest := nowMillis - self.settings.MaxAge.Milliseconds()
	state.Reports = slices.DeleteFunc(state.Reports, func(entry *crashReportEntry) bool {
		if entry.HappenedMillis < oldest {
			drop(entry)
			return true
		}
		return false
	})
	// the newest kept, by when they happened
	slices.SortStableFunc(state.Reports, func(a *crashReportEntry, b *crashReportEntry) int {
		switch {
		case a.HappenedMillis < b.HappenedMillis:
			return -1
		case b.HappenedMillis < a.HappenedMillis:
			return 1
		}
		return 0
	})
	if over := len(state.Reports) - self.settings.MaxReportCount; 0 < over {
		for _, entry := range state.Reports[:over] {
			drop(entry)
		}
		state.Reports = slices.Clone(state.Reports[over:])
	}

	oldestHandled := nowMillis - self.settings.HandledRetention.Milliseconds()
	before := len(state.Handled)
	state.Handled = slices.DeleteFunc(state.Handled, func(h *crashReportHandled) bool {
		return h.Millis < oldestHandled
	})
	if over := len(state.Handled) - self.settings.HandledMaxCount; 0 < over {
		state.Handled = slices.Clone(state.Handled[over:])
	}
	if len(state.Handled) != before {
		changed = true
	}
	return changed
}

// Holds the bounds now (the reports too old go), and removes the files no
// report names. Returns whether a report went.
func (self *CrashReportStore) prune() bool {
	nowMillis := self.now().UnixMilli()
	dropped := false
	err := self.update(func(state *crashReportState) (bool, error) {
		count := len(state.Reports)
		changed := self.holdBoundsWithLock(state, nowMillis)
		dropped = len(state.Reports) < count
		return changed, nil
	})
	if err != nil {
		self.log.Infof("[crash-reports]the bounds were not held: %s", exitDiagnosticsErrorText(err))
		return false
	}
	if dropped {
		self.changed()
	}
	return dropped
}

// The reports kept: those waiting for the user's answer and those the user
// agreed to send, each the oldest first.
func (self *CrashReportStore) entries() (pending []*crashReportEntry, approved []*crashReportEntry) {
	lock := crashReportDirLock(self.dir)
	lock.Lock()
	defer lock.Unlock()
	state := self.readStateWithLock()
	for _, entry := range state.Reports {
		if entry.Approved {
			approved = append(approved, entry)
		} else {
			pending = append(pending, entry)
		}
	}
	return
}

// The user answered Send for the reports: each is sent, then forgotten.
func (self *CrashReportStore) approve(reportIds []string) {
	err := self.update(func(state *crashReportState) (bool, error) {
		changed := false
		for _, entry := range state.Reports {
			if !entry.Approved && slices.Contains(reportIds, entry.ReportId) {
				entry.Approved = true
				changed = true
			}
		}
		return changed, nil
	})
	if err != nil {
		self.log.Infof("[crash-reports]the answer was not kept: %s", exitDiagnosticsErrorText(err))
	}
	self.changed()
}

// The user answered Don't send, or a report was sent or refused for good: the
// reports go, and their digests are remembered.
func (self *CrashReportStore) remove(reportIds []string) {
	nowMillis := self.now().UnixMilli()
	err := self.update(func(state *crashReportState) (bool, error) {
		changed := false
		state.Reports = slices.DeleteFunc(state.Reports, func(entry *crashReportEntry) bool {
			if slices.Contains(reportIds, entry.ReportId) {
				state.remember(entry.Digest, nowMillis)
				changed = true
				return true
			}
			return false
		})
		return changed, nil
	})
	if err != nil {
		self.log.Infof("[crash-reports]reports were not removed: %s", exitDiagnosticsErrorText(err))
	}
	self.changed()
}

// A report's json, as it is sent.
func (self *CrashReportStore) read(reportId string) ([]byte, error) {
	lock := crashReportDirLock(self.dir)
	lock.Lock()
	defer lock.Unlock()
	return readCrashReportFile(self.reportPath(reportId), int64(self.settings.ReportMaxByteCount))
}

func (self *CrashReportStore) reportPath(reportId string) string {
	return filepath.Join(self.dir, crashReportFileNamePrefix+reportId+crashReportFileNameSuffix)
}

// Reads the state, lets change edit it, and writes it when change says it
// changed, then removes the report files the state no longer names, all
// under the directory's lock.
func (self *CrashReportStore) update(change func(state *crashReportState) (bool, error)) error {
	lock := crashReportDirLock(self.dir)
	lock.Lock()
	defer lock.Unlock()
	if err := os.MkdirAll(self.dir, LocalStorageDirectoryPermissions); err != nil {
		return err
	}
	state := self.readStateWithLock()
	changed, changeErr := change(state)
	if changed {
		state.Version = crashReportStateFileVersion
		content, err := json.Marshal(state)
		if err != nil {
			return err
		}
		if err := writeCrashReportFile(filepath.Join(self.dir, crashReportStateFileName), content); err != nil {
			return err
		}
	}
	self.removeUnnamedFilesWithLock(state)
	return changeErr
}

// The state, empty when there is none or it cannot be read: then the reports
// kept are forgotten, which sends nothing.
func (self *CrashReportStore) readStateWithLock() *crashReportState {
	content, err := readCrashReportFile(filepath.Join(self.dir, crashReportStateFileName), self.settings.StateMaxByteCount)
	if err != nil {
		return &crashReportState{}
	}
	var state crashReportState
	if err := json.Unmarshal(content, &state); err != nil {
		return &crashReportState{}
	}
	state.Reports = slices.DeleteFunc(state.Reports, func(entry *crashReportEntry) bool {
		return entry == nil || !isCrashReportHex(entry.ReportId, crashReportIdHexLength)
	})
	state.Handled = slices.DeleteFunc(state.Handled, func(h *crashReportHandled) bool {
		return h == nil
	})
	return &state
}

// Removes the report files the state does not name: a report removed, or one
// whose state was lost.
func (self *CrashReportStore) removeUnnamedFilesWithLock(state *crashReportState) {
	names, err := os.ReadDir(self.dir)
	if err != nil {
		return
	}
	named := map[string]bool{}
	for _, entry := range state.Reports {
		named[crashReportFileNamePrefix+entry.ReportId+crashReportFileNameSuffix] = true
	}
	for _, name := range names {
		fileName := name.Name()
		if !strings.HasPrefix(fileName, crashReportFileNamePrefix) || named[fileName] {
			continue
		}
		os.Remove(filepath.Join(self.dir, fileName))
	}
}

func newCrashReportId() (string, error) {
	b := make([]byte, crashReportIdHexLength/2)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func isCrashReportHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for i := 0; i < len(value); i += 1 {
		c := value[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// Writes path whole or not at all: a new file renamed over it.
func writeCrashReportFile(path string, content []byte) error {
	tempPath := path + ".tmp"
	os.Remove(tempPath)
	file, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, LocalStorageFilePermissions)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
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

// Reads a regular file of at most maxByteCount bytes.
func readCrashReportFile(path string, maxByteCount int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || maxByteCount < info.Size() {
		return nil, errors.New("not a report file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maxByteCount+1))
	if err != nil {
		return nil, err
	}
	if maxByteCount < int64(len(content)) {
		return nil, errors.New("not a report file")
	}
	return content, nil
}

// The reports of a MetricKit diagnostic payload: one for each crash and hang
// diagnostic, at most MaxReportCount, and when they happened (the payload's
// end).
func metricKitCrashReports(
	payloadJson string,
	beginMillis int64,
	endMillis int64,
	platform string,
	now time.Time,
	settings *crashReportSettings,
) ([]*crashReport, int64) {
	payload := jsonObject(json.RawMessage(payloadJson))
	if payload == nil {
		return nil, 0
	}
	if endMillis <= 0 {
		endMillis = metricKitTimeMillis(payload["timeStampEnd"])
	}
	if endMillis <= 0 {
		endMillis = beginMillis
	}
	if endMillis <= 0 {
		endMillis = metricKitTimeMillis(payload["timeStampBegin"])
	}
	nowMillis := now.UnixMilli()
	if endMillis <= 0 || nowMillis+settings.MaxAhead.Milliseconds() < endMillis {
		endMillis = nowMillis
	}
	day := time.UnixMilli(endMillis).UTC().Format(crashReportDayLayout)

	reports := []*crashReport{}
	for _, kind := range []struct {
		key  string
		kind string
	}{
		{key: "crashDiagnostics", kind: CrashReportKindCrash},
		{key: "hangDiagnostics", kind: CrashReportKindHang},
	} {
		for _, record := range jsonArray(payload[kind.key]) {
			if settings.MaxReportCount <= len(reports) {
				break
			}
			fields := jsonObject(record)
			if fields == nil {
				continue
			}
			if report := metricKitCrashReport(kind.kind, fields, platform, day, settings); report != nil {
				reports = append(reports, report)
			}
		}
	}
	return reports, endMillis
}

// One diagnostic's report, nil when it is not one that fits the bounds.
func metricKitCrashReport(
	kind string,
	fields map[string]json.RawMessage,
	platform string,
	day string,
	settings *crashReportSettings,
) *crashReport {
	// a diagnostic's facts are in its diagnosticMetaData; the record's own
	// keys are read after them, should a later os move one
	metaData := jsonObject(fields["diagnosticMetaData"])
	if metaData == nil {
		metaData = jsonObject(fields["metaData"])
	}
	value := func(keys ...string) json.RawMessage {
		for _, key := range keys {
			if v, ok := metaData[key]; ok {
				return v
			}
		}
		for _, key := range keys {
			if v, ok := fields[key]; ok {
				return v
			}
		}
		return nil
	}

	report := &crashReport{
		Platform:     platform,
		Source:       crashReportSourceMetricKit,
		Kind:         kind,
		Day:          day,
		AppVersion:   exitDiagnosticsToken(value("appVersion", "applicationVersion"), exitDiagnosticsVersionMaxLength, isExitDiagnosticsVersionByte),
		AppBuild:     exitDiagnosticsToken(value("appBuildVersion", "applicationBuildVersion"), exitDiagnosticsVersionMaxLength, isExitDiagnosticsVersionByte),
		OsVersion:    exitDiagnosticsToken(value("osVersion"), exitDiagnosticsOsVersionMaxLength, isExitDiagnosticsOsVersionByte),
		DeviceType:   exitDiagnosticsToken(value("deviceType"), exitDiagnosticsIdentifierMaxLength, isCrashReportDeviceTypeByte),
		Architecture: exitDiagnosticsToken(value("platformArchitecture"), exitDiagnosticsIdentifierMaxLength, isExitDiagnosticsIdentifierByte),
		BundleId:     exitDiagnosticsToken(value("bundleIdentifier"), exitDiagnosticsBundleIdMaxLength, isExitDiagnosticsBundleIdByte),
	}
	if exceptionType, ok := exitDiagnosticsSmallInteger(value("exceptionType")); ok {
		report.ExceptionType = &exceptionType
	}
	if exceptionCodeText, ok := jsonIntegerText(value("exceptionCode")); ok {
		// in hexadecimal, when it fits 32 bits: a wider one can hold an
		// address
		if exceptionCode, err := strconv.ParseUint(exceptionCodeText, 10, 64); err == nil && exceptionCode <= exitDiagnosticsExceptionCodeMax {
			report.ExceptionCode = "0x" + strconv.FormatUint(exceptionCode, 16)
		}
	}
	if signal, ok := exitDiagnosticsSmallInteger(value("signal")); ok {
		report.Signal = &signal
	}
	// an uncaught objective-c exception: its name and class, never its
	// message
	if exceptionReason := jsonObject(value("exceptionReason")); exceptionReason != nil {
		report.ExceptionName = exitDiagnosticsToken(exceptionReason["exceptionName"], exitDiagnosticsIdentifierMaxLength, isExitDiagnosticsIdentifierByte)
		report.ExceptionClass = exitDiagnosticsToken(exceptionReason["className"], exitDiagnosticsIdentifierMaxLength, isExitDiagnosticsIdentifierByte)
	}
	if reason, ok := jsonText(value("terminationReason")); ok {
		report.TerminationReason = sanitizeExitDiagnosticsReason(reason, defaultExitDiagnosticsSettings())
	}
	report.HangDuration = exitDiagnosticsMeasure(value("hangDuration"))

	callStackTree := jsonObject(fields["callStackTree"])
	if perThread, ok := jsonBool(callStackTree["callStackPerThread"]); ok {
		report.CallStackPerThread = perThread
	}
	report.CallStacks, report.Truncated = crashReportCallStacks(kind, jsonArray(callStackTree["callStacks"]), settings)

	content, err := json.Marshal(report)
	if err != nil {
		return nil
	}
	// the store gives the report its id after this (add)
	maxByteCount := settings.ReportMaxByteCount - crashReportIdHexLength
	if maxByteCount < len(content) && !report.keepCallStacksWithin(maxByteCount) {
		return nil
	}
	return report
}

// The call stacks of a call stack tree within the bounds, those that say what
// happened first: of a crash the threads it is attributed to, then the main
// thread; of a hang the main thread, which is what hung, then the threads it is
// attributed to, which can be others that ran meanwhile. The rest follow in the
// payload's order. The bounds take from the end. truncated says whether a stack
// or frame was left out.
func crashReportCallStacks(kind string, callStacks []json.RawMessage, settings *crashReportSettings) ([]*crashReportCallStack, bool) {
	type rawCallStack struct {
		attributed bool
		main       bool
		frames     []json.RawMessage
	}
	var ordered []rawCallStack
	for _, callStackValue := range callStacks {
		callStack := jsonObject(callStackValue)
		if callStack == nil {
			continue
		}
		threadAttributed, _ := jsonBool(callStack["threadAttributed"])
		ordered = append(ordered, rawCallStack{
			attributed: threadAttributed,
			main:       isCrashReportMainThread(callStack["callStackRootFrames"]),
			frames:     jsonArray(callStack["callStackRootFrames"]),
		})
	}
	rank := func(raw rawCallStack) int {
		first, second := raw.attributed, raw.main
		if kind == CrashReportKindHang {
			first, second = second, first
		}
		switch {
		case first:
			return 0
		case second:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(ordered, func(a rawCallStack, b rawCallStack) int {
		return rank(a) - rank(b)
	})
	truncated := false
	if settings.MaxCallStackCount < len(ordered) {
		ordered = ordered[:settings.MaxCallStackCount]
		truncated = true
	}
	stacks := []*crashReportCallStack{}
	frameCount := 0
	for _, raw := range ordered {
		stack := &crashReportCallStack{ThreadAttributed: raw.attributed, main: raw.main}
		var framesTruncated bool
		stack.Frames, frameCount, framesTruncated = crashReportFrames(raw.frames, 1, frameCount, false, settings)
		if framesTruncated {
			truncated = true
		}
		stacks = append(stacks, stack)
	}
	return stacks, truncated
}

// What names a thread's outermost frame, read in one pass: a frame's json
// holds every frame under it.
type crashReportThreadFrame struct {
	BinaryName string                    `json:"binaryName"`
	SubFrames  []*crashReportThreadFrame `json:"subFrames"`
}

// Whether a thread's outermost frame is the dynamic linker's, which starts the
// main thread; the others start in the thread library. A hang's tree has its
// outermost frame first, a crash's stack has it last.
func isCrashReportMainThread(rootFrames json.RawMessage) bool {
	const linker = "dyld"
	var frames []*crashReportThreadFrame
	// a value of another type leaves its frame unnamed, and the rest is read
	_ = json.Unmarshal(rootFrames, &frames)
	first := true
	for 0 < len(frames) && frames[0] != nil {
		frame := frames[0]
		if (first || len(frame.SubFrames) == 0) && frame.BinaryName == linker {
			return true
		}
		first = false
		frames = frame.SubFrames
	}
	return false
}

// Keeps the call stacks whose json fits a report of maxByteCount bytes, in
// order, and marks the report truncated. They are kept whole, except that the
// main thread or an attributed one larger than what is left keeps the branches
// that hold most of its samples. False when the thread that says most, the
// first, does not fit even so: such a report is not kept.
func (self *crashReport) keepCallStacksWithin(maxByteCount int) bool {
	callStacks := self.CallStacks
	self.Truncated = true
	self.CallStacks = []*crashReportCallStack{}
	content, err := json.Marshal(self)
	if err != nil {
		return false
	}
	byteCount := len(content)
	keep := func(stack *crashReportCallStack) bool {
		content, err := json.Marshal(stack)
		if err != nil {
			return false
		}
		// the stack and the comma after it
		stackByteCount := len(content) + 1
		if maxByteCount < byteCount+stackByteCount {
			return false
		}
		byteCount += stackByteCount
		self.CallStacks = append(self.CallStacks, stack)
		return true
	}
	for i, stack := range callStacks {
		if keep(stack) || !stack.main && !stack.ThreadAttributed {
			continue
		}
		kept := false
		for minSampleCount := 2; !kept; minSampleCount *= 2 {
			heaviest := *stack
			heaviest.Frames = crashReportFramesSampled(stack.Frames, minSampleCount)
			if len(heaviest.Frames) == 0 {
				break
			}
			kept = keep(&heaviest)
		}
		if !kept && i == 0 {
			return false
		}
	}
	return true
}

// The frames sampled at least minSampleCount times, each with those under it
// that were. A frame is sampled at least as often as the frames under it.
func crashReportFramesSampled(frames []*crashReportFrame, minSampleCount int) []*crashReportFrame {
	var out []*crashReportFrame
	for _, frame := range frames {
		if frame.SampleCount < minSampleCount {
			continue
		}
		sampled := *frame
		sampled.SubFrames = crashReportFramesSampled(frame.SubFrames, minSampleCount)
		out = append(out, &sampled)
	}
	return out
}

// The frames of one level of a call stack tree within the bounds, and the
// count of frames kept so far.
func crashReportFrames(frames []json.RawMessage, depth int, frameCount int, truncated bool, settings *crashReportSettings) ([]*crashReportFrame, int, bool) {
	out := []*crashReportFrame{}
	for _, frameValue := range frames {
		if settings.MaxFrameDepth < depth || settings.MaxFrameCount <= frameCount {
			return out, frameCount, true
		}
		frame := jsonObject(frameValue)
		if frame == nil {
			continue
		}
		offsetText, ok := jsonIntegerText(frame["offsetIntoBinaryTextSegment"])
		if !ok {
			continue
		}
		offset, err := strconv.ParseUint(offsetText, 10, 64)
		if err != nil {
			continue
		}
		reportFrame := &crashReportFrame{
			BinaryName: exitDiagnosticsToken(frame["binaryName"], settings.BinaryNameMaxLength, isCrashReportBinaryNameByte),
			BinaryUuid: crashReportBinaryUuid(frame["binaryUUID"]),
			Offset:     offset,
		}
		if sampleCount, ok := exitDiagnosticsCount(frame["sampleCount"]); ok && sampleCount <= uint64(exitDiagnosticsExceptionCodeMax) {
			reportFrame.SampleCount = int(sampleCount)
		}
		frameCount += 1
		out = append(out, reportFrame)
		if subFrames := jsonArray(frame["subFrames"]); 0 < len(subFrames) {
			reportFrame.SubFrames, frameCount, truncated = crashReportFrames(subFrames, depth+1, frameCount, truncated, settings)
			if len(reportFrame.SubFrames) == 0 {
				reportFrame.SubFrames = nil
			}
		}
	}
	return out, frameCount, truncated
}

// A binary's uuid, upper case with dashes; "" when the value is not one.
func crashReportBinaryUuid(value json.RawMessage) string {
	text, ok := jsonText(value)
	if !ok {
		return ""
	}
	text = strings.ToUpper(strings.TrimSpace(text))
	compact := strings.ReplaceAll(text, "-", "")
	if len(compact) != 32 {
		return ""
	}
	for i := 0; i < len(compact); i += 1 {
		c := compact[i]
		if !('0' <= c && c <= '9' || 'A' <= c && c <= 'F') {
			return ""
		}
	}
	return compact[0:8] + "-" + compact[8:12] + "-" + compact[12:16] + "-" + compact[16:20] + "-" + compact[20:32]
}

// A byte of a binary's name, such as URnetwork, libsystem_kernel.dylib or
// Foundation: never a path.
func isCrashReportBinaryNameByte(c byte) bool {
	return isAsciiLetterOrDigit(c) || c == '.' || c == '_' || c == '-' || c == '+' || c == ' '
}

// A byte of a device model, such as iPhone14,5 or Mac14,3.
func isCrashReportDeviceTypeByte(c byte) bool {
	return isAsciiLetterOrDigit(c) || c == ',' || c == '.' || c == '_' || c == '-'
}
