//go:build !ios_extension

package sdk

// sidecar_team_people_view_controller_test.go -- the People page's controller
// over a Team of any size: its pages both ways and through a search, what a
// refusal hides, and a removal's life. The pages' checks and the refusals are
// the Android app's TeamPeopleModelTest, carried over with its code.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
)

// A Team's people, by their number from 1.
type testTeamPeopleSource struct {
	*testTeamSource
	// how many there are, and the server's page
	personCount int
	pageCount   int
	personAt    func(i int) sidecarTeamPerson
	// numbers that are gone
	gone map[int]bool

	readCount int
	readErr   error
	plan      *sidecarTeamRemovalPlan
	planCount int
	planErr   error
	removed   []string
	// the removals sent with the yes to lose keys
	removedLosing []string
	outcome       *sidecarTeamRemovalOutcome
	removeErr     error

	// ends of an access and their returns, as "<member id> <suspended>"
	suspensions []string
	suspended   map[string]bool
	suspendErr  error

	// a change of a role (sidecar_team_role_change_test.go)
	rolePlanOf func(asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error)
	roleSigned []string
	// those signed with the yes to lose keys
	roleSignedLosing []string
	roleDid          *sidecarTeamSigned
	roleErr          error
	singleOwner      bool
}

func testTeamPersonId(i int) string {
	return fmt.Sprintf("00000000-0000-0000-0000-%012x", i)
}

func newTestTeamPeopleSource(personCount int) *testTeamPeopleSource {
	return &testTeamPeopleSource{
		testTeamSource: newTestTeamSource(),
		personCount:    personCount,
		pageCount:      1000,
		personAt: func(i int) sidecarTeamPerson {
			// the source's own person is testTeamMemberId, the second
			return sidecarTeamPerson{
				memberId: testTeamPersonId(i), email: fmt.Sprintf("person-%d@example.invalid", i),
				role: SidecarTeamRoleMember, roleSigned: true, me: i == 2,
			}
		},
		gone:      map[int]bool{},
		suspended: map[string]bool{},
		plan:      &sidecarTeamRemovalPlan{planId: "shown", role: SidecarTeamRoleMember, signatureCount: 1, deviceIds: []string{"a", "b"}, repoIds: []string{"c"}},
		outcome:   &sidecarTeamRemovalOutcome{signature: SidecarTeamSignatureDone, endedDeviceCount: 2, endedKeyCount: 1},
		rolePlanOf: func(asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
			return &sidecarTeamRolePlan{digest: asked.memberId + " " + asked.address + " " + asked.role, from: SidecarTeamRoleMember, signaturesNeeded: 1}, nil
		},
		roleDid: &sidecarTeamSigned{signature: SidecarTeamSignatureDone},
	}
}

func (self *testTeamPeopleSource) people(ctx context.Context, after string) (*sidecarTeamPeoplePage, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount += 1
	if self.readErr != nil {
		return nil, self.readErr
	}
	first := 1
	if after != "" {
		if _, err := fmt.Sscanf(after[len(after)-12:], "%x", &first); err != nil {
			return nil, err
		}
		first += 1
	}
	page := &sidecarTeamPeoplePage{}
	for i := first; i <= self.personCount; i += 1 {
		if self.gone[i] {
			continue
		}
		if len(page.people) == self.pageCount {
			page.more = true
			break
		}
		person := self.personAt(i)
		person.suspended = person.suspended || self.suspended[person.memberId]
		page.people = append(page.people, person)
	}
	return page, page.check(testTeamMemberId, after)
}

func (self *testTeamPeopleSource) planRemoval(ctx context.Context, memberId string) (*sidecarTeamRemovalPlan, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.planCount += 1
	return self.plan, self.planErr
}

func (self *testTeamPeopleSource) removePerson(ctx context.Context, memberId string, planId string, losesKeys bool) (*sidecarTeamRemovalOutcome, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if planId != self.plan.planId {
		return nil, fmt.Errorf("the plan %q was sent, and %q shown", planId, self.plan.planId)
	}
	self.removed = append(self.removed, memberId)
	if losesKeys {
		self.removedLosing = append(self.removedLosing, memberId)
	}
	return self.outcome, self.removeErr
}

func (self *testTeamPeopleSource) setSuspended(ctx context.Context, memberId string, suspended bool) error {
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.suspensions = append(self.suspensions, fmt.Sprintf("%s %t", memberId, suspended))
	if self.suspendErr == nil {
		self.suspended[memberId] = suspended
	}
	return self.suspendErr
}

func (self *testTeamPeopleSource) setPeople(change func(source *testTeamPeopleSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

type testTeamPeopleListener func()

func (self testTeamPeopleListener) TeamPeopleChanged() {
	self()
}

// A People page on a source, and an app that holds its rows.
type testTeamPeopleView struct {
	*SidecarTeamPeopleViewController
	t      *testing.T
	source *testTeamPeopleSource
	member *testTeamMember
	app    *sidecarTestApp[SidecarTeamPeopleSnapshot]
	holder *sidecarTestHolder[SidecarTeamPersonRow]
}

func openTestTeamPeopleView(t *testing.T, ownerCtx context.Context, source *testTeamPeopleSource) *testTeamPeopleView {
	t.Helper()
	self := &testTeamPeopleView{t: t, source: source, member: &testTeamMember{}, holder: &sidecarTestHolder[SidecarTeamPersonRow]{}}
	self.SidecarTeamPeopleViewController = newSidecarTeamPeopleViewController(ownerCtx, source, self.member)
	self.app = &sidecarTestApp[SidecarTeamPeopleSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamPeopleSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarTeamPeopleSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(testTeamPeopleListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

// The numbers of the people the app holds, as first-last where they are whole.
func (self *testTeamPeopleView) shown() string {
	self.t.Helper()
	numbers := []int{}
	for _, row := range self.holder.rows {
		i := 0
		if _, err := fmt.Sscanf(row.Key[len(row.Key)-12:], "%x", &i); err != nil {
			self.t.Fatal(err)
		}
		numbers = append(numbers, i)
	}
	if len(numbers) == 0 {
		return ""
	}
	if last := numbers[len(numbers)-1]; sort.IntsAreSorted(numbers) && last-numbers[0] == len(numbers)-1 && 3 < len(numbers) {
		return fmt.Sprintf("%d-%d", numbers[0], last)
	}
	return strings.Trim(fmt.Sprint(numbers), "[]")
}

// A page's ids rise after the one it was read after, and a role this build does
// not know is told as none.
func TestSidecarTeamPeoplePageIsChecked(t *testing.T) {
	first, second := testTeamPersonId(0x10), testTeamPersonId(0x20)
	page := &sidecarTeamPeoplePage{people: []sidecarTeamPerson{
		{memberId: first, role: SidecarTeamRoleOwner, roleSigned: true, me: true},
		{memberId: second, role: "future_role", roleSigned: true},
	}}
	if err := page.check(first, ""); err != nil {
		t.Fatal(err)
	}
	if owner, future := page.people[0], page.people[1]; owner.role != SidecarTeamRoleOwner || !owner.roleSigned || future.role != "" || future.roleSigned {
		t.Fatalf("read as %+v and %+v", owner, future)
	}
	if err := (&sidecarTeamPeoplePage{}).check(first, first); err != nil {
		t.Fatalf("an empty last page: %v", err)
	}
	for name, page := range map[string]*sidecarTeamPeoplePage{
		"more after nothing":       {more: true},
		"no id":                    {people: []sidecarTeamPerson{{}}},
		"the zero id":              {people: []sidecarTeamPerson{{memberId: testTeamPersonId(0)}}},
		"a malformed id":           {people: []sidecarTeamPerson{{memberId: "not-an-id"}}},
		"a misplaced dash":         {people: []sidecarTeamPerson{{memberId: strings.Replace(testTeamPersonId(0xabc), "-", "", 1)}}},
		"the same id twice":        {people: []sidecarTeamPerson{{memberId: second}, {memberId: second}}},
		"one id, spelled two ways": {people: []sidecarTeamPerson{{memberId: strings.ReplaceAll(second, "-", "")}, {memberId: second}}},
		"ids that fall":            {people: []sidecarTeamPerson{{memberId: second}, {memberId: first}}},
		"another is me":            {people: []sidecarTeamPerson{{memberId: second, me: true}}},
	} {
		if page.check(first, "") == nil {
			t.Errorf("%s was taken", name)
		}
	}
	for _, after := range []string{first, second} {
		if (&sidecarTeamPeoplePage{people: []sidecarTeamPerson{{memberId: first}}}).check(first, after) == nil {
			t.Errorf("a page that begins at or before %s was taken", after)
		}
	}
}

// A person who waits for a seat waits for no admin: the server marks both as pending, and a
// row says one of the two.
func TestSidecarTeamPersonWaitsForASeat(t *testing.T) {
	for _, test := range []struct {
		wire           string
		pending        bool
		waitingForSeat bool
	}{
		{wire: `"role":"member"`},
		{wire: `"role":"member","pending":true`, pending: true},
		{wire: `"role":"member","pending":true,"waiting_for_seat":true`, waitingForSeat: true},
	} {
		member := &sidecarTeamServerMember{}
		if err := json.Unmarshal([]byte(`{"member_id":"`+testTeamPersonId(7)+`",`+test.wire+`}`), member); err != nil {
			t.Fatal(err)
		}
		person := sidecarTeamPersonOf(sidecarTeamMemberOf(member, nil, nil))
		row := sidecarTeamPersonRowOf(&person)
		if row.Key != testTeamPersonId(7) || row.Pending != test.pending || row.WaitingForSeat != test.waitingForSeat {
			t.Errorf("%s: pending %t, waits for a seat %t", test.wire, row.Pending, row.WaitingForSeat)
		}
	}
}

// The window goes forward through the server's pages and back, and says when it
// has everyone.
func TestSidecarTeamPeoplePages(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(320)
		source.pageCount = 70
		view := openTestTeamPeopleView(t, ownerCtx, source)
		snapshot := view.GetSnapshot()
		if view.shown() != "1-50" || !snapshot.List.HasOlder || snapshot.List.HasNewer || snapshot.List.TotalCount != -1 || !snapshot.ShowSearch {
			t.Fatalf("opened on %s: %+v", view.shown(), snapshot.List)
		}
		for range 10 {
			view.LoadOlder()
			sidecarViewSettle()
		}
		if view.shown() != "121-320" || view.GetSnapshot().List.HasOlder {
			t.Fatalf("at the end: %s", view.shown())
		}
		for range 10 {
			view.LoadNewer()
			sidecarViewSettle()
		}
		if view.shown() != "1-200" || view.GetSnapshot().List.HasNewer {
			t.Fatalf("back at the top: %s", view.shown())
		}
		view.app.checkGiven()
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestTeamPeopleView(t, ownerCtx, newTestTeamPeopleSource(3))
		if snapshot := view.GetSnapshot(); view.shown() != "1 2 3" || snapshot.List.TotalCount != 3 || snapshot.ShowSearch {
			t.Fatalf("a small team: %s, %+v", view.shown(), snapshot.List)
		}
	})
}

// People who left between two pages leave no gap and no repeat.
func TestSidecarTeamPeopleGoesBackPastPeopleWhoLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(400)
		source.pageCount = 70
		view := openTestTeamPeopleView(t, ownerCtx, source)
		for range 10 {
			view.LoadOlder()
			sidecarViewSettle()
		}
		source.setPeople(func(source *testTeamPeopleSource) {
			for i := 60; i <= 150; i += 1 {
				source.gone[i] = true
			}
		})
		for range 10 {
			view.LoadNewer()
			sidecarViewSettle()
		}
		view.Refresh()
		sidecarViewSettle()
		numbers := []string{}
		for _, row := range view.holder.rows {
			numbers = append(numbers, row.Key)
		}
		want := []string{}
		for i := 1; len(want) < len(numbers); i += 1 {
			if i < 60 || 150 < i {
				want = append(want, testTeamPersonId(i))
			}
		}
		if !slices.Equal(numbers, want) || len(numbers) < 150 {
			t.Fatalf("%d people from %s", len(numbers), view.shown())
		}
	})
}

// A search lists who matches from the whole Team, waits for the typing to pause,
// and gives everyone back.
func TestSidecarTeamPeopleSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(5000)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		reads := source.readCount
		for _, typed := range []string{"P", "PE", "PERSON-499", " Person-499"} {
			view.SetQuery(typed)
		}
		sidecarViewSettle()
		// 499 and 4990 to 4999
		if view.shown() != "499 4990 4991 4992 4993 4994 4995 4996 4997 4998 4999" || source.readCount-reads != 5 {
			t.Fatalf("found %s in %d reads", view.shown(), source.readCount-reads)
		}
		if snapshot := view.GetSnapshot(); snapshot.Query != " Person-499" || !snapshot.ShowSearch || snapshot.List.TotalCount != 11 {
			t.Fatalf("the search says %q, %+v", snapshot.Query, snapshot.List)
		}
		view.SetQuery("nobody")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadEmpty || !snapshot.ShowSearch {
			t.Fatalf("nobody found: %q", snapshot.Read.State)
		}
		view.SetQuery("")
		sidecarViewSettle()
		if view.shown() != "1-50" {
			t.Fatalf("everyone again: %s", view.shown())
		}
	})
}

// A refusal that says the list is not this person's destroys it, and one that
// passes keeps it.
func TestSidecarTeamPeopleRefusals(t *testing.T) {
	for code, state := range map[string]string{
		SidecarTeamErrorRole:          SidecarReadNotAllowed,
		SidecarTeamErrorSignedOut:     SidecarReadUnavailable,
		"credential":                  SidecarReadUnavailable,
		"wrong_member":                SidecarReadUnavailable,
		SidecarTeamErrorWrongNetwork:  SidecarReadUnavailable,
		"closed":                      SidecarReadUnavailable,
		sidecarTeamViewSessionChanged: SidecarReadUnavailable,
		SidecarTeamErrorUpgrade:       SidecarReadUnavailable,
		SidecarTeamErrorFailed:        SidecarReadContent,
		SidecarTeamErrorLimited:       SidecarReadContent,
		SidecarTeamErrorUnavailable:   SidecarReadContent,
	} {
		t.Run(code, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamPeopleSource(120)
				view := openTestTeamPeopleView(t, ownerCtx, source)
				source.setPeople(func(source *testTeamPeopleSource) { source.readErr = &sidecarTeamError{code: code} })
				view.Refresh()
				sidecarViewSettle()
				snapshot := view.GetSnapshot()
				kept := state == SidecarReadContent
				if snapshot.Read.State != state || snapshot.Read.ErrorId != code || (0 < len(view.holder.rows)) != kept {
					t.Fatalf("%q: %+v with %d rows", code, snapshot.Read, len(view.holder.rows))
				}
				source.setPeople(func(source *testTeamPeopleSource) { source.readErr = nil })
				view.Refresh()
				sidecarViewSettle()
				// what is held is read again with the page after it
				want := "1-50"
				if kept {
					want = "1-100"
				}
				if view.GetSnapshot().Read.State != SidecarReadContent || view.shown() != want {
					t.Fatalf("read again: %+v with %s", view.GetSnapshot().Read, view.shown())
				}
			})
		})
	}
}

// A role that moves away takes the list, the page and the removal with it at
// once, and one that comes back brings the list again.
func TestSidecarTeamPeopleFollowsTheRole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(5)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		view.openRemoval(3)
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleItAdmin }, false)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadNotAllowed || len(view.holder.rows) != 0 || snapshot.Person != nil || snapshot.Removal != nil {
			t.Fatalf("after the role went: %s", sidecarTestJson(t, snapshot))
		}
		reads := source.readCount
		view.Refresh()
		sidecarViewSettle()
		if source.readCount != reads {
			t.Fatal("the list was read for a role that has it not")
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAdmin }, false)
		sidecarViewSettle()
		if view.shown() != "1-5" {
			t.Fatalf("after the role came back: %s", view.shown())
		}
	})
}

// The list is read again when the Team's people moved, and not for a read that
// says they are the same.
func TestSidecarTeamPeopleFollowsTheTeam(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		source.now.peopleStamp = 1
		view := openTestTeamPeopleView(t, ownerCtx, source)
		reads := source.readCount
		source.read(nil)
		sidecarViewSettle()
		if source.readCount != reads {
			t.Fatalf("%d reads for people who are the same", source.readCount-reads)
		}
		source.setPeople(func(source *testTeamPeopleSource) { source.personCount = 5 })
		source.read(func(facts *sidecarTeamFacts) { facts.peopleStamp = 2 })
		sidecarViewSettle()
		if source.readCount != reads+1 || view.shown() != "1-5" {
			t.Fatalf("%d reads, %s", source.readCount-reads, view.shown())
		}
	})
}

// The person's page and removal opened, with its plan shown.
func (self *testTeamPeopleView) openRemoval(i int) *SidecarTeamRemoval {
	self.t.Helper()
	self.OpenPerson(testTeamPersonId(i))
	self.OpenRemoval(testTeamPersonId(i))
	sidecarViewSettle()
	snapshot := self.GetSnapshot()
	if snapshot.Person == nil || snapshot.Person.Row.Key != testTeamPersonId(i) || snapshot.Removal == nil || snapshot.Removal.StateId != SidecarTeamStepConfirm {
		self.t.Fatalf("the removal opened as %+v", snapshot.Removal)
	}
	return snapshot.Removal
}

// A removal shows what it signs, is sent once as it was shown, and takes the
// person off the list.
func TestSidecarTeamPeopleRemoval(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		removal := view.openRemoval(3)
		if removal.DeviceCount != 2 || removal.AgentCount != 0 || removal.ProjectCount != 1 || removal.SignaturesNeeded != 1 ||
			removal.RoleId != SidecarTeamRoleMember || removal.Email != "person-3@example.invalid" {
			t.Fatalf("the plan: %+v", removal)
		}
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.ConfirmRemoval(removal.Id + 1)
		view.ConfirmRemoval(removal.Id)
		view.ConfirmRemoval(removal.Id)
		view.CancelRemoval(removal.Id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Removal.StateId != SidecarTeamStepSending || snapshot.Person.RemoveReasonId != SidecarTeamNotBusy {
			t.Fatalf("while it is sent: %+v", snapshot.Removal)
		}
		source.setPeople(func(source *testTeamPeopleSource) { source.gone[3] = true })
		close(hold)
		sidecarViewSettle()
		done := view.GetSnapshot().Removal
		if !slices.Equal(source.removed, []string{testTeamPersonId(3)}) || done.StateId != SidecarTeamStepDone ||
			done.SignatureId != SidecarTeamSignatureDone || done.EndedDeviceCount != 2 || done.EndedKeyCount != 1 {
			t.Fatalf("removed %v: %+v", source.removed, done)
		}
		if view.shown() != "1 2 4" || source.refreshCount == 0 {
			t.Fatalf("the list still has %s", view.shown())
		}
		view.CancelRemoval(removal.Id)
		sidecarViewSettle()
		if view.GetSnapshot().Removal != nil {
			t.Fatal("the outcome did not close")
		}
	})
}

// A person is one in both spellings of the id: one removal, of nobody else, and never one's own.
func TestSidecarTeamPeopleRemovesOnceInEitherSpelling(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		own := testTeamMemberId
		for _, spelling := range []string{own, idDigitsOf(own)} {
			view.OpenPerson(spelling)
			view.OpenRemoval(spelling)
			sidecarViewSettle()
			if removal := view.GetSnapshot().Removal; removal != nil {
				t.Fatalf("one's own removal opened as %s: %+v", spelling, removal)
			}
		}
		view.OpenPerson(idDigitsOf(testTeamPersonId(3)))
		view.OpenRemoval(idDigitsOf(testTeamPersonId(3)))
		sidecarViewSettle()
		removal := view.GetSnapshot().Removal
		if removal == nil || removal.MemberId != testTeamPersonId(3) {
			t.Fatalf("opened by its digits: %+v", removal)
		}
		source.setPeople(func(source *testTeamPeopleSource) { source.gone[3] = true })
		view.ConfirmRemoval(removal.Id)
		sidecarViewSettle()
		view.CancelRemoval(removal.Id)
		view.ClosePerson()
		sidecarViewSettle()
		for _, spelling := range []string{testTeamPersonId(3), idDigitsOf(testTeamPersonId(3))} {
			view.OpenPerson(spelling)
			sidecarViewSettle()
			if person := view.GetSnapshot().Person; person != nil {
				t.Fatalf("the removed person is still there as %s: %+v", spelling, person)
			}
		}
		if !slices.Equal(source.removed, []string{testTeamPersonId(3)}) || view.shown() != "1 2 4" {
			t.Fatalf("removed %v, the list has %s", source.removed, view.shown())
		}
	})
}

// A plan that moved since it was shown is not sent.
func TestSidecarTeamPeopleRemovalIsWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		removal := view.openRemoval(3)
		source.setPeople(func(source *testTeamPeopleSource) {
			plan := *source.plan
			plan.agentIds = []string{"d"}
			source.plan = &plan
		})
		view.ConfirmRemoval(removal.Id)
		sidecarViewSettle()
		if failed := view.GetSnapshot().Removal; len(source.removed) != 0 || failed.StateId != SidecarTeamStepFailed || failed.ErrorId != SidecarTeamErrorChanged {
			t.Fatalf("%d sent: %+v", len(source.removed), failed)
		}
		if again := view.openRemoval(3); again.AgentCount != 1 {
			t.Fatalf("opened again: %+v", again)
		}
	})
}

// Keys that would be lost for good are named, and the removal waits for a yes of its
// own to them. What only waits, and goes on, asks for none.
func TestSidecarTeamPeopleRemovalNamesTheKeysThatGo(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		waits := SidecarInboxKeysLoss{KindId: SidecarInboxKindGroup, RepoId: "repo-a", KeysId: SidecarInboxKeysOthers, Notice: "Another device reads it."}
		goes := SidecarInboxKeysLoss{KindId: SidecarInboxKindAdmin, RepoId: "repo-b", KeysId: SidecarInboxKeysNobody, Holds: true, Notice: "Nobody else reads it."}
		losing := func(losses ...SidecarInboxKeysLoss) {
			source.setPeople(func(source *testTeamPeopleSource) {
				plan := *source.plan
				plan.losses = losses
				source.plan = &plan
			})
		}

		losing(waits)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		removal := view.openRemoval(3)
		if removal.InboxKeys.Len() != 1 || *removal.InboxKeys.Get(0) != waits || removal.AsksLoseKeys || !removal.CanConfirm {
			t.Fatalf("keys that go on: %+v", removal)
		}
		view.SetRemovalLosesKeys(removal.Id, true)
		sidecarViewSettle()
		if view.GetSnapshot().Removal.LosesKeys {
			t.Fatal("a yes was taken to what nobody asked")
		}
		view.CancelRemoval(removal.Id)
		sidecarViewSettle()

		losing(waits, goes)
		removal = view.openRemoval(3)
		if removal.InboxKeys.Len() != 2 || *removal.InboxKeys.Get(1) != goes || !removal.AsksLoseKeys || removal.LosesKeys || removal.CanConfirm {
			t.Fatalf("keys that nobody else has: %+v", removal)
		}
		// the app's copy is its own
		removal.InboxKeys.Get(1).Holds = false
		view.ConfirmRemoval(removal.Id)
		view.SetRemovalLosesKeys(removal.Id+1, true)
		sidecarViewSettle()
		if held := view.GetSnapshot().Removal; len(source.removed) != 0 || held.StateId != SidecarTeamStepConfirm || held.LosesKeys || !held.InboxKeys.Get(1).Holds {
			t.Fatalf("without the yes, %d sent: %+v", len(source.removed), held)
		}
		view.SetRemovalLosesKeys(removal.Id, true)
		view.SetRemovalLosesKeys(removal.Id, false)
		view.ConfirmRemoval(removal.Id)
		sidecarViewSettle()
		if len(source.removed) != 0 {
			t.Fatal("it was sent though the yes was taken back")
		}
		view.SetRemovalLosesKeys(removal.Id, true)
		sidecarViewSettle()
		if asked := view.GetSnapshot().Removal; !asked.LosesKeys || !asked.CanConfirm {
			t.Fatalf("with the yes: %+v", asked)
		}
		view.ConfirmRemoval(removal.Id)
		sidecarViewSettle()
		if done := view.GetSnapshot().Removal; done.StateId != SidecarTeamStepDone || !slices.Equal(source.removedLosing, []string{testTeamPersonId(3)}) {
			t.Fatalf("sent with the yes %v: %+v", source.removedLosing, done)
		}
	})
}

// A yes is to the keys that were named: more of them ask again, and fewer do not.
func TestSidecarTeamPeopleRemovalLosesWhatWasNamed(t *testing.T) {
	first := SidecarInboxKeysLoss{KindId: SidecarInboxKindGroup, RepoId: "repo-a", KeysId: SidecarInboxKeysNobody, Holds: true}
	second := SidecarInboxKeysLoss{KindId: SidecarInboxKindRecord, RepoId: "repo-b", KeysId: SidecarInboxKeysNobody, Holds: true}
	for _, test := range []struct {
		name  string
		shown sidecarInboxKeysLosses
		now   sidecarInboxKeysLosses
		sent  int
	}{
		{"one more", sidecarInboxKeysLosses{first}, sidecarInboxKeysLosses{first, second}, 0},
		{"another", sidecarInboxKeysLosses{first}, sidecarInboxKeysLosses{second}, 0},
		{"one less", sidecarInboxKeysLosses{first, second}, sidecarInboxKeysLosses{second}, 1},
		{"none left", sidecarInboxKeysLosses{first}, nil, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamPeopleSource(4)
				losing := func(losses sidecarInboxKeysLosses) {
					source.setPeople(func(source *testTeamPeopleSource) {
						plan := *source.plan
						plan.losses = losses
						source.plan = &plan
					})
				}
				losing(test.shown)
				view := openTestTeamPeopleView(t, ownerCtx, source)
				removal := view.openRemoval(3)
				view.SetRemovalLosesKeys(removal.Id, true)
				losing(test.now)
				view.ConfirmRemoval(removal.Id)
				sidecarViewSettle()
				ended := view.GetSnapshot().Removal
				if len(source.removed) != test.sent || (test.sent == 0) != (ended.ErrorId == SidecarTeamErrorChanged) {
					t.Fatalf("%d sent: %+v", len(source.removed), ended)
				}
			})
		})
	}
}

// Each way a removal can end short of done says which, and what stands.
func TestSidecarTeamPeopleRemovalOutcomes(t *testing.T) {
	for _, test := range []struct {
		name      string
		outcome   *sidecarTeamRemovalOutcome
		err       error
		state     string
		errorId   string
		signature string
		// the person is off the list
		gone bool
	}{
		{"other admins must sign", &sidecarTeamRemovalOutcome{signature: SidecarTeamSignatureProposed}, nil,
			SidecarTeamStepDone, "", SidecarTeamSignatureProposed, true},
		{"its signature waits for a connection", &sidecarTeamRemovalOutcome{signature: SidecarTeamSignaturePending}, nil,
			SidecarTeamStepDone, "", SidecarTeamSignaturePending, true},
		{"its signature is owed", &sidecarTeamRemovalOutcome{signature: SidecarTeamSignatureNone}, &sidecarTeamError{code: SidecarTeamErrorSignatureOwed},
			SidecarTeamStepFailed, SidecarTeamErrorSignatureOwed, SidecarTeamSignatureNone, true},
		{"the server refuses", nil, &sidecarTeamError{code: "refused", message: "the last Owner"},
			SidecarTeamStepFailed, "refused", SidecarTeamSignatureNone, false},
		{"the answer is lost", nil, &sidecarTeamError{code: SidecarTeamErrorUnknown},
			SidecarTeamStepFailed, SidecarTeamErrorUnknown, SidecarTeamSignatureNone, false},
		{"keys would go that nobody named", nil, &sidecarTeamError{code: SidecarTeamErrorInboxKeys},
			SidecarTeamStepFailed, SidecarTeamErrorInboxKeys, SidecarTeamSignatureNone, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamPeopleSource(4)
				source.outcome, source.removeErr = test.outcome, test.err
				view := openTestTeamPeopleView(t, ownerCtx, source)
				removal := view.openRemoval(3)
				view.ConfirmRemoval(removal.Id)
				sidecarViewSettle()
				ended := view.GetSnapshot().Removal
				if ended.StateId != test.state || ended.ErrorId != test.errorId || ended.SignatureId != test.signature || len(source.removed) != 1 {
					t.Fatalf("%d sent: %+v", len(source.removed), ended)
				}
				if gone := view.shown() == "1 2 4"; gone != test.gone || source.refreshCount == 0 {
					t.Fatalf("the list has %s", view.shown())
				}
			})
		})
	}
}

// Nobody removes themselves, a person is removed from their page alone, and one
// whose signature is owed can have it made without a page.
func TestSidecarTeamPeopleRemovalIsOffered(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		source.now.owedMemberIds = []string{testTeamPersonId(9)}
		view := openTestTeamPeopleView(t, ownerCtx, source)
		view.OpenPerson(testTeamMemberId)
		view.OpenRemoval(testTeamMemberId)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Removal != nil || snapshot.Person.RemoveReasonId != SidecarTeamNotMe {
			t.Fatalf("their own page: %+v", snapshot.Person)
		}
		view.OpenRemoval(testTeamPersonId(3))
		sidecarViewSettle()
		if view.GetSnapshot().Removal != nil || source.planCount != 0 {
			t.Fatal("a removal opened without the person's page")
		}
		if owed := view.GetSnapshot().OwedMemberIds.getAll(); !slices.Equal(owed, []string{testTeamPersonId(9)}) {
			t.Fatalf("owed: %v", owed)
		}
		view.OpenRemoval(testTeamPersonId(9))
		sidecarViewSettle()
		removal := view.GetSnapshot().Removal
		if removal == nil || removal.StateId != SidecarTeamStepConfirm || removal.Email != "" {
			t.Fatalf("the owed one: %+v", removal)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.offline = true }, false)
		view.ConfirmRemoval(removal.Id)
		sidecarViewSettle()
		if len(source.removed) != 0 {
			t.Fatal("sent without a connection")
		}
	})
}

// The person's page ends their access at once and gives it back, each while it is offered, and nothing of it without a connection.
func TestSidecarTeamPeopleSuspendsFromThePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		id := testTeamPersonId(3)
		view.OpenPerson(id)
		sidecarViewSettle()
		if person := view.GetSnapshot().Person; !person.CanSuspend || person.CanRestore {
			t.Fatalf("the page offers %+v", person)
		}
		view.RestorePerson(id)
		view.SuspendPerson(testTeamPersonId(2))
		view.SuspendPerson(id)
		sidecarViewSettle()
		person := view.GetSnapshot().Person
		if !slices.Equal(source.suspensions, []string{id + " true"}) || person == nil || !person.Row.Suspended || person.CanSuspend || !person.CanRestore {
			t.Fatalf("after %v the page is %+v", source.suspensions, person)
		}
		view.SuspendPerson(id)
		view.RestorePerson(id)
		sidecarViewSettle()
		if person := view.GetSnapshot().Person; !slices.Equal(source.suspensions, []string{id + " true", id + " false"}) || person.Row.Suspended || !person.CanSuspend {
			t.Fatalf("after %v the page is %+v", source.suspensions, person)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.offline = true }, false)
		sidecarViewSettle()
		view.SuspendPerson(id)
		sidecarViewSettle()
		if person := view.GetSnapshot().Person; len(source.suspensions) != 2 || person.CanSuspend {
			t.Fatalf("offline it sent %v: %+v", source.suspensions, person)
		}
	})
}

// A removal that waits says whose removals come first and offers to end the access
// now, which leaves the person on the list; their page gives it back. A removal
// refused for another reason, or whose answer was lost, offers nothing, and one
// that this device couldn't plan does.
func TestSidecarTeamPeopleSuspends(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		source.outcome = nil
		source.removeErr = &sidecarTeamError{code: SidecarTeamErrorAdminsUnsigned, canSuspend: true, unsignedMemberIds: []string{testTeamPersonId(9)}}
		view := openTestTeamPeopleView(t, ownerCtx, source)
		id := testTeamPersonId(3)
		view.OpenPerson(testTeamMemberId)
		view.SuspendPerson(testTeamMemberId)
		view.SuspendPerson(id)
		view.RestorePerson(id)
		sidecarViewSettle()
		if person := view.GetSnapshot().Person; len(source.suspensions) != 0 || person.CanSuspend || person.CanRestore {
			t.Fatalf("sent %v with nothing offered", source.suspensions)
		}

		view.ConfirmRemoval(view.openRemoval(3).Id)
		sidecarViewSettle()
		waits := view.GetSnapshot().Removal
		if waits.StateId != SidecarTeamStepFailed || waits.ErrorId != SidecarTeamErrorAdminsUnsigned || !waits.CanSuspend ||
			!slices.Equal(waits.UnsignedMemberIds.getAll(), []string{testTeamPersonId(9)}) {
			t.Fatalf("the removal that waits: %+v", waits)
		}
		view.SuspendPerson(testTeamPersonId(4))
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.SuspendPerson(id)
		view.SuspendPerson(id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Removal != nil || snapshot.Suspension == nil || snapshot.Suspension.StateId != SidecarTeamStepSending ||
			!snapshot.Suspension.Suspends || snapshot.Person.RemoveReasonId != SidecarTeamNotBusy {
			t.Fatalf("while it is sent: %s", sidecarTestJson(t, snapshot))
		}
		source.set(func(source *testTeamSource) { source.hold = nil })
		close(hold)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Suspension.StateId != SidecarTeamStepDone || !snapshot.Person.Row.Suspended || !snapshot.Person.CanRestore ||
			snapshot.Person.RoleReasonId != SidecarTeamRoleNotAdmitted || view.shown() != "1-4" {
			t.Fatalf("suspended: %s", sidecarTestJson(t, snapshot))
		}

		source.setPeople(func(source *testTeamPeopleSource) {
			source.suspendErr = &sidecarTeamError{code: "refused", message: "an Owner's"}
		})
		view.RestorePerson(id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Suspension.StateId != SidecarTeamStepFailed || snapshot.Suspension.ErrorId != "refused" || snapshot.Suspension.Suspends || !snapshot.Person.CanRestore {
			t.Fatalf("a refused return: %+v", snapshot.Suspension)
		}
		view.CloseSuspension()
		source.setPeople(func(source *testTeamPeopleSource) { source.suspendErr = nil })
		view.RestorePerson(id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Suspension.StateId != SidecarTeamStepDone || snapshot.Person.CanRestore || snapshot.Person.Row.Suspended {
			t.Fatalf("brought back: %s", sidecarTestJson(t, snapshot))
		}
		if want := []string{id + " true", id + " false", id + " false"}; !slices.Equal(source.suspensions, want) {
			t.Fatalf("sent %v", source.suspensions)
		}

		for _, refusal := range []*sidecarTeamError{{code: SidecarTeamErrorLastOwner}, {code: SidecarTeamErrorUnknown}} {
			source.setPeople(func(source *testTeamPeopleSource) { source.removeErr = refusal })
			view.ConfirmRemoval(view.openRemoval(3).Id)
			sidecarViewSettle()
			if refused := view.GetSnapshot().Removal; refused.StateId != SidecarTeamStepFailed || refused.CanSuspend || refused.UnsignedMemberIds.Len() != 0 {
				t.Fatalf("%s offers the end of the access: %+v", refusal.code, refused)
			}
		}
		source.setPeople(func(source *testTeamPeopleSource) { source.planErr = &sidecarTeamError{code: SidecarTeamErrorFailed} })
		view.OpenRemoval(id)
		sidecarViewSettle()
		if unplanned := view.GetSnapshot().Removal; unplanned.StateId != SidecarTeamStepFailed || !unplanned.CanSuspend {
			t.Fatalf("a removal this device couldn't plan: %+v", unplanned)
		}
	})
}

// How the Team's admins stand is for whoever may remove people.
func TestSidecarTeamPeopleSaysHowTheAdminsStand(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(2)
		source.now.adminsStanding = SidecarTeamAdminsShort
		view := openTestTeamPeopleView(t, ownerCtx, source)
		if standing := view.GetSnapshot().AdminsStandingId; standing != SidecarTeamAdminsShort {
			t.Fatalf("the admins stand %q", standing)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember }, false)
		sidecarViewSettle()
		if standing := view.GetSnapshot().AdminsStandingId; standing != "" {
			t.Fatalf("a Member is told %q", standing)
		}
	})
}

// Another sign-in ends the page and clears it, and an answer that was out for it
// is not shown.
func TestSidecarTeamPeopleEndsWithItsSignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(400)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.LoadOlder()
		view.Refresh()
		view.member.leave()
		close(hold)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != SidecarTeamErrorSignedOut || snapshot.List.Count != 0 ||
			snapshot.Rows.Len() != 0 {
			t.Fatalf("after the sign-in ended: %s", sidecarTestJson(t, snapshot))
		}
	})
}
