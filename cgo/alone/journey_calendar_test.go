//go:build sidecar_alone

package alone

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// The person's calendar elsewhere, linked in the app and still linked after a restart; removed, nothing of it can be read here,
// and everything is still there (B18, 15-MAIL.md §23.6).
func TestJourneyLinksACalendar(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		outside, day := app.world.addCalendar(t, "dana-"+app.kind+"-link", "word-for-the-app"), soonDay()
		app.world.addEvent(t, outside, "Dentist", day+"T09:00:00Z")
		app.LinkCalendar("home", outside)
		app.AwaitCalendarDay(day, "Dentist")
		app.Restart()
		app.AwaitOnline()
		app.AwaitCalendarDay(day, "Dentist")

		app.UnlinkCalendar("home")
		app.AwaitCalendarDay(day)
		app.Restart()
		app.AwaitOnline()
		app.requireNoCalendar("home")
		if events := app.world.events(t, outside); len(events) != 1 {
			t.Fatalf("%s took the person's own events with the link: %q", app.Name, events)
		}
	})
}

// A day that the page of the coming events shows at first, wherever the person is.
func soonDay() string {
	return time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly)
}

func (self *App) openCalendars() *View {
	self.t.Helper()
	page := self.Open("Calendars")
	page.Act("SetTimeZone", "UTC", 0)
	page.Await("the person's calendars", isRead)
	return page
}

// The person links their calendar at another company, with the app's password that the company gave them (B18).
func (self *App) LinkCalendar(label string, outside *outsideCalendar) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "(not shown): ", answer: outside.password}, {prompt: "Save this link? [y/N] ", answer: "y"}}, "calendar",
			"link", "set", label, "--caldav="+outside.Url, "--user="+outside.name, "--egress=direct", "--default")
		return
	}
	page := self.openCalendars()
	defer page.Close()
	page.Await("that one can be added", func(page Snapshot) bool { return page.Bool("can_add") })
	page.Act("OpenAdd")
	page.Await("the kinds of calendar", func(page Snapshot) bool { return page.Text("add.step_id") == "form" })
	page.Act("ChooseForm", "caldav")
	page.Await("the form", func(page Snapshot) bool { return page.Text("add.step_id") == "details" })
	if self.Name == "browser" {
		// in the key origin's own sheet, which the page learns nothing of
		page.Act("EnterCalendar", outside.Url, outside.name, outside.password)
	} else {
		page.Act("SetAddress", outside.Url)
		page.Act("SetUsername", outside.name)
		page.Act("SetSecret", []byte(outside.password))
		page.Await("a form that can be checked", func(page Snapshot) bool { return page.Bool("add.can_check") })
		page.Act("Check")
	}
	found := page.Await("what the server has", func(page Snapshot) bool {
		return !page.Bool("add.checking") && page.Text("add.step_id") != "details" || page.Text("add.error_id") != ""
	})
	if found.Text("add.step_id") != "review" || len(found.List("add.found")) != 1 {
		self.t.Fatalf("%s checks the person's calendar with %s", self.Name, found)
	}
	page.Act("ChooseFound", found.List("add.found")[0].Text("key"))
	page.Act("SetName", label)
	page.Act("SetAddDefault", true)
	page.Await("Save", func(page Snapshot) bool {
		return page.Bool("add.can_save") && page.Bool("add.is_default") && page.Text("add.label") == label
	})
	page.Act("Save")
	// "Saved" may stand there before the list was read again
	if end := page.Await("the calendar", func(page Snapshot) bool {
		return page.Text("notice_id") != "" && (page.Text("notice_id") != "saved" || page.Row("calendars", "label", label) != nil)
	}); end.Text("notice_id") != "saved" {
		self.t.Fatalf("%s doesn't link the calendar: %s", self.Name, end)
	}
}

// Waits until the app shows these events on the day, and no others.
func (self *App) AwaitCalendarDay(day string, titles ...string) {
	self.t.Helper()
	slices.Sort(titles)
	is := func(shown []string) bool {
		slices.Sort(shown)
		return slices.Equal(shown, titles)
	}
	what := "the events of " + day + ": " + strings.Join(titles, ", ")
	if self.ur != nil {
		after := calendarDay(self, day).AddDate(0, 0, 1).Format(time.DateOnly)
		self.awaitUr(what, func() bool {
			listed := struct {
				Events []struct {
					Title string `json:"title"`
				} `json:"events"`
			}{}
			text, err := self.ur.enter(self.t.Context(), nil, "calendar", "--from="+day, "--to="+after, "--json")
			if err != nil {
				// with no calendar left it says so
				return len(titles) == 0 && strings.Contains(text, "calendar")
			}
			if err := json.Unmarshal([]byte(text), &listed); err != nil {
				self.t.Fatalf("ur calendar answers %q: %v", text, err)
			}
			shown := []string{}
			for _, event := range listed.Events {
				shown = append(shown, event.Title)
			}
			return is(shown)
		})
		return
	}
	page := self.openCalendars()
	defer page.Close()
	page.Await(what, func(page Snapshot) bool {
		shown := []string{}
		for _, event := range page.List("events") {
			if event.Text("day") == day {
				shown = append(shown, event.Text("title"))
			}
		}
		return is(shown) && page.Text("events_read.state") != "loading" && page.Text("events_read.state") != "failed"
	})
}

func calendarDay(self *App, day string) time.Time {
	self.t.Helper()
	at, err := time.Parse(time.DateOnly, day)
	if err != nil {
		self.t.Fatal(err)
	}
	return at
}

func (self *App) UnlinkCalendar(label string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "calendar", "link", "rm", label)
		return
	}
	page := self.openCalendars()
	defer page.Close()
	linked := page.Await("the calendar", func(page Snapshot) bool { return page.Row("calendars", "label", label) != nil })
	page.Act("Remove", linked.Row("calendars", "label", label).Text("key"))
	page.Await("the list without it", func(page Snapshot) bool {
		return page.Text("notice_id") == "removed" && page.Row("calendars", "label", label) == nil
	})
}

func (self *App) requireNoCalendar(label string) {
	self.t.Helper()
	if self.ur != nil {
		if left := self.Ur("calendar", "link", "ls"); strings.Contains(left, label) {
			self.t.Fatalf("ur still has the link that its person removed: %s", left)
		}
		return
	}
	page := self.openCalendars()
	defer page.Close()
	if left := page.Await("the person's calendars", isRead); left.Row("calendars", "label", label) != nil {
		self.t.Fatalf("%s still has the link that its person removed: %s", self.Name, left)
	}
}
