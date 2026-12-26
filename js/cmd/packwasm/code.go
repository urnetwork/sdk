package main

// Says the same with fewer instructions. Go's compiler for wasm counts with an address in 64 bits and cuts the result to
// 32 for every use of it: local.get, i64.extend_i32_u, i64.const n, i64.add, i32.wrap_i64. What is left of the sum is the
// sum of the 32 bits, so i32.const n, i32.add says it without the way there and back. ur.io's page Worker has that
// 2,400,000 times. Which function calls which, the blocks and the locals stay as they were, and so do Go's own addresses,
// which name a function and a block of it.
//
// Each rule holds for every value that can be on the stack. An instruction is replaced only with those right beside it: a
// jump lands at a block's or a loop's edge, which is an instruction of its own. The code that is written is read again and
// held against the one that was there (checkCode).

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	opcodeNop            = 0x01
	opcodeBlock          = 0x02
	opcodeLoop           = 0x03
	opcodeIf             = 0x04
	opcodeElse           = 0x05
	opcodeBr             = 0x0c
	opcodeBrIf           = 0x0d
	opcodeBrTable        = 0x0e
	opcodeReturn         = 0x0f
	opcodeCall           = 0x10
	opcodeCallIndirect   = 0x11
	opcodeDrop           = 0x1a
	opcodeSelect         = 0x1b
	opcodeLocalGet       = 0x20
	opcodeLocalSet       = 0x21
	opcodeGlobalSet      = 0x24
	opcodeI32Load        = 0x28
	opcodeI64Store32     = 0x3e
	opcodeMemorySize     = 0x3f
	opcodeMemoryGrow     = 0x40
	opcodeI64Const       = 0x42
	opcodeF32Const       = 0x43
	opcodeF64Const       = 0x44
	opcodeI32Eqz         = 0x45
	opcodeI32Add         = 0x6a
	opcodeI64Add         = 0x7c
	opcodeI32WrapI64     = 0xa7
	opcodeI64ExtendI32U  = 0xad
	opcodeI64Extend32S   = 0xc4
	opcodePrefix         = 0xfc
	prefixedLastTruncate = 7
	prefixedMemoryCopy   = 10
	prefixedMemoryFill   = 11
)

// An instruction of a function's body: its opcode, and where it stands with its operands.
type wasmInstruction struct {
	opcode byte
	start  int
	end    int
}

// A signed number of at most 64 bits, as i64.const has it.
func (self *wasmReader) readSigned() int64 {
	value := int64(0)
	for shift := 0; shift < 70; shift += 7 {
		next := self.readByte()
		value |= int64(next&0x7f) << shift
		if next < 0x80 {
			if shift < 57 && next&0x40 != 0 {
				value |= -1 << (shift + 7)
			}
			return value
		}
	}
	self.fail()
	return 0
}

// The instructions of code, all of them known here: one with other operands would be read as another.
func readInstructions(code []byte, instructions []wasmInstruction) ([]wasmInstruction, error) {
	reader := &wasmReader{data: code}
	for reader.offset < len(code) {
		instruction := wasmInstruction{start: reader.offset}
		opcode := reader.readByte()
		instruction.opcode = opcode
		switch {
		case opcode <= opcodeNop, opcode == opcodeElse, opcode == opcodeEnd, opcode == opcodeReturn, opcode == opcodeDrop, opcode == opcodeSelect,
			opcodeI32Eqz <= opcode && opcode <= opcodeI64Extend32S:
		case opcode == opcodeBlock, opcode == opcodeLoop, opcode == opcodeIf, opcode == opcodeI32Const, opcode == opcodeI64Const:
			// a block's type is a number too
			reader.readSigned()
		case opcode == opcodeBr, opcode == opcodeBrIf, opcode == opcodeCall, opcodeLocalGet <= opcode && opcode <= opcodeGlobalSet:
			reader.readCount()
		case opcode == opcodeBrTable:
			for count := reader.readCount(); 0 <= count && reader.err == nil; count -= 1 {
				reader.readCount()
			}
		case opcode == opcodeCallIndirect, opcodeI32Load <= opcode && opcode <= opcodeI64Store32:
			reader.readCount()
			reader.readCount()
		case opcode == opcodeMemorySize, opcode == opcodeMemoryGrow:
			reader.readBytes(1)
		case opcode == opcodeF32Const:
			reader.readBytes(4)
		case opcode == opcodeF64Const:
			reader.readBytes(8)
		case opcode == opcodePrefix:
			switch prefixed := reader.readCount(); {
			case prefixed <= prefixedLastTruncate:
			case prefixed == prefixedMemoryCopy:
				reader.readBytes(2)
			case prefixed == prefixedMemoryFill:
				reader.readBytes(1)
			default:
				return nil, fmt.Errorf("the code has an instruction 0xfc %d, which isn't known here", prefixed)
			}
		default:
			return nil, fmt.Errorf("the code has an instruction 0x%x, which isn't known here", opcode)
		}
		if reader.err != nil {
			return nil, reader.err
		}
		instruction.end = reader.offset
		instructions = append(instructions, instruction)
	}
	return instructions, nil
}

// Whether the next instructions have these opcodes.
func haveOpcodes(instructions []wasmInstruction, opcodes ...byte) bool {
	if len(instructions) < len(opcodes) {
		return false
	}
	for index, opcode := range opcodes {
		if instructions[index].opcode != opcode {
			return false
		}
	}
	return true
}

// The value of an i32.const or i64.const.
func constantOf(code []byte, instruction wasmInstruction) int64 {
	return (&wasmReader{data: code, offset: instruction.start + 1}).readSigned()
}

// How many of the next instructions say what fewer do, and those, appended to out. None where nothing is shorter.
func appendShorter(out []byte, code []byte, instructions []wasmInstruction) ([]byte, int) {
	switch {
	case haveOpcodes(instructions, opcodeNop):
		return out, 1
	case haveOpcodes(instructions, opcodeLocalGet, opcodeLocalSet) &&
		bytes.Equal(code[instructions[0].start+1:instructions[0].end], code[instructions[1].start+1:instructions[1].end]):
		// a local set to its own value
		return out, 2
	case haveOpcodes(instructions, opcodeI64ExtendI32U, opcodeI32WrapI64):
		return out, 2
	case haveOpcodes(instructions, opcodeI64Const, opcodeI32WrapI64):
		out = append(out, opcodeI32Const)
		return appendAddress(out, int(uint32(constantOf(code, instructions[0])))), 2
	case haveOpcodes(instructions, opcodeI64ExtendI32U, opcodeI64Const, opcodeI64Add, opcodeI32WrapI64):
		out = append(out, opcodeI32Const)
		out = appendAddress(out, int(uint32(constantOf(code, instructions[1]))))
		return append(out, opcodeI32Add), 4
	}
	return out, 0
}

// A function's body: its locals as they stand there, and its instructions.
func splitBody(body []byte) (locals []byte, code []byte, err error) {
	reader := &wasmReader{data: body}
	for groupCount := reader.readCount(); 0 < groupCount && reader.err == nil; groupCount -= 1 {
		reader.readCount()
		reader.readByte()
	}
	if reader.err != nil {
		return nil, nil, reader.err
	}
	return body[:reader.offset], body[reader.offset:], nil
}

// The module with its code said shorter.
func withShorterCode(module []byte, codeSection *wasmSection) ([]byte, error) {
	reader := &wasmReader{data: module[:codeSection.end], offset: codeSection.bodyStart}
	functionCount := reader.readCount()
	section := make([]byte, 0, codeSection.end-codeSection.bodyStart)
	section = binary.AppendUvarint(section, uint64(functionCount))
	shorter := []byte{}
	instructions, replacements := []wasmInstruction{}, []codeReplacement{}
	for functionIndex := range functionCount {
		body := reader.readBytes(reader.readCount())
		if reader.err != nil {
			return nil, reader.err
		}
		locals, code, err := splitBody(body)
		if err == nil {
			instructions, err = readInstructions(code, instructions[:0])
		}
		if err != nil {
			return nil, fmt.Errorf("function %d: %w", functionIndex, err)
		}
		shorter, replacements = shorter[:0], replacements[:0]
		for index := 0; index < len(instructions); {
			start := len(shorter)
			var count int
			if shorter, count = appendShorter(shorter, code, instructions[index:]); 0 < count {
				replacements = append(replacements, codeReplacement{first: index, last: index + count, start: start, end: len(shorter)})
				index += count
				continue
			}
			shorter = append(shorter, code[instructions[index].start:instructions[index].end]...)
			index += 1
		}
		if err := checkCode(code, instructions, shorter, replacements); err != nil {
			return nil, fmt.Errorf("function %d: %w", functionIndex, err)
		}
		section = binary.AppendUvarint(section, uint64(len(locals)+len(shorter)))
		section = append(section, locals...)
		section = append(section, shorter...)
	}
	if reader.err != nil {
		return nil, reader.err
	}
	if reader.offset != codeSection.end {
		return nil, errors.New("the code section goes on after its last function")
	}
	packed := make([]byte, 0, len(module))
	packed = append(packed, module[:codeSection.start]...)
	packed = append(packed, codeSectionId)
	packed = binary.AppendUvarint(packed, uint64(len(section)))
	packed = append(packed, section...)
	return append(packed, module[codeSection.end:]...), nil
}

// Some instructions of a function, and what stands in their place.
type codeReplacement struct {
	// from the first instruction to the one behind the last
	first int
	last  int
	// where the shorter ones stand
	start int
	end   int
}

// What instructions leave behind that start with number on the stack and in every local: the stack's top, or what the one
// local has that they set. Only those are known here that a replacement is about.
func runInstructions(code []byte, instructions []wasmInstruction, number uint32) (int64, error) {
	top := int64(number)
	below := top
	for _, instruction := range instructions {
		switch instruction.opcode {
		case opcodeNop:
		case opcodeLocalGet, opcodeLocalSet:
			// the same number goes there and back
		case opcodeI32Const:
			below, top = top, int64(uint32(constantOf(code, instruction)))
		case opcodeI64Const:
			below, top = top, constantOf(code, instruction)
		case opcodeI32Add:
			top = int64(uint32(below) + uint32(top))
		case opcodeI64Add:
			top = below + top
		case opcodeI64ExtendI32U, opcodeI32WrapI64:
			top = int64(uint32(top))
		default:
			return 0, fmt.Errorf("an instruction 0x%x was replaced", instruction.opcode)
		}
	}
	return top, nil
}

// Whether shorter does what code does: byte for byte the same but for the replacements, and each of those leaves the same
// number behind as what it replaces.
func checkCode(code []byte, instructions []wasmInstruction, shorter []byte, replacements []codeReplacement) error {
	at, shorterAt := 0, 0
	replacedInstructions := []wasmInstruction{}
	for _, replacement := range replacements {
		replaced := instructions[replacement.first:replacement.last]
		start, end := replaced[0].start, replaced[len(replaced)-1].end
		if !bytes.Equal(code[at:start], shorter[shorterAt:replacement.start]) {
			return fmt.Errorf("the shorter code is another one before byte %d", start)
		}
		at, shorterAt = end, replacement.end
		var err error
		if replacedInstructions, err = readInstructions(shorter[replacement.start:replacement.end], replacedInstructions[:0]); err != nil {
			return err
		}
		for _, number := range []uint32{0, 1, 0x7fffffff, 0x80000000, 0xfffffff8, 0xffffffff} {
			wanted, err := runInstructions(code, replaced, number)
			if err != nil {
				return err
			}
			if left, err := runInstructions(shorter[replacement.start:replacement.end], replacedInstructions, number); err != nil || left != wanted {
				return fmt.Errorf("the shorter code at byte %d makes %d of %d, not %d (%v)", start, left, number, wanted, err)
			}
		}
	}
	if !bytes.Equal(code[at:], shorter[shorterAt:]) {
		return fmt.Errorf("the shorter code is another one after byte %d", at)
	}
	return nil
}
