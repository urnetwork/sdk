//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_pages.go -- the thread's pages: the rows of the events
// (sidecar_session_thread_live.go) at its newest end, and before them those of the
// run's record, read a page at a time from this device's copy first and evs after.
//
//   - An entry that an event named keeps the key and the place it was shown with.
//     One from before the thread opened goes by the record's order.
//   - A tool's result is part of its call's row, so entries are read on until each
//     message has the results of its calls, and then made into rows
//     (sidecar_session_thread_record.go).
//   - Past the run's first entry the thread goes on in the run that it continues.
//   - Nothing read is kept: a page holds what it answers, and a long text is read
//     by ranges.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
)

// What a thread is read from: a run's Harness and record, here or at a daemon.
// Calls run off the view's goroutine, and end when their ctx does. An error can
// be a sidecarReadError, SidecarReadUnavailable for a daemon that cannot do it.
type sidecarThreadSource interface {
	// Holds the agent's events until close, and says where the thread begins.
	open(ctx context.Context, agentId string, runId string) (start *sidecarThreadStart, close func(), err error)
	// The events after a sequence number, waiting for one when there is none.
	events(ctx context.Context, agentId string, after uint64, wait bool) (*sidecarThreadEvents, error)
	page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error)
	part(ctx context.Context, request *sidecarThreadPartRequest) (*sidecarThreadPart, error)
}

// Where a thread begins: the record holds what is up to leafItemId, and the
// events after tell the rest.
type sidecarThreadStart struct {
	agentId string
	runId   string
	after   uint64
	// "" for a run that has no entry
	leafItemId string
	running    bool
	// the run has no agent here: the record is all there is, up to its end
	isRecord bool
	// the agent's Sidecar is from an earlier version, which cannot page a record:
	// the events are all there is
	noRecord bool
	// what events before said that still holds
	standing []*sidecarThreadEvent

	// of an agent on another device or in an enclave
	// (sidecar_session_thread_source_link.go). The first text has lost its beginning
	isBroken bool
	// messages between the record and the events are not here yet
	isBehind bool
	// how often its events began anew (sidecar.HarnessLinkStart). A thread goes on
	// after the last event it has only where this is as it was
	restartCount int
	// the link takes a prompt and nothing else
	promptOnly bool
	// why there is no link, a SidecarThreadLink* value, and else ""
	linkErrorId string
}

type sidecarThreadEvents struct {
	events []*sidecarThreadEvent
	// what to ask from next
	next uint64
	// some event after the one asked from is gone: the record has what it said
	gap bool
	// the agent closed, and nothing follows
	closed bool
	// the link to another device ended, for linkErrorId, and the thread stays as it is
	ended       bool
	linkErrorId string
}

// Where to read a run's record from: an entry by one of its ids, or with none the
// end that the direction starts at.
type sidecarThreadRecordRequest struct {
	runId string
	// an entry read before
	seq     uint64
	entryId string
	// the id its message carries, as events name it
	itemId string
	// the id another run names it by
	nodeId    string
	inclusive bool
	newer     bool
	nodeCount int
	byteCount int
	// ask nothing of the network
	localOnly bool
}

type sidecarThreadRecordPage struct {
	// oldest first
	nodes    []*sidecarThreadNode
	hasOlder bool
	hasNewer bool
	// the run this one continues and its entry there, on the page with the first
	parentRunId  string
	parentNodeId string
	// texts that are not on this device
	awayCount int
	// this device has not read the vault to its end yet
	unsynced bool
	// how many of all the run's entries nobody checked, and the device that wrote them; "" for none
	uncheckedCount  int
	uncheckedFromId string
}

// One entry of a run's record.
type sidecarThreadNode struct {
	seq        uint64
	entryId    string
	nodeId     string
	timeMillis int64
	untrusted  bool
	// see SidecarThreadRow.NotChecked
	unchecked bool
	// repeats an earlier entry, for the model's context
	copied bool
	// a SidecarThreadGone* reason for one with no text, else ""
	gone string
	// the device whose erasure nobody checked, for SidecarThreadGoneHidden
	hiddenById string
	// its item: a line of the session
	item []byte
	// the long strings kept out of the item, by their JSON pointers
	parts map[string]*sidecarThreadNodePart
	// the entry that holds the parts
	partsSeq     uint64
	partsEntryId string
}

type sidecarThreadNodePart struct {
	byteCount int64
	// only its size is kept
	omitted bool
}

type sidecarThreadPartRequest struct {
	runId   string
	seq     uint64
	entryId string
	pointer string
	offset  int64
	// the last byteCount bytes, whatever the offset
	fromEnd   bool
	byteCount int
	localOnly bool
}

type sidecarThreadPart struct {
	data []byte
	// how many bytes of the part data stands for, 0 for its own length: a value redacted in it is its marker
	byteCount int64
	// a SidecarThreadGone* reason when there is no data to give, else ""
	gone string
}

// How many bytes of the part were read: the next range begins after them.
func (self *sidecarThreadPart) taken() int64 {
	return cmp.Or(self.byteCount, int64(len(self.data)))
}

// What a page says beside its rows.
type sidecarThreadRecordFacts struct {
	// the daemon cannot read older text: it is from an earlier version
	unavailable bool
	// texts are missing here, or newer entries may be
	incomplete bool
	// what nobody checked in the runs read so far
	notChecked []*SidecarThreadNotChecked
}

// The thread's list source. Safe for concurrent use.
type sidecarThreadPages struct {
	source   sidecarThreadSource
	live     *sidecarThreadLive
	settings *sidecarThreadSettings
	// a page was answered with what is here, and the network may have more
	wantOnline func()
	// the network was asked for what is not here, and failed or answered
	wasOnline func(err error)

	stateLock sync.Mutex
	// the next page asks the network for what is not here
	online bool
	// the entry of each run back that the run after it goes on from, once read
	ends []sidecarThreadRunEnd
	// what nobody checked, by run (sidecar_session_thread_not_checked.go), and the devices' names once they were read
	uncheckedRuns map[string]sidecarThreadUncheckedRun
	deviceNames   map[string]string
}

type sidecarThreadRunEnd struct {
	runId  string
	nodeId string
}

// Forgets the runs read, for a thread that begins.
func (self *sidecarThreadPages) begin() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.ends = nil
	self.uncheckedRuns = nil
}

// The next page asks the network for what this device does not hold.
func (self *sidecarThreadPages) goOnline() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.online = true
}

func (self *sidecarThreadPages) takeOnline() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	online := self.online
	self.online = false
	return online
}

// The run at depth, 0 for runId itself.
func (self *sidecarThreadPages) runAt(depth int, runId string) sidecarThreadRunEnd {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if n := -depth; 0 < n && n <= len(self.ends) {
		return self.ends[n-1]
	}
	return sidecarThreadRunEnd{runId: runId}
}

func (self *sidecarThreadPages) setRunAt(depth int, end sidecarThreadRunEnd) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if -depth == len(self.ends)+1 {
		self.ends = append(slices.Clone(self.ends), end)
	}
}

// A page, from this device where it has all of it. What the person scrolled to is
// fetched at once. The first page is shown as it is here, and says incomplete, so
// that the controller reads it again. A run that this device has not heard of yet,
// as one that another device just recorded, has no page here at all: the network is
// asked for it in the same read, and what it answers counts.
func (self *sidecarThreadPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarThreadRow]) (*sidecarPage[SidecarThreadRow], error) {
	online := self.takeOnline()
	page, facts, awayCount, err := self.read(ctx, request, true)
	atEdge := request.from != nil && !request.inclusive
	switch {
	case err != nil && (ctx.Err() != nil || sidecarThreadReadStays(err)):
		return nil, err
	case err != nil:
		if page, facts, _, err = self.read(ctx, request, false); err != nil {
			return nil, err
		}
		self.wasOnline(nil)
	case facts.incomplete && online || 0 < awayCount && atEdge:
		fetched, fetchedFacts, _, err := self.read(ctx, request, false)
		if ctx.Err() != nil {
			if online {
				// the read that replaces this one asks in its place
				self.goOnline()
			}
			return nil, ctx.Err()
		}
		if err == nil {
			page, facts = fetched, fetchedFacts
		}
		// else what is here is shown, with a row for each text that is not, until the network answers
		self.wasOnline(err)
	case facts.incomplete:
		self.wantOnline()
	}
	facts.notChecked = self.nameNotChecked(ctx, page.rows)
	page.facts = facts
	return page, nil
}

// Whether a page that failed here would fail with the network too: the thread is
// hidden, as while the vault is locked, or the daemon that reads it does not answer.
func sidecarThreadReadStays(err error) bool {
	var readError *sidecarReadError
	return sidecarIsOffline(err) || errors.As(err, &readError) && readError.state != ""
}

func (self *sidecarThreadPages) read(ctx context.Context, request *sidecarPageRequest[SidecarThreadRow], localOnly bool) (
	page *sidecarPage[SidecarThreadRow], facts sidecarThreadRecordFacts, awayCount int, err error,
) {
	read := &sidecarThreadPageRead{
		pages:     self,
		ctx:       ctx,
		request:   request,
		live:      self.live.view(),
		localOnly: localOnly,
	}
	more := false
	if err = read.findFrom(); err != nil {
		return nil, facts, 0, err
	}
	if request.older {
		more, err = read.older()
	} else {
		more, err = read.newer()
	}
	if err != nil {
		return nil, facts, 0, err
	}
	page = &sidecarPage[SidecarThreadRow]{}
	page.rows, page.more = read.cut(more)
	return page, read.facts, read.awayCount, nil
}

// An entry read, with its item decoded and its place in the thread.
type sidecarThreadSpanNode struct {
	*sidecarThreadNode
	entry *sidecarThreadEntry
	runId string
	key   string
	order sidecarThreadOrder
}

// One read of a page.
type sidecarThreadPageRead struct {
	pages     *sidecarThreadPages
	ctx       context.Context
	request   *sidecarPageRequest[SidecarThreadRow]
	live      *sidecarThreadLiveView
	localOnly bool

	rows []*SidecarThreadRow
	// the place of the entry read last where the events tell it; nil while the
	// record's order does
	near *sidecarThreadOrder

	facts     sidecarThreadRecordFacts
	awayCount int
}

// The rows read, at most as many as were asked for and as a page's text may be,
// from the side it was asked from.
func (self *sidecarThreadPageRead) cut(more bool) ([]*SidecarThreadRow, bool) {
	rows := self.rows
	slices.SortStableFunc(rows, func(a *SidecarThreadRow, b *SidecarThreadRow) int {
		order := sidecarCompareRows(compareSidecarThreadRows, a, b)
		if self.request.older {
			return -order
		}
		return order
	})
	textByteCount := 0
	for i, row := range rows {
		textByteCount += row.text.byteCount
		if i == self.request.rowCount || 0 < i && self.pages.settings.PageTextByteLimit < textByteCount {
			return rows[:i], true
		}
	}
	return rows, more
}

// Whether what was read fills the page.
func (self *sidecarThreadPageRead) full() bool {
	textByteCount := 0
	for _, row := range self.rows {
		textByteCount += row.text.byteCount
	}
	return self.request.rowCount <= len(self.rows) || self.pages.settings.PageTextByteLimit <= textByteCount
}

// Takes the rows that are on the side of the page's start that was asked for.
// Rows that nothing else holds.
func (self *sidecarThreadPageRead) add(rows ...*SidecarThreadRow) {
	for _, row := range rows {
		if self.request.from != nil {
			order := sidecarCompareRows(compareSidecarThreadRows, row, self.request.from)
			if order == 0 && !self.request.inclusive || 0 < order && self.request.older || order < 0 && !self.request.older {
				continue
			}
		}
		row.nameFiles(self.live.agentId)
		self.rows = append(self.rows, row)
	}
}

// Finds the place of the page's start again when events were missed since its row
// was made: the record's order is the one that counts now.
func (self *sidecarThreadPageRead) findFrom() error {
	from := self.request.from
	if from == nil || !from.order.isLive || self.live.beginPlace < from.order.place {
		return nil
	}
	record := self.recordOf(from)
	found := from.copied()
	found.order = sidecarThreadOrder{}
	if record.seq != 0 || record.itemId != "" {
		record.newer = true
		page, err := self.page(record)
		if err != nil {
			return err
		}
		if page != nil && 0 < len(page.nodes) {
			found.order = self.spanNode(page.nodes[0], record.runId, 0, 1).order
			found.node.seq, found.node.entryId = page.nodes[0].seq, page.nodes[0].entryId
			self.near = nil
		}
	}
	found.order.sub += from.order.sub
	if from.node.itemId == "" && from.node.seq == 0 {
		// a line that stood after the entry
		found.order.sub = 1<<sidecarThreadBandBitCount - 1
	}
	request := *self.request
	request.from = found
	self.request = &request
	return nil
}

// Whether the events hold what is at order, and the record is not read for it.
func (self *sidecarThreadPageRead) isAfterFloor(order *sidecarThreadOrder) bool {
	return order.depth == 0 && order.isLive && self.live.floorPlace < order.place
}

// Whether the record has anything of the run to read.
func (self *sidecarThreadPageRead) hasRecord() bool {
	if self.live.noRecord {
		self.facts.unavailable = true
		return false
	}
	return self.live.floorItemId != "" || self.live.isRecord
}

// Reads back from the page's start, and says whether there is more before it.
func (self *sidecarThreadPageRead) older() (more bool, err error) {
	for i, row := range slices.Backward(self.live.rows) {
		if !self.isAfterFloor(&row.order) {
			break
		}
		self.add(row.copied())
		if self.full() {
			return 0 < i || self.hasRecord(), nil
		}
	}
	if self.hasRecord() {
		if more, err = self.olderRecord(); err != nil {
			return false, err
		}
	}
	var end *SidecarThreadRow
	if more {
		end = slices.MinFunc(self.rows, compareSidecarThreadRows)
	}
	self.addNotes(func(note *SidecarThreadRow) bool {
		return end == nil || 0 <= compareSidecarThreadRows(note, end)
	})
	return more, nil
}

func (self *sidecarThreadPageRead) olderRecord() (more bool, err error) {
	record := &sidecarThreadRecordRequest{runId: self.live.runId, itemId: self.live.floorItemId, inclusive: true}
	depth := 0
	// entries read whose message is not, oldest first
	var held []*sidecarThreadSpanNode
	if from := self.request.from; from != nil && !self.isAfterFloor(&from.order) {
		depth = from.order.depth
		record = self.recordOf(from)
		if record.itemId == "" && record.seq == 0 {
			// a note from before the first entry
			return false, nil
		}
		// the start's own message, with the results that come after it
		if held, err = self.messageAt(record, depth); err != nil || len(held) == 0 {
			return false, err
		}
		self.near = nil
		if first := held[0].order; first.isLive {
			self.near = &first
		}
		record.inclusive = false
	}
	for {
		page, err := self.page(record)
		if err != nil || page == nil {
			return false, err
		}
		nodes := make([]*sidecarThreadSpanNode, len(page.nodes))
		for i, node := range slices.Backward(page.nodes) {
			nodes[i] = self.spanNode(node, record.runId, depth, -1)
		}
		held = append(nodes, held...)
		more = page.hasOlder && 0 < len(nodes)
		at := 0
		if more {
			at = sidecarThreadWholeFrom(held)
		}
		rows, err := self.rowsOf(held[at:], false)
		if err != nil {
			return false, err
		}
		self.add(rows...)
		held = held[:at]
		if more {
			first := page.nodes[0]
			record = &sidecarThreadRecordRequest{runId: record.runId, seq: first.seq, entryId: first.entryId}
		} else if more = page.parentRunId != ""; more {
			depth -= 1
			self.pages.setRunAt(depth, sidecarThreadRunEnd{runId: page.parentRunId, nodeId: page.parentNodeId})
			record = &sidecarThreadRecordRequest{runId: page.parentRunId, nodeId: page.parentNodeId, inclusive: true}
			self.near = nil
		}
		if !more || self.full() && 0 < len(self.rows) {
			return more, nil
		}
	}
}

// Reads on from the page's start, and says whether there is more after it.
func (self *sidecarThreadPageRead) newer() (more bool, err error) {
	if from := self.request.from; from == nil || !self.isAfterFloor(&from.order) {
		if self.hasRecord() {
			if more, err = self.newerRecord(); err != nil {
				return false, err
			}
		}
		var end *SidecarThreadRow
		if more {
			end = slices.MaxFunc(self.rows, compareSidecarThreadRows)
		}
		self.addNotes(func(note *SidecarThreadRow) bool {
			return end == nil || compareSidecarThreadRows(note, end) <= 0 ||
				end.order.isLive && end.order.place == note.order.place
		})
		if more {
			return true, nil
		}
	}
	for _, row := range self.live.rows {
		if !self.isAfterFloor(&row.order) {
			continue
		}
		if self.full() {
			return true, nil
		}
		self.add(row.copied())
	}
	return false, nil
}

func (self *sidecarThreadPageRead) newerRecord() (more bool, err error) {
	record := &sidecarThreadRecordRequest{runId: self.live.runId}
	depth := 0
	if from := self.request.from; from != nil {
		depth = from.order.depth
		record = self.recordOf(from)
		self.nearFrom()
	}
	record.newer = true
	var held []*sidecarThreadSpanNode
	for {
		page, err := self.page(record)
		if err != nil || page == nil {
			return false, err
		}
		end := self.pages.runAt(depth, record.runId)
		more = page.hasNewer && 0 < len(page.nodes)
		for _, node := range page.nodes {
			held = append(held, self.spanNode(node, record.runId, depth, 1))
			if depth == 0 && !self.live.isRecord && held[len(held)-1].entry.Id == self.live.floorItemId ||
				depth < 0 && node.nodeId == end.nodeId {
				more = false
				break
			}
		}
		at := len(held)
		if more {
			// the last message can have results on the next page
			at = sidecarThreadLastMessage(held)
		}
		rows, err := self.rowsOf(held[:at], true)
		if err != nil {
			return false, err
		}
		self.add(rows...)
		held = held[at:]
		if more {
			last := page.nodes[len(page.nodes)-1]
			record = &sidecarThreadRecordRequest{runId: record.runId, seq: last.seq, entryId: last.entryId, newer: true}
		} else if more = depth < 0; more {
			// the run that continues this one, from its first entry
			depth += 1
			record = &sidecarThreadRecordRequest{runId: self.pages.runAt(depth, self.live.runId).runId, newer: true}
		}
		if !more || self.full() && 0 < len(self.rows) {
			return more, nil
		}
	}
}

// The message of a record request and the results that come after it, to the next
// message.
func (self *sidecarThreadPageRead) messageAt(record *sidecarThreadRecordRequest, depth int) ([]*sidecarThreadSpanNode, error) {
	self.nearFrom()
	asked := *record
	asked.newer = true
	var nodes []*sidecarThreadSpanNode
	for {
		page, err := self.page(&asked)
		if err != nil || page == nil {
			return nil, err
		}
		for _, node := range page.nodes {
			read := self.spanNode(node, record.runId, depth, 1)
			if 0 < len(nodes) && read.isMessage() {
				return nodes, nil
			}
			nodes = append(nodes, read)
		}
		if !page.hasNewer || len(page.nodes) == 0 {
			return nodes, nil
		}
		last := page.nodes[len(page.nodes)-1]
		asked = sidecarThreadRecordRequest{runId: record.runId, seq: last.seq, entryId: last.entryId, newer: true}
	}
}

// Sets the place that the first entry read on from the page's start comes after:
// it is the start's own, which it takes again.
func (self *sidecarThreadPageRead) nearFrom() {
	self.near = nil
	if from := self.request.from; from.order.isLive {
		near := from.order
		near.sub -= 1 << sidecarThreadBandBitCount
		self.near = &near
	}
}

// Takes the notes among the record's rows that are within what was read.
func (self *sidecarThreadPageRead) addNotes(within func(note *SidecarThreadRow) bool) {
	for _, row := range self.live.rows {
		if !self.isAfterFloor(&row.order) && within(row) {
			self.add(row.copied())
		}
	}
}

// The entry a row is of, or for one that the record does not hold the last before
// it. One with no id at all when there is none.
func (self *sidecarThreadPageRead) recordOf(row *SidecarThreadRow) *sidecarThreadRecordRequest {
	record := &sidecarThreadRecordRequest{runId: row.node.runId, inclusive: true}
	switch {
	case row.node.seq != 0:
		record.seq, record.entryId = row.node.seq, row.node.entryId
	case row.node.itemId != "":
		record.itemId = row.node.itemId
	default:
		record.itemId = self.pages.live.itemAt(row.order.place)
	}
	return record
}

// One page of the record, nil when the daemon cannot read one.
func (self *sidecarThreadPageRead) page(record *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error) {
	record.nodeCount = self.pages.settings.RecordNodeCount
	record.byteCount = self.pages.settings.RecordByteCount
	record.localOnly = self.localOnly
	page, err := self.pages.source.page(self.ctx, record)
	if err != nil {
		var readError *sidecarReadError
		if errors.As(err, &readError) && readError.state == SidecarReadUnavailable {
			self.facts.unavailable = true
			return nil, nil
		}
		return nil, err
	}
	self.awayCount += page.awayCount
	self.facts.incomplete = self.facts.incomplete || 0 < page.awayCount || page.unsynced
	self.pages.noteUnchecked(record.runId, page)
	return page, nil
}
