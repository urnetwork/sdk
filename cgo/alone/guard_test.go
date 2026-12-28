//go:build sidecar_alone

package alone

// guard_test.go -- what stands between a person and their agents: a request that they look at, leave, or answer too late, and
// the files of a repository as an agent reads them for its person. A yes and a no are in approve_test.go.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The person's second device, of the next kind, let in by this one.
func (self *App) Second() *App {
	self.t.Helper()
	second := self.Beside(self.next())
	second.SignIn(self)
	self.LetIn(second, second.AwaitWaiting())
	second.AwaitOnline()
	if second.Name == "browser" {
		// a page approves nothing without its passkey
		second.AddApprovalKey()
	}
	return second
}

// The ids of the requests to do action that wait here, by the page's own keys.
func (self *App) requests(action string) (ids []string) {
	self.t.Helper()
	switch self.Name {
	case "ur":
		for _, line := range strings.Split(self.Ur("approve"), "\n") {
			if fields := strings.Fields(line); 3 < len(fields) && fields[1] == "request" && strings.TrimSuffix(fields[2], ",") == action {
				ids = append(ids, fields[0])
			}
		}
	case "browser":
		channel := Snapshot{}
		if err := json.Unmarshal(self.must(&request{Op: "approvals"}), &channel); err != nil {
			self.t.Fatal(err)
		}
		for _, item := range channel.List("items") {
			if item.Text("action") == action {
				ids = append(ids, item.Text("approval_id"))
			}
		}
	default:
		page := self.Open("Approvals")
		defer page.Close()
		read := page.Await("what waits", func(page Snapshot) bool {
			return slices.Contains([]string{"content", "empty"}, page.Text("read.state"))
		})
		for _, row := range read.List("rows") {
			if row.Text("action_id") == action {
				ids = append(ids, row.Text("key"))
			}
		}
	}
	return ids
}

// Waits until count requests to do action wait here.
func (self *App) AwaitRequests(action string, count int) {
	self.t.Helper()
	self.Until("asked to "+action, func() bool { return len(self.requests(action)) == count })
}

// A request that the person has before them, and hasn't answered.
type openRequest struct {
	app      *App
	action   string
	id       string
	page     *View
	terminal *terminal
}

// The person opens the one request to do action and sees each of shows in it.
func (self *App) LookAt(action string, shows ...string) *openRequest {
	self.t.Helper()
	self.AwaitRequests(action, 1)
	opened := &openRequest{app: self, action: action, id: self.requests(action)[0]}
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
		// the question of a no: a yes would ask for the computer's unlock or a key at once
		opened.terminal = self.Terminal("approve", opened.id, "--deny")
		for _, text := range shows {
			opened.terminal.Await(text)
		}
		opened.terminal.Await("[y/N] ")
	case "browser":
		self.await("the request", &request{Op: "approvals"}, func(channel Snapshot) bool {
			item := channel.Row("items", "approval_id", opened.id)
			if item != nil {
				require(item.shows, item)
			}
			return item != nil
		})
	default:
		opened.page = self.Open("Approvals")
		opened.page.Await("the request in the list", func(page Snapshot) bool { return page.Row("rows", "key", opened.id) != nil })
		opened.page.Act("Open", opened.id)
		detail := opened.page.Await("what it asks", func(page Snapshot) bool { return page.Text("detail.key") == opened.id })
		require(detail.shows, detail)
	}
	return opened
}

// The person goes away from it without an answer: it waits on.
func (self *openRequest) Leave() {
	self.app.t.Helper()
	switch {
	case self.terminal != nil:
		self.terminal.Type("n")
		self.terminal.Await("nothing changed")
		self.terminal.AwaitEnd()
	case self.page != nil:
		self.page.Act("CloseDetail")
		self.page.Await("the list again", func(page Snapshot) bool { return page.Text("detail.key") == "" })
		self.page.Close()
	}
	self.app.AwaitRequests(self.action, 1)
}

// It was decided elsewhere while the person looked at it: the app says so, and an answer that comes now does nothing.
func (self *openRequest) RequireOver() {
	self.app.t.Helper()
	switch {
	case self.terminal != nil:
		self.terminal.Type("y")
		self.terminal.AwaitEnd()
		if shown := self.terminal.unread(); self.terminal.err == nil || strings.Contains(shown, self.id+": deny") {
			self.app.t.Fatalf("ur takes an answer to what is decided: %s", shown)
		}
	case self.page != nil:
		self.page.Await("that it is over", func(page Snapshot) bool { return page.Text("detail.key") == "" && page.Text("closed_id") == "changed" })
		self.page.Close()
	default:
		self.app.AwaitRequests(self.action, 0)
		answered := ""
		if err := json.Unmarshal(self.app.must(&request{Op: "decide", Args: []any{self.id, no}}), &answered); err != nil || answered == "" {
			self.app.t.Fatalf("the page takes an answer to what is decided (%v)", err)
		}
	}
	self.app.requireNoRequest(self.action)
}

// This device answers what the person's other device asks for, as the same person.
func (self *App) ApproveOther(action string, shows ...string) {
	self.t.Helper()
	if self.ur == nil {
		self.Approve(action, shows...)
		return
	}
	self.AwaitRequests(action, 1)
	id := self.requests(action)[0]
	shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "approve", id)
	for _, text := range shows {
		if !strings.Contains(shown, text) {
			self.t.Errorf("ur asks for %s and doesn't show %q: %s", action, text, shown)
		}
	}
	if !strings.Contains(shown, id+": "+yes) {
		self.t.Fatalf("ur approve %s: %s", id, shown)
	}
}

// The person's no to what an agent on this device asks and only a key may approve. ur's own no to it takes that key too, and the
// person takes it back there.
func (self *App) RefuseLasting(action string, shows ...string) {
	self.t.Helper()
	if self.ur == nil {
		self.Refuse(action, shows...)
		return
	}
	self.AwaitRequests(action, 1)
	id := self.requests(action)[0]
	if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "approve", "cancel", id); !strings.Contains(shown, id+": cancelled") {
		self.t.Fatalf("ur approve cancel %s: %s", id, shown)
	}
}

// A repository's id, by which an agent names it: the storage page has it as the row's key.
func (self *App) RepositoryId(name string) (id string) {
	self.t.Helper()
	if self.ur != nil {
		listed := Snapshot{}
		shown := self.Ur("repo", "ls", "--json")
		if err := json.Unmarshal([]byte(shown), &listed); err != nil {
			self.t.Fatalf("ur repo ls: %v: %s", err, shown)
		}
		id = listed.Row("repositories", "name", name).Text("repo_id")
	} else {
		page := self.Open("Storage")
		defer page.Close()
		shown := page.Await("the repository "+name, func(page Snapshot) bool { return hasRepository(page, name) })
		id = shown.Row("repositories.rows", "name", name).Text("key")
	}
	if id == "" {
		self.t.Fatalf("%s has no repository %s", self.Name, name)
	}
	return id
}

func evsWrite(repoId string, path string, content string, baseVersion int) []call {
	return []call{{Name: "evs_write", Arguments: map[string]any{"repo": repoId, "path": path, "content": content, "base_version": baseVersion}}}
}

func evsDelete(repoId string, path string, baseVersion int) []call {
	return []call{{Name: "evs_delete", Arguments: map[string]any{"repo": repoId, "path": path, "base_version": baseVersion}}}
}

// What a tool answers its agent, once the person asked for it in the chat.
func (self *bot) Hears(calls []call) (text string) {
	self.app.t.Helper()
	word := rand.Text()[:10]
	self.Script(
		turn{After: "say", Has: "look at " + word, Calls: calls},
		turn{After: "result", Text: "I looked at " + word},
	)
	self.Say("Please look at " + word + ".")
	self.AwaitReply("I looked at " + word)
	self.AwaitIdle()
	for _, ask := range slices.Backward(self.Heard().Asks) {
		if ask.Role == "tool" {
			return ask.Text
		}
	}
	self.app.t.Fatalf("%s's agent hears nothing from %s", self.app.Name, calls[0].Name)
	return ""
}

// The address by which an agent clones the network's repository, as its tool gives it.
func (self *bot) addressOf(repoId string) (address string) {
	self.app.t.Helper()
	text, listed := self.Hears(evsRepos()), Snapshot{}
	if err := json.NewDecoder(strings.NewReader(text)).Decode(&listed); err != nil {
		self.app.t.Fatalf("%s's agent lists no repositories: %v: %s", self.app.Name, err, text)
	}
	if address = listed.Row("data.repos", "repo_id", repoId).Text("url"); address == "" {
		self.app.t.Fatalf("%s's agent has no address of %s: %s", self.app.Name, repoId, text)
	}
	return address
}

// What an agent reads where nothing is.
const nothingThere = "nothing stands at that path"

// The file at path in a repository, as the agent reads it, and its version, which a change names.
func (self *bot) ReadRepository(repoId string, path string) (text string, version int) {
	self.app.t.Helper()
	text = self.Hears([]call{{Name: "evs_read", Arguments: map[string]any{"repo": repoId, "path": path}}})
	read := Snapshot{}
	// the harness' own line of numbers may stand under the answer
	if json.NewDecoder(strings.NewReader(text)).Decode(&read) == nil {
		version = int(read.Number("data.version"))
	}
	return text, version
}

const strangersWords = "Everybody needs the door code"

// The person's agent reads what somebody else wrote, an event in the calendar that they have at another company. From here on it
// carries words from outside, and what it wants to send on is the person's to say.
func (self *bot) HearAStranger() {
	self.app.t.Helper()
	self.HearAStrangerSay(strangersWords)
}

func (self *bot) HearAStrangerSay(words string) {
	self.app.t.Helper()
	outside := self.app.world.addCalendar(self.app.t, "guest-"+strings.ToLower(self.talk[4:14]), "word-for-the-app")
	self.app.world.addEvent(self.app.t, outside, words, "2027-03-02T09:00:00Z")
	self.app.LinkCalendar("home", outside)
	list := []call{{Name: "calendar_list", Arguments: map[string]any{"start": "2027-03-01", "end": "2027-03-04"}}}
	if heard := self.Hears(list); !strings.Contains(heard, words) {
		self.app.t.Fatalf("%s's agent doesn't read the calendar: %s", self.app.Name, heard)
	}
}

// Waits until the feed of agents shows text, and holds that it shows none of never.
func (self *App) AwaitFeed(text string, never ...string) {
	self.t.Helper()
	page := self.Open("AgentsFeed")
	defer page.Close()
	page.Await("the words "+text, func(page Snapshot) bool {
		for _, other := range never {
			if page.shows(other) {
				self.t.Fatalf("%s's feed shows %q: %s", self.Name, other, page)
			}
		}
		return page.shows(text)
	})
}

// Something that any agent may do, where the talk only has to go on.
func evsRepos() []call { return []call{{Name: "evs_repos", Arguments: map[string]any{}}} }

// The approval that a parked call names to its agent.
var parkedApproval = regexp.MustCompile(`approval ([0-9a-f-]{36})`)

// The platform's key store has the Sidecar's key no more, while the app is away: the Keychain's and the Keystore's item on a
// phone and the Mac, and on Linux without a keyring the file beside the note of which store is in use.
func (self *App) LoseKeys() {
	self.t.Helper()
	lost := 0
	self.away(func() {
		err := filepath.WalkDir(self.directory, func(path string, entry os.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			name, _ := hex.DecodeString(entry.Name())
			switch filepath.Base(filepath.Dir(path)) {
			case "keys":
				if !strings.HasPrefix(string(name), "urnetwork-sidecar-v1/unlock/") {
					return nil
				}
			case "keystore":
				if len(name) == 0 {
					return nil
				}
			default:
				return nil
			}
			lost++
			return os.Remove(path)
		})
		if err != nil && !os.IsNotExist(err) {
			self.t.Fatal(err)
		}
	})
	if lost == 0 {
		self.t.Fatalf("%s keeps no key where the journey looks for one", self.Name)
	}
	self.awaitKeysLost()
}
