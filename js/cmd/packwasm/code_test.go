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

const (
	testTypeSectionId     = 1
	testFunctionSectionId = 3
	testExportSectionId   = 7
	testTypeI32           = 0x7f
	testTypeI64           = 0x7e
)

func testI64Const(value int64) []byte {
	data := []byte{opcodeI64Const}
	for {
		next := byte(value & 0x7f)
		value >>= 7
		if value == 0 && next&0x40 == 0 || value == -1 && next&0x40 != 0 {
			return append(data, next)
		}
		data = append(data, next|0x80)
	}
}

// A module of functions that take and answer an i32, have an i64 local beside it, and are exported by their numbers.
func testCodeModule(codes [][]byte) []byte {
	module := []byte(wasmHeader)
	module = appendTestSection(module, testTypeSectionId, []byte{1, 0x60, 1, testTypeI32, 1, testTypeI32})
	types, exports, code := binary.AppendUvarint(nil, uint64(len(codes))), binary.AppendUvarint(nil, uint64(len(codes))), binary.AppendUvarint(nil, uint64(len(codes)))
	for index, body := range codes {
		types = append(types, 0)
		exports = binary.AppendUvarint(append(appendTestName(exports, fmt.Sprintf("f%d", index)), 0), uint64(index))
		code = binary.AppendUvarint(code, uint64(3+len(body)))
		code = append(append(code, 1, 1, testTypeI64), body...)
	}
	module = appendTestSection(module, testFunctionSectionId, types)
	module = appendTestSection(module, testExportSectionId, exports)
	return appendTestSection(module, codeSectionId, code)
}

func shortenTestModule(module []byte) ([]byte, error) {
	sections, err := wasmSections(module)
	if err != nil {
		return nil, err
	}
	section, err := onlySection(sections, codeSectionId)
	if err != nil {
		return nil, err
	}
	return withShorterCode(module, section)
}

// Node runs each rule's instructions and those in their place on numbers at every edge.
func TestShorterCodeDoesTheSame(t *testing.T) {
	get, set, end := []byte{opcodeLocalGet, 0}, []byte{opcodeLocalSet, 0}, []byte{opcodeEnd}
	codes := [][]byte{
		slices.Concat(get, []byte{opcodeI64ExtendI32U, opcodeI32WrapI64}, end),
		slices.Concat([]byte{opcodeNop}, get, []byte{opcodeNop}, end),
		slices.Concat(get, set, get, end),
		// an address in 64 bits that is used as one, too
		slices.Concat(get, []byte{opcodeI64ExtendI32U}, testI64Const(8), []byte{opcodeI64Add, 0x22, 1, opcodeI32WrapI64, opcodeLocalGet, 1, opcodeI32WrapI64, opcodeI32Add}, end),
		// the sum comes out of a block, so its cut stands alone
		slices.Concat([]byte{opcodeBlock, testTypeI64}, get, []byte{opcodeI64ExtendI32U}, testI64Const(-8), []byte{opcodeI64Add}, end, []byte{opcodeI32WrapI64}, end),
	}
	// the two whose instructions don't stand right beside each other stay as they are
	kept := []int{3, 4}
	for _, constant := range []int64{0, 1, 8, 63, 64, 127, 128, 8191, 8192, 1<<31 - 1, 1 << 31, 1<<32 - 1, 1 << 32, 1<<32 + 8, 1<<63 - 1, -1, -8, -64, -65, -1 << 31, -1<<31 - 1, -1 << 63} {
		codes = append(codes,
			slices.Concat(get, []byte{opcodeI64ExtendI32U}, testI64Const(constant), []byte{opcodeI64Add, opcodeI32WrapI64}, end),
			slices.Concat(testI64Const(constant), []byte{opcodeI32WrapI64}, end),
		)
	}
	module := testCodeModule(codes)
	shorter, err := shortenTestModule(module)
	if err != nil {
		t.Fatal(err)
	}
	for index, code := range codes {
		instructions, err := readInstructions(code, nil)
		if err != nil {
			t.Fatal(err)
		}
		shortenedCount := 0
		for at := range instructions {
			if _, count := appendShorter(nil, code, instructions[at:]); 0 < count {
				shortenedCount += 1
			}
		}
		if (shortenedCount == 0) != slices.Contains(kept, index) {
			t.Errorf("function %d has %d places that become shorter", index, shortenedCount)
		}
	}
	directory := t.TempDir()
	results := []string{}
	for name, data := range map[string][]byte{"module.wasm": module, "shorter.wasm": shorter} {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		const script = `const numbers = [0, 1, 7, 8, 4096, 2 ** 31 - 1, 2 ** 31, 2 ** 32 - 8, 2 ** 32 - 1];
			const {instance} = await WebAssembly.instantiate((await import("node:fs")).readFileSync(process.argv[1]));
			for (const [name, run] of Object.entries(instance.exports)) console.log(name, ...numbers.map((number) => run(number) >>> 0));`
		output, err := exec.Command("node", "--input-type=module", "-e", script, path).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, output)
		}
		results = append(results, string(output))
	}
	if lineCount := strings.Count(results[0], "\n"); lineCount != len(codes) {
		t.Errorf("%d functions ran, not %d", lineCount, len(codes))
	}
	wantSameLines(t, "the shorter functions", results[0], results[1])
}

// Go's own code: shorter, with nothing left to say shorter, and every function, local and jump as it was.
func TestPackedProgramHasShorterCode(t *testing.T) {
	module := testProgram(t)
	sections, err := wasmSections(module)
	if err != nil {
		t.Fatal(err)
	}
	section, err := onlySection(sections, codeSectionId)
	if err != nil {
		t.Fatal(err)
	}
	shorter, err := withShorterCode(module, section)
	if err != nil {
		t.Fatal(err)
	}
	if leftOut := len(module) - len(shorter); leftOut < (section.end-section.start)/50 {
		t.Errorf("%d bytes are left out of %d", leftOut, section.end-section.start)
	}
	if again, err := shortenTestModule(shorter); err != nil || !bytes.Equal(again, shorter) {
		t.Errorf("shortened again the program is another one: %v", err)
	}
	kept := func(module []byte) []byte {
		sections, err := wasmSections(module)
		if err != nil {
			t.Fatal(err)
		}
		section, err := onlySection(sections, codeSectionId)
		if err != nil {
			t.Fatal(err)
		}
		reader := &wasmReader{data: module[:section.end], offset: section.bodyStart}
		kept := []byte{}
		for range reader.readCount() {
			locals, code, err := splitBody(reader.readBytes(reader.readCount()))
			if err != nil {
				t.Fatal(err)
			}
			kept = append(kept, locals...)
			instructions, err := readInstructions(code, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, instruction := range instructions {
				switch opcode := instruction.opcode; {
				case opcodeBlock <= opcode && opcode <= opcodeCallIndirect, opcodeI32Load <= opcode && opcode <= opcodeMemoryGrow:
					kept = append(kept, code[instruction.start:instruction.end]...)
				}
			}
		}
		return kept
	}
	if !bytes.Equal(kept(module), kept(shorter)) {
		t.Errorf("a block, a jump, a call, a load or a store changed")
	}
}

func TestShorterCodeRefusesWhatItDoesNotKnow(t *testing.T) {
	for name, c := range map[string]struct {
		code   []byte
		wanted string
	}{
		"a tail call":           {[]byte{0x12, 0, opcodeEnd}, "0x12"},
		"a vector":              {[]byte{0xfd, 12, opcodeEnd}, "0xfd"},
		"a passive segment":     {[]byte{opcodePrefix, 8, 0, 0, opcodeEnd}, "0xfc 8"},
		"a constant's half":     {[]byte{opcodeI64Const, 0x80}, "ends in the middle"},
		"a constant of 77 bits": {slices.Concat([]byte{opcodeI64Const}, bytes.Repeat([]byte{0x80}, 11), []byte{0, opcodeEnd}), "ends in the middle"},
	} {
		if _, err := shortenTestModule(testCodeModule([][]byte{c.code})); err == nil || !strings.Contains(err.Error(), c.wanted) {
			t.Errorf("%s: %v, not %q", name, err, c.wanted)
		}
	}
}

// A replacement that leaves another number behind, and any byte beside the replacements that isn't as it was.
func TestCheckCodeFindsAnotherProgram(t *testing.T) {
	code := slices.Concat([]byte{opcodeLocalGet, 0, opcodeI64ExtendI32U}, testI64Const(8), []byte{opcodeI64Add, opcodeI32WrapI64, opcodeI32Load, 2, 0, opcodeEnd})
	shorter := []byte{opcodeLocalGet, 0, opcodeI32Const, 8, opcodeI32Add, opcodeI32Load, 2, 0, opcodeEnd}
	replacements := []codeReplacement{{first: 1, last: 5, start: 2, end: 5}}
	instructions, err := readInstructions(code, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkCode(code, instructions, shorter, replacements); err != nil {
		t.Fatal(err)
	}
	for index := range shorter {
		other := slices.Clone(shorter)
		other[index] ^= 1
		if err := checkCode(code, instructions, other, replacements); err == nil {
			t.Errorf("byte %d can be another one", index)
		}
	}
	if err := checkCode(code, instructions, shorter[:len(shorter)-1], replacements); err == nil {
		t.Errorf("the last instruction can be missing")
	}
}
