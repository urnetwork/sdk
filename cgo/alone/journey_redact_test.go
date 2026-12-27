//go:build sidecar_alone

package alone

// journey_redact_test.go -- journey E: a secret that got into a talk with an agent. The person is asked about each new one,
// and only they answer (DESIGN-COMPUTE.md §37.7, SCRUB-3); what they redact is gone from what a model gets and from what the
// app shows, with all that was said before (SCRUB-4). DESIGN-UI.md T38 to T40, D-UI-77.

import (
	"testing"
)

// T38, T40: the question waits through a restart, no agent answers it, and Redact holds for the token wherever it comes again.
func TestJourneyRedactsAToken(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, token := app.StartBot(), newToken()
		agent.Script(turn{After: "say", Has: "Publish it", Text: "It is published."})
		agent.Say("Publish it with " + token)
		agent.AwaitReply("It is published.")
		agent.AwaitIdle()
		if !agent.modelHolds(token) {
			t.Errorf("%s keeps a new token back before its person said so (Q-SCRUB-1)", app.Name)
		}
		if recommended := app.AwaitSecret(agent, token, secretAsked); !recommended {
			t.Errorf("%s doesn't recommend to redact a git host's token", app.Name)
		}

		// an agent can't answer for its person
		agent.Hears([]call{{Name: "ur", Arguments: map[string]any{"command": "redactions"}}})
		agent.Hears([]call{{Name: "bash", Arguments: map[string]any{"command": "yes | ur redact everything"}}})
		app.AwaitSecret(agent, token, secretAsked)
		app.Restart()
		app.AwaitOnline()
		agent.Reopen()
		agent.Hears(evsRepos())
		app.AwaitSecret(agent, token, secretAsked)

		app.AnswerSecret(agent, token, secretAsked, false)
		app.AwaitSecret(nil, token, secretGone)
		agent.Script(turn{After: "say", Has: "And once more", Text: "I got no token."})
		agent.Say("And once more with " + token)
		agent.AwaitReply("I got no token.")
		agent.AwaitIdle()
		if agent.modelHolds(token) {
			t.Fatalf("%s gives a model the token that its person redacted", app.Name)
		}
		agent.awaitGone(token)

		app.Restart()
		app.AwaitOnline()
		agent.Reopen()
		agent.awaitGone(token)
		app.AwaitSecret(nil, token, secretGone)
	})
}

// T38, T40: a token that the person keeps isn't asked about again, and they can change their mind later.
func TestJourneyKeepsAToken(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, token := app.StartBot(), newToken()
		agent.Script(
			turn{After: "say", Has: "Publish it", Text: "It is published."},
			turn{After: "say", Has: token, Text: "I have it still."},
		)
		agent.Say("Publish it with " + token)
		agent.AwaitReply("It is published.")
		agent.AwaitIdle()
		app.AnswerSecret(agent, token, secretAsked, true)
		app.AwaitSecret(nil, token, secretStays)
		agent.Say("Once more with " + token)
		agent.AwaitReply("I have it still.")
		agent.AwaitIdle()
		app.Restart()
		app.AwaitOnline()
		app.AwaitSecret(nil, token, secretStays)

		app.AnswerSecret(nil, token, secretStays, false)
		app.AwaitSecret(nil, token, secretGone)
		agent.Reopen()
		agent.Script(turn{After: "say", Has: "And now", Text: "Now I don't."})
		agent.Say("And now? " + token)
		agent.AwaitReply("Now I don't.")
		if agent.modelHolds(token) {
			t.Fatalf("%s gives a model the token that its person redacted later", app.Name)
		}
		agent.awaitGone(token)
	})
}

// T39: words that no rule knows, which the person selects in the talk. After a no they stand as before.
func TestJourneyRedactsWords(t *testing.T) {
	t.Parallel()
	const words = "velvet otter lamp"
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		agent.Script(turn{After: "say", Has: "The gate opens", Text: "I will remember."})
		agent.Say("The gate opens to " + words)
		agent.AwaitReply("I will remember.")
		agent.AwaitIdle()

		agent.Redact(words, false)
		agent.Hears(evsRepos())
		if !agent.modelHolds(words) {
			t.Fatalf("%s redacts what its person left as it is", app.Name)
		}
		agent.Redact(words, true)
		agent.Hears(evsRepos())
		if agent.modelHolds(words) {
			t.Fatalf("%s gives a model the words that its person redacted", app.Name)
		}
		agent.awaitGone(words)
		app.Restart()
		app.AwaitOnline()
		agent.Reopen()
		agent.awaitGone(words)
		agent.Hears(evsRepos())
		if agent.modelHolds(words) {
			t.Fatalf("%s gives a model the redacted words after a restart", app.Name)
		}
	})
}
