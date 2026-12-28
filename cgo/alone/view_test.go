//go:build sidecar_alone

package alone

// view_test.go -- a screen of the app: the controller that draws it, by its name in the sdk. Open("NewCategory") is
// OpenNewCategoryViewController, Act("EditSite", "shop.example") what the person does there, and Await its snapshot, with the
// names that the page and the C ABI have too.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

type View struct {
	app  *App
	name string
	id   int64
	// when the person pulled on it last
	pulledAt time.Time
}

// Opens a screen. args are the controller's own, without the Api and the device, which the app gives.
func (self *App) Open(name string, args ...any) *View {
	self.t.Helper()
	return self.openOn("", name, args...)
}

func (self *App) openOn(on string, name string, args ...any) *View {
	self.t.Helper()
	self.called(name)
	view := &View{app: self, name: name}
	if err := json.Unmarshal(self.must(&request{Op: "open", On: on, Name: name, Args: args}), &view.id); err != nil {
		self.t.Fatal(err)
	}
	self.views = append(self.views, view)
	return view
}

func (self *View) Act(method string, args ...any) {
	self.app.t.Helper()
	self.app.called(self.name + "." + method)
	self.app.must(&request{Op: "act", View: self.id, Name: method, Args: args})
}

// What a method of the controller answers, into value.
func (self *View) Read(method string, value any, args ...any) {
	self.app.t.Helper()
	self.app.called(self.name + "." + method)
	if err := json.Unmarshal(self.app.must(&request{Op: "act", View: self.id, Name: method, Args: args}), value); err != nil {
		self.app.t.Fatalf("%s: %s.%s: %v", self.app.Name, self.name, method, err)
	}
}

// Waits until the screen shows what is means.
func (self *View) Await(what string, is func(page Snapshot) bool) Snapshot {
	self.app.t.Helper()
	return self.app.await(self.name+": "+what, &request{Op: "read", View: self.id}, is)
}

// The person pulls on the page to read it again, while they wait for it to change: every few seconds, however often it changes by
// itself. A pull begins the read again, so one at each change would never let it end.
func (self *View) Pull() {
	self.app.t.Helper()
	if time.Since(self.pulledAt) < 5*time.Second {
		return
	}
	self.pulledAt = time.Now()
	self.Act("Refresh")
}

// One that ended with its app, which the person quit or started again, is closed already: its number may be another one's by now.
func (self *View) Close() {
	self.app.t.Helper()
	if !slices.Contains(self.app.views, self) {
		return
	}
	self.app.must(&request{Op: "close", View: self.id})
	self.app.views = slices.DeleteFunc(self.app.views, func(open *View) bool { return open == self })
}

// The last thing the person had before them, cut where it is long.
func (self *App) lastSeen() string {
	saw := self.saw
	if self.ur != nil && self.ur.last != "" {
		saw = self.ur.last
	}
	if 6000 < len(saw) {
		saw = saw[:6000] + " ..."
	}
	if saw == "" {
		saw = "nothing"
	}
	return saw
}

func (self *App) await(what string, read *request, is func(snapshot Snapshot) bool) Snapshot {
	self.t.Helper()
	end := time.Now().Add(waitTimeout)
	for {
		ask := *read
		ask.WaitMillis = min(time.Until(end), 10*time.Second).Milliseconds()
		value := self.must(&ask)
		snapshot := Snapshot{}
		if err := json.Unmarshal(value, &snapshot); err != nil {
			self.t.Fatal(err)
		}
		self.saw = what + ": " + snapshot.String()
		if snapshot != nil && is(snapshot) {
			return snapshot
		}
		if !time.Now().Before(end) {
			self.t.Fatalf("%s waited for %s, still at %s", self.Name, what, snapshot)
		}
		read.After = bytes.Clone(value)
	}
}

// What a screen shows. A path names a field, with dots between: Text("task.error_id").
type Snapshot map[string]any

func (self Snapshot) at(path string) any {
	var value any = map[string]any(self)
	for _, name := range strings.Split(path, ".") {
		fields, _ := value.(map[string]any)
		value = fields[name]
	}
	return value
}

func (self Snapshot) Text(path string) string {
	text, _ := self.at(path).(string)
	return text
}

func (self Snapshot) Bool(path string) bool {
	is, _ := self.at(path).(bool)
	return is
}

func (self Snapshot) Number(path string) float64 {
	number, _ := self.at(path).(float64)
	return number
}

func (self Snapshot) List(path string) []Snapshot {
	rows, _ := self.at(path).([]any)
	list := []Snapshot{}
	for _, row := range rows {
		fields, _ := row.(map[string]any)
		list = append(list, fields)
	}
	return list
}

func (self Snapshot) Texts(path string) []string {
	rows, _ := self.at(path).([]any)
	texts := []string{}
	for _, row := range rows {
		text, _ := row.(string)
		texts = append(texts, text)
	}
	return texts
}

func (self Snapshot) String() string {
	encoded, err := json.Marshal(self)
	if err != nil {
		return fmt.Sprint(map[string]any(self))
	}
	return string(encoded)
}
