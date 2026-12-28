//go:build sidecar_alone

package alone

// service_test.go -- what a person does with another company's service in their app: they connect it by a sign-in in their own
// browser, disconnect it, and type a value for it that no agent sees. ur has `ur connect`, `ur connections` and `ur secrets`.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
)

// The person in their own browser, at the service's page: they give their account's name, and press Allow, or Don't allow.
type browserVisit struct {
	app     *App
	account *serviceAccount
	allows  bool
	client  *http.Client
	// the page has gone back to the app
	over atomic.Bool
}

func (self *App) visitsService(account *serviceAccount, allows bool) *browserVisit {
	self.t.Helper()
	client := self.siteClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	transport := client.Transport.(*http.Transport)
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network string, address string) (net.Conn, error) {
		if host, port, err := net.SplitHostPort(address); err == nil && host == account.Host {
			address = net.JoinHostPort(account.Address, port)
		}
		return dial(ctx, network, address)
	}
	return &browserVisit{app: self, account: account, allows: allows, client: client}
}

// See App.Browse.
func (self *browserVisit) browse(address string) (back string, done bool) {
	defer self.over.Store(true)
	back, err := self.signIn(address)
	if err != nil {
		// the address has the sign-in in it, and an error may name it
		if failed := (*url.Error)(nil); errors.As(err, &failed) {
			err = failed.Err
		}
		self.app.t.Errorf("%s: the page of the sign-in: %v", self.app.Name, err)
		return "", false
	}
	return back, true
}

func (self *browserVisit) signIn(address string) (back string, err error) {
	page, err := url.Parse(address)
	if err != nil || page.Scheme != "https" || page.Host != self.account.Host {
		return "", errors.New("it is not the service's own")
	}
	if status, shown, _, err := self.load(self.client.Get(address)); err != nil {
		return "", err
	} else if status != http.StatusOK || !strings.Contains(shown, `<form method="post">`) {
		return "", fmt.Errorf("it shows %d %s", status, shown)
	}
	press := "deny"
	if self.allows {
		press = "allow"
	}
	status, shown, next, err := self.load(self.client.PostForm(address, url.Values{"account": {self.account.name}, "answer": {press}}))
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
	if status, shown, _, err = self.load(self.client.Get(next)); err == nil && status != http.StatusOK {
		err = fmt.Errorf("the device answers its own browser with %d %s", status, shown)
	}
	return "", err
}

func (self *browserVisit) load(response *http.Response, err error) (status int, shown string, next string, _ error) {
	if err != nil {
		return 0, "", "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	return response.StatusCode, string(body), response.Header.Get("Location"), err
}

// Connects the service: the person chooses what an agent may do there, reads what others can see of it and accepts that, once,
// and signs in at the service's own page. Where they press Don't allow there, nothing is connected.
func (self *App) ConnectService(account *serviceAccount, allows bool) {
	self.t.Helper()
	visit := self.visitsService(account, allows)
	if self.ur != nil {
		self.urConnectService(visit)
		return
	}
	self.Browse = visit.browse
	defer func() { self.Browse = nil }()

	page := self.Open("Connections")
	defer page.Close()
	offered := page.Await("the services that can be connected", func(page Snapshot) bool { return page.Row("services", "id", serviceId) != nil })
	if !offered.Bool("can_connect") {
		self.t.Fatalf("%s has no browser to sign in with: %s", self.Name, offered)
	}
	page.Act("ChooseService", serviceId)
	chosen := page.Await("the service", func(page Snapshot) bool { return page.Text("service.id") == serviceId })
	if chosen.Row("service.features", "id", serviceFeature).Bool("on") {
		self.t.Errorf("%s has chosen for its person what an agent may do: %s", self.Name, chosen)
	}
	page.Act("SetFeatureOn", serviceFeature, true)
	page.Await("the person's choice", func(page Snapshot) bool { return page.Row("service.features", "id", serviceFeature).Bool("on") })
	self.signInTo(page, visit)
}

// Connects the service that the page has open, with what is chosen there.
func (self *App) signInTo(page *View, visit *browserVisit) {
	self.t.Helper()
	account, allows := visit.account, visit.allows
	page.Act("Connect", serviceId)
	isOver := func(page Snapshot) bool {
		return page.Text("notice_id") != "" || visit.over.Load() && page.Text("act_id") == ""
	}
	end := page.Await("the sign-in", func(page Snapshot) bool { return page.Text("disclosure_id") != "" || isOver(page) })
	if id := end.Text("disclosure_id"); id != "" {
		if id != serviceDisclosure || visit.over.Load() {
			self.t.Fatalf("%s signs in before its person read what others see: %s", self.Name, end)
		}
		self.acknowledge(id)
		page.Act("ContinueSignIn")
		end = page.Await("the end of the sign-in", isOver)
	}
	if !allows {
		if notice := end.Text("notice_id"); notice != "" {
			self.t.Errorf("%s ends a sign-in that its person refused with %s: %s", self.Name, notice, end)
		}
		return
	}
	if end.Text("notice_id") != "connected" {
		self.t.Fatalf("%s doesn't connect the service: %s", self.Name, end)
	}
	row := page.Await("the connection", func(page Snapshot) bool { return page.Row("rows", "service_id", serviceId) != nil }).Row("rows", "service_id", serviceId)
	if row.Text("label") != serviceId || row.Text("account_name") != account.email() || row.Text("state_id") != "active" ||
		!row.Row("features", "id", serviceFeature).Bool("on") {
		self.t.Fatalf("%s connected the service as %s", self.Name, row)
	}
}

func (self *App) urConnectService(visit *browserVisit) {
	self.t.Helper()
	answers := []typed{{prompt: "[y/N] ", answer: "y"}}
	if !self.hasAcknowledged(serviceDisclosure) {
		answers = append(answers, typed{prompt: "Not now: ", answer: "I understand"})
	}
	answers = append(answers, typed{does: func(shown string) bool {
		_, rest, _ := strings.Cut(shown, "Sign in at:\n  ")
		address, _, whole := strings.Cut(rest, "\n")
		if whole {
			visit.browse(strings.TrimSpace(address))
		}
		return whole
	}})
	shown, err := self.ur.enter(self.t.Context(), answers, "connect", serviceId)
	connected := strings.Contains(shown, fmt.Sprintf("connected   %s: %s as %s", serviceId, serviceId, visit.account.email()))
	if !visit.over.Load() || visit.allows != connected || visit.allows != (err == nil) {
		self.t.Fatalf("ur connect %s: %v: %s", serviceId, err, shown)
	}
}

// Whether the service stands among the person's connections.
func (self *App) hasService() bool {
	self.t.Helper()
	if self.ur != nil {
		return strings.Contains(self.Ur("connections"), connectionLine)
	}
	page := self.Open("Connections")
	defer page.Close()
	shown := page.Await("the connections", isRead)
	return shown.Row("rows", "service_id", serviceId) != nil
}

// How a line of ur's list of connections begins for the service: its name, and the service.
var connectionLine = fmt.Sprintf("%-12s %s  ", serviceId, serviceId)

// Disconnects the service: the person thinks better of it once, and then says yes.
func (self *App) DisconnectService() {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), []typed{{prompt: "[y/N] ", answer: "n"}}, "disconnect", serviceId); err == nil || strings.Contains(shown, "disconnected "+serviceId) {
			self.t.Fatalf("ur takes a no for an answer: %v: %s", err, shown)
		}
		if !self.hasService() {
			self.t.Fatal("ur disconnected a service that its person kept")
		}
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "disconnect", serviceId); !strings.Contains(shown, "disconnected "+serviceId) {
			self.t.Fatalf("ur disconnect: %s", shown)
		}
		return
	}
	ask := func() (page *View, asked Snapshot) {
		page = self.Open("Connections")
		row := page.Await("the connection", func(page Snapshot) bool { return page.Row("rows", "service_id", serviceId) != nil }).Row("rows", "service_id", serviceId)
		page.Act("AskDisconnect", row.Text("key"))
		asked = page.Await("what it ends", func(page Snapshot) bool { return page.Number("ending.version") != 0 || page.Bool("ending.failed") })
		if asked.Bool("ending.failed") || asked.Text("ending.label") != serviceId {
			self.t.Fatalf("%s doesn't say what it would end: %s", self.Name, asked)
		}
		return page, asked
	}
	page, _ := ask()
	page.Act("KeepConnection")
	kept := page.Await("the page without the question", func(page Snapshot) bool { return page.at("ending") == nil })
	page.Close()
	if kept.Row("rows", "service_id", serviceId).Text("state_id") != "active" {
		self.t.Fatalf("%s disconnected a service that its person kept: %s", self.Name, kept)
	}
	page, asked := ask()
	defer page.Close()
	page.Act("Disconnect", int64(asked.Number("ending.version")), false)
	end := page.Await("the end of the connection", func(page Snapshot) bool { return page.Text("notice_id") != "" || page.Bool("ending.not_revoked") })
	if end.Text("notice_id") != "disconnected" {
		self.t.Fatalf("%s doesn't disconnect the service: %s", self.Name, end)
	}
	page.Await("the list without it", func(page Snapshot) bool { return isRead(page) && page.Row("rows", "service_id", serviceId) == nil })
}

// A call of an agent's to the service. body is nil for one that only reads.
func serviceCall(path string, body map[string]any) call {
	arguments := map[string]any{"connection": serviceId, "method": "GET", "path": path}
	if body != nil {
		arguments["method"], arguments["body"] = "POST", body
	}
	return call{Name: "service_call", Arguments: arguments}
}

// What a call holds in the place of a value that only the person knows, and of one that they saved.
func askedValue(name string) string { return "⟦ask:password:" + name + "⟧" }
func savedValue(name string) string { return "⟦secret:" + name + "⟧" }

// A value that only the person knows. It reads as a word and stands nowhere else, so wherever it shows, it came from them.
func newDoorCode() string { return "door" + strings.ToLower(rand.Text()[:14]) }

// What an agent asks its person for: a value by its name, for one host.
type privateAsk struct {
	name string
	host string
	// the agent names a value that the person saved, so they only say yes
	saved bool
	// the agent names one that they saved for this other host: the app says so, and asks for a value for this one
	savedFor string
}

func (self *privateAsk) destination() string { return "https://" + self.host + ":443" }

func (self *privateAsk) standIn() string {
	if self.saved || self.savedFor != "" {
		return savedValue(self.name)
	}
	return askedValue(self.name)
}

// The dialog for what an agent asks, with where the value goes and the call as the agent wrote it.
func (self *App) awaitPrivateAsk(ask *privateAsk) (page *View, version int64) {
	self.t.Helper()
	page = self.Open("HumanInput")
	shown := page.Await("what the agent asks for", func(page Snapshot) bool { return page.Text("request_id") != "" })
	fields := shown.List("fields")
	if len(fields) != 1 || fields[0].Text("label") != ask.name || fields[0].Bool("saved") != ask.saved ||
		fields[0].Bool("can_save") != (!ask.saved && ask.savedFor == "" && self.hasApprovalKey()) {
		self.t.Fatalf("%s asks its person for something else than %s: %s", self.Name, ask.name, shown)
	}
	if shown.Text("destination") != ask.destination() || !strings.Contains(shown.Text("call"), ask.standIn()) || !shown.Bool("can_submit") {
		self.t.Fatalf("%s doesn't say where the value goes: %s", self.Name, shown)
	}
	if ask.savedFor != "" && !shown.shows(ask.savedFor) {
		self.t.Fatalf("%s doesn't say that the saved %s is for %s: %s", self.Name, ask.name, ask.savedFor, shown)
	}
	return page, int64(shown.Number("request_version"))
}

// The question is over, and nothing of it failed.
func (self *App) requirePrivateOver(page *View) {
	self.t.Helper()
	if end := page.Await("the end of the question", func(page Snapshot) bool { return page.Text("request_id") == "" }); end.Text("ended_reason") != "" {
		self.t.Fatalf("%s doesn't send the person's answer: %s", self.Name, end)
	}
}

// One command of ur's about what an agent asks, as soon as one does.
func (self *App) urAnswerPrivate(ask *privateAsk, answers []typed, says string, args ...string) {
	self.t.Helper()
	shown, err := "", error(nil)
	self.awaitUr("an agent's question for a private value", func() bool {
		shown, err = self.ur.enter(self.t.Context(), answers, append([]string{"secrets", "answer"}, args...)...)
		return !strings.Contains(shown, "No agent waits for private input.")
	})
	if err != nil || !strings.Contains(shown, says) || !strings.Contains(shown, ask.host) || !strings.Contains(shown, ask.standIn()) || !strings.Contains(shown, ask.savedFor) {
		self.t.Fatalf("ur secrets answer: %v: %s", err, shown)
	}
}

// The person types value for what an agent asks, and confirms it as this device does. It is for this call alone, or saved for
// its host. One that they saved before is only confirmed, and value is "". A computer without an approval key asks for its unlock,
// which is good for this call alone.
func (self *App) AnswerPrivate(ask *privateAsk, value string, saves bool) {
	self.t.Helper()
	if self.ur != nil {
		use, answers := "once", []typed{{prompt: "[y/N] ", answer: "y"}}
		if saves {
			use = "save"
		}
		if !ask.saved {
			answers = []typed{{prompt: "answer later: ", answer: value}, {prompt: "[once/run", answer: use}}
		}
		if !self.hasApprovalKey() {
			answers = append(answers[:1], self.unlocking(true))
		}
		self.urAnswerPrivate(ask, answers, "Submitted.")
		return
	}
	page, version := self.awaitPrivateAsk(ask)
	defer page.Close()
	self.called("HumanInput.Submit")
	self.must(&request{Op: "submit_private", View: page.id, Args: []any{version, []map[string]any{{"value": value, "save": saves}}}})
	self.requirePrivateOver(page)
}

// ur secrets add: the person saves value as name for the host of ask, chosen from the hosts of their services.
func (self *App) SavePrivate(ask *privateAsk, value string) {
	self.t.Helper()
	answers := []typed{{}, {prompt: "[y/N] ", answer: "y"}, {prompt: "(hidden, no one-time codes): ", answer: value}}
	answers[0].does = func(shown string) bool {
		if !strings.Contains(shown, "Choose a destination number: ") {
			return false
		}
		for _, line := range strings.Split(shown, "\n") {
			if number, choice, ok := strings.Cut(line, ". "); ok && strings.Contains(choice, ask.host) {
				answers[0].answer = number
			}
		}
		return answers[0].answer != ""
	}
	if shown := self.UrAnswering(answers, "secrets", "add", ask.name); !strings.Contains(shown, fmt.Sprintf("Saved %q.", ask.name)) || strings.Contains(shown, value) {
		self.t.Fatalf("ur saves nothing: %s", shown)
	}
}

// The person's no to what an agent asks.
func (self *App) DeclinePrivate(ask *privateAsk) {
	self.t.Helper()
	if self.ur != nil {
		self.urAnswerPrivate(ask, []typed{{prompt: "[y/N] ", answer: "y"}}, "Declined.", "--decline")
		return
	}
	page, version := self.awaitPrivateAsk(ask)
	defer page.Close()
	page.Act("Decline", version)
	self.requirePrivateOver(page)
}

// value, which the person typed in the app for no agent, shows nowhere: in no request to a model, in no page, in nothing that ur
// printed, and in no file of the device's.
func (self *App) requirePrivate(agent *bot, value string) {
	self.t.Helper()
	if count := self.world.modelHeld(self.t, value); count != 0 {
		self.t.Errorf("%s gave a model the person's private value, in %d requests", self.Name, count)
	}
	if self.ur != nil {
		if strings.Contains(self.ur.shown, value) || strings.Contains(agent.terminal.all(), value) {
			self.t.Error("ur shows the person's private value")
		}
	} else {
		for _, page := range []*View{agent.thread, agent.screen} {
			if shown := page.Await("the talk", func(Snapshot) bool { return true }); shown.shows(value) {
				self.t.Errorf("%s shows the person's private value on %s", self.Name, page.name)
			}
		}
		for _, name := range []string{"HumanInput", "Privacy"} {
			page := self.Open(name)
			if shown := page.Await("the page", func(Snapshot) bool { return true }); shown.shows(value) {
				self.t.Errorf("%s shows the person's private value on %s", self.Name, name)
			}
			page.Close()
		}
	}
	self.requireOnNoFile("the person's private value", value)
}

// The value that the person saved as name, with where it may go, as Settings > Privacy lists it: its row there, or ur's line,
// nil and "" for none.
func (self *App) savedPrivate(name string) (row Snapshot, version int64, line string) {
	self.t.Helper()
	if self.ur != nil {
		for _, line := range strings.Split(self.Ur("secrets"), "\n") {
			if strings.HasPrefix(line, fmt.Sprintf("%q  ", name)) {
				return nil, 0, line
			}
		}
		return nil, 0, ""
	}
	opened := self.openPrivacy(nil)
	defer opened.page.Close()
	page := opened.await("what is saved", func(page Snapshot) bool { return !page.Bool("saved_unavailable") })
	return page.Row("saved", "label", name), int64(page.Number("version")), ""
}

// The value stands on the page as saved for its host alone, and the page doesn't show it.
func (self *App) requireSaved(ask *privateAsk, value string) {
	self.t.Helper()
	row, _, line := self.savedPrivate(ask.name)
	if self.ur != nil && (!strings.Contains(line, ask.destination()) || strings.Contains(line, value)) ||
		self.ur == nil && (row.Text("destination") != ask.destination() || !row.Bool("can_erase") || row.shows(value)) {
		self.t.Fatalf("%s lists the saved %s as %s%s", self.Name, ask.name, row, line)
	}
}

// Settings > Privacy > Saved secrets: Erase.
func (self *App) EraseSaved(name string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "secrets", "rm", name); strings.Contains(shown, "Erased") {
			self.t.Fatalf("ur takes a no for an answer: %s", shown)
		}
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "secrets", "rm", name); !strings.Contains(shown, fmt.Sprintf("Erased %q.", name)) {
			self.t.Fatalf("ur erases nothing: %s", shown)
		}
	} else {
		opened := self.openPrivacy(nil)
		page := opened.await("what is saved", func(page Snapshot) bool { return page.Row("saved", "label", name) != nil })
		opened.page.Act("Erase", int64(page.Number("version")), int64(page.Row("saved", "label", name).Number("index")))
		opened.await("the list without it", func(page Snapshot) bool { return page.Row("saved", "label", name) == nil })
		opened.page.Close()
	}
	if row, _, line := self.savedPrivate(name); row != nil || line != "" {
		self.t.Fatalf("%s still lists the erased %s: %s%s", self.Name, name, row, line)
	}
}
