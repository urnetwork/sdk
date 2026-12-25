//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_memory_view_controller.go -- Settings, Memory (DESIGN-UI.md, T30):
// what the harness remembers for the person, which is their preferences and what
// worked or was fixed in checked runs, with search, a switch, and Edit and Erase.
//
// The memory is one small file in the member's vault, which a source reads and
// writes whole (sidecarMemorySource). The controller keeps that one answer while
// it is shown and pages the rows out of it.
//
// Every edit names what the person saw: a row by its key and version, all of it
// by its revision. When another device or a run changed the memory in between,
// it is read again, and the edit is made only if what it names is still as shown.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
)

// The kinds of a remembered thing (SidecarMemoryRow.Kind). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// what the person likes, which they can also change
	SidecarMemoryPreference = "preference"
	// what worked in a checked run
	SidecarMemorySuccess = "success"
	// what went wrong in a run and how it was fixed
	SidecarMemoryRepair = "repair"
)

// What the person can do (SidecarMemorySnapshot.Act and FailedAct).
const (
	SidecarMemoryActSetEnabled = "set_enabled"
	SidecarMemoryActChange     = "change"
	SidecarMemoryActErase      = "erase"
	SidecarMemoryActEraseAll   = "erase_all"
)

// Why an act was not done (SidecarMemorySnapshot.FailedReason), beside
// SidecarSaveNoKey and SidecarSaveNotConfirmed.
const (
	// and a SidecarVault* or SidecarStorage* value, while it can't be saved for that
	SidecarMemoryFailed  = "failed"
	SidecarMemoryOffline = "offline"
	// what was shown is not what is remembered now, which the rows show
	SidecarMemoryChanged = "changed"
	// this device may read the memory and not change it
	SidecarMemoryNotAllowed = "not_allowed"
	// the text is empty, or longer than the row's TextByteLimit
	SidecarMemoryTextInvalid = "text_invalid"
)

// The memory is kept, and this device waits for another of the person's devices
// before it can read it (SidecarMemorySnapshot.Read.ErrorId, with State failed).
const SidecarMemoryWaitingForDevice = "waiting_for_device"

// A remembered thing. Immutable.
type SidecarMemoryRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarMemory* kind
	Kind string `json:"kind"`
	// What is remembered, why and how, and the check that passed, "" for none.
	// A model, a tool or a message wrote them, whatever Kind says.
	Text        string `json:"text"`
	Why         string `json:"why"`
	How         string `json:"how"`
	PassedCheck string `json:"passed_check"`
	// always true: show the texts as data, never as the app's words
	Untrusted bool `json:"untrusted"`
	// more than one edit was made before the check passed, so which of them
	// fixed it is not known
	Ambiguous bool `json:"ambiguous"`
	// where it came from: the run, and the message in it
	RunId      string `json:"run_id"`
	MessageId  string `json:"message_id"`
	TimeMillis int64  `json:"time_millis"`
	// its text can be changed, to one of at most TextByteLimit bytes
	CanChange     bool `json:"can_change"`
	TextByteLimit int  `json:"text_byte_limit"`
}

func (self *SidecarMemoryRow) rowKey() string {
	return self.Key
}

func (self *SidecarMemoryRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarMemoryRowList struct {
	exportedList[*SidecarMemoryRow]
}

func NewSidecarMemoryRowList() *SidecarMemoryRowList {
	return &SidecarMemoryRowList{
		exportedList: *newExportedList[*SidecarMemoryRow](),
	}
}

// What the memory page shows. Immutable. Version rises with every change.
type SidecarMemorySnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// new things are remembered, and what is remembered is used. Moves at once
	// with SetEnabled, and back when that failed
	Enabled bool `json:"enabled"`
	// how many of each kind there are, whatever is searched
	PreferenceCount int `json:"preference_count"`
	SuccessCount    int `json:"success_count"`
	RepairCount     int `json:"repair_count"`
	// what the rows are limited to: a kind, "" for all, and the text searched
	Kind  string `json:"kind"`
	Query string `json:"query"`
	// there are things remembered, and none that Kind and Query let through
	NoMatch bool `json:"no_match"`
	// all of it as shown, for EraseAll
	Revision string `json:"revision"`
	// the acts are allowed now
	CanAct bool `json:"can_act"`
	// the person has nothing on any device yet that could keep a memory: leave
	// the switch out until their first record makes it
	NoVault bool `json:"no_vault"`
	// the act under way, a SidecarMemoryAct* value or "", and its row or ""
	Act    string `json:"act"`
	ActKey string `json:"act_key"`
	// the last act that was not done and why, until the next one begins
	FailedAct    string `json:"failed_act"`
	FailedKey    string `json:"failed_key"`
	FailedReason string `json:"failed_reason"`
	// newest first
	List *SidecarListWindow    `json:"list"`
	Rows *SidecarMemoryRowList `json:"rows"`
}

type SidecarMemoryListener interface {
	MemoryChanged()
}

// All that is remembered, as a source reads it. Immutable once given.
type sidecarMemoryAnswer struct {
	// names this content of this vault: another one after every change
	revision string
	enabled  bool
	// no device of the member made their vault yet: nothing is remembered, and no change can be kept
	noVault bool
	// the oldest first
	rows []*SidecarMemoryRow
}

// The row of key, nil for none.
func (self *sidecarMemoryAnswer) row(key string) *SidecarMemoryRow {
	if i := sidecarRowIndex(self.rows, key); 0 <= i {
		return self.rows[i]
	}
	return nil
}

// One change, of what the answer with revision held. Exactly one of the four.
type sidecarMemoryEdit struct {
	revision string
	enabled  *bool
	// the text of a preference
	changeKey string
	text      string
	eraseKey  string
	eraseAll  bool
	// set by the source: the person was asked for the browser's key for it
	asked bool
}

// Where the memory is. Both answer what is remembered after them, off the view's
// goroutine. An edit is refused when the memory is not at its revision any more.
type sidecarMemorySource interface {
	read(ctx context.Context) (*sidecarMemoryAnswer, error)
	edit(ctx context.Context, edit *sidecarMemoryEdit) (*sidecarMemoryAnswer, error)
}

var errSidecarMemoryChanged = errors.New("the memory changed since it was shown")

// What an answer says beside its rows.
type sidecarMemoryFacts struct {
	revision        string
	enabled         bool
	noVault         bool
	preferenceCount int
	successCount    int
	repairCount     int
}

func (self *sidecarMemoryFacts) count() int {
	return self.preferenceCount + self.successCount + self.repairCount
}

type sidecarMemoryState struct {
	read   sidecarRead
	window sidecarWindow[SidecarMemoryRow]
	facts  sidecarMemoryFacts
	kind   string
	query  string
	act    string
	actKey string
	// what SetEnabled asked for, while it is under way
	enabledNext  bool
	failedAct    string
	failedKey    string
	failedReason string
}

// The memory page's controller. Safe for concurrent use.
type SidecarMemoryViewController struct {
	*sidecarView[sidecarMemoryState]
	source sidecarMemorySource
	pages  *sidecarMemoryPages
	list   *sidecarList[sidecarMemoryState, SidecarMemoryRow]
	acts   sidecarViewSends
}

// The memory page of the member signed in to api. It ends with Close, or with
// the Sidecar.
func (self *Sidecar) OpenMemoryViewController(api *Api) *SidecarMemoryViewController {
	return newSidecarMemoryViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		newSidecarMemorySource(self),
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

func newSidecarMemoryViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarMemorySource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarMemoryViewController {
	self := &SidecarMemoryViewController{
		source: source,
		pages:  &sidecarMemoryPages{source: source},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarMemoryState{}, sidecarViewHooks[sidecarMemoryState]{
		member: member,
		left: func(state *sidecarMemoryState) {
			state.read.hidden = SidecarReadNotAllowed
			self.pages.keep(nil)
		},
		start: func() {
			self.pages.keep(nil)
			self.list.open()
		},
		stop: func() { self.pages.keep(nil) },
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarMemoryState, SidecarMemoryRow]{
		source:      self.pages,
		settings:    listSettings,
		windowOf:    func(state *sidecarMemoryState) *sidecarWindow[SidecarMemoryRow] { return &state.window },
		readOf:      func(state *sidecarMemoryState) *sidecarRead { return &state.read },
		compare:     compareSidecarMemoryRows,
		newestFirst: true,
		setFacts: func(state *sidecarMemoryState, facts any) {
			state.facts = facts.(sidecarMemoryFacts)
		},
	})
	return self
}

func compareSidecarMemoryRows(a *SidecarMemoryRow, b *SidecarMemoryRow) int {
	switch {
	case a.TimeMillis < b.TimeMillis:
		return -1
	case b.TimeMillis < a.TimeMillis:
		return 1
	}
	return 0
}

func (self *SidecarMemoryViewController) AddListener(listener SidecarMemoryListener) Sub {
	return self.listen(listener.MemoryChanged)
}

// All that is shown.
func (self *SidecarMemoryViewController) GetSnapshot() *SidecarMemorySnapshot {
	return self.GetSnapshotSince(0)
}

// What is shown, with List and Rows as what changed since the snapshot with
// version, the one the app holds.
func (self *SidecarMemoryViewController) GetSnapshotSince(version int64) *SidecarMemorySnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarMemoryRow]
	if held != nil {
		heldWindow = &held.window
	}
	rows := NewSidecarMemoryRowList()
	snapshot := &SidecarMemorySnapshot{
		Version:         nowVersion,
		Read:            state.read.snapshot(),
		Enabled:         state.facts.enabled,
		PreferenceCount: state.facts.preferenceCount,
		SuccessCount:    state.facts.successCount,
		RepairCount:     state.facts.repairCount,
		Kind:            state.kind,
		Query:           state.query,
		NoMatch:         state.read.answered && state.window.empty() && 0 < state.facts.count(),
		Revision:        state.facts.revision,
		CanAct:          state.canAct(),
		NoVault:         state.facts.noVault,
		Act:             state.act,
		ActKey:          state.actKey,
		FailedAct:       state.failedAct,
		FailedKey:       state.failedKey,
		FailedReason:    state.failedReason,
		List:            sidecarListWindowOf(&state.window, heldWindow, rows.Add),
		Rows:            rows,
	}
	if state.act == SidecarMemoryActSetEnabled {
		snapshot.Enabled = state.enabledNext
	}
	return snapshot
}

// Shows the next older rows: the app is near the end of those it has.
func (self *SidecarMemoryViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Shows the next newer rows, which made room for older ones.
func (self *SidecarMemoryViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the newest row is in sight, as the app scrolls.
func (self *SidecarMemoryViewController) SetAtNewest(atNewest bool) {
	self.do(func() { self.list.setAtNewest(atNewest) })
}

// Reads the memory again, for the person's Retry or pull.
func (self *SidecarMemoryViewController) Refresh() {
	self.do(func() {
		self.pages.keep(nil)
		self.list.refresh(true)
	})
}

// Limits the rows to a kind, "" for all, and to those with text in them, whatever
// its case. Call it at each key typed: only the last one's rows are shown.
func (self *SidecarMemoryViewController) Search(kind string, text string) {
	self.do(func() {
		state := self.current()
		if state.kind == kind && state.query == text {
			return
		}
		self.pages.limitTo(kind, text)
		self.change(func(state *sidecarMemoryState) {
			state.kind = kind
			state.query = text
		})
		self.list.openNewest()
	})
}

// Turns the memory on or off.
func (self *SidecarMemoryViewController) SetEnabled(enabled bool) {
	self.do(func() {
		if self.current().facts.enabled == enabled {
			return
		}
		self.begin(&sidecarMemoryAct{
			id:     SidecarMemoryActSetEnabled,
			edit:   sidecarMemoryEdit{enabled: &enabled},
			isDone: func(now *sidecarMemoryAnswer) bool { return now.enabled == enabled },
			// it says nothing of what is remembered
			isAsShown: func(now *sidecarMemoryAnswer) bool { return true },
		})
	})
}

// Sets the text of the preference with key, as the person edited it from the row
// at version.
func (self *SidecarMemoryViewController) ChangePreference(key string, version int64, text string) {
	self.do(func() {
		text := strings.TrimSpace(sidecarShownText(text))
		shown := self.list.row(key)
		if shown != nil && shown.CanChange && (text == "" || shown.TextByteLimit < len(text)) {
			self.fail(SidecarMemoryActChange, key, SidecarMemoryTextInvalid)
			return
		}
		self.beginRow(SidecarMemoryActChange, key, version, shown != nil && shown.CanChange, &sidecarMemoryAct{
			edit: sidecarMemoryEdit{changeKey: key, text: text},
			isDone: func(now *sidecarMemoryAnswer) bool {
				row := now.row(key)
				return row != nil && row.Text == text
			},
		})
	})
}

// Erases the thing with key, once the person confirmed it from the row at
// version.
func (self *SidecarMemoryViewController) Erase(key string, version int64) {
	self.do(func() {
		self.beginRow(SidecarMemoryActErase, key, version, true, &sidecarMemoryAct{
			edit:   sidecarMemoryEdit{eraseKey: key},
			isDone: func(now *sidecarMemoryAnswer) bool { return now.row(key) == nil },
		})
	})
}

// Erases all of it, once the person confirmed it from the snapshot with
// revision. What was remembered since then stops it: the person has not seen it.
func (self *SidecarMemoryViewController) EraseAll(revision string) {
	self.do(func() {
		if self.current().facts.revision != revision {
			self.fail(SidecarMemoryActEraseAll, "", SidecarMemoryChanged)
			return
		}
		self.begin(&sidecarMemoryAct{
			id:        SidecarMemoryActEraseAll,
			edit:      sidecarMemoryEdit{eraseAll: true},
			isDone:    func(now *sidecarMemoryAnswer) bool { return len(now.rows) == 0 },
			isAsShown: func(now *sidecarMemoryAnswer) bool { return false },
		})
	})
}

// An act on its way to the source.
type sidecarMemoryAct struct {
	id  string
	key string
	// its revision is set as the act begins
	edit sidecarMemoryEdit
	// what it asks for is so in now, whoever did it
	isDone func(now *sidecarMemoryAnswer) bool
	// what the person saw of it is so in now, so it may be made again on it
	isAsShown func(now *sidecarMemoryAnswer) bool
}

// Acts on a row the person saw at version, if that is the row now.
func (self *SidecarMemoryViewController) beginRow(id string, key string, version int64, allowed bool, act *sidecarMemoryAct) {
	shown := self.list.row(key)
	if shown == nil || shown.Version != version || !allowed {
		self.fail(id, key, SidecarMemoryChanged)
		return
	}
	act.id = id
	act.key = key
	act.isAsShown = func(now *sidecarMemoryAnswer) bool {
		row := now.row(key)
		if row == nil {
			return false
		}
		// the version is the list's own
		same := *row
		same.Version = shown.Version
		return same == *shown
	}
	self.begin(act)
}

func (self *sidecarMemoryState) canAct() bool {
	return self.act == "" && self.read.answered && !self.read.offline && !self.facts.noVault
}

// Sends an act, one at a time: a second one while the first is under way does
// nothing, as its button says.
func (self *SidecarMemoryViewController) begin(act *sidecarMemoryAct) {
	state := self.current()
	if !state.canAct() {
		return
	}
	act.edit.revision = state.facts.revision
	self.change(func(state *sidecarMemoryState) {
		state.act = act.id
		state.actKey = act.key
		state.enabledNext = act.edit.enabled != nil && *act.edit.enabled
		state.failedAct, state.failedKey, state.failedReason = "", "", ""
	})
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarMemoryAnswer, error) {
		return self.make(ctx, act)
	}, func(now *sidecarMemoryAnswer, err error) {
		self.made(act, now, err)
	})
}

// Makes an act. When its answer is an error, the memory now says whether it was
// made all the same, and whether it may be made again, which it isn't once the
// person was asked for their key: one press asks at most once.
func (self *SidecarMemoryViewController) make(ctx context.Context, act *sidecarMemoryAct) (*sidecarMemoryAnswer, error) {
	answer, err := self.source.edit(ctx, &act.edit)
	if err == nil {
		return answer, nil
	}
	now, readErr := self.source.read(ctx)
	switch {
	case readErr != nil:
		return nil, err
	case act.isDone(now):
		return now, nil
	case now.revision == act.edit.revision, sidecarSaveKeyReason(err) != "":
		return now, err
	case act.edit.asked, !act.isAsShown(now):
		return now, errSidecarMemoryChanged
	}
	edit := act.edit
	edit.revision = now.revision
	if answer, err := self.source.edit(ctx, &edit); err == nil {
		return answer, nil
	}
	return now, err
}

// Shows what came of an act, and the memory as it is after it, nil when that is
// not known.
func (self *SidecarMemoryViewController) made(act *sidecarMemoryAct, now *sidecarMemoryAnswer, err error) {
	if !self.stopped {
		self.pages.keep(now)
	}
	if now != nil {
		// the rows shown first, so that none is seen as before once the act ends
		for _, shown := range self.current().window.rows {
			if row := now.row(shown.Key); row != nil {
				given := *row
				self.list.put(&given)
			} else {
				self.list.remove(shown.Key)
			}
		}
	}
	self.change(func(state *sidecarMemoryState) {
		state.act = ""
		state.actKey = ""
		if now != nil {
			state.facts = now.facts()
		}
		if err != nil {
			// with the act's end: a page that sees it end without a failure closes what was typed
			state.failedAct, state.failedKey, state.failedReason = act.id, act.key, sidecarMemoryFailedReason(err)
		}
	})
	self.list.refresh(false)
}

func (self *SidecarMemoryViewController) fail(act string, key string, reason string) {
	self.change(func(state *sidecarMemoryState) {
		if state.act != "" {
			// another act is under way, and its outcome is the one to tell
			return
		}
		state.failedAct = act
		state.failedKey = key
		state.failedReason = reason
	})
}

func sidecarMemoryFailedReason(err error) string {
	if reason := sidecarSaveKeyReason(err); reason != "" {
		return reason
	}
	var readError *sidecarReadError
	switch {
	case errors.Is(err, errSidecarMemoryChanged):
		return SidecarMemoryChanged
	case sidecarVaultWaiting(err) != "":
		return sidecarVaultWaiting(err)
	case sidecarIsOffline(err):
		return SidecarMemoryOffline
	case errors.Is(err, errSidecarViewLeft), errors.As(err, &readError) && readError.state == SidecarReadNotAllowed:
		return SidecarMemoryNotAllowed
	}
	return SidecarMemoryFailed
}

func (self *sidecarMemoryAnswer) facts() sidecarMemoryFacts {
	facts := sidecarMemoryFacts{revision: self.revision, enabled: self.enabled, noVault: self.noVault}
	for _, row := range self.rows {
		switch row.Kind {
		case SidecarMemoryPreference:
			facts.preferenceCount += 1
		case SidecarMemorySuccess:
			facts.successCount += 1
		case SidecarMemoryRepair:
			facts.repairCount += 1
		}
	}
	return facts
}

// The list's source: the rows that match, out of the one answer the memory comes
// as. Safe for concurrent use.
type sidecarMemoryPages struct {
	source sidecarMemorySource

	stateLock sync.Mutex
	// nil when it must be read
	answer *sidecarMemoryAnswer
	// rises with each keep, so that a read begun before one does not undo it
	generation uint64
	kind       string
	query      string
}

// Pages answer from now on, nil to read it again.
func (self *sidecarMemoryPages) keep(answer *sidecarMemoryAnswer) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answer = answer
	self.generation += 1
}

// Gives rows of kind alone, "" for all, with text in them.
func (self *sidecarMemoryPages) limitTo(kind string, text string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.kind = kind
	self.query = text
}

func (self *sidecarMemoryPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarMemoryRow]) (*sidecarPage[SidecarMemoryRow], error) {
	for {
		answer, generation, kind, query := func() (*sidecarMemoryAnswer, uint64, string, string) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.answer, self.generation, self.kind, self.query
		}()
		if answer != nil {
			page := sidecarPageOf(answer.matching(kind, query), request, compareSidecarMemoryRows)
			page.facts = answer.facts()
			return page, nil
		}
		answer, err := self.source.read(ctx)
		if err != nil {
			return nil, err
		}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.generation == generation {
				self.answer = answer
			}
		}()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}

// The rows of kind, "" for all, with text in them, the oldest first.
func (self *sidecarMemoryAnswer) matching(kind string, text string) []*SidecarMemoryRow {
	text = strings.ToLower(strings.TrimSpace(text))
	if kind == "" && text == "" {
		return self.rows
	}
	return slices.DeleteFunc(slices.Clone(self.rows), func(row *SidecarMemoryRow) bool {
		if kind != "" && row.Kind != kind {
			return true
		}
		for _, field := range []string{row.Text, row.Why, row.How, row.PassedCheck, row.RunId} {
			if strings.Contains(strings.ToLower(field), text) {
				return false
			}
		}
		return true
	})
}
