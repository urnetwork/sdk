//go:build sidecar_alone

package alone

// approve_test.go -- the person's yes or no to an act that asks for one, given in the same app: its Approvals screen, and the
// device's own prompt after it. ur.io decides over its client's channel, as its page does (react's pageApprovals.js), and ur
// with `ur approve` and the computer's unlock. Nothing here answers for the app.

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// The person's password on this computer, which its unlock asks for (run.sh).
const passwordEnv = "URNETWORK_ALONE_PASSWORD"

const (
	yes = "approve"
	no  = "deny"
)

func password(t testing.TB) string {
	t.Helper()
	password := os.Getenv(passwordEnv)
	if password == "" {
		t.Fatal("this computer has no unlock: set " + passwordEnv)
	}
	return password
}

// The computer asks for its unlock, now or in a moment: at most a quarter of a minute from here, where a command does something else
// first. It asks at most six times in a minute (sidecar's PersonUnlockSettings), which a journey can be too quick for: its person takes
// that long over the sixth.
func (self *App) unlockShows() {
	const count, window = 6, time.Minute + 15*time.Second
	wait := func() time.Duration {
		self.callsLock.Lock()
		defer self.callsLock.Unlock()
		self.unlockTimes = slices.DeleteFunc(self.unlockTimes, func(at time.Time) bool { return window <= time.Since(at) })
		wait := time.Duration(0)
		if count <= len(self.unlockTimes)+1 {
			wait = max(0, time.Until(self.unlockTimes[len(self.unlockTimes)+1-count].Add(window)))
		}
		self.unlockTimes = append(self.unlockTimes, time.Now().Add(wait))
		return wait
	}()
	time.Sleep(wait)
}

// What the person types where ur asks for the computer's unlock: their password, or a wrong one for a no.
func (self *App) unlocking(unlocks bool) typed {
	self.t.Helper()
	self.unlockShows()
	password := password(self.t)
	if !unlocks {
		password = "not " + password
	}
	return typed{prompt: "Password: ", answer: password}
}

// ur.io keeps what agents follow only once this browser's passkey confirmed it (sdk sidecar_harness_save.go), so a person there makes
// one before such a choice. The other apps confirm it themselves.
func (self *App) addPageKey() {
	self.t.Helper()
	if self.Name == "browser" {
		self.AddApprovalKey()
	}
}

// Settings > Approval key: the person makes this device's key and confirms it, and the app shows that it stands. On Windows and Linux
// such a key is Windows Hello's or a security key's, which the journeys' computer hasn't, like many a person's: the page says so, and there, as in
// ur, the computer's unlock is the yes.
func (self *App) AddApprovalKey() {
	self.t.Helper()
	switch self.Name {
	case "ur":
		return
	case "browser":
		self.must(&request{Op: "add_key"})
	default:
		page := self.Open("PresenceKey")
		defer page.Close()
		start := page.Await("where the key stands", func(page Snapshot) bool { return page.Text("state_id") != "" })
		if !start.Bool("can_add") {
			return
		}
		page.Act("Add")
		end := page.Await("the key", func(page Snapshot) bool { return page.Text("outcome_id") != "" })
		if (self.Name == "linux" || self.Name == "windows") && end.Text("outcome_id") == "not_confirmed" && end.Text("outcome_presence_id") == "unsupported" {
			return
		}
		if id := end.Text("outcome_id"); id != "added" && id != "sending" {
			self.t.Fatalf("%s makes no approval key: %s", self.Name, end)
		}
		page.Await("the key in the network", func(page Snapshot) bool { return page.Text("state_id") == "ok" })
	}
}

// The person looks at the one request to do action, by its name in the record (mail_send), sees each of shows in it, and
// approves it. What a teammate asks for has no such name: its action is its kind (access_request).
func (self *App) Approve(action string, shows ...string) {
	self.t.Helper()
	self.decide(action, yes, shows)
}

// Whether this device's key approves what an agent asks and lasts, once AddApprovalKey ran. The journeys' Windows and Linux computers
// have none: a person's own is Windows Hello's or a security key's. A Mac's own is good there only for what its lists show with a way
// to take it back.
func (self *App) hasApprovalKey() bool {
	return slices.Contains([]string{"ios", "android", "android-play", "browser"}, self.Name)
}

// Whether this device holds a presence key of its person's, as its page says. ur asks for none, and ur.io's page has one once it is let
// in.
func (self *App) holdsKey() bool {
	self.t.Helper()
	if self.Name == "ur" || self.Name == "browser" {
		return self.Name == "browser"
	}
	page := self.Open("PresenceKey")
	defer page.Close()
	return page.Await("where the key stands", func(page Snapshot) bool { return page.Text("state_id") != "" }).Text("state_id") == "ok"
}

// A computer's unlock is no yes to what an agent asks and lasts (owner decision 1472). Here, where no key is, the request offers none
// and says instead what the person can do: instead is that note's name, and words are in its text.
func (self *App) requireInstead(action string, instead string, words string) {
	self.t.Helper()
	ids := []string{}
	self.Until("asked to "+action, func() bool {
		ids = self.requests(action)
		return len(ids) != 0
	})
	id := ids[0]
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), []typed{{prompt: "[y/N] ", answer: "n"}}, "approve", id)
		if err == nil || !strings.Contains(shown, words) || !strings.Contains(shown, "nothing was approved") {
			self.t.Fatalf("ur approve %s doesn't say %q: %v: %s", id, words, err, shown)
		}
		return
	}
	page := self.Open("Approvals")
	defer page.Close()
	page.Await("the request in the list", func(page Snapshot) bool { return page.Row("rows", "key", id) != nil })
	page.Act("Open", id)
	detail := page.Await("what it asks", func(page Snapshot) bool { return page.Text("detail.key") == id })
	if detail.Bool("detail.offers_approve") || detail.Text("detail.instead.id") != instead || !strings.Contains(detail.Text("detail.instead.text"), words) {
		self.t.Fatalf("%s has no key for %s and should say %q instead: %s", self.Name, action, words, detail)
	}
}

// The person's device that can say yes to what an agent asks and lasts: this one, and beside a computer without a key their phone.
func (self *App) Approver() *App {
	self.t.Helper()
	if self.hasApprovalKey() {
		return self
	}
	return self.PhoneWithKey()
}

// The person's phone, let in by this device, with a key that approves.
func (self *App) PhoneWithKey() *App {
	self.t.Helper()
	phone := self.Beside("android")
	phone.SignIn(self)
	self.LetIn(phone, phone.AwaitWaiting())
	phone.AwaitOnline()
	phone.AddApprovalKey()
	return phone
}

// As Approve, with a no: the act is not done, and asks no more.
func (self *App) Refuse(action string, shows ...string) {
	self.t.Helper()
	self.decide(action, no, shows)
}

func (self *App) decide(action string, decision string, shows []string) {
	self.t.Helper()
	require := func(shown func(text string) bool, all any) {
		self.t.Helper()
		for _, text := range shows {
			if !shown(text) {
				self.t.Errorf("%s asks for %s and doesn't show %q: %s", self.Name, action, text, all)
			}
		}
	}
	switch self.Name {
	case "ur":
		id := ""
		for end := time.Now().Add(waitTimeout); id == ""; time.Sleep(time.Second) {
			listed := self.Ur("approve")
			for _, line := range strings.Split(listed, "\n") {
				if fields := strings.Fields(line); 3 < len(fields) && fields[1] == "request" && strings.TrimSuffix(fields[2], ",") == action {
					id = fields[0]
				}
			}
			if id == "" && !time.Now().Before(end) {
				self.t.Fatalf("ur lists no request for %s: %s", action, listed)
			}
		}
		args, answer := []string{"approve", id}, self.unlocking(true)
		if decision == no {
			args, answer = append(args, "--deny"), typed{prompt: "[y/N] ", answer: "y"}
		}
		shown := self.UrAnswering([]typed{answer}, args...)
		require(func(text string) bool { return strings.Contains(shown, text) }, shown)
		if !strings.Contains(shown, id+": "+decision) {
			self.t.Fatalf("ur approve %s: %s", id, shown)
		}
		return
	case "browser":
		var item Snapshot
		self.await("a request to "+action, &request{Op: "approvals"}, func(channel Snapshot) bool {
			for _, each := range channel.List("items") {
				if (each.Text("action") == action || each.Text("kind") == action) && each.has("decisions", decision) {
					item = each
					return true
				}
			}
			return false
		})
		require(item.shows, item)
		answered := ""
		if err := json.Unmarshal(self.must(&request{Op: "decide", Args: []any{item.Text("approval_id"), decision}}), &answered); err != nil || answered != "" {
			self.t.Fatalf("the page's %s of %s ended with %q (%v)", decision, action, answered, err)
		}
		return
	}

	page := self.Open("Approvals")
	defer page.Close()
	key := ""
	page.Await("a request to "+action, func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if (row.Text("action_id") == action || row.Text("kind_id") == action) && row.Bool("can_decide") {
				key = row.Text("key")
				return true
			}
		}
		return false
	})
	page.Act("Open", key)
	open := func(page Snapshot) bool {
		return page.Text("detail.key") == key && (decision == yes && page.Bool("detail.can_approve") || decision == no && page.Bool("detail.can_deny"))
	}
	detail := page.Await("what it asks", open)
	require(detail.shows, detail)
	// the card may have been drawn again since
	detail = page.Await("what it asks", open)
	page.Act("Decide", int64(detail.Number("detail.version")), decision)
	end := page.Await("the "+decision+" of "+action, func(page Snapshot) bool { return page.Text("outcome_id") != "" })
	if end.Text("outcome_id") != "done" {
		self.t.Fatalf("%s ends the %s of %s with %s", self.Name, decision, action, end)
	}
}

// Nothing asks the person to do action.
func (self *App) requireNoRequest(action string) {
	self.t.Helper()
	switch self.Name {
	case "ur":
		if listed := self.Ur("approve"); strings.Contains(listed, "request "+action) {
			self.t.Fatalf("ur still asks for %s: %s", action, listed)
		}
	case "browser":
		self.await("no request to "+action, &request{Op: "approvals"}, func(channel Snapshot) bool {
			for _, item := range channel.List("items") {
				if item.Text("action") == action || item.Text("kind") == action {
					return false
				}
			}
			return true
		})
	default:
		page := self.Open("Approvals")
		defer page.Close()
		page.Await("no request to "+action, func(page Snapshot) bool {
			for _, row := range page.List("rows") {
				if row.Text("action_id") == action || row.Text("kind_id") == action {
					return false
				}
			}
			return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
		})
	}
}

// Shows the system's own prompt for the computer's unlock to an app that leaves it to the system, as a person's session does for
// as long as running runs: polkit's agent on a terminal, for the app's process alone. The person answers it as they answer the
// app's own.
func (self *App) showUnlocks(running *process) {
	self.t.Helper()
	password := password(self.t)
	registered, registers, err := os.Pipe()
	if err != nil {
		self.t.Fatal(err)
	}
	defer registered.Close()
	agent := exec.Command("/usr/bin/pkttyagent", "--notify-fd", "3", "--process", strconv.Itoa(running.command.Process.Pid))
	agent.ExtraFiles = []*os.File{registers}
	screen, err := pty.Start(agent)
	registers.Close()
	if err != nil {
		self.t.Fatal(err)
	}
	go func() {
		<-running.ended
		agent.Process.Kill()
		screen.Close()
		agent.Wait()
	}()
	go func() {
		shown := []byte{}
		for buffer := make([]byte, 4096); ; {
			n, err := screen.Read(buffer)
			shown = append(shown, buffer[:n]...)
			if words, _, asked := bytes.Cut(shown, []byte("Password: ")); asked {
				self.unlockShows()
				answer := password
				if !self.Person(Ask{Kind: "unlock", Act: string(words)}) {
					answer = "not " + password
				}
				typeHidden(screen, answer)
				shown = nil
			}
			if err != nil {
				return
			}
		}
	}()
	// the agent closes its end once it is registered, or as it ends without
	registered.SetReadDeadline(time.Now().Add(waitTimeout))
	if _, err := io.ReadAll(registered); err != nil {
		self.t.Fatalf("no system prompt stands beside %s: %v", self.Name, err)
	}
}

// Types line where screen asks for a password. The question is written before the terminal stops showing what is typed, and the
// system's prompt drops whatever came before that (tcsetattr with TCSAFLUSH), so line waits for it, as a person's typing does by
// itself. A question that never hides anything gets it after two seconds.
func typeHidden(screen *os.File, line string) {
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && echoes(screen); time.Sleep(5 * time.Millisecond) {
	}
	io.WriteString(screen, line+"\n")
}

// Whether the terminal behind screen shows what is typed.
func echoes(screen *os.File) bool {
	shows := false
	connection, err := screen.SyscallConn()
	if err != nil {
		return false
	}
	connection.Control(func(descriptor uintptr) {
		if state, err := unix.IoctlGetTermios(int(descriptor), unix.TCGETS); err == nil {
			shows = state.Lflag&unix.ECHO != 0
		}
	})
	return shows
}

// Whether the list at path has text.
func (self Snapshot) has(path string, text string) bool {
	list, _ := self.at(path).([]any)
	for _, each := range list {
		if each == text {
			return true
		}
	}
	return false
}

// Whether text stands in any of the values.
func (self Snapshot) shows(text string) bool {
	return shownIn(map[string]any(self), text)
}

func shownIn(value any, text string) bool {
	switch value := value.(type) {
	case string:
		return strings.Contains(value, text)
	case []any:
		for _, each := range value {
			if shownIn(each, text) {
				return true
			}
		}
	case map[string]any:
		for _, each := range value {
			if shownIn(each, text) {
				return true
			}
		}
	}
	return false
}
