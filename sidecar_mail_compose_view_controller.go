//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_compose_view_controller.go -- the screen a message is written on
// (DESIGN-UI.md B12): a new one, an answer, one sent on, or one the Outbox holds.
// What it starts as, whom it goes to and from which address, what sending it
// would meet at each domain, Send, and what became of it.
//
// The Outbox (sidecar_mail_outbox.go) sends, and keeps what was written when the
// screen goes. Once the typing rests the message is checked: a check sends
// nothing. An answer for an earlier state of it is dropped, and what was said of
// a domain stays until the next answer, so lines do not flicker as the person
// types.
//
// While a message is sent, and while it waits for an approval of its very words,
// it cannot be changed. An approval sends it only where the person asked for that
// for this very message (QD-2011).
//
// The app's text fields are ahead of this one, so a text crosses only where it is
// not what the app sent: SidecarMailField. Typing that changes nothing else on
// the screen wakes no app.

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// What fills the screen (SidecarMailComposeSnapshot.State). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// what it needs is read, or could not be: Read. With a Quote, the app's words
	// for it are waited for
	SidecarMailComposeStateReading = "reading"
	SidecarMailComposeStateForm    = "form"
	// it went out: Sent
	SidecarMailComposeStateSent = "sent"
	// the message being answered, or the one the Outbox held, is not here any more
	SidecarMailComposeStateGone = "gone"
	// the person has no address to write from
	SidecarMailComposeStateNoAddress = "no_address"
	// an answer goes out from the category it came to, which the person paused, or
	// deleted for good (SidecarMailReplyCategoryPaused, SidecarMailReplyCategoryEnded)
	SidecarMailComposeStateCategoryPaused = "category_paused"
	SidecarMailComposeStateCategoryEnded  = "category_ended"
)

// What sending the message would meet at a domain (SidecarMailSendLine.Kind).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// the domain does not take a message of Size: at most Cap
	SidecarMailSendLineTooLarge = "too_large"
	// it depends on the mail server the domain has
	SidecarMailSendLineMaybeLarge = "maybe_large"
	// the domain takes no mail in pieces, so this device uploads about Size for it
	SidecarMailSendLineUpload = "upload"
	// another device sends it, and that takes about the time given
	SidecarMailSendLineSlow = "slow"
)

// The fields a person types into, by their place in what the controller holds.
const (
	sidecarMailFieldTo = iota
	sidecarMailFieldCc
	sidecarMailFieldBcc
	sidecarMailFieldSubject
	sidecarMailFieldText
	sidecarMailFieldCount
)

// The text of a field. The app counts the edits it sends of each field, from 1,
// and puts Text in the field where Given is true and Number is the last it sent.
// Otherwise the field stays as it is: a newer edit is on its way, and its answer
// follows. An app that takes the whole snapshot counts on from Number.
type SidecarMailField struct {
	Text   string `json:"text"`
	Given  bool   `json:"given"`
	Number int64  `json:"number"`
}

// One address of a message, as it was entered.
type SidecarMailRecipient struct {
	Address string `json:"address"`
	// no mail server could read it as an address
	Bad bool `json:"bad"`
}

type SidecarMailRecipientList struct {
	exportedList[*SidecarMailRecipient]
}

func NewSidecarMailRecipientList() *SidecarMailRecipientList {
	return &SidecarMailRecipientList{
		exportedList: *newExportedList[*SidecarMailRecipient](),
	}
}

// One of To, Cc and Bcc: the addresses entered, and what is typed after them.
type SidecarMailRecipientField struct {
	Entered *SidecarMailRecipientList `json:"entered"`
	Typed   *SidecarMailField         `json:"typed"`
}

type SidecarMailSendLine struct {
	Domain string `json:"domain"`
	// a SidecarMailSendLine* value
	Kind string `json:"kind"`
	// nil for slow
	Size *SidecarMailSize `json:"size"`
	// nil for slow and upload
	Cap *SidecarMailSize `json:"cap"`
	// slow: about this long, minutes in tens beside hours
	DelayHourCount   int64 `json:"delay_hour_count"`
	DelayMinuteCount int64 `json:"delay_minute_count"`
}

type SidecarMailSendLineList struct {
	exportedList[*SidecarMailSendLine]
}

func NewSidecarMailSendLineList() *SidecarMailSendLineList {
	return &SidecarMailSendLineList{
		exportedList: *newExportedList[*SidecarMailSendLine](),
	}
}

// What the app says in the person's language above the message being answered or
// sent on: who wrote it and when, or that it was sent on (SetQuoteLine).
type SidecarMailQuote struct {
	// a SidecarMailCompose* value
	Kind          string `json:"kind"`
	SenderName    string `json:"sender_name"`
	SenderAddress string `json:"sender_address"`
	TimeMillis    int64  `json:"time_millis"`
}

// What became of a message at one domain outside the network.
type SidecarMailSentDomain struct {
	Domain     string      `json:"domain"`
	Recipients *StringList `json:"recipients"`
	// a SidecarMailOutcome* value
	Outcome string `json:"outcome"`
	// too_large: the message and the most the domain takes, nil where they are not
	// known. queued_here: about what this app uploads to send it, in Size alone
	Size *SidecarMailSize `json:"size"`
	Cap  *SidecarMailSize `json:"cap"`
	// deferred: when it is tried again, 0 for not known
	RetryAtMillis int64 `json:"retry_at_millis"`
	// deferred at a limit of the plan: which, and what helps; nil for any other wait
	Limit *SidecarLimitText `json:"limit"`
	// refused: the mail server's code, 0 where it gave none
	ReplyCode int `json:"reply_code"`
	// it went where an active URnetwork edge could read it
	Readable bool `json:"readable"`
	// tls_refused: its mail server only couldn't be authenticated, so the person may
	// allow the domain for some days (OpenMailAllowedViewController, ShowDomain), and
	// then write to its recipients again: SendToAllowed. False where it is refused for
	// another reason, which nobody may allow
	CanAllow bool `json:"can_allow"`
}

type SidecarMailSentDomainList struct {
	exportedList[*SidecarMailSentDomain]
}

func NewSidecarMailSentDomainList() *SidecarMailSentDomainList {
	return &SidecarMailSentDomainList{
		exportedList: *newExportedList[*SidecarMailSentDomain](),
	}
}

// A message that went out, and what became of it. Never logged.
type SidecarMailSent struct {
	// a SidecarMailOutbox* value: problem, unconfirmed, on_way, cancelled or sent
	State      string      `json:"state"`
	From       string      `json:"from"`
	Recipients *StringList `json:"recipients"`
	Subject    string      `json:"subject"`
	// of what became of it
	Read    *SidecarReadState          `json:"read"`
	Domains *SidecarMailSentDomainList `json:"domains"`
	// the people of the network it went to
	Inside *StringList `json:"inside"`
	// it surely reached them: there is one, and nobody else it can have been
	InsideDelivered bool `json:"inside_delivered"`
	// This app sends it, and only while it is open: closed or in the background, it
	// starts over the next time
	KeepOpen bool `json:"keep_open"`
	// It waits for a computer to send it, and can be taken back: CancelSend. Why
	// the last try failed, "" for no failure; MAIL_NOT_WAITING where a computer has
	// it
	CanCancel     bool   `json:"can_cancel"`
	Cancelling    bool   `json:"cancelling"`
	CancelErrorId string `json:"cancel_error_id"`
	// A domain never said whether it took it, and the person can write to its
	// recipients once more: SendAgain
	CanSendAgain bool `json:"can_send_again"`
	// Discard takes its line out of the Outbox. Not while it can be taken back,
	// which is done on that line
	CanRemove bool `json:"can_remove"`
}

// Never logged.
type SidecarMailComposeSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarMailCompose* value
	Kind string `json:"kind"`
	// the message in the Outbox: Continue opens it where it was left, also from a
	// later Sidecar
	Key string `json:"key"`
	// a SidecarMailComposeState* value
	State string `json:"state"`
	// of the message being answered until it came, then of the addresses
	Read *SidecarReadState `json:"read"`
	// nil unless the app's words are waited for
	Quote *SidecarMailQuote `json:"quote"`
	// counts the times the form was filled in, each shown from the top of its text
	StartNumber int64 `json:"start_number"`
	// a link of a message filled it in, and not the person
	FromLink bool `json:"from_link"`

	// "" while none is chosen
	From string `json:"from"`
	// the addresses it can go out from
	Froms *StringList `json:"froms"`
	// An answer to a category's mail: it goes out from that category's address, the
	// only one of Froms, and its reader learns no other of the person's
	FromCategory bool `json:"from_category"`

	To      *SidecarMailRecipientField `json:"to"`
	Cc      *SidecarMailRecipientField `json:"cc"`
	Bcc     *SidecarMailRecipientField `json:"bcc"`
	Subject *SidecarMailField          `json:"subject"`
	Text    *SidecarMailField          `json:"text"`

	// what was entered and is no address
	BadCount int `json:"bad_count"`
	// more addresses than one message names, which is RecipientMaxCount
	TooMany           bool `json:"too_many"`
	RecipientMaxCount int  `json:"recipient_max_count"`
	// the last text was more than one message holds, and none of it was taken
	TextFull bool `json:"text_full"`
	// Mail to other people's addresses needs a computer that runs ur, and this
	// member has none that sends: said before they write. Such mail waits, and they
	// can take it back
	NeedsComputer bool `json:"needs_computer"`
	// what sending it would meet
	Lines *SidecarMailSendLineList `json:"lines"`
	// It could not be checked: CheckErrorId. CheckRefused where Send would be
	// refused alike
	CheckFailed  bool   `json:"check_failed"`
	CheckRefused bool   `json:"check_refused"`
	CheckErrorId string `json:"check_error_id"`

	// It is being sent, or waits for an approval of its very words: nothing of it
	// can change, but after Edit
	Locked  bool `json:"locked"`
	Sending bool `json:"sending"`
	// The person's own choice for this device, off until they make it: what waits
	// for their approval goes out the moment they give it. Offered where this
	// device can do that: SetSendWhenApproved
	OffersSendWhenApproved bool `json:"offers_send_when_approved"`
	SendWhenApproved       bool `json:"send_when_approved"`
	// a person must approve it: nothing was sent, and Send is pressed again after
	Waiting bool `json:"waiting"`
	// the approval sends it
	OnApproval bool `json:"on_approval"`
	// the last Send was refused, for ErrorId
	Refused bool   `json:"refused"`
	ErrorId string `json:"error_id"`
	// Refused: what keeps the network's mail inside, as a new network's first days
	// do, to be shown in place of ErrorId; nil for none
	Limit *SidecarLimitText `json:"limit"`
	// Refused: this same message was sent before, at this time, and was not sent
	// now; 0 otherwise. SendAnyway sends it all the same
	SentBeforeMillis int64 `json:"sent_before_ms"`
	// an earlier Send may have sent it all the same
	MaybeSent bool `json:"maybe_sent"`
	// SendAgain filled it in, and it surely was not sent since: it could arrive twice,
	// which the person reads in place of MaybeSent's words
	Again      bool `json:"again"`
	CanSend    bool `json:"can_send"`
	CanEdit    bool `json:"can_edit"`
	CanDiscard bool `json:"can_discard"`
	// The files that go along, those of a message sent on among them, those still
	// being copied (AttachFile), and those that are missing since the message was
	// closed meanwhile or the file could not be copied: none of these two go. One
	// message takes FileMaxCount files of FilesMaxByteCount together, which the
	// screen says before one is chosen
	Files             *SidecarMailAttachedFileList `json:"files"`
	FilesByteCount    int64                        `json:"files_byte_count"`
	FileMaxCount      int                          `json:"file_max_count"`
	FilesMaxByteCount int64                        `json:"files_max_byte_count"`
	// a file can be attached now
	CanAttach bool `json:"can_attach"`
	// files of the message sent on are Missing, and can be copied again: CopyFilesAgain
	CanCopyFilesAgain bool `json:"can_copy_files_again"`
	// a SidecarMailAttach* value for the last file that was not attached, and its
	// name; "" for none
	AttachErrorId   string `json:"attach_error_id"`
	AttachErrorName string `json:"attach_error_name"`
	// What is written here is there after the app closes: this device keeps it,
	// sealed, and nothing but Send sends it. Where it is false, it is gone with the
	// app
	Kept bool `json:"kept"`

	// nil while it did not go out
	Sent *SidecarMailSent `json:"sent"`
}

// Called when the screen changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailComposeListener interface {
	MailComposeChanged()
}

// CheckSend at one domain.
type sidecarDeskSendCheck struct {
	// in lower case
	domain string
	// it takes no message in parts, so its size counts
	data         bool
	byteCount    int64
	capByteCount int64
	// a sidecarDeskPrediction* value
	prediction string
	delay      time.Duration
	// about what this device uploads to send it, in whole MB, 0 for not known
	uploadByteCount int64
}

// CheckSend's predictions, by the core's own words (sidecar_mail_send.go).
const (
	sidecarDeskPredictionOk       = "ok"
	sidecarDeskPredictionTooLarge = "too_large"
	sidecarDeskPredictionUnknown  = "unknown"
)

// What writing a message reads. Each call ends when its ctx does.
type sidecarMailComposeSource interface {
	// nil where the device holds none with that id
	readMessage(ctx context.Context, id string) (*sidecarDeskMessage, error)
	// What sending a draft would meet at each domain outside the network, in the
	// recipients' order. Nothing is sent.
	checkSend(ctx context.Context, draft *sidecarDeskDraft) ([]*sidecarDeskSendCheck, error)
	// Who sends the member's mail outside the network, a sidecarMailSender* value.
	outsideSender(ctx context.Context) (string, error)
}

type sidecarMailComposeSettings struct {
	View   *sidecarViewSettings
	Limits *sidecarMailComposeLimits
	// How long the typing rests before the message is checked: 600 ms, longer than
	// a pause between words.
	CheckDelay time.Duration
	// How long the typing rests before this device keeps the message: 1 s, which is
	// the most a closed app loses.
	KeepDelay time.Duration
	// The longest the copying of one file takes: 10 minutes, for one that the
	// system fetches from a cloud as it is read.
	AttachTimeout time.Duration
}

func defaultSidecarMailComposeSettings() *sidecarMailComposeSettings {
	return &sidecarMailComposeSettings{
		View:       defaultSidecarViewSettings(),
		Limits:     defaultSidecarMailComposeLimits(),
		CheckDelay: 600 * time.Millisecond,
		KeepDelay:  time.Second,

		AttachTimeout: 10 * time.Minute,
	}
}

// What the screen was opened for.
type sidecarMailComposeTarget struct {
	// a SidecarMailCompose* value, "" for a message of the Outbox
	kind string
	// the message being answered or sent on, "" for none
	messageId string
	// the inbox it was opened from, "" for none
	from string
	// the link of that message that a new one is filled in from, 0 for none
	link int
}

// A text the controller gave the app. count tells one from the next.
type sidecarMailFill struct {
	count  int64
	text   string
	number int64
}

// What the app's field has: the last text it sent or was given, and the number
// of its last edit.
type sidecarMailTyped struct {
	text   string
	number int64
}

type sidecarMailComposeState struct {
	// without the texts and the version. Immutable
	shown *SidecarMailComposeSnapshot
	fills [sidecarMailFieldCount]sidecarMailFill
}

// Writes a message. Its methods return at once and are safe for concurrent use.
// Open it for one message, with Write, Reply, Forward or Continue: the first of
// them counts.
type SidecarMailComposeViewController struct {
	*sidecarView[sidecarMailComposeState]
	source   sidecarMailComposeSource
	desk     *sidecarMailDesk
	outbox   *sidecarMailOutbox
	settings *sidecarMailComposeSettings

	// the texts as they are now, which a snapshot that is taken whole gives
	fieldLock sync.Mutex
	fields    [sidecarMailFieldCount]sidecarMailTyped

	// the view's goroutine's own
	target  *sidecarMailComposeTarget
	kind    string
	key     string
	showing bool

	messageAsks sidecarViewAsks
	messageRead sidecarRead
	// held until the form was filled in from it
	message *sidecarDeskMessage
	// what the link asks for, held alike
	linkMessage *SidecarMailLinkMessage
	// the app's words for the quote, "" until it said them
	quoteLine string

	startNumber int64
	// what the form was filled in with
	begin       *sidecarMailForm
	form        *sidecarMailForm
	forwardFrom string
	// the message it answers or sends on, "" for none
	about string
	// it is written from one whose answer was lost
	again     bool
	textFull  bool
	discarded bool

	// the message as the Outbox holds it, nil for none
	send *sidecarMailSend
	// Send was pressed, and the Outbox has not taken it yet
	submitted bool

	senderAsks sidecarViewAsks
	// a sidecarMailSender* value
	outsideSender string

	keepAsks sidecarViewAsks

	// copies the files one after another
	attaches        sidecarViewSends
	attaching       []*sidecarMailAttaching
	attachCount     atomic.Int64
	attachErrorId   string
	attachErrorName string
	// CopyFilesAgain reads the message
	copyingAgain bool

	checkAsks sidecarViewAsks
	// what the last answer was for, and what it was
	checkedDraft *sidecarDeskDraft
	checked      []*sidecarDeskSendCheck
	checkFailed  bool
	checkErrorId string

	fills [sidecarMailFieldCount]sidecarMailFill
}

func newSidecarMailComposeViewController(
	ctx context.Context,
	source sidecarMailComposeSource,
	desk *sidecarMailDesk,
	outbox *sidecarMailOutbox,
	settings *sidecarMailComposeSettings,
) *SidecarMailComposeViewController {
	self := &SidecarMailComposeViewController{
		source:   source,
		desk:     desk,
		outbox:   outbox,
		settings: settings,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailComposeState{
		shown: newSidecarMailComposeSnapshot(&sidecarRead{}),
	}, sidecarViewHooks[sidecarMailComposeState]{
		member: desk.source,
		left: func(state *sidecarMailComposeState) {
			state.shown = newSidecarMailComposeSnapshot(&sidecarRead{hidden: SidecarReadNotAllowed})
			self.do(self.leave)
		},
		start: self.start,
		stop:  self.stop,
	})
	return self
}

func newSidecarMailComposeSnapshot(read *sidecarRead) *SidecarMailComposeSnapshot {
	return &SidecarMailComposeSnapshot{
		Kind: SidecarMailComposeNew, State: SidecarMailComposeStateReading, Read: read.snapshot(),
		Froms: NewStringList(), Lines: NewSidecarMailSendLineList(), Files: NewSidecarMailAttachedFileList(),
	}
}

func (self *SidecarMailComposeViewController) AddListener(listener SidecarMailComposeListener) Sub {
	return self.listen(listener.MailComposeChanged)
}

// The whole screen as it is now.
func (self *SidecarMailComposeViewController) GetSnapshot() *SidecarMailComposeSnapshot {
	return self.GetSnapshotSince(0)
}

// The screen as it is now, with the texts that the app does not have since
// version; 0 for none.
func (self *SidecarMailComposeViewController) GetSnapshotSince(version int64) *SidecarMailComposeSnapshot {
	now, nowVersion, held := self.since(version)
	// after the state: a text the form was given since is in one of them, and one
	// typed since carries its number
	fields := func() [sidecarMailFieldCount]sidecarMailTyped {
		self.fieldLock.Lock()
		defer self.fieldLock.Unlock()
		return self.fields
	}()
	snapshot := *now.shown
	snapshot.Version = nowVersion
	if snapshot.State != SidecarMailComposeStateForm {
		return &snapshot
	}
	fieldOf := func(field int) *SidecarMailField {
		fill := now.fills[field]
		switch {
		case held == nil || held.shown.State != SidecarMailComposeStateForm:
			// the app has no text of a screen that was no form
			return &SidecarMailField{Text: fields[field].text, Given: true, Number: fields[field].number}
		case held.fills[field].count != fill.count:
			return &SidecarMailField{Text: fill.text, Given: true, Number: fill.number}
		}
		return &SidecarMailField{Number: fill.number}
	}
	for i, recipients := range []**SidecarMailRecipientField{&snapshot.To, &snapshot.Cc, &snapshot.Bcc} {
		*recipients = &SidecarMailRecipientField{Entered: (*recipients).Entered, Typed: fieldOf(sidecarMailFieldTo + i)}
	}
	snapshot.Subject = fieldOf(sidecarMailFieldSubject)
	snapshot.Text = fieldOf(sidecarMailFieldText)
	return &snapshot
}

// Opens a new message, from the inbox the person was in; "" for none.
func (self *SidecarMailComposeViewController) Write(from string) {
	self.open(&sidecarMailComposeTarget{kind: SidecarMailComposeNew, from: from}, "")
}

// Opens a new message as a link of another asks for it, by the link's Number: its
// addresses, subject and text, and nothing else it may name. The person sees that
// it was the link's doing, and nothing is sent until they press Send.
func (self *SidecarMailComposeViewController) WriteFromLink(messageId string, number int) {
	self.open(&sidecarMailComposeTarget{kind: SidecarMailComposeNew, messageId: messageId, link: number}, "")
}

// Opens an answer to a message.
func (self *SidecarMailComposeViewController) Reply(messageId string) {
	self.open(&sidecarMailComposeTarget{kind: SidecarMailComposeReply, messageId: messageId}, "")
}

// Opens a message sent on.
func (self *SidecarMailComposeViewController) Forward(messageId string) {
	self.open(&sidecarMailComposeTarget{kind: SidecarMailComposeForward, messageId: messageId}, "")
}

// Opens a message of the Outbox where it was left, by its key.
func (self *SidecarMailComposeViewController) Continue(key string) {
	self.open(&sidecarMailComposeTarget{}, key)
}

func (self *SidecarMailComposeViewController) open(target *sidecarMailComposeTarget, key string) {
	self.act(func() {
		if self.target != nil {
			return
		}
		self.target = target
		self.kind = target.kind
		self.about = target.messageId
		if self.key = key; key == "" {
			self.key = newSidecarMailSendKey()
		}
		self.send = self.outbox.current().find(self.key)
		self.startForm()
		self.readMessage(false)
	})
}

// The app's words for the snapshot's Quote, in the person's language: one line,
// such as who wrote the message and when. The form is filled in once with them.
func (self *SidecarMailComposeViewController) SetQuoteLine(line string) {
	self.act(func() {
		if self.quoteLine == "" {
			self.quoteLine = sidecarMailLine(line)
			self.startForm()
		}
	})
}

// The address it goes out from, one of Froms.
func (self *SidecarMailComposeViewController) SetFrom(address string) {
	self.act(func() {
		self.edit(func(form *sidecarMailForm) {
			if slices.Contains(self.froms(), address) {
				form.from = address
			}
		})
	})
}

// The person types into a field of addresses, a SidecarMailRecipients* value.
// number counts the app's edits of that field.
func (self *SidecarMailComposeViewController) SetRecipientText(field string, text string, number int64) {
	place := slices.Index([]string{SidecarMailRecipientsTo, SidecarMailRecipientsCc, SidecarMailRecipientsBcc}, field)
	if place < 0 {
		return
	}
	self.act(func() {
		self.typed(sidecarMailFieldTo+place, text, number)
		self.edit(func(form *sidecarMailForm) {
			cut, _ := sidecarMailCutCount(text, self.settings.Limits.RecipientTextMaxCount)
			recipients := form.field(field)
			*recipients = recipients.typeText(cut)
		})
	})
}

// The person is done with a field of addresses.
func (self *SidecarMailComposeViewController) EnterRecipients(field string) {
	self.act(func() {
		self.edit(func(form *sidecarMailForm) {
			if recipients := form.field(field); recipients != nil {
				*recipients = recipients.enter()
			}
		})
	})
}

func (self *SidecarMailComposeViewController) RemoveRecipient(field string, address string) {
	self.act(func() {
		self.edit(func(form *sidecarMailForm) {
			if recipients := form.field(field); recipients != nil {
				*recipients = recipients.without(address)
			}
		})
	})
}

// The person types the subject. number counts the app's edits of it.
func (self *SidecarMailComposeViewController) SetSubject(text string, number int64) {
	self.act(func() {
		self.typed(sidecarMailFieldSubject, text, number)
		self.edit(func(form *sidecarMailForm) {
			form.subject = self.settings.Limits.subject(text)
		})
	})
}

// The person types the text. number counts the app's edits of it. One that is
// more than a message holds is not taken: the field gets back what it had.
func (self *SidecarMailComposeViewController) SetText(text string, number int64) {
	self.act(func() {
		self.typed(sidecarMailFieldText, text, number)
		full := false
		self.edit(func(form *sidecarMailForm) {
			if _, full = sidecarMailCutCount(text, self.settings.Limits.TextMaxCount); full && len(form.text) < len(text) {
				return
			}
			full = false
			form.text = text
		})
		self.textFull = full
	})
}

// Checks the message again, where it could not be.
func (self *SidecarMailComposeViewController) CheckAgain() {
	self.act(func() {
		self.askCheck(0)
	})
}

// The person's choice for this device: a message that waits for their approval
// goes out the moment they give it, and an address is made (B2, B9 and B12;
// QD-2011; owner, 2026-12-22). It counts for what they press next.
func (self *SidecarMailComposeViewController) SetSendWhenApproved(on bool) {
	self.desk.setSendWhenApproved(on)
	self.act(func() {})
}

// Send, and Send again once another device approved it. The approval sends it by
// itself only with the snapshot's SendWhenApproved.
func (self *SidecarMailComposeViewController) Send() {
	self.sendForm(false)
}

// The second, plain act for a message that wasn't sent because it was sent before
// (SidecarMailComposeSnapshot.SentBeforeMillis): sends it all the same. Changed
// since, it is another message, and this does nothing.
func (self *SidecarMailComposeViewController) SendAnyway() {
	self.sendForm(true)
}

func (self *SidecarMailComposeViewController) sendForm(anyway bool) {
	self.act(func() {
		if self.form == nil {
			return
		}
		if !self.locked() {
			// what is still being typed goes too
			self.form = self.form.enter()
		}
		draft := self.form.draft(self.settings.Limits)
		if draft == nil || !self.canSend() {
			return
		}
		draft.key = self.key
		send := self.kept()
		// what the person chose holds for the very message they chose it for, so
		// Send after an approval keeps it
		held := self.send
		same := held != nil && held.form.sends(send.form)
		if anyway && (!same || held.sentBeforeMillis == 0) {
			return
		}
		if same {
			send.againMillis = held.againMillis
		}
		if anyway {
			send.againMillis = held.sentBeforeMillis
		}
		if draft.equal(self.checkedDraft) && !self.checkFailed {
			send.outside = []string{}
			for _, check := range self.checked {
				send.outside = append(send.outside, check.domain)
			}
		}
		self.submitted = true
		self.checkAsks.drop()
		self.outbox.send(send, draft, self.desk.current().finishesOnApproval(), func() {
			self.act(func() {
				self.submitted = false
				self.followOutbox()
				// one that came back at once can be changed again
				self.askCheck(0)
			})
		})
	})
}

// The person changes a message that waits for an approval, which then sends
// nothing. The snapshot is locked, and cannot be edited, until that is sure.
func (self *SidecarMailComposeViewController) Edit() {
	self.act(func() {
		if self.canEdit() {
			self.outbox.edit(self.key)
		}
	})
}

// The person throws the message away, or is done with one that went.
func (self *SidecarMailComposeViewController) Discard() {
	self.act(func() {
		if self.submitted || self.send != nil && self.send.stage == SidecarMailOutboxSending {
			return
		}
		self.discarded = true
		self.dropAttaching()
		self.outbox.discard(self.key)
	})
}

// Reads what the screen needs again, for the person's Retry.
func (self *SidecarMailComposeViewController) Refresh() {
	self.act(func() {
		self.desk.retry()
		self.readMessage(true)
		self.askCheck(0)
	})
}

// Reads again what became of a message that went.
func (self *SidecarMailComposeViewController) RetryOutcomes() {
	self.act(func() {
		self.outbox.refresh(self.key)
	})
}

// Takes back a message that waits for a computer to send it (SidecarMailSent.CanCancel).
func (self *SidecarMailComposeViewController) CancelSend() {
	self.act(func() {
		self.outbox.cancel(self.key)
	})
}

// Writes a message anew to the recipients at the domains that never said whether
// they took it (SidecarMailSent.CanSendAgain): the screen is a form then, filled in
// with what went, and nothing goes until the person presses Send. The first one
// stays in the Outbox as it is.
func (self *SidecarMailComposeViewController) SendAgain() {
	self.act(func() {
		self.writeAgain(self.send.againForm(), true)
	})
}

// As SendAgain, to the recipients at domain, once the person allowed it
// (SidecarMailSentDomain.CanAllow). None of them has the message, so it is no
// second one. Sent before that it is refused the same way.
func (self *SidecarMailComposeViewController) SendToAllowed(domain string) {
	self.act(func() {
		self.writeAgain(self.send.allowedForm(domain), false)
	})
}

// Makes the screen the form of a message that went before, nil for nothing. With
// maybeSent its recipients may have it already.
func (self *SidecarMailComposeViewController) writeAgain(form *sidecarMailForm, maybeSent bool) {
	if form == nil {
		return
	}
	sent := self.send
	// a message of its own: the core sends one key once
	self.target = &sidecarMailComposeTarget{}
	self.key = newSidecarMailSendKey()
	self.send = nil
	self.kind, self.about = sent.kind, sent.about
	self.again = maybeSent
	self.textFull = false
	self.attachErrorId, self.attachErrorName = "", ""
	self.startNumber += 1
	// all of it is the person's own words
	self.begin = &sidecarMailForm{}
	self.form = form
	self.fillFrom()
	self.askCheck(0)
	self.askKeep()
}

// Queues an action, after which the screen is worked out once.
func (self *SidecarMailComposeViewController) act(action func()) {
	self.do(func() {
		if self.checkMember() {
			action()
			self.workOut()
		}
	})
}

func (self *SidecarMailComposeViewController) start() {
	self.showing = true
	self.keep(self.desk.follow(func() {
		self.act(self.followDesk)
	}))
	self.keep(self.outbox.follow(func() {
		self.act(self.followOutbox)
	}))
	self.followOutbox()
	self.followDesk()
	self.readMessage(false)
	self.askSender()
	self.askCheck(0)
	self.workOut()
}

// Reads who sends mail outside the network, each time the screen shows: a computer
// may have come since.
func (self *SidecarMailComposeViewController) askSender() {
	sidecarViewAsk(self.sidecarView, &self.senderAsks, self.source.outsideSender, func(sender string, err error) {
		if err != nil {
			sender = sidecarMailSenderUnknown
		}
		self.outsideSender = sender
		self.workOut()
	})
}

// The screen goes: what was written is kept.
func (self *SidecarMailComposeViewController) stop() {
	self.showing = false
	switch {
	case self.form == nil || self.discarded || self.submitted:
	case self.written():
		self.outbox.save(self.kept())
	case 0 < len(self.form.files) && self.ctx.Err() == nil:
		// a message sent on, with nothing but its own files: the screen may come back
	case self.send == nil || self.send.stage == SidecarMailOutboxDraft:
		// the person emptied it, perhaps after it was kept once
		self.outbox.discard(self.key)
	}
}

// The member changed: what they wrote is nobody else's.
func (self *SidecarMailComposeViewController) leave() {
	self.message = nil
	self.linkMessage = nil
	self.begin = nil
	self.form = nil
	self.send = nil
	self.dropAttaching()
	self.attachErrorId, self.attachErrorName = "", ""
	self.checkedDraft = nil
	self.checked = nil
	self.outsideSender = sidecarMailSenderUnknown
	self.fills = [sidecarMailFieldCount]sidecarMailFill{}
	self.fieldLock.Lock()
	defer self.fieldLock.Unlock()
	self.fields = [sidecarMailFieldCount]sidecarMailTyped{}
}

// No file still being copied joins the message.
func (self *SidecarMailComposeViewController) dropAttaching() {
	for _, attaching := range self.attaching {
		attaching.removed = true
		attaching.cancel()
	}
	self.attaching = nil
}

// Whether there is anything of the person's to keep: words, files, or one that is
// still being copied.
func (self *SidecarMailComposeViewController) written() bool {
	return self.form.writtenSince(self.begin) || slices.ContainsFunc(self.attaching, func(attaching *sidecarMailAttaching) bool { return !attaching.ofMessage })
}

// The message as the Outbox is to hold it. A file that is still being copied is
// missing from it until it is there.
func (self *SidecarMailComposeViewController) kept() *sidecarMailSend {
	form := self.form.enter()
	for _, attaching := range self.attaching {
		form.missing = append(slices.Clip(form.missing), attaching.name)
	}
	return &sidecarMailSend{key: self.key, kind: self.kind, form: form, about: self.about, maybeSent: self.again, again: self.again}
}

func (self *SidecarMailComposeViewController) followDesk() {
	desk := self.desk.current()
	self.startForm()
	self.fillFrom()
	if self.message == nil && self.form == nil && self.messageRead.failed && desk.bookRead.answered && !desk.bookRead.failed {
		// what kept it from being read may be over
		self.readMessage(false)
	}
}

func (self *SidecarMailComposeViewController) followOutbox() {
	wasLocked := self.locked()
	self.send = self.outbox.current().find(self.key)
	self.startForm()
	if wasLocked != self.locked() {
		// one that is sent or waits is not checked, and one that can be changed
		// again is
		self.askCheck(0)
	}
}

func (self *SidecarMailComposeViewController) readMessage(asked bool) {
	if self.target == nil || self.target.messageId == "" || self.message != nil || self.form != nil || !self.showing {
		return
	}
	target := self.target
	type answered struct {
		message     *sidecarDeskMessage
		linkMessage *SidecarMailLinkMessage
	}
	self.messageRead.begin(asked)
	sidecarViewAsk(self.sidecarView, &self.messageAsks, func(ctx context.Context) (*answered, error) {
		message, err := self.readWhole(ctx, target.messageId, target.kind == SidecarMailComposeForward)
		if err != nil || message == nil || target.link == 0 {
			return &answered{message: message}, err
		}
		linkMessage, err := self.readLink(ctx, target)
		if err != nil || linkMessage == nil {
			return &answered{}, err
		}
		return &answered{message: message, linkMessage: linkMessage}, nil
	}, func(answer *answered, err error) {
		if err != nil {
			self.messageRead.fail(err, time.Time{})
		} else {
			self.messageRead.answer(answer.message == nil)
			self.message = answer.message
			self.linkMessage = answer.linkMessage
		}
		self.startForm()
		self.workOut()
	})
}

// What the link that was opened asks for, nil where the message has none such.
func (self *SidecarMailComposeViewController) readLink(ctx context.Context, target *sidecarMailComposeTarget) (*SidecarMailLinkMessage, error) {
	source, ok := self.source.(sidecarMailSentSource)
	if !ok {
		return nil, nil
	}
	sent, err := source.readSent(ctx, target.messageId)
	if err != nil || sent == nil || sent.link(target.link) == nil {
		return nil, err
	}
	return sent.link(target.link).MailTo, nil
}

// Why an answer to this message cannot be written, a SidecarMailReplyCategory* value,
// "" where it can.
func (self *SidecarMailComposeViewController) categoryBlocked() string {
	if self.kind != SidecarMailComposeReply || self.message == nil {
		return ""
	}
	return self.desk.current().book.categoryReplyBlocked(self.message.mail.category())
}

// Whether the book is still being read that says if the category this answer goes out from is
// paused or deleted for good: until then it is not written. A book that can't be read leaves
// it to the core, which judges the answer itself.
func (self *SidecarMailComposeViewController) categoryWaits() bool {
	if self.kind != SidecarMailComposeReply || self.message == nil || self.message.mail.category() == "" {
		return false
	}
	desk := self.desk.current()
	return desk.book == nil && !desk.bookRead.failed && !desk.bookRead.offline
}

// Fills the form in, once, when what it needs is there.
func (self *SidecarMailComposeViewController) startForm() {
	if self.target == nil || self.form != nil {
		return
	}
	limits := self.settings.Limits
	switch self.target.kind {
	case SidecarMailComposeNew:
		switch {
		case self.desk.current().book == nil:
			return
		case self.target.link == 0:
			self.form = &sidecarMailForm{}
		case self.linkMessage == nil:
			return
		default:
			self.form = limits.linkForm(self.linkMessage)
			if self.message.mail.category() == "" {
				// the sender knows this address, and learns no other
				self.forwardFrom = self.message.mail.address
			}
			self.message = nil
			self.linkMessage = nil
		}
	case SidecarMailComposeReply, SidecarMailComposeForward:
		if self.message == nil || self.quoteLine == "" || self.categoryWaits() || self.categoryBlocked() != "" {
			return
		}
		if self.kind == SidecarMailComposeReply {
			self.form = limits.replyForm(self.message, self.quoteLine)
		} else {
			self.form = limits.forwardForm(self.message, self.quoteLine)
			if self.message.mail.category() == "" {
				// never a category's address, which is no address to write from
				self.forwardFrom = self.message.mail.address
			}
		}
		// its text goes on in the form alone
		sentOn := self.message
		self.message = nil
		if self.kind == SidecarMailComposeForward {
			defer self.takeFiles(sentOn, nil)
		}
	default:
		if self.send == nil {
			return
		}
		self.kind = self.send.kind
		self.form = self.send.form
		self.about = self.send.about
	}
	self.startNumber += 1
	self.begin = self.form
	if self.target.kind == "" {
		// all of a message the Outbox holds is the person's own words
		self.begin = &sidecarMailForm{}
	}
	self.fillFrom()
	self.askCheck(0)
}

// Fills in the address to write from, where none is chosen.
func (self *SidecarMailComposeViewController) fillFrom() {
	if self.form == nil || self.locked() {
		return
	}
	if self.form.category {
		// a category that got another address since goes on writing from that one
		if from := self.desk.current().book.categoryAddressNow(self.form.from); from != self.form.from {
			next := *self.form
			next.from = from
			self.form = &next
			self.askCheck(0)
		}
		return
	}
	if self.form.from != "" {
		return
	}
	asked := self.forwardFrom
	if self.target.from != "" {
		asked = self.target.from
	}
	if from := sidecarMailFromOf(self.desk.current().book.froms(), asked, self.outbox.current().lastFrom); from != "" {
		next := *self.form
		next.from = from
		self.form = &next
		self.askCheck(0)
	}
}

// The addresses it can go out from. An answer's own stands with the person's, and a
// category's stands alone.
func (self *SidecarMailComposeViewController) froms() []string {
	if self.form != nil && self.form.category {
		return []string{self.form.from}
	}
	froms := self.desk.current().book.froms()
	if self.form != nil && self.form.from != "" && !slices.Contains(froms, self.form.from) {
		froms = slices.Insert(froms, 0, self.form.from)
	}
	return froms
}

// The app sent an edit of a field: that is what its field has.
func (self *SidecarMailComposeViewController) typed(field int, text string, number int64) {
	self.fieldLock.Lock()
	defer self.fieldLock.Unlock()
	self.fields[field] = sidecarMailTyped{text: text, number: number}
}

func (self *SidecarMailComposeViewController) edit(change func(form *sidecarMailForm)) {
	if self.form == nil || self.locked() {
		return
	}
	next := *self.form
	change(&next)
	self.textFull = false
	if next.from == self.form.from && !next.changedFrom(self.form) {
		return
	}
	self.form = &next
	if self.send != nil && self.send.stage == SidecarMailOutboxNotSent {
		// what was refused was another message
		self.outbox.save(self.kept())
	}
	self.askCheck(self.settings.CheckDelay)
	self.askKeep()
}

// Has the device keep the message as it is once the typing rests, since an app in
// the background may end without a word. No list has it while it is written here.
func (self *SidecarMailComposeViewController) askKeep() {
	if !self.outbox.current().keeps {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.keepAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.KeepDelay)
	}, func(_ bool, err error) {
		if err == nil {
			self.keepNow()
		}
	})
}

// Has the device keep the message as it is. Once the screen is gone a list has it.
func (self *SidecarMailComposeViewController) keepNow() {
	if !self.outbox.current().keeps || self.form == nil || self.locked() || self.discarded || !self.written() ||
		self.send != nil && self.send.stage == SidecarMailOutboxNotSent {
		return
	}
	kept := self.kept()
	kept.open = self.showing
	self.outbox.save(kept)
}

// Whether what is written, or being typed, is other than in a form before.
func (self *sidecarMailForm) changedFrom(before *sidecarMailForm) bool {
	return self.subject != before.subject || self.text != before.text || !sidecarMailFilesEqual(self.files, before.files) || !slices.Equal(self.missing, before.missing) ||
		!self.to.equal(before.to) || !self.cc.equal(before.cc) || !self.bcc.equal(before.bcc)
}

func (self *SidecarMailComposeViewController) locked() bool {
	return self.submitted || self.send.locked()
}

func (self *SidecarMailComposeViewController) canSend() bool {
	return self.form != nil && !self.submitted && len(self.attaching) == 0 && len(self.form.missing) == 0 && (self.send == nil || self.send.stage == SidecarMailOutboxDraft ||
		self.send.stage == SidecarMailOutboxNotSent || self.send.stage == SidecarMailOutboxWaiting) && self.form.draft(self.settings.Limits) != nil
}

func (self *SidecarMailComposeViewController) canEdit() bool {
	return !self.submitted && self.send != nil && !self.send.withdrawing &&
		(self.send.stage == SidecarMailOutboxWaiting || self.send.stage == SidecarMailOutboxOnApproval)
}

// Asks for a check of the message as it is, once the typing rests for delay.
// What is on its way for an earlier state of it answers nobody; what was
// answered stays.
func (self *SidecarMailComposeViewController) askCheck(delay time.Duration) {
	self.checkAsks.drop()
	if self.form == nil || self.locked() {
		return
	}
	draft := self.form.draft(self.settings.Limits)
	if draft != nil {
		draft.key = self.key
	}
	if draft == nil {
		// nothing that could be sent: nothing is said of it
		self.checkedDraft = nil
		self.checked = nil
		self.checkFailed = false
		return
	}
	if draft.equal(self.checkedDraft) && !self.checkFailed || !self.showing {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.checkAsks, func(ctx context.Context) ([]*sidecarDeskSendCheck, error) {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
		return self.source.checkSend(ctx, draft)
	}, func(checked []*sidecarDeskSendCheck, err error) {
		self.checkFailed = err != nil
		self.checkErrorId = ""
		self.checkedDraft = draft
		self.checked = checked
		if err != nil {
			self.checkedDraft = nil
			self.checked = nil
			self.checkErrorId = sidecarMailSendErrorIdOf(err)
		}
		self.workOut()
	})
}

// §18.5's lines for the domains the message goes to: a message a domain takes no
// part of, one it may not take, and one that takes a while. None for anything
// else, or where a number its line needs is missing.
func sidecarMailSendLinesOf(checks []*sidecarDeskSendCheck, recipients []string) *SidecarMailSendLineList {
	named := map[string]bool{}
	for _, recipient := range recipients {
		named[sidecarMailAddressDomain(recipient)] = true
	}
	lines := NewSidecarMailSendLineList()
	for _, check := range checks {
		line := &SidecarMailSendLine{Domain: check.domain}
		over := 0 < check.capByteCount && check.capByteCount < check.byteCount
		switch {
		case !named[strings.ToLower(check.domain)]:
			continue
		case check.prediction == sidecarDeskPredictionTooLarge && over:
			line.Kind = SidecarMailSendLineTooLarge
		case check.prediction == sidecarDeskPredictionUnknown && over:
			line.Kind = SidecarMailSendLineMaybeLarge
		case check.prediction == sidecarDeskPredictionOk && check.data && 0 < check.uploadByteCount:
			line.Kind = SidecarMailSendLineUpload
			line.Size = sidecarMailUploadOf(check.uploadByteCount)
			lines.Add(line)
			continue
		case check.prediction == sidecarDeskPredictionOk && check.data && 0 < check.delay:
			line.Kind = SidecarMailSendLineSlow
			line.DelayHourCount, line.DelayMinuteCount = sidecarMailDelayOf(check.delay)
			lines.Add(line)
			continue
		default:
			continue
		}
		line.Size = sidecarMailSizeOf(check.byteCount, true)
		line.Cap = sidecarMailSizeOf(check.capByteCount, false)
		lines.Add(line)
	}
	return lines
}

// Whether the core refused the message itself, as Send would.
func sidecarMailCheckRefused(errorId string) bool {
	switch errorId {
	case sidecarMailErrorInvalid, sidecarMailErrorRefused, sidecarMailErrorNoMailbox, SidecarMailErrorNotConsented:
		return true
	}
	return false
}

// Works out what the app draws. A field whose text is not what the app has is
// given to it.
func (self *SidecarMailComposeViewController) workOut() {
	if self.form != nil {
		self.fill([sidecarMailFieldCount]string{
			self.form.to.typed, self.form.cc.typed, self.form.bcc.typed, self.form.subject, self.form.text,
		})
	}
	shown := self.shown()
	self.change(func(state *sidecarMailComposeState) {
		state.shown = shown
		state.fills = self.fills
	})
}

func (self *SidecarMailComposeViewController) fill(texts [sidecarMailFieldCount]string) {
	self.fieldLock.Lock()
	defer self.fieldLock.Unlock()
	for field, text := range texts {
		if held := self.fields[field]; held.text != text {
			self.fields[field].text = text
			self.fills[field] = sidecarMailFill{count: self.fills[field].count + 1, text: text, number: held.number}
		}
	}
}

func (self *SidecarMailComposeViewController) shown() *SidecarMailComposeSnapshot {
	desk := self.desk.current()
	read := &desk.bookRead
	if self.form == nil && self.target != nil && self.target.messageId != "" && self.linkMessage == nil && (read.hidden == "" || self.messageRead.answered) {
		read = &self.messageRead
	}
	if self.form == nil && self.quoteLine != "" && self.categoryWaits() {
		read = &desk.bookRead
	}
	snapshot := newSidecarMailComposeSnapshot(read)
	snapshot.Key = self.key
	if self.kind != "" {
		snapshot.Kind = self.kind
	}
	switch {
	case self.target == nil:
	case self.send != nil && self.send.stage == SidecarMailOutboxSent:
		snapshot.State = SidecarMailComposeStateSent
		snapshot.Sent = self.send.sentOf(self.outsideSender)
	case self.form != nil:
		self.showForm(snapshot, desk)
	case self.target.kind == "", self.messageRead.answered && self.message == nil:
		snapshot.State = SidecarMailComposeStateGone
	case self.categoryBlocked() != "":
		snapshot.State = self.categoryBlocked()
	case self.message != nil && self.target.link == 0 && self.quoteLine == "":
		sender := sidecarDeskSenderOf(self.message.mail.from)
		snapshot.Quote = &SidecarMailQuote{
			Kind: self.kind, SenderName: sender.name, SenderAddress: sender.address, TimeMillis: self.message.mail.timeMillis,
		}
	}
	return snapshot
}

func (self *SidecarMailComposeViewController) showForm(snapshot *SidecarMailComposeSnapshot, desk *sidecarMailDeskState) {
	form := self.form
	book := desk.book
	froms := self.froms()
	written := form.writtenSince(self.begin)
	if book != nil && len(froms) == 0 && !written {
		if code := book.notMine(); code != "" {
			snapshot.Read = (&sidecarRead{failed: true, errorId: code}).snapshot()
		} else {
			snapshot.State = SidecarMailComposeStateNoAddress
		}
		return
	}
	limits := self.settings.Limits
	snapshot.State = SidecarMailComposeStateForm
	snapshot.StartNumber = self.startNumber
	snapshot.From = form.from
	snapshot.Froms.addAll(froms...)
	fieldOf := func(recipients sidecarMailRecipients) *SidecarMailRecipientField {
		entered := NewSidecarMailRecipientList()
		for _, address := range recipients.entered {
			// what is still being typed is not called wrong yet
			bad := !limits.isAddress(address)
			if bad {
				snapshot.BadCount += 1
			}
			entered.Add(&SidecarMailRecipient{Address: address, Bad: bad})
		}
		return &SidecarMailRecipientField{Entered: entered}
	}
	snapshot.To, snapshot.Cc, snapshot.Bcc = fieldOf(form.to), fieldOf(form.cc), fieldOf(form.bcc)
	recipients := form.recipients()
	snapshot.TooMany = limits.RecipientMaxCount < len(recipients)
	snapshot.RecipientMaxCount = limits.RecipientMaxCount
	snapshot.TextFull = self.textFull
	snapshot.FromCategory = form.category
	self.showFiles(snapshot)
	snapshot.Kept = self.outbox.current().keeps && (self.send == nil || !self.send.unkept)
	snapshot.FromLink = self.target.link != 0
	snapshot.OffersSendWhenApproved = desk.choice.offered
	snapshot.SendWhenApproved = desk.choice.on

	if self.submitted {
		snapshot.Sending = true
	} else if self.send != nil {
		switch self.send.stage {
		case SidecarMailOutboxSending:
			snapshot.Sending = true
		case SidecarMailOutboxWaiting:
			snapshot.Waiting = true
		case SidecarMailOutboxOnApproval:
			snapshot.OnApproval = true
		case SidecarMailOutboxNotSent:
			snapshot.Refused = true
			snapshot.ErrorId, snapshot.Limit = self.send.errorId, self.send.limit
			// of the very message on the screen only
			if self.form != nil && self.send.form.sends(self.form) {
				snapshot.SentBeforeMillis = self.send.sentBeforeMillis
			}
		}
	}
	if !snapshot.Sending {
		snapshot.Again, snapshot.MaybeSent = self.again, self.again
		if self.send != nil {
			snapshot.Again, snapshot.MaybeSent = self.send.again, self.send.maybeSent
		}
	}
	snapshot.Locked = self.locked()
	if !snapshot.Locked {
		snapshot.NeedsComputer = self.outsideSender == sidecarMailSenderNone
		snapshot.Lines = sidecarMailSendLinesOf(self.checked, recipients)
		if self.checkFailed {
			snapshot.CheckFailed = true
			snapshot.CheckErrorId = self.checkErrorId
			snapshot.CheckRefused = sidecarMailCheckRefused(self.checkErrorId)
		}
	}
	snapshot.CanSend = self.canSend()
	snapshot.CanEdit = self.canEdit()
	snapshot.CanDiscard = !snapshot.Sending && !snapshot.OnApproval && (written || self.send != nil)
}

// A message that went, as the app draws it: sender is who sends what of it waits.
func (self *sidecarMailSend) sentOf(sender string) *SidecarMailSent {
	recipients := self.form.recipients()
	sent := &SidecarMailSent{
		State: self.state(), From: self.form.from, Recipients: NewStringList(), Subject: self.form.subject,
		Domains: NewSidecarMailSentDomainList(), Inside: NewStringList(),
		CanCancel: self.canCancel(), Cancelling: self.cancelling, CancelErrorId: self.cancelErrorId,
		CanSendAgain: self.againForm() != nil,
		CanRemove:    !self.canCancel() && !self.cancelling,
	}
	sent.Recipients.addAll(recipients...)
	if self.outcomes == nil {
		sent.Read = (&sidecarRead{failed: self.outcomesFailed, errorId: self.outcomesErrorId}).snapshot()
		return sent
	}
	sent.Read = (&sidecarRead{answered: true, failed: self.outcomesFailed, errorId: self.outcomesErrorId}).snapshot()
	outside := map[string]bool{}
	for _, outcome := range self.outcomes.domains {
		outside[strings.ToLower(outcome.domain)] = true
		domain := &SidecarMailSentDomain{
			Domain: outcome.domain, Recipients: NewStringList(), Outcome: outcome.shown(sender), RetryAtMillis: outcome.retryAtMillis,
			Limit:     outcome.limit,
			ReplyCode: outcome.replyCode, Readable: outcome.outcome == SidecarMailOutcomeSent && outcome.readable,
			CanAllow: outcome.allowable,
		}
		for _, recipient := range recipients {
			if sidecarMailAddressDomain(recipient) == strings.ToLower(outcome.domain) {
				domain.Recipients.Add(recipient)
			}
		}
		if outcome.outcome == SidecarMailOutcomeTooLarge && 0 < outcome.capByteCount && outcome.capByteCount < outcome.byteCount {
			domain.Size = sidecarMailSizeOf(outcome.byteCount, true)
			domain.Cap = sidecarMailSizeOf(outcome.capByteCount, false)
		}
		if domain.Outcome == SidecarMailOutcomeQueuedHere && 0 < outcome.uploadByteCount {
			domain.Size = sidecarMailUploadOf(outcome.uploadByteCount)
		}
		sent.Domains.Add(domain)
		sent.KeepOpen = sent.KeepOpen || sender == sidecarMailSenderHere && outcome.waits()
	}
	for _, recipient := range recipients {
		if !outside[sidecarMailAddressDomain(recipient)] {
			sent.Inside.Add(recipient)
		}
	}
	// the core took it for at least one of all its recipients. With one person
	// there is nobody else it can have been
	sent.InsideDelivered = self.outcomes.inside && len(recipients) == 1
	return sent
}
