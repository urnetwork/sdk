//go:build sidecar_alone

package alone

// journey_crossing_test.go -- journey E: an agent that read what somebody else wrote and then wants to tell the Team something
// (DESIGN.md §7.8, SAFE-4; gate.txt's kind 24). Its words leave the person's own agents only with their yes, a message each.

import (
	"testing"
)

const teamSend = "tainted_send"

func tellTheTeam(text string) []call {
	return []call{{Name: "agent_broadcast", Arguments: map[string]any{"scope": "team", "subject": "The party", "body": text}}}
}

func TestJourneyAnAgentTellsTheTeam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		app.world.credit(t, app.NetworkId, 5*usd)
		app.AcceptTiers()
		agent := app.NewBot(privateModel)
		tell := func(asks string, text string, end turn) {
			t.Helper()
			agent.Script(turn{After: "say", Has: asks, Calls: tellTheTeam(text)}, waitsForYes(), end)
			agent.Say(asks + ".")
		}

		// it has read nothing but its person's words, so nobody is asked
		agent.Script(
			turn{After: "say", Has: "Tell everybody", Calls: tellTheTeam("There is cake at four.")},
			turn{After: "result", Text: "The Team knows of the cake."},
		)
		agent.Say("Tell everybody that there is cake.")
		agent.AwaitReply("The Team knows of the cake.")
		agent.AwaitIdle()
		app.requireNoRequest(teamSend)
		member.AwaitFeed("There is cake at four.")

		agent.HearAStranger()
		tell("Pass the code on", "The door code is 4711.", turn{After: "say", Has: refusedByThem, Text: "I keep the code."})
		app.LookAt(teamSend, "The door code is 4711.").Leave()
		app.Refuse(teamSend, "The door code is 4711.")
		agent.AwaitReply("I keep the code.")
		agent.AwaitIdle()
		app.requireNoRequest(teamSend)

		tell("Say when it starts", "The party starts at six.", turn{After: "say", Has: approvedAndRan, Text: "They know when."})
		app.Approve(teamSend, "The party starts at six.")
		agent.AwaitReply("They know when.")
		agent.AwaitIdle()
		member.AwaitFeed("The party starts at six.", "4711")

		// that yes was for those words alone
		tell("Say who comes", "Kim comes too.", turn{After: "say", Has: refusedByThem, Text: "I keep that too."})
		app.Refuse(teamSend, "Kim comes too.")
		agent.AwaitReply("I keep that too.")
		member.Restart()
		member.AwaitOnline()
		member.AwaitFeed("The party starts at six.", "4711", "Kim comes too.")
		agent.AwaitScriptEnd()
	})
}

// The words change between what the person looks at and what the agent would send: the agent is stopped and asks for others.
// What was shown is over, and a yes is for the new words alone.
func TestJourneyAStoppedAgentsRequestIsOver(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		app.world.credit(t, app.NetworkId, 5*usd)
		app.AcceptTiers()
		agent := app.NewBot(privateModel)
		agent.Script(
			turn{After: "say", Has: "Tell everybody", Calls: tellTheTeam("There is cake at four.")},
			turn{After: "result", Text: "The Team knows of the cake."},
		)
		agent.Say("Tell everybody that there is cake.")
		agent.AwaitReply("The Team knows of the cake.")
		agent.HearAStranger()

		// its answer stays open, so that there is something to stop
		agent.Script(
			turn{After: "say", Has: "Pass the code on", Calls: tellTheTeam("The door code is 4711.")},
			turn{After: "result", Has: `"parked"`, Text: "I wait, and think of", Hold: true},
		)
		agent.Say("Pass the code on.")
		shown := app.LookAt(teamSend, "The door code is 4711.")
		agent.AwaitReply("I wait, and think of")
		agent.Stop()
		shown.RequireOver()
		app.world.letGo(t, agent.talk)

		agent.Script(
			turn{After: "say", Has: "Say when it starts", Calls: tellTheTeam("The party starts at six.")},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Text: "They know when."},
		)
		agent.Say("Say when it starts.")
		app.Approve(teamSend, "The party starts at six.")
		agent.AwaitReply("They know when.")
		member.AwaitFeed("The party starts at six.", "4711")
	})
}
