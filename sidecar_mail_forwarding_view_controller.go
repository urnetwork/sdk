//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_forwarding_view_controller.go -- Forwarding: the one address outside
// the network that a person's mail goes on to, and whose mail does: their own
// addresses, whole, and their categories.
//
// The address says itself that it wants the mail: SendCode mails it a code, and
// Confirm takes the code. Until then nothing goes there, and what went before goes
// on. Another choice of the sources alone is Save's, with no code. Forwarding
// pauses by itself when the address asks to stop, or its server refuses one message
// after another, and a new code starts it again.
//
// A code is this device's own: another one shows none, and can send its own.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// What a source is (SidecarMailForwardingSource.Kind). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailForwardingAddress  = "address"
	SidecarMailForwardingCategory = "category"
)

// Why forwarding is paused (PausedReasonId). Keep these untyped so gomobile exports
// them on every app platform.
const (
	// its mail server refused the last messages
	SidecarMailForwardingRefused = "refused"
	// it asked to stop
	SidecarMailForwardingStopped = "stopped"
)

// What the person asked last (TaskKind). Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarMailForwardingTaskSendCode = "send_code"
	SidecarMailForwardingTaskConfirm  = "confirm"
	SidecarMailForwardingTaskDrop     = "drop_code"
	SidecarMailForwardingTaskSave     = "save"
	SidecarMailForwardingTaskTurnOff  = "turn_off"
)

// Called when forwarding changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailForwardingListener interface {
	MailForwardingChanged()
}

// An address or a category whose mail may go on. Never logged.
type SidecarMailForwardingSource struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarMailForwarding* kind
	Kind string `json:"kind"`
	// the person's name for it, "" for none
	Name    string `json:"name"`
	Address string `json:"address"`
	// chosen on this screen
	On bool `json:"on"`
	// its mail goes on now
	Forwards bool `json:"forwards"`
}

func (self *SidecarMailForwardingSource) rowKey() string {
	return self.Key
}

func (self *SidecarMailForwardingSource) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailForwardingSourceList struct {
	exportedList[*SidecarMailForwardingSource]
}

func NewSidecarMailForwardingSourceList() *SidecarMailForwardingSourceList {
	return &SidecarMailForwardingSourceList{
		exportedList: *newExportedList[*SidecarMailForwardingSource](),
	}
}

type SidecarMailForwardingSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// off, on or paused, "" until it was read
	StateId string `json:"state_id"`
	// the confirmed address, and since when
	To          string `json:"to"`
	SinceMillis int64  `json:"since_millis"`
	// refused or stopped, "" while it is not paused
	PausedReasonId string `json:"paused_reason_id"`
	// 0 where the pause has no time to show
	PausedMillis int64 `json:"paused_millis"`
	// the messages that went on today, the most a day, those that stayed here alone
	// because of it, and when the day ends
	TodayCount  int   `json:"today_count"`
	LimitCount  int   `json:"limit_count"`
	LeftCount   int   `json:"left_count"`
	ResetMillis int64 `json:"reset_millis"`

	// the address in the field: the confirmed one until the person changes it
	Address string `json:"address"`
	// it can't be one address, once something is in the field
	AddressInvalid bool `json:"address_invalid"`

	List      *SidecarListWindow               `json:"list"`
	Sources   *SidecarMailForwardingSourceList `json:"sources"`
	OnCount   int                              `json:"on_count"`
	CanSearch bool                             `json:"can_search"`
	Query     string                           `json:"query"`

	// the address a code waits for, "" for none, until when, and the wrong codes it
	// still takes
	CodeTo            string `json:"code_to"`
	CodeExpiresMillis int64  `json:"code_expires_millis"`
	TriesLeft         int    `json:"tries_left"`

	// SendCode, Confirm and DropCode, Save and TurnOff do something now. Ask the
	// person before SendCode and Save: copies of their mail leave the network
	CanSendCode bool `json:"can_send_code"`
	CanConfirm  bool `json:"can_confirm"`
	CanSave     bool `json:"can_save"`
	CanTurnOff  bool `json:"can_turn_off"`

	// what the last of them came to, nil for none, and which it was
	Task     *SidecarMailTask `json:"task"`
	TaskKind string           `json:"task_kind"`
}

type sidecarMailForwardingSource interface {
	readForwarding(ctx context.Context) (*sidecar.MailForwardStatus, error)
	// Does one thing, and answers what stands after it, nil where that is to be read.
	changeForwarding(ctx context.Context, request *sidecar.MailForwardRequest) (*sidecar.MailForwardStatus, error)
}

type sidecarMailForwardingSettings struct {
	View *sidecarViewSettings
	// From this many sources on they are searched and shown so many at a time
	// (DESIGN-UI.md, Size-adaptive display).
	LargeCount int
	// The digits of a code.
	CodeDigitCount int
}

func defaultSidecarMailForwardingSettings() *sidecarMailForwardingSettings {
	return &sidecarMailForwardingSettings{
		View:           defaultSidecarViewSettings(),
		LargeCount:     101,
		CodeDigitCount: sidecar.DefaultMailForwardSettings().CodeDigitCount,
	}
}

type sidecarMailForwardingState struct {
	read   sidecarRead
	status *sidecar.MailForwardStatus
	book   *sidecarDeskBook
	// what the person typed, while edited, and the sources they switched, by key
	edited  bool
	address string
	chosen  map[string]bool

	task     sidecarMailTask
	taskKind string

	rows  sidecarWindow[SidecarMailForwardingSource]
	query string
}

// Forwarding. Its methods return at once and are safe for concurrent use.
type SidecarMailForwardingViewController struct {
	*sidecarView[sidecarMailForwardingState]
	source   sidecarMailForwardingSource
	desk     *sidecarMailDesk
	settings *sidecarMailForwardingSettings

	// the view's goroutine's own
	reader   *sidecarReader[sidecarMailForwardingState, *sidecar.MailForwardStatus]
	sends    sidecarViewSends
	keeper   sidecarRowKeeper[SidecarMailForwardingSource]
	limit    int
	revision int64
}

func newSidecarMailForwardingViewController(
	ctx context.Context,
	source sidecarMailForwardingSource,
	desk *sidecarMailDesk,
	settings *sidecarMailForwardingSettings,
) *SidecarMailForwardingViewController {
	self := &SidecarMailForwardingViewController{
		source:   source,
		desk:     desk,
		settings: settings,
		limit:    settings.LargeCount - 1,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailForwardingState{}, sidecarViewHooks[sidecarMailForwardingState]{
		member: desk.source,
		left: func(state *sidecarMailForwardingState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
	})
	self.reader = &sidecarReader[sidecarMailForwardingState, *sidecar.MailForwardStatus]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailForwardingState) *sidecarRead { return &state.read },
		read:   source.readForwarding,
		set: func(state *sidecarMailForwardingState, status *sidecar.MailForwardStatus) bool {
			state.status = status
			self.workOut(state)
			return false
		},
	}
	return self
}

func (self *SidecarMailForwardingViewController) AddListener(listener SidecarMailForwardingListener) Sub {
	return self.listen(listener.MailForwardingChanged)
}

func (self *SidecarMailForwardingViewController) GetSnapshot() *SidecarMailForwardingSnapshot {
	return self.GetSnapshotSince(0)
}

// Forwarding as it is now, its sources as what changed since the version the app
// holds; 0 for none.
func (self *SidecarMailForwardingViewController) GetSnapshotSince(version int64) *SidecarMailForwardingSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarMailForwardingSnapshot{
		Version:        nowVersion,
		Read:           now.read.snapshot(),
		Address:        now.addressNow(),
		Sources:        NewSidecarMailForwardingSourceList(),
		Query:          now.query,
		CanSendCode:    now.canSendCode(),
		CanConfirm:     now.canChange() && now.status.Code != nil,
		CanSave:        now.canSave(),
		CanTurnOff:     now.canChange() && now.status.Address != "",
		AddressInvalid: now.addressNow() != "" && !sidecarMailForwardingAddress(now.addressNow()),
	}
	if status := now.status; status != nil {
		snapshot.StateId = sidecarMailForwardingStateOf(status)
		snapshot.To, snapshot.SinceMillis = sidecarMailLine(status.Address), status.VerifiedMillis
		snapshot.TodayCount, snapshot.LimitCount, snapshot.LeftCount = int(status.DayCount), int(status.DayMaxCount), int(status.DayLeftCount)
		snapshot.ResetMillis = status.DayEndMillis
		if status.Pause != sidecar.MailForwardRuns {
			// a later reason reads as a server's no
			snapshot.PausedReasonId, snapshot.PausedMillis = SidecarMailForwardingRefused, status.PauseMillis
			if status.Pause == sidecar.MailForwardPausedStopped {
				snapshot.PausedReasonId = SidecarMailForwardingStopped
			}
		}
		if status.Code != nil {
			snapshot.CodeTo, snapshot.CodeExpiresMillis, snapshot.TriesLeft = sidecarMailLine(status.Code.Address), status.Code.ExpiresMillis, status.Code.TriesLeft
		}
		snapshot.OnCount = len(now.sourcesOn())
		snapshot.CanSearch = self.settings.LargeCount <= len(status.Sources)
	}
	if now.task.state != SidecarMailTaskNone {
		snapshot.Task, snapshot.TaskKind = now.task.snapshot(), now.taskKind
	}
	var heldRows *sidecarWindow[SidecarMailForwardingSource]
	if held != nil {
		heldRows = &held.rows
	}
	snapshot.List = sidecarListWindowOf(&now.rows, heldRows, snapshot.Sources.Add)
	return snapshot
}

// The address as the person writes it.
func (self *SidecarMailForwardingViewController) EditAddress(address string) {
	self.do(func() {
		self.change(func(state *sidecarMailForwardingState) {
			state.edited, state.address = true, strings.TrimSpace(address)
			state.dropTask()
		})
	})
}

// Chooses whether the mail of the source key goes on, from the next Save or
// SendCode.
func (self *SidecarMailForwardingViewController) SetSource(key string, on bool) {
	self.do(func() {
		sidecarViewSet(self.sidecarView, func(state *sidecarMailForwardingState) {
			chosen := maps.Clone(state.chosen)
			if chosen == nil {
				chosen = map[string]bool{}
			}
			chosen[key] = on
			state.chosen = chosen
			state.dropTask()
			self.workOut(state)
		})
	})
}

// Shows the sources whose name or address matches alone; "" for all.
func (self *SidecarMailForwardingViewController) Search(query string) {
	self.do(func() {
		self.limit = self.settings.LargeCount - 1
		sidecarViewSet(self.sidecarView, func(state *sidecarMailForwardingState) {
			state.query = strings.TrimSpace(query)
			self.workOut(state)
		})
	})
}

func (self *SidecarMailForwardingViewController) LoadMore() {
	self.do(func() {
		if self.current().rows.hasOlder {
			self.limit += self.settings.LargeCount - 1
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

// Mails the address in the field a code, for the sources chosen: the person said
// yes to it. Pressed again after an approval it waited for, it sends that message.
func (self *SidecarMailForwardingViewController) SendCode() {
	self.do(func() {
		state := self.current()
		if state.canSendCode() {
			self.ask(SidecarMailForwardingTaskSendCode, &sidecar.MailForwardRequest{
				Action: sidecar.MailForwardActionSet, Address: state.addressNow(), Sources: state.sourcesOn(),
			})
		}
	})
}

// Takes the code the person read in the mail of that address. One that can't be a
// code costs no try.
func (self *SidecarMailForwardingViewController) Confirm(code string) {
	self.do(func() {
		if state := self.current(); !state.canChange() || state.status.Code == nil {
			return
		}
		code = strings.Join(strings.Fields(code), "")
		if len(code) != self.settings.CodeDigitCount || strings.ContainsFunc(code, func(r rune) bool { return r < '0' || '9' < r }) {
			self.setTask(SidecarMailForwardingTaskConfirm, sidecarMailTask{state: SidecarMailTaskRefused, errorId: SidecarMailErrorForwardCode})
			return
		}
		self.ask(SidecarMailForwardingTaskConfirm, &sidecar.MailForwardRequest{Action: sidecar.MailForwardActionConfirm, Code: code})
	})
}

// Drops the code that waits. What is forwarded goes on.
func (self *SidecarMailForwardingViewController) DropCode() {
	self.do(func() {
		if state := self.current(); state.canChange() && state.status.Code != nil {
			self.ask(SidecarMailForwardingTaskDrop, &sidecar.MailForwardRequest{Action: sidecar.MailForwardActionDrop})
		}
	})
}

// Has the mail of the sources chosen go on, and of no other: the person said yes
// to it.
func (self *SidecarMailForwardingViewController) Save() {
	self.do(func() {
		if state := self.current(); state.canSave() {
			self.ask(SidecarMailForwardingTaskSave, &sidecar.MailForwardRequest{Action: sidecar.MailForwardActionChange, Sources: state.sourcesOn()})
		}
	})
}

// Ends forwarding: the mail stays in the network. Another address, or this one
// again, takes a new code.
func (self *SidecarMailForwardingViewController) TurnOff() {
	self.do(func() {
		if state := self.current(); state.canChange() && state.status.Address != "" {
			self.ask(SidecarMailForwardingTaskTurnOff, &sidecar.MailForwardRequest{Action: sidecar.MailForwardActionEnd})
		}
	})
}

func (self *SidecarMailForwardingViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
	})
}

// Asks for one change, and shows what stands after it.
func (self *SidecarMailForwardingViewController) ask(kind string, request *sidecar.MailForwardRequest) {
	before := self.current().task
	self.setTask(kind, sidecarMailTask{state: SidecarMailTaskRunning})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecar.MailForwardStatus, error) {
		return self.source.changeForwarding(before.pressed(ctx), request)
	}, func(status *sidecar.MailForwardStatus, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarMailForwardingState) {
			state.task, state.taskKind = sidecarMailTaskOf(err), kind
			if err == nil && kind != SidecarMailForwardingTaskDrop {
				// what they chose is what stands, or what the code is for
				state.edited, state.address, state.chosen = false, "", nil
			}
			if err == nil && status != nil {
				state.status = status
			}
			self.workOut(state)
		})
		// what stands, whatever came of it: a wrong code costs a try
		self.reader.ask(false)
	})
}

func (self *SidecarMailForwardingViewController) setTask(kind string, task sidecarMailTask) {
	self.change(func(state *sidecarMailForwardingState) {
		state.task, state.taskKind = task, kind
	})
}

func (self *SidecarMailForwardingViewController) start() {
	self.revision = self.desk.current().inboxRevision
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.followDesk()
	self.reader.ask(false)
}

// The names of the categories come from the book, and mail that came in may have
// gone on, or paused it.
func (self *SidecarMailForwardingViewController) followDesk() {
	desk := self.desk.current()
	if desk.book != self.current().book {
		sidecarViewSet(self.sidecarView, func(state *sidecarMailForwardingState) {
			state.book = desk.book
			self.workOut(state)
		})
	}
	if desk.inboxRevision == self.revision {
		return
	}
	self.revision = desk.inboxRevision
	if status := self.current().status; status != nil && status.Address != "" {
		self.reader.ask(false)
	}
}

// What an earlier press came to says nothing about what is written now. One that
// runs, and one that waits for an approval, stay.
func (self *sidecarMailForwardingState) dropTask() {
	switch self.task.state {
	case SidecarMailTaskRunning, SidecarMailTaskWaiting:
	default:
		self.task, self.taskKind = sidecarMailTask{}, ""
	}
}

func (self *sidecarMailForwardingState) canChange() bool {
	return self.status != nil && self.read.answered && !self.read.failed && !self.read.offline && self.read.hidden == "" && !self.task.running()
}

// The address in the field.
func (self *sidecarMailForwardingState) addressNow() string {
	switch {
	case self.edited:
		return self.address
	case self.status == nil:
		return ""
	case self.status.Address != "":
		return self.status.Address
	case self.status.Code != nil:
		return self.status.Code.Address
	}
	return ""
}

func sidecarMailForwardingKey(source *sidecar.MailForwardSource) string {
	if source.Label != "" {
		return SidecarMailForwardingCategory + ":" + source.Label
	}
	return SidecarMailForwardingAddress + ":" + strings.ToLower(source.Address)
}

// Whether source is chosen: as the person switched it, else as it stands, else as
// the code that waits has it, else the first address, whole.
func (self *sidecarMailForwardingState) sourceOn(source *sidecar.MailForwardSource) bool {
	if on, ok := self.chosen[sidecarMailForwardingKey(source)]; ok {
		return on
	}
	switch {
	case self.status.Address != "":
		return source.On
	case self.status.Code != nil && source.Label != "":
		return slices.Contains(self.status.Code.Burners, source.Label)
	case self.status.Code != nil:
		return slices.Contains(self.status.Code.Addresses, source.Address)
	}
	return source == self.status.Sources[0] && source.Kind == sidecar.MailForwardSourceAddress
}

// The sources chosen, as the core takes them.
func (self *sidecarMailForwardingState) sourcesOn() []string {
	sources := []string{}
	for _, source := range self.status.Sources {
		if !self.sourceOn(source) {
			continue
		}
		if source.Label != "" {
			sources = append(sources, source.Label)
		} else {
			sources = append(sources, source.Address)
		}
	}
	return sources
}

// A code is for another address, or for the same one after a pause.
func (self *sidecarMailForwardingState) canSendCode() bool {
	return self.canChange() && sidecarMailForwardingAddress(self.addressNow()) && 0 < len(self.sourcesOn()) &&
		(self.status.Pause != sidecar.MailForwardRuns || !strings.EqualFold(self.addressNow(), self.status.Address))
}

func (self *sidecarMailForwardingState) canSave() bool {
	return self.canChange() && self.status.Address != "" && self.status.Pause == sidecar.MailForwardRuns &&
		strings.EqualFold(self.addressNow(), self.status.Address) && 0 < len(self.sourcesOn()) &&
		slices.ContainsFunc(self.status.Sources, func(source *sidecar.MailForwardSource) bool { return self.sourceOn(source) != source.On })
}

// Whether text can be one address. Which addresses take mail the core says.
func sidecarMailForwardingAddress(text string) bool {
	local, domain, ok := strings.Cut(text, "@")
	return ok && local != "" && strings.Contains(strings.Trim(domain, "."), ".") && !strings.ContainsAny(text, " \t\r\n,;<>\"") && !strings.Contains(domain, "@")
}

// Works out the rows that show, in a state that is being changed.
func (self *SidecarMailForwardingViewController) workOut(state *sidecarMailForwardingState) {
	if state.status == nil {
		return
	}
	names := map[string]string{}
	if state.book != nil {
		for _, category := range state.book.categories {
			names[SidecarMailForwardingCategory+":"+category.label] = category.name()
		}
		for _, address := range state.book.addresses {
			names[SidecarMailForwardingAddress+":"+strings.ToLower(address.address)] = address.displayName
		}
	}
	large := self.settings.LargeCount <= len(state.status.Sources)
	rows := []*SidecarMailForwardingSource{}
	for _, source := range state.status.Sources {
		row := &SidecarMailForwardingSource{
			Key: sidecarMailForwardingKey(source), Kind: SidecarMailForwardingAddress, Address: source.Address,
			On: state.sourceOn(source), Forwards: source.On,
		}
		row.Name = sidecarMailLine(names[row.Key])
		if source.Label != "" {
			row.Kind = SidecarMailForwardingCategory
		}
		if !large || state.query == "" || sidecarMailMatches(strings.ToLower(state.query), row.Name, row.Address) {
			rows = append(rows, row)
		}
	}
	count := len(rows)
	if large {
		rows = rows[:min(count, self.limit)]
	}
	state.rows = self.keeper.keep(&state.rows, rows, count)
}
