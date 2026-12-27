//go:build sidecar_alone

package alone

// publish_test.go -- a public name for a port of the person's computer (plan/PORTING-PUBLISH-NAME.md, DESIGN-UI.md's BR5), and
// the people who come to it: in a browser of theirs, over our edge, with a sign-in at our issuer where the name asks for one.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const nameHour = 60 * 60 * 1000

var (
	urPublishedPattern = regexp.MustCompile(`(?m)^published  (\S+)$`)
	urNameLinkPattern  = regexp.MustCompile(`(?m)^link       (\S+)$`)
)

// The computer that the person publishes from: this one, or for a phone and a browser a computer of theirs.
func (self *App) computerOfTheirs() *App {
	self.t.Helper()
	if self.hasPorts() {
		return self
	}
	computer := self.Beside("linux")
	computer.SignIn(self)
	self.LetIn(computer, computer.AwaitWaiting())
	computer.AwaitOnline()
	return computer
}

// Gives port of computer, a computer of the person's, a public name for an hour, and says yes to it. Answers its address.
func (self *App) PublishPort(computer *App, port int, name string, audience string) (address string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering([]typed{self.unlocking(true)}, "bridge", "public-tls", name+":127.0.0.1:"+strconv.Itoa(port), "--audience="+audience, "--expires=1h")
		published := urPublishedPattern.FindStringSubmatch(shown)
		if published == nil {
			self.t.Fatalf("ur gives the port no name: %s", shown)
		}
		return published[1]
	}
	names := self.openNames(computer)
	defer names.Close()
	host := self.askForName(names, port, name, audience)
	self.Approve("publish", host)
	open := names.Await("the name to open", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return row != nil && slices.Contains([]string{"open", "ended"}, row.Text("state_id"))
	}).Row("names", "host", host)
	if open.Text("state_id") != "open" || !strings.HasPrefix(open.Text("url"), "https://"+host) {
		self.t.Fatalf("%s's name doesn't open: %s", self.Name, open)
	}
	return strings.TrimSuffix(open.Text("url"), "/")
}

// The public names of computer, from the row in Bridge that leads there.
func (self *App) openNames(computer *App) *View {
	self.t.Helper()
	whose := "own"
	if computer == self {
		whose = "this_device"
	}
	bridge := self.openBridge()
	defer bridge.Close()
	device := bridge.Await("a computer that can publish", func(page Snapshot) bool {
		row := page.Row("device_rows", "whose_id", whose)
		return row != nil && row.Text("publish_name_id") == "can"
	}).Row("device_rows", "whose_id", whose)
	return self.Open("PublishName", device.Text("key"))
}

// Fills in the sheet and presses Publish: the whole name, which waits for the person's yes.
func (self *App) askForName(names *View, port int, name string, audience string) (host string) {
	self.t.Helper()
	names.Act("OpenForm", port)
	names.Await("the sheet", func(page Snapshot) bool {
		return page.Text("form.port_text") == strconv.Itoa(port) && !page.Bool("form.reading")
	})
	names.Act("SetName", name)
	names.Act("SetChoice", audience, nameHour)
	form := names.Await("that it can be published", func(page Snapshot) bool {
		return page.Bool("form.can_publish") && page.Text("form.name") == name && page.Text("form.audience_id") == audience
	})
	if form.Bool("form.strangers") != (audience != "members" && audience != "members-device") {
		self.t.Errorf("%s doesn't say who else reaches %s: %s", self.Name, name, form)
	}
	host = form.Text("form.host")
	names.Act("Publish", form.Text("form.digest"))
	names.Await("that the name waits for the yes", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return page.at("form") == nil && row != nil && row.Text("state_id") == "asking"
	})
	return host
}

// Gives port of computer a name for whoever has its link, and says yes to it. The address alone opens nothing.
func (self *App) PublishByLink(computer *App, port int, name string) (address string, link string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering([]typed{self.unlocking(true)}, "bridge", "public-tls", name+":127.0.0.1:"+strconv.Itoa(port), "--audience=link", "--expires=1h")
		published, given := urPublishedPattern.FindStringSubmatch(shown), urNameLinkPattern.FindStringSubmatch(shown)
		if published == nil || given == nil {
			self.t.Fatalf("ur gives the port no name with a link: %s", shown)
		}
		return published[1], given[1]
	}
	names := self.openNames(computer)
	defer names.Close()
	host := self.askForName(names, port, name, "link")
	self.Approve("publish", host)
	return "https://" + host, self.awaitNameLink(names, host, "")
}

// The link of the name on the page, once there is one that isn't before. ur.io's page never has it: the key origin's own sheet
// copies it.
func (self *App) awaitNameLink(names *View, host string, before string) (link string) {
	self.t.Helper()
	for link == "" || link == before {
		row := names.Await("the name's link", func(page Snapshot) bool {
			row := page.Row("names", "host", host)
			return row != nil && row.Text("state_id") == "open" && !row.Bool("working") && row.Bool("url_secret") && row.Bool("can_new_link") &&
				(before == "" || row.Text("url") != before)
		}).Row("names", "host", host)
		link = row.Text("url")
		if self.Name == "browser" {
			if link != "" {
				self.t.Fatalf("ur.io's page has the link of %s", host)
			}
			if err := json.Unmarshal(self.must(&request{Op: "name_link", View: names.id, Args: []any{row.Text("key")}}), &link); err != nil {
				self.t.Fatal(err)
			}
		}
	}
	return link
}

// Makes the name's link anew, after the question that the page asks.
func (self *App) NewNameLink(computer *App, address string, before string) (link string) {
	self.t.Helper()
	host := strings.TrimPrefix(address, "https://")
	if self.ur != nil {
		shown := self.Ur("bridge", "public-tls", "--new-link", host)
		given := urNameLinkPattern.FindStringSubmatch(shown)
		if given == nil || !strings.Contains(shown, "the link before it has ended") {
			self.t.Fatalf("ur makes no new link: %s", shown)
		}
		return given[1]
	}
	names := self.openNames(computer)
	defer names.Close()
	row := names.Await("the name", func(page Snapshot) bool { return page.Row("names", "host", host).Bool("can_new_link") }).Row("names", "host", host)
	names.Act("NewLink", row.Text("key"))
	return self.awaitNameLink(names, host, before)
}

// Why the sheet offers no Publish for port and name, "" where it does.
func (self *App) RefusesName(computer *App, port int, name string) (reason string) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), nil, "bridge", "public-tls", name+":127.0.0.1:"+strconv.Itoa(port), "--audience=public", "--expires=1h"); err != nil {
			return shown
		}
		return ""
	}
	names := self.openNames(computer)
	defer names.Close()
	names.Act("OpenForm", 0)
	names.Await("the sheet", func(page Snapshot) bool { return page.at("form") != nil })
	names.Act("SetPort", strconv.Itoa(port))
	names.Act("SetName", name)
	names.Act("SetChoice", "public", nameHour)
	form := names.Await("whether it can be published", func(page Snapshot) bool {
		return page.Text("form.port_text") == strconv.Itoa(port) && page.Text("form.name") == name && !page.Bool("form.reading") &&
			(page.Bool("form.can_publish") || page.Text("form.port_error_id")+page.Text("form.name_error_id") != "")
	})
	names.Act("CloseForm")
	return form.Text("form.port_error_id") + form.Text("form.name_error_id")
}

// Publishes again what ended as its computer started anew, from the row that it left.
func (self *App) PublishAgain(computer *App, port int, name string, address string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("bridge", "public-tls", "--status"); !strings.Contains(shown, "no publishes") {
			self.t.Fatalf("ur still publishes after its restart: %s", shown)
		}
		if again := self.PublishPort(computer, port, name, "public"); again != address {
			self.t.Fatalf("ur publishes %s again as %s", address, again)
		}
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	host := strings.TrimPrefix(address, "https://")
	ended := names.Await("that the name ended", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return row != nil && row.Text("state_id") == "ended" && row.Bool("can_again")
	}).Row("names", "host", host)
	if ended.Text("ended_id") != "restarted" {
		self.t.Errorf("%s says that the name ended by %q", self.Name, ended.Text("ended_id"))
	}
	names.Act("OpenAgain", ended.Text("key"))
	form := names.Await("the sheet as it was", func(page Snapshot) bool { return page.Bool("form.can_publish") })
	if form.Text("form.host") != host || form.Text("form.port_text") != strconv.Itoa(port) || form.Text("form.audience_id") != "public" {
		self.t.Errorf("%s fills the sheet with something else: %s", self.Name, form)
	}
	names.Act("Publish", form.Text("form.digest"))
	self.Approve("publish", host)
	names.Await("that the name is open again", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return row != nil && row.Text("state_id") == "open"
	})
}

// Asks for a name and says no to it: the name never opens.
func (self *App) PublishInVain(computer *App, port int, name string, audience string) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), []typed{self.unlocking(false)}, "bridge", "public-tls", name+":127.0.0.1:"+strconv.Itoa(port),
			"--audience="+audience, "--expires=1h"); err == nil || strings.Contains(shown, "published  ") {
			self.t.Fatalf("ur gives the port a name without the yes: %s", shown)
		}
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	host := self.askForName(names, port, name, audience)
	self.Refuse("publish", host)
	names.Await("the no", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return row != nil && row.Text("state_id") == "ended" && row.Text("ended_id") == "refused"
	})
}

func (self *App) StopName(computer *App, address string) {
	self.t.Helper()
	host := strings.TrimPrefix(address, "https://")
	if self.ur != nil {
		label, _, _ := strings.Cut(host, ".")
		self.Ur("bridge", "public-tls", "--stop", label)
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	open := names.Await("the name", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return row != nil && row.Bool("can_stop")
	})
	names.Act("StopName", open.Row("names", "host", host).Text("key"))
	names.Await("that the name is closed", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return row == nil || row.Text("state_id") == "ended"
	})
}

// Lets the people of addresses sign in to the name label, on the page of the name (BR5). It can be done on any device of the
// person's, as an access rule is.
func (self *App) InviteToName(label string, addresses ...string) {
	self.t.Helper()
	if self.ur != nil {
		self.setUrInvites(label, addresses)
		return
	}
	page := self.openName(label)
	defer page.Close()
	page.Act("AddInvites", strings.Join(addresses, ", "))
	page.Await("who is invited", func(page Snapshot) bool {
		return !slices.ContainsFunc(addresses, func(address string) bool { return page.Row("invites", "email", address) == nil })
	})
	self.saveName(page, "", true)
}

// Takes the invitation of address back. rest are the ones who stay: ur is told the whole list.
func (self *App) WithdrawFromName(label string, address string, rest ...string) {
	self.t.Helper()
	if self.ur != nil {
		self.setUrInvites(label, rest)
		return
	}
	page := self.openName(label)
	defer page.Close()
	page.Await("who is invited", func(page Snapshot) bool { return page.Row("invites", "email", address) != nil })
	page.Act("RemoveInvite", address)
	page.Await("the list without them", func(page Snapshot) bool { return page.Row("invites", "email", address) == nil })
	self.saveName(page, "", true)
}

func (self *App) setUrInvites(label string, addresses []string) {
	self.t.Helper()
	args := []string{"bridge", "public-tls", "--rules", label}
	for _, address := range addresses {
		args = append(args, "--invite="+address)
	}
	if shown := self.UrAnswering([]typed{urYes}, args...); strings.Contains(shown, "warning: ") {
		self.t.Fatalf("ur doesn't write who is invited: %s", shown)
	}
}

// The page of the name label, where the person may change its rules.
func (self *App) openName(label string) *View {
	self.t.Helper()
	page := self.Open("BridgeSignIn", label, 443)
	page.Await("who may come", func(page Snapshot) bool { return page.Bool("can_edit_rules") && page.Text("audience_id") == "invited" })
	return page
}

// Saves what was edited, after its review, or says no there and drops it. host is the name that a wider rule asks a yes for, ""
// where none does.
func (self *App) saveName(page *View, host string, answer bool) {
	self.t.Helper()
	page.Await("that it can be saved", func(page Snapshot) bool { return page.Bool("can_save") })
	page.Act("OpenSave")
	id := page.Await("what the save does", func(page Snapshot) bool { return page.Text("save.state_id") == "confirm" }).Number("save.id")
	if !answer {
		page.Act("CloseSave", id)
		page.Act("RevertEdits")
		page.Await("the rules as they were", func(page Snapshot) bool { return page.at("save") == nil && !page.Bool("edited") })
		return
	}
	approved := false
	for end := time.Now().Add(waitTimeout); ; {
		page.Act("ConfirmSave", id)
		ended := page.Await("what comes of the save", func(page Snapshot) bool {
			return slices.Contains([]string{"approval", "done", "failed", "changed"}, page.Text("save.state_id"))
		})
		switch {
		case ended.Text("save.state_id") == "done":
			if approved != (host != "") {
				self.t.Errorf("%s asks for a yes to a wider rule: %t, of %q", self.Name, approved, host)
			}
			return
		case ended.Text("save.state_id") != "approval" || approved && !time.Now().Before(end):
			self.t.Fatalf("%s doesn't save who may come: %s", self.Name, ended)
		case !approved:
			if host == "" {
				self.t.Fatalf("%s asks for a yes to a rule that opens nothing: %s", self.Name, ended)
			}
			self.Approve("publish", host)
			approved, end = true, time.Now().Add(waitTimeout)
		default:
			// the yes is on its way to the computer that has the name
			time.Sleep(2 * time.Second)
		}
	}
}

// Opens path of the name at address, and all under it, to everybody. A no at the review leaves it.
func (self *App) OpenPathOfName(computer *App, port int, address string, path string, answer bool) {
	self.t.Helper()
	host := strings.TrimPrefix(address, "https://")
	label, _, _ := strings.Cut(host, ".")
	if self.ur != nil {
		routes := []string{"--route=/=required", "--route=" + path + "=public"}
		rules := append([]string{"bridge", "public-tls", "--rules", label}, routes...)
		if !answer {
			if shown, err := self.ur.enter(self.t.Context(), []typed{urNo}, rules...); err == nil {
				self.t.Fatalf("ur opens a path without the yes: %s", shown)
			}
			return
		}
		// the name's own grant has to say so too, and ur gives it that by publishing again
		if shown := self.UrAnswering([]typed{urYes}, rules...); !strings.Contains(shown, "every route requires sign-in until its device publishes it again") {
			self.t.Errorf("ur doesn't say that the path is still closed: %s", shown)
		}
		self.StopName(computer, address)
		again := append([]string{"bridge", "public-tls", label + ":127.0.0.1:" + strconv.Itoa(port), "--audience=invited", "--expires=1h"}, routes...)
		if shown := self.UrAnswering([]typed{urYes, self.unlocking(true)}, again...); !strings.Contains(shown, "published  "+address) {
			self.t.Fatalf("ur doesn't publish the name again with its open path: %s", shown)
		}
		return
	}
	page := self.openName(label)
	defer page.Close()
	page.Act("AddRoute", path)
	page.Await("the path, which asks for a sign-in", func(page Snapshot) bool { return page.Row("routes", "prefix", path).Text("mode_id") == "required" })
	page.Act("SetRouteMode", path, "public")
	page.Await("the path, open to everybody", func(page Snapshot) bool { return page.Row("routes", "prefix", path).Text("mode_id") == "public" })
	self.saveName(page, host, answer)
}

// Takes path's own rule away: it asks what the name asks. That opens nothing, so the review is the only question.
func (self *App) ClosePathOfName(address string, path string) {
	self.t.Helper()
	label, _, _ := strings.Cut(strings.TrimPrefix(address, "https://"), ".")
	if self.ur != nil {
		self.UrAnswering([]typed{urYes}, "bridge", "public-tls", "--rules", label, "--route=/=required")
		return
	}
	page := self.openName(label)
	defer page.Close()
	page.Await("the path", func(page Snapshot) bool { return page.Row("routes", "prefix", path) != nil })
	page.Act("RemoveRoute", path)
	page.Await("the paths without it", func(page Snapshot) bool { return page.Row("routes", "prefix", path) == nil })
	self.saveName(page, "", true)
}

// What a browser got.
type visited struct {
	Status   int    `json:"status"`
	Location string `json:"location"`
	Body     string `json:"body"`
	Refused  string `json:"refused"`
}

// This person opens address in a browser of theirs, which keeps its cookies.
func (self *App) visit(address string, from string) visited {
	self.t.Helper()
	return askWorld[visited](self.t, self.world, "/web/visit", url.Values{"url": {address}, "from": {from}, "browser": {self.Address}})
}

// Opens address and signs in with URnetwork where it asks for that: what the person sees in the end, or our site's no.
func (self *App) Visit(address string) (seen visited, refused string) {
	self.t.Helper()
	seen = self.visit(address, "none")
	login, err := url.Parse(seen.Location)
	if err != nil || seen.Status != http.StatusFound || login.Path != "/oauth/authorize" {
		return seen, ""
	}
	// the page of our site hands on what the name asked for
	asks := map[string]any{}
	for name, values := range login.Query() {
		asks[name] = values[0]
		if name == "ur_invite" {
			asks[name] = values
		}
	}
	credential := self.siteSignIn()
	for _, path := range []string{"/oauth/consent", "/oauth/authorize"} {
		answer := struct {
			RedirectUri string `json:"redirect_uri"`
			Error       string `json:"error"`
		}{}
		if status, said := self.siteAnswer(path, credential, asks, &answer); status != http.StatusOK || answer.Error != "" {
			return visited{}, strconv.Itoa(status) + " " + said
		}
		if answer.RedirectUri != "" {
			back := self.visit(answer.RedirectUri, "cross-site")
			next, err := url.Parse(back.Location)
			if err != nil || back.Status != http.StatusFound {
				self.t.Fatalf("the name doesn't take the sign-in: %+v", back)
			}
			return self.visit(login.Query().Get("client_id")+next.Path, "cross-site"), ""
		}
	}
	self.t.Fatalf("our site sends nobody back to %s", address)
	return visited{}, ""
}

// The sites that this person signed in to with URnetwork, as their app lists them.
func (self *App) AwaitSite(address string, listed bool) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAsPerson(nil, "account", "apps"); strings.Contains(shown, address) != listed {
			self.t.Fatalf("ur lists %s: %t, of %s", address, !listed, shown)
		}
		return
	}
	page := self.Open("ConnectedApps")
	defer page.Close()
	page.Await("the sites", func(page Snapshot) bool {
		return page.Text("read.state") != "loading" && (page.Row("rows", "key", address) != nil) == listed
	})
}

// Has the site forgotten, or with a no leaves it.
func (self *App) ForgetSite(address string, answer bool) {
	self.t.Helper()
	if self.ur != nil {
		says, does := urNo, "nothing changed"
		if answer {
			says, does = urYes, "forgot "+address
		}
		if shown := self.UrAsPerson([]typed{says}, "account", "apps", "end", address); !strings.Contains(shown, does) {
			self.t.Fatalf("ur account apps end, answered %t: %s", answer, shown)
		}
		return
	}
	page := self.Open("ConnectedApps")
	defer page.Close()
	page.Await("the site", func(page Snapshot) bool { return page.Row("rows", "key", address) != nil })
	page.Act("OpenSite", address)
	page.Await("the site's page", func(page Snapshot) bool { return page.Text("site.key") == address && page.Bool("site.can_forget") })
	page.Act("OpenChange", "forget")
	change := page.Await("the question", func(page Snapshot) bool { return page.Text("change.state_id") == "confirm" }).Number("change.id")
	if !answer {
		page.Act("CloseChange", change)
		page.Await("that the question is gone", func(page Snapshot) bool { return page.at("change") == nil })
		return
	}
	page.Act("ConfirmChange", change)
	page.Await("that it is forgotten", func(page Snapshot) bool {
		return page.Text("change.state_id") == "done" || page.Row("rows", "key", address) == nil
	})
}
