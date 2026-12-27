//go:build sidecar_alone

package alone

// journey_computer_as_at_home_test.go -- an agent on a cloud computer does what one on the person's own computer does: it pushes to
// a git host with the person's SSH key, which never comes to the computer, gives a page that it serves a public name, and uses the
// person's own provider key once they let that computer have it (T78, T80, BR5, DESIGN-COMPUTE.md 57.2, 57.9 and 56.4).
//
// The computer is the release's own room, as in journey_cloud_computer_test.go, and is red without one for the same reason.

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// What the person's computer in the cloud serves.
const cloudPage = "the page of the workshop"

var computerIdPattern = regexp.MustCompile(`\(([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\)`)

// The person asks for task. The Bot sends an agent of its own with model to computer for it, which works through turns and ends with
// answer. decide runs while that one works. Answers what its model heard.
func (self *bot) WorkOnComputer(computer string, model string, task string, answer string, decide func(), turns ...turn) (heard *modelHeard) {
	self.app.t.Helper()
	talk := newTalk() + "helper"
	name := "builder-" + strings.ToLower(talk[4:10])
	self.Script(
		turn{After: "say", Has: task, Calls: []call{{Name: "agent_launch", Arguments: map[string]any{"name": name, "model": model,
			"where": "enclave:" + computer, "instructions": task + " (" + talk + ")"}}}},
		turn{After: "result", Calls: []call{{Name: "agent_wait", Arguments: map[string]any{"agent": name}}}},
		turn{After: "result", Has: answer, Text: "Done there: " + answer},
	)
	self.app.world.script(self.app.t, talk, plansFirst(turns)...)
	self.Say(task)
	decide()
	self.AwaitReply("Done there: " + answer)
	self.AwaitIdle()
	self.AwaitScriptEnd()
	return self.app.world.heard(self.app.t, talk)
}

// Bridge, the computer's page: the person lets its agents use their provider keys, after a question that says what the computer keeps
// and who could read it, or takes that back.
func (self *App) LetComputerUseKeys(name string, on bool) {
	self.t.Helper()
	if self.ur != nil {
		id := computerIdPattern.FindStringSubmatch(self.Ur("enclave", "show", name))
		if id == nil {
			self.t.Fatalf("ur doesn't show the id of %s", name)
		}
		word, says := "off", []string{"don't use your provider keys"}
		if on {
			word, says = "on", []string{"keeps a copy of your provider keys", "Cathedral", "may use your provider keys"}
		}
		shown := self.UrAnswering(self.signs(), "provider-key", "enclave", id[1], word)
		for _, text := range says {
			if !strings.Contains(shown, text) {
				self.t.Errorf("ur turns the provider keys %s without %q: %s", word, text, shown)
			}
		}
		return
	}
	page, id := self.openComputerCard(name)
	defer page.Close()
	card := page.Await("the switch for provider keys", func(page Snapshot) bool {
		return page.Bool("enclave.provider_keys.can_change") && page.Bool("enclave.provider_keys.is_on") != on
	})
	page.Act("SetEnclaveProviderKeys", id, int64(card.Number("enclave.version")), on)
	if on {
		asked := page.Await("the question", func(page Snapshot) bool { return page.Text("enclave.provider_keys.step_id") == "confirm" })
		if asked.Text("enclave.provider_keys.warning_id") != "cathedral" {
			self.t.Errorf("%s doesn't say who could read the keys: %s", self.Name, asked)
		}
		page.Act("ConfirmEnclaveProviderKeys", id)
	}
	end := page.Await("the switch's end", func(page Snapshot) bool {
		return page.Bool("enclave.provider_keys.is_on") == on || page.Text("enclave.provider_keys.step_id") == "failed"
	})
	if end.Text("enclave.provider_keys.step_id") == "failed" {
		self.t.Fatalf("%s doesn't turn the switch: %s", self.Name, end)
	}
}

func TestJourneyAnAgentInTheCloudWorksAsAtHome(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		defer bar.Close()
		app.CallModelsDirectly()
		secret, host := app.world.providerKey(t, app.Address)
		app.AddOwnKey("work", "https://"+host+"/v1", secret)
		path := strings.ToLower(newTalk()) + "/notes"
		address, key := app.world.gitRepositoryCarried(t, path, "Bring bread."), app.world.ownKey(t, "")
		app.world.gitAllow(t, key.Public, path)
		app.SetUpGit("Dana Example", "dana@journeys.dev", key)
		app.AddRepository(address)

		app.world.computersDo(t, app.NetworkId, computerRuns)
		made := app.ChooseComputer(cloudComputer, false)
		defer made.Close()
		made.Approve()
		app.awaitSold()
		app.awaitComputerRuns(cloudComputer)
		bot := app.NewBot(privateModel)

		// the repository is on the person's list, for their own computers alone so far
		pushed := func() {
			app.Approve("git_repository_use", path)
			app.Approve("git_push", path)
		}
		bot.WorkOnComputer(cloudComputer, privateModelWhole, "Add salt to my notes and push them.", "The salt is at the host.", pushed,
			turn{After: "say", Has: "Add salt", Calls: git("clone", address, "notes")},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Calls: write("notes/README.md", "Bring bread and salt.\n")},
			turn{After: "result", Calls: git("-C", "notes", "commit", "-a", "-m", "Salt too")},
			turn{After: "result", Calls: git("-C", "notes", "push", "origin", "main")},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Calls: []call{{Name: "bash", Arguments: map[string]any{
				"command": "grep -rlsI 'BEGIN OPENSSH PRIVATE' ~ /tmp /run && echo a key is here || uname -n"}}}},
			// the computer's name comes only where no key is
			turn{After: "result", Has: cloudComputerHost, Text: "The salt is at the host."},
		)
		want := []string{"Dana Example <dana@journeys.dev>|Salt too", "Robin <robin@journeys.dev>|The first line"}
		if commits := app.world.gitCommits(t, path); !slices.Equal(commits, want) {
			t.Fatalf("a push from %s's computer left %q at the host, not %q", app.Name, commits, want)
		}
		app.world.requireOwnKeyAlone(t, key)

		label := strings.ToLower(newTalk()[4:12])
		published := func() { app.Approve("publish", label) }
		heard := bot.WorkOnComputer(cloudComputer, privateModelWhole, "Put your page on the internet.", "The page is out.", published,
			turn{After: "say", Has: "on the internet", Calls: []call{{Name: "bash", Arguments: map[string]any{
				"command": "mkdir -p page && printf '" + cloudPage + "' > page/index.html && (setsid python3 -m http.server 8080 --directory page > /dev/null 2>&1 &) && sleep 2"}}}},
			turn{After: "result", Calls: []call{{Name: "tls_publish", Arguments: map[string]any{"host": label, "local_port": 8080, "audience": "public"}}}},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Text: "The page is out."},
		)
		page, pagePattern := "", regexp.MustCompile(`https://`+label+`\.[a-z0-9.-]+[a-z0-9]`)
		for _, ask := range heard.Asks {
			if found := pagePattern.FindString(ask.Text); found != "" {
				page = found
			}
		}
		if page == "" {
			t.Fatalf("the agent isn't told its page's address: %+v", heard.Asks)
		}
		stranger := app.Beside(app.colleague())
		app.Until("showing the computer's page to a stranger", func() bool {
			seen := stranger.visit(page, "none")
			return seen.Status == 200 && seen.Body == cloudPage
		})

		app.LetComputerUseKeys(cloudComputer, true)
		heard = bot.WorkOnComputer(cloudComputer, app.ownKeyModelName(), "Greet me on my own key.", "Hello on your key.", func() {},
			turn{After: "say", Has: "Greet me", Text: "Hello on your key."})
		if len(heard.Asks) == 0 || heard.Asks[0].Key == "" {
			t.Errorf("the agent on the computer didn't use the person's own key: %+v", heard.Asks)
		}
		app.LetComputerUseKeys(cloudComputer, false)

		app.StopComputer(cloudComputer)
		app.Until("closing the page with its computer", func() bool { return stranger.visit(page, "none").Status != 200 })
		app.deleteComputer(cloudComputer, yes)
	})
}
