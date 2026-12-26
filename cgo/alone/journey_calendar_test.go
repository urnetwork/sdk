//go:build sidecar_alone

package alone

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type calendarLink struct {
	Label    string `json:"label"`
	Form     string `json:"form"`
	Address  string `json:"address"`
	Username string `json:"username"`
	Secret   string `json:"secret"`
	Egress   string `json:"egress"`
	Calendar string `json:"calendar"`
	Default  bool   `json:"default"`
}

type calendarEvent struct {
	Uid   string `json:"uid"`
	Title string `json:"title"`
	Start string `json:"start"`
}

// What the app's calendar page calls, which is no view of the sdk's.
func (self *App) calendar(method string, args ...any) string {
	self.t.Helper()
	answer := ""
	value := self.must(&request{Op: "act", On: "calendar", Name: method, Args: args})
	if len(value) != 0 && string(value) != "null" {
		if err := json.Unmarshal(value, &answer); err != nil {
			self.t.Fatalf("%s: Calendar.%s: %v: %s", self.Name, method, err, value)
		}
	}
	return answer
}

// The person links their calendar at another company, with the app's password that the company gave them (B18).
func (self *App) LinkCalendar(label string, outside *outsideCalendar) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "(not shown): ", answer: outside.password}, {prompt: "Save this link? [y/N] ", answer: "y"}}, "calendar",
			"link", "set", label, "--caldav="+outside.Url, "--user="+outside.name, "--egress=direct", "--default")
		return
	}
	link := &calendarLink{Label: label, Form: "caldav", Address: outside.Url, Username: outside.name, Secret: outside.password, Egress: "direct",
		Default: true}
	checked := struct {
		Calendars []struct {
			Name string `json:"name"`
		} `json:"calendars"`
		Refusal struct {
			Code string `json:"code"`
		} `json:"refusal"`
		Ready bool `json:"ready"`
	}{}
	self.decode(self.calendar("CheckLink", encodeJson(self, link)), &checked)
	if checked.Refusal.Code != "" || !checked.Ready || len(checked.Calendars) != 1 {
		self.t.Fatalf("%s checks the person's calendar with %+v", self.Name, checked)
	}
	self.calendar("SetLink", encodeJson(self, link))
}

func encodeJson(self *App, value any) string {
	self.t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		self.t.Fatal(err)
	}
	return string(encoded)
}

func (self *App) decode(text string, value any) {
	self.t.Helper()
	if err := json.Unmarshal([]byte(text), value); err != nil {
		self.t.Fatalf("%s answers %q: %v", self.Name, text, err)
	}
}

// The person's events of the day.
func (self *App) CalendarDay(day string) []calendarEvent {
	self.t.Helper()
	after := calendarDay(self, day).AddDate(0, 0, 1).Format(time.DateOnly)
	listed := struct {
		Events  []calendarEvent `json:"events"`
		Refusal struct {
			Code string `json:"code"`
		} `json:"refusal"`
	}{}
	if self.ur != nil {
		self.decode(self.Ur("calendar", "--from="+day, "--to="+after, "--json"), &listed)
	} else {
		self.decode(self.calendar("List", encodeJson(self, map[string]string{"start": day, "end": after})), &listed)
	}
	if listed.Refusal.Code != "" {
		self.t.Fatalf("%s lists no day: %s", self.Name, listed.Refusal.Code)
	}
	return listed.Events
}

func calendarDay(self *App, day string) time.Time {
	self.t.Helper()
	at, err := time.Parse(time.DateOnly, day)
	if err != nil {
		self.t.Fatal(err)
	}
	return at
}

// The person's calendar elsewhere, linked in the app and still linked after a restart; removed, nothing of it can be read here,
// and everything is still there (B18, 15-MAIL.md §23.6).
func TestJourneyLinksACalendar(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		outside := app.world.addCalendar(t, "dana-"+app.Name+"-link", "word-for-the-app")
		app.world.addEvent(t, outside, "Dentist", "2027-03-02T09:00:00Z")
		app.LinkCalendar("home", outside)
		for _, when := range []string{"at first", "after a restart"} {
			if events := app.CalendarDay("2027-03-02"); len(events) != 1 || events[0].Title != "Dentist" {
				t.Fatalf("%s lists %+v %s", app.Name, events, when)
			}
			if when == "at first" {
				app.Restart()
				app.AwaitOnline()
			}
		}
		app.UnlinkCalendar("home")
		if left := app.CalendarLinks(); strings.Contains(left, "home") {
			t.Fatalf("%s still has the link that its person removed: %s", app.Name, left)
		}
		if events := app.world.events(t, outside); len(events) != 1 {
			t.Fatalf("%s took the person's own events with the link: %q", app.Name, events)
		}
	})
}

func (self *App) UnlinkCalendar(label string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "calendar", "link", "rm", label)
		return
	}
	self.calendar("RemoveLink", label)
}

func (self *App) CalendarLinks() string {
	self.t.Helper()
	if self.ur != nil {
		return self.Ur("calendar", "link", "ls")
	}
	return self.calendar("Links")
}
