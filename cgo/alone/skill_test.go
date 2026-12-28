//go:build sidecar_alone

package alone

// skill_test.go -- a skill that somebody else wrote, on its pages (T54 to T59): the release's list, a link, the review of all that it
// brings before anything of it runs, and the import in a cloud computer of its own. The skill at a link is on the baker's site of
// the server's world (server sidecare2e/alone_world_skill_test.go).

import (
	"crypto/rand"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func newSkillName() string { return "cakes-" + strings.ToLower(rand.Text()[:8]) }

// The author of the skill name lets it say says from now on, at the link that it always has.
func (self *World) putSkill(t *testing.T, name string, says string) (link string) {
	t.Helper()
	return self.ask(t, "/web/skill", url.Values{"name": {name}, "says": {says}})
}

// The skills that the release lists, by their keys.
func (self *App) ReleaseSkills() (keys []string) {
	self.t.Helper()
	if self.ur != nil {
		rows := []Snapshot{}
		if err := json.Unmarshal([]byte(self.Ur("import", "featured", "--json")), &rows); err != nil {
			self.t.Fatal(err)
		}
		for _, row := range rows {
			keys = append(keys, row.Text("skill.name"))
		}
		return keys
	}
	page := self.Open("Skills")
	defer page.Close()
	// an app without the release's list says unavailable, and lists none
	shown := page.Await("the release's skills", func(page Snapshot) bool { return listEnded(page.Text("read.state")) })
	for _, category := range shown.List("categories") {
		for _, skill := range category.List("skills") {
			keys = append(keys, skill.Text("key"))
		}
	}
	return keys
}

// A list was read to its end, or the app has none.
func listEnded(state string) bool {
	return state == "content" || state == "empty" || state == "unavailable"
}

type skillImport struct {
	app      *App
	name     string
	page     *View
	terminal *terminal
	// what the person read before the last button
	shown string
}

// Get, on a skill of the release (T55).
func (self *App) ReviewReleaseSkill(key string) *skillImport {
	self.t.Helper()
	made := &skillImport{app: self, name: key}
	if self.ur != nil {
		made.reviewInTerminal("import", key)
		return made
	}
	made.page = self.Open("SkillGet", key)
	made.page.Await("the skill "+key, func(page Snapshot) bool { return page.Text("skill.key") == key })
	made.review()
	return made
}

// Import from a link (T56).
func (self *App) ReviewSkillAt(name string, link string) *skillImport {
	self.t.Helper()
	made := &skillImport{app: self, name: name}
	if self.ur != nil {
		made.reviewInTerminal("import", link)
		return made
	}
	made.page = self.Open("SkillLink", "")
	made.page.Await("the field for a link", func(page Snapshot) bool {
		return page.Text("read.state") == "content" || page.Text("install_state") != ""
	})
	made.requireOffered()
	made.page.Act("SetLink", link)
	made.page.Await("a link that fits", func(page Snapshot) bool { return page.Text("link") == link && page.Bool("link_fits") })
	made.review()
	return made
}

func (self *skillImport) requireOffered() {
	self.app.t.Helper()
	if self.page.Now().Text("install_state") == notYet {
		self.app.t.Fatalf("%s says \"This isn't available yet.\" where the review of the skill %s would stand", self.app.Name, self.name)
	}
}

// Everything that it would bring, whole, with nothing run.
func (self *skillImport) review() {
	self.app.t.Helper()
	self.requireOffered()
	self.page.Act("Review")
	found := self.page.Await("what the skill brings", func(page Snapshot) bool {
		if problem := page.Text("review.problem"); problem != "" {
			self.app.t.Fatalf("%s reviews no skill %s: %s: %s", self.app.Name, self.name, problem, page)
		}
		return page.at("preview") != nil && !page.Bool("review.reviewing")
	})
	if found.Text("preview.values.name") != self.name || found.Number("preview.offer.price_per_hour_nano_usd") <= 0 || found.Text("preview.reach.summary") == "" {
		self.app.t.Errorf("%s doesn't say what the skill %s is, costs or can reach: %s", self.app.Name, self.name, found)
	}
	self.shown = found.String()
}

func (self *skillImport) reviewInTerminal(args ...string) {
	self.app.t.Helper()
	self.terminal = self.app.Terminal(args...)
	question := "Import " + self.name + " into its own enclave? [y/N] "
	from := len(self.terminal.all())
	// what an import can reach and what its machine's provider sees are accepted once, before the first
	for self.terminal.AwaitOne("anything else for Not now: ", question) != question {
		self.terminal.Type("I understand")
	}
	self.shown = self.terminal.all()[from:]
}

// The last button. The import then waits for the person's approval of its computer.
func (self *skillImport) Send() {
	self.app.t.Helper()
	if self.page == nil {
		self.terminal.Type("y")
		return
	}
	self.page.Act("Get", awaitReview(self.page, "review", func(version int64, key string) { self.page.Act("Accept", version, key, true) }))
}

func (self *skillImport) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
		self.page = nil
	}
}

// The import name as the app lists it, and "" for none.
func (self *App) SkillState(name string) string {
	self.t.Helper()
	if self.ur != nil {
		rows := []Snapshot{}
		if err := json.Unmarshal([]byte(self.Ur("import", "list", "--json")), &rows); err != nil {
			self.t.Fatal(err)
		}
		for _, row := range rows {
			if row.Text("reference.name") == name {
				return row.Text("phase")
			}
		}
		return ""
	}
	page := self.Open("Skills")
	defer page.Close()
	shown := page.Await("the imports", func(page Snapshot) bool { return listEnded(page.Text("imports_read.state")) })
	if row := shown.Row("imports", "name", name); row != nil {
		return row.Text("phase")
	}
	return ""
}

// The import is set up and can be talked to. Its computer has to start first.
func (self *App) AwaitSkill(name string) {
	self.t.Helper()
	self.UntilWithin(computerStartWait, "shown that the skill "+name+" is ready", func() bool {
		state := self.SkillState(name)
		if state == "failed" {
			self.t.Fatalf("%s couldn't set up the skill %s", self.Name, name)
		}
		return state == "ready" || state == "running"
	})
}

// An act on the page of an import (T57, T58): update or remove, reviewed, and with an approval of its kind.
func (self *App) DoWithSkill(name string, act string, shows ...string) {
	self.t.Helper()
	if self.ur != nil {
		question := map[string]string{"update": "in a new enclave? [y/N] ", "remove": "Remove " + name + "? [y/N] "}[act]
		shown := self.Terminal("import", act, name)
		text := shown.AwaitText(question)
		for _, each := range shows {
			if !strings.Contains(text, each) {
				self.t.Errorf("ur's %s of %s doesn't show %q: %s", act, name, each, text)
			}
		}
		shown.Type("y")
		return
	}
	page := self.Open("SkillImport", name)
	defer page.Close()
	page.Await("the import "+name, func(page Snapshot) bool { return page.Text("import.name") == name })
	page.Act("Ask", act, "")
	version := awaitReview(page, "review", func(version int64, key string) { page.Act("Accept", version, key, true) })
	terms := page.Await("what the "+act+" does", func(page Snapshot) bool { return page.Text("terms.act") == act })
	for _, each := range shows {
		if !terms.shows(each) {
			self.t.Errorf("%s's %s of %s doesn't show %q: %s", self.Name, act, name, each, terms)
		}
	}
	page.Act("Confirm", version)
}
