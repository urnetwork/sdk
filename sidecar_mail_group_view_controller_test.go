//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_group_view_controller_test.go -- the group screens against a
// network of the test's own: whom a person can add and remove, that an act is
// made once and for the group that was shown, and that nothing of an earlier
// group at the address is left.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	testMailDana  = "02"
	testMailRobin = "03"
	testMailLater = "99999999-9999-9999-9999-999999999999"
)

// A mailbox with a network of three people and their Team.
type testMailTeam struct {
	*testMailbox
	team    *sidecarDeskTeam
	teamErr error
	// what an act answers; it is made all the same where made is true
	writeErr error
	made     bool
	// why a person cannot be added
	personErr map[string]error

	teamReads int
	writes    []string
}

func newTestMailTeam() *testMailTeam {
	self := &testMailTeam{
		testMailbox: newTestMailbox(100),
		team: &sidecarDeskTeam{
			memberId: "01", standing: true, canInvite: true,
			names: map[string]string{testMailDana: "dana@home.example", testMailRobin: "Robin"},
		},
		personErr: map[string]error{},
	}
	self.book.people = []*sidecarDeskPerson{
		{memberId: "01", role: "owner", me: true, addresses: []string{testMailSam}},
		{memberId: testMailDana, role: "member", addresses: []string{"dana@net.example"}},
		{memberId: testMailRobin, role: "member"},
	}
	self.book.groups[0].localPart = "family"
	mailAt := self.mailAt
	self.mailAt = func(i int) *sidecarDeskMail {
		mail := mailAt(i)
		if i%2 == 0 {
			mail.address = testMailFamily
			mail.repoId = testMailGroup
		}
		return mail
	}
	self.unread = &sidecarDeskUnread{addresses: map[string]int{testMailFamily: 4}, complete: true}
	return self
}

// Puts another book in place of the one there is, with the group changed; nil
// takes the group away.
func (self *testMailTeam) setGroup(change func(group *sidecarDeskGroup)) {
	self.do(func() {
		book := *self.book
		if change == nil {
			book.groups = nil
		} else {
			group := *book.groups[0]
			change(&group)
			book.groups = []*sidecarDeskGroup{&group}
		}
		self.book = &book
	})
}

func (self *testMailTeam) setMembers(memberIds ...string) {
	self.setGroup(func(group *sidecarDeskGroup) {
		group.members = nil
		for _, id := range memberIds {
			group.members = append(group.members, &sidecarDeskMember{memberId: id, me: id == "01"})
		}
	})
}

func (self *testMailTeam) readTeam(ctx context.Context, memberIds []string) (*sidecarDeskTeam, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.teamReads += 1
	return self.team, self.teamErr
}

func (self *testMailTeam) write(ctx context.Context, what string, change func()) error {
	var delay time.Duration
	self.do(func() {
		self.presses = append(self.presses, ctx)
		self.writes = append(self.writes, what)
		delay = self.flagDelay
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	err, made := func() (error, bool) {
		self.lock.Lock()
		defer self.lock.Unlock()
		return self.writeErr, self.writeErr == nil || self.made
	}()
	if made {
		change()
		self.tell(true)
	}
	return err
}

func (self *testMailTeam) addPeople(ctx context.Context, group sidecarDeskGroupRef, memberIds []string) ([]sidecarDeskPersonAnswer, error) {
	answers := []sidecarDeskPersonAnswer{}
	err := self.write(ctx, fmt.Sprintf("add %s %s %s", group.localPart, group.repoId[:2], strings.Join(memberIds, ",")), func() {
		self.setGroup(func(group *sidecarDeskGroup) {
			for _, id := range memberIds {
				answers = append(answers, sidecarDeskPersonAnswer{memberId: id, err: self.personErr[id]})
				if self.personErr[id] == nil {
					group.members = append(slices.Clone(group.members), &sidecarDeskMember{memberId: id})
				}
			}
		})
	})
	if err != nil {
		return nil, err
	}
	return answers, nil
}

func (self *testMailTeam) removePerson(ctx context.Context, group sidecarDeskGroupRef, memberId string) error {
	return self.write(ctx, fmt.Sprintf("remove %s %s %s", group.localPart, group.repoId[:2], memberId), func() {
		self.setGroup(func(group *sidecarDeskGroup) {
			group.members = slices.DeleteFunc(slices.Clone(group.members), func(member *sidecarDeskMember) bool { return member.memberId == memberId })
		})
	})
}

func (self *testMailTeam) deleteGroup(ctx context.Context, group sidecarDeskGroupRef) error {
	return self.write(ctx, fmt.Sprintf("delete %s %s", group.localPart, group.repoId[:2]), func() {
		self.setGroup(nil)
	})
}

func (self *testMailTeam) checkAddress(ctx context.Context, localPart string) (*sidecarDeskAddressCheck, error) {
	return &sidecarDeskAddressCheck{address: localPart + "@net.example", available: localPart != "family", reason: "taken"}, nil
}

func (self *testMailTeam) createGroup(ctx context.Context, group *sidecarDeskNewGroup) (*sidecarDeskCreatedGroup, error) {
	what := fmt.Sprintf("create %s %q private=%t %s", group.localPart, group.name, group.private, strings.Join(group.memberIds, ","))
	if err := self.write(ctx, what, func() {}); err != nil {
		return nil, err
	}
	created := &sidecarDeskCreatedGroup{repoId: testMailLater}
	for _, id := range group.memberIds {
		created.people = append(created.people, sidecarDeskPersonAnswer{memberId: id, err: self.personErr[id]})
	}
	return created, nil
}

func (self *testMailTeam) checkWrites(t *testing.T, writes ...string) {
	t.Helper()
	got := func() []string {
		self.lock.Lock()
		defer self.lock.Unlock()
		got := self.writes
		self.writes = nil
		return got
	}()
	if !slices.Equal(got, writes) {
		t.Fatalf("wrote %q, not %q", got, writes)
	}
}

func openTestMailGroup(ctx context.Context, team *testMailTeam) *SidecarMailGroupViewController {
	desk := newSidecarMailDesk(ctx, team, defaultSidecarMailDeskSettings())
	group := newSidecarMailGroupViewController(ctx, team, desk, defaultSidecarMailGroupSettings())
	group.ShowGroup(testMailFamily)
	group.Start()
	sidecarViewSettle()
	return group
}

func testMailPersons(list *SidecarMailPersonList) string {
	persons := []string{}
	for i := range list.Len() {
		person := list.Get(i)
		text := person.Key + ":" + person.Name
		if person.Chosen {
			text += "*"
		}
		if person.Task != nil {
			text += "!" + person.Task.State
		}
		persons = append(persons, text)
	}
	return strings.Join(persons, " ")
}

func TestMailGroupShows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		team := newTestMailTeam()
		team.setMembers(testMailRobin, "01", testMailDana)
		group := openTestMailGroup(ctx, team)
		snapshot := group.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || !snapshot.Manages || !snapshot.CanManage || snapshot.RepoId != testMailGroup || !snapshot.Receives {
			t.Fatalf("it is %+v, read %+v", snapshot, snapshot.Read)
		}
		if persons := testMailPersons(snapshot.Persons); persons != "01: 02:dana@home.example 03:Robin" {
			t.Fatalf("its people are %q", persons)
		}
		if me := snapshot.Persons.Get(0); !me.Me || me.CanRemove || me.Role != "owner" || !snapshot.Persons.Get(1).CanRemove {
			t.Fatalf("the person is %+v", me)
		}
		if snapshot.Mail.Len() != 3 || snapshot.MailUnread == nil || snapshot.MailUnread.Count != 4 {
			t.Fatalf("%d messages, unread %+v", snapshot.Mail.Len(), snapshot.MailUnread)
		}
		if snapshot.People != nil || snapshot.PeopleRows.Len() != 0 {
			t.Fatal("Add people is open")
		}
		if requests := team.takeRequests(); len(requests) != 1 || !slices.Equal(requests[0].addresses, []string{testMailFamily}) || requests[0].limit != 3 {
			t.Fatalf("asked for %+v", requests)
		}
		group.ShowGroup("nobody@net.example")
		sidecarViewSettle()
		if snapshot := group.GetSnapshot(); snapshot.Read.State != SidecarReadEmpty || snapshot.Persons.Len() != 0 || snapshot.Mail.Len() != 0 {
			t.Fatalf("a group there is not is %+v", snapshot.Read)
		}
	})
}

func TestMailGroupRemovesWhomWasConfirmed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		team := newTestMailTeam()
		team.setMembers("01", testMailDana)
		group := openTestMailGroup(ctx, team)
		// not the person, nobody of another group, and nobody who is not in it
		group.RemovePerson("01", testMailGroup)
		group.RemovePerson(testMailDana, testMailLater)
		group.RemovePerson(testMailRobin, testMailGroup)
		group.RemovePerson(testMailDana, "")
		sidecarViewSettle()
		team.checkWrites(t)

		team.do(func() { team.flagDelay = time.Second })
		group.RemovePerson(testMailDana, testMailGroup)
		group.RemovePerson(testMailDana, testMailGroup)
		group.Delete(testMailGroup)
		time.Sleep(time.Millisecond)
		snapshot := group.GetSnapshot()
		if snapshot.Act != SidecarMailGroupActRemove || snapshot.ActMemberId != testMailDana || snapshot.Task.State != SidecarMailTaskRunning || snapshot.CanManage {
			t.Fatalf("while it runs: %q %+v", snapshot.Act, snapshot.Task)
		}
		// the screen hides and shows meanwhile: it is the same act
		group.Stop()
		group.Start()
		time.Sleep(2 * time.Second)
		team.checkWrites(t, "remove family 22 02")
		snapshot = group.GetSnapshot()
		if snapshot.Task.State != SidecarMailTaskDone || snapshot.PersonCount != 1 {
			t.Fatalf("it is %+v with %d people", snapshot.Task, snapshot.PersonCount)
		}
	})
}

func TestMailGroupOfAnotherManagerCannotBeChanged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		team := newTestMailTeam()
		team.setMembers("01", testMailDana)
		team.setGroup(func(group *sidecarDeskGroup) { group.manages = false })
		group := openTestMailGroup(ctx, team)
		group.OpenAddPeople()
		group.RemovePerson(testMailDana, testMailGroup)
		group.Delete(testMailGroup)
		sidecarViewSettle()
		team.checkWrites(t)
		snapshot := group.GetSnapshot()
		if snapshot.CanManage || snapshot.People != nil || snapshot.Persons.Get(1).CanRemove || snapshot.Mail.Len() != 3 {
			t.Fatalf("it is %+v", snapshot)
		}

		// management that ends closes Add people
		team.setGroup(func(group *sidecarDeskGroup) { group.manages = true })
		team.tell(true)
		sidecarViewSettle()
		group.OpenAddPeople()
		sidecarViewSettle()
		if group.GetSnapshot().People == nil {
			t.Fatal("Add people did not open")
		}
		team.setGroup(func(group *sidecarDeskGroup) { group.manages = false })
		team.tell(true)
		sidecarViewSettle()
		if group.GetSnapshot().People != nil {
			t.Fatal("Add people stayed open")
		}
	})
}

// Another group at the same address: nothing of the earlier one is left, and an
// answer on its way is not this one's.
func TestMailGroupReplaced(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		team := newTestMailTeam()
		team.setMembers("01")
		group := openTestMailGroup(ctx, team)
		group.OpenAddPeople()
		group.ChoosePerson(testMailDana, true)
		sidecarViewSettle()
		team.do(func() {
			team.flagDelay = time.Second
			team.writeErr = &sidecarMailRefusal{code: "MAIL_OFF"}
		})
		group.AddChosen()
		time.Sleep(time.Millisecond)
		team.setGroup(func(group *sidecarDeskGroup) { group.repoId = testMailLater })
		team.tell(true)
		time.Sleep(2 * time.Second)
		snapshot := group.GetSnapshot()
		if snapshot.RepoId != testMailLater || snapshot.Task.State != SidecarMailTaskNone || snapshot.People != nil {
			t.Fatalf("it is %+v, %+v", snapshot, snapshot.Task)
		}
		// the mail there is of the earlier group: not shown, nor counted
		if snapshot.Mail.Len() != 0 || snapshot.MailUnread != nil || snapshot.MailRead.State != SidecarReadEmpty {
			t.Fatalf("%d messages of the earlier group, unread %+v", snapshot.Mail.Len(), snapshot.MailUnread)
		}
		team.checkWrites(t, "add family 22 02")
		group.Delete(testMailGroup)
		sidecarViewSettle()
		team.checkWrites(t)
	})
}

func TestMailGroupDeleted(t *testing.T) {
	for _, vector := range []struct {
		name string
		err  error
		made bool
		// deleted, and what it came to
		deleted bool
		state   string
	}{
		{"answered", nil, true, true, SidecarMailTaskDone},
		{"no answer, and it is gone", &sidecarMailRefusal{unknown: true}, true, true, SidecarMailTaskDone},
		{"no answer, and it stands", &sidecarMailRefusal{unknown: true}, false, false, SidecarMailTaskUnknown},
		{"refused", &sidecarMailRefusal{code: "group_changed"}, false, false, SidecarMailTaskRefused},
		{"waits", &sidecarMailRefusal{approvalId: "approval"}, false, false, SidecarMailTaskWaiting},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			team := newTestMailTeam()
			group := openTestMailGroup(ctx, team)
			team.do(func() {
				team.writeErr = vector.err
				team.made = vector.made
			})
			group.Delete(testMailGroup)
			sidecarViewSettle()
			time.Sleep(time.Hour)
			team.checkWrites(t, "delete family 22")
			snapshot := group.GetSnapshot()
			if snapshot.Deleted != vector.deleted || snapshot.Task.State != vector.state || snapshot.CanManage == vector.deleted {
				t.Fatalf("%s: deleted %t, %+v, can manage %t", vector.name, snapshot.Deleted, snapshot.Task, snapshot.CanManage)
			}
			if vector.deleted {
				group.Delete(testMailGroup)
				sidecarViewSettle()
				team.checkWrites(t)
			}
		})
	}
}

func TestMailGroupAddsWhoWasChosen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		team := newTestMailTeam()
		team.setMembers("01")
		group := openTestMailGroup(ctx, team)
		group.OpenAddPeople()
		group.AddChosen()
		// one who is in it, and one there is not
		group.ChoosePerson("01", true)
		group.ChoosePerson("77", true)
		sidecarViewSettle()
		team.checkWrites(t)
		snapshot := group.GetSnapshot()
		if snapshot.People.Scope != SidecarMailPeopleTeam || !snapshot.People.CanInvite || snapshot.People.ChosenCount != 0 || snapshot.CanAdd {
			t.Fatalf("those to choose from are %+v", snapshot.People)
		}
		if people := testMailPersons(snapshot.PeopleRows); people != "02:dana@home.example 03:Robin" {
			t.Fatalf("they are %q", people)
		}

		// one is added, and one waits for an approval and stays chosen
		team.do(func() {
			team.personErr[testMailRobin] = &sidecarMailRefusal{approvalId: "approval"}
			// the second press comes while the first is on its way
			team.flagDelay = time.Second
		})
		group.ChoosePerson(testMailRobin, true)
		group.ChoosePerson(testMailDana, true)
		group.AddChosen()
		group.AddChosen()
		sidecarViewSettle()
		team.checkWrites(t, "add family 22 02,03")
		snapshot = group.GetSnapshot()
		if people := testMailPersons(snapshot.PeopleRows); people != "03:Robin*!waiting" || snapshot.Task.State != SidecarMailTaskWaiting || !snapshot.CanAdd {
			t.Fatalf("after it they are %q, %+v", people, snapshot.Task)
		}
		if snapshot.PersonCount != 2 {
			t.Fatalf("it has %d people", snapshot.PersonCount)
		}
		team.do(func() { clear(team.personErr) })
		group.AddChosen()
		sidecarViewSettle()
		team.checkWrites(t, "add family 22 03")
		if snapshot := group.GetSnapshot(); snapshot.Task.State != SidecarMailTaskDone || snapshot.PeopleRows.Len() != 0 || snapshot.People.ChosenCount != 0 {
			t.Fatalf("it is %+v", snapshot.Task)
		}
	})
}

// Who can be chosen follows the person's sign-in, and nobody is while it is not
// known.
func TestMailPeopleScope(t *testing.T) {
	for _, vector := range []struct {
		team   *sidecarDeskTeam
		err    error
		scope  string
		people string
	}{
		{&sidecarDeskTeam{memberId: "01", standing: true}, nil, SidecarMailPeopleTeam, "01:* 02: 03:"},
		{&sidecarDeskTeam{standing: true}, nil, SidecarMailPeopleNotSignedIn, "01:*"},
		{&sidecarDeskTeam{}, nil, SidecarMailPeopleAlone, "01:*"},
		// signed in as another member than the book's
		{&sidecarDeskTeam{memberId: "02", standing: true, names: map[string]string{"02": "Dana"}}, nil, SidecarMailPeopleUnknown, ""},
		{nil, &sidecarReadError{id: "session_changed"}, SidecarMailPeopleUnknown, ""},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			team := newTestMailTeam()
			team.team = vector.team
			team.teamErr = vector.err
			desk := newSidecarMailDesk(ctx, team, defaultSidecarMailDeskSettings())
			made := newSidecarNewGroupViewController(ctx, team, desk, defaultSidecarNewGroupSettings())
			made.Start()
			sidecarViewSettle()
			made.EditAddress("friends")
			time.Sleep(time.Second)
			snapshot := made.GetSnapshot()
			if snapshot.People.Scope != vector.scope || testMailPersons(snapshot.PeopleRows) != vector.people {
				t.Fatalf("%+v: scope %q of %q", vector.team, snapshot.People.Scope, testMailPersons(snapshot.PeopleRows))
			}
			if snapshot.CanCreate != (vector.scope != SidecarMailPeopleUnknown) {
				t.Fatalf("%+v: it can be made: %t", vector.team, snapshot.CanCreate)
			}
			if vector.scope == SidecarMailPeopleUnknown {
				made.Create()
				sidecarViewSettle()
				team.checkWrites(t)
			}
		})
	}
}

func TestNewGroupIsMadeOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		team := newTestMailTeam()
		desk := newSidecarMailDesk(ctx, team, defaultSidecarMailDeskSettings())
		made := newSidecarNewGroupViewController(ctx, team, desk, defaultSidecarNewGroupSettings())
		made.Start()
		sidecarViewSettle()
		made.EditAddress("Family")
		time.Sleep(time.Second)
		if snapshot := made.GetSnapshot(); snapshot.Form.Text != "family" || snapshot.Form.Check != SidecarAddressCheckTaken || snapshot.CanCreate {
			t.Fatalf("a name that is taken is %+v", snapshot.Form)
		}
		made.EditAddress("friends")
		// not until that very name was found free
		made.Create()
		sidecarViewSettle()
		team.checkWrites(t)
		time.Sleep(time.Second)
		made.EditName(" The friends ")
		made.SetPrivate(true)
		made.ChoosePerson(testMailDana, true)
		made.ChoosePerson(testMailRobin, true)
		sidecarViewSettle()

		// the people cannot be read: those chosen stay, and nothing is made
		team.do(func() {
			book := *team.book
			book.unavailable = map[string]string{sidecarDeskPartPeople: "MAIL_OFF"}
			team.book = &book
		})
		team.tell(true)
		sidecarViewSettle()
		if snapshot := made.GetSnapshot(); snapshot.CanCreate || snapshot.People.ChosenCount != 3 {
			t.Fatalf("with no people it is %+v", snapshot.People)
		}
		team.do(func() {
			book := *team.book
			book.unavailable = nil
			team.book = &book
		})
		team.tell(true)
		sidecarViewSettle()

		team.do(func() { team.writeErr = &sidecarMailRefusal{approvalId: "approval"} })
		made.Create()
		made.Create()
		sidecarViewSettle()
		time.Sleep(time.Hour)
		team.checkWrites(t, `create friends "The friends" private=true 01,02,03`)
		if snapshot := made.GetSnapshot(); snapshot.Form.Result != SidecarAddressResultWaiting || !snapshot.CanCreate || snapshot.Created != nil {
			t.Fatalf("it waits as %+v", snapshot.Form)
		}
		team.do(func() {
			team.writeErr = nil
			team.personErr[testMailRobin] = &sidecarMailRefusal{code: "MAIL_INVALID"}
		})
		made.Create()
		sidecarViewSettle()
		team.checkWrites(t, `create friends "The friends" private=true 01,02,03`)
		snapshot := made.GetSnapshot()
		if snapshot.Created == nil || snapshot.Created.Address != "friends@net.example" || snapshot.Created.FailedCount != 1 || snapshot.CanCreate {
			t.Fatalf("it is %+v", snapshot.Created)
		}
		if people := testMailPersons(snapshot.PeopleRows); !strings.Contains(people, "03:Robin*!refused") {
			t.Fatalf("those left are %q", people)
		}
		made.EditAddress("another")
		time.Sleep(time.Minute)
		made.Create()
		sidecarViewSettle()
		team.checkWrites(t)
	})
}

// A device that does not receive the network's mail makes no group, and says so
// first (D-UI-14).
func TestNewGroupIsOfferedWhereTheMailIs(t *testing.T) {
	for _, vector := range []struct {
		place   *sidecarDeskPlace
		offered bool
	}{
		{nil, true},
		{&sidecarDeskPlace{mode: sidecarDeskPlaceStore}, true},
		{&sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiverOnline: true}, false},
		{&sidecarDeskPlace{mode: sidecarDeskPlaceElsewhere}, false},
		{&sidecarDeskPlace{mode: sidecarDeskPlaceOff}, false},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			team := newTestMailTeam()
			team.book.place = vector.place
			desk := newSidecarMailDesk(ctx, team, defaultSidecarMailDeskSettings())
			made := newSidecarNewGroupViewController(ctx, team, desk, defaultSidecarNewGroupSettings())
			made.Start()
			sidecarViewSettle()
			made.EditAddress("friends")
			time.Sleep(time.Second)
			made.Create()
			sidecarViewSettle()
			if snapshot := made.GetSnapshot(); snapshot.Offered != vector.offered || snapshot.Created != nil != vector.offered {
				t.Fatalf("at %+v offered %t, made %+v", vector.place, snapshot.Offered, snapshot.Created)
			}
		})
	}
}

func TestMailPeopleBySize(t *testing.T) {
	for _, vector := range []struct {
		count  int
		search bool
		rows   int
	}{
		{12, false, 12}, {13, true, 13}, {100, true, 100}, {101, true, 100}, {10000, true, 100},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			team := newTestMailTeam()
			team.team.names = map[string]string{}
			people := []*sidecarDeskPerson{{memberId: "01", me: true}}
			members := []string{}
			for i := range vector.count {
				id := fmt.Sprintf("p%05d", i)
				people = append(people, &sidecarDeskPerson{memberId: id})
				members = append(members, id)
				team.team.names[id] = fmt.Sprintf("Person %05d", i)
			}
			team.book.people = people
			team.setMembers(members...)
			group := openTestMailGroup(ctx, team)
			snapshot := group.GetSnapshot()
			if snapshot.PersonCount != vector.count || snapshot.Persons.Len() != vector.rows || snapshot.CanSearchPersons != vector.search {
				t.Fatalf("%d people show %d rows, searched %t", vector.count, snapshot.Persons.Len(), snapshot.CanSearchPersons)
			}
			if vector.search {
				group.SearchPersons("person 00011")
				sidecarViewSettle()
				if persons := testMailPersons(group.GetSnapshot().Persons); persons != "p00011:Person 00011" {
					t.Fatalf("found %q", persons)
				}
			}
		})
	}
}

// Those to choose from get fewer as they are added: what clears the search stays.
func TestMailPeopleKeepTheirSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		team := newTestMailTeam()
		team.team.names = map[string]string{}
		people := []*sidecarDeskPerson{{memberId: "01", me: true}}
		count := defaultSidecarMailGroupSettings().People.MediumCount
		for i := range count {
			id := fmt.Sprintf("p%05d", i)
			people = append(people, &sidecarDeskPerson{memberId: id})
			team.team.names[id] = fmt.Sprintf("Person %05d", i)
		}
		team.book.people = people
		team.setMembers("01")
		group := openTestMailGroup(ctx, team)
		group.OpenAddPeople()
		group.SearchPeople("person 00011")
		group.ChoosePerson("p00011", true)
		group.AddChosen()
		sidecarViewSettle()
		if snapshot := group.GetSnapshot(); snapshot.People.Count != count-1 || snapshot.PeopleRows.Len() != 0 || !snapshot.People.CanSearch {
			t.Fatalf("with one added they are %+v", snapshot.People)
		}
		group.SearchPeople("")
		sidecarViewSettle()
		if snapshot := group.GetSnapshot(); snapshot.PeopleRows.Len() != count-1 || snapshot.People.CanSearch {
			t.Fatalf("all of them are %d rows, %+v", snapshot.PeopleRows.Len(), snapshot.People)
		}
	})
}
