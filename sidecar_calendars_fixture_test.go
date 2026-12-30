//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_calendars_fixture_test.go -- a desk's calendars as a test sets them, for the tests of every build
// (sidecar_calendars_view_controller_test.go) and those of ur.io's page alone (sidecar_calendars_page_js_test.go).

import (
	"context"
	"slices"
	"sync"
	"time"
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

func testCalendar(id string, change func(calendar *sidecarDeskCalendar)) *sidecarDeskCalendar {
	calendar := &sidecarDeskCalendar{repoId: id, label: "home", form: "caldav", calendar: "Personal", egress: "auto", host: "cal.example", writable: true, chosen: true}
	if change != nil {
		change(calendar)
	}
	return calendar
}
