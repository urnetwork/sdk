//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_people.go -- the people of a group, and those who can be chosen for
// one (DESIGN-UI.md B15, B16, B17): who they are, how each is called, which are
// chosen, and what became of each as they were added.
//
// The book says who the network's people are. The Team says how they are called,
// and whether others than the person can be chosen: signed in as a member of the
// Team they can, on a network with no Team, or as its account alone, nobody but
// the person. While that is not known, nobody is chosen and nothing is written.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Who can be chosen (SidecarMailPeople.Scope). Keep these untyped so gomobile
// exports them on every app platform.
const (
	// not known: Read says why, and Retry asks again
	SidecarMailPeopleUnknown = ""
	// the network has no Team, as far as its config shows: the person alone
	SidecarMailPeopleAlone = "alone"
	// it has one, and the person is not signed in as its member: they alone
	SidecarMailPeopleNotSignedIn = "not_signed_in"
	SidecarMailPeopleTeam        = "team"
)

// One of the network's people. Never logged.
type SidecarMailPerson struct {
	// the member id
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// as the Team knows them, "" where it does not: show the address, and with
	// neither the role
	Name    string `json:"name"`
	Address string `json:"address"`
	// a role word of the network, "" for none known
	Role string `json:"role"`
	Me   bool   `json:"me"`
	// of the group: they can be removed from it
	CanRemove bool `json:"can_remove"`
	// of those who can be chosen
	Chosen bool `json:"chosen"`
	// what became of adding them, where they were not added
	Task *SidecarMailTask `json:"task"`
}

func (self *SidecarMailPerson) rowKey() string {
	return self.Key
}

func (self *SidecarMailPerson) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailPersonList struct {
	exportedList[*SidecarMailPerson]
}

func NewSidecarMailPersonList() *SidecarMailPersonList {
	return &SidecarMailPersonList{
		exportedList: *newExportedList[*SidecarMailPerson](),
	}
}

// Those who can be chosen for a group.
type SidecarMailPeople struct {
	// a SidecarMailPeople* value
	Scope string `json:"scope"`
	// of the Team
	Read *SidecarReadState `json:"read"`
	// the person may invite others to the Team, on the Team's own screen
	CanInvite bool `json:"can_invite"`
	// everyone who can be chosen, whatever the search shows
	Count       int    `json:"count"`
	ChosenCount int    `json:"chosen_count"`
	CanSearch   bool   `json:"can_search"`
	Query       string `json:"query"`
}

// What a source says of the network's Team.
type sidecarDeskTeam struct {
	// the member the person is signed in as, "" for none
	memberId string
	// the network has a Team
	standing  bool
	canInvite bool
	// how its people are called, by member id: some may be missing
	names map[string]string
}

// The scope of the Team for the person self of the book.
func (self *sidecarDeskTeam) scopeOf(personId string) string {
	switch {
	case self == nil || personId == "" || self.memberId != "" && self.memberId != personId:
		return SidecarMailPeopleUnknown
	case self.memberId != "":
		return SidecarMailPeopleTeam
	case self.standing:
		return SidecarMailPeopleNotSignedIn
	}
	return SidecarMailPeopleAlone
}

// One person added to a group, or why they were not.
type sidecarDeskPersonAnswer struct {
	memberId string
	err      error
}

// Where the names come from, and the scope.
type sidecarMailPeopleSource interface {
	// The Team, with the names of those of memberIds it knows.
	readTeam(ctx context.Context, memberIds []string) (*sidecarDeskTeam, error)
}

type sidecarMailPeopleSettings struct {
	// From this many people on they are searched, and from the second shown so
	// many at a time (DESIGN-UI.md, Size-adaptive display).
	MediumCount int
	LargeCount  int
}

func defaultSidecarMailPeopleSettings() *sidecarMailPeopleSettings {
	return &sidecarMailPeopleSettings{
		MediumCount: 13,
		LargeCount:  101,
	}
}

type sidecarMailPeopleState struct {
	team     *sidecarDeskTeam
	teamRead sidecarRead
	// the member ids chosen, and what became of those not added
	chosen []string
	tasks  map[string]sidecarMailTask
	query  string
	rows   sidecarWindow[SidecarMailPerson]
	count  int
}

// Those who can be chosen, in a controller's state. For the view's goroutine
// alone.
type sidecarMailPeopleModel[S any] struct {
	view     *sidecarView[S]
	source   sidecarMailPeopleSource
	settings *sidecarMailPeopleSettings
	stateOf  func(state *S) *sidecarMailPeopleState
	bookOf   func(state *S) *sidecarDeskBook
	// the group they are chosen for, nil for a new one
	groupOf func(state *S) *sidecarDeskGroup
	// they show: until then only the Team is read, for the names
	openOf func(state *S) bool
	// the Team was read, or could not be
	answered func()

	asks    sidecarViewAsks
	askedOf []string
	keeper  sidecarRowKeeper[SidecarMailPerson]
	limit   int
}

func (self *sidecarMailPeopleModel[S]) state() *sidecarMailPeopleState {
	return self.stateOf(self.view.current())
}

// Changes the choice, and the rows with it.
func (self *sidecarMailPeopleModel[S]) change(change func(state *sidecarMailPeopleState)) {
	sidecarViewSet(self.view, func(state *S) {
		change(self.stateOf(state))
		self.workOut(state)
	})
}

// The person of the book, "" where it does not name exactly one.
func (self *sidecarDeskBook) selfId() string {
	id := ""
	if self != nil && !self.misses(sidecarDeskPartPeople) {
		for _, person := range self.people {
			if person.me {
				if id != "" {
					return ""
				}
				id = person.memberId
			}
		}
	}
	return id
}

func (self *sidecarMailPeopleModel[S]) scope(state *S) string {
	return self.stateOf(state).team.scopeOf(self.bookOf(state).selfId())
}

// Reads the Team where the book names people it was not read for.
func (self *sidecarMailPeopleModel[S]) follow() {
	book := self.bookOf(self.view.current())
	if book.selfId() == "" {
		return
	}
	ids := []string{}
	for _, person := range book.people {
		ids = append(ids, person.memberId)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, self.askedOf) {
		self.askedOf = ids
		self.read(false)
	}
}

func (self *sidecarMailPeopleModel[S]) read(asked bool) {
	ids := self.askedOf
	if len(ids) == 0 {
		return
	}
	if asked {
		self.change(func(state *sidecarMailPeopleState) {
			state.teamRead.begin(true)
		})
	}
	sidecarViewAsk(self.view, &self.asks, func(ctx context.Context) (*sidecarDeskTeam, error) {
		return self.source.readTeam(ctx, ids)
	}, func(team *sidecarDeskTeam, err error) {
		self.change(func(state *sidecarMailPeopleState) {
			if err != nil {
				// names and rights are not what they were, for all that is known
				state.teamRead = sidecarRead{}
				state.teamRead.fail(err, time.Time{})
				state.team = nil
				return
			}
			state.teamRead.answer(false)
			state.team = team
		})
		self.answered()
	})
}

// Hidden, so the Team is read again as it shows: rights change meanwhile.
func (self *sidecarMailPeopleModel[S]) stop() {
	self.askedOf = nil
}

// Those of the book who can be chosen now.
func (self *sidecarMailPeopleModel[S]) candidates(state *S) []*sidecarDeskPerson {
	book := self.bookOf(state)
	personId := book.selfId()
	scope := self.scope(state)
	if scope == SidecarMailPeopleUnknown || !self.openOf(state) {
		return nil
	}
	members := map[string]bool{}
	if group := self.groupOf(state); group != nil {
		for _, member := range group.members {
			members[member.memberId] = true
		}
	}
	candidates := []*sidecarDeskPerson{}
	for _, person := range book.people {
		if person.memberId != "" && !members[person.memberId] && (scope == SidecarMailPeopleTeam || person.memberId == personId) {
			candidates = append(candidates, person)
			members[person.memberId] = true
		}
	}
	return candidates
}

// Those chosen, in the book's order: every one can be chosen still.
func (self *sidecarMailPeopleModel[S]) chosen() []string {
	chosen := self.state().chosen
	ids := []string{}
	for _, person := range self.candidates(self.view.current()) {
		if slices.Contains(chosen, person.memberId) {
			ids = append(ids, person.memberId)
		}
	}
	return ids
}

func (self *sidecarMailPeopleModel[S]) choose(memberId string, chosen bool) {
	if chosen && !slices.ContainsFunc(self.candidates(self.view.current()), func(person *sidecarDeskPerson) bool { return person.memberId == memberId }) {
		return
	}
	self.change(func(state *sidecarMailPeopleState) {
		ids := slices.DeleteFunc(slices.Clone(state.chosen), func(id string) bool { return id == memberId })
		if chosen {
			ids = append(ids, memberId)
		}
		state.chosen = ids
	})
}

func (self *sidecarMailPeopleModel[S]) search(query string) {
	self.limit = 0
	self.change(func(state *sidecarMailPeopleState) {
		state.query = strings.TrimSpace(query)
	})
}

func (self *sidecarMailPeopleModel[S]) loadMore() {
	if self.state().rows.hasOlder {
		self.limit += self.settings.LargeCount - 1
		self.change(func(state *sidecarMailPeopleState) {})
	}
}

// Takes what became of those who were added: they are chosen no more, and the
// others stay, each with why.
func (self *sidecarMailPeopleModel[S]) takeAnswers(answers []sidecarDeskPersonAnswer) sidecarMailTask {
	tasks := map[string]sidecarMailTask{}
	added := []string{}
	whole := sidecarMailTask{state: SidecarMailTaskDone}
	for _, answer := range answers {
		task := sidecarMailTaskOf(answer.err)
		if task.state == SidecarMailTaskDone {
			added = append(added, answer.memberId)
			continue
		}
		tasks[answer.memberId] = task
		// the worst of them is the whole's: unknown before refused before waiting
		order := []string{SidecarMailTaskDone, SidecarMailTaskWaiting, SidecarMailTaskRefused, SidecarMailTaskUnknown}
		if slices.Index(order, whole.state) < slices.Index(order, task.state) {
			whole = task
		}
	}
	self.change(func(state *sidecarMailPeopleState) {
		state.tasks = tasks
		state.chosen = slices.DeleteFunc(slices.Clone(state.chosen), func(id string) bool { return slices.Contains(added, id) })
	})
	return whole
}

// How a person is called: by the Team, where the person is signed in to it.
func (self *sidecarMailPeopleState) personOf(memberId string, addresses []string, role string, me bool) *SidecarMailPerson {
	person := &SidecarMailPerson{Key: memberId, Role: role, Me: me}
	for _, address := range addresses {
		if address != "" {
			person.Address = address
			break
		}
	}
	if self.team != nil {
		person.Name = sidecarMailLine(self.team.names[memberId])
	}
	return person
}

func (self *SidecarMailPerson) matches(query string) bool {
	return query == "" || strings.Contains(strings.ToLower(self.Name), query) || strings.Contains(strings.ToLower(self.Address), query)
}

// The person first, then by name, those with none last.
func sidecarMailPeopleSort(people []*SidecarMailPerson) {
	shownOf := func(person *SidecarMailPerson) string {
		if person.Name != "" {
			return strings.ToLower(person.Name)
		}
		return strings.ToLower(person.Address)
	}
	slices.SortStableFunc(people, func(a *SidecarMailPerson, b *SidecarMailPerson) int {
		shownA := shownOf(a)
		shownB := shownOf(b)
		switch {
		case a.Me != b.Me:
			if a.Me {
				return -1
			}
			return 1
		case (shownA == "") != (shownB == ""):
			if shownB == "" {
				return -1
			}
			return 1
		}
		return strings.Compare(shownA, shownB)
	})
}

// Works out who shows, in a state that is being changed.
func (self *sidecarMailPeopleModel[S]) workOut(whole *S) {
	state := self.stateOf(whole)
	candidates := self.candidates(whole)
	query := strings.ToLower(state.query)
	rows := make([]*SidecarMailPerson, 0, len(candidates))
	for _, person := range candidates {
		row := state.personOf(person.memberId, person.addresses, person.role, person.me)
		if !row.matches(query) {
			continue
		}
		row.Chosen = slices.Contains(state.chosen, person.memberId)
		if task, ok := state.tasks[person.memberId]; ok {
			row.Task = task.snapshot()
		}
		rows = append(rows, row)
	}
	sidecarMailPeopleSort(rows)
	count := len(rows)
	if self.settings.LargeCount <= count {
		rows = rows[:min(count, self.limit+self.settings.LargeCount-1)]
	}
	state.rows = self.keeper.keep(&state.rows, rows, count)
	state.count = len(candidates)
}

func (self *sidecarMailPeopleModel[S]) snapshot(state *S) *SidecarMailPeople {
	people := self.stateOf(state)
	return &SidecarMailPeople{
		Scope:       people.team.scopeOf(self.bookOf(state).selfId()),
		Read:        people.teamRead.snapshot(),
		CanInvite:   people.team != nil && people.team.memberId != "" && people.team.canInvite,
		Count:       people.count,
		ChosenCount: len(people.chosen),
		CanSearch:   self.settings.MediumCount <= people.count || people.query != "",
		Query:       people.query,
	}
}

// Why a source did nothing for a person because the group it was asked for is
// another by now.
const sidecarMailErrorGroupChanged = "group_changed"

// Whether an answer says that the group changed under the person.
func sidecarMailGroupMoved(err error) bool {
	var refusal *sidecarMailRefusal
	return errors.As(err, &refusal) && refusal.code == sidecarMailErrorGroupChanged
}
