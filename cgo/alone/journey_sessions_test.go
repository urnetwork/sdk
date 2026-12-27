//go:build sidecar_alone

package alone

// journey_sessions_test.go -- a harness has sessions, and a session has one or more agents (DESIGN-UI.md D2, T5, BR1;
// INTEGRATION.md BOT-2, BOT-3): each harness is one row that says how many sessions it has, and a helper counts with the
// session that it works in.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Two sessions are open on the person's computer, one of them with a helper. Every count of this app says two, then one once
// the other session has ended. A session of this app's own counts once too, with its helper.
func TestJourneyCountsTheSessionsOfAHarness(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AwaitOnline()
		app.world.credit(t, app.NetworkId, 5*usd)
		app.AcceptTiers()
		computer := app.Beside("ur")
		computer.SignIn(app)
		app.LetIn(computer, computer.AwaitWaiting())
		computer.AwaitOnline()

		leads := computer.NewBot(privateModel)
		computer.registerHarnessKey()
		helper, _ := leads.LaunchHelper()
		alone := computer.NewBot(privateModel)
		alone.Script(turn{After: "say", Text: "It stays dry."})
		alone.Say("Does it rain?")
		alone.AwaitReply("It stays dry.")
		alone.AwaitIdle()

		app.awaitSessions(computer, helper, map[string]int{leads.name: 2, alone.name: 1})
		if app.ur == nil {
			list := app.Open("Sessions")
			defer list.Close()
			list.Await("both sessions, and no helper among them", func(page Snapshot) bool {
				rows := page.List("rows")
				return len(rows) == 2 && !slices.ContainsFunc(rows, func(row Snapshot) bool { return strings.Contains(row.Text("label"), helper) })
			})
		}

		ended := computer.OpenFeed()
		defer ended.Close()
		ended.End(alone.name)
		app.awaitSessions(computer, helper, map[string]int{leads.name: 2})

		if app.ur != nil {
			return
		}
		own := app.NewBot(privateModel)
		own.LaunchHelper()
		page := app.Open("Harnesses")
		defer page.Close()
		page.Await("one session on this device", func(page Snapshot) bool { return page.Number("here.agent_count") == 1 })
		app.awaitActiveSessions(2, 4)
	})
}

// Waits until the harness on computer is one row with these sessions, by their names and how many agents each has, wherever
// this app counts them. No other session is open. helper is of one of them, so it has no row among them.
func (self *App) awaitSessions(computer *App, helper string, sessions map[string]int) {
	self.t.Helper()
	what := fmt.Sprintf("the sessions %v", sessions)
	if self.ur != nil {
		plural := map[bool]string{true: "", false: "s"}
		self.awaitUr(what, func() bool {
			shown, err := self.ur.enter(self.t.Context(), nil, "harness", "ls", "--device="+computer.sidecarId(), "--live")
			if err != nil || strings.Contains(shown, helper) || !strings.Contains(shown, fmt.Sprintf("  %d session%s\n", len(sessions), plural[len(sessions) == 1])) {
				return false
			}
			lines := strings.Split(shown, "\n")
			for name, agentCount := range sessions {
				agents := fmt.Sprintf("  %d agent%s  ", agentCount, plural[agentCount == 1])
				if !slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, name) && strings.Contains(line, agents) }) {
					return false
				}
			}
			return true
		})
		return
	}
	harnesses := self.Open("Harnesses")
	defer harnesses.Close()
	harnesses.Await(what, func(page Snapshot) bool {
		devices := slices.DeleteFunc(page.List("rows"), func(row Snapshot) bool { return row.Text("kind") != "device" })
		if len(devices) != 1 {
			return false
		}
		agentCount := map[string]int{}
		for _, row := range devices[0].List("agents") {
			agentCount[row.Text("name")] = int(row.Number("agent_count"))
		}
		return fmt.Sprint(agentCount) == fmt.Sprint(sessions)
	})

	bridge := self.openBridge()
	defer bridge.Close()
	device := bridge.Await("the computer", func(page Snapshot) bool { return page.Row("device_rows", "whose_id", "own") != nil })
	bridge.Act("OpenDevice", device.Row("device_rows", "whose_id", "own").Text("key"))
	bridge.Await(what+" in one row of its harness", func(page Snapshot) bool {
		rows := page.List("harnesses")
		return len(rows) == 1 && int(rows[0].Number("agent_count")) == len(sessions)
	})

	agentCount := 0
	for _, count := range sessions {
		agentCount += count
	}
	self.awaitActiveSessions(len(sessions), agentCount)
}

// Waits until the feed and the Bot's head say how many sessions are open on all of the person's devices, and the feed's strip
// has every agent of them.
func (self *App) awaitActiveSessions(sessionCount int, agentCount int) {
	self.t.Helper()
	feed := self.Open("AgentsFeed")
	defer feed.Close()
	feed.Await(fmt.Sprintf("%d active sessions", sessionCount), func(page Snapshot) bool {
		return int(page.Number("active_count")) == sessionCount && len(page.List("agents")) == agentCount
	})
	bot := self.openBotScreen()
	defer bot.Close()
	bot.Await(fmt.Sprintf("%d active sessions", sessionCount), func(page Snapshot) bool {
		return page.Bool("has_agent_count") && int(page.Number("agent_count")) == sessionCount
	})
}
