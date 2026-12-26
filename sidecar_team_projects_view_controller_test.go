//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The Team's projects as a test says them, counting what is asked. Safe for concurrent use.
type testProjectsSource struct {
	stateLock sync.Mutex
	calls     []string
	projects  []*sidecarTeamProjectFact
	page      *sidecarTeamProjectFact
	readErr   error
	actErr    error
	actDelay  time.Duration
	// what an act that is done changes
	acted   func(source *testProjectsSource)
	changed func()
}

func (self *testProjectsSource) set(change func(source *testProjectsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

// The calls since the last time, but for the reads.
func (self *testProjectsSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testProjectsSource) tell() {
	self.stateLock.Lock()
	changed := self.changed
	self.stateLock.Unlock()
	if changed != nil {
		changed()
	}
}

func (self *testProjectsSource) follow(changed func()) Sub {
	self.set(func(source *testProjectsSource) { source.changed = changed })
	return newSub(func() { self.set(func(source *testProjectsSource) { source.changed = nil }) })
}

func (self *testProjectsSource) read(ctx context.Context, pageId string) (*sidecarTeamProjectsReading, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	reading := &sidecarTeamProjectsReading{projects: slices.Clone(self.projects)}
	if pageId != "" {
		reading.page = self.page
	}
	return reading, nil
}

func (self *testProjectsSource) act(ctx context.Context, call string) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, call)
	delay, err, acted := self.actDelay, self.actErr, self.acted
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return err
		}
	}
	if err == nil && acted != nil {
		self.set(acted)
	}
	return err
}

func (self *testProjectsSource) ask(ctx context.Context, asking sidecarTeamProjectAsking) error {
	return self.act(ctx, fmt.Sprintf("ask %s %s %dh %q", asking.repoId, asking.accessId, asking.hours, asking.reason))
}

func (self *testProjectsSource) takeBack(ctx context.Context, requestId string) error {
	return self.act(ctx, "take back "+requestId)
}

func (self *testProjectsSource) setShown(ctx context.Context, repoId string, name string, shown bool) error {
	return self.act(ctx, fmt.Sprintf("show %s %q %t", repoId, name, shown))
}

func (self *testProjectsSource) endAccess(ctx context.Context, repoId string, subjectId string) error {
	return self.act(ctx, "end "+repoId+" "+subjectId)
}

type testProjectsListener struct {
	changed func()
}

func (self *testProjectsListener) TeamProjectsChanged() {
	self.changed()
}

type testProjectsScreen struct {
	*SidecarTeamProjectsViewController
	t      *testing.T
	source *testProjectsSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarTeamProjectsSnapshot]
}

// A project of a teammate's that takes questions, to look or to change.
func testProject(repoId string, personName string) *sidecarTeamProjectFact {
	return &sidecarTeamProjectFact{
		repoId: repoId, name: "Project " + repoId, shown: true, offered: true, memberId: "member of " + personName, personName: personName,
		deviceName: personName + "'s laptop", open: true, read: true, write: true,
	}
}

// project with the person's question for it in state.
func (self *sidecarTeamProjectFact) asked(state string, answerUntil time.Time) *sidecarTeamProjectFact {
	project := *self
	project.request = &sidecarTeamProjectRequest{
		id: "request for " + self.repoId, state: state, accessId: sidecarAccessLook, mine: true,
		answerUntilMillis: answerUntil.UnixMilli(), accessUntilMillis: answerUntil.UnixMilli(),
	}
	return &project
}

func openTestProjects(t *testing.T, ownerCtx context.Context, projects ...*sidecarTeamProjectFact) *testProjectsScreen {
	source, member := &testProjectsSource{projects: projects}, &testSessionsMember{}
	self := &testProjectsScreen{
		SidecarTeamProjectsViewController: newSidecarTeamProjectsViewController(ownerCtx, source, member, defaultSidecarTeamProjectsSettings()),
		t:                                 t,
		source:                            source,
		member:                            member,
	}
	self.app = &sidecarTestApp[SidecarTeamProjectsSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarTeamProjectsSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarTeamProjectsSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testProjectsListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

// Fails unless the source was asked calls and the list shows projects, "<key> <state>[ ask]" each.
func (self *testProjectsScreen) shows(calls string, projects string) *SidecarTeamProjectsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	snapshot := self.app.read()
	shown := []string{}
	for _, project := range snapshot.Projects.getAll() {
		text := project.Key + " " + project.StateId
		if project.CanAsk {
			text += " ask"
		}
		shown = append(shown, text)
	}
	if text := strings.Join(shown, ", "); text != projects {
		self.t.Fatalf("it shows %q, not %q", text, projects)
	}
	return snapshot
}

// A question asks to look for a day until the person picks more, and is sent once however often they press.
func TestSidecarTeamProjectsAskOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestProjects(t, ownerCtx, testProject("a", "Ana"))
		screen.shows("", "a none ask")
		screen.StartAsk("a")
		ask := screen.shows("", "a none ask").Ask
		if ask == nil || ask.StateId != SidecarTeamStepEdit || ask.AccessId != sidecarAccessLook || ask.Hours != 24 || !ask.CanSend || ask.AccessIds.Len() != 2 ||
			ask.HourChoices.Len() != len(sidecarAccessHours) || ask.Project.AnsweredOnName != "Ana's laptop" || ask.Replaces {
			t.Fatalf("the sheet is %+v", ask)
		}
		screen.SetAskAccess(ask.Id, "deposit")
		screen.SetAskHours(ask.Id, 5)
		screen.SetAskReason(ask.Id, " to read the plan ")
		screen.source.set(func(source *testProjectsSource) {
			source.actDelay = 10 * time.Second
			source.acted = func(source *testProjectsSource) {
				source.projects = []*sidecarTeamProjectFact{source.projects[0].asked(sidecarTeamRequestPending, time.Now().Add(24*time.Hour))}
			}
		})
		screen.SendAsk(ask.Id)
		screen.SendAsk(ask.Id)
		time.Sleep(time.Second)
		if sending := screen.GetSnapshot().Ask; sending == nil || sending.StateId != SidecarTeamStepSending || sending.CanSend {
			t.Fatalf("while it is sent: %+v", sending)
		}
		screen.StartAsk("a")
		screen.CloseAsk()
		snapshot := screen.shows(`ask a reader 24h "to read the plan"`, "a waiting")
		if snapshot.Ask != nil || snapshot.Notice == nil || snapshot.Notice.ActId != SidecarTeamProjectActAsk || snapshot.Notice.ErrorId != "" || snapshot.Notice.AnsweredOnName != "Ana's laptop" {
			t.Fatalf("once it was sent: %+v, %+v", snapshot.Ask, snapshot.Notice)
		}
		// asked twice: nothing is offered while the first waits
		screen.StartAsk("a")
		if snapshot := screen.shows("", "a waiting"); snapshot.Ask != nil || snapshot.Projects.Get(0).AnswerUntilMillis == 0 {
			t.Fatalf("it can be asked again: %+v", snapshot.Ask)
		}
	})
}

// What the person has or can't have is not offered: their own project, one that takes no questions, more than what they
// can do already.
func TestSidecarTeamProjectsOfferOnlyWhatIsMissing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		own, closed, reads, writes := testProject("own", "Me"), testProject("closed", "Ana"), testProject("reads", "Ana"), testProject("writes", "Ana")
		own.own, own.mayRead, own.mayWrite = true, true, true
		closed.open = false
		reads.mayRead, reads.named = true, true
		writes.mayRead, writes.mayWrite, writes.untilMillis = true, true, 7
		screen := openTestProjects(t, ownerCtx, own, writes, reads, closed)
		snapshot := screen.shows("", "closed none, reads allowed ask, writes allowed, own own")
		if row := snapshot.Projects.Get(2); row.AccessId != sidecarAccessChange || row.UntilMillis != 7 {
			t.Errorf("what may be changed: %+v", row)
		}
		for _, key := range []string{"own", "closed", "writes", "no such"} {
			screen.StartAsk(key)
			if ask := screen.shows("", "closed none, reads allowed ask, writes allowed, own own").Ask; ask != nil {
				t.Fatalf("%s is asked for: %+v", key, ask)
			}
		}
		screen.StartAsk("reads")
		ask := screen.shows("", "closed none, reads allowed ask, writes allowed, own own").Ask
		if ask == nil || ask.AccessId != sidecarAccessChange || ask.AccessIds.Len() != 1 || !ask.Replaces || ask.ReplacesUntilMillis != 0 {
			t.Fatalf("more than to look: %+v", ask)
		}
	})
}

// Every state that a question can come to while the screen is open: answered on another device, denied, over, and one
// that nobody answered in time.
func TestSidecarTeamProjectsSayWhatBecameOfAQuestion(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		project := testProject("a", "Ana")
		now := time.Now()
		screen := openTestProjects(t, ownerCtx, project.asked(sidecarTeamRequestPending, now.Add(time.Hour)))
		screen.shows("", "a waiting")
		say := func(fact *sidecarTeamProjectFact, shown string) {
			t.Helper()
			screen.source.set(func(source *testProjectsSource) { source.projects = []*sidecarTeamProjectFact{fact} })
			screen.source.tell()
			screen.shows("", shown)
		}
		landing := project.asked(sidecarTeamRequestApproved, now.Add(24*time.Hour))
		landing.request.landing = true
		say(landing, "a approved")
		allowed := project.asked(sidecarTeamRequestApproved, now.Add(24*time.Hour))
		allowed.mayRead = true
		say(allowed, "a allowed ask")
		say(project.asked(sidecarTeamRequestApproved, now.Add(-time.Hour)), "a ended ask")
		say(project.asked(sidecarTeamRequestDenied, now.Add(24*time.Hour)), "a denied ask")
		say(project.asked(sidecarTeamRequestExpired, now.Add(-time.Hour)), "a expired ask")
		// one that ran out while the screen shows it, before its state is read
		say(project.asked(sidecarTeamRequestPending, now.Add(20*time.Minute)), "a waiting")
		time.Sleep(20 * time.Minute)
		screen.shows("", "a expired ask")
	})
}

// A question is taken back once, by the device that asked it alone; a sheet whose project is gone sends nothing.
func TestSidecarTeamProjectsTakeBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		project := testProject("a", "Ana")
		elsewhere := project.asked(sidecarTeamRequestPending, time.Now().Add(24*time.Hour))
		elsewhere.request.mine = false
		screen := openTestProjects(t, ownerCtx, elsewhere)
		if row := screen.shows("", "a waiting").Projects.Get(0); row.CanTakeBack {
			t.Fatal("a question of another device can be taken back here")
		}
		screen.TakeBack("a")
		screen.shows("", "a waiting")
		screen.source.set(func(source *testProjectsSource) {
			source.projects = []*sidecarTeamProjectFact{project.asked(sidecarTeamRequestPending, time.Now().Add(24*time.Hour))}
			source.actErr = &sidecarTeamProjectError{id: SidecarTeamProjectErrorGone}
		})
		screen.source.tell()
		screen.shows("", "a waiting")
		screen.TakeBack("a")
		screen.TakeBack("a")
		if notice := screen.shows("take back request for a", "a waiting").Notice; notice == nil || notice.ActId != SidecarTeamProjectActTakeBack || notice.ErrorId != SidecarTeamProjectErrorGone {
			t.Fatalf("answered meanwhile: %+v", notice)
		}
		screen.source.set(func(source *testProjectsSource) { source.projects = []*sidecarTeamProjectFact{project} })
		screen.source.tell()
		screen.shows("", "a none ask")
		screen.StartAsk("a")
		ask := screen.shows("", "a none ask").Ask
		screen.source.set(func(source *testProjectsSource) { source.projects = nil })
		screen.source.tell()
		screen.shows("", "")
		screen.SendAsk(ask.Id)
		if gone := screen.shows("", "").Ask; gone == nil || gone.CanSend || gone.ErrorId != SidecarTeamProjectErrorGone {
			t.Fatalf("a project that is gone: %+v", gone)
		}
	})
}

// What a refusal says stays on the sheet, and one without an answer isn't offered again: it may stand.
func TestSidecarTeamProjectsSayWhyNothingWasAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestProjects(t, ownerCtx, testProject("a", "Ana"))
		screen.shows("", "a none ask")
		screen.StartAsk("a")
		ask := screen.shows("", "a none ask").Ask
		screen.SetAskReason(ask.Id, strings.Repeat("a", 513))
		screen.SendAsk(ask.Id)
		if long := screen.shows("", "a none ask").Ask; !long.ReasonTooLong || long.CanSend {
			t.Fatalf("a reason that is too long: %+v", long)
		}
		screen.SetAskReason(ask.Id, "")
		screen.source.set(func(source *testProjectsSource) {
			source.actErr = &sidecarTeamProjectError{id: SidecarTeamProjectErrorLimit}
		})
		screen.SendAsk(ask.Id)
		if refused := screen.shows(`ask a reader 24h ""`, "a none ask").Ask; refused == nil || refused.StateId != SidecarTeamStepFailed || refused.ErrorId != SidecarTeamProjectErrorLimit || !refused.CanSend {
			t.Fatalf("too many are open: %+v", refused)
		}
		screen.source.set(func(source *testProjectsSource) {
			source.actErr = &sidecarTeamProjectError{id: SidecarTeamProjectErrorUnsure}
		})
		screen.SendAsk(ask.Id)
		if snapshot := screen.shows(`ask a reader 24h ""`, "a none ask"); snapshot.Ask != nil || snapshot.Notice.ErrorId != SidecarTeamProjectErrorUnsure {
			t.Fatalf("no answer came: %+v, %+v", snapshot.Ask, snapshot.Notice)
		}
	})
}

// A person who left, or signed in to another Team, reads nothing of this one and asks nothing in it.
func TestSidecarTeamProjectsAreOfOneTeam(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestProjects(t, ownerCtx, testProject("a", "Ana"))
		screen.shows("", "a none ask")
		screen.StartAsk("a")
		ask := screen.shows("", "a none ask").Ask
		screen.member.leave()
		screen.SendAsk(ask.Id)
		snapshot := screen.shows("", "")
		if snapshot.Ask != nil || snapshot.Page != nil || snapshot.Read.State != SidecarReadNotAllowed {
			t.Fatalf("after they left: %+v", snapshot)
		}
	})
}

// The access part of a repository's page: its administering device shows it, hides it, and ends one person's access after
// a question; any other device is told where.
func TestSidecarTeamProjectsPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestProjects(t, ownerCtx)
		ana := &SidecarTeamProjectAccess{Key: "ana", PersonName: "Ana", AccessId: sidecarAccessLook, UntilMillis: 9}
		page := &sidecarTeamProjectFact{repoId: "r", admin: true, offered: true, access: []*SidecarTeamProjectAccess{ana}}
		screen.source.set(func(source *testProjectsSource) { source.page = page })
		screen.shows("", "")
		screen.OpenPage("r", "Notes")
		shown := screen.shows("", "").Page
		if shown.ReadId != SidecarReadContent || !shown.CanManage || !shown.CanShow || shown.Shown || shown.Access.Len() != 1 {
			t.Fatalf("the page is %+v", shown)
		}
		screen.SetShown(false)
		screen.shows("", "")
		screen.source.set(func(source *testProjectsSource) {
			source.acted = func(source *testProjectsSource) {
				now := *page
				now.shown = true
				source.page = &now
			}
		})
		screen.SetShown(true)
		screen.SetShown(true)
		if snapshot := screen.shows(`show r "Notes" true`, ""); !snapshot.Page.Shown || snapshot.Page.IsChanging || snapshot.Notice.ActId != SidecarTeamProjectActShow {
			t.Fatalf("shown to the Team: %+v, %+v", snapshot.Page, snapshot.Notice)
		}

		screen.ConfirmEnd(0)
		screen.AskEnd("nobody")
		screen.AskEnd("ana")
		end := screen.shows("", "").Page.End
		if end == nil || end.Access.PersonName != "Ana" {
			t.Fatalf("the question is %+v", end)
		}
		screen.ConfirmEnd(end.Id + 1)
		screen.CancelEnd()
		screen.ConfirmEnd(end.Id)
		screen.shows("", "")
		screen.AskEnd("ana")
		again := screen.shows("", "").Page.End
		// it was taken back elsewhere while the question stood
		screen.source.set(func(source *testProjectsSource) {
			none := *page
			none.access = nil
			source.page, source.acted = &none, nil
		})
		screen.source.tell()
		screen.shows("", "")
		screen.ConfirmEnd(again.Id)
		if snapshot := screen.shows("", ""); snapshot.Page.End != nil || snapshot.Page.Access.Len() != 0 {
			t.Fatalf("the question is still open: %+v", snapshot.Page.End)
		}
		screen.source.set(func(source *testProjectsSource) { source.page = page })
		screen.source.tell()
		screen.shows("", "")
		screen.AskEnd("ana")
		screen.ConfirmEnd(screen.shows("", "").Page.End.Id)
		if notice := screen.shows("end r ana", "").Notice; notice.ActId != SidecarTeamProjectActEnd || notice.PersonName != "Ana" || notice.ErrorId != "" {
			t.Fatalf("it ended: %+v", notice)
		}

		// no answer came: the access stands there until a reading says that it ended
		screen.source.set(func(source *testProjectsSource) {
			source.actErr = &sidecarTeamProjectError{id: SidecarTeamProjectErrorUnsure}
		})
		screen.AskEnd("ana")
		screen.ConfirmEnd(screen.shows("", "").Page.End.Id)
		if unsure := screen.shows("end r ana", ""); unsure.Page.Access.Len() != 1 || unsure.Page.Access.Get(0).IsEnding || unsure.Notice.ErrorId != SidecarTeamProjectErrorUnsure {
			t.Fatalf("nobody answered: %+v, %+v", unsure.Page, unsure.Notice)
		}
		screen.source.set(func(source *testProjectsSource) {
			none := *page
			none.access = nil
			source.page, source.actErr = &none, nil
		})
		screen.source.tell()
		if ended := screen.shows("", ""); ended.Page.Access.Len() != 0 || ended.Notice.ErrorId != "" || ended.Notice.PersonName != "Ana" {
			t.Fatalf("it had ended: %+v, %+v", ended.Page, ended.Notice)
		}

		elsewhere := testProject("s", "Me")
		screen.source.set(func(source *testProjectsSource) { source.page = elsewhere })
		screen.OpenPage("s", "Other")
		if other := screen.shows("", "").Page; other.CanManage || other.CanShow || other.AnsweredOnName != "Me's laptop" || other.Access.Len() != 0 {
			t.Fatalf("another device's: %+v", other)
		}
		screen.SetShown(false)
		screen.source.set(func(source *testProjectsSource) { source.page = nil })
		screen.OpenPage("t", "A third")
		if none := screen.shows("", "").Page; none.ReadId != SidecarReadUnavailable {
			t.Fatalf("nothing to say of it: %+v", none)
		}
		screen.OpenPage("", "")
		if screen.shows("", "").Page != nil {
			t.Fatal("the page is still open")
		}
	})
}

// The list with nothing, one, a hundred and thousands, searched and by person.
func TestSidecarTeamProjectsAtEverySize(t *testing.T) {
	for _, size := range []int{0, 1, 100, 10000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			projects := []*sidecarTeamProjectFact{}
			for i := range size {
				projects = append(projects, testProject(fmt.Sprintf("%05d", i), fmt.Sprintf("Person %d", i%10)))
			}
			screen := openTestProjects(t, ownerCtx, projects...)
			sidecarViewSettle()
			snapshot := screen.app.read()
			pageCount := defaultSidecarTeamProjectsSettings().PageCount
			if snapshot.ProjectCount != int64(size) || snapshot.Projects.Len() != min(size, pageCount) || snapshot.MoreProjects != (pageCount < size) || (snapshot.Read.State == SidecarReadEmpty) != (size == 0) {
				t.Fatalf("%d projects: %d shown, %+v", size, snapshot.Projects.Len(), snapshot.Read)
			}
			if size < 100 {
				return
			}
			screen.SetMember("member of Person 3")
			sidecarViewSettle()
			if snapshot := screen.app.read(); snapshot.MatchCount != int64(size/10) || snapshot.Projects.Get(0).PersonName != "Person 3" {
				t.Fatalf("one person's: %d", snapshot.MatchCount)
			}
			screen.SetQuery("PROJECT 00013")
			sidecarViewSettle()
			if snapshot := screen.app.read(); snapshot.MatchCount != 1 || snapshot.Projects.Get(0).Key != "00013" {
				t.Fatalf("searched: %d", snapshot.MatchCount)
			}
			screen.SetMember("")
			screen.SetQuery("")
			screen.LoadMore()
			sidecarViewSettle()
			if snapshot := screen.app.read(); snapshot.Projects.Len() != min(size, 2*pageCount) {
				t.Fatalf("more of them: %d", snapshot.Projects.Len())
			}
		})
	}
}
