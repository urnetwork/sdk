// Leaves out of a Go program for wasm the bytes that nothing reads, so that a page loads a smaller file. No code, feature
// or name goes, and the program's memory is the same but for those bytes, which are zeros:
//
//	go run ./cmd/packwasm <in.wasm> <out.wasm>
//
// Go's linker gives the runtime a table that leads from an address of the program to the function there
// (runtime.findfunctab; cmd/link/internal/ld/pcln.go). It has an entry of 20 bytes for every 4 KiB of addresses. On wasm
// each function has 64 KiB of addresses, whatever its size, so 16 equal entries, and runtime.findfunc (runtime/symtab.go)
// asks by the function's first address alone: it reads the first of the 16. The other 300 bytes of a function are taken
// out here. ur.io's page Worker has 75,000 functions, which makes 23 of its 166 MB (sidecar DESIGN.md §18.10).
//
// The data section is then written again without the zeros, as the linker writes it, in at most as many segments as a
// browser takes. The table is found by what it holds. Where one entry isn't what this says, or another Go wrote the
// program than those whose source was read, it answers an error and writes nothing.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

// The module's header, and the ids of the sections read here.
const (
	wasmHeader          = "\x00asm\x01\x00\x00\x00"
	customSectionId     = 0
	codeSectionId       = 10
	dataSectionId       = 11
	dataCountSectionId  = 12
	opcodeI32Const      = 0x41
	opcodeEnd           = 0x0b
	producersName       = "producers"
	producersLanguage   = "language"
	producersLanguageGo = "Go"
)

// The table's format in every Go of packSettings.goVersions (cmd/link's pcln.go, writeFindFuncTab): the index of the
// function its addresses begin with, and how far each sixteenth of them is from there, none on wasm.
const (
	functionTableEntryByteCount = 20
	functionTableEntryCount     = 16
	functionByteCount           = functionTableEntryByteCount * functionTableEntryCount
)

type packSettings struct {
	// the versions of Go whose linker and runtime were read. Before another joins: the linker still writes the table above
	// for wasm, and runtime.findfunc, its only reader, still asks by a function's first address
	goVersions []string
	// how many data segments a browser takes: 100,000 in V8, SpiderMonkey and JavaScriptCore, which cmd/link keeps to too
	maxSegmentCount int
	// zeros are left out where at least so many follow each other: a segment has 8 to 10 bytes beside its data
	minGapByteCount int
	// a program with fewer functions has no table that is found by its middle function alone
	minFunctionCount int
}

func defaultPackSettings() *packSettings {
	return &packSettings{
		goVersions:       []string{"go1.27.5"},
		maxSegmentCount:  100000,
		minGapByteCount:  10,
		minFunctionCount: 512,
	}
}

// What packing did, as main prints it.
type packReport struct {
	GoVersion       string `json:"go_version"`
	FunctionCount   int    `json:"function_count"`
	SegmentCount    int    `json:"segment_count"`
	ByteCount       int    `json:"byte_count"`
	PackedByteCount int    `json:"packed_byte_count"`
}

// Where a section is in its module.
type wasmSection struct {
	id    byte
	start int
	// the first byte after the section's id and size
	bodyStart int
	end       int
}

// Reads a module's numbers one after another. The first that isn't there sets err, and every later one is zero.
type wasmReader struct {
	data   []byte
	offset int
	err    error
}

func (self *wasmReader) fail() {
	if self.err == nil {
		self.err = fmt.Errorf("the module ends in the middle at byte %d", self.offset)
	}
	self.offset = len(self.data)
}

func (self *wasmReader) readByte() byte {
	if len(self.data) <= self.offset {
		self.fail()
		return 0
	}
	value := self.data[self.offset]
	self.offset += 1
	return value
}

// A length or an index, unsigned LEB128 of at most 32 bits.
func (self *wasmReader) readCount() int {
	value, byteCount := binary.Uvarint(self.data[self.offset:])
	if byteCount <= 0 || 0xffffffff < value {
		self.fail()
		return 0
	}
	self.offset += byteCount
	return int(value)
}

// An i32.const's value, signed LEB128, as the address it is: from 0 to 4 GiB.
func (self *wasmReader) readAddress() int {
	value := uint32(0)
	for shift := 0; shift < 35; shift += 7 {
		next := self.readByte()
		value |= uint32(next&0x7f) << shift
		if next < 0x80 {
			if shift < 28 && next&0x40 != 0 {
				value |= ^uint32(0) << (shift + 7)
			}
			return int(value)
		}
	}
	self.fail()
	return 0
}

func (self *wasmReader) readBytes(byteCount int) []byte {
	if len(self.data)-self.offset < byteCount {
		self.fail()
		return nil
	}
	value := self.data[self.offset : self.offset+byteCount]
	self.offset += byteCount
	return value
}

func (self *wasmReader) readName() string {
	return string(self.readBytes(self.readCount()))
}

func appendAddress(data []byte, address int) []byte {
	value := int32(uint32(address))
	for {
		next := byte(value & 0x7f)
		value >>= 7
		if value == 0 && next&0x40 == 0 || value == -1 && next&0x40 != 0 {
			return append(data, next)
		}
		data = append(data, next|0x80)
	}
}

func wasmSections(module []byte) ([]*wasmSection, error) {
	if !bytes.HasPrefix(module, []byte(wasmHeader)) {
		return nil, errors.New("this is no wasm module")
	}
	sections := []*wasmSection{}
	reader := &wasmReader{data: module, offset: len(wasmHeader)}
	for reader.offset < len(module) {
		section := &wasmSection{start: reader.offset}
		section.id = reader.readByte()
		byteCount := reader.readCount()
		section.bodyStart = reader.offset
		reader.readBytes(byteCount)
		section.end = reader.offset
		if reader.err != nil {
			return nil, reader.err
		}
		sections = append(sections, section)
	}
	return sections, nil
}

// The module's one section of that id.
func onlySection(sections []*wasmSection, id byte) (*wasmSection, error) {
	var found *wasmSection
	for _, section := range sections {
		if section.id != id {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("the module has more than one section %d", id)
		}
		found = section
	}
	if found == nil {
		return nil, fmt.Errorf("the module has no section %d", id)
	}
	return found, nil
}

// The Go that wrote the module, by its own section producers, which cmd/link writes in stripped programs too.
func goVersionOf(module []byte, sections []*wasmSection) (string, error) {
	for _, section := range sections {
		if section.id != customSectionId {
			continue
		}
		reader := &wasmReader{data: module[:section.end], offset: section.bodyStart}
		if reader.readName() != producersName {
			continue
		}
		for fieldCount := reader.readCount(); 0 < fieldCount && reader.err == nil; fieldCount -= 1 {
			field := reader.readName()
			for valueCount := reader.readCount(); 0 < valueCount && reader.err == nil; valueCount -= 1 {
				name, version := reader.readName(), reader.readName()
				if field == producersLanguage && name == producersLanguageGo && reader.err == nil {
					return version, nil
				}
			}
		}
	}
	return "", errors.New("the module doesn't name the Go that wrote it")
}

// The memory that a data section gives the program, up to its last byte, and in how many segments.
func dataMemory(module []byte, section *wasmSection) ([]byte, int, error) {
	type segment struct {
		address int
		data    []byte
	}
	reader := &wasmReader{data: module[:section.end], offset: section.bodyStart}
	segmentCount := reader.readCount()
	segments := []segment{}
	memoryByteCount := 0
	for range segmentCount {
		// an active segment of the one memory, at a constant place
		flag, opcode := reader.readByte(), reader.readByte()
		address := reader.readAddress()
		end := reader.readByte()
		data := reader.readBytes(reader.readCount())
		if reader.err != nil {
			return nil, 0, reader.err
		}
		if flag != 0 || opcode != opcodeI32Const || end != opcodeEnd {
			return nil, 0, errors.New("a data segment isn't at a constant place")
		}
		segments = append(segments, segment{address: address, data: data})
		memoryByteCount = max(memoryByteCount, address+len(data))
	}
	if reader.err != nil {
		return nil, 0, reader.err
	}
	if reader.offset != section.end {
		return nil, 0, errors.New("the data section goes on after its last segment")
	}
	memory := make([]byte, memoryByteCount)
	for _, segment := range segments {
		copy(memory[segment.address:], segment.data)
	}
	return memory, segmentCount, nil
}

// Whether the function's 16 entries at address say what the linker writes for it.
func holdsFunction(memory []byte, address int, functionIndex int) bool {
	if address < 0 || len(memory) < address+functionByteCount {
		return false
	}
	for entry := memory[address : address+functionByteCount]; 0 < len(entry); entry = entry[functionTableEntryByteCount:] {
		if binary.LittleEndian.Uint32(entry) != uint32(functionIndex) {
			return false
		}
		for _, distance := range entry[4:functionTableEntryByteCount] {
			if distance != 0 {
				return false
			}
		}
	}
	return true
}

// Where the linker's table of functions begins. The middle function's entries are searched for, and then every function's
// are read but the last one's, whose entries end with its code: those stay as they are.
func functionTableAddress(memory []byte, functionCount int, settings *packSettings) (int, error) {
	if functionCount < settings.minFunctionCount {
		return 0, fmt.Errorf("the program has only %d functions, too few to find its table", functionCount)
	}
	middleIndex := functionCount / 2
	middle := make([]byte, functionByteCount)
	for offset := 0; offset < functionByteCount; offset += functionTableEntryByteCount {
		binary.LittleEndian.PutUint32(middle[offset:], uint32(middleIndex))
	}
	middleAddress := bytes.Index(memory, middle)
	if middleAddress < 0 {
		return 0, errors.New("the linker's table of functions isn't there")
	}
	if 0 <= bytes.Index(memory[middleAddress+1:], middle) {
		return 0, errors.New("the linker's table of functions could be in two places")
	}
	address := middleAddress - middleIndex*functionByteCount
	for functionIndex := range functionCount - 1 {
		if !holdsFunction(memory, address+functionIndex*functionByteCount, functionIndex) {
			return 0, fmt.Errorf("the linker's table of functions is another one at function %d", functionIndex)
		}
	}
	return address, nil
}

// A part of the memory, from its first byte to the one after its last.
type memoryRange struct {
	start int
	end   int
}

// The parts of memory to write: without its zeros where enough of them follow each other, and where that makes more parts
// than a browser takes, without the longest runs of zeros.
func memoryParts(memory []byte, settings *packSettings) []memoryRange {
	parts := []memoryRange{}
	gaps := []memoryRange{}
	end := 0
	for offset := 0; offset < len(memory); {
		if memory[offset] == 0 {
			offset += 1
			continue
		}
		if start := offset; len(parts) == 0 {
			parts = append(parts, memoryRange{start: start})
		} else if settings.minGapByteCount <= start-end {
			gaps = append(gaps, memoryRange{start: end, end: start})
		}
		if zero := bytes.IndexByte(memory[offset:], 0); 0 <= zero {
			offset += zero
		} else {
			offset = len(memory)
		}
		end = offset
	}
	if len(parts) == 0 {
		return parts
	}
	if maxGapCount := settings.maxSegmentCount - 1; maxGapCount < len(gaps) {
		slices.SortStableFunc(gaps, func(a memoryRange, b memoryRange) int {
			return (b.end - b.start) - (a.end - a.start)
		})
		gaps = gaps[:maxGapCount]
		slices.SortFunc(gaps, func(a memoryRange, b memoryRange) int {
			return a.start - b.start
		})
	}
	for _, gap := range gaps {
		parts[len(parts)-1].end = gap.start
		parts = append(parts, memoryRange{start: gap.end})
	}
	parts[len(parts)-1].end = end
	return parts
}

// The module without the bytes that nothing reads. Every section but the data is as it was.
func pack(module []byte, settings *packSettings) ([]byte, *packReport, error) {
	sections, err := wasmSections(module)
	if err != nil {
		return nil, nil, err
	}
	goVersion, err := goVersionOf(module, sections)
	if err != nil {
		return nil, nil, err
	}
	if !slices.Contains(settings.goVersions, goVersion) {
		return nil, nil, fmt.Errorf("%s wrote the program, and the table was read in %s. Read this version's "+
			"(cmd/link/internal/ld/pcln.go) and its reader (findfunc in runtime/symtab.go), then name it in defaultPackSettings",
			goVersion, strings.Join(settings.goVersions, ", "))
	}
	for _, section := range sections {
		if section.id == dataCountSectionId {
			return nil, nil, errors.New("the module counts its data segments in a section of its own")
		}
	}
	codeSection, err := onlySection(sections, codeSectionId)
	if err != nil {
		return nil, nil, err
	}
	dataSection, err := onlySection(sections, dataSectionId)
	if err != nil {
		return nil, nil, err
	}
	codeReader := &wasmReader{data: module[:codeSection.end], offset: codeSection.bodyStart}
	functionCount := codeReader.readCount()
	if codeReader.err != nil {
		return nil, nil, codeReader.err
	}
	memory, _, err := dataMemory(module, dataSection)
	if err != nil {
		return nil, nil, err
	}
	tableAddress, err := functionTableAddress(memory, functionCount, settings)
	if err != nil {
		return nil, nil, err
	}
	for functionIndex := range functionCount - 1 {
		address := tableAddress + functionIndex*functionByteCount
		clear(memory[address+functionTableEntryByteCount : address+functionByteCount])
	}

	parts := memoryParts(memory, settings)
	data := binary.AppendUvarint(nil, uint64(len(parts)))
	for _, part := range parts {
		data = append(data, 0, opcodeI32Const)
		data = appendAddress(data, part.start)
		data = append(data, opcodeEnd)
		data = binary.AppendUvarint(data, uint64(part.end-part.start))
		data = append(data, memory[part.start:part.end]...)
	}
	packed := slices.Clone(module[:dataSection.start])
	packed = append(packed, dataSectionId)
	packed = binary.AppendUvarint(packed, uint64(len(data)))
	packed = append(packed, data...)
	packed = append(packed, module[dataSection.end:]...)

	if err := checkPacked(packed, memory, len(parts)); err != nil {
		return nil, nil, err
	}
	return packed, &packReport{
		GoVersion:       goVersion,
		FunctionCount:   functionCount,
		SegmentCount:    len(parts),
		ByteCount:       len(module),
		PackedByteCount: len(packed),
	}, nil
}

// Reads the written module as a browser does: it gives the program the memory it is to have.
func checkPacked(packed []byte, memory []byte, segmentCount int) error {
	sections, err := wasmSections(packed)
	if err != nil {
		return err
	}
	section, err := onlySection(sections, dataSectionId)
	if err != nil {
		return err
	}
	packedMemory, packedSegmentCount, err := dataMemory(packed, section)
	if err != nil {
		return err
	}
	if packedSegmentCount != segmentCount || !bytes.HasPrefix(memory, packedMemory) || 0 < len(bytes.Trim(memory[len(packedMemory):], "\x00")) {
		return errors.New("the packed program would have another memory")
	}
	return nil
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: packwasm <in.wasm> <out.wasm>")
		os.Exit(2)
	}
	packFile := func(inPath string, outPath string) error {
		module, err := os.ReadFile(inPath)
		if err != nil {
			return err
		}
		packed, report, err := pack(module, defaultPackSettings())
		if err != nil {
			return fmt.Errorf("%s: %w", inPath, err)
		}
		if err := os.WriteFile(outPath, packed, 0o644); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if err := packFile(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintf(os.Stderr, "packwasm: %v\n", err)
		os.Exit(1)
	}
}
