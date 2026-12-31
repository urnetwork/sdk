package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The program of testdata/functions as packwasm build makes it, before it is packed.
var functionsProgram = sync.OnceValues(func() ([]byte, error) {
	overlay, err := sharedTestOverlay()
	if err != nil {
		return nil, err
	}
	modulePath := filepath.Join(filepath.Dir(overlay.path), "functions.wasm")
	args := append(uninlinedFlags(nil), "-tags="+pointTableTag, "-trimpath", "-ldflags=-s -w", "-o", modulePath, "./testdata/functions")
	build := overlay.command([]string{"GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0"}, "build", args...)
	if output, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%w\n%s", err, output)
	}
	return os.ReadFile(modulePath)
})

func testProgram(t *testing.T) []byte {
	t.Helper()
	module, err := functionsProgram()
	if err != nil {
		t.Fatal(err)
	}
	return module
}

func packTestProgram(t *testing.T, names packedNameKind) []byte {
	t.Helper()
	settings := defaultPackSettings()
	settings.names = names
	packed, _, err := pack(testProgram(t), settings)
	if err != nil {
		t.Fatal(err)
	}
	return packed
}

// What the program prints when Node runs it, whose V8 also shows that a packed module is one.
func runTestProgram(t *testing.T, module []byte, argument string, wantedExitCode int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "program.wasm")
	if err := os.WriteFile(path, module, 0o600); err != nil {
		t.Fatal(err)
	}
	goRoot, err := exec.Command(goCommand(), "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	node := exec.Command("node", filepath.Join(strings.TrimSpace(string(goRoot)), "lib", "wasm", "wasm_exec_node.js"), path, argument)
	// the runner hands its environment on, and Go on wasm can't start with this shell's GOMAXPROCS
	node.Env = []string{"PATH=" + os.Getenv("PATH")}
	output, _ := node.CombinedOutput()
	if exitCode := node.ProcessState.ExitCode(); exitCode != wantedExitCode {
		t.Fatalf("%s: exit code %d, not %d\n%s", argument, exitCode, wantedExitCode, output)
	}
	return string(output)
}

func testStackReader(t *testing.T) *stackReader {
	t.Helper()
	reader, err := newStackReader(testProgram(t), defaultPackSettings())
	if err != nil {
		t.Fatal(err)
	}
	return reader
}

// Fails at the first line that is another one.
func wantSameLines(t *testing.T, what string, text string, wanted string) {
	t.Helper()
	lines, wantedLines := strings.Split(text, "\n"), strings.Split(wanted, "\n")
	for i := range min(len(lines), len(wantedLines)) {
		if lines[i] != wantedLines[i] {
			t.Fatalf("%s: line %d is\n%s\nnot\n%s", what, i, lines[i], wantedLines[i])
		}
	}
	if len(lines) != len(wantedLines) {
		t.Fatalf("%s: %d lines, not %d", what, len(lines), len(wantedLines))
	}
}

// Go's runtime, asked for every function of the unpacked program at several addresses, says what the stack command reads
// in the file: each name, file and line, also of a call that was inlined there. The packed program, asked the same, has
// each function under a name that leads to that one, and no line.
func TestPackedProgramNamesEveryFunction(t *testing.T) {
	reader := testStackReader(t)
	before := runTestProgram(t, testProgram(t), "list", 0)
	if wanted := fmt.Sprintf("\nfunctions %d\n", len(reader.tables.functionAddresses)); !strings.Contains(before, wanted) {
		t.Fatalf("the program didn't ask for its %d functions", len(reader.tables.functionAddresses))
	}
	read := strings.Builder{}
	functionIndex := -1
	inlinedCount, lineCount := 0, 0
	for _, line := range strings.Split(before, "\n") {
		if first, _, ok := strings.Cut(line, " "); ok && !strings.HasPrefix(line, "+") {
			if index, err := strconv.Atoi(first); err == nil && strings.HasSuffix(line, " true") {
				functionIndex = index
			}
		}
		if first, _, _ := strings.Cut(line, "\t"); strings.HasPrefix(line, "+") {
			distance, err := strconv.Atoi(first[1:])
			if err != nil {
				t.Fatal(err)
			}
			calls := reader.calls(reader.tables.functionAddresses[functionIndex], distance)
			// of one address the runtime says only the innermost call. The others are in the stacks of the next test
			line = fmt.Sprintf("%s\t%s %s:%d", first, printedName(calls[0].name), calls[0].file, calls[0].line)
			if calls[0].file != "?" {
				lineCount += 1
			}
			inlinedCount += len(calls) - 1
		}
		read.WriteString(line + "\n")
	}
	wantSameLines(t, "read in the file", strings.TrimSuffix(read.String(), "\n"), before)
	if inlinedCount < 1000 || lineCount < 10000 {
		t.Errorf("only %d inlined calls and %d lines were read", inlinedCount, lineCount)
	}

	call := regexp.MustCompile(`\t(.*?) \S+:\d+`)
	for _, names := range []packedNameKind{shortNames, numberedNames} {
		after := runTestProgram(t, packTestProgram(t, names), "list", 0)
		found := call.ReplaceAllStringFunc(after, func(text string) string {
			name, ok := strings.CutSuffix(text[1:], " ?:0")
			if function := reader.functions[name]; ok && function != nil {
				return "\t" + printedName(function.name)
			}
			return text
		})
		// the program can't say of a call without a name what it is
		wantSameLines(t, "the packed program's names", strings.ReplaceAll(found, "\t ?:0", "\t"), call.ReplaceAllString(before, "\t$1"))
	}
}

var (
	// where a value lies in the memory, which is another place in each run
	withoutAddresses = regexp.MustCompile(`0x[0-9a-f]{5,}`)
	// a goroutine's first call, inlined in a wrapper that the runtime doesn't print, so that its line can't be found
	withoutFirstCalls = regexp.MustCompile(`(\(\.\.\.\)\n\t)\S+:\d+\n(created by)`)
)

// The stacks that a packed program prints, of goroutines that wait and of calls that panicked, and the error that ends it,
// are the unpacked one's once the stack command read them.
func TestStackFindsNamesAndLinesOfAPackedProgram(t *testing.T) {
	reader := testStackReader(t)
	for _, argument := range []struct {
		name     string
		exitCode int
		wanted   []string
	}{
		{"stacks", 0, []string{
			"main.wait(", "main.panicked(", "index out of range", "created by main.stacks in goroutine 1\n",
			"testdata/functions/named.valueAt[...](...)\n", "testdata/functions/named.At[...]({0x", "nil pointer dereference", "\npanic({0x", "sort.insertionSort_func(",
		}},
		{"crash", 2, []string{
			"panic: runtime error: index out of range [2] with length 0\n",
			"github.com/urnetwork/sdk/js/cmd/packwasm/testdata/functions/named/named.go:28",
			"created by github.com/urnetwork/sdk/js/cmd/packwasm/testdata/functions/named.Run in goroutine 1\n",
		}},
	} {
		before := runTestProgram(t, testProgram(t), argument.name, argument.exitCode)
		for _, wanted := range argument.wanted {
			if !strings.Contains(before, wanted) {
				t.Errorf("%s: the program printed no %q:\n%s", argument.name, wanted, before)
			}
		}
		for _, names := range []packedNameKind{shortNames, numberedNames} {
			after := runTestProgram(t, packTestProgram(t, names), argument.name, argument.exitCode)
			if !strings.Contains(after, "\t?:0 +0x") || strings.Contains(after, ".go:") || strings.Contains(after, "github.com/urnetwork") {
				t.Errorf("%s: the packed program printed lines or paths", argument.name)
			}
			resolved, _, err := reader.resolve(after)
			if err != nil {
				t.Fatal(err)
			}
			wantSameLines(t, argument.name, withoutAddresses.ReplaceAllString(resolved, "0x"), withoutAddresses.ReplaceAllString(withoutFirstCalls.ReplaceAllString(before, "$1?:0\n$2"), "0x"))
		}
	}
}

// The same program built by Go alone, whose runtime looks each function up in the linker's table, prints the same stacks: of
// goroutines that wait, of panics, and from stacks that grow while calls are deferred, panic and recover.
func TestPackedProgramWalksItsStacksAsGoDoes(t *testing.T) {
	modulePath := filepath.Join(t.TempDir(), "functions.wasm")
	build := exec.Command(goCommand(), "build", "-trimpath", "-ldflags=-s -w", "-o", modulePath, "./testdata/functions")
	build.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	goProgram, err := os.ReadFile(modulePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pack(goProgram, defaultPackSettings()); err == nil {
		t.Errorf("a program that needs the table was packed without it")
	}
	reader, packed := testStackReader(t), packTestProgram(t, numberedNames)
	// other data is in another build's memory
	arguments := regexp.MustCompile(`0x[0-9a-f]+`)
	// what runtime.Callers finds has no place beside its name, by which the stack command would know it
	callers := regexp.MustCompile(`(?m)^called from (.*)$`)
	// how far into the function: another build has other calls inlined in it. The line that the stack command found by it stays
	distances := regexp.MustCompile(`(?m)(:\d+) \+0x[0-9a-f]+$`)
	for argument, exitCode := range map[string]int{"stacks": 0, "grow": 0, "crash": 2} {
		resolved, _, err := reader.resolve(runTestProgram(t, packed, argument, exitCode))
		if err != nil {
			t.Fatal(err)
		}
		callerCount := 0
		resolved = callers.ReplaceAllStringFunc(resolved, func(line string) string {
			callerCount += 1
			if function := reader.functions[strings.TrimPrefix(line, "called from ")]; function != nil {
				return "called from " + printedName(function.name)
			}
			return line
		})
		if argument == "grow" && (callerCount != 4*5 || !strings.Contains(resolved, "called from main.callsWithin\ncalled from main.calls\ncalled from main.growTo\n")) {
			t.Errorf("not every growth names its callers:\n%s", resolved)
		}
		texts := []string{resolved, runTestProgram(t, goProgram, argument, exitCode)}
		for i, text := range texts {
			text = distances.ReplaceAllString(withoutFirstCalls.ReplaceAllString(text, "$1?:0\n$2"), "$1")
			texts[i] = arguments.ReplaceAllString(text, "0x")
		}
		wantSameLines(t, argument, texts[0], texts[1])
	}
}

// Anybody who builds the program gets the same bytes: here in two folders, the second time with nothing compiled before.
func TestBuildIsTheSameInAnotherFolder(t *testing.T) {
	programs := [][]byte{}
	for _, name := range []string{"one", "another/deeper"} {
		moduleDirectory := filepath.Join(t.TempDir(), name)
		if err := os.CopyFS(moduleDirectory, os.DirFS("testdata/functions")); err != nil {
			t.Fatal(err)
		}
		goMod := "module github.com/urnetwork/sdk/js/cmd/packwasm/testdata/functions\n\ngo 1.27\n"
		if err := os.WriteFile(filepath.Join(moduleDirectory, "go.mod"), []byte(goMod), 0o600); err != nil {
			t.Fatal(err)
		}
		overlay, err := newGoOverlay(t.TempDir(), "")
		if err != nil {
			t.Fatal(err)
		}
		modulePath := filepath.Join(t.TempDir(), "program.wasm")
		environment := []string{"GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0", "GOWORK=off"}
		if 0 < len(programs) {
			environment = append(environment, "GOCACHE="+t.TempDir())
		}
		build := overlay.command(environment, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", modulePath, ".")
		build.Dir = moduleDirectory
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		module, err := os.ReadFile(modulePath)
		if err != nil {
			t.Fatal(err)
		}
		packed, _, err := pack(module, defaultPackSettings())
		if err != nil {
			t.Fatal(err)
		}
		programs = append(programs, module, packed)
	}
	if !bytes.Equal(programs[0], programs[2]) || !bytes.Equal(programs[1], programs[3]) {
		t.Errorf("two builds of one program differ")
	}
}

// The error reaches its reader through a console, which writes something before each line, or inside JSON.
func TestStackReadsWhatAConsoleOrJsonMadeOfIt(t *testing.T) {
	reader := testStackReader(t)
	before := runTestProgram(t, testProgram(t), "crash", 2)
	after := runTestProgram(t, packTestProgram(t, shortNames), "crash", 2)
	each := func(text string, start string, end string) string {
		lines := strings.Split(strings.TrimSpace(text), "\n")
		return start + strings.Join(lines, end+start)
	}
	trimmed := func(text string) string { return strings.ReplaceAll(text, "\t", "") }
	for name, change := range map[string]func(text string) string{
		"console": func(text string) string { return each(text, "wasm_exec.js:22 ", "\n") },
		"windows": func(text string) string { return each(text, "", "\r\n") },
		"text in JSON": func(text string) string {
			return `{"error":"` + each(strings.ReplaceAll(text, "\t", `\t`), "", `\n`) + `"}`
		},
		"lines in JSON": func(text string) string { return `{"stack":["` + each(trimmed(text), "", `","`) + `"]}` },
	} {
		resolved, count, err := reader.resolve(change(after))
		if err != nil || count < 4 {
			t.Errorf("%s: %d calls were found, %v", name, count, err)
		}
		wantSameLines(t, name, resolved, change(before))
	}
}

// Go writes some functions twice under one name. Where the two aren't at one place, both are said.
func TestStackSaysEachPlaceOfTwoFunctionsOfOneName(t *testing.T) {
	reader := testStackReader(t)
	function, other := reader.functions["main.wait"], reader.functions["main.panicked"]
	if function == nil || other == nil || len(function.addresses) != 1 || len(other.addresses) != 1 {
		t.Fatal("the program has no main.wait and main.panicked")
	}
	function.addresses = append(function.addresses, function.addresses[0], other.addresses[0])
	resolved, count, err := reader.resolve("main.wait(0x1)\n\t?:0 +0x1\n")
	wanted := regexp.MustCompile(`^main\.wait\(0x1\)\n\t\S+/functions/main\.go:\d+ \+0x1 or \S+/functions/main\.go:\d+\n$`)
	if err != nil || count != 1 || !wanted.MatchString(resolved) {
		t.Errorf("%q, %d found, %v", resolved, count, err)
	}
}

// A browser that stops the program itself names its functions by their numbers.
func TestStackNamesABrowsersFunctions(t *testing.T) {
	reader := testStackReader(t)
	tables := reader.tables
	for functionIndex, functionAddress := range tables.functionAddresses {
		name := tables.name(tables.number(functionAddress+goFunctionName, 4))
		if name != "main.wait" {
			continue
		}
		text := fmt.Sprintf("    at wasm://wasm/0a1b2c3d:wasm-function[%d]:0x1e7a9d5\n    at wasm-function[9999999]", reader.importCount+functionIndex)
		resolved, count, err := reader.resolve(text)
		if err != nil || count != 1 || !strings.Contains(resolved, "] (main.wait github.com/urnetwork/sdk/js/cmd/packwasm/testdata/functions/main.go:") {
			t.Errorf("%q, %d found, %v", resolved, count, err)
		}
		return
	}
	t.Errorf("the program has no main.wait")
}

// runtime.panicwrap reads the name of the function that called it, and ends the program where it isn't as it should be.
func TestPackedProgramKeepsThePanicOfAWrapper(t *testing.T) {
	for names, wanted := range map[packedNameKind]*regexp.Regexp{
		shortNames:    regexp.MustCompile(`\nvalue method named\.Value\.Get called using nil \*Value pointer\n`),
		numberedNames: regexp.MustCompile(`\nvalue method f\.f\.[0-9A-Za-z]+ called using nil \*f pointer\n`),
	} {
		if output := runTestProgram(t, packTestProgram(t, names), "wrapper", 0); !wanted.MatchString(output) {
			t.Errorf("it printed %q", output)
		}
	}
}

// A line that names nothing of this program stays as it is, and a file without lines can't be read for them.
func TestStackRefusesAnotherFile(t *testing.T) {
	reader := testStackReader(t)
	text := "goroutine 1 [running]:\nelsewhere.run(0x1)\n\t?:0 +0x1f\n\nmain.wait\n?:0"
	if resolved, count, err := reader.resolve(text); resolved != text || count != 0 || err != nil {
		t.Errorf("%q, %d found, %v", resolved, count, err)
	}
	path := filepath.Join(t.TempDir(), "program.wasm")
	if err := os.WriteFile(path, testProgram(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := printStack(path, strings.NewReader(text), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "the release") {
		t.Errorf("a stack of another program was read: %v", err)
	}
	// the error of a packed program names that one, and is read with no other's file
	for _, names := range []packedNameKind{shortNames, numberedNames} {
		packed := packTestProgram(t, names)
		text := fmt.Sprintf("%s\nIt stopped. sidecar.wasm %x\n", runTestProgram(t, packed, "crash", 2), sha256.Sum256(packed))
		out := bytes.Buffer{}
		if err := printStack(path, strings.NewReader(text), &out); err != nil || !strings.Contains(out.String(), "named/named.go:28") {
			t.Errorf("the program's own error was read as %q: %v", out.String(), err)
		}
		other := fmt.Sprintf("%x", sha256.Sum256(append(packed, 0)))
		text = strings.Replace(text, fmt.Sprintf("%x", sha256.Sum256(packed)), other, 1)
		if err := printStack(path, strings.NewReader(text), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), other) {
			t.Errorf("another program's error was read: %v", err)
		}
	}
	if _, err := newStackReader(packTestProgram(t, shortNames), defaultPackSettings()); err == nil || !strings.Contains(err.Error(), "packed file") {
		t.Errorf("a packed file was read for lines: %v", err)
	}
}

// What the packed program's file no longer has.
func TestPackLeavesOutLinesAndPaths(t *testing.T) {
	module := testProgram(t)
	for _, names := range []packedNameKind{shortNames, numberedNames} {
		packed := packTestProgram(t, names)
		for text, wanted := range map[string]bool{
			"packwasm/testdata/functions/named.At[": false, "/named.go\x00": false,
			"runtime.gopanic\x00": true, "reflect.Value.Pointer\x00": names == shortNames,
		} {
			if !bytes.Contains(module, []byte(text)) || bytes.Contains(packed, []byte(text)) != wanted {
				t.Errorf("with names %d, %q in the packed program: %t", names, text, !wanted)
			}
		}
	}
	settings := defaultPackSettings()
	settings.names, settings.dropLines = wholeNames, false
	whole, _, err := pack(module, settings)
	if err != nil {
		t.Fatal(err)
	}
	if short, numbered := packTestProgram(t, shortNames), packTestProgram(t, numberedNames); len(whole)-len(short) < 100000 || len(short) <= len(numbered) {
		t.Errorf("%d bytes with everything, %d with short names, %d with numbers", len(whole), len(short), len(numbered))
	}
}

// Go's tables that aren't as they were read stop the build.
func TestPackRefusesOtherGoTables(t *testing.T) {
	module := testProgram(t)
	sections, err := wasmSections(module)
	if err != nil {
		t.Fatal(err)
	}
	section, err := onlySection(sections, dataSectionId)
	if err != nil {
		t.Fatal(err)
	}
	memory := testMemory(t, module)
	functionCount, err := functionCountOf(module, sections)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := readGoTables(memory, functionCount)
	if err != nil {
		t.Fatal(err)
	}
	header := bytes.Index(memory, []byte(goHeaderStart))
	moduleData := bytes.Index(memory, binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(nil, uint64(header)), uint64(tables.names.start)))
	function := tables.functionAddresses[functionCount/2]
	// one of two functions that have the same table of several rows
	sharing, users := 0, map[int]int{}
	for _, functionAddress := range tables.functionAddresses {
		offset := tables.number(functionAddress+goFunctionStackValues, 4)
		if users[offset] += 1; users[offset] == 2 && 6 < tables.readValues(offset, func(value int, end int) bool { return true }) {
			sharing = functionAddress
		}
	}
	for _, c := range []struct {
		name    string
		address int
		// what is written there: a number of 4 bytes, or, where value is 0, a text. With a value the text is the last byte
		// of the value tables
		value  int
		text   string
		wanted string
	}{
		{"another format", header, 0xfffffff2, "", "aren't there"},
		{"another number of functions", header + goHeaderFunctionCount, functionCount + 1, "", "aren't there"},
		{"names at another place", header + goHeaderNames, 8, "", "module data isn't there"},
		{"values at another place", header + goHeaderValues, 8, "", "isn't the header's"},
		{"a longer table than there is", moduleData + goModuleFiles + 8, 1 << 30, "", "isn't the header's"},
		{"fewer places than functions", moduleData + goModuleFunctionStarts + 8, functionCount, "", "isn't the header's"},
		{"another table of functions", moduleData + goModuleFindFunctionTable, 4096, "", "at another place"},
		{"a function with another's number", function + goFunctionEntry, 3, "", "said to be another one"},
		{"a function with many tables", function + goFunctionValueTableCount, 1 << 28, "", "outside of its table"},
		{"a name from its middle", function + goFunctionName, tables.number(function+goFunctionName, 4) + 1, "", "in the middle of another"},
		{"a name past the last", function + goFunctionName, 1 << 28, "", "outside of its table"},
		{"a value table past the last", function + goFunctionStackValues, 1 << 28, "", "outside of theirs"},
		{"value tables that share bytes", sharing + goFunctionStackValues, tables.number(sharing+goFunctionStackValues, 4) + 2, "", "share bytes"},
		{"a value table without an end", function + goFunctionStackValues, tables.values.end - tables.values.start - 1, "\x80", "has no end"},
		{"a runtime that reads the table", tables.names.start + tables.functionNames()[numberedFunctionName].offset, 0, "runtime.findfuncAsGoDoes\x00", "looks its functions up"},
		{"a sort for each type", tables.names.start + tables.number(function+goFunctionName, 4), 0, unsharedSortPrefix + "x]\x00", "a sort for each type"},
	} {
		changed := bytes.Clone(memory)
		if c.value == 0 {
			copy(changed[c.address:], c.text)
		} else {
			binary.LittleEndian.PutUint32(changed[c.address:], uint32(c.value))
			copy(changed[tables.values.end-1:tables.values.end], c.text)
		}
		changedModule, _, err := withMemory(module, section, changed, defaultPackSettings())
		if err != nil {
			t.Fatal(err)
		}
		packed, _, err := pack(changedModule, defaultPackSettings())
		if err == nil || !strings.Contains(err.Error(), c.wanted) || packed != nil {
			t.Errorf("%s: %v, not %q", c.name, err, c.wanted)
		}
	}
}

// No byte that is no line's and no name's is another in the packed program, and that is looked for.
func TestCheckGoTablesFindsAnyOtherByte(t *testing.T) {
	module := testProgram(t)
	sections, err := wasmSections(module)
	if err != nil {
		t.Fatal(err)
	}
	functionCount, err := functionCountOf(module, sections)
	if err != nil {
		t.Fatal(err)
	}
	read := func() *goTables {
		tables, err := readGoTables(testMemory(t, module), functionCount)
		if err != nil {
			t.Fatal(err)
		}
		return tables
	}
	settings := defaultPackSettings()
	function := read().functionAddresses[functionCount/3]
	for _, c := range []struct {
		name   string
		change func(tables *goTables)
		wanted string
	}{
		{"nothing", func(tables *goTables) {}, ""},
		{"a byte elsewhere", func(tables *goTables) { tables.memory[tables.functions.end+100] += 1 }, "would be another"},
		{"a function's id", func(tables *goTables) { tables.memory[function+goFunctionId] += 1 }, "would be another"},
		{"a function's lines", func(tables *goTables) { tables.setNumber(function+goFunctionLineValues, 1) }, "still have its lines"},
		{"a function's name", func(tables *goTables) { tables.setNumber(function+goFunctionName, 1) }, "would have the name"},
		{"a function's stack", func(tables *goTables) {
			tables.setNumber(function+goFunctionStackValues, 0)
		}, "another value table"},
	} {
		before, after := read(), read()
		after.changeNames(settings.names)
		after.dropLines()
		c.change(after)
		err := checkGoTables(before, after, settings)
		if (err == nil) != (c.wanted == "") || err != nil && !strings.Contains(err.Error(), c.wanted) {
			t.Errorf("%s: %v, not %q", c.name, err, c.wanted)
		}
	}
}

func TestShortNames(t *testing.T) {
	for name, wanted := range map[string]string{
		"github.com/urnetwork/connect.(*Client).Run.func1":                       "connect.(*Client).Run.func1",
		"github.com/pion/webrtc/v4.(*PeerConnection).Close":                      "webrtc/v4.(*PeerConnection).Close",
		"gvisor.dev/gvisor/pkg/tcpip/stack.New":                                  "stack.New",
		"slices.SortFunc[go.shape.[]string,go.shape.string]":                     "slices.SortFunc[...]",
		"github.com/a/b.(*Map[go.shape.string,github.com/c/d.E]).Get.func1":      "b.(*Map[...]).Get.func1",
		"net/http.(*Server).Serve":                                               "net/http.(*Server).Serve",
		"main.main":                                                              "main.main",
		"runtime.gopanic":                                                        "runtime.gopanic",
		"internal/runtime/atomic.(*Pointer[go.shape.struct { a/b.c int }]).Load": "internal/runtime/atomic.(*Pointer[go.shape.struct { a/b.c int }]).Load",
		"example.com/tools/runtime.Start":                                        "tools/runtime.Start",
		"type:.eq.github.com/urnetwork/connect.Id":                               "type:.eq.connect.Id",
		"type:.eq.struct { A github.com/urnetwork/connect.Id }":                  "type:.eq.struct { A github.com/urnetwork/connect.Id }",
		"go:struct { *example.com/a/b.T }.Lock":                                  "go:struct { *example.com/a/b.T }.Lock",
	} {
		if short := shortName(name); short != wanted {
			t.Errorf("%q became %q, not %q", name, short, wanted)
		}
	}
	names := map[string]*functionName{
		"errors.New":                 {offset: 1},
		"github.com/a/errors.New":    {offset: 0x20},
		"github.com/a/b.Run":         {offset: 0x30},
		"github.com/a/b.Get[int]":    {offset: 0x40},
		"github.com/a/b.Get[string]": {offset: 0x50},
	}
	for name, wanted := range map[string]string{
		"errors.New": "errors.New", "github.com/a/errors.New": "errors.New#20", "github.com/a/b.Run": "b.Run",
		"github.com/a/b.Get[int]": "b.Get[...]#40", "github.com/a/b.Get[string]": "b.Get[...]#50",
	} {
		if packed := packedNames(names, shortNames)[name]; packed != wanted {
			t.Errorf("%q became %q, not %q", name, packed, wanted)
		}
	}
	names["runtime.main"] = &functionName{offset: 0x18}
	names["github.com/a/b.(*T).Get"] = &functionName{offset: 0x28, wrapper: true}
	for name, wanted := range map[string]string{
		"errors.New": "f.0", "runtime.main": "runtime.main", "github.com/a/errors.New": "f.2", "github.com/a/b.(*T).Get": "f.(*f).3",
		"github.com/a/b.Run": "f.4", "github.com/a/b.Get[int]": "f.5", "github.com/a/b.Get[string]": "f.6",
	} {
		if packed := packedNames(names, numberedNames)[name]; packed != wanted {
			t.Errorf("%q became %q, not %q", name, packed, wanted)
		}
	}
	for number, wanted := range map[int]string{0: "0", 61: "z", 62: "10", 62*62 - 1: "zz", 62 * 62: "100", 107909: "S4T"} {
		if digits := nameNumber(number); digits != wanted {
			t.Errorf("%d became %q, not %q", number, digits, wanted)
		}
	}
}

// What a release runs: the packed program is there with the one it comes from, and neither is there once it fails.
func TestBuildPageKeepsTheUnpackedProgram(t *testing.T) {
	directory := t.TempDir()
	args := &buildArgs{
		outPath:      filepath.Join(directory, "page.wasm"),
		unpackedPath: filepath.Join(directory, "page.unpacked.wasm"),
		settings:     defaultPackSettings(),
		goArgs:       []string{"-trimpath", "-ldflags=-s -w", "./testdata/functions"},
	}
	if err := buildPage(args); err != nil {
		t.Fatal(err)
	}
	for path, wanted := range map[string][]byte{args.outPath: packTestProgram(t, numberedNames), args.unpackedPath: testProgram(t)} {
		if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, wanted) {
			t.Errorf("%s has %d bytes, not the %d of the tests' own: %v", filepath.Base(path), len(data), len(wanted), err)
		}
	}
	args.goArgs = []string{"./testdata/none"}
	if err := buildPage(args); err == nil || !strings.Contains(err.Error(), "go build") {
		t.Errorf("a package that isn't there was built: %v", err)
	}
	if left, err := os.ReadDir(directory); err != nil || len(left) != 0 {
		t.Errorf("a build that failed left %v, %v", left, err)
	}
}
