//go:build sidecar_alone

package alone

// apps_test.go -- the apps of a journey, and what a person does in each of them alike: sign up, pay, set up, quit and come back.

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// How long a journey waits for one thing.
const waitTimeout = 3 * time.Minute

// An app as people get it, and the program that stands for it. No app is left out of a journey: one without its program fails.
type appKind struct {
	// android and mac are the builds from our own site, android-play and mac-store those that a store sells
	name string
	// what a journey calls it, the same for both builds: App.Name
	app     string
	program string
}

var appKinds = []appKind{
	{name: "ios", app: "ios", program: "app-ios"},
	{name: "android", app: "android", program: "app-android"},
	{name: "android-play", app: "android", program: "app-android"},
	{name: "mac", app: "mac", program: "app-mac"},
	{name: "mac-store", app: "mac", program: "app-mac"},
	{name: "windows", app: "windows", program: "app-desktop"},
	{name: "linux", app: "linux", program: "app-desktop"},
	// the page's Worker in a real Chromium (browser/page.mjs)
	{name: "browser", app: "browser", program: "app-browser"},
	{name: "ur", app: "ur", program: "ur"},
}

// The app on an empty device with nobody signed in, not started yet. home is where its person lives.
func (self appKind) on(t *testing.T, world *World, home string) *App {
	app := &App{t: t, Name: self.app, kind: self.name, world: world, directory: t.TempDir(), home: home,
		program: filepath.Join(os.Getenv(programsEnv), self.program), Person: func(ask Ask) bool { return true }}
	if self.app == "ur" {
		app.ur = &urApp{program: app.program, directory: app.directory, begin: app.begin}
	}
	return app
}

// Runs journey in every app, each with an empty device and no account yet. The app starts at the journey's first step in it
// (begin): t.Parallel() is where a journey waits for its turn, and the apps of all that wait don't fit in a computer's memory.
func forEachApp(t *testing.T, journey func(t *testing.T, app *App)) {
	for _, kind := range appKinds {
		t.Run(kind.name, func(t *testing.T) {
			app := kind.on(t, openWorld(t), newHome())
			t.Cleanup(app.end)
			journey(t, app)
		})
	}
}

// One person's app on their only device.
type App struct {
	t *testing.T
	// ios, android, mac, windows, linux, browser or ur
	Name string
	// its build, one of appKinds' names
	kind string
	// Answers a prompt of the platform's: yes, unless a journey sets another person.
	Person func(ask Ask) bool
	// Goes to the page that the app opens in the person's browser: back is the address by which it returns to the app, "" where
	// it returned to the device by itself, and done is false where the person left it. While nil, a page stays open.
	Browse func(address string) (back string, done bool)
	// The account, once SignUp made it.
	NetworkId string
	Address   string
	password  string

	// where they live, which gives them an internet address of their own (newHome)
	home string
	// each agent that the person began, for what it still asks where a journey failed
	bots []*bot
	// the app as its store's test build (shell_test.go)
	testing bool
	// the person lets their network's storage stay here as they go to a Team (journey_deleted_from_team_test.go)
	leavesStorage bool

	// each page this app opened and each call made on it, for the list's check that the app's own screens do the same
	callsLock sync.Mutex
	// when its computer showed the prompts of the last minute for its unlock (unlockShows)
	unlockTimes []time.Time
	calls       []string

	// the pages that stand open, for what they show where a journey failed
	views []*View
	// how often the app has asked for the sign-in to the account since it started
	accountAsks int
	// what a page showed last, or ur, for a wait that ends without what it waits for
	saw string

	// the phone's system starts the app behind the others (wake_test.go)
	behind bool
	// how many wakes the phone has taken
	wakesSeen int

	world     *World
	directory string
	program   string
	// its first start, by begin or by start
	begun sync.Once
	// nil until then. Whoever needs the running app asks process().
	running *process
	ur      *urApp
	// the id that sidecarId answered last, for an app that quit
	lastSidecarId string
}

// A prompt of the platform's.
type Ask struct {
	Id      int64  `json:"id"`
	Kind    string `json:"kind"`
	Act     string `json:"act"`
	Subject string `json:"subject"`
}

type request struct {
	Id         int64           `json:"id"`
	Op         string          `json:"op"`
	On         string          `json:"on,omitempty"`
	View       int64           `json:"view,omitempty"`
	Name       string          `json:"name,omitempty"`
	Args       []any           `json:"args,omitempty"`
	After      json.RawMessage `json:"after,omitempty"`
	WaitMillis int64           `json:"wait_millis,omitempty"`
	Yes        bool            `json:"yes,omitempty"`
}

type answer struct {
	Id    int64           `json:"id"`
	Value json.RawMessage `json:"value"`
	Error string          `json:"error"`
	Ask   *Ask            `json:"ask"`
}

// The app while it runs.
type process struct {
	command *exec.Cmd
	stdin   io.WriteCloser
	ended   chan struct{}
	err     error
	// it was asked what holds in it (process_test.go)
	isAsked atomic.Bool

	stateLock sync.Mutex
	lastId    int64
	waiting   map[int64]chan *answer
}

func (self *process) hasEnded() bool {
	select {
	case <-self.ended:
		return true
	default:
		return false
	}
}

// The device's own surroundings. Nothing of the machine that runs the test is in them.
func (self *App) environment() []string {
	names := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8", "HOME=" + self.directory, "TMPDIR=" + self.directory,
		"URNETWORK_ALONE_PASSED_SECONDS=" + strconv.Itoa(self.world.pass(self.t, 0)*24*60*60), "XDG_RUNTIME_DIR=" + self.directory, "URNETWORK_CONNECT_EXTRA_ROOT_CA_FILE=" + self.world.CaFile, "NODE_EXTRA_CA_CERTS=" + self.world.CaFile}
	if self.home != "" {
		names = append(names, "URNETWORK_ALONE_HOME="+self.home)
	}
	if self.world.TrustFile != "" {
		names = append(names, "SSL_CERT_FILE="+self.world.TrustFile)
	}
	return names
}

// A home of one person's own. The server takes only so many sign-ups, sign-ins and purchases a day from one internet address,
// and the world gives each home another (alone_world_homes_test.go). Two people in one home by chance change nothing.
func newHome() string { return fmt.Sprintf("%d.%d", 1+mathrand.IntN(254), 1+mathrand.IntN(254)) }

func (self *App) logPath() string { return filepath.Join(self.directory, "app.log") }

// Starts the app where nothing has yet: at the first step in it.
func (self *App) begin() {
	self.t.Helper()
	self.begun.Do(self.launch)
}

func (self *App) process() *process {
	self.t.Helper()
	self.begin()
	return self.running
}

func (self *App) start() {
	self.t.Helper()
	self.begun.Do(func() {})
	self.launch()
}

func (self *App) launch() {
	self.t.Helper()
	if self.Name == "ur" {
		self.startUr()
		return
	}
	config, err := json.Marshal(map[string]any{"app": self.Name, "start": self.kind, "directory": self.directory, "host_name": self.world.HostName,
		"api_url": self.world.ApiUrl, "platform_url": self.world.PlatformUrl, "testing": self.testing, "behind": self.behind})
	if err != nil {
		self.t.Fatal(err)
	}
	log, err := os.OpenFile(self.logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		self.t.Fatal(err)
	}
	defer log.Close()
	command := exec.Command(self.program, strings.Fields(os.Getenv(appFlagsEnv))...)
	command.Env = append(self.environment(), "URNETWORK_ALONE_APP="+string(config))
	command.Dir, command.Stderr = self.directory, log
	stdin, err := command.StdinPipe()
	if err != nil {
		self.t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		self.t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		self.t.Fatal(err)
	}
	running := &process{command: command, stdin: stdin, ended: make(chan struct{}), waiting: map[int64]chan *answer{}}
	self.running, self.views, self.accountAsks = running, nil, 0
	go func() {
		lines := bufio.NewReader(stdout)
		for {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				break
			}
			answer := &answer{}
			if json.Unmarshal(line, answer) != nil {
				continue
			}
			if answer.Ask != nil {
				go self.answerAsk(running, *answer.Ask)
				continue
			}
			running.stateLock.Lock()
			waiting := running.waiting[answer.Id]
			delete(running.waiting, answer.Id)
			running.stateLock.Unlock()
			if waiting != nil {
				waiting <- answer
			}
		}
		running.err = command.Wait()
		close(running.ended)
	}()
	// a person's desktop has the system's prompt; a phone, a Mac and a page bring their own, and ur asks on its terminal
	if self.Name == "linux" || self.Name == "windows" {
		self.showUnlocks(running)
	}
}

func (self *App) answerAsk(running *process, ask Ask) {
	if ask.Kind != "browser" {
		running.send(&request{Op: "answer", View: ask.Id, Yes: self.Person(ask)})
		return
	}
	if browse := self.Browse; browse != nil {
		back, done := browse(ask.Act)
		running.send(&request{Op: "answer", View: ask.Id, Yes: done, Args: []any{back}})
	}
}

func (self *process) send(request *request) (json.RawMessage, error) {
	waiting := make(chan *answer, 1)
	self.stateLock.Lock()
	self.lastId += 1
	request.Id = self.lastId
	self.waiting[request.Id] = waiting
	line, err := json.Marshal(request)
	if err == nil {
		_, err = self.stdin.Write(append(line, '\n'))
	}
	self.stateLock.Unlock()
	if err != nil {
		return nil, err
	}
	answered := func(answer *answer) (json.RawMessage, error) {
		if answer.Error != "" {
			return nil, errors.New(answer.Error)
		}
		return answer.Value, nil
	}
	select {
	case answer := <-waiting:
		return answered(answer)
	case <-self.ended:
		select {
		case answer := <-waiting:
			return answered(answer)
		default:
			return nil, fmt.Errorf("the app has ended: %v", self.err)
		}
	case <-time.After(waitTimeout + time.Minute):
		return nil, fmt.Errorf("the app has not answered %s %s", request.Op, request.Name)
	}
}

// What the apps do on pages that need the person's sign-in to the account, beside this device's own.
var accountOps = map[string]bool{"network_name": true, "rename_network": true, "create_api_key": true, "api_keys": true, "delete_api_key": true,
	"buy_pro": true, "report_purchase": true, "plan": true, "manage_plan": true, "delete_account": true}

// The pages before which Windows' and Linux's app ask for that sign-in. windows AccountSignInScreen.h: AsksAccountSignIn;
// linux Account.hpp: NeedsAccountSignIn
var accountSignInPages = map[string]bool{"Team": true, "TeamPeople": true, "TeamAdd": true, "TeamInvites": true, "SidecarTeamJoin": true, "TeamAsk": true,
	"TeamWaiting": true, "TeamRoleEdit": true, "TeamRules": true, "TeamSignIn": true, "TeamDomains": true, "TeamAudit": true, "TeamLeave": true,
	"SidecarTeamPlan": true, "ConnectedApps": true, "SetUp": true, "StorageRestore": true, "TakeBack": true, "SidecarNamePage": true, "SidecarNameCase": true}

func (self *App) must(request *request) json.RawMessage {
	self.t.Helper()
	self.requireOwnProcess()
	asks := accountOps[request.Op] || request.Op == "open" && accountSignInPages[request.Name]
	if asks && (self.Name == "windows" || self.Name == "linux") {
		self.signInToAccount()
	}
	if request.Op == "act" && request.On != "" {
		self.called(request.On + "." + request.Name)
	}
	running := self.process()
	if running == nil {
		// a journey that asks an app of what it doesn't have ends alone, not the other journeys with it
		self.t.Fatalf("%s: %s %s: no app runs", self.Name, request.Op, request.Name)
	}
	value, err := running.send(request)
	if err != nil {
		self.t.Fatalf("%s: %s %s: %v", self.Name, request.Op, request.Name, err)
	}
	return value
}

// What an app asks its person for before some payments (journey_paygo_test.go).
const accountSignInKind = "account_sign_in"

func (self *App) signInToAccount() {
	self.t.Helper()
	asked, err := self.process().send(accountSignIn(self))
	if err != nil {
		self.t.Fatalf("%s: the sign-in to the account: %v", self.Name, err)
	}
	if string(asked) == "true" {
		self.accountAsks += 1
		self.called("app.KeepAccountSignIn")
	}
}

// The person's answer where Windows' and Linux's app, which keep no sign-in to the account on disk, ask for it.
func accountSignIn(app *App) *request {
	return &request{Op: "account_sign_in", Args: []any{map[string]string{"address": app.Address, "password": app.password}}}
}

func (self *App) called(call string) {
	self.callsLock.Lock()
	defer self.callsLock.Unlock()
	if !slices.Contains(self.calls, call) {
		self.calls = append(self.calls, call)
	}
}

func (self *App) end() {
	self.callsLock.Lock()
	self.t.Logf("calls of %s: %s", self.Name, strings.Join(self.calls, " "))
	self.callsLock.Unlock()
	if self.t.Failed() {
		for _, bot := range self.bots {
			self.t.Logf("what %s's agent waits for: %s", self.Name, bot.requests())
			self.t.Logf("what the model was asked: %s", bot.asked())
		}
		for _, view := range self.views {
			page, err := self.process().send(&request{Op: "read", View: view.id})
			self.t.Logf("%s shows %v %.4000s", view.name, err, page)
		}
		self.t.Logf("the end of the app's log:\n%s", logEnd(self.logPath()))
		self.keepLog()
	}
	if self.ur != nil {
		if self.ur.daemon != nil {
			self.ur.kill()
		}
		return
	}
	if self.running != nil {
		self.kill()
	}
}

// Ends the app at once, with the processes a browser started.
func (self *App) kill() {
	running := self.process()
	self.views = nil
	running.command.Process.Kill()
	commands, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, path := range commands {
		line, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(line, []byte("--user-data-dir="+self.directory+"/")) {
			continue
		}
		if id, err := strconv.Atoi(filepath.Base(filepath.Dir(path))); err == nil {
			syscall.Kill(id, syscall.SIGKILL)
		}
	}
	<-running.ended
}

// The app's whole log, where the run asks for those of the journeys that failed.
func (self *App) keepLog() {
	folder := os.Getenv(logsEnv)
	if folder == "" {
		return
	}
	text, err := os.ReadFile(self.logPath())
	if err == nil {
		// a journey has several devices, also of one kind
		name := strings.ReplaceAll(self.t.Name(), "/", "-") + "-" + self.kind + "-" + rand.Text()[:4] + ".log"
		err = os.WriteFile(filepath.Join(folder, name), text, 0o600)
	}
	if err != nil {
		self.t.Logf("the app's log isn't kept: %v", err)
	}
}

func logEnd(path string) string {
	text, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	return string(text[max(0, len(text)-16<<10):])
}

// What waits in a close, of the stacks at the end of a program's log: each with its own functions, the innermost first.
func stillCloses(path string) string {
	text, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	shown, seen := []string{}, map[string]bool{}
	for _, stack := range strings.Split(string(text), "\n\n") {
		lines := strings.Split(stack[max(0, strings.Index(stack, "goroutine ")):], "\n")
		if !strings.HasPrefix(lines[0], "goroutine ") || !closing.MatchString(stack) {
			continue
		}
		calls := []string{}
		for i := 1; i+1 < len(lines); i++ {
			if name, _, ok := strings.Cut(strings.TrimPrefix(lines[i], "created by "), "github.com/urnetwork/"); ok && name == "" {
				at := strings.Fields(lines[i+1])
				if len(at) != 0 {
					calls = append(calls, "  "+lines[i][:min(len(lines[i]), 120)]+" "+filepath.Base(at[0]))
				}
			}
		}
		if waits := strings.Join(calls, "\n"); waits != "" && !seen[waits] {
			seen[waits] = true
			shown = append(shown, lines[0]+"\n"+waits)
		}
	}
	all := strings.Join(shown, "\n")
	return all[:min(len(all), 24<<10)]
}

var closing = regexp.MustCompile(`urnetwork/\S*\.\(?\*?\S*(?i:close|stop|retire|join|await|wait)\w*\(`)

// The person quits the app and starts it again.
func (self *App) Restart() {
	self.t.Helper()
	self.away(func() {})
}

// The person quits the app. Nothing of theirs runs until it starts again.
func (self *App) Quit() {
	self.t.Helper()
	if self.ur != nil {
		self.ur.quit(self.t)
		return
	}
	self.requireOwnProcess()
	if _, err := self.process().send(&request{Op: "quit"}); err != nil {
		self.t.Fatalf("%s: quit: %v; what still closes:\n%s", self.Name, err, stillCloses(self.logPath()))
	}
	self.views = nil
	<-self.running.ended
	if self.running.err != nil {
		self.t.Fatalf("%s quit with %v", self.Name, self.running.err)
	}
}

// The app ends with no word, as with an empty battery, and is started again.
func (self *App) Crash() {
	self.t.Helper()
	if self.ur != nil {
		self.ur.kill()
	} else {
		self.kill()
	}
	self.start()
}

// A new account, made in the app: the form, the mailed code, and the person is signed in and has Burner and Bot.
func (self *App) SignUp() {
	self.t.Helper()
	self.signUpAt(mailDomain())
	self.AwaitShell(true)
}

// Where a person has their mail. The server sends the addresses of one domain 60 codes in an hour (model/auth_code_domain_limit.go),
// and more people than that sign up in one world.
func mailDomain() string {
	return "signup-" + strings.ToLower(rand.Text()[:8]) + ".example"
}

// The same with an address of domain's.
func (self *App) signUpAt(domain string) {
	self.t.Helper()
	self.signUpWith(domain, func() {})
}

// The same, with what happens as the account is there and nobody is signed in to it yet.
func (self *App) signUpWith(domain string, made func()) {
	self.t.Helper()
	name := "dana" + strings.ToLower(rand.Text()[:12])
	self.Address = name + "@" + domain
	self.password = "Da3!" + rand.Text()
	if self.ur != nil {
		self.signUpForUr(name)
		made()
		return
	}
	account := self.must(&request{Op: "sign_up", Args: []any{map[string]string{"name": "Dana", "network_name": name, "address": self.Address, "password": self.password}}})
	if err := json.Unmarshal(account, &self.NetworkId); err != nil {
		self.t.Fatal(err)
	}
	made()
	self.must(&request{Op: "verify", Args: []any{map[string]string{"address": self.Address, "code": self.world.code(self.t, self.Address)}}})
}

// The person's payment for plan has arrived.
func (self *App) Pay(plan Plan) {
	self.t.Helper()
	self.world.pay(self.t, self.NetworkId, plan)
}

// How the app itself stands: SidecarAppHostSnapshot, SidecarDesktopHostSnapshot, or the browser's connection.js.
func (self *App) awaitStanding(what string, is func(standing Snapshot) bool) Snapshot {
	self.t.Helper()
	return self.await(what, &request{Op: "standing"}, is)
}

func isSetUpDue(standing Snapshot) bool {
	return standing.Text("state_id") == "set_up" || standing.Text("state_id") == "" && standing.Text("network_start") == "absent"
}

// Not while the device goes back to its app's own client after it started its network ("return"): the pages that are open end then.
func isOnline(standing Snapshot) bool {
	return standing.Text("state_id") == "online" && standing.Text("reason_id") == "" && standing.Text("network_start") == "" &&
		standing.Text("daemon.network_start") != "return" ||
		standing.Text("state") == "ready" && standing.Text("network_start") == "started" && !standing.Bool("waiting")
}

// The app is not in the network, and offers to be let in (SidecarDaemonReasonNotPaired).
func isNotPaired(standing Snapshot) bool {
	return standing.Text("reason_id") == "not_paired" && standing.Text("busy_id") == "" || standing.Text("reason") == "not_paired"
}

// Waits until the app is in the person's network and works.
func (self *App) AwaitOnline() {
	self.t.Helper()
	if self.ur != nil {
		self.ur.awaitOnline(self.t, self.NetworkId)
		return
	}
	self.awaitStanding("to be online", isOnline)
}

// Waits until the app offers to set the device up. Windows' and Linux's ask first whether to be set up at all.
func (self *App) awaitSetUpDue() {
	self.t.Helper()
	standing := self.awaitStanding("to offer the set-up", func(standing Snapshot) bool {
		return isSetUpDue(standing) || isNotPaired(standing)
	})
	if isNotPaired(standing) {
		self.must(&request{Op: "act", On: "app", Name: "Pair"})
		self.awaitStanding("to offer the set-up", isSetUpDue)
	}
}

// The set-up up to its 12 words, which are on the screen and not yet written down.
func (self *App) OpenWords() (page *View, words []string) {
	self.t.Helper()
	standing := self.awaitStanding("to be set up, or to offer it", func(standing Snapshot) bool {
		return isOnline(standing) || isSetUpDue(standing) || isNotPaired(standing)
	})
	if !isOnline(standing) {
		self.awaitSetUpDue()
	}
	page = self.Open("SetUp")
	return page, self.showWords(page)
}

// Brings the page of the set-up to its 12 words. A device that holds the network's storage itself has none to show before it
// is set up; from then on the page begins at them, until there is a code.
func (self *App) showWords(page *View) (words []string) {
	self.t.Helper()
	isWords := func(page Snapshot) bool { return page.Text("state_id") == "words" }
	areNext := func(page Snapshot) bool { return isWords(page) || page.Bool("can_create_code") }
	shown := page.Await("the first page or the words", func(page Snapshot) bool { return page.Text("state_id") == "intro" || areNext(page) })
	if shown.Text("state_id") == "intro" {
		page.Act("SetUp")
		shown = page.Await("the words, or that a code can be made", areNext)
	}
	if !isWords(shown) {
		page.Act("CreateCode")
	}
	page.Await("the words", isWords)
	page.Read("Words", &words)
	if len(words) != 12 {
		self.t.Fatalf("%s shows %d words", self.Name, len(words))
	}
	return words
}

// The whole set-up, as its person does it once: the words come, and are written down.
func (self *App) SetUp() (words []string) {
	self.t.Helper()
	if self.ur != nil {
		return self.setUpUr()
	}
	page, words := self.OpenWords()
	page.Act("WroteDown")
	end := page.Await("the end", func(page Snapshot) bool { return page.Text("state_id") == "done" && page.Text("code_id") != "unknown" })
	if end.Text("code_id") != "on" || end.Text("error_id") != "" {
		self.t.Fatalf("%s ended the set-up with %s", self.Name, end)
	}
	page.Close()
	self.AwaitOnline()
	return words
}

// The device's files hold none of these words in a row, once they were written down.
func (self *App) requireNowhere(words []string) {
	self.t.Helper()
	self.requireOnNoFile("the words", strings.Join(words[:4], " "))
}

// No file of the device's holds text, which is what.
func (self *App) requireOnNoFile(what string, text string) {
	self.t.Helper()
	needle := []byte(text)
	self.eachFile(func(name string, content []byte) {
		if bytes.Contains(content, needle) {
			self.t.Errorf("%s keeps %s in %s", self.Name, what, name)
		}
	})
}

// Each file of the device's, by its name there. One that goes meanwhile is none.
func (self *App) eachFile(read func(name string, content []byte)) {
	self.t.Helper()
	err := filepath.WalkDir(self.directory, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return nil
		}
		if content, err := os.ReadFile(path); err == nil {
			read(strings.TrimPrefix(path, self.directory), content)
		}
		return nil
	})
	if err != nil {
		self.t.Fatal(err)
	}
}
