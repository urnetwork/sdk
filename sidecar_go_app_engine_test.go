//go:build !js && !ios_extension

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// An app whose web view is this test: page answers the messages that the sdk sends, on one goroutine as a page does.
type testingGoAppHost struct {
	page func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte)
	// said by the page as it opens
	toolsByteCount int64
	// of an app that came without the compiler
	withoutToolchain bool
	// what the last engine was opened with
	pageBytes []byte
	toolchain bool
	engine    *testingGoAppEngine
}

type testingGoAppEngine struct {
	listener GoAppEngineListener
	messages chan []byte
	closed   chan struct{}
	once     sync.Once
}

func (self *testingGoAppHost) HasGoToolchain() bool {
	return !self.withoutToolchain
}

func (self *testingGoAppHost) OpenGoAppEngine(page []byte, toolchain bool, listener GoAppEngineListener) GoAppEngine {
	engine := &testingGoAppEngine{listener: listener, messages: make(chan []byte, 256), closed: make(chan struct{})}
	self.pageBytes, self.toolchain, self.engine = page, toolchain, engine
	go func() {
		engine.say(&goAppMessageHead{Type: "ready", Version: goAppEngineVersion, ToolsByteCount: self.toolsByteCount}, nil)
		for {
			select {
			case message := <-engine.messages:
				head, content, err := decodeGoAppMessage(message)
				if err != nil {
					panic(err)
				}
				self.page(engine, head, content)
			case <-engine.closed:
				listener.Ended(goAppEngineClosed)
				return
			}
		}
	}()
	return engine
}

func (self *testingGoAppEngine) Send(message []byte) {
	self.messages <- slices.Clone(message)
}

func (self *testingGoAppEngine) Close() {
	self.once.Do(func() { close(self.closed) })
}

// Passes a message to the sdk as the binding does: the bytes are gone after the call.
func (self *testingGoAppEngine) say(head *goAppMessageHead, content []byte) {
	message, err := encodeGoAppMessage(head, content)
	if err != nil {
		panic(err)
	}
	self.listener.Received(message)
	clear(message)
}

func testingGoAppContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// A tool's files, outputs and what it prints reach the caller, and what an earlier run still says doesn't.
func TestGoAppToolRuns(t *testing.T) {
	host := &testingGoAppHost{page: func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		if head.Type != "tool" {
			t.Errorf("message %s", head.Type)
			return
		}
		earlier := *head.Run - 1
		engine.say(&goAppMessageHead{Type: "output", Run: &earlier, Stream: 1}, []byte("an earlier run's"))
		engine.say(&goAppMessageHead{Type: "output", Run: head.Run, Stream: 1}, []byte("one "))
		engine.say(&goAppMessageHead{Type: "output", Run: head.Run, Stream: 2}, []byte("warning"))
		engine.say(&goAppMessageHead{Type: "output", Run: head.Run, Stream: 1}, []byte("two"))
		files, _ := json.Marshal(head.Files)
		content = append(append([]byte{}, content...), files...)
		engine.say(&goAppMessageHead{
			Type: "ended", Run: head.Run, Reason: "exited", Code: json.RawMessage("2"),
			Outputs: json.RawMessage(`[{"path":"/out/a","byteCount":8},{"path":"/out/none","missing":true},{"path":"/out/files","byteCount":` +
				string(testingGoAppJson(len(files))) + `}]`),
			Stats: &goAppEngineStats{MemoryByteCount: 65536},
		}, content)
	}}
	engine := openGoAppWebEngine(host, true)
	defer engine.close()
	for range 2 {
		result, err := engine.runTool(testingGoAppContext(t), &goAppTool{
			module:  "go-tool.wasm",
			args:    []string{"go-tool", "compile"},
			files:   []goAppToolFile{{path: "/src/main.go", content: []byte("main")}, {path: "/lib/fmt.a", name: "lib/fmt.a"}, {path: "/src/empty.go"}, {path: "/src/b.go", content: []byte("more")}},
			outputs: []string{"/out/a", "/out/none", "/out/files"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.exitCode != 2 || string(result.stdout) != "one two" || string(result.stderr) != "warning" || result.stats.MemoryByteCount != 65536 {
			t.Errorf("the tool answered %+v", result)
		}
		if string(result.outputs["/out/a"]) != "mainmore" || len(result.outputs) != 2 {
			t.Errorf("the tool wrote %q", result.outputs)
		}
		want := `[{"path":"/src/main.go","byteCount":4},{"path":"/lib/fmt.a","name":"lib/fmt.a"},{"path":"/src/empty.go","byteCount":0},{"path":"/src/b.go","byteCount":4}]`
		if string(result.outputs["/out/files"]) != want {
			t.Errorf("the page was given %s", result.outputs["/out/files"])
		}
	}
	if !host.toolchain || !slices.Equal(host.pageBytes, goAppEnginePage) {
		t.Error("the engine was opened with another page, or without the toolchain")
	}
}

// The toolchain's manifest comes through the engine, as its other files do.
func TestGoAppToolchainFileIsRead(t *testing.T) {
	host := &testingGoAppHost{page: func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		if head.Type != "read" {
			t.Errorf("message %s", head.Type)
		}
		if head.Name != "manifest.json" {
			engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "refused", Code: json.RawMessage(`"no_file"`)}, nil)
			return
		}
		engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "exited", Code: json.RawMessage("0")}, []byte("{}"))
	}}
	engine := openGoAppWebEngine(host, true)
	defer engine.close()
	content, err := engine.readToolchainFile(testingGoAppContext(t), "manifest.json")
	if err != nil || string(content) != "{}" {
		t.Errorf("the manifest reads %q, %v", content, err)
	}
	if _, err := engine.readToolchainFile(testingGoAppContext(t), "other"); err == nil || !strings.Contains(err.Error(), "no_file") {
		t.Errorf("a file that isn't there: %v", err)
	}
}

// What is to be downloaded is known from the page, goes down as it comes, and a download that fails says so and goes on
// later from where it was.
func TestGoAppToolsLoad(t *testing.T) {
	loads := 0
	host := &testingGoAppHost{toolsByteCount: 9, page: func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		if head.Type == "read" {
			engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "exited", Code: json.RawMessage("0")}, []byte("{}"))
			return
		}
		loads += 1
		if loads == 1 {
			engine.say(&goAppMessageHead{Type: "loaded", Run: head.Run, DoneByteCount: 4, ByteCount: 9}, nil)
			engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "refused", Code: json.RawMessage(`"no_file"`)}, nil)
			return
		}
		engine.say(&goAppMessageHead{Type: "loaded", Run: head.Run, DoneByteCount: 5, ByteCount: 5}, nil)
		engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "exited", Code: json.RawMessage("0")}, nil)
	}}
	engine := openGoAppWebEngine(host, true)
	defer engine.close()
	ctx := testingGoAppContext(t)
	if _, err := engine.readToolchainFile(ctx, "manifest.json"); err != nil {
		t.Fatal(err)
	}
	if engine.toolsByteCount() != 9 {
		t.Errorf("%d bytes are to be downloaded", engine.toolsByteCount())
	}
	progress := [][2]int64{}
	told := func(doneByteCount int64, byteCount int64) {
		progress = append(progress, [2]int64{doneByteCount, byteCount})
	}
	if err := engine.loadTools(ctx, 9, told); err == nil || errors.Is(err, errGoAppToolsGone) || engine.toolsByteCount() != 5 {
		t.Errorf("a download that failed gave %v and leaves %d bytes", err, engine.toolsByteCount())
	}
	if err := engine.loadTools(ctx, 5, told); err != nil || engine.toolsByteCount() != 0 {
		t.Errorf("the download gave %v and leaves %d bytes", err, engine.toolsByteCount())
	}
	if !slices.Equal(progress, [][2]int64{{4, 9}, {5, 5}}) {
		t.Errorf("the progress was %v", progress)
	}
}

func testingGoAppJson(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

// A Go app's calls reach the app and their answers the page, each with its own id and run, and its end is told.
func TestGoAppRunsWithCalls(t *testing.T) {
	answers := map[uint32]string{}
	host := &testingGoAppHost{page: func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		switch head.Type {
		case "start":
			if string(content) != "the file" || string(head.Areas) != `[["ur.echo",["echo"]]]` {
				t.Errorf("started %q with areas %s", content, head.Areas)
			}
			engine.say(&goAppMessageHead{Type: "started", Run: head.Run, Areas: json.RawMessage(`["ur.echo"]`)}, nil)
			engine.say(&goAppMessageHead{Type: "call", Run: head.Run, Area: "ur.echo", Name: "echo", Id: 1}, []byte("first"))
			engine.say(&goAppMessageHead{Type: "call", Run: head.Run, Area: "ur.echo", Name: "echo", Id: 2}, []byte("second"))
		case "answer":
			answers[head.Id] = string(head.Code) + " " + string(content)
			if len(answers) == 2 {
				engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "failed", Message: "unreachable"}, nil)
			}
		}
	}}
	engine := openGoAppWebEngine(host, false)
	defer engine.close()
	started := []string{}
	end, err := engine.runApp(testingGoAppContext(t), &goAppRun{
		file:    []byte("the file"),
		areas:   map[string][]string{"ur.echo": {"echo"}},
		started: func(areas []string) { started = areas },
		call: func(area string, name string, request []byte, answer func(code int32, response []byte)) {
			// the second is answered from another goroutine, with an error
			if string(request) == "second" {
				go answer(-3, nil)
			} else {
				answer(0, append(request, '!'))
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := (&goAppEnd{reason: "failed", message: "unreachable"}); !reflect.DeepEqual(end, want) {
		t.Errorf("the app ended with %+v", end)
	}
	if !slices.Equal(started, []string{"ur.echo"}) || !maps.Equal(answers, map[uint32]string{1: "0 first!", 2: "-3 "}) {
		t.Errorf("started with %v, answered %v", started, answers)
	}
}

// Ending the context stops a program that never yields: the page is asked, and the engine is used again.
func TestGoAppStopIsAskedOfThePage(t *testing.T) {
	stopErr := errors.New("the person stopped it")
	var runId *int
	host := &testingGoAppHost{page: func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
		switch head.Type {
		case "start":
			runId = head.Run
			engine.say(&goAppMessageHead{Type: "started", Run: head.Run, Areas: json.RawMessage(`[]`)}, nil)
			if string(content) == "ends" {
				engine.say(&goAppMessageHead{Type: "ended", Run: head.Run, Reason: "exited", Code: json.RawMessage("0")}, nil)
			}
		case "stop":
			engine.say(&goAppMessageHead{Type: "ended", Run: runId, Reason: "stopped"}, nil)
			// the page says so also when nothing ran
			engine.say(&goAppMessageHead{Type: "ended", Reason: "stopped"}, nil)
		}
	}}
	engine := openGoAppWebEngine(host, false)
	defer engine.close()
	ctx, cancel := context.WithCancelCause(testingGoAppContext(t))
	_, err := engine.runApp(ctx, &goAppRun{file: []byte("endless"), started: func([]string) { cancel(stopErr) }})
	if !errors.Is(err, stopErr) {
		t.Fatalf("a stopped app answered %v", err)
	}
	end, err := engine.runApp(testingGoAppContext(t), &goAppRun{file: []byte("ends")})
	if err != nil || end.reason != "exited" {
		t.Fatalf("the next app answered %+v, %v", end, err)
	}
}

// Where the page doesn't answer either, the web view is closed, within a second of the stop.
func TestGoAppStopClosesAnEngineThatIsSilent(t *testing.T) {
	host := &testingGoAppHost{page: func(*testingGoAppEngine, *goAppMessageHead, []byte) {}}
	engine := openGoAppWebEngine(host, false)
	ctx, cancel := context.WithCancel(testingGoAppContext(t))
	cancel()
	begun := time.Now()
	if _, err := engine.runApp(ctx, &goAppRun{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a stopped app answered %v", err)
	}
	if elapsed := time.Since(begun); elapsed < goAppStopTimeout {
		t.Errorf("the engine was closed after %v, before the page had its time", elapsed)
	}
	select {
	case <-host.engine.closed:
	default:
		t.Error("the engine is still open")
	}
	if _, err := engine.runTool(testingGoAppContext(t), &goAppTool{}); !errors.Is(err, errGoAppEngineLost) {
		t.Errorf("a closed engine answered %v", err)
	}
}

// An engine that ends by itself ends the run in it, with its own error where the phone's web engine is too old.
func TestGoAppEngineEnds(t *testing.T) {
	for reason, want := range map[string]error{goAppEngineLost: errGoAppEngineLost, goAppEngineUnsupported: errGoAppEngineUnsupported} {
		host := &testingGoAppHost{page: func(engine *testingGoAppEngine, head *goAppMessageHead, content []byte) {
			engine.listener.Ended(reason)
		}}
		engine := openGoAppWebEngine(host, false)
		if _, err := engine.runApp(testingGoAppContext(t), &goAppRun{}); !errors.Is(err, want) {
			t.Errorf("%s: %v", reason, err)
		}
		// messages that come after are dropped, and don't hold the app's thread
		for range 200 {
			host.engine.listener.Received(testingGoAppMessage(&goAppMessageHead{Type: "output"}))
		}
	}
}

func testingGoAppMessage(head *goAppMessageHead) []byte {
	message, err := encodeGoAppMessage(head, nil)
	if err != nil {
		panic(err)
	}
	return message
}

// The page that this module embeds is the one its sources give, and node's tests of it pass. Skipped without node.
func TestGoAppEnginePage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not here")
	}
	if output, err := exec.Command(node, "goapp/build.mjs", "--check").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	// by name, since node's versions differ in what they make of a folder
	tests, err := filepath.Glob("goapp/test/*.test.mjs")
	if err != nil || len(tests) == 0 {
		t.Fatalf("no tests of the page: %v", err)
	}
	command := exec.Command(node, append([]string{"--test"}, tests...)...)
	// a machine's own flags for its Go must not reach the programs that the tests build
	command.Env = append(command.Environ(), "GOOS=", "GOARCH=")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, testingTailOf(string(output), 60))
	}
}

func testingTailOf(text string, lineCount int) string {
	lines := strings.Split(text, "\n")
	return strings.Join(lines[max(0, len(lines)-lineCount):], "\n")
}
