//go:build sidecar_alone

package alone

// people_test.go -- more than one device, and more than one person. Each is an app of its own beside the first, in a process
// of its own. They know nothing of each other here: what passes between them is what people read to each other from their
// screens, and an invitation that one sends the other.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// How many days a recovery code waits before it counts, and one more.
const recoveryDays = 4

// Another app on a device of its own, with nobody signed in.
func (self *App) Beside(name string) *App {
	self.t.Helper()
	at := slices.IndexFunc(appKinds, func(kind appKind) bool { return kind.name == name })
	if at < 0 {
		self.t.Fatalf("no app is called %q", name)
	}
	other := appKinds[at].on(self.t, self.world, self.home)
	other.start()
	self.t.Cleanup(other.end)
	return other
}

// The next kind of app. Over all apps, each kind is once the one and once the other of a pair.
func (self *App) next() string {
	at := slices.IndexFunc(appKinds, func(kind appKind) bool { return kind.name == self.kind })
	return appKinds[(at+1)%len(appKinds)].name
}

// Signs in to the account that the person of made made in it, as the same person.
func (self *App) SignIn(made *App) {
	self.t.Helper()
	self.NetworkId, self.Address, self.password = made.NetworkId, made.Address, made.password
	if self.ur != nil {
		self.connectUr(self.NetworkId)
		return
	}
	self.must(&request{Op: "sign_in", Args: []any{map[string]string{"address": self.Address, "password": self.password}}})
}

// The device is gone for good, with all that was on it.
func (self *App) Lose() {
	self.t.Helper()
	if self.ur != nil {
		self.ur.kill()
	} else {
		self.kill()
	}
	entries, err := os.ReadDir(self.directory)
	if err != nil {
		self.t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == filepath.Base(self.logPath()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(self.directory, entry.Name())); err != nil {
			self.t.Fatal(err)
		}
	}
}

// The person puts the app away, days pass, and they open it again.
func (self *App) AfterDays(days int) {
	self.t.Helper()
	self.Quit()
	self.world.pass(self.t, days)
	self.start()
}

// Lets days pass for the server and for each app that starts from now on. No wait is shortened, and none is skipped for one
// of them alone.
func (self *World) pass(t *testing.T, days int) (passed int) {
	t.Helper()
	passed, err := strconv.Atoi(self.ask(t, "/pass", url.Values{"days": {strconv.Itoa(days)}}))
	if err != nil {
		t.Fatal(err)
	}
	return passed
}

func isWaiting(standing Snapshot) bool {
	return standing.Text("state_id") == "waiting" || standing.Text("state") == "waiting"
}

// A device that signed in to a network with another device in it: it waits to be let in, and shows its number.
func (self *App) AwaitWaiting() (number string) {
	self.t.Helper()
	if self.ur != nil {
		const says = "Its safety number:\n"
		for end := time.Now().Add(waitTimeout); ; time.Sleep(time.Second) {
			shown, _ := self.ur.enter(self.t.Context(), nil, "status")
			if _, rest, found := strings.Cut(shown, says); found {
				return digits(rest)[:60]
			}
			if !time.Now().Before(end) {
				self.t.Fatalf("ur doesn't say that it waits: %s", shown)
			}
		}
	}
	page := self.openWaiting()
	shown := page.Await("its number", func(page Snapshot) bool {
		return page.Text("state_id") == "waiting" && len(digits(page.Text("safety_number"))) == 60
	})
	page.Close()
	return digits(shown.Text("safety_number"))
}

// The page of a device that waits. Windows' and Linux's app first asks whether to be set up at all.
func (self *App) openWaiting() *View {
	self.t.Helper()
	standing := self.awaitStanding("to wait", func(standing Snapshot) bool {
		return isWaiting(standing) || isNotPaired(standing)
	})
	if !isWaiting(standing) {
		self.must(&request{Op: "act", On: "app", Name: "Pair"})
		self.awaitStanding("to wait", isWaiting)
	}
	return self.Open("Waiting")
}

func digits(text string) string {
	text, _, _ = strings.Cut(text, "Let it in")
	return strings.Map(func(letter rune) rune {
		if '0' <= letter && letter <= '9' {
			return letter
		}
		return -1
	}, text)
}

// What a person types on a computer with ur to let this waiting device in, as its own page says.
func (self *App) urCommand() []string {
	self.t.Helper()
	if self.ur != nil {
		status, err := self.ur.status(self.t.Context())
		if err != nil || len(status.Networks) != 1 || status.Networks[0].SidecarId == "" {
			self.t.Fatalf("ur says nothing of its device: %+v (%v)", status, err)
		}
		return []string{"approve", "device", status.Networks[0].SidecarId}
	}
	page := self.openWaiting()
	defer page.Close()
	command := strings.Fields(page.Await("the command for ur", func(page Snapshot) bool { return page.Text("ur_command") != "" }).Text("ur_command"))
	return command[1:]
}

// Lets a waiting device in, once the person saw the same number on both. The number that they compare is number.
func (self *App) LetIn(other *App, number string) {
	self.t.Helper()
	self.decideDevice(other, number, true)
}

// The person sees another number here than on the device, and says so.
func (self *App) TurnAway(other *App, number string) {
	self.t.Helper()
	self.decideDevice(other, number, false)
}

func (self *App) decideDevice(other *App, number string, letsIn bool) {
	self.t.Helper()
	compare := func(shown string) {
		self.t.Helper()
		if shown = digits(shown); shown != number {
			self.t.Fatalf("%s shows the number %s, and the waiting %s %s", self.Name, shown, other.Name, number)
		}
	}
	switch {
	case self.ur != nil:
		answers := []typed{{prompt: "[y/N] ", answer: "n"}}
		if letsIn {
			answers = self.signs()
		}
		shown := self.UrAnswering(answers, other.urCommand()...)
		if strings.Contains(shown, "It is the first device of "+other.Address) != self.invited(other) {
			self.t.Fatalf("ur doesn't say whose the device of %s is: %s", other.Address, shown)
		}
		_, rest, found := strings.Cut(shown, "Approve only if every digit matches:\n")
		if !found {
			self.t.Fatalf("ur shows no number to compare: %s", shown)
		}
		rest, _, _ = strings.Cut(rest, "approve it?")
		compare(rest)
	case self.Name == "browser":
		page := self.Open("Approvals")
		defer page.Close()
		// a request of the person's own agent or computer may stand there too
		waits := page.Await("the device that waits", func(page Snapshot) bool { return page.Row("rows", "kind_id", "admission") != nil })
		page.Act("Open", waits.Row("rows", "kind_id", "admission").Text("key"))
		detail := page.Await("its number", func(page Snapshot) bool { return page.Text("detail.safety_number") != "" })
		compare(detail.Text("detail.safety_number"))
		decision, more := "deny", map[string]any{}
		if letsIn {
			page.Act("SetCompared", detail.Number("detail.version"), true)
			decision, more = "approve", map[string]any{"safetyNumber": detail.Text("detail.safety_number")}
		}
		answered := ""
		if err := json.Unmarshal(self.must(&request{Op: "decide", Args: []any{detail.Text("detail.approval_id"), decision, more}}), &answered); err != nil || answered != "" {
			self.t.Fatalf("the page's %s of the device ended with %q (%v)", decision, answered, err)
		}
	default:
		page := self.openWaitingRequest(other)
		defer page.Close()
		request := page.Await("its number", func(page Snapshot) bool { return len(page.Texts("request.safety_number")) != 0 })
		compare(strings.Join(request.Texts("request.safety_number"), ""))
		if !letsIn {
			page.Act("SayMismatch", request.Number("request.id"))
			page.Await("that it stays out", func(page Snapshot) bool {
				return page.Text("request.state_id") == "mismatch" || page.at("request") == nil
			})
			return
		}
		self.sayYes(page, request, other)
		end := page.Await("that it is let in", func(page Snapshot) bool {
			return page.Text("approved_id") != "" || page.Text("request.error_id") != ""
		})
		if letIn := map[bool]string{true: "invited", false: "own"}[self.invited(other)]; end.Text("approved_id") != letIn {
			self.t.Fatalf("%s doesn't let the device in as one that is %s: %s", self.Name, letIn, end)
		}
	}
}

// Whether other is somebody else, whom this person invited, and no further device of their own: one that came in by a key of
// this person's was never signed in to.
func (self *App) invited(other *App) bool {
	return other.Address != "" && other.Address != self.Address
}

// The yes on the page of other's request. Where other is a browser, the page takes one only after it showed what the code
// that the site sends can do there, and for no other device it says so.
func (self *App) sayYes(page *View, request Snapshot, other *App) {
	self.t.Helper()
	id, browser := request.Number("request.id"), other.Name == "browser"
	if (request.Text("request.browser_note_text") != "") != browser || request.Bool("request.can_approve") == browser {
		self.t.Fatalf("%s asks for the yes to %s as %s", self.Name, other.Name, request)
	}
	if browser {
		page.Act("SayBrowserNoteShown", id)
		page.Await("that a browser can be let in", func(page Snapshot) bool { return page.Bool("request.can_approve") })
	}
	page.Act("Approve", id)
}

// Whether this app's yes to another device takes the computer's own unlock, and not a key's: ur's, and that of an app whose
// daemon asks (showUnlocks).
func (self *App) letsInWithTheUnlock() bool {
	return slices.Contains([]string{"ur", "windows", "linux"}, self.Name)
}

// The yes to other without the computer's unlock, as a program gives it that knows no password.
func (self *App) LetInWithoutTheUnlock(other *App) {
	self.t.Helper()
	if self.ur != nil {
		answers := []typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(false)}
		if shown, err := self.ur.enter(self.t.Context(), answers, other.urCommand()...); err == nil {
			self.t.Fatalf("ur lets %s in without the computer's unlock: %s", other.Name, shown)
		}
		return
	}
	asked, person := make(chan struct{}, 8), self.Person
	self.Person = func(ask Ask) bool {
		if ask.Kind == "unlock" {
			asked <- struct{}{}
			return false
		}
		return person(ask)
	}
	defer func() { self.Person = person }()
	page := self.openWaitingRequest(other)
	defer page.Close()
	request := page.Await("its number", func(page Snapshot) bool { return len(page.Texts("request.safety_number")) != 0 })
	self.sayYes(page, request, other)
	select {
	case <-asked:
	case <-time.After(waitTimeout):
		self.t.Fatalf("%s asks for no unlock before it lets a device in", self.Name)
	}
	page.Await("that the request stands as before", func(page Snapshot) bool {
		return page.Text("request.state_id") == "confirm" && page.Text("request.error_id") == "" && page.Text("approved_id") == ""
	})
}

// The page of the one device that waits to be let in here, opened as a person comes to it: their own from the list of their
// devices, and that of somebody whom they invited from the Team's page, which says who it is.
func (self *App) openWaitingRequest(other *App) *View {
	self.t.Helper()
	if self.invited(other) {
		page, key := self.Open("TeamWaiting"), ""
		page.Await("the device of "+other.Address, func(page Snapshot) bool {
			for _, row := range page.List("rows") {
				if row.Text("invited_email") == other.Address {
					key = row.Text("key")
				}
			}
			return key != ""
		})
		page.Act("OpenRequest", key)
		return page
	}
	list := self.Open("WaitingDevices")
	defer list.Close()
	rows := list.Await("the device that waits", func(page Snapshot) bool { return len(page.List("rows")) != 0 }).List("rows")
	list.Act("Open", rows[0].Text("key"))
	opened := list.Await("the device's request", func(page Snapshot) bool { return page.Text("approval_id") != "" || page.Text("error_id") != "" })
	page := self.Open("TeamWaiting")
	page.Act("OpenDevice", opened.Text("approval_id"), opened.Text("approval_key"))
	return page
}

// The person types their 12 words into the page of a waiting device.
func (self *View) EnterWords(words []string) {
	self.app.t.Helper()
	self.Act("EnterCode", base64.StdEncoding.EncodeToString([]byte(strings.Join(words, " "))))
}

// ur login --recover with the 12 words. It offers new ones, since these were typed into a device, and the person says no.
func (self *App) urRecover(words []string) (shown string) {
	self.t.Helper()
	answers := []typed{{prompt: "recovery code (12 words): ", answer: strings.Join(words, " ")}, {prompt: "[y/N] ", answer: "n", optional: true}}
	return self.UrAnswering(answers, "login", "--recover")
}

// What ur logout asks before it deletes a storage that no other device has.
const urDeletesStorage = "delete the storage on this device for good? [y/N] "

// The person signs this device out, and deletes the network's storage where it is on this device alone and they mean it.
func (self *App) SignOut(deletesStorage bool) {
	self.t.Helper()
	switch {
	case self.ur != nil:
		answers := []typed{{prompt: "[y/N] ", answer: "y"}}
		if deletesStorage {
			// asked apart, and only where the storage is on this device alone
			answers = append([]typed{{prompt: urDeletesStorage, answer: "y", optional: true}}, answers...)
		}
		self.UrAnswering(answers, "logout")
	case self.Name == "browser":
		var storage string
		read := func(deletes bool) {
			self.t.Helper()
			storage = strings.Trim(string(self.must(&request{Op: "sign_out", Args: []any{deletes}})), `"`)
		}
		if read(false); storage == "own" && deletesStorage {
			read(true)
		}
		if storage != "" {
			self.t.Fatalf("the browser stays signed in: its storage is %s", storage)
		}
	default:
		page := self.Open("SignOut")
		page.Act("Ask")
		// where nothing here would be lost it asks nothing, and signs out at once
		asks := page.Await("its question", func(page Snapshot) bool {
			return !slices.Contains([]string{"", "reading", "signing_out"}, page.Text("step_id"))
		})
		if asks.Text("step_id") == "ask" {
			page.Act("SignOut", asks.Number("version"))
			asks = page.Await("what comes of it", func(page Snapshot) bool {
				return !slices.Contains([]string{"ask", "signing_out"}, page.Text("step_id"))
			})
		}
		if asks.Text("step_id") == "storage" && deletesStorage {
			// a tap in the first second after the question came isn't taken
			time.Sleep(1500 * time.Millisecond)
			page.Act("DeleteStorageAndSignOut", asks.Number("version"))
			asks = page.Await("what comes of it", func(page Snapshot) bool {
				return !slices.Contains([]string{"storage", "signing_out"}, page.Text("step_id"))
			})
		}
		if asks.Text("step_id") != "done" {
			self.t.Fatalf("%s doesn't sign out: %s", self.Name, asks)
		}
		self.must(&request{Op: "signed_out"})
	}
}

// Makes a git repository of the person's own on the storage page, which shows by its name what the storage still has later.
func (self *App) MakeRepository(name string) {
	self.t.Helper()
	self.makeRepository(name, false)
}

// As MakeRepository, with "Show it to your team".
func (self *App) MakeTeamRepository(name string) {
	self.t.Helper()
	self.makeRepository(name, true)
}

func (self *App) makeRepository(name string, forTeam bool) {
	self.t.Helper()
	if self.ur != nil {
		args := []string{"repo", "create", name}
		if forTeam {
			args = append(args, "--team")
		}
		self.Ur(args...)
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	page.Await("New repository", func(page Snapshot) bool { return page.Bool("repositories.can_make") })
	page.Act("MakeRepository", name, forTeam)
	page.Await("the repository "+name, func(page Snapshot) bool { return hasRepository(page, name) })
}

// Waits until the storage page lists the repository by its name, which only this network's keys open.
func (self *App) AwaitRepository(name string) {
	self.t.Helper()
	if self.ur != nil {
		for end := time.Now().Add(waitTimeout); ; time.Sleep(time.Second) {
			shown, _ := self.ur.enter(self.t.Context(), nil, "repo", "ls")
			if strings.Contains(shown, name) {
				return
			}
			if !time.Now().Before(end) {
				self.t.Fatalf("ur doesn't list the repository %s: %s", name, shown)
			}
		}
	}
	page := self.Open("Storage")
	defer page.Close()
	page.Await("the repository "+name, func(page Snapshot) bool { return hasRepository(page, name) })
}

func hasRepository(page Snapshot, name string) bool {
	return slices.ContainsFunc(page.List("repositories.rows"), func(row Snapshot) bool {
		return row.Text("name") == name && !row.Bool("unfinished")
	})
}

// The person's other device by its id, as ur names it: one that waits, one that is in, and one that was in as it quit.
func (self *App) sidecarId() string {
	self.t.Helper()
	switch {
	case self.isOff():
		if self.lastSidecarId == "" {
			self.t.Fatalf("%s quit before anybody asked for its id", self.Name)
		}
	case self.ur != nil:
		command := self.urCommand()
		self.lastSidecarId = command[len(command)-1]
	default:
		if err := json.Unmarshal(self.must(&request{Op: "device_id"}), &self.lastSidecarId); err != nil || self.lastSidecarId == "" {
			self.t.Fatalf("%s says nothing of its own device (%v)", self.Name, err)
		}
	}
	return self.lastSidecarId
}

// Whether the app was started, and has ended.
func (self *App) isOff() bool {
	ended := make(<-chan struct{})
	switch {
	case self.ur != nil:
		ended = self.ur.ended
	case self.running != nil:
		ended = self.running.ended
	}
	select {
	case <-ended:
		return true
	default:
		return false
	}
}

// Waits until the app says that another device took this one away.
func (self *App) AwaitRemoved() {
	self.t.Helper()
	if self.ur != nil {
		self.ur.awaitStatus(self.t, "to be removed", func(status *urStatus) bool {
			for _, network := range status.Networks {
				if network.NetworkId == self.NetworkId {
					return network.State == "revoked"
				}
			}
			return true
		})
		return
	}
	self.awaitStanding("to be removed", func(standing Snapshot) bool {
		return standing.Text("state_id") == "revoked" || standing.Text("reason_id") == "revoked" ||
			standing.Text("reason") == "revoked" || standing.Text("state") == "revoked"
	})
}

// Does something until is says that it is so.
func (self *App) Until(what string, is func() bool) {
	self.t.Helper()
	for end := time.Now().Add(waitTimeout); !is(); time.Sleep(5 * time.Second) {
		if !time.Now().Before(end) {
			self.t.Fatalf("%s: still not %s; seen last: %s", self.Name, what, self.lastSeen())
		}
	}
}

// The set-up on the free plan. The device holds the network's storage itself, which its page says before it starts, so no
// words come first: they are made after it, for the person who will need them with an export.
func (self *App) SetUpWithCode() (words []string) {
	self.t.Helper()
	if self.ur != nil {
		return self.setUpUr()
	}
	self.setUpWithoutCode()
	return self.CreateCode()
}

// The same up to the words, which the person doesn't ask for: they have no code.
func (self *App) setUpWithoutCode() {
	self.t.Helper()
	if self.ur != nil {
		if network := self.ur.network; network != "" {
			self.connectUr(network)
		}
		self.ur.awaitOnline(self.t, self.NetworkId)
		return
	}
	self.awaitSetUpDue()
	page := self.Open("SetUp")
	intro := page.Await("the first page", func(page Snapshot) bool { return page.Text("state_id") == "intro" })
	if !intro.Bool("own_store") {
		self.t.Fatalf("%s doesn't say that this device will hold the storage: %s", self.Name, intro)
	}
	page.Act("SetUp")
	page.Await("that a code can be made", func(page Snapshot) bool { return page.Text("state_id") == "done" && page.Bool("can_create_code") })
	page.Close()
	self.AwaitOnline()
}

// Makes a recovery code on the page of the code, writes its 12 words down, and waits until the page says that it counts.
func (self *App) CreateCode() (words []string) {
	self.t.Helper()
	return self.createCode("on")
}

// As CreateCode, for a person whose code an admin of their Team approves first: their app says that it waits for that.
func (self *App) AskForCode() (words []string) {
	self.t.Helper()
	return self.createCode("approval")
}

// Waits until the page of the code says codeId of it.
func (self *App) AwaitCode(codeId string) {
	self.t.Helper()
	if self.ur != nil {
		self.ur.awaitStatus(self.t, "a code that is "+codeId, func(status *urStatus) bool {
			return len(status.Networks) == 1 && status.Networks[0].State == "online" && !status.Networks[0].Standing.NoCode &&
				status.Networks[0].Standing.CodeWaits == (codeId == "approval")
		})
		return
	}
	page := self.Open("SetUp")
	defer page.Close()
	page.Await("a code that is "+codeId, func(page Snapshot) bool { return page.Text("code_id") == codeId })
}

func (self *App) createCode(ends string) (words []string) {
	self.t.Helper()
	if self.ur != nil {
		words = self.ur.setUp(self.t, self.NetworkId)
		self.AwaitCode(ends)
		return words
	}
	page := self.Open("SetUp")
	defer page.Close()
	words = self.showWords(page)
	page.Act("WroteDown")
	end := page.Await("the end", func(page Snapshot) bool { return page.Text("state_id") == "done" && page.Text("code_id") != "unknown" })
	if end.Text("code_id") != ends || end.Text("error_id") != "" {
		self.t.Fatalf("%s says of the new code, not %s: %s", self.Name, ends, end)
	}
	return words
}

// An export that the person has on a drive of theirs, beside every device.
type Export struct {
	app *App
	// the drive's folder
	path string
}

// A new, empty folder of the person's own.
func (self *App) NewExport() *Export {
	self.t.Helper()
	return &Export{app: self, path: self.t.TempDir()}
}

// How the app names the folder: a phone's documents have no path.
func (self *Export) name(app *App) string {
	if app.Name == "android" {
		return "content://picked" + self.path
	}
	return self.path
}

// Exports the storage that this device holds into the folder, to the end.
func (self *App) Export(export *Export) {
	self.t.Helper()
	switch {
	case self.ur != nil:
		self.Ur("storage", "export", export.path)
	case self.Name == "browser":
		if saved := string(self.must(&request{Op: "save_export", Args: []any{export.path}})); saved == "0" {
			self.t.Fatal("the browser saves no part of the export")
		}
	default:
		page := self.Open("Storage")
		defer page.Close()
		page.Await("Export", func(page Snapshot) bool { return page.Bool("can_export") })
		page.Act("StartExport", export.name(self))
		end := page.Await("the export's end", func(page Snapshot) bool {
			return slices.Contains([]string{"done", "failed"}, page.Text("export.state_id"))
		})
		if end.Text("export.state_id") != "done" {
			self.t.Fatalf("%s doesn't export: %s", self.Name, end)
		}
	}
}

// The drive is pulled out, and its files are gone for every app until Return.
func (self *Export) PullOut() {
	self.app.t.Helper()
	if err := os.Rename(self.path, self.path+".away"); err != nil {
		self.app.t.Fatal(err)
	}
}

func (self *Export) Return() {
	self.app.t.Helper()
	if err := errors.Join(os.RemoveAll(self.path), os.Rename(self.path+".away", self.path)); err != nil {
		self.app.t.Fatal(err)
	}
}

// Picks the export on the page of the restore, which looks at it whole.
func (self *View) CheckExport(export *Export) {
	self.app.t.Helper()
	name := export.name(self.app)
	if self.app.Name == "browser" {
		parts, err := filepath.Glob(filepath.Join(export.path, "*.tar"))
		if err != nil || len(parts) == 0 {
			self.app.t.Fatalf("no part of the export is there: %v", err)
		}
		if err := json.Unmarshal(self.app.must(&request{Op: "pick_export", Args: []any{parts}}), &name); err != nil {
			self.app.t.Fatal(err)
		}
	}
	self.Act("Check", name)
}

// Whether the storage page lists the repository now, once it was read.
func (self *App) HasRepository(name string) bool {
	self.t.Helper()
	if self.ur != nil {
		return strings.Contains(self.Ur("repo", "ls"), name)
	}
	page := self.Open("Storage")
	defer page.Close()
	return hasRepository(page.Await("the repositories", func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("repositories.read.state")) && page.Text("repositories.read.stale") == "none"
	}), name)
}

// A waiting device comes in by the words alone: they are taken, days pass, and they are typed once more.
func (self *App) comeBack(words []string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.urRecover(words); !strings.Contains(shown, "recovery filed") {
			self.t.Fatalf("ur doesn't take the code: %s", shown)
		}
		self.AfterDays(recoveryDays)
		self.Until("let in", func() bool { return strings.Contains(self.urRecover(words), "recovered: this device is admitted") })
		self.AwaitOnline()
		return
	}
	page := self.openWaiting()
	page.Await("that a code can be entered", func(page Snapshot) bool { return page.Bool("can_enter_code") })
	page.EnterWords(words)
	sent := page.Await("that the code was taken", func(page Snapshot) bool {
		return slices.Contains([]string{"counts", "counts_by_holder"}, page.Text("code_id")) || page.Text("error_id") != ""
	})
	if sent.Text("error_id") != "" {
		self.t.Fatalf("%s doesn't take the code: %s", self.Name, sent)
	}
	page.Close()
	self.AfterDays(recoveryDays)
	page = self.openWaiting()
	page.Await("that the code counts now", func(page Snapshot) bool { return page.Text("state_id") == "let_in" && page.Bool("can_enter_code") })
	page.EnterWords(words)
	self.AwaitOnline()
}

// The person puts the app behind another one, and comes back to it.
func (self *App) Leave() { self.leave(false) }

func (self *App) Return() { self.leave(true) }

func (self *App) leave(back bool) {
	self.t.Helper()
	if self.ur == nil {
		self.must(&request{Op: "leave", Yes: back})
	}
}

// Takes the person's one other device away, on the page of their other devices.
func (self *App) RemoveOther(other *App, stolen bool) {
	self.t.Helper()
	self.removeOther(other, stolen, "")
}

// The same for a device that wrote settings: the person says whether they are kept ("keep" or "leave"). Nobody is asked about a
// device that is lost or stolen, nor on ur.io, which says that an app or ur can keep them.
func (self *App) RemoveOtherWithSettings(other *App, answer string) {
	self.t.Helper()
	self.removeOther(other, false, answer)
}

func (self *App) removeOther(other *App, stolen bool, keep string) {
	self.t.Helper()
	// the person had it until a moment ago
	heldAt := time.Now().Add(time.Duration(self.world.pass(self.t, 0))*24*time.Hour - time.Second)
	if self.ur != nil {
		args := []string{"devices", "revoke", other.sidecarId(), "--still-have"}
		if stolen {
			args = append(args[:3], "--compromise", "--since="+heldAt.UTC().Format(time.RFC3339))
		}
		answers := self.signs()
		if keep != "" {
			answers = append([]typed{{prompt: "[y/n] ", answer: map[string]string{"keep": "y", "leave": "n"}[keep]}}, answers...)
		}
		if shown := self.UrAnswering(answers, args...); !strings.Contains(strings.ToLower(shown), "revoked") {
			self.t.Fatalf("ur doesn't remove the device: %s", shown)
		}
		return
	}
	page := self.Open("OtherDevices")
	defer page.Close()
	shown := page.Await("the other device", func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool { return row.Bool("can_revoke") })
	})
	at := slices.IndexFunc(shown.List("rows"), func(row Snapshot) bool { return row.Bool("can_revoke") })
	page.Act("Choose", shown.List("rows")[at].Text("key"))
	asks := page.Await("whether the person still has it", func(page Snapshot) bool { return page.Text("revocation.step_id") == "reason" })
	if asks.Text("revocation.reason_id") != "" || asks.Bool("revocation.can_revoke") {
		self.t.Errorf("%s has an answer of its own to whether the device is still there: %s", self.Name, asks)
	}
	reason := "lost"
	if stolen {
		reason = "compromise"
	}
	page.Act("Answer", reason)
	if stolen {
		page.Await("since when it is gone", func(page Snapshot) bool { return page.Text("revocation.reason_id") == reason })
		page.Act("SetHeldAt", heldAt.UnixMilli())
	}
	page.Await("that it can say what goes", func(page Snapshot) bool { return page.Bool("revocation.can_preview") })
	page.Act("Preview", 0)
	plan := page.Await("what goes with it", func(page Snapshot) bool {
		return page.Bool("revocation.can_revoke") || page.Bool("revocation.asks_keep") || page.Text("revocation.refusal_id") != ""
	})
	if asks := plan.Bool("revocation.asks_keep"); asks != (keep != "" && self.Name != "browser") {
		self.t.Fatalf("%s asks whether to keep what the device wrote: %t: %s", self.Name, asks, plan)
	} else if asks {
		if plan.Text("revocation.keep_id") != "" || plan.Bool("revocation.can_revoke") || plan.Number("revocation.settings_at_millis") == 0 {
			self.t.Errorf("%s answers for the person, or has no settings to ask about: %s", self.Name, plan)
		}
		page.Act("SetKeep", keep)
		plan = page.Await("the answer", func(page Snapshot) bool {
			return page.Text("revocation.keep_id") == keep && page.Bool("revocation.can_revoke")
		})
	} else if keep != "" && !plan.Bool("revocation.keep_elsewhere") {
		self.t.Errorf("%s doesn't say that the settings can be kept elsewhere: %s", self.Name, plan)
	}
	if !plan.Bool("revocation.can_revoke") {
		self.t.Fatalf("%s can't take the device away: %s", self.Name, plan)
	}
	page.Act("Revoke", plan.Number("revocation.version"))
	end := page.Await("that it is gone", func(page Snapshot) bool {
		return page.Text("outcome_id") != "" || page.Text("revocation.refusal_id") != ""
	})
	if end.Text("outcome_id") != "done" {
		self.t.Fatalf("%s doesn't take the device away: %s", self.Name, end)
	}
}
