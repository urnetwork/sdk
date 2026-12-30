//go:build sidecar_alone

package alone

// browsers_test.go -- a web browser on the person's computer with our extension in it: it starts the app's program, or ur, as
// its manifest says, and speaks to it as a browser does. The extension's own part, what it sees of a page, is tested in its
// repository.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/nativehost"
)

type webBrowser struct {
	app *App
	// what the extension keeps
	id string
	// the daemon of ur's for which the system's prompt stands (prompts)
	prompted *exec.Cmd
}

// Whether a browser on this device can ask the app: a phone's and ur.io's own page have no program that it could start.
func (self *App) servesBrowsers() bool {
	return slices.Contains([]string{"mac", "windows", "linux", "ur"}, self.Name)
}

func (self *App) OpenWebBrowser() *webBrowser {
	return &webBrowser{app: self}
}

// The program that the browser's manifest names, with what the browser gives it.
func (self *webBrowser) host(ctx context.Context) *exec.Cmd {
	self.app.t.Helper()
	ids, err := nativehost.PublishedIds()
	if err != nil {
		self.app.t.Fatal(err)
	}
	origin := "chrome-extension://" + ids.Chrome[0] + "/"
	if self.app.ur != nil {
		return self.app.ur.command(ctx, "native-host", origin)
	}
	config, err := json.Marshal(map[string]any{"app": self.app.kind, "directory": self.app.directory})
	if err != nil {
		self.app.t.Fatal(err)
	}
	command := exec.CommandContext(ctx, self.app.program, sidecar.AppNativeHostArgument, origin)
	if self.app.Name == "mac" {
		// a manifest on macOS names a program and no argument
		command = exec.CommandContext(ctx, self.app.program, origin)
	}
	command.Env, command.Dir = append(self.app.environment(), "URNETWORK_ALONE_APP="+string(config)), self.app.directory
	return command
}

// The daemon of ur's asks through the system's prompt where no terminal of its person's is there.
func (self *webBrowser) prompts() {
	self.app.begin()
	if self.app.ur != nil && self.prompted != self.app.ur.daemon {
		self.prompted = self.app.ur.daemon
		self.app.showUnlocks(&process{command: self.app.ur.daemon, ended: self.app.ur.ended})
	}
}

// One request of the extension's, and its answer. A host that says nothing or an error is none.
func (self *webBrowser) ask(method string, params map[string]any) Snapshot {
	self.app.t.Helper()
	ctx, cancel := context.WithTimeout(self.app.t.Context(), waitTimeout)
	defer cancel()
	if params == nil {
		params = map[string]any{}
	}
	if self.id != "" {
		params["browser_id"] = self.id
	}
	message, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		self.app.t.Fatal(err)
	}
	host := self.host(ctx)
	stdin, err := host.StdinPipe()
	if err != nil {
		self.app.t.Fatal(err)
	}
	stdout, err := host.StdoutPipe()
	if err != nil {
		self.app.t.Fatal(err)
	}
	if err := host.Start(); err != nil {
		self.app.t.Fatal(err)
	}
	frame, err := []byte(nil), nativehost.WriteFrame(stdin, message)
	if err == nil {
		frame, err = nativehost.ReadFrame(stdout, nativehost.MaxFrameByteCount)
	}
	stdin.Close()
	io.Copy(io.Discard, stdout)
	host.Wait()
	answer := &struct {
		Result Snapshot        `json:"result"`
		Error  json.RawMessage `json:"error"`
	}{}
	if err == nil {
		err = json.Unmarshal(frame, answer)
	}
	if err == nil && answer.Result == nil {
		err = errors.New(string(answer.Error))
	}
	if err != nil {
		self.app.t.Fatalf("%s gives the browser no answer to %s: %v", self.app.Name, method, err)
	}
	return answer.Result
}

// The person presses "Connect Burner" in the extension: the number that it shows.
func (self *webBrowser) Connect() (number string) {
	self.app.t.Helper()
	state := self.ask(sidecar.DaemonMethodMailBrowserPair, nil)
	if state.Text("state") != sidecar.MailBrowserWaiting || state.Text("browser_id") == "" || state.Text("code") == "" {
		self.app.t.Fatalf("%s lets no browser ask: %s", self.app.Name, state)
	}
	self.id = state.Text("browser_id")
	return state.Text("code")
}

// Whether the extension says that it is connected.
func (self *webBrowser) Connected() bool {
	self.app.t.Helper()
	return self.ask(sidecar.DaemonMethodMailBrowserState, nil).Text("state") == sidecar.MailBrowserPaired
}

// The logins that the extension shows beside a form at site, by their user names, and why there are none.
func (self *webBrowser) Logins(site string, field string) (logins map[string]string, refused string) {
	self.app.t.Helper()
	answer := self.ask(sidecar.DaemonMethodMailBrowserLogins, map[string]any{"origin": site, "field": field})
	logins = map[string]string{}
	for _, login := range answer.List("logins") {
		logins[login.Text("username")] = login.Text("entry_id")
	}
	return logins, answer.Text("refused")
}

// The person picks a login beside a form at site: the password that the page gets, "" with why it gets none.
func (self *webBrowser) Fill(site string, login string) (password string, refused string) {
	self.app.t.Helper()
	self.prompts()
	answer := self.ask(sidecar.DaemonMethodMailBrowserFill, map[string]any{"origin": site, "entry_id": login, "field": "password"})
	filled, err := base64.StdEncoding.DecodeString(answer.Text("password"))
	if err != nil {
		self.app.t.Fatal(err)
	}
	return string(filled), answer.Text("refused")
}

// Account and Settings > Web browsers: the person allows the browser that shows number, or their unlock says no.
func (self *App) AllowWebBrowser(number string) (allowed bool) {
	self.t.Helper()
	if self.ur != nil {
		unlocks := self.Person(Ask{Kind: "unlock", Act: "browser", Subject: number})
		if listed := self.Ur("burner", "browsers"); !strings.Contains(listed, number) {
			self.t.Fatalf("ur doesn't show the browser's number: %s", listed)
		}
		_, err := self.ur.enter(self.t.Context(), []typed{self.unlocking(unlocks)}, "burner", "browsers", "allow", strings.ReplaceAll(number, " ", ""))
		return err == nil
	}
	page := self.Open("Browsers")
	defer page.Close()
	asking := func(shown Snapshot) Snapshot {
		for _, browser := range shown.List("waiting") {
			if browser.Text("code") == number {
				return browser
			}
		}
		return nil
	}
	shown := page.Await("the browser's number", func(shown Snapshot) bool { return asking(shown).Bool("can_act") })
	id := asking(shown).Text("id")
	page.Act("Allow", id)
	shown = page.Await("the end of the unlock", func(shown Snapshot) bool {
		browser := asking(shown)
		return browser == nil || browser.Text("act") == "allow" && browser.Bool("can_act")
	})
	return slices.ContainsFunc(shown.List("browsers"), func(browser Snapshot) bool { return browser.Text("id") == id })
}

// The same page: the person takes the right back from every browser.
func (self *App) RemoveWebBrowsers() {
	self.t.Helper()
	if self.ur != nil {
		for _, line := range strings.Split(self.Ur("burner", "browsers"), "\n") {
			if id, _, listed := strings.Cut(line, "  "); listed {
				self.Ur("burner", "browsers", "remove", id)
			}
		}
		return
	}
	page := self.Open("Browsers")
	defer page.Close()
	shown := page.Await("the browsers", func(shown Snapshot) bool { return len(shown.List("browsers")) != 0 })
	for _, browser := range shown.List("browsers") {
		page.Act("Remove", browser.Text("id"))
	}
	page.Await("no browser", func(shown Snapshot) bool {
		return shown.Text("read.state") != "loading" && len(shown.List("browsers")) == 0
	})
}

// The small window over any program (Find a login): the person types a few letters, picks the one login that fits and copies
// its password, "" where their unlock says no. seconds is when it leaves the clipboard.
func (self *App) FindLoginAndCopy(typed string) (password string, seconds int) {
	self.t.Helper()
	window := self.Open("QuickLogin")
	defer window.Close()
	window.Act("SetQuery", typed)
	shown := window.Await("the login", func(shown Snapshot) bool { return shown.Text("query") == typed && len(shown.List("logins")) == 1 })
	// a no leaves the window as it was before, so the end is told by the question
	asked, person := atomic.Bool{}, self.Person
	self.Person = func(ask Ask) bool {
		asked.Store(true)
		return person(ask)
	}
	defer func() { self.Person = person }()
	window.Act("Use", shown.List("logins")[0].Text("entry_id"), "password", "copy")
	shown = window.Await("the unlock", func(shown Snapshot) bool { return shown.Number("unlock") != 0 || asked.Load() })
	if number := int64(shown.Number("unlock")); number != 0 {
		window.Act("Unlocked", number, self.Person(Ask{Kind: "unlock", Act: "password", Subject: typed}))
	}
	shown = window.Await("the end of the unlock", func(shown Snapshot) bool {
		return asked.Load() && shown.Number("unlock") == 0 && shown.Text("task.state") != "running"
	})
	if shown.Text("task.state") != "done" {
		return "", 0
	}
	use := &struct {
		Text         string `json:"text"`
		Secret       bool   `json:"secret"`
		ClearSeconds int    `json:"clear_seconds"`
	}{}
	window.Read("TakeUse", use)
	if use.Text != "" && !use.Secret {
		self.t.Errorf("%s has the clipboard's history keep a password", self.Name)
	}
	return use.Text, use.ClearSeconds
}
