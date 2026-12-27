//go:build sidecar_alone

package alone

// world_mail_test.go -- what is outside a person's mail and calendar: a shop with a mail server of its own at sender.example, a
// domain that the person bought elsewhere, and their calendar at another company (the server's alone_world_mail_test.go).

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

const shopDomain = "sender.example"

// How long the shop's server and a person wait for a message at most. A device's first key as a mail server stands in DNS for
// ten minutes before others trust it.
const mailTimeout = 20 * time.Minute

// Asks the world for a value.
func askWorld[T any](t *testing.T, world *World, path string, values url.Values) T {
	t.Helper()
	var value T
	answer := world.ask(t, path, values)
	if err := json.Unmarshal([]byte(answer), &value); err != nil {
		t.Fatalf("%s: %s: %v", path, answer, err)
	}
	return value
}

// A message from the shop to the person.
type letter struct {
	// before the shop's @
	From     string `json:"from"`
	To       string `json:"to"`
	Subject  string `json:"subject"`
	Text     string `json:"text"`
	FileName string `json:"file_name,omitempty"`
	FileText string `json:"file_text,omitempty"`
	// a mailing list, which can be left with one click
	List string `json:"list,omitempty"`
	// it only says that it is from the shop: another server sent it, and nothing about it is signed right
	Forged bool `json:"forged,omitempty"`
}

type posted struct {
	id     string
	letter *letter
	State  string `json:"state"`
	Code   int    `json:"code"`
	Text   string `json:"text"`
	Tries  int    `json:"tries"`
}

// The shop's server begins to send, and tries again as mail servers do.
func (self *World) post(t *testing.T, letter *letter) *posted {
	t.Helper()
	encoded, err := json.Marshal(letter)
	if err != nil {
		t.Fatal(err)
	}
	return &posted{id: askWorld[string](t, self, "/mail/send", url.Values{"letter": {string(encoded)}}), letter: letter}
}

func (self *World) awaitPosted(t *testing.T, sent *posted, state string) {
	t.Helper()
	for end := time.Now().Add(mailTimeout); ; time.Sleep(time.Second) {
		at := askWorld[*posted](t, self, "/mail/sent", url.Values{"id": {sent.id}})
		if at.State == state {
			return
		}
		if at.State != "sending" || !time.Now().Before(end) {
			t.Fatalf("the shop's %q to %s should be %s and is %s: %d %s, %d tries", sent.letter.Subject, sent.letter.To, state, at.State, at.Code, at.Text, at.Tries)
		}
	}
}

// The person's device takes the message.
func (self *World) deliver(t *testing.T, letter *letter) {
	t.Helper()
	self.awaitPosted(t, self.post(t, letter), "taken")
}

// The shop has tried, and nobody took the message yet.
func (self *World) requireWaiting(t *testing.T, sent *posted) {
	t.Helper()
	for end := time.Now().Add(waitTimeout); ; time.Sleep(time.Second) {
		at := askWorld[*posted](t, self, "/mail/sent", url.Values{"id": {sent.id}})
		if at.State != "sending" || !time.Now().Before(end) {
			t.Fatalf("the shop's %q should wait there, and is %s after %d tries: %d %s", sent.letter.Subject, at.State, at.Tries, at.Code, at.Text)
		}
		if 1 < at.Tries {
			return
		}
	}
}

// The person's device refuses the shop's mail from now on. What is still taken meanwhile is sent again under the next number: the
// device reads the person's change a moment later.
func (self *World) awaitRefusal(t *testing.T, first *letter) {
	t.Helper()
	for end := time.Now().Add(waitTimeout); ; {
		sent := self.post(t, first)
		for state := "sending"; state == "sending"; time.Sleep(time.Second) {
			at := askWorld[*posted](t, self, "/mail/sent", url.Values{"id": {sent.id}})
			if state = at.State; state == "refused" && 500 <= at.Code {
				return
			}
			if !time.Now().Before(end) {
				t.Fatalf("mail from %s to %s is still not refused: %s", first.From, first.To, state)
			}
		}
	}
}

// A message that reached the shop.
type arrival struct {
	To      []string `json:"to"`
	Secure  bool     `json:"secure"`
	Subject string   `json:"subject"`
	Message string   `json:"message"`
}

// All that the shop has from the person's address.
func (self *World) arrivals(t *testing.T, from string) []*arrival {
	t.Helper()
	return askWorld[[]*arrival](t, self, "/mail/arrived", url.Values{"from": {from}})
}

// The message of the person's that has text, once the shop has it. An address's first mail waits for its key to stand in DNS, and
// a phone's keys have locked themselves by then: the person looks into the app now and then, and so it goes out.
func (self *App) AwaitArrival(from string, text string) *arrival {
	self.t.Helper()
	looked := time.Now()
	return self.world.awaitArrival(self.t, from, text, func() {
		if self.ur == nil && time.Minute < time.Since(looked) {
			self.Open("Approvals").Close()
			looked = time.Now()
		}
	})
}

func (self *World) awaitArrival(t *testing.T, from string, text string, meanwhile func()) *arrival {
	t.Helper()
	for end := time.Now().Add(mailTimeout); ; time.Sleep(time.Second) {
		meanwhile()
		arrivals := self.arrivals(t, from)
		for _, each := range arrivals {
			if strings.Contains(each.Message, text) {
				if !each.Secure {
					t.Fatalf("the shop got %q over a line that anyone can read", each.Subject)
				}
				return each
			}
		}
		if !time.Now().Before(end) {
			t.Fatalf("the shop has nothing from %s with %q, but %d others", from, text, len(arrivals))
		}
	}
}

// Days pass since the person turned mail on.
func (self *World) mailOnFor(t *testing.T, networkId string, days int) {
	t.Helper()
	askWorld[bool](t, self, "/mail/age", url.Values{"network_id": {networkId}, "days": {fmt.Sprint(days)}})
}

// The person bought data once, and stays on Community.
func (self *World) boughtData(t *testing.T, networkId string) {
	t.Helper()
	askWorld[bool](t, self, "/mail/paid", url.Values{"network_id": {networkId}})
}

// How often the shop's list was asked to stop.
func (self *World) left(t *testing.T, list string) int {
	t.Helper()
	return askWorld[int](t, self, "/mail/left", url.Values{"list": {list}})
}

func (self *World) awaitLeft(t *testing.T, list string, count int) {
	t.Helper()
	for end := time.Now().Add(waitTimeout); self.left(t, list) != count; time.Sleep(time.Second) {
		if !time.Now().Before(end) {
			t.Fatalf("the list %s was asked to stop %d times, and should be %d times", list, self.left(t, list), count)
		}
	}
}

// A record as the app gives it to the person to copy.
type dnsRecord struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// The person's own DNS provider serves domain with records and no others.
func (self *World) serveDomain(t *testing.T, domain string, records []dnsRecord) {
	t.Helper()
	encoded, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	askWorld[bool](t, self, "/domain/serve", url.Values{"domain": {domain}, "records": {string(encoded)}})
}

// The person's calendar at another company.
type outsideCalendar struct {
	name     string
	password string
	Url      string `json:"url"`
	Calendar string `json:"calendar"`
}

func (self *World) addCalendar(t *testing.T, name string, password string) *outsideCalendar {
	t.Helper()
	calendar := askWorld[*outsideCalendar](t, self, "/calendar/add", url.Values{"name": {name}, "password": {password}})
	calendar.name, calendar.password = name, password
	return calendar
}

// The person entered an hour's event there, in another program of theirs: its uid.
func (self *World) addEvent(t *testing.T, calendar *outsideCalendar, title string, start string) string {
	t.Helper()
	return askWorld[string](t, self, "/calendar/event", url.Values{"name": {calendar.name}, "title": {title}, "start": {start}})
}

// Each event in it, as that company holds it.
func (self *World) events(t *testing.T, calendar *outsideCalendar) []string {
	t.Helper()
	return askWorld[[]string](t, self, "/calendar/objects", url.Values{"name": {calendar.name}})
}
