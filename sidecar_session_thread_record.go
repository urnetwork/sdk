//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_record.go -- the rows of a run's record. An entry that an
// event told of makes the rows the event made, under the same keys, so a row that
// left the window and comes back is the one the person saw. What only events tell,
// such as a call's time or an answer's cost, is not in the record, and a row from
// before the thread opened is without it.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// An entry of the session, as its line has it.
type sidecarThreadEntry struct {
	Type         string                `json:"type"`
	Id           string                `json:"id"`
	ParentId     string                `json:"parentId"`
	Timestamp    string                `json:"timestamp"`
	Message      *sidecarThreadMessage `json:"message"`
	TokensBefore int64                 `json:"tokensBefore"`
	CustomType   string                `json:"customType"`
	Data         json.RawMessage       `json:"data"`
}

const (
	sidecarThreadEntryMessage    = "message"
	sidecarThreadEntryCompaction = "compaction"
	sidecarThreadEntryCustom     = "custom"

	sidecarThreadCustomReview      = "review"
	sidecarThreadCustomContextEdit = "ur-harness-context-edit"
	sidecarThreadContextEditWhole  = "compact"
)

// The bits of a place's sub that are within one entry. Above them is how many
// entries no event named are between it and the one whose place it has.
const sidecarThreadBandBitCount = 42

func (self *sidecarThreadSpanNode) role() string {
	if self.entry.Type != sidecarThreadEntryMessage || self.entry.Message == nil {
		return ""
	}
	return self.entry.Message.Role
}

// An answer that was only begun: the harness ran its calls early, and wrote it
// again whole after.
func (self *sidecarThreadSpanNode) isPending() bool {
	return self.role() == sidecarThreadRoleAssistant && self.entry.Message.StopReason == sidecarThreadStopPending
}

// Whether what comes after it, up to the next, is of it alone.
func (self *sidecarThreadSpanNode) isMessage() bool {
	return self.role() == sidecarThreadRoleUser || self.role() == sidecarThreadRoleAssistant && !self.isPending()
}

// How many of nodes, from the first, belong to a message before them.
func sidecarThreadWholeFrom(nodes []*sidecarThreadSpanNode) int {
	belongs := false
	for i, node := range nodes {
		if node.isMessage() {
			if belongs {
				return i
			}
			return 0
		}
		belongs = belongs || node.role() == sidecarThreadRoleToolResult || node.isPending()
	}
	if belongs {
		return len(nodes)
	}
	return 0
}

// Where the last message of nodes begins, their end for none.
func sidecarThreadLastMessage(nodes []*sidecarThreadSpanNode) int {
	for i := len(nodes) - 1; 0 <= i; i -= 1 {
		if nodes[i].isMessage() {
			return i
		}
	}
	return len(nodes)
}

// Decodes a node read and gives it its place: step is 1 as the record is read on,
// and -1 as it is read back.
func (self *sidecarThreadPageRead) spanNode(node *sidecarThreadNode, runId string, depth int, step int64) *sidecarThreadSpanNode {
	span := &sidecarThreadSpanNode{
		sidecarThreadNode: node,
		entry:             &sidecarThreadEntry{},
		runId:             runId,
		key:               "e" + node.entryId,
		order:             sidecarThreadOrder{depth: depth, place: int64(node.seq)},
	}
	if 0 < len(node.item) {
		sidecarThreadDecode(node.item, span.entry)
	}
	near := self.near
	self.near = nil
	itemId := span.entry.Id
	if depth != 0 || self.live.isRecord {
		return span
	}
	if itemId != "" {
		if place, inOrder, ok := self.pages.live.placeOf(itemId); ok {
			span.key = fmt.Sprintf("m%d", place)
			if inOrder {
				span.order = sidecarThreadOrder{isLive: true, place: place}
				near = &span.order
			} else {
				near = nil
			}
		} else if near != nil && itemId != self.live.beginItemId {
			span.order = sidecarThreadOrder{isLive: true, place: near.place,
				sub: (near.sub>>sidecarThreadBandBitCount + step) << sidecarThreadBandBitCount}
			near = &span.order
		}
		if itemId == self.live.beginItemId {
			near = nil
			if 0 < step {
				// from here on events named the entries
				near = &sidecarThreadOrder{isLive: true, place: self.live.beginPlace}
			}
		}
	} else if near != nil {
		span.order = sidecarThreadOrder{isLive: true, place: near.place,
			sub: (near.sub>>sidecarThreadBandBitCount + step) << sidecarThreadBandBitCount}
		near = &span.order
	}
	if near != nil {
		held := *near
		self.near = &held
	}
	return span
}

// A row of the entry, at sub within it.
func (self *sidecarThreadSpanNode) row(kind string, key string, sub int64) *SidecarThreadRow {
	row := &SidecarThreadRow{
		Key:        self.key + ":" + key,
		Kind:       kind,
		RunId:      self.runId,
		TimeMillis: self.timeMillis,
		order:      self.order,
		NotChecked: self.unchecked,
		node:       sidecarThreadNodeRef{runId: self.runId, itemId: self.entry.Id, seq: self.seq, entryId: self.entryId},
	}
	if self.gone == "" || self.gone == SidecarThreadGoneHidden {
		row.EntryIds = self.entryId
	}
	row.order.sub += sub
	return row
}

// The rows of nodes, oldest first. isNewer is whether what is before them was
// read already: then a result with no call here is of a row that has it.
func (self *sidecarThreadPageRead) rowsOf(nodes []*sidecarThreadSpanNode, isNewer bool) ([]*SidecarThreadRow, error) {
	var rows []*SidecarThreadRow
	callRows := map[string]*SidecarThreadRow{}
	pendingIds := map[string]bool{}
	for _, node := range nodes {
		if node.copied {
			continue
		}
		if node.gone != "" {
			row := node.row(SidecarThreadGone, sidecarThreadEntryKey, 0)
			row.Gone, row.goneDeviceId = node.gone, node.hiddenById
			rows = append(rows, row)
			continue
		}
		message := node.entry.Message
		switch {
		case node.isPending():
			pendingIds[node.entry.Id] = true
		case node.role() == sidecarThreadRoleUser:
			messageRows, err := self.textRows(node, SidecarThreadUser, 0, "/text")
			if err != nil {
				return nil, err
			}
			rows = append(rows, messageRows...)
		case node.role() == sidecarThreadRoleAssistant:
			clear(callRows)
			answerRows, err := self.answerRows(node, callRows)
			if err != nil {
				return nil, err
			}
			rows = append(rows, answerRows...)
		case node.role() == sidecarThreadRoleToolResult:
			row := callRows[message.ToolCallId]
			if row == nil {
				if isNewer || pendingIds[node.entry.ParentId] {
					continue
				}
				// its call cannot be read, and what it answered can
				row = node.row(SidecarThreadTool, sidecarThreadCallKey(message.ToolCallId), 0)
				row.Tool = sidecarThreadToolOf(message.ToolCallId, message.ToolName, message.CommandTool, nil)
				rows = append(rows, row)
			}
			if err := self.setResult(row, node); err != nil {
				return nil, err
			}
		case node.entry.Type == sidecarThreadEntryCompaction:
			row := node.row(SidecarThreadLine, sidecarThreadEntryKey, 0)
			row.Line = &SidecarThreadLineView{What: SidecarThreadLineCompacted, First: max(node.entry.TokensBefore, 0)}
			rows = append(rows, row)
		case node.entry.Type == sidecarThreadEntryCustom && node.entry.CustomType == sidecarThreadCustomContextEdit:
			edit := struct {
				Op string `json:"op"`
			}{}
			if sidecarThreadDecode(node.entry.Data, &edit) && edit.Op == sidecarThreadContextEditWhole {
				row := node.row(SidecarThreadLine, sidecarThreadEntryKey, 0)
				row.Line = &SidecarThreadLineView{What: SidecarThreadLineCompacted}
				rows = append(rows, row)
			}
		case node.entry.Type == sidecarThreadEntryCustom && node.entry.CustomType == sidecarThreadCustomReview:
			if review := sidecarThreadReviewOf(node.entry.Data); review != nil {
				row := node.row(SidecarThreadReview, sidecarThreadEntryKey, 0)
				row.Review = review
				rows = append(rows, row)
			}
		}
		// the rest is the model's, or the harness's own accounts
	}
	return rows, nil
}

// The rows of an answer: its text and its calls, which callRows takes by id.
func (self *sidecarThreadPageRead) answerRows(node *sidecarThreadSpanNode, callRows map[string]*SidecarThreadRow) ([]*SidecarThreadRow, error) {
	var rows []*SidecarThreadRow
	message := node.entry.Message
	for i, block := range sidecarThreadBlocksOf(message.Content) {
		switch kind := sidecarThreadBlockKind(block.Type); {
		case kind != "":
			member := "/text"
			if kind == SidecarThreadThinking {
				member = "/thinking"
			}
			blockRows, err := self.textRows(node, kind, i, member)
			if err != nil {
				return nil, err
			}
			rows = append(rows, blockRows...)
		case block.Type == sidecarThreadBlockToolCall && block.Id != "":
			row := node.row(SidecarThreadTool, sidecarThreadCallKey(block.Id), sidecarThreadSubOf(i, 0))
			row.Tool = sidecarThreadToolOf(block.Id, block.Name, "", block.Arguments)
			row.Tool.State = SidecarThreadToolStopped
			self.pages.live.stateOf(block.Id).applyTo(row, row.Tool)
			callRows[block.Id] = row
			rows = append(rows, row)
		}
	}
	if node.order.isLive {
		// a note says how it ended
		return rows, nil
	}
	what := ""
	switch message.StopReason {
	case sidecarThreadStopError:
		what = SidecarThreadLineFailed
	case sidecarThreadStopAborted:
		what = SidecarThreadLineAborted
	}
	if what != "" {
		row := node.row(SidecarThreadLine, "end", 1<<sidecarThreadBandBitCount-1)
		row.Line = &SidecarThreadLineView{What: what, Text: sidecarThreadWords(message.ErrorMessage)}
		if what == SidecarThreadLineFailed {
			row.Line.FailedId = sidecarThreadFailedId(message.ErrorMessage)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// The rows of a text: of a user's message, all its text blocks as one, and of an
// answer's block with its place.
func (self *sidecarThreadPageRead) textRows(node *sidecarThreadSpanNode, kind string, blockIndex int, member string) ([]*SidecarThreadRow, error) {
	message := node.entry.Message
	texts := strings.Builder{}
	gone := ""
	for i, block := range sidecarThreadBlocksOf(message.Content) {
		inline := block.Text
		switch {
		case kind == SidecarThreadUser && block.Type != sidecarThreadBlockText, kind != SidecarThreadUser && i != blockIndex:
			continue
		case kind == SidecarThreadThinking:
			inline = block.Thinking
		}
		text, textGone, err := self.wholeText(node, fmt.Sprintf("/message/content/%d%s", i, member), inline)
		if err != nil {
			return nil, err
		}
		texts.WriteString(text)
		gone = cmp.Or(gone, textGone)
	}
	if node.parts["/message/content"] != nil {
		text, textGone, err := self.wholeText(node, "/message/content", "")
		if err != nil {
			return nil, err
		}
		texts.WriteString(text)
		gone = textGone
	}
	whole := texts.String()
	if kind == SidecarThreadUser {
		whole = message.writtenText(whole)
	}
	pieces := sidecarThreadPieces(sidecarShownText(whole))
	if gone != "" {
		pieces = append(pieces, "")
	}
	var rows []*SidecarThreadRow
	for i, piece := range pieces {
		row := node.row(kind, sidecarThreadPieceKey(blockIndex, i), sidecarThreadSubOf(blockIndex, i))
		row.Continues = 0 < i
		row.TimeMillis = cmp.Or(message.Timestamp, node.timeMillis)
		if kind == SidecarThreadUser {
			message.setWriter(row)
		}
		row.text = sidecarTextOf(piece)
		if gone != "" && i == len(pieces)-1 {
			row.Gone = gone
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// A string of the item, inline or in a part, which is read whole: a message is
// what a model or a person wrote at once.
func (self *sidecarThreadPageRead) wholeText(node *sidecarThreadSpanNode, pointer string, inline string) (text string, gone string, err error) {
	part := node.parts[pointer]
	if part == nil {
		return inline, "", nil
	}
	if part.omitted {
		return "", SidecarThreadGoneExpired, nil
	}
	data := make([]byte, 0, part.byteCount)
	for at := int64(0); at < part.byteCount; {
		read, err := self.pages.part(self.ctx, node.sidecarThreadNode, node.runId, pointer, at, false, 0, self.localOnly)
		if err != nil {
			return "", "", err
		}
		if read.gone != "" || len(read.data) == 0 {
			self.noteAway(read.gone)
			return string(data), cmp.Or(read.gone, SidecarThreadGoneInvalid), nil
		}
		data = append(data, read.data...)
		at += read.taken()
	}
	return string(data), "", nil
}

func (self *sidecarThreadPageRead) noteAway(gone string) {
	if gone == SidecarThreadGoneAway {
		self.awayCount += 1
		self.facts.incomplete = true
	}
}

func (self *sidecarThreadPages) part(
	ctx context.Context, node *sidecarThreadNode, runId string, pointer string, offset int64, fromEnd bool, byteCount int, localOnly bool,
) (*sidecarThreadPart, error) {
	return self.source.part(ctx, &sidecarThreadPartRequest{
		runId:     runId,
		seq:       node.partsSeq,
		entryId:   node.partsEntryId,
		pointer:   pointer,
		offset:    offset,
		fromEnd:   fromEnd,
		byteCount: byteCount,
		localOnly: localOnly,
	})
}

// Sets what a call answered in its row.
func (self *sidecarThreadPageRead) setResult(row *SidecarThreadRow, node *sidecarThreadSpanNode) error {
	message := node.entry.Message
	tool := row.Tool
	tool.State = SidecarThreadToolDone
	if message.IsError {
		tool.State = SidecarThreadToolFailed
	}
	if name := sidecarThreadWords(message.CommandTool); tool.Name == sidecarThreadCommandTool && strings.TrimSpace(name) != "" {
		tool.Name = name
	}
	row.Untrusted = node.untrusted
	row.TimeMillis = cmp.Or(message.Timestamp, node.timeMillis)
	row.output = sidecarThreadNodeRef{runId: node.runId, itemId: node.entry.Id, seq: node.seq, entryId: node.entryId}
	if row.EntryIds != "" && node.entryId != "" && node.entryId != row.EntryIds {
		// what it was called with and what it answered are two entries
		row.EntryIds += "," + node.entryId
	}
	tool.CanReadOutput = true

	texts := sidecarThreadOutputTexts(node.sidecarThreadNode, message)
	inline := strings.Builder{}
	byteCount := int64(0)
	apart := false
	for _, text := range texts {
		byteCount += text.byteCount
		apart = apart || text.isPart
		inline.WriteString(text.inline)
	}
	if !apart {
		sidecarThreadSetOutput(row, tool, sidecarShownText(inline.String()))
		if !node.untrusted {
			sidecarThreadSetRefusal(tool, inline.String())
		}
	} else {
		tail, err := self.outputEnd(node, texts)
		if err != nil {
			return err
		}
		sidecarThreadSetOutput(row, tool, sidecarShownText(tail))
		// the lines before the end were not read
		tool.OmittedLineCount = -1
		tool.OutputByteCount = byteCount
	}
	sidecarThreadSetDetails(tool, node.runId, message.Details)
	self.pages.live.mails.setMail(row, message.ToolName, message.CommandTool, message.Details)
	if part := node.parts["/message/details/diff"]; part != nil && !part.omitted && tool.Diff == nil {
		diff, _, err := self.wholeText(node, "/message/details/diff", "")
		if err != nil {
			return err
		}
		tool.Diff = sidecarThreadDiffOf(sidecarShownText(diff))
	}
	self.pages.live.stateOf(tool.CallId).applyTo(row, tool)
	return nil
}

// One text of a tool's output.
type sidecarThreadOutputText struct {
	pointer string
	inline  string
	// in a part, of byteCount bytes
	isPart    bool
	omitted   bool
	byteCount int64
}

func sidecarThreadOutputTexts(node *sidecarThreadNode, message *sidecarThreadMessage) []*sidecarThreadOutputText {
	var texts []*sidecarThreadOutputText
	add := func(pointer string, inline string) {
		text := &sidecarThreadOutputText{pointer: pointer, inline: inline, byteCount: int64(len(inline))}
		if part := node.parts[pointer]; part != nil {
			text.isPart, text.omitted, text.byteCount = true, part.omitted, part.byteCount
		}
		texts = append(texts, text)
	}
	for i, block := range sidecarThreadBlocksOf(message.Content) {
		if block.Type == sidecarThreadBlockText {
			add(fmt.Sprintf("/message/content/%d/text", i), block.Text)
		}
	}
	if node.parts["/message/content"] != nil {
		add("/message/content", "")
	}
	return texts
}

// The end of an output, which is at least what a row shows of it.
func (self *sidecarThreadPageRead) outputEnd(node *sidecarThreadSpanNode, texts []*sidecarThreadOutputText) (string, error) {
	end := ""
	for i := len(texts) - 1; 0 <= i && len(end) < 2*sidecarThreadOutputByteCount; i -= 1 {
		text := texts[i]
		if !text.isPart {
			end = text.inline + end
			continue
		}
		if text.omitted {
			break
		}
		read, err := self.pages.part(self.ctx, node.sidecarThreadNode, node.runId, text.pointer, 0, true, 2*sidecarThreadOutputByteCount, self.localOnly)
		if err != nil {
			return "", err
		}
		if read.gone != "" {
			self.noteAway(read.gone)
			break
		}
		end = sidecarThreadWholeText(read.data) + end
		if read.taken() < text.byteCount {
			break
		}
	}
	return end, nil
}

// The text of a range of bytes, without the halves of characters at its ends.
func sidecarThreadWholeText(data []byte) string {
	start := 0
	for start < min(len(data), utf8.UTFMax-1) && !utf8.RuneStart(data[start]) {
		start += 1
	}
	return string(data[start : start+sidecarTextWholeByteCount(string(data[start:]))])
}

// A range of a tool's whole output.
type sidecarThreadOutputRange struct {
	text string
	// where it begins, and where the next one does
	offset     int64
	nextOffset int64
	byteCount  int64
	// a SidecarThreadGone* reason for one that cannot be read, else ""
	gone string
}

// Reads the output that ref's entry holds, from a byte on.
func (self *sidecarThreadPages) readOutput(ctx context.Context, ref sidecarThreadNodeRef, offset int64) (*sidecarThreadOutputRange, error) {
	page, err := self.source.page(ctx, &sidecarThreadRecordRequest{
		runId:     ref.runId,
		seq:       ref.seq,
		entryId:   ref.entryId,
		itemId:    ref.itemId,
		inclusive: true,
		newer:     true,
		nodeCount: 1,
		byteCount: self.settings.RecordByteCount,
	})
	if err != nil {
		return nil, err
	}
	read := &sidecarThreadOutputRange{offset: offset, nextOffset: offset}
	entry := &sidecarThreadEntry{}
	if len(page.nodes) == 0 {
		read.gone = SidecarThreadGoneAway
		return read, nil
	}
	node := page.nodes[0]
	if node.gone != "" || !sidecarThreadDecode(node.item, entry) || entry.Message == nil || entry.Message.Role != sidecarThreadRoleToolResult {
		read.gone = cmp.Or(node.gone, SidecarThreadGoneInvalid)
		return read, nil
	}
	start := int64(0)
	for _, text := range sidecarThreadOutputTexts(node, entry.Message) {
		at := offset - start
		start += text.byteCount
		if at < 0 || text.byteCount <= at || read.nextOffset != offset {
			continue
		}
		data, taken := []byte(text.inline), int64(0)
		switch {
		case text.omitted:
			read.gone = SidecarThreadGoneExpired
			continue
		case text.isPart:
			part, err := self.part(ctx, node, ref.runId, text.pointer, at, false, self.settings.OutputByteCount, false)
			if err != nil {
				return nil, err
			}
			if data = part.data; part.gone != "" {
				read.gone = part.gone
				continue
			}
			taken = part.taken()
		default:
			data = data[at:min(int64(len(data)), at+int64(self.settings.OutputByteCount))]
			taken = int64(len(data))
		}
		whole := sidecarTextWholeByteCount(string(data))
		if whole == 0 {
			// not text at all, so it is passed over
			whole = len(data)
		}
		read.text = sidecarShownText(string(data[:whole]))
		read.nextOffset = offset + taken - int64(len(data)-whole)
	}
	read.byteCount = start
	return read, nil
}
