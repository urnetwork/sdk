//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_calendars_view_controller_test.go -- Calendars: the steps of adding one, that
// its password is in nothing the app reads and is let go of, that nothing is written
// but by Save, and which day an event is listed under.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

const testCalendarSecret = "abcd-efgh-ijkl-mnop"

type testCalendars struct {
	lock sync.Mutex

	held      []*sidecarDeskCalendar
	readErr   error
	known     *sidecarCalendarAccounts
	found     func(request *sidecarCalendarLinkRequest) (*sidecarCalendarChecked, error)
	writeErr  error
	agenda    *sidecarCalendarAgenda
	agendaErr error
	// a write waits for it, nil for none
	gate chan struct{}

	checks  []sidecarCalendarLinkRequest
	saves   []sidecarCalendarLinkRequest
	removed []string
	chosen  []string
	windows []time.Duration

	// tells of a newer list of services, nil while nobody hears it
	relisted func()
}

func (self *testCalendars) do(change func()) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change()
}

func (self *testCalendars) calendars(ctx context.Context) ([]*sidecarDeskCalendar, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Clone(self.held), self.readErr
}

func (self *testCalendars) listenCalendars(changed func()) Sub { return nil }

func (self *testCalendars) accounts(ctx context.Context) (*sidecarCalendarAccounts, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.known, nil
}

func (self *testCalendars) listenAccounts(changed func()) Sub {
	self.do(func() { self.relisted = changed })
	return newSub(func() { self.do(func() { self.relisted = nil }) })
}

func (self *testCalendars) check(ctx context.Context, request *sidecarCalendarLinkRequest) (*sidecarCalendarChecked, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.checks = append(self.checks, *request)
	return self.found(request)
}

func (self *testCalendars) wait() {
	if self.gate != nil {
		<-self.gate
	}
}

func (self *testCalendars) save(ctx context.Context, request *sidecarCalendarLinkRequest) error {
	self.wait()
	self.lock.Lock()
	defer self.lock.Unlock()
	self.saves = append(self.saves, *request)
	if self.writeErr == nil {
		self.held = slices.DeleteFunc(self.held, func(calendar *sidecarDeskCalendar) bool { return calendar.label == request.Label })
		self.held = append(self.held, testCalendar("9", func(calendar *sidecarDeskCalendar) {
			calendar.label, calendar.chosen = request.Label, request.Default
		}))
	}
	return self.writeErr
}

func (self *testCalendars) remove(ctx context.Context, label string) error {
	self.wait()
	self.lock.Lock()
	defer self.lock.Unlock()
	self.removed = append(self.removed, label)
	if self.writeErr == nil {
		self.held = slices.DeleteFunc(self.held, func(calendar *sidecarDeskCalendar) bool { return calendar.label == label })
	}
	return self.writeErr
}

func (self *testCalendars) setDefault(ctx context.Context, label string) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.chosen = append(self.chosen, label)
	return self.writeErr
}

func (self *testCalendars) events(ctx context.Context, start time.Time, end time.Time) (*sidecarCalendarAgenda, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.windows = append(self.windows, end.Sub(start))
	return self.agenda, self.agendaErr
}

// One server with two calendars.
func testCalendarsFound(request *sidecarCalendarLinkRequest) (*sidecarCalendarChecked, error) {
	return &sidecarCalendarChecked{host: "caldav.fastmail.com", hosts: []string{"caldav.fastmail.com"}, reachId: SidecarCalendarReachFastmail,
		found: []*SidecarCalendarFound{{Key: "u1", Name: "Our Family", Writable: true}, {Key: "u2", Name: "Holidays"}}}, nil
}

func newTestCalendars() *testCalendars {
	return &testCalendars{
		held:   []*sidecarDeskCalendar{testCalendar("1", nil)},
		known:  &sidecarCalendarAccounts{},
		found:  testCalendarsFound,
		agenda: &sidecarCalendarAgenda{},
	}
}

func (self *testCalendars) start(ctx context.Context) *SidecarCalendarsViewController {
	view := newSidecarCalendarsViewController(ctx, nil, self, defaultSidecarCalendarsSettings())
	view.Start()
	sidecarViewSettle()
	return view
}

// Goes to the last step of a calendar with an app password.
func testCalendarsReview(view *SidecarCalendarsViewController) *SidecarCalendarAdd {
	view.OpenAdd()
	view.ChooseForm(SidecarCalendarFormCaldav)
	view.SetAddress(" caldav.fastmail.com ")
	view.SetUsername("sam@mail.example")
	view.SetSecret([]byte(testCalendarSecret + "\n"))
	view.Check()
	sidecarViewSettle()
	return view.GetSnapshot().Add
}

// The steps, one after the other, and what each is for.
func TestCalendarsAreAddedStepByStep(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		view := source.start(ctx)
		defer view.Close()
		if snapshot := view.GetSnapshot(); !snapshot.CanAdd || snapshot.Add != nil || snapshot.Calendars.Len() != 1 {
			t.Fatalf("it opens as %+v", snapshot)
		}
		view.OpenAdd()
		sidecarViewSettle()
		add := view.GetSnapshot().Add
		if add == nil || add.StepId != SidecarCalendarStepForm || !slices.Equal(add.FormIds.getAll(), []string{SidecarCalendarFormCaldav, SidecarCalendarFormIcs}) {
			t.Fatalf("the first step is %+v", add)
		}
		view.ChooseForm(SidecarCalendarFormGoogle)
		sidecarViewSettle()
		if view.GetSnapshot().Add.FormId != "" {
			t.Error("a kind that isn't offered was chosen")
		}
		view.ChooseForm(SidecarCalendarFormCaldav)
		view.SetAddress("caldav.fastmail.com")
		view.SetUsername("sam@mail.example")
		view.Check()
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.CanCheck || add.StepId != SidecarCalendarStepDetails || len(source.checks) != 0 {
			t.Fatalf("without a password it is %+v after %d checks", add, len(source.checks))
		}
		view.SetSecret([]byte(testCalendarSecret))
		view.Check()
		sidecarViewSettle()
		add = view.GetSnapshot().Add
		if add.StepId != SidecarCalendarStepReview || add.Found.Len() != 2 || add.FoundKey != "" || add.CanSave || add.ReachId != SidecarCalendarReachFastmail {
			t.Fatalf("after the check it is %+v", add)
		}
		if len(source.checks) != 1 || source.checks[0].Secret != testCalendarSecret || source.checks[0].Calendar != "" || source.checks[0].Default {
			t.Errorf("the check asked for %+v", source.checks)
		}
		view.ChooseFound("u1")
		sidecarViewSettle()
		add = view.GetSnapshot().Add
		// another calendar is the default already
		if add.Label != "our-family" || !add.CanBeDefault || add.IsDefault || !add.CanSave {
			t.Fatalf("with a calendar picked it is %+v", add)
		}
		if len(source.saves) != 0 {
			t.Fatal("something was written before Save")
		}
		view.SetAddDefault(true)
		view.Save()
		sidecarViewSettle()
		if len(source.saves) != 1 {
			t.Fatalf("it saved %d times", len(source.saves))
		}
		saved := source.saves[0]
		if saved.Label != "our-family" || saved.Calendar != "u1" || saved.Secret != testCalendarSecret || !saved.Default || saved.Egress != sidecar.AclComputeEgressAuto {
			t.Errorf("it saved %+v", saved)
		}
		snapshot := view.GetSnapshot()
		if snapshot.Add != nil || snapshot.NoticeId != SidecarCalendarNoticeSaved || snapshot.NoticeName != "our-family" || snapshot.Calendars.Len() != 2 || snapshot.ActId != "" {
			t.Errorf("then it is %+v", snapshot)
		}
	})
}

// The password is in no snapshot, and is let go of with the page and at the end.
func TestCalendarsKeepThePasswordToThemselves(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		view := source.start(ctx)
		defer view.Close()
		testCalendarsReview(view)
		view.ChooseFound("u1")
		sidecarViewSettle()
		told, err := json.Marshal(view.GetSnapshot())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(told), testCalendarSecret) || !strings.Contains(string(told), `"has_secret":true`) {
			t.Errorf("the snapshot is %s", told)
		}
		held := view.current().adding.secret
		view.Stop()
		sidecarViewSettle()
		if held.text() != "" {
			t.Error("a hidden page keeps the password")
		}
		view.Start()
		sidecarViewSettle()
		add := view.GetSnapshot().Add
		if add == nil || add.HasSecret || add.StepId != SidecarCalendarStepDetails || add.Address != "caldav.fastmail.com" || add.CanCheck {
			t.Fatalf("shown again it is %+v", add)
		}
		view.Save()
		sidecarViewSettle()
		if len(source.saves) != 0 {
			t.Error("it saved without a password")
		}

		view.SetSecret([]byte(testCalendarSecret))
		sidecarViewSettle()
		held = view.current().adding.secret
		view.Back()
		sidecarViewSettle()
		if held.text() != "" || view.GetSnapshot().Add.StepId != SidecarCalendarStepForm {
			t.Error("going back to the kinds keeps the password")
		}
		testCalendarsReview(view)
		held = view.current().adding.secret
		view.CloseAdd()
		sidecarViewSettle()
		if held.text() != "" || view.GetSnapshot().Add != nil {
			t.Error("closing keeps the password")
		}
	})
}

// What was typed anew is checked anew before it can be saved.
func TestCalendarsCheckWhatWasChanged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		view := source.start(ctx)
		defer view.Close()
		testCalendarsReview(view)
		view.ChooseFound("u1")
		view.SetUsername("alex@mail.example")
		view.Save()
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.StepId != SidecarCalendarStepDetails || len(source.saves) != 0 {
			t.Errorf("another user name leaves %+v, saved %d", add, len(source.saves))
		}
	})
}

// The key of the person's own server is asked for, and only that key goes on.
func TestCalendarsAskForAPrivateServersKey(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		key := strings.Repeat("ab", 32)
		source := newTestCalendars()
		source.found = func(request *sidecarCalendarLinkRequest) (*sidecarCalendarChecked, error) {
			if request.Pin == "" {
				return &sidecarCalendarChecked{host: "cal.home", pin: key, needsPin: true}, nil
			}
			return &sidecarCalendarChecked{host: "cal.home", pin: key, foundKey: "u1", found: []*SidecarCalendarFound{{Key: "u1", Name: "日本", Writable: true}}}, nil
		}
		view := source.start(ctx)
		defer view.Close()
		if add := testCalendarsReview(view); add.StepId != SidecarCalendarStepKey || add.KeyHex != key || add.CanSave {
			t.Fatalf("a private server is %+v", add)
		}
		view.ConfirmKey(strings.Repeat("cd", 32))
		view.ConfirmKey("")
		view.Save()
		sidecarViewSettle()
		if len(source.checks) != 1 || len(source.saves) != 0 {
			t.Fatalf("another key went on: %d checks, %d saved", len(source.checks), len(source.saves))
		}
		view.ConfirmKey(key)
		sidecarViewSettle()
		// a name of other letters can be no label: the server's stands in
		if add := view.GetSnapshot().Add; add.StepId != SidecarCalendarStepReview || add.FoundKey != "u1" || add.Label != "cal" || !add.CanSave {
			t.Fatalf("with its key confirmed it is %+v", add)
		}
		view.Save()
		sidecarViewSettle()
		if len(source.saves) != 1 || source.saves[0].Pin != key {
			t.Errorf("it saved %+v", source.saves)
		}
	})
}

func TestCalendarNames(t *testing.T) {
	for typed, expected := range map[string]string{
		"Our Family": "our-family", " Work_2 ": "work-2", "--a--b--": "a-b", "Büro": "!bro", "": "", "a/b": "!ab",
		strings.Repeat("x", 40): strings.Repeat("x", 32), strings.Repeat("x", 31) + " y": strings.Repeat("x", 31),
	} {
		label, whole := sidecarCalendarLabelOf(typed, 32)
		if !whole {
			label = "!" + label
		}
		if label != expected {
			t.Errorf("%q is %q, not %q", typed, label, expected)
		}
	}
	for host, expected := range map[string]string{"caldav.fastmail.com": "fastmail", "cal.example.co.uk": "example", "nas": "nas", "": "", "icloud.com": "icloud"} {
		if name := sidecarCalendarHostName(host); name != expected {
			t.Errorf("%q is %q, not %q", host, name, expected)
		}
	}
}

// A name that is taken or that can be none is not saved, and none is proposed.
func TestCalendarsRefuseANameThatIsTaken(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.held = []*sidecarDeskCalendar{testCalendar("1", nil), testCalendar("2", func(calendar *sidecarDeskCalendar) {
			calendar.label, calendar.chosen = "our-family", false
		})}
		view := source.start(ctx)
		defer view.Close()
		testCalendarsReview(view)
		view.ChooseFound("u1")
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.Label != "our-family-2" || add.LabelErrorId != SidecarCalendarLabelFine {
			t.Fatalf("it proposes %+v", add)
		}
		for name, errorId := range map[string]string{"Home": SidecarCalendarLabelTaken, "日本": SidecarCalendarLabelInvalid, "?": SidecarCalendarLabelInvalid} {
			view.SetName(name)
			view.Save()
			sidecarViewSettle()
			if add := view.GetSnapshot().Add; add.LabelErrorId != errorId || add.CanSave || len(source.saves) != 0 {
				t.Errorf("%q is %+v, saved %d", name, add, len(source.saves))
			}
		}
	})
}

// A refusal stays with the form, and one whose end isn't known lets go of the form.
func TestCalendarsSayWhySavingFailed(t *testing.T) {
	for _, test := range []struct {
		err      error
		add      bool
		stepId   string
		noticeId string
	}{
		{&sidecarCalendarRefusedError{id: SidecarCalendarErrorRejected}, true, SidecarCalendarStepDetails, SidecarCalendarNoticeNone},
		{&sidecarCalendarRefusedError{id: SidecarCalendarErrorUnanswered}, true, SidecarCalendarStepReview, SidecarCalendarNoticeNone},
		{errors.New("the line broke"), false, "", SidecarCalendarNoticeCheck},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			source := newTestCalendars()
			source.writeErr = test.err
			view := source.start(ctx)
			defer view.Close()
			testCalendarsReview(view)
			view.ChooseFound("u1")
			view.Save()
			sidecarViewSettle()
			snapshot := view.GetSnapshot()
			if (snapshot.Add != nil) != test.add || snapshot.NoticeId != test.noticeId || test.add && (snapshot.Add.StepId != test.stepId || snapshot.Add.ErrorId == "") {
				t.Errorf("%v leaves %+v and %+v", test.err, snapshot, snapshot.Add)
			}
		})
	}
}

// A form that is closed while it is saved says at the end how that went.
func TestCalendarsAreClosedWhileSaving(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.writeErr = &sidecarCalendarRefusedError{id: SidecarCalendarErrorMaxCount}
		source.gate = make(chan struct{})
		view := source.start(ctx)
		defer view.Close()
		testCalendarsReview(view)
		view.ChooseFound("u1")
		view.Save()
		view.CloseAdd()
		view.OpenAdd()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Add != nil || snapshot.ActId != SidecarCalendarActSave {
			t.Errorf("closed it is %+v", snapshot)
		}
		close(source.gate)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Add != nil || snapshot.NoticeId != SidecarCalendarNoticeRefused || snapshot.NoticeErrorId != SidecarCalendarErrorMaxCount || snapshot.ActId != "" {
			t.Errorf("then it is %+v", snapshot)
		}
	})
}

// One that its server refuses is set again under its name, and stays the default.
func TestCalendarsAreSetAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.held[0].calendar = "Our Family"
		source.agenda = &sidecarCalendarAgenda{stateIds: map[string]string{"home": SidecarCalendarRejected}}
		view := source.start(ctx)
		defer view.Close()
		if row := view.GetSnapshot().Calendars.Get(0); row.StateId != SidecarCalendarRejected || !row.IsDefault {
			t.Fatalf("the row is %+v", row)
		}
		view.SetAgain("1")
		view.SetUsername("sam@mail.example")
		view.SetSecret([]byte(testCalendarSecret))
		view.Check()
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; !add.IsSetAgain || add.Address != "cal.example" || add.Label != "home" || add.FoundKey != "u1" || !add.IsDefault || !add.CanSave {
			t.Fatalf("set again it is %+v", add)
		}
		view.Save()
		sidecarViewSettle()
		if len(source.saves) != 1 || source.saves[0].Label != "home" || !source.saves[0].Default {
			t.Errorf("it saved %+v", source.saves)
		}
	})
}

// Google and Microsoft go by a connection of the person's.
func TestCalendarsOfAConnection(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.held = nil
		source.known = &sidecarCalendarAccounts{
			byForm:  map[string][]*SidecarCalendarAccount{SidecarCalendarFormGoogle: {{Key: "c1", Label: "google-sam", AccountName: "sam@mail.example"}}},
			offered: map[string]bool{SidecarCalendarFormMicrosoft: true},
		}
		view := source.start(ctx)
		defer view.Close()
		view.OpenAdd()
		view.ChooseForm(SidecarCalendarFormMicrosoft)
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.Accounts.Len() != 0 || add.CanCheck || add.StepId != SidecarCalendarStepDetails || len(source.checks) != 0 {
			t.Fatalf("with no account it is %+v", add)
		}
		view.ChooseForm(SidecarCalendarFormGoogle)
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; add.AccountKey != "c1" || add.StepId != SidecarCalendarStepReview {
			t.Fatalf("with one account it is %+v", add)
		}
		if len(source.checks) != 1 || source.checks[0].Connection != "google-sam" || source.checks[0].Secret != "" {
			t.Errorf("it checked %+v", source.checks)
		}
		view.ChooseFound("u1")
		sidecarViewSettle()
		if add := view.GetSnapshot().Add; !add.IsDefault {
			t.Errorf("the first calendar that takes events isn't the default: %+v", add)
		}
	})
}

// Google's calendars can be added on the open page once a newer signed list of services names Google.
func TestCalendarsOfferAServiceOfANewerList(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		view := source.start(ctx)
		view.OpenAdd()
		sidecarViewSettle()
		if forms := view.GetSnapshot().Add.FormIds.getAll(); slices.Contains(forms, SidecarCalendarFormGoogle) {
			t.Fatalf("with no service listed it offers %v", forms)
		}
		var relisted func()
		source.do(func() {
			source.known = &sidecarCalendarAccounts{offered: map[string]bool{SidecarCalendarFormGoogle: true}}
			relisted = source.relisted
		})
		relisted()
		sidecarViewSettle()
		if forms := view.GetSnapshot().Add.FormIds.getAll(); !slices.Contains(forms, SidecarCalendarFormGoogle) || slices.Contains(forms, SidecarCalendarFormMicrosoft) {
			t.Fatalf("with Google listed it offers %v", forms)
		}
		view.Close()
		sidecarViewSettle()
		source.do(func() { relisted = source.relisted })
		if relisted != nil {
			t.Error("a page that has closed still hears of a newer list")
		}
	})
}

// Removing and choosing the default are single acts of the person's.
func TestCalendarsAreRemovedOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.held = append(source.held, testCalendar("2", func(calendar *sidecarDeskCalendar) { calendar.label, calendar.chosen = "work", false }))
		source.gate = make(chan struct{})
		view := source.start(ctx)
		defer view.Close()
		view.Remove("nobody")
		view.Remove("2")
		view.Remove("1")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ActId != SidecarCalendarActRemove || snapshot.ActKey != "2" {
			t.Fatalf("under way it is %+v", snapshot)
		}
		close(source.gate)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.NoticeId != SidecarCalendarNoticeRemoved || snapshot.NoticeName != "work" || !slices.Equal(source.removed, []string{"work"}) || snapshot.Calendars.Len() != 1 {
			t.Errorf("then it is %+v, removed %v", snapshot, source.removed)
		}
		source.do(func() { source.writeErr = errors.New("the line broke") })
		view.Remove("1")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.NoticeId != SidecarCalendarNoticeCheck || snapshot.Calendars.Len() != 1 {
			t.Errorf("with no answer it is %+v", snapshot)
		}
	})
}

// A calendar goes to the person who is signed in, and to nobody else.
func TestCalendarsHideWhatIsRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestCalendars()
		source.readErr = &sidecarReadError{state: SidecarReadNotAllowed}
		view := source.start(ctx)
		defer view.Close()
		view.OpenAdd()
		view.Remove("1")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.CanAdd || snapshot.Add != nil || snapshot.Calendars.Len() != 0 || len(source.removed) != 0 || len(source.windows) != 0 {
			t.Errorf("refused it is %+v", snapshot)
		}
	})
}

// An event stands under its day in the person's zone, one that began before under
// today, and one that is over not at all.
func TestCalendarEventsByDay(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		zone := time.FixedZone("", 9*60*60)
		now := time.Now().In(zone)
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
		day := func(i int) string { return today.AddDate(0, 0, i).Format(sidecarCalendarDayLayout) }
		dated := func(i int) time.Time {
			at, _ := time.Parse(sidecarCalendarDayLayout, day(i))
			return at
		}
		source := newTestCalendars()
		source.agenda = &sidecarCalendarAgenda{events: []*sidecarCalendarListed{
			{uid: "late", calendar: "home", title: "Late", start: today.Add(23 * time.Hour).UTC(), end: today.Add(24 * time.Hour).UTC()},
			{uid: "trip", calendar: "home", title: "Trip", allDay: true, start: dated(-2), end: dated(3), repeats: true},
			{uid: "over", calendar: "home", title: "Over", allDay: true, start: dated(-2), end: dated(0)},
			{uid: "next", calendar: "home", title: "Next\nline", start: today.Add(33 * time.Hour).UTC(), end: today.Add(34 * time.Hour).UTC(), declined: true},
		}}
		view := newSidecarCalendarsViewController(ctx, nil, source, defaultSidecarCalendarsSettings())
		defer view.Close()
		view.SetTimeZone("", 9*60*60)
		view.Start()
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		events := snapshot.Events.getAll()
		if len(events) != 3 {
			t.Fatalf("there are %d events", len(events))
		}
		for i, expected := range []struct{ day, lastDay string }{{day(0), day(2)}, {day(0), day(0)}, {day(1), day(1)}} {
			if events[i].Day != expected.day || events[i].LastDay != expected.lastDay {
				t.Errorf("event %d is %+v, not %+v", i, events[i], expected)
			}
		}
		if events[0].StartMillis != 0 || !events[0].AllDay || !events[0].Repeats || strings.Contains(events[2].Title, "\n") || !events[2].Declined {
			t.Errorf("the events are %+v, %+v", events[0], events[2])
		}
		if snapshot.DayCount != 30 || !snapshot.CanShowLater {
			t.Errorf("it shows %d days", snapshot.DayCount)
		}
		for range 4 {
			view.ShowLater()
			sidecarViewSettle()
		}
		if snapshot := view.GetSnapshot(); snapshot.DayCount != 90 || snapshot.CanShowLater || len(source.windows) != 3 || source.windows[2] != 90*24*time.Hour {
			t.Errorf("at last it shows %d days, asked for %v", snapshot.DayCount, source.windows)
		}
	})
}

// No daemon's or server's text gets to the person: a code of theirs is one of ours.
func TestCalendarRefusals(t *testing.T) {
	for code, errorId := range map[string]string{
		string(sidecar.CalendarCodeLinkRejected): SidecarCalendarErrorRejected, string(sidecar.CalendarCodeAddressRefused): SidecarCalendarErrorAddress,
		string(sidecar.CalendarCodeTimeout): SidecarCalendarErrorUnanswered, sidecar.DaemonCalendarCodeMaxCount: SidecarCalendarErrorMaxCount,
		sidecar.DaemonCalendarCodeRefused: SidecarCalendarErrorNotAllowed, sidecar.DaemonCalendarCodeNoConnection: SidecarCalendarErrorConnection,
		sidecar.DaemonCalendarCodeNotFound: SidecarCalendarErrorGone, "something new": SidecarCalendarErrorUnanswered,
	} {
		err := sidecarCalendarRefusedOf(&sidecarCalendarRefusalError{code: code})
		if refused, ok := err.(*sidecarCalendarRefusedError); !ok || refused.id != errorId {
			t.Errorf("%q is %v, not %q", code, err, errorId)
		}
	}
	if err := errors.New("the line broke"); sidecarCalendarRefusedOf(err) != err || sidecarCalendarRefusedOf(nil) != nil {
		t.Error("a break is told as a refusal")
	}
}

// What the core's check says, in the page's words' ids.
func TestCalendarCheckIsRead(t *testing.T) {
	checked, err := sidecarCalendarCheckedOf(`{"form":"caldav","host":"caldav.icloud.com","provider":"iCloud","reach":"English","hosts":["caldav.icloud.com","p1-caldav.icloud.com"],
		"calendars":[{"url":"https://a/1/","name":"Home","writable":true,"audience":"shared with 2 people"},{"url":"https://a/2/","name":"Work"}],"chosen":{"url":"https://a/2/","name":"Work"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if checked.reachId != SidecarCalendarReachIcloud || len(checked.found) != 2 || checked.foundKey != "https://a/2/" || !checked.found[0].IsShared || checked.found[1].IsShared || len(checked.hosts) != 2 {
		t.Errorf("it is read as %+v", checked)
	}
	checked, err = sidecarCalendarCheckedOf(`{"form":"ics","host":"cal.example","calendars":[{"url":"","name":"Holidays"}],"chosen":{"url":"","name":"Holidays"}}`)
	if err != nil || checked.foundKey == "" || checked.of(checked.foundKey) == nil || checked.reachId != SidecarCalendarReachNone {
		t.Errorf("an address is read as %+v, %v", checked, err)
	}
}

// A connection counts with its calendar on alone.
func TestCalendarAccounts(t *testing.T) {
	connection := func(key string, serviceId string, stateId string, on bool) *sidecarConnection {
		return &sidecarConnection{row: SidecarConnectionRow{Key: key, ServiceId: serviceId, StateId: stateId}, features: []SidecarConnectionFeature{{Id: "calendar", On: on}}}
	}
	features := NewSidecarConnectionFeatureList()
	features.Add(&SidecarConnectionFeature{Id: "calendar"})
	services := []*SidecarConnectService{{Id: "google", Features: features}, {Id: "microsoft", Features: NewSidecarConnectionFeatureList()}}
	connections := []*sidecarConnection{
		connection("1", "google", SidecarConnectionActive, true), connection("2", "google", SidecarConnectionActive, false),
		connection("3", "google", "needs_repair", true), connection("4", "github", SidecarConnectionActive, true),
	}
	accounts := sidecarCalendarAccountsOf(connections, services, true)
	if held := accounts.byForm[SidecarCalendarFormGoogle]; len(held) != 1 || held[0].Key != "1" || !accounts.offered[SidecarCalendarFormGoogle] || accounts.offered[SidecarCalendarFormMicrosoft] {
		t.Errorf("the accounts are %+v", accounts)
	}
	if accounts := sidecarCalendarAccountsOf(nil, services, false); accounts.offered[SidecarCalendarFormGoogle] {
		t.Error("a device with no browser offers to connect")
	}
}
