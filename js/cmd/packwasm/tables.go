package main

// The runtime's own tables of a Go program's functions (runtime/symtab.go: pcHeader, moduledata and _func; written by
// cmd/link/internal/ld/pcln.go), and what a page does without of them:
//
//   - which file and line an address comes from. Only a stack that is printed reads it, and it prints "?:0" for a function
//     without. How far into the function the address is stands beside it, and the stack command finds the line again.
//   - the whole of a function's name (names.go).
//
// The tables that the runtime itself needs, to walk a stack and to collect garbage, stay as they are and move together.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The tables' layout for a program with 8-byte pointers, in every Go of packSettings.goVersions. All offsets are in bytes.
const (
	// pcHeader: the magic number, two zeros, the least instruction and a pointer's size
	goHeaderStart             = "\xf1\xff\xff\xff\x00\x00\x01\x08"
	goHeaderFunctionCount     = 8
	goHeaderNames             = 32
	goHeaderFileIndexes       = 40
	goHeaderFiles             = 48
	goHeaderValues            = 56
	goHeaderFunctions         = 64
	goHeaderByteCount         = 72
	goModuleNames             = 8
	goModuleFileIndexes       = 32
	goModuleFiles             = 56
	goModuleValues            = 80
	goModuleFunctions         = 104
	goModuleFunctionStarts    = 128
	goModuleFindFunctionTable = 152
	goModuleFunctionData      = 344

	// _func
	goFunctionEntry = 0
	// on wasm a function's place is its number from here on (the linker's funcValueOffset), and each has 64 KiB of addresses
	goFirstFunctionEntry        = 0x1000
	goFunctionName              = 4
	goFunctionStackValues       = 16
	goFunctionFileValues        = 20
	goFunctionLineValues        = 24
	goFunctionValueTableCount   = 28
	goFunctionFileIndexes       = 32
	goFunctionStartLine         = 36
	goFunctionId                = 40
	goFunctionDataCount         = 43
	goFunctionByteCount         = 44
	goFunctionStartByteCount    = 8
	goFunctionIdWrapper         = 23
	goInlineIndexValueTable     = 2
	goInlinedCallsData          = 3
	goNoData                    = 0xffffffff
	goInlinedCallName           = 4
	goInlinedCallParent         = 8
	goInlinedCallByteCount      = 16
	goNoFileOffset              = 0xffffffff
	goValueTablesFirstByteCount = 1
)

// Where a program's tables are in its memory. Reading past one's end sets err, and what is read then is zero.
type goTables struct {
	memory []byte
	err    error

	// the names' bytes, each ended by a zero
	names memoryRange
	// for each package, where the names of its files are in files, 4 bytes each
	fileIndexes memoryRange
	files       memoryRange
	// the value tables: what holds from an address on, such as its line
	values memoryRange
	// where every function begins, then every _func
	functions memoryRange
	// what a _func's data offsets count from
	functionDataAddress int
	// where the table is that leads from an address to its function
	findFunctionTableAddress int
	// the address of each function's _func, in the functions' order
	functionAddresses []int
}

func (self *goTables) fail(format string, args ...any) {
	if self.err == nil {
		self.err = fmt.Errorf("Go's tables: "+format, args...)
	}
}

// The unsigned number of 1, 4 or 8 bytes at address.
func (self *goTables) number(address int, byteCount int) int {
	if address < 0 || len(self.memory) < address+byteCount {
		self.fail("a number is outside of the memory, at %d", address)
		return 0
	}
	value := uint64(0)
	for i := byteCount - 1; 0 <= i; i -= 1 {
		value = value<<8 | uint64(self.memory[address+i])
	}
	if uint64(1)<<40 < value {
		self.fail("the number at %d is no offset", address)
		return 0
	}
	return int(value)
}

func (self *goTables) setNumber(address int, value int) {
	binary.LittleEndian.PutUint32(self.memory[address:], uint32(value))
}

// A slice of the module's data, of values of elementByteCount: it begins where the header says.
func (self *goTables) moduleSlice(address int, wantedStart int, elementByteCount int) memoryRange {
	start, count, capacity := self.number(address, 8), self.number(address+8, 8), self.number(address+16, 8)
	part := memoryRange{start: start, end: start + count*elementByteCount}
	if start != wantedStart || count != capacity || count == 0 || len(self.memory) < part.end {
		self.fail("the module's table at %d isn't the header's", address)
		return memoryRange{}
	}
	return part
}

// Finds the tables of a program with functionCount functions, and reads where each function's are.
func readGoTables(memory []byte, functionCount int) (*goTables, error) {
	self := &goTables{memory: memory}
	headerAddress := -1
	for from := 0; ; {
		found := bytes.Index(memory[from:], []byte(goHeaderStart))
		if found < 0 || len(memory) < from+found+goHeaderByteCount {
			break
		}
		address := from + found
		from = address + 1
		if binary.LittleEndian.Uint64(memory[address+goHeaderFunctionCount:]) != uint64(functionCount) {
			continue
		}
		if 0 <= headerAddress {
			return nil, errors.New("Go's tables could be in two places")
		}
		headerAddress = address
	}
	if headerAddress < 0 {
		return nil, fmt.Errorf("Go's tables of %d functions aren't there", functionCount)
	}
	starts := map[int]int{}
	for _, field := range []int{goHeaderNames, goHeaderFileIndexes, goHeaderFiles, goHeaderValues, goHeaderFunctions} {
		starts[field] = headerAddress + self.number(headerAddress+field, 8)
	}

	// the module's data begins with the header's address and the names'
	moduleStart := binary.LittleEndian.AppendUint64(nil, uint64(headerAddress))
	moduleStart = binary.LittleEndian.AppendUint64(moduleStart, uint64(starts[goHeaderNames]))
	moduleAddress := bytes.Index(memory, moduleStart)
	if moduleAddress < 0 || 0 <= bytes.Index(memory[moduleAddress+1:], moduleStart) {
		return nil, errors.New("Go's module data isn't there once")
	}
	self.names = self.moduleSlice(moduleAddress+goModuleNames, starts[goHeaderNames], 1)
	self.fileIndexes = self.moduleSlice(moduleAddress+goModuleFileIndexes, starts[goHeaderFileIndexes], 4)
	self.files = self.moduleSlice(moduleAddress+goModuleFiles, starts[goHeaderFiles], 1)
	self.values = self.moduleSlice(moduleAddress+goModuleValues, starts[goHeaderValues], 1)
	self.functions = self.moduleSlice(moduleAddress+goModuleFunctions, starts[goHeaderFunctions], 1)
	functionStarts := self.moduleSlice(moduleAddress+goModuleFunctionStarts, starts[goHeaderFunctions], goFunctionStartByteCount)
	if functionStarts.end-functionStarts.start != (functionCount+1)*goFunctionStartByteCount || self.functions.end < functionStarts.end {
		self.fail("they are of another number of functions")
	}
	inOrder := []memoryRange{self.names, self.fileIndexes, self.files, self.values, self.functions}
	for i, part := range inOrder[1:] {
		if part.start < inOrder[i].end {
			self.fail("two of them are in one place")
		}
	}
	if self.err == nil && (memory[self.names.end-1] != 0 || memory[self.files.end-1] != 0 || memory[self.values.start] != 0) {
		self.fail("the names or the values don't end or begin with a zero")
	}
	self.functionDataAddress = self.number(moduleAddress+goModuleFunctionData, 8)
	self.findFunctionTableAddress = self.number(moduleAddress+goModuleFindFunctionTable, 8)
	for functionIndex := range functionCount {
		if self.err != nil {
			break
		}
		start := functionStarts.start + functionIndex*goFunctionStartByteCount
		address := self.functions.start + self.number(start+4, 4)
		if entry := goFirstFunctionEntry + functionIndex; self.number(start, 4) != entry || self.number(address+goFunctionEntry, 4) != entry {
			self.fail("function %d is said to be another one", functionIndex)
		}
		end := address + goFunctionByteCount + 4*(self.number(address+goFunctionValueTableCount, 4)+self.number(address+goFunctionDataCount, 1))
		if address < functionStarts.end || self.functions.end < end {
			self.fail("function %d is outside of its table", functionIndex)
		}
		self.functionAddresses = append(self.functionAddresses, address)
	}
	if self.err != nil {
		return nil, self.err
	}
	return self, nil
}

// The name at offset of the names. The runtime takes offset 0 for no name.
func (self *goTables) name(offset int) string {
	return self.text(self.names, offset, offset == 0)
}

func (self *goTables) text(part memoryRange, offset int, none bool) string {
	if none {
		return ""
	}
	if part.end-part.start <= offset {
		self.fail("a name is outside of its table, at %d", offset)
		return ""
	}
	if self.memory[part.start+offset-1] != 0 && offset != 0 {
		self.fail("a name begins in the middle of another, at %d", offset)
		return ""
	}
	text := self.memory[part.start+offset : part.end]
	return string(text[:bytes.IndexByte(text, 0)])
}

// Goes through the value table at offset as runtime.step does, up to a row that each answers false for: value holds until
// the address end, counted from the function's first. It answers how many bytes it read.
func (self *goTables) readValues(offset int, each func(value int, end int) bool) int {
	reader := &wasmReader{data: self.memory[:self.values.end], offset: self.values.start + offset}
	if self.values.end <= reader.offset {
		self.fail("a value table is outside of theirs, at %d", offset)
		return 0
	}
	for value, end := -1, 0; ; {
		change := reader.readCount()
		if change == 0 && end != 0 && reader.err == nil {
			break
		}
		if change&1 == 0 {
			value += change >> 1
		} else {
			value -= change>>1 + 1
		}
		end += reader.readCount()
		if reader.err != nil {
			self.fail("the value table at %d has no end", offset)
			return 0
		}
		if !each(value, end) {
			break
		}
	}
	return reader.offset - self.values.start - offset
}

// What holds at an address of the function, counted from its first: -1 where the table says nothing.
func (self *goTables) value(offset int, address int) int {
	found := -1
	if offset != 0 {
		self.readValues(offset, func(value int, end int) bool {
			if address < end {
				found = value
				return false
			}
			return true
		})
	}
	return found
}

// The addresses, in a _func, of the offsets of the value tables that the program itself reads.
func (self *goTables) runtimeValueFields(functionAddress int) []int {
	fields := []int{functionAddress + goFunctionStackValues}
	for i := range self.number(functionAddress+goFunctionValueTableCount, 4) {
		fields = append(fields, functionAddress+goFunctionByteCount+4*i)
	}
	return fields
}

// The offset of the table that says which inlined call an address of the function belongs to, 0 for none.
func (self *goTables) inlineIndexValues(functionAddress int) int {
	if self.number(functionAddress+goFunctionValueTableCount, 4) <= goInlineIndexValueTable {
		return 0
	}
	return self.number(functionAddress+goFunctionByteCount+4*goInlineIndexValueTable, 4)
}

// Where the calls that were inlined in the function are described, one after another, and how many.
func (self *goTables) inlinedCalls(functionAddress int) (address int, count int) {
	if self.number(functionAddress+goFunctionDataCount, 1) <= goInlinedCallsData {
		return 0, 0
	}
	valueTableCount := self.number(functionAddress+goFunctionValueTableCount, 4)
	offset := self.number(functionAddress+goFunctionByteCount+4*(valueTableCount+goInlinedCallsData), 4)
	values := self.inlineIndexValues(functionAddress)
	if offset == goNoData || values == 0 {
		return 0, 0
	}
	self.readValues(values, func(value int, end int) bool {
		count = max(count, value+1)
		return true
	})
	address = self.functionDataAddress + offset
	if len(self.memory) < address+count*goInlinedCallByteCount {
		self.fail("the inlined calls at %d are outside of the memory", address)
		return 0, 0
	}
	return address, count
}

// The addresses of every offset of a name: a function's own, and those of the calls that were inlined in it.
func (self *goTables) nameFields(functionAddress int) []int {
	fields := []int{functionAddress + goFunctionName}
	address, count := self.inlinedCalls(functionAddress)
	for i := range count {
		fields = append(fields, address+i*goInlinedCallByteCount+goInlinedCallName)
	}
	return fields
}

// Leaves out where each address's file and line stand, and the files' names. A function without them has the offset 0 for
// both tables, for which runtime.pcvalue answers without reading. The tables that stay move to the front of theirs.
func (self *goTables) dropLines() {
	moved := map[int]int{}
	for _, functionAddress := range self.functionAddresses {
		for _, field := range self.runtimeValueFields(functionAddress) {
			moved[self.number(field, 4)] = 0
		}
	}
	delete(moved, 0)
	offsets := []int{}
	for offset := range moved {
		offsets = append(offsets, offset)
	}
	slices.Sort(offsets)
	// the first byte is no table's, so that none has the offset 0
	next, readUntil := goValueTablesFirstByteCount, goValueTablesFirstByteCount
	for _, offset := range offsets {
		byteCount := self.readValues(offset, func(value int, end int) bool { return true })
		if offset < readUntil {
			self.fail("two value tables share bytes at %d", offset)
		}
		readUntil = offset + byteCount
		if self.err != nil {
			return
		}
		copy(self.memory[self.values.start+next:], self.memory[self.values.start+offset:self.values.start+offset+byteCount])
		moved[offset] = next
		next += byteCount
	}
	clear(self.memory[self.values.start+next : self.values.end])
	for _, functionAddress := range self.functionAddresses {
		for _, field := range self.runtimeValueFields(functionAddress) {
			if offset := self.number(field, 4); offset != 0 {
				self.setNumber(field, moved[offset])
			}
		}
		self.setNumber(functionAddress+goFunctionFileValues, 0)
		self.setNumber(functionAddress+goFunctionLineValues, 0)
	}
	clear(self.memory[self.fileIndexes.start:self.fileIndexes.end])
	clear(self.memory[self.files.start:self.files.end])
}

// Writes the names again as packedNames has them, each once.
func (self *goTables) changeNames(change packedNameKind) {
	if change == wholeNames {
		return
	}
	packed := packedNames(self.functionNames(), change)
	names := []byte{0}
	offsets := map[string]int{}
	changed := map[int]bool{}
	for _, functionAddress := range self.functionAddresses {
		for _, field := range self.nameFields(functionAddress) {
			// two functions can share a description of their inlined calls
			if offset := self.number(field, 4); offset != 0 && !changed[field] {
				name := packed[self.name(offset)]
				if _, ok := offsets[name]; !ok {
					offsets[name] = len(names)
					names = append(append(names, name...), 0)
				}
				self.setNumber(field, offsets[name])
				changed[field] = true
			}
		}
	}
	if self.names.end-self.names.start < len(names) {
		self.fail("the shorter names take %d bytes, more than before", len(names))
	}
	if self.err == nil {
		clear(self.memory[self.names.start:self.names.end])
		copy(self.memory[self.names.start:], names)
	}
}

// Leaves out of memory what settings say. What is left is read again and compared. The linker's table of functions was
// found at functionTableAddress, and the program has to say the same.
func packGoTables(memory []byte, functionCount int, functionTableAddress int, settings *packSettings) error {
	if !settings.dropLines && settings.names == wholeNames {
		return nil
	}
	before, err := readGoTables(slices.Clone(memory), functionCount)
	if err != nil {
		return err
	}
	if before.findFunctionTableAddress != functionTableAddress {
		return errors.New("the program reads its table of functions at another place")
	}
	names := before.functionNames()
	for name := range names {
		if strings.HasPrefix(name, unsharedSortPrefix) {
			return errors.New("the program was built with a sort for each type, not by packwasm build")
		}
	}
	if names[numberedFunctionName] == nil {
		return errors.New("the program looks its functions up in the table that is left out: it wasn't built by packwasm build")
	}
	if before.err != nil {
		return before.err
	}
	after, err := readGoTables(memory, functionCount)
	if err != nil {
		return err
	}
	// the names first: the inlined calls are counted by a value table
	after.changeNames(settings.names)
	if settings.dropLines && after.err == nil {
		after.dropLines()
	}
	if after.err != nil {
		return after.err
	}
	return checkGoTables(before, after, settings)
}

// Whether after is before without its lines and with the packed names: every function's tables and names are read as the
// runtime reads them, and not one other byte is another.
func checkGoTables(before *goTables, after *goTables, settings *packSettings) error {
	packed := map[string]string{}
	if settings.names != wholeNames {
		packed = packedNames(before.functionNames(), settings.names)
	}
	restored := slices.Clone(after.memory)
	restore := func(address int, byteCount int) {
		copy(restored[address:address+byteCount], before.memory[address:])
	}
	valueTable := func(tables *goTables, field int) []byte {
		offset := tables.number(field, 4)
		if offset == 0 {
			return nil
		}
		start := tables.values.start + offset
		return tables.memory[start : start+tables.readValues(offset, func(value int, end int) bool { return true })]
	}
	for functionIndex, functionAddress := range before.functionAddresses {
		for _, field := range before.runtimeValueFields(functionAddress) {
			if !bytes.Equal(valueTable(before, field), valueTable(after, field)) {
				return fmt.Errorf("function %d would have another value table", functionIndex)
			}
			restore(field, 4)
		}
		for _, field := range before.nameFields(functionAddress) {
			name := before.name(before.number(field, 4))
			if packedName, ok := packed[name]; ok {
				name = packedName
			}
			if packedName := after.name(after.number(field, 4)); packedName != name {
				return fmt.Errorf("function %d would have the name %q, not %q", functionIndex, packedName, name)
			}
			restore(field, 4)
		}
		for _, field := range []int{functionAddress + goFunctionFileValues, functionAddress + goFunctionLineValues} {
			if settings.dropLines && after.number(field, 4) != 0 {
				return fmt.Errorf("function %d would still have its lines", functionIndex)
			}
			restore(field, 4)
		}
	}
	for _, err := range []error{before.err, after.err} {
		if err != nil {
			return err
		}
	}
	for _, part := range []memoryRange{before.names, before.fileIndexes, before.files, before.values} {
		restore(part.start, part.end-part.start)
	}
	if !bytes.Equal(restored, before.memory) {
		return errors.New("a byte that is no line's and no name's would be another")
	}
	return nil
}
