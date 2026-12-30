//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_harness_test.go -- the run that the thread's tests read:
// an agent that writes its events and its record as the core does, each message in
// both, with what is only in one of them where a test wants it; and an app that
// follows the thread.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarTestThreadAgentId = "6f1d3c2a-8b4e-4f7a-9c1d-2e3f4a5b6c7d"
	sidecarTestThreadRunId   = "0a9b8c7d-6e5f-4a3b-8c2d-1e0f9a8b7c6d"
	sidecarTestThreadOldRun  = "1b2c3d4e-5f60-4718-8a9b-0c1d2e3f4a5b"
)

var errSidecarTestThreadOffline = &sidecarReadError{offline: true}

type sidecarTestJsonObject = map[string]any

// A run and its agent. Safe for concurrent use. The script's methods are for the
// test's goroutine.
type sidecarTestThread struct {
	t *testing.T

	lock sync.Mutex
	// each run's entries, oldest first, and the run that it continues
	runNodes map[string][]*sidecarThreadNode
	runEnds  map[string]sidecarThreadRunEnd
	// the long texts kept out of the items, by entry and pointer
	partTexts map[string]string
	// entries whose text is with evs alone
	awayEntryIds map[string]bool
	unsynced     bool
	// the run was recorded elsewhere since this device last read the vault: a page of
	// what is here refuses it, and a read with the network brings it
	unheard bool
	offline bool
	// a daemon from an earlier version
	noRecord bool
	// the agent is not here
	noAgent bool
	err     error

	events [][]byte
	// events up to here are held no longer
	goneCount int
	start     sidecarThreadStart
	standing  [][]byte
	closed    bool
	told      chan struct{}

	openCount     int
	heldCount     int
	pageCount     int
	nodeCount     int
	partByteCount int
	onlineCount   int

	itemCount int
	callCount int
	leafId    string
	// every text of the thread as it should be read, oldest first
	texts []string
	// what a range of a part is shown as, nil for as it is
	shownPart func(data string) string
}

func newSidecarTestThread(t *testing.T) *sidecarTestThread {
	return &sidecarTestThread{
		t:            t,
		runNodes:     map[string][]*sidecarThreadNode{},
		runEnds:      map[string]sidecarThreadRunEnd{},
		partTexts:    map[string]string{},
		awayEntryIds: map[string]bool{},
		start:        sidecarThreadStart{agentId: sidecarTestThreadAgentId, runId: sidecarTestThreadRunId},
		told:         make(chan struct{}),
	}
}

func (self *sidecarTestThread) set(change func(thread *sidecarTestThread)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *sidecarTestThread) open(ctx context.Context, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.openCount += 1
	if self.err != nil {
		return nil, nil, self.err
	}
	if agentId == "" || self.noAgent {
		return &sidecarThreadStart{runId: cmp.Or(runId, self.start.runId), isRecord: true}, nil, nil
	}
	self.heldCount += 1
	start := self.start
	start.noRecord = self.noRecord
	for _, encoded := range self.standing {
		start.standing = append(start.standing, sidecarThreadEventOf(encoded))
	}
	return &start, sync.OnceFunc(func() { self.set(func(thread *sidecarTestThread) { thread.heldCount -= 1 }) }), nil
}

func (self *sidecarTestThread) read(after uint64) (events *sidecarThreadEvents, told chan struct{}, err error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	events = &sidecarThreadEvents{next: after}
	switch {
	case self.err != nil:
		return nil, nil, self.err
	case self.noAgent && self.heldCount == 0:
		return nil, nil, errors.New("no such agent")
	case int(after) < self.goneCount:
		events.gap = true
		return events, nil, nil
	case int(after) == len(self.events):
		events.closed = self.closed
		return events, self.told, nil
	}
	for _, encoded := range self.events[after:] {
		if event := sidecarThreadEventOf(encoded); event != nil {
			events.events = append(events.events, event)
		}
	}
	events.next = uint64(len(self.events))
	events.closed = self.closed
	return events, nil, nil
}

func (self *sidecarTestThread) readEvents(ctx context.Context, after uint64, wait bool) (*sidecarThreadEvents, error) {
	for {
		events, told, err := self.read(after)
		if err != nil || told == nil || events.closed || !wait {
			return events, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-told:
		}
	}
}

// The thread as a source.
type sidecarTestThreadSource struct {
	*sidecarTestThread
}

func (self sidecarTestThreadSource) events(ctx context.Context, agentId string, after uint64, wait bool) (*sidecarThreadEvents, error) {
	return self.readEvents(ctx, after, wait)
}

func (self *sidecarTestThread) page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.pageCount += 1
	if self.noRecord {
		return nil, errSidecarThreadUnavailable
	}
	if !request.localOnly {
		self.onlineCount += 1
		if self.offline {
			return nil, errSidecarTestThreadOffline
		}
		self.unheard = false
	}
	if self.unheard {
		return nil, fmt.Errorf("%w: %s", sidecar.ErrSessionRunUnknown, request.runId)
	}
	nodes := self.runNodes[request.runId]
	at := len(nodes)
	if request.newer {
		at = -1
	}
	if request.seq != 0 || request.nodeId != "" || request.itemId != "" {
		at = slices.IndexFunc(nodes, func(node *sidecarThreadNode) bool {
			return request.seq != 0 && node.seq == request.seq && node.entryId == request.entryId ||
				request.nodeId != "" && node.nodeId == request.nodeId ||
				request.itemId != "" && strings.Contains(string(node.item), `"id":"`+request.itemId+`"`)
		})
		if at < 0 {
			return nil, fmt.Errorf("no such place in the run: %+v", *request)
		}
	} else {
		request.inclusive = false
	}
	first, last := at+1, min(at+request.nodeCount, len(nodes)-1)
	if request.newer && request.inclusive {
		first, last = at, min(at+request.nodeCount-1, len(nodes)-1)
	} else if !request.newer {
		if !request.inclusive {
			at -= 1
		}
		first, last = max(at-request.nodeCount+1, 0), at
	}
	page := &sidecarThreadRecordPage{unsynced: self.unsynced && request.localOnly}
	for _, node := range nodes[first : last+1] {
		read := *node
		if self.awayEntryIds[node.entryId] && request.localOnly {
			read.item, read.gone = nil, SidecarThreadGoneAway
			page.awayCount += 1
		}
		page.nodes = append(page.nodes, &read)
	}
	self.nodeCount += len(page.nodes)
	page.hasOlder, page.hasNewer = 0 < first, last < len(nodes)-1
	if end, ok := self.runEnds[request.runId]; ok && !page.hasOlder {
		page.parentRunId, page.parentNodeId = end.runId, end.nodeId
	}
	return page, nil
}

func (self *sidecarTestThread) part(ctx context.Context, request *sidecarThreadPartRequest) (*sidecarThreadPart, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	text, ok := self.partTexts[request.entryId+request.pointer]
	if !ok {
		return nil, fmt.Errorf("no such part: %+v", *request)
	}
	byteCount := request.byteCount
	if byteCount == 0 {
		byteCount = 1024 * 1024
	}
	offset := min(int(request.offset), len(text))
	if request.fromEnd {
		offset = max(len(text)-byteCount, 0)
	}
	data := []byte(text[offset:min(offset+byteCount, len(text))])
	self.partByteCount += len(data)
	if self.shownPart != nil {
		return &sidecarThreadPart{data: []byte(self.shownPart(string(data))), byteCount: int64(len(data))}, nil
	}
	return &sidecarThreadPart{data: data}, nil
}

func (self *sidecarTestThread) json(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		self.t.Fatal(err)
	}
	return encoded
}

// Tells events, each a JSON object or its text.
func (self *sidecarTestThread) emit(events ...any) {
	self.lock.Lock()
	defer self.lock.Unlock()
	for _, event := range events {
		encoded, ok := event.(string)
		if !ok {
			encoded = string(self.json(event))
		}
		self.events = append(self.events, []byte(encoded))
	}
	close(self.told)
	self.told = make(chan struct{})
}

func (self *sidecarTestThread) nextItemId() string {
	self.itemCount += 1
	return fmt.Sprintf("%08x", self.itemCount)
}

// Writes an entry in the run's record and answers its id. A string of a message's
// text longer than partByteCount goes into a part.
func (self *sidecarTestThread) record(entry sidecarTestJsonObject) string {
	return self.recordIn(sidecarTestThreadRunId, entry, 0)
}

func (self *sidecarTestThread) recordIn(runId string, entry sidecarTestJsonObject, partByteCount int) string {
	itemId := self.nextItemId()
	entry["id"] = itemId
	node := &sidecarThreadNode{
		seq:        uint64(len(self.runNodes[runId])*3 + 1),
		entryId:    "entry-" + itemId,
		nodeId:     "node-" + itemId,
		timeMillis: int64(self.itemCount) * 1000,
		parts:      map[string]*sidecarThreadNodePart{},
	}
	node.partsSeq, node.partsEntryId = node.seq, node.entryId
	if message, ok := entry["message"].(sidecarTestJsonObject); ok && 0 < partByteCount {
		kept := sidecarTestJsonObject{}
		for name, value := range message {
			kept[name] = value
		}
		blocks := []sidecarTestJsonObject{}
		for i, block := range message["content"].([]sidecarTestJsonObject) {
			text, _ := block["text"].(string)
			if len(text) <= partByteCount {
				blocks = append(blocks, block)
				continue
			}
			pointer := fmt.Sprintf("/message/content/%d/text", i)
			node.parts[pointer] = &sidecarThreadNodePart{byteCount: int64(len(text))}
			self.partTexts[node.entryId+pointer] = text
			blocks = append(blocks, sidecarTestJsonObject{"type": "text",
				"text": sidecarTestJsonObject{"pointer": pointer, "sha256": "00", "size": len(text)}})
		}
		kept["content"] = blocks
		entry["message"] = kept
	}
	node.item = self.json(entry)
	self.lock.Lock()
	defer self.lock.Unlock()
	self.runNodes[runId] = append(self.runNodes[runId], node)
	if runId == sidecarTestThreadRunId {
		self.leafId = itemId
	}
	return itemId
}

func sidecarTestTextBlock(text string) sidecarTestJsonObject {
	return sidecarTestJsonObject{"type": "text", "text": text}
}

func sidecarTestUserMessage(text string) sidecarTestJsonObject {
	return sidecarTestJsonObject{"role": "user", "content": []sidecarTestJsonObject{sidecarTestTextBlock(text)}, "personMessage": true, "timestamp": 1}
}

func sidecarTestMessageEntry(message sidecarTestJsonObject) sidecarTestJsonObject {
	return sidecarTestJsonObject{"type": "message", "message": message}
}

// A turn starts: a thread that opens from here on begins at it.
func (self *sidecarTestThread) turn() {
	self.set(func(thread *sidecarTestThread) {
		thread.start.after = uint64(len(thread.events))
		thread.start.leafItemId = thread.leafId
		thread.start.running = true
	})
	self.emit(sidecarTestJsonObject{"type": "turn_start"})
}

// The run stops.
func (self *sidecarTestThread) settle() {
	self.emit(sidecarTestJsonObject{"type": "agent_settled"})
	self.set(func(thread *sidecarTestThread) {
		thread.start.after = uint64(len(thread.events))
		thread.start.leafItemId = thread.leafId
		thread.start.running = false
	})
}

// The person writes.
func (self *sidecarTestThread) say(text string) {
	message := sidecarTestUserMessage(text)
	itemId := self.record(sidecarTestMessageEntry(message))
	self.emit(sidecarTestJsonObject{"type": "message_start", "message": message},
		sidecarTestJsonObject{"type": "message_end", "message": message, "entry": itemId})
	self.texts = append(self.texts, "user "+text)
}

func (self *sidecarTestThread) begin() {
	self.emit(sidecarTestJsonObject{"type": "message_start", "message": sidecarTestJsonObject{"role": "assistant", "content": []any{}}})
}

func (self *sidecarTestThread) write(text string) {
	self.emit(sidecarTestDelta(0, "text_delta", text))
}

func sidecarTestDelta(blockIndex int, kind string, text string) sidecarTestJsonObject {
	return sidecarTestJsonObject{"type": "message_update",
		"assistantMessageEvent": sidecarTestJsonObject{"type": kind, "contentIndex": blockIndex, "delta": text}}
}

// The answer ends, with calls of the tool read after its text.
func (self *sidecarTestThread) finish(text string, callIds ...string) {
	content := []sidecarTestJsonObject{sidecarTestTextBlock(text)}
	for _, callId := range callIds {
		content = append(content, sidecarTestJsonObject{"type": "toolCall", "id": callId, "name": "read", "arguments": sidecarTestJsonObject{"path": callId + ".go"}})
	}
	message := sidecarTestJsonObject{"role": "assistant", "content": content, "model": "model-a", "stopReason": "stop", "timestamp": 2}
	itemId := self.record(sidecarTestMessageEntry(message))
	self.emit(sidecarTestJsonObject{"type": "message_end", "message": message, "entry": itemId})
	self.texts = append(self.texts, "answer "+text)
	for _, callId := range callIds {
		self.texts = append(self.texts, "tool "+callId)
	}
}

// A call runs and answers.
func (self *sidecarTestThread) call(callId string, output string) {
	self.emit(sidecarTestJsonObject{"type": "tool_execution_start", "toolCallId": callId, "toolName": "read", "args": sidecarTestJsonObject{"path": callId + ".go"}})
	self.emit(sidecarTestJsonObject{"type": "tool_execution_end", "toolCallId": callId, "toolName": "read",
		"result": sidecarTestJsonObject{"content": []sidecarTestJsonObject{sidecarTestTextBlock(output)}}, "durationMs": 12})
	self.result(callId, output, 0)
}

func (self *sidecarTestThread) result(callId string, output string, partByteCount int) {
	message := sidecarTestJsonObject{"role": "toolResult", "toolCallId": callId, "toolName": "read",
		"content": []sidecarTestJsonObject{sidecarTestTextBlock(output)}, "timestamp": 3}
	itemId := self.recordIn(sidecarTestThreadRunId, sidecarTestMessageEntry(message), partByteCount)
	self.emit(sidecarTestJsonObject{"type": "message_start", "message": message},
		sidecarTestJsonObject{"type": "message_end", "message": message, "entry": itemId})
}

// One whole turn, with calls after the answer when callCount is more than none.
func (self *sidecarTestThread) exchange(i int, callCount int) {
	self.turn()
	self.say(fmt.Sprintf("question %d", i))
	answer := fmt.Sprintf("answer %d, in two parts", i)
	self.begin()
	self.write(answer[:len(answer)/2])
	self.write(answer[len(answer)/2:])
	callIds := []string{}
	for range callCount {
		self.callCount += 1
		callIds = append(callIds, fmt.Sprintf("call%d", self.callCount))
	}
	self.finish(answer, callIds...)
	self.emit(sidecarTestJsonObject{"type": "usage", "model": "model-a", "chargeNanoUsd": 10, "runNanoUsd": 10 * (i + 1)})
	for _, callId := range callIds {
		self.call(callId, "output of "+callId)
	}
}

// Writes count entries in the record alone, as a run that went on before the
// thread opened: a question, an answer with a call, and the call's result.
func (self *sidecarTestThread) before(runId string, count int) {
	for i := range count {
		switch i % 3 {
		case 0:
			text := fmt.Sprintf("old question %d", i)
			self.recordIn(runId, sidecarTestMessageEntry(sidecarTestUserMessage(text)), 0)
			self.texts = append(self.texts, "user "+text)
		case 1:
			self.callCount += 1
			callId := fmt.Sprintf("call%d", self.callCount)
			text := fmt.Sprintf("old answer %d", i)
			self.recordIn(runId, sidecarTestMessageEntry(sidecarTestJsonObject{"role": "assistant", "content": []sidecarTestJsonObject{
				sidecarTestTextBlock(text), {"type": "toolCall", "id": callId, "name": "read", "arguments": sidecarTestJsonObject{"path": "a.go"}},
			}, "stopReason": "toolUse"}), 0)
			self.texts = append(self.texts, "answer "+text, "tool "+callId)
		case 2:
			self.recordIn(runId, sidecarTestMessageEntry(sidecarTestJsonObject{"role": "toolResult", "toolName": "read",
				"toolCallId": fmt.Sprintf("call%d", self.callCount), "content": []sidecarTestJsonObject{sidecarTestTextBlock("old output")}}), 0)
		}
	}
	if runId == sidecarTestThreadRunId {
		self.start.leafItemId = self.leafId
	}
}

// An app that shows the thread.
type sidecarTestThreadApp struct {
	*SidecarSessionThreadViewController
	app    *sidecarTestApp[SidecarThreadSnapshot]
	holder *sidecarTestHolder[SidecarThreadRow]
}

func newSidecarTestThreadApp(t *testing.T, ownerCtx context.Context, thread *sidecarTestThread, change func(settings *sidecarThreadSettings, listSettings *sidecarListSettings)) *sidecarTestThreadApp {
	settings, listSettings := defaultSidecarThreadSettings(), defaultSidecarThreadListSettings()
	if change != nil {
		change(settings, listSettings)
	}
	view := newSidecarSessionThreadViewController(ownerCtx, sidecarTestThreadSource{thread}, sidecarTestThreadAgentId, "", settings,
		defaultSidecarViewSettings(), listSettings, nil)
	return newSidecarTestThreadAppOf(t, view)
}

func newSidecarTestThreadAppOf(t *testing.T, view *SidecarSessionThreadViewController) *sidecarTestThreadApp {
	self := &sidecarTestThreadApp{SidecarSessionThreadViewController: view, holder: &sidecarTestHolder[SidecarThreadRow]{}}
	self.app = &sidecarTestApp[SidecarThreadSnapshot]{
		t:         t,
		since:     view.GetSnapshotSince,
		versionOf: func(snapshot *SidecarThreadSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarThreadSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), snapshot.Texts)
			keys := map[string]bool{}
			for i, row := range self.holder.rows {
				if keys[row.Key] {
					t.Errorf("row %s is shown twice", row.Key)
				}
				keys[row.Key] = true
				if 0 < i && 0 <= compareSidecarThreadRows(self.holder.rows[i-1], row) {
					t.Errorf("row %s comes before %s", self.holder.rows[i-1].Key, row.Key)
				}
			}
		},
		keepNone: true,
	}
	view.AddListener(self)
	return self
}

func (self *sidecarTestThreadApp) ThreadChanged() {
	self.app.changed()
}

// What a row says, in a line.
func sidecarTestThreadLine(row *SidecarThreadRow, text string) string {
	if row.Gone != "" {
		text += "<" + row.Gone + ">"
	}
	switch {
	case row.Tool != nil:
		return strings.TrimSpace(fmt.Sprintf("tool %s", row.Tool.CallId))
	case row.Status != nil:
		return fmt.Sprintf("status %s %s %d %d", row.Status.Model, row.Status.Label, row.Status.NanoUsd, row.Status.RunNanoUsd)
	case row.Approval != nil:
		return fmt.Sprintf("approval %s %s", row.Approval.ApprovalId, row.Approval.State)
	case row.Request != nil:
		return fmt.Sprintf("request %s %t", row.Request.RequestId, row.Request.Closed)
	case row.Line != nil:
		return strings.TrimSpace(fmt.Sprintf("line %s %s", row.Line.What, row.Line.Text))
	case row.Plan != nil:
		return fmt.Sprintf("plan %d", row.Plan.Revision)
	case row.Review != nil:
		return fmt.Sprintf("review %t", row.Review.Passed)
	case row.Result != nil:
		return "result " + row.Result.Check
	}
	return row.Kind + " " + text
}

// What the app shows, a line for each row, or with kinds for those alone.
func (self *sidecarTestThreadApp) lines(kinds ...string) []string {
	lines := []string{}
	for _, row := range self.holder.rows {
		if len(kinds) == 0 || slices.Contains(kinds, row.Kind) {
			lines = append(lines, sidecarTestThreadLine(row, self.holder.texts[row.Key]))
		}
	}
	return lines
}

// The messages and calls the app shows.
func (self *sidecarTestThreadApp) messages() []string {
	return self.lines(SidecarThreadUser, SidecarThreadAnswer, SidecarThreadThinking, SidecarThreadTool, SidecarThreadGone)
}

// Scrolls back to the first row, and answers every message and call on the way,
// with the key of each.
func (self *sidecarTestThreadApp) scrollBack(t *testing.T) (lines []string, keys []string) {
	t.Helper()
	lines, keys = nil, nil
	seen := map[string]bool{}
	for {
		sidecarViewSettle()
		at := 0
		for _, row := range self.holder.rows {
			if seen[row.Key] {
				continue
			}
			seen[row.Key] = true
			if row.Status == nil && row.Line == nil {
				lines = slices.Insert(lines, at, sidecarTestThreadLine(row, self.holder.texts[row.Key]))
				keys = slices.Insert(keys, at, row.Key)
				at += 1
			}
		}
		snapshot := self.GetSnapshot()
		if snapshot.List.Older == SidecarListFailed {
			t.Fatalf("the older rows could not be read")
		}
		if !snapshot.List.HasOlder {
			return lines, keys
		}
		self.LoadOlder()
	}
}

func checkSidecarTestLines(t *testing.T, what string, lines []string, want []string) {
	t.Helper()
	if slices.Equal(lines, want) {
		return
	}
	at := 0
	for at < len(lines) && at < len(want) && lines[at] == want[at] {
		at += 1
	}
	line := func(lines []string) string {
		if at < len(lines) {
			return lines[at]
		}
		return "nothing"
	}
	t.Fatalf("%s: %d lines and not %d, from line %d: %.200q and not %.200q", what, len(lines), len(want), at, line(lines), line(want))
}
