package main

// The names and lines of an error that a packed program printed, found again in the file it was packed from. Go prints two
// lines for a call, and the packed program has a shorter name and no line in them:
//
//	connect.(*Client).Run(0x1c02000)        github.com/urnetwork/connect.(*Client).Run(0x1c02000)
//		?:0 +0x1f                               github.com/urnetwork/connect/transfer.go:512 +0x1f
//
// The number is how far into the function the call is, which is the same in both files. A call that was inlined has no
// number, and the function that it was inlined in follows it. A browser names a function by its number in the module
// (wasm-function[52712]), which leads to its name too.
//
// It reads a stack as Go prints it, as a browser's console shows it, with something before each line, and inside JSON.
// Where the error names its program, "sidecar.wasm" and the packed file's SHA-256, as the page's Worker does after a program
// that ended, the file has to be the one that program was packed from.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const importSectionId = 2

// One call of a stack: a function, or one that was inlined in it.
type stackCall struct {
	name string
	file string
	line int
}

// A function by its name as Go prints it: what a packed program can't tell apart is one entry.
type stackFunction struct {
	name string
	// its places in the program: more than one where Go wrote two functions of one name
	addresses []int
}

type stackReader struct {
	tables *goTables
	// by the names that a packed program has, short ones and numbers
	functions map[string]*stackFunction
	// how many functions the page gives the program: a browser counts those first
	importCount int
}

var (
	// between two lines, also of a stack in JSON
	stackLineEnd = regexp.MustCompile(`\r?\n|\\n|","`)
	// where a packed program has no line
	stackPlace = regexp.MustCompile(`\?:0( \+0x([0-9a-f]+))?`)
	// the line before it: a call with its arguments, whose name has no space but for a type's
	stackCallLine    = regexp.MustCompile(`(\S+)\(([^()]*)\)\s*$`)
	stackCreatedLine = regexp.MustCompile(`created by (.+?)( in goroutine \d+)?\s*$`)
	browserFunction  = regexp.MustCompile(`wasm-function\[(\d+)\]`)
	namedProgram     = regexp.MustCompile(`\.wasm ([0-9a-f]{64})\b`)
)

// What Go prints for the arguments of an inlined call.
const inlinedArguments = "..."

// How the runtime prints the name of runtime.gopanic.
const (
	panicFunctionName        = "runtime.gopanic"
	panicFunctionPrintedName = "panic"
)

// Reads the file that a program was packed from.
func newStackReader(module []byte, settings *packSettings) (*stackReader, error) {
	sections, err := wasmSections(module)
	if err != nil {
		return nil, err
	}
	if _, err := checkGoVersion(module, sections, settings); err != nil {
		return nil, err
	}
	functionCount, err := functionCountOf(module, sections)
	if err != nil {
		return nil, err
	}
	dataSection, err := onlySection(sections, dataSectionId)
	if err != nil {
		return nil, err
	}
	memory, _, err := dataMemory(module, dataSection)
	if err != nil {
		return nil, err
	}
	tables, err := readGoTables(memory, functionCount)
	if err != nil {
		return nil, err
	}
	if len(bytes.Trim(memory[tables.files.start:tables.files.end], "\x00")) == 0 {
		return nil, errors.New("this is a packed file, without lines. The one it was packed from has them")
	}
	self := &stackReader{tables: tables, functions: map[string]*stackFunction{}}
	if self.importCount, err = importedFunctionCount(module, sections); err != nil {
		return nil, err
	}

	names := tables.functionNames()
	functions := map[string]*stackFunction{}
	for name := range names {
		functions[name] = &stackFunction{name: name}
	}
	wrappers := map[string][]int{}
	for _, functionAddress := range tables.functionAddresses {
		name := tables.name(tables.number(functionAddress+goFunctionName, 4))
		if name == "" {
			continue
		}
		if tables.number(functionAddress+goFunctionId, 1) == goFunctionIdWrapper {
			wrappers[name] = append(wrappers[name], functionAddress)
		} else {
			functions[name].addresses = append(functions[name].addresses, functionAddress)
		}
	}
	// a stack shows a function that Go made around another only where no other has the name
	for name, addresses := range wrappers {
		if len(functions[name].addresses) == 0 {
			functions[name].addresses = addresses
		}
	}
	for _, kind := range []packedNameKind{numberedNames, shortNames} {
		for name, packedName := range packedNames(names, kind) {
			self.functions[printedName(packedName)] = functions[name]
		}
	}
	if function := self.functions[panicFunctionName]; function != nil {
		self.functions[panicFunctionPrintedName] = function
	}
	return self, tables.err
}

func importedFunctionCount(module []byte, sections []*wasmSection) (int, error) {
	section, err := onlySection(sections, importSectionId)
	if err != nil {
		return 0, err
	}
	reader := &wasmReader{data: module[:section.end], offset: section.bodyStart}
	importCount := reader.readCount()
	for range importCount {
		reader.readName()
		reader.readName()
		kind := reader.readByte()
		reader.readCount()
		if kind != 0 && reader.err == nil {
			return 0, errors.New("the page gives the program something other than a function")
		}
	}
	return importCount, reader.err
}

// The file and line of an address of the function, counted from its first.
func (self *stackReader) place(functionAddress int, address int) (file string, line int) {
	tables := self.tables
	fileIndex := tables.value(tables.number(functionAddress+goFunctionFileValues, 4), address)
	line = tables.value(tables.number(functionAddress+goFunctionLineValues, 4), address)
	if fileIndex < 0 || line < 0 {
		return "?", 0
	}
	fileOffset := tables.number(tables.fileIndexes.start+4*(tables.number(functionAddress+goFunctionFileIndexes, 4)+fileIndex), 4)
	if fileOffset == goNoFileOffset {
		return "?", 0
	}
	return tables.text(tables.files, fileOffset, false), line
}

// The calls at an address of the function: those that were inlined there, from the innermost, and the function itself.
func (self *stackReader) calls(functionAddress int, address int) []*stackCall {
	tables := self.tables
	calls := []*stackCall{}
	inlinedAddress, inlinedCount := tables.inlinedCalls(functionAddress)
	for {
		file, line := self.place(functionAddress, address)
		index := -1
		if 0 < inlinedCount {
			index = tables.value(tables.inlineIndexValues(functionAddress), address)
		}
		// each inlined call is once in it
		if index < 0 || inlinedCount < len(calls) {
			name := tables.name(tables.number(functionAddress+goFunctionName, 4))
			return append(calls, &stackCall{name: name, file: file, line: line})
		}
		call := inlinedAddress + index*goInlinedCallByteCount
		calls = append(calls, &stackCall{name: tables.name(tables.number(call+goInlinedCallName, 4)), file: file, line: line})
		address = tables.number(call+goInlinedCallParent, 4)
	}
}

// The name as the runtime prints it in a stack.
func stackName(name string) string {
	if name == panicFunctionName {
		return panicFunctionPrintedName
	}
	return printedName(name)
}

// The function that a line names, and where the name stands in it.
func (self *stackReader) function(line string) (function *stackFunction, start int, end int, arguments string) {
	created := stackCreatedLine.FindStringSubmatchIndex(line)
	if created != nil {
		return self.functions[line[created[2]:created[3]]], created[2], created[3], ""
	}
	call := stackCallLine.FindStringSubmatchIndex(line)
	if call == nil {
		return nil, 0, 0, ""
	}
	start, end, arguments = call[2], call[3], line[call[4]:call[5]]
	// a type without a name of its own has spaces in it, and nothing stands before it then
	if whole := strings.TrimLeft(line[:end], " \t"); self.functions[whole] != nil {
		start = end - len(whole)
	}
	return self.functions[line[start:end]], start, end, arguments
}

// The text with its stacks' names and lines. What isn't found stays as it is; count is how many calls were. A goroutine's
// first call can have a name and no line: where Go inlined it in the wrapper that begins the goroutine, the runtime prints
// neither the wrapper nor an address.
func (self *stackReader) resolve(text string) (resolved string, count int, err error) {
	lines := stackLineEnd.Split(text, -1)
	ends := append(stackLineEnd.FindAllString(text, -1), "")
	// the inlined calls that wait for the function they are in, by the index of the line with the name
	inlined := []int{}
	leaveInlined := func() {
		for _, nameIndex := range inlined {
			if function, start, end, _ := self.function(lines[nameIndex]); function != nil {
				lines[nameIndex] = lines[nameIndex][:start] + stackName(function.name) + lines[nameIndex][end:]
			}
		}
		inlined = nil
	}
	write := func(nameIndex int, start int, end int, call *stackCall) {
		lines[nameIndex] = lines[nameIndex][:start] + stackName(call.name) + lines[nameIndex][end:]
		place := stackPlace.FindStringIndex(lines[nameIndex+1])
		lines[nameIndex+1] = lines[nameIndex+1][:place[0]] + fmt.Sprintf("%s:%d", call.file, call.line) + lines[nameIndex+1][place[0]+len("?:0"):]
		count += 1
	}
	for nameIndex := 0; nameIndex+1 < len(lines); nameIndex += 1 {
		place := stackPlace.FindStringSubmatch(lines[nameIndex+1])
		function, start, end, arguments := self.function(lines[nameIndex])
		if place == nil || function == nil {
			if strings.HasPrefix(strings.TrimSpace(lines[nameIndex]), "goroutine ") {
				leaveInlined()
			}
			continue
		}
		if place[1] == "" && arguments == inlinedArguments {
			inlined = append(inlined, nameIndex)
			continue
		}
		isCreator := stackCreatedLine.MatchString(lines[nameIndex])
		if isCreator || len(function.addresses) == 0 {
			leaveInlined()
		}
		if len(function.addresses) == 0 {
			continue
		}
		distance := 0
		if place[2] != "" {
			value, err := strconv.ParseUint(place[2], 16, 16)
			if err != nil {
				leaveInlined()
				continue
			}
			distance = int(value)
		}
		// what is printed is where the call returns to: the call is the address before
		calls := self.calls(function.addresses[0], max(distance-1, 0))
		physical := calls[len(calls)-1]
		if isCreator {
			// the runtime prints the function, and the place of the innermost call
			physical = &stackCall{name: physical.name, file: calls[0].file, line: calls[0].line}
		}
		for _, inlinedIndex := range inlined {
			inlinedFunction, inlinedStart, inlinedEnd, _ := self.function(lines[inlinedIndex])
			// a stack leaves some calls out: the next one of that name is meant
			for 1 < len(calls) {
				call := calls[0]
				calls = calls[1:]
				if call.name == inlinedFunction.name {
					write(inlinedIndex, inlinedStart, inlinedEnd, call)
					break
				}
			}
		}
		inlined = nil
		write(nameIndex, start, end, physical)
		// two functions of one name: the error doesn't say which
		for _, functionAddress := range function.addresses[1:] {
			if other := self.calls(functionAddress, max(distance-1, 0)); !isCreator {
				lines[nameIndex+1] += otherPlace(other[len(other)-1], physical)
			} else {
				lines[nameIndex+1] += otherPlace(other[0], physical)
			}
		}
	}
	leaveInlined()
	out := strings.Builder{}
	for i, line := range lines {
		line = browserFunction.ReplaceAllStringFunc(line, func(found string) string {
			index, err := strconv.Atoi(browserFunction.FindStringSubmatch(found)[1])
			index -= self.importCount
			if err != nil || index < 0 || len(self.tables.functionAddresses) <= index {
				return found
			}
			functionAddress := self.tables.functionAddresses[index]
			file, line := self.place(functionAddress, 0)
			count += 1
			return fmt.Sprintf("%s (%s %s:%d)", found, self.tables.name(self.tables.number(functionAddress+goFunctionName, 4)), file, line)
		})
		out.WriteString(line)
		out.WriteString(ends[i])
	}
	return out.String(), count, self.tables.err
}

// What is said of another function of the same name, empty where its place is the same.
func otherPlace(call *stackCall, printed *stackCall) string {
	if call.file == printed.file && call.line == printed.line {
		return ""
	}
	return fmt.Sprintf(" or %s:%d", call.file, call.line)
}

// Whether module is what the program with the SHA-256 wantedSum was packed from, by packing it again.
func checkProgram(module []byte, wantedSum string) error {
	for _, names := range []packedNameKind{shortNames, numberedNames} {
		settings := defaultPackSettings()
		settings.names = names
		_, report, err := pack(module, settings)
		if err != nil {
			return err
		}
		if report.PackedSha256 == wantedSum {
			return nil
		}
	}
	return fmt.Errorf("the error comes from the program with the SHA-256 %s, and this file was packed to another. "+
		"The release whose SHA256SUMS has that sum has its file", wantedSum)
}

// Prints what in says with the names and lines of the program that modulePath was packed from.
func printStack(modulePath string, in io.Reader, out io.Writer) error {
	module, err := os.ReadFile(modulePath)
	if err != nil {
		return err
	}
	reader, err := newStackReader(module, defaultPackSettings())
	if err != nil {
		return fmt.Errorf("%s: %w", modulePath, err)
	}
	text, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	for _, match := range namedProgram.FindAllSubmatch(text, -1) {
		if err := checkProgram(module, string(match[1])); err != nil {
			return fmt.Errorf("%s: %w", modulePath, err)
		}
	}
	resolved, count, err := reader.resolve(string(text))
	if err != nil {
		return err
	}
	if count == 0 {
		return errors.New("no call in it is one of this program's. Is the file the one of the release that the error names?")
	}
	_, err = io.WriteString(out, resolved)
	return err
}
