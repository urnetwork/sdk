//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
)

// An agent that has no way into a service asks its person for it. They read what it wants and why, and decide: a no is told to
// the agent, and a sign-in on this device answers it by itself, so that it goes on with its work.
func TestJourneyAnswersAnAgentWhoAsksForAService(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		account := app.world.serviceAccount(t, app, "ten tulips")
		asks := func(says string, reason string) turn {
			return turn{After: "say", Has: says, Calls: []call{{Name: "connection_request", Arguments: map[string]any{
				"service": serviceId, "features": []string{serviceFeature}, "reason": reason}}}}
		}

		if app.ur == nil {
			agent.Script(asks("my parcels", "To count your parcels"), turn{After: "result", Has: "declined", Text: "Then I leave them alone."})
			agent.Say("How many are my parcels")
			agent.DeclineService("To count your parcels")
			agent.AwaitReply("Then I leave them alone.")
			agent.AwaitIdle()
			if heard := app.world.serviceHeard(t, account); app.hasService() || heard.SignIns != 0 {
				t.Fatalf("%s connects a service that its person declined: %+v", app.Name, heard)
			}
		}

		// a sign-in of more than half a minute is a job by then, and its end a message
		agent.Script(asks("did I order", "To read what you ordered"), turn{After: "result", Has: `"status":"running"`, Text: "I wait for your sign-in."},
			turn{After: "result", Has: "connected", Calls: []call{serviceCall(ordersPath, nil)}},
			turn{After: "say", Has: "connected", Calls: []call{serviceCall(ordersPath, nil)}},
			turn{After: "result", Has: "ten tulips", Text: "You have ten tulips on their way."})
		agent.Say("What did I order")
		agent.ConnectAsked(account, "To read what you ordered")
		agent.AwaitReply("You have ten tulips on their way.")
		agent.AwaitIdle()
		heard := app.world.serviceHeard(t, account)
		if heard.SignIns != 1 || len(heard.sent(ordersHost)) != 0 || heard.TokensAtModel != 0 {
			t.Fatalf("%s answers the agent with more than its person's sign-in: %+v", app.Name, heard)
		}
	})
}

// The agent's request on the page of its talk, once it can be answered.
func (self *bot) awaitAsksService(reason string) (page *View, asked Snapshot) {
	self.app.t.Helper()
	page = self.app.Open("RunRequests")
	page.Act("SetAgent", self.agentId)
	asked = page.Await("the agent's request for a service", func(page Snapshot) bool {
		return page.Row("requests", "kind", "connect") != nil
	}).Row("requests", "kind", "connect")
	if asked.Text("connect.service_id") != serviceId || !strings.Contains(asked.Text("connect.agent_reason"), reason) ||
		asked.Text("connect.connection") != "" || asked.Row("connect.features", "id", serviceFeature).Text("words") == "" {
		self.app.t.Fatalf("%s doesn't say what the agent wants: %s", self.app.Name, asked)
	}
	return page, asked
}

func (self *bot) DeclineService(reason string) {
	self.app.t.Helper()
	page, asked := self.awaitAsksService(reason)
	defer page.Close()
	page.Act("Cancel", asked.Text("key"))
	page.Await("the talk without the request", func(page Snapshot) bool { return page.Row("requests", "kind", "connect") == nil })
}

// The person goes from the request to the connected services, where it is chosen for them, and signs in there.
func (self *bot) ConnectAsked(account *serviceAccount, reason string) {
	self.app.t.Helper()
	visit := self.app.visitsService(account, true)
	if self.app.ur != nil {
		self.terminal.Await("an agent asks to connect a service")
		self.app.urConnectService(visit)
		return
	}
	requests, asked := self.awaitAsksService(reason)
	defer requests.Close()
	self.app.Browse = visit.browse
	defer func() { self.app.Browse = nil }()
	page := self.app.Open("Connections")
	defer page.Close()
	page.Act("ChooseAsked", asked.Text("connect.service_id"), asked.Text("connect.feature_ids"))
	page.Await("the service with what the agent asked for", func(page Snapshot) bool {
		return page.Text("service.id") == serviceId && page.Row("service.features", "id", serviceFeature).Bool("on")
	})
	self.app.signInTo(page, visit)
	requests.Await("the talk without the request", func(page Snapshot) bool { return page.Row("requests", "kind", "connect") == nil })
}
