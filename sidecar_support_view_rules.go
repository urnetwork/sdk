//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_support_view_rules.go -- what the Support tab shows (DESIGN-UI.md S1
// to S3, DESIGN-COMPUTE.md 28.5, 28.13), as plain functions: the conversation
// as rows, who wrote each, an item's status, and which of a message's refusals
// an app has words for. sidecar_support_view_controller.go holds the state and
// asks its source.
//
// The rows read oldest first, the newest at the composer. An item is a block of
// its messages in order, the blocks in the order of their last activity, and
// the last row of a block carries the item's number and status. What is still
// on this device comes after them all, apart from what support holds, each
// with the number of the item it goes on with.

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What a row is (SidecarSupportRow.KindId). Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarSupportRowMessage = "message"
	// an item with nothing to read, by its number and status alone
	SidecarSupportRowItem = "item"
	// a message still on this device
	SidecarSupportRowOutbox = "outbox"
)

// Who wrote a row (SidecarSupportRow.SenderId).
const (
	SidecarSupportSenderYou = "you"
	// an agent of the person's, by AgentName: as it sent it, or as the person
	// approved it
	SidecarSupportSenderAgent         = "agent"
	SidecarSupportSenderAgentApproved = "agent_approved"
	// the app's own report
	SidecarSupportSenderAutomatic = "automatic"
	SidecarSupportSenderSupport   = "support"
)

// Where an item stands (SidecarSupportRow.StatusId); "" for a status this build
// does not know, which shows none.
const (
	SidecarSupportStatusReceived   = "received"
	SidecarSupportStatusInProgress = "in_progress"
	SidecarSupportStatusFixed      = "fixed"
	// fixed in the version FixedVersion names
	SidecarSupportStatusFixedIn = "fixed_in"
	// fixed in the next version
	SidecarSupportStatusFixedNext  = "fixed_next"
	SidecarSupportStatusNotPlanned = "not_planned"
	SidecarSupportStatusClosed     = "closed"
)

// Where a message still on this device stands (SidecarSupportRow.OutboxId).
const (
	SidecarSupportOutboxSending  = "sending"
	SidecarSupportOutboxApproval = "awaiting_approval"
	SidecarSupportOutboxNotSent  = "not_sent"
)

// Where the person writes (SidecarSupportSnapshot.ComposerId).
const (
	// nothing to write to
	SidecarSupportComposerHidden = "hidden"
	// the notice, or whether support is open, is being read
	SidecarSupportComposerWaiting = "waiting"
	// the notice cannot be read, so nothing may be sent
	SidecarSupportComposerNoNotice = "no_notice"
	// the network or the service takes no messages: ClosedReasonId
	SidecarSupportComposerClosed = "closed"
	// a touch opens the whole notice first (S3)
	SidecarSupportComposerAsksFirst = "asks_first"
	SidecarSupportComposerOpen      = "open"
)

// The line above the composer (SidecarSupportSnapshot.BannerId).
const (
	SidecarSupportBannerNone    = ""
	SidecarSupportBannerOffline = "offline"
	// what is sent now waits on this device
	SidecarSupportBannerUnreached = "unreached"
)

// Why support takes no messages (ClosedReasonId, and ErrorId of a conversation
// that is unavailable).
const (
	SidecarSupportClosedRelease   = "release_off"
	SidecarSupportClosedNoHost    = "no_host"
	SidecarSupportClosedNoToken   = "no_token"
	SidecarSupportClosedByNetwork = "support_off"
	SidecarSupportClosedPaused    = "paused"
)

// Why a message was not sent (SidecarSupportSnapshot.RefusalId). An app has
// words for each; for any other refusal of the core's the id is
// SidecarSupportRefusedOther and RefusalDetail says why.
const (
	SidecarSupportRefusedNone       = ""
	SidecarSupportRefusedOther      = "refused"
	SidecarSupportRefusedOff        = "support_off"
	SidecarSupportRefusedPaused     = "support_paused"
	SidecarSupportRefusedRate       = "rate_limited"
	SidecarSupportRefusedQueueFull  = "support_queue_full"
	SidecarSupportRefusedTooLong    = "too_long"
	SidecarSupportRefusedHiddenText = "hidden_text"
	SidecarSupportRefusedFile       = "file_refused"
	SidecarSupportRefusedNotFound   = "not_found"
	SidecarSupportRefusedNoHost     = "no_host"
	SidecarSupportRefusedRelease    = "release_off"
	// the answer was lost: the message may have gone, so the person looks at
	// the conversation before sending again
	SidecarSupportRefusedUnknown = "unknown"
)

// The core's refusal of a page's cursor.
const sidecarSupportCursorRefused = "cursor_refused"

// Refusals that ask the person something in place of a line.
const (
	sidecarSupportRefusedNotice = "disclosure_required"
	sidecarSupportRefusedSecret = "secret_warned"
)

// The core's words, as its answers spell them.
const (
	sidecarSupportTierHuman    = "human"
	sidecarSupportTierReleased = "released"
	sidecarSupportTierAuto     = "auto"
	sidecarSupportFromYou      = "you"
	sidecarSupportFixedNext    = "next"
	// a message this device will not send as it stands
	sidecarSupportHoldNewDraft = "new_draft_required"
)

// The tunables of the support screens.
type sidecarSupportViewSettings struct {
	// The most messages shown with no day over them, and the most shown without
	// the counts, filters and search: 12 and 100 (S1).
	SmallMessageCount  int
	MediumMessageCount int
	// The items read at once. An item has a few messages, so 20 fill a page of
	// rows and little is read twice.
	PageItemCount int
	// The places remembered in the core's pages, so an older page is not read
	// from the first one on: past this they are found again.
	CursorMaxCount int
	// The longest fixed_in shown as a version; a longer one shows as fixed alone.
	FixedInMaxByteCount int
	// The wait after a letter of the search.
	SearchDelay time.Duration
	// The files one message takes, the core's own bound.
	FileMaxCount int
	// How often an erasure under way is read again.
	EraseInterval time.Duration
	View          *sidecarViewSettings
	List          *sidecarListSettings
}

func defaultSidecarSupportViewSettings() *sidecarSupportViewSettings {
	return &sidecarSupportViewSettings{
		SmallMessageCount:   12,
		MediumMessageCount:  100,
		PageItemCount:       20,
		CursorMaxCount:      100,
		FixedInMaxByteCount: 32,
		SearchDelay:         200 * time.Millisecond,
		FileMaxCount:        3,
		EraseInterval:       2 * time.Second,
		View:                defaultSidecarViewSettings(),
		List:                defaultSidecarListSettings(),
	}
}

// One file of a message: its name and size, never its bytes.
type SidecarSupportFile struct {
	Name string `json:"name"`
	// text, png or jpeg; "" for one that is not sent yet
	TypeId    string `json:"type_id"`
	ByteCount int64  `json:"byte_count"`
	// a file the person is attaching: what names it here, and where the app keeps
	// its copy
	Key  string `json:"key"`
	Path string `json:"path"`
}

type SidecarSupportFileList struct {
	exportedList[*SidecarSupportFile]
}

func NewSidecarSupportFileList() *SidecarSupportFileList {
	return &SidecarSupportFileList{
		exportedList: *newExportedList[*SidecarSupportFile](),
	}
}

// One row of the conversation. Immutable.
type SidecarSupportRow struct {
	Key string `json:"key"`
	// rises when what the row draws changes
	Version int64 `json:"version"`
	// a SidecarSupportRow* value
	KindId string `json:"kind_id"`
	// the item's number: of a message still here the one it goes on with, "" for
	// a new one
	Entry string `json:"entry"`
	// a SidecarSupportSender* value
	SenderId string `json:"sender_id"`
	// the agent, where one sent it; the name is the agent's own
	AgentName string `json:"agent_name"`
	// the sender shows above the first of several in a row
	ShowsSender bool `json:"shows_sender"`
	// the message, as its sender wrote it
	Text string `json:"text"`
	// 0 for no time
	AtMillis int64 `json:"at_millis"`
	// a reply the person has not seen: MarkSeen it once it is on screen
	Unread bool                    `json:"unread"`
	Files  *SidecarSupportFileList `json:"files"`
	// it carries the support bundle, of this many events and bytes
	HasBundle        bool  `json:"has_bundle"`
	BundleEventCount int64 `json:"bundle_event_count"`
	BundleByteCount  int64 `json:"bundle_byte_count"`
	// the last row of its item, which shows the item's number and status
	EndsItem bool `json:"ends_item"`
	// a SidecarSupportStatus* value, on that row alone
	StatusId     string `json:"status_id"`
	FixedVersion string `json:"fixed_version"`
	// a SidecarSupportOutbox* value for a message still here, else ""
	OutboxId  string `json:"outbox_id"`
	ClientRef string `json:"client_ref"`
	// what the person may do with it: go on with its item, delete its item, send
	// it again, take it off this device
	CanReply   bool `json:"can_reply"`
	CanDelete  bool `json:"can_delete"`
	CanResend  bool `json:"can_resend"`
	CanDiscard bool `json:"can_discard"`

	// its place: what is still here after what support holds, the block's last
	// activity, and the place in the block
	inOutbox    bool
	blockMillis int64
	seq         int64
}

type SidecarSupportRowList struct {
	exportedList[*SidecarSupportRow]
}

func NewSidecarSupportRowList() *SidecarSupportRowList {
	return &SidecarSupportRowList{
		exportedList: *newExportedList[*SidecarSupportRow](),
	}
}

// See sidecarListRow.
func (self *SidecarSupportRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarSupportRow) rowVersion() *int64 {
	return &self.Version
}

// The older row first.
func compareSidecarSupportRows(a *SidecarSupportRow, b *SidecarSupportRow) int {
	switch {
	case a.inOutbox != b.inOutbox:
		if b.inOutbox {
			return -1
		}
		return 1
	case a.inOutbox:
		return cmp.Compare(a.blockMillis, b.blockMillis)
	}
	// the core pages items newest first, the smaller number first of two as new,
	// so it is the later one here
	return cmp.Or(cmp.Compare(a.blockMillis, b.blockMillis), -cmp.Compare(a.Entry, b.Entry), cmp.Compare(a.seq, b.seq))
}

// A message or a reply as the source gives it.
type sidecarSupportMessage struct {
	seq       int64
	from      string
	tier      string
	reply     bool
	text      string
	atMillis  int64
	unread    bool
	clientRef string
	files     []SidecarSupportFile
	bundle    *sidecarSupportBundleFacts
}

type sidecarSupportBundleFacts struct {
	eventCount int64
	byteCount  int64
}

// An item with its messages in order.
type sidecarSupportItem struct {
	entry         string
	status        string
	fixedIn       string
	updatedMillis int64
	messages      []sidecarSupportMessage
}

// A message still on this device.
type sidecarSupportOutboxMessage struct {
	clientRef     string
	entry         string
	stateId       string
	holdId        string
	createdMillis int64
	text          string
	files         []SidecarSupportFile
	bundle        *sidecarSupportBundleFacts
}

// A page of the conversation, newest first.
type sidecarSupportItemPage struct {
	items []*sidecarSupportItem
	// the first page's
	outbox []*sidecarSupportOutboxMessage
	// reads the next page, "" past the last item
	cursor string
}

// Who wrote message. A name alone never says, since an agent may be named "you"
// or "support": support's is the reply, the person's is the one that says you
// and tier human, both, and anything else is an agent's, named with how it was
// sent, so no agent's words read as the person's own.
func sidecarSupportSender(message *sidecarSupportMessage) (senderId string, agentName string) {
	switch {
	case message.reply:
		return SidecarSupportSenderSupport, ""
	case message.tier == sidecarSupportTierAuto:
		return SidecarSupportSenderAutomatic, ""
	case message.tier == sidecarSupportTierHuman && message.from == sidecarSupportFromYou:
		return SidecarSupportSenderYou, ""
	case message.tier == sidecarSupportTierReleased:
		return SidecarSupportSenderAgentApproved, message.from
	}
	return SidecarSupportSenderAgent, message.from
}

var sidecarSupportReleasePattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*([-+][0-9A-Za-z.]+)?$`)

// An item's status, and the version it is fixed in where that is a release's
// number: a server's date and anything else say fixed alone.
func sidecarSupportStatus(status string, fixedIn string, settings *sidecarSupportViewSettings) (statusId string, fixedVersion string) {
	switch status {
	case "received":
		return SidecarSupportStatusReceived, ""
	case "in_progress":
		return SidecarSupportStatusInProgress, ""
	case "wont_fix":
		return SidecarSupportStatusNotPlanned, ""
	case "closed":
		return SidecarSupportStatusClosed, ""
	case "fixed":
		switch {
		case fixedIn == sidecarSupportFixedNext:
			return SidecarSupportStatusFixedNext, ""
		case len(fixedIn) <= settings.FixedInMaxByteCount && sidecarSupportReleasePattern.MatchString(fixedIn):
			return SidecarSupportStatusFixedIn, fixedIn
		}
		return SidecarSupportStatusFixed, ""
	}
	return "", ""
}

func sidecarSupportFilesOf(files []SidecarSupportFile) *SidecarSupportFileList {
	list := NewSidecarSupportFileList()
	for _, file := range files {
		list.Add(&file)
	}
	return list
}

func (self *SidecarSupportRow) setBundle(bundle *sidecarSupportBundleFacts) {
	if bundle != nil {
		self.HasBundle = true
		self.BundleEventCount = bundle.eventCount
		self.BundleByteCount = bundle.byteCount
	}
}

// An item's rows, oldest first. A move of support's is a message with nothing
// in it, which the status says.
func sidecarSupportItemRows(item *sidecarSupportItem, settings *sidecarSupportViewSettings) []*SidecarSupportRow {
	rows := []*SidecarSupportRow{}
	senderKey := ""
	for i := range item.messages {
		message := &item.messages[i]
		if strings.TrimSpace(message.text) == "" && len(message.files) == 0 && message.bundle == nil {
			continue
		}
		row := &SidecarSupportRow{
			Key:         "message:" + item.entry + ":" + strconv.FormatInt(message.seq, 10),
			KindId:      SidecarSupportRowMessage,
			Entry:       item.entry,
			Text:        message.text,
			AtMillis:    message.atMillis,
			Unread:      message.unread,
			ClientRef:   message.clientRef,
			Files:       sidecarSupportFilesOf(message.files),
			CanReply:    true,
			CanDelete:   true,
			blockMillis: item.updatedMillis,
			seq:         message.seq,
		}
		row.setBundle(message.bundle)
		row.SenderId, row.AgentName = sidecarSupportSender(message)
		key := row.SenderId + ":" + row.AgentName
		row.ShowsSender = key != senderKey
		senderKey = key
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		rows = append(rows, &SidecarSupportRow{
			Key:         "item:" + item.entry,
			KindId:      SidecarSupportRowItem,
			Entry:       item.entry,
			AtMillis:    item.updatedMillis,
			Files:       NewSidecarSupportFileList(),
			CanReply:    true,
			CanDelete:   true,
			blockMillis: item.updatedMillis,
		})
	}
	last := rows[len(rows)-1]
	last.EndsItem = true
	last.StatusId, last.FixedVersion = sidecarSupportStatus(item.status, item.fixedIn, settings)
	return rows
}

// A message still here as a row.
func sidecarSupportOutboxRow(message *sidecarSupportOutboxMessage) *SidecarSupportRow {
	notSent := message.stateId == SidecarSupportOutboxNotSent
	row := &SidecarSupportRow{
		Key:         "outbox:" + message.clientRef,
		KindId:      SidecarSupportRowOutbox,
		Entry:       message.entry,
		SenderId:    SidecarSupportSenderYou,
		Text:        message.text,
		AtMillis:    message.createdMillis,
		Files:       sidecarSupportFilesOf(message.files),
		OutboxId:    message.stateId,
		ClientRef:   message.clientRef,
		CanResend:   notSent && message.holdId != sidecarSupportHoldNewDraft,
		CanDiscard:  notSent,
		inOutbox:    true,
		blockMillis: message.createdMillis,
	}
	row.setBundle(message.bundle)
	return row
}

// Where the oldest unread reply stands from the rows on screen (SidecarSupportUnread.DirectionId). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarSupportUnreadUp   = "up"
	SidecarSupportUnreadDown = "down"
)

// The oldest reply the person has not seen, while it is not on screen: the link over the field leads to it.
type SidecarSupportUnread struct {
	// its item's number
	Entry string `json:"entry"`
	// a SidecarSupportUnread* value
	DirectionId string `json:"direction_id"`
}

// The item that is first in the conversation of those with an unread reply. The core names items and not replies, so this is
// known before its rows are read.
type sidecarSupportUnreadItem struct {
	entry         string
	updatedMillis int64
	// its unread replies
	count int
}

// Its place in the conversation, before its first row. A row without a key is a place alone.
func (self *sidecarSupportUnreadItem) place() *SidecarSupportRow {
	return &SidecarSupportRow{Entry: self.entry, blockMillis: self.updatedMillis}
}

// The oldest unread reply in the order shown, so that going from one to the next always goes the same way: its place in the
// window's rows, -1 for one before them and their count for one after; false for none.
func sidecarSupportOldestUnread(item *sidecarSupportUnreadItem, window *sidecarWindow[SidecarSupportRow]) (at int, ok bool) {
	rows := window.rows
	if item.entry == "" || len(rows) == 0 {
		return 0, false
	}
	held := -1
	ofItem := 0
	for i, row := range rows {
		if !row.Unread {
			continue
		}
		if held < 0 {
			held = i
		}
		if row.Entry == item.entry {
			ofItem += 1
		}
	}
	place := item.place()
	switch {
	case window.hasOlder && ofItem < item.count && compareSidecarSupportRows(place, rows[0]) < 0:
		return -1, true
	case 0 <= held:
		return held, true
	case window.hasNewer && 0 < compareSidecarSupportRows(place, rows[len(rows)-1]):
		return len(rows), true
	}
	return 0, false
}

// What of the conversation is shown.
type sidecarSupportFilter struct {
	// a status of the core's, "" for all
	status string
	// what the messages must say, "" for anything
	query string
}

func (self *sidecarSupportFilter) all() bool {
	return self.status == "" && self.query == ""
}

// Whether a message says what is searched for, or is the item's number.
func (self *sidecarSupportFilter) shows(row *SidecarSupportRow) bool {
	if self.query == "" {
		return true
	}
	query := strings.ToLower(self.query)
	return strings.Contains(strings.ToLower(row.Text), query) || strings.TrimPrefix(query, "#") == row.Entry
}

// The filters of a long conversation, by the status the core keeps each under.
func sidecarSupportStatusOfFilter(statusId string) (status string, ok bool) {
	switch statusId {
	case "":
		return "", true
	case SidecarSupportStatusReceived, SidecarSupportStatusInProgress, SidecarSupportStatusFixed, SidecarSupportStatusClosed:
		return statusId, true
	case SidecarSupportStatusNotPlanned:
		return "wont_fix", true
	}
	return "", false
}

// The refusal an app has words for, and the core's own line for one it has not.
func sidecarSupportRefusal(code string, detail string) (refusalId string, refusalDetail string) {
	switch code {
	case SidecarSupportRefusedOff, SidecarSupportRefusedPaused, SidecarSupportRefusedRate,
		SidecarSupportRefusedQueueFull, SidecarSupportRefusedTooLong, SidecarSupportRefusedHiddenText,
		SidecarSupportRefusedFile, SidecarSupportRefusedNotFound, SidecarSupportRefusedNoHost,
		SidecarSupportRefusedRelease:
		return code, ""
	}
	return SidecarSupportRefusedOther, detail
}

// Where the pages of items come from.
type sidecarSupportItemSource interface {
	page(ctx context.Context, cursor string, itemCount int, status string) (*sidecarSupportItemPage, error)
}

// A cursor and the last item of the page that gave it: the next page has the
// items older than it.
type sidecarSupportCursor struct {
	updatedMillis int64
	entry         string
	cursor        string
}

// The conversation as a windowed list's source: the core's pages of items read
// as rows, with the filter, from a cursor it remembers near the place asked
// for. A search reads on until it has a page of what it looks for. Safe for
// concurrent use.
type sidecarSupportRowSource struct {
	items    sidecarSupportItemSource
	settings *sidecarSupportViewSettings

	stateLock sync.Mutex
	filter    sidecarSupportFilter
	// the newest first
	cursors []sidecarSupportCursor
}

func (self *sidecarSupportRowSource) setFilter(filter sidecarSupportFilter) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.filter = filter
}

func (self *sidecarSupportRowSource) filterNow() sidecarSupportFilter {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.filter
}

// Whether a's place in the core's order, newest first, is before b's.
func (self *sidecarSupportCursor) before(updatedMillis int64, entry string) bool {
	return cmp.Or(cmp.Compare(updatedMillis, self.updatedMillis), cmp.Compare(self.entry, entry)) < 0
}

func (self *sidecarSupportRowSource) remember(cursor sidecarSupportCursor) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	at, found := slices.BinarySearchFunc(self.cursors, cursor, func(held sidecarSupportCursor, cursor sidecarSupportCursor) int {
		return cmp.Or(cmp.Compare(cursor.updatedMillis, held.updatedMillis), cmp.Compare(held.entry, cursor.entry))
	})
	switch {
	case found:
	case self.settings.CursorMaxCount <= len(self.cursors):
		self.cursors = []sidecarSupportCursor{cursor}
	default:
		self.cursors = slices.Insert(self.cursors, at, cursor)
	}
}

func (self *sidecarSupportRowSource) forgetCursors() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.cursors = nil
}

// The cursor whose page begins at or just before row's item, or the last one
// for no row, back more pages for the rows newer than it; "" for the first
// page.
func (self *sidecarSupportRowSource) cursorNear(row *SidecarSupportRow, back int) string {
	if row != nil && row.inOutbox {
		return ""
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	at := 0
	for at < len(self.cursors) && (row == nil || self.cursors[at].before(row.blockMillis, row.Entry)) {
		at += 1
	}
	if at-1-back < 0 {
		return ""
	}
	return self.cursors[at-1-back].cursor
}

// See sidecarListSource. A cursor the core no longer takes is of an earlier
// enrollment or reading: the pages are read again from the first.
func (self *sidecarSupportRowSource) readPage(ctx context.Context, request *sidecarPageRequest[SidecarSupportRow]) (*sidecarPage[SidecarSupportRow], error) {
	read := self.readNewer
	switch {
	case request.older:
		read = self.readOlder
	case request.from != nil && request.from.Key == "":
		read = self.readUnread
	}
	page, err := read(ctx, request)
	var readError *sidecarReadError
	if errors.As(err, &readError) && readError.id == sidecarSupportCursorRefused {
		self.forgetCursors()
		return read(ctx, request)
	}
	return page, err
}

// The rows of one page of items, newest first, and the cursor of the next.
func (self *sidecarSupportRowSource) readRows(ctx context.Context, cursor string, filter *sidecarSupportFilter) ([]*SidecarSupportRow, string, error) {
	page, err := self.items.page(ctx, cursor, self.settings.PageItemCount, filter.status)
	if err != nil {
		return nil, "", err
	}
	rows := []*SidecarSupportRow{}
	add := func(row *SidecarSupportRow) {
		if filter.shows(row) {
			rows = append(rows, row)
		}
	}
	if filter.status == "" {
		outbox := []*SidecarSupportRow{}
		for _, message := range page.outbox {
			outbox = append(outbox, sidecarSupportOutboxRow(message))
		}
		slices.SortStableFunc(outbox, func(a *SidecarSupportRow, b *SidecarSupportRow) int {
			return compareSidecarSupportRows(b, a)
		})
		for _, row := range outbox {
			add(row)
		}
	}
	for _, item := range page.items {
		for _, row := range slices.Backward(sidecarSupportItemRows(item, self.settings)) {
			add(row)
		}
	}
	if page.cursor != "" && 0 < len(page.items) {
		last := page.items[len(page.items)-1]
		self.remember(sidecarSupportCursor{updatedMillis: last.updatedMillis, entry: last.entry, cursor: page.cursor})
	}
	return rows, page.cursor, nil
}

func (self *sidecarSupportRowSource) readOlder(ctx context.Context, request *sidecarPageRequest[SidecarSupportRow]) (*sidecarPage[SidecarSupportRow], error) {
	filter := self.filterNow()
	answer := &sidecarPage[SidecarSupportRow]{}
	cursor := ""
	if request.from != nil {
		cursor = self.cursorNear(request.from, 0)
	}
	for {
		rows, next, err := self.readRows(ctx, cursor, &filter)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if !sidecarSupportRowWanted(row, request) {
				continue
			}
			if len(answer.rows) == request.rowCount {
				answer.more = true
				return answer, nil
			}
			answer.rows = append(answer.rows, row)
		}
		if next == "" {
			return answer, nil
		}
		if len(answer.rows) == request.rowCount {
			answer.more = true
			return answer, nil
		}
		cursor = next
	}
}

// The core pages toward older items alone, so the rows newer than one are read
// from a page or two before it, down to it.
func (self *sidecarSupportRowSource) readNewer(ctx context.Context, request *sidecarPageRequest[SidecarSupportRow]) (*sidecarPage[SidecarSupportRow], error) {
	filter := self.filterNow()
	for back := 1; ; back *= 2 {
		start := self.cursorNear(request.from, back)
		answer := &sidecarPage[SidecarSupportRow]{more: start != ""}
		for cursor := start; ; {
			rows, next, err := self.readRows(ctx, cursor, &filter)
			if err != nil {
				return nil, err
			}
			passed := false
			for _, row := range rows {
				if request.from != nil && compareSidecarSupportRows(row, request.from) < 0 {
					passed = true
					break
				}
				if sidecarSupportRowWanted(row, request) {
					answer.rows = append(answer.rows, row)
				}
			}
			if extra := len(answer.rows) - request.rowCount; 0 < extra {
				// the rows nearest the one asked from are the last read
				answer.rows = slices.Delete(answer.rows, 0, extra)
				answer.more = true
			}
			if passed || next == "" {
				break
			}
			cursor = next
		}
		if start == "" || request.rowCount <= len(answer.rows) {
			return answer, nil
		}
	}
}

// What readUnread adds to its page: the row to go to.
type sidecarSupportArrival struct {
	key string
}

// The rows from the first unread reply of the item at the place asked from on, whatever is before it in a long item; from the
// item's first row where all of it was read meanwhile.
func (self *sidecarSupportRowSource) readUnread(ctx context.Context, request *sidecarPageRequest[SidecarSupportRow]) (*sidecarPage[SidecarSupportRow], error) {
	place := request.from
	all := &sidecarSupportFilter{}
	unread := place
	passed := false
	for cursor := self.cursorNear(place, 0); !passed; {
		rows, next, err := self.readRows(ctx, cursor, all)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if compareSidecarSupportRows(row, place) < 0 {
				passed = true
				break
			}
			if row.Entry == place.Entry && row.Unread {
				unread = row
			}
		}
		passed = passed || next == ""
		cursor = next
	}
	from := *request
	from.from = unread
	page, err := self.readNewer(ctx, &from)
	if err == nil && unread != place {
		page.facts = &sidecarSupportArrival{key: unread.Key}
	}
	return page, err
}

// Whether a row lies on the side asked for.
func sidecarSupportRowWanted(row *SidecarSupportRow, request *sidecarPageRequest[SidecarSupportRow]) bool {
	if request.from == nil {
		return true
	}
	order := cmp.Or(compareSidecarSupportRows(row, request.from), strings.Compare(row.Key, request.from.Key))
	switch {
	case order == 0:
		return request.inclusive
	case request.older:
		return order < 0
	}
	return 0 < order
}
