//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_mail_address_view_controller.go -- the part Email address of an
// agent's page (DESIGN-UI.md T8): the address of the agent, <its name>@<the
// network's domain>, which the person makes and deletes.
//
// It is the person's own address as any other is: its mail comes to their Burner,
// in an inbox of its own (Edit inbox deletes it too), and is a stranger's words to
// the agent. The agent can ask for it by itself, and a person decides then.

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// How an agent's address stands (SidecarAgentMailAddressSnapshot.StateId). Keep
// these untyped so gomobile exports them on every app platform.
const (
	// the network has no mail: draw nothing
	SidecarAgentMailAddressNoMail = "no_mail"
	// it has none, and Create makes Address
	SidecarAgentMailAddressNone = "none"
	SidecarAgentMailAddressOwn  = "own"
	// Address is another address of the network
	SidecarAgentMailAddressTaken = "taken"
	// no address can have the agent's name
	SidecarAgentMailAddressRefused = "refused"
)

// What the person asked last (TaskKind). Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarAgentMailAddressTaskCreate = "create"
	SidecarAgentMailAddressTaskDelete = "delete"
)

// Called when the agent's address changed. Read GetSnapshot; the call says nothing
// more, and comes on a Go thread.
type SidecarAgentMailAddressListener interface {
	AgentMailAddressChanged()
}

type SidecarAgentMailAddressSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarAgentMailAddress* value, "" until it is known
	StateId string `json:"state_id"`
	// the address, or the one that Create makes. Never logged
	Address string `json:"address"`

	// Create and Delete do something now. Ask the person before either
	CanCreate bool `json:"can_create"`
	CanDelete bool `json:"can_delete"`

	// what the last of them came to, nil for none, and which it was
	Task     *SidecarMailTask `json:"task"`
	TaskKind string           `json:"task_kind"`
}

type sidecarAgentMailAddressSource interface {
	// Makes the address of the member's agent of this name.
	createAgentAddress(ctx context.Context, name string) error
	// Deletes an address of the person's.
	deleteInbox(ctx context.Context, address string) error
}

type sidecarAgentMailAddressSettings struct {
	View *sidecarViewSettings
}

func defaultSidecarAgentMailAddressSettings() *sidecarAgentMailAddressSettings {
	return &sidecarAgentMailAddressSettings{
		View: defaultSidecarViewSettings(),
	}
}

type sidecarAgentMailAddressState struct {
	bookRead sidecarRead
	book     *sidecarDeskBook

	task     sidecarMailTask
	taskKind string
	// an act ended, and the desk's count by then: a book above it was read after
	ended      bool
	endedCount int64
}

// The email address of one agent. Its methods return at once and are safe for
// concurrent use.
type SidecarAgentMailAddressViewController struct {
	*sidecarView[sidecarAgentMailAddressState]
	source sidecarAgentMailAddressSource
	desk   *sidecarMailDesk
	name   string

	// the view's goroutine's own
	sends sidecarViewSends
}

func newSidecarAgentMailAddressViewController(
	ctx context.Context,
	source sidecarAgentMailAddressSource,
	desk *sidecarMailDesk,
	name string,
	settings *sidecarAgentMailAddressSettings,
) *SidecarAgentMailAddressViewController {
	self := &SidecarAgentMailAddressViewController{
		source: source,
		desk:   desk,
		name:   name,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarAgentMailAddressState{}, sidecarViewHooks[sidecarAgentMailAddressState]{
		member: desk.source,
		left: func(state *sidecarAgentMailAddressState) {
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

func (self *SidecarAgentMailAddressViewController) AddListener(listener SidecarAgentMailAddressListener) Sub {
	return self.listen(listener.AgentMailAddressChanged)
}

func (self *SidecarAgentMailAddressViewController) GetSnapshot() *SidecarAgentMailAddressSnapshot {
	now, version, _ := self.since(0)
	snapshot := &SidecarAgentMailAddressSnapshot{
		Version: version,
		Read:    now.bookRead.snapshot(),
	}
	snapshot.StateId, snapshot.Address = now.stands(self.name)
	snapshot.CanCreate = now.free() && snapshot.StateId == SidecarAgentMailAddressNone
	snapshot.CanDelete = now.free() && snapshot.StateId == SidecarAgentMailAddressOwn
	if snapshot.Read.State == SidecarReadContent && snapshot.StateId == "" {
		missing := sidecarRead{failed: true, errorId: now.book.notMine()}
		snapshot.Read = missing.snapshot()
	}
	if now.task.state != SidecarMailTaskNone {
		snapshot.Task, snapshot.TaskKind = now.task.snapshot(), now.taskKind
	}
	return snapshot
}

// Makes the agent's address: the person said yes to it. Pressed again after an
// approval it waited for, it makes that one.
func (self *SidecarAgentMailAddressViewController) Create() {
	self.do(func() {
		state := self.current()
		if stateId, _ := state.stands(self.name); state.free() && stateId == SidecarAgentMailAddressNone {
			self.ask(SidecarAgentMailAddressTaskCreate, func(ctx context.Context) error {
				return self.source.createAgentAddress(ctx, self.name)
			})
		}
	})
}

// Deletes the agent's address, which the person confirmed: mail to it is refused
// from then on, and what came stays.
func (self *SidecarAgentMailAddressViewController) Delete() {
	self.do(func() {
		state := self.current()
		if stateId, address := state.stands(self.name); state.free() && stateId == SidecarAgentMailAddressOwn {
			self.ask(SidecarAgentMailAddressTaskDelete, func(ctx context.Context) error {
				return self.source.deleteInbox(ctx, address)
			})
		}
	})
}

func (self *SidecarAgentMailAddressViewController) Refresh() {
	self.do(self.desk.retry)
}

func (self *SidecarAgentMailAddressViewController) ask(kind string, write func(ctx context.Context) error) {
	before := self.current().task
	self.change(func(state *sidecarAgentMailAddressState) {
		state.task, state.taskKind = sidecarMailTask{state: SidecarMailTaskRunning}, kind
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, write(before.pressed(ctx))
	}, func(answered bool, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		self.change(func(state *sidecarAgentMailAddressState) {
			state.task = sidecarMailTaskOf(err)
			state.ended, state.endedCount = true, self.desk.current().bookAskCount
		})
		self.desk.readBook()
		self.followDesk()
	})
}

func (self *SidecarAgentMailAddressViewController) followDesk() {
	desk := self.desk.current()
	self.change(func(state *sidecarAgentMailAddressState) {
		state.bookRead, state.book = desk.bookRead, desk.book
		if state.ended && state.endedCount < desk.bookAnswerCount {
			state.ended = false
		}
	})
}

// The address of the agent of this name, and how it stands: "" while the book does
// not say whose the addresses are.
func (self *sidecarAgentMailAddressState) stands(name string) (stateId string, address string) {
	if self.book == nil || self.book.notMine() != "" {
		return "", ""
	}
	zone := self.book.zone()
	if zone == "" {
		return SidecarAgentMailAddressNoMail, ""
	}
	address = name + "@" + zone
	for _, held := range self.book.addresses {
		if strings.EqualFold(held.address, address) {
			if held.mine && held.kind == sidecarDeskKindAgent {
				return SidecarAgentMailAddressOwn, held.address
			}
			return SidecarAgentMailAddressTaken, address
		}
	}
	if self.book.group(address) != nil {
		return SidecarAgentMailAddressTaken, address
	}
	if sidecar.ValidateNewMailLocalPart(name) != nil {
		return SidecarAgentMailAddressRefused, ""
	}
	return SidecarAgentMailAddressNone, address
}

// Nothing runs, and the book is of after the last act.
func (self *sidecarAgentMailAddressState) free() bool {
	return self.bookRead.answered && !self.bookRead.failed && !self.bookRead.offline && self.bookRead.hidden == "" && !self.task.running() && !self.ended
}
