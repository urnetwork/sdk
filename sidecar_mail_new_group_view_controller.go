//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_new_group_view_controller.go -- New group (DESIGN-UI.md B15): its
// address, checked as it is typed, what the person calls it, whether others can
// see it, and its people.
//
// Only a network whose mail this device can change makes one: on a device that
// is paired with the mail's receiver, or whose mail is elsewhere, the screen says
// so before anything is typed. A group is made once for each press, and one that
// needs an approval is left to a second press.

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// Called when the screen changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarNewGroupListener interface {
	NewGroupChanged()
}

// A group that was made.
type SidecarMailNewGroup struct {
	Address string `json:"address"`
	// those who could not be added, among PeopleRows with why; the group stands,
	// and its own screen adds them
	FailedCount int `json:"failed_count"`
}

type SidecarNewGroupSnapshot struct {
	Version int64 `json:"version"`
	// of the book
	Read *SidecarReadState `json:"read"`
	// where the mail is, nil where that is not told
	Receiver *SidecarMailReceiver `json:"receiver"`
	// a group can be made from this device: without it no form shows
	Offered bool                `json:"offered"`
	Form    *SidecarAddressForm `json:"form"`
	Private bool                `json:"private"`
	People  *SidecarMailPeople  `json:"people"`

	PeopleList *SidecarListWindow     `json:"people_list"`
	PeopleRows *SidecarMailPersonList `json:"people_rows"`
	// Create works, for what the form and the people say together
	CanCreate bool `json:"can_create"`
	// nil until one was made
	Created *SidecarMailNewGroup `json:"created"`
}

// A group to be made.
type sidecarDeskNewGroup struct {
	localPart string
	name      string
	private   bool
	memberIds []string
}

type sidecarDeskCreatedGroup struct {
	repoId string
	people []sidecarDeskPersonAnswer
}

// What New group asks for.
type sidecarNewGroupSource interface {
	sidecarMailPeopleSource
	checkAddress(ctx context.Context, localPart string) (*sidecarDeskAddressCheck, error)
	createGroup(ctx context.Context, group *sidecarDeskNewGroup) (*sidecarDeskCreatedGroup, error)
}

type sidecarNewGroupSettings struct {
	View   *sidecarViewSettings
	Form   *sidecarAddressFormSettings
	People *sidecarMailPeopleSettings
}

func defaultSidecarNewGroupSettings() *sidecarNewGroupSettings {
	return &sidecarNewGroupSettings{
		View:   defaultSidecarViewSettings(),
		Form:   defaultSidecarAddressFormSettings(),
		People: defaultSidecarMailPeopleSettings(),
	}
}

type sidecarNewGroupState struct {
	bookRead sidecarRead
	book     *sidecarDeskBook
	form     sidecarAddressFormState
	private  bool
	people   sidecarMailPeopleState
	created  *SidecarMailNewGroup
}

// Makes a group where the form makes an address.
type sidecarNewGroupForm struct {
	source sidecarNewGroupSource

	stateLock sync.Mutex
	// what the person pressed Create for, and what came of it
	asked   *sidecarDeskNewGroup
	created *sidecarDeskCreatedGroup
}

func (self *sidecarNewGroupForm) checkAddress(ctx context.Context, localPart string) (*sidecarDeskAddressCheck, error) {
	return self.source.checkAddress(ctx, localPart)
}

func (self *sidecarNewGroupForm) createAddress(ctx context.Context, localPart string, pending func(approvalId string)) (string, error) {
	asked := func() *sidecarDeskNewGroup {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.asked
	}()
	created, err := self.source.createGroup(ctx, asked)
	if err != nil {
		return "", err
	}
	if created == nil {
		return "", &sidecarMailRefusal{unknown: true}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.created = created
	return localPart, nil
}

func (self *sidecarNewGroupForm) withdrawApproval(approvalId string) bool {
	return true
}

// New group. Its methods return at once and are safe for concurrent use.
type SidecarNewGroupViewController struct {
	*sidecarView[sidecarNewGroupState]
	desk     *sidecarMailDesk
	settings *sidecarNewGroupSettings
	making   *sidecarNewGroupForm

	// the view's goroutine's own
	form   *sidecarAddressFormModel[sidecarNewGroupState]
	people *sidecarMailPeopleModel[sidecarNewGroupState]
	name   string
	// the person was chosen once: they can let themselves go
	selfChosen bool
}

func newSidecarNewGroupViewController(
	ctx context.Context,
	source sidecarNewGroupSource,
	desk *sidecarMailDesk,
	settings *sidecarNewGroupSettings,
) *SidecarNewGroupViewController {
	self := &SidecarNewGroupViewController{
		desk:     desk,
		settings: settings,
		making:   &sidecarNewGroupForm{source: source},
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarNewGroupState{}, sidecarViewHooks[sidecarNewGroupState]{
		member: desk.source,
		left: func(state *sidecarNewGroupState) {
			state.bookRead.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop: func() {
			self.people.stop()
		},
	})
	self.form = newSidecarAddressFormModel(self.sidecarView, sidecarAddressFormConfig[sidecarNewGroupState]{
		source: self.making, settings: settings.Form,
		formOf:   func(state *sidecarNewGroupState) *sidecarAddressFormState { return &state.form },
		answered: self.answered,
	})
	self.people = &sidecarMailPeopleModel[sidecarNewGroupState]{
		view: self.sidecarView, source: source, settings: settings.People,
		stateOf: func(state *sidecarNewGroupState) *sidecarMailPeopleState { return &state.people },
		bookOf:  func(state *sidecarNewGroupState) *sidecarDeskBook { return state.book },
		groupOf: func(state *sidecarNewGroupState) *sidecarDeskGroup { return nil },
		openOf:  func(state *sidecarNewGroupState) bool { return true },
		answered: func() {
			self.chooseSelf()
		},
	}
	return self
}

func (self *SidecarNewGroupViewController) AddListener(listener SidecarNewGroupListener) Sub {
	return self.listen(listener.NewGroupChanged)
}

func (self *SidecarNewGroupViewController) GetSnapshot() *SidecarNewGroupSnapshot {
	return self.GetSnapshotSince(0)
}

// The screen as it is now, its rows as what changed since the version the app
// holds; 0 for none.
func (self *SidecarNewGroupViewController) GetSnapshotSince(version int64) *SidecarNewGroupSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarNewGroupSnapshot{
		Version:    nowVersion,
		Read:       now.bookRead.snapshot(),
		Offered:    now.offered(),
		Form:       now.form.snapshot(),
		Private:    now.private,
		People:     self.people.snapshot(now),
		PeopleRows: NewSidecarMailPersonList(),
		Created:    now.created,
	}
	if now.book != nil {
		snapshot.Receiver = now.book.place.receiverOf(nil)
	}
	snapshot.CanCreate = now.canCreate(snapshot.People.Scope)
	var heldPeople *sidecarWindow[SidecarMailPerson]
	if held != nil {
		heldPeople = &held.people.rows
	}
	snapshot.PeopleList = sidecarListWindowOf(&now.people.rows, heldPeople, snapshot.PeopleRows.Add)
	return snapshot
}

// The name before the @, as it is typed.
func (self *SidecarNewGroupViewController) EditAddress(text string) {
	self.do(func() {
		if self.current().offered() && self.current().created == nil {
			self.form.edit(text)
		}
	})
}

// What the person calls the group; "" for its address.
func (self *SidecarNewGroupViewController) EditName(text string) {
	self.do(func() {
		if !self.current().form.creating {
			self.name = strings.TrimSpace(text)
		}
	})
}

func (self *SidecarNewGroupViewController) SetPrivate(private bool) {
	self.do(func() {
		self.change(func(state *sidecarNewGroupState) {
			if !state.form.creating && state.created == nil {
				state.private = private
			}
		})
	})
}

// Chooses a person for the group, or lets them go.
func (self *SidecarNewGroupViewController) ChoosePerson(memberId string, chosen bool) {
	memberId = idTextOf(memberId)
	self.do(func() {
		if state := self.current(); !state.form.creating && state.created == nil {
			self.people.choose(memberId, chosen)
		}
	})
}

func (self *SidecarNewGroupViewController) SearchPeople(query string) {
	self.do(func() {
		self.people.search(query)
	})
}

func (self *SidecarNewGroupViewController) LoadMorePeople() {
	self.do(self.people.loadMore)
}

// Makes the group, and adds those who are chosen.
func (self *SidecarNewGroupViewController) Create() {
	self.do(func() {
		state := self.current()
		if !state.canCreate(self.people.scope(state)) {
			return
		}
		asked := &sidecarDeskNewGroup{localPart: state.form.text, name: self.name, private: state.private, memberIds: self.people.chosen()}
		func() {
			self.making.stateLock.Lock()
			defer self.making.stateLock.Unlock()
			self.making.asked = asked
			self.making.created = nil
		}()
		self.form.create(false)
	})
}

// Reads everything again, for the person's Retry.
func (self *SidecarNewGroupViewController) Refresh() {
	self.do(func() {
		self.desk.retry()
		self.people.read(true)
		self.form.checkAgain()
	})
}

func (self *SidecarNewGroupViewController) start() {
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.followDesk()
	self.form.checkAgain()
}

func (self *SidecarNewGroupViewController) followDesk() {
	desk := self.desk.current()
	sidecarViewSet(self.sidecarView, func(state *sidecarNewGroupState) {
		state.bookRead = desk.bookRead
		state.book = desk.book
		self.people.workOut(state)
	})
	self.people.follow()
	self.chooseSelf()
}

// Chooses the person once, as soon as it is known who they are.
func (self *SidecarNewGroupViewController) chooseSelf() {
	state := self.current()
	if personId := state.book.selfId(); !self.selfChosen && personId != "" && self.people.scope(state) != SidecarMailPeopleUnknown {
		self.selfChosen = true
		self.people.choose(personId, true)
	}
}

// Create ended: address is the name of the group that was made, "" where none was
// or that is not known.
func (self *SidecarNewGroupViewController) answered(address string) {
	self.desk.readBook()
	if address == "" {
		return
	}
	created := func() *sidecarDeskCreatedGroup {
		self.making.stateLock.Lock()
		defer self.making.stateLock.Unlock()
		return self.making.created
	}()
	if created == nil {
		return
	}
	self.people.takeAnswers(created.people)
	failedCount := 0
	for _, answer := range created.people {
		if answer.err != nil {
			failedCount += 1
		}
	}
	self.change(func(state *sidecarNewGroupState) {
		state.created = &SidecarMailNewGroup{Address: address + state.form.suffix, FailedCount: failedCount}
	})
}

// A group can be made from this device: it, or the network's own store, receives
// the mail.
func (self *sidecarNewGroupState) offered() bool {
	return self.book != nil && !self.book.misses(sidecarDeskPartBook) && !self.book.misses(sidecarDeskPartGroups) &&
		(self.book.place == nil || self.book.place.mode == sidecarDeskPlaceStore)
}

func (self *sidecarNewGroupState) canCreate(scope string) bool {
	if !self.offered() || self.created != nil || !self.form.canCreate() || scope == SidecarMailPeopleUnknown ||
		!self.bookRead.answered || self.bookRead.failed || self.bookRead.offline || self.book.misses(sidecarDeskPartPeople) {
		return false
	}
	// each one chosen is one of the network's people still, by the book read last
	for _, memberId := range self.people.chosen {
		if !slices.ContainsFunc(self.book.people, func(person *sidecarDeskPerson) bool { return person.memberId == memberId }) {
			return false
		}
	}
	return true
}
