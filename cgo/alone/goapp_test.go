//go:build sidecar_alone

package alone

// goapp_test.go -- a Go app on its page: made, built, run with what its person allows, its log read, and stopped.

import (
	"slices"
	"strings"
)

type goApp struct {
	app  *App
	key  string
	page *View
}

// Programs > New Go app, with a name of the person's.
func (self *App) MakeGoApp(name string) *goApp {
	self.t.Helper()
	list := self.Open("GoApps")
	defer list.Close()
	list.Await("New Go app", func(page Snapshot) bool { return page.Bool("can_make") })
	list.Act("MakeGoApp", name)
	end := list.Await("the Go app "+name, func(page Snapshot) bool { return page.Text("make.key") != "" || page.Text("make.error_id") != "" })
	if id := end.Text("make.error_id"); id != "" {
		self.t.Fatalf("%s makes no Go app: %s: %s", self.Name, id, end)
	}
	list.Act("DismissMake")
	made := &goApp{app: self, key: end.Text("make.key")}
	made.page = self.Open("GoApp", made.key)
	return made
}

func (self *goApp) failure(page Snapshot) string {
	return strings.TrimSpace(page.Text("build.cannot_build_id") + " " + page.Text("error_id") + " " + page.Text("error_text"))
}

// Build, with the download of the tools where the app has none yet.
func (self *goApp) Build() Snapshot {
	self.app.t.Helper()
	start := self.page.Await("Build", func(page Snapshot) bool { return page.Bool("can_build") || page.Text("build.cannot_build_id") != "" })
	if id := start.Text("build.cannot_build_id"); id != "" {
		self.app.t.Fatalf("%s can't build a Go app: %s", self.app.Name, id)
	}
	self.page.Act("Build")
	return self.page.Await("the end of the build", func(page Snapshot) bool {
		if page.Bool("build.asks_tools") {
			self.page.Act("AllowTools", int64(page.Number("build.tools_byte_count")))
			return false
		}
		return page.Text("build.phase_id") == "" && page.Text("making_id") == "" &&
			(0 < page.Number("file.byte_count") && !page.Bool("file.source_moved") || 0 < page.Number("faults.count") || page.Text("error_id") != "")
	})
}

// Run, after what it may use is read. Each of areas has to stand there.
func (self *goApp) Run(areas ...string) {
	self.app.t.Helper()
	self.page.Await("Run", func(page Snapshot) bool { return page.Bool("can_run") })
	self.page.Act("Run")
	review := self.page.Await("what it may do", func(page Snapshot) bool { return page.Text("review.digest") != "" || page.Text("error_id") != "" })
	if review.Text("review.digest") == "" {
		self.app.t.Fatalf("%s doesn't run the Go app: %s", self.app.Name, self.failure(review))
	}
	for _, area := range areas {
		if !slices.ContainsFunc(review.List("review.areas"), func(row Snapshot) bool { return row.Text("id") == area }) {
			self.app.t.Errorf("%s doesn't say that it uses %s: %s", self.app.Name, area, review)
		}
	}
	self.page.Act("ConfirmRun", review.Text("review.digest"))
}

// The person's answer to its one question about thing: allow or deny.
func (self *goApp) Answer(thing string, access string) {
	self.app.t.Helper()
	question := Snapshot{}
	self.page.Await("its question about "+thing, func(page Snapshot) bool {
		for _, each := range page.List("questions") {
			if strings.Contains(each.Text("thing"), thing) && each.Bool("can_answer") {
				question = each
				return true
			}
		}
		return false
	})
	self.page.Act("Answer", question.Text("key"), question.Text("digest"), access)
}

func (self *goApp) AwaitState(state string) {
	self.app.t.Helper()
	self.page.Await(state, func(page Snapshot) bool { return page.Text("state_id") == state })
}

func (self *goApp) AwaitLog(line string) {
	self.app.t.Helper()
	log := self.app.Open("GoAppLog", self.key)
	defer log.Close()
	log.Await("the line "+line, func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool { return strings.Contains(row.Text("text"), line) })
	})
}

// The person opens a file of its source, writes text in its place, and saves.
func (self *goApp) Change(path string, text string) {
	self.app.t.Helper()
	address := ""
	self.page.Await("its source "+path, func(page Snapshot) bool {
		for _, source := range page.List("sources") {
			if source.Text("path") == path {
				address = source.Text("address")
			}
		}
		return address != ""
	})
	file := &editor{bot: &bot{app: self.app}, page: self.app.Open("FileEditor"), path: path}
	defer file.Close()
	file.page.Act("Show", address, "", true)
	file.Save(text)
	self.page.Act("Refresh")
	self.page.Await("the changed source", func(page Snapshot) bool { return page.Bool("file.source_moved") || page.Number("file.byte_count") == 0 })
}
