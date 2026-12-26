//go:build sidecar_alone

package alone

// beta_test.go -- how an account gets Sidecar: its person asks for the beta, and the day's draw admits them. Our site takes the
// request for every app that people have; the browser is that site, and the beta builds of the phones and the Mac have the
// card in Account too. Nothing here lets an account in that didn't ask.

import (
	"encoding/json"
	"net/url"
	"testing"
	"time"
)

// Starts the app again as its beta build, on this device with nothing on it yet.
func (self *App) AsBetaBuild() {
	self.t.Helper()
	self.Quit()
	self.testing = true
	self.start()
}

// The card, or our site for a build without one: "ask" or "leave".
func (self *App) beta(act string) {
	self.t.Helper()
	if self.testing || self.Name == "browser" {
		self.must(&request{Op: "beta", Name: act})
		return
	}
	credential := ""
	if self.ur != nil {
		credential = self.ur.credential
	}
	if credential == "" {
		credential = self.siteSignIn()
	}
	answer := struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}{}
	path := map[string]string{"ask": "/early-access/request", "leave": "/early-access/leave"}[act]
	if self.site(path, credential, map[string]any{"program": "sidecar"}, &answer); answer.Error != nil {
		self.t.Fatalf("our site doesn't %s for %s: %s", act, self.Name, answer.Error.Code)
	}
}

func (self *App) AskForBeta() { self.t.Helper(); self.beta("ask") }

func (self *App) LeaveBeta() { self.t.Helper(); self.beta("leave") }

// The day's draw, which has the person in it.
func (self *App) BeAdmitted() {
	self.t.Helper()
	self.world.ask(self.t, "/beta/admit", url.Values{"network_id": {self.NetworkId}})
}

func (self *App) GetIn() {
	self.t.Helper()
	self.AskForBeta()
	self.BeAdmitted()
	self.Return()
	self.AwaitShell(true)
}

// The shell as the app shows it. ur has none: it says what it is told as it connects.
func (self *App) awaitShell(what string, is func(shell Snapshot) bool) Snapshot {
	self.t.Helper()
	if self.Name == "browser" {
		return self.await(what, &request{Op: "shell"}, is)
	}
	return self.await(what, &request{Op: "read", On: "shell"}, is)
}

// Waits until the app has Sidecar's part, or doesn't.
func (self *App) AwaitShell(open bool) {
	self.t.Helper()
	if self.ur != nil {
		return
	}
	what := "Burner and Bot to go"
	if open {
		what = "Burner and Bot"
	}
	self.awaitShell(what, func(shell Snapshot) bool { return shell.Bool("open") == open })
}

// Waits until the app has nothing of Sidecar, as the person comes back to it now and then: the server reads the admitted
// networks again within a minute.
func (self *App) awaitOutside() {
	self.t.Helper()
	if self.ur != nil {
		return
	}
	for end := time.Now().Add(waitTimeout); ; time.Sleep(5 * time.Second) {
		self.Return()
		if !self.awaitShell("its shell", func(Snapshot) bool { return true }).Bool("open") {
			return
		}
		if !time.Now().Before(end) {
			self.t.Fatalf("%s still shows Burner and Bot to an account that left the beta", self.Name)
		}
	}
}

// The beta's card in Account, of a build that has it.
func (self *App) betaCard() Snapshot {
	self.t.Helper()
	card := Snapshot{}
	if err := json.Unmarshal(self.must(&request{Op: "beta", Name: "read"}), &card); err != nil {
		self.t.Fatal(err)
	}
	return card
}

// What the network's apps have asked of compute so far, on whatever device.
func (self *World) computeAsked(t *testing.T, networkId string) (paths []string) {
	t.Helper()
	if err := json.Unmarshal([]byte(self.ask(t, "/compute/asked", url.Values{"network_id": {networkId}})), &paths); err != nil {
		t.Fatal(err)
	}
	return paths
}

// Where a link takes the person: the tab and the pages on it. The browser and ur have no links of this kind.
func (self *App) land(link string) Snapshot {
	self.t.Helper()
	landing := Snapshot{}
	if err := json.Unmarshal(self.must(&request{Op: "act", On: "shell", Name: "Land", Args: []any{link}}), &landing); err != nil {
		self.t.Fatal(err)
	}
	return landing
}

// The app shows nothing of Sidecar, sets nothing up, and asks compute for nothing.
func (self *App) requireOutside() {
	self.t.Helper()
	if self.ur != nil {
		self.requireUrOutside()
	} else {
		self.Return()
		self.AwaitShell(false)
		if standing := self.awaitStanding("to say how it stands", func(Snapshot) bool { return true }); isSetUpDue(standing) || isOnline(standing) {
			self.t.Fatalf("%s runs a Sidecar for an account outside the beta: %s", self.Name, standing)
		}
		if self.Name != "browser" {
			for _, link := range []string{"needs_you", "open_bot", "open_burner"} {
				if landing := self.land(link); landing.Text("tab_id") == "bot" && len(landing.List("screen_ids")) != 0 {
					self.t.Errorf("%s opens %s for an account outside the beta: %s", self.Name, link, landing)
				}
			}
		}
	}
	if asked := self.world.computeAsked(self.t, self.NetworkId); len(asked) != 0 {
		self.t.Errorf("%s asked compute for an account outside the beta: %v", self.Name, asked)
	}
}
