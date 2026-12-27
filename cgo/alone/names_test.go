//go:build sidecar_alone

package alone

// names_test.go -- the network's name in the app (DESIGN-NAMES.md, DESIGN-UI.md N1 to N6): claiming the one of the person's X
// account, and answering somebody else's claim. X is a stand-in (server sidecare2e/alone_world_names_test.go); the pages, the
// return to the app and our server are real. ur has `ur name`.

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

const xPagePrefix = "https://x.com/i/oauth2/authorize?"

var urXPage = regexp.MustCompile(`https://x\.com/i/oauth2/authorize\?\S+`)

// Somebody whose X handle is name claims it, and answers how the claim stands.
func (self *World) claimByAnother(t *testing.T, name string) (state string) {
	t.Helper()
	return askWorld[struct {
		State string `json:"state"`
	}](t, self, "/x/claim-by-another", url.Values{"name": {name}}).State
}

// The person in their own browser, signed in to X as handle: they allow what X's page asks, and X sends them to our server,
// which sends them back to the app.
func (self *App) allowsAtX(address string, handle string) (back string, err error) {
	if !strings.HasPrefix(address, xPagePrefix) {
		return "", errors.New("it is not X's page")
	}
	client := self.siteClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	visit := &browserVisit{app: self, client: client}
	status, shown, next, err := visit.load(client.Get(self.world.ask(self.t, "/x/allow", url.Values{"handle": {handle}, "address": {address}})))
	if err != nil {
		return "", err
	}
	if status != http.StatusFound || next == "" {
		return "", fmt.Errorf("our server answers the person with %d %s", status, shown)
	}
	if !strings.HasPrefix(next, "http://127.0.0.1:") {
		// the system gives it to the app that opened the page
		return next, nil
	}
	if status, shown, _, err = visit.load(client.Get(next)); err == nil && status != http.StatusOK {
		err = fmt.Errorf("the device answers its own browser with %d %s", status, shown)
	}
	return "", err
}

// Account > Name, once it shows the network's name.
func (self *App) openNamePage() (page *View, shown Snapshot) {
	self.t.Helper()
	page = self.Open("SidecarNamePage", self.namePlatform())
	shown = page.Await("the network's name", func(page Snapshot) bool { return page.Text("read.state") == "content" })
	return page, shown
}

// What each app says it is, so that X's page leads back to it.
func (self *App) namePlatform() string {
	switch self.Name {
	case "browser":
		return "web"
	case "mac":
		return "macos"
	}
	return self.Name
}

func (self *App) urAsAccount(more ...typed) []typed {
	return append([]typed{{prompt: "or a seed phrase: ", answer: self.Address}, {prompt: "Password: ", answer: self.password}}, more...)
}

// The network's name, where the person reads it.
func (self *App) shownName() (name string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering(self.urAsAccount(), "name")
		_, after, _ := strings.Cut(shown, "Signed in to ")
		if _, after, ok := strings.Cut(after, "\n"); ok {
			name, _, _ = strings.Cut(strings.TrimSpace(after), "\n")
		}
		return strings.TrimSpace(name)
	}
	page, shown := self.openNamePage()
	defer page.Close()
	return shown.Text("name")
}

// The person claims the name of their X account, handle, which no network has. See TestJourneyClaimsANameWithX.
func (self *App) ClaimNameWithX(handle string, name string) {
	self.t.Helper()
	browse := func(address string) (back string) {
		back, err := self.allowsAtX(address, handle)
		if err != nil {
			self.t.Fatalf("%s: the page of the sign-in at X: %v", self.Name, err)
		}
		return back
	}
	if self.ur != nil {
		self.UrAnswering(self.urAsAccount(urYes, typed{prompt: "Finish in your browser", does: func(shown string) bool {
			address := urXPage.FindString(shown)
			if address == "" || !strings.Contains(shown, address+"\n") && !strings.Contains(shown, address+"\r\n") {
				return false
			}
			browse(address)
			return true
		}}, urYes), "name", "claim")
		return
	}
	page, before := self.openNamePage()
	defer page.Close()
	if !before.Bool("can_claim") {
		self.t.Fatalf("%s offers its person no claim: %s", self.Name, before)
	}
	page.Act("OpenClaim")
	page.Await("what X learns", func(page Snapshot) bool { return page.Text("step_id") == "consent" })
	page.Act("ContinueToX")
	opened := page.Await("X's page", func(page Snapshot) bool { return page.Text("browser_url") != "" })
	page.Act("HandleReturn", browse(opened.Text("browser_url")))
	offer := page.Await("what the claim does", func(page Snapshot) bool { return page.Text("step_id") == "offer" || page.Text("error_id") != "" })
	if offer.Text("offer.outcome_id") != "free" || offer.Text("offer.name") != name || offer.Text("name") == name {
		self.t.Fatalf("%s offers its person something else than the free name %s: %s", self.Name, name, offer)
	}
	page.Act("Claim", offer.Text("offer.digest"))
	page.Await("the claimed name", func(page Snapshot) bool { return page.Text("name") == name && page.Text("step_id") == "" })
}

// The person reads that somebody claims their network's name, and objects.
func (self *App) ObjectToTheClaim(name string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering(self.urAsAccount(), "name")
		if !strings.Contains(shown, "Someone claimed "+name) {
			self.t.Fatalf("ur doesn't tell of the claim: %s", shown)
		}
		self.UrAnswering(self.urAsAccount(urYes), "name", "object", "--text=It was ours first.")
		return
	}
	page, _ := self.openNamePage()
	defer page.Close()
	notice := page.Await("the claim", func(page Snapshot) bool { return page.at("notice") != nil })
	if notice.Text("notice.name") != name || notice.Number("notice.days_left") != 7 || notice.Text("notice.next_name") == "" ||
		!notice.Bool("notice.can_object") || !notice.Bool("notice.can_hand_over") {
		self.t.Fatalf("%s tells its person of the claim as %s", self.Name, notice)
	}
	page.Act("OpenObjection")
	page.Await("the objection", func(page Snapshot) bool { return page.at("objection") != nil })
	page.Act("SetObjection", "It was ours first.", "", true)
	page.Await("an objection that can be sent", func(page Snapshot) bool { return page.Bool("objection.can_send") })
	page.Act("SendObjection")
	page.Await("that a person decides", func(page Snapshot) bool {
		return page.Bool("notice.objected") && page.Text("notice.state_id") == "person" && page.Text("notice.case_id") != ""
	})
}

// The person gives the claimed name away after all, and takes another one.
func (self *App) HandNameOver(newName string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering(self.urAsAccount(urYes), "name", "hand-over", newName)
		return
	}
	page, _ := self.openNamePage()
	defer page.Close()
	page.Act("OpenHandOver")
	page.Await("the sheet", func(page Snapshot) bool { return page.at("hand_over") != nil })
	page.Act("SetNewName", newName)
	sheet := page.Await("a name that can be taken", func(page Snapshot) bool {
		return page.Text("hand_over.normal") == newName && page.Bool("hand_over.can_send")
	})
	page.Act("HandOverName", sheet.Text("hand_over.digest"))
	page.Await("the new name", func(page Snapshot) bool { return page.Text("name") == newName })
}
