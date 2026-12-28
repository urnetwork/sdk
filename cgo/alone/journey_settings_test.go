//go:build sidecar_alone

package alone

// journey_settings_test.go -- Account and its Settings (DESIGN-UI.md A1): one setting of each group is changed, and is still
// so after a restart and after a crash, and every row that the app lists opens.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// change sets the setting, after a no where the app asks about it, and holds fails while it isn't so.
func journeySetting(t *testing.T, change func(t *testing.T, app *App), holds func(t *testing.T, app *App)) {
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		change(t, app)
		holds(t, app)
		app.Restart()
		app.AwaitOnline()
		holds(t, app)
		app.Crash()
		app.AwaitOnline()
		holds(t, app)
	})
}

func (self *App) openToRead(name string, args ...any) *View {
	self.t.Helper()
	if name == "Disclosures" && self.Name == "browser" {
		// the page names its language, the other apps have set it
		args = []any{"en"}
	}
	page := self.Open(name, args...)
	retriedAt := time.Time{}
	page.Await(name+" to be read", func(now Snapshot) bool {
		again := "Refresh"
		if name == "AgentInstructions" {
			again = "Retry"
		}
		// "Try again", which the page offers where the first read failed, as right after the app's start
		if now.Text("read.state") == "failed" && now.Bool("read.can_retry") && 5*time.Second <= time.Since(retriedAt) {
			retriedAt = time.Now()
			self.t.Logf("%s couldn't read %s at first, and its person tries again", self.Name, name)
			page.Act(again)
		}
		return isRead(now)
	})
	return page
}

func isRead(page Snapshot) bool {
	return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
}

// A tap on the disclosure's row.
func (self *View) openDisclosure(id string) {
	self.app.t.Helper()
	for {
		page := self.Await("the disclosure "+id, func(page Snapshot) bool {
			return page.Row("rows", "key", "person/"+id) != nil || page.Bool("list.has_older") && page.Text("list.older") != "loading"
		})
		if page.Row("rows", "key", "person/"+id) != nil {
			self.Act("Open", "person/"+id)
			return
		}
		self.Act("LoadOlder")
		self.Await("more of them", func(next Snapshot) bool { return next.Number("version") != page.Number("version") })
	}
}

// The person's own yes to a disclosure, on the page Disclosures or with ur's words.
func (self *App) acknowledge(id string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "Not now: ", answer: "I understand"}}, "disclosures", "ack", id)
		return
	}
	page := self.openToRead("Disclosures")
	defer page.Close()
	page.openDisclosure(id)
	detail := page.Await(id, canAcknowledge)
	if detail.Bool("detail.acknowledge_elsewhere") {
		self.addPageKey()
		self.acknowledgeInSheet(true, "on")
		page.Act("Refresh")
	} else {
		page.Act("Acknowledge", int64(detail.Number("detail.version")))
	}
	page.Await("the person's yes", func(page Snapshot) bool { return page.Text("detail.standing_id") == "acknowledged" })
}

func canAcknowledge(page Snapshot) bool {
	return page.Bool("detail.can_acknowledge") || page.Bool("detail.acknowledge_elsewhere")
}

// ur.io shows among the disclosures how automatic approvals work, and takes the yes to it in the key origin's sheet that turns
// them on.
func (self *App) acknowledgeInSheet(yes bool, outcome string) {
	self.t.Helper()
	if self.Name != "browser" {
		self.t.Fatalf("%s sends its person elsewhere to understand automatic approvals", self.Name)
	}
	if ended, shown := self.decideSheet("approvals_auto", map[string]any{}, yes); ended != outcome {
		self.t.Fatalf("the sheet of automatic approvals ended with %s, not %s: %s", ended, outcome, shown)
	}
}

// Approvals: Automatic approvals. A new person is asked every time: the setting stands at automatic, which counts only once they
// understood its disclosure. Ask, as they press it, stays whatever they accept later. Then they turn it on, off, and on again
// after a no.
func TestJourneyKeepsAutomaticApprovals(t *testing.T) {
	t.Parallel()
	const id = "approvals:auto"
	isAt := func(mode string) func(page Snapshot) bool {
		return func(page Snapshot) bool {
			return page.Text("mode_id") == mode && page.at("review") == nil && page.Text("changing_to_id") == "" && !page.Bool("saving")
		}
	}
	journeySetting(t, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			app.requireUrApprovals("auto", false)
			app.acknowledge(id)
			app.requireUrApprovals("auto", true)
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "approvals", "mode", "ask")
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "approvals", "mode", "auto")
			app.requireUrApprovals("ask", true)
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "approvals", "mode", "auto")
			return
		}
		page := app.openToRead("AutoApprovals")
		defer func() { page.Close() }()
		if app.Name == "browser" {
			app.turnsOnAutomaticApprovals(page)
			return
		}
		page.Await("that a new person is asked every time", func(page Snapshot) bool {
			return isAt("ask")(page) && page.Bool("auto_offered") && page.Bool("can_change")
		})
		// it is explained first, and can't be turned on without the person's word to that
		page.Act("SetMode", "auto")
		explained := page.Await("the review of automatic approvals", func(page Snapshot) bool { return page.at("review") != nil })
		if explained.Bool("review.can_save") {
			t.Fatalf("%s turns automatic approvals on for a person who didn't say that they understood: %s", app.Name, explained)
		}
		page.Act("CancelReview")
		page.Await("that nothing changed", isAt("ask"))
		// they press Ask, which is shown already: what they accept later turns nothing on by itself
		page.Act("SetMode", "ask")
		app.acknowledge(id)
		page.Close()
		page = app.openToRead("AutoApprovals")
		page.Await("that they are asked, though they accepted how automatic approvals work", func(page Snapshot) bool {
			return isAt("ask")(page) && page.Bool("acknowledged")
		})

		ask := func() Snapshot {
			page.Act("SetMode", "auto")
			return page.Await("the review of automatic approvals", func(page Snapshot) bool { return page.Bool("review.can_save") })
		}
		page.Act("Save", int64(ask().Number("review.version")))
		page.Await("automatic approvals", isAt("auto"))
		page.Act("SetMode", "ask")
		page.Await("that the person is asked again", isAt("ask"))
		ask()
		page.Act("CancelReview")
		page.Await("that nothing changed", isAt("ask"))
		page.Act("Save", int64(ask().Number("review.version")))
		page.Await("automatic approvals", isAt("auto"))
	}, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			app.requireUrApprovals("auto", true)
			return
		}
		page := app.openToRead("AutoApprovals")
		defer page.Close()
		page.Await("automatic approvals", isAt("auto"))
	})
}

func (self *App) requireUrApprovals(mode string, acknowledged bool) {
	self.t.Helper()
	shown := self.Ur("approvals")
	if !strings.Contains(shown, "Stored approval preference  "+mode) || strings.Contains(shown, "not acknowledged") == acknowledged {
		self.t.Fatalf("ur's approvals aren't at %s, understood: %v: %s", mode, acknowledged, shown)
	}
}

// ur.io: the page only lays the key origin's sheet, which has the explanation and takes the passkey (AutoApprovals.jsx and
// useAutoSheet.js). The page itself can't turn it on, and turning it off takes no passkey.
func (self *App) turnsOnAutomaticApprovals(page *View) {
	self.t.Helper()
	isAt := func(mode string) func(page Snapshot) bool {
		return func(page Snapshot) bool { return page.Text("mode_id") == mode && !page.Bool("saving") }
	}
	page.Await("that they can be turned on", func(page Snapshot) bool { return page.Bool("auto_offered") && page.Bool("can_change") })
	if outcome, _ := self.decideSheet("approvals_auto", map[string]any{}, true); outcome != "no_key" {
		self.t.Fatalf("the sheet of a browser without a passkey ended with %s", outcome)
	}
	self.AddApprovalKey()
	turn := func(yes bool, outcome string, mode string) {
		self.t.Helper()
		ended, shown := self.decideSheet("approvals_auto", map[string]any{}, yes)
		if ended != outcome {
			self.t.Fatalf("the sheet of automatic approvals ended with %s, not %s: %s", ended, outcome, shown)
		}
		page.Act("Refresh")
		page.Await("the mode "+mode, isAt(mode))
	}
	turn(false, "closed", "ask")
	turn(true, "on", "auto")
	page.Act("SetMode", "ask")
	page.Await("the mode ask", isAt("ask"))
	turn(true, "on", "auto")
}

// Privacy: a disclosure of the group "For you", which is the network's policy and not of any company.
func TestJourneyKeepsADisclosure(t *testing.T) {
	t.Parallel()
	const id = "approvals:auto"
	journeySetting(t, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			if shown, err := app.ur.enter(t.Context(), []typed{{prompt: "Not now: ", answer: "not now"}}, "disclosures", "ack", id); err == nil {
				t.Fatalf("ur took another answer for the person's: %s", shown)
			}
		} else {
			page := app.openToRead("Disclosures")
			page.openDisclosure(id)
			if page.Await(id, canAcknowledge).Bool("detail.acknowledge_elsewhere") {
				app.addPageKey()
				app.acknowledgeInSheet(false, "closed")
			}
			page.Act("CloseDetail")
			page.Close()
		}
		if app.hasAcknowledged(id) {
			t.Fatalf("%s took %s as understood without the person's yes", app.Name, id)
		}
		app.acknowledge(id)
	}, func(t *testing.T, app *App) {
		if !app.hasAcknowledged(id) {
			t.Fatalf("%s lost the person's yes to %s", app.Name, id)
		}
	})
}

func (self *App) hasAcknowledged(id string) bool {
	self.t.Helper()
	if self.ur != nil {
		for _, line := range strings.Split(self.Ur("disclosures"), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), id) {
				return strings.Contains(line, "  acknowledged")
			}
		}
		self.t.Fatalf("ur lists no %s", id)
	}
	page := self.openToRead("Disclosures")
	defer page.Close()
	page.openDisclosure(id)
	detail := page.Await(id, func(page Snapshot) bool { return page.Text("detail.key") != "" })
	return detail.Text("detail.standing_id") == "acknowledged"
}

// Models: where models may run (T49, T62). The person has them stay in Europe, looks at the choice once more, and only Save keeps it.
func TestJourneyKeepsWhereModelsMayRun(t *testing.T) {
	t.Parallel()
	const rule = `{"allow":["EU/EEA"]}`
	journeySetting(t, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			set := func(answer string) string {
				return app.UrAnswering([]typed{{prompt: "[y/N] ", answer: answer}}, "models", "set", "--residency="+rule)
			}
			if set("n"); strings.Contains(app.Ur("models", "settings"), "EU/EEA") {
				t.Fatal("ur changed where models may run on a no")
			}
			set("y")
			return
		}
		app.addPageKey()
		page := app.openToRead("ModelSettings")
		defer page.Close()
		page.Await("where models may run", func(page Snapshot) bool { return page.Bool("can_change") && page.Text("residency.rule") == "anywhere" })
		choose := func() {
			page.Act("SetResidencyRule", "allow")
			page.Await("the places", func(page Snapshot) bool {
				return page.Text("residency.rule") == "allow" && page.has("places", "EU/EEA")
			})
			page.Act("SetResidencyPlace", "EU/EEA", true)
			page.Await("Save", func(page Snapshot) bool {
				return page.Bool("can_save_residency") && page.has("residency.places", "EU/EEA")
			})
		}
		choose()
		page.Act("CancelResidency")
		page.Await("the choice from before", func(page Snapshot) bool {
			return page.Text("residency.rule") == "anywhere" && !page.Bool("residency_changed")
		})
		choose()
		page.Act("SaveResidency")
		page.Await("the choice saved", func(page Snapshot) bool {
			return page.Text("residency_saved.rule") == "allow" && !page.Bool("residency_changed") && page.Text("error_id") == ""
		})
	}, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			if shown := app.Ur("models", "settings"); !strings.Contains(shown, "Residency "+rule) {
				t.Fatalf("ur lost where models may run: %s", shown)
			}
			return
		}
		page := app.openToRead("ModelSettings")
		defer page.Close()
		page.Await("Europe alone", func(page Snapshot) bool {
			places := page.Texts("residency_saved.places")
			return page.Text("residency_saved.rule") == "allow" && len(places) == 1 && places[0] == "EU/EEA"
		})
	})
}

// What ur harness settings says of a setting.
func (self *App) urSetting(name string) string {
	self.t.Helper()
	shown := self.Ur("harness", "settings")
	_, after, found := strings.Cut(shown, name)
	if !found {
		self.t.Fatalf("ur harness settings lacks %q: %s", name, shown)
	}
	value, _, _ := strings.Cut(after, "\n")
	return strings.TrimSpace(value)
}

// Agents: what an agent does while another is at work, and the instructions that all of them read.
func TestJourneyKeepsTheAgentsSettings(t *testing.T) {
	t.Parallel()
	journeySetting(t, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			settings := func(answer string, args ...string) string {
				return app.UrAnswering([]typed{{prompt: "[y/N] ", answer: answer}}, append([]string{"harness", "settings"}, args...)...)
			}
			if shown := settings("n", "--when-busy=queue"); !strings.Contains(shown, "Nothing changed") || app.urSetting("When a session is busy") == "queue" {
				t.Fatalf("ur changed the agents' settings on a no: %s", shown)
			}
			settings("y", "--when-busy=queue", "--deadline-minutes=45", "--digest=wednesday-07:30")
			return
		}
		app.addPageKey()
		page := app.openToRead("AgentSettings")
		defer page.Close()
		was := page.Await("the settings to be the person's to change", func(page Snapshot) bool { return page.Bool("can_change") }).Text("when_busy")
		saved := func(what string, is func(page Snapshot) bool) {
			page.Await(what, func(page Snapshot) bool { return is(page) && !page.Bool("is_saving") && page.Text("error_id") == "" })
		}
		page.Act("SetWhenBusy", "queue")
		saved("queue", func(page Snapshot) bool { return page.Text("when_busy") == "queue" })
		page.Act("Undo")
		saved("the setting from before", func(page Snapshot) bool { return page.Text("when_busy") == was })
		page.Act("SetWhenBusy", "queue")
		saved("queue again", func(page Snapshot) bool { return page.Text("when_busy") == "queue" })
		page.Act("SetDefaultMinutes", int64(45))
		saved("45 minutes", func(page Snapshot) bool { return page.Number("default_minutes") == 45 })
		page.Act("SetDigest", true, 3, 7, 30)
		saved("the digest", func(page Snapshot) bool { return page.Bool("digest_on") })
	}, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			for name, want := range map[string]string{"When a session is busy": "queue", "A run's deadline where it has none": "45 minutes",
				"Weekly digest of what's left open": "Wednesday 07:30"} {
				if shown := app.urSetting(name); shown != want {
					t.Errorf("ur has %q for %q, and its person chose %q", shown, name, want)
				}
			}
			return
		}
		page := app.openToRead("AgentSettings")
		defer page.Close()
		page.Await("the settings that the person made", func(page Snapshot) bool {
			return page.Text("when_busy") == "queue" && page.Number("default_minutes") == 45 && page.Bool("digest_on") &&
				page.Number("digest_day") == 3 && page.Number("digest_hour") == 7 && page.Number("digest_minute") == 30
		})
	})
}

const instructions = "Answer in short sentences and name the file that you changed."

func TestJourneyKeepsTheAgentsInstructions(t *testing.T) {
	t.Parallel()
	journeySetting(t, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			// the person's editor writes the line that they typed
			editor := filepath.Join(app.directory, "editor")
			if err := os.WriteFile(editor, []byte("#!/bin/sh\nprintf '%s' '"+instructions+"' > \"$1\"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			app.ur.environment = append(app.ur.environment, "EDITOR="+editor)
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "harness", "instructions", "edit")
			if shown := app.UrAnswering(nil, "harness", "instructions", "show"); strings.Contains(shown, instructions) {
				t.Fatalf("ur kept the instructions on a no: %s", shown)
			}
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "harness", "instructions", "edit")
			return
		}
		app.addPageKey()
		page := app.openToRead("AgentInstructions")
		defer page.Close()
		page.Act("SetDraft", instructions)
		page.Await("Save", func(page Snapshot) bool { return page.Bool("instructions.can_save") })
		page.Act("DiscardDraft")
		page.Await("no draft", func(page Snapshot) bool { return !page.Bool("instructions.has_draft") })
		page.Act("SetDraft", instructions)
		draft := page.Await("Save", func(page Snapshot) bool { return page.Bool("instructions.can_save") })
		page.Act("Save", draft.Text("instructions.revision"))
		page.Await("the instructions", func(page Snapshot) bool {
			return page.Text("instructions.text") == instructions && !page.Bool("is_saving")
		})
	}, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			if shown := app.UrAnswering(nil, "harness", "instructions", "show"); !strings.Contains(shown, instructions) {
				t.Fatalf("ur lost the instructions: %s", shown)
			}
			return
		}
		page := app.openToRead("AgentInstructions")
		defer page.Close()
		page.Await("the instructions", func(page Snapshot) bool { return page.Text("instructions.text") == instructions })
	})
}

// Agents: Memory, turned off.
func TestJourneyKeepsMemoryOff(t *testing.T) {
	t.Parallel()
	journeySetting(t, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "memory", "on")
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "memory", "off")
			if shown := app.Ur("memory", "ls"); strings.Contains(shown, "memory is off") {
				t.Fatalf("ur turned the memory off on a no: %s", shown)
			}
			app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "memory", "off")
			return
		}
		app.addPageKey()
		page := app.openToRead("Memory")
		defer page.Close()
		page.Act("SetEnabled", true)
		page.Await("the memory", func(page Snapshot) bool { return page.Bool("enabled") && page.Text("act") == "" })
		page.Act("SetEnabled", false)
		page.Await("no memory", func(page Snapshot) bool { return !page.Bool("enabled") && page.Text("act") == "" })
	}, func(t *testing.T, app *App) {
		if app.Name == "ur" {
			if shown := app.Ur("memory", "ls"); !strings.Contains(shown, "memory is off") {
				t.Fatalf("ur turned the memory on by itself: %s", shown)
			}
			return
		}
		page := app.openToRead("Memory")
		defer page.Close()
		page.Await("no memory", func(page Snapshot) bool { return !page.Bool("enabled") })
	})
}

// Devices and services: Recovery code. The one change of the group that a single device can make: a new code, which the old
// one gives way to, and a no before it that leaves the code as it is.
func TestJourneyMakesANewRecoveryCode(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		first := app.SetUp()
		var second []string
		if app.Name == "ur" {
			if shown, _ := app.ur.enter(t.Context(), []typed{{prompt: "rotate the recovery code?", answer: "n"}}, "keychain", "recovery-rotate"); strings.Contains(shown, "keep it apart from this device") {
				t.Fatal("ur made a new code on a no")
			}
			second = app.ur.setUp(t, app.NetworkId)
		} else {
			page := app.Open("SetUp")
			page.Await("the code that is on", func(page Snapshot) bool { return page.Text("code_id") == "on" })
			page.Act("CreateCode")
			page.Await("the words", func(page Snapshot) bool { return page.Text("state_id") == "words" })
			page.Read("Words", &second)
			page.Act("WroteDown")
			page.Await("the end", func(page Snapshot) bool { return page.Text("state_id") == "done" && page.Text("code_id") == "on" })
			page.Close()
		}
		if len(second) != 12 || strings.Join(first, " ") == strings.Join(second, " ") {
			t.Fatalf("%s makes no new code: %d words", app.Name, len(second))
		}
		app.Restart()
		app.AwaitOnline()
		app.requireNowhere(first)
		app.requireNowhere(second)
	})
}

// The pages behind the rows of A1. A row that isn't here has none that this harness can open, and fails.
var settingsPages = map[string]string{"pending_approvals": "Approvals", "automatic_approvals": "AutoApprovals", "lasting_approvals": "StandingApprovals",
	"model_providers": "ModelProviders", "privacy": "Privacy", "disclosures": "Disclosures", "other_devices": "OtherDevices", "recovery_code": "SetUp",
	"connected_services": "Connections", "calendars": "Calendars", "agents": "AgentSettings", "assistants": "Assistants", "models": "ModelSettings", "memory": "Memory", "default_mentor": "Mentor"}

// The rows that a phone's app alone has: a computer's runs on and tells its person itself, and ur.io while its page is open.
var phoneSettingsPages = map[string]string{"notices": "NoticeSettings"}

// Recovery code is no reading command of ur's: TestJourneyMakesANewRecoveryCode has it.
var settingsCommands = map[string][]string{"pending_approvals": {"approve"}, "automatic_approvals": {"approvals"}, "lasting_approvals": {"approvals", "lasting"},
	"model_providers": {"models"}, "privacy": {"redactions"}, "disclosures": {"disclosures"}, "other_devices": {"devices"},
	"connected_services": {"connections", "ls"}, "calendars": {"calendar", "link", "ls"}, "agents": {"harness", "instructions", "show"}, "assistants": {"assistants"}, "models": {"models"}, "memory": {"memory", "ls"},
	"default_mentor": {"models", "settings"}}

var accountPages = map[string]string{"compute_balance": "ComputeSpend", "team": "Team", "bridge": "Bridge", "connected_apps": "ConnectedApps", "plans": "PersonalPlans",
	"storage": "Storage"}

func TestJourneyOpensEverySetting(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		if app.Name == "ur" {
			for row, command := range settingsCommands {
				if shown, err := app.ur.enter(t.Context(), nil, command...); err != nil {
					t.Errorf("ur doesn't open %s with ur %s: %v: %s", row, strings.Join(command, " "), err, shown)
				}
			}
			return
		}
		pages := map[string]string{}
		for row, page := range settingsPages {
			pages[row] = page
		}
		if app.wakePlatform() != "" {
			for row, page := range phoneSettingsPages {
				pages[row] = page
			}
		}
		rows := []string{}
		if app.Name == "browser" {
			// ur.io lists the rows itself (app/settings), the same that the other apps have
			for row := range pages {
				rows = append(rows, row)
			}
		} else {
			shell := app.await("the rows of Settings", &request{Op: "read", On: "shell"}, func(shell Snapshot) bool { return 0 < len(shell.List("settings_rows")) })
			groups := map[string]bool{"approvals": true, "privacy": true, "devices": true, "agents": true}
			for _, row := range shell.List("settings_rows") {
				// an app leaves out a row it has no page for
				if groups[row.Text("group_id")] && (app.wakePlatform() != "" || phoneSettingsPages[row.Text("id")] == "") {
					rows = append(rows, row.Text("id"))
					if !row.Bool("enabled") {
						t.Errorf("%s has %s closed: %s", app.Name, row.Text("id"), row.Text("reason_id"))
					}
				}
			}
			if len(rows) != len(pages) {
				t.Errorf("%s lists %v", app.Name, rows)
			}
		}
		app.openRows(rows, pages)
	})
}

// A1's own list, above Settings.
func TestJourneyOpensEveryAccountRow(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		if app.Name == "ur" {
			for _, command := range [][]string{{"account"}, {"bridge"}, {"plan", "ls"}, {"storage", "status"}} {
				if shown, err := app.ur.enter(t.Context(), nil, command...); err != nil {
					t.Errorf("ur doesn't open ur %s: %v: %s", strings.Join(command, " "), err, shown)
				}
			}
			// this network keeps its own storage, so the server shows its money to the person who signs in for it
			for _, command := range [][]string{{"compute", "spend"}, {"compute", "charges"}, {"compute", "statement", "--month=" + time.Now().UTC().Format("2006-01")}} {
				if shown, err := app.urTryReadingSpend(command...); err != nil {
					t.Errorf("ur doesn't open ur %s: %v: %s", strings.Join(command, " "), err, shown)
				}
			}
			// a sign-in on our site for the one command, and this person has no Team
			if shown, _ := app.UrTrySigningIn(nil, "admin", "team"); !strings.Contains(shown, "this network is no team") && !strings.Contains(shown, "Team") {
				t.Errorf("ur admin team says nothing of a Team: %s", shown)
			}
			return
		}
		rows := []string{}
		list := app.Open("SidecarAccountRows", app.Name)
		for _, row := range list.Await("Account's rows", func(list Snapshot) bool { return 6 <= len(list.List("rows")) }).List("rows") {
			// Account and Leaderboard are the apps' own screens
			if accountPages[row.Text("id")] != "" {
				rows = append(rows, row.Text("id"))
			}
		}
		list.Close()
		if len(rows) != len(accountPages) {
			t.Errorf("%s lists %v", app.Name, rows)
		}
		app.openRows(rows, accountPages)
	})
}

func (self *App) openRows(rows []string, pages map[string]string) {
	self.t.Helper()
	for _, row := range rows {
		switch name := pages[row]; name {
		case "":
			self.t.Errorf("%s lists %s, which opens no page here", self.Name, row)
		case "Privacy":
			page := self.Open(name)
			page.Await(name, func(page Snapshot) bool {
				return !page.Bool("Loading") && !page.Bool("ListUnavailable") && !page.Bool("SavedUnavailable")
			})
			page.Close()
		case "ComputeSpend":
			// ur.io has a page for what was spent and added; in the apps it is Bot's Compute
			if self.Name == "browser" {
				self.openToRead(name).Close()
				continue
			}
			page := self.OpenSpend()
			page.Await(name, func(page Snapshot) bool {
				return slices.Contains([]string{"content", "empty"}, page.Text("spend_read.state")) && slices.Contains([]string{"content", "empty"}, page.Text("credit_read.state"))
			})
			page.Close()
		case "SetUp":
			page := self.Open(name)
			page.Await(name, func(page Snapshot) bool { return page.Text("code_id") == "on" })
			page.Close()
		case "NoticeSettings":
			page := self.Open(name)
			page.Await(name, func(page Snapshot) bool { return len(page.List("rows")) == 4 })
			page.Close()
		default:
			self.openToRead(name).Close()
		}
	}
}
