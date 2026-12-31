//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_rows.go -- what a session's thread is made of: its rows,
// and how text, a diff and a tool's output are brought to the size a row holds.
//
// Every text here was written by a model, a tool, a web page or a message, and is
// cleaned of what could disguise it (sidecarShownText). An app shows it as text,
// never as markup, a link it opens by itself, or its own words. What an app says
// in its own words comes as a constant.

import (
	"cmp"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
)

// The kinds of a row (SidecarThreadRow.Kind). Keep these untyped so gomobile
// exports them on every app platform.
const (
	// a message to the agent
	SidecarThreadUser = "user"
	// the agent's answer
	SidecarThreadAnswer = "answer"
	// what the model thought before it
	SidecarThreadThinking = "thinking"
	// one tool call: Tool
	SidecarThreadTool = "tool"
	// after an answer, its model and what it cost: Status
	SidecarThreadStatus = "status"
	// an action the person approves: Approval
	SidecarThreadApproval = "approval"
	// a dialog of the run: Request
	SidecarThreadRequest = "request"
	// the agent changed its plan: Plan
	SidecarThreadPlan = "plan"
	// an independent check of the work: Review
	SidecarThreadReview = "review"
	// what a run ended with: Result
	SidecarThreadResult = "result"
	// one line in the app's words: Line
	SidecarThreadLine = "line"
	// a message whose text cannot be shown: Gone
	SidecarThreadGone = "gone"
)

// Why a row has no text (SidecarThreadRow.Gone).
const (
	SidecarThreadGoneErased = "erased"
	// a device that was removed since erased it, and no device can check that it might (GoneDevice): the text is kept and
	// not shown, until the person erases it for good
	SidecarThreadGoneHidden = "hidden"
	// dropped to keep within the storage's limit
	SidecarThreadGoneExpired = "expired"
	// it is not on this device, and could not be fetched. One that failed is fetched again by itself while the thread is
	// shown; Refresh asks at once
	SidecarThreadGoneAway = "away"
	// it failed a check, so it is not shown
	SidecarThreadGoneInvalid = "invalid"
)

// What a line says (SidecarThreadLineView.What).
const (
	// a warning about the chosen model: Text
	SidecarThreadLinePickWarning = "pick_warning"
	// a step left the first pass for later: Text is its title, and Detail why
	SidecarThreadLinePlanCut    = "plan_cut"
	SidecarThreadLineCompacting = "compacting"
	// from First tokens to about Second, 0 for not known
	SidecarThreadLineCompacted     = "compacted"
	SidecarThreadLineCompactFailed = "compact_failed"
	SidecarThreadLineAborted       = "aborted"
	// a problem the run reported: Text. Untrusted when outside content named it
	SidecarThreadLineProblem = "problem"
	// the run waited for Text, for First milliseconds
	SidecarThreadLineWaited = "waited"
	// the run ended on an error: Text
	SidecarThreadLineFailed = "failed"
	// the call is made again: attempt First of Second
	SidecarThreadLineRetrying = "retrying"
	// an agent it started, or that ended: Text is its name. Detail is the name of
	// the device or the cloud computer that a started one runs on, "" for this one
	SidecarThreadLineSpawned = "spawned"
	SidecarThreadLineExited  = "exited"
	// the plan's limit was reached: Text is the plan, First when it ends in
	// milliseconds since 1970, and Second 1 when the run waits for that
	SidecarThreadLinePlanLimit = "plan_limit"
	// a provider chosen for always answers this once, and nothing was saved: Text is its name. In a browser only
	SidecarThreadLineProviderOnce = "provider_once"
	// the agent ended with its Sidecar
	SidecarThreadLineEnded = "ended"
	// First notes of the run aren't in the person's memory: Detail is why, a
	// SidecarThreadNotes* value
	SidecarThreadLineNotesNotStored = "notes_not_stored"
)

// Why a run's notes aren't in the person's memory.
const (
	// it wasn't read to its end in time, over many versions of another device
	SidecarThreadNotesNotRead = "memory_not_read"
	// it couldn't be reached, or any other reason
	SidecarThreadNotesUnavailable = "memory_unavailable"
)

// Where a tool call is (SidecarThreadToolView.State).
const (
	SidecarThreadToolRunning = "running"
	SidecarThreadToolDone    = "done"
	SidecarThreadToolFailed  = "failed"
	// it goes on while the agent works on something else
	SidecarThreadToolBackground = "background"
	// it waits for its turn
	SidecarThreadToolQueued = "queued"
	// it waits for an approval, and the agent goes on meanwhile
	SidecarThreadToolParked = "parked"
	// the run ended, or was stopped, before it answered
	SidecarThreadToolStopped = "stopped"
)

// What a parked tool call waits for, or a failed one was refused for want of (SidecarThreadToolView.Needs), by the core's
// own ids (sidecar.HarnessCallNeed). Keep these untyped so gomobile exports them on every app platform.
const (
	// ApprovalId names it
	SidecarThreadNeedsApproval = "approval"
	// a value the person types into the private dialog (T42) of the device that runs the agent: no other device takes it
	SidecarThreadNeedsPrivateInput = "private_input"
	// the call was refused, since that device has no such dialog or can't check that it is the person
	SidecarThreadNeedsPrivateInputNotHere = "private_input_not_here"
	// the end of the person's own edit of the file NeedsOf
	SidecarThreadNeedsFile = "file"
	// the person's reading of the disclosure NeedsOf
	SidecarThreadNeedsDisclosure = "disclosure"
	// a service connected on the device that runs the agent
	SidecarThreadNeedsConnection = "connection"
	// a yes in a dialog, which is no approval
	SidecarThreadNeedsConfirmation = "confirmation"
)

// The sizes of what a row holds. They are what a screen can use of it: the whole
// is in the session, read by ReadOutput.
const (
	// A long message is cut into rows, each one ending after the first line that
	// ends past the least and before the most, so that a row is drawn at once.
	sidecarThreadPieceMinByteCount = 28 * 1024
	sidecarThreadPieceMaxByteCount = 32 * 1024
	// the end of a tool's output
	sidecarThreadOutputByteCount = 32 * 1024
	sidecarThreadOutputLineCount = 200
	// the start of a diff
	sidecarThreadDiffByteCount = 32 * 1024
	sidecarThreadDiffLineCount = 200
	// a tool call's one line
	sidecarThreadSummaryCharCount = 120
	// names, notes and lines of others' words
	sidecarThreadLineByteCount = 4 * 1024
)

// One entry of the thread. Immutable. Its text is not in it: Texts brings it, by
// Key, so text that grows does not draw the row again.
type SidecarThreadRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarThread* kind
	Kind string `json:"kind"`
	// when it was written, 0 while it is
	TimeMillis int64 `json:"time_millis"`
	// the run it is of: a session shows the runs it continues as well
	RunId string `json:"run_id"`
	// its text goes on from the row before it: a long message in rows
	Continues bool `json:"continues"`
	// it is being written
	Writing bool `json:"writing"`
	// a person wrote this message, not a program, a job or another agent
	Person bool `json:"person"`
	// a teammate wrote it, whom the person gave this session to for a while, and their name, "" where nobody knows it. Never
	// with Person: it is another person's text, drawn without links, commands or markup
	IsGuest   bool   `json:"is_guest"`
	GuestName string `json:"guest_name"`
	// it holds text from outside, which the run read
	Untrusted bool `json:"untrusted"`
	// a SidecarThreadGone* reason for a row with no text, else ""
	Gone string `json:"gone"`
	// with SidecarThreadGoneHidden the device that erased it, by its name or the start of its id, else "".
	// SidecarHiddenTextsViewController has both answers to it
	GoneDevice string `json:"gone_device"`
	// it is from a device that was removed before any device of the person had checked it. SidecarThreadSnapshot's
	// NotChecked says so once for all of them: an app marks no row
	NotChecked bool `json:"not_checked"`
	// the files that a finished answer names, in its order and each once, for
	// FileEditorViewController's Show; nil for none. Untrusted: the text stays
	// text, and a person opens one by a row of its own
	Files *StringList `json:"files"`
	// what the record keeps of it, for SidecarRecordEraseViewController's OpenMessage with RunId; "" while there is
	// nothing to erase: not in the record yet, or gone from it
	EntryIds string `json:"entry_ids"`

	// the one its Kind names; the others are nil
	Tool     *SidecarThreadToolView     `json:"tool"`
	Status   *SidecarThreadStatusView   `json:"status"`
	Approval *SidecarThreadApprovalView `json:"approval"`
	Request  *SidecarThreadRequestView  `json:"request"`
	Plan     *SidecarThreadPlanView     `json:"plan"`
	Review   *SidecarThreadReviewView   `json:"review"`
	Result   *SidecarThreadResultView   `json:"result"`
	Line     *SidecarThreadLineView     `json:"line"`

	order sidecarThreadOrder
	node  sidecarThreadNodeRef
	// a tool call's result, whose text ReadOutput reads
	output sidecarThreadNodeRef
	// the message a mail_read read
	mail sidecarThreadMailRef
	// GoneDevice's id
	goneDeviceId string
	text         sidecarText
}

func (self *SidecarThreadRow) rowKey() string {
	return self.Key
}

func (self *SidecarThreadRow) rowVersion() *int64 {
	return &self.Version
}

func (self *SidecarThreadRow) rowText() *sidecarText {
	return &self.text
}

type SidecarThreadRowList struct {
	exportedList[*SidecarThreadRow]
}

func NewSidecarThreadRowList() *SidecarThreadRowList {
	return &SidecarThreadRowList{
		exportedList: *newExportedList[*SidecarThreadRow](),
	}
}

// Where a row stands in the thread.
type sidecarThreadOrder struct {
	// 0 for the run shown, -1 for the run it continues, and so on back
	depth int
	// told by events since the thread opened, after all that was in the record
	isLive bool
	// the record's sequence number, or the count of what the events told
	place int64
	// within one message: its blocks, their pieces, and the lines after it
	sub int64
}

// The place of a piece of a message's block, and of the call that is one.
func sidecarThreadSubOf(blockIndex int, pieceIndex int) int64 {
	return int64(blockIndex)*sidecarThreadBlockSubCount + int64(pieceIndex)
}

func compareSidecarThreadRows(a *SidecarThreadRow, b *SidecarThreadRow) int {
	return a.order.compare(&b.order)
}

func (self *sidecarThreadOrder) compare(other *sidecarThreadOrder) int {
	isLive := func(order *sidecarThreadOrder) int {
		if order.isLive {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(self.depth, other.depth), cmp.Compare(isLive(self), isLive(other)),
		cmp.Compare(self.place, other.place), cmp.Compare(self.sub, other.sub))
}

// The rows of one block of a message, and what comes after all of them.
const sidecarThreadBlockSubCount = 1 << 20

// Where a row's message is in the record. Empty for one that is in none.
type sidecarThreadNodeRef struct {
	runId string
	// the id the message's entry carries, which its event names as well
	itemId string
	// its place, once it was read from the record; seq 0 for none
	seq     uint64
	entryId string
}

// One tool call.
type SidecarThreadToolView struct {
	CallId string `json:"call_id"`
	Name   string `json:"name"`
	// what it is called with, in one line; "" for a command that may hold a file
	Summary string `json:"summary"`
	// a SidecarThreadTool* state
	State string `json:"state"`
	// how long it ran, -1 when that is not known
	DurationMillis int64 `json:"duration_millis"`
	// the row's text is the end of its output: the lines before that, and the
	// whole output's size, each -1 when that is not known
	OmittedLineCount int   `json:"omitted_line_count"`
	OutputByteCount  int64 `json:"output_byte_count"`
	// ReadOutput can read the whole of it
	CanReadOutput bool `json:"can_read_output"`
	// what an edit changed; nil for none
	Diff *SidecarThreadDiff `json:"diff"`
	// what a web search found; nil for none
	Search *SidecarThreadSearch `json:"search"`
	// the message that mail_read read; nil for another call, one that failed, and
	// one whose message can't be shown. With it the app leaves Summary out, which
	// is the message's id
	Mail *SidecarThreadMail `json:"mail"`
	// the events that a call was to add to the person's calendar and ur did not, since
	// no linked calendar takes changes; nil for every other call
	CalendarNotAdded *SidecarThreadCalendarNotAdded `json:"calendar_not_added"`
	// a job in the background: why it runs there, how it ended or what failed,
	// and how long it waited
	JobId        string `json:"job_id"`
	JobReason    string `json:"job_reason"`
	JobError     string `json:"job_error"`
	QueuedMillis int64  `json:"queued_millis"`
	// a SidecarThreadNeeds* while it is parked, or once it was refused for want of
	// it; "" for another call, and where the harness is of a release that tells
	// none: then it waits for something
	Needs   string `json:"needs"`
	NeedsOf string `json:"needs_of"`
	// what it is parked for in the core's own English, not to be shown where Needs
	// says it; the approval among that if it is one; and what became of it once
	// that was decided: ran, changed, refused, denied, expired or withdrawn
	ParkedOn      string `json:"parked_on"`
	ApprovalId    string `json:"approval_id"`
	ParkedOutcome string `json:"parked_outcome"`
}

// An edit's diff, from its start.
type SidecarThreadDiff struct {
	Lines *SidecarThreadDiffLineList `json:"lines"`
	// of the whole diff, whatever Lines holds
	AddedCount       int `json:"added_count"`
	RemovedCount     int `json:"removed_count"`
	OmittedLineCount int `json:"omitted_line_count"`
}

type SidecarThreadDiffLine struct {
	Added   bool   `json:"added"`
	Removed bool   `json:"removed"`
	Text    string `json:"text"`
}

type SidecarThreadDiffLineList struct {
	exportedList[*SidecarThreadDiffLine]
}

func NewSidecarThreadDiffLineList() *SidecarThreadDiffLineList {
	return &SidecarThreadDiffLineList{
		exportedList: *newExportedList[*SidecarThreadDiffLine](),
	}
}

// A message that an agent read, as the mail tool gave it and never as the agent
// tells of it (sidecar_session_thread_mail.go).
type SidecarThreadMail struct {
	// the address it came to, "dana@acme.ur.io": the app writes ur://mail/ before it
	Address string `json:"address"`
	// the sender's name, or their address where the message gives none
	Sender string `json:"sender"`
	// "" for none
	Subject string `json:"subject"`
}

// What a web search was asked and found (T12). It is never kept, so a thread
// opened again has none.
type SidecarThreadSearch struct {
	Objective string                         `json:"objective"`
	Queries   *StringList                    `json:"queries"`
	Results   *SidecarThreadSearchResultList `json:"results"`
	NanoUsd   int64                          `json:"nano_usd"`
	// who answered it, "" for not known, and the privacy tier it had then
	ProviderName string `json:"provider_name"`
	// the same as a SidecarModelSearchEngine* value, "" for not known
	EngineId string `json:"engine_id"`
	// who should have answered it before that and why they didn't, the first first
	PassedOver *SidecarThreadSearchPassedList `json:"passed_over"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// the disclosure the search names, whose words Disclosures() has; "" for none
	DisclosureId      string `json:"disclosure_id"`
	DisclosureVersion int64  `json:"disclosure_version"`
}

// Why a search went on to the next company (SidecarThreadSearchPassed.ReasonId).
// Nothing was paid to the one it left.
const (
	// it didn't answer, or not whole
	SidecarThreadSearchPassedUnavailable = "unavailable"
	// it takes no searches from here now
	SidecarThreadSearchPassedRefused = "refused"
	// too many searches at once
	SidecarThreadSearchPassedRateLimited = "rate_limited"
	// it asks more than the most that may be paid
	SidecarThreadSearchPassedPrice = "price"
	// it asks to be paid at an address that isn't its own
	SidecarThreadSearchPassedPayee = "payee"
	// its terms to be paid don't read
	SidecarThreadSearchPassedOffer = "offer"
	// URnetwork has turned searches with it off
	SidecarThreadSearchPassedClosed = "closed"
)

// A company that a search left for the next.
type SidecarThreadSearchPassed struct {
	EngineId     string `json:"engine_id"`
	ProviderName string `json:"provider_name"`
	// a SidecarThreadSearchPassed* value; any other is one of a newer daemon
	ReasonId string `json:"reason_id"`
}

type SidecarThreadSearchPassedList struct {
	exportedList[*SidecarThreadSearchPassed]
}

func NewSidecarThreadSearchPassedList() *SidecarThreadSearchPassedList {
	return &SidecarThreadSearchPassedList{exportedList: *newExportedList[*SidecarThreadSearchPassed]()}
}

type SidecarThreadSearchResult struct {
	Title string `json:"title"`
	// an https link the app may open when the person asks, or "": what the page
	// gave was no such link
	Url  string `json:"url"`
	Site string `json:"site"`
	// when it was published, as the page says; "" for not known
	Date    string `json:"date"`
	Excerpt string `json:"excerpt"`
}

type SidecarThreadSearchResultList struct {
	exportedList[*SidecarThreadSearchResult]
}

func NewSidecarThreadSearchResultList() *SidecarThreadSearchResultList {
	return &SidecarThreadSearchResultList{
		exportedList: *newExportedList[*SidecarThreadSearchResult](),
	}
}

// What an answer came from and cost.
type SidecarThreadStatusView struct {
	Model string `json:"model"`
	// the model as every screen names it, "" where Model is
	ModelName string `json:"model_name"`
	// the label its attestation gave: local, A1, A2, AP or none; "" for not known
	Label string `json:"label"`
	// the privacy tier that the answer's call had, a SidecarModelTier* value: a
	// later change of the company's tier or of the switches leaves it as it was. ""
	// where nothing says one, as for an answer of an older version
	TierId string `json:"tier_id"`
	// who ran the model, and who holds the machine, as far as anyone vouches, with
	// what is true of its GPUs
	ProviderName string `json:"provider_name"`
	HolderText   string `json:"holder_text"`
	// this answer's calls, and the run up to it
	NanoUsd    int64 `json:"nano_usd"`
	RunNanoUsd int64 `json:"run_nano_usd"`
	// a stronger model was asked, how often and for how much; and which try of
	// the work this is, 0 for the only one
	MentorCount   int   `json:"mentor_count"`
	MentorNanoUsd int64 `json:"mentor_nano_usd"`
	Attempt       int   `json:"attempt"`
}

// An action that waits for the person, or waited. While it waits its row is in
// the snapshot's Waiting, not among Rows.
type SidecarThreadApprovalView struct {
	ApprovalId string `json:"approval_id"`
	// the action's kind, as record.proto names it
	ApprovalKind string `json:"approval_kind"`
	// The whole of what is approved, as the core built it from the action. When
	// Shortened, it is not whole: the app must say so and open the approval
	// itself, and must not offer to approve it from here.
	Text      string `json:"text"`
	Shortened bool   `json:"shortened"`
	// The same by id, each as SidecarApprovalDetail has it, a device by its name, or
	// by the start of its id where that can't be read. Worded: these hold all that
	// Text does, and this app has words for every id in them, so the card draws no
	// Text. A calendar write is never Worded here, since only the approval itself has
	// its events.
	Worded        bool                      `json:"worded"`
	Subject       string                    `json:"subject"`
	Meanings      *SidecarApprovalNoteList  `json:"meanings"`
	Warnings      *SidecarApprovalNoteList  `json:"warnings"`
	Reasons       *SidecarApprovalNoteList  `json:"reasons"`
	Fields        *SidecarApprovalFieldList `json:"fields"`
	SupportFields *SidecarApprovalFieldList `json:"support_fields"`
	// a template covers this many acts; 1 for one act, 0 for no count
	UseCount int64 `json:"use_count"`
	Template bool  `json:"template"`
	// the run that asks has read content from outside, which may have led to it.
	// Say so on the card
	Tainted bool `json:"tainted"`
	// the ways a decision may come: device, presence, harness
	Evidence *StringList `json:"evidence"`
	// The member's other devices that can answer it, by name, the one added last first: to be named where this device
	// may not decide it, never as one that is on now. At most three, or two and AnswerDevicesMore: or another of the
	// person's devices. Empty where none is known, and then no device is named
	AnswerDevices     *StringList `json:"answer_devices"`
	AnswerDevicesMore bool        `json:"answer_devices_more"`
	// the person answered it on this device, and the answer goes out once it can. Say so, and offer no answer
	AnswerUnsent bool `json:"answer_unsent"`
	// "" while it waits, else approved, denied, expired, cancelled or resolved
	State string `json:"state"`
	// this device's own check decided it, not the person, and what it noted
	Automatic bool   `json:"automatic"`
	Note      string `json:"note"`
	// the call it holds, and whether the agent goes on meanwhile
	CallId string `json:"call_id"`
	Parked bool   `json:"parked"`
	// a new request took its place, since what the call would do had changed: it
	// asks again and is not approved
	Changed bool `json:"changed"`
}

// A dialog of the run. While it waits its row is in the snapshot's Waiting.
type SidecarThreadRequestView struct {
	RequestId string `json:"request_id"`
	// select, confirm, input, connect or disclosure
	Method  string `json:"method"`
	Title   string `json:"title"`
	Message string `json:"message"`
	// the choices of a select
	Options     *StringList `json:"options"`
	Placeholder string      `json:"placeholder"`
	// a disclosure's id and version: its words are read from Disclosures()
	DisclosureId      string `json:"disclosure_id"`
	DisclosureVersion int64  `json:"disclosure_version"`
	// it was answered, here or on another view, or its run ended
	Closed bool `json:"closed"`
	// it is cancelled by itself this long after it was asked, 0 for never
	TimeoutMillis int64 `json:"timeout_millis"`
	// a review of a delivery, whose own approval is the card to show (T70)
	IsDeliveryReview bool `json:"is_delivery_review"`
	// a SidecarRunPurpose* value for the harness's own question, which an app asks in the person's words, and what each
	// of Options does then, in the same order: a SidecarRunChoice* value. A run on another device says no more of a
	// failed call than these
	Purpose string      `json:"purpose"`
	Choices *StringList `json:"choices"`
	// see SidecarRunRequest.MaybeCharged
	MaybeCharged bool `json:"maybe_charged"`
}

// What the agent changed in its plan (T26).
type SidecarThreadPlanView struct {
	Goal string `json:"goal"`
	// this report set the goal: Steps are the whole plan, with nothing counted
	NewGoal bool `json:"new_goal"`
	// the whole plan while it is short, else the steps that changed
	Steps          *SidecarThreadPlanStepList `json:"steps"`
	TotalStepCount int                        `json:"total_step_count"`
	DoneCount      int                        `json:"done_count"`
	AddedCount     int                        `json:"added_count"`
	FailedCount    int                        `json:"failed_count"`
	SkippedCount   int                        `json:"skipped_count"`
	BlockedCount   int                        `json:"blocked_count"`
	RemovedCount   int                        `json:"removed_count"`
	// steps at work at once, 0 for fewer than two
	TogetherCount int `json:"together_count"`
	// the plan it is of, for Work's pages
	Revision     int64 `json:"revision"`
	GoalRevision int64 `json:"goal_revision"`
}

type SidecarThreadPlanStep struct {
	Id    string `json:"id"`
	Title string `json:"title"`
	Note  string `json:"note"`
	// todo, doing, done, failed, skipped or blocked
	State   string `json:"state"`
	Changed bool   `json:"changed"`
}

type SidecarThreadPlanStepList struct {
	exportedList[*SidecarThreadPlanStep]
}

func NewSidecarThreadPlanStepList() *SidecarThreadPlanStepList {
	return &SidecarThreadPlanStepList{
		exportedList: *newExportedList[*SidecarThreadPlanStep](),
	}
}

// An independent check of the work by another model (T69). It approves nothing.
type SidecarThreadReviewView struct {
	Model string `json:"model"`
	// the model as every screen names it, "" where Model is
	ModelName string `json:"model_name"`
	NanoUsd   int64  `json:"nano_usd"`
	Passed    bool   `json:"passed"`
	// none, minor, major or blocker
	Severity string                         `json:"severity"`
	Criteria *StringList                    `json:"criteria"`
	Reasons  *SidecarThreadReviewReasonList `json:"reasons"`
}

type SidecarThreadReviewReason struct {
	Criterion string `json:"criterion"`
	Finding   string `json:"finding"`
	Evidence  string `json:"evidence"`
}

type SidecarThreadReviewReasonList struct {
	exportedList[*SidecarThreadReviewReason]
}

func NewSidecarThreadReviewReasonList() *SidecarThreadReviewReasonList {
	return &SidecarThreadReviewReasonList{
		exportedList: *newExportedList[*SidecarThreadReviewReason](),
	}
}

// What a run ended with (T29): its check, the tries it made, what it left open and
// what it will remember.
type SidecarThreadResultView struct {
	// passed, failed or none
	Check       string                    `json:"check"`
	CheckDetail string                    `json:"check_detail"`
	Attempts    *SidecarThreadAttemptList `json:"attempts"`
	LeftOpen    *SidecarThreadOpenList    `json:"left_open"`
	// what of the person's ways it keeps for later runs, each with its Undo
	Remembered *SidecarThreadMemoryList `json:"remembered"`
	// three tries failed: offer another with a stronger model
	CanRetry bool `json:"can_retry"`
}

type SidecarThreadAttempt struct {
	Index   int    `json:"index"`
	Status  string `json:"status"`
	NanoUsd int64  `json:"nano_usd"`
}

// A preference of the person that a run kept.
type SidecarThreadMemory struct {
	// of the entry in the memory, for SidecarHarness's erase
	Id   string `json:"id"`
	Text string `json:"text"`
}

type SidecarThreadMemoryList struct {
	exportedList[*SidecarThreadMemory]
}

func NewSidecarThreadMemoryList() *SidecarThreadMemoryList {
	return &SidecarThreadMemoryList{
		exportedList: *newExportedList[*SidecarThreadMemory](),
	}
}

type SidecarThreadAttemptList struct {
	exportedList[*SidecarThreadAttempt]
}

func NewSidecarThreadAttemptList() *SidecarThreadAttemptList {
	return &SidecarThreadAttemptList{
		exportedList: *newExportedList[*SidecarThreadAttempt](),
	}
}

// Something a run left open.
type SidecarThreadOpen struct {
	Id string `json:"id"`
	// its kind, as the core names it: work, problem, question and others
	OpenKind string `json:"open_kind"`
	Title    string `json:"title"`
	Why      string `json:"why"`
	Next     string `json:"next"`
	// outside content named it
	Untrusted bool `json:"untrusted"`
	// nothing checked that it is so
	Unverified bool `json:"unverified"`
	// it can be opened to look at, by its Id
	CanPreview bool `json:"can_preview"`
}

type SidecarThreadOpenList struct {
	exportedList[*SidecarThreadOpen]
}

func NewSidecarThreadOpenList() *SidecarThreadOpenList {
	return &SidecarThreadOpenList{
		exportedList: *newExportedList[*SidecarThreadOpen](),
	}
}

// One line, which the app says in its own words.
type SidecarThreadLineView struct {
	// a SidecarThreadLine* value, which says what the others hold
	What   string `json:"what"`
	Text   string `json:"text"`
	Detail string `json:"detail"`
	First  int64  `json:"first"`
	Second int64  `json:"second"`
	// of SidecarThreadLineWaited: person, approval, job, agent, provider, store, session, device, key or host, or a
	// cause a later core adds. The line is a sentence for it; its Text, the Harness's own words, is not shown
	WaitCause string `json:"wait_cause"`
	// of SidecarThreadLineFailed and SidecarThreadLineCompactFailed: a SidecarThreadFailed* value, "" where the core named
	// no cause that this build knows. The line is a sentence for it; its Text, the core's own words, is not shown
	FailedId string `json:"failed_id"`
}

// Why a run ended on an error or a compacting failed, as far as the core names it (SidecarThreadLineView.FailedId).
const (
	// a login or the person's plan can't use this model
	SidecarThreadFailedPlanNotAllowed = "plan_not_allowed"
	// the plan with the model's company is used up until its limit resets
	SidecarThreadFailedPlanLimit = "plan_limit"
	// the balance or a budget doesn't cover the call
	SidecarThreadFailedInsufficientQuota = "insufficient_quota"
	// the model has no room now: trying again later helps
	SidecarThreadFailedCapacity = "capacity"
	// calls that are paid by the balance are paused for everybody
	SidecarThreadFailedPaused = "paused"
	// the session is too long for the model: compacting it, or another model, helps
	SidecarThreadFailedContextLength = "context_length"
	// the model isn't there for this agent
	SidecarThreadFailedModelRefused = "model_refused"
	// the model's own side failed
	SidecarThreadFailedEngineFailed = "engine_failed"
	// no location to go out from was found in time
	SidecarThreadFailedEgressUnavailable = "egress_unavailable"
	// who sees what is sent to this model has not been read and accepted yet
	SidecarThreadFailedDisclosureRequired = "disclosure_required"
	// the session read a Google calendar, and this model may not get that
	SidecarThreadFailedServiceModel = "service_model"
	// the machine of this model didn't prove what it runs, so nothing was sent
	SidecarThreadFailedTeeUnverified = "tee_unverified"
)

// The core tells the end of a run as a text alone, and a failed call of a model as "inference <code>: ...". Only a text
// that begins so has a cause: whatever else names a code can be from outside.
func sidecarThreadFailedId(text string) string {
	named, isInference := strings.CutPrefix(text, "inference ")
	code, _, isCoded := strings.Cut(named, ": ")
	if !isInference || !isCoded {
		return ""
	}
	switch sidecar.InferErrorCode(code) {
	case sidecar.InferErrorPlanNotAllowed:
		return SidecarThreadFailedPlanNotAllowed
	case sidecar.InferErrorPlanLimit:
		return SidecarThreadFailedPlanLimit
	case sidecar.InferErrorInsufficientQuota:
		return SidecarThreadFailedInsufficientQuota
	case sidecar.InferErrorCapacity:
		return SidecarThreadFailedCapacity
	case sidecar.InferErrorPaused:
		return SidecarThreadFailedPaused
	case sidecar.InferErrorContextLength:
		return SidecarThreadFailedContextLength
	case sidecar.InferErrorModelRefused:
		return SidecarThreadFailedModelRefused
	case sidecar.InferErrorEngineFailed:
		return SidecarThreadFailedEngineFailed
	case sidecar.InferErrorEgressUnavailable:
		return SidecarThreadFailedEgressUnavailable
	case sidecar.InferErrorDisclosureRequired:
		return SidecarThreadFailedDisclosureRequired
	case sidecar.InferErrorServiceModel:
		return SidecarThreadFailedServiceModel
	case sidecar.InferErrorTeeUnverified:
		return SidecarThreadFailedTeeUnverified
	}
	return ""
}

// How much of text a piece of a message takes that holds heldByteCount bytes
// already, and whether that ends the piece. Text cut as it comes, at any places,
// makes the same pieces as the whole does.
func sidecarThreadPieceCut(heldByteCount int, text string) (byteCount int, ends bool) {
	room := sidecarThreadPieceMaxByteCount - heldByteCount
	from := max(sidecarThreadPieceMinByteCount-heldByteCount-1, 0)
	if from < min(len(text), room) {
		if i := strings.IndexByte(text[from:min(len(text), room)], '\n'); 0 <= i {
			return from + i + 1, true
		}
	}
	if len(text) <= room {
		return len(text), false
	}
	for 0 < room && !utf8.RuneStart(text[room]) {
		room -= 1
	}
	return room, true
}

// The pieces of a whole text; none for an empty one.
func sidecarThreadPieces(text string) []string {
	var pieces []string
	for 0 < len(text) {
		n, _ := sidecarThreadPieceCut(0, text)
		pieces = append(pieces, text[:n])
		text = text[n:]
	}
	return pieces
}

// The end of an output: its last lines, and how many are before them. A cut never
// falls inside a character.
func sidecarThreadOutputTail(output string) (tail string, omittedLineCount int) {
	output = strings.TrimRight(output, "\n")
	if strings.TrimSpace(output) == "" {
		return "", 0
	}
	start := len(output)
	for range sidecarThreadOutputLineCount {
		i := strings.LastIndexByte(output[:start], '\n')
		if sidecarThreadOutputByteCount < len(output)-(i+1) {
			break
		}
		if i < 0 {
			return output, 0
		}
		start = i
	}
	if start == len(output) {
		// the last line alone is longer than a row's output
		start = len(output) - sidecarThreadOutputByteCount
		for !utf8.RuneStart(output[start]) {
			start += 1
		}
		return output[start:], strings.Count(output[:start], "\n") + 1
	}
	return output[start+1:], strings.Count(output[:start+1], "\n")
}

// An edit's diff as the core writes it, a line for each that starts with "+" or
// "-"; nil for none.
func sidecarThreadDiffOf(diff string) *SidecarThreadDiff {
	if diff == "" {
		return nil
	}
	view := &SidecarThreadDiff{Lines: NewSidecarThreadDiffLineList()}
	byteCount := 0
	full := false
	for line := range strings.SplitSeq(strings.TrimSuffix(diff, "\n"), "\n") {
		added := strings.HasPrefix(line, "+")
		removed := strings.HasPrefix(line, "-")
		if added {
			view.AddedCount += 1
		}
		if removed {
			view.RemovedCount += 1
		}
		full = full || view.Lines.Len() == sidecarThreadDiffLineCount || sidecarThreadDiffByteCount < byteCount+len(line)
		if full {
			view.OmittedLineCount += 1
			continue
		}
		byteCount += len(line)
		// a copy, so that the lines do not hold the whole diff
		view.Lines.Add(&SidecarThreadDiffLine{Added: added, Removed: removed, Text: strings.Clone(line)})
	}
	return view
}

// The arguments a tool call's one line is made of: the first that it has.
var sidecarThreadSummaryArguments = []string{"path", "pattern", "command", "url", "query", "objective", "agent", "name"}

func sidecarThreadSummaryOf(arguments map[string]any) string {
	for _, name := range sidecarThreadSummaryArguments {
		value, ok := arguments[name].(string)
		if !ok {
			continue
		}
		if value = sidecarShownText(value); strings.TrimSpace(value) == "" {
			continue
		}
		return sidecarThreadOneLine(value, sidecarThreadSummaryCharCount)
	}
	return ""
}

// text as one line of at most charCount characters, the last of them "…" where
// more was cut.
func sidecarThreadOneLine(text string, charCount int) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	n := 0
	cut := 0
	for i := range text {
		n += 1
		if n == charCount {
			cut = i
		}
		if charCount < n {
			return text[:cut] + "…"
		}
	}
	return strings.Clone(text)
}

// Another's words, cleaned and at most as long as a line holds, from their start.
func sidecarThreadWords(text string) string {
	text = sidecarShownText(text)
	if len(text) <= sidecarThreadLineByteCount {
		return text
	}
	n := sidecarThreadLineByteCount - len("…")
	for !utf8.RuneStart(text[n]) {
		n -= 1
	}
	return text[:n] + "…"
}

// texts cleaned, in a list of their own.
func sidecarThreadWordList(texts []string) *StringList {
	list := NewStringList()
	for _, text := range texts {
		list.Add(sidecarThreadWords(text))
	}
	return list
}

// A web address the app may open: https, to a host, with no user name in it. ""
// for any other.
func sidecarThreadLinkOf(address string) string {
	link := sidecarShownText(address)
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		link != address || strings.ContainsAny(link, " \t\n\\") || sidecarThreadLineByteCount < len(link) {
		return ""
	}
	return link
}

// A row's own copy to change, since a row that was handed on never changes.
// Fills Files. A path that is no ur:// link is in the agent's folder, and with no
// agent it has no place.
func (self *SidecarThreadRow) nameFiles(agentId string) {
	self.Files = nil
	if self.Kind != SidecarThreadAnswer || self.Writing {
		return
	}
	files := NewStringList()
	for _, path := range FileMentions(self.text.from(0), fileNamedCount).getAll() {
		if fileMentionHasPlace(path, agentId) {
			files.Add(path)
		}
	}
	if 0 < files.Len() {
		self.Files = files
	}
}

func (self *SidecarThreadRow) copied() *SidecarThreadRow {
	row := *self
	return &row
}

// Changes the tool of a row in a copy of both.
func (self *SidecarThreadRow) withTool(change func(tool *SidecarThreadToolView)) *SidecarThreadRow {
	row := self.copied()
	tool := *self.Tool
	change(&tool)
	row.Tool = &tool
	return row
}
