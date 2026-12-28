//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_tools_view_controller_test.go -- Mail tools: whose inboxes have
// them, that a book that changed is asked again first, and what a list of
// calendars must say to be shown.

import (
	"context"
	"fmt"
	"testing"
	"time"
)

type testMailTools struct {
	*testMailbox
	count       int
	countErr    error
	calendars   []*sidecarDeskCalendar
	calendarErr error
	approvals   sidecarAutoApprovalSettings
	approvalErr error

	// the rules that are on
	rulesOn  int
	rulesErr error
	// how forwarding stands
	forwarding    string
	forwardingErr error

	countReads    int
	rulesReads    int
	calendarReads []string
	approvalReads int
	changed       func()
}

func testCalendar(id string, change func(calendar *sidecarDeskCalendar)) *sidecarDeskCalendar {
	calendar := &sidecarDeskCalendar{repoId: id, label: "home", form: "caldav", calendar: "Personal", egress: "auto", host: "cal.example", writable: true, chosen: true}
	if change != nil {
		change(calendar)
	}
	return calendar
}

func newTestMailTools() *testMailTools {
	return &testMailTools{
		testMailbox: newTestMailbox(0),
		count:       7,
		forwarding:  SidecarMailForwardingOff,
		calendars:   []*sidecarDeskCalendar{testCalendar("1", nil)},
	}
}

func (self *testMailTools) countBlockBatch(ctx context.Context) (int, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.countReads += 1
	return self.count, self.countErr
}

func (self *testMailTools) countMailRules(ctx context.Context) (int, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.rulesReads += 1
	return self.rulesOn, self.rulesErr
}

func (self *testMailTools) readForwardingState(ctx context.Context) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.forwarding, self.forwardingErr
}

func (self *testMailTools) readCalendars(ctx context.Context, memberId string) ([]*sidecarDeskCalendar, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.calendarReads = append(self.calendarReads, memberId)
	return self.calendars, self.calendarErr
}

func (self *testMailTools) listenCalendars(memberId string, changed func()) Sub {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.changed = changed
	return newSub(func() {
		self.do(func() { self.changed = nil })
	})
}

func (self *testMailTools) readApprovals(ctx context.Context) (sidecarAutoApprovalSettings, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.approvalReads += 1
	return self.approvals, self.approvalErr
}

func (self *testMailTools) start(ctx context.Context) *SidecarMailToolsViewController {
	desk := newSidecarMailDesk(ctx, self, defaultSidecarMailDeskSettings())
	view := newSidecarMailToolsViewController(ctx, self, desk, defaultSidecarMailToolsSettings())
	view.Start()
	time.Sleep(time.Second)
	return view
}

// Own inboxes and groups, never a category or another person's inbox.
func TestMailToolsAreForWhatIsMine(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailTools()
		view := source.start(ctx)
		snapshot := view.GetSnapshot()
		if snapshot.Inboxes.Len() != 3 || snapshot.Target != SidecarMailToolsNone || testMailHeld(source, &source.countReads) != 0 {
			t.Fatalf("the inboxes are %+v", snapshot.Inboxes.getAll())
		}
		for _, test := range []struct {
			address string
			repoId  string
			target  string
			clean   bool
		}{
			{testMailSam, "", SidecarMailToolsAvailable, true},
			{"SAM@net.example", "", SidecarMailToolsAvailable, true},
			{testMailFamily, testMailGroup, SidecarMailToolsAvailable, false},
			// a group's address with no group, or another's
			{testMailFamily, "", SidecarMailToolsUnavailable, false},
			{testMailFamily, testMailRepo, SidecarMailToolsUnavailable, false},
			{"shop@otter-52.net.example", "", SidecarMailToolsUnavailable, false},
		} {
			view.Show(test.address, test.repoId)
			time.Sleep(time.Second)
			if snapshot := view.GetSnapshot(); snapshot.Target != test.target || snapshot.CanClean != test.clean {
				t.Errorf("%s of %q is %q, cleans %t", test.address, test.repoId, snapshot.Target, snapshot.CanClean)
			}
		}
		if testMailHeld(source, &source.countReads) != 1 || len(testMailHeld(source, &source.calendarReads)) != 1 {
			t.Errorf("it counted %d times and read the calendars %d times", testMailHeld(source, &source.countReads), len(testMailHeld(source, &source.calendarReads)))
		}
		view.Close()
	})
}

// An admin inbox is an Owner's and an Admin's.
func TestMailToolsOfTheAdminInbox(t *testing.T) {
	for role, available := range map[string]bool{"owner": true, "admin": true, "member": false, "": false} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			source := newTestMailTools()
			source.book.people = []*sidecarDeskPerson{{memberId: "01", role: role, me: true}}
			source.book.addresses[0].mine = false
			view := source.start(ctx)
			view.Show(testMailAdmin, "")
			time.Sleep(time.Second)
			if target := view.GetSnapshot().Target; (target == SidecarMailToolsAvailable) != available {
				t.Errorf("a %q has %q of the admin inbox", role, target)
			}
			view.Close()
		})
	}
}

// What the book said before it changed offers nothing until it is read again.
func TestMailToolsCheckAChangedBook(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailTools()
		view := source.start(ctx)
		view.Show(testMailFamily, testMailGroup)
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.Target != SidecarMailToolsAvailable || snapshot.Calendars.Len() != 1 {
			t.Fatalf("it is %+v", snapshot)
		}
		source.do(func() {
			book := *source.book
			book.groups = nil
			source.book = &book
			source.delay = 5 * time.Second
		})
		source.tell(true)
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.Target != SidecarMailToolsChecking || snapshot.Calendars.Len() != 0 {
			t.Fatalf("while the book is read it is %+v", snapshot)
		}
		time.Sleep(10 * time.Second)
		if snapshot := view.GetSnapshot(); snapshot.Target != SidecarMailToolsUnavailable {
			t.Fatalf("no longer in the group it is %+v", snapshot)
		}
		view.Close()
	})
}

// Rules are an inbox's of the person's own, counted again as the page Rules closes. A daemon from before them has none.
func TestMailToolsCountRules(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailTools()
		view := source.start(ctx)
		if snapshot := view.GetSnapshot(); snapshot.CanRule || testMailHeld(source, &source.rulesReads) != 0 {
			t.Fatalf("with no inbox chosen it is %+v", snapshot)
		}
		view.Show(testMailFamily, testMailGroup)
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.CanRule || testMailHeld(source, &source.rulesReads) != 0 {
			t.Fatalf("a group's are %+v", snapshot)
		}
		view.Show(testMailSam, "")
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); !snapshot.CanRule || snapshot.RulesOnCount != 0 {
			t.Fatalf("with none on it is %+v", snapshot)
		}
		source.do(func() { source.rulesOn = 1 })
		view.CountRules()
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.RulesOnCount != 1 || testMailHeld(source, &source.rulesReads) != 2 {
			t.Fatalf("with one on it is %+v", snapshot)
		}
		source.do(func() { source.rulesErr = &sidecarReadError{state: SidecarReadUnavailable} })
		view.CountRules()
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.CanRule || !snapshot.CanClean {
			t.Fatalf("with no rules there it is %+v", snapshot)
		}
		view.Close()
	})
}

func TestMailToolsCount(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailTools()
		source.countErr = &sidecarReadError{offline: true}
		view := source.start(ctx)
		view.Show(testMailSam, "")
		time.Sleep(time.Second)
		// what one read cannot say hides nothing of another
		if snapshot := view.GetSnapshot(); snapshot.CleanupRead.State != SidecarReadFailed || snapshot.CalendarRead.State != SidecarReadContent || !snapshot.CanClean {
			t.Fatalf("with no count it is %+v, %+v", snapshot, snapshot.CleanupRead)
		}
		source.do(func() { source.countErr = nil })
		view.Refresh()
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.CleanupCount != 7 || snapshot.CleanupRead.State != SidecarReadContent || len(testMailHeld(source, &source.calendarReads)) != 1 {
			t.Fatalf("counted it is %+v", snapshot)
		}
		source.do(func() { source.count = 13 })
		view.CountCleanup()
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.CleanupCount != 7 || snapshot.CleanupRead.Stale != SidecarStaleRefreshFailed {
			t.Fatalf("a count that cannot be is %+v", snapshot)
		}
		view.Close()
	})
}

// One row that says too little makes the whole list one that could not be read.
func TestMailToolsCalendars(t *testing.T) {
	for _, test := range []struct {
		name      string
		calendars []*sidecarDeskCalendar
		told      bool
	}{
		{"none", nil, true},
		{"one", []*sidecarDeskCalendar{testCalendar("1", nil)}, true},
		{"twice", []*sidecarDeskCalendar{testCalendar("1", nil), testCalendar("1", nil)}, false},
		{"no id", []*sidecarDeskCalendar{testCalendar("", nil)}, false},
		{"a label", []*sidecarDeskCalendar{testCalendar("1", func(calendar *sidecarDeskCalendar) { calendar.label = "-home" })}, false},
		{"another form", []*sidecarDeskCalendar{testCalendar("1", func(calendar *sidecarDeskCalendar) { calendar.form = "webcal" })}, false},
		{"another way", []*sidecarDeskCalendar{testCalendar("1", func(calendar *sidecarDeskCalendar) { calendar.egress = "tor" })}, false},
		{"a feed written to", []*sidecarDeskCalendar{testCalendar("1", func(calendar *sidecarDeskCalendar) { calendar.form = "ics" })}, false},
		{"a feed", []*sidecarDeskCalendar{testCalendar("1", func(calendar *sidecarDeskCalendar) { calendar.form, calendar.writable = "ics", false })}, true},
	} {
		if told := sidecarDeskCalendarsTold(test.calendars); told != test.told {
			t.Errorf("%s: told is %t", test.name, told)
		}
	}
	for host, shown := range map[string]string{
		"cal.example": "cal.example", "sam:secret@cal.example": "", "cal.example/sam": "", "2001:db8::1": "2001:db8::1", "cal.example:8443": "", "cal\u202e.example": "",
	} {
		if text := sidecarCalendarHost(host); text != shown {
			t.Errorf("the host %q shows as %q", host, text)
		}
	}
	same := testCalendar("1", func(calendar *sidecarDeskCalendar) { calendar.calendar, calendar.host = "HOME", "home" }).snapshot()
	if same.Calendar != "" || same.Host != "" || !same.IsDefault || !same.Writable {
		t.Errorf("a name said three times shows as %+v", same)
	}
}

// They are heard while the screen shows, and not after.
// One setting for every inbox, read as the screen shows: the person comes back
// from where they set it (B18).
func TestMailToolsSayHowEventsAreApproved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailTools()
		source.approvals = sidecarAutoApprovalSettings{modeId: SidecarAutoApprovalAsk}
		view := source.start(ctx)
		if mode := view.GetSnapshot().EventsModeId; mode != "" {
			t.Fatalf("with no inbox chosen it says %q", mode)
		}
		view.Show(testMailSam, "")
		for _, test := range []struct {
			approvals sidecarAutoApprovalSettings
			err       error
			mode      string
		}{
			{sidecarAutoApprovalSettings{modeId: SidecarAutoApprovalAsk}, nil, SidecarAutoApprovalAsk},
			{sidecarAutoApprovalSettings{modeId: SidecarAutoApprovalAuto}, nil, SidecarAutoApprovalAuto},
			// the network lets nothing in by itself, whatever the person chose
			{sidecarAutoApprovalSettings{modeId: SidecarAutoApprovalAuto, networkRefuses: true}, nil, SidecarAutoApprovalAsk},
			// what cannot be read is not what it was
			{sidecarAutoApprovalSettings{}, &sidecarReadError{offline: true}, ""},
		} {
			source.do(func() {
				source.approvals = test.approvals
				source.approvalErr = test.err
				source.approvalReads = 0
			})
			view.Stop()
			view.Start()
			time.Sleep(time.Second)
			if snapshot := view.GetSnapshot(); snapshot.EventsModeId != test.mode || testMailHeld(source, &source.approvalReads) != 1 {
				t.Errorf("%+v, %v says %q after %d reads", test.approvals, test.err, snapshot.EventsModeId, testMailHeld(source, &source.approvalReads))
			}
		}
		view.Close()
	})
}

func TestMailToolsHearCalendars(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailTools()
		view := source.start(ctx)
		view.Show(testMailSam, "")
		time.Sleep(time.Second)
		source.do(func() { source.calendars = nil })
		testMailHeld(source, &source.changed)()
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.CalendarRead.State != SidecarReadEmpty || snapshot.Calendars.Len() != 0 {
			t.Fatalf("with none it is %+v", snapshot.CalendarRead)
		}
		view.Stop()
		time.Sleep(time.Second)
		if testMailHeld(source, &source.changed) != nil {
			t.Fatal("it is heard after a Stop")
		}
		view.Start()
		time.Sleep(time.Second)
		if reads := fmt.Sprint(testMailHeld(source, &source.calendarReads)); reads != "[01 01 01]" {
			t.Fatalf("the calendars were read %s", reads)
		}
		view.Close()
	})
}
