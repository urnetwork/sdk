//go:build !ios_extension

package sdk

// sidecar_view_text.go -- text that grows while it is shown, such as a model's
// answer. A value is immutable and shows a length of blocks it shares with the
// values before and after it, so adding to it copies the added part alone, and
// what an app has not seen yet is read out without the rest.

import (
	"strings"
	"unicode/utf8"
)

// The sizes of a text's blocks: a new block takes what is added and at least
// the text's size again, between these two. They fit the allocator and tune
// nothing a person sees: small, so a short text holds little, and bounded, so a
// long one leaves no more than one block unused.
const (
	sidecarTextBlockMinByteCount = 256
	sidecarTextBlockMaxByteCount = 16 * 1024
)

// What the values of one growing text share, for the goroutine that adds to it.
type sidecarTextTail struct {
	// the length of the value that was added to last
	byteCount int
}

// A text as it was at one length. The zero value is the empty text. A value is
// read from any goroutine; the values of one text are added to on one.
type sidecarText struct {
	byteCount int
	// the bytes, of which the first byteCount are this value's: a block has its
	// full length from the start, and a later value writes past byteCount only
	blocks [][]byte
	tail   *sidecarTextTail
	// the start of a character whose other bytes have not come
	partial string
}

func sidecarTextOf(text string) sidecarText {
	return sidecarText{}.appended(text)
}

// The text with more at its end. A character cut between two adds is held back
// until its other bytes come.
func (self sidecarText) appended(text string) sidecarText {
	if self.partial != "" {
		text = self.partial + text
	}
	wholeByteCount := sidecarTextWholeByteCount(text)
	self.partial = ""
	if wholeByteCount < len(text) {
		// a part of a string, an empty one too, keeps all of it in memory
		self.partial = strings.Clone(text[wholeByteCount:])
	}
	text = text[:wholeByteCount]
	if text == "" {
		return self
	}
	if self.tail == nil || self.tail.byteCount != self.byteCount {
		// another value was already added to here, so this one goes on in a copy
		self.tail = &sidecarTextTail{}
		if 0 < self.byteCount {
			self.blocks = [][]byte{self.bytesFrom(0)}
		} else {
			self.blocks = nil
		}
	}
	free := -self.byteCount
	for _, block := range self.blocks {
		free += len(block)
	}
	if 0 < free {
		block := self.blocks[len(self.blocks)-1]
		n := copy(block[len(block)-free:], text)
		self.byteCount += n
		text = text[n:]
	}
	if 0 < len(text) {
		blockByteCount := 0
		if 0 < self.byteCount {
			// a text that came whole took no more than it needed
			blockByteCount = min(max(self.byteCount, sidecarTextBlockMinByteCount), sidecarTextBlockMaxByteCount)
		}
		block := make([]byte, max(len(text), blockByteCount))
		copy(block, text)
		self.blocks = append(self.blocks, block)
		self.byteCount += len(text)
	}
	self.tail.byteCount = self.byteCount
	return self
}

// How much of text ends at a whole character. Bytes that begin none are taken
// as they are.
func sidecarTextWholeByteCount(text string) int {
	for i := len(text) - 1; 0 <= i && len(text)-i < utf8.UTFMax; i -= 1 {
		if utf8.RuneStart(text[i]) {
			if utf8.FullRuneInString(text[i:]) {
				return len(text)
			}
			return i
		}
	}
	return len(text)
}

// The bytes from start on, copied; nil for none.
func (self *sidecarText) bytesFrom(start int) []byte {
	if self.byteCount <= start {
		return nil
	}
	copied := make([]byte, 0, self.byteCount-start)
	blockStart := 0
	for _, block := range self.blocks {
		blockEnd := min(blockStart+len(block), self.byteCount)
		if start < blockEnd {
			copied = append(copied, block[max(start, blockStart)-blockStart:blockEnd-blockStart]...)
		}
		blockStart += len(block)
		if self.byteCount <= blockStart {
			break
		}
	}
	return copied
}

// The text from byte start on; all of it from 0.
func (self *sidecarText) from(start int) string {
	return string(self.bytesFrom(start))
}

// The bytes come so far, with those of a character that is not whole yet.
func (self *sidecarText) end() int {
	return self.byteCount + len(self.partial)
}

// Whether this is before with more at its end, or before itself, as is known
// without reading either.
func (self *sidecarText) extends(before *sidecarText) bool {
	return before.byteCount == 0 || self.tail == before.tail && before.byteCount <= self.byteCount
}

// This text as before with the rest added, when it begins with before: for a
// source that hands the whole text again. It compares the two.
func (self sidecarText) following(before *sidecarText) sidecarText {
	if before.byteCount == 0 || self.extends(before) || self.byteCount < before.byteCount {
		return self
	}
	text := self.from(0)
	if text[:before.byteCount] != before.from(0) {
		return self
	}
	following := *before
	following.partial = ""
	return following.appended(text[before.byteCount:] + self.partial)
}

// What changed in the streamed text of one row since the version the app
// holds. The app keeps the texts by their row's key, beside the rows.
type SidecarTextEdit struct {
	// the row
	Key string `json:"key"`
	// Text goes at the end of what is held; else it replaces it
	Append bool `json:"append"`
	// the row left the window: forget its text
	Drop bool   `json:"drop"`
	Text string `json:"text"`
}

type SidecarTextEditList struct {
	exportedList[*SidecarTextEdit]
}

func NewSidecarTextEditList() *SidecarTextEditList {
	return &SidecarTextEditList{
		exportedList: *newExportedList[*SidecarTextEdit](),
	}
}

// The edits that take the texts an app holds, those of the rows of held, to the
// ones of now; every text whole when held is nil. R is a sidecarTextRow.
func sidecarTextEditsOf[R any](now *sidecarSharedWindow[R], held *sidecarSharedWindow[R]) *SidecarTextEditList {
	edits := NewSidecarTextEditList()
	var heldRows []R
	if held != nil {
		heldRows = held.rows
	}
	// the two go mostly in step, so a row is looked for after the last one found
	heldNext := 0
	for _, row := range now.rows {
		if heldNext < len(heldRows) && any(heldRows[heldNext]) == any(row) {
			heldNext += 1
			continue
		}
		key := sidecarRowKey(row)
		text := sidecarRowText(row)
		var heldText sidecarText
		if i := sidecarRowIndex(heldRows, key); 0 <= i {
			heldNext = i + 1
			heldText = *sidecarRowText(heldRows[i])
		}
		if !text.extends(&heldText) {
			edits.Add(&SidecarTextEdit{Key: key, Text: text.from(0)})
		} else if heldText.byteCount < text.byteCount {
			edits.Add(&SidecarTextEdit{Key: key, Append: 0 < heldText.byteCount, Text: text.from(heldText.byteCount)})
		}
	}
	nowNext := 0
	for _, row := range heldRows {
		if nowNext < len(now.rows) && any(now.rows[nowNext]) == any(row) {
			nowNext += 1
			continue
		}
		key := sidecarRowKey(row)
		if i := sidecarRowIndex(now.rows, key); 0 <= i {
			nowNext = i + 1
		} else if 0 < sidecarRowText(row).byteCount {
			edits.Add(&SidecarTextEdit{Key: key, Drop: true})
		}
	}
	return edits
}
