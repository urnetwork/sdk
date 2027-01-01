//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_approvals_view_controller.go -- Settings > Pending approvals: what
// waits for this device's decision, newest first within what matters most, and
// one of them whole with its decisions.
//
// A decision is made on the very item the person was shown. The controller
// keeps that item for itself; its rows are copies. Decide names the detail's
// Version, and the core compares the item again as it decides, so one that
// changed or was decided elsewhere is not decided: the detail closes and the
// list is read again. One decision is out at a time, and one whose answer was
// lost is not made again: the list says what waits.

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarApprovalsViewListener interface {
	ApprovalsViewChanged()
}

// Why the detail closed by itself (SidecarApprovalsSnapshot.ClosedId).
const (
	SidecarApprovalsClosedNone = ""
	// it changed, or it was decided on another device: review the list
	SidecarApprovalsClosedChanged = "changed"
)

// What came of the last decision (SidecarApprovalsSnapshot.OutcomeId).
const (
	SidecarApprovalsOutcomeNone = ""
	SidecarApprovalsOutcomeDone = "done"
	// signed here, and another admin must sign too
	SidecarApprovalsOutcomeCosign = "cosign"
	// it changed or was decided before this answer: nothing was decided here
	SidecarApprovalsOutcomeChanged = "changed"
	// this device has no key to approve with, or the person did not confirm
	SidecarApprovalsOutcomePresence = "presence"
	// this computer was not unlocked for it, and nothing was decided: OutcomeUnlockId says why
	SidecarApprovalsOutcomeUnlock = "unlock"
	// another device or person decides it
	SidecarApprovalsOutcomeNotHere = "not_here"
	// nothing was signed: the device brought in files that would open on no device any more. The app opens the removal of
	// OutcomeDeviceKey at once (SidecarOtherDevicesViewController.ChooseAlarm), which shows them and asks again
	SidecarApprovalsOutcomeLosesFiles = "loses_files"
	// the run that asked had already ended, so an approval would do nothing: nothing was done
	SidecarApprovalsOutcomeEnded = "ended"
	// the person answered it on this device, and the answer goes out by itself once the network takes it: until then the
	// request stays in the list and takes no other answer
	SidecarApprovalsOutcomeUnsent = "unsent"
	// nothing was signed: a file of the message was not shown whole yet (SidecarApprovalFileCard.Shown)
	SidecarApprovalsOutcomeFiles = "files"
	// it was not recorded, for a reason the person can do nothing about
	SidecarApprovalsOutcomeRefused = "refused"
	// no answer came: it may have been decided, and the list says
	SidecarApprovalsOutcomeUnknown = "unknown"
)

// What a line of an item is (SidecarApprovalField.LabelId).
const (
	// a calendar write: the calendar, its link's label, its provider's host, the
	// account and who sees the events
	SidecarApprovalFieldName     = "name"
	SidecarApprovalFieldLink     = "link"
	SidecarApprovalFieldHost     = "host"
	SidecarApprovalFieldAccount  = "account"
	SidecarApprovalFieldAudience = "audience"
	// one of its events
	SidecarApprovalFieldEventId     = "event_id"
	SidecarApprovalFieldOccurrence  = "occurrence"
	SidecarApprovalFieldRevision    = "revision"
	SidecarApprovalFieldTitle       = "title"
	SidecarApprovalFieldStart       = "start"
	SidecarApprovalFieldEnd         = "end"
	SidecarApprovalFieldZone        = "zone"
	SidecarApprovalFieldAllDay      = "all_day"
	SidecarApprovalFieldRecurrence  = "recurrence"
	SidecarApprovalFieldLocation    = "location"
	SidecarApprovalFieldReminders   = "reminders"
	SidecarApprovalFieldAttendees   = "attendees"
	SidecarApprovalFieldDescription = "description"
	// what the provider will mail, and to whom
	SidecarApprovalFieldMails = "mails"
	// the message the agent says an event came from, and what this device read
	// of it
	SidecarApprovalFieldSource  = "source"
	SidecarApprovalFieldSender  = "sender"
	SidecarApprovalFieldSubject = "subject"
	SidecarApprovalFieldSnippet = "snippet"
	// an access request: what is asked for, how much of it, until when, why and
	// for whom
	SidecarApprovalFieldTarget  = "target"
	SidecarApprovalFieldAccess  = "access"
	SidecarApprovalFieldPorts   = "ports"
	SidecarApprovalFieldReason  = "reason"
	SidecarApprovalFieldFor     = "for"
	SidecarApprovalFieldFiledBy = "filed_by"
	// a grant's end, in unix milliseconds
	SidecarApprovalFieldUntil = "until"
	// a recovery's or a revocation's proposal, in hex
	SidecarApprovalFieldProposal = "proposal"
	// true for a request a run filed after it read outside content
	SidecarApprovalFieldTainted = "tainted"
	// what only a note holds (SidecarApprovalNoteValue): an address, and a link
	// found in a text
	SidecarApprovalFieldAddress = "address"
	SidecarApprovalFieldUrl     = "url"
)

// One line of an item. A value is as its core or its writer gave it: shown,
// never followed.
type SidecarApprovalField struct {
	// a SidecarApprovalField* value, one this app does not know, or "" for a
	// line the core has no id for
	LabelId string `json:"label_id"`
	// what the line is called in English where the app has no label for LabelId
	Name string `json:"name"`
	// the values, each to be written as its kind is (SidecarApprovalValue*);
	// empty for a line that is its Text alone
	Values *SidecarApprovalNoteValueList `json:"values"`
	// the whole line, the values in English
	Text string `json:"text"`
	// what an agent or somebody else wrote, which keeps the page's mark for it
	Outside bool `json:"outside"`
	// which entry of several the line belongs to, from 1: the second file's
	// path; 0 where there is one
	EntryNumber int64 `json:"entry_number"`
	// what a change replaces: Changes says whether it does, since either can be
	// empty
	Before  string `json:"before"`
	Changes bool   `json:"changes"`
}

type SidecarApprovalFieldList struct {
	exportedList[*SidecarApprovalField]
}

func NewSidecarApprovalFieldList() *SidecarApprovalFieldList {
	return &SidecarApprovalFieldList{
		exportedList: *newExportedList[*SidecarApprovalField](),
	}
}

// One event of a calendar write, with the switch that says whether it goes.
type SidecarApprovalEvent struct {
	// the detail's version: Fields is a list
	Version int64 `json:"version"`
	// what SetEventOn names
	Index int64 `json:"index"`
	On    bool  `json:"on"`
	// add, change or remove
	OperationId string                    `json:"operation_id"`
	Title       string                    `json:"title"`
	Fields      *SidecarApprovalFieldList `json:"fields"`
	// what this device warns of, and the English of it alone
	Warnings *SidecarApprovalNoteList `json:"warnings"`
	Flags    *StringList              `json:"flags"`
}

type SidecarApprovalEventList struct {
	exportedList[*SidecarApprovalEvent]
}

func NewSidecarApprovalEventList() *SidecarApprovalEventList {
	return &SidecarApprovalEventList{
		exportedList: *newExportedList[*SidecarApprovalEvent](),
	}
}

// One of the old browser devices a cleanup removes.
type SidecarApprovalWorker struct {
	DeviceId         string `json:"device_id"`
	MemberId         string `json:"member_id"`
	AdmittedAtMillis int64  `json:"admitted_at_millis"`
	// how many admins must sign its removal
	SignatureCount int64 `json:"signature_count"`
}

type SidecarApprovalWorkerList struct {
	exportedList[*SidecarApprovalWorker]
}

func NewSidecarApprovalWorkerList() *SidecarApprovalWorkerList {
	return &SidecarApprovalWorkerList{
		exportedList: *newExportedList[*SidecarApprovalWorker](),
	}
}

// One item of the list. Immutable.
type SidecarApprovalRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarApprovalKind* value, or one a later core adds, shown as any item
	KindId string `json:"kind_id"`
	// a request: the act, as record.proto names it, such as mail_send
	ActionId string `json:"action_id"`
	// the device it is about, "" where this device has no name for it
	DeviceName string `json:"device_name"`
	// what it is about in a few words: a record's name, an address, an event's
	// title. Somebody's own words, whole, never ours: an app cuts and isolates
	// them. "" for none
	Subject string `json:"subject"`
	// 0 for no time
	AtMillis int64 `json:"at_millis"`
	// a calendar write's events
	EventCount int64 `json:"event_count"`
	// this device shows it refused, and takes no approval of it
	Refused bool `json:"refused"`
	// a request that nobody waits for any more; see SidecarApprovalDetail
	Retired bool `json:"retired"`
	// answered here, and the answer has not gone out; see SidecarApprovalDetail
	AnswerUnsent bool `json:"answer_unsent"`
	// this device decides it
	CanDecide bool `json:"can_decide"`
	// why another of the person's devices decides it; see SidecarApprovalDetail
	ElsewhereId string `json:"elsewhere_id"`

	// its place: a device's admission or alarm before a request, and a request
	// before someone's asking for access
	rank int
}

type SidecarApprovalRowList struct {
	exportedList[*SidecarApprovalRow]
}

func NewSidecarApprovalRowList() *SidecarApprovalRowList {
	return &SidecarApprovalRowList{
		exportedList: *newExportedList[*SidecarApprovalRow](),
	}
}

// See sidecarListRow.
func (self *SidecarApprovalRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarApprovalRow) rowVersion() *int64 {
	return &self.Version
}

// What matters less, or came earlier, first.
func compareSidecarApprovalRows(a *SidecarApprovalRow, b *SidecarApprovalRow) int {
	return cmp.Or(-cmp.Compare(a.rank, b.rank), cmp.Compare(a.AtMillis, b.AtMillis))
}

// One item whole, as a decision signs it.
type SidecarApprovalDetail struct {
	// rises when what is shown changes; Decide names it
	Version  int64  `json:"version"`
	Key      string `json:"key"`
	KindId   string `json:"kind_id"`
	ActionId string `json:"action_id"`
	// A clean connected session may offer Send and Send only this one.
	// Send only this one is the ordinary approve decision.
	MailSession bool `json:"mail_session"`
	// the item's own id, for support
	ApprovalId string `json:"approval_id"`
	DeviceName string `json:"device_name"`
	DeviceId   string `json:"device_id"`
	MemberId   string `json:"member_id"`
	// what the request to let the device in, or the recovery that names it, says of
	// it: the name the device gave itself, and whose it is said to be, by their
	// address or as the person's own. Nobody has checked them, so they stand under a
	// line that says so, and an admission's number below is what is compared. "" and false where nothing is known,
	// which shows no row
	ClaimedDeviceName  string `json:"claimed_device_name"`
	ClaimedMemberEmail string `json:"claimed_member_email"`
	ClaimedMemberMine  bool   `json:"claimed_member_mine"`
	// the first device of a person whom this device invited, which proved that it has their invite: approving it lets the
	// person in too. The app says so over Approve ("This also lets <InvitedEmail> into the Team as <GivesRoleId>"),
	// unless InTeam. By this device's own record of the invite, never by what the request says; false for any other device
	Invited bool `json:"invited"`
	// the address as the inviting person typed it
	InvitedEmail string `json:"invited_email"`
	// a SidecarTeamRole* value: the role that approving gives, member for an admin role, which is given afterwards
	GivesRoleId string `json:"gives_role_id"`
	// they are in the Team already, and approving changes no role
	InTeam bool `json:"in_team"`
	// the row's
	Subject  string `json:"subject"`
	AtMillis int64  `json:"at_millis"`
	// the number to compare with the other device's, in lines of four groups; ""
	// for none
	SafetyNumber string `json:"safety_number"`
	// the act as the core built it, whole, with the agent's words under their own
	// heading, in English: untrusted. An app draws it beside the rest unless Worded
	Text string `json:"text"`
	// Meanings, Fields, SupportFields, Warnings, Reasons and Events hold all that
	// Text does, and this app has words for every id in them: no Text is drawn.
	// False is always safe: an unfinished kind, an older ur, an id of a later one
	Worded bool `json:"worded"`
	// a template covers this many acts; 1 for one act, 0 for no count
	UseCount int64 `json:"use_count"`
	Template bool  `json:"template"`
	// why this device takes no approval of it, "" for none
	RefusedText string `json:"refused_text"`
	// a request that the device which asked no longer waits for, as after its run ended: said over the decisions. An
	// approval of it does nothing, and comes back as SidecarApprovalsOutcomeEnded; a denial takes it off the list
	Retired bool `json:"retired"`
	// the person answered it on this device, and the answer has not gone out yet: it offers nothing, and leaves the list
	// once the answer went. OutcomeId is SidecarApprovalsOutcomeUnsent then
	AnswerUnsent bool `json:"answer_unsent"`
	// its answer needs this device's presence key, and why that can't sign: a SidecarPresenceKey* value. Another of the
	// person's devices decides it, so this one offers nothing. "" where this one decides
	ElsewhereId string `json:"elsewhere_id"`
	// why this device takes no approval of it, shown where Approve would be;
	// empty for none
	Reasons *SidecarApprovalNoteList `json:"reasons"`
	// what the person can do here in place of approving it, as adding a repository
	// themselves; nil where this device takes an approval, or nothing helps
	Instead *SidecarApprovalNote `json:"instead"`
	// what approving does, a sentence each, under the request's name; empty where
	// the name says it
	Meanings *SidecarApprovalNoteList  `json:"meanings"`
	Fields   *SidecarApprovalFieldList `json:"fields"`
	// what only support asks for: ids and hashes, drawn last
	SupportFields *SidecarApprovalFieldList `json:"support_fields"`
	// what this device warns of, and the English of it alone
	Warnings *SidecarApprovalNoteList   `json:"warnings"`
	Flags    *StringList                `json:"flags"`
	Events   *SidecarApprovalEventList  `json:"events"`
	OnCount  int64                      `json:"on_count"`
	Workers  *SidecarApprovalWorkerList `json:"workers"`
	// a revocation asks for the person's fingerprint or key
	AsksPresence bool `json:"asks_presence"`
	// what this computer's own agent asks: Approve has the system ask for the computer's unlock, and nothing asks before
	// it. The prompt shows UnlockCode too, so an app shows it beside Approve, for the person to compare
	AsksUnlock bool   `json:"asks_unlock"`
	UnlockCode string `json:"unlock_code"`
	// with AsksUnlock: the system asks for this computer's approval key too, and that key approves the request, not the
	// unlock. Meanings says so, and why. On a Mac the key's prompt is the only one; on Windows and Linux it follows the
	// unlock's
	AsksKey bool `json:"asks_key"`
	// a device is let in only once the person says they compared the number
	AsksCompare bool `json:"asks_compare"`
	Compared    bool `json:"compared"`
	// this device takes an approval of it, and CanApprove, that it does as it
	// stands: compared, with an event on, and with each file seen
	OffersApprove bool `json:"offers_approve"`
	CanApprove    bool `json:"can_approve"`
	CanDeny       bool `json:"can_deny"`
	CanRevoke     bool `json:"can_revoke"`
	// what revoking the device does to its app, a SidecarSignOutHint* value: the question says so under what else it does
	SignOutHintId string `json:"sign_out_hint_id"`
	// a request for access: what is asked, and for how long it is given; nil for any other item
	Access *SidecarApprovalAccess `json:"access"`
	// a teammate's request for a session: what is asked; nil for any other item
	Agent *SidecarApprovalAgent `json:"agent"`
	// a message to support that names files: each of them, nil for any other item. The app reads one that is not InText
	// whole (SidecarApprovals.ReadFile), draws it and says so (SayFileShown). CanApprove is false until each is Shown, so
	// a picture that can't be drawn keeps the message from being approved here
	Files *SidecarApprovalFiles `json:"files"`
}

// The page as it is now.
type SidecarApprovalsSnapshot struct {
	Version int64                   `json:"version"`
	Read    *SidecarReadState       `json:"read"`
	List    *SidecarListWindow      `json:"list"`
	Rows    *SidecarApprovalRowList `json:"rows"`
	// what the person's own sessions answered teammates, on this device, which goes
	// out only by their word: a row each over Rows, which opens the session's page
	// (SidecarTeamAgentsViewController.OpenPage with its AgentName), where it is
	// decided. Not in List, and there while Rows is empty
	Answers *SidecarTeamAgentWaitingAnswerList `json:"answers"`
	// the item that is open, nil for none
	Detail *SidecarApprovalDetail `json:"detail"`
	// a SidecarApprovalsClosed* value: why it closed by itself
	ClosedId string `json:"closed_id"`
	// a decision is out: a SidecarDecision* value
	DecidingId string `json:"deciding_id"`
	// a SidecarApprovalsOutcome* value, of the last decision, until the next item
	// opens
	OutcomeId string `json:"outcome_id"`
	// always empty: an app's words for OutcomeId say it all (owner decision 1161)
	OutcomeText string `json:"outcome_text"`
	// one that was refused: the core's own line in English, for support, never in
	// place of the words
	OutcomeSupportText string `json:"outcome_support_text"`
	// one that was refused because the vault or the storage can't be used now: a
	// SidecarVault* or SidecarStorage* value, whose words say what to wait for;
	// "" for none
	OutcomeReasonId string `json:"outcome_reason_id"`
	// why the person's check did not pass, for SidecarApprovalsOutcomePresence: a SidecarPresenceKey* value, "" where
	// the app's signer does not say
	OutcomePresenceId string `json:"outcome_presence_id"`
	// why the computer was not unlocked, for SidecarApprovalsOutcomeUnlock: a SidecarUnlock* value. One the person closed is
	// SidecarUnlockKindQuiet (SidecarUnlockKindOf) and says nothing
	OutcomeUnlockId string `json:"outcome_unlock_id"`
	// what the person can do where this computer couldn't ask them, for SidecarApprovalsOutcomeUnlock: SidecarUnlockWay*
	// values, the nearest first, each a line of its own under the outcome's. Empty where the next try can answer
	OutcomeUnlockWays *StringList `json:"outcome_unlock_ways"`
	// for SidecarApprovalsOutcomeLosesFiles: what ChooseAlarm takes, the alarm and its device
	OutcomeAlarmId   string `json:"outcome_alarm_id"`
	OutcomeDeviceKey string `json:"outcome_device_key"`
}

// One item as the source gives it. Immutable.
type sidecarApprovalCard struct {
	row    SidecarApprovalRow
	detail SidecarApprovalDetail
	// the events that are on until the person says otherwise, by index
	eventIndexes []int64
	// what the source decides it by
	proof any
	// a request's stored bytes, by their hash; "" for any other item and for a request that did not read
	requestSha256 string
	// for how many hours the access goes, 0 for as long as was asked. In the card
	// of a decision alone
	accessHours int64
	// an agent's request: the names of the devices that can answer it (sidecarAnswerDevicesOf)
	answerDevices sidecarAnswerDevices
}

// Each kind's place: what is about who may enter comes before what an agent
// asks, and that before access.
func sidecarApprovalRank(kind string) int {
	switch kind {
	case SidecarApprovalKindRequest:
		return 1
	case SidecarApprovalKindAccessRequest, SidecarApprovalKindAgentRequest:
		return 2
	}
	return 0
}

// What the source answers a decision with.
type sidecarApprovalAnswer struct {
	// a SidecarApprovalsOutcome* value
	outcomeId string
	// the core's own line of one refused
	support string
	// a SidecarVault* or SidecarStorage* value of one refused, "" for none
	reasonId string
	// a SidecarPresenceKey* value, "" for none
	presenceId string
	// a SidecarUnlock* value, "" for none
	unlockId string
	// the alarm and its device, for SidecarApprovalsOutcomeLosesFiles, else ""
	alarmId   string
	deviceKey string
}

// Where the controller reads and decides. Safe for concurrent use.
type sidecarApprovalsViewSource interface {
	// tells of each change until ctx ends
	follow(ctx context.Context, changed func())
	pending(ctx context.Context) ([]*sidecarApprovalCard, error)
	// decides the item card shows, and no other; eventIndexes are the events that
	// go, nil for a decision on the whole. An error is an answer that did not come
	decide(ctx context.Context, card *sidecarApprovalCard, decision string, eventIndexes []int64) (sidecarApprovalAnswer, error)
}

// The pending items as the list's source: read whole, and paged from here. Safe
// for concurrent use.
type sidecarApprovalCardSource struct {
	source sidecarApprovalsViewSource

	stateLock sync.Mutex
	cards     []*sidecarApprovalCard
	answers   []*SidecarTeamAgentWaitingAnswer
}

// A source that knows the answers of the person's own sessions too (SidecarApprovalsSnapshot.Answers).
type sidecarApprovalAnswersSource interface {
	waitingAnswers(ctx context.Context) ([]*SidecarTeamAgentWaitingAnswer, error)
}

// What a page of the list brings beside its rows.
type sidecarApprovalFacts struct {
	cards   map[string]*sidecarApprovalCard
	answers []*SidecarTeamAgentWaitingAnswer
}

// Reads the answers that wait. Where they can't be read those of the last time stay, and the approvals are shown all the same.
func (self *sidecarApprovalCardSource) readAnswers(ctx context.Context) {
	source, ok := self.source.(sidecarApprovalAnswersSource)
	if !ok {
		return
	}
	answers, err := source.waitingAnswers(ctx)
	if err != nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers = answers
}

func (self *sidecarApprovalCardSource) keptAnswers() []*SidecarTeamAgentWaitingAnswer {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.answers
}

func (self *sidecarApprovalCardSource) keep(cards []*sidecarApprovalCard) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.cards = cards
}

func (self *sidecarApprovalCardSource) kept() []*sidecarApprovalCard {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.cards
}

// See sidecarListSource. The page's facts are the items, by key.
func (self *sidecarApprovalCardSource) readPage(ctx context.Context, request *sidecarPageRequest[SidecarApprovalRow]) (*sidecarPage[SidecarApprovalRow], error) {
	cards := self.kept()
	if request.from == nil || request.inclusive || cards == nil {
		// the first page, or what is shown again
		var err error
		if cards, err = self.source.pending(ctx); err != nil {
			return nil, err
		}
		self.keep(cards)
		self.readAnswers(ctx)
	}
	rows := make([]*SidecarApprovalRow, 0, len(cards))
	byKey := make(map[string]*sidecarApprovalCard, len(cards))
	for _, card := range cards {
		rows = append(rows, &card.row)
		byKey[card.row.Key] = card
	}
	page := sidecarPageOf(rows, request, compareSidecarApprovalRows)
	page.facts = &sidecarApprovalFacts{cards: byKey, answers: self.keptAnswers()}
	return page, nil
}

type sidecarApprovalsViewState struct {
	read   sidecarRead
	window sidecarWindow[SidecarApprovalRow]
	cards  map[string]*sidecarApprovalCard
	// what the person's own sessions answered teammates and waits for their word
	answers []*SidecarTeamAgentWaitingAnswer
	// the approval that a notice named, "" for none: it opens as soon as it is read
	wantedApprovalId string

	open *sidecarApprovalCard
	// the version of what is shown of it, and its events that go
	openVersion       int64
	compared          bool
	onIndexes         []int64
	accessHours       int64
	closedId          string
	decidingId        string
	outcomeId         string
	outcomeSupport    string
	outcomeReasonId   string
	outcomePresenceId string
	outcomeUnlockId   string
	// another device of the person's can answer what the last decision was about
	outcomeOtherDevice bool
	outcomeAlarmId     string
	outcomeDeviceKey   string
}

// Whom approving the item lets into the Team, by the invite that this device keeps. They are part of what is decided: an
// item where one of them changed closes, and no decision on what was shown before is taken.
func (self *SidecarApprovalDetail) setInvited(email string, givesRoleId string, inTeam bool) {
	self.Invited, self.InvitedEmail, self.GivesRoleId, self.InTeam = true, sidecarShownText(email), givesRoleId, inTeam
}

// Without what the request says of its device, which no decision is about, whether anybody still waits for it, and which
// of its files were seen: it stays the same request.
func (self SidecarApprovalDetail) unclaimed() SidecarApprovalDetail {
	self.ClaimedDeviceName, self.ClaimedMemberEmail, self.ClaimedMemberMine = "", "", false
	self.Retired = false
	self.Files = self.Files.unseen()
	if self.Meanings != nil {
		// a recovery's sentence on whose code it was follows whose device it is said to be
		meanings := NewSidecarApprovalNoteList()
		for _, note := range self.Meanings.getAll() {
			if note.Id != SidecarApprovalNoteDoesRecoverMine && note.Id != SidecarApprovalNoteDoesRecoverAsk {
				meanings.Add(note)
			}
		}
		self.Meanings = meanings
	}
	return self
}

// Whether other, which the person has open, asks them the same. One that they answered on this device meanwhile still is the
// same request, and so is one whose revoke does to the device's app what they read, or less.
func (self *SidecarApprovalDetail) asksSame(other *SidecarApprovalDetail) bool {
	a, b := self.unclaimed(), other.unclaimed()
	if a.AnswerUnsent != b.AnswerUnsent {
		a.AnswerUnsent, a.CanApprove, a.CanDeny, a.CanRevoke = b.AnswerUnsent, b.CanApprove, b.CanDeny, b.CanRevoke
		a.SignOutHintId = b.SignOutHintId
	}
	if a.SignOutHintId == SidecarSignOutHintNone || b.SignOutHintId != SidecarSignOutHintNone {
		a.SignOutHintId = b.SignOutHintId
	}
	return reflect.DeepEqual(a, b)
}

// Whether the card is of the very request that held is of, which this device could only have denied before for want of a
// disclosure's line, and reads otherwise now that a newer policy is here (sidecar's approval_compute_disclosure.go).
func (self *sidecarApprovalCard) disclosesMore(held *sidecarApprovalCard) bool {
	return self.requestSha256 != "" && self.requestSha256 == held.requestSha256 && self.detail.Key == held.detail.Key &&
		!held.detail.CanApprove && !reflect.DeepEqual(self.detail.Reasons, held.detail.Reasons) &&
		slices.ContainsFunc(held.detail.Reasons.getAll(), func(reason *SidecarApprovalNote) bool {
			return reason.Id == SidecarApprovalNoteDisclosureMissing
		})
}

// The items as they were read. One that is open and is not the same any more
// closes: what the person reads is what they decide. A device's name that came
// later is shown, and what was compared stays so. One that lacked a disclosure's
// line is the same request once it has it: it stays open, whole, under another
// Version, so that a decision on what was shown before is not taken.
func (self *sidecarApprovalsViewState) setCards(cards map[string]*sidecarApprovalCard) {
	self.cards = cards
	self.openWanted()
	if self.open == nil {
		return
	}
	now := cards[self.open.row.Key]
	if now != nil && now.detail.asksSame(&self.open.detail) && slices.Equal(now.eventIndexes, self.open.eventIndexes) {
		if now.detail.Retired != self.open.detail.Retired || now.detail.AnswerUnsent != self.open.detail.AnswerUnsent ||
			now.detail.Files.waits() != self.open.detail.Files.waits() {
			self.openVersion += 1
		}
		self.open = now
		return
	}
	if self.decidingId != "" {
		return
	}
	if now != nil && now.disclosesMore(self.open) {
		self.show(now)
		return
	}
	self.close(SidecarApprovalsClosedChanged)
}

func (self *sidecarApprovalsViewState) openWanted() {
	if self.wantedApprovalId == "" || self.decidingId != "" {
		return
	}
	for _, card := range self.cards {
		if card.detail.ApprovalId == self.wantedApprovalId {
			self.show(card)
			return
		}
	}
}

func (self *sidecarApprovalsViewState) show(card *sidecarApprovalCard) {
	self.wantedApprovalId = ""
	self.closedId = SidecarApprovalsClosedNone
	self.open = card
	self.openVersion += 1
	self.compared = false
	self.onIndexes = card.eventIndexes
	self.accessHours = 0
}

func (self *sidecarApprovalsViewState) forgetOutcome() {
	self.outcomeId = SidecarApprovalsOutcomeNone
	self.outcomeSupport = ""
	self.outcomeReasonId = ""
	self.outcomePresenceId = ""
	self.outcomeUnlockId = ""
	self.outcomeAlarmId, self.outcomeDeviceKey = "", ""
}

func (self *sidecarApprovalsViewState) close(closedId string) {
	self.open = nil
	self.onIndexes = nil
	self.accessHours = 0
	self.closedId = closedId
}

type SidecarApprovalsViewController struct {
	*sidecarView[sidecarApprovalsViewState]
	source sidecarApprovalsViewSource

	// the goroutine's own
	list    *sidecarList[sidecarApprovalsViewState, SidecarApprovalRow]
	cards   *sidecarApprovalCardSource
	decides sidecarViewSends
}

func newSidecarApprovalsViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarApprovalsViewSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarApprovalsViewController {
	self := &SidecarApprovalsViewController{
		source: source,
		cards:  &sidecarApprovalCardSource{source: source},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarApprovalsViewState{}, sidecarViewHooks[sidecarApprovalsViewState]{
		member: member,
		left: func(state *sidecarApprovalsViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop:  func() { self.cards.keep(nil) },
		forget: func(state *sidecarApprovalsViewState) {
			if state.read.hidden != "" {
				state.cards, state.answers = nil, nil
				state.close(SidecarApprovalsClosedNone)
			}
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarApprovalsViewState, SidecarApprovalRow]{
		source:      self.cards,
		settings:    listSettings,
		windowOf:    func(state *sidecarApprovalsViewState) *sidecarWindow[SidecarApprovalRow] { return &state.window },
		readOf:      func(state *sidecarApprovalsViewState) *sidecarRead { return &state.read },
		compare:     compareSidecarApprovalRows,
		newestFirst: true,
		setFacts: func(state *sidecarApprovalsViewState, facts any) {
			page := facts.(*sidecarApprovalFacts)
			state.setCards(page.cards)
			state.answers = page.answers
		},
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarApprovalsViewController) AddListener(listener SidecarApprovalsViewListener) Sub {
	return self.listen(listener.ApprovalsViewChanged)
}

func (self *SidecarApprovalsViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.do(func() { self.list.refresh(false) })
	})
	self.list.open()
}

// Reads the list again: the person's Retry or pull.
func (self *SidecarApprovalsViewController) Refresh() {
	self.do(func() { self.list.refresh(true) })
}

// Whether the person is at the top of the list, as the app's scrolling says.
func (self *SidecarApprovalsViewController) SetAtNewest(atNewest bool) {
	self.do(func() { self.list.setAtNewest(atNewest) })
}

func (self *SidecarApprovalsViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarApprovalsViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Shows one item whole.
func (self *SidecarApprovalsViewController) Open(key string) {
	self.do(func() {
		if self.current().decidingId != "" {
			return
		}
		self.change(func(state *sidecarApprovalsViewState) {
			state.forgetOutcome()
			card := state.cards[key]
			if card == nil {
				// it left as the person touched it
				state.close(SidecarApprovalsClosedChanged)
				return
			}
			state.show(card)
		})
	})
}

// Shows the approval a notice named, once it is read: the page may have opened for it. Until then the list stands, and it
// stays where the approval waits no more, or where the person opened another one meanwhile. Nothing is decided by it.
func (self *SidecarApprovalsViewController) OpenApproval(approvalId string) {
	approvalId = idTextOf(approvalId)
	self.do(func() {
		state := self.current()
		if state.decidingId != "" || approvalId == "" || state.open != nil && state.open.detail.ApprovalId == approvalId {
			return
		}
		self.change(func(state *sidecarApprovalsViewState) {
			// what was open leaves first, so that no other request comes under a finger that decides
			state.forgetOutcome()
			state.close(SidecarApprovalsClosedNone)
			state.wantedApprovalId = approvalId
			state.openWanted()
		})
	})
}

// Back to the list. A decision that is out goes on.
func (self *SidecarApprovalsViewController) CloseDetail() {
	self.do(func() {
		self.change(func(state *sidecarApprovalsViewState) {
			state.wantedApprovalId = ""
			state.close(SidecarApprovalsClosedNone)
		})
	})
}

// Whether the person compared the open device's number with the one it shows.
func (self *SidecarApprovalsViewController) SetCompared(detailVersion int64, compared bool) {
	self.do(func() {
		self.change(func(state *sidecarApprovalsViewState) {
			detail := state.detail()
			if detail == nil || detail.Version != detailVersion || !detail.AsksCompare || detail.Compared == compared || state.decidingId != "" {
				return
			}
			state.compared = compared
			state.openVersion += 1
		})
	})
}

// Whether one event of the calendar write that is open goes.
func (self *SidecarApprovalsViewController) SetEventOn(index int64, on bool) {
	self.do(func() {
		self.change(func(state *sidecarApprovalsViewState) {
			if state.open == nil || state.decidingId != "" || !slices.Contains(state.open.eventIndexes, index) ||
				on == slices.Contains(state.onIndexes, index) {
				return
			}
			onIndexes := []int64{}
			for _, eventIndex := range state.open.eventIndexes {
				if eventIndex == index && on || eventIndex != index && slices.Contains(state.onIndexes, eventIndex) {
					onIndexes = append(onIndexes, eventIndex)
				}
			}
			state.onIndexes = onIndexes
			state.openVersion += 1
		})
	})
}

// The person's decision on the item that is open, as the detail of that version
// shows it: a SidecarDecision* value the detail offers. The app confirms a
// revocation first.
func (self *SidecarApprovalsViewController) Decide(detailVersion int64, decision string) {
	self.do(func() {
		state := self.current()
		if state.open == nil || state.decidingId != "" {
			return
		}
		card := state.open
		detail := state.detail()
		if detailVersion != detail.Version || !detail.takes(decision) {
			return
		}
		var eventIndexes []int64
		if decision == sidecarApprovalApprove && len(state.onIndexes) < len(card.eventIndexes) {
			eventIndexes = state.onIndexes
		}
		if state.accessHours != 0 && decision == sidecarApprovalApprove {
			given := *card
			given.accessHours = state.accessHours
			card = &given
		}
		self.change(func(state *sidecarApprovalsViewState) {
			state.decidingId = decision
			state.outcomeId = SidecarApprovalsOutcomeNone
			state.outcomeSupport = ""
			state.outcomeReasonId = ""
			state.outcomePresenceId = ""
			state.outcomeUnlockId = ""
			state.outcomeAlarmId, state.outcomeDeviceKey = "", ""
		})
		sidecarViewSend(self.sidecarView, &self.decides, func(ctx context.Context) (sidecarApprovalAnswer, error) {
			return self.source.decide(ctx, card, decision, eventIndexes)
		}, func(answer sidecarApprovalAnswer, err error) {
			if err != nil {
				answer = sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeUnknown}
			}
			self.change(func(state *sidecarApprovalsViewState) {
				state.decidingId = ""
				state.outcomeId = answer.outcomeId
				state.outcomeSupport = answer.support
				state.outcomeReasonId = answer.reasonId
				state.outcomePresenceId = answer.presenceId
				state.outcomeUnlockId = answer.unlockId
				state.outcomeOtherDevice = 0 < len(card.answerDevices.names)
				state.outcomeAlarmId, state.outcomeDeviceKey = answer.alarmId, answer.deviceKey
				switch answer.outcomeId {
				case SidecarApprovalsOutcomeDone, SidecarApprovalsOutcomeCosign, SidecarApprovalsOutcomeChanged, SidecarApprovalsOutcomeUnknown:
					// there is nothing left to decide here, or it must be read again first
					state.close(SidecarApprovalsClosedNone)
				}
			})
			if answer.outcomeId == SidecarApprovalsOutcomeDone {
				self.list.remove(card.row.Key)
			}
			self.list.refresh(false)
		})
	})
}

// The outcome's line was seen.
func (self *SidecarApprovalsViewController) DismissOutcome() {
	self.do(func() {
		self.change(func(state *sidecarApprovalsViewState) {
			state.outcomeId = SidecarApprovalsOutcomeNone
			state.outcomeSupport = ""
			state.outcomeReasonId = ""
			state.outcomePresenceId = ""
			state.outcomeUnlockId = ""
			state.outcomeAlarmId, state.outcomeDeviceKey = "", ""
			state.closedId = SidecarApprovalsClosedNone
		})
	})
}

// The Send button on a request offering MailSession selects the session
// option. This choice belongs to the view. The core signs an approval.
const SidecarDecisionMailSession = "approve_session"

// The core's decisions, as its values spell them. The exported ones are of the
// core's file, which the js builds do not have.
const (
	sidecarApprovalApprove = "approve"
	sidecarApprovalDeny    = "deny"
	sidecarApprovalRevoke  = "revoke"
)

func (self *SidecarApprovalDetail) takes(decision string) bool {
	switch decision {
	case SidecarDecisionMailSession:
		return self.CanApprove && self.MailSession && self.ActionId == "mail_send"
	case sidecarApprovalApprove:
		return self.CanApprove
	case sidecarApprovalDeny:
		return self.CanDeny
	case sidecarApprovalRevoke:
		return self.CanRevoke
	}
	return false
}

// The open item as it is shown, nil for none. Every list is a new one: the app
// could write to it.
func (self *sidecarApprovalsViewState) detail() *SidecarApprovalDetail {
	if self.open == nil {
		return nil
	}
	detail := self.open.detail
	detail.Version = self.openVersion
	detail.Fields = self.open.detail.Fields.copied()
	detail.SupportFields = self.open.detail.SupportFields.copied()
	detail.Reasons = self.open.detail.Reasons.copied()
	detail.Warnings = self.open.detail.Warnings.copied()
	detail.Meanings = self.open.detail.Meanings.copied()
	detail.Events = NewSidecarApprovalEventList()
	for _, event := range self.open.detail.Events.getAll() {
		shown := *event
		shown.Version = self.openVersion
		shown.Warnings = event.Warnings.copied()
		shown.On = slices.Contains(self.onIndexes, event.Index)
		detail.Events.Add(&shown)
	}
	detail.Access = self.open.detail.Access.copied(self.accessHours, time.Now())
	detail.Agent = self.open.detail.Agent.copied()
	detail.Files = self.open.detail.Files.copied()
	detail.OnCount = int64(len(self.onIndexes))
	detail.OffersApprove = detail.CanApprove
	detail.Instead = nil
	if !detail.OffersApprove {
		detail.Instead = self.open.detail.Instead.copied()
	}
	detail.AsksCompare = detail.CanApprove && detail.SafetyNumber != ""
	detail.Compared = self.compared && detail.AsksCompare
	if detail.AsksCompare && !detail.Compared {
		detail.CanApprove = false
	}
	// an approval of no event is a denial, which the person says as one
	detail.CanApprove = detail.CanApprove && (len(self.open.eventIndexes) == 0 || 0 < len(self.onIndexes)) && !detail.Files.waits()
	return &detail
}

// The page now, whole.
func (self *SidecarApprovalsViewController) GetSnapshot() *SidecarApprovalsSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, its rows as what changed since the version the app holds.
func (self *SidecarApprovalsViewController) GetSnapshotSince(version int64) *SidecarApprovalsSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarApprovalRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot := &SidecarApprovalsSnapshot{
		Version:            nowVersion,
		Read:               state.read.snapshot(),
		Rows:               NewSidecarApprovalRowList(),
		Answers:            NewSidecarTeamAgentWaitingAnswerList(),
		Detail:             state.detail(),
		ClosedId:           state.closedId,
		DecidingId:         state.decidingId,
		OutcomeId:          state.outcomeId,
		OutcomeSupportText: state.outcomeSupport,
		OutcomeReasonId:    state.outcomeReasonId,
		OutcomePresenceId:  state.outcomePresenceId,
		OutcomeUnlockId:    state.outcomeUnlockId,
		OutcomeUnlockWays:  SidecarUnlockWays(state.outcomeUnlockId, state.outcomeOtherDevice),
		OutcomeAlarmId:     state.outcomeAlarmId,
		OutcomeDeviceKey:   state.outcomeDeviceKey,
	}
	if snapshot.OutcomeId == SidecarApprovalsOutcomeNone && snapshot.Detail != nil && snapshot.Detail.AnswerUnsent {
		snapshot.OutcomeId = SidecarApprovalsOutcomeUnsent
	}
	for _, answer := range state.answers {
		shown := *answer
		// it is decided on its session's page alone
		shown.CanSend = false
		snapshot.Answers.Add(&shown)
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, snapshot.Rows.Add)
	return snapshot
}

// The number a person compares, twelve groups of five digits in three lines; ""
// for anything else, which is not a number to compare.
func sidecarSafetyNumberLines(digits string) string {
	const groupSize, lineGroupCount, digitCount = 5, 4, 60
	if len(digits) != digitCount || strings.Trim(digits, "0123456789") != "" {
		return ""
	}
	lines := &strings.Builder{}
	for i := 0; i < digitCount; i += groupSize {
		switch {
		case i == 0:
		case i%(groupSize*lineGroupCount) == 0:
			lines.WriteString("\n")
		default:
			lines.WriteString(" ")
		}
		lines.WriteString(digits[i : i+groupSize])
	}
	return lines.String()
}
