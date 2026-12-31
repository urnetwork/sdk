//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_group_view_controller.go -- one group (DESIGN-UI.md B16): its
// address, its people and its latest mail, and Add people (B17).
//
//   - A group is its address and the store its mail is kept in: an address can be
//     another group's later. When it is, what was chosen, asked and shown of the
//     earlier one is gone.
//   - Remove and Delete are confirmed for the group that was shown, by its RepoId,
//     and are made with it, so the core refuses them for another. Each is asked
//     once, and only the person asks again.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// What was asked of a group (SidecarMailGroupSnapshot.Act). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailGroupActNone   = ""
	SidecarMailGroupActAdd    = "add"
	SidecarMailGroupActRemove = "remove"
	SidecarMailGroupActDelete = "delete"
)

// Called when the group changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailGroupListener interface {
	MailGroupChanged()
}

type SidecarMailGroupSnapshot struct {
	Version int64 `json:"version"`
	// of the book. empty: there is no such group
	Read    *SidecarReadState `json:"read"`
	Address string            `json:"address"`
	// what the person calls it, "" for nothing
	Name string `json:"name"`
	// which group it is, for RemovePerson and Delete
	RepoId string `json:"repo_id"`
	// a receiver takes its mail
	Receives bool `json:"receives"`
	// the person may change its people and delete it, and can now
	Manages   bool `json:"manages"`
	CanManage bool `json:"can_manage"`
	// deleted on this screen
	Deleted bool `json:"deleted"`

	// a SidecarMailGroupAct* value, the person it was of, and what it came to
	Act         string           `json:"act"`
	ActMemberId string           `json:"act_member_id"`
	Task        *SidecarMailTask `json:"task"`

	PersonList *SidecarListWindow     `json:"person_list"`
	Persons    *SidecarMailPersonList `json:"persons"`
	// everyone in it, whatever the search shows
	PersonCount      int    `json:"person_count"`
	CanSearchPersons bool   `json:"can_search_persons"`
	PersonQuery      string `json:"person_query"`

	// nil while Add people is closed
	People     *SidecarMailPeople     `json:"people"`
	PeopleList *SidecarListWindow     `json:"people_list"`
	PeopleRows *SidecarMailPersonList `json:"people_rows"`
	CanAdd     bool                   `json:"can_add"`

	// the latest of its inbox, and its unread count, nil where not known
	Mail       *SidecarMailRowList `json:"mail"`
	MailList   *SidecarListWindow  `json:"mail_list"`
	MailRead   *SidecarReadState   `json:"mail_read"`
	MailUnread *SidecarMailCount   `json:"mail_unread"`
}

// A group as an act names it: the source refuses the act where the address is
// another group's by then.
type sidecarDeskGroupRef struct {
	localPart string
	repoId    string
}

// What a group reads and changes.
type sidecarMailGroupSource interface {
	sidecarMailPeopleSource
	readMail(ctx context.Context, request *sidecarDeskMailRequest) (*sidecarDeskMailPage, error)
	// Adds each, and answers for each: an error is for all of them, where nobody
	// was added.
	addPeople(ctx context.Context, group sidecarDeskGroupRef, memberIds []string) ([]sidecarDeskPersonAnswer, error)
	removePerson(ctx context.Context, group sidecarDeskGroupRef, memberId string) error
	deleteGroup(ctx context.Context, group sidecarDeskGroupRef) error
}

type sidecarMailGroupSettings struct {
	View   *sidecarViewSettings
	People *sidecarMailPeopleSettings
	// The latest messages shown: 3.
	MailCount int
}

func defaultSidecarMailGroupSettings() *sidecarMailGroupSettings {
	return &sidecarMailGroupSettings{
		View:      defaultSidecarViewSettings(),
		People:    defaultSidecarMailPeopleSettings(),
		MailCount: 3,
	}
}

type sidecarMailGroupState struct {
	address  string
	bookRead sidecarRead
	book     *sidecarDeskBook
	unread   *sidecarDeskUnread
	// the group that shows, as the book had it last: it stays while its own
	// Delete is answered
	group *sidecarDeskGroup
	// the book is of now
	current bool
	deleted bool

	act         string
	actMemberId string
	task        sidecarMailTask

	persons     sidecarWindow[SidecarMailPerson]
	personQuery string

	adding bool
	people sidecarMailPeopleState

	mailRead sidecarRead
	mail     sidecarWindow[SidecarMailRow]
	// mail of an earlier group at the address is there too, so the unread count
	// is not this one's
	mixed bool
}

// One group. Its methods return at once and are safe for concurrent use.
type SidecarMailGroupViewController struct {
	*sidecarView[sidecarMailGroupState]
	source   sidecarMailGroupSource
	desk     *sidecarMailDesk
	settings *sidecarMailGroupSettings

	// the view's goroutine's own
	people       *sidecarMailPeopleModel[sidecarMailGroupState]
	personKeeper sidecarRowKeeper[SidecarMailPerson]
	personLimit  int
	mailAsks     sidecarViewAsks
	mailRevision int64
	mailReading  bool
	mailReadAt   time.Time
	mailKeeper   sidecarRowKeeper[SidecarMailRow]
	sends        sidecarViewSends
	// counts what is asked and each group shown: the answer of an earlier one is
	// dropped
	actNumber int64
	showing   bool
}

func newSidecarMailGroupViewController(
	ctx context.Context,
	source sidecarMailGroupSource,
	desk *sidecarMailDesk,
	settings *sidecarMailGroupSettings,
) *SidecarMailGroupViewController {
	self := &SidecarMailGroupViewController{
		source:      source,
		desk:        desk,
		settings:    settings,
		personLimit: settings.People.LargeCount - 1,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailGroupState{}, sidecarViewHooks[sidecarMailGroupState]{
		member: desk.source,
		left: func(state *sidecarMailGroupState) {
			state.bookRead.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop: func() {
			self.showing = false
			self.people.stop()
			if self.mailReading || self.current().mailRead.failed {
				self.mailReading = false
				self.mailRevision = 0
			}
		},
	})
	self.people = &sidecarMailPeopleModel[sidecarMailGroupState]{
		view: self.sidecarView, source: source, settings: settings.People,
		stateOf: func(state *sidecarMailGroupState) *sidecarMailPeopleState { return &state.people },
		bookOf:  func(state *sidecarMailGroupState) *sidecarDeskBook { return state.book },
		groupOf: func(state *sidecarMailGroupState) *sidecarDeskGroup { return state.group },
		openOf:  func(state *sidecarMailGroupState) bool { return state.adding },
		// how the people of the group are called
		answered: self.workOut,
	}
	return self
}

func (self *SidecarMailGroupViewController) AddListener(listener SidecarMailGroupListener) Sub {
	return self.listen(listener.MailGroupChanged)
}

// The group as it is now, whole.
func (self *SidecarMailGroupViewController) GetSnapshot() *SidecarMailGroupSnapshot {
	return self.GetSnapshotSince(0)
}

// The group as it is now, its rows as what changed since the version the app
// holds; 0 for none.
func (self *SidecarMailGroupViewController) GetSnapshotSince(version int64) *SidecarMailGroupSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarMailGroupSnapshot{
		Version:     nowVersion,
		Read:        now.bookRead.snapshot(),
		Address:     now.address,
		CanManage:   now.canManage(),
		Deleted:     now.deleted,
		Act:         now.act,
		ActMemberId: now.actMemberId,
		Task:        now.task.snapshot(),
		Persons:     NewSidecarMailPersonList(),
		PersonQuery: now.personQuery,
		PeopleRows:  NewSidecarMailPersonList(),
		Mail:        NewSidecarMailRowList(),
		MailRead:    now.mailRead.snapshot(),
	}
	if snapshot.Read.State == SidecarReadContent {
		if code, ok := now.book.unavailable[sidecarDeskPartGroups]; ok {
			missing := sidecarRead{failed: true, errorId: code}
			snapshot.Read = missing.snapshot()
		} else if now.group == nil {
			snapshot.Read.State = SidecarReadEmpty
		}
	}
	if group := now.group; group != nil {
		snapshot.Address = group.address
		snapshot.Name = sidecarMailLine(group.displayName)
		snapshot.RepoId = group.repoId
		snapshot.Receives = group.known
		snapshot.Manages = group.manages
		snapshot.PersonCount = len(group.members)
		snapshot.CanSearchPersons = self.settings.People.MediumCount <= len(group.members)
		if !now.mixed {
			snapshot.MailUnread = now.unread.ofAddress(group.address)
		}
	}
	var heldPersons *sidecarWindow[SidecarMailPerson]
	var heldPeople *sidecarWindow[SidecarMailPerson]
	var heldMail *sidecarWindow[SidecarMailRow]
	if held != nil {
		heldPersons = &held.persons
		heldPeople = &held.people.rows
		heldMail = &held.mail
	}
	snapshot.PersonList = sidecarListWindowOf(&now.persons, heldPersons, snapshot.Persons.Add)
	if now.adding {
		snapshot.People = self.people.snapshot(now)
		snapshot.CanAdd = snapshot.CanManage && 0 < snapshot.People.ChosenCount && snapshot.People.Scope != SidecarMailPeopleUnknown
	}
	snapshot.PeopleList = sidecarListWindowOf(&now.people.rows, heldPeople, snapshot.PeopleRows.Add)
	snapshot.MailList = sidecarListWindowOf(&now.mail, heldMail, snapshot.Mail.Add)
	return snapshot
}

// Shows the group at an address.
func (self *SidecarMailGroupViewController) ShowGroup(address string) {
	self.do(func() {
		if address == "" || strings.EqualFold(self.current().address, address) {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarMailGroupState) {
			self.forgetGroup(state)
			state.address = address
			state.deleted = false
		})
		self.followDesk()
	})
}

// Drops all that was of the group that showed, from a state that is being
// changed: another is at its address, or another address shows.
func (self *SidecarMailGroupViewController) forgetGroup(state *sidecarMailGroupState) {
	self.actNumber += 1
	self.personLimit = self.settings.People.LargeCount - 1
	self.mailAsks.drop()
	self.mailReading = false
	self.mailRevision = 0
	*state = sidecarMailGroupState{
		address:  state.address,
		bookRead: state.bookRead,
		book:     state.book,
		unread:   state.unread,
		current:  state.current,
		deleted:  state.deleted,
		// the Team is the same one
		people: sidecarMailPeopleState{team: state.people.team, teamRead: state.people.teamRead},
	}
}

// Shows the people of the group whose name or address matches alone; "" for all.
func (self *SidecarMailGroupViewController) SearchPersons(query string) {
	self.do(func() {
		self.personLimit = self.settings.People.LargeCount - 1
		sidecarViewSet(self.sidecarView, func(state *sidecarMailGroupState) {
			state.personQuery = strings.TrimSpace(query)
			self.workOutPersons(state)
		})
	})
}

func (self *SidecarMailGroupViewController) LoadMorePersons() {
	self.do(func() {
		if self.current().persons.hasOlder {
			self.personLimit += self.settings.People.LargeCount - 1
			self.workOut()
		}
	})
}

// Opens Add people.
func (self *SidecarMailGroupViewController) OpenAddPeople() {
	self.do(func() {
		state := self.current()
		if state.group == nil || !state.group.manages || state.adding {
			return
		}
		self.people.limit = 0
		sidecarViewSet(self.sidecarView, func(state *sidecarMailGroupState) {
			state.adding = true
			state.people.chosen = nil
			state.people.tasks = nil
			state.people.query = ""
			self.people.workOut(state)
		})
		self.people.follow()
	})
}

func (self *SidecarMailGroupViewController) CloseAddPeople() {
	self.do(func() {
		sidecarViewSet(self.sidecarView, func(state *sidecarMailGroupState) {
			state.adding = false
			state.people.chosen = nil
			state.people.tasks = nil
			self.people.workOut(state)
		})
	})
}

// Chooses a person to add, or lets them go.
func (self *SidecarMailGroupViewController) ChoosePerson(memberId string, chosen bool) {
	memberId = idTextOf(memberId)
	self.do(func() {
		if self.current().adding && !self.current().task.running() {
			self.people.choose(memberId, chosen)
		}
	})
}

func (self *SidecarMailGroupViewController) SearchPeople(query string) {
	self.do(func() {
		self.people.search(query)
	})
}

func (self *SidecarMailGroupViewController) LoadMorePeople() {
	self.do(self.people.loadMore)
}

// Adds those who are chosen. Those who could not be added stay chosen, each with
// why.
func (self *SidecarMailGroupViewController) AddChosen() {
	self.do(func() {
		state := self.current()
		memberIds := self.people.chosen()
		if !state.adding || !state.canManage() || len(memberIds) == 0 {
			return
		}
		group := state.group.ref()
		var answers []sidecarDeskPersonAnswer
		self.ask(SidecarMailGroupActAdd, "", func(ctx context.Context) error {
			var err error
			answers, err = self.source.addPeople(ctx, group, memberIds)
			return err
		}, func(task sidecarMailTask) sidecarMailTask {
			if task.state != SidecarMailTaskDone {
				return task
			}
			return self.people.takeAnswers(answers)
		})
	})
}

// Removes a person from the group: they stop receiving its mail. The person
// confirmed it for the group with this RepoId.
func (self *SidecarMailGroupViewController) RemovePerson(memberId string, repoId string) {
	memberId = idTextOf(memberId)
	repoId = idTextOf(repoId)
	self.do(func() {
		state := self.current()
		if !state.canManage() || state.group.repoId != repoId || !slices.ContainsFunc(state.group.members, func(member *sidecarDeskMember) bool {
			return member.memberId == memberId && !member.me
		}) {
			return
		}
		group := state.group.ref()
		self.ask(SidecarMailGroupActRemove, memberId, func(ctx context.Context) error {
			return self.source.removePerson(ctx, group, memberId)
		}, nil)
	})
}

// Deletes the group: its address stops receiving mail, and everyone keeps the
// mail they have. The person confirmed it for the group with this RepoId.
func (self *SidecarMailGroupViewController) Delete(repoId string) {
	repoId = idTextOf(repoId)
	self.do(func() {
		state := self.current()
		if !state.canManage() || state.group.repoId != repoId {
			return
		}
		group := state.group.ref()
		self.ask(SidecarMailGroupActDelete, "", func(ctx context.Context) error {
			return self.source.deleteGroup(ctx, group)
		}, func(task sidecarMailTask) sidecarMailTask {
			if task.state == SidecarMailTaskDone {
				self.change(func(state *sidecarMailGroupState) {
					state.deleted = true
				})
			}
			return task
		})
	})
}

// What the last act came to was seen.
func (self *SidecarMailGroupViewController) DismissTask() {
	self.do(func() {
		self.change(func(state *sidecarMailGroupState) {
			if !state.task.running() {
				state.act = SidecarMailGroupActNone
				state.actMemberId = ""
				state.task = sidecarMailTask{}
			}
		})
	})
}

// Reads everything again, for the person's Retry or pull.
func (self *SidecarMailGroupViewController) Refresh() {
	self.do(func() {
		self.desk.retry()
		self.people.read(true)
		self.mailRevision = 0
		self.readMail()
	})
}

func (self *SidecarMailGroupViewController) start() {
	self.showing = true
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.followDesk()
}

func (self *sidecarDeskGroup) ref() sidecarDeskGroupRef {
	return sidecarDeskGroupRef{localPart: self.localPart, repoId: self.repoId}
}

// The group can be changed now.
func (self *sidecarMailGroupState) canManage() bool {
	return self.group != nil && self.group.manages && self.group.repoId != "" && self.group.localPart != "" && self.current &&
		!self.deleted && !self.task.running()
}

// Asks for one thing. A nil end takes the answer as it is; else it says what the
// answer comes to.
func (self *SidecarMailGroupViewController) ask(
	act string,
	memberId string,
	write func(ctx context.Context) error,
	end func(task sidecarMailTask) sidecarMailTask,
) {
	self.actNumber += 1
	number := self.actNumber
	before := self.current().task
	self.change(func(state *sidecarMailGroupState) {
		state.act = act
		state.actMemberId = memberId
		state.task = sidecarMailTask{state: SidecarMailTaskRunning}
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, write(before.pressed(ctx))
	}, func(answered bool, err error) {
		if number != self.actNumber || errors.Is(err, errSidecarViewLeft) {
			return
		}
		task := sidecarMailTaskOf(err)
		if end != nil {
			task = end(task)
		}
		self.change(func(state *sidecarMailGroupState) {
			state.task = task
		})
		self.desk.readBook()
		self.followDesk()
	})
}

// Takes what the desk says now.
func (self *SidecarMailGroupViewController) followDesk() {
	desk := self.desk.current()
	sidecarViewSet(self.sidecarView, func(state *sidecarMailGroupState) {
		state.bookRead = desk.bookRead
		state.book = desk.book
		state.unread = desk.unread
		state.current = desk.bookRead.answered && !desk.bookRead.failed && !desk.bookRead.offline
		self.takeGroup(state, desk.bookCurrent)
		self.people.workOut(state)
		self.workOutPersons(state)
	})
	self.people.follow()
	self.readMail()
}

// Takes the group at the address from the book of a state that is being changed.
// The book was read since it last changed where current is true.
func (self *SidecarMailGroupViewController) takeGroup(state *sidecarMailGroupState, current bool) {
	if state.address == "" || state.book == nil || state.book.misses(sidecarDeskPartGroups) {
		return
	}
	i := slices.IndexFunc(state.book.groups, func(group *sidecarDeskGroup) bool {
		return strings.EqualFold(group.address, state.address)
	})
	if i < 0 {
		switch deleting := state.act == SidecarMailGroupActDelete && state.group != nil; {
		case state.deleted || deleting && state.task.running():
			// the book may see the deletion before its answer comes
		case deleting && state.task.state == SidecarMailTaskUnknown:
			if current {
				// no answer came, and it is gone
				state.deleted = true
				state.task = sidecarMailTask{state: SidecarMailTaskDone}
			}
		default:
			self.forgetGroup(state)
		}
		return
	}
	group := state.book.groups[i]
	if state.group != nil && state.group.repoId != group.repoId {
		self.forgetGroup(state)
		state.deleted = false
	}
	state.group = group
	if !group.manages {
		state.adding = false
	}
}

func (self *SidecarMailGroupViewController) workOut() {
	sidecarViewSet(self.sidecarView, self.workOutPersons)
}

// Works out the people of the group that show, in a state that is being changed.
func (self *SidecarMailGroupViewController) workOutPersons(state *sidecarMailGroupState) {
	rows := []*SidecarMailPerson{}
	if state.group != nil {
		roles := map[string]string{}
		if !state.book.misses(sidecarDeskPartPeople) {
			for _, person := range state.book.people {
				roles[person.memberId] = person.role
			}
		}
		query := ""
		if self.settings.People.MediumCount <= len(state.group.members) {
			query = strings.ToLower(state.personQuery)
		}
		for _, member := range state.group.members {
			row := state.people.personOf(member.memberId, member.addresses, roles[member.memberId], member.me)
			row.CanRemove = state.group.manages && !member.me
			if row.matches(query) {
				rows = append(rows, row)
			}
		}
	}
	sidecarMailPeopleSort(rows)
	count := len(rows)
	rows = rows[:min(count, self.personLimit)]
	state.persons = self.personKeeper.keep(&state.persons, rows, count)
}

// Reads the group's latest mail, where it shows and the mail changed since.
func (self *SidecarMailGroupViewController) readMail() {
	revision := self.desk.current().inboxRevision
	group := self.current().group
	if !self.showing || group == nil || group.repoId == "" || self.current().deleted || revision == self.mailRevision {
		return
	}
	self.mailRevision = revision
	self.mailReading = true
	repoId := group.repoId
	sidecarViewAsk(self.sidecarView, &self.mailAsks, func(ctx context.Context) (*sidecarDeskMailPage, error) {
		return self.source.readMail(ctx, &sidecarDeskMailRequest{
			folder: SidecarMailFolderInbox, addresses: []string{group.address}, limit: self.settings.MailCount,
		})
	}, func(page *sidecarDeskMailPage, err error) {
		self.mailReading = false
		state := self.current()
		if state.group == nil || state.group.repoId != repoId {
			return
		}
		if err != nil {
			self.change(func(state *sidecarMailGroupState) {
				if state.mailRead.fail(err, self.mailReadAt) {
					state.mail = sidecarWindow[SidecarMailRow]{}
				}
			})
			return
		}
		self.mailReadAt = time.Now()
		rows := []*SidecarMailRow{}
		mixed := false
		for _, mail := range page.mails[:min(len(page.mails), self.settings.MailCount)] {
			if mail.repoId != repoId {
				// of an earlier group at the address, whose readers may be others
				mixed = true
				continue
			}
			rows = append(rows, sidecarMailRowOf(mail, sidecarMailScope{folder: SidecarMailFolderInbox, address: group.address}, state.book))
		}
		window := self.mailKeeper.keep(&state.mail, rows, len(rows))
		self.change(func(state *sidecarMailGroupState) {
			sidecarReadAnswered(state, func(state *sidecarMailGroupState) *sidecarRead { return &state.mailRead }, self.mailReadAt, func() bool {
				state.mail = window
				state.mixed = mixed
				return len(rows) == 0
			})
		})
	})
}
