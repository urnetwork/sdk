package sdk

// The startup trace's files (startup_trace_file.go) and the burst that fills
// them (startup_trace.go): a killed process leaves the last line it wrote and
// the next feedback carries it, the burst after the tunnel's start is sampled
// closely, the killed process's file outlives the processes after it, a file
// is bounded, and its lines hold numbers and stage names only.

import (
	"archive/zip"
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const startupTraceKillTestRootEnv = "STARTUP_TRACE_KILL_TEST_ROOT"

// The extension's process, killed in the burst: its tunnel starts, the trace
// samples in real time, and right after one line is written the process kills
// itself with that line on its standard output.
func startupTraceKillTestProcess(t *testing.T, root string) {
	if err := SetLogDirForProcess(root, "extension"); err != nil {
		t.Fatal(err)
	}
	tracer := newStartupTracer(defaultStartupTraceSettings())
	var lastLine string
	tracer.host.Store(&startupTraceHost{
		footprint: func() int64 { return 47 * startupTraceTestMib },
		log:       func(line string) { lastLine = line },
	})
	sleepCount := 0
	// the trace's goroutine sleeps once it has written a line
	tracer.sleep = func(interval time.Duration) {
		sleepCount += 1
		if sleepCount == 8 {
			fmt.Printf("last:%s\n", lastLine)
			if process, err := os.FindProcess(os.Getpid()); err == nil {
				process.Kill()
			}
			select {}
		}
		time.Sleep(interval)
	}
	tracer.noteHostEvent("start-requested")
	tracer.noteHostEvent("tunnel-started")
	time.Sleep(30 * time.Second)
	t.Fatal("the process was not killed")
}

// The text of each file in an upload made now from this process's log root.
func startupTraceTestUpload(t *testing.T) map[string]string {
	t.Helper()
	zipPath, err := zipUploadLogs(uploadLogsMaxByteCount, nil, connect.DefaultLogger())
	if err != nil {
		t.Fatal(err)
	}
	zipReader, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zipReader.Close()
	texts := map[string]string{}
	for _, file := range zipReader.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		texts[file.Name] = string(content)
	}
	return texts
}

// A process killed in the burst after its tunnel starts leaves the last line
// it wrote, and the next "send feedback with logs" carries it: from the app's
// process when no extension runs, and from the next extension process, which
// has started its own file by then.
func TestStartupTraceKilledProcessLeavesItsLastLine(t *testing.T) {
	if root := os.Getenv(startupTraceKillTestRootEnv); root != "" {
		startupTraceKillTestProcess(t, root)
		return
	}
	restoreTestingLogDir(t)
	root := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), executable, "-test.run=^"+regexp.QuoteMeta(t.Name())+"$", "-test.count=1")
	command.Env = append(os.Environ(), startupTraceKillTestRootEnv+"="+root)
	output, err := command.Output()
	if err == nil {
		t.Fatalf("the process ended by itself:\n%s", output)
	}
	lastLine := ""
	scanner := bufio.NewScanner(strings.NewReader(string(output)))
	for scanner.Scan() {
		if line, ok := strings.CutPrefix(scanner.Text(), "last:"); ok {
			lastLine = line
		}
	}
	if !strings.HasPrefix(lastLine, "[memory] event=startup-trace ") {
		t.Fatalf("the process was not killed after a trace line (%v):\n%s", err, output)
	}

	// the app uploads while no extension runs
	if err := SetLogDirForProcess(root, "app"); err != nil {
		t.Fatal(err)
	}
	if text := startupTraceTestUpload(t)["extension/memory-trace.txt"]; !strings.HasSuffix(text, "Z "+lastLine+"\n") {
		t.Fatalf("the app's upload ends the killed process's trace with\n%q\nwant its last line\n%q", text[max(0, len(text)-900):], lastLine)
	}

	// the next extension process starts, and uploads
	if err := SetLogDirForProcess(root, "extension"); err != nil {
		t.Fatal(err)
	}
	newStartupTracer(defaultStartupTraceSettings()).noteHostEvent("initialized")
	texts := startupTraceTestUpload(t)
	if text := texts["extension/memory-trace-killed.txt"]; !strings.HasSuffix(text, "Z "+lastLine+"\n") {
		t.Fatalf("the extension's upload ends the killed process's trace with\n%q\nwant its last line\n%q", text[max(0, len(text)-900):], lastLine)
	}
	if text := texts["extension/memory-trace.txt"]; !strings.Contains(text, "event=startup-mark host_event=initialized ") {
		t.Fatalf("the running process's trace is %q, want its first mark", text)
	}
}

// From tunnel-started a trace samples every 20 ms for 2 s, then every 50 ms,
// and runs on for its window: over a running trace, and as its own trace when
// the start took longer than the first one.
func TestStartupTraceSamplesTheBurstClosely(t *testing.T) {
	check := func(lines []string, burstMillis int64) {
		t.Helper()
		lastMillis := int64(-1)
		for _, line := range startupTraceTestTraceLines(lines) {
			millis, err := strconv.ParseInt(startupTraceTestField(line, "t_ms"), 10, 64)
			if err != nil {
				t.Fatalf("a line has no time: %q", line)
			}
			if 0 <= lastMillis {
				want := int64(50)
				if burstMillis < lastMillis && lastMillis < burstMillis+2000 || lastMillis == 0 && burstMillis == 0 {
					want = 20
				}
				if got := millis - lastMillis; got != want {
					t.Fatalf("the line after %d ms comes %d ms later, want %d (the burst starts at %d ms)", lastMillis, got, want, burstMillis)
				}
			}
			lastMillis = millis
		}
		if lastMillis < burstMillis+4950 || burstMillis+5000 <= lastMillis {
			t.Fatalf("the last line is at %d ms, want it within 50 ms of 5 s after the burst's start at %d ms", lastMillis, burstMillis)
		}
	}

	running := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	running.onSample = func(index int) {
		if index == 41 {
			// during the sample at 2 s
			running.tracer.noteHostEvent("tunnel-started")
		}
	}
	running.run(t, "start-requested")
	lines, _ := running.lines()
	check(lines, 2000)

	late := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	late.run(t, "tunnel-started")
	lines, _ = late.lines()
	check(lines, 0)
}

// The lines of the trace file name in dir, without their times; none when
// there is no such file.
func startupTraceTestFileLines(t *testing.T, dir string, name string) []string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
	for i, stampedLine := range lines {
		stamp, line, _ := strings.Cut(stampedLine, " ")
		if _, err := time.Parse(startupTraceFileTimeLayout, stamp); err != nil {
			t.Fatalf("a line of %s has no time: %q", name, stampedLine)
		}
		lines[i] = line
	}
	return lines
}

// The newest process that ended inside a trace keeps its file while processes
// that end outside one come and go, and another killed process moves it back
// one. A trace ended by its window or by the tunnel's stop is no kill.
func TestStartupTraceFileKeepsTheKilledProcess(t *testing.T) {
	dir := t.TempDir()
	newProcess := func(name string) *startupTraceTestFixture {
		fixture := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
		fixture.tracer.file.dir = func() string { return dir }
		fixture.tracer.emitFile("process=" + name)
		return fixture
	}
	// a process that ends inside its first trace
	killedProcess := func(name string) {
		process := newProcess(name)
		process.tracer.emitFile(startupTraceLine(1, 1, 0, "start-requested", "", &startupTraceSample{}))
	}
	check := func(name string, want string) {
		t.Helper()
		lines := startupTraceTestFileLines(t, dir, name)
		if len(lines) == 0 || lines[0] != "process="+want {
			t.Fatalf("%s holds %q, want process %s", name, lines, want)
		}
	}

	killedProcess("a")
	newProcess("b").run(t, "start-requested")
	check(startupTraceKilledFileName, "a")

	stopped := newProcess("c")
	check(startupTracePreviousFileName, "b")
	stopped.onSample = func(index int) {
		if index == 3 {
			stopped.tracer.noteHostEvent("tunnel-stopped")
		}
	}
	stopped.run(t, "start-requested")
	lines, _ := stopped.lines()
	if got := len(startupTraceTestTraceLines(lines)); got != 3 {
		t.Fatalf("a trace wrote %d lines, want the 3 to the tunnel's stop", got)
	}

	killedProcess("d")
	check(startupTraceKilledFileName, "a")
	check(startupTracePreviousFileName, "c")

	newProcess("e")
	check(startupTraceFileName, "e")
	check(startupTraceKilledFileName, "d")
	check(startupTracePreviousFileName, "a")
}

// A process's file holds at most its bound, in whole lines.
func TestStartupTraceFileIsBounded(t *testing.T) {
	dir := t.TempDir()
	settings := defaultStartupTraceSettings()
	settings.FileMaxByteCount = 16 * 1024
	fixture := newStartupTraceTestFixture(t, settings)
	fixture.tracer.file.dir = func() string { return dir }
	fixture.run(t, "tunnel-started")
	info, err := os.Stat(filepath.Join(dir, startupTraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 15*1024 || 16*1024 < info.Size() {
		t.Fatalf("the trace file holds %d bytes, want it full to its 16 KiB", info.Size())
	}
	for _, line := range startupTraceTestFileLines(t, dir, startupTraceFileName) {
		// the last field of a sample without a device, and of the trace's end,
		// which is short enough for the room a sample did not fit in
		if !strings.HasSuffix(line, " device=none") && !strings.HasSuffix(line, " reason=window") {
			t.Fatalf("the trace file cut a line: %q", line)
		}
	}

	// the default bound holds the most one start writes, with room for three
	// more
	full := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	fullDir := t.TempDir()
	full.tracer.file.dir = func() string { return fullDir }
	full.onSample = func(index int) {
		if index == 100 {
			full.tracer.noteHostEvent("tunnel-started")
		}
	}
	full.run(t, "start-requested")
	if info, err = os.Stat(filepath.Join(fullDir, startupTraceFileName)); err != nil || defaultStartupTraceSettings().FileMaxByteCount/4 < info.Size() {
		t.Fatalf("one start writes %v (%v), want at most a quarter of the bound", info, err)
	}
	lines := startupTraceTestFileLines(t, fullDir, startupTraceFileName)
	if got := startupTraceTestField(lines[len(lines)-1], "event"); got != "startup-trace-end" {
		t.Fatalf("the trace file ends with %q, want the trace's end", lines[len(lines)-1])
	}
}

// Every field of every line in the trace file is a number, or one of the names
// the sdk and the host give their stages and events. The census's groups, Go
// function names, reach glog and not the file, and a host event's text cannot
// carry an address or a name with its punctuation.
func TestStartupTraceFileHoldsNumbersAndStageNamesOnly(t *testing.T) {
	dir := t.TempDir()
	fixture := newStartupTraceTestFixture(t, defaultStartupTraceSettings())
	tracer := fixture.tracer
	tracer.file.dir = func() string { return dir }
	tracer.census = func(reason string, elapsed time.Duration, sample *startupTraceSample) []string {
		return startupTraceCensus(tracer.settings, reason, elapsed, sample)
	}
	fixture.goTotal = func(index int) int64 { return int64(index) * startupTraceTestMib }
	tracer.noteRepeatStart(memoryReportRepeatStartLine(&memoryReportPrevious{ProcessSequence: 3, LastEvent: "tunnel-started"}))
	tracer.noteHostEvent("initialized")
	fixture.run(t, "start-requested")
	tracer.noteHostEvent("tunnel-stopped")

	names := map[string][]string{
		"event":               {"startup-trace", "startup-trace-end", "startup-mark", "startup-census", "repeat-start"},
		"host_event":          defaultStartupTraceSettings().MarkEventNames,
		"trigger":             {"start-requested", "device-created", "tunnel-started"},
		"stage":               {"no-device", "device", "carrier", "exits"},
		"device":              {"none"},
		"brake":               {"released"},
		"reason":              {"repeat-growth", "window", "stop"},
		"census":              {"unconditional"},
		"previous_last_event": {"tunnel-started"},
	}
	events := map[string]bool{}
	for _, line := range startupTraceTestFileLines(t, dir, startupTraceFileName) {
		fields := strings.Fields(line)
		if fields[0] != "[memory]" {
			t.Fatalf("a line is %q", line)
		}
		events[startupTraceTestField(line, "event")] = true
		for _, field := range fields[1:] {
			key, value, _ := strings.Cut(field, "=")
			if _, err := strconv.ParseInt(value, 10, 64); err != nil && !slices.Contains(names[key], value) {
				t.Errorf("%s is neither a number nor a known name: %q", field, line)
			}
		}
	}
	for _, event := range names["event"] {
		if !events[event] {
			t.Errorf("the trace file has no %s line", event)
		}
	}
	glogLines, _ := fixture.lines()
	if !strings.Contains(strings.Join(glogLines, "\n"), "event=startup-census-groups ") {
		t.Error("the census's groups did not reach glog")
	}
	if got := memoryReportEventName("a@b.example 192.0.2.1:443 /x"); strings.ContainsAny(got, "@.:/ ") {
		t.Errorf("a host event's name is %q", got)
	}
}
