//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The crash reports of Android, Windows and Linux (crash_files.go): each crash
// left on the disk is a report once, one from before the first start that looks
// is none, and a report holds nothing of what a message said.

// What no report may carry: a sign-in code, an address, a person's folder.
var crashFilesTestSecrets = []string{"secret", "s3cr3t", "203.0.113.9", "jane", "0x7f", "0xc000"}

const crashFilesTestGoCrash = `panic: runtime error: index out of range [5] with length 3 [recovered]
	panic: open /home/jane/s3cr3t?auth_code=secret: 203.0.113.9

goroutine 34 gp=0xc000102380 m=4 mp=0xc000180008 [running]:
panic({0x7f0012345678?, 0xc000010018?})
	/home/jane/go/src/runtime/panic.go:787 +0x132
github.com/urnetwork/connect.(*Client).run.func1(0xc000123450, {0x7f11, 0x5})
	/home/jane/urnetwork/connect/transfer.go:1204 +0x4e5
created by github.com/urnetwork/connect.(*Client).run in goroutine 1
	/home/jane/urnetwork/connect/transfer.go:1100 +0x85

goroutine 1 [chan receive, 5 minutes]:
main.main()
	C:/Users/jane/main.go:12 +0x1d
/home/jane/transfer.go(0x7f)
	/home/jane/transfer.go:7 +0x1d
`

const crashFilesTestGoFault = `fatal error: unexpected signal during runtime execution
[signal SIGSEGV: segmentation violation code=0x1 addr=0x7f0000000010 pc=0x7f0000001234]

runtime stack:
runtime.throw({0x7f0012345678?, 0x0?})
	/home/jane/go/src/runtime/panic.go:1101 +0x48
...additional frames elided...

goroutine 7 [syscall]:
runtime.cgocall(0x7f0000001234, 0xc000055000)
	/home/jane/go/src/runtime/cgocall.go:167 +0x4b
`

func crashFilesTestJavaCrash(millis int64) string {
	return fmt.Sprintf(`urnetwork-java-crash 1
time_millis: %d
app_version: 2026.12.8-1119217940
thread: main

java.lang.IllegalStateException: sign-in failed for jane: auth_code=secret
over two lines, at 203.0.113.9
	at com.bringyour.network.ui.login.LoginKt$Login$1.invokeSuspend(Login.kt:42)
	at java.base/java.lang.Thread.run(Thread.java:1012)
	Suppressed: java.io.IOException: secret
	at com.bringyour.network.Main.<init>(Unknown Source:3)
Caused by: com.bringyour.network.Api$SignInException: s3cr3t
	at com.bringyour.network.Api.call(Native Method)
	... 12 more
`, millis)
}

func newCrashFilesTestStore(dir string, platform string, clock *crashReportTestClock) *CrashReportStore {
	return newCrashReportStore(dir, platform, crashReportTestSettings(), clock.Now, connect.DefaultLogger())
}

func crashFilesTestReports(t *testing.T, store *CrashReportStore) []*crashReport {
	t.Helper()
	pending, _ := store.entries()
	reports := []*crashReport{}
	for _, entry := range pending {
		content, err := store.read(entry.ReportId)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range crashFilesTestSecrets {
			if strings.Contains(string(content), secret) {
				t.Fatalf("the report carries %q: %s", secret, content)
			}
		}
		var report crashReport
		if err := json.Unmarshal(content, &report); err != nil {
			t.Fatal(err)
		}
		reports = append(reports, &report)
	}
	return reports
}

func crashFilesTestWrite(t *testing.T, path string, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func crashFilesTestFrame(frame *crashReportFrame) string {
	if frame.Function != "" {
		return fmt.Sprintf("%s %s:%d", frame.Function, frame.File, frame.Line)
	}
	return fmt.Sprintf("%s+%d", frame.BinaryName, frame.Offset)
}

func crashFilesTestRequireFrames(t *testing.T, stack *crashReportCallStack, frames ...string) {
	t.Helper()
	got := []string{}
	for _, frame := range stack.Frames {
		got = append(got, crashFilesTestFrame(frame))
	}
	if strings.Join(got, "\n") != strings.Join(frames, "\n") {
		t.Fatalf("the frames are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(frames, "\n"))
	}
}

// Every crash that was there before the first look is left alone; the next one
// is a report, once, and the same start finds nothing twice.
func TestCrashFilesAskOnceAboutEachNewCrash(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	storeDir, logDir := t.TempDir(), t.TempDir()
	goPath := filepath.Join(logDir, goCrashFileName)
	javaPath := filepath.Join(logDir, javaCrashPendingFileName)
	crashFilesTestWrite(t, goPath, crashFilesTestGoCrash)
	crashFilesTestWrite(t, javaPath, crashFilesTestJavaCrash(crashReportTestNow.Add(-time.Hour).UnixMilli()))

	store := newCrashFilesTestStore(storeDir, EventPlatformAndroid, clock)
	if count := store.TakeCrashFiles(logDir, &CrashReportFacts{AppVersion: "2026.12.8", AppBuild: "1", OsVersion: "Android 15", DeviceType: "Pixel 8"}); count != 0 {
		t.Fatalf("the first look kept %d crashes from before it", count)
	}
	if err := takeJavaCrashPending(logDir, defaultJavaCrashSettings()); err != nil {
		t.Fatal(err)
	}

	// the next start finds the crash of the run between, as that run was
	clock.Advance(time.Hour)
	crashFilesTestWrite(t, goPath, crashFilesTestGoFault)
	store = newCrashFilesTestStore(storeDir, EventPlatformAndroid, clock)
	updated := &CrashReportFacts{AppVersion: "2026.12.9", AppBuild: "2", OsVersion: "Android 16", DeviceType: "Pixel 8"}
	if count := store.TakeCrashFiles(logDir, updated); count != 1 {
		t.Fatalf("a go crash made %d reports", count)
	}
	// the abort of that crash, as the system recorded it, is the same crash
	if count := store.AddNativeCrash(clock.Now().UnixMilli(), crashReportSignalAbort); count != 0 {
		t.Fatal("the go crash's abort is a second report")
	}
	reports := crashFilesTestReports(t, store)
	if len(reports) != 1 {
		t.Fatalf("%d reports", len(reports))
	}
	report := reports[0]
	if report.Platform != "android" || report.Source != "go" || report.Kind != "crash" || report.AppVersion != "2026.12.8" ||
		report.AppBuild != "1" || report.OsVersion != "Android 15" || report.DeviceType != "Pixel_8" || report.Architecture == "" || report.Day == "" {
		t.Fatalf("the report: %+v", report)
	}

	// answered, and nothing new: nothing to ask
	store.remove([]string{report.ReportId})
	for range 2 {
		store = newCrashFilesTestStore(storeDir, EventPlatformAndroid, clock)
		if count := store.TakeCrashFiles(logDir, updated); count != 0 || len(crashFilesTestReports(t, store)) != 0 {
			t.Fatalf("a start without a crash kept %d reports", count)
		}
	}

	// emptied, as at a start over its bound, and written again
	if err := os.Truncate(goPath, 0); err != nil {
		t.Fatal(err)
	}
	crashFilesTestWrite(t, goPath, crashFilesTestGoCrash+crashFilesTestGoCrash+crashFilesTestGoFault)
	store = newCrashFilesTestStore(storeDir, EventPlatformAndroid, clock)
	if count := store.TakeCrashFiles(logDir, updated); count != 2 {
		t.Fatalf("a file that grew again made %d reports, want its two different crashes", count)
	}
}

// A go crash is its kind, the runtime's own words for it, its signal and its
// goroutines' functions, files and lines.
func TestCrashFilesReadAGoCrash(t *testing.T) {
	reports := goCrashReports(crashFilesTestGoCrash+crashFilesTestGoFault, defaultCrashReportSettings())
	if len(reports) != 2 {
		t.Fatalf("%d crashes", len(reports))
	}
	crash, fault := reports[0], reports[1]
	if crash.ExceptionName != "panic" || crash.TerminationReason != "index out of range" || crash.Signal != nil || crash.Truncated || len(crash.CallStacks) != 2 {
		t.Fatalf("the panic: %+v", crash)
	}
	if !crash.CallStacks[0].ThreadAttributed || crash.CallStacks[1].ThreadAttributed {
		t.Fatal("the first goroutine is the one that crashed")
	}
	crashFilesTestRequireFrames(t, crash.CallStacks[0],
		"panic panic.go:787",
		"github.com/urnetwork/connect/v2026.(*Client).run.func1 transfer.go:1204",
		"github.com/urnetwork/connect/v2026.(*Client).run transfer.go:1100",
	)
	crashFilesTestRequireFrames(t, crash.CallStacks[1], "main.main main.go:12")
	if fault.ExceptionName != "fatal_error" || fault.TerminationReason != "unexpected signal during runtime execution" ||
		fault.Signal == nil || *fault.Signal != 11 || !fault.Truncated || len(fault.CallStacks) != 2 {
		t.Fatalf("the fault: %+v", fault)
	}
	crashFilesTestRequireFrames(t, fault.CallStacks[1], "runtime.cgocall cgocall.go:167")
	if reason := goCrashReason("the code secret was refused"); reason != "" {
		t.Fatalf("a message became the reason %q", reason)
	}
}

// A java crash is its class, its causes' classes and the frames, from the
// record the app's handler left or the file the sdk keeps, and no message.
func TestCrashFilesReadAJavaCrash(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	storeDir, logDir := t.TempDir(), t.TempDir()
	newCrashFilesTestStore(storeDir, EventPlatformAndroid, clock).TakeCrashFiles(logDir, nil)
	clock.Advance(time.Hour)
	// one a start took into the sdk's file without a store, then a pending one
	crashFilesTestWrite(t, filepath.Join(logDir, javaCrashPendingFileName), crashFilesTestJavaCrash(clock.Now().UnixMilli()))
	if err := takeJavaCrashPending(logDir, defaultJavaCrashSettings()); err != nil {
		t.Fatal(err)
	}
	clock.Advance(48 * time.Hour)
	crashFilesTestWrite(t, filepath.Join(logDir, javaCrashPendingFileName), crashFilesTestJavaCrash(clock.Now().UnixMilli()))

	store := newCrashFilesTestStore(storeDir, EventPlatformAndroid, clock)
	if count := store.TakeCrashFiles(logDir, nil); count != 2 {
		t.Fatalf("%d reports", count)
	}
	files := map[string]int{}
	for _, report := range crashFilesTestReports(t, store) {
		if report.Source != "java" || report.ExceptionClass != "java.lang.IllegalStateException" || report.AppVersion != "2026.12.8" || report.AppBuild != "1119217940" ||
			report.TerminationReason != "caused by com.bringyour.network.Api.SignInException" || len(report.CallStacks) != 2 {
			t.Fatalf("the report: %+v", report)
		}
		// the sdk's file is masked, and a .java file's name reads as a domain
		// there (connect.LogDomainSettings): its frame keeps the function, and
		// never the mask
		file := "Thread.java:1012"
		if report.CallStacks[0].Frames[1].File == "" {
			file = ":0"
		}
		files[file] += 1
		crashFilesTestRequireFrames(t, report.CallStacks[0],
			"com.bringyour.network.ui.login.LoginKt$Login$1.invokeSuspend Login.kt:42",
			"java.base/java.lang.Thread.run "+file,
			"com.bringyour.network.Main.<init> Unknown Source:3",
		)
		crashFilesTestRequireFrames(t, report.CallStacks[1], "com.bringyour.network.Api.call Native Method:0")
	}
	if files["Thread.java:1012"] != 1 || files[":0"] != 1 {
		t.Fatalf("the files of the frame are %v, want one named by the pending record and one masked", files)
	}
	// an exception that prints itself as something else names no class
	for _, line := range []string{"secret.token.value: x", "jane", "a token ended in Error", ""} {
		if class := javaCrashClass(line); class != "" && class != "a token ended in Error" {
			t.Fatalf("%q became the class %q", line, class)
		}
	}
	if class := javaCrashClass("a.b token ended in Error"); class != "" {
		t.Fatalf("a sentence became the class %q", class)
	}
}

// A desktop app's native crash is its signal or exception code and offsets
// into binaries: from the handler's own frames, or found in the memory map.
func TestCrashFilesReadANativeCrash(t *testing.T) {
	windows := parseNativeCrash("urnetwork-native-crash 1\r\ntime_millis: 5\r\nexception: 0xC0000005\r\n\r\n"+
		"frame C:\\Users\\jane\\URnetwork.exe 0x1234\r\nframe ntdll.dll 0x10\r\nframe  0x1\r\n", defaultCrashReportSettings())
	if windows == nil || windows.exceptionCode != "0xc0000005" || windows.signal != 0 {
		t.Fatalf("windows: %+v", windows)
	}
	crashFilesTestRequireFrames(t, &crashReportCallStack{Frames: windows.frames}, "URnetwork.exe+4660", "ntdll.dll+16")

	linux := parseNativeCrash(`urnetwork-native-crash 1
time_millis: 5
signal: 6

pc 0x55000001010
pc 0x7f0000002020
pc 0x1
55000000000-55000001000 r--p 00000000 fd:00 12 /home/jane/apps/ur network
55000001000-55000002000 r-xp 00001000 fd:00 12 /home/jane/apps/ur network
7f0000000000-7f0000001000 r--p 00000000 fd:00 13 /usr/lib/libc.so.6 (deleted)
7f0000002000-7f0000003000 r-xp 00002000 fd:00 13 /usr/lib/libc.so.6 (deleted)
7f0000008000-7f0000009000 rw-p 00000000 00:00 0 [stack]
`, defaultCrashReportSettings())
	if linux == nil || linux.signal != 6 || linux.exceptionCode != "" {
		t.Fatalf("linux: %+v", linux)
	}
	crashFilesTestRequireFrames(t, &crashReportCallStack{Frames: linux.frames}, "ur network+4112", "libc.so.6+8224")

	if parseNativeCrash("something else\n", defaultCrashReportSettings()) != nil {
		t.Fatal("a file of another kind is a crash")
	}

	// read once and removed
	clock := &crashReportTestClock{now: crashReportTestNow}
	storeDir, logDir := t.TempDir(), t.TempDir()
	newCrashFilesTestStore(storeDir, EventPlatformLinux, clock).TakeCrashFiles(logDir, nil)
	clock.Advance(time.Hour)
	path := filepath.Join(logDir, nativeCrashPendingFileName)
	crashFilesTestWrite(t, path, fmt.Sprintf("urnetwork-native-crash 1\ntime_millis: %d\nsignal: 6\n\n", clock.Now().UnixMilli()))
	store := newCrashFilesTestStore(storeDir, EventPlatformLinux, clock)
	if count := store.TakeCrashFiles(logDir, nil); count != 1 {
		t.Fatalf("%d reports", count)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the record stayed: %v", err)
	}
}

// The native crashes the system kept are reports only from the first look on,
// each once.
func TestCrashFilesTakeTheSystemsNativeCrashesOnce(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	storeDir, logDir := t.TempDir(), t.TempDir()
	store := newCrashFilesTestStore(storeDir, EventPlatformAndroid, clock)
	before := crashReportTestNow.Add(-time.Hour).UnixMilli()
	if store.AddNativeCrash(before, 11) != 0 {
		t.Fatal("a crash was kept before the first look")
	}
	store.TakeCrashFiles(logDir, nil)
	if store.AddNativeCrash(before, 11) != 0 {
		t.Fatal("a crash from before the first look was kept")
	}
	clock.Advance(time.Hour)
	for start := range 2 {
		store = newCrashFilesTestStore(storeDir, EventPlatformAndroid, clock)
		store.TakeCrashFiles(logDir, nil)
		if count := store.AddNativeCrash(crashReportTestNow.Add(time.Minute).UnixMilli(), 11); count != 1-start {
			t.Fatalf("start %d kept %d reports", start, count)
		}
	}
}

// The question shows for such a crash, and nothing leaves without Send.
func TestCrashFilesAreAskedAbout(t *testing.T) {
	clock := &crashReportTestClock{now: crashReportTestNow}
	storeDir, logDir := t.TempDir(), t.TempDir()
	newCrashFilesTestStore(storeDir, EventPlatformWindows, clock).TakeCrashFiles(logDir, nil)
	crashFilesTestWrite(t, filepath.Join(logDir, goCrashFileName), crashFilesTestGoCrash)
	store := newCrashFilesTestStore(storeDir, EventPlatformWindows, clock)
	store.TakeCrashFiles(logDir, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sender := &crashReportTestSender{}
	vc := newCrashReportViewController(ctx, store, store.settings, sender.send, func() bool { return true })
	defer vc.Close()
	vc.Start()
	deadline := time.Now().Add(10 * time.Second)
	for !vc.GetSnapshot().ShowPrompt {
		if deadline.Before(time.Now()) {
			t.Fatal("the question does not show")
		}
		time.Sleep(time.Millisecond)
	}
	if sender.count() != 0 {
		t.Fatal("a report was sent without an answer")
	}
	vc.DontSend()
	for len(crashFilesTestReports(t, store)) != 0 {
		if deadline.Before(time.Now()) {
			t.Fatal("the report stayed after Don't send")
		}
		time.Sleep(time.Millisecond)
	}
	if sender.count() != 0 {
		t.Fatal("a report was sent after Don't send")
	}
}
