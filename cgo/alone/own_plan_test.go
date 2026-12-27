//go:build sidecar_alone

package alone

// own_plan_test.go -- a plan that the person pays another company for already (T23, T61; DESIGN-COMPUTE.md 30): its sign-in on the
// company's page, its limit and its end. The company is made up (server sidecare2e/alone_world_plan_test.go), and stands where a
// release's policy names ChatGPT. The page, the login and what the app does with them are real.

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	ownPlan      = "chatgpt"
	ownPlanModel = "journey-plan-1"
	// where the company's sign-in is
	ownPlanHost = "auth.chatgpt.plan.example"
	// the name of the plan's asks in what a model heard
	ownPlanKey = "plan"
)

// The talk's plan is at its limit from now on, or answers again. The company says neither when, as OpenAI doesn't.
func (self *World) limitPlan(t *testing.T, talk string, limited bool) {
	t.Helper()
	self.ask(t, "/plan/limit", url.Values{"talk": {talk}, "limited": {strconv.FormatBool(limited)}})
}

// Whether the company still takes the login that asked last for the talk.
func (self *World) planTakes(t *testing.T, talk string) bool {
	t.Helper()
	return self.ask(t, "/plan/login", url.Values{"talk": {talk}}) == "true"
}

// The person in their own browser, at the company's page: opening it is their yes there, and it sends them back to the app. See
// App.Browse.
func (self *App) signsInForPlan(address string) (back string, done bool) {
	back, err := self.visitPlanPage(address)
	if err != nil {
		// the address has the sign-in in it, and an error may name it
		if failed := (*url.Error)(nil); errors.As(err, &failed) {
			err = failed.Err
		}
		self.t.Errorf("%s: the page of the sign-in: %v", self.Name, err)
		return "", false
	}
	return back, true
}

func (self *App) visitPlanPage(address string) (back string, err error) {
	page, err := url.Parse(address)
	if err != nil || page.Scheme != "https" || page.Host != ownPlanHost {
		return "", errors.New("it is not the company's own")
	}
	pem, err := os.ReadFile(self.world.TrustFile)
	if err != nil {
		return "", err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return "", errors.New("no browser trusts a page here")
	}
	visit := &browserVisit{app: self, client: &http.Client{Timeout: time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	status, shown, next, err := visit.load(visit.client.Get(address))
	if err != nil {
		return "", err
	}
	if status != http.StatusFound || next == "" {
		return "", fmt.Errorf("it answers the person with %d %s", status, shown)
	}
	if !strings.HasPrefix(next, "http://127.0.0.1:") {
		// the system gives it to the app that opened the page
		return next, nil
	}
	if status, shown, _, err = visit.load(visit.client.Get(next)); err == nil && status != http.StatusOK {
		err = fmt.Errorf("the device answers its own browser with %d %s", status, shown)
	}
	return "", err
}

func planOn(page Snapshot) Snapshot {
	if page.Text("read.state") != "content" {
		return nil
	}
	return page.Row("plans", "key", ownPlan)
}

// Settings > Models > Personal plans, with nothing under way.
func (self *App) openPlansOfOthers() (page *View, row Snapshot) {
	self.t.Helper()
	page = self.Open("PersonalPlans")
	row = planOn(page.Await("the plans", func(page Snapshot) bool { return planOn(page) != nil }))
	return page, row
}

func (self *App) requireNoPlan() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("plan", "ls"); !strings.Contains(shown, ownPlan+"  not connected") {
			self.t.Fatalf("ur doesn't list the plan as one that isn't connected: %s", shown)
		}
		return
	}
	page, row := self.openPlansOfOthers()
	defer page.Close()
	if row.Text("state") != "not_connected" || row.Text("account") != "" {
		self.t.Fatalf("%s shows a plan that isn't connected: %s", self.Name, row)
	}
}

// The plan's login on this device, with whether runs that nobody started may use it.
func (self *App) requirePlan(background bool) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.Ur("plan", "ls")
		if strings.Contains(shown, ownPlan+"  not connected") || !strings.Contains(shown, "active") || strings.Contains(shown, "used for runs nobody started") != background {
			self.t.Fatalf("ur doesn't list the person's plan, or not as they set it: %s", shown)
		}
		return
	}
	page, _ := self.openPlansOfOthers()
	defer page.Close()
	page.Await("the person's plan as they set it", func(page Snapshot) bool {
		row := planOn(page)
		return row.Text("state") == "active" && row.Text("account") != "" && row.Bool("background") == background
	})
}

// ur.io: the company sends a person back to their own device alone, so the page says to connect in an app, and nobody is
// sent to the company.
func (self *App) requirePlanElsewhere() {
	self.t.Helper()
	page, row := self.openPlansOfOthers()
	defer page.Close()
	if row.Bool("can_connect") || row.Text("connect_error") != "other_device" {
		self.t.Fatalf("%s doesn't say that the plan is connected in an app: %s", self.Name, row)
	}
	page.Act("Connect", ownPlan)
	if after := page.Await("the page as it was", func(Snapshot) bool { return true }); after.at("step") != nil {
		self.t.Fatalf("%s starts a sign-in that can't come back: %s", self.Name, after)
	}
}

// Whether runs that nobody started, such as a schedule's, may use the plan. On is asked before.
func (self *App) SetPlanInBackground(on bool) {
	self.t.Helper()
	if self.ur != nil {
		word := map[bool]string{true: "on", false: "off"}[on]
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "plan", "background", ownPlan, word)
		return
	}
	page, _ := self.openPlansOfOthers()
	defer page.Close()
	page.Await("the choice", func(page Snapshot) bool { return planOn(page).Bool("can_set_background") })
	page.Act("SetBackground", ownPlan, on)
	if on {
		step := page.Await("the question", func(page Snapshot) bool {
			return page.Text("step.kind") == "confirm" && page.Text("step.act") == "background" && page.Text("step.revision") != ""
		})
		page.Act("Proceed", step.Text("step.revision"))
	}
	end := page.Await("the answer", func(page Snapshot) bool {
		return page.Text("error_id") != "" || page.at("step") == nil && planOn(page).Bool("background") == on
	})
	if id := end.Text("error_id"); id != "" {
		self.t.Fatalf("%s doesn't take the person's answer about their plan: %s", self.Name, id)
	}
}

// The person reads what the company gets to see, whole, and goes on to its page or leaves it there.
func (self *App) ConnectPlan(yes bool) {
	self.t.Helper()
	if self.ur != nil {
		opened := self.Terminal("plan", "connect", ownPlan)
		opened.Await("or anything else for Not now: ")
		if !yes {
			opened.Enter("no")
			opened.AwaitEnd()
			return
		}
		opened.Enter("I understand")
		opened.Await("[y/N] ")
		opened.Enter("y")
		opened.Await("Sign in at ")
		self.signsInForPlan(strings.TrimSpace(opened.AwaitText("\n")))
		opened.Await("Connected " + ownPlan)
		opened.AwaitEnd()
		return
	}
	page, row := self.openPlansOfOthers()
	defer page.Close()
	if !row.Bool("can_connect") {
		self.t.Fatalf("%s can't connect the person's plan: %s: %s", self.Name, row.Text("connect_error"), row)
	}
	page.Act("Connect", ownPlan)
	step := page.Await("what the company gets to see", func(page Snapshot) bool {
		return page.Text("step.kind") == "disclosure" && page.Text("step.revision") != ""
	})
	if step.Text("step.text") == "" || len(step.Texts("step.exposed_lines")) == 0 {
		self.t.Fatalf("%s doesn't say what the company gets to see: %s", self.Name, step)
	}
	if !yes {
		page.Act("Cancel")
		page.Await("the page as it was", func(page Snapshot) bool { return page.at("step") == nil })
		return
	}
	self.Browse = self.signsInForPlan
	defer func() { self.Browse = nil }()
	page.Act("Proceed", step.Text("step.revision"))
	end := page.Await("the plan", func(page Snapshot) bool {
		return page.Text("error_id") != "" || planOn(page).Text("state") == "active" && page.Text("step.kind") == "connected"
	})
	if end.Text("error_id") != "" || planOn(end).Text("account") == "" || planOn(end).Bool("background") {
		self.t.Fatalf("%s doesn't connect the person's plan, or lets it be used while they're away: %s", self.Name, end)
	}
	page.Act("Proceed", end.Text("step.revision"))
	page.Await("the page of the plans", func(page Snapshot) bool { return page.at("step") == nil })
}

// The login that this device made ends here and at the company, or stays where they think better of it.
func (self *App) DisconnectPlan(yes bool) {
	self.t.Helper()
	if self.ur != nil {
		opened := self.Terminal("plan", "disconnect", ownPlan)
		opened.Await("[y/N] ")
		if yes {
			opened.Enter("y")
			opened.Await("Disconnected " + ownPlan)
		} else {
			opened.Enter("n")
		}
		opened.AwaitEnd()
		return
	}
	page, _ := self.openPlansOfOthers()
	defer page.Close()
	page.Await("a plan to disconnect", func(page Snapshot) bool { return planOn(page).Bool("can_disconnect") })
	page.Act("Disconnect", ownPlan)
	step := page.Await("the question", func(page Snapshot) bool {
		return page.Text("step.kind") == "confirm" && page.Text("step.act") == "disconnect" && page.Text("step.revision") != ""
	})
	if !yes {
		page.Act("Cancel")
		page.Await("the plan as it was", func(page Snapshot) bool { return page.at("step") == nil && planOn(page).Text("account") != "" })
		return
	}
	page.Act("Proceed", step.Text("step.revision"))
	end := page.Await("the end of the login", func(page Snapshot) bool {
		return page.Text("error_id") != "" || page.at("step") == nil && planOn(page).Text("state") == "not_connected"
	})
	if id := end.Text("error_id"); id != "" {
		self.t.Fatalf("%s doesn't end the person's login: %s: %s", self.Name, id, end)
	}
}

// The agent says that the plan has reached its limit and that the company gave no time, and its person has it wait. Settings show
// the same, and offer no other account in its place.
func (self *bot) WaitForPlan() {
	app := self.app
	app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await("? Plan limit")
		self.terminal.Await("gives no reset time")
		self.terminal.Await("wait until reset")
		if shown := app.Ur("plan", "ls"); !strings.Contains(shown, "no reset time given, tried again at ") {
			app.t.Errorf("ur doesn't say that the plan stands still, and that nobody knows until when: %s", shown)
		}
		self.terminal.Type("wait until reset")
		return
	}
	page := app.Open("RunRequests")
	defer page.Close()
	page.Act("SetAgent", self.agentId)
	key := ""
	page.Await("the card of the plan's limit", func(page Snapshot) bool {
		request := page.Row("requests", "purpose", "plan_limit")
		key = request.Text("key")
		if key != "" && (request.Text("plan") != ownPlan || request.Number("reset_millis") != 0 || request.Number("retry_millis") == 0) {
			app.t.Fatalf("%s says of a plan at a limit without a time: %s", app.Name, request)
		}
		return key != "" && request.Bool("can_answer")
	})
	plans, _ := app.openPlansOfOthers()
	defer plans.Close()
	plans.Await("the plan at its limit", func(page Snapshot) bool {
		row := planOn(page)
		return row.Text("state") == "limited" && row.Number("reset_millis") == 0 && row.Number("retry_millis") != 0 && !row.Bool("can_use_another")
	})
	page.answerRequest(key, "wait_for_reset")
}

// The person knows that their plan answers again, and has it asked before its time.
func (self *App) TryPlanAgain() {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "plan", "retry", ownPlan)
		return
	}
	page, _ := self.openPlansOfOthers()
	defer page.Close()
	page.Await("a plan to try again", func(page Snapshot) bool { return planOn(page).Bool("can_try_again") })
	page.Act("TryAgain", ownPlan)
	page.Await("the plan in use again", func(page Snapshot) bool { return page.at("step") == nil && planOn(page).Text("state") == "active" })
}
