//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_support_view_controller.go -- the Support tab (DESIGN-UI.md S1 to S3)
// in one controller: the conversation as a window of rows, whether support
// takes messages, the notice every message goes under, what the person writes
// and attaches, and their acts on what was written. The rules are in
// sidecar_support_view_rules.go.
//
// Reading the conversation marks nothing. A reply is read once the app says it
// was on screen (MarkSeen).
//
// Nothing is sent without the notice: its line above every message, its whole
// text before the first and after each new version. An acknowledgment names the
// text that was shown and is refused for another. A message is sent once: while
// it is on its way nothing else is, and one whose answer was lost is looked for
// in the conversation, never sent again. A message the scan stopped is sent
// only as the very message it read, after the person said so.
//
// The person's draft, and what they attached, stay in this controller. An app
// that is about to lose it asks Save for them, keeps the answer with its own
// saved state and gives it to the next controller (Restore), which takes it for
// the same person alone.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarSupportViewListener interface {
	SupportChanged()
}

// Where an erasure of the person's own record of a deleted item stands
// (SidecarSupportErasure.StateId).
const (
	SidecarSupportErasureNone = ""
	// the item is deleted: offer to erase the person's record of it too
	SidecarSupportErasureOffered = "offered"
	SidecarSupportErasureRuns    = "runs"
	SidecarSupportErasureDone    = "done"
	SidecarSupportErasureFailed  = "failed"
)

// What of the notice's acknowledgment went wrong (NoticeErrorId).
const (
	SidecarSupportNoticeErrorNone = ""
	// the text changed under the sheet: the new one shows, to be read
	SidecarSupportNoticeErrorChanged = "changed"
	SidecarSupportNoticeErrorFailed  = "failed"
)

// Which act on an item or a message failed (FailedActId).
const (
	SidecarSupportActNone    = ""
	SidecarSupportActDelete  = "delete"
	SidecarSupportActResend  = "resend"
	SidecarSupportActDiscard = "discard"
	SidecarSupportActAgents  = "agents"
)

// Why a file was not taken (SelectionErrorId).
const (
	SidecarSupportFileErrorNone = ""
	// it cannot be read, or is too big or of another kind
	SidecarSupportFileErrorRefused = "refused"
	// the message has all the files it takes
	SidecarSupportFileErrorLimit = "limit"
)

// How much the conversation holds, all of it and by status.
type SidecarSupportCounts struct {
	MessageCount    int `json:"message_count"`
	UnreadCount     int `json:"unread_count"`
	ReceivedCount   int `json:"received_count"`
	InProgressCount int `json:"in_progress_count"`
	FixedCount      int `json:"fixed_count"`
	NotPlannedCount int `json:"not_planned_count"`
	ClosedCount     int `json:"closed_count"`

	// where the oldest of the unread is, for the link that leads to it
	unread sidecarSupportUnreadItem
}

// Keeps item when it is the first in the conversation with an unread reply so far.
func (self *SidecarSupportCounts) sawUnread(item sidecarSupportUnreadItem) {
	if 0 < item.count && (self.unread.entry == "" || compareSidecarSupportRows(item.place(), self.unread.place()) < 0) {
		self.unread = item
	}
}

// What goes, or would go, with a message.
type SidecarSupportAttachments struct {
	// the snapshot's version: the files are a list
	Version int64                   `json:"version"`
	Files   *SidecarSupportFileList `json:"files"`
	// nothing goes unless it is checked. The files' check is not the device logs', which go while they are in Files
	FilesChecked  bool `json:"files_checked"`
	BundleChecked bool `json:"bundle_checked"`
	// what the checked ones count as: the files as one, the device's logs as one, the bundle as one
	CheckedCount int `json:"checked_count"`
}

// The support bundle, as it would go.
type SidecarSupportBundle struct {
	Read          *SidecarReadState `json:"read"`
	EventCount    int64             `json:"event_count"`
	OmittedCount  int64             `json:"omitted_count"`
	FirstAtMillis int64             `json:"first_at_millis"`
	LastAtMillis  int64             `json:"last_at_millis"`
	// the header and each event on a line, under the bundle's own names, the
	// same in every language
	Text string `json:"text"`
}

// What the person's agents may do here.
type SidecarSupportAgents struct {
	Known     bool `json:"known"`
	MayWrite  bool `json:"may_write"`
	MayAttach bool `json:"may_attach"`
	// the network's policy keeps it off, whatever the person set
	NetworkWriteOff  bool `json:"network_write_off"`
	NetworkAttachOff bool `json:"network_attach_off"`
	Busy             bool `json:"busy"`
}

// The erasure of the person's own record of an item they deleted.
type SidecarSupportErasure struct {
	// a SidecarSupportErasure* value
	StateId     string `json:"state_id"`
	Entry       string `json:"entry"`
	EntryCount  int64  `json:"entry_count"`
	ErasedCount int64  `json:"erased_count"`
	// the team's record keeps its row until an admin erases it
	TeamKeepsRow bool `json:"team_keeps_row"`
	// while it runs: it stopped for now, and this device goes on with it by itself
	Waits bool `json:"waits"`
	// entries that this device couldn't read, so that they are still in the person's vault. Said once it is done too
	UnreadCount int64 `json:"unread_count"`
}

// The Support tab as it is now.
type SidecarSupportSnapshot struct {
	Version int64 `json:"version"`
	// the conversation; unavailable, with why in ErrorId, where support is not
	// open and nothing was written
	Read *SidecarReadState      `json:"read"`
	List *SidecarListWindow     `json:"list"`
	Rows *SidecarSupportRowList `json:"rows"`
	// a day shows above its first row
	ShowsDays bool `json:"shows_days"`
	// the counts, the filters and the search show
	ShowsFilters bool                  `json:"shows_filters"`
	Counts       *SidecarSupportCounts `json:"counts"`
	// the link to the oldest unread reply (ShowUnread), which says Counts.UnreadCount with an arrow the way it leads; nil for no
	// link: none is unread, the oldest is on screen, or a filter or a search shows a part alone
	Unread *SidecarSupportUnread `json:"unread"`
	// go to the row ScrollKey, at the top of the screen, each time ScrollVersion rises: the window holds it
	ScrollKey     string `json:"scroll_key"`
	ScrollVersion int64  `json:"scroll_version"`
	// what is shown of it: a SidecarSupportStatus* value and the words searched
	// for, each "" for all
	FilterStatusId string `json:"filter_status_id"`
	Query          string `json:"query"`

	// a SidecarSupportBanner* value
	BannerId string `json:"banner_id"`
	// a SidecarSupportComposer* value, and why it is closed
	ComposerId     string `json:"composer_id"`
	ClosedReasonId string `json:"closed_reason_id"`
	CanSend        bool   `json:"can_send"`
	// a message is on its way: the field holds still
	Sending bool `json:"sending"`
	// put Draft in the field each time DraftVersion rises: it was sent, or
	// restored. What the person types is not told back
	Draft        string `json:"draft"`
	DraftVersion int64  `json:"draft_version"`
	// the item the message goes on with, "" for a new one
	ReplyEntry string `json:"reply_entry"`
	// a SidecarSupportRefused* value, until the draft is edited; the core's line
	// for one this build does not know, and when the next message may go
	RefusalId     string `json:"refusal_id"`
	RefusalDetail string `json:"refusal_detail"`
	RetryAtMillis int64  `json:"retry_at_millis"`

	// nil until it is read
	Notice     *SidecarDisclosureText `json:"notice"`
	NoticeBusy bool                   `json:"notice_busy"`
	// a SidecarSupportNoticeError* value
	NoticeErrorId string `json:"notice_error_id"`
	// a message waits for it: show it now
	NoticeWaits bool `json:"notice_waits"`

	// ask whether to send what looks like a secret (SendAnyway, KeepEditing)
	AsksSecret bool `json:"asks_secret"`
	// the kind of secret, as the scan names it, and the file it is in, "" for the
	// text
	SecretClassId  string `json:"secret_class_id"`
	SecretFileName string `json:"secret_file_name"`

	Attached *SidecarSupportAttachments `json:"attached"`
	// the sheet that attaches is open, over Selection
	AttachOpen         bool                       `json:"attach_open"`
	Selection          *SidecarSupportAttachments `json:"selection"`
	SelectionBusy      bool                       `json:"selection_busy"`
	SelectionErrorId   string                     `json:"selection_error_id"`
	SelectionErrorName string                     `json:"selection_error_name"`
	FileMaxCount       int                        `json:"file_max_count"`
	// nil until ReadBundle
	Bundle *SidecarSupportBundle `json:"bundle"`
	// the row "This device's logs", nil where the app has none (SetDeviceLogsHost)
	DeviceLogs *SidecarSupportDeviceLogs `json:"device_logs"`

	Agents *SidecarSupportAgents `json:"agents"`
	// the items and messages an act is on: each by its Entry or ClientRef
	BusyIds *StringList `json:"busy_ids"`
	// the act that failed last, a SidecarSupportAct* value, and on what
	FailedActId string `json:"failed_act_id"`
	// why the browser's key didn't confirm the act that failed, or the notice: SidecarSaveNoKey or SidecarSaveNotConfirmed, ""
	// for any other reason and in an app
	FailedReason string                 `json:"failed_reason"`
	FailedId     string                 `json:"failed_id"`
	Erasure      *SidecarSupportErasure `json:"erasure"`
}

// Whether support takes messages, and whether it was reached.
type sidecarSupportService struct {
	open bool
	// a SidecarSupportClosed* value where it is not
	reasonId string
	reached  bool
	// open and not asked yet, so that reached says nothing
	unasked bool
	// this device has no connection
	offline bool
	agents  SidecarSupportAgents
}

// The person's message, as one Send sends it. Immutable.
type sidecarSupportOutgoing struct {
	text            string
	entry           string
	fileRoot        string
	files           []SidecarSupportFile
	logs            bool
	secretConfirmed bool
	sentAt          time.Time
}

// What became of a message: queued or waiting for an approval, where refusal is
// "", else the refusal.
type sidecarSupportSent struct {
	refusal         string
	detail          string
	retryAfter      time.Duration
	secretClass     string
	secretFileIndex int
}

type sidecarSupportErasureState struct {
	erasureId    string
	stateId      string
	entryCount   int64
	erasedCount  int64
	teamKeepsRow bool
	waits        bool
	unreadCount  int64
}

// The switches of the agents that the person moved, nil for one that they didn't: what this device last read of that one
// may be old, and mustn't bring back what they set on another device.
type sidecarSupportAgentsChange struct {
	mayWrite  *bool
	mayAttach *bool
}

// What a source tells of, on any goroutine.
type sidecarSupportChanged struct {
	conversation func()
	service      func()
	notice       func()
}

// Where the controller reads and writes. A read ends when its ctx does. Safe
// for concurrent use.
type sidecarSupportViewSource interface {
	sidecarSupportItemSource
	// whose conversation it is: another person's is another id
	ownerId() string
	// who is signed in, whether or not a Sidecar runs, "" while nothing says it
	personId() string
	// tells of each change until ctx ends
	follow(ctx context.Context, changed sidecarSupportChanged)
	counts(ctx context.Context) (SidecarSupportCounts, error)
	service(ctx context.Context) (sidecarSupportService, error)
	// asks the service now, and ends once it answered or could not be reached
	wake(ctx context.Context)
	notice(ctx context.Context) (*SidecarDisclosureText, error)
	openNotice(ctx context.Context, shown *SidecarDisclosureText) error
	ackNotice(ctx context.Context, shown *SidecarDisclosureText) error
	// a file the app copied under root, with its size, and the files before it in the
	// message
	checkFile(ctx context.Context, root string, files []SidecarSupportFile, file SidecarSupportFile) (SidecarSupportFile, error)
	bundle(ctx context.Context, entry string) (*SidecarSupportBundle, error)
	send(ctx context.Context, message *sidecarSupportOutgoing) (*sidecarSupportSent, error)
	resend(ctx context.Context, clientRef string) (*sidecarSupportSent, error)
	discard(ctx context.Context, clientRef string) error
	delete(ctx context.Context, entry string) error
	eraseRecord(ctx context.Context, entry string) (*sidecarSupportErasureState, error)
	erasure(ctx context.Context, erasureId string) (*sidecarSupportErasureState, error)
	markRead(ctx context.Context, entry string, seq int64) error
	// writes what change names alone
	setAgents(ctx context.Context, change sidecarSupportAgentsChange) error
}

type sidecarSupportSelection struct {
	files         []SidecarSupportFile
	filesChecked  bool
	bundleChecked bool
}

func (self sidecarSupportSelection) checkedCount() int {
	count := 0
	if self.filesChecked && self.hasFiles() {
		count += 1
	}
	if self.hasDeviceLogs() {
		count += 1
	}
	if self.bundleChecked {
		count += 1
	}
	return count
}

func (self sidecarSupportSelection) snapshot(version int64) *SidecarSupportAttachments {
	return &SidecarSupportAttachments{
		Version:       version,
		Files:         sidecarSupportFilesOf(self.files),
		FilesChecked:  self.filesChecked,
		BundleChecked: self.bundleChecked,
		CheckedCount:  self.checkedCount(),
	}
}

// What the snapshot is made of.
type sidecarSupportViewState struct {
	read   sidecarRead
	window sidecarWindow[SidecarSupportRow]
	counts SidecarSupportCounts
	// the counts were read
	counted bool
	// the first and the last row on screen, as SetVisible said when it last changed what is shown
	visible        [2]string
	scrollKey      string
	scrollVersion  int64
	filterStatusId string
	query          string

	service sidecarSupportService
	// the service's state was read, or could not be
	serviceKnown  bool
	serviceFailed bool
	// the service was asked once since the screen showed
	woken bool

	notice        *SidecarDisclosureText
	noticeRead    sidecarRead
	noticeBusy    bool
	noticeErrorId string
	noticeWaits   bool

	hasText       bool
	draft         string
	draftVersion  int64
	replyEntry    string
	sending       bool
	sentAtMillis  int64
	refusalId     string
	refusalDetail string
	retryAtMillis int64
	// The message the scan stopped, and what it found. It is kept while the page is hidden: the person may look up what
	// was found, and comes back to the question. Never saved.
	stopped     *sidecarSupportOutgoing
	secretClass string
	secretFile  string

	attached           sidecarSupportSelection
	attachOpen         bool
	selection          sidecarSupportSelection
	checkingCount      int
	selectionErrorId   string
	selectionErrorName string
	bundle             *SidecarSupportBundle
	bundleRead         sidecarRead
	hasDeviceLogs      bool
	deviceLogs         sidecarSupportDeviceLogsState

	agentsBusy  bool
	busyIds     []string
	failedActId string
	failedId    string
	// SidecarSaveNoKey, SidecarSaveNotConfirmed or ""
	failedReason string
	erasure      sidecarSupportErasureState
	erasedEntry  string
}

func (self *sidecarSupportViewState) filter() sidecarSupportFilter {
	status, _ := sidecarSupportStatusOfFilter(self.filterStatusId)
	return sidecarSupportFilter{status: status, query: strings.TrimSpace(self.query)}
}

// What the conversation shows. An empty one is empty only while support is
// open: else it was never there.
func (self *sidecarSupportViewState) shown() *SidecarReadState {
	read := self.read.snapshot()
	filter := self.filter()
	noService := self.serviceKnown && !self.service.open &&
		(self.service.reasonId == SidecarSupportClosedRelease || self.service.reasonId == SidecarSupportClosedNoHost)
	if read.State == SidecarReadEmpty && filter.all() || read.State == SidecarReadFailed && noService {
		switch {
		case self.serviceKnown && !self.service.open:
			read.State = SidecarReadUnavailable
			read.Stale = SidecarStaleNone
			read.ErrorId = self.service.reasonId
			read.CanRetry = self.service.reasonId != SidecarSupportClosedRelease
		case !self.serviceKnown && self.serviceFailed:
			read.State = SidecarReadFailed
			read.CanRetry = true
		case !self.serviceKnown:
			read.State = SidecarReadLoading
		}
	}
	if self.service.offline && (read.State == SidecarReadContent || read.State == SidecarReadEmpty) {
		read.Stale = SidecarStaleOffline
	}
	return read
}

// The oldest unread reply, as sidecarSupportOldestUnread names its place; none while a part alone is shown.
func (self *sidecarSupportViewState) oldestUnread() (at int, ok bool) {
	if filter := self.filter(); !filter.all() {
		return 0, false
	}
	return sidecarSupportOldestUnread(&self.counts.unread, &self.window)
}

// The link to the oldest unread reply, nil for none.
func (self *sidecarSupportViewState) unread() *SidecarSupportUnread {
	at, ok := self.oldestUnread()
	if !ok {
		return nil
	}
	rows := self.window.rows
	unread := &SidecarSupportUnread{Entry: self.counts.unread.entry, DirectionId: SidecarSupportUnreadUp}
	switch {
	case at < 0:
		return unread
	case at == len(rows):
		unread.DirectionId = SidecarSupportUnreadDown
		return unread
	}
	unread.Entry = rows[at].Entry
	first, last := sidecarRowIndex(rows, self.visible[0]), sidecarRowIndex(rows, self.visible[1])
	switch {
	case first < 0 || last < 0 || first <= at && at <= last:
		// it is on screen, or the page has not said yet what is
		return nil
	case last < at:
		unread.DirectionId = SidecarSupportUnreadDown
	}
	return unread
}

// Has the page go to the row with key, which the window holds.
func (self *sidecarSupportViewState) arrive(key string) {
	self.scrollKey = key
	self.scrollVersion += 1
}

// Where the person writes. Without the notice's text nothing is sent.
func (self *sidecarSupportViewState) composer(read *SidecarReadState) string {
	switch {
	case read.State != SidecarReadContent && read.State != SidecarReadEmpty:
		return SidecarSupportComposerHidden
	case self.serviceKnown && !self.service.open:
		return SidecarSupportComposerClosed
	case self.noticeRead.failed || self.noticeRead.hidden != "":
		return SidecarSupportComposerNoNotice
	case self.notice == nil || !self.serviceKnown && !self.serviceFailed:
		return SidecarSupportComposerWaiting
	case !self.notice.Acknowledged:
		return SidecarSupportComposerAsksFirst
	}
	return SidecarSupportComposerOpen
}

func (self *sidecarSupportViewState) banner(read *SidecarReadState) string {
	switch {
	case read.State != SidecarReadContent && read.State != SidecarReadEmpty:
		return SidecarSupportBannerNone
	case self.service.offline:
		return SidecarSupportBannerOffline
	case self.serviceKnown && self.service.open && self.woken && !self.service.reached && !self.service.unasked:
		return SidecarSupportBannerUnreached
	}
	return SidecarSupportBannerNone
}

func (self *sidecarSupportViewState) busy(id string) bool {
	return slices.Contains(self.busyIds, id)
}

// Marks an act on id begun, or ended. The list is a new one each time.
func (self *sidecarSupportViewState) setBusy(id string, busy bool) {
	busyIds := slices.DeleteFunc(slices.Clone(self.busyIds), func(other string) bool { return other == id })
	if busy {
		busyIds = append(busyIds, id)
	}
	if len(busyIds) == 0 {
		busyIds = nil
	}
	self.busyIds = busyIds
}

// err is why, nil where nothing failed.
func (self *sidecarSupportViewState) setFailed(actId string, id string, err error) {
	self.failedActId = actId
	self.failedId = id
	self.failedReason = sidecarSaveKeyReason(err)
}

func (self *sidecarSupportViewState) setRefusal(refusalId string, detail string, retryAtMillis int64) {
	self.refusalId = refusalId
	self.refusalDetail = detail
	self.retryAtMillis = retryAtMillis
}

// Puts text in the app's field.
func (self *sidecarSupportViewState) setDraft(text string) {
	self.draft = text
	self.draftVersion += 1
	self.hasText = strings.TrimSpace(text) != ""
}

// The controller. Safe for concurrent use.
type SidecarSupportViewController struct {
	*sidecarView[sidecarSupportViewState]
	source   sidecarSupportViewSource
	settings *sidecarSupportViewSettings
	// who was signed in as it opened (sidecarSupportViewSource.personId)
	openedFor string

	// what is in the app's field, which Save answers at once, and since when it is on its way, 0 while it isn't
	typedLock         sync.Mutex
	typed             string
	typedSentAtMillis int64
	// what Save answers once the Sidecar ended under a person who is still signed in: the form goes on with it
	leftover *sidecarSupportSaved

	// the goroutine's own
	list         *sidecarList[sidecarSupportViewState, SidecarSupportRow]
	rows         *sidecarSupportRowSource
	noticeReader *sidecarReader[sidecarSupportViewState, *SidecarDisclosureText]
	countsAsks   sidecarViewAsks
	serviceAsks  sidecarViewAsks
	wakeAsks     sidecarViewAsks
	searchAsks   sidecarViewAsks
	bundleAsks   sidecarViewAsks
	// the device's logs, and what the app does before they are read
	deviceLogsAsks sidecarViewAsks
	deviceLogsHost SidecarDeviceLogsHost
	sentAsks       sidecarViewAsks
	eraseAsks      sidecarViewAsks
	sends          sidecarViewSends
	acts           sidecarViewSends
	marks          sidecarViewSends
	checks         sidecarViewSends
	// the replies marked read, or being marked, by item
	seenSeqs map[string]int64
	// the first and the last row on screen: see SetVisible
	visible  [2]string
	fileRoot string
	// counts each opening of the attach sheet: a file checked for an earlier one
	// is dropped
	selectionId int
	nextFileId  int
	// the message whose answer was lost, while it is looked for
	lost *sidecarSupportOutgoing
	// why a message was refused for want of the notice, until it is read again
	noticeRefusal string
}

func newSidecarSupportViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarSupportViewSource,
	settings *sidecarSupportViewSettings,
) *SidecarSupportViewController {
	self := &SidecarSupportViewController{
		source:    source,
		settings:  settings,
		openedFor: source.personId(),
		rows:      &sidecarSupportRowSource{items: source, settings: settings},
		seenSeqs:  map[string]int64{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarSupportViewState{}, sidecarViewHooks[sidecarSupportViewState]{
		member: member,
		left: func(state *sidecarSupportViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			self.leaveTyped()
		},
		start: self.start,
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarSupportViewState, SidecarSupportRow]{
		source:   self.rows,
		settings: settings.List,
		windowOf: func(state *sidecarSupportViewState) *sidecarWindow[SidecarSupportRow] { return &state.window },
		readOf:   func(state *sidecarSupportViewState) *sidecarRead { return &state.read },
		compare:  compareSidecarSupportRows,
		setFacts: func(state *sidecarSupportViewState, facts any) {
			if arrival, ok := facts.(*sidecarSupportArrival); ok {
				state.arrive(arrival.key)
			}
		},
	})
	self.noticeReader = &sidecarReader[sidecarSupportViewState, *SidecarDisclosureText]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSupportViewState) *sidecarRead { return &state.noticeRead },
		read:   source.notice,
		set:    self.setNotice,
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarSupportViewController) AddListener(listener SidecarSupportViewListener) Sub {
	return self.listen(listener.SupportChanged)
}

func (self *SidecarSupportViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	// one that comes as the page is left reads nothing
	told := func(read func()) func() {
		return func() {
			self.do(func() {
				if ctx.Err() == nil {
					read()
				}
			})
		}
	}
	go self.source.follow(ctx, sidecarSupportChanged{
		conversation: told(self.conversationChanged),
		service:      told(self.readService),
		notice:       told(func() { self.noticeReader.ask(false) }),
	})
	// a search that was to begin when the page was left
	self.rows.setFilter(self.current().filter())
	self.list.open()
	if self.current().bundle != nil {
		self.askBundle()
	}
	self.readCounts()
	self.readService()
	self.noticeReader.ask(false)
	self.wake()
	if self.current().erasure.stateId == SidecarSupportErasureRuns {
		self.followErasure()
	}
	if self.lost != nil {
		self.findSent(self.lost)
	}
}

func (self *SidecarSupportViewController) conversationChanged() {
	self.list.refresh(false)
	self.readCounts()
}

func (self *SidecarSupportViewController) readCounts() {
	sidecarViewAsk(self.sidecarView, &self.countsAsks, self.source.counts, func(counts SidecarSupportCounts, err error) {
		if err == nil {
			self.change(func(state *sidecarSupportViewState) {
				state.counts = counts
				state.counted = true
				state.visible = self.visible
			})
		}
	})
}

func (self *SidecarSupportViewController) readService() {
	sidecarViewAsk(self.sidecarView, &self.serviceAsks, self.source.service, func(service sidecarSupportService, err error) {
		self.change(func(state *sidecarSupportViewState) {
			state.serviceFailed = err != nil
			if err == nil {
				state.service = service
				state.serviceKnown = true
			}
		})
	})
}

// Asks the service now: what it says comes as a change.
func (self *SidecarSupportViewController) wake() {
	sidecarViewAsk(self.sidecarView, &self.wakeAsks, func(ctx context.Context) (struct{}, error) {
		self.source.wake(ctx)
		return struct{}{}, ctx.Err()
	}, func(_ struct{}, err error) {
		self.change(func(state *sidecarSupportViewState) {
			state.woken = true
		})
		self.readService()
	})
}

// Reads what is shown again and asks the service: the person's Retry or pull.
func (self *SidecarSupportViewController) Refresh() {
	self.do(func() {
		self.list.refresh(true)
		self.readCounts()
		self.readService()
		self.noticeReader.ask(true)
		self.wake()
	})
}

// Whether the person is at the newest message, as the app's scrolling says.
func (self *SidecarSupportViewController) SetAtNewest(atNewest bool) {
	self.do(func() { self.list.setAtNewest(atNewest) })
}

// Reads the next older rows, as the oldest shown comes near.
func (self *SidecarSupportViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Reads the next newer rows, where List says there are some.
func (self *SidecarSupportViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Goes to the newest message from wherever the window is.
func (self *SidecarSupportViewController) ShowNewest() {
	self.do(self.list.openNewest)
}

// The first and the last row on screen, by their keys, each time one of them changes: an unread reply between them has no link.
func (self *SidecarSupportViewController) SetVisible(firstKey string, lastKey string) {
	self.do(func() {
		self.visible = [2]string{firstKey, lastKey}
		self.change(func(state *sidecarSupportViewState) {
			before, visible := state.unread(), state.visible
			state.visible = self.visible
			if after := state.unread(); before == nil && after == nil || before != nil && after != nil && *before == *after {
				// a scroll that changes nothing tells no listener
				state.visible = visible
			}
		})
	})
}

// Goes to the oldest unread reply, wherever the window is: the page scrolls when ScrollVersion rises. Once it was on screen and
// MarkSeen, Unread names the next one.
func (self *SidecarSupportViewController) ShowUnread() {
	self.do(func() {
		state := self.current()
		at, ok := state.oldestUnread()
		if !ok {
			return
		}
		if rows := state.window.rows; 0 <= at && at < len(rows) {
			self.change(func(state *sidecarSupportViewState) {
				state.arrive(rows[at].Key)
			})
			return
		}
		self.list.openAt(state.counts.unread.place())
		// it may have been read or deleted on another device
		self.readCounts()
	})
}

// Shows the items of one status alone, a SidecarSupportStatus* value; "" for
// all.
func (self *SidecarSupportViewController) SetFilter(statusId string) {
	self.do(func() {
		if _, ok := sidecarSupportStatusOfFilter(statusId); !ok || statusId == self.current().filterStatusId {
			return
		}
		self.change(func(state *sidecarSupportViewState) {
			state.filterStatusId = statusId
		})
		self.showFiltered()
	})
}

// Shows the messages that say query alone, or the item of that number; "" for
// all. It waits for the typing to stop.
func (self *SidecarSupportViewController) Search(query string) {
	self.do(func() {
		if query == self.current().query {
			return
		}
		self.change(func(state *sidecarSupportViewState) {
			state.query = query
		})
		if strings.TrimSpace(query) == "" {
			self.searchAsks.drop()
			self.showFiltered()
			return
		}
		sidecarViewAsk(self.sidecarView, &self.searchAsks, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, sidecarViewWait(ctx, self.settings.SearchDelay)
		}, func(_ struct{}, err error) {
			if err == nil {
				self.showFiltered()
			}
		})
	})
}

func (self *SidecarSupportViewController) showFiltered() {
	self.rows.setFilter(self.current().filter())
	self.list.openNewest()
}

// A reply was on screen: it, and the replies of its item before it, are read.
func (self *SidecarSupportViewController) MarkSeen(key string) {
	self.do(func() {
		row := self.list.row(key)
		if row == nil || !row.Unread || row.seq <= self.seenSeqs[row.Entry] {
			return
		}
		entry, seq := row.Entry, row.seq
		self.seenSeqs[entry] = seq
		sidecarViewSend(self.sidecarView, &self.marks, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.markRead(ctx, entry, seq)
		}, func(_ struct{}, err error) {
			if err != nil {
				if self.seenSeqs[entry] == seq {
					// the next time it shows marks it again
					delete(self.seenSeqs, entry)
				}
				return
			}
			read := []*SidecarSupportRow{}
			for _, row := range self.list.window().rows {
				if row.Entry == entry && row.Unread && row.seq <= seq {
					seen := *row
					seen.Unread = false
					read = append(read, &seen)
				}
			}
			self.list.put(read...)
			self.readCounts()
		})
	})
}

// --- the notice (S3) ---

// Sets the notice as it was read, on the goroutine with the state's lock held.
func (self *SidecarSupportViewController) setNotice(state *sidecarSupportViewState, notice *SidecarDisclosureText) bool {
	state.notice = notice.following(state.notice)
	if notice.Acknowledged {
		state.noticeErrorId = SidecarSupportNoticeErrorNone
		if self.noticeRefusal != "" {
			// it reads as acknowledged and the core says it is not: there is nothing
			// to ask, so the core's words show
			state.setRefusal(SidecarSupportRefusedOther, self.noticeRefusal, 0)
		}
		state.noticeWaits = false
	}
	self.noticeRefusal = ""
	return false
}

// The notice's whole text is on screen, as the snapshot had it: its line is no
// longer marked changed.
func (self *SidecarSupportViewController) OpenedNotice(textVersion int64, textRevision int64, locale string) {
	self.do(func() {
		shown := self.shownNotice(textVersion, textRevision, locale)
		if shown == nil || !shown.Changed {
			return
		}
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.openNotice(ctx, shown)
		}, func(_ struct{}, err error) {
			self.noticeReader.ask(false)
		})
	})
}

// I understand: acknowledges the text that was shown, by its version, revision
// and locale, and no other.
func (self *SidecarSupportViewController) AcknowledgeNotice(textVersion int64, textRevision int64, locale string) {
	self.do(func() {
		if self.current().noticeBusy {
			return
		}
		shown := self.shownNotice(textVersion, textRevision, locale)
		if shown == nil {
			self.change(func(state *sidecarSupportViewState) {
				state.noticeErrorId = SidecarSupportNoticeErrorChanged
			})
			return
		}
		self.change(func(state *sidecarSupportViewState) {
			state.noticeBusy = true
			state.noticeErrorId, state.failedReason = SidecarSupportNoticeErrorNone, ""
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.ackNotice(ctx, shown)
		}, func(_ struct{}, err error) {
			self.change(func(state *sidecarSupportViewState) {
				state.noticeBusy = false
				state.noticeErrorId, state.failedReason = sidecarSupportNoticeError(err), sidecarSaveKeyReason(err)
			})
			self.noticeReader.ask(false)
		})
	})
}

func sidecarSupportNoticeError(err error) string {
	var readError *sidecarReadError
	switch {
	case err == nil:
		return SidecarSupportNoticeErrorNone
	case errors.As(err, &readError) && readError.id == sidecarDisclosureChangedId:
		return SidecarSupportNoticeErrorChanged
	}
	return SidecarSupportNoticeErrorFailed
}

func (self *SidecarSupportViewController) shownNotice(textVersion int64, textRevision int64, locale string) *SidecarDisclosureText {
	notice := self.current().notice
	if notice == nil || notice.TextVersion != textVersion || notice.TextRevision != textRevision || notice.Locale != locale {
		return nil
	}
	return notice
}

// The notice's sheet closed: Not now, Back, or done.
func (self *SidecarSupportViewController) CloseNotice() {
	self.do(func() {
		self.change(func(state *sidecarSupportViewState) {
			state.noticeWaits = false
			state.noticeErrorId = SidecarSupportNoticeErrorNone
		})
	})
}

// --- writing ---

func (self *SidecarSupportViewController) typedNow() string {
	self.typedLock.Lock()
	defer self.typedLock.Unlock()
	return self.typed
}

func (self *SidecarSupportViewController) setTyped(text string) {
	self.typedLock.Lock()
	defer self.typedLock.Unlock()
	self.typed = text
}

func (self *SidecarSupportViewController) setTypedSentAt(sentAtMillis int64) {
	self.typedLock.Lock()
	defer self.typedLock.Unlock()
	self.typedSentAtMillis = sentAtMillis
}

// The view's member left. It holds nothing more, but the text stays for the form where only the Sidecar ended.
func (self *SidecarSupportViewController) leaveTyped() {
	personId := self.source.personId()
	self.typedLock.Lock()
	defer self.typedLock.Unlock()
	if personId != "" && personId == self.openedFor && self.typed != "" {
		self.leftover = &sidecarSupportSaved{PersonId: personId, Text: self.typed, SentAtMillis: self.typedSentAtMillis}
	}
	self.typed = ""
}

// What leaveTyped kept, while the same person is signed in.
func (self *SidecarSupportViewController) savedLeftover() string {
	personId := self.source.personId()
	self.typedLock.Lock()
	defer self.typedLock.Unlock()
	if self.leftover == nil || self.leftover.PersonId != personId {
		self.leftover = nil
		return ""
	}
	return self.leftover.encode()
}

// What is in the app's field, at each change of it. While a message is on its
// way the field holds still, and this does nothing.
func (self *SidecarSupportViewController) SetDraft(text string) {
	if !self.checkMember() || self.current().sending {
		return
	}
	self.setTyped(text)
	self.do(func() {
		self.change(func(state *sidecarSupportViewState) {
			state.hasText = strings.TrimSpace(text) != ""
			state.setRefusal(SidecarSupportRefusedNone, "", 0)
		})
	})
}

// The next message goes on with an item support holds.
func (self *SidecarSupportViewController) ReplyTo(entry string) {
	self.do(func() {
		if self.current().sending || !self.holds(entry) {
			return
		}
		self.setReply(entry)
	})
}

// The next message opens an item of its own.
func (self *SidecarSupportViewController) ClearReply() {
	self.do(func() {
		if !self.current().sending {
			self.setReply("")
		}
	})
}

func (self *SidecarSupportViewController) setReply(entry string) {
	self.change(func(state *sidecarSupportViewState) {
		if state.replyEntry == entry {
			return
		}
		state.replyEntry = entry
		// another message has another bundle, which the person has not seen
		state.attached.bundleChecked = false
		state.selection.bundleChecked = false
		state.bundle = nil
	})
}

// Whether support holds an item that is shown, which can be gone on with and
// deleted.
func (self *SidecarSupportViewController) holds(entry string) bool {
	return entry != "" && slices.ContainsFunc(self.list.window().rows, func(row *SidecarSupportRow) bool {
		return row.Entry == entry && !row.inOutbox
	})
}

// Sends what is in the field, with what is attached.
func (self *SidecarSupportViewController) Send() {
	self.do(func() {
		state := self.current()
		text := self.typedNow()
		if state.sending || strings.TrimSpace(text) == "" || state.composer(state.shown()) != SidecarSupportComposerOpen {
			return
		}
		message := &sidecarSupportOutgoing{
			text:     text,
			entry:    state.replyEntry,
			fileRoot: self.fileRoot,
			logs:     state.attached.bundleChecked,
			sentAt:   time.Now(),
		}
		message.files = state.attached.going()
		self.send(message)
	})
}

// Sends the very message the scan stopped, after the person said so.
func (self *SidecarSupportViewController) SendAnyway() {
	self.do(func() {
		state := self.current()
		if state.stopped == nil || state.sending || state.composer(state.shown()) != SidecarSupportComposerOpen {
			return
		}
		message := *state.stopped
		message.secretConfirmed = true
		message.sentAt = time.Now()
		self.send(&message)
	})
}

// The person keeps editing what the scan stopped.
func (self *SidecarSupportViewController) KeepEditing() {
	self.do(func() {
		self.change(func(state *sidecarSupportViewState) {
			state.stopped = nil
			state.secretClass = ""
			state.secretFile = ""
		})
	})
}

func (self *SidecarSupportViewController) send(message *sidecarSupportOutgoing) {
	self.setTypedSentAt(message.sentAt.UnixMilli())
	self.change(func(state *sidecarSupportViewState) {
		state.sending = true
		state.sentAtMillis = message.sentAt.UnixMilli()
		state.stopped = nil
		state.secretClass = ""
		state.secretFile = ""
		state.setRefusal(SidecarSupportRefusedNone, "", 0)
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarSupportSent, error) {
		return self.source.send(ctx, message)
	}, func(sent *sidecarSupportSent, err error) {
		self.sent(message, sent, err)
	})
}

func (self *SidecarSupportViewController) sent(message *sidecarSupportOutgoing, sent *sidecarSupportSent, err error) {
	switch {
	case errors.Is(err, errSidecarViewLeft):
		return
	case err != nil:
		// it may have gone: the conversation says, and nothing is sent again
		self.findSent(message)
		self.wake()
		return
	case sent.refusal == "":
		self.taken()
		return
	}
	self.setTypedSentAt(0)
	self.change(func(state *sidecarSupportViewState) {
		state.sending = false
		switch sent.refusal {
		case sidecarSupportRefusedSecret:
			state.stopped = message
			state.secretClass = sent.secretClass
			if 0 <= sent.secretFileIndex && sent.secretFileIndex < len(message.files) {
				state.secretFile = message.files[sent.secretFileIndex].Name
			}
		case sidecarSupportRefusedNotice:
			state.noticeWaits = true
		default:
			retryAtMillis := int64(0)
			if 0 < sent.retryAfter {
				retryAtMillis = time.Now().Add(sent.retryAfter).UnixMilli()
			}
			refusalId, detail := sidecarSupportRefusal(sent.refusal, sent.detail)
			state.setRefusal(refusalId, detail, retryAtMillis)
		}
	})
	if sent.refusal == sidecarSupportRefusedNotice {
		// the notice moved on since it was acknowledged
		self.noticeRefusal = sent.detail
		self.noticeReader.ask(false)
	}
}

// The message is in the outbox: the next one starts with nothing.
func (self *SidecarSupportViewController) taken() {
	self.setTyped("")
	self.setTypedSentAt(0)
	self.change(func(state *sidecarSupportViewState) {
		state.sending = false
		state.setDraft("")
		state.replyEntry = ""
		state.attached = sidecarSupportSelection{}
		state.bundle = nil
		state.setRefusal(SidecarSupportRefusedNone, "", 0)
	})
	self.conversationChanged()
}

// Looks for a message whose answer was lost, on this device or at support's.
func (self *SidecarSupportViewController) findSent(message *sidecarSupportOutgoing) {
	self.lost = message
	sidecarViewAsk(self.sidecarView, &self.sentAsks, func(ctx context.Context) (bool, error) {
		page, err := self.source.page(ctx, "", self.settings.PageItemCount, "")
		if err != nil {
			return false, err
		}
		return page.holds(message), nil
	}, func(found bool, err error) {
		self.lost = nil
		if found {
			self.taken()
			return
		}
		self.setTypedSentAt(0)
		self.change(func(state *sidecarSupportViewState) {
			state.sending = false
			state.setRefusal(SidecarSupportRefusedUnknown, "", 0)
		})
		self.conversationChanged()
	})
}

// Whether the page has the person's message, sent when it was.
func (self *sidecarSupportItemPage) holds(message *sidecarSupportOutgoing) bool {
	since := message.sentAt.UnixMilli()
	for _, waiting := range self.outbox {
		if waiting.text == message.text && since <= waiting.createdMillis {
			return true
		}
	}
	for _, item := range self.items {
		for i := range item.messages {
			senderId, _ := sidecarSupportSender(&item.messages[i])
			if senderId == SidecarSupportSenderYou && item.messages[i].text == message.text && since <= item.messages[i].atMillis {
				return true
			}
		}
	}
	return false
}

// The draft and what is attached, for Restore of the next controller, "" for
// none. It is the person's own words: keep it only with the app's saved state.
func (self *SidecarSupportViewController) Save() string {
	// asked first: the draft may be an earlier member's, and the owner is read as it is now
	if !self.checkMember() {
		return self.savedLeftover()
	}
	state := self.current()
	saved := &sidecarSupportSaved{
		OwnerId:  self.source.ownerId(),
		PersonId: self.source.personId(),
		Text:     self.typedNow(),
		Entry:    state.replyEntry,
		Files:    sidecarSupportKeptFiles(state.attached.files),
		Checked:  state.attached.filesChecked,
	}
	if state.sending {
		saved.SentAtMillis = state.sentAtMillis
	}
	return saved.encode()
}

// What Save answers, for the form, which has the message from now on (SidecarSupportFormViewController): the open
// conversation gives up its text, so that it isn't sent twice, and keeps what the form can't send, its files and the item
// it goes on with. A message that is on its way stays, and is still looked for.
func (self *SidecarSupportViewController) HandOver() string {
	saved := self.Save()
	if !self.checkMember() || self.current().sending {
		return saved
	}
	self.setTyped("")
	self.do(func() {
		self.change(func(state *sidecarSupportViewState) {
			state.setDraft("")
		})
	})
	return saved
}

// Takes what the last controller's Save answered, or the form's (SidecarSupportFormViewController), for the same person
// alone. A message that was on its way then is looked for before it can be sent again. The support bundle is not kept:
// it is previewed anew.
func (self *SidecarSupportViewController) Restore(savedJson string) {
	saved := parseSidecarSupportSaved(savedJson)
	if saved == nil {
		return
	}
	ownerId, personId := self.source.ownerId(), self.source.personId()
	if saved.OwnerId == "" || saved.OwnerId != ownerId {
		if saved.PersonId == "" || saved.PersonId != personId {
			return
		}
		// another sidecar of this person's has another conversation
		saved.Entry = ""
	}
	self.do(func() {
		if self.typedNow() != "" || self.current().sending {
			// the person has begun another
			return
		}
		self.setTyped(saved.Text)
		self.setTypedSentAt(saved.SentAtMillis)
		self.nextFileId += len(saved.Files)
		sending := 0 < saved.SentAtMillis
		self.change(func(state *sidecarSupportViewState) {
			state.setDraft(saved.Text)
			state.replyEntry = saved.Entry
			state.attached = sidecarSupportSelection{files: saved.Files, filesChecked: saved.Checked}
			state.attached.filesChecked = saved.Checked && state.attached.hasFiles()
			state.sending = sending
			state.sentAtMillis = saved.SentAtMillis
		})
		if sending {
			self.findSent(&sidecarSupportOutgoing{text: saved.Text, sentAt: time.UnixMilli(saved.SentAtMillis)})
		}
	})
}

// --- attaching (S2) ---

// The directory of the app's own storage it copies the person's files into,
// before the first AddFile. The app may delete a copy there once no snapshot's
// Attached or Selection names it and nothing is Sending.
func (self *SidecarSupportViewController) SetFileRoot(directory string) {
	self.do(func() { self.fileRoot = directory })
}

// Opens the sheet that attaches, over what is attached.
func (self *SidecarSupportViewController) OpenAttach() {
	self.do(func() {
		state := self.current()
		if state.sending || state.attachOpen || state.composer(state.shown()) != SidecarSupportComposerOpen {
			return
		}
		self.selectionId += 1
		self.change(func(state *sidecarSupportViewState) {
			state.attachOpen = true
			state.selection = state.attached
			if !state.attached.hasDeviceLogs() {
				state.deviceLogs = sidecarSupportDeviceLogsState{}
			}
			state.checkingCount = 0
			state.selectionErrorId = SidecarSupportFileErrorNone
			state.selectionErrorName = ""
		})
	})
}

// Closes the sheet, and leaves what is attached as it was.
func (self *SidecarSupportViewController) CloseAttach() {
	self.do(func() { self.closeAttach(false) })
}

// Add: what the sheet has checked goes with the message.
func (self *SidecarSupportViewController) Attach() {
	self.do(func() {
		if state := self.current(); state.attachOpen && state.checkingCount == 0 {
			self.closeAttach(true)
		}
	})
}

func (self *SidecarSupportViewController) closeAttach(attach bool) {
	self.selectionId += 1
	self.bundleAsks.drop()
	self.deviceLogsAsks.drop()
	self.change(func(state *sidecarSupportViewState) {
		if attach {
			state.attached = state.selection
		}
		state.attachOpen = false
		state.selection = sidecarSupportSelection{}
		state.checkingCount = 0
		state.selectionErrorId = SidecarSupportFileErrorNone
		state.selectionErrorName = ""
		state.bundle = nil
		state.deviceLogs.stateId, state.deviceLogs.parts = "", nil
	})
}

func (self *SidecarSupportViewController) changeSelection(change func(state *sidecarSupportViewState)) {
	self.do(func() {
		self.change(func(state *sidecarSupportViewState) {
			if state.attachOpen {
				change(state)
			}
		})
	})
}

// One more file, which the app copied to path under the file root. It is checked
// as it will be when it is sent, and joins the selection.
//
// ur.io's page has no file root: path is the name that file_put answered, and the file
// is this message's from here on.
func (self *SidecarSupportViewController) AddFile(name string, path string) {
	drop := func() {
		if source, ok := self.source.(sidecarPageCopySource); ok {
			source.removeCopy(path)
		}
	}
	if source, ok := self.source.(sidecarPageCopySource); ok {
		source.claimCopy(path)
	}
	// also where the screen is closed already
	context.AfterFunc(self.ctx, drop)
	self.do(func() {
		state := self.current()
		if !state.attachOpen {
			drop()
			return
		}
		if self.settings.FileMaxCount <= len(state.selection.files)+state.checkingCount {
			drop()
			self.change(func(state *sidecarSupportViewState) {
				state.selectionErrorId = SidecarSupportFileErrorLimit
				state.selectionErrorName = ""
			})
			return
		}
		self.nextFileId += 1
		file := SidecarSupportFile{Name: name, Path: path, Key: "file:" + strconv.Itoa(self.nextFileId)}
		root, selectionId := self.fileRoot, self.selectionId
		self.change(func(state *sidecarSupportViewState) {
			state.checkingCount += 1
			state.selectionErrorId = SidecarSupportFileErrorNone
			state.selectionErrorName = ""
		})
		sidecarViewSend(self.sidecarView, &self.checks, func(ctx context.Context) (SidecarSupportFile, error) {
			return self.source.checkFile(ctx, root, self.current().selection.files, file)
		}, func(checked SidecarSupportFile, err error) {
			if selectionId != self.selectionId {
				return
			}
			self.change(func(state *sidecarSupportViewState) {
				state.checkingCount -= 1
				if err != nil {
					state.selectionErrorId = SidecarSupportFileErrorRefused
					state.selectionErrorName = name
					return
				}
				state.selection.files = append(slices.Clone(state.selection.files), checked)
				state.selection.filesChecked = true
			})
		})
	})
}

// Takes a file off the selection, or with the sheet closed off the message.
func (self *SidecarSupportViewController) RemoveFile(key string) {
	self.do(func() {
		if self.current().sending {
			return
		}
		self.change(func(state *sidecarSupportViewState) {
			selection := &state.attached
			if state.attachOpen {
				selection = &state.selection
				state.selectionErrorId = SidecarSupportFileErrorNone
				state.selectionErrorName = ""
			}
			files := slices.DeleteFunc(slices.Clone(selection.files), func(file SidecarSupportFile) bool { return file.Key == key })
			if len(files) == 0 {
				files = nil
			}
			selection.files = files
			selection.filesChecked = selection.filesChecked && selection.hasFiles()
		})
	})
}

// The check on the files of the sheet.
func (self *SidecarSupportViewController) SetFilesChecked(checked bool) {
	self.changeSelection(func(state *sidecarSupportViewState) {
		state.selection.filesChecked = checked && state.selection.hasFiles()
	})
}

// The check on the support bundle.
func (self *SidecarSupportViewController) SetBundleChecked(checked bool) {
	self.changeSelection(func(state *sidecarSupportViewState) {
		state.selection.bundleChecked = checked
	})
}

// Takes the support bundle off the message.
func (self *SidecarSupportViewController) RemoveBundle() {
	self.do(func() {
		self.change(func(state *sidecarSupportViewState) {
			if !state.sending {
				state.attached.bundleChecked = false
			}
		})
	})
}

// Preview: reads the support bundle whole, as the message being written would
// carry it.
func (self *SidecarSupportViewController) ReadBundle() {
	self.do(func() {
		self.change(func(state *sidecarSupportViewState) {
			state.bundle = &SidecarSupportBundle{}
			state.bundleRead = sidecarRead{}
		})
		self.askBundle()
	})
}

func (self *SidecarSupportViewController) askBundle() {
	entry := self.current().replyEntry
	sidecarViewAsk(self.sidecarView, &self.bundleAsks, func(ctx context.Context) (*SidecarSupportBundle, error) {
		return self.source.bundle(ctx, entry)
	}, func(bundle *SidecarSupportBundle, err error) {
		self.change(func(state *sidecarSupportViewState) {
			if err != nil {
				state.bundleRead.fail(err, time.Time{})
				return
			}
			state.bundle = bundle
			state.bundleRead.answer(bundle.EventCount == 0)
		})
	})
}

// The preview closed.
func (self *SidecarSupportViewController) CloseBundle() {
	self.do(func() {
		self.bundleAsks.drop()
		self.change(func(state *sidecarSupportViewState) {
			state.bundle = nil
		})
	})
}

// --- acts on what was written ---

// Runs one act on id, one at a time for each, and reads the conversation again
// after it.
func (self *SidecarSupportViewController) act(actId string, id string, write func(ctx context.Context) error, done func()) {
	if id == "" || self.current().busy(id) {
		return
	}
	self.change(func(state *sidecarSupportViewState) {
		state.setBusy(id, true)
		state.setFailed(SidecarSupportActNone, "", nil)
	})
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, write(ctx)
	}, func(_ struct{}, err error) {
		self.change(func(state *sidecarSupportViewState) {
			state.setBusy(id, false)
			if err != nil {
				state.setFailed(actId, id, err)
			}
		})
		if err == nil && done != nil {
			done()
		}
		self.conversationChanged()
	})
}

// Deletes an item at support's, after the person said so. The person's own
// record of it stays, and Erasure offers to erase it.
func (self *SidecarSupportViewController) Delete(entry string) {
	self.do(func() {
		if !self.holds(entry) {
			return
		}
		self.act(SidecarSupportActDelete, entry, func(ctx context.Context) error {
			return self.source.delete(ctx, entry)
		}, func() {
			keys := []string{}
			for _, row := range self.list.window().rows {
				if row.Entry == entry && !row.inOutbox {
					keys = append(keys, row.Key)
				}
			}
			self.list.remove(keys...)
			self.eraseAsks.drop()
			self.change(func(state *sidecarSupportViewState) {
				if state.replyEntry == entry {
					state.replyEntry = ""
				}
				state.erasedEntry = entry
				state.erasure = sidecarSupportErasureState{stateId: SidecarSupportErasureOffered}
			})
		})
	})
}

func (self *SidecarSupportViewController) outboxRow(clientRef string) *SidecarSupportRow {
	return self.list.row("outbox:" + clientRef)
}

// Sends again a message that was not sent.
func (self *SidecarSupportViewController) Resend(clientRef string) {
	self.do(func() {
		if row := self.outboxRow(clientRef); row == nil || !row.CanResend {
			return
		}
		self.act(SidecarSupportActResend, clientRef, func(ctx context.Context) error {
			sent, err := self.source.resend(ctx, clientRef)
			if err == nil && sent.refusal != "" {
				err = &sidecarReadError{id: sent.refusal}
			}
			return err
		}, nil)
	})
}

// Takes a message that was not sent off this device, after the person said so.
func (self *SidecarSupportViewController) Discard(clientRef string) {
	self.do(func() {
		if row := self.outboxRow(clientRef); row == nil || !row.CanDiscard {
			return
		}
		self.act(SidecarSupportActDiscard, clientRef, func(ctx context.Context) error {
			return self.source.discard(ctx, clientRef)
		}, func() {
			self.list.remove("outbox:" + clientRef)
		})
	})
}

// Erases the person's own record of the item they deleted, entry as Erasure
// showed it, after they said so again: it is another act than Delete. Once
// Erasure is about another item this does nothing.
func (self *SidecarSupportViewController) EraseRecord(entry string) {
	self.do(func() {
		state := self.current()
		if state.erasedEntry != entry || state.erasure.stateId != SidecarSupportErasureOffered && state.erasure.stateId != SidecarSupportErasureFailed {
			return
		}
		self.change(func(state *sidecarSupportViewState) {
			state.erasure = sidecarSupportErasureState{stateId: SidecarSupportErasureRuns}
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarSupportErasureState, error) {
			return self.source.eraseRecord(ctx, entry)
		}, func(erasure *sidecarSupportErasureState, err error) {
			if self.current().erasedEntry == entry {
				self.setErasure(erasure, err)
			}
		})
	})
}

func (self *SidecarSupportViewController) setErasure(erasure *sidecarSupportErasureState, err error) {
	if err != nil {
		erasure = &sidecarSupportErasureState{stateId: SidecarSupportErasureFailed}
	}
	self.change(func(state *sidecarSupportViewState) {
		state.erasure = *erasure
	})
	if erasure.stateId == SidecarSupportErasureRuns {
		self.followErasure()
	}
}

func (self *SidecarSupportViewController) followErasure() {
	erasure := self.current().erasure
	if erasure.erasureId == "" {
		// its first answer is still out
		return
	}
	sidecarViewAsk(self.sidecarView, &self.eraseAsks, func(ctx context.Context) (*sidecarSupportErasureState, error) {
		if err := sidecarViewWait(ctx, self.settings.EraseInterval); err != nil {
			return nil, err
		}
		return self.source.erasure(ctx, erasure.erasureId)
	}, func(now *sidecarSupportErasureState, err error) {
		if err != nil {
			// it runs on in the core: ask again
			now = &erasure
			err = nil
		}
		self.setErasure(now, err)
	})
}

// Puts the erasure away: Not now, or done. One that runs goes on.
func (self *SidecarSupportViewController) CloseErasure() {
	self.do(func() {
		self.eraseAsks.drop()
		self.change(func(state *sidecarSupportViewState) {
			state.erasure = sidecarSupportErasureState{}
			state.erasedEntry = ""
		})
	})
}

// What the person's agents may do here: write to support, and attach the
// support bundle. Only a switch that differs from the snapshot's Agents is written.
func (self *SidecarSupportViewController) SetAgents(mayWrite bool, mayAttach bool) {
	self.do(func() {
		state := self.current()
		if state.agentsBusy || !state.serviceKnown || !state.service.agents.Known {
			return
		}
		shown, change := state.service.agents, sidecarSupportAgentsChange{}
		if shown.MayWrite != mayWrite {
			change.mayWrite = &mayWrite
		}
		if shown.MayAttach != mayAttach {
			change.mayAttach = &mayAttach
		}
		if change == (sidecarSupportAgentsChange{}) {
			return
		}
		self.change(func(state *sidecarSupportViewState) {
			state.agentsBusy = true
			state.setFailed(SidecarSupportActNone, "", nil)
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.setAgents(ctx, change)
		}, func(_ struct{}, err error) {
			self.change(func(state *sidecarSupportViewState) {
				state.agentsBusy = false
				if err != nil {
					state.setFailed(SidecarSupportActAgents, "", err)
				}
			})
			// what the core holds now, read back rather than assumed
			self.readService()
		})
	})
}

// --- the snapshot ---

// The tab now, whole.
func (self *SidecarSupportViewController) GetSnapshot() *SidecarSupportSnapshot {
	return self.GetSnapshotSince(0)
}

// The tab now, its rows as what changed since the version the app holds.
func (self *SidecarSupportViewController) GetSnapshotSince(version int64) *SidecarSupportSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarSupportRow]
	if held != nil {
		heldWindow = &held.window
	}
	return state.snapshot(nowVersion, heldWindow, self.settings)
}

func (self *sidecarSupportViewState) snapshot(version int64, held *sidecarWindow[SidecarSupportRow], settings *sidecarSupportViewSettings) *SidecarSupportSnapshot {
	read := self.shown()
	composer := self.composer(read)
	agents := self.service.agents
	agents.Busy = self.agentsBusy
	counts := self.counts
	filter := self.filter()
	snapshot := &SidecarSupportSnapshot{
		Version:            version,
		Read:               read,
		Rows:               NewSidecarSupportRowList(),
		ShowsDays:          settings.SmallMessageCount < counts.MessageCount,
		ShowsFilters:       settings.MediumMessageCount < counts.MessageCount || !filter.all(),
		Counts:             &counts,
		Unread:             self.unread(),
		ScrollKey:          self.scrollKey,
		ScrollVersion:      self.scrollVersion,
		FilterStatusId:     self.filterStatusId,
		Query:              self.query,
		BannerId:           self.banner(read),
		ComposerId:         composer,
		CanSend:            composer == SidecarSupportComposerOpen && self.hasText && !self.sending,
		Sending:            self.sending,
		Draft:              self.draft,
		DraftVersion:       self.draftVersion,
		ReplyEntry:         self.replyEntry,
		RefusalId:          self.refusalId,
		RefusalDetail:      self.refusalDetail,
		RetryAtMillis:      self.retryAtMillis,
		Notice:             self.notice,
		NoticeBusy:         self.noticeBusy,
		NoticeErrorId:      self.noticeErrorId,
		NoticeWaits:        self.noticeWaits,
		AsksSecret:         self.stopped != nil,
		SecretClassId:      self.secretClass,
		SecretFileName:     self.secretFile,
		Attached:           self.attached.snapshot(version),
		AttachOpen:         self.attachOpen,
		Selection:          self.selection.snapshot(version),
		SelectionBusy:      0 < self.checkingCount,
		SelectionErrorId:   self.selectionErrorId,
		SelectionErrorName: self.selectionErrorName,
		FileMaxCount:       settings.FileMaxCount,
		Agents:             &agents,
		BusyIds:            NewStringList(),
		FailedActId:        self.failedActId,
		FailedReason:       self.failedReason,
		FailedId:           self.failedId,
		Erasure: &SidecarSupportErasure{
			StateId:      self.erasure.stateId,
			Entry:        self.erasedEntry,
			EntryCount:   self.erasure.entryCount,
			ErasedCount:  self.erasure.erasedCount,
			TeamKeepsRow: self.erasure.teamKeepsRow,
			Waits:        self.erasure.waits,
			UnreadCount:  self.erasure.unreadCount,
		},
	}
	snapshot.List = sidecarListWindowOf(&self.window, held, func(row *SidecarSupportRow) {
		snapshot.Rows.Add(row)
	})
	if self.counted && filter.all() {
		snapshot.List.TotalCount = max(counts.MessageCount, snapshot.List.Count)
	}
	if composer == SidecarSupportComposerClosed {
		snapshot.ClosedReasonId = self.service.reasonId
	}
	if self.bundle != nil {
		bundle := *self.bundle
		bundle.Read = self.bundleRead.snapshot()
		snapshot.Bundle = &bundle
	}
	if self.hasDeviceLogs {
		snapshot.DeviceLogs = self.deviceLogsSnapshot(settings)
	}
	snapshot.BusyIds.addAll(self.busyIds...)
	return snapshot
}
