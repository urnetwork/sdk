//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_disclosures_view_controller.go -- Settings > Disclosures: what each
// service could expose, as the policy says it, and where its acknowledgment
// stands. First the person's own, then the network's, which an Owner or Admin
// gives for its tagged and cloud devices. A person who may not give the
// network's sees no network group (NetworkRead is not_allowed).
//
// An acknowledgment names the exact text that was shown whole. When the policy
// changes that text under an open disclosure, the new text shows, DetailVersion
// rises, and a tap meant for the old one does nothing. An acknowledgment whose
// answer was lost is not sent again: the disclosures are read again.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarDisclosuresViewListener interface {
	DisclosuresViewChanged()
}

// Whose acknowledgment a row shows (SidecarDisclosureRow.GroupId).
const (
	SidecarDisclosureGroupPerson  = "person"
	SidecarDisclosureGroupNetwork = "network"
)

// Where an acknowledgment stands (SidecarDisclosureRow.StandingId).
const (
	// the service asks nothing before use
	SidecarDisclosureAsksNothing = "asks_nothing"
	// the text as it is now is acknowledged
	SidecarDisclosureAcknowledged = "acknowledged"
	// an earlier text is, which counts until its grace ends
	SidecarDisclosureEarlier = "earlier"
	SidecarDisclosureNeeded  = "needed"
	// this device could not read whether it is
	SidecarDisclosureUnknown = "unknown"
)

// How the last acknowledgment went, where that is not to be seen in the row
// (SidecarDisclosuresSnapshot.NoticeId).
const (
	SidecarDisclosuresNoticeNone = ""
	// the text changed: read it again
	SidecarDisclosuresNoticeChanged = "changed"
	// it was refused: this device or person may not give it
	SidecarDisclosuresNoticeRefused = "refused"
	// it may have been saved: what is shown once read again says
	SidecarDisclosuresNoticeCheck = "check"
)

// One disclosure of one group. Immutable.
type SidecarDisclosureRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarDisclosureGroup* value
	GroupId      string `json:"group_id"`
	DisclosureId string `json:"disclosure_id"`
	// the provider's label in words, "" where it has none
	LabelText string `json:"label_text"`
	Summary   string `json:"summary"`
	// a SidecarDisclosure* standing
	StandingId string `json:"standing_id"`
	// it changed since the person last opened it whole
	Changed bool `json:"changed"`

	place int
}

type SidecarDisclosureRowList struct {
	exportedList[*SidecarDisclosureRow]
}

func NewSidecarDisclosureRowList() *SidecarDisclosureRowList {
	return &SidecarDisclosureRowList{
		exportedList: *newExportedList[*SidecarDisclosureRow](),
	}
}

// See sidecarListRow.
func (self *SidecarDisclosureRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarDisclosureRow) rowVersion() *int64 {
	return &self.Version
}

// The policy's order, the first above.
func compareSidecarDisclosureRows(a *SidecarDisclosureRow, b *SidecarDisclosureRow) int {
	return cmp.Compare(b.place, a.place)
}

// The disclosure that is open, whole.
type SidecarDisclosureDetail struct {
	// Acknowledge names it. It rises when the words change
	Version int64  `json:"version"`
	Key     string `json:"key"`
	GroupId string `json:"group_id"`
	// a SidecarDisclosure* standing
	StandingId     string                 `json:"standing_id"`
	Text           *SidecarDisclosureText `json:"text"`
	CanAcknowledge bool                   `json:"can_acknowledge"`
	Acknowledging  bool                   `json:"acknowledging"`
	// it waits for an acknowledgment that this device cannot give: another device of the person's does, in an app
	AcknowledgeElsewhere bool `json:"acknowledge_elsewhere"`
	// the network's: when it was given and on which device, 0 and "" when not
	// known
	AcknowledgedAtMillis   int64  `json:"acknowledged_at_millis"`
	AcknowledgedDeviceName string `json:"acknowledged_device_name"`
}

// The page as it is now.
type SidecarDisclosuresSnapshot struct {
	Version int64 `json:"version"`
	// the person's disclosures
	Read *SidecarReadState `json:"read"`
	// the network's: not_allowed for a person who may not give them
	NetworkRead *SidecarReadState  `json:"network_read"`
	List        *SidecarListWindow `json:"list"`
	// the person's, then the network's
	Rows *SidecarDisclosureRowList `json:"rows"`
	// nil for none
	Detail *SidecarDisclosureDetail `json:"detail"`
	// a SidecarDisclosuresNotice* value
	NoticeId string `json:"notice_id"`
}

// One disclosure as the source gives it. Immutable once it is in the state.
type sidecarDisclosureItem struct {
	// a SidecarDisclosureGroup* value
	groupId        string
	text           *SidecarDisclosureText
	standingId     string
	ackAtMillis    int64
	ackDeviceName  string
	canAcknowledge bool
	// see AcknowledgeElsewhere
	ackElsewhere bool
}

func (self *sidecarDisclosureItem) key() string {
	return self.groupId + "/" + self.text.Id
}

// A group's disclosures as they were read at once, with what the source acts on
// them by. Immutable.
type sidecarDisclosureRead struct {
	items []*sidecarDisclosureItem
	proof any
}

// Both groups. Immutable.
type sidecarDisclosureReads struct {
	person *sidecarDisclosureRead
	// nil when there is none to show: networkErr says why
	network    *sidecarDisclosureRead
	networkErr error
}

// The read of a group.
func (self *sidecarDisclosureReads) of(groupId string) *sidecarDisclosureRead {
	if groupId == SidecarDisclosureGroupNetwork {
		return self.network
	}
	return self.person
}

// The person's disclosures, then the network's.
func (self *sidecarDisclosureReads) items() []*sidecarDisclosureItem {
	items := slices.Clone(self.person.items)
	if self.network != nil {
		items = append(items, self.network.items...)
	}
	return items
}

// The disclosure of key, nil for none.
func sidecarDisclosureItemOf(items []*sidecarDisclosureItem, key string) *sidecarDisclosureItem {
	i := slices.IndexFunc(items, func(item *sidecarDisclosureItem) bool { return item.key() == key })
	if i < 0 {
		return nil
	}
	return items[i]
}

func sidecarDisclosureRowsOf(items []*sidecarDisclosureItem) []*SidecarDisclosureRow {
	rows := make([]*SidecarDisclosureRow, 0, len(items))
	for i, item := range items {
		rows = append(rows, &SidecarDisclosureRow{
			Key:          item.key(),
			GroupId:      item.groupId,
			DisclosureId: item.text.Id,
			LabelText:    item.text.LabelText,
			Summary:      item.text.Summary,
			StandingId:   item.standingId,
			Changed:      item.text.Changed,
			place:        i,
		})
	}
	return rows
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarDisclosuresViewSource interface {
	// calls changed when the disclosures may have, until ctx ends
	follow(ctx context.Context, changed func())
	// the disclosures of a SidecarDisclosureGroup*
	read(ctx context.Context, groupId string) (*sidecarDisclosureRead, error)
	// the person opened the text of their own whole
	opened(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error
	// the person acknowledges the text, for the read's group. An error with the
	// id of a notice was refused; any other can follow one that was saved
	acknowledge(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error
}

// The disclosures as their list's source, both groups in one read. Safe for
// concurrent use.
type sidecarDisclosurePages struct {
	source sidecarDisclosuresViewSource

	stateLock sync.Mutex
	reads     *sidecarDisclosureReads
}

func (self *sidecarDisclosurePages) keep(reads *sidecarDisclosureReads) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reads = reads
}

func (self *sidecarDisclosurePages) kept() *sidecarDisclosureReads {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.reads
}

// See sidecarListSource. The page's facts are both groups' reads.
func (self *sidecarDisclosurePages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarDisclosureRow]) (*sidecarPage[SidecarDisclosureRow], error) {
	reads := self.kept()
	if request.from == nil || request.inclusive || reads == nil {
		person, err := self.source.read(ctx, SidecarDisclosureGroupPerson)
		if err != nil {
			return nil, err
		}
		now := &sidecarDisclosureReads{person: person}
		now.network, now.networkErr = self.source.read(ctx, SidecarDisclosureGroupNetwork)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var readError *sidecarReadError
		if now.networkErr != nil && reads != nil && !(errors.As(now.networkErr, &readError) && readError.state != "") {
			// the read before stays shown, as old
			now.network = reads.network
		}
		reads = now
		self.keep(reads)
	}
	page := sidecarPageOf(sidecarDisclosureRowsOf(reads.items()), request, compareSidecarDisclosureRows)
	page.facts = reads
	return page, nil
}

type sidecarDisclosuresViewState struct {
	read        sidecarRead
	networkRead sidecarRead
	window      sidecarWindow[SidecarDisclosureRow]
	// every disclosure that was read, as the rows are in order
	items []*sidecarDisclosureItem

	// the disclosure that is open, nil for none, and which showing of its words
	opened        *sidecarDisclosureItem
	openedVersion int64
	// the one whose acknowledgment is out, "" for none
	acknowledgingKey string
	noticeId         string
}

// Shows item, the open disclosure as it is read now, and says when its words
// are others than those shown, or gone.
func (self *sidecarDisclosuresViewState) follow(item *sidecarDisclosureItem) {
	if item == nil {
		self.opened = nil
		self.noticeId = SidecarDisclosuresNoticeChanged
		return
	}
	if !self.opened.text.sameText(item.text) {
		self.openedVersion += 1
		self.noticeId = SidecarDisclosuresNoticeChanged
	}
	self.opened = item
	if self.noticeId == SidecarDisclosuresNoticeCheck && item.standingId == SidecarDisclosureAcknowledged {
		// it was saved
		self.noticeId = SidecarDisclosuresNoticeNone
	}
}

type SidecarDisclosuresViewController struct {
	*sidecarView[sidecarDisclosuresViewState]
	source sidecarDisclosuresViewSource

	// the goroutine's own
	pages *sidecarDisclosurePages
	// the reads the state shows the disclosures of
	reads *sidecarDisclosureReads
	list  *sidecarList[sidecarDisclosuresViewState, SidecarDisclosureRow]
	opens sidecarViewSends
	acks  sidecarViewSends
	// the key of the disclosure that a screen named before it was read, "" for none: it opens once it is, unless the
	// person opened another or closed it first
	wantedKey string
}

func newSidecarDisclosuresViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarDisclosuresViewSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarDisclosuresViewController {
	self := &SidecarDisclosuresViewController{
		source: source,
		pages:  &sidecarDisclosurePages{source: source},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarDisclosuresViewState{}, sidecarViewHooks[sidecarDisclosuresViewState]{
		member: member,
		left: func(state *sidecarDisclosuresViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.networkRead.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop:  func() { self.pages.keep(nil) },
		forget: func(state *sidecarDisclosuresViewState) {
			if state.read.hidden != "" {
				state.items = nil
				state.opened = nil
			}
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarDisclosuresViewState, SidecarDisclosureRow]{
		source:      self.pages,
		settings:    listSettings,
		windowOf:    func(state *sidecarDisclosuresViewState) *sidecarWindow[SidecarDisclosureRow] { return &state.window },
		readOf:      func(state *sidecarDisclosuresViewState) *sidecarRead { return &state.read },
		compare:     compareSidecarDisclosureRows,
		newestFirst: true,
		setFacts: func(state *sidecarDisclosuresViewState, facts any) {
			reads := facts.(*sidecarDisclosureReads)
			if reads == self.reads {
				// another page of the read that is shown
				return
			}
			self.reads = reads
			heldItems := state.items
			state.items = reads.items()
			for _, item := range state.items {
				if held := sidecarDisclosureItemOf(heldItems, item.key()); held == nil {
					item.text = item.text.following(nil)
				} else if held != item {
					item.text = item.text.following(held.text)
				}
			}
			if self.reads.networkErr != nil {
				state.networkRead.fail(self.reads.networkErr, time.Time{})
			} else {
				state.networkRead.answer(len(self.reads.network.items) == 0)
			}
			if state.opened != nil {
				state.follow(sidecarDisclosureItemOf(state.items, state.opened.key()))
			}
		},
		answeredRows: func() {
			if self.wantedKey != "" {
				self.open(self.wantedKey)
			}
		},
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarDisclosuresViewController) AddListener(listener SidecarDisclosuresViewListener) Sub {
	return self.listen(listener.DisclosuresViewChanged)
}

func (self *SidecarDisclosuresViewController) start() {
	self.pages.keep(self.reads)
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.do(func() { self.list.refresh(false) })
	})
	self.list.open()
}

// Reads the disclosures again: the person's Retry or pull.
func (self *SidecarDisclosuresViewController) Refresh() {
	self.do(func() { self.list.refresh(true) })
}

func (self *SidecarDisclosuresViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarDisclosuresViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Opens the disclosure of key whole. That the person opened their own ends its
// changed mark.
func (self *SidecarDisclosuresViewController) Open(key string) {
	self.do(func() { self.open(key) })
}

func (self *SidecarDisclosuresViewController) open(key string) {
	item := sidecarDisclosureItemOf(self.current().items, key)
	if item == nil {
		return
	}
	self.wantedKey = ""
	self.change(func(state *sidecarDisclosuresViewState) {
		state.noticeId = SidecarDisclosuresNoticeNone
		state.opened = item
		state.openedVersion += 1
	})
	if item.groupId != SidecarDisclosureGroupPerson || !item.text.Changed {
		return
	}
	read := self.reads.person
	sidecarViewSend(self.sidecarView, &self.opens, func(ctx context.Context) (bool, error) {
		return true, self.source.opened(ctx, read, item.text)
	}, func(marked bool, err error) {
		// a mark that stays ends the next time
		self.list.refresh(false)
	})
}

// Opens the disclosure of a DisclosureId, for a screen that names one: the
// person's own. It may be called before Start: the disclosure opens as soon as it
// is read.
func (self *SidecarDisclosuresViewController) OpenDisclosure(disclosureId string) {
	self.do(func() {
		self.wantedKey = SidecarDisclosureGroupPerson + "/" + disclosureId
		self.open(self.wantedKey)
	})
}

func (self *SidecarDisclosuresViewController) CloseDetail() {
	self.do(func() {
		self.wantedKey = ""
		self.change(func(state *sidecarDisclosuresViewState) {
			state.opened = nil
			state.noticeId = SidecarDisclosuresNoticeNone
		})
	})
}

// The person's acknowledgment of the text that the detail of that version shows,
// for its group.
func (self *SidecarDisclosuresViewController) Acknowledge(detailVersion int64) {
	self.do(func() {
		state := self.current()
		item := state.opened
		if item == nil || state.openedVersion != detailVersion || !item.canAcknowledge || state.acknowledgingKey != "" {
			return
		}
		read := self.reads.of(item.groupId)
		self.change(func(state *sidecarDisclosuresViewState) {
			state.acknowledgingKey = item.key()
			state.noticeId = SidecarDisclosuresNoticeNone
		})
		sidecarViewSend(self.sidecarView, &self.acks, func(ctx context.Context) (bool, error) {
			return true, self.source.acknowledge(ctx, read, item.text)
		}, func(saved bool, err error) {
			self.change(func(state *sidecarDisclosuresViewState) {
				state.acknowledgingKey = ""
				if err != nil {
					state.noticeId = sidecarDisclosuresNoticeOf(err)
				}
			})
			self.list.refresh(false)
		})
	})
}

// What to say of an acknowledgment that failed. One that was not refused may
// have been saved.
func sidecarDisclosuresNoticeOf(err error) string {
	if reason := sidecarSaveKeyReason(err); reason != "" {
		return reason
	}
	var readError *sidecarReadError
	if errors.As(err, &readError) {
		switch readError.id {
		case sidecarDisclosureChangedId:
			return SidecarDisclosuresNoticeChanged
		case SidecarDisclosuresNoticeRefused:
			return SidecarDisclosuresNoticeRefused
		}
	}
	return SidecarDisclosuresNoticeCheck
}

// The notice was seen.
func (self *SidecarDisclosuresViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarDisclosuresViewState) {
			state.noticeId = SidecarDisclosuresNoticeNone
		})
	})
}

// The page now, whole.
func (self *SidecarDisclosuresViewController) GetSnapshot() *SidecarDisclosuresSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, its rows as what changed since the version the app holds.
func (self *SidecarDisclosuresViewController) GetSnapshotSince(version int64) *SidecarDisclosuresSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarDisclosureRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot := &SidecarDisclosuresSnapshot{
		Version:     nowVersion,
		Read:        state.read.snapshot(),
		NetworkRead: state.networkRead.snapshot(),
		Rows:        NewSidecarDisclosureRowList(),
		NoticeId:    state.noticeId,
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, snapshot.Rows.Add)
	if state.networkRead.answered && !state.networkRead.failed {
		// they are read together
		snapshot.NetworkRead.UpdatedAtMillis = snapshot.Read.UpdatedAtMillis
	}
	if item := state.opened; item != nil {
		snapshot.Detail = &SidecarDisclosureDetail{
			Version:                state.openedVersion,
			Key:                    item.key(),
			GroupId:                item.groupId,
			StandingId:             item.standingId,
			Text:                   item.text,
			CanAcknowledge:         item.canAcknowledge && state.acknowledgingKey == "",
			Acknowledging:          state.acknowledgingKey == item.key(),
			AcknowledgeElsewhere:   item.ackElsewhere,
			AcknowledgedAtMillis:   item.ackAtMillis,
			AcknowledgedDeviceName: item.ackDeviceName,
		}
	}
	return snapshot
}
