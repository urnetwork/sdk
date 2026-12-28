//go:build sidecar_alone

package alone

// team_repositories_test.go -- what two people of a Team do about a git repository of one of them: see it in the Team's list,
// ask for access, answer, and end it (the page Repositories and a repository's own; `ur directory`).

import (
	"regexp"
	"slices"
	"strings"
)

var (
	urRequestFiled = regexp.MustCompile(`(?m)^request (\S+): pending until `)
	urRequestLine  = regexp.MustCompile(`(?m)^(\S+) (\S+) +repo:(\S+), role \d+, requester \S+, (mine|incoming)$`)
	urAccessLine   = regexp.MustCompile(`(?m)^member (\S+), reader, until \S+$`)
)

// The repository that a colleague shows by name, as ur lists it, "" for none.
func (self *App) urProject(name string) (repoId string) {
	self.t.Helper()
	shown := self.UrAnswering(nil, "directory", "ls", "--kind=repo")
	if found := regexp.MustCompile(`(?m)^repo .*, repo ([^\s,]+).*\n    untrusted: "` + regexp.QuoteMeta(name) + `"$`).FindStringSubmatch(shown); found != nil {
		return found[1]
	}
	return ""
}

// The newest request for repoId of side, mine or incoming, in state, "" for none.
func (self *App) urAsking(repoId string, side string, states ...string) (requestId string) {
	self.t.Helper()
	for _, line := range urRequestLine.FindAllStringSubmatch(self.Ur("directory", "requests", "--"+side), -1) {
		if line[3] == repoId && line[4] == side && slices.Contains(states, line[2]) {
			requestId = line[1]
		}
	}
	return requestId
}

// Whether the Team's list has the repository.
func (self *App) SeesProject(name string) bool {
	self.t.Helper()
	if self.ur != nil {
		return self.urProject(name) != ""
	}
	page := self.Open("TeamProjects")
	defer page.Close()
	return page.Await("the Team's repositories", func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("read.state"))
	}).Row("projects", "name", name) != nil
}

// Finds giver's repository in the Team's list and asks to read it, for a day. Only looking is chosen to begin with.
func (self *App) AskForRepository(giver *App, name string, reason string) {
	self.t.Helper()
	if self.ur != nil {
		repoId := ""
		self.Until("the repository in the Team's list", func() bool { repoId = self.urProject(name); return repoId != "" })
		args := []string{"directory", "request", "repo:" + repoId, "--role=reader", "--for=24h", "--reason=" + reason}
		if shown, err := self.ur.enter(self.t.Context(), []typed{urNo}, args...); err == nil || urRequestFiled.MatchString(shown) {
			self.t.Fatalf("ur asks without the yes: %s", shown)
		}
		if shown := self.UrAnswering([]typed{urYes}, args...); !urRequestFiled.MatchString(shown) {
			self.t.Fatalf("ur doesn't ask: %s", shown)
		}
		return
	}
	page := self.Open("TeamProjects")
	defer page.Close()
	project := page.Await("the repository in the Team's list", func(page Snapshot) bool { return page.Row("projects", "name", name).Bool("can_ask") }).Row("projects", "name", name)
	if project.Text("person_name") != giver.Address {
		self.t.Errorf("%s doesn't say whose %s is: %s", self.Name, name, project)
	}
	page.Act("StartAsk", project.Text("key"))
	ask := page.Await("the sheet", func(page Snapshot) bool { return page.Text("ask.state_id") == "edit" })
	if ask.Text("ask.access_id") != "reader" || ask.Number("ask.hours") != 24 {
		self.t.Errorf("%s asks for more than to read it for a day: %s", self.Name, ask)
	}
	page.Act("SetAskReason", ask.Number("ask.id"), reason)
	page.Await("that it can be sent", func(page Snapshot) bool { return page.Bool("ask.can_send") && page.Text("ask.reason") == reason })
	page.Act("SendAsk", ask.Number("ask.id"))
	page.Await("that it was sent", func(page Snapshot) bool {
		return page.at("ask") == nil && page.Row("projects", "name", name).Text("state_id") == "waiting"
	})
}

// Waits until what became of the person's own request is state: waiting, denied or allowed.
func (self *App) AwaitAsking(name string, state string) {
	self.t.Helper()
	if self.ur != nil {
		called := map[string]string{"waiting": "pending", "denied": "denied", "allowed": "approved"}[state]
		self.Until("the request as "+called, func() bool { return self.urAsking(self.urProject(name), "mine", called) != "" })
		return
	}
	page := self.Open("TeamProjects")
	defer page.Close()
	project := page.Await(name+" as "+state, func(page Snapshot) bool { return page.Row("projects", "name", name).Text("state_id") == state }).Row("projects", "name", name)
	if state == "allowed" && (project.Text("access_id") != "reader" || project.Number("until_millis") == 0) {
		self.t.Errorf("%s says something else than that they read it for a day: %s", self.Name, project)
	}
}

func (self *App) TakeBackAsking(name string) {
	self.t.Helper()
	if self.ur != nil {
		repoId, asked := self.urProject(name), ""
		self.Until("listing what its person asked for", func() bool {
			asked = self.urAsking(repoId, "mine", "pending")
			return asked != ""
		})
		if shown := self.Ur("directory", "cancel", asked); !strings.Contains(shown, " is cancelled") {
			self.t.Fatalf("ur doesn't take the request back: %s", shown)
		}
		return
	}
	page := self.Open("TeamProjects")
	defer page.Close()
	project := page.Await("the request", func(page Snapshot) bool { return page.Row("projects", "name", name).Bool("can_take_back") }).Row("projects", "name", name)
	page.Act("TakeBack", project.Text("key"))
	page.Await("that it is taken back", func(page Snapshot) bool { return page.Row("projects", "name", name).Bool("can_ask") })
}

// Nothing of asker's waits for this person's answer.
func (self *App) AwaitNoAsking(asker *App) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("no request", func() bool {
			return !strings.Contains(self.Ur("directory", "requests", "--incoming", "--state=pending"), ", incoming")
		})
		return
	}
	self.requireNoRequest("access_request")
}

// Answers what asker asks for: the person sees who it is, which repository, and their words.
func (self *App) AnswerAsking(asker *App, name string, reason string, decision string) {
	self.t.Helper()
	if self.ur == nil {
		self.decide("access_request", decision, []string{asker.Address, name, reason})
		return
	}
	repoId, requestId := self.RepositoryId(name), ""
	self.Until("the request", func() bool { requestId = self.urAsking(repoId, "incoming", "pending"); return requestId != "" })
	shown := self.UrAnswering([]typed{urYes}, "directory", decision, requestId)
	for _, text := range []string{asker.Address, name, reason} {
		if !strings.Contains(shown, text) {
			self.t.Errorf("ur asks to %s it and doesn't show %q: %s", decision, text, shown)
		}
	}
}

// Ends the access that asker has, on the repository's own page. A no leaves it.
func (self *App) EndAsking(asker *App, name string) {
	self.t.Helper()
	repoId := self.RepositoryId(name)
	if self.ur != nil {
		access := urAccessLine.FindStringSubmatch(self.Ur("directory", "access", repoId))
		if access == nil {
			self.t.Fatalf("ur lists nobody with access to %s", name)
		}
		args := []string{"directory", "access", repoId, "--end=" + access[1]}
		if shown, err := self.ur.enter(self.t.Context(), []typed{urNo}, args...); err == nil || !strings.Contains(self.Ur("directory", "access", repoId), access[0]) {
			self.t.Fatalf("ur ends the access without the yes: %s", shown)
		}
		self.UrAnswering([]typed{urYes}, args...)
		return
	}
	page := self.Open("TeamProjects")
	defer page.Close()
	page.Act("OpenPage", repoId, name)
	access := page.Await("who has access", func(page Snapshot) bool { return page.Row("page.access", "person_name", asker.Address) != nil }).Row("page.access", "person_name", asker.Address)
	if access.Text("access_id") != "reader" || access.Number("until_millis") == 0 {
		self.t.Errorf("%s says something else than that they read it for a day: %s", self.Name, access)
	}
	asked := func() Snapshot {
		page.Act("AskEnd", access.Text("key"))
		return page.Await("the question", func(page Snapshot) bool { return page.at("page.end") != nil })
	}
	asked()
	page.Act("CancelEnd")
	page.Await("the access as it was", func(page Snapshot) bool {
		return page.at("page.end") == nil && page.Row("page.access", "person_name", asker.Address) != nil
	})
	page.Act("ConfirmEnd", asked().Number("page.end.id"))
	page.Await("that it has ended", func(page Snapshot) bool { return page.Row("page.access", "person_name", asker.Address) == nil })
}
