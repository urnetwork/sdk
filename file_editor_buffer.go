//go:build !ios_extension && (!js || sidecar_page)

package sdk

// file_editor_buffer.go -- the text of a file while a person edits it. It is held
// as the bytes before and after a gap that stands where they type, so that a
// keystroke moves as much text as the cursor moved and never the whole file,
// which may be 4 MiB.

import (
	"unicode/utf16"
	"unicode/utf8"
)

// The zero value is an empty text.
type fileViewBuffer struct {
	before []byte
	// after the gap, from afterStart on. What is before that is room
	after      []byte
	afterStart int
	// in UTF-16, as an app counts a cursor
	beforeUnitCount int
	unitCount       int
	// the text as one string, until it changes
	whole   string
	isWhole bool
}

func newFileViewBuffer(text string) fileViewBuffer {
	return fileViewBuffer{after: []byte(text), unitCount: fileCursor(text), whole: text, isWhole: true}
}

func fileUnitCount(text []byte) int {
	unitCount := 0
	for i := 0; i < len(text); {
		if text[i] < utf8.RuneSelf {
			unitCount += 1
			i += 1
			continue
		}
		r, size := utf8.DecodeRune(text[i:])
		unitCount += utf16.RuneLen(r)
		i += size
	}
	return unitCount
}

func (self *fileViewBuffer) text() string {
	if !self.isWhole {
		text := make([]byte, 0, len(self.before)+len(self.after)-self.afterStart)
		text = append(text, self.before...)
		text = append(text, self.after[self.afterStart:]...)
		self.whole = string(text)
		self.isWhole = true
	}
	return self.whole
}

// Moves the gap to a byte offset inside the text.
func (self *fileViewBuffer) moveTo(offset int) {
	if len(self.before) <= offset {
		moved := self.after[self.afterStart : self.afterStart+offset-len(self.before)]
		self.beforeUnitCount += fileUnitCount(moved)
		self.before = append(self.before, moved...)
		self.afterStart += len(moved)
		return
	}
	moved := self.before[offset:]
	if self.afterStart < len(moved) {
		held := self.after[self.afterStart:]
		// twice what is held, so that the room is seldom made
		after := make([]byte, 2*(len(moved)+len(held)))
		self.afterStart = len(after) - len(held)
		copy(after[self.afterStart:], held)
		self.after = after
	}
	self.afterStart -= len(moved)
	copy(self.after[self.afterStart:], moved)
	self.beforeUnitCount -= fileUnitCount(moved)
	self.before = self.before[:offset]
}

// The byte offset of a place counted in UTF-16, false for one outside the text or
// inside a character. It is looked for from the gap.
func (self *fileViewBuffer) offsetOf(unit int) (int, bool) {
	if unit < 0 || self.unitCount < unit {
		return 0, false
	}
	at := self.beforeUnitCount
	offset := len(self.before)
	if unit < at {
		for unit < at {
			r, size := utf8.DecodeLastRune(self.before[:offset])
			at -= utf16.RuneLen(r)
			offset -= size
		}
		return offset, at == unit
	}
	for next := self.afterStart; at < unit; {
		r, size := utf8.DecodeRune(self.after[next:])
		at += utf16.RuneLen(r)
		offset += size
		next += size
	}
	return offset, at == unit
}

// Puts text in place of the bytes from start to end, and returns those. The gap
// is after it.
func (self *fileViewBuffer) replace(start int, end int, text string) string {
	self.moveTo(start)
	removed := string(self.after[self.afterStart : self.afterStart+end-start])
	self.afterStart += end - start
	self.before = append(self.before, text...)
	unitCount := fileCursor(text)
	self.beforeUnitCount += unitCount
	self.unitCount += unitCount - fileCursor(removed)
	self.whole = ""
	self.isWhole = false
	return removed
}
