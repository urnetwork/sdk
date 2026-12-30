//go:build sidecar_alone

package alone

// git_test.go -- a person's git host outside URnetwork: what they do on its web page, and what they do in the app so that
// their agents can use a repository there. The key is the person's own SSH key. No page here takes a token, and the host
// takes none.

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const gitHost = "git.journeys.dev"

// The host's port that every way out carries, for a cloud computer, which has no connection of its own for port 22.
const gitCarriedPort = "2222"

// An SSH key that the person has on their computer.
type ownKey struct {
	Private     []byte `json:"private"`
	Public      string `json:"public"`
	Fingerprint string `json:"fingerprint"`
	passphrase  string
}

// A repository at the host, with one commit of a colleague's in which README.md says text.
func (self *World) gitRepository(t *testing.T, path string, text string) (address string) {
	t.Helper()
	return "git@" + self.ask(t, "/git/repository", url.Values{"path": {path}, "text": {text}}) + ":" + path
}

// As gitRepository, by the port that a cloud computer reaches.
func (self *World) gitRepositoryCarried(t *testing.T, path string, text string) (address string) {
	t.Helper()
	return "ssh://git@" + self.ask(t, "/git/repository", url.Values{"path": {path}, "text": {text}}) + ":" + gitCarriedPort + "/" + path
}

func (self *World) ownKey(t *testing.T, passphrase string) *ownKey {
	t.Helper()
	key := &ownKey{passphrase: passphrase}
	if err := json.Unmarshal([]byte(self.ask(t, "/git/own-key", url.Values{"passphrase": {passphrase}})), key); err != nil {
		t.Fatal(err)
	}
	return key
}

// The person adds a public key on the host's page, for the repository at path.
func (self *World) gitAllow(t *testing.T, public string, path string) {
	t.Helper()
	self.ask(t, "/git/allow", url.Values{"public": {public}, "path": {path}})
}

// The host's own key, as its page shows it.
func (self *World) gitFingerprint(t *testing.T) string {
	t.Helper()
	return self.ask(t, "/git/fingerprint", nil)
}

// The commits of main as the host's page lists them, the newest first: "Dana <dana@example>|Subject".
func (self *World) gitCommits(t *testing.T, path string) []string {
	t.Helper()
	return strings.Split(strings.TrimSpace(self.ask(t, "/git/show", url.Values{"path": {path}})), "\n")
}

// What clients did at the host.
func (self *World) gitHeard(t *testing.T) []string {
	t.Helper()
	heard := []string{}
	if err := json.Unmarshal([]byte(self.ask(t, "/git/heard", nil)), &heard); err != nil {
		t.Fatal(err)
	}
	return heard
}

// Settings > Agents > Git and sign-ins: the name on the agents' commits, and the person's own SSH key.
func (self *App) SetUpGit(name string, email string, key *ownKey) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "git-host", "name", name, email)
		path := filepath.Join(self.directory, "id_ed25519")
		if err := os.WriteFile(path, key.Private, 0o600); err != nil {
			self.t.Fatal(err)
		}
		answers := []typed{{prompt: "[y/N] ", answer: "y"}}
		if key.passphrase != "" {
			answers = append(answers, typed{prompt: "The key's passphrase, which isn't kept: ", answer: key.passphrase})
		}
		if shown := self.UrAnswering(answers, "git-host", "key", "add", "--name=laptop", "--from="+path); !strings.Contains(shown, strings.Fields(key.Public)[1]) {
			self.t.Fatalf("ur doesn't show the key's public half: %s", shown)
		}
		return
	}
	page := self.Open("Git")
	defer page.Close()
	page.Await("Git and sign-ins", func(page Snapshot) bool { return page.Text("read.state") == "content" && page.Bool("can_change") })
	page.Act("SetPerson", name, email, false)
	page.Await("the name on the commits", func(page Snapshot) bool {
		return page.Text("person.name") == name && page.Text("person.email") == email
	})
	page.Act("DismissNotice")
	page.Act("BringKey", "", "laptop", key.Private, []byte(key.passphrase))
	end := page.Await("the key", func(page Snapshot) bool { return page.Text("notice_id") != "" })
	if end.Text("notice_id") != "key_saved" || end.Text("new_key.fingerprint.text") != key.Fingerprint || !strings.Contains(end.Text("new_key.public_line"), strings.Fields(key.Public)[1]) {
		self.t.Fatalf("%s doesn't take the person's key %s: %s", self.Name, key.Fingerprint, end)
	}
	if strings.Contains(end.String(), "PRIVATE KEY") {
		self.t.Fatalf("%s shows the private key", self.Name)
	}
}

// The person puts a repository on the list, and answers each question on the way: this device's own connection, where the
// address is of the host's port 22, and the host's key, once it is the one that the host's page shows.
func (self *App) AddRepository(address string) {
	self.t.Helper()
	fingerprint := self.world.gitFingerprint(self.t)
	if self.ur != nil {
		// they compare the key, and answer once ur asks
		matches := func(shown string) bool {
			return strings.Contains(shown, fingerprint) && strings.HasSuffix(shown, "Does it match? [y/N] ")
		}
		answers, host := []typed{{prompt: "[y/N] ", answer: "y"}, {does: matches, answer: "y"}}, []string{gitHost, "--own-connection"}
		if strings.HasPrefix(address, "ssh://") {
			answers, host = answers[1:], []string{gitHost + ":" + gitCarriedPort}
		}
		shown := self.UrAnswering(answers, append([]string{"git-host", "add"}, host...)...)
		if !strings.Contains(shown, "Added "+host[0]) {
			self.t.Fatalf("ur doesn't add the host: %s", shown)
		}
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "git-host", "allow", address)
		return
	}
	page := self.Open("Git")
	defer page.Close()
	page.Await("Git and sign-ins", func(page Snapshot) bool { return page.Text("read.state") == "content" && page.Bool("can_change") })
	page.Act("AddRepository", address, "")
	for asked := []string{}; ; {
		now := page.Await("the repository or a question", func(page Snapshot) bool {
			return page.Text("notice_id") != "" || page.Text("ask.id") != "" && !slices.Contains(asked, page.Text("ask.id"))
		})
		if now.Text("notice_id") == "repository_added" {
			return
		}
		switch id := now.Text("ask.id"); id {
		case "own_connection":
			page.Act("AllowOwnConnection", now.Text("ask.host_name"))
			asked = append(asked, id)
		case "host_key":
			if shown := now.Text("ask.fingerprint.text"); shown != fingerprint {
				self.t.Fatalf("%s shows %q for a host whose page says %q", self.Name, shown, fingerprint)
			}
			page.Act("ConfirmHost", fingerprint)
			asked = append(asked, id)
		default:
			self.t.Fatalf("%s doesn't add %s: %s", self.Name, address, now)
		}
	}
}

// Nothing went to the host but the person's key and git's own commands.
func (self *World) requireOwnKeyAlone(t *testing.T, key *ownKey) {
	t.Helper()
	used := false
	for _, event := range self.gitHeard(t) {
		switch {
		case event == "key "+key.Fingerprint:
			used = true
		case strings.HasPrefix(event, "tried "), strings.HasPrefix(event, "opened "), strings.HasPrefix(event, "asked "):
			t.Errorf("a client %s at the git host", event)
		}
	}
	if !used {
		t.Errorf("nobody signed in to the git host with %s", key.Fingerprint)
	}
}
