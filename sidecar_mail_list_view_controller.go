//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_list_view_controller.go -- the lists of mail (DESIGN-UI.md B3,
// B4, B14 and B20): All inboxes, one inbox and its folders, a group's inbox, a
// category's, and Spam. One controller shows one of them at a time, and goes
// from one to another by what it is asked to show.
//
// The rows are a window over the mailbox (sidecar_view_list.go), read by
// sidecar_mail_list_pages.go. The names, the counts and the changes a person
// makes are the desk's, which the other mail screens share
// (sidecar_mail_desk.go).
//
//   - A list is read when it is first shown and when the mail changed since it
//     was last read, not at each appearance.
//   - What the person changes shows at once, here and on the other screens: a
//     message that leaves the folder leaves the list. Where the change did not
//     happen the message comes back as it was.
//   - Trash says where the device whose mail this is does not empty it as
//     promised, why, and what the person can do. It asks as Trash opens or is
//     read again.
//   - A group's list belongs to one group's repo. It is dropped when the screen
//     hides, and as the book stops holding that group.

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
)

// Which list shows (SidecarMailListSnapshot.Place). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// none was asked for yet
	SidecarMailListNone = ""
	// every inbox and group together, the categories left out (Q-UI-7)
	SidecarMailListAll      = "all"
	SidecarMailListInbox    = "inbox"
	SidecarMailListGroup    = "group"
	SidecarMailListCategory = "category"
)

// Why a list cannot be shown, beside the MAIL_ codes (SidecarReadState.ErrorId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// this device's mail has not started
	SidecarMailErrorNoMail = "no_mail"
	// the group is not there any more, or another took its address
	SidecarMailErrorGroup = "group_unavailable"
)

// The label a receiver gave a message (SidecarMailRow.Label): how sure it is that
// nobody read or changed it on the way. Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarMailLabelValidated     = "validated"
	SidecarMailLabelOpportunistic = "opportunistic"
	SidecarMailLabelMember        = "member"
)

// Why messages in Trash that are past their 30 days are still there
// (SidecarMailTrash.State). Keep these untyped so gomobile exports them on every
// app platform.
const (
	// all are gone, but for those UnerasedCount counts
	SidecarMailTrashEmptied = ""
	// the device's clock is ahead: the person sets it right
	SidecarMailTrashClock = "clock"
	// the device has not reached our servers: the person connects it
	SidecarMailTrashOffline = "offline"
	// an erasure waits for its turn, and goes on by itself
	SidecarMailTrashBusy = "busy"
	// a change waits on the device for the network's storage: the person turns on
	// the device that holds it
	SidecarMailTrashQueued = "queued"
	// a part of the mailbox can't be read there: an update of the app may help
	SidecarMailTrashUnreadable = "unreadable"
	// anything else, tried again every few minutes
	SidecarMailTrashFailed = "failed"
)

// Where Trash is not emptied as promised. It is about the device whose mail this
// is: this one, or the receiver it is paired with.
type SidecarMailTrash struct {
	// a SidecarMailTrash* value
	State string `json:"state"`
	// since when messages past their 30 days stay, 0 where State is ""
	SinceMillis int64 `json:"since_millis"`
	// the deleted messages that could not be erased completely, tried again every
	// day
	UnerasedCount int `json:"unerased_count"`
	// the device is another one, and its name, "" where it is not known
	Elsewhere  bool   `json:"elsewhere"`
	DeviceName string `json:"device_name"`
}

// Called when the list changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailListListener interface {
	MailListChanged()
}

// One message in a list. Never logged.
type SidecarMailRow struct {
	// the message's id
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the sender's own claim, "" where it gives none, and the address beside it
	SenderName    string `json:"sender_name"`
	SenderAddress string `json:"sender_address"`
	// what the circle before it shows, "" for nothing, and its color of 8
	SenderInitial string `json:"sender_initial"`
	SenderColor   int    `json:"sender_color"`
	// "" for none
	Subject         string `json:"subject"`
	Snippet         string `json:"snippet"`
	TimeMillis      int64  `json:"time_millis"`
	Unread          bool   `json:"unread"`
	Flagged         bool   `json:"flagged"`
	AttachmentCount int    `json:"attachment_count"`
	// the inbox it landed in as it is called, "" in a list of one address
	InboxName string `json:"inbox_name"`
	// a SidecarMailLabel* value, "" for none
	Label string `json:"label"`
	// a sign-in code as it is copied, "" for none, and as a person reads it
	Code     string `json:"code"`
	CodeText string `json:"code_text"`
	// in Spam alone: a SidecarMailSpam* value, and how sure the filter was in
	// whole percent, -1 where that is not known
	SpamReason  string `json:"spam_reason"`
	SpamPercent int    `json:"spam_percent"`
	// the model for SidecarMailSpamModel, "" where its name isn't known, and
	// whether URnetwork was told of it
	SpamModelName string `json:"spam_model_name"`
	SpamReported  bool   `json:"spam_reported"`
	// Not spam is offered: the person did not say themselves that it is (B20)
	CanNotSpam bool `json:"can_not_spam"`
	// the person's rule that unsubscribed from its list with this very message, a
	// SidecarMailRule* id, "" for none
	UnsubscribedRuleId string `json:"unsubscribed_rule_id"`

	mail *sidecarDeskMail
}

func (self *SidecarMailRow) rowKey() string {
	return self.Key
}

func (self *SidecarMailRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailRowList struct {
	exportedList[*SidecarMailRow]
}

func NewSidecarMailRowList() *SidecarMailRowList {
	return &SidecarMailRowList{
		exportedList: *newExportedList[*SidecarMailRow](),
	}
}

// One stretch of the window's rows that came on the same day, or in the same
// month. In the rows' order, and together they are all of them.
type SidecarMailDay struct {
	// a SidecarDay* value, or a month as "2026-11"
	Day string `json:"day"`
	// the rows in it
	Count int `json:"count"`
}

type SidecarMailDayList struct {
	exportedList[*SidecarMailDay]
}

func NewSidecarMailDayList() *SidecarMailDayList {
	return &SidecarMailDayList{
		exportedList: *newExportedList[*SidecarMailDay](),
	}
}

// One address All inboxes can be narrowed to.
type SidecarMailChip struct {
	Address string `json:"address"`
	// as its inbox is called
	Name string `json:"name"`
}

type SidecarMailChipList struct {
	exportedList[*SidecarMailChip]
}

func NewSidecarMailChipList() *SidecarMailChipList {
	return &SidecarMailChipList{
		exportedList: *newExportedList[*SidecarMailChip](),
	}
}

// Where this device's mail is when another device receives it, for the line that
// says so.
type SidecarMailReceiver struct {
	// a SidecarMailPlace* mode: paired, or elsewhere
	Mode string `json:"mode"`
	// the receiver's name, "" where it is not known
	Name string `json:"name"`
	// its client, "" where it is not known, for a name the app has
	ClientId string `json:"client_id"`
	Online   bool   `json:"online"`
	// since when it is away, 0 where that is not known, or where the read beside it
	// says when what is shown is from
	OfflineSinceMillis int64 `json:"offline_since_millis"`
	// this device can be paired with it, or a storage indexer set up in its place
	CanPair         bool `json:"can_pair"`
	CanStoreIndexer bool `json:"can_store_indexer"`
}

type SidecarMailListSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarMailList* value, and the inbox, group or category it is
	Place string `json:"place"`
	// "" for All inboxes and a category
	Address string `json:"address"`
	// a category's current label, "" for any other
	Category string `json:"category"`
	// what the list is called, "" for All inboxes
	Name string `json:"name"`
	// a SidecarMailInbox* value for one inbox, "" where that is not known
	InboxKind string `json:"inbox_kind"`
	// false: no receiver takes its mail
	Receives bool `json:"receives"`
	// of the Inbox folder, nil where it is not known or another folder shows
	Unread *SidecarMailCount `json:"unread"`
	// a SidecarMailFolder* value
	Folder string `json:"folder"`
	// what All inboxes, or a category that was rotated, can be narrowed to, none
	// where there is no choice, and the address it is narrowed to, "" for every one
	Chips *SidecarMailChipList `json:"chips"`
	Chip  string               `json:"chip"`
	// mail tools and settings are offered for this inbox
	CanManage bool `json:"can_manage"`
	// Edit inbox (B9) opens for it
	CanEditInbox bool                 `json:"can_edit_inbox"`
	Receiver     *SidecarMailReceiver `json:"receiver"`

	Read *SidecarReadState   `json:"read"`
	List *SidecarListWindow  `json:"list"`
	Rows *SidecarMailRowList `json:"rows"`
	Days *SidecarMailDayList `json:"days"`
	// nothing of this list was found in the last pages read: LookFurther goes on
	Paused bool `json:"paused"`
	// some of the mail here cannot be read on this device
	Unreadable bool               `json:"unreadable"`
	Notice     *SidecarMailNotice `json:"notice"`
	// in the Trash folder alone, nil where it is emptied as promised
	Trash *SidecarMailTrash `json:"trash"`
	// the mail that has arrived and is not let in yet, newest first: while a plan
	// that ended is in its grace the mailbox takes nothing in. Shown above the
	// rows. It opens nothing and takes no change, and has no text and no code; it
	// is among Rows once it was let in. None at most other times
	Waiting *SidecarMailRowList `json:"waiting"`
	// more waits than Waiting names
	WaitingMore bool `json:"waiting_more"`
}

type sidecarMailListSettings struct {
	View  *sidecarViewSettings
	List  *sidecarListSettings
	Pages *sidecarMailPageSettings
}

func defaultSidecarMailListSettings() *sidecarMailListSettings {
	return &sidecarMailListSettings{
		View:  defaultSidecarViewSettings(),
		List:  defaultSidecarListSettings(),
		Pages: defaultSidecarMailPageSettings(),
	}
}

type sidecarMailListState struct {
	place string
	scope sidecarMailScope
	read  sidecarRead
	rows  sidecarWindow[SidecarMailRow]
	note  sidecarMailPagesNote
	// of the desk
	book   *sidecarDeskBook
	unread *sidecarDeskUnread
	notice *SidecarMailNotice
	// of the Trash folder, nil in any other
	trash *sidecarDeskTrash

	today sidecarMailToday
}

// A list of mail. Its methods return at once and are safe for concurrent use.
type SidecarMailListViewController struct {
	*sidecarView[sidecarMailListState]
	source   sidecarMailListSource
	desk     *sidecarMailDesk
	settings *sidecarMailListSettings

	// the view's goroutine's own
	list  *sidecarList[sidecarMailListState, SidecarMailRow]
	pages *sidecarMailPages
	// the desk's inbox revision the list was last read at
	readRevision int64
	// the changes seen, by number: the row as it was, nil where this list did not
	// hold it
	changes   map[int64]*sidecarMailListChange
	dayAsks   sidecarViewAsks
	trashAsks sidecarViewAsks
}

// A change as this list took it.
type sidecarMailListChange struct {
	row   *SidecarMailRow
	ended bool
}

func newSidecarMailListViewController(
	ctx context.Context,
	source sidecarMailListSource,
	desk *sidecarMailDesk,
	settings *sidecarMailListSettings,
) *SidecarMailListViewController {
	self := &SidecarMailListViewController{
		source:   source,
		desk:     desk,
		settings: settings,
		changes:  map[int64]*sidecarMailListChange{},
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailListState{
		scope: sidecarMailScope{folder: SidecarMailFolderInbox},
	}, sidecarViewHooks[sidecarMailListState]{
		member: desk.source,
		left: func(state *sidecarMailListState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		forget: func(state *sidecarMailListState) {
			if state.scope.group() || state.read.hidden != "" {
				// a group's inbox proves itself each time it opens
				state.rows = sidecarWindow[SidecarMailRow]{}
				state.read.answered = false
			}
		},
	})
	return self
}

func (self *SidecarMailListViewController) AddListener(listener SidecarMailListListener) Sub {
	return self.listen(listener.MailListChanged)
}

// The whole list as it is now.
func (self *SidecarMailListViewController) GetSnapshot() *SidecarMailListSnapshot {
	return self.GetSnapshotSince(0)
}

// The list as it is now, its rows as what changed since the version the app
// holds; 0 for none.
func (self *SidecarMailListViewController) GetSnapshotSince(version int64) *SidecarMailListSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := now.snapshot()
	snapshot.Version = nowVersion
	var heldRows *sidecarWindow[SidecarMailRow]
	if held != nil {
		heldRows = &held.rows
	}
	snapshot.List = sidecarListWindowOf(&now.rows, heldRows, func(row *SidecarMailRow) {
		snapshot.Rows.Add(row)
	})
	return snapshot
}

// Shows every inbox and group together.
func (self *SidecarMailListViewController) ShowAllInboxes() {
	self.show(SidecarMailListAll, sidecarMailScope{})
}

// Shows one inbox of the person's.
func (self *SidecarMailListViewController) ShowInbox(address string) {
	self.show(SidecarMailListInbox, sidecarMailScope{address: address})
}

// Shows a group's inbox: the group whose mail is in repoId, and no other that
// takes its address after it.
func (self *SidecarMailListViewController) ShowGroup(address string, repoId string) {
	repoId = idTextOf(repoId)
	if repoId == "" {
		// a group with no repo named proves nothing, and is never read by address
		repoId = SidecarMailErrorGroup
	}
	self.show(SidecarMailListGroup, sidecarMailScope{address: address, repoId: repoId})
}

// Shows a category's mail, at its address now and at each it had, by any of its
// labels.
func (self *SidecarMailListViewController) ShowCategory(label string) {
	self.show(SidecarMailListCategory, sidecarMailScope{category: label})
}

func (self *SidecarMailListViewController) show(place string, scope sidecarMailScope) {
	scope.folder = SidecarMailFolderInbox
	self.do(func() {
		state := self.current()
		if state.place != place || state.scope != scope {
			self.open(place, scope)
		}
	})
}

// Shows a folder of the list. The one that shows goes back to its newest mail.
func (self *SidecarMailListViewController) ShowFolder(folder string) {
	self.do(func() {
		state := self.current()
		if state.place == SidecarMailListNone || !sidecarMailFolderKnown(folder) {
			return
		}
		if state.scope.folder == folder {
			self.goToNewest()
			return
		}
		scope := state.scope
		scope.folder = folder
		self.open(state.place, scope)
	})
}

// Narrows All inboxes, or a category that was rotated, to one of its chips'
// addresses, or to every one with "".
func (self *SidecarMailListViewController) Narrow(address string) {
	self.do(func() {
		state := self.current()
		if state.place != SidecarMailListAll && state.place != SidecarMailListCategory {
			return
		}
		if state.scope.address == address {
			self.goToNewest()
			return
		}
		offered := address == "" || slices.ContainsFunc(state.chips(), func(chip *SidecarMailChip) bool {
			return chip.Address == address
		})
		if offered {
			scope := state.scope
			scope.address = address
			self.open(state.place, scope)
		}
	})
}

// The person's time zone, by its IANA name and its offset from UTC now, which
// counts where the name is not known. Set it before Start, and as it changes.
func (self *SidecarMailListViewController) SetTimeZone(name string, offsetSeconds int) {
	zone := sidecarZoneOf(name, offsetSeconds)
	self.do(func() {
		self.change(func(state *sidecarMailListState) {
			state.today.zone = zone
		})
		self.followDay()
	})
}

// Whether the person is at the list's newest mail, as the list's scrolling says.
func (self *SidecarMailListViewController) SetAtNewest(atNewest bool) {
	self.doList(func() {
		self.list.setAtNewest(atNewest)
	})
}

func (self *SidecarMailListViewController) GoToNewest() {
	self.doList(self.goToNewest)
}

func (self *SidecarMailListViewController) goToNewest() {
	if self.list == nil {
		return
	}
	if self.current().rows.hasNewer {
		self.list.openNewest()
	} else {
		self.list.setAtNewest(true)
	}
}

func (self *SidecarMailListViewController) LoadOlder() {
	self.doList(func() {
		if !self.current().note.paused {
			self.list.loadOlder()
		}
	})
}

func (self *SidecarMailListViewController) LoadNewer() {
	self.doList(func() {
		self.list.loadNewer()
	})
}

// Looks further back, where nothing was found in the last pages read.
func (self *SidecarMailListViewController) LookFurther() {
	self.doList(func() {
		state := self.current()
		if !state.note.paused {
			return
		}
		self.change(func(state *sidecarMailListState) {
			state.note.paused = false
		})
		if len(state.rows.rows) == 0 {
			self.pages.goOnward()
			self.list.openNewest()
		} else {
			self.list.loadOlder()
		}
	})
}

// Reads the list again, and what it is called, for the person's Retry or pull.
func (self *SidecarMailListViewController) Refresh() {
	self.doList(func() {
		self.desk.retry()
		if self.current().read.hidden != "" {
			self.open(self.current().place, self.current().scope)
		} else {
			self.list.refresh(true)
			self.readTrash()
		}
	})
}

// Changes a message of the list: a SidecarMailChange* value. It shows as done at
// once, and the notice says what became of it where the person is to know.
func (self *SidecarMailListViewController) Change(change string, key string) {
	self.doList(func() {
		if row := self.list.row(key); row != nil {
			self.desk.flag(change, row.mail)
		}
	})
}

// Undo, on the notice with number.
func (self *SidecarMailListViewController) Undo(number int64) {
	self.desk.undo(number)
}

// The notice with number was seen.
func (self *SidecarMailListViewController) DismissNotice(number int64) {
	self.desk.dismiss(number)
}

// The message beside one of the window's, the older one or the newer; "" for
// none.
func (self *SidecarMailListViewController) NeighborKey(key string, older bool) string {
	rows := self.current().rows.rows
	i := sidecarRowIndex(rows, key)
	if i < 0 {
		return ""
	}
	if older {
		i += 1
	} else {
		i -= 1
	}
	if i < 0 || len(rows) <= i {
		return ""
	}
	return rows[i].Key
}

// Queues what needs a list to be shown.
func (self *SidecarMailListViewController) doList(action func()) {
	self.do(func() {
		if self.list != nil {
			action()
		}
	})
}

func (self *SidecarMailListViewController) start() {
	self.followDay()
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	state := self.current()
	switch {
	case self.list == nil:
	case state.scope.group():
		self.open(state.place, state.scope)
	case state.read.failed:
		self.list.refresh(false)
	}
	self.readTrash()
	self.followDesk()
}

// Another list, or a group's again: nothing of the one before shows in it.
func (self *SidecarMailListViewController) open(place string, scope sidecarMailScope) {
	if self.list != nil {
		self.list.asks.drop()
	}
	// asked again as the list is read; until then Trash's answer isn't this one's
	self.trashAsks.drop()
	self.change(func(state *sidecarMailListState) {
		state.place = place
		state.scope = scope
		state.read = sidecarRead{}
		state.rows = sidecarWindow[SidecarMailRow]{}
		state.note = sidecarMailPagesNote{}
		state.trash = nil
	})
	self.pages = newSidecarMailPages(self.source, self.settings.Pages, scope, func() []*SidecarMailRow {
		return self.current().rows.rows
	}, self.desk.current)
	versionCount := int64(0)
	if self.list != nil {
		// a row of both lists is not the same row: each version is given once
		versionCount = self.list.rowVersion
	}
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarMailListState, SidecarMailRow]{
		source:   self.pages,
		settings: self.settings.List,
		windowOf: func(state *sidecarMailListState) *sidecarWindow[SidecarMailRow] { return &state.rows },
		readOf:   func(state *sidecarMailListState) *sidecarRead { return &state.read },
		compare: func(a *SidecarMailRow, b *SidecarMailRow) int {
			return cmp.Compare(a.TimeMillis, b.TimeMillis)
		},
		newestFirst: true,
		setFacts: func(state *sidecarMailListState, facts any) {
			page := facts.(*sidecarMailPageFacts)
			page.rename(state.scope, state.book)
			state.note = page.note
		},
	})
	self.list.rowVersion = versionCount
	clear(self.changes)
	for _, change := range self.desk.current().changes {
		// the pages show these
		self.changes[change.number] = &sidecarMailListChange{ended: change.ended}
	}
	self.readRevision = 0
	self.readIfChanged()
}

// Asks whether Trash is emptied, where it shows. An answer that does not come
// leaves what it said last.
func (self *SidecarMailListViewController) readTrash() {
	if self.current().scope.folder != SidecarMailFolderTrash {
		self.trashAsks.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.trashAsks, self.source.readStatus, func(status *sidecarDeskStatus, err error) {
		if err != nil || status == nil {
			return
		}
		self.change(func(state *sidecarMailListState) {
			state.trash = status.trash
		})
	})
}

// Reads the list where the mail changed since it was read. The desk's revision
// is 0 until it is heard, and rises as it is heard again.
func (self *SidecarMailListViewController) readIfChanged() {
	revision := self.desk.current().inboxRevision
	if self.list == nil || revision == self.readRevision {
		return
	}
	self.readRevision = revision
	self.list.open()
	self.readTrash()
}

// Takes what the desk says now.
func (self *SidecarMailListViewController) followDesk() {
	desk := self.desk.current()
	before := self.current()
	self.change(func(state *sidecarMailListState) {
		state.book = desk.book
		state.unread = desk.unread
		state.notice = desk.notice
	})
	if self.list == nil {
		return
	}
	if desk.book != before.book && desk.book != nil {
		if self.followBook(desk.book) {
			return
		}
	}
	for _, change := range desk.changes {
		self.followChange(change)
	}
	for number := range self.changes {
		if !slices.ContainsFunc(desk.changes, func(change *sidecarMailChange) bool { return change.number == number }) {
			delete(self.changes, number)
		}
	}
	self.readIfChanged()
}

// Takes another book: whether another list opened for it.
func (self *SidecarMailListViewController) followBook(book *sidecarDeskBook) bool {
	state := self.current()
	switch {
	case state.scope.group() && state.scope.groupStands(book) == (state.read.hidden != ""):
		// the group is gone or was replaced, or is there after all
		self.open(state.place, state.scope)
		return true
	case (state.place == SidecarMailListAll || state.place == SidecarMailListCategory) && state.scope.address != "" &&
		!slices.ContainsFunc(state.chips(), func(chip *SidecarMailChip) bool { return chip.Address == state.scope.address }):
		// an address that is gone narrows nothing
		scope := state.scope
		scope.address = ""
		self.open(state.place, scope)
		return true
	}
	// inboxes may be called something else now
	renamed := []*SidecarMailRow{}
	for _, row := range state.rows.rows {
		if name := state.scope.inboxNameOf(row.mail, book); name != row.InboxName {
			renamed = append(renamed, sidecarMailRowOf(row.mail, state.scope, book))
		}
	}
	if 0 < len(renamed) {
		self.list.put(renamed...)
	}
	return false
}

// Takes a change the person made, as it begins and as it ends.
func (self *SidecarMailListViewController) followChange(change *sidecarMailChange) {
	taken := self.changes[change.number]
	switch {
	case taken == nil:
		taken = &sidecarMailListChange{ended: change.ended}
		self.changes[change.number] = taken
		if !change.failed {
			taken.row = self.list.row(change.mail.id)
			self.showChange(taken.row, change)
		}
	case change.ended && !taken.ended:
		taken.ended = true
		if change.failed && taken.row != nil {
			self.showUnchanged(taken.row, change)
		}
	}
}

// Shows a change as done, on the row the list holds, nil for none.
func (self *SidecarMailListViewController) showChange(row *SidecarMailRow, change *sidecarMailChange) {
	state := self.current()
	if row == nil {
		if self.list.loading() == sidecarListLoadNone {
			return
		}
		if change.flags.moves() && !change.mail.applied(change.flags).inFolder(state.scope.folder) {
			// a page that was read before it may bring the message
			self.list.remove(change.mail.id)
		} else {
			self.list.refresh(false)
		}
		return
	}
	mail := row.mail.applied(change.flags)
	if change.flags.moves() && !mail.inFolder(state.scope.folder) {
		self.list.remove(row.Key)
	} else {
		self.list.put(sidecarMailRowOf(mail, state.scope, state.book))
	}
}

// Shows a message as it was before a change that did not happen, with the ones
// made of it after.
func (self *SidecarMailListViewController) showUnchanged(row *SidecarMailRow, change *sidecarMailChange) {
	state := self.current()
	mail := row.mail
	for _, other := range self.desk.current().changes {
		if change.number < other.number && other.mail.id == mail.id && !other.failed {
			mail = mail.applied(other.flags)
		}
	}
	if mail.inFolder(state.scope.folder) || mail == row.mail {
		self.list.put(sidecarMailRowOf(mail, state.scope, state.book))
	}
	// where it stood may be outside the window now
	self.list.refresh(false)
}

// Groups the rows from today, and again as the next day begins.
func (self *SidecarMailListViewController) followDay() {
	sidecarMailFollowDay(self.sidecarView, &self.dayAsks, func(state *sidecarMailListState) *sidecarMailToday { return &state.today })
}

// The person's clock, and when their day began that rows are grouped from.
type sidecarMailToday struct {
	zone        sidecarZone
	startMillis int64
}

// The day of a moment, as a row is grouped by it: a SidecarDay* value or a month.
func (self *sidecarMailToday) day(millis int64) string {
	return self.zone.day(millis, self.startMillis)
}

// Sets the day it is, and again as the next one begins.
func sidecarMailFollowDay[S any](view *sidecarView[S], asks *sidecarViewAsks, todayOf func(state *S) *sidecarMailToday) {
	nowMillis := time.Now().UnixMilli()
	wait := time.Duration(0)
	view.change(func(state *S) {
		today := todayOf(state)
		today.startMillis = sidecarStartOfDay(today.zone.at(nowMillis), 0).UnixMilli()
		wait = today.zone.untilNextDay(nowMillis)
	})
	sidecarViewAsk(view, asks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, wait)
	}, func(passed bool, err error) {
		if err == nil {
			sidecarMailFollowDay(view, asks, todayOf)
		}
	})
}

// The inbox a message landed in as it is called, "" where the list is of one.
func (self sidecarMailScope) inboxNameOf(mail *sidecarDeskMail, book *sidecarDeskBook) string {
	if self.address != "" {
		return ""
	}
	if self.category != "" {
		category := book.category(self.category)
		if category == nil || len(category.history) < 2 {
			return ""
		}
	}
	return book.inboxName(mail.address)
}

func sidecarMailRowOf(mail *sidecarDeskMail, scope sidecarMailScope, book *sidecarDeskBook) *SidecarMailRow {
	sender := sidecarDeskSenderOf(mail.from)
	row := &SidecarMailRow{
		Key:             mail.id,
		SenderName:      sender.name,
		SenderAddress:   sender.address,
		SenderInitial:   sender.initial,
		SenderColor:     sender.color,
		Subject:         sidecarMailLine(mail.subject),
		Snippet:         sidecarMailLine(mail.snippet),
		TimeMillis:      mail.timeMillis,
		Unread:          !mail.seen,
		Flagged:         mail.flagged,
		AttachmentCount: mail.attachmentCount,
		InboxName:       scope.inboxNameOf(mail, book),
		Label:           sidecarMailLabelOf(mail.tlsLabel),
		Code:            mail.code,
		CodeText:        sidecarMailCodeText(mail.code),

		UnsubscribedRuleId: mail.unsubscribedRuleId,
		SpamPercent:        -1,
		mail:               mail,
	}
	if row.Label != SidecarMailLabelOpportunistic {
		// the exception stands out alone: the message itself says the others (B3)
		row.Label = ""
	}
	if scope.folder == SidecarMailFolderSpam {
		row.SpamReason = mail.spamReason
		row.SpamPercent = mail.spamPercent()
		row.SpamModelName, row.SpamReported = mail.spamModel, mail.spamReported
		row.CanNotSpam = mail.spam && mail.verdict != sidecarDeskVerdictSpam
	}
	return row
}

// A message that waits to be let in: who sent it, its subject and its time, with
// no text and no code, whatever a page said of it.
func sidecarMailWaitingRowOf(mail *sidecarDeskMail, scope sidecarMailScope, book *sidecarDeskBook) *SidecarMailRow {
	row := sidecarMailRowOf(mail, scope, book)
	row.Snippet, row.Code, row.CodeText = "", "", ""
	row.CanNotSpam = false
	return row
}

// A receiver's label as an app knows it, "" for none and for one it does not.
func sidecarMailLabelOf(tlsLabel string) string {
	switch tlsLabel {
	case "validated":
		return SidecarMailLabelValidated
	case "opportunistic":
		return SidecarMailLabelOpportunistic
	case "member-signed":
		return SidecarMailLabelMember
	}
	return ""
}

// The addresses the list can be narrowed to, none while there is only one, which
// is the whole list: All inboxes' in the home's order, and a category's with its
// current one first and then the last before it (B14).
func (self *sidecarMailListState) chips() []*SidecarMailChip {
	if self.place == SidecarMailListCategory {
		category := self.book.category(self.scope.category)
		if category == nil || len(category.history) < 2 {
			return nil
		}
		chips := []*SidecarMailChip{}
		for _, address := range category.addressList() {
			name := address.Label
			if name == "" {
				name = self.book.inboxName(address.Address)
			}
			chips = append(chips, &SidecarMailChip{Address: address.Address, Name: name})
		}
		return chips
	}
	if self.book == nil || self.place != SidecarMailListAll || self.book.notMine() != "" {
		return nil
	}
	chips := self.book.allInboxesChips(self.unread)
	if len(chips) < 2 {
		return nil
	}
	return chips
}

// Every address whose mail All inboxes shows.
func (self *sidecarDeskBook) allInboxesChips(unread *sidecarDeskUnread) []*SidecarMailChip {
	chips := []*SidecarMailChip{}
	add := func(address string) {
		if self.inAllInboxes(address) && !slices.ContainsFunc(chips, func(chip *SidecarMailChip) bool {
			return strings.EqualFold(chip.Address, address)
		}) {
			chips = append(chips, &SidecarMailChip{Address: address, Name: self.inboxName(address)})
		}
	}
	for _, inbox := range self.inboxes(unread) {
		add(inbox.address)
	}
	if !self.misses(sidecarDeskPartGroups) {
		for _, group := range self.ownGroups() {
			add(group.address)
		}
	}
	return chips
}

// The snapshot but for its version and its rows.
func (self *sidecarMailListState) snapshot() *SidecarMailListSnapshot {
	snapshot := &SidecarMailListSnapshot{
		Place:      self.place,
		Address:    self.scope.address,
		Category:   self.scope.category,
		Receives:   true,
		Folder:     self.scope.folder,
		Chips:      NewSidecarMailChipList(),
		Read:       self.read.snapshot(),
		Rows:       NewSidecarMailRowList(),
		Days:       NewSidecarMailDayList(),
		Paused:     self.note.paused,
		Unreadable: self.note.unreadable,
		Notice:     self.notice,

		Waiting:     NewSidecarMailRowList(),
		WaitingMore: self.note.waitingMore,
	}
	for _, mail := range self.note.waiting {
		// one that was let in since is a row already
		if sidecarRowIndex(self.rows.rows, mail.id) < 0 {
			snapshot.Waiting.Add(sidecarMailWaitingRowOf(mail, self.scope, self.book))
		}
	}
	for _, chip := range self.chips() {
		snapshot.Chips.Add(chip)
	}
	if self.trash != nil {
		snapshot.Trash = &SidecarMailTrash{State: self.trash.left, SinceMillis: self.trash.sinceMillis, UnerasedCount: self.trash.unerasedCount}
		if self.book != nil && self.book.place != nil && self.book.place.mode == sidecarDeskPlacePaired {
			snapshot.Trash.Elsewhere, snapshot.Trash.DeviceName = true, sidecarMailLine(self.book.place.receiver)
		}
	}
	if self.book != nil {
		snapshot.Receiver = self.book.place.receiverOf(snapshot.Read)
	}
	switch self.place {
	case SidecarMailListAll:
		snapshot.Address = ""
		snapshot.Chip = self.scope.address
		if snapshot.Chip == "" {
			snapshot.Unread = self.unread.ofInboxes()
		} else {
			snapshot.Unread = self.unread.ofAddress(snapshot.Chip)
		}
	case SidecarMailListInbox:
		snapshot.Name = self.book.inboxName(self.scope.address)
		snapshot.Unread = self.unread.ofAddress(self.scope.address)
		if self.book != nil && self.book.notMine() == "" {
			for _, inbox := range self.book.inboxes(self.unread) {
				if strings.EqualFold(inbox.address, self.scope.address) {
					snapshot.InboxKind = inbox.kind
					snapshot.Receives = inbox.known
				}
			}
		}
	case SidecarMailListGroup:
		snapshot.Name = self.book.inboxName(self.scope.address)
		snapshot.InboxKind = SidecarMailInboxGroup
		if group := self.book.group(self.scope.address); group != nil {
			snapshot.Receives = group.known
		}
	case SidecarMailListCategory:
		snapshot.Name = self.scope.category
		if category := self.book.category(self.scope.category); category != nil {
			snapshot.Category = category.label
			snapshot.Name = category.name()
			snapshot.Receives = category.state == sidecarDeskCategoryLive
		}
		snapshot.Address = ""
		snapshot.Chip = self.scope.address
		if snapshot.Chip == "" {
			snapshot.Unread = self.unread.ofCategory(snapshot.Category)
		}
	}
	if self.scope.folder != SidecarMailFolderInbox {
		// the counts are the Inbox folder's
		snapshot.Unread = nil
	}
	snapshot.CanManage = self.canManage()
	snapshot.CanEditInbox = self.canEditInbox()
	for _, row := range self.rows.rows {
		snapshot.Days.count(self.today.day(row.TimeMillis))
	}
	return snapshot
}

// Another row in the rows' order, of a day.
func (self *SidecarMailDayList) count(day string) {
	if count := self.Len(); 0 < count && self.Get(count-1).Day == day {
		self.Get(count - 1).Count += 1
		return
	}
	self.Add(&SidecarMailDay{Day: day, Count: 1})
}

// Whether the inbox's tools and settings are the person's to open, by the book
// read last. Their own screen asks again.
func (self *sidecarMailListState) canManage() bool {
	if self.book == nil || self.book.noTools || self.read.hidden != "" || !self.read.answered || self.book.misses(sidecarDeskPartPeople) {
		return false
	}
	var me *sidecarDeskPerson
	for _, person := range self.book.people {
		if person.me {
			if me != nil {
				return false
			}
			me = person
		}
	}
	if me == nil {
		return false
	}
	switch self.place {
	case SidecarMailListInbox:
		if self.book.misses(sidecarDeskPartAddresses) {
			return false
		}
		return slices.ContainsFunc(self.book.addresses, func(address *sidecarDeskAddress) bool {
			return strings.EqualFold(address.address, self.scope.address) &&
				(address.mine || address.kind == sidecarDeskKindAdmin && me.administers())
		})
	case SidecarMailListGroup:
		return self.scope.groupStands(self.book) && slices.ContainsFunc(self.book.ownGroups(), func(group *sidecarDeskGroup) bool {
			return strings.EqualFold(group.repoId, self.scope.repoId)
		})
	}
	return false
}

// Whether the inbox's name and place in All inboxes are the person's to change, by
// the book read last.
func (self *sidecarMailListState) canEditInbox() bool {
	if self.book == nil || self.read.hidden != "" || !self.read.answered || self.book.inboxesMissing() != "" {
		return false
	}
	switch self.place {
	case SidecarMailListInbox:
		return self.book.ownInbox(self.scope.address) != nil
	case SidecarMailListGroup:
		return self.scope.groupStands(self.book) && self.book.ownInbox(self.scope.address) != nil
	}
	return false
}

// The line that says whose device the mail is on, nil where it is this one's. read
// is the line that stands with it, nil for none: where that one is dated, this one
// is not, so a page over mail kept from before says once when it is from.
func (self *sidecarDeskPlace) receiverOf(read *SidecarReadState) *SidecarMailReceiver {
	if self == nil || self.mode != sidecarDeskPlacePaired && self.mode != sidecarDeskPlaceElsewhere {
		return nil
	}
	offlineSinceMillis := self.offlineSinceMillis
	if read != nil && read.Stale != SidecarStaleNone && read.UpdatedAtMillis != 0 {
		offlineSinceMillis = 0
	}
	return &SidecarMailReceiver{
		Mode:               self.mode,
		Name:               sidecarMailLine(self.receiver),
		ClientId:           self.receiverClientId,
		Online:             self.receiverOnline,
		OfflineSinceMillis: offlineSinceMillis,
		CanPair:            slices.Contains(self.offers, "pair"),
		CanStoreIndexer:    slices.Contains(self.offers, "store_indexer"),
	}
}
