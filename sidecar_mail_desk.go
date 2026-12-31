//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_desk.go -- what Burner's screens share, one for each open
// Sidecar: the last book and unread counts, the changes a person makes to their
// messages, with the notice that offers Undo, what became of each Unsubscribe,
// and whether an approval finishes what they ask for (DESIGN-UI.md B2 to B4, B9,
// B12, B14, B19 and B20). It is no view controller. Burner's controllers follow it (follow), so moving between screens
// reads nothing again, and a change outlives the screen it was made on, as
// archiving a message closes it.
//
// It follows its source while a controller follows it, and no longer.
//
// A change is asked of the source once, in the order the person made them, and
// never again by itself. Every controller that holds the message shows it as
// done from when it is made (overlay), and as it was where it did not happen.

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
)

type sidecarMailDeskSettings struct {
	View *sidecarViewSettings
	// The ended changes remembered, so that a list read while one ran shows it as
	// done. 64: a read is out for less time than a person takes to make as many.
	EndedChangeCount int
	// The messages whose Unsubscribe is remembered: 256, more than a person sends
	// in one visit.
	UnsubscribeCount int
}

func defaultSidecarMailDeskSettings() *sidecarMailDeskSettings {
	view := defaultSidecarViewSettings()
	// its listeners are controllers, which wait for the frame themselves
	view.PublishInterval = 0
	// no app reads it by version
	view.HeldVersionCount = 0
	return &sidecarMailDeskSettings{
		View:             view,
		EndedChangeCount: 64,
		UnsubscribeCount: 256,
	}
}

// Why a source did not do what a person asked. Any other error is one with no
// code.
type sidecarMailRefusal struct {
	// a MAIL_ code
	code string
	// the approval it waits on: it was not done, and is not refused
	approvalId string
	// no answer came, so it may have been done
	unknown bool
	// the error it was made of, for what errors.Is and errors.As find; nil for none
	cause error
}

func (self *sidecarMailRefusal) Unwrap() error {
	return self.cause
}

func (self *sidecarMailRefusal) Error() string {
	if self.approvalId != "" {
		return "waiting for an approval"
	}
	return self.code
}

// The code of why a read or a write failed, "" for none known. That the logins or their
// store can't be used now comes first (sidecarVaultWaiting), except where it may have been
// done.
func sidecarMailErrorIdOf(err error) string {
	var refusal *sidecarMailRefusal
	var readError *sidecarReadError
	refused := errors.As(err, &refusal)
	switch reason := sidecarVaultWaiting(err); {
	case refused && refusal.unknown:
		return refusal.code
	case reason != "":
		return reason
	case refused:
		return refusal.code
	case errors.As(err, &readError):
		return readError.id
	}
	return ""
}

// Whether a read that failed with err may answer when it is made again: the mail or its device was not reached, or a
// key is not here yet. Not one that was refused, nor one of a message that is not here.
func sidecarMailMayAnswer(err error) bool {
	switch sidecarMailErrorIdOf(sidecarMailReadErrorOf(err)) {
	case sidecarMailCodeInvalid, sidecarMailCodeNotConsented, sidecarMailCodeNoMailbox, sidecarMailCodeTurnedOff, sidecarMailCodeOnReceiver,
		SidecarMailErrorNotAllowed:
		return false
	}
	return true
}

// sidecarMailErrorIdOf for a message: it was refused, whatever the policy names.
func sidecarMailSendErrorIdOf(err error) string {
	if errorId := sidecarMailErrorIdOf(err); errorId != SidecarMailErrorNotAllowed {
		return errorId
	}
	return sidecarMailErrorRefused
}

// The MAIL_ codes the controllers themselves act on (sidecar_mail.go).
const (
	sidecarMailErrorTaken      = "MAIL_TAKEN"
	sidecarMailErrorNoMailbox  = "MAIL_NO_MAILBOX"
	sidecarMailErrorInvalid    = "MAIL_INVALID"
	sidecarMailErrorRefused    = "MAIL_REFUSED"
	sidecarMailErrorBusy       = "MAIL_BUSY"
	sidecarMailErrorOnReceiver = "MAIL_ON_RECEIVER"
)

// The network's policy doesn't let this device have the address.
const SidecarMailErrorNotAllowed = "MAIL_NOT_ALLOWED"

// Another of the network's devices began to turn mail on and never finished
// (SidecarMailRecordsSnapshot.Unfinished).
const SidecarMailErrorBegunElsewhere = "MAIL_BEGUN_ELSEWHERE"

// This device was not given the network's logins (VaultErrorId).
const SidecarMailErrorNotConsented = "MAIL_NOT_CONSENTED"

// Where the desk's mail comes from. Each call ends when its ctx does.
type sidecarMailDeskSource interface {
	sidecarViewMember
	// Tells, on any goroutine, that the book or the inbox changed.
	listen(book func(), inbox func()) Sub
	readBook(ctx context.Context) (*sidecarDeskBook, error)
	readUnread(ctx context.Context) (*sidecarDeskUnread, error)
	// Sets a message's flags: how many verdicts the filter could not be taught.
	setFlags(ctx context.Context, id string, flags *sidecarDeskFlags) (int, error)
	// Asks the list that sent a message to stop, as the person's own tap: a
	// SidecarMailUnsubscribe* value of what came of it. The core keeps the
	// attempt, so asked again for one message it makes no second request.
	unsubscribe(ctx context.Context, id string) (string, error)
	readSendWhenApproved(ctx context.Context) (*sidecarDeskSendChoice, error)
	setSendWhenApproved(ctx context.Context, on bool) error
}

// The person's choice "Send when approved" on this device
// (sidecarMailDesk.setSendWhenApproved).
type sidecarDeskSendChoice struct {
	// this device can finish what they approve, and keep the choice
	offered bool
	on      bool
}

// What became of a person's Unsubscribe (SidecarMailUnsubscribe.State). Keep
// these untyped so gomobile exports them on every app platform.
const (
	// the message is no list's, or not the person's to answer
	SidecarMailUnsubscribeNone    = ""
	SidecarMailUnsubscribeOffered = "offered"
	SidecarMailUnsubscribeSending = "sending"
	SidecarMailUnsubscribeSent    = "sent"
	// it goes out once it can
	SidecarMailUnsubscribeQueued = "queued"
	// a person must approve it first: ApprovalId. Then it is pressed again
	SidecarMailUnsubscribeWaiting = "waiting"
	// the list's server said no
	SidecarMailUnsubscribeRefused = "refused"
	// no answer came, so it may have gone out
	SidecarMailUnsubscribeUnknown = "unknown"
	// it did not go out: ErrorId
	SidecarMailUnsubscribeFailed = "failed"
)

// The MAIL_ codes of a message that no Unsubscribe is safe for
// (sidecar_mail_unsubscribe.go), and of one that may have gone out.
const (
	sidecarMailErrorUnsubscribeScope     = "MAIL_UNSUBSCRIBE_SCOPE"
	sidecarMailErrorUnsubscribeHeader    = "MAIL_UNSUBSCRIBE_HEADER"
	sidecarMailErrorUnsubscribeTarget    = "MAIL_UNSUBSCRIBE_TARGET"
	sidecarMailErrorUnsubscribeSignature = "MAIL_UNSUBSCRIBE_SIGNATURE"
	sidecarMailErrorUnsubscribeUncertain = "MAIL_UNSUBSCRIBE_UNCERTAIN"
)

// The Unsubscribe of one message, as its screen shows it.
type SidecarMailUnsubscribe struct {
	// a SidecarMailUnsubscribe* value
	State string `json:"state"`
	// Unsubscribe can be pressed
	CanSend bool `json:"can_send"`
	// the approval it waits for, "" for none
	ApprovalId string `json:"approval_id"`
	// the refusal's code, "" for none
	ErrorId string `json:"error_id"`

	id string
}

// Whether the person may press it, again where it was pressed. An answer ends
// it, and so does a message that no request is safe for.
func (self *SidecarMailUnsubscribe) canSend() bool {
	switch self.State {
	case SidecarMailUnsubscribeOffered, SidecarMailUnsubscribeWaiting, SidecarMailUnsubscribeUnknown:
		return true
	case SidecarMailUnsubscribeFailed:
		switch self.ErrorId {
		case sidecarMailErrorUnsubscribeScope, sidecarMailErrorUnsubscribeHeader, sidecarMailErrorUnsubscribeTarget,
			sidecarMailErrorUnsubscribeSignature:
			return false
		}
		return true
	}
	return false
}

func sidecarMailUnsubscribeOf(id string, state string, err error) *SidecarMailUnsubscribe {
	unsubscribe := &SidecarMailUnsubscribe{id: id, State: state}
	if err != nil {
		unsubscribe.State = SidecarMailUnsubscribeFailed
		unsubscribe.ErrorId = sidecarMailErrorIdOf(err)
		var refusal *sidecarMailRefusal
		switch {
		case errors.As(err, &refusal) && refusal.approvalId != "":
			unsubscribe.State = SidecarMailUnsubscribeWaiting
			unsubscribe.ApprovalId = refusal.approvalId
		case refusal != nil && refusal.unknown || unsubscribe.ErrorId == sidecarMailErrorUnsubscribeUncertain:
			unsubscribe.State = SidecarMailUnsubscribeUnknown
		}
	}
	unsubscribe.CanSend = unsubscribe.canSend()
	return unsubscribe
}

// What a person can change of a message (SidecarMailNotice.Change). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarMailChangeRead    = "read"
	SidecarMailChangeUnread  = "unread"
	SidecarMailChangeFlag    = "flag"
	SidecarMailChangeUnflag  = "unflag"
	SidecarMailChangeArchive = "archive"
	SidecarMailChangeToInbox = "to_inbox"
	SidecarMailChangeTrash   = "trash"
	SidecarMailChangePutBack = "put_back"
	SidecarMailChangeSpam    = "spam"
	SidecarMailChangeNotSpam = "not_spam"
)

// The flags a change sets, nil for a change there is none of.
func sidecarDeskFlagsOf(change string) *sidecarDeskFlags {
	yes := true
	no := false
	switch change {
	case SidecarMailChangeRead:
		return &sidecarDeskFlags{seen: &yes}
	case SidecarMailChangeUnread:
		return &sidecarDeskFlags{seen: &no}
	case SidecarMailChangeFlag:
		return &sidecarDeskFlags{flagged: &yes}
	case SidecarMailChangeUnflag:
		return &sidecarDeskFlags{flagged: &no}
	case SidecarMailChangeArchive:
		return &sidecarDeskFlags{archive: &yes}
	case SidecarMailChangeToInbox:
		return &sidecarDeskFlags{archive: &no}
	case SidecarMailChangeTrash:
		return &sidecarDeskFlags{trash: &yes}
	case SidecarMailChangePutBack:
		return &sidecarDeskFlags{trash: &no}
	case SidecarMailChangeSpam:
		return &sidecarDeskFlags{verdict: sidecarDeskVerdictSpam}
	case SidecarMailChangeNotSpam:
		return &sidecarDeskFlags{verdict: sidecarDeskVerdictNotSpam}
	}
	return nil
}

// What a change came to (SidecarMailNotice.State). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailNoticeDone   = "done"
	SidecarMailNoticeFailed = "failed"
	// it waits for a person's approval on another device: not done, and not
	// failed
	SidecarMailNoticeWaiting = "waiting"
)

// What the person is told of a change they made, until they dismiss it or the
// app does after a while.
type SidecarMailNotice struct {
	// its own, for Undo and Dismiss
	Number int64 `json:"number"`
	// a SidecarMailChange* value
	Change string `json:"change"`
	// a SidecarMailNotice* value
	State string `json:"state"`
	// the change took an earlier one back
	Undoes  bool `json:"undoes"`
	CanUndo bool `json:"can_undo"`
	// done, and the filter could not be taught it
	NotLearned bool `json:"not_learned"`
	// the refusal's code, "" for none
	ErrorId string `json:"error_id"`
	// a message in Spam that can be reported: AnswerSpamReport takes the person's
	// answer (sidecar_mail_spam_report_ask.go). Nothing is reported without it.
	// ReportTo is a SidecarMailReportTo* value
	AsksReport bool   `json:"asks_report"`
	ReportTo   string `json:"report_to"`
	// the person has read what a report sends: where they have not, the app shows it
	// above the answer
	ReportNoticeSeen bool `json:"report_notice_seen"`
	// a SidecarMailReport* state, "" while there is none, and what it waits on
	ReportState      string `json:"report_state"`
	ReportApprovalId string `json:"report_approval_id"`
}

// One change, from when it is made. Immutable: another takes its place as it
// ends.
type sidecarMailChange struct {
	// counts the changes, so two alike are two
	number int64
	kind   string
	flags  *sidecarDeskFlags
	// the message as it was
	mail   *sidecarDeskMail
	undoes bool
	ended  bool
	failed bool
}

type sidecarMailDeskState struct {
	bookRead sidecarRead
	book     *sidecarDeskBook
	// the book was read since the source last said that it changed, so what it
	// says of the person's role counts
	bookCurrent bool
	// count the times it was asked for because it may have changed, and the last
	// of them that was answered: an answer above the count of a moment was read
	// after it
	bookAskCount    int64
	bookAnswerCount int64
	unreadRead      sidecarRead
	unread          *sidecarDeskUnread
	// rises each time the lists may have changed: when the source says so, and
	// when it is heard again after a time it was not
	inboxRevision int64
	// those under way, and the last that ended, in the order made
	changes []*sidecarMailChange
	notice  *SidecarMailNotice
	// what takes the notice's change back, nil for nothing
	undo *sidecarMailChange
	// the message that the notice asks about (AsksReport)
	reportId string
	// the Unsubscribes pressed, one for each message, the last at the end
	unsubscribes []*SidecarMailUnsubscribe
	// whether an approval finishes what the person asks for, the zero value until
	// it was read. choiceNumber counts the times they chose
	choiceRead   bool
	choiceNumber int64
	choice       sidecarDeskSendChoice
}

type sidecarMailDesk struct {
	*sidecarView[sidecarMailDeskState]
	source   sidecarMailDeskSource
	settings *sidecarMailDeskSettings

	followLock    sync.Mutex
	followerCount int

	// the view's goroutine's own
	book         *sidecarReader[sidecarMailDeskState, *sidecarDeskBook]
	unread       *sidecarReader[sidecarMailDeskState, *sidecarDeskUnread]
	flagSends    sidecarViewSends
	reportAsks   sidecarViewAsks
	reportSends  sidecarViewSends
	changeNumber int64
	listSends    sidecarViewSends
	choiceAsks   sidecarViewAsks
	choiceSends  sidecarViewSends
}

func newSidecarMailDesk(ctx context.Context, source sidecarMailDeskSource, settings *sidecarMailDeskSettings) *sidecarMailDesk {
	self := &sidecarMailDesk{
		source:   source,
		settings: settings,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailDeskState{}, sidecarViewHooks[sidecarMailDeskState]{
		member: source,
		start:  self.start,
	})
	self.book = &sidecarReader[sidecarMailDeskState, *sidecarDeskBook]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailDeskState) *sidecarRead { return &state.bookRead },
		read:   source.readBook,
		set: func(state *sidecarMailDeskState, book *sidecarDeskBook) bool {
			if !reflect.DeepEqual(state.book, book) {
				// the same book stays the same one, so no screen works it out again
				state.book = book
			}
			state.bookCurrent = true
			state.bookAnswerCount = state.bookAskCount
			return false
		},
	}
	self.unread = &sidecarReader[sidecarMailDeskState, *sidecarDeskUnread]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailDeskState) *sidecarRead { return &state.unreadRead },
		read:   source.readUnread,
		set: func(state *sidecarMailDeskState, unread *sidecarDeskUnread) bool {
			if !reflect.DeepEqual(state.unread, unread) {
				state.unread = unread
			}
			return false
		},
	}
	return self
}

// Follows the desk until the Sub closes: changed is called, on a goroutine of
// the desk's, after a change of its state (current).
func (self *sidecarMailDesk) follow(changed func()) Sub {
	sub := self.listen(changed)
	count := func(by int) {
		self.followLock.Lock()
		defer self.followLock.Unlock()
		self.followerCount += by
		// both only queue, so the desk is left as the count says
		if 0 < self.followerCount {
			self.Start()
		} else {
			self.Stop()
		}
	}
	count(1)
	var once sync.Once
	return newSub(func() {
		once.Do(func() {
			sub.Close()
			count(-1)
		})
	})
}

func (self *sidecarMailDesk) start() {
	self.keep(self.source.listen(func() {
		self.do(self.bookChanged)
	}, func() {
		self.do(self.inboxChanged)
	}))
	self.bookChanged()
	self.inboxChanged()
}

func (self *sidecarMailDesk) bookChanged() {
	self.change(func(state *sidecarMailDeskState) {
		state.bookCurrent = false
		state.bookAskCount += 1
	})
	self.book.ask(false)
	if !self.current().choiceRead {
		self.readSendWhenApproved()
	}
}

// Reads the book again after an act that may have changed it.
func (self *sidecarMailDesk) readBook() {
	self.do(self.bookChanged)
}

func (self *sidecarMailDesk) inboxChanged() {
	self.unread.ask(false)
	self.change(func(state *sidecarMailDeskState) {
		state.inboxRevision += 1
	})
}

func (self *sidecarMailDesk) readSendWhenApproved() {
	number := self.current().choiceNumber
	sidecarViewAsk(self.sidecarView, &self.choiceAsks, self.source.readSendWhenApproved, func(choice *sidecarDeskSendChoice, err error) {
		self.change(func(state *sidecarMailDeskState) {
			// one they chose since counts
			if err == nil && choice != nil && state.choiceNumber == number {
				state.choiceRead = true
				state.choice = *choice
			}
		})
	})
}

// The person turns "Send when approved" on or off for this device (DESIGN-UI.md
// B2, B9 and B12; owner, 2026-12-22). It counts from now, for what they press
// next: what waits for an approval already stays as it was asked for.
func (self *sidecarMailDesk) setSendWhenApproved(on bool) {
	if !self.checkMember() {
		return
	}
	number := int64(0)
	self.change(func(state *sidecarMailDeskState) {
		if state.choice.offered && state.choice.on != on {
			state.choice.on = on
			state.choiceNumber += 1
			number = state.choiceNumber
		}
	})
	if number == 0 {
		return
	}
	self.do(func() {
		sidecarViewSend(self.sidecarView, &self.choiceSends, func(ctx context.Context) (bool, error) {
			return on, self.source.setSendWhenApproved(ctx, on)
		}, func(_ bool, err error) {
			if err != nil && self.current().choiceNumber == number {
				// what the device kept is what a later visit has. While no screen
				// follows it is read as the next one does
				self.change(func(state *sidecarMailDeskState) {
					state.choiceRead = false
				})
				self.readSendWhenApproved()
			}
		})
	})
}

// Whether the approval of what the person presses now finishes it by itself: only
// where they chose that before (QD-2011).
func (self *sidecarMailDeskState) finishesOnApproval() bool {
	return self.choice.offered && self.choice.on
}

// Reads everything again, for a person's Retry.
func (self *sidecarMailDesk) retry() {
	self.do(func() {
		self.book.ask(true)
		self.unread.ask(true)
	})
}

// The person changes a message, given as it is now. The same change once more is
// the one under way.
func (self *sidecarMailDesk) flag(kind string, mail *sidecarDeskMail) {
	flags := sidecarDeskFlagsOf(kind)
	if flags == nil || mail == nil {
		return
	}
	if kind == SidecarMailChangeToInbox && mail.spam {
		// only the other verdict takes it out of Spam for certain
		flags.verdict = sidecarDeskVerdictNotSpam
	}
	self.do(func() {
		self.send(&sidecarMailChange{kind: kind, flags: flags, mail: mail})
	})
}

// Undo, on the notice with number. One that no longer shows takes nothing back.
func (self *sidecarMailDesk) undo(number int64) {
	self.do(func() {
		state := self.current()
		undo := state.undo
		if undo == nil || state.notice == nil || state.notice.Number != number || !state.notice.CanUndo {
			return
		}
		self.dismissNotice(number)
		self.send(undo)
	})
}

// The notice with number was seen. Another that came meanwhile stays.
func (self *sidecarMailDesk) dismiss(number int64) {
	self.do(func() {
		self.dismissNotice(number)
	})
}

func (self *sidecarMailDesk) dismissNotice(number int64) {
	self.change(func(state *sidecarMailDeskState) {
		if state.notice != nil && state.notice.Number == number {
			state.notice = nil
			state.undo = nil
		}
	})
}

func (self *sidecarMailDesk) send(change *sidecarMailChange) {
	made := *change
	for _, other := range self.current().changes {
		if !other.ended && other.mail.id == made.mail.id && other.flags.equal(made.flags) {
			return
		}
	}
	self.changeNumber += 1
	made.number = self.changeNumber
	self.change(func(state *sidecarMailDeskState) {
		state.changes = append(slices.Clone(state.changes), &made)
	})
	sidecarViewSend(self.sidecarView, &self.flagSends, func(ctx context.Context) (int, error) {
		return self.source.setFlags(ctx, made.mail.id, made.flags)
	}, func(teachFailed int, err error) {
		self.end(&made, teachFailed, err)
		if err == nil && !made.undoes && made.flags.verdict == sidecarDeskVerdictSpam {
			if source, ok := self.source.(sidecarMailSpamReportSource); ok {
				self.askReport(source, made.number, made.mail.id, false)
			}
		}
	})
}

func (self *sidecarMailDesk) end(change *sidecarMailChange, teachFailed int, err error) {
	ended := *change
	ended.ended = true
	ended.failed = err != nil
	self.change(func(state *sidecarMailDeskState) {
		if !slices.ContainsFunc(state.changes, func(other *sidecarMailChange) bool {
			return other.number == change.number
		}) {
			// the member changed meanwhile
			return
		}
		endedCount := 1
		for _, other := range state.changes {
			if other.ended {
				endedCount += 1
			}
		}
		changes := make([]*sidecarMailChange, 0, len(state.changes))
		for _, other := range state.changes {
			switch {
			case other.number == change.number:
				changes = append(changes, &ended)
			case other.ended && self.settings.EndedChangeCount < endedCount:
				endedCount -= 1
			default:
				changes = append(changes, other)
			}
		}
		state.changes = changes
		if notice := sidecarMailNoticeOf(change, teachFailed, err); notice != nil {
			state.notice = notice
			state.undo = nil
			if notice.CanUndo {
				state.undo = &sidecarMailChange{
					kind: change.kind, flags: change.mail.undo(change.flags), mail: change.mail.applied(change.flags), undoes: true,
				}
			}
		}
	})
}

// What the person is told of a change that ended, nil for nothing.
func sidecarMailNoticeOf(change *sidecarMailChange, teachFailed int, err error) *SidecarMailNotice {
	notice := &SidecarMailNotice{
		Number: change.number,
		Change: change.kind,
		State:  SidecarMailNoticeDone,
		Undoes: change.undoes,
	}
	if err == nil {
		if change.undoes || !change.flags.moves() {
			return nil
		}
		notice.CanUndo = true
		notice.NotLearned = change.flags.verdict != "" && 0 < teachFailed
		return notice
	}
	var refusal *sidecarMailRefusal
	errors.As(err, &refusal)
	if refusal != nil && refusal.approvalId != "" {
		notice.State = SidecarMailNoticeWaiting
		return notice
	}
	if change.kind == SidecarMailChangeRead {
		// opening a message marks it read: nobody asked for it, and the list still
		// shows it unread
		return nil
	}
	notice.State = SidecarMailNoticeFailed
	if refusal != nil {
		notice.ErrorId = refusal.code
	}
	return notice
}

// The message as its changes leave it, given as a source answered it: those that
// were under way when the read began, at since, or were made after, and did not
// fail. Whether one of them can have moved it.
func (self *sidecarMailDeskState) overlay(mail *sidecarDeskMail, since *sidecarMailDeskState) (*sidecarDeskMail, bool) {
	moved := false
	for _, change := range self.changes {
		if change.mail.id != mail.id || change.failed || since.ended(change.number) {
			continue
		}
		mail = mail.applied(change.flags)
		moved = moved || change.flags.moves()
	}
	return mail, moved
}

// Whether the change with number had ended.
func (self *sidecarMailDeskState) ended(number int64) bool {
	for _, change := range self.changes {
		if change.number == number {
			return change.ended
		}
	}
	return false
}

// The person asks the list that sent a message to stop. One tap is one request:
// while one is out, and after an answer that ends it, this does nothing.
func (self *sidecarMailDesk) unsubscribe(id string) {
	self.do(func() {
		approvalId := ""
		if unsubscribe := self.current().unsubscribeOf(id); unsubscribe != nil {
			if !unsubscribe.CanSend {
				return
			}
			approvalId = unsubscribe.ApprovalId
		}
		self.setUnsubscribe(sidecarMailUnsubscribeOf(id, SidecarMailUnsubscribeSending, nil))
		sidecarViewSend(self.sidecarView, &self.listSends, func(ctx context.Context) (string, error) {
			return self.source.unsubscribe(sidecarMailPressed(ctx, approvalId), id)
		}, func(state string, err error) {
			self.setUnsubscribe(sidecarMailUnsubscribeOf(id, state, err))
		})
	})
}

func (self *sidecarMailDesk) setUnsubscribe(unsubscribe *SidecarMailUnsubscribe) {
	self.change(func(state *sidecarMailDeskState) {
		unsubscribes := slices.DeleteFunc(slices.Clone(state.unsubscribes), func(other *SidecarMailUnsubscribe) bool {
			return other.id == unsubscribe.id
		})
		if over := len(unsubscribes) + 1 - self.settings.UnsubscribeCount; 0 < over {
			unsubscribes = slices.Delete(unsubscribes, 0, over)
		}
		state.unsubscribes = append(unsubscribes, unsubscribe)
	})
}

// The Unsubscribe pressed on a message, nil for none.
func (self *sidecarMailDeskState) unsubscribeOf(id string) *SidecarMailUnsubscribe {
	for _, unsubscribe := range self.unsubscribes {
		if unsubscribe.id == id {
			return unsubscribe
		}
	}
	return nil
}
