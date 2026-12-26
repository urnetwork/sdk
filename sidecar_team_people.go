//go:build !ios_extension

package sdk

// sidecar_team_people.go -- the Team's people as a windowed list. The server
// lists them by member id, a thousand at a time, forward only and with no
// search. This reads its pages as the window needs them, forward and back and
// through a search, and holds two of them: a team of ten thousand costs what the
// person scrolls through.

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// One of the Team's people.
type sidecarTeamPerson struct {
	memberId string
	email    string
	// a SidecarTeamRole* value, "" for one this build does not know
	role       string
	roleSigned bool
	// signed in through the identity provider, and admitted by no admin yet
	pending bool
	// joined while every paid seat was taken, and waits for one
	waitingForSeat bool
	// their access was ended, by the identity provider with removalWaits
	suspended    bool
	removalWaits bool
	// when the access ends unless the identity provider signs the person in
	// again, 0 for never
	reauthDeadlineMillis int64
	me                   bool
}

// One page of the server's list.
type sidecarTeamPeoplePage struct {
	people []sidecarTeamPerson
	more   bool
}

// Reads the page after a member id, "" for the first.
type sidecarTeamPeopleReader func(ctx context.Context, after string) (*sidecarTeamPeoplePage, error)

// Whether value is a member id as every answer writes one: a UUID, not zero.
func sidecarTeamMemberIdValid(value string) bool {
	if value == "00000000-0000-0000-0000-000000000000" || len(value) != 36 {
		return false
	}
	for i, c := range value {
		if dash := i == 8 || i == 13 || i == 18 || i == 23; dash != (c == '-') ||
			!dash && !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// Refuses a page that is not the one after after: ids that do not rise, the
// person's own mark on another's row, or more to come after nothing. memberId is
// the person's.
func (self *sidecarTeamPeoplePage) check(memberId string, after string) error {
	malformed := &sidecarTeamError{code: SidecarTeamErrorFailed}
	if self.more && len(self.people) == 0 {
		return malformed
	}
	last := after
	for i := range self.people {
		person := &self.people[i]
		// the server sorts ids by their bytes, which is their text's order too
		if !sidecarTeamMemberIdValid(person.memberId) || person.memberId <= last || person.me && person.memberId != memberId {
			return malformed
		}
		last = person.memberId
		if !sidecarTeamRoleKnown(person.role) {
			person.role = ""
			person.roleSigned = false
		}
	}
	return nil
}

// One row of the People list.
type SidecarTeamPersonRow struct {
	// the member id
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// as the person signed in with it, "" for none known; shown as it is
	Email string `json:"email"`
	// a SidecarTeamRole* value, "" for one this app does not know
	RoleId string `json:"role_id"`
	// the network's config signs the role; else it is the server's word
	RoleSigned bool `json:"role_signed"`
	// signed in through the identity provider, and waits for an admin
	Pending bool `json:"pending"`
	// joined while every paid seat was taken, and waits for one: no admin lets them
	// in, a free or a new seat does. Never beside Pending
	WaitingForSeat bool `json:"waiting_for_seat"`
	// their access was ended and they are still in the Team, which can give it back
	// (sidecar_team_suspension.go). Never beside Pending
	Suspended bool `json:"suspended"`
	// with Suspended: the identity provider removed them, and the removal waits
	// for the Team's admins and goes on by itself
	RemovalWaits bool `json:"removal_waits"`
	// the person's own row
	Me bool `json:"me"`
	// when the access ends without a new sign-in at the identity provider, 0 for
	// never
	ReauthDeadlineMillis int64 `json:"reauth_deadline_millis"`
}

func (self *SidecarTeamPersonRow) rowKey() string {
	return self.Key
}

func (self *SidecarTeamPersonRow) rowVersion() *int64 {
	return &self.Version
}

// The rows of a snapshot.
type SidecarTeamPersonRowList struct {
	exportedList[*SidecarTeamPersonRow]
}

func sidecarTeamPersonRowOf(person *sidecarTeamPerson) *SidecarTeamPersonRow {
	return &SidecarTeamPersonRow{
		Key:                  person.memberId,
		Email:                person.email,
		RoleId:               person.role,
		RoleSigned:           person.roleSigned,
		Pending:              person.pending,
		WaitingForSeat:       person.waitingForSeat,
		Suspended:            person.suspended,
		RemovalWaits:         person.removalWaits,
		Me:                   person.me,
		ReauthDeadlineMillis: person.reauthDeadlineMillis,
	}
}

// A page of the server's that is held.
type sidecarTeamHeldPage struct {
	after string
	page  *sidecarTeamPeoplePage
}

func (self *sidecarTeamPeoplePage) lastId() string {
	return self.people[len(self.people)-1].memberId
}

// The most server pages held: the one the window is in, and the one beside it.
const sidecarTeamHeldPageCount = 2

// The people behind a window. The first person is the newest end of the list,
// since a list opens there. Safe for concurrent use.
type sidecarTeamPeopleList struct {
	read sidecarTeamPeopleReader

	stateLock sync.Mutex
	// lowercase, "" for everyone
	query string
	// moves as what is held is let go, so a page that was out then is not kept
	generation uint64
	// where the server's pages begin, as far as they were read, in order
	afters []string
	held   []sidecarTeamHeldPage
	// everyone, once the first page was the last; 0 for not known
	totalCount int
}

func newSidecarTeamPeopleList(read sidecarTeamPeopleReader) *sidecarTeamPeopleList {
	return &sidecarTeamPeopleList{read: read, afters: []string{""}}
}

// Lists the people whose address has query in it, from the next read on.
func (self *sidecarTeamPeopleList) search(query string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.query = query
}

// The server's page after after, held or read.
func (self *sidecarTeamPeopleList) page(ctx context.Context, generation uint64, after string) (*sidecarTeamPeoplePage, error) {
	held := func() *sidecarTeamPeoplePage {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.generation == generation {
			for _, each := range self.held {
				if each.after == after {
					return each.page
				}
			}
		}
		return nil
	}()
	if held != nil {
		return held, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	page, err := self.read(ctx, after)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.generation != generation {
		return page, nil
	}
	if sidecarTeamHeldPageCount <= len(self.held) {
		self.held = slices.Delete(self.held, 0, len(self.held)-sidecarTeamHeldPageCount+1)
	}
	self.held = append(self.held, sidecarTeamHeldPage{after: after, page: page})
	if page.more {
		if i, found := slices.BinarySearch(self.afters, page.lastId()); !found {
			self.afters = slices.Insert(self.afters, i, page.lastId())
		}
	}
	if after == "" {
		self.totalCount = 0
		if !page.more {
			self.totalCount = len(page.people)
		}
	}
	return page, nil
}

// Where the page with the first person past memberId begins; the one with
// memberId itself when it is wanted too.
func (self *sidecarTeamPeopleList) afterOf(memberId string, itself bool) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	i, found := slices.BinarySearch(self.afters, memberId)
	if found && !itself {
		return self.afters[i]
	}
	return self.afters[max(i-1, 0)]
}

// Where the last page known begins.
func (self *sidecarTeamPeopleList) lastAfter() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.afters[len(self.afters)-1]
}

// The people a window asks for, as they are found.
type sidecarTeamPeopleFind struct {
	request *sidecarPageRequest[SidecarTeamPersonRow]
	query   string
	answer  *sidecarPage[SidecarTeamPersonRow]
}

// Takes person if it is asked for; false once there are enough.
func (self *sidecarTeamPeopleFind) take(person *sidecarTeamPerson) bool {
	if self.query != "" && !strings.Contains(strings.ToLower(person.email), self.query) {
		return true
	}
	if from := self.request.from; from != nil {
		order := strings.Compare(person.memberId, from.Key)
		if !self.request.older {
			order = -order
		}
		if order < 0 || order == 0 && !self.request.inclusive {
			return true
		}
	}
	if len(self.answer.rows) == self.request.rowCount {
		self.answer.more = true
		return false
	}
	self.answer.rows = append(self.answer.rows, sidecarTeamPersonRowOf(person))
	return true
}

// See sidecarListSource.
func (self *sidecarTeamPeopleList) readPage(ctx context.Context, request *sidecarPageRequest[SidecarTeamPersonRow]) (*sidecarPage[SidecarTeamPersonRow], error) {
	find := &sidecarTeamPeopleFind{request: request, answer: &sidecarPage[SidecarTeamPersonRow]{}}
	generation := func() uint64 {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if request.from == nil || request.inclusive {
			// the list is read again, not further
			self.generation += 1
			self.held = nil
			if request.from == nil && request.older {
				self.afters = []string{""}
			}
		}
		find.query = self.query
		return self.generation
	}()
	var err error
	if request.older {
		err = self.findForward(ctx, generation, find)
	} else {
		err = self.findBack(ctx, generation, find)
	}
	if err != nil {
		return nil, err
	}
	if find.query == "" {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		find.answer.totalCount = self.totalCount
	}
	return find.answer, nil
}

func (self *sidecarTeamPeopleList) findForward(ctx context.Context, generation uint64, find *sidecarTeamPeopleFind) error {
	after := ""
	if find.request.from != nil {
		after = self.afterOf(find.request.from.Key, find.request.inclusive)
	}
	for {
		page, err := self.page(ctx, generation, after)
		if err != nil {
			return err
		}
		for i := range page.people {
			if !find.take(&page.people[i]) {
				return nil
			}
		}
		if !page.more {
			return nil
		}
		after = page.lastId()
	}
}

// The server reads forward alone, so the pages before a person are found by
// where they begin. People who came or went since moved where they end: until is
// the last person not looked at yet.
func (self *sidecarTeamPeopleList) findBack(ctx context.Context, generation uint64, find *sidecarTeamPeopleFind) error {
	until := ""
	after := self.lastAfter()
	if find.request.from != nil {
		until = find.request.from.Key
		after = self.afterOf(until, true)
	}
	for {
		page, err := self.page(ctx, generation, after)
		if err != nil {
			return err
		}
		if page.more && (until == "" || page.lastId() < until) {
			// there are people between this page and until
			after = page.lastId()
			continue
		}
		for i := range page.people {
			person := &page.people[len(page.people)-1-i]
			if until != "" && until < person.memberId {
				continue
			}
			if !find.take(person) {
				return nil
			}
		}
		if after == "" {
			return nil
		}
		until = after
		after = self.afterOf(until, true)
	}
}
