//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_inbox_edit_view_controller.go -- Edit inbox (DESIGN-UI.md B9,
// UI-90): what the person calls one of their inboxes, whether All inboxes takes
// its mail, and Delete address.
//
//   - Only an address of the person's own is deleted here, their agent's too, whose
//     page may be gone (sidecar_agent_mail_address_view_controller.go): admin@
//     stays, and a group is deleted on its own page (B16).
//   - Delete is confirmed for the address that was shown, and is made for that one
//     alone. It passes the approval gate, is asked once, and only the person asks
//     again.
//   - What is typed is the person's until it is saved: a new book does not replace
//     it.

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// What was asked of an inbox (SidecarMailInboxEditSnapshot.Act). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarMailInboxActNone   = ""
	SidecarMailInboxActSave   = "save"
	SidecarMailInboxActDelete = "delete"
)

// Called when the inbox changed. Read GetSnapshot; the call says nothing more, and
// comes on a Go thread.
type SidecarMailInboxEditListener interface {
	MailInboxEditChanged()
}

type SidecarMailInboxEditSnapshot struct {
	Version int64 `json:"version"`
	// of the book. empty: the person has no such inbox
	Read    *SidecarReadState `json:"read"`
	Address string            `json:"address"`
	// a SidecarMailInbox* value
	Kind string `json:"kind"`

	// what the person calls it, as they type it; "" for its address
	Name string `json:"name"`
	// Rises when Name was set for the person and not by them: the app sets its
	// field to Name then, and at no other time.
	FillNumber   int64 `json:"fill_number"`
	InAllInboxes bool  `json:"in_all_inboxes"`
	// the two can be changed, else why not, "" where that is not known
	CanEdit         bool   `json:"can_edit"`
	SettingsErrorId string `json:"settings_error_id"`
	// there is a change to save
	CanSave bool `json:"can_save"`

	CanDelete bool `json:"can_delete"`
	// it is the person's one address, which the question before Delete says
	Only bool `json:"only"`
	// deleted on this screen
	Deleted bool `json:"deleted"`

	// a SidecarMailInboxAct* value, and what it came to
	Act  string           `json:"act"`
	Task *SidecarMailTask `json:"task"`
}

type sidecarMailInboxEditSource interface {
	setPreference(ctx context.Context, address string, change *sidecarDeskPreferenceChange) error
	// Deletes an address of the person's own, refused where it is not one by now.
	deleteInbox(ctx context.Context, address string) error
}

type sidecarMailInboxEditSettings struct {
	View *sidecarViewSettings
}

func defaultSidecarMailInboxEditSettings() *sidecarMailInboxEditSettings {
	return &sidecarMailInboxEditSettings{
		View: defaultSidecarViewSettings(),
	}
}

// An inbox whose settings are the person's to change.
type sidecarDeskOwnInbox struct {
	sidecarDeskInbox
	preference sidecarDeskPreference
	// it is the person's one address
	only bool
}

type sidecarMailInboxEditState struct {
	address  string
	bookRead sidecarRead
	book     *sidecarDeskBook
	// the book is of now
	current bool
	// the inbox that shows, as the book had it last: it stays while its own Delete
	// is answered
	inbox   *sidecarDeskOwnInbox
	deleted bool

	name         string
	fillNumber   int64
	inAllInboxes bool
	// the person changed one of the two, and that it was saved, with the desk's
	// count by then: a book above it was read after
	edited     bool
	saved      bool
	savedCount int64

	act  string
	task sidecarMailTask
}

// Edit inbox. Its methods return at once and are safe for concurrent use.
type SidecarMailInboxEditViewController struct {
	*sidecarView[sidecarMailInboxEditState]
	source sidecarMailInboxEditSource
	desk   *sidecarMailDesk

	// the view's goroutine's own
	sends sidecarViewSends
	// counts what is asked and each inbox shown: the answer of an earlier one is
	// dropped
	actNumber int64
}

func newSidecarMailInboxEditViewController(
	ctx context.Context,
	source sidecarMailInboxEditSource,
	desk *sidecarMailDesk,
	settings *sidecarMailInboxEditSettings,
) *SidecarMailInboxEditViewController {
	self := &SidecarMailInboxEditViewController{
		source: source,
		desk:   desk,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailInboxEditState{}, sidecarViewHooks[sidecarMailInboxEditState]{
		member: desk.source,
		left: func(state *sidecarMailInboxEditState) {
			state.bookRead.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.keep(self.desk.follow(func() {
				self.do(self.followDesk)
			}))
			self.followDesk()
		},
	})
	return self
}

func (self *SidecarMailInboxEditViewController) AddListener(listener SidecarMailInboxEditListener) Sub {
	return self.listen(listener.MailInboxEditChanged)
}

func (self *SidecarMailInboxEditViewController) GetSnapshot() *SidecarMailInboxEditSnapshot {
	now, version, _ := self.since(0)
	snapshot := &SidecarMailInboxEditSnapshot{
		Version:      version,
		Read:         now.bookRead.snapshot(),
		Address:      now.address,
		Name:         now.name,
		FillNumber:   now.fillNumber,
		InAllInboxes: now.inAllInboxes,
		CanEdit:      now.canEdit(),
		CanSave:      now.canSave(),
		CanDelete:    now.canDelete(),
		Deleted:      now.deleted,
		Act:          now.act,
		Task:         now.task.snapshot(),
	}
	if now.inbox != nil {
		snapshot.Address = now.inbox.address
		snapshot.Kind = now.inbox.kind
		snapshot.Only = now.inbox.only
	} else if snapshot.Read.State == SidecarReadContent {
		snapshot.Read.State = SidecarReadEmpty
		if code := now.book.inboxesMissing(); code != "" {
			missing := sidecarRead{failed: true, errorId: code}
			snapshot.Read = missing.snapshot()
		}
	}
	if now.book != nil {
		snapshot.SettingsErrorId = now.book.unavailable[sidecarDeskPartInboxSettings]
	}
	return snapshot
}

// Shows the inbox at an address.
func (self *SidecarMailInboxEditViewController) ShowInbox(address string) {
	self.do(func() {
		if address == "" || strings.EqualFold(self.current().address, address) {
			return
		}
		self.actNumber += 1
		self.change(func(state *sidecarMailInboxEditState) {
			*state = sidecarMailInboxEditState{address: address, bookRead: state.bookRead, book: state.book, fillNumber: state.fillNumber + 1}
		})
		self.followDesk()
	})
}

// The name typed; "" for the address itself.
func (self *SidecarMailInboxEditViewController) EditName(text string) {
	self.edit(func(state *sidecarMailInboxEditState) { state.name = text })
}

func (self *SidecarMailInboxEditViewController) SetInAllInboxes(inAllInboxes bool) {
	self.edit(func(state *sidecarMailInboxEditState) { state.inAllInboxes = inAllInboxes })
}

func (self *SidecarMailInboxEditViewController) edit(edit func(state *sidecarMailInboxEditState)) {
	self.do(func() {
		state := self.current()
		if state.act == SidecarMailInboxActSave && state.task.running() {
			// it is saved as it was: the field takes that name back
			self.change(func(state *sidecarMailInboxEditState) {
				state.fillNumber += 1
			})
			return
		}
		if !state.canEdit() {
			return
		}
		self.change(func(state *sidecarMailInboxEditState) {
			edit(state)
			state.edited = true
			state.saved = false
			if state.act == SidecarMailInboxActSave {
				state.act, state.task = SidecarMailInboxActNone, sidecarMailTask{}
			}
		})
	})
}

// Saves what the person changed, and that alone.
func (self *SidecarMailInboxEditViewController) Save() {
	self.do(func() {
		state := self.current()
		if !state.canSave() {
			return
		}
		address := state.inbox.address
		change := state.changed()
		self.ask(SidecarMailInboxActSave, func(ctx context.Context) error {
			return self.source.setPreference(ctx, address, change)
		}, func(state *sidecarMailInboxEditState) {
			state.saved = true
			state.savedCount = self.desk.current().bookAskCount
		})
	})
}

// Deletes the address: new mail to it is refused, and what came stays. The person
// confirmed it for this one.
func (self *SidecarMailInboxEditViewController) Delete(address string) {
	self.do(func() {
		state := self.current()
		if !state.canDelete() || state.inbox.address != address {
			return
		}
		self.ask(SidecarMailInboxActDelete, func(ctx context.Context) error {
			return self.source.deleteInbox(ctx, address)
		}, func(state *sidecarMailInboxEditState) {
			state.deleted = true
		})
	})
}

// What the last act came to was seen.
func (self *SidecarMailInboxEditViewController) DismissTask() {
	self.do(func() {
		self.change(func(state *sidecarMailInboxEditState) {
			if !state.task.running() {
				state.act, state.task = SidecarMailInboxActNone, sidecarMailTask{}
			}
		})
	})
}

// Reads the inbox again, for the person's Retry.
func (self *SidecarMailInboxEditViewController) Refresh() {
	self.do(self.desk.retry)
}

// Asks for one thing. done takes that it was made into the state.
func (self *SidecarMailInboxEditViewController) ask(
	act string,
	write func(ctx context.Context) error,
	done func(state *sidecarMailInboxEditState),
) {
	self.actNumber += 1
	number := self.actNumber
	before := self.current().task
	self.change(func(state *sidecarMailInboxEditState) {
		state.act = act
		state.task = sidecarMailTask{state: SidecarMailTaskRunning}
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, write(before.pressed(ctx))
	}, func(answered bool, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		if number == self.actNumber {
			self.change(func(state *sidecarMailInboxEditState) {
				state.task = sidecarMailTaskOf(err)
				if state.task.state == SidecarMailTaskDone {
					done(state)
				}
			})
		}
		self.desk.readBook()
		self.followDesk()
	})
}

// Takes what the desk says now.
func (self *SidecarMailInboxEditViewController) followDesk() {
	desk := self.desk.current()
	self.change(func(state *sidecarMailInboxEditState) {
		state.bookRead = desk.bookRead
		state.book = desk.book
		state.current = desk.bookRead.answered && !desk.bookRead.failed && !desk.bookRead.offline
		if state.address == "" || state.book == nil {
			return
		}
		if state.book.inboxesMissing() != "" {
			// it does not say what became of the inbox
			state.current = false
			return
		}
		inbox := state.book.ownInbox(state.address)
		deleting := state.act == SidecarMailInboxActDelete && state.inbox != nil
		switch {
		case inbox != nil:
			// a book on its way as it was deleted has it still
			state.inbox = inbox
		case state.deleted || deleting && state.task.running():
			// the book may see the deletion before its answer comes
		case deleting && state.task.state == SidecarMailTaskUnknown:
			if desk.bookCurrent {
				// no answer came, and it is gone
				state.deleted = true
				state.task = sidecarMailTask{state: SidecarMailTaskDone}
			}
		default:
			state.inbox = nil
		}
		if inbox == nil {
			return
		}
		if state.saved && state.savedCount < desk.bookAnswerCount {
			state.edited = false
			state.saved = false
		}
		if state.edited {
			return
		}
		if state.name != inbox.preference.displayName {
			state.name = inbox.preference.displayName
			state.fillNumber += 1
		}
		state.inAllInboxes = inbox.preference.inAllInboxes
	})
}

// The code of why the book does not say which inboxes are the person's, "" where
// it does.
func (self *sidecarDeskBook) inboxesMissing() string {
	if code := self.notMine(); code != "" {
		return code
	}
	return self.unavailable[sidecarDeskPartGroups]
}

// The inbox at an address, nil where its settings are not the person's.
func (self *sidecarDeskBook) ownInbox(address string) *sidecarDeskOwnInbox {
	if self == nil {
		return nil
	}
	own := 0
	for _, held := range self.addresses {
		if held.mine && held.kind == sidecarDeskKindId {
			own += 1
		}
	}
	for _, held := range self.addresses {
		if !held.mine || !strings.EqualFold(held.address, address) {
			continue
		}
		inbox := &sidecarDeskOwnInbox{
			sidecarDeskInbox: sidecarDeskInbox{address: held.address, known: held.known}, preference: held.sidecarDeskPreference,
		}
		switch held.kind {
		case sidecarDeskKindId:
			inbox.kind = SidecarMailInboxOwn
			if own == 1 {
				inbox.kind = SidecarMailInboxMain
				inbox.only = true
			}
		case sidecarDeskKindAgent:
			inbox.kind = SidecarMailInboxAgent
		case sidecarDeskKindAdmin:
			inbox.kind = SidecarMailInboxAdmin
		default:
			return nil
		}
		return inbox
	}
	if group := self.group(address); group != nil && slices.ContainsFunc(group.members, func(member *sidecarDeskMember) bool { return member.me }) {
		return &sidecarDeskOwnInbox{
			sidecarDeskInbox: sidecarDeskInbox{kind: SidecarMailInboxGroup, address: group.address, known: group.known},
			preference:       group.sidecarDeskPreference,
		}
	}
	return nil
}

func (self *sidecarMailInboxEditState) free() bool {
	return self.inbox != nil && self.current && !self.deleted && !self.task.running()
}

func (self *sidecarMailInboxEditState) canEdit() bool {
	return self.free() && !self.book.misses(sidecarDeskPartInboxSettings)
}

func (self *sidecarMailInboxEditState) canSave() bool {
	return self.canEdit() && self.edited && !self.saved && self.changed() != nil
}

func (self *sidecarMailInboxEditState) canDelete() bool {
	return self.free() && self.inbox.deletable()
}

// It is an address of the person's own, or of their agent.
func (self *sidecarDeskOwnInbox) deletable() bool {
	return self != nil && (self.kind == SidecarMailInboxMain || self.kind == SidecarMailInboxOwn || self.kind == SidecarMailInboxAgent)
}

// What the person changed of the inbox, nil for nothing.
func (self *sidecarMailInboxEditState) changed() *sidecarDeskPreferenceChange {
	change := &sidecarDeskPreferenceChange{}
	if name := sidecarMailLine(self.name); name != self.inbox.preference.displayName {
		change.displayName = &name
	}
	if inAllInboxes := self.inAllInboxes; inAllInboxes != self.inbox.preference.inAllInboxes {
		change.inAllInboxes = &inAllInboxes
	}
	if change.displayName == nil && change.inAllInboxes == nil {
		return nil
	}
	return change
}
