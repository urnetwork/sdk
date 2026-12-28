//go:build !ios_extension && !js

package sdk

// crash_files.go -- the crash reports of Android, Windows and Linux, for the
// store that asks the user whether to send them (crash_reports.go). Apple's
// system hands the app its crashes; on the other platforms the app itself
// leaves them on the disk as it dies, and the next start takes them from
// there:
//
//   - the Go runtime's crash output, go-crash.txt in the app's log directory
//     (crash_output.go), on all three
//   - Android: a Java or Kotlin crash, java-crash-pending.txt or an earlier one
//     in java-crash.txt (java_crash.go), and a native crash the system recorded
//     (AddNativeCrash)
//   - Windows and Linux: a crash in the app's native code, which its handler
//     writes as native-crash-pending.txt (nativeCrashPendingHeader)
//
// An app calls TakeCrashFiles at each start before it points its logs at the
// directory, since that empties a large Go crash file. Only the app's own
// process is covered, not a background service's.
//
// A report holds what crash_reports.go allows, and of these files only what is
// compiled into the app: the kind of error, the names of functions and of
// source files with their lines, the names of binaries with offsets into them.
// The message of a panic or an exception is never kept, since it can hold
// anything; the Go runtime's own errors are named from a fixed list
// (goCrashReasons). A path is cut to its last part, and an address to its
// offset into its binary.
//
// Each crash is asked about once. The store remembers how far it read each
// file, and a store that never read them starts there: the user is not asked
// about a crash from before the app had the question. What is not a crash is
// in none of the files: the user or the system ending the app, an update, a
// shutdown, low memory.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// the sources of a report, beside metrickit
	crashReportSourceGo     = "go"
	crashReportSourceJava   = "java"
	crashReportSourceNative = "native"

	crashReportSignalAbort = 6
)

// The record a desktop app's handler leaves in its log directory at a crash of
// its native code. A header line, `key: value` lines, a blank line, then the
// crashed thread's frames, the innermost first:
//
//	urnetwork-native-crash 1
//	time_millis: 1766000000000
//	signal: 6              (linux)
//	exception: 0xc0000005  (windows)
//
//	frame app.exe 0x1234   a binary and the offset into it
//	pc 0x7f0000001234      or an address, found in the lines of
//	                       /proc/self/maps, which follow the frames as they are
const (
	nativeCrashPendingFileName = "native-crash-pending.txt"
	nativeCrashPendingHeader   = "urnetwork-native-crash 1"
)

// CrashReportFacts is what a report says of the app and the device, for the
// platforms where the crash itself does not say it. A value that is not of its
// kind is left out.
type CrashReportFacts struct {
	AppVersion string
	AppBuild   string
	// such as "Android 15" or "Windows 11 (26100)"
	OsVersion string
	// the device's model, such as "Pixel 8"; empty on a computer
	DeviceType string
}

// How far the store read an app's crash files (crashReportState).
type crashFilesState struct {
	// the first start that read them: a crash before it is not asked about
	SinceMillis int64 `json:"since_millis"`
	// the bytes read of the go crash file, and a digest of its first bytes,
	// which tells a file that was emptied and grew again
	GoByteCount     int64  `json:"go_byte_count,omitempty"`
	GoHeadByteCount int    `json:"go_head_byte_count,omitempty"`
	GoHeadDigest    string `json:"go_head_digest,omitempty"`
	// the newest java crash and the newest native one read
	JavaMillis   int64 `json:"java_millis,omitempty"`
	NativeMillis int64 `json:"native_millis,omitempty"`
	// the app and the device as the last start had them: a crash found now is
	// of that run, and the app can have been updated since
	Facts *CrashReportFacts `json:"facts,omitempty"`
}

// Takes the crashes the app left in logDir, its log directory, since the last
// start that did: each that is new is kept as a report until the user answers.
// facts are of the app that runs now. Returns the number kept. Reads the
// files and removes only the pending native record. Never panics.
//
// Call it at each start, before the app points its logs at logDir.
func (self *CrashReportStore) TakeCrashFiles(logDir string, facts *CrashReportFacts) (count int) {
	defer func() {
		if r := recover(); r != nil {
			// the kind only: the value can quote a crash file
			self.log.Errorf("[crash-reports]the crash files were not taken: %T", r)
			count = 0
		}
	}()
	return self.takeCrashFiles(logDir, facts)
}

func (self *CrashReportStore) takeCrashFiles(logDir string, facts *CrashReportFacts) int {
	nowMillis := self.now().UnixMilli()
	previous := self.crashFiles()
	first := previous == nil
	if first {
		previous = &crashFilesState{SinceMillis: nowMillis}
	}
	next := *previous
	next.Facts = cleanCrashReportFacts(facts)
	crashedFacts := previous.Facts
	if crashedFacts == nil {
		crashedFacts = next.Facts
	}

	count := 0
	keep := func(report *crashReport, happenedMillis int64) {
		if first || report == nil {
			return
		}
		count += self.addCrashFileReport(report, happenedMillis, crashedFacts)
	}

	goCrashes, goMillis := takeGoCrashFile(filepath.Join(logDir, goCrashFileName), previous, &next, self.settings)
	self.goCrashTaken.Store(!first && 0 < len(goCrashes))
	self.crashedFacts.Store(crashedFacts)
	for _, report := range goCrashes {
		keep(report, goMillis)
	}
	for _, crash := range readJavaCrashes(logDir) {
		if max(previous.SinceMillis, previous.JavaMillis) < crash.millis {
			next.JavaMillis = max(next.JavaMillis, crash.millis)
			keep(crash.report(self.settings), crash.millis)
		}
	}
	if crash := takeNativeCrashPending(logDir, self.settings); crash != nil && previous.SinceMillis < crash.millis {
		if !self.isGoCrashSignal(crash.signal) {
			keep(crash.report(), crash.millis)
		}
	}

	// after the reports: a start that ends in between reads the same crashes
	// again, whose digests the store has
	self.setCrashFiles(&next)
	return count
}

// Keeps a native crash the system recorded (Android's ApplicationExitInfo of
// reason CRASH_NATIVE), when it happened, and the signal that ended the
// process, 0 when not known. One read before, one from before the store first
// read the crash files, and the abort of a Go crash TakeCrashFiles just took
// are left out. Call it after TakeCrashFiles, for each record the system
// keeps, the oldest first. Returns the number kept.
func (self *CrashReportStore) AddNativeCrash(timeMillis int64, signal int) int {
	previous := self.crashFiles()
	if previous == nil || timeMillis <= max(previous.SinceMillis, previous.NativeMillis) {
		return 0
	}
	count := 0
	if !self.isGoCrashSignal(signal) {
		crash := &nativeCrash{millis: timeMillis, signal: signal}
		count = self.addCrashFileReport(crash.report(), timeMillis, self.crashedFacts.Load())
	}
	next := *previous
	next.NativeMillis = timeMillis
	self.setCrashFiles(&next)
	return count
}

// Whether a native crash of signal is the end of a Go crash this start took:
// in an app, whose process Go does not own, the Go runtime aborts after it
// wrote its crash.
func (self *CrashReportStore) isGoCrashSignal(signal int) bool {
	return self.goCrashTaken.Load() && (signal == crashReportSignalAbort || signal == 0)
}

func (self *CrashReportStore) addCrashFileReport(report *crashReport, happenedMillis int64, facts *CrashReportFacts) int {
	report.Platform = self.platform
	report.Kind = CrashReportKindCrash
	report.Architecture = runtime.GOARCH
	if facts != nil {
		if report.AppVersion == "" {
			report.AppVersion = facts.AppVersion
			report.AppBuild = facts.AppBuild
		}
		report.OsVersion = facts.OsVersion
		report.DeviceType = facts.DeviceType
	}
	if 0 < happenedMillis {
		report.Day = time.UnixMilli(happenedMillis).UTC().Format(crashReportDayLayout)
	}
	if report.CallStacks == nil {
		report.CallStacks = []*crashReportCallStack{}
	}
	content, err := json.Marshal(report)
	if err != nil {
		return 0
	}
	maxByteCount := self.settings.ReportMaxByteCount - crashReportIdHexLength
	if maxByteCount < len(content) && !report.keepCallStacksWithin(maxByteCount) {
		return 0
	}
	return self.add([]*crashReport{report}, happenedMillis)
}

func (self *CrashReportStore) crashFiles() *crashFilesState {
	lock := crashReportDirLock(self.dir)
	lock.Lock()
	defer lock.Unlock()
	return self.readStateWithLock().CrashFiles
}

func (self *CrashReportStore) setCrashFiles(crashFiles *crashFilesState) {
	err := self.update(func(state *crashReportState) (bool, error) {
		state.CrashFiles = crashFiles
		return true, nil
	})
	if err != nil {
		self.log.Infof("[crash-reports]the crash files' marks were not kept: %s", exitDiagnosticsErrorText(err))
	}
}

func cleanCrashReportFacts(facts *CrashReportFacts) *CrashReportFacts {
	if facts == nil {
		return &CrashReportFacts{}
	}
	return &CrashReportFacts{
		AppVersion: crashReportToken(facts.AppVersion, exitDiagnosticsVersionMaxLength, isExitDiagnosticsVersionByte),
		AppBuild:   crashReportToken(facts.AppBuild, exitDiagnosticsVersionMaxLength, isExitDiagnosticsVersionByte),
		OsVersion:  crashReportToken(facts.OsVersion, exitDiagnosticsOsVersionMaxLength, isExitDiagnosticsOsVersionByte),
		// a model has spaces, which the field does not
		DeviceType: crashReportToken(strings.ReplaceAll(strings.TrimSpace(facts.DeviceType), " ", "_"), exitDiagnosticsIdentifierMaxLength, isCrashReportDeviceTypeByte),
	}
}

// A value of a kind: trimmed, at most maxLength bytes, each one allowed
// accepts; "" otherwise. Never cut or mangled.
func crashReportToken(value string, maxLength int, allowed func(c byte) bool) string {
	value = strings.TrimSpace(value)
	if value == "" || maxLength < len(value) {
		return ""
	}
	for i := 0; i < len(value); i += 1 {
		if !allowed(value[i]) {
			return ""
		}
	}
	return value
}

// A byte of a function's name as Go and Java print it, such as
// github.com/urnetwork/connect.(*Client).run.func1 or com.example.Main$go$1.<init>.
func isCrashReportFunctionByte(c byte) bool {
	return isAsciiLetterOrDigit(c) || strings.IndexByte("._-/$*()[]<>,", c) != -1
}

// A frame of a named function, nil when the name is not one, as a path of the
// person's machine: a name has "/" only between the parts of a Go package.
// location is the source file and line, `file:line`, with or without a path.
func (self *crashReportSettings) functionFrame(function string, location string) *crashReportFrame {
	function = crashReportToken(function, self.FunctionNameMaxLength, isCrashReportFunctionByte)
	if function == "" || strings.HasPrefix(function, "/") {
		return nil
	}
	frame := &crashReportFrame{Function: function}
	file := location
	if i := strings.LastIndexByte(location, ':'); 0 <= i {
		if line, err := strconv.Atoi(location[i+1:]); err == nil {
			file = location[:i]
			if 0 < line && line <= crashReportLineMax {
				frame.Line = line
			}
		}
	}
	frame.File = crashReportToken(crashReportBaseName(file), self.BinaryNameMaxLength, isCrashReportBinaryNameByte)
	if frame.File == "" {
		frame.Line = 0
	}
	return frame
}

const crashReportLineMax = 10_000_000

// The last part of a path of either kind.
func crashReportBaseName(path string) string {
	return path[strings.LastIndexAny(path, `/\`)+1:]
}

// ---- the go crash file

// The Go runtime's own errors, by how their text starts. A report names the
// one it finds, in these words; what a panic says beyond them is not kept.
var goCrashReasons = []string{
	"index out of range",
	"slice bounds out of range",
	"invalid memory address or nil pointer dereference",
	"integer divide by zero",
	"makeslice: len out of range",
	"makeslice: cap out of range",
	"hash of unhashable type",
	"comparing uncomparable type",
	"interface conversion",
	"assignment to entry in nil map",
	"close of closed channel",
	"close of nil channel",
	"send on closed channel",
	"all goroutines are asleep - deadlock!",
	"concurrent map read and map write",
	"concurrent map iteration and map write",
	"concurrent map writes",
	"stack overflow",
	"out of memory",
	"runtime: out of memory",
	"runtime: cannot allocate memory",
	"unexpected signal during runtime execution",
	"sync: unlock of unlocked mutex",
	"sync: Unlock of unlocked RWMutex",
	"sync: RUnlock of unlocked RWMutex",
	"sync: negative WaitGroup counter",
	"checkptr",
	"fault",
}

// The signals whose number is the same on every platform an app runs on.
var goCrashSignals = map[string]int{
	"SIGILL":  4,
	"SIGTRAP": 5,
	"SIGABRT": 6,
	"SIGFPE":  8,
	"SIGSEGV": 11,
}

// The new crashes of the go crash file at path past what previous read, and
// when the file was last written, the oldest first; marks next with what is
// read now.
func takeGoCrashFile(path string, previous *crashFilesState, next *crashFilesState, settings *crashReportSettings) ([]*crashReport, int64) {
	next.GoByteCount, next.GoHeadByteCount, next.GoHeadDigest = 0, 0, ""
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, 0
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer file.Close()
	head := make([]byte, min(info.Size(), int64(settings.CrashFileHeadByteCount)))
	if _, err := file.ReadAt(head, 0); err != nil {
		return nil, 0
	}
	offset := previous.GoByteCount
	if info.Size() < offset || len(head) < previous.GoHeadByteCount ||
		crashReportBytesDigest(head[:previous.GoHeadByteCount]) != previous.GoHeadDigest {
		// emptied since, and written again
		offset = 0
	}
	next.GoByteCount = info.Size()
	next.GoHeadByteCount = len(head)
	next.GoHeadDigest = crashReportBytesDigest(head)
	if info.Size() <= offset {
		return nil, 0
	}
	content := make([]byte, min(info.Size()-offset, settings.CrashFileMaxByteCount))
	if _, err := file.ReadAt(content, offset); err != nil {
		return nil, 0
	}
	reports := goCrashReports(string(content), settings)
	if over := len(reports) - settings.MaxReportCount; 0 < over {
		reports = reports[over:]
	}
	return reports, info.ModTime().UnixMilli()
}

// The reports of the crashes in a go crash file's text, in its order.
func goCrashReports(text string, settings *crashReportSettings) []*crashReport {
	reports := []*crashReport{}
	var report *crashReport
	// the stack being read, nil between two, and the frame that waits for its
	// location's line
	var stack *crashReportCallStack
	var frame *crashReportFrame
	goroutines := 0
	frameCount := 0
	begin := func(exceptionName string) {
		if report != nil && report.CallStacks == nil {
			// a second header before the stacks is the same crash
			return
		}
		report = &crashReport{Source: crashReportSourceGo, ExceptionName: exceptionName, CallStackPerThread: true}
		reports = append(reports, report)
		stack, frame = nil, nil
		goroutines, frameCount = 0, 0
	}
	addStack := func(attributed bool) {
		stack, frame = nil, nil
		if settings.MaxCallStackCount <= len(report.CallStacks) {
			report.Truncated = true
			return
		}
		stack = &crashReportCallStack{ThreadAttributed: attributed, Frames: []*crashReportFrame{}}
		report.CallStacks = append(report.CallStacks, stack)
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if exceptionName, message, ok := goCrashHeader(line); ok {
			begin(exceptionName)
			if report.TerminationReason == "" {
				report.TerminationReason = goCrashReason(message)
			}
			continue
		}
		if report == nil {
			continue
		}
		switch {
		case line == "":
			stack, frame = nil, nil
		case strings.HasPrefix(line, "[signal "):
			name, _, _ := strings.Cut(strings.TrimPrefix(line, "[signal "), ":")
			if signal, ok := goCrashSignals[name]; ok && report.Signal == nil {
				report.Signal = &signal
			}
		case strings.HasPrefix(line, "goroutine ") && strings.HasSuffix(line, "]:"):
			// the first goroutine is the one that crashed
			addStack(goroutines == 0)
			goroutines += 1
		case line == "runtime stack:":
			addStack(false)
		case stack == nil:
			// the message, or a register
		case strings.HasPrefix(line, "\t"):
			if frame != nil {
				location, _, _ := strings.Cut(strings.TrimSpace(line), " +0x")
				if located := settings.functionFrame(frame.Function, location); located != nil {
					frame.File, frame.Line = located.File, located.Line
				}
				frame = nil
			}
		case strings.HasPrefix(line, "..."):
			// frames the runtime left out
			report.Truncated = true
			frame = nil
		default:
			if settings.MaxFrameCount <= frameCount {
				report.Truncated = true
				frame = nil
				continue
			}
			if frame = settings.functionFrame(goCrashFunction(line), ""); frame != nil {
				frameCount += 1
				stack.Frames = append(stack.Frames, frame)
			}
		}
	}
	return reports
}

// The kind of a crash its first line names, and the line's own text.
func goCrashHeader(line string) (exceptionName string, message string, ok bool) {
	if message, ok := strings.CutPrefix(line, "panic: "); ok {
		return "panic", message, true
	}
	if message, ok := strings.CutPrefix(line, "fatal error: "); ok {
		return "fatal_error", message, true
	}
	if strings.HasPrefix(line, "unexpected fault address ") {
		return "fatal_error", "", true
	}
	return "", "", false
}

func goCrashReason(message string) string {
	message = strings.TrimPrefix(message, "runtime error: ")
	for _, reason := range goCrashReasons {
		if strings.HasPrefix(message, reason) {
			return reason
		}
	}
	return ""
}

// The function of a frame's first line, `name(arguments)` or
// `created by name in goroutine 1`.
func goCrashFunction(line string) string {
	if created, ok := strings.CutPrefix(line, "created by "); ok {
		created, _, _ = strings.Cut(created, " in goroutine ")
		return created
	}
	if !strings.HasSuffix(line, ")") {
		return ""
	}
	i := strings.LastIndexByte(line, '(')
	if i <= 0 {
		return ""
	}
	return line[:i]
}

// ---- the java crash file

type javaCrash struct {
	millis     int64
	appVersion string
	stackTrace string
}

// The crashes in dir's java crash file, then the one the app's handler left
// since the logs were last pointed at dir, the oldest first.
func readJavaCrashes(dir string) []*javaCrash {
	settings := defaultJavaCrashSettings()
	crashes := []*javaCrash{}
	if text, err := readCrashReportFile(filepath.Join(dir, javaCrashFileName), 2*settings.MaxByteCount); err == nil {
		for _, record := range splitJavaCrashRecords(string(text)) {
			opening, rest, _ := strings.Cut(record, "\n")
			happened, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(opening, javaCrashRecordPrefix))
			if err != nil {
				continue
			}
			appVersion, rest, _ := strings.Cut(rest, "\n")
			_, stackTrace, _ := strings.Cut(rest, "\n")
			crashes = append(crashes, &javaCrash{
				millis:     happened.UnixMilli(),
				appVersion: strings.TrimPrefix(appVersion, "app version: "),
				stackTrace: stackTrace,
			})
		}
	}
	pendingPath := filepath.Join(dir, javaCrashPendingFileName)
	if info, err := os.Lstat(pendingPath); err == nil && info.Mode().IsRegular() {
		if pending, err := readJavaCrashPending(pendingPath, settings.MaxPendingByteCount); err == nil {
			if fields, stackTrace, ok := cutCrashPending(pending, javaCrashPendingHeader); ok {
				if millis, err := strconv.ParseInt(fields["time_millis"], 10, 64); err == nil {
					crashes = append(crashes, &javaCrash{millis: millis, appVersion: fields["app_version"], stackTrace: stackTrace})
				}
			}
		}
	}
	return crashes
}

// The fields and the text after them of a pending record with this header.
func cutCrashPending(pending string, header string) (fields map[string]string, rest string, ok bool) {
	pending = strings.ReplaceAll(pending, "\r\n", "\n")
	first, rest, _ := strings.Cut(pending, "\n")
	if first != header {
		return nil, "", false
	}
	fields = map[string]string{}
	for {
		var line string
		line, rest, _ = strings.Cut(rest, "\n")
		if line == "" {
			return fields, rest, true
		}
		key, value, found := strings.Cut(line, ": ")
		if !found {
			return nil, "", false
		}
		fields[key] = value
	}
}

// The report of one uncaught exception: its class, the classes of its causes,
// and each one's frames. Never a message.
func (self *javaCrash) report(settings *crashReportSettings) *crashReport {
	report := &crashReport{Source: crashReportSourceJava, CallStackPerThread: true}
	// the record's own version, `version-build`
	if i := strings.LastIndexByte(self.appVersion, '-'); 0 < i {
		appVersion := crashReportToken(self.appVersion[:i], exitDiagnosticsVersionMaxLength, isExitDiagnosticsVersionByte)
		appBuild := crashReportToken(self.appVersion[i+1:], exitDiagnosticsVersionMaxLength, isExitDiagnosticsVersionByte)
		if appVersion != "" && appBuild != "" {
			report.AppVersion, report.AppBuild = appVersion, appBuild
		}
	}
	causes := []string{}
	var stack *crashReportCallStack
	frameCount := 0
	exception := func(text string) string {
		class, _, _ := strings.Cut(text, ":")
		return javaCrashClass(class)
	}
	scanner := bufio.NewScanner(strings.NewReader(self.stackTrace))
	scanner.Buffer(nil, 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if stack == nil {
			// the first line is the exception itself; its message can run over
			// more
			report.ExceptionClass = exception(line)
			stack = &crashReportCallStack{ThreadAttributed: true, Frames: []*crashReportFrame{}}
			report.CallStacks = append(report.CallStacks, stack)
			continue
		}
		if cause, ok := strings.CutPrefix(line, "Caused by: "); ok {
			if class := exception(cause); class != "" {
				causes = append(causes, "caused by "+class)
			}
			if settings.MaxCallStackCount <= len(report.CallStacks) {
				report.Truncated = true
				break
			}
			stack = &crashReportCallStack{Frames: []*crashReportFrame{}}
			report.CallStacks = append(report.CallStacks, stack)
			continue
		}
		at, ok := strings.CutPrefix(line, "\tat ")
		if !ok || !strings.HasSuffix(at, ")") {
			continue
		}
		if settings.MaxFrameCount <= frameCount {
			report.Truncated = true
			break
		}
		i := strings.LastIndexByte(at, '(')
		if i <= 0 {
			continue
		}
		if frame := settings.functionFrame(at[:i], at[i+1:len(at)-1]); frame != nil {
			frameCount += 1
			stack.Frames = append(stack.Frames, frame)
		}
	}
	for 0 < len(causes) {
		// the causes that fit, the first ones
		if reason := strings.Join(causes, ", "); len(reason) <= crashReportReasonMaxLength {
			report.TerminationReason = reason
			break
		}
		causes = causes[:len(causes)-1]
	}
	return report
}

// within the server's bound on a termination reason
const crashReportReasonMaxLength = 200

// An exception's class, an inner class named with a dot; its simple name when
// the whole is too long; "" when the text is not named as an exception is. An
// exception can print itself as it likes, so its first line can be anything.
func javaCrashClass(text string) string {
	if !strings.Contains(text, ".") || !slices.ContainsFunc([]string{"Exception", "Error", "Throwable"}, func(suffix string) bool {
		return strings.HasSuffix(text, suffix)
	}) {
		return ""
	}
	class := strings.ReplaceAll(text, "$", ".")
	if exitDiagnosticsIdentifierMaxLength < len(class) {
		class = class[strings.LastIndexByte(class, '.')+1:]
	}
	return crashReportToken(class, exitDiagnosticsIdentifierMaxLength, isExitDiagnosticsIdentifierByte)
}

// ---- the native crash record

type nativeCrash struct {
	millis        int64
	signal        int
	exceptionCode string
	frames        []*crashReportFrame
	truncated     bool
}

func (self *nativeCrash) report() *crashReport {
	report := &crashReport{
		Source:             crashReportSourceNative,
		ExceptionCode:      self.exceptionCode,
		CallStackPerThread: true,
		Truncated:          self.truncated,
	}
	// the system's word for it, so a crash with neither a signal nor a frame
	// is still a report
	report.ExceptionName = "native_crash"
	if 0 < self.signal && self.signal <= 64 {
		signal := self.signal
		report.Signal = &signal
	}
	if 0 < len(self.frames) {
		report.CallStacks = []*crashReportCallStack{{ThreadAttributed: true, Frames: self.frames}}
	}
	return report
}

// Reads and removes dir's pending native crash record; nil when there is none
// or it is not one the app's handler writes.
func takeNativeCrashPending(dir string, settings *crashReportSettings) *nativeCrash {
	path := filepath.Join(dir, nativeCrashPendingFileName)
	content, err := readCrashReportFile(path, settings.CrashFileMaxByteCount)
	if os.IsNotExist(err) {
		return nil
	}
	// a record that cannot be read now never can
	_ = os.Remove(path)
	if err != nil {
		return nil
	}
	return parseNativeCrash(string(content), settings)
}

func parseNativeCrash(text string, settings *crashReportSettings) *nativeCrash {
	fields, rest, ok := cutCrashPending(text, nativeCrashPendingHeader)
	if !ok {
		return nil
	}
	millis, err := strconv.ParseInt(fields["time_millis"], 10, 64)
	if err != nil {
		return nil
	}
	crash := &nativeCrash{millis: millis}
	crash.signal, _ = strconv.Atoi(fields["signal"])
	if code, err := strconv.ParseUint(strings.TrimPrefix(fields["exception"], "0x"), 16, 32); err == nil && code != 0 {
		crash.exceptionCode = "0x" + strconv.FormatUint(code, 16)
	}
	lines := strings.Split(rest, "\n")
	var binaries []*nativeCrashMapping
	for _, line := range lines {
		if settings.MaxFrameCount <= len(crash.frames) {
			crash.truncated = true
			break
		}
		if frame, ok := strings.CutPrefix(line, "frame "); ok {
			i := strings.LastIndexByte(frame, ' ')
			if i <= 0 {
				continue
			}
			offset, err := strconv.ParseUint(strings.TrimPrefix(frame[i+1:], "0x"), 16, 64)
			if err != nil {
				continue
			}
			if name := crashReportToken(crashReportBaseName(frame[:i]), settings.BinaryNameMaxLength, isCrashReportBinaryNameByte); name != "" {
				crash.frames = append(crash.frames, &crashReportFrame{BinaryName: name, Offset: offset})
			}
			continue
		}
		if pc, ok := strings.CutPrefix(line, "pc 0x"); ok {
			address, err := strconv.ParseUint(pc, 16, 64)
			if err != nil {
				continue
			}
			if binaries == nil {
				binaries = nativeCrashMappings(lines)
			}
			for _, binary := range binaries {
				if binary.start <= address && address < binary.end {
					if name := crashReportToken(binary.name, settings.BinaryNameMaxLength, isCrashReportBinaryNameByte); name != "" {
						crash.frames = append(crash.frames, &crashReportFrame{BinaryName: name, Offset: address - binary.base})
					}
					break
				}
			}
		}
	}
	return crash
}

// One mapping of a binary in /proc/self/maps: its range, and where its binary
// begins.
type nativeCrashMapping struct {
	start uint64
	end   uint64
	base  uint64
	path  string
	name  string
}

func nativeCrashMappings(lines []string) []*nativeCrashMapping {
	mappings := []*nativeCrashMapping{}
	for _, line := range lines {
		// start-end permissions offset device inode path, whose path can have
		// spaces
		fields := strings.Fields(line)
		if len(fields) < 6 || !strings.HasPrefix(fields[5], "/") {
			continue
		}
		startText, endText, ok := strings.Cut(fields[0], "-")
		if !ok {
			continue
		}
		start, startErr := strconv.ParseUint(startText, 16, 64)
		end, endErr := strconv.ParseUint(endText, 16, 64)
		if startErr != nil || endErr != nil {
			continue
		}
		path := strings.TrimSuffix(line[strings.Index(line, fields[5]):], " (deleted)")
		mapping := &nativeCrashMapping{start: start, end: end, base: start, path: path, name: crashReportBaseName(path)}
		// a binary's mappings follow one another, from its first
		if i := slices.IndexFunc(mappings, func(m *nativeCrashMapping) bool { return m.path == path }); 0 <= i {
			mapping.base = mappings[i].base
		}
		mappings = append(mappings, mapping)
	}
	return mappings
}
