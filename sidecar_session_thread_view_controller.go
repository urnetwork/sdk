//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_view_controller.go -- one run's thread (DESIGN-COMPUTE.md,
// 7.6, 7.11 and 24.5): the text of its session from the first message to the word
// the model is writing now, however long it is.
//
// How an app uses it:
//
//	open      OpenSessionThreadViewController(api, agentId, runId). agentId "" is
//	          for a run that has no agent here, such as one from the history: its
//	          record is shown and nothing follows it. runId "" is the agent's own
//	          run. Start when the thread is shown, Stop when it is hidden, Close at
//	          the end. Started again it goes on from where it was. Once another
//	          member signs in it shows nothing, and the app opens another.
//	draw      At ThreadChanged, take GetSnapshotSince(version) with the version of
//	          the last one, and apply it in order: List.Edits to the rows, whose new
//	          ones are Rows; then Texts to the texts, kept by row key beside the
//	          rows. A growing answer brings one text edit with what is new, and no
//	          row. The older row is first. List.Reset says to begin from nothing.
//	scroll    SetAtNewest(true) while the newest row is in sight, else false. The
//	          thread follows the newest text only while it is true. LoadOlder near
//	          the first row and LoadNewer near the last, when List says that there
//	          is more. GoToNewest is the button that jumps down, which an app shows
//	          while it is not at the newest.
//	waiting   Snapshot.Waiting has the approvals and dialogs that wait on the
//	          person, whole. Show them apart from the rows, such as over the prompt.
//	          They come with each snapshot: one with the Key and Version of the last
//	          is the same, so an app reads its text again only when it changed.
//	          Once answered they are rows, at the place where they were asked.
//	          Answer them with SidecarHarness.RespondUi and Sidecar's approvals.
//	others'   OpenHarnessThreadViewController(api, harnessId, agentId, runId) is the
//	          same thread for an agent on another device or in an enclave. It opens
//	          the session itself and lets go of it at Close. Snapshot.Can says what the
//	          composer may offer, for any agent: nothing before the thread has opened,
//	          so keep the composer's place. LinkErrorId says why nothing follows, also when the
//	          record is shown; Refresh tries again. Incomplete is one quiet line, that
//	          earlier messages are not here yet. Say, StopTurn and AnswerDialog tell such
//	          an agent something, and Snapshot.Told what became of it.
//	output    A tool's row has the end of its output. ReadOutput reads any part of
//	          the whole, into Snapshot.Output.
//
// A row is told apart by Kind, and each kind's own part says what to draw. All
// that Kind, State, What and Gone can be are constants: the words are the app's.
// All texts are others' (sidecar_session_thread_rows.go): never markup.
//
// The rows are the events' at the newest end and the record's before it. Which is
// which cannot be seen, and an entry has one key in both. Rows with what a
// record does not hold, which are costs, approvals, dialogs, plans and results,
// are there while this controller is open, and not in a thread opened again.
//
// What an open thread holds is bounded, whatever the session's length: a window of
// rows and the newest end (sidecarThreadSettings). The one thing that is not is
// the message being written, which is as long as a model can make it.

import (
	"context"
	"errors"
	"sync"
	"time"
)

// How a thread follows its run (SidecarThreadSnapshot.Follow).
const (
	// events come as they are made
	SidecarThreadLive = "live"
	// the agent's Sidecar cannot be reached now, and is asked again
	SidecarThreadReconnecting = "reconnecting"
	// the run has no agent on this device: what is shown is its record
	SidecarThreadRecorded = "recorded"
	// the link to the other device ended: what was shown stays, until Close
	SidecarThreadEnded = "ended"
)

// Why nothing follows an agent on another device or in an enclave
// (SidecarThreadSnapshot.LinkErrorId). With no record here either it is also the
// Read's ErrorId, with the state unavailable.
//
// Of a device it can also be why this one may not open it, as SidecarHarnesses' links say it: a SidecarHarnessDeniedBy*
// value, a SidecarUnlock* value where the person was asked for this computer's unlock and it did not come,
// SidecarErrorUnsupported from an older ur, or SidecarReadNotAllowed for a ur of another member's. Refresh asks again.
const (
	// the other device needs an update before it can show a session this long
	SidecarThreadLinkOlder = "harness_older"
	// it cannot be reached now
	SidecarThreadLinkNotAnswering = "harness_not_answering"
	// the enclave is stopped, and for want of credit, or by a hold on the network's
	// compute, where that is known
	SidecarThreadLinkStopped       = "harness_stopped"
	SidecarThreadLinkStoppedCredit = "harness_stopped_credit"
	SidecarThreadLinkStoppedHold   = "harness_stopped_hold"
	// this device may not attach to it
	SidecarThreadLinkDenied = "harness_denied"
	// it answers, and has the session no more: the record is all of it
	SidecarThreadLinkSessionEnded = "session_ended"
)

// What the person can tell the agent of a thread now, by SidecarHarness's calls.
// None of it before the thread is open, where nothing follows, or while the agent's
// Sidecar is not reached.
type SidecarThreadCan struct {
	Prompt bool `json:"prompt"`
	// Steer and FollowUp
	Steer bool `json:"steer"`
	Stop  bool `json:"stop"`
	// RespondUi, for a dialog in Waiting
	Answer bool `json:"answer"`
	// StopJob, for a tool's row that has a JobId and is queued or in the background, and TakeBack, for a row of Queued that says so. For the
	// bot's own session both are SidecarBotRunViewController's
	StopJob  bool `json:"stop_job"`
	TakeBack bool `json:"take_back"`
}

// What a thread shows. Immutable. Version rises with every change.
type SidecarThreadSnapshot struct {
	Version int64  `json:"version"`
	AgentId string `json:"agent_id"`
	RunId   string `json:"run_id"`
	// the thread's first page
	Read *SidecarReadState `json:"read"`
	// a SidecarThread* value
	Follow string `json:"follow"`
	// a SidecarThreadLink* value or one of those named with them, "" for none
	LinkErrorId string `json:"link_error_id"`
	// what the person can tell the agent
	Can *SidecarThreadCan `json:"can"`
	// what became of it: Say, StopTurn and AnswerDialog (sidecar_session_thread_tell.go)
	Told *SidecarThreadTold `json:"told"`
	// the session's files can be opened on its own device alone, as SidecarSessionJoin says it: offer no file, change or
	// editor of it
	FilesElsewhere bool `json:"files_elsewhere"`

	List  *SidecarListWindow    `json:"list"`
	Rows  *SidecarThreadRowList `json:"rows"`
	Texts *SidecarTextEditList  `json:"texts"`
	// What waits on the person, oldest first, all of them each time. Their Kind
	// is SidecarThreadApproval or SidecarThreadRequest
	Waiting *SidecarThreadRowList `json:"waiting"`

	// a turn is under way
	Running    bool `json:"running"`
	Compacting bool `json:"compacting"`
	// the agent closed: nothing more comes
	Closed bool `json:"closed"`
	// what the run cost so far
	RunNanoUsd int64 `json:"run_nano_usd"`
	// messages the person sent that the agent has not taken yet
	Steering *StringList `json:"steering"`
	FollowUp *StringList `json:"follow_up"`
	// the same, one by one in the order in which the agent is given them, other people's and agents' too. Empty with Steering or FollowUp
	// not empty: the session's device is from before it, and none can be taken back
	Queued *SidecarQueuedMessageList `json:"queued"`
	// what became of StopJob and TakeBack (sidecar_run_acts.go)
	Acts *SidecarRunActs `json:"acts"`
	// what the run waits for now
	Waits *SidecarThreadWaitList `json:"waits"`

	// the person is at the newest end, as SetAtNewest and the loads say
	AtNewest bool `json:"at_newest"`
	// older text is with the agent's Sidecar, which is from an earlier version and
	// cannot page it: only what came since the thread opened is shown
	OlderUnavailable bool `json:"older_unavailable"`
	// earlier messages are not here yet: the vault was not read to its end, or a text
	// could not be fetched
	Incomplete bool `json:"incomplete"`
	// what the thread read so far holds of devices that were removed before any device of the person had checked it: one
	// row for each device, drawn once above the thread. It can be read and copied, and nothing goes on from it
	NotChecked *SidecarThreadNotCheckedList `json:"not_checked"`

	// the last ReadOutput; nil for none
	Output *SidecarThreadOutput `json:"output"`

	// "Stop asking in this session", which a card in Waiting offers where its
	// warning is act_offline: a SidecarThreadStopAsking* value, "" for none
	StopAskingId string `json:"stop_asking_id"`
}

// Something a run waits for.
type SidecarThreadWait struct {
	// why, as the core names it, what it waits on, and what that holds up
	Cause string `json:"cause"`
	On    string `json:"on"`
	Holds string `json:"holds"`
	// the call that waits; "" for none
	CallId        string `json:"call_id"`
	StartedMillis int64  `json:"started_millis"`
	// when it ends by itself, 0 for never, and what happens then
	DeadlineMillis int64  `json:"deadline_millis"`
	AtDeadline     string `json:"at_deadline"`

	id uint64
}

type SidecarThreadWaitList struct {
	exportedList[*SidecarThreadWait]
}

func NewSidecarThreadWaitList() *SidecarThreadWaitList {
	return &SidecarThreadWaitList{
		exportedList: *newExportedList[*SidecarThreadWait](),
	}
}

// A range of a tool's whole output, which ReadOutput asked for.
type SidecarThreadOutput struct {
	// the tool's row, and the byte asked from
	Key    string `json:"key"`
	Offset int64  `json:"offset"`
	// loading, content, failed or empty, as SidecarReadState has them
	State string `json:"state"`
	Text  string `json:"text"`
	// where the text after this one begins; ByteCount when this is the last
	NextOffset int64 `json:"next_offset"`
	ByteCount  int64 `json:"byte_count"`
	// a SidecarThreadGone* reason for one that cannot be read, else ""
	Gone string `json:"gone"`
}

type SidecarThreadListener interface {
	ThreadChanged()
}

type sidecarThreadState struct {
	read     sidecarRead
	window   sidecarWindow[SidecarThreadRow]
	runId    string
	follow   string
	facts    *sidecarThreadFacts
	pages    sidecarThreadRecordFacts
	atNewest bool
	output   *SidecarThreadOutput
	// the devices that can answer an approval (sidecar_session_thread_answer.go)
	answerDevices sidecarAnswerDevices
	// the approvals whose answers wait to be sent (sidecar_session_thread_unsent.go)
	unsentAnswers []string
	// the thread was opened once. Until then nothing says whether there is an agent
	// to tell anything
	isOpen bool
	// what the thread's start said (sidecarThreadStart)
	linkErrorId string
	isBehind    bool
	promptOnly  bool
	// what became of StopAskingAway, and whether the source can take it
	stopAskingId  string
	canStopAsking bool
	told          SidecarThreadTold
	acts          sidecarRunActsState

	filesElsewhere bool
}

// See SidecarThreadCan. An agent that closed is told nothing.
func (self *sidecarThreadState) can() *SidecarThreadCan {
	follows := self.isOpen && self.follow == SidecarThreadLive && !self.facts.closed
	return &SidecarThreadCan{
		Prompt: follows,
		Steer:  follows && !self.promptOnly,
		Stop:   follows && !self.promptOnly,
		Answer: follows && !self.promptOnly,

		StopJob:  follows && !self.promptOnly,
		TakeBack: follows && !self.promptOnly,
	}
}

// A thread's controller. Safe for concurrent use.
type SidecarSessionThreadViewController struct {
	*sidecarView[sidecarThreadState]
	settings *sidecarThreadSettings
	source   sidecarThreadSource
	agentId  string
	// as asked: "" for the agent's own
	runId string
	// the other controllers of its Sidecar, nil for none
	recordNews *sidecarRecordNews

	live  *sidecarThreadLive
	pages *sidecarThreadPages
	list  *sidecarList[sidecarThreadState, SidecarThreadRow]
	hold  sidecarThreadHold

	// the rest is the goroutine's own: the read of events, and of an output
	follows sidecarViewAsks
	outputs sidecarViewAsks
	// what the person asked of the agent's session, each to its end
	stopSends sidecarViewSends
	says      sidecarViewSends
	stops     sidecarViewSends
	acts      sidecarViewSends
	// the devices that can answer an approval, and the approval they were read for
	answers    sidecarViewAsks
	answersFor string
	// ends the listening for answers that wait to be sent, nil for none
	unsentEnd func()
	// the messages that agents read (sidecar_session_thread_mail.go)
	mailAsks sidecarViewAsks
	// the thread began, and has all events up to after, unless some were missed
	began  bool
	missed bool
	after  uint64
	// what the start that it began with said of its events (sidecarThreadStart)
	restartCount int
	// reads of events that failed in a row, and when the last one brought some
	failures int
	toldAt   time.Time
	// the network was asked for what is not on this device since Start; how many times in a row that failed since, and
	// the pause before it is asked again
	askedOnline    bool
	onlineFailures int
	onlineRetries  sidecarViewAsks
	// the person's redactions (sidecar_session_thread_redacted.go): the ask for them, how many the source has told of,
	// whether that failed last, and the number of the last event that told of one
	redacts        sidecarViewAsks
	redactedCount  int
	redactedFailed bool
	redactedSeq    uint64
}

func newSidecarSessionThreadViewController(
	ownerCtx context.Context,
	source sidecarThreadSource,
	agentId string,
	runId string,
	settings *sidecarThreadSettings,
	viewSettings *sidecarViewSettings,
	listSettings *sidecarListSettings,
	member sidecarViewMember,
) *SidecarSessionThreadViewController {
	self := &SidecarSessionThreadViewController{
		settings: settings,
		source:   source,
		agentId:  agentId,
		runId:    runId,
		live:     newSidecarThreadLive(settings),

		redactedCount: sidecarThreadRedactedUnknown,
	}
	self.pages = &sidecarThreadPages{
		source:     source,
		live:       self.live,
		settings:   settings,
		wantOnline: func() { self.do(self.readOnline) },
		wasOnline:  func(err error) { self.do(func() { self.onlineRead(err) }) },
	}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarThreadState{
		runId:         runId,
		follow:        SidecarThreadLive,
		facts:         &sidecarThreadFacts{},
		atNewest:      true,
		canStopAsking: sidecarThreadCanStopAsking(source),
	}, sidecarViewHooks[sidecarThreadState]{
		member: member,
		left: func(state *sidecarThreadState) {
			state.read.hidden = SidecarReadNotAllowed
			self.live.mails.forget()
			if linked, ok := source.(interface{ close() }); ok {
				// it is another person's from here on
				go linked.close()
			}
		},
		start: self.start,
		stop:  self.stop,
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarThreadState, SidecarThreadRow]{
		source:   self.pages,
		settings: listSettings,
		windowOf: func(state *sidecarThreadState) *sidecarWindow[SidecarThreadRow] { return &state.window },
		readOf:   func(state *sidecarThreadState) *sidecarRead { return &state.read },
		compare:  compareSidecarThreadRows,
		setFacts: func(state *sidecarThreadState, facts any) {
			state.pages = facts.(sidecarThreadRecordFacts)
		},
		answeredRows: self.showMails,
	})
	return self
}

func (self *SidecarSessionThreadViewController) AddListener(listener SidecarThreadListener) Sub {
	return self.listen(listener.ThreadChanged)
}

// All that is shown.
func (self *SidecarSessionThreadViewController) GetSnapshot() *SidecarThreadSnapshot {
	return self.GetSnapshotSince(0)
}

// What is shown, with List, Rows and Texts as what changed since the snapshot with
// version, the one the app holds.
func (self *SidecarSessionThreadViewController) GetSnapshotSince(version int64) *SidecarThreadSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarThreadRow]
	if held != nil {
		heldWindow = &held.window
	}
	rows := NewSidecarThreadRowList()
	told := state.told
	snapshot := &SidecarThreadSnapshot{
		Version:          nowVersion,
		AgentId:          self.agentId,
		RunId:            state.runId,
		Read:             state.read.snapshot(),
		Follow:           state.follow,
		LinkErrorId:      state.linkErrorId,
		Can:              state.can(),
		Told:             &told,
		FilesElsewhere:   state.filesElsewhere,
		List:             sidecarListWindowOf(&state.window, heldWindow, rows.Add),
		Rows:             rows,
		Texts:            sidecarTextEditsOf(&state.window, heldWindow),
		Waiting:          NewSidecarThreadRowList(),
		Running:          state.facts.running,
		Compacting:       state.facts.compacting,
		Closed:           state.facts.closed,
		RunNanoUsd:       state.facts.runNanoUsd,
		Steering:         NewStringList(),
		FollowUp:         NewStringList(),
		Queued:           NewSidecarQueuedMessageList(),
		Acts:             state.acts.snapshot(),
		Waits:            NewSidecarThreadWaitList(),
		AtNewest:         state.atNewest,
		OlderUnavailable: state.pages.unavailable,
		Incomplete:       state.pages.incomplete || state.isBehind,
		NotChecked:       NewSidecarThreadNotCheckedList(),
		Output:           state.output,
		StopAskingId:     state.stopAsking(),
	}
	for _, row := range state.facts.waiting {
		snapshot.Waiting.Add(state.waitingRowOf(row))
	}
	snapshot.Steering.addAll(state.facts.steering...)
	snapshot.FollowUp.addAll(state.facts.followUp...)
	snapshot.Queued.addAll(state.facts.queued...)
	snapshot.Waits.addAll(state.facts.waits...)
	snapshot.NotChecked.addAll(state.pages.notChecked...)
	return snapshot
}

// Shows the next older rows: the app is near the first of those it has.
func (self *SidecarSessionThreadViewController) LoadOlder() {
	self.do(func() {
		self.list.loadOlder()
		self.showAtNewest()
	})
}

// Shows the next newer rows, which made room for older ones.
func (self *SidecarSessionThreadViewController) LoadNewer() {
	self.do(func() {
		rows := self.list.window().rows
		if n := len(rows); 0 < n && !self.live.knowsAfter(rows[n-1]) {
			// too long ago to be read on from here
			self.list.openNewest()
		} else {
			self.list.loadNewer()
		}
		self.showAtNewest()
	})
}

// Goes to the newest text and follows it.
func (self *SidecarSessionThreadViewController) GoToNewest() {
	self.do(func() {
		if self.list.window().hasNewer {
			self.list.openNewest()
		} else {
			self.list.setAtNewest(true)
		}
		self.showAtNewest()
	})
}

// Whether the newest row is in sight, as the app scrolls.
func (self *SidecarSessionThreadViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		self.list.setAtNewest(atNewest)
		self.showAtNewest()
	})
}

func (self *SidecarSessionThreadViewController) showAtNewest() {
	self.change(func(state *sidecarThreadState) { state.atNewest = self.list.atNewest })
}

// Reads what is shown again, for the person's Retry or pull: from the network too.
func (self *SidecarSessionThreadViewController) Refresh() {
	self.do(func() {
		self.pages.goOnline()
		self.live.mails.forgetMissing()
		if state := self.current(); self.began && state.read.hidden == "" {
			self.list.refresh(true)
			if state.linkErrorId != "" {
				// the other device is tried again
				self.failures = 0
				self.open()
			}
			return
		}
		self.change(func(state *sidecarThreadState) {
			state.read.hidden = ""
			state.read.begin(true)
		})
		self.failures = 0
		self.open()
	})
}

// Reads the output of a tool's row from a byte on, 0 for its start, into the
// snapshot's Output. The last one asked for counts.
func (self *SidecarSessionThreadViewController) ReadOutput(key string, offset int64) {
	self.do(func() { self.readOutput(key, offset) })
}

func (self *SidecarSessionThreadViewController) readOutput(key string, offset int64) {
	output := &SidecarThreadOutput{Key: key, Offset: max(offset, 0), State: SidecarReadLoading}
	row := self.list.row(key)
	if row == nil || row.Tool == nil || row.output == (sidecarThreadNodeRef{}) {
		self.outputs.drop()
		output.State, output.Gone = SidecarReadFailed, SidecarThreadGoneAway
		self.setOutput(output)
		return
	}
	self.setOutput(output)
	ref := row.output
	sidecarViewAsk(self.sidecarView, &self.outputs, func(ctx context.Context) (*sidecarThreadOutputRange, error) {
		return self.pages.readOutput(ctx, ref, output.Offset)
	}, func(read *sidecarThreadOutputRange, err error) {
		answered := *output
		switch {
		case err != nil:
			answered.State = SidecarReadFailed
		case read.gone != "":
			answered.State, answered.Gone = SidecarReadFailed, read.gone
		case read.text == "" && read.byteCount == 0:
			answered.State = SidecarReadEmpty
		default:
			answered.State = SidecarReadContent
			answered.Text = read.text
		}
		if err == nil {
			answered.NextOffset, answered.ByteCount = read.nextOffset, read.byteCount
		}
		self.setOutput(&answered)
	})
}

// Lets go of the output read.
func (self *SidecarSessionThreadViewController) CloseOutput() {
	self.do(func() {
		self.outputs.drop()
		self.setOutput(nil)
	})
}

func (self *SidecarSessionThreadViewController) setOutput(output *SidecarThreadOutput) {
	self.change(func(state *sidecarThreadState) { state.output = output })
}

func (self *SidecarSessionThreadViewController) start() {
	self.askedOnline = false
	self.onlineFailures = 0
	self.pages.takeOnline()
	self.failures = 0
	self.answersFor = ""
	self.live.mails.forgetMissing()
	self.hold.begin()
	self.keep(self.recordNews.listen(self, self.recordCame))
	self.followUnsentAnswers()
	self.followRedactions()
	self.open()
}

func (self *SidecarSessionThreadViewController) stop() {
	self.hold.end()
	self.endUnsentAnswers()
	if output := self.current().output; output != nil && output.State == SidecarReadLoading {
		self.setOutput(nil)
	}
}

// What opening a thread read.
type sidecarThreadOpened struct {
	start  *sidecarThreadStart
	events *sidecarThreadEvents
	// the events follow the last one the thread has
	goesOn bool
}

// Opens the thread and reads its first events with it, so that its first page has
// both. One that was shown before goes on after the last event it has, while the
// agent has all of those after it.
func (self *SidecarSessionThreadViewController) open() {
	wait := self.waitBeforeRead()
	after := self.after
	goesOn := self.began && !self.missed
	restartCount := self.restartCount
	run := self.live.run()
	runId := self.runId
	if runId == "" {
		runId = run.runId
	}
	sidecarViewAsk(self.sidecarView, &self.follows, func(ctx context.Context) (*sidecarThreadOpened, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return nil, err
		}
		start, release, err := self.source.open(ctx, self.agentId, runId)
		if err != nil {
			return nil, err
		}
		self.hold.keep(release)
		self.nameDevices(ctx, start.standing)
		opened := &sidecarThreadOpened{start: start, goesOn: goesOn && start.runId == run.runId &&
			start.isRecord == (run.isRecord || run.closed) && start.restartCount == restartCount}
		switch {
		case start.isRecord:
			opened.events = &sidecarThreadEvents{}
			return opened, nil
		case opened.goesOn:
			opened.events, err = self.source.events(ctx, start.agentId, after, false)
			if err == nil && !opened.events.gap {
				self.nameDevices(ctx, opened.events.events)
				return opened, nil
			}
			opened.goesOn = false
		}
		opened.events, err = self.source.events(ctx, start.agentId, start.after, false)
		if err != nil {
			return nil, err
		}
		self.nameDevices(ctx, opened.events.events)
		return opened, nil
	}, func(opened *sidecarThreadOpened, err error) {
		if err != nil {
			self.openFailed(err)
			return
		}
		if opened.start.linkErrorId != "" && self.began && !self.live.run().isRecord {
			// what the events said stays: the record may not have all of it yet
			self.linkEnded(opened.start.linkErrorId)
			return
		}
		if self.isRedactedBy(opened.events) {
			// what was read before that event may hold the value
			self.redacted()
			return
		}
		follow := SidecarThreadLive
		if opened.start.isRecord {
			follow = SidecarThreadRecorded
		}
		self.change(func(state *sidecarThreadState) {
			state.isOpen = true
			if state.runId != opened.start.runId {
				state.stopAskingId = ""
			}
			state.runId = opened.start.runId
			state.follow = follow
			state.linkErrorId = opened.start.linkErrorId
			state.isBehind = opened.start.isBehind
			state.promptOnly = opened.start.promptOnly
			if linked, ok := self.source.(interface{ areFilesElsewhere() bool }); ok {
				state.filesElsewhere = linked.areFilesElsewhere()
			}
		})
		if opened.events.gap {
			// its newest events are gone already, so it is asked again more slowly
			self.failures += 1
		} else {
			self.failures = 0
		}
		self.after = opened.events.next
		if opened.goesOn {
			self.applied(self.live.apply(opened.events.events))
			self.list.refresh(false)
		} else {
			self.live.begin(opened.start)
			self.pages.begin()
			// the page reads these rows with the record's, so that both come at once
			changes := self.live.apply(opened.events.events)
			self.change(func(state *sidecarThreadState) { state.facts = changes.facts })
			self.readAnswerDevices()
			self.followUnsentAnswers()
			first := !self.began
			self.began = true
			self.missed = false
			self.restartCount = opened.start.restartCount
			if first || self.list.atNewest {
				self.list.openNewest()
			} else {
				self.list.refresh(false)
			}
		}
		if !opened.start.isRecord {
			self.goOn(opened.start.agentId, opened.events)
		}
	})
}

// The thread could not be opened. What is held stays, and it is tried again,
// unless the reason is one that stays: then for Refresh or the next Start.
func (self *SidecarSessionThreadViewController) openFailed(err error) {
	self.failures += 1
	var readError *sidecarReadError
	stays := errors.As(err, &readError) && readError.state != ""
	self.change(func(state *sidecarThreadState) {
		state.follow = SidecarThreadReconnecting
		if stays && readError.id != "" {
			state.follow, state.linkErrorId = SidecarThreadEnded, readError.id
		}
		if !stays && self.began {
			return
		}
		if state.read.fail(err, self.list.answeredAt) {
			state.window = sidecarWindow[SidecarThreadRow]{}
			state.facts = &sidecarThreadFacts{}
		}
	})
	if stays {
		self.missed = true
		self.forgetState()
		return
	}
	self.open()
}

// Reads the events after those just applied, for as long as the thread is shown.
func (self *SidecarSessionThreadViewController) goOn(agentId string, applied *sidecarThreadEvents) {
	if applied.gap {
		// what was missed is in the record by now
		self.missed = true
		self.open()
		return
	}
	if applied.ended {
		self.linkEnded(applied.linkErrorId)
		return
	}
	if applied.closed {
		self.applied(self.live.end())
		return
	}
	wait := self.waitBeforeRead()
	after := self.after
	sidecarViewAsk(self.sidecarView, &self.follows, func(ctx context.Context) (*sidecarThreadEvents, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return nil, err
		}
		events, err := self.source.events(ctx, agentId, after, true)
		if err == nil {
			self.nameDevices(ctx, events.events)
		}
		return events, err
	}, func(events *sidecarThreadEvents, err error) {
		if err != nil {
			// the agent may have ended or moved on meanwhile, which opening tells
			self.openFailed(err)
			return
		}
		self.failures = 0
		if 0 < len(events.events) {
			self.toldAt = time.Now()
		}
		if !events.gap {
			self.after = events.next
			if self.isRedactedBy(events) {
				self.redacted()
				return
			}
			self.applied(self.live.apply(events.events))
		}
		self.goOn(agentId, events)
	})
}

// The link to another device ended for a reason that stays, until Refresh or the next
// Start. Nothing that waited on the person can be answered.
func (self *SidecarSessionThreadViewController) linkEnded(linkErrorId string) {
	self.applied(self.live.lost())
	// a link after this one tells all of it again
	self.missed = true
	self.change(func(state *sidecarThreadState) {
		state.follow = SidecarThreadEnded
		state.linkErrorId = linkErrorId
	})
}

// The record has more now than when a page was read from it, or shows other texts. Safe to call from any
// goroutine.
func (self *SidecarSessionThreadViewController) recordCame() {
	self.do(func() {
		if self.began && self.current().read.hidden == "" {
			self.list.refresh(false)
		}
	})
}

// How long the next read of events waits: not at all after a quiet time, and
// longer after each one that failed.
func (self *SidecarSessionThreadViewController) waitBeforeRead() time.Duration {
	if self.failures == 0 {
		return max(self.settings.EventInterval-time.Since(self.toldAt), 0)
	}
	return self.waitAfter(self.failures)
}

// The pause after so many failures in a row, from 1.
func (self *SidecarSessionThreadViewController) waitAfter(failures int) time.Duration {
	wait := self.settings.RetryInterval
	for i := 1; i < failures && wait < self.settings.RetryIntervalMax; i += 1 {
		wait *= 2
	}
	return min(wait, self.settings.RetryIntervalMax)
}

// Shows what events changed.
func (self *SidecarSessionThreadViewController) applied(changes *sidecarThreadChanges) {
	if 0 < len(changes.rows) {
		self.list.put(changes.rows...)
	}
	if 0 < len(changes.removedKeys) {
		self.list.remove(changes.removedKeys...)
	}
	for _, state := range changes.calls {
		// its message left the live end, so its row is in the window or in none
		for _, held := range self.list.window().rows {
			if held.Tool != nil && held.Tool.CallId == state.callId {
				row := held.withTool(func(*SidecarThreadToolView) {})
				state.applyTo(row, row.Tool)
				self.list.put(row)
				break
			}
		}
	}
	self.change(func(state *sidecarThreadState) { state.facts = changes.facts })
	self.readAnswerDevices()
	self.followUnsentAnswers()
	self.showMails()
}

// Reads what is shown again with the network, once for each time the thread is
// shown: this device did not hold all of it.
func (self *SidecarSessionThreadViewController) readOnline() {
	if !self.askedOnline {
		self.askedOnline = true
		self.pages.goOnline()
		self.list.refresh(false)
	}
}

// The network was asked for what this device does not hold. Where that failed, as on a
// device that has only just started, it is asked again more and more rarely while the
// thread is shown. An answer without a text is final until Refresh or the next Start.
func (self *SidecarSessionThreadViewController) onlineRead(err error) {
	self.onlineRetries.drop()
	if err == nil {
		self.onlineFailures = 0
		return
	}
	self.onlineFailures += 1
	wait := self.waitAfter(self.onlineFailures)
	sidecarViewAsk(self.sidecarView, &self.onlineRetries, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, sidecarViewWait(ctx, wait)
	}, func(_ struct{}, err error) {
		if err == nil {
			self.askedOnline = false
			self.readOnline()
		}
	})
}

// Holds the agent's events while the thread is shown. An open that answers after
// that ended is let go of at once. Safe for concurrent use.
type sidecarThreadHold struct {
	stateLock sync.Mutex
	shown     bool
	release   func()
}

func (self *sidecarThreadHold) begin() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.shown = true
}

func (self *sidecarThreadHold) end() {
	self.set(false, nil)
}

// Holds by release in place of the one before.
func (self *sidecarThreadHold) keep(release func()) {
	self.set(true, release)
}

func (self *sidecarThreadHold) set(isKeep bool, release func()) {
	released := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if isKeep && !self.shown {
			return release
		}
		held := self.release
		self.release = release
		self.shown = isKeep
		return held
	}()
	if released != nil {
		released()
	}
}
