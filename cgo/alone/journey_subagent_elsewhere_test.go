//go:build sidecar_alone

package alone

// journey_subagent_elsewhere_test.go -- the agent in the person's own harness starts work on another device of theirs (DESIGN-MCP.md
// 51.11: harness_run with on), and the person says yes to it from this app.

import (
	"strings"
	"testing"
	"time"
)

// Claude Code on the person's computer asks for a run on another of their computers. Nothing reaches the other one before the
// person's yes, which names the task. After it the same call starts the run, whose answer comes back to Claude Code.
func TestJourneyAnAgentStartsWorkOnAnotherDevice(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AwaitOnline()
		app.world.credit(t, app.NetworkId, 5*usd)
		app.AcceptTiers()
		app.world.openWeb(t)
		computer, tool := app.computerWithUr()
		other := app.Beside("ur")
		other.SignIn(app)
		app.LetIn(other, other.AwaitWaiting())
		other.AwaitOnline()
		// one of them starts agents on the other with a key of its own, which its person has stand in the network
		computer.registerHarnessKey()
		other.registerHarnessKey()

		talk, answer := newTalk(), "The tests pass on that computer."
		app.world.script(t, talk, turn{After: "say", Text: answer})
		claude := app.OpenClaude(tool, "garden")
		claude.Say("Have the tests run on my other computer.")
		task := "Run the tests (" + talk + ")"
		run := map[string]any{"harness": "ur", "model": privateModelWhole, "on": other.sidecarId(), "task": task}
		if asked := claude.Call("harness_run", run); asked.Text("outcome") != "approval_pending" {
			t.Fatalf("a run on another device asks nobody: %v", asked)
		}
		if heard := app.world.heard(t, talk); len(heard.Asks) != 0 {
			t.Fatalf("the other device works before anybody said yes: %+v", heard.Asks)
		}
		app.Approve("tainted_send", "Run the tests")

		started := claude.Call("harness_run", run)
		if started.Text("outcome") != "started" || started.Text("run") == "" {
			t.Fatalf("the approved run doesn't start: %v", started)
		}
		for end := time.Now().Add(waitTimeout); ; {
			waited := claude.Call("harness_run_wait", map[string]any{"run": started.Text("run"), "timeout_ms": 5000})
			if waited.Text("state") == "done" {
				if !strings.Contains(waited.Text("result"), answer) {
					t.Fatalf("the run on the other device ended with %v", waited)
				}
				break
			}
			if !time.Now().Before(end) {
				t.Fatalf("the run on the other device doesn't end: %v", waited)
			}
		}
		claude.Close()
	})
}
