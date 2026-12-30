//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_live.go -- the newest end of a thread, folded from the
// run's events. The run's record holds all up to one entry, the floor, and the
// events tell the rest, so the two never show one thing twice.
//
//   - A message is a group of rows. The one being written is remembered until its
//     end, so a row that comes meanwhile, such as an approval of a call beside it,
//     does not start its text again.
//   - A delta costs what it brings: its text goes into the last row of the message,
//     and a row that is full is never touched again.
//   - Groups that ended, and are in the record, are let go of from the oldest once
//     there are more than the settings keep. The floor moves up to them, and a page
//     reads them from the record, under the keys they had.
//   - What the record does not hold, such as a cost line or an approval, is a note.
//     A bounded number is kept, and goes into the record's pages by its place.
//   - What waits on the person is held apart, whole, and is never let go of.
//
// The view's goroutine applies events, and the reads of the list's pages look at
// the rows, so the lock is held for each.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// The tunables of a thread.
type sidecarThreadSettings struct {
	// The most rows and bytes of text the live end keeps beside those shown. What
	// is let go of is read from this device's copy again. A message is let go of
	// whole, and only after its end.
	LiveRowLimit      int
	LiveTextByteLimit int
	// The most notes kept. The oldest go for good, since no record holds them.
	NoteLimit int
	// The entries whose keys are remembered, so that a row read again is the row
	// that was shown. Past it LoadNewer of a row older than them goes to the newest.
	EntryLimit int
	// The calls whose job or approval is remembered, and the waits shown.
	CallLimit int
	WaitLimit int
	// How long one read of events waits for the next, and at least how long is
	// between two that brought some. The core joins text to one event a tick, so
	// this is only for a burst of others.
	EventWait     time.Duration
	EventInterval time.Duration
	// How long to wait after a failed read, doubled after each up to the most.
	RetryInterval    time.Duration
	RetryIntervalMax time.Duration

	// What one read of the record asks for, and the most bytes of text in a page of
	// rows: with a page more the window still keeps rows on both sides of the edge.
	RecordNodeCount   int
	RecordByteCount   int
	PageTextByteLimit int
	// a range of a tool's whole output
	OutputByteCount int
}

// The live end, the window and a page together are what an open thread holds. With
// the 4 MiB the core's log of one turn can take, that is under 8 MiB.
func defaultSidecarThreadSettings() *sidecarThreadSettings {
	return &sidecarThreadSettings{
		LiveRowLimit:      128,
		LiveTextByteLimit: 1024 * 1024,
		NoteLimit:         512,
		EntryLimit:        8192,
		CallLimit:         256,
		WaitLimit:         32,
		EventWait:         25 * time.Second,
		EventInterval:     8 * time.Millisecond,
		RetryInterval:     250 * time.Millisecond,
		RetryIntervalMax:  10 * time.Second,
		RecordNodeCount:   64,
		RecordByteCount:   1024 * 1024,
		PageTextByteLimit: 512 * 1024,
		OutputByteCount:   64 * 1024,
	}
}

// The window of a thread: about 50 of the longest rows.
func defaultSidecarThreadListSettings() *sidecarListSettings {
	settings := defaultSidecarListSettings()
	settings.TextByteLimit = 3 * 1024 * 1024 / 2
	return settings
}

// What the thread says beside its rows. Immutable.
type sidecarThreadFacts struct {
	running    bool
	compacting bool
	// the agent closed, and nothing more comes
	closed     bool
	runNanoUsd int64
	steering   []string
	followUp   []string
	queued     []*SidecarQueuedMessage
	// the rows that wait on the person, oldest first
	waiting []*SidecarThreadRow
	waits   []*SidecarThreadWait
}

// One message, or a row that is an entry of the record by itself.
type sidecarThreadGroup struct {
	place int64
	key   string
	// the message's role, "" for a row by itself
	role string
	// a message being written, or one whose calls still run, stays
	ended bool
	// the entries it is in the record as: the message's own, and the last of it
	// and its calls' results. "" for one the events do not name
	itemId     string
	lastItemId string
	// the place of each call among the message's blocks
	callBlocks map[string]int
	// the calls whose results have not come
	openCallIds map[string]bool
	// the blocks being written: the last row of each, and how many there are
	writers map[int]*sidecarThreadWriter
	rows    []*SidecarThreadRow
}

type sidecarThreadWriter struct {
	pieceCount int
	// the last piece takes no more
	full bool
}

// What is known of a call beside its own events, wherever its row is.
type sidecarThreadCallState struct {
	callId     string
	jobId      string
	revision   uint64
	status     string
	output     string
	hasOutput  bool
	reason     string
	stopReason string
	errorText  string
	queued     int64
	elapsed    int64
	ended      bool

	parked     bool
	parkedOn   string
	needs      string
	needsOf    string
	approvalId string
	outcome    string
}

// What a batch of events changed, for the list.
type sidecarThreadChanges struct {
	rows []*SidecarThreadRow
	// rows that are gone, by key
	removedKeys []string
	// calls whose row may be in the window alone, by id
	calls []*sidecarThreadCallState
	facts *sidecarThreadFacts
}

type sidecarThreadLive struct {
	settings *sidecarThreadSettings
	// of the events' calls and the record's
	mails *sidecarThreadMails

	stateLock sync.Mutex
	runId     string
	// whose folder a path in an answer is in, "" for a run with no agent here
	agentId string
	// the entry the record is read up to, "" for one that holds nothing before the
	// events; and the place of the last group in it
	floorItemId string
	floorPlace  int64
	// how many places the events have taken
	place  int64
	groups []*sidecarThreadGroup
	// by their places, oldest first
	notes []*SidecarThreadRow
	// the place of each entry the events named, and the entries in that order
	itemPlaces map[string]int64
	itemIds    []string
	// entries up to here are forgotten
	forgottenPlace int64
	// where the events began, the last time they did: up to here the record's order
	// counts
	beginItemId string
	beginPlace  int64
	// the run has no agent here, so there are no events, and no floor either
	isRecord bool
	// the record cannot be read, so what is let go of is gone
	noRecord bool

	writing *sidecarThreadGroup
	// the events began in the middle of a message, whose text is not shown until
	// its end brings all of it
	isBroken bool
	calls    map[string]*sidecarThreadCallState
	callIds  []string
	waiting  []*SidecarThreadRow
	waits    []*SidecarThreadWait
	// of the rows in waiting, which no window counts
	waitingVersion int64

	// facts of the run the notes take up
	running       bool
	compacting    bool
	compactingKey string
	closed        bool
	runNanoUsd    int64
	steering      []string
	followUp      []string
	queued        []*SidecarQueuedMessage
	// who ran each model of the run, as its last call was checked
	servedBy         map[string]sidecarThreadServed
	pendingNanoUsd   int64
	pendingModel     string
	meter            *sidecarThreadMeter
	statusKey        string
	retryKey         string
	pickWarningShown bool
	work             *sidecarThreadWorkCursor

	changedRows  map[string]*SidecarThreadRow
	changedKeys  []string
	removedKeys  []string
	changedCalls []*sidecarThreadCallState
}

func newSidecarThreadLive(settings *sidecarThreadSettings) *sidecarThreadLive {
	self := &sidecarThreadLive{settings: settings, mails: newSidecarThreadMails(), changedRows: map[string]*SidecarThreadRow{}}
	self.forgetWithLock()
	return self
}

// Forgets the run: nothing of it is another's.
func (self *sidecarThreadLive) forgetWithLock() {
	self.itemPlaces, self.itemIds = map[string]int64{}, nil
	self.calls, self.callIds = map[string]*sidecarThreadCallState{}, nil
	self.servedBy = map[string]sidecarThreadServed{}
	self.runNanoUsd, self.meter, self.work = 0, nil, nil
	self.pickWarningShown = false
}

// Forgets what the calls said beside their results, which may hold a value that is redacted now. What still holds of them the
// next start says again.
func (self *sidecarThreadLive) forgetCalls() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls, self.callIds = map[string]*sidecarThreadCallState{}, nil
}

// Begins at start, the first time and each time events were missed. Rows of the
// events until then are in the record now, and are read from it, under their keys.
func (self *sidecarThreadLive) begin(start *sidecarThreadStart) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.runId != start.runId {
		self.forgetWithLock()
		self.runId = start.runId
	}
	self.agentId = start.agentId
	self.isRecord, self.noRecord, self.isBroken = start.isRecord, start.noRecord, start.isBroken
	self.floorItemId, self.floorPlace = start.leafItemId, self.place
	self.beginItemId, self.beginPlace = start.leafItemId, self.place
	self.groups = nil
	// their places say nothing among entries that were missed, and a cost line in a
	// wrong place is worse than none
	self.notes = nil
	self.writing = nil
	self.statusKey, self.retryKey, self.compactingKey = "", "", ""
	self.pendingNanoUsd, self.pendingModel = 0, ""
	self.running = start.running
	self.compacting = false
	self.closed = false
	self.steering, self.followUp, self.queued = nil, nil, nil
	self.waiting, self.waits = nil, nil
	self.changedRows, self.changedKeys = map[string]*SidecarThreadRow{}, nil
	self.removedKeys, self.changedCalls = nil, nil
	for _, event := range start.standing {
		self.standWithLock(event)
	}
}

// Takes what an event before the start said and still holds. It is known, and
// makes no line of its own: what happened then is not told again.
func (self *sidecarThreadLive) standWithLock(event *sidecarThreadEvent) {
	switch event.Type {
	case sidecarThreadEventUsage:
		self.runNanoUsd = event.RunNanoUsd
		if event.TurnMeter != nil {
			self.meter = event.TurnMeter
		}
	case sidecarThreadEventAttestation:
		self.setServedWithLock(event)
	case sidecarThreadEventWork:
		if work, ok := sidecarThreadWorkOf(event); ok {
			self.work = &sidecarThreadWorkCursor{run: event.Run, revision: event.Revision, work: work}
		}
	case sidecarThreadEventApprovalPending, sidecarThreadEventUiRequest, sidecarThreadEventWait, sidecarThreadEventQueue,
		sidecarThreadEventCallParked, sidecarThreadEventCallResumed,
		sidecarThreadEventJobStart, sidecarThreadEventJobUpdate, sidecarThreadEventJobEnd:
		self.applyWithLock(event)
	}
}

// Applies events, oldest first, and answers what changed.
func (self *sidecarThreadLive) apply(events []*sidecarThreadEvent) *sidecarThreadChanges {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, event := range events {
		self.applyWithLock(event)
	}
	return self.takeWithLock()
}

// The agent closed: what waited on it waits no more.
func (self *sidecarThreadLive) end() *sidecarThreadChanges {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.closed {
		self.closed = true
		self.stopWithLock()
		self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLineEnded})
	}
	return self.takeWithLock()
}

// The link to the agent's device ended: what it does from here on is not known, and
// nothing that waited can be answered from here.
func (self *sidecarThreadLive) lost() *sidecarThreadChanges {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.stopWithLock()
	return self.takeWithLock()
}

// Ends all that was under way or waited.
func (self *sidecarThreadLive) stopWithLock() {
	self.settleWithLock()
	for _, row := range slices.Clone(self.waiting) {
		self.resolveWithLock(row, func(row *SidecarThreadRow) {
			if row.Request != nil {
				request := *row.Request
				request.Closed = true
				row.Request = &request
			} else {
				approval := *row.Approval
				approval.State = "cancelled"
				row.Approval = &approval
			}
		})
	}
	self.waits = nil
}

// What changed since the last time, each row a copy for the list to take.
func (self *sidecarThreadLive) takeWithLock() *sidecarThreadChanges {
	changes := &sidecarThreadChanges{
		removedKeys: self.removedKeys,
		calls:       self.changedCalls,
		facts: &sidecarThreadFacts{
			running:    self.running,
			compacting: self.compacting,
			closed:     self.closed,
			runNanoUsd: self.runNanoUsd,
			steering:   self.steering,
			followUp:   self.followUp,
			queued:     self.queued,
			waiting:    self.waiting,
			waits:      self.waits,
		},
	}
	for _, key := range self.changedKeys {
		if row := self.changedRows[key]; row != nil {
			row = row.copied()
			row.nameFiles(self.agentId)
			changes.rows = append(changes.rows, row)
			delete(self.changedRows, key)
		}
	}
	self.changedKeys, self.removedKeys, self.changedCalls = nil, nil, nil
	self.letGoWithLock()
	return changes
}

func (self *sidecarThreadLive) changedWithLock(row *SidecarThreadRow) {
	if self.changedRows[row.Key] == nil {
		self.changedKeys = append(self.changedKeys, row.Key)
	}
	self.changedRows[row.Key] = row
}

func (self *sidecarThreadLive) removedWithLock(key string) {
	delete(self.changedRows, key)
	self.removedKeys = append(self.removedKeys, key)
}

// A new group after all others.
func (self *sidecarThreadLive) addGroupWithLock(role string) *sidecarThreadGroup {
	self.place += 1
	group := &sidecarThreadGroup{
		role:        role,
		place:       self.place,
		key:         fmt.Sprintf("m%d", self.place),
		callBlocks:  map[string]int{},
		openCallIds: map[string]bool{},
		writers:     map[int]*sidecarThreadWriter{},
	}
	self.groups = append(self.groups, group)
	return group
}

// A new group that is one row, which the record holds as the entry itemId.
func (self *sidecarThreadLive) addEntryWithLock(kind string, itemId string) *SidecarThreadRow {
	self.statusKey = ""
	group := self.addGroupWithLock("")
	group.ended = true
	row := self.addRowWithLock(group, kind, sidecarThreadEntryKey, 0)
	row.node.itemId = itemId
	group.itemId = itemId
	self.nameLastWithLock(group, itemId)
	return row
}

// A new row of the group, at sub.
func (self *sidecarThreadLive) addRowWithLock(group *sidecarThreadGroup, kind string, key string, sub int64) *SidecarThreadRow {
	row := &SidecarThreadRow{
		Key:   group.key + ":" + key,
		Kind:  kind,
		RunId: self.runId,
		order: sidecarThreadOrder{isLive: true, place: group.place, sub: sub},
		node:  sidecarThreadNodeRef{runId: self.runId, itemId: group.itemId},
	}
	group.rows = append(group.rows, row)
	self.changedWithLock(row)
	return row
}

// Puts row in place of the one of the group with its key.
func (self *sidecarThreadLive) setRowWithLock(group *sidecarThreadGroup, row *SidecarThreadRow) {
	if i := sidecarRowIndex(group.rows, row.Key); 0 <= i {
		group.rows[i] = row
		self.changedWithLock(row)
	}
}

// A row the record does not hold, after all others or in group at sub.
func (self *sidecarThreadLive) addNoteWithLock(row *SidecarThreadRow, group *sidecarThreadGroup, sub int64) *SidecarThreadRow {
	self.place += 1
	row.Key = fmt.Sprintf("n%d", self.place)
	row.RunId = self.runId
	// it is in no entry, and the record is read on from the one before it
	row.node.runId = self.runId
	row.order = sidecarThreadOrder{isLive: true, place: self.place}
	if group != nil {
		row.order.place, row.order.sub = group.place, sub
	}
	self.notes = append(self.notes, row)
	self.changedWithLock(row)
	return row
}

func (self *sidecarThreadLive) addLineWithLock(line *SidecarThreadLineView) *SidecarThreadRow {
	self.statusKey = ""
	return self.addNoteWithLock(&SidecarThreadRow{Kind: SidecarThreadLine, Line: line}, nil, 0)
}

func (self *sidecarThreadLive) noteWithLock(key string) *SidecarThreadRow {
	if i := sidecarRowIndex(self.notes, key); key != "" && 0 <= i {
		return self.notes[i]
	}
	return nil
}

func (self *sidecarThreadLive) setNoteWithLock(row *SidecarThreadRow) {
	if i := sidecarRowIndex(self.notes, row.Key); 0 <= i {
		self.notes[i] = row
		self.changedWithLock(row)
	}
}

func (self *sidecarThreadLive) removeNoteWithLock(key string) {
	if i := sidecarRowIndex(self.notes, key); key != "" && 0 <= i {
		self.notes = slices.Delete(self.notes, i, i+1)
		self.removedWithLock(key)
	}
}

func (self *sidecarThreadLive) applyWithLock(event *sidecarThreadEvent) {
	switch event.Type {
	case sidecarThreadEventAgentStart:
		self.running = true
		if warning := sidecarThreadWords(event.PickWarning); strings.TrimSpace(warning) != "" && !self.pickWarningShown {
			self.pickWarningShown = true
			self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLinePickWarning, Text: warning})
		}
	case sidecarThreadEventTurnStart:
		self.running = true
	case sidecarThreadEventAgentEnd:
		self.agentEndedWithLock(event)
	case sidecarThreadEventAgentSettled:
		self.settleWithLock()
		if event.Aborted {
			self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLineAborted})
		} else if text := sidecarThreadWords(event.ErrorMessage); text != "" {
			self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLineFailed, Text: text, FailedId: sidecarThreadFailedId(event.ErrorMessage)})
		}
	case sidecarThreadEventMessageStart:
		self.messageStartedWithLock(event)
	case sidecarThreadEventMessageUpdate:
		self.wroteWithLock(event.AssistantMessageEvent)
	case sidecarThreadEventMessageEnd:
		self.messageEndedWithLock(event)
	case sidecarThreadEventToolStart, sidecarThreadEventToolUpdate, sidecarThreadEventToolEnd:
		self.toolWithLock(event)
	case sidecarThreadEventQueue:
		self.steering = sidecarThreadWordList(event.Steering).getAll()
		self.followUp = sidecarThreadWordList(event.FollowUp).getAll()
		self.queued = sidecarThreadQueuedOf(event.Queued)
	case sidecarThreadEventCompactionStart:
		self.compacting = true
		if self.compactingKey == "" {
			self.compactingKey = self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLineCompacting}).Key
		}
	case sidecarThreadEventCompactionEnd:
		self.compactedWithLock(event)
	case sidecarThreadEventRetryStart:
		line := &SidecarThreadLineView{What: SidecarThreadLineRetrying, First: event.Attempt, Second: event.MaxAttempts}
		if held := self.noteWithLock(self.retryKey); held != nil {
			row := held.copied()
			row.Line = line
			self.setNoteWithLock(row)
		} else {
			self.retryKey = self.addLineWithLock(line).Key
		}
	case sidecarThreadEventRetryEnd:
		if event.Success {
			self.removeNoteWithLock(self.retryKey)
		}
		self.retryKey = ""
	case sidecarThreadEventApprovalPending:
		self.approvalAskedWithLock(event)
	case sidecarThreadEventApprovalResolved:
		self.changeApprovalWithLock(event.ApprovalId, func(approval *SidecarThreadApprovalView) {
			approval.State = cmp.Or(sidecarThreadWords(event.State), "resolved")
			approval.Automatic = 0 < len(event.Auto) && string(event.Auto) != "null"
			approval.Note = sidecarThreadWords(event.Note)
		})
	case sidecarThreadEventCallParked, sidecarThreadEventCallResumed:
		self.parkedWithLock(event)
	case sidecarThreadEventJobStart, sidecarThreadEventJobUpdate, sidecarThreadEventJobEnd:
		self.jobWithLock(event)
	case sidecarThreadEventWait:
		self.waitWithLock(event)
	case sidecarThreadEventAttestation:
		self.setServedWithLock(event)
		if held := self.noteWithLock(self.statusKey); held != nil && held.Status.Model == sidecarThreadWords(event.Model) {
			row := held.copied()
			status := *held.Status
			status.setServed(self.servedBy[status.Model])
			row.Status = &status
			self.setNoteWithLock(row)
		}
	case sidecarThreadEventUsage:
		self.usedWithLock(event)
	case sidecarThreadEventReview:
		if event.review != nil {
			self.addEntryWithLock(SidecarThreadReview, event.Entry).Review = event.review
		}
	case sidecarThreadEventSpawned, sidecarThreadEventExited:
		line := &SidecarThreadLineView{What: SidecarThreadLineSpawned, Text: sidecarThreadWords(event.Name), Detail: event.place()}
		if event.Type == sidecarThreadEventExited {
			line.What, line.Detail = SidecarThreadLineExited, ""
		}
		self.addLineWithLock(line)
	case sidecarThreadEventUiRequest:
		if event.Id != "" && self.waitingWithLock(func(row *SidecarThreadRow) bool {
			return row.Request != nil && row.Request.RequestId == event.Id
		}) == nil {
			self.awaitWithLock(&SidecarThreadRow{Kind: SidecarThreadRequest, Request: sidecarThreadRequestOf(event)})
		}
	case sidecarThreadEventUiResponse:
		if row := self.waitingWithLock(func(row *SidecarThreadRow) bool {
			return row.Request != nil && row.Request.RequestId == event.Id
		}); row != nil {
			self.resolveWithLock(row, func(row *SidecarThreadRow) {
				request := *row.Request
				request.Closed = true
				row.Request = &request
			})
		}
	case sidecarThreadEventWork:
		self.workedWithLock(event)
	case sidecarThreadEventPlanCut:
		step, why := self.stepTitleWithLock(event.Cut.Step), sidecarThreadWords(event.Cut.Why)
		if strings.TrimSpace(step) != "" && strings.TrimSpace(why) != "" {
			self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLinePlanCut, Text: step, Detail: why})
		}
	case sidecarThreadEventProviderOnce:
		if name := sidecarThreadWords(event.Provider); strings.TrimSpace(name) != "" {
			self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLineProviderOnce, Text: name})
		}
	case sidecarThreadEventPlanLimit:
		line := &SidecarThreadLineView{What: SidecarThreadLinePlanLimit, Text: sidecarThreadWords(event.Plan), First: event.ResetAtMs}
		if string(event.Wait) == "true" {
			line.Second = 1
		}
		self.addLineWithLock(line)
	}
}

// The run stopped: nothing is written or queued any more, and a call that did not
// answer will not.
func (self *sidecarThreadLive) settleWithLock() {
	self.finishWritingWithLock()
	self.running = false
	self.steering, self.followUp, self.queued = nil, nil, nil
	self.retryKey = ""
	for _, group := range self.groups {
		clear(group.openCallIds)
		for _, row := range slices.Clone(group.rows) {
			if row.Tool != nil && row.Tool.State == SidecarThreadToolRunning {
				self.setRowWithLock(group, row.withTool(func(tool *SidecarThreadToolView) {
					tool.State = SidecarThreadToolStopped
				}))
			}
		}
	}
}

// A message that ends with no end of its own keeps what was written.
func (self *sidecarThreadLive) finishWritingWithLock() {
	group := self.writing
	if group == nil {
		return
	}
	self.writing = nil
	group.ended = true
	for _, row := range slices.Clone(group.rows) {
		if row.Writing {
			row = row.copied()
			row.Writing = false
			self.setRowWithLock(group, row)
		}
	}
	if len(group.rows) == 0 && group.itemId == "" {
		self.groups = slices.DeleteFunc(self.groups, func(other *sidecarThreadGroup) bool { return other == group })
	}
}

func (self *sidecarThreadLive) messageStartedWithLock(event *sidecarThreadEvent) {
	message := event.message()
	if message == nil {
		return
	}
	switch message.Role {
	case sidecarThreadRoleAssistant:
		self.isBroken = false
		self.finishWritingWithLock()
		self.statusKey = ""
		for _, group := range self.groups {
			// the model is asked again, so each call before has its answer
			clear(group.openCallIds)
		}
		self.writing = self.addGroupWithLock(sidecarThreadRoleAssistant)
	case sidecarThreadRoleUser:
		// one that comes while an answer is written does not end the answer
		self.statusKey = ""
		self.setUserWithLock(self.addGroupWithLock(sidecarThreadRoleUser), message)
	}
}

func (self *sidecarThreadLive) setUserWithLock(group *sidecarThreadGroup, message *sidecarThreadMessage) {
	for i, piece := range sidecarThreadPieces(message.writtenText(sidecarThreadTextOf(message.Content))) {
		row := self.addRowWithLock(group, SidecarThreadUser, sidecarThreadPieceKey(0, i), sidecarThreadSubOf(0, i))
		row.Continues = 0 < i
		message.setWriter(row)
		row.TimeMillis = message.Timestamp
		row.text = sidecarTextOf(piece)
	}
}

// The key of a row that is an entry by itself, after its group's.
const sidecarThreadEntryKey = "0"

func sidecarThreadPieceKey(blockIndex int, pieceIndex int) string {
	return fmt.Sprintf("%d.%d", blockIndex, pieceIndex)
}

func sidecarThreadCallKey(callId string) string {
	return "c" + sidecarThreadOneLine(callId, sidecarThreadSummaryCharCount)
}

// The kind of row a block's text is, "" for one that is no text.
func sidecarThreadBlockKind(blockType string) string {
	switch blockType {
	case sidecarThreadBlockText, "text_delta":
		return SidecarThreadAnswer
	case sidecarThreadBlockThinking, "thinking_delta":
		return SidecarThreadThinking
	}
	return ""
}

// More of the text being written: it goes to the message that began, whatever
// rows came after it.
func (self *sidecarThreadLive) wroteWithLock(delta *sidecarThreadDelta) {
	if delta == nil || delta.ContentIndex < 0 {
		return
	}
	kind := sidecarThreadBlockKind(delta.Type)
	if kind == "" {
		// a call being written is drawn when it runs
		return
	}
	text := sidecarShownText(delta.Delta)
	if text == "" {
		return
	}
	if self.writing == nil {
		if self.isBroken {
			return
		}
		self.statusKey = ""
		self.writing = self.addGroupWithLock(sidecarThreadRoleAssistant)
	}
	group := self.writing
	writer := group.writers[delta.ContentIndex]
	if writer == nil {
		writer = &sidecarThreadWriter{full: true}
		group.writers[delta.ContentIndex] = writer
	}
	for 0 < len(text) {
		var row *SidecarThreadRow
		if writer.full {
			if 0 < writer.pieceCount {
				self.endPieceWithLock(group, delta.ContentIndex, writer.pieceCount-1)
			}
			row = self.addRowWithLock(group, kind, sidecarThreadPieceKey(delta.ContentIndex, writer.pieceCount),
				sidecarThreadSubOf(delta.ContentIndex, writer.pieceCount))
			row.Continues = 0 < writer.pieceCount
			row.Writing = true
			writer.pieceCount += 1
			writer.full = false
		} else {
			key := group.key + ":" + sidecarThreadPieceKey(delta.ContentIndex, writer.pieceCount-1)
			row = group.rows[sidecarRowIndex(group.rows, key)].copied()
		}
		var n int
		n, writer.full = sidecarThreadPieceCut(row.text.byteCount, text)
		row.text = row.text.appended(text[:n])
		self.setRowWithLock(group, row)
		text = text[n:]
	}
}

func (self *sidecarThreadLive) endPieceWithLock(group *sidecarThreadGroup, blockIndex int, pieceIndex int) {
	if i := sidecarRowIndex(group.rows, group.key+":"+sidecarThreadPieceKey(blockIndex, pieceIndex)); 0 <= i && group.rows[i].Writing {
		row := group.rows[i].copied()
		row.Writing = false
		self.setRowWithLock(group, row)
	}
}

func (self *sidecarThreadLive) messageEndedWithLock(event *sidecarThreadEvent) {
	message := event.message()
	role := ""
	if message != nil {
		role = message.Role
	} else if self.writing != nil {
		// too large to keep: what was written of it stands
		role = sidecarThreadRoleAssistant
	}
	switch role {
	case sidecarThreadRoleAssistant:
		self.answeredWithLock(event, message)
	case sidecarThreadRoleUser:
		group := self.lastGroupWithLock(func(group *sidecarThreadGroup) bool {
			return !group.ended && group.role == sidecarThreadRoleUser
		})
		if group == nil {
			group = self.addGroupWithLock(sidecarThreadRoleUser)
			self.setUserWithLock(group, message)
		}
		group.ended = true
		self.nameWithLock(group, event.Entry)
	case sidecarThreadRoleToolResult:
		group := self.callGroupWithLock(message.ToolCallId)
		if group == nil {
			// a call whose message was told before the thread began
			group = self.addGroupWithLock("")
			group.ended = true
		}
		delete(group.openCallIds, message.ToolCallId)
		if i := sidecarRowIndex(group.rows, group.key+":"+sidecarThreadCallKey(message.ToolCallId)); 0 <= i && event.Entry != "" {
			row := group.rows[i].withTool(func(tool *SidecarThreadToolView) {
				tool.CanReadOutput = true
				if !event.Untrusted {
					sidecarThreadSetRefusal(tool, sidecarThreadTextOf(message.Content))
				}
			})
			self.calls[message.ToolCallId].applyTo(row, row.Tool)
			row.output = sidecarThreadNodeRef{runId: self.runId, itemId: event.Entry}
			row.Untrusted = event.Untrusted
			self.setRowWithLock(group, row)
		}
		self.nameLastWithLock(group, event.Entry)
	default:
		// a message of a role that is not drawn is an entry all the same
		if n := len(self.groups); 0 < n && self.groups[n-1] != self.writing {
			self.nameLastWithLock(self.groups[n-1], event.Entry)
		} else if event.Entry != "" {
			group := self.addGroupWithLock("")
			group.ended = true
			self.nameWithLock(group, event.Entry)
		}
	}
}

// Names the entry a group is in the record as.
func (self *sidecarThreadLive) nameWithLock(group *sidecarThreadGroup, itemId string) {
	if itemId == "" {
		return
	}
	group.itemId = itemId
	for i, row := range group.rows {
		row = row.copied()
		row.node.itemId = itemId
		group.rows[i] = row
		self.changedWithLock(row)
	}
	self.nameLastWithLock(group, itemId)
}

// Names the last entry of a group, a call's result. Its place is the group's.
func (self *sidecarThreadLive) nameLastWithLock(group *sidecarThreadGroup, itemId string) {
	if itemId == "" {
		return
	}
	group.lastItemId = itemId
	if _, ok := self.itemPlaces[itemId]; !ok {
		self.itemIds = append(self.itemIds, itemId)
	}
	self.itemPlaces[itemId] = group.place
	if self.settings.EntryLimit < len(self.itemIds) {
		// a quarter at once, so that this is rare
		n := max(self.settings.EntryLimit/4, 1)
		for _, forgottenId := range self.itemIds[:n] {
			self.forgottenPlace = max(self.forgottenPlace, self.itemPlaces[forgottenId])
			delete(self.itemPlaces, forgottenId)
		}
		self.itemIds = slices.Clone(self.itemIds[n:])
		// a note without the entries it stands among has no place
		self.notes = slices.DeleteFunc(slices.Clone(self.notes), func(note *SidecarThreadRow) bool {
			return note.order.place <= self.forgottenPlace
		})
	}
}

func (self *sidecarThreadLive) lastGroupWithLock(is func(group *sidecarThreadGroup) bool) *sidecarThreadGroup {
	for i := len(self.groups) - 1; 0 <= i; i -= 1 {
		if is(self.groups[i]) {
			return self.groups[i]
		}
	}
	return nil
}

// The newest group with the call.
func (self *sidecarThreadLive) callGroupWithLock(callId string) *sidecarThreadGroup {
	return self.lastGroupWithLock(func(group *sidecarThreadGroup) bool {
		_, ok := group.callBlocks[callId]
		return ok
	})
}

// An answer ended: its text as the message has it, in the rows it was written in.
func (self *sidecarThreadLive) answeredWithLock(event *sidecarThreadEvent, message *sidecarThreadMessage) {
	group := self.writing
	if group == nil {
		self.statusKey = ""
		group = self.addGroupWithLock(sidecarThreadRoleAssistant)
	}
	self.writing = nil
	group.ended = true
	// after the text and before the calls
	statusSub := int64(-1)
	if message != nil {
		heldRows := group.rows
		group.rows = nil
		for i, block := range sidecarThreadBlocksOf(message.Content) {
			kind := sidecarThreadBlockKind(block.Type)
			switch {
			case kind != "":
				text := block.Text
				if kind == SidecarThreadThinking {
					text = block.Thinking
				}
				for j, piece := range sidecarThreadPieces(sidecarShownText(text)) {
					row := self.addRowWithLock(group, kind, sidecarThreadPieceKey(i, j), sidecarThreadSubOf(i, j))
					row.Continues = 0 < j
					row.TimeMillis = message.Timestamp
					if held := sidecarRowIndex(heldRows, row.Key); 0 <= held {
						row.text = sidecarTextOf(piece).following(&heldRows[held].text)
					} else {
						row.text = sidecarTextOf(piece)
					}
				}
				statusSub = sidecarThreadSubOf(i+1, 0) - 1
			case block.Type == sidecarThreadBlockToolCall && block.Id != "":
				group.callBlocks[block.Id] = i
				group.openCallIds[block.Id] = true
			}
		}
		for _, held := range heldRows {
			switch {
			case held.Tool != nil:
				// it began before the message ended: now its place is known
				row := held.copied()
				row.order.sub = sidecarThreadSubOf(group.callBlocks[row.Tool.CallId], 0)
				group.rows = append(group.rows, row)
				self.changedWithLock(row)
			case sidecarRowIndex(group.rows, held.Key) < 0:
				self.removedWithLock(held.Key)
			}
		}
	} else {
		for i, row := range group.rows {
			if row.Writing {
				row = row.copied()
				row.Writing = false
				group.rows[i] = row
				self.changedWithLock(row)
			}
			if row.Tool == nil {
				statusSub = max(statusSub, row.order.sub+1)
			}
		}
	}
	clear(group.writers)
	self.nameWithLock(group, event.Entry)

	status := &SidecarThreadStatusView{NanoUsd: self.pendingNanoUsd, RunNanoUsd: self.runNanoUsd}
	if message != nil {
		status.Model = sidecarThreadWords(message.Model)
	}
	status.Model = cmp.Or(status.Model, self.pendingModel)
	status.ModelName = sidecarModelShownName(nil, status.Model)
	status.setServed(self.servedBy[status.Model])
	status.setMeter(self.meter)
	self.pendingNanoUsd, self.pendingModel = 0, ""
	self.statusKey = self.addNoteWithLock(&SidecarThreadRow{Kind: SidecarThreadStatus, Status: status}, group, statusSub).Key
}

func (self *SidecarThreadStatusView) setMeter(meter *sidecarThreadMeter) {
	if meter != nil && (0 < meter.MentorConsults || 1 < meter.Attempt) {
		self.MentorCount = meter.MentorConsults
		self.MentorNanoUsd = meter.MentorNanoUsd
		self.Attempt = meter.Attempt
	}
}

// The block of a call that began before its message said where it is.
const sidecarThreadLateBlockIndex = 1 << 20

func (self *sidecarThreadLive) toolWithLock(event *sidecarThreadEvent) {
	callId := event.ToolCallId
	if callId == "" {
		return
	}
	group := self.callGroupWithLock(callId)
	key := sidecarThreadCallKey(callId)
	index := -1
	if group != nil {
		index = sidecarRowIndex(group.rows, group.key+":"+key)
	}
	if index < 0 {
		if group == nil {
			group = self.writing
		}
		if n := len(self.groups); group == nil && 0 < n && self.groups[n-1].role == sidecarThreadRoleAssistant {
			group = self.groups[n-1]
		}
		if group == nil {
			group = self.addGroupWithLock(sidecarThreadRoleAssistant)
			group.ended = true
		}
		if _, ok := group.callBlocks[callId]; !ok {
			// after all that is written of the message, until its end says where
			group.callBlocks[callId] = sidecarThreadLateBlockIndex + len(group.callBlocks)
			group.openCallIds[callId] = true
		}
		// what is used from here on is the next answer's
		self.statusKey = ""
		row := self.addRowWithLock(group, SidecarThreadTool, key, sidecarThreadSubOf(group.callBlocks[callId], 0))
		row.Tool = sidecarThreadToolOf(callId, event.ToolName, event.CommandTool, event.Args)
		self.calls[callId].applyTo(row, row.Tool)
		index = len(group.rows) - 1
	}
	held := group.rows[index]
	row := held.withTool(func(*SidecarThreadToolView) {})
	switch event.Type {
	case sidecarThreadEventToolUpdate:
		if event.PartialResult != nil {
			sidecarThreadSetOutput(row, row.Tool, sidecarThreadTextOf(event.PartialResult.Content))
			row.Tool.OutputByteCount = -1
		}
	case sidecarThreadEventToolEnd:
		result := sidecarThreadContent{}
		row.Tool.State = SidecarThreadToolDone
		if event.IsError {
			row.Tool.State = SidecarThreadToolFailed
		}
		if event.DurationMs != nil && 0 <= *event.DurationMs {
			row.Tool.DurationMillis = *event.DurationMs
		}
		if 0 < len(event.Result) && sidecarThreadDecode(event.Result, &result) {
			text := sidecarThreadTextOf(result.Content)
			sidecarThreadSetOutput(row, row.Tool, text)
			sidecarThreadSetDetails(row.Tool, self.runId, result.Details)
			self.mails.setMail(row, event.ToolName, event.CommandTool, result.Details)
		}
		self.calls[callId].applyTo(row, row.Tool)
	}
	self.setRowWithLock(group, row)
}

// What a job or a parked approval says of a call, over the call's own result.
func (self *sidecarThreadCallState) applyTo(row *SidecarThreadRow, tool *SidecarThreadToolView) {
	if self == nil {
		return
	}
	if self.parked {
		tool.ParkedOn = self.parkedOn
		tool.Needs, tool.NeedsOf = "", ""
		if self.outcome == "" || self.outcome == "changed" || self.needs == SidecarThreadNeedsPrivateInputNotHere {
			tool.Needs, tool.NeedsOf = self.needs, self.needsOf
		}
		tool.ApprovalId = self.approvalId
		tool.ParkedOutcome = self.outcome
		switch self.outcome {
		case "", "changed":
			tool.State = SidecarThreadToolParked
		case "ran":
			tool.State = SidecarThreadToolDone
		default:
			tool.State = SidecarThreadToolFailed
		}
	}
	if self.jobId == "" {
		return
	}
	tool.JobId = self.jobId
	tool.JobReason = self.reason
	tool.JobError = self.errorText
	tool.QueuedMillis = self.queued
	tool.DurationMillis = self.elapsed
	switch {
	case !self.ended && self.status == "queued":
		tool.State = SidecarThreadToolQueued
	case !self.ended:
		tool.State = SidecarThreadToolBackground
	case self.stopReason == "stopped":
		tool.State = SidecarThreadToolStopped
	case self.stopReason == "failed" || self.stopReason == "timed_out":
		tool.State = SidecarThreadToolFailed
	default:
		tool.State = SidecarThreadToolDone
	}
	if self.hasOutput {
		// the job tells an excerpt, and not how much there is
		sidecarThreadSetOutput(row, tool, self.output)
		tool.OutputByteCount = -1
	}
}

// The state kept for a call, made where there is none.
func (self *sidecarThreadLive) callStateWithLock(callId string) *sidecarThreadCallState {
	if state := self.calls[callId]; state != nil {
		return state
	}
	state := &sidecarThreadCallState{callId: callId}
	self.calls[callId] = state
	self.callIds = append(self.callIds, callId)
	for i := 0; self.settings.CallLimit < len(self.callIds) && i < len(self.callIds)-1; {
		held := self.calls[self.callIds[i]]
		if held.jobId != "" && !held.ended || held.parked && (held.outcome == "" || held.outcome == "changed") {
			// still at work or waiting
			i += 1
			continue
		}
		delete(self.calls, self.callIds[i])
		self.callIds = slices.Delete(self.callIds, i, i+1)
	}
	return state
}

// Shows a call's state on its row, which may be in the list's window alone.
func (self *sidecarThreadLive) callChangedWithLock(state *sidecarThreadCallState) {
	if group := self.callGroupWithLock(state.callId); group != nil {
		if i := sidecarRowIndex(group.rows, group.key+":"+sidecarThreadCallKey(state.callId)); 0 <= i {
			row := group.rows[i].withTool(func(*SidecarThreadToolView) {})
			state.applyTo(row, row.Tool)
			self.setRowWithLock(group, row)
			return
		}
	}
	held := *state
	self.changedCalls = append(self.changedCalls, &held)
}

// A job's report: the newest revision counts, in whatever order they come.
func (self *sidecarThreadLive) jobWithLock(event *sidecarThreadEvent) {
	if event.Job == "" || event.Call == "" {
		return
	}
	state := self.callStateWithLock(event.Call)
	if state.jobId == event.Job && event.Revision <= state.revision {
		return
	}
	ended := event.Type == sidecarThreadEventJobEnd
	next := sidecarThreadCallState{
		callId:     state.callId,
		jobId:      event.Job,
		revision:   event.Revision,
		status:     event.Status,
		reason:     sidecarThreadWords(event.Why),
		stopReason: event.StopReason,
		errorText:  sidecarThreadWords(event.Error),
		queued:     max(event.QueuedMs, 0),
		elapsed:    max(event.ElapsedMs, 0),
		ended:      ended,
		output:     state.output,
		hasOutput:  state.hasOutput,
		parked:     state.parked,
		parkedOn:   state.parkedOn,
		needs:      state.needs,
		needsOf:    state.needsOf,
		approvalId: state.approvalId,
		outcome:    state.outcome,
	}
	if event.Output != "" {
		next.output, next.hasOutput = sidecarShownText(event.Output), true
	}
	*state = next
	self.callChangedWithLock(state)
}

// What a call waits for. An id that this release has no name for is none.
func sidecarThreadNeedsOf(need string, needOf string) (string, string) {
	switch need {
	case SidecarThreadNeedsFile, SidecarThreadNeedsDisclosure:
		return need, sidecarExactText(needOf)
	case SidecarThreadNeedsApproval, SidecarThreadNeedsPrivateInput, SidecarThreadNeedsPrivateInputNotHere,
		SidecarThreadNeedsConnection, SidecarThreadNeedsConfirmation:
		return need, ""
	}
	return "", ""
}

// A call waits, for an approval mostly, while the agent goes on, or that ended.
func (self *sidecarThreadLive) parkedWithLock(event *sidecarThreadEvent) {
	parked := event.Parked
	if parked == nil || parked.Call == "" {
		return
	}
	state := self.callStateWithLock(parked.Call)
	state.parked = true
	state.parkedOn = sidecarThreadWords(parked.WaitingOn)
	state.needs, state.needsOf = sidecarThreadNeedsOf(parked.Need, parked.NeedOf)
	state.approvalId = ""
	if strings.Trim(parked.Approval, "0-") != "" {
		state.approvalId = parked.Approval
	}
	state.outcome = ""
	if event.Type == sidecarThreadEventCallResumed {
		state.outcome = sidecarThreadWords(parked.Outcome)
	}
	self.callChangedWithLock(state)
	if parked.ChangedFrom != "" {
		self.changeApprovalWithLock(parked.ChangedFrom, func(approval *SidecarThreadApprovalView) {
			approval.Changed = true
			approval.State = cmp.Or(approval.State, "changed")
		})
	}
	// one whose effect changed since the person saw it is asked again: it names the
	// new approval, which waits
	waits := state.outcome == "" || state.outcome == "changed"
	self.changeApprovalWithLock(state.approvalId, func(approval *SidecarThreadApprovalView) {
		approval.CallId = parked.Call
		approval.Parked = waits
		if !waits && state.outcome != "ran" {
			// its own answer, if one came, says more
			approval.State = cmp.Or(approval.State, state.outcome)
		}
	})
}

func (self *sidecarThreadLive) approvalAskedWithLock(event *sidecarThreadEvent) {
	if event.ApprovalId == "" || self.approvalWithLock(event.ApprovalId) != nil {
		return
	}
	approval := &SidecarThreadApprovalView{
		ApprovalId:   event.ApprovalId,
		ApprovalKind: sidecarThreadWords(event.Kind),
		// all of it, however long: the person approves what is written here
		Text:      sidecarShownText(event.Text),
		Shortened: event.Text == "" || 0 < event.Omitted,
		Tainted:   event.Tainted,
		Evidence:  sidecarThreadWordList(event.Evidence),
		// the snapshot has them, once they are read
		AnswerDevices: NewStringList(),
	}
	approval.addPage(event.Page, event.deviceNames)
	self.awaitWithLock(&SidecarThreadRow{
		Kind:      SidecarThreadApproval,
		Untrusted: event.Tainted,
		Approval:  approval,
	})
}

// The parts of the request's page as the card draws them; empty for an event
// without one, or with one this app cannot read, which its Text then says.
func (self *SidecarThreadApprovalView) addPage(encoded json.RawMessage, deviceNames map[sidecar.Id]string) {
	sent := &sidecar.ApprovalPage{}
	if len(encoded) == 0 || json.Unmarshal(encoded, sent) != nil {
		sent = &sidecar.ApprovalPage{}
	}
	page := sidecarApprovalPageOf(sent, nil)
	self.Worded = page.Worded && !self.Shortened
	self.Subject = sidecarShownText(page.Subject)
	self.Meanings = sidecarApprovalNotesShown(page.Meanings, deviceNames)
	self.Warnings = sidecarApprovalNotesShown(page.Warnings, deviceNames)
	self.Reasons = sidecarApprovalNotesShown(page.Reasons, deviceNames)
	self.Fields, self.SupportFields = NewSidecarApprovalFieldList(), NewSidecarApprovalFieldList()
	self.Fields.addShown(page.Fields, deviceNames)
	self.SupportFields.addShown(page.SupportFields, deviceNames)
	self.UseCount, self.Template = int64(sent.Uses), sent.Template
}

// The row of an approval, waiting or not.
func (self *sidecarThreadLive) approvalWithLock(approvalId string) *SidecarThreadRow {
	is := func(row *SidecarThreadRow) bool {
		return row.Approval != nil && row.Approval.ApprovalId == approvalId
	}
	if row := self.waitingWithLock(is); row != nil {
		return row
	}
	if i := slices.IndexFunc(self.notes, is); 0 <= i {
		return self.notes[i]
	}
	return nil
}

func (self *sidecarThreadLive) changeApprovalWithLock(approvalId string, change func(approval *SidecarThreadApprovalView)) {
	held := self.approvalWithLock(approvalId)
	if held == nil {
		return
	}
	row := held.copied()
	approval := *held.Approval
	change(&approval)
	row.Approval = &approval
	switch {
	case held.Approval.State != "":
		self.setNoteWithLock(row)
	case approval.State != "":
		self.resolveWithLock(held, func(resolved *SidecarThreadRow) { resolved.Approval = &approval })
	default:
		self.setWaitingWithLock(held, row)
	}
}

// Holds a row that waits on the person apart from the others, with its place among
// them for when it no longer does.
func (self *sidecarThreadLive) awaitWithLock(row *SidecarThreadRow) {
	self.place += 1
	row.Key = fmt.Sprintf("n%d", self.place)
	row.RunId = self.runId
	row.node.runId = self.runId
	row.order = sidecarThreadOrder{isLive: true, place: self.place}
	self.statusKey = ""
	self.waitingVersion += 1
	row.Version = self.waitingVersion
	self.waiting = append(slices.Clone(self.waiting), row)
}

func (self *sidecarThreadLive) waitingWithLock(is func(row *SidecarThreadRow) bool) *SidecarThreadRow {
	if i := slices.IndexFunc(self.waiting, is); 0 <= i {
		return self.waiting[i]
	}
	return nil
}

func (self *sidecarThreadLive) setWaitingWithLock(held *SidecarThreadRow, row *SidecarThreadRow) {
	self.waitingVersion += 1
	row.Version = self.waitingVersion
	self.waiting = slices.Clone(self.waiting)
	self.waiting[slices.Index(self.waiting, held)] = row
}

// Moves a row that waits no more to its place among the others.
func (self *sidecarThreadLive) resolveWithLock(held *SidecarThreadRow, change func(row *SidecarThreadRow)) {
	row := held.copied()
	change(row)
	waiting := slices.Clone(self.waiting)
	self.waiting = slices.Delete(waiting, slices.Index(waiting, held), slices.Index(waiting, held)+1)
	at := len(self.notes)
	for 0 < at && row.order.compare(&self.notes[at-1].order) < 0 {
		at -= 1
	}
	self.notes = slices.Insert(self.notes, at, row)
	self.changedWithLock(row)
}

func (self *sidecarThreadLive) agentEndedWithLock(event *sidecarThreadEvent) {
	attempt := 0
	if self.meter != nil {
		attempt = self.meter.Attempt
	}
	if result := sidecarThreadResultOf(event, attempt); result != nil {
		self.statusKey = ""
		self.addNoteWithLock(&SidecarThreadRow{Kind: SidecarThreadResult, Result: result}, nil, 0)
	} else {
		// with no card to list them, each problem is a line
		for _, left := range event.LeftOpen {
			if title := sidecarThreadWords(left.Title); left.Kind == "problem" && strings.TrimSpace(title) != "" {
				self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLineProblem, Text: title}).Untrusted = left.Untrusted
			}
		}
	}
	if notStored := event.NotStored; 0 < notStored.Count {
		self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLineNotesNotStored, Detail: notStored.why(), First: notStored.Count})
	}
	for _, wait := range event.LongWaits {
		on, callId := strings.TrimSpace(sidecarThreadWords(wait.On)), strings.TrimSpace(sidecarThreadWords(wait.Call))
		if on == "" || wait.DurationMs < sidecarThreadLongWaitMillis {
			continue
		}
		self.addLineWithLock(&SidecarThreadLineView{
			What: SidecarThreadLineWaited, Text: on, Detail: callId, First: wait.DurationMs, WaitCause: strings.TrimSpace(wait.Cause),
		}).Untrusted = true
	}
}

func (self *sidecarThreadLive) compactedWithLock(event *sidecarThreadEvent) {
	self.compacting = false
	self.removeNoteWithLock(self.compactingKey)
	self.compactingKey = ""
	if event.Aborted {
		return
	}
	if text := sidecarThreadWords(event.ErrorMessage); text != "" {
		self.addLineWithLock(&SidecarThreadLineView{What: SidecarThreadLineCompactFailed, Text: text, FailedId: sidecarThreadFailedId(event.ErrorMessage)})
		return
	}
	result := struct {
		TokensBefore         int64 `json:"tokensBefore"`
		EstimatedTokensAfter int64 `json:"estimatedTokensAfter"`
	}{}
	if 0 < len(event.Result) {
		sidecarThreadDecode(event.Result, &result)
	}
	self.addEntryWithLock(SidecarThreadLine, event.Entry).Line = &SidecarThreadLineView{
		What:   SidecarThreadLineCompacted,
		First:  max(result.TokensBefore, 0),
		Second: max(result.EstimatedTokensAfter, 0),
	}
}

// Who ran a model, as the check of a call to it said.
type sidecarThreadServed struct {
	label        string
	tierId       string
	providerName string
	holderText   string
}

func (self *sidecarThreadLive) setServedWithLock(event *sidecarThreadEvent) {
	// a run uses a handful of models
	model := sidecarThreadWords(event.Model)
	if _, isHeld := self.servedBy[model]; !isHeld && 64 <= len(self.servedBy) {
		return
	}
	served := sidecarThreadServed{
		label: sidecarThreadWords(event.Label), tierId: sidecarModelTierIdOf(sidecar.ModelTier(event.Tier)),
		// what the check couldn't show of the machine's GPUs stands beside who holds it
		holderText: sidecarThreadWords(sidecarModelFacts(event.Holder, sidecar.AttestGpuNotesText(sidecar.AttestGpuNotesOfEvent(event.Result)))),
	}
	if event.Provider != "" {
		served.providerName = sidecarThreadWords(sidecarModelProviderNameOf(event.Provider))
	}
	self.servedBy[model] = served
}

func (self *SidecarThreadStatusView) setServed(served sidecarThreadServed) {
	self.Label, self.TierId, self.ProviderName, self.HolderText = served.label, served.tierId, served.providerName, served.holderText
}

// What calls cost: it is the last answer's until something came after it, and
// else the next one's.
func (self *sidecarThreadLive) usedWithLock(event *sidecarThreadEvent) {
	self.runNanoUsd = event.RunNanoUsd
	if event.TurnMeter != nil {
		self.meter = event.TurnMeter
	}
	held := self.noteWithLock(self.statusKey)
	if held == nil {
		self.pendingNanoUsd += event.ChargeNanoUsd
		self.pendingModel = cmp.Or(sidecarThreadWords(event.Model), self.pendingModel)
		return
	}
	row := held.copied()
	status := *held.Status
	status.NanoUsd += event.ChargeNanoUsd
	status.RunNanoUsd = event.RunNanoUsd
	status.setMeter(event.TurnMeter)
	row.Status = &status
	self.setNoteWithLock(row)
}

// A card for a report that follows the last one seen of the same run, the run's
// first among them. After a gap what changed is not known, so there is none.
func (self *sidecarThreadLive) workedWithLock(event *sidecarThreadEvent) {
	work, ok := sidecarThreadWorkOf(event)
	if !ok {
		return
	}
	held := self.work
	if held != nil && held.run == event.Run && event.Revision <= held.revision {
		// progress within a report already seen
		return
	}
	self.work = &sidecarThreadWorkCursor{run: event.Run, revision: event.Revision, work: work}
	var before *sidecarThreadWork
	switch {
	case held != nil && held.run == event.Run && event.Revision == held.revision+1:
		before = held.work
	case event.Revision != 1:
		return
	}
	if plan := sidecarThreadPlanOf(before, work); plan != nil {
		self.statusKey = ""
		self.addNoteWithLock(&SidecarThreadRow{Kind: SidecarThreadPlan, Plan: plan}, nil, 0)
	}
}

// A plan's step by its title: the core names it by the id the agent gave it, which shows only where the plan that has
// it was not seen.
func (self *sidecarThreadLive) stepTitleWithLock(stepId string) string {
	if self.work != nil && self.work.work != nil {
		for i := range self.work.work.Steps {
			if step := &self.work.work.Steps[i]; step.Id == stepId && strings.TrimSpace(step.Title) != "" {
				return step.Title
			}
		}
	}
	return sidecarThreadWords(stepId)
}

func (self *sidecarThreadLive) waitWithLock(event *sidecarThreadEvent) {
	wait := &sidecarThreadWaiting{}
	if len(event.Wait) == 0 || !sidecarThreadDecode(event.Wait, wait) || wait.Id == 0 {
		return
	}
	waits := slices.DeleteFunc(slices.Clone(self.waits), func(held *SidecarThreadWait) bool { return held.id == wait.Id })
	if wait.Phase == "start" {
		waits = append(waits, &SidecarThreadWait{
			Cause:          sidecarThreadWords(wait.Cause),
			On:             sidecarThreadWords(wait.On),
			Holds:          sidecarThreadWords(wait.Holds),
			CallId:         wait.Call,
			StartedMillis:  sidecarThreadTimeMillisOf(wait.Started),
			DeadlineMillis: sidecarThreadTimeMillisOf(wait.Deadline),
			AtDeadline:     sidecarThreadWords(wait.Default),
			id:             wait.Id,
		})
	}
	if over := len(waits) - self.settings.WaitLimit; 0 < over {
		waits = waits[over:]
	}
	self.waits = waits
}

// Lets go of the oldest groups the record holds, down to three quarters of the
// limits, and of the oldest notes.
func (self *sidecarThreadLive) letGoWithLock() {
	rowCount, textByteCount := 0, 0
	for _, group := range self.groups {
		rowCount += len(group.rows)
		for _, row := range group.rows {
			textByteCount += row.text.byteCount
		}
	}
	rowLimit, textByteLimit := self.settings.LiveRowLimit, self.settings.LiveTextByteLimit
	if rowLimit < rowCount || textByteLimit < textByteCount || rowLimit < len(self.groups) {
		rowLimit, textByteLimit = rowLimit*3/4, textByteLimit*3/4
		// the groups up to end go: the last of them names the entry the record is
		// read up to
		end := 0
		groupCount := len(self.groups)
		for i, group := range self.groups {
			if rowCount <= rowLimit && textByteCount <= textByteLimit && groupCount <= rowLimit || !group.ended ||
				0 < len(group.openCallIds) || i == len(self.groups)-1 {
				break
			}
			groupCount -= 1
			rowCount -= len(group.rows)
			for _, row := range group.rows {
				textByteCount -= row.text.byteCount
			}
			if group.lastItemId != "" || self.noRecord {
				end = i + 1
			}
		}
		if 0 < end {
			self.dropGroupsWithLock(end)
		}
	}
	if over := len(self.notes) - self.settings.NoteLimit; 0 < over {
		self.notes = slices.Clone(self.notes[over:])
	}
}

func (self *sidecarThreadLive) dropGroupsWithLock(end int) {
	self.floorItemId = self.groups[end-1].lastItemId
	self.floorPlace = self.groups[end-1].place
	self.groups = slices.Clone(self.groups[end:])
	if self.noRecord {
		// the messages these stand among are gone for good
		self.notes = slices.DeleteFunc(slices.Clone(self.notes), func(note *SidecarThreadRow) bool {
			return note.order.place <= self.floorPlace
		})
	}
}

// The rows of the events as they are at one moment, beside which a page reads the
// record.
type sidecarThreadLiveView struct {
	runId   string
	agentId string
	// the record is read up to this entry, "" for a run that had none
	floorItemId string
	floorPlace  int64
	// or, for a run with no agent here, to its end; or not at all
	isRecord bool
	noRecord bool
	// where the events began
	beginItemId string
	beginPlace  int64
	// oldest first: the rows after the floor, and the notes, which can be before it
	rows []*SidecarThreadRow
}

func (self *sidecarThreadLive) view() *sidecarThreadLiveView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	view := &sidecarThreadLiveView{
		runId:       self.runId,
		agentId:     self.agentId,
		floorItemId: self.floorItemId,
		floorPlace:  self.floorPlace,
		isRecord:    self.isRecord,
		noRecord:    self.noRecord,
		beginItemId: self.beginItemId,
		beginPlace:  self.beginPlace,
		rows:        slices.Clone(self.notes),
	}
	for _, group := range self.groups {
		view.rows = append(view.rows, group.rows...)
	}
	slices.SortStableFunc(view.rows, compareSidecarThreadRows)
	return view
}

// The place an entry's rows were shown at, false for one no event named or that
// was forgotten. inOrder is false for one from before events were missed: its
// rows keep their keys, and are ordered by the record.
func (self *sidecarThreadLive) placeOf(itemId string) (place int64, inOrder bool, ok bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	place, ok = self.itemPlaces[itemId]
	return place, self.beginPlace < place, ok
}

// The newest entry shown at place or before it, for reading the record from a row
// that it does not hold; "" for none.
func (self *sidecarThreadLive) itemAt(place int64) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	foundId, foundPlace := self.beginItemId, self.beginPlace
	if place <= self.beginPlace {
		// from before events were missed
		foundId, foundPlace = "", -1
	}
	for _, itemId := range self.itemIds {
		if itemPlace := self.itemPlaces[itemId]; foundPlace < itemPlace && itemPlace <= place {
			foundId, foundPlace = itemId, itemPlace
		}
	}
	return foundId
}

// What is known of a call beside its result, nil for nothing.
func (self *sidecarThreadLive) stateOf(callId string) *sidecarThreadCallState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if state := self.calls[callId]; state != nil {
		held := *state
		return &held
	}
	return nil
}

// Whether newer rows can be read from row on: the entries after it are still known
// by the places they were shown at.
func (self *sidecarThreadLive) knowsAfter(row *SidecarThreadRow) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !row.order.isLive || max(self.forgottenPlace, self.beginPlace) < row.order.place
}

// The run the thread is of, whether it is all the record's, and whether its agent
// ended.
type sidecarThreadRun struct {
	runId    string
	isRecord bool
	closed   bool
}

func (self *sidecarThreadLive) run() sidecarThreadRun {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return sidecarThreadRun{runId: self.runId, isRecord: self.isRecord, closed: self.closed}
}

// The size of what is held, for a test.
func (self *sidecarThreadLive) held() (rowCount int, textByteCount int, noteCount int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, group := range self.groups {
		rowCount += len(group.rows)
		for _, row := range group.rows {
			textByteCount += row.text.byteCount
		}
	}
	return rowCount, textByteCount, len(self.notes)
}
