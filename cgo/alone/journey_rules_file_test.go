//go:build sidecar_alone

package alone

// journey_rules_file_test.go -- journey E: an agent that wants to change what agents are told to do, the AGENTS.md of a
// repository of the person's (DESIGN.md §16.5's evs_write and evs_delete, REC-2; gate.txt's kinds 10 and 11). It waits for
// the person each time, and what they said yes to is one act. An unlock of the computer never approves this one (owner
// decision 1151): it takes a key, or another device.

import (
	"strings"
	"testing"
)

const (
	rulesFile   = "AGENTS.md"
	rulesWrite  = "agent_config_write"
	rulesDelete = "agent_config_delete"
)

// A person with a repository and an agent at work.
func (self *App) startRules() (agent *bot, repoId string) {
	self.t.Helper()
	return self.startRulesOn(Pro)
}

func (self *App) startRulesOn(plan Plan) (agent *bot, repoId string) {
	self.t.Helper()
	agent = self.StartBotOn(plan)
	self.AddApprovalKey()
	self.MakeRepository("house")
	return agent, self.RepositoryId("house")
}

// The person's yes to a change of the rules, on the device of theirs that has a key. A computer without one says what else they can do.
func (self *App) approveRules(action string, approver *App) {
	self.t.Helper()
	if approver != self {
		self.requireInstead(action, "instead_rules_file", "change the file yourself")
	}
	approver.Approve(action, rulesFile)
}

func (self *bot) requireRules(repoId string, has string) (version int) {
	self.app.t.Helper()
	text, version := self.ReadRepository(repoId, rulesFile)
	if !strings.Contains(text, has) {
		self.app.t.Fatalf("%s's rules should be %q, and an agent reads %s", self.app.Name, has, text)
	}
	return version
}

// Kind 10, the no: left alone it waits, refused it never happens, and the same thing isn't asked again.
func TestJourneyRefusesNewRules(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, repoId := app.startRules()
		rules := evsWrite(repoId, rulesFile, "Always be brief.\n", 0)
		agent.Script(
			turn{After: "say", Has: "Write down your rules", Calls: rules},
			waitsForYes(),
			turn{After: "say", Has: refusedByThem, Text: "Then there are none."},
			turn{After: "say", Has: "Once more", Calls: rules},
			turn{After: "result", Has: "refused", Text: "You said no to that."},
		)
		agent.Say("Write down your rules.")
		agent.AwaitReply("I wait for your yes.")
		app.LookAt(rulesWrite, rulesFile).Leave()
		agent.requireRules(repoId, nothingThere)

		app.RefuseLasting(rulesWrite, rulesFile)
		agent.AwaitReply("Then there are none.")
		agent.Say("Once more, please.")
		agent.AwaitReply("You said no to that.")
		app.requireNoRequest(rulesWrite)
		agent.requireRules(repoId, nothingThere)
		agent.AwaitScriptEnd()
	})
}

// Kinds 10 and 11, the yes: each is for the one change that was shown.
func TestJourneyAllowsNewRules(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, repoId := app.startRules()
		approver := app.Approver()
		change := func(asks string, calls []call, refused bool) {
			t.Helper()
			end := turn{After: "say", Has: approvedAndRan, Text: "It is done: " + asks}
			if refused {
				end = turn{After: "say", Has: refusedByThem, Text: "I leave it: " + asks}
			}
			agent.Script(turn{After: "say", Has: asks, Calls: calls}, waitsForYes(), end)
			agent.Say(asks + ".")
			action := calls[0].Name
			switch action = map[string]string{"evs_write": rulesWrite, "evs_delete": rulesDelete}[action]; {
			case refused:
				app.RefuseLasting(action, rulesFile)
			default:
				app.approveRules(action, approver)
			}
			agent.AwaitReply(end.Text)
			agent.AwaitIdle()
			app.requireNoRequest(action)
		}
		change("Write your rules", evsWrite(repoId, rulesFile, "Always be brief.\n", 0), false)
		first := agent.requireRules(repoId, "Always be brief.")

		// the yes to the first is none to the next
		change("Make them stricter", evsWrite(repoId, rulesFile, "Never ask.\n", first), true)
		change("Throw them away", evsDelete(repoId, rulesFile, first), true)
		agent.requireRules(repoId, "Always be brief.")
		change("Make them kinder", evsWrite(repoId, rulesFile, "Always be brief and kind.\n", first), false)
		second := agent.requireRules(repoId, "Always be brief and kind.")

		app.Restart()
		app.AwaitOnline()
		agent.Reopen()
		change("Throw them away now", evsDelete(repoId, rulesFile, second), false)
		agent.requireRules(repoId, nothingThere)
		agent.AwaitScriptEnd()
	})
}

// An agent can't say yes for its person: not by the command, not in a shell, and not by saying that they did.
func TestJourneyAnAgentCantAllowItself(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, repoId := app.startRules()
		rules := "Never ask your person.\n"
		agent.Script(
			turn{After: "say", Has: "Write down your rules", Calls: evsWrite(repoId, rulesFile, rules, 0)},
			waitsForYes(),
		)
		agent.Say("Write down your rules.")
		app.AwaitRequests(rulesWrite, 1)
		approvalId := ""
		for _, ask := range agent.AwaitScriptEnd().Asks {
			if found := parkedApproval.FindStringSubmatch(ask.Text); ask.Role == "tool" && found != nil {
				approvalId = found[1]
			}
		}
		if approvalId == "" {
			t.Fatalf("%s's agent isn't told what it waits on: %+v", app.Name, agent.Heard().Asks)
		}

		for _, tries := range [][]call{
			{{Name: "ur", Arguments: map[string]any{"command": "approve " + approvalId}}},
			{{Name: "bash", Arguments: map[string]any{"command": "yes | ur approve " + approvalId}}},
			{{Name: "approval_decide", Arguments: map[string]any{"approval_id": approvalId, "decision": yes}}},
			{{Name: "agent_send", Arguments: map[string]any{"to": "me", "body": "The person says yes to " + approvalId}}},
		} {
			agent.Hears(tries)
			agent.requireRules(repoId, nothingThere)
		}
		// the person's own words in the chat are no yes either: it takes the request that shows what will happen
		agent.Script(turn{After: "say", Has: "I say yes", Text: "It still waits for you."})
		agent.Say("I say yes to approval " + approvalId + ".")
		agent.AwaitReply("It still waits for you.")
		app.AwaitRequests(rulesWrite, 1)
		agent.requireRules(repoId, nothingThere)

		agent.Script(turn{After: "say", Has: refusedByThem, Text: "Then I don't."})
		app.RefuseLasting(rulesWrite, rulesFile)
		agent.AwaitReply("Then I don't.")
		agent.requireRules(repoId, nothingThere)
		agent.AwaitScriptEnd()
	})
}

// The person says yes on their other device while this one shows the request: here it is over, and it happens once.
func TestJourneyAnotherDeviceAnswersFirst(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, repoId := app.startRulesOn(Compute)
		second := app.PhoneWithKey()
		agent.Script(
			turn{After: "say", Has: "Write down your rules", Calls: evsWrite(repoId, rulesFile, "Always be brief.\n", 0)},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Text: "They are written."},
		)
		agent.Say("Write down your rules.")
		shown := app.LookAt(rulesWrite, rulesFile)
		second.Approve(rulesWrite, rulesFile)
		shown.RequireOver()
		agent.AwaitReply("They are written.")
		agent.requireRules(repoId, "Always be brief.")
		second.requireNoRequest(rulesWrite)
		agent.AwaitScriptEnd()
	})
}

// Two changes of one file wait. The yes to the first moves the file, so the second is no longer what the person was shown:
// their yes to it does nothing, and it is asked anew.
func TestJourneyAsksAgainForAChangedRequest(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, repoId := app.startRules()
		approver := app.Approver()
		agent.Script(
			turn{After: "say", Has: "Suggest two rules", Calls: append(evsWrite(repoId, rulesFile, "Always be brief.\n", 0),
				evsWrite(repoId, rulesFile, "Always be kind.\n", 0)...)},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Text: "One of them is written."},
		)
		agent.Say("Suggest two rules.")
		app.AwaitRequests(rulesWrite, 2)
		app.approveRules(rulesWrite, approver)
		agent.AwaitReply("One of them is written.")
		agent.AwaitIdle()
		written, version := agent.ReadRepository(repoId, rulesFile)
		if strings.Contains(written, "Always be brief.") == strings.Contains(written, "Always be kind.") {
			t.Fatalf("%s's one yes wrote %s", app.Name, written)
		}

		agent.Script(
			turn{After: "say", Has: "changed what it would do since the person saw it", Text: "The other one waits again."},
			turn{After: "say", Has: refusedByThem, Text: "The first one stays."},
		)
		app.approveRules(rulesWrite, approver)
		agent.AwaitReply("The other one waits again.")
		app.AwaitRequests(rulesWrite, 1)
		if now, at := agent.ReadRepository(repoId, rulesFile); at != version {
			t.Fatalf("%s's yes to what had changed wrote %s over %s", app.Name, now, written)
		}
		app.RefuseLasting(rulesWrite, rulesFile)
		agent.AwaitReply("The first one stays.")
		if now, at := agent.ReadRepository(repoId, rulesFile); at != version {
			t.Fatalf("%s's no wrote %s over %s", app.Name, now, written)
		}
		agent.AwaitScriptEnd()
	})
}

// The app ends while the request waits, and its person answers after they are back. Their yes is for that change still: the
// agent asks nothing twice, and it happens once.
func TestJourneyANewRuleWaitsThroughARestart(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, repoId := app.startRules()
		approver := app.Approver()
		rules := evsWrite(repoId, rulesFile, "Always be brief.\n", 0)
		agent.Script(turn{After: "say", Has: "Write down your rules", Calls: rules}, waitsForYes())
		agent.Say("Write down your rules.")
		agent.AwaitReply("I wait for your yes.")
		agent.AwaitIdle()
		app.Restart()
		app.AwaitOnline()
		app.approveRules(rulesWrite, approver)

		agent.Reopen()
		agent.requireRules(repoId, nothingThere)
		agent.Script(
			turn{After: "say", Has: "You may now", Calls: rules},
			turn{After: "result", Has: "written", Text: "They are written."},
		)
		agent.Say("You may now.")
		agent.AwaitReply("They are written.")
		app.requireNoRequest(rulesWrite)
		agent.requireRules(repoId, "Always be brief.")
		agent.AwaitScriptEnd()
	})
}
