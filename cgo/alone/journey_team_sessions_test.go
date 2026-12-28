//go:build sidecar_alone

package alone

// journey_team_sessions_test.go -- journey F: a session that one person of a Team lets another use, each side in every app that
// can be on it. Row team-ask-agent of plan/w8/EVERY-APP.md, plan/PORTING-AGENT-ASK.md; owner decisions 1490, 1513, 1516, 1517.

import "testing"

// A colleague's session is asked for with a limit and an end, given, and used. What it answers is its person's to read first:
// the one who asked gets exactly what was sent, and of an answer that is kept they learn only that.
func TestJourneyAsksATeammatesSession(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		requireSessionShared(t, owner, app)
	})
}

// The one whose session it is is here: they show it, give it to a colleague, and read each answer before it goes out. A browser
// lets nobody in, so its page offers no sharing.
func TestJourneyGivesATeammateASession(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		if app.Name == "browser" {
			app.world.credit(t, app.NetworkId, 5*usd)
			app.AcceptTiers()
			session := app.SessionFor(member, privateModel)
			session.RequireNoSharing()
			session.AwaitUnseen()
			return
		}
		requireSessionShared(t, app, member)
	})
}

func requireSessionShared(t *testing.T, giver *App, guest *App) {
	t.Helper()
	giver.world.credit(t, giver.NetworkId, 5*usd)
	giver.AcceptTiers()
	session := giver.SessionFor(guest, privateModel)
	session.AwaitUnseen()
	session.Share()

	session.Ask(toPrompt, 5, "for the invitation")
	guest.Restart()
	session.AwaitAsking("waiting")
	session.Answer(yes, "for the invitation")
	session.AwaitGiven(toPrompt)

	invitation := "There is cake at four.\nBring a chair."
	session.bot.Script(turn{After: "say", Has: "Write the invitation", Text: invitation})
	session.Give("Write the invitation")
	session.AwaitAnswer("waiting", "There is cake at four.")
	session.Decide("Write the invitation", invitation, true)
	if guest.ur != nil {
		// a terminal sets each line in
		session.AwaitAnswer("sent", "There is cake at four.")
	} else {
		session.AwaitAnswer("sent", invitation)
	}

	session.bot.Script(turn{After: "say", Has: "Who comes", Text: "Kim comes, and it is a secret."})
	session.Give("Who comes?")
	session.AwaitAnswer("waiting", "Kim comes")
	session.Decide("Who comes?", "Kim comes, and it is a secret.", false)
	session.AwaitAnswer("not_sent", "Kim comes")
	session.bot.AwaitScriptEnd()
}

// A no gives nothing. Who may only look gives no task. Who may give tasks gets no command run by them, however they ask.
func TestJourneyIsRefusedATeammatesSession(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		owner.world.credit(t, owner.NetworkId, 5*usd)
		owner.AcceptTiers()
		session := owner.SessionFor(app, privateModel)
		session.Share()

		session.Ask(toPrompt, 5, "to try it out")
		session.Answer(no, "to try it out")
		session.AwaitAsking("denied")
		session.AwaitEnded()

		session.Ask(toLook, 0, "to see when it is free")
		session.Answer(yes, "to see when it is free")
		session.AwaitGiven(toLook)
		session.RequireOnlyLooking()

		session.GiveAway(5, "for the tests")
		session.bot.Script(
			turn{After: "say", Has: "Run the tests", Calls: []call{{Name: "bash", Arguments: map[string]any{"command": "touch done-for-them"}}}},
			turn{After: "result", Has: "that tool isn't part of it", Text: "I can't run a command for you."},
		)
		session.Give("Run the tests")
		session.Decide("Run the tests", "I can't run a command for you.", true)
		session.AwaitAnswer("sent", "I can't run a command for you.")
		session.bot.AwaitScriptEnd()
	})
}

// The access ends in each way: its giver ends it in the middle of the work, the one who has it gives it up, the day is over, or
// its limit has no room for another question. In a browser the person is the one who was given it.
func TestJourneyEndsTheUseOfASession(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		giver, guest := app, app.Beside(app.colleague())
		if app.Name == "browser" {
			giver, guest = guest, giver
		}
		giver.StartTeam()
		giver.TakeIn(guest, "member")
		giver.world.credit(t, giver.NetworkId, 5*usd)
		giver.AcceptTiers()
		session := giver.SessionFor(guest, privateModel)
		session.Share()

		session.GiveAway(5, "for a title")
		session.bot.Script(turn{After: "say", Has: "Think of a title", Text: "Let me think", Hold: true})
		session.Give("Think of a title")
		session.bot.AwaitReply("Let me think")
		session.End()
		session.AwaitEnded()
		giver.world.letGo(t, session.bot.talk)
		session.AwaitNobodyHasIt()

		session.GiveAway(5, "for another title")
		session.GiveUp()
		session.AwaitEnded()
		session.AwaitNobodyHasIt()

		giver.CallModelsDirectly()
		key, host := giver.world.providerKey(t, giver.Address)
		giver.AddOwnKey("work", "https://"+host+"/v1", key)
		giver.PriceOwnKeyDearly("work")
		dear := giver.SessionFor(guest, giver.ownKeyModelName())
		dear.Share()
		dear.GiveAway(5, "for a long text")
		asked := len(dear.bot.Heard().Asks)
		dear.Give("Write a long text")
		dear.AwaitHeld("limit")
		if asks := dear.bot.Heard().Asks; len(asks) != asked {
			t.Errorf("%s spends past the teammate's limit: %+v", giver.Name, asks[asked:])
		}

		session.GiveAway(5, "for the last title")
		giver.Quit()
		guest.AfterDays(2)
		giver.start()
		session.AwaitEnded()
	})
}
