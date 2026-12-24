package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A module of the test's own: what packwasm reads of one, in the linker's order.
type testModule struct {
	goVersion     string
	functionCount int
	segments      []testSegment
	// written before the data section, as it is
	dataCount bool
}

type testSegment struct {
	flag    byte
	address int
	data    []byte
}

func appendTestSection(module []byte, id byte, body []byte) []byte {
	module = append(module, id)
	module = binary.AppendUvarint(module, uint64(len(body)))
	return append(module, body...)
}

func appendTestName(data []byte, name string) []byte {
	data = binary.AppendUvarint(data, uint64(len(name)))
	return append(data, name...)
}

func (self *testModule) bytes() []byte {
	module := []byte(wasmHeader)
	module = appendTestSection(module, customSectionId, appendTestName(nil, "go:buildid"))
	code := binary.AppendUvarint(nil, uint64(self.functionCount))
	for range self.functionCount {
		// a body of two bytes: no locals, end
		code = append(code, 2, 0, opcodeEnd)
	}
	if self.dataCount {
		module = appendTestSection(module, dataCountSectionId, binary.AppendUvarint(nil, uint64(len(self.segments))))
	}
	module = appendTestSection(module, codeSectionId, code)
	data := binary.AppendUvarint(nil, uint64(len(self.segments)))
	for _, segment := range self.segments {
		data = append(data, segment.flag, opcodeI32Const)
		data = appendAddress(data, segment.address)
		data = append(data, opcodeEnd)
		data = binary.AppendUvarint(data, uint64(len(segment.data)))
		data = append(data, segment.data...)
	}
	module = appendTestSection(module, dataSectionId, data)
	if self.goVersion != "" {
		producers := appendTestName(nil, producersName)
		producers = append(producers, 2)
		for _, field := range [][2]string{{producersLanguage, producersLanguageGo}, {"processed-by", "Go cmd/compile"}} {
			producers = appendTestName(producers, field[0])
			producers = append(producers, 1)
			producers = appendTestName(producers, field[1])
			producers = appendTestName(producers, self.goVersion)
		}
		module = appendTestSection(module, customSectionId, producers)
	}
	return module
}

const (
	testFunctionCount = 1000
	// where the test's table is, with other data before and after it
	testTableAddress = 5000
	// the last function's code ends in the third of its 16 parts
	testLastEntryCount = 3
	// one for the text before the table, one for each function but the first, whose index is all zeros, three for the last
	// function's entries, and one for the text behind the table
	testSegmentCount = 1 + (testFunctionCount - 2) + testLastEntryCount + 1
)

// The linker's table for functionCount functions.
func testFunctionTable(functionCount int) []byte {
	table := []byte{}
	for functionIndex := range functionCount {
		entryCount := functionTableEntryCount
		if functionIndex == functionCount-1 {
			entryCount = testLastEntryCount
		}
		for range entryCount {
			table = binary.LittleEndian.AppendUint32(table, uint32(functionIndex))
			table = append(table, make([]byte, functionTableEntryByteCount-4)...)
		}
	}
	return table
}

// A program whose memory has text, a gap of zeros too short to leave out, the table, and text behind it.
func newTestModule() *testModule {
	memory := make([]byte, testTableAddress)
	copy(memory[1000:], "text before the table")
	copy(memory[1000+21+defaultPackSettings().minGapByteCount-1:], "after nine zeros")
	memory = append(memory, testFunctionTable(testFunctionCount)...)
	memory = append(memory, "text right behind the table\x00\x00"...)
	return &testModule{
		goVersion:     defaultPackSettings().goVersions[0],
		functionCount: testFunctionCount,
		segments:      []testSegment{{address: 0, data: memory}},
	}
}

// The module's sections, but for its data, as bytes.
func testOtherSections(t *testing.T, module []byte) [][]byte {
	t.Helper()
	sections, err := wasmSections(module)
	if err != nil {
		t.Fatal(err)
	}
	others := [][]byte{}
	for _, section := range sections {
		if section.id != dataSectionId {
			others = append(others, module[section.start:section.end])
		}
	}
	return others
}

func testMemory(t *testing.T, module []byte) []byte {
	t.Helper()
	sections, err := wasmSections(module)
	if err != nil {
		t.Fatal(err)
	}
	section, err := onlySection(sections, dataSectionId)
	if err != nil {
		t.Fatal(err)
	}
	memory, _, err := dataMemory(module, section)
	if err != nil {
		t.Fatal(err)
	}
	return memory
}

// The memory newTestModule's program is to have: its own, without what is unread of each function but the last.
func testPackedMemory(module *testModule) []byte {
	memory := slices.Clone(module.segments[0].data)
	for functionIndex := range testFunctionCount - 1 {
		address := testTableAddress + functionIndex*functionByteCount
		for offset := functionTableEntryByteCount; offset < functionByteCount; offset += 1 {
			memory[address+offset] = 0
		}
	}
	return bytes.TrimRight(memory, "\x00")
}

func TestPackLeavesOutOnlyWhatNothingReads(t *testing.T) {
	program := newTestModule()
	module := program.bytes()
	packed, report, err := pack(module, defaultPackSettings())
	if err != nil {
		t.Fatal(err)
	}
	if memory, wanted := testMemory(t, packed), testPackedMemory(program); !bytes.Equal(memory, wanted) {
		t.Errorf("the packed program's memory isn't its own without the unread bytes")
	}
	if !slices.EqualFunc(testOtherSections(t, module), testOtherSections(t, packed), bytes.Equal) {
		t.Errorf("a section other than the data changed")
	}
	if report.SegmentCount != testSegmentCount {
		t.Errorf("%d segments, not %d", report.SegmentCount, testSegmentCount)
	}
	if report.FunctionCount != testFunctionCount || report.ByteCount != len(module) || report.PackedByteCount != len(packed) {
		t.Errorf("the report is of another program: %+v", report)
	}
	if leftOut := len(module) - len(packed); leftOut < (testFunctionCount-1)*300 {
		t.Errorf("%d bytes are left out of a table with %d unread ones", leftOut, (testFunctionCount-1)*300)
	}
}

// A program with more parts than a browser takes keeps its shorter gaps, and so its memory.
func TestPackMakesNoMoreSegmentsThanABrowserTakes(t *testing.T) {
	program := newTestModule()
	for _, maxSegmentCount := range []int{1, 2, 700, testSegmentCount - 1, testSegmentCount, testSegmentCount + 1} {
		settings := defaultPackSettings()
		settings.maxSegmentCount = maxSegmentCount
		packed, report, err := pack(program.bytes(), settings)
		if err != nil {
			t.Fatal(err)
		}
		if report.SegmentCount != min(maxSegmentCount, testSegmentCount) {
			t.Errorf("%d segments where a browser takes %d", report.SegmentCount, maxSegmentCount)
		}
		if !bytes.Equal(testMemory(t, packed), testPackedMemory(program)) {
			t.Errorf("with at most %d segments the program's memory is another one", maxSegmentCount)
		}
	}
}

// Whatever isn't as it was read stops the build.
func TestPackRefusesWhatItDoesNotKnow(t *testing.T) {
	cases := []struct {
		name   string
		change func(module *testModule)
		wanted string
	}{
		{"another Go", func(module *testModule) { module.goVersion = "go1.28" }, "go1.28 wrote the program"},
		{"a Go with an experiment", func(module *testModule) { module.goVersion += " X:other" }, "X:other wrote the program"},
		{"no Go", func(module *testModule) { module.goVersion = "" }, "doesn't name the Go"},
		{"one entry of another function", func(module *testModule) {
			module.segments[0].data[testTableAddress+3*functionByteCount+functionTableEntryByteCount] += 1
		}, "another one at function 3"},
		{"one entry whose parts are other functions", func(module *testModule) {
			module.segments[0].data[testTableAddress+4*functionByteCount+functionTableEntryByteCount-1] = 1
		}, "another one at function 4"},
		{"a table without its middle", func(module *testModule) {
			module.segments[0].data[testTableAddress+testFunctionCount/2*functionByteCount] += 1
		}, "isn't there"},
		{"two tables", func(module *testModule) {
			module.segments = append(module.segments, testSegment{address: 1000000, data: testFunctionTable(testFunctionCount)})
		}, "in two places"},
		{"more functions than the table has", func(module *testModule) { module.functionCount += 2 }, "another one at function"},
		{"few functions", func(module *testModule) { module.functionCount = 100 }, "too few"},
		{"a segment that isn't active", func(module *testModule) { module.segments[0].flag = 1 }, "constant place"},
		{"a count of the segments", func(module *testModule) { module.dataCount = true }, "section of its own"},
	}
	for _, c := range cases {
		module := newTestModule()
		c.change(module)
		packed, _, err := pack(module.bytes(), defaultPackSettings())
		if err == nil || !strings.Contains(err.Error(), c.wanted) || packed != nil {
			t.Errorf("%s: %v, not %q", c.name, err, c.wanted)
		}
	}
}

// A file that was cut off is refused at every length, and never read past its end.
func TestPackRefusesAPartOfAModule(t *testing.T) {
	module := newTestModule().bytes()
	for byteCount := 0; byteCount < len(module); byteCount += 1 + byteCount/50 {
		if _, _, err := pack(slices.Clip(module[:byteCount]), defaultPackSettings()); err == nil {
			t.Fatalf("the first %d of %d bytes were packed", byteCount, len(module))
		}
	}
}

func TestAddressesAreWrittenAsTheyAreRead(t *testing.T) {
	for _, address := range []int{0, 1, 63, 64, 127, 128, 8191, 8192, 1<<20 - 1, 1 << 27, 1<<31 - 1, 1 << 31, 1<<32 - 1} {
		data := appendAddress(nil, address)
		reader := &wasmReader{data: data}
		if read := reader.readAddress(); read != address || reader.offset != len(data) || reader.err != nil {
			t.Errorf("%d was read as %d (%v)", address, read, reader.err)
		}
	}
}

// A program that this Go builds, packed, gives every one of its functions' names, files and lines and its stacks as it
// did before. It needs Node, whose V8 also shows that the packed module is one.
func TestPackedProgramNamesEveryFunction(t *testing.T) {
	goCommand := os.Getenv("GO")
	if goCommand == "" {
		goCommand = "go"
	}
	directory := t.TempDir()
	modulePath := filepath.Join(directory, "functions.wasm")
	build := exec.Command(goCommand, "build", "-trimpath", "-ldflags=-s -w", "-o", modulePath, "./testdata/functions")
	build.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	module, err := os.ReadFile(modulePath)
	if err != nil {
		t.Fatal(err)
	}
	packed, report, err := pack(module, defaultPackSettings())
	if err != nil {
		t.Fatal(err)
	}
	packedPath := filepath.Join(directory, "packed.wasm")
	if err := os.WriteFile(packedPath, packed, 0o600); err != nil {
		t.Fatal(err)
	}
	goRoot, err := exec.Command(goCommand, "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	runnerPath := filepath.Join(strings.TrimSpace(string(goRoot)), "lib", "wasm", "wasm_exec_node.js")
	run := func(path string) string {
		node := exec.Command("node", runnerPath, path)
		// the runner hands its environment on, and Go on wasm can't start with this shell's GOMAXPROCS
		node.Env = []string{"PATH=" + os.Getenv("PATH")}
		output, err := node.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", filepath.Base(path), err, output)
		}
		return strings.ReplaceAll(string(output), path, "program")
	}
	before, after := run(modulePath), run(packedPath)
	// every function of the file was asked for
	if wanted := fmt.Sprintf("\nfunctions %d\n", report.FunctionCount); !strings.Contains(before, wanted) {
		t.Errorf("the program didn't ask for its %d functions", report.FunctionCount)
	}
	for _, wanted := range []string{"main.wait(", "main.panicked(", "index out of range"} {
		if !strings.Contains(before, wanted) {
			t.Errorf("the program printed no stack with %q", wanted)
		}
	}
	if before != after {
		beforeLines, afterLines := strings.Split(before, "\n"), strings.Split(after, "\n")
		for i := range min(len(beforeLines), len(afterLines)) {
			if beforeLines[i] != afterLines[i] {
				t.Fatalf("the packed program printed another line %d:\n%s\nnot\n%s", i, afterLines[i], beforeLines[i])
			}
		}
		t.Fatalf("the packed program printed %d lines, not %d", len(afterLines), len(beforeLines))
	}
	// in a program this small the linker leaves the zeros out by itself, with a segment for each entry: what goes is 15
	// segments of a function, each of 8 bytes and more
	if leftOut := len(module) - len(packed); leftOut < (report.FunctionCount-1)*(functionTableEntryCount-1)*8 {
		t.Errorf("%d bytes were left out of a program with %d functions", leftOut, report.FunctionCount)
	}
}
