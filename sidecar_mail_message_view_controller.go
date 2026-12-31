//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_message_view_controller.go -- one message (DESIGN-UI.md B12), and
// the Unsubscribe of one a list sent (B19). One controller shows one message at
// a time, and goes from one to the one beside it (ShowMessage), which the list
// it was opened from names (SidecarMailListViewController.NeighborKey).
//
//   - The message is read as it is first shown, and again when the mail changed
//     since. Its text, headers and attachments cross to the app once
//     (GetSnapshotSince).
//   - It is marked read once, as it first shows, silently and never again, so
//     one the person then marks unread stays so. One the screen left before it
//     came was not seen.
//   - What the person can do with it is the controller's to say. An act that is
//     not offered is not there, and an app shows no other.
//   - One tap on Unsubscribe is the person's confirmation of one request
//     (sidecar_mail_desk.go).
//   - A message with HTML shows as it was sent, in plain blocks
//     (sidecar_mail_sent.go), and as its text where the person asks for that, for
//     this visit, or where the blocks cannot be made.
//
// Nothing of the message is fetched from the web.

import (
	"context"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// What a person can do with a message, beside the SidecarMailChange* values
// (SidecarMailAct.Act). Each opens New message. Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarMailActReply   = "reply"
	SidecarMailActForward = "forward"
	// on a message in Spam, by Change: the notice asks, and AnswerSpamReport reports
	// (sidecar_mail_spam_report_ask.go). The Change of that notice too
	SidecarMailActReport = "report"
)

// Why a message cannot be answered (SidecarMailMessage.ReplyBlocked). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarMailReplyOpen = ""
	// it landed at no address of the person's to answer from
	SidecarMailReplyNoAddress = "no_address"
	// It came to a category, whose address alone an answer goes out from, since any
	// other would tell the sender who the person is; and the category takes no mail
	// now: the person paused it, or deleted it for good
	SidecarMailReplyCategoryPaused = "category_paused"
	SidecarMailReplyCategoryEnded  = "category_ended"
)

// Called when the message changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailMessageListener interface {
	MailMessageChanged()
}

// One thing a person can do with the message.
type SidecarMailAct struct {
	// a SidecarMailAct* or SidecarMailChange* value
	Act string `json:"act"`
	// the screen is done with the message once it is asked for, and closes
	Leaves bool `json:"leaves"`
}

type SidecarMailActList struct {
	exportedList[*SidecarMailAct]
}

func NewSidecarMailActList() *SidecarMailActList {
	return &SidecarMailActList{
		exportedList: *newExportedList[*SidecarMailAct](),
	}
}

// The message but for its words. Never logged.
type SidecarMailMessage struct {
	Id string `json:"id"`
	// the sender's own claim, "" where it gives none, and the address beside it
	SenderName    string `json:"sender_name"`
	SenderAddress string `json:"sender_address"`
	SenderInitial string `json:"sender_initial"`
	SenderColor   int    `json:"sender_color"`
	Subject       string `json:"subject"`
	TimeMillis    int64  `json:"time_millis"`
	// where it landed, and what that inbox is called
	Address   string `json:"address"`
	InboxName string `json:"inbox_name"`
	// the category it landed in, by its current label, and what it is called. ""
	// for an inbox or a group
	Category     string `json:"category"`
	CategoryName string `json:"category_name"`
	Unread       bool   `json:"unread"`
	Flagged      bool   `json:"flagged"`
	Sent         bool   `json:"sent"`
	InTrash      bool   `json:"in_trash"`
	// it is spam, in Trash as well
	InSpam bool `json:"in_spam"`
	// a SidecarMailSpam* value, "" where it is not spam, and how sure the filter
	// was in whole percent, -1 where that is not known
	SpamReason  string `json:"spam_reason"`
	SpamPercent int    `json:"spam_percent"`
	// the model for SidecarMailSpamModel, "" where its name isn't known, and
	// whether URnetwork was told of it
	SpamModelName string `json:"spam_model_name"`
	SpamReported  bool   `json:"spam_reported"`
	// a SidecarMailLabel* value, "" for none, and the receiver's words on what it
	// rests on
	Label          string `json:"label"`
	LabelStatement string `json:"label_statement"`
	// a sign-in code as it is copied, "" for none, and as a person reads it
	Code     string `json:"code"`
	CodeText string `json:"code_text"`
	// the address an answer goes out from, "" for none
	ReplyFrom string `json:"reply_from"`
	// a SidecarMailReply* value
	ReplyBlocked string `json:"reply_blocked"`
	// the sender's mail can be refused from now on: opens Block sender (B26)
	CanBlockSender bool `json:"can_block_sender"`
}

// A message's words, all of them the sender's. Never logged.
type SidecarMailContent struct {
	// The message as it was sent. None where its text shows, which is Parts then,
	// and none of those for a message with no words
	Blocks  *SidecarMailBlockList    `json:"blocks"`
	Parts   *SidecarMailTextPartList `json:"parts"`
	Headers *SidecarMailHeaderList   `json:"headers"`
	// a SidecarMailLeftOut* value: the one line under the message
	LeftOut string `json:"left_out"`
	// the pictures of the message that are on the web, which nothing asks for until
	// the person does
	WebPictureCount int `json:"web_picture_count"`
}

type SidecarMailMessageSnapshot struct {
	Version int64 `json:"version"`
	// the message asked for, "" for none yet
	Id string `json:"id"`
	// empty: this device holds no such message, or no longer
	Read *SidecarReadState `json:"read"`
	// nil until it is read
	Message *SidecarMailMessage `json:"message"`
	// nil until it is read, and where the app holds it already: KeepContent
	Content     *SidecarMailContent `json:"content"`
	KeepContent bool                `json:"keep_content"`
	// ShowAsText is offered, and whether the text shows
	CanShowAsText bool `json:"can_show_as_text"`
	AsText        bool `json:"as_text"`
	// a SidecarMailWebPictures* value, and how many times this page asked for them
	WebPictures    string `json:"web_pictures"`
	WebPictureLoad int    `json:"web_picture_load"`
	// what is attached: those that match the search, the first of them, as the
	// window says. All of them in all are FileCount, with FileByteCount
	FileList      *SidecarListWindow   `json:"file_list"`
	Files         *SidecarMailFileList `json:"files"`
	FileCount     int                  `json:"file_count"`
	FileByteCount int64                `json:"file_byte_count"`
	// the files are in the order of their kinds, one after another
	FilesByKind bool   `json:"files_by_kind"`
	FileQuery   string `json:"file_query"`
	// in a browser, the file that SaveFile was last asked for, nil for none: without a
	// Path or an ErrorId it is still being read
	SavedFile *SidecarMailFileCopy `json:"saved_file"`
	// a search is offered
	CanSearchFiles bool `json:"can_search_files"`
	// what the person can do, in the order the bar and the menu show it
	Bar         *SidecarMailActList     `json:"bar"`
	Menu        *SidecarMailActList     `json:"menu"`
	Unsubscribe *SidecarMailUnsubscribe `json:"unsubscribe"`
	// the person's rule that unsubscribed from its list with this very message, a
	// SidecarMailRule* id, "" for none. Unsubscribe is not offered then
	UnsubscribedRuleId string             `json:"unsubscribed_rule_id"`
	Notice             *SidecarMailNotice `json:"notice"`
}

// A message as a source answers it.
type sidecarDeskMessage struct {
	mail *sidecarDeskMail
	// a list sent it
	listMail bool
	text     string
	// each on one line, in the message's order
	headers []*SidecarMailHeader
	files   []*SidecarMailFile
	// how many files it came with, where that is more than are listed
	fileCount int
	// what the receiver's label rests on
	labelStatement string
	replyFrom      string
}

// What a message reads.
type sidecarMailMessageSource interface {
	// nil for a message this device does not hold
	readMessage(ctx context.Context, id string) (*sidecarDeskMessage, error)
}

type sidecarMailMessageSettings struct {
	View *sidecarViewSettings
	Text *sidecarMailTextSettings
	// From this many files on they are put in the order of their kinds, and from
	// the second they are searched and shown so many at a time (DESIGN-UI.md,
	// Size-adaptive display).
	FileMediumCount int
	FileLargeCount  int
	// The pictures from the web asked for at once, as many as the core takes, and
	// the most bytes held of a message's: 32 MiB. The core lets 20 MiB in, and its
	// own copy of a picture can be larger than what came.
	WebPictureAtOnceCount   int
	WebPicturesMaxByteCount int
	// the app is a page in a browser, which has no exit
	InBrowser bool
	// marks a file as one that came from outside
	MarkFile func(path string) error
}

func defaultSidecarMailMessageSettings() *sidecarMailMessageSettings {
	return &sidecarMailMessageSettings{
		View:            defaultSidecarViewSettings(),
		Text:            defaultSidecarMailTextSettings(),
		FileMediumCount: 13,
		FileLargeCount:  101,

		WebPictureAtOnceCount:   sidecar.DefaultMailSentWebSettings().AtOnceMaxCount,
		WebPicturesMaxByteCount: 32 * 1024 * 1024,
		InBrowser:               runtime.GOOS == "js",
		MarkFile:                sidecar.MarkFileFromInternet,
	}
}

type sidecarMailMessageState struct {
	id   string
	read sidecarRead
	// the message as it was read, its text out of it
	message *sidecarDeskMessage
	content *SidecarMailContent
	// the message as it was sent, nil where only its text can show
	sent   *SidecarMailContent
	asText bool
	// what came of the pictures from the web, "" before they are asked for, and how
	// many times they were
	webPictures    string
	webPictureLoad int
	// the message with what the person changed since
	mail          *sidecarDeskMail
	fileByteCount int64
	files         sidecarWindow[SidecarMailFile]
	fileQuery     string
	savedFile     *SidecarMailFileCopy
	// of the desk
	book        *sidecarDeskBook
	notice      *SidecarMailNotice
	unsubscribe *SidecarMailUnsubscribe
}

// One message. Its methods return at once and are safe for concurrent use.
type SidecarMailMessageViewController struct {
	*sidecarView[sidecarMailMessageState]
	source   sidecarMailMessageSource
	desk     *sidecarMailDesk
	settings *sidecarMailMessageSettings

	// the view's goroutine's own
	showing    bool
	asks       sidecarViewAsks
	reading    bool
	answeredAt time.Time
	// the message shows as its text, since it could not be read as it was sent
	sentUnanswered bool
	sentAgain      sidecarViewAgain
	// the desk as it was when the message was read, which holds what the answer
	// had not seen yet
	readDesk *sidecarMailDeskState
	// the desk's inbox revision the message was last asked for at, 0 for never
	readRevision int64
	// the message was marked read as it showed, so it is not again
	marked     bool
	fileKeeper sidecarRowKeeper[SidecarMailFile]
	fileLimit  int
	// ends the reads of the message's pictures; nil for none
	pictureCtx   context.Context
	dropPictures context.CancelFunc

	// the pictures from the web, once the person asked for them
	web sidecarMailWebPictures
	// the file last read for the person
	file sidecarMailFileSlot
}

// A read and what it was read under.
type sidecarMailMessageAnswer struct {
	message       *sidecarDeskMessage
	content       *SidecarMailContent
	sent          *SidecarMailContent
	fileByteCount int64
	desk          *sidecarMailDeskState
	// it could not be read as it was sent, and may be when it is asked for again
	sentUnanswered bool
}

func newSidecarMailMessageViewController(
	ctx context.Context,
	source sidecarMailMessageSource,
	desk *sidecarMailDesk,
	settings *sidecarMailMessageSettings,
) *SidecarMailMessageViewController {
	self := &SidecarMailMessageViewController{
		source:    source,
		desk:      desk,
		settings:  settings,
		fileLimit: settings.FileLargeCount - 1,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailMessageState{}, sidecarViewHooks[sidecarMailMessageState]{
		member: desk.source,
		left: func(state *sidecarMailMessageState) {
			state.read.hidden = SidecarReadNotAllowed
			self.file.set(nil)
			self.web.drop()
		},
		start: self.start,
		stop:  self.stop,
		forget: func(state *sidecarMailMessageState) {
			if state.read.hidden != "" {
				self.file.set(nil)
				self.web.drop()
				state.webPictures = ""
				state.savedFile = nil
				state.message = nil
				state.content = nil
				state.sent = nil
				state.mail = nil
				state.files = sidecarWindow[SidecarMailFile]{}
				state.fileByteCount = 0
			}
		},
	})
	return self
}

func (self *SidecarMailMessageViewController) AddListener(listener SidecarMailMessageListener) Sub {
	return self.listen(listener.MailMessageChanged)
}

// The message as it is now, whole.
func (self *SidecarMailMessageViewController) GetSnapshot() *SidecarMailMessageSnapshot {
	return self.GetSnapshotSince(0)
}

// The message as it is now, without the content the app holds since version; 0
// for none.
func (self *SidecarMailMessageViewController) GetSnapshotSince(version int64) *SidecarMailMessageSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := now.snapshot(self.settings)
	snapshot.Version = nowVersion
	_, canLoad := self.source.(sidecarMailWebPictureSource)
	snapshot.WebPictures = now.shownWebPictures(canLoad, self.settings.InBrowser)
	var heldFiles *sidecarWindow[SidecarMailFile]
	if held != nil {
		heldFiles = &held.files
	}
	if content := now.shownContent(); content != nil && held != nil && held.shownContent() == content {
		snapshot.KeepContent = true
	} else {
		snapshot.Content = content
	}
	snapshot.FileList = sidecarListWindowOf(&now.files, heldFiles, func(file *SidecarMailFile) {
		snapshot.Files.Add(file)
	})
	return snapshot
}

// Shows a message, by its id. Nothing of the one before shows in it.
func (self *SidecarMailMessageViewController) ShowMessage(id string) {
	self.do(func() {
		if id == "" || self.current().id == id {
			return
		}
		self.asks.drop()
		self.sentUnanswered = false
		self.sentAgain.end()
		self.forgetPictures()
		self.web.drop()
		self.file.set(nil)
		self.answeredAt = time.Time{}
		self.readDesk = nil
		self.readRevision = 0
		self.marked = false
		self.fileLimit = self.settings.FileLargeCount - 1
		self.change(func(state *sidecarMailMessageState) {
			*state = sidecarMailMessageState{id: id, book: state.book, notice: state.notice}
		})
		self.followDesk()
	})
}

// Shows the message's text in place of the message as it was sent, or that again.
// It is this visit's choice.
func (self *SidecarMailMessageViewController) ShowAsText(on bool) {
	self.do(func() {
		self.change(func(state *sidecarMailMessageState) {
			state.asText = on && state.sent != nil
		})
	})
}

// Reads a picture of the message, by the message's id and the picture's Number,
// as its place comes into view: one that came inside it, and after LoadPictures
// one from the web. callback hears once, on a Go thread: the picture, or an
// ErrorId. One that was not read before the screen or the message went is
// SidecarMailPictureFailed.
func (self *SidecarMailMessageViewController) ReadPicture(id string, number int, callback SidecarMailPictureCallback) {
	failed := &SidecarMailPictureCopy{Number: number, ErrorId: SidecarMailPictureFailed}
	self.doOrClosed(func() {
		state := self.current()
		source, ok := self.source.(sidecarMailSentSource)
		read := func(ctx context.Context) (*SidecarMailPictureCopy, error) {
			return source.readSentPicture(ctx, id, number)
		}
		if ok && !state.sent.hasPicture(number) {
			loaded := self.web.get(number)
			ok = loaded != nil
			read = loaded.wait
		}
		if !ok || state.id != id || !self.checkMember() {
			go callback.Result(failed, nil)
			return
		}
		if self.dropPictures == nil {
			self.pictureCtx, self.dropPictures = context.WithCancel(self.ctx)
		}
		ctx := self.pictureCtx
		go func() {
			picture, err := sidecarViewCall(ctx, read)
			if err != nil || picture == nil {
				picture = failed
			}
			// it is this message's and this member's still, or nobody's
			current := make(chan bool, 1)
			self.do(func() {
				current <- ctx.Err() == nil && self.checkMember()
			})
			select {
			case is := <-current:
				if !is {
					picture = failed
				}
			case <-self.ctx.Done():
				picture = failed
			}
			callback.Result(picture, nil)
		}()
	}, func() {
		callback.Result(failed, nil)
	})
}

func (self *SidecarMailMessageViewController) forgetPictures() {
	if self.dropPictures != nil {
		self.dropPictures()
		self.dropPictures = nil
	}
}

// Changes the message: an act of the bar or the menu, by its Act. One that is
// not offered now does nothing, as do reply and forward, which open New message.
func (self *SidecarMailMessageViewController) Change(change string) {
	self.do(func() {
		mail := self.current().mail
		if mail == nil || sidecarDeskFlagsOf(change) == nil && change != SidecarMailActReport {
			return
		}
		offered := func(act *SidecarMailAct) bool {
			return act.Act == change
		}
		if slices.ContainsFunc(sidecarMailBarOf(mail, false), offered) || slices.ContainsFunc(sidecarMailMenuOf(mail), offered) {
			if change == SidecarMailActReport {
				self.desk.tapReport(mail.id)
				return
			}
			self.desk.flag(change, mail)
		}
	})
}

// Asks the list that sent the message to stop: the person's tap, and with it
// their confirmation.
func (self *SidecarMailMessageViewController) Unsubscribe() {
	self.do(self.unsubscribe)
}

// Unsubscribe for a page that may be behind: nothing where another message shows
// than the one with id.
func (self *SidecarMailMessageViewController) UnsubscribeFrom(id string) {
	self.do(func() {
		if self.current().id == id {
			self.unsubscribe()
		}
	})
}

func (self *SidecarMailMessageViewController) unsubscribe() {
	if state := self.current(); state.unsubscribeOf().CanSend {
		self.desk.unsubscribe(state.id)
	}
}

// Undo, on the notice with number.
func (self *SidecarMailMessageViewController) Undo(number int64) {
	self.desk.undo(number)
}

// The notice with number was seen.
func (self *SidecarMailMessageViewController) DismissNotice(number int64) {
	self.desk.dismiss(number)
}

// Shows the files whose name matches alone; "" for all.
func (self *SidecarMailMessageViewController) SearchFiles(query string) {
	self.do(func() {
		self.fileLimit = self.settings.FileLargeCount - 1
		self.change(func(state *sidecarMailMessageState) {
			state.fileQuery = strings.TrimSpace(query)
		})
		self.workOutFiles()
	})
}

func (self *SidecarMailMessageViewController) LoadMoreFiles() {
	self.do(func() {
		if self.current().files.hasOlder {
			self.fileLimit += self.settings.FileLargeCount - 1
			self.workOutFiles()
		}
	})
}

// Reads the message again, for the person's Retry.
func (self *SidecarMailMessageViewController) Refresh() {
	self.do(func() {
		self.desk.retry()
		self.ask(true)
	})
}

func (self *SidecarMailMessageViewController) start() {
	self.showing = true
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.followDesk()
}

func (self *SidecarMailMessageViewController) stop() {
	self.showing = false
	self.forgetPictures()
	// what came stays, so coming back asks its sender for nothing
	self.web.stop()
	if self.current().webPictures == SidecarMailWebPicturesLoading {
		self.change(func(state *sidecarMailMessageState) {
			state.webPictures = ""
		})
	}
	if self.reading || self.sentUnanswered || self.current().read.failed {
		// the answer was dropped, or none came: it is read as the screen shows again
		self.reading = false
		self.readRevision = 0
	}
}

// Takes what the desk says now, and reads the message where it shows and the
// mail changed since it was read. The desk's revision is 0 until it is heard.
func (self *SidecarMailMessageViewController) followDesk() {
	desk := self.desk.current()
	self.change(func(state *sidecarMailMessageState) {
		state.book = desk.book
		state.notice = desk.notice
		state.unsubscribe = desk.unsubscribeOf(state.id)
		if state.message != nil {
			state.mail, _ = desk.overlay(state.message.mail, self.readDesk)
		}
	})
	if self.showing && self.current().id != "" && desk.inboxRevision != self.readRevision {
		self.ask(false)
	}
}

func (self *SidecarMailMessageViewController) ask(asked bool) {
	id := self.current().id
	if id == "" {
		return
	}
	self.reading = true
	self.readRevision = self.desk.current().inboxRevision
	self.change(func(state *sidecarMailMessageState) {
		state.read.begin(asked)
	})
	sidecarViewAsk(self.sidecarView, &self.asks, func(ctx context.Context) (*sidecarMailMessageAnswer, error) {
		answer := &sidecarMailMessageAnswer{desk: self.desk.current()}
		sent := self.askSent(ctx, id)
		message, err := self.source.readMessage(ctx, id)
		if err != nil || message == nil {
			return answer, err
		}
		answer.take(message, self.settings.Text)
		select {
		case <-ctx.Done():
			return answer, ctx.Err()
		case sent := <-sent:
			_, canRead := self.source.(sidecarMailFileSource)
			answer.takeSent(sent, canRead)
		}
		return answer, nil
	}, self.take)
}

// Reads the message as it was sent, beside its text. One that cannot be read so
// is shown as text, and says so. Where that may pass it is read again.
func (self *SidecarMailMessageViewController) askSent(ctx context.Context, id string) <-chan *sidecarDeskSent {
	answer := make(chan *sidecarDeskSent, 1)
	source, ok := self.source.(sidecarMailSentSource)
	if !ok {
		answer <- nil
		return answer
	}
	go func() {
		sent, err := sidecarViewCall(ctx, func(ctx context.Context) (*sidecarDeskSent, error) {
			return source.readSent(ctx, id)
		})
		if err != nil {
			sent = &sidecarDeskSent{blocks: NewSidecarMailBlockList(), leftOut: SidecarMailLeftOutText, unanswered: sidecarMailMayAnswer(err)}
		}
		answer <- sent
	}()
	return answer
}

func (self *sidecarMailMessageAnswer) takeSent(sent *sidecarDeskSent, canRead bool) {
	if sent == nil {
		return
	}
	self.sentUnanswered = sent.unanswered
	if 0 < len(sent.files) {
		// the same files as beside the text, looked into and with their numbers
		self.message.files = sent.files
		self.message.fileCount = sent.fileCount
		self.fileByteCount = 0
		for i, file := range sent.files {
			file.Key = strconv.Itoa(i)
			if !canRead {
				file.Number, file.CanSave, file.CanOpen = 0, false, false
			}
			self.fileByteCount += file.ByteCount
		}
	}
	switch {
	case sent.blocks.Len() == 0 || sent.leftOut == SidecarMailLeftOutText:
		self.content.LeftOut = sent.leftOut
	default:
		self.sent = &SidecarMailContent{
			Blocks: sent.blocks, Parts: NewSidecarMailTextPartList(), Headers: self.content.Headers,
			LeftOut: sent.leftOut, WebPictureCount: sent.webPictureCount,
		}
	}
}

// Works out what the screen shows of the message, and lets its text go.
func (self *sidecarMailMessageAnswer) take(message *sidecarDeskMessage, settings *sidecarMailTextSettings) {
	self.content = &SidecarMailContent{
		Blocks:  NewSidecarMailBlockList(),
		Parts:   sidecarMailTextPartsOf(message.text, settings),
		Headers: sidecarMailHeadersOf(message.headers),
	}
	own := *message
	own.text = ""
	own.headers = nil
	own.files = make([]*SidecarMailFile, 0, len(message.files))
	for i, file := range message.files {
		own.files = append(own.files, &SidecarMailFile{
			Key:       strconv.Itoa(i),
			Name:      sidecarMailLine(file.Name),
			Type:      sidecarMailLine(file.Type),
			Kind:      sidecarMailFileKindOf(file.Type),
			Format:    sidecarMailNameFormatOf(sidecarMailLine(file.Name)),
			ByteCount: file.ByteCount,
		})
		self.fileByteCount += file.ByteCount
	}
	self.message = &own
}

func (self *SidecarMailMessageViewController) take(answer *sidecarMailMessageAnswer, err error) {
	self.reading = false
	if err != nil {
		hidden := false
		self.change(func(state *sidecarMailMessageState) {
			// the message read last stays, with the line that it is old
			hidden = state.read.fail(err, self.answeredAt)
		})
		if hidden {
			self.forgetState()
		}
		return
	}
	if answer.message == nil {
		// erased, and what was written of it goes too
		self.file.set(nil)
	}
	sameSent := answer.sent.equal(self.current().sent)
	if !sameSent {
		self.web.drop()
	}
	self.answeredAt = time.Now()
	self.readDesk = answer.desk
	desk := self.desk.current()
	files := self.filesOf(answer.message)
	self.change(func(state *sidecarMailMessageState) {
		sidecarReadAnswered(state, func(state *sidecarMailMessageState) *sidecarRead { return &state.read }, self.answeredAt, func() bool {
			state.message = answer.message
			state.files = files
			state.fileByteCount = answer.fileByteCount
			if !answer.content.equal(state.content) {
				state.content = answer.content
			}
			if !sameSent {
				state.sent = answer.sent
				state.webPictures = ""
			}
			state.asText = state.asText && state.sent != nil
			state.mail = nil
			if answer.message != nil {
				state.mail, _ = desk.overlay(answer.message.mail, answer.desk)
			}
			return answer.message == nil
		})
	})
	if mail := self.current().mail; mail != nil && !self.marked {
		self.marked = true
		if !mail.seen {
			self.desk.flag(SidecarMailChangeRead, mail)
		}
	}
	if self.sentUnanswered = answer.sentUnanswered; !self.sentUnanswered {
		self.sentAgain.end()
		return
	}
	sidecarViewAskAfterFailure(self.sidecarView, &self.sentAgain, func() {
		self.ask(false)
	})
}

// The message's words as they show.
func (self *sidecarMailMessageState) shownContent() *SidecarMailContent {
	if self.sent != nil && !self.asText {
		return self.sent
	}
	return self.content
}

// Whether two contents show the same, so an app keeps the one it has.
func (self *SidecarMailContent) equal(content *SidecarMailContent) bool {
	if self == nil || content == nil {
		return self == content
	}
	return self.LeftOut == content.LeftOut && slices.EqualFunc(self.Blocks.getAll(), content.Blocks.getAll(), (*SidecarMailBlock).equal) &&
		slices.EqualFunc(self.Parts.getAll(), content.Parts.getAll(), func(a *SidecarMailTextPart, b *SidecarMailTextPart) bool {
			return *a == *b
		}) && slices.EqualFunc(self.Headers.getAll(), content.Headers.getAll(), func(a *SidecarMailHeader, b *SidecarMailHeader) bool {
		return *a == *b
	})
}

func (self *SidecarMailMessageViewController) workOutFiles() {
	files := self.filesOf(self.current().message)
	self.change(func(state *sidecarMailMessageState) {
		state.files = files
	})
}

// The files of a message that show: those that match, by kind once there are more
// than a glance takes in, and the first of them.
func (self *SidecarMailMessageViewController) filesOf(message *sidecarDeskMessage) sidecarWindow[SidecarMailFile] {
	if message == nil {
		return sidecarWindow[SidecarMailFile]{}
	}
	state := self.current()
	large := self.settings.FileLargeCount <= len(message.files)
	query := ""
	if large {
		query = strings.ToLower(state.fileQuery)
	}
	files := make([]*SidecarMailFile, 0, len(message.files))
	for _, file := range message.files {
		if query == "" || strings.Contains(strings.ToLower(file.Name), query) {
			own := *file
			files = append(files, &own)
		}
	}
	if self.settings.FileMediumCount <= len(message.files) {
		slices.SortStableFunc(files, func(a *SidecarMailFile, b *SidecarMailFile) int {
			return slices.Index(sidecarMailFileKinds, a.Kind) - slices.Index(sidecarMailFileKinds, b.Kind)
		})
	}
	count := len(files)
	if large {
		files = files[:min(count, self.fileLimit)]
	}
	return self.fileKeeper.keep(&state.files, files, count)
}

// What the bar under a message offers, in its order. A copy of what was sent is
// in no inbox to be archived from.
func sidecarMailBarOf(mail *sidecarDeskMail, canReply bool) []*SidecarMailAct {
	acts := []*SidecarMailAct{}
	add := func(act string) {
		acts = append(acts, sidecarMailActOf(act))
	}
	switch {
	case mail.trash:
		add(SidecarMailChangePutBack)
	case mail.spam && mail.verdict == sidecarDeskVerdictSpam:
		// the person said so themselves: it only goes back
		add(SidecarMailChangeToInbox)
		add(SidecarMailChangeTrash)
	case mail.spam:
		add(SidecarMailChangeNotSpam)
		add(SidecarMailChangeTrash)
	default:
		if canReply {
			add(SidecarMailActReply)
		}
		add(SidecarMailActForward)
		if mail.archived {
			add(SidecarMailChangeToInbox)
		} else if !mail.sent {
			add(SidecarMailChangeArchive)
		}
		add(SidecarMailChangeTrash)
	}
	return acts
}

// What the menu of a message offers beside Block sender, in its order.
func sidecarMailMenuOf(mail *sidecarDeskMail) []*SidecarMailAct {
	acts := []*SidecarMailAct{}
	if mail.flagged {
		acts = append(acts, sidecarMailActOf(SidecarMailChangeUnflag))
	} else {
		acts = append(acts, sidecarMailActOf(SidecarMailChangeFlag))
	}
	acts = append(acts, sidecarMailActOf(SidecarMailChangeUnread))
	if !mail.spam && !mail.sent && !mail.trash {
		acts = append(acts, sidecarMailActOf(SidecarMailChangeSpam))
	}
	if mail.spam && !mail.sent && !mail.trash && !mail.spamReported && mail.category() == "" {
		acts = append(acts, sidecarMailActOf(SidecarMailActReport))
	}
	return acts
}

// An act, and whether it is done with the message: one that takes it to another
// folder, and one that leaves it for later.
func sidecarMailActOf(act string) *SidecarMailAct {
	flags := sidecarDeskFlagsOf(act)
	return &SidecarMailAct{
		Act:    act,
		Leaves: flags != nil && (flags.moves() || act == SidecarMailChangeUnread),
	}
}

// Whether the message came to an address of the person's own, so that what is
// done about its sender is theirs to do. A category has its own ways, and a
// group's sender is not one person's to refuse.
func (self *sidecarMailMessageState) receivedByMe() bool {
	if self.mail == nil || self.mail.sent || self.mail.category() != "" || self.book == nil ||
		self.book.notMine() != "" || !self.bookHasMe() {
		return false
	}
	return slices.ContainsFunc(self.book.addresses, func(address *sidecarDeskAddress) bool {
		return address.mine && strings.EqualFold(address.address, self.mail.address)
	})
}

// Whether the book says who the person is: one of its people, and only one.
func (self *sidecarMailMessageState) bookHasMe() bool {
	count := 0
	for _, person := range self.book.people {
		if person.me {
			count += 1
		}
	}
	return count == 1
}

// The Unsubscribe of the message as it is pressed or offered.
func (self *sidecarMailMessageState) unsubscribeOf() *SidecarMailUnsubscribe {
	if self.message == nil || !self.message.listMail || !self.receivedByMe() || self.mail.unsubscribedRuleId != "" {
		return sidecarMailUnsubscribeOf(self.id, SidecarMailUnsubscribeNone, nil)
	}
	if self.unsubscribe != nil {
		return self.unsubscribe
	}
	return sidecarMailUnsubscribeOf(self.id, SidecarMailUnsubscribeOffered, nil)
}

func (self *sidecarMailMessageState) replyBlocked() string {
	switch {
	case self.message.replyFrom == "":
		return SidecarMailReplyNoAddress
	}
	return self.book.categoryReplyBlocked(self.mail.category())
}

// The snapshot but for its version, its content and its files.
func (self *sidecarMailMessageState) snapshot(settings *sidecarMailMessageSettings) *SidecarMailMessageSnapshot {
	snapshot := &SidecarMailMessageSnapshot{
		Id:            self.id,
		Read:          self.read.snapshot(),
		Files:         NewSidecarMailFileList(),
		FileByteCount: self.fileByteCount,
		FileQuery:     self.fileQuery,
		SavedFile:     self.savedFile,
		CanShowAsText: self.sent != nil,
		AsText:        self.asText,

		WebPictureLoad: self.webPictureLoad,

		Bar:         NewSidecarMailActList(),
		Menu:        NewSidecarMailActList(),
		Unsubscribe: self.unsubscribeOf(),
		Notice:      self.notice,
	}
	if self.message == nil || self.mail == nil {
		return snapshot
	}
	snapshot.FileCount = max(self.message.fileCount, len(self.message.files))
	snapshot.FilesByKind = settings.FileMediumCount <= snapshot.FileCount
	snapshot.CanSearchFiles = settings.FileLargeCount <= snapshot.FileCount
	mail := self.mail
	snapshot.UnsubscribedRuleId = mail.unsubscribedRuleId
	sender := sidecarDeskSenderOf(mail.from)
	message := &SidecarMailMessage{
		Id:             mail.id,
		SenderName:     sender.name,
		SenderAddress:  sender.address,
		SenderInitial:  sender.initial,
		SenderColor:    sender.color,
		Subject:        sidecarMailLine(mail.subject),
		TimeMillis:     mail.timeMillis,
		Address:        mail.address,
		InboxName:      self.book.inboxName(mail.address),
		Category:       mail.category(),
		Unread:         !mail.seen,
		Flagged:        mail.flagged,
		Sent:           mail.sent,
		InTrash:        mail.trash,
		InSpam:         mail.spam,
		SpamPercent:    -1,
		Label:          sidecarMailLabelOf(mail.tlsLabel),
		LabelStatement: sidecarMailLine(self.message.labelStatement),
		Code:           mail.code,
		CodeText:       sidecarMailCodeText(mail.code),
		ReplyFrom:      self.message.replyFrom,
		ReplyBlocked:   self.replyBlocked(),
		CanBlockSender: self.receivedByMe() && !self.book.noTools,
	}
	if message.Category != "" {
		message.CategoryName = message.Category
		if category := self.book.category(message.Category); category != nil {
			message.Category = category.label
			message.CategoryName = category.name()
		}
	}
	if message.InSpam {
		message.SpamReason = mail.spamReason
		message.SpamPercent = mail.spamPercent()
		message.SpamModelName, message.SpamReported = mail.spamModel, mail.spamReported
	}
	snapshot.Message = message
	for _, act := range sidecarMailBarOf(mail, message.ReplyBlocked == SidecarMailReplyOpen) {
		snapshot.Bar.Add(act)
	}
	for _, act := range sidecarMailMenuOf(mail) {
		snapshot.Menu.Add(act)
	}
	return snapshot
}
