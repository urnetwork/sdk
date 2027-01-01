//go:build !js && !ios_extension && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/goapp"
)

const testingGoAppManifest = `{"formatVersion":1,"goVersion":"go1.27.5","id":"test","wasmTool":{"file":"go-tool.wasm"},"packages":[
	{"importPath":"fmt","file":"lib/fmt.a","imports":["runtime"]},{"importPath":"runtime","file":"lib/runtime.a"}]}`

// A wasm file that imports ur.evs.read and nothing else.
const testingGoAppFileBytes = "\x00asm\x01\x00\x00\x00" + "\x01\x04\x01\x60\x00\x00" + "\x02\x0f\x01" + "\x06ur.evs" + "\x04read" + "\x00\x00"

func testingNoModuleSession(context.Context) (sidecar.FetchSession, error) {
	return nil, errors.New("no way out")
}

// The compiler's page: it answers the manifest, and each call of a tool with the file above. asked counts the calls by the
// tool's first argument.
func testingGoAppToolPage(t *testing.T, asked map[string]int) func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
	return func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		ended := &goAppMessageHead{Type: "ended", Run: head.Run, Reason: "exited", Code: json.RawMessage("0")}
		switch head.Type {
		case "read":
			engine.say(ended, []byte(testingGoAppManifest))
		case "load":
			if head.MaxByteCount < 7 {
				engine.say(&goAppMessageHead{Type: "loaded", Run: head.Run, ByteCount: 7}, nil)
				engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "refused", Code: json.RawMessage(`"no_file"`)}, nil)
				return
			}
			engine.say(&goAppMessageHead{Type: "loaded", Run: head.Run, DoneByteCount: 7, ByteCount: 7}, nil)
			engine.say(ended, nil)
		case "tool":
			if head.Module != "go-tool.wasm" || head.Args[0] != "go-tool" || len(head.Environment) != 0 {
				t.Errorf("the engine was asked for %s %q %q", head.Module, head.Args, head.Environment)
			}
			for _, file := range head.Files {
				if !strings.HasPrefix(file.Path, "/") || (file.Name != "") != strings.HasPrefix(file.Name, "lib/") {
					t.Errorf("the engine was given %+v", file)
				}
			}
			asked[head.Args[1]] += 1
			outputs := []string{}
			if err := json.Unmarshal(head.Outputs, &outputs); err != nil || len(outputs) != 1 {
				t.Errorf("a tool was asked for %s", head.Outputs)
				return
			}
			byteCount := len(testingGoAppFileBytes)
			ended.Outputs = testingGoAppJson([]goAppFileHead{{Path: outputs[0], ByteCount: &byteCount}})
			engine.say(ended, []byte(testingGoAppFileBytes))
		default:
			t.Errorf("message %s", head.Type)
		}
	}
}

// The core's driver builds in the app's engine: its calls have the tool's own name first and paths from the top, one engine
// serves them all, and a second build compiles nothing that the first one did.
func TestGoAppPhoneBuilderBuilds(t *testing.T) {
	asked := map[string]int{}
	host := &testingGoAppHost{page: testingGoAppToolPage(t, asked)}
	builder := newGoAppWebBuilder(newGoAppTools(host, time.Hour), testingNoModuleSession, func() { t.Error("a phone's toolchain never changes") })
	if goVersion, toolsByteCount := builder.GoAppToolchain(); goVersion != goapp.ToolchainGoVersion || toolsByteCount != 0 {
		t.Errorf("the toolchain is %s with %d bytes to come", goVersion, toolsByteCount)
	}
	source := fstest.MapFS{
		"go.mod":  {Data: []byte("module app\n\ngo 1.27\n")},
		"main.go": {Data: []byte("package main\n\nimport \"app/a\"\n\nfunc main() { a.A() }\n")},
		"a/a.go":  {Data: []byte("package a\n\nimport \"fmt\"\n\nfunc A() { fmt.Println() }\n")},
	}
	engine := (*testingGoAppEngine)(nil)
	for range 2 {
		built, err := builder.BuildGoApp(testingGoAppContext(t), &sidecar.GoAppBuildRun{Source: source})
		if err != nil {
			t.Fatal(err)
		}
		if string(built.File) != testingGoAppFileBytes || !slices.Equal(built.Modules, []string{"ur.evs"}) || built.GoVersion != "go1.27.5" {
			t.Errorf("built %+v", built)
		}
		if engine != nil && engine != host.engine {
			t.Error("the second build has an engine of its own")
		}
		engine = host.engine
	}
	if asked["compile"] != 2 || asked["link"] != 2 {
		t.Errorf("two builds of two packages asked for %v", asked)
	}
	if !host.toolchain {
		t.Error("the engine was opened without its toolchain")
	}
}

// The engine with the compiler goes a while after the last build, and not while one is out.
func TestGoAppToolsEngineCloses(t *testing.T) {
	host := &testingGoAppHost{page: func(*testingGoAppEngine, *goAppMessageHead, []byte) {}}
	tools := newGoAppTools(host, 10*time.Millisecond)
	first, releaseFirst := tools.hold()
	second, releaseSecond := tools.hold()
	if first != second {
		t.Error("two builds have two engines")
	}
	releaseFirst()
	releaseFirst()
	time.Sleep(50 * time.Millisecond)
	if second.hasEnded() {
		t.Error("the engine went while a build was out")
	}
	releaseSecond()
	select {
	case <-second.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the engine stays")
	}
	third, release := tools.hold()
	defer release()
	if third == first || third.hasEnded() {
		t.Error("a later build has the engine that went")
	}
}

// An engine whose page writes what the sdk can't read is given up, and its web view is closed before another one opens.
func TestGoAppToolsReplacesALostEngine(t *testing.T) {
	host := &testingGoAppHost{page: func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		engine.listener.Received([]byte("no head"))
	}}
	tools := newGoAppTools(host, time.Hour)
	if _, err := tools.readManifest(testingGoAppContext(t)); !errors.Is(err, errGoAppEngineLost) {
		t.Fatalf("an unreadable page: %v", err)
	}
	lost := host.engine
	_, release := tools.hold()
	defer release()
	if host.engine == lost {
		t.Error("the lost engine is used again")
	}
	select {
	case <-lost.closed:
	default:
		t.Error("the lost engine's web view stays")
	}
}

// A build that waits for its turn as another one is stopped goes on with the next engine.
func TestGoAppToolsOutliveAnotherBuildsStop(t *testing.T) {
	var runId *int
	host := &testingGoAppHost{page: func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		switch {
		case head.Type == "tool" && head.Module == "endless":
			runId = head.Run
		case head.Type == "stop":
			engine.say(&goAppMessageHead{Type: "ended", Run: runId, Reason: "stopped"}, nil)
		default:
			engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "exited", Code: json.RawMessage("0"), Outputs: json.RawMessage("[]")}, nil)
		}
	}}
	tools := newGoAppTools(host, time.Hour)
	engines := []*testingGoAppEngine{}
	err := tools.use(func(engine *goAppWebEngine) error {
		engines = append(engines, host.engine)
		if len(engines) == 1 {
			stopped, cancel := context.WithCancel(testingGoAppContext(t))
			cancel()
			if _, err := engine.runTool(stopped, &goAppTool{module: "endless"}); !errors.Is(err, context.Canceled) {
				t.Errorf("the stopped build: %v", err)
			}
		}
		_, err := engine.runTool(testingGoAppContext(t), &goAppTool{module: "other"})
		return err
	})
	if err != nil || len(engines) != 2 || engines[0] == engines[1] {
		t.Errorf("the other build: %v, with %d engines", err, len(engines))
	}
	select {
	case <-engines[0].closed:
	default:
		t.Error("the stopped program's web view stays")
	}
}

func TestGoAppKeptFilesHaveACeiling(t *testing.T) {
	kept := &goAppKeptFiles{maxByteCount: 10, nameFiles: map[string][]byte{}}
	kept.put("a", make([]byte, 4))
	kept.put("b", make([]byte, 4))
	if _, ok := kept.get("a"); !ok {
		t.Error("a is gone")
	}
	kept.put("c", make([]byte, 4))
	kept.put("large", make([]byte, 11))
	kept.put("c", make([]byte, 5))
	names := []string{}
	for _, name := range []string{"a", "b", "c", "large"} {
		if _, ok := kept.get(name); ok {
			names = append(names, name)
		}
	}
	if !slices.Equal(names, []string{"a", "c"}) || kept.byteCount != 9 || len(kept.names) != 2 {
		t.Errorf("kept %q, %d bytes, order %q", names, kept.byteCount, kept.names)
	}

	// a phone gives all of Go less than what a build may keep elsewhere
	kept.maxByteCount = goAppKeptMaxByteCount
	limit := debug.SetMemoryLimit(48 * 1024 * 1024)
	defer debug.SetMemoryLimit(limit)
	for _, name := range []string{"a", "b", "c", "d"} {
		kept.put(name, make([]byte, 5*1024*1024))
	}
	if kept.byteCount != 10*1024*1024 || !slices.Equal(kept.names, []string{"c", "d"}) {
		t.Errorf("with 48 MB for Go: kept %d bytes, %q", kept.byteCount, kept.names)
	}

	kept.clear()
	if _, ok := kept.get("d"); ok || kept.byteCount != 0 {
		t.Errorf("%d bytes kept where memory is short", kept.byteCount)
	}
	kept.put("e", make([]byte, 5))
	if _, ok := kept.get("e"); !ok {
		t.Error("nothing is kept afterwards")
	}
}

// ur.io's driver, played by this test: it sends each request once the answer to the one before is there.
type testingGoAppDriver struct {
	run      *int
	requests []testingGoAppRequest
	answers  []*goAppBuildHead
	contents [][][]byte
	rests    [][]byte
}

type testingGoAppRequest struct {
	name string
	head *goAppBuildHead
	body []byte
}

func (self *testingGoAppDriver) page(t *testing.T, tools func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte)) func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
	return func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		switch head.Type {
		case "start":
			self.run = head.Run
			if head.Module != "go-build.wasm" || !strings.Contains(string(head.Areas), `"ur.build"`) {
				t.Errorf("the engine was asked to run %s with %s", head.Module, head.Areas)
			}
		case "answer":
			answer, contents, rest, err := decodeGoAppBuildMessage(content)
			if err != nil || string(head.Code) != "0" {
				t.Errorf("answered %s %v", head.Code, err)
				answer = &goAppBuildHead{}
			}
			self.answers, self.contents, self.rests = append(self.answers, answer), append(self.contents, contents), append(self.rests, rest)
		case "stop":
			engine.say(&goAppMessageHead{Type: "ended", Run: self.run, Reason: "stopped"}, nil)
			return
		default:
			tools(engine, head, content)
			return
		}
		at := len(self.answers)
		if at == len(self.requests) {
			engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "exited", Code: json.RawMessage("0")}, nil)
			return
		}
		request, err := encodeGoAppBuildMessage(self.requests[at].head, self.requests[at].body)
		if err != nil {
			t.Error(err)
			return
		}
		engine.say(&goAppMessageHead{Type: "call", Run: head.Run, Area: "ur.build", Name: self.requests[at].name, Id: uint32(at + 1)}, request)
	}
}

// What the driver on ur.io asks for is answered, and what it says at its end is the core's.
func TestGoAppPageBuilderAnswersTheDriver(t *testing.T) {
	end := &goAppBuildHead{GoVersion: "go1.27.5", Modules: []string{"ur.evs"}}
	endBody := end.add("go.sum", []byte("sums"), end.add("", []byte(testingGoAppFileBytes), nil))
	driver := &testingGoAppDriver{requests: []testingGoAppRequest{
		{name: "begin", head: &goAppBuildHead{}},
		{name: "progress", head: &goAppBuildHead{Phase: "modules", DoneCount: 1, TotalCount: 2}},
		{name: "kept", head: &goAppBuildHead{Name: "compiled/a"}},
		{name: "keep", head: &goAppBuildHead{Name: "compiled/a"}, body: []byte("archive")},
		{name: "kept", head: &goAppBuildHead{Name: "compiled/a"}},
		{name: "fetch", head: &goAppBuildHead{Url: "https://notes.example/list", MaxByteCount: 100}},
		{name: "fetch", head: &goAppBuildHead{Url: "https://proxy.golang.org.notes.example/list", MaxByteCount: 100}},
		{name: "fetch", head: &goAppBuildHead{Url: goAppModuleProxyUrl + "notes.example/@latest", MaxByteCount: 100}},
		{name: "tool", head: &goAppBuildHead{
			Arguments: []string{"compile", "-p=main"}, Outputs: []string{"out/main.a"},
			Files: []goAppBuildFile{{Path: "lib/runtime.a", Name: "lib/runtime.a"}, {Path: "src/main.go", ByteCount: 4}},
		}, body: []byte("main")},
		{name: "progress", head: &goAppBuildHead{Phase: "compile", DoneCount: 1, TotalCount: 1}},
		{name: "progress", head: &goAppBuildHead{Phase: "link"}},
		{name: "end", head: end, body: endBody},
	}}
	asked := map[string]int{}
	announceReady := make(chan struct{})
	host := &testingGoAppHost{announceReady: announceReady, toolsByteCount: 7, page: driver.page(t, testingGoAppToolPage(t, asked))}
	changed := make(chan struct{}, 1)
	openCount := 0
	builder := newGoAppPageBuilder(newGoAppTools(host, time.Hour), func(ctx context.Context) (sidecar.FetchSession, error) {
		openCount += 1
		return nil, errors.New("no way out")
	}, func() { changed <- struct{}{} })

	// what is to be downloaded is known a moment after the first question
	if _, toolsByteCount := builder.GoAppToolchain(); 0 <= toolsByteCount {
		t.Errorf("%d bytes to come before anybody knows", toolsByteCount)
	}
	close(announceReady)
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("nobody says how much is to be downloaded")
	}
	if _, toolsByteCount := builder.GoAppToolchain(); toolsByteCount != 7 {
		t.Errorf("%d bytes to come", toolsByteCount)
	}

	steps := []sidecar.GoAppBuildProgress{}
	built, err := builder.BuildGoApp(testingGoAppContext(t), &sidecar.GoAppBuildRun{
		Source: fstest.MapFS{"go.mod": {Data: []byte("module app\n")}, "a/a.go": {Data: []byte("package a\n")}}, AddModules: true,
		Progress: func(progress *sidecar.GoAppBuildProgress) { steps = append(steps, *progress) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(built.File) != testingGoAppFileBytes || built.GoVersion != "go1.27.5" || !slices.Equal(built.Modules, []string{"ur.evs"}) || string(built.ChangedFiles["go.sum"]) != "sums" || len(built.ChangedFiles) != 1 {
		t.Errorf("built %+v", built)
	}
	if !slices.Equal(steps, []sidecar.GoAppBuildProgress{
		{Phase: sidecar.GoAppPhaseTools, DoneCount: 7, TotalCount: 7},
		{Phase: sidecar.GoAppPhaseModules, DoneCount: 1, TotalCount: 2},
		{Phase: sidecar.GoAppPhaseCompile, DoneCount: 1, TotalCount: 1},
	}) {
		t.Errorf("steps %+v", steps)
	}
	if _, toolsByteCount := builder.GoAppToolchain(); toolsByteCount != 0 {
		t.Errorf("%d bytes to come after a build", toolsByteCount)
	}

	begin, contents := driver.answers[0], driver.contents[0]
	if !begin.AddModules || len(begin.Files) != 3 || string(contents[0]) != testingGoAppManifest || begin.Files[1].Path != "a/a.go" || string(contents[1]) != "package a\n" || string(contents[2]) != "module app\n" {
		t.Errorf("the driver was given %+v", begin)
	}
	if !driver.answers[2].Missing || driver.answers[4].Missing || string(driver.rests[4]) != "archive" {
		t.Errorf("an earlier build left %+v and then %+v %q", driver.answers[2], driver.answers[4], driver.rests[4])
	}
	for _, at := range []int{5, 6} {
		if !strings.Contains(driver.answers[at].Message, "Go's proxy alone") {
			t.Errorf("another place was asked: %+v", driver.answers[at])
		}
	}
	if !strings.Contains(driver.answers[7].Message, "no way out") || openCount != 1 {
		t.Errorf("a download without a way out: %+v, %d sessions", driver.answers[7], openCount)
	}
	if asked["compile"] != 1 || len(driver.answers[8].Files) != 3 || driver.answers[8].Files[2].Path != "out/main.a" || string(driver.contents[8][2]) != testingGoAppFileBytes {
		t.Errorf("the tool gave %+v", driver.answers[8])
	}
}

// A build's faults, modules that don't come, and a driver that ends without a word are the core's errors.
func TestGoAppPageBuilderSaysWhatWentWrong(t *testing.T) {
	build := func(requests ...testingGoAppRequest) error {
		driver := &testingGoAppDriver{requests: requests}
		host := &testingGoAppHost{toolsByteCount: 7, page: driver.page(t, testingGoAppToolPage(t, map[string]int{}))}
		builder := newGoAppPageBuilder(newGoAppTools(host, time.Hour), testingNoModuleSession, func() {})
		builder.look()
		_, err := builder.BuildGoApp(testingGoAppContext(t), &sidecar.GoAppBuildRun{Source: fstest.MapFS{}})
		return err
	}
	sourceErr, modulesErr := (*sidecar.GoAppSourceError)(nil), (*sidecar.GoAppModulesError)(nil)
	// in the driver's own form
	faults := &goAppBuildHead{}
	if err := json.Unmarshal(testingGoAppJson(map[string]any{"faults": []*goapp.Diagnostic{{File: "main.go", Line: 5, Column: 8, Message: "undefined: x", InModule: true, MissingImport: "notes.example/none"}}}), faults); err != nil {
		t.Fatal(err)
	}
	if err := build(testingGoAppRequest{name: "end", head: faults}); !errors.As(err, &sourceErr) || len(sourceErr.Faults) != 1 ||
		*sourceErr.Faults[0] != (sidecar.GoAppFault{Path: "main.go", InModule: true, Line: 5, Column: 8, Message: "undefined: x", MissingImport: "notes.example/none"}) {
		t.Errorf("a fault: %v", err)
	}
	if err := build(testingGoAppRequest{name: "end", head: &goAppBuildHead{MissingModules: []string{"notes.example/none@v1.0.0"}, Message: "the network is away"}}); !errors.As(err, &modulesErr) ||
		!slices.Equal(modulesErr.Modules, []string{"notes.example/none@v1.0.0"}) || modulesErr.Cause.Error() != "the network is away" {
		t.Errorf("a module that doesn't come: %v", err)
	}
	if err := build(testingGoAppRequest{name: "end", head: &goAppBuildHead{Message: "the engine ended"}}); err == nil || err.Error() != "the engine ended" {
		t.Errorf("a tool that fails: %v", err)
	}
	if err := build(testingGoAppRequest{name: "begin", head: &goAppBuildHead{}}); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Errorf("a driver that says nothing: %v", err)
	}
	if err := build(testingGoAppRequest{name: "elsewhere", head: &goAppBuildHead{}}); err == nil {
		t.Error("an unknown call ended in a file")
	}
}

// Why a browser can't build is known before anything is downloaded, and asked for once. Offline isn't such a reason, and is
// asked again.
func TestGoAppPageBuilderSaysWhereItCannotBuild(t *testing.T) {
	missing := func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		if head.Type != "read" {
			t.Errorf("message %s", head.Type)
		}
		engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "refused", Code: json.RawMessage(`"no_file"`)}, nil)
	}
	for _, test := range []struct {
		name string
		host GoAppEngineHost
		code string
	}{
		{"an old browser", testingOldGoAppHost{}, sidecar.GoAppCannotBuildEngine},
		{"a site without the toolchain", &testingGoAppHost{toolsByteCount: goAppToolsNone, page: missing}, sidecar.GoAppCannotBuildTools},
		{"offline", &testingGoAppHost{toolsByteCount: goAppToolsUnknown, page: missing}, ""},
	} {
		changedCount := 0
		builder := newGoAppPageBuilder(newGoAppTools(test.host, time.Hour), testingNoModuleSession, func() { changedCount += 1 })
		if code := builder.GoAppCannotBuild(); code != "" {
			t.Errorf("%s: %q before anybody knows", test.name, code)
		}
		if !builder.beginLook() || builder.beginLook() {
			t.Errorf("%s: it isn't asked, or twice at once", test.name)
		}
		builder.look()
		if code := builder.GoAppCannotBuild(); code != test.code || 0 <= builder.tools.toolsByteCount() {
			t.Errorf("%s: %q, %d bytes to come", test.name, code, builder.tools.toolsByteCount())
		}
		known := test.code != ""
		if known != (changedCount == 1) {
			t.Errorf("%s: told %d times", test.name, changedCount)
		}
		if builder.beginLook() == known {
			t.Errorf("%s: asked again, or never", test.name)
		}
	}
}

// What the person deleted under Storage is to be downloaded again, and is found out a while later.
func TestGoAppPageBuilderLooksAgain(t *testing.T) {
	host := &testingGoAppHost{page: testingGoAppToolPage(t, map[string]int{})}
	changedCount := 0
	builder := newGoAppPageBuilder(newGoAppTools(host, 0), testingNoModuleSession, func() { changedCount += 1 })
	for _, toolsByteCount := range []int64{0, 0, 7} {
		host.toolsByteCount = toolsByteCount
		builder.look()
		if engine := host.engine; builder.tools.toolsByteCount() != toolsByteCount {
			t.Errorf("%d bytes to come, not %d", builder.tools.toolsByteCount(), toolsByteCount)
		} else {
			// the next look opens another engine
			<-engine.closed
		}
	}
	if changedCount != 2 {
		t.Errorf("told %d times", changedCount)
	}
	if builder.beginLook() {
		t.Error("an answer of now is asked for again")
	}
	builder.lookTime = time.Now().Add(-goAppToolchainLookInterval)
	if !builder.beginLook() {
		t.Error("an old answer stands")
	}
}

// The person sees the size before anything is downloaded: a build that finds more to download than the page said, or before
// the page said anything, downloads nothing, and the page has the real size afterwards.
func TestGoAppPageBuilderDownloadsNoMoreThanItSaid(t *testing.T) {
	for _, said := range []bool{false, true} {
		host := &testingGoAppHost{page: testingGoAppToolPage(t, map[string]int{})}
		builder := newGoAppPageBuilder(newGoAppTools(host, time.Hour), testingNoModuleSession, func() {})
		if said {
			// the browser had it all, and lost it since
			builder.look()
		}
		if _, err := builder.BuildGoApp(testingGoAppContext(t), &sidecar.GoAppBuildRun{Source: fstest.MapFS{}}); !errors.Is(err, errGoAppToolsGone) {
			t.Errorf("a build that has to download first: %v", err)
		}
		if builder.tools.toolsByteCount() != 7 {
			t.Errorf("%d bytes to come", builder.tools.toolsByteCount())
		}
	}
}

// An app that came without the compiler says so before anybody tries, and opens no engine for it.
func TestGoAppPhoneBuilderWithoutToolchain(t *testing.T) {
	host := &testingGoAppHost{withoutToolchain: true}
	builder := newGoAppWebBuilder(newGoAppTools(host, time.Hour), testingNoModuleSession, func() {})
	if code := builder.(sidecar.GoAppBuilderLimit).GoAppCannotBuild(); code != sidecar.GoAppCannotBuildTools {
		t.Errorf("why it builds nothing: %q", code)
	}
	if _, err := builder.BuildGoApp(testingGoAppContext(t), &sidecar.GoAppBuildRun{Source: fstest.MapFS{}}); !errors.Is(err, errGoAppNoTools) || host.engine != nil {
		t.Errorf("the build gave %v, an engine %v", err, host.engine != nil)
	}
}

// A browser that can't open an engine at all.
type testingOldGoAppHost struct{}

func (testingOldGoAppHost) HasGoToolchain() bool { return true }

func (testingOldGoAppHost) OpenGoAppEngine(_ []byte, _ bool, listener GoAppEngineListener) GoAppEngine {
	listener.Ended(goAppEngineUnsupported)
	return testingNoGoAppEngine{}
}

type testingNoGoAppEngine struct{}

func (testingNoGoAppEngine) Send([]byte) {}
func (testingNoGoAppEngine) Close()      {}

// Ending a build ends the driver, and nothing of it goes on.
func TestGoAppPageBuilderStops(t *testing.T) {
	ctx, cancel := context.WithCancelCause(testingGoAppContext(t))
	errEnded := errors.New("the person ended it")
	driver := &testingGoAppDriver{requests: []testingGoAppRequest{{name: "fetch", head: &goAppBuildHead{Url: goAppModuleProxyUrl + "notes.example/@latest", MaxByteCount: 1}}}}
	host := &testingGoAppHost{toolsByteCount: 7, page: driver.page(t, testingGoAppToolPage(t, map[string]int{}))}
	builder := newGoAppPageBuilder(newGoAppTools(host, time.Hour), func(sessionCtx context.Context) (sidecar.FetchSession, error) {
		cancel(errEnded)
		<-sessionCtx.Done()
		return nil, sessionCtx.Err()
	}, func() {})
	builder.look()
	_, err := builder.BuildGoApp(ctx, &sidecar.GoAppBuildRun{Source: fstest.MapFS{}})
	if !errors.Is(err, errEnded) {
		t.Errorf("an ended build: %v", err)
	}
}

// What the page Worker may not import from the driver is the same there.
func TestGoAppPageBuilderNames(t *testing.T) {
	settings := goapp.DefaultBuildSettings()
	if goAppToolchainGoVersion != goapp.ToolchainGoVersion || goAppModuleProxyUrl != settings.ModuleProxyUrl+"/" || goAppModuleMaxByteCount != settings.ModuleMaxByteCount ||
		goAppModuleFetchTimeout != settings.ModuleFetchTimeout || goAppModuleFetchMaxCount != settings.ModuleFetchMaxCount || goAppModuleRedirectMaxCount != settings.ModuleRedirectMaxCount {
		t.Errorf("the driver has %s and %+v", goapp.ToolchainGoVersion, settings)
	}
	if goapp.BuildPhaseModules != "modules" || goapp.BuildPhaseLink != "link" {
		t.Errorf("the driver's phases are %s and %s", goapp.BuildPhaseModules, goapp.BuildPhaseLink)
	}
}

// A session whose dials the test takes.
type testingGoAppModuleSession struct {
	hosts      []string
	closeCount int
}

func (self *testingGoAppModuleSession) Resolve(_ context.Context, host string) ([]netip.Addr, error) {
	self.hosts = append(self.hosts, host)
	return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
}

func (self *testingGoAppModuleSession) DialPinned(context.Context, string, uint16, []netip.Addr) (net.Conn, error) {
	return nil, errors.New("this exit is gone")
}

func (self *testingGoAppModuleSession) Close() error {
	self.closeCount += 1
	return nil
}

// Every download leaves by the session, a session whose way is gone is replaced, and each is closed.
func TestGoAppModuleFetcherLeavesByItsSession(t *testing.T) {
	sessions := []*testingGoAppModuleSession{}
	fetcher := newGoAppModuleFetcher(testingGoAppContext(t), func(context.Context) (sidecar.FetchSession, error) {
		sessions = append(sessions, &testingGoAppModuleSession{})
		return sessions[len(sessions)-1], nil
	})
	for range 2 {
		if _, err := fetcher.fetch(testingGoAppContext(t), goAppModuleProxyUrl+"notes.example/@latest", 100); err == nil || !strings.Contains(err.Error(), "this exit is gone") {
			t.Errorf("a download over a lost exit: %v", err)
		}
	}
	fetcher.close()
	if len(sessions) != 2 {
		t.Fatalf("%d sessions", len(sessions))
	}
	for _, session := range sessions {
		if session.closeCount != 1 || !slices.Equal(session.hosts, []string{"proxy.golang.org"}) {
			t.Errorf("a session was asked for %q and closed %d times", session.hosts, session.closeCount)
		}
	}
	if _, err := fetcher.fetch(testingGoAppContext(t), goAppModuleProxyUrl+"notes.example/@latest", 100); !errors.Is(err, net.ErrClosed) {
		t.Errorf("a download after the build: %v", err)
	}
}

// A session that is still being opened as the build ends is given up. The download's own context doesn't end it.
func TestGoAppModuleFetcherClosesWhileItOpens(t *testing.T) {
	ctx := testingGoAppContext(t)
	opening := make(chan struct{})
	fetcher := newGoAppModuleFetcher(ctx, func(sessionCtx context.Context) (sidecar.FetchSession, error) {
		close(opening)
		<-sessionCtx.Done()
		return nil, sessionCtx.Err()
	})
	fetched := make(chan error, 1)
	go func() {
		_, err := fetcher.fetch(ctx, goAppModuleProxyUrl+"notes.example/@latest", 100)
		fetched <- err
	}()
	<-opening
	fetcher.close()
	if err := <-fetched; !errors.Is(err, context.Canceled) || ctx.Err() != nil {
		t.Errorf("a download as the build ended: %v, %v", err, ctx.Err())
	}
}

// A page that already has the list can answer before the first call
// returns. Either way the change must arrive and the next read must agree.
func TestGoAppPageBuilderImmediateEstimate(t *testing.T) {
	host := &testingGoAppHost{toolsByteCount: 7, page: testingGoAppToolPage(t, map[string]int{})}
	changed := make(chan struct{}, 1)
	builder := newGoAppPageBuilder(newGoAppTools(host, 0), testingNoModuleSession, func() { changed <- struct{}{} })
	if _, size := builder.GoAppToolchain(); 0 <= size && size != 7 {
		t.Errorf("first estimate is %d bytes", size)
	}
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("no estimate from the page")
	}
	if _, size := builder.GoAppToolchain(); size != 7 {
		t.Errorf("expected seven bytes after notification, got %d", size)
	}
}
