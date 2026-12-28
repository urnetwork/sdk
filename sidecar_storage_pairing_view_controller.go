//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_pairing_view_controller.go -- Paired devices (DESIGN-UI.md
// ST18): the devices this one's own storage is paired with, and pairing with
// another.
//
// Two people, or one with both devices, open the page on both. One picks the
// other; both then show the same number, and each confirms it there. The number
// is given whole or not at all, and is gone from the snapshot when the page
// closes or its pairing does.
//
// What may be done to a row is the storage's word, read again as the act is
// made: a row that changed since it was drawn is not acted on.

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStoragePairingViewListener interface {
	StoragePairingViewChanged()
}

// The kinds of the page's rows, in their order (SidecarStoragePairingRow.GroupId).
const (
	// a pairing that waits for either side
	SidecarPairingGroupWaiting = "waiting"
	SidecarPairingGroupPaired  = "paired"
	// a device that can be paired with now, while pairing is open
	SidecarPairingGroupCandidate = "candidate"
	// one that ended within the last days
	SidecarPairingGroupEnded = "ended"
)

// What a row's one action does (SidecarStoragePairingRow.ActionId).
const (
	SidecarPairingActionNone = ""
	// Offer: ask that device to pair, or accept that it asked
	SidecarPairingActionOffer = "offer"
	// Compare: show the number both devices have
	SidecarPairingActionCompare = "compare"
	// Unpair, which the app confirms first: it ends both directions
	SidecarPairingActionUnpair = "unpair"
)

// Why this device pairs with none (SidecarStoragePairingSnapshot.ReasonId).
const (
	SidecarPairingReasonNone = ""
	// a store indexer keeps the network's storage, and replaces pairings
	SidecarPairingReasonIndexer = "indexer"
	// the plan's hosted store does
	SidecarPairingReasonHosted = "hosted"
	// the pairings could not be read
	SidecarPairingReasonUnread = "unread"
)

// One pairing, or one device to pair with. Immutable.
type SidecarStoragePairingRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarPairingGroup* value
	GroupId    string `json:"group_id"`
	DeviceName string `json:"device_name"`
	// offered, incoming, confirming, paired, ended or retired, "" for a
	// candidate
	StateId string `json:"state_id"`
	// a SidecarPairingAction* value
	ActionId string `json:"action_id"`
	// when it came to its state, 0 when not known
	SinceMillis int64 `json:"since_millis"`
	// this device confirmed the number, and the other one did
	Confirmed     bool `json:"confirmed"`
	PeerConfirmed bool `json:"peer_confirmed"`
	// it receives the network's mail, which this device reads through it
	ReceivesMail bool `json:"receives_mail"`
	// ending it waits for the other device, or for this one to do it again
	EndingWaits bool `json:"ending_waits"`
	UnpairAgain bool `json:"unpair_again"`

	place  int
	peerId string
}

type SidecarStoragePairingRowList struct {
	exportedList[*SidecarStoragePairingRow]
}

func NewSidecarStoragePairingRowList() *SidecarStoragePairingRowList {
	return &SidecarStoragePairingRowList{
		exportedList: *newExportedList[*SidecarStoragePairingRow](),
	}
}

// See sidecarListRow.
func (self *SidecarStoragePairingRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarStoragePairingRow) rowVersion() *int64 {
	return &self.Version
}

func compareSidecarStoragePairingRows(a *SidecarStoragePairingRow, b *SidecarStoragePairingRow) int {
	return cmp.Compare(b.place, a.place)
}

// The number both devices show, for the person to compare.
type SidecarStoragePairingNumber struct {
	// Confirm names it
	Version    int64  `json:"version"`
	Key        string `json:"key"`
	DeviceName string `json:"device_name"`
	// 60 digits in three lines of four groups of five
	NumberText string `json:"number_text"`
}

// The page as it is now.
type SidecarStoragePairingSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// this device pairs, else why not, a SidecarPairingReason* value
	CanPair  bool   `json:"can_pair"`
	ReasonId string `json:"reason_id"`
	// pairing is open here until then, and devices can be picked
	Open            bool  `json:"open"`
	OpenUntilMillis int64 `json:"open_until_millis"`
	Opening         bool  `json:"opening"`

	List *SidecarListWindow            `json:"list"`
	Rows *SidecarStoragePairingRowList `json:"rows"`
	// the row whose act is out, "" for none
	ActingKey string `json:"acting_key"`
	// nil for none
	Number *SidecarStoragePairingNumber `json:"number"`
	// a SidecarStorageNotice* value, and the core's words
	NoticeId   string `json:"notice_id"`
	NoticeText string `json:"notice_text"`
}

// The pairings as the source gives them.
type sidecarPairingReading struct {
	canPair         bool
	reasonId        string
	openUntilMillis int64
	rows            []*SidecarStoragePairingRow
	// the number of each pairing that may be compared, by its row's key
	keyNumbers map[string]string
}

func (self *sidecarPairingReading) row(key string) *SidecarStoragePairingRow {
	i := slices.IndexFunc(self.rows, func(row *SidecarStoragePairingRow) bool { return row.Key == key })
	if i < 0 {
		return nil
	}
	return self.rows[i]
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStoragePairingViewSource interface {
	// calls changed when the pairings may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	// the pairings as last read, at once; nil when they were not read yet. With
	// a reading an error says that it is old
	reading() (*sidecarPairingReading, error)
	refresh(ctx context.Context) error
	// opens pairing on this device for its window
	open(ctx context.Context) (*SidecarResult, error)
	// offers a pairing to the device of row, or accepts its offer
	offer(ctx context.Context, row *SidecarStoragePairingRow) (*SidecarResult, error)
	// the person compared the numbers. The app's presence prompt can wait
	confirm(ctx context.Context, row *SidecarStoragePairingRow, matches bool) (*SidecarResult, error)
	unpair(ctx context.Context, row *SidecarStoragePairingRow) (*SidecarResult, error)
}

// The rows of the reading that is shown as their list's source. Safe for
// concurrent use.
type sidecarPairingRowPages struct {
	stateLock sync.Mutex
	rows      []*SidecarStoragePairingRow
}

func (self *sidecarPairingRowPages) set(rows []*SidecarStoragePairingRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows = rows
}

// See sidecarListSource.
func (self *sidecarPairingRowPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarStoragePairingRow]) (*sidecarPage[SidecarStoragePairingRow], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return sidecarPageOf(self.rows, request, compareSidecarStoragePairingRows), nil
}

type sidecarStoragePairingViewState struct {
	read     sidecarRead
	canPair  bool
	reasonId string
	// 0 while it is closed
	openUntilMillis int64
	opening         bool

	rowsRead  sidecarRead
	window    sidecarWindow[SidecarStoragePairingRow]
	actingKey string

	// the pairing whose number is shown, "" for none
	numberKey     string
	numberName    string
	numberText    string
	numberVersion int64

	noticeId   string
	noticeText string
}

func (self *sidecarStoragePairingViewState) hideNumber() {
	self.numberKey, self.numberName, self.numberText = "", "", ""
}

type SidecarStoragePairingViewController struct {
	*sidecarView[sidecarStoragePairingViewState]
	source sidecarStoragePairingViewSource
	told   sidecarViewFold

	// the goroutine's own
	pages     *sidecarPairingRowPages
	list      *sidecarList[sidecarStoragePairingViewState, SidecarStoragePairingRow]
	refreshes sidecarViewAsks
	expiries  sidecarViewAsks
	acts      sidecarViewSends
	// the devices this page asked or accepted: their number shows as it comes
	askedPeerIds map[string]bool
	answeredAt   time.Time
}

func newSidecarStoragePairingViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStoragePairingViewSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarStoragePairingViewController {
	self := &SidecarStoragePairingViewController{
		source:       source,
		pages:        &sidecarPairingRowPages{},
		askedPeerIds: map[string]bool{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarStoragePairingViewState{}, sidecarViewHooks[sidecarStoragePairingViewState]{
		member: member,
		left: func(state *sidecarStoragePairingViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop: func() {
			self.pages.set(nil)
			clear(self.askedPeerIds)
		},
		// the number does not outlive the page
		forget: func(state *sidecarStoragePairingViewState) {
			state.hideNumber()
			if state.read.hidden != "" {
				state.window = sidecarWindow[SidecarStoragePairingRow]{}
				state.canPair = false
				state.openUntilMillis = 0
			}
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarStoragePairingViewState, SidecarStoragePairingRow]{
		source:   self.pages,
		settings: listSettings,
		windowOf: func(state *sidecarStoragePairingViewState) *sidecarWindow[SidecarStoragePairingRow] {
			return &state.window
		},
		readOf:      func(state *sidecarStoragePairingViewState) *sidecarRead { return &state.rowsRead },
		compare:     compareSidecarStoragePairingRows,
		newestFirst: true,
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStoragePairingViewController) AddListener(listener SidecarStoragePairingViewListener) Sub {
	return self.listen(listener.StoragePairingViewChanged)
}

func (self *SidecarStoragePairingViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.told.do(self.do, self.take)
	})
	self.take()
}

// Shows the pairings as they were last read.
func (self *SidecarStoragePairingViewController) take() {
	reading, err := self.source.reading()
	if reading == nil && err == nil {
		// not read yet
		return
	}
	if err == nil {
		self.answeredAt = time.Now()
	}
	hidden := false
	self.change(func(state *sidecarStoragePairingViewState) {
		hidden = sidecarReadHeld(state, sidecarStoragePairingReadOf, reading != nil, err, self.answeredAt, func() bool {
			self.show(state, reading)
			return reading.canPair && len(reading.rows) == 0
		})
	})
	if hidden {
		self.forgetState()
		return
	}
	if reading == nil {
		return
	}
	self.pages.set(reading.rows)
	self.list.refresh(false)
	if wait := time.Until(time.UnixMilli(reading.openUntilMillis)); 0 < wait {
		// nothing tells of the window's end
		sidecarViewAsk(self.sidecarView, &self.expiries, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, wait)
		}, func(ended bool, err error) { self.take() })
	}
}

func sidecarStoragePairingReadOf(state *sidecarStoragePairingViewState) *sidecarRead {
	return &state.read
}

// Sets reading in state. A number stays while its pairing may be compared and
// has it still.
func (self *SidecarStoragePairingViewController) show(state *sidecarStoragePairingViewState, reading *sidecarPairingReading) {
	state.canPair, state.reasonId = reading.canPair, reading.reasonId
	state.openUntilMillis = reading.openUntilMillis
	if state.numberKey != "" && reading.keyNumbers[state.numberKey] != state.numberText {
		state.hideNumber()
	}
	if state.numberKey == "" {
		for _, row := range reading.rows {
			if row.ActionId == SidecarPairingActionCompare && self.askedPeerIds[row.peerId] {
				self.showNumber(state, reading, row)
				break
			}
		}
	}
}

func (self *SidecarStoragePairingViewController) showNumber(state *sidecarStoragePairingViewState, reading *sidecarPairingReading, row *SidecarStoragePairingRow) {
	state.numberKey, state.numberName, state.numberText = row.Key, row.DeviceName, reading.keyNumbers[row.Key]
	state.numberVersion += 1
	// it was shown: the person may leave it
	delete(self.askedPeerIds, row.peerId)
}

// Reads the pairings again: the person's Retry or pull.
func (self *SidecarStoragePairingViewController) Refresh() {
	self.do(func() { self.refresh(true) })
}

func (self *SidecarStoragePairingViewController) refresh(asked bool) {
	self.change(func(state *sidecarStoragePairingViewState) { state.read.begin(asked) })
	sidecarViewAsk(self.sidecarView, &self.refreshes, func(ctx context.Context) (bool, error) {
		return true, self.source.refresh(ctx)
	}, func(refreshed bool, err error) {
		if err != nil {
			self.change(func(state *sidecarStoragePairingViewState) { state.read.fail(err, self.answeredAt) })
			return
		}
		self.take()
	})
}

func (self *SidecarStoragePairingViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarStoragePairingViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Opens pairing on this device, so that the other one can be picked or can ask.
func (self *SidecarStoragePairingViewController) OpenPairing() {
	self.do(func() {
		if reading, err := self.source.reading(); err != nil || reading == nil || !reading.canPair || self.acting() {
			return
		}
		self.act(nil, func(state *sidecarStoragePairingViewState) { state.opening = true }, self.source.open)
	})
}

// Asks the device of the row to pair, or accepts that it asked.
func (self *SidecarStoragePairingViewController) Offer(key string) {
	self.do(func() {
		if row := self.rowFor(key, SidecarPairingActionOffer); row != nil {
			self.askedPeerIds[row.peerId] = true
			self.act(row, nil, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.offer(ctx, row)
			})
		}
	})
}

// Shows the number of the row's pairing.
func (self *SidecarStoragePairingViewController) Compare(key string) {
	self.do(func() {
		reading, err := self.source.reading()
		if err != nil || reading == nil {
			return
		}
		if row := reading.row(key); row != nil && row.ActionId == SidecarPairingActionCompare {
			self.change(func(state *sidecarStoragePairingViewState) { self.showNumber(state, reading, row) })
		}
	})
}

// Leaves the number: nothing is said to the other device.
func (self *SidecarStoragePairingViewController) CloseNumber() {
	self.do(func() {
		self.change(func(state *sidecarStoragePairingViewState) { state.hideNumber() })
	})
}

// The person compared the number of that version on both devices. When it does
// not match, the pairing ends on both.
func (self *SidecarStoragePairingViewController) Confirm(numberVersion int64, matches bool) {
	self.do(func() {
		state := self.current()
		if state.numberKey == "" || state.numberVersion != numberVersion {
			return
		}
		reading, err := self.source.reading()
		if err != nil || reading == nil || reading.keyNumbers[state.numberKey] != state.numberText {
			// another number now, or none
			self.take()
			return
		}
		if row := self.rowFor(state.numberKey, SidecarPairingActionCompare); row != nil {
			self.act(row, func(state *sidecarStoragePairingViewState) { state.hideNumber() }, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.confirm(ctx, row, matches)
			})
		}
	})
}

// Ends the row's pairing on both devices. The app confirms it first.
func (self *SidecarStoragePairingViewController) Unpair(key string) {
	self.do(func() {
		if row := self.rowFor(key, SidecarPairingActionUnpair); row != nil {
			self.act(row, nil, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.unpair(ctx, row)
			})
		}
	})
}

func (self *SidecarStoragePairingViewController) acting() bool {
	state := self.current()
	return state.opening || state.actingKey != ""
}

// The row of key as it is now, where actionId is what may be done to it and
// nothing else is being done; else nil, and the page shows what changed.
func (self *SidecarStoragePairingViewController) rowFor(key string, actionId string) *SidecarStoragePairingRow {
	if self.acting() {
		return nil
	}
	reading, err := self.source.reading()
	if err == nil && reading != nil {
		if row := reading.row(key); row != nil && row.ActionId == actionId {
			return row
		}
	}
	self.take()
	return nil
}

// Makes one act, of row or of the page. set changes the state as it begins.
func (self *SidecarStoragePairingViewController) act(
	row *SidecarStoragePairingRow,
	set func(state *sidecarStoragePairingViewState),
	act func(ctx context.Context) (*SidecarResult, error),
) {
	self.change(func(state *sidecarStoragePairingViewState) {
		state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
		if row != nil {
			state.actingKey = row.Key
		}
		if set != nil {
			set(state)
		}
	})
	sidecarViewSend(self.sidecarView, &self.acts, act, func(result *SidecarResult, err error) {
		noticeId, text := sidecarStorageNoticeOf(result, err)
		self.change(func(state *sidecarStoragePairingViewState) {
			state.opening = false
			state.actingKey = ""
			state.noticeId, state.noticeText = noticeId, text
		})
		if noticeId != "" && row != nil {
			delete(self.askedPeerIds, row.peerId)
		}
		if self.stopped {
			// start takes what the page shows then
			return
		}
		self.take()
		self.refresh(false)
	})
}

// The notice was seen.
func (self *SidecarStoragePairingViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarStoragePairingViewState) {
			state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
		})
	})
}

// The page now, whole.
func (self *SidecarStoragePairingViewController) GetSnapshot() *SidecarStoragePairingSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, its rows as what changed since the version the app holds.
func (self *SidecarStoragePairingViewController) GetSnapshotSince(version int64) *SidecarStoragePairingSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarStoragePairingRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot := &SidecarStoragePairingSnapshot{
		Version:         nowVersion,
		Read:            sidecarReadWithRows(&state.read, &state.rowsRead).snapshot(),
		CanPair:         state.canPair,
		ReasonId:        state.reasonId,
		Open:            state.openUntilMillis != 0,
		OpenUntilMillis: state.openUntilMillis,
		Opening:         state.opening,
		Rows:            NewSidecarStoragePairingRowList(),
		ActingKey:       state.actingKey,
		NoticeId:        state.noticeId,
		NoticeText:      state.noticeText,
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, snapshot.Rows.Add)
	if state.numberKey != "" {
		snapshot.Number = &SidecarStoragePairingNumber{
			Version:    state.numberVersion,
			Key:        state.numberKey,
			DeviceName: state.numberName,
			NumberText: state.numberText,
		}
	}
	return snapshot
}

// The digits of a pairing's number in the lines the page shows; "" for anything
// but the whole number.
func sidecarPairingNumberText(number string) string {
	return sidecarSafetyNumberLines(strings.Join(strings.Fields(number), ""))
}
