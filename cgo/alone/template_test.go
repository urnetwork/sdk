//go:build sidecar_alone

package alone

// template_test.go -- a template of the release on its pages (T50 to T53): the list, its plan for one of the network's own
// repositories, the install with the person's yes, and what its checks said. It runs in a cloud computer of the person's own.

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// What becomes of a computer that the seller has and that does its work (world_computers_test.go has the others). The server of the
// journeys gives none: what runs inside of one needs a machine of its own.
const computerRuns = "runs"

// What a core without the part for it says in place of a review or an install. No app has such a core.
const notYet = "not_yet"

// A repository of the network's own: what a template and an agent know it by.
type ownRepository struct {
	name    string
	id      string
	address string
}

// Makes a repository on the storage page, and gives what the page has of it to copy.
func (self *App) OwnRepository(name string) (made ownRepository) {
	self.t.Helper()
	self.MakeRepository(name)
	if self.ur != nil {
		view := &sidecar.GitRepositoriesView{}
		if err := json.Unmarshal([]byte(self.Ur("repo", "ls", "--json")), view); err != nil {
			self.t.Fatal(err)
		}
		for _, each := range view.Repositories {
			if each.Name == name {
				made = ownRepository{name: name, id: each.RepoId.String(), address: each.Address}
			}
		}
	} else {
		page := self.Open("Storage")
		defer page.Close()
		row := page.Await("the address of "+name, func(page Snapshot) bool {
			row := page.Row("repositories.rows", "name", name)
			return row != nil && row.Text("address") != ""
		}).Row("repositories.rows", "name", name)
		made = ownRepository{name: name, id: row.Text("key"), address: row.Text("address")}
	}
	if made.id == "" || made.address == "" {
		self.t.Fatalf("%s gives nothing to clone %s by: %+v", self.Name, name, made)
	}
	return made
}

// A small Go program, which its person's agent writes and sends to the repository. Its tests pass, and gofumpt has something to say.
func (self *bot) FillRepository(repository ownRepository) {
	self.app.t.Helper()
	self.Script(
		turn{After: "say", Has: "Start my shop", Calls: git("clone", repository.address, "shop")},
		turn{After: "result", Calls: write("shop/go.mod", "module shop.example/shop\n\ngo 1.27\n")},
		turn{After: "result", Calls: write("shop/shop.go", "package shop\n\n// Of a basket.\nfunc Total(prices []int) (total int) {\n\n\tfor _, price := range prices {\n\t\ttotal += price\n\t}\n\treturn total\n}\n")},
		turn{After: "result", Calls: write("shop/shop_test.go", "package shop\n\nimport \"testing\"\n\nfunc TestTotal(t *testing.T) {\n\tif total := Total([]int{2, 3}); total != 5 {\n\t\tt.Fatal(total)\n\t}\n}\n")},
		turn{After: "result", Calls: git("-C", "shop", "add", "-A", ".")},
		turn{After: "result", Calls: git("-C", "shop", "commit", "-m", "A shop")},
		turn{After: "result", Calls: git("-C", "shop", "push", "origin", "HEAD:main")},
		turn{After: "result", Text: "The shop is in its repository."},
	)
	self.Say("Start my shop in its repository.")
	self.AwaitReply("The shop is in its repository.")
	self.AwaitIdle()
	self.AwaitScriptEnd()
}

// Every template of the release by its key.
func (self *App) Templates() (names map[string]string) {
	self.t.Helper()
	names = map[string]string{}
	if self.ur != nil {
		rows := []Snapshot{}
		if err := json.Unmarshal([]byte(self.Ur("program", "templates", "--json")), &rows); err != nil {
			self.t.Fatal(err)
		}
		for _, row := range rows {
			names[row.Text("id")] = row.Text("name")
		}
		return names
	}
	page := self.Open("Templates")
	defer page.Close()
	for _, row := range page.Await("the templates", func(page Snapshot) bool { return page.Text("read.state") == "content" }).List("templates") {
		names[row.Text("key")] = row.Text("name")
	}
	return names
}

type installation struct {
	app        *App
	key        string
	repository ownRepository
	page       *View
	terminal   *terminal
	plan       Snapshot
	// ur's plan as it shows it
	shown string
}

const urFilesTemplate = "File this template, its schedule and first run for approval?"

// New from template, up to its plan, which writes nothing.
func (self *App) PlanTemplate(key string, repository ownRepository) *installation {
	self.t.Helper()
	made := &installation{app: self, key: key, repository: repository}
	if self.ur != nil {
		made.shown = self.Ur("program", "new", "--template="+key, "--repo="+repository.id, "--dry-run")
		return made
	}
	made.page = self.Open("Templates")
	list := made.page.Await("the template "+key, func(page Snapshot) bool { return page.Row("templates", "key", key) != nil })
	if list.Text("install_state") == notYet {
		self.t.Fatalf("%s lists the template %s and says \"This isn't available yet.\" where its install would stand", self.Name, key)
	}
	made.page.Act("Choose", key)
	made.page.Await("its form", func(page Snapshot) bool { return page.Text("form.template.key") == key })
	// it is picked by its name, and its id isn't shown
	picked := made.page.Await("the repository "+repository.name+" to pick", func(page Snapshot) bool {
		return page.Row("form.repositories", "name", repository.name) != nil
	}).Row("form.repositories", "name", repository.name)
	made.page.Act("SetRepository", picked.Text("key"))
	made.page.Await("a form that is filled", func(page Snapshot) bool {
		return page.Text("form.repository_name") == repository.name && page.Text("form.repository") == "" && page.Bool("form.whole")
	})
	made.page.Act("Review")
	made.awaitPlan()
	return made
}

// Update, on the page of the installed program: its plan is there at once.
func (self *program) PlanUpdate(key string, repository ownRepository) *installation {
	self.app.t.Helper()
	made := &installation{app: self.app, key: key, repository: repository}
	if self.app.ur != nil {
		made.shown = self.app.Ur("program", "update", key, "--repo="+repository.id, "--dry-run")
		return made
	}
	made.page = self.app.Open("TemplateUpdate", self.id)
	made.awaitPlan()
	return made
}

func (self *installation) awaitPlan() {
	self.app.t.Helper()
	self.plan = self.page.Await("the plan", func(page Snapshot) bool {
		if problem := page.Text("review.problem"); problem != "" {
			self.app.t.Fatalf("%s plans nothing for the template %s: %s: %s", self.app.Name, self.key, problem, page)
		}
		return page.at("plan") != nil && !page.Bool("review.reviewing")
	})
}

// The plan names the tool, and the files are only written on a branch of the template's own.
func (self *installation) requirePlans(tool string) {
	self.app.t.Helper()
	if self.page == nil {
		if !strings.Contains(self.shown, tool) || !strings.Contains(self.shown, "\nnew  ") {
			self.app.t.Errorf("ur's plan of %s names no %s or no new file: %s", self.key, tool, self.shown)
		}
		return
	}
	if self.plan.Row("plan.checks", "tool", tool) == nil || len(self.plan.List("plan.files")) == 0 || self.plan.Text("plan.prefix") != "ur/"+self.key+"/" {
		self.app.t.Errorf("%s's plan of %s names no %s, no file or another branch: %s", self.app.Name, self.key, tool, self.plan)
	}
}

// A person with no computer for agents is told what one costs, and installs nothing.
func (self *installation) requireNoComputerYet() {
	self.app.t.Helper()
	if self.page == nil {
		if !strings.Contains(self.shown, "No agents' enclave yet.") {
			self.app.t.Errorf("ur doesn't say that the template needs a computer: %s", self.shown)
		}
		return
	}
	if self.plan.Text("plan.blocked") != "no_runner" || self.plan.Number("plan.create_nano_usd") <= 0 || self.plan.Text("plan.runner_name") != "" {
		self.app.t.Errorf("%s doesn't say that the template needs a computer, or for how much: %s", self.app.Name, self.plan)
	}
}

// Who reviews the agents' work before it is delivered (T69): chosen on a page of its own, with what a check costs accepted there.
func (self *installation) SetReviewer(model string) {
	self.app.t.Helper()
	page := self.app.Open("TemplateReviewer", "")
	defer page.Close()
	page.Act("Choose", model)
	version := awaitReview(page, "review", func(version int64, key string) { page.Act("Accept", version, key, true) })
	page.Act("Save", version)
	chosen := page.Await("the reviewer "+model, func(page Snapshot) bool {
		return page.Text("accepted_model") != "" || page.Text("review.problem") != ""
	})
	if chosen.Text("accepted_model") != model {
		self.app.t.Fatalf("%s's template takes no reviewer %s: %s", self.app.Name, model, chosen)
	}
	self.page.Act("SetReviewer", int64(self.plan.Number("review.version")), model, chosen.Text("accepted_quote"))
	before := self.plan.Number("review.version")
	self.page.Await("a plan with the reviewer", func(page Snapshot) bool {
		return page.Text("review.problem") != "" || page.at("plan") != nil && page.Number("review.version") != before && page.has("plan.agents", model)
	})
	self.awaitPlan()
}

// Install, or Update: the one act, which waits for the person's approval.
func (self *installation) Send(command string) {
	self.app.t.Helper()
	if self.page == nil {
		args := []string{"program", command, "--template=" + self.key}
		if command == "update" {
			args = []string{"program", command, self.key}
		}
		self.terminal = self.app.Terminal(append(args, "--repo="+self.repository.id)...)
		self.terminal.Await(urFilesTemplate)
		self.terminal.Await("[y/N] ")
		self.terminal.Type("y")
		return
	}
	self.page.Act("Install", awaitReview(self.page, "review", func(version int64, key string) { self.page.Act("Accept", version, key, true) }))
}

// The person said no: no program came of it, and nothing was sent anywhere.
func (self *installation) requireNothing() {
	self.app.t.Helper()
	self.Close()
	self.app.requireNoRequest("program_schedule")
	if id := self.app.programOfTemplate(self.key); id != "" {
		self.app.t.Fatalf("%s has the program %s of a template that its person refused", self.app.Name, id)
	}
}

// The program that came of the yes.
func (self *installation) AwaitProgram() (made *program) {
	self.app.t.Helper()
	defer self.Close()
	self.app.Until("shown the program of the template "+self.key, func() bool {
		made = &program{app: self.app, id: self.app.programOfTemplate(self.key)}
		return made.id != ""
	})
	return made
}

func (self *installation) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
		return
	}
	if self.terminal != nil {
		self.terminal.AwaitEnd()
	}
}

// The id of the program that the template key made, from the list of programs, "" for none.
func (self *App) programOfTemplate(key string) string {
	self.t.Helper()
	name := self.Templates()[key]
	if self.ur != nil {
		for _, line := range strings.Split(self.Ur("program", "ls"), "\n") {
			if strings.Contains(line, "template") && strings.Contains(line, name) {
				return programIdPattern.FindString(line)
			}
		}
		return ""
	}
	page := self.Open("Programs")
	defer page.Close()
	shown := page.Await("the programs", func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("read.state"))
	})
	for _, row := range shown.List("rows") {
		if row.Text("kind") == "template" && row.Text("source") == name {
			return row.Text("key")
		}
	}
	return ""
}

// Checks (T52), once a run has said something about tool.
func (self *program) AwaitCheck(tool string) (row Snapshot) {
	self.app.t.Helper()
	if self.app.ur != nil {
		self.app.UntilWithin(computerStartWait, "told what "+tool+" found", func() bool { return strings.Contains(self.app.Ur("program", "show", self.id), tool) })
		return nil
	}
	page := self.app.Open("TemplateChecks", self.id)
	defer page.Close()
	self.app.UntilWithin(computerStartWait, "told what "+tool+" found", func() bool {
		row = page.Now().Row("checks.rows", "tool", tool)
		return row != nil && row.Bool("has_counts")
	})
	return row
}

// Not useful, said of the first finding of tool.
func (self *program) MarkNotUseful(tool string) {
	self.app.t.Helper()
	page := self.app.Open("TemplateChecks", self.id)
	defer page.Close()
	first := func(page Snapshot) Snapshot {
		if row := page.Row("checks.rows", "tool", tool); row != nil && len(row.List("findings")) != 0 {
			return row.List("findings")[0]
		}
		return nil
	}
	checks := page.Await("a finding of "+tool, func(page Snapshot) bool { return first(page) != nil && first(page).Bool("can_mark") })
	page.Act("Mark", int64(checks.Number("checks_version")), first(checks).Text("key"))
	page.Await("that it wasn't useful", func(page Snapshot) bool { return first(page) != nil && first(page).Bool("not_useful") })
}
