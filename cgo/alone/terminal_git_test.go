//go:build sidecar_alone

package alone

// terminal_git_test.go -- git at a person's terminal, against the server that ur mount opens (journey_terminal_git_test.go).

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// The person's terminal, in their network: their own ur, or a server of theirs that the app has let in.
func (self *App) TerminalOfTheNetwork() *App {
	self.t.Helper()
	if self.ur != nil {
		return self
	}
	terminal := self.Beside("ur")
	terminal.SignIn(self)
	self.LetIn(terminal, terminal.AwaitWaiting())
	terminal.AwaitOnline()
	return terminal
}

func (self *App) mountedFolder(name string) string {
	return filepath.Join(self.directory, "mounted", name)
}

// ur mount add of a folder that no repository is mounted for: the person says yes to a new one of the folder's name.
func (self *App) MountANewRepository(name string) {
	self.t.Helper()
	folder := self.mountedFolder(name)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		self.t.Fatal(err)
	}
	shown := self.UrAnswering([]typed{{prompt: "Make a new one named \"" + name + "\"? [y/N] ", answer: "y"}}, "mount", "add", folder)
	if !strings.Contains(shown, "is mounted for "+folder) {
		self.t.Fatalf("ur mounts nothing for %s: %s", folder, shown)
	}
}

var urMountHttpPattern = regexp.MustCompile(`over http on this computer it is (http://\S+),`)

// Where git reaches the repository now: the port may be another one after a restart. The person's own mount is asked about no more.
func (self *App) mountUrl(name string) string {
	self.t.Helper()
	shown := self.Ur("mount", "add", self.mountedFolder(name))
	url := urMountHttpPattern.FindStringSubmatch(shown)
	if url == nil {
		self.t.Fatalf("ur names no address for git: %s", shown)
	}
	return url[1]
}

// The computer's own git, which knows ur as its credential helper and nothing else of the person's.
func (self *App) ownGit(directory string, args ...string) string {
	self.t.Helper()
	self.begin()
	args = append([]string{"-c", "credential.helper=", "-c", "credential.helper=!'" + self.ur.program + "' git-credential",
		"-c", "credential.useHttpPath=true", "-c", "user.name=Dana Example", "-c", "user.email=dana@journeys.dev"}, args...)
	command := exec.CommandContext(self.t.Context(), "git", args...)
	command.Dir = directory
	command.Env = append(self.ur.environment[:len(self.ur.environment):len(self.ur.environment)], "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	shown, err := command.CombinedOutput()
	if err != nil {
		self.t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, shown)
	}
	return string(shown)
}

func (self *App) cloneByGit(name string) string {
	self.t.Helper()
	clone := filepath.Join(self.t.TempDir(), name)
	self.ownGit(self.directory, "clone", self.mountUrl(name), clone)
	return clone
}

// A clone of its own, one commit and its push.
func (self *App) PushByGit(name string, file string, text string) {
	self.t.Helper()
	clone := self.cloneByGit(name)
	if err := os.WriteFile(filepath.Join(clone, file), []byte(text), 0o600); err != nil {
		self.t.Fatal(err)
	}
	self.ownGit(clone, "add", file)
	self.ownGit(clone, "commit", "-m", "Add "+file)
	self.ownGit(clone, "push", "origin", "HEAD")
}

// Another clone holds the file with this text.
func (self *App) requireByGit(name string, file string, text string) {
	self.t.Helper()
	data, err := os.ReadFile(filepath.Join(self.cloneByGit(name), file))
	if err != nil || string(data) != text {
		self.t.Fatalf("a new clone of %s has %q in %s, not %q: %v", name, data, file, text, err)
	}
}

// ur mount listen 127.0.0.1, asked for where name is mounted, after the person's yes.
func (self *App) KeepGitOnThisComputer(name string) {
	self.t.Helper()
	self.UrAnswering([]typed{{prompt: "listen on 127.0.0.1? [y/N] ", answer: "y"}}, "mount", "listen", "127.0.0.1")
	self.requireGitOnThisComputer(name)
}

// Git's servers listen on this computer alone, and ur says of the repository that no other one reaches it.
func (self *App) requireGitOnThisComputer(name string) {
	self.t.Helper()
	if shown := self.Ur("mount", "listen"); !strings.Contains(shown, "listen on 127.0.0.1") {
		self.t.Fatalf("git's servers don't stay on this computer: %s", shown)
	}
	if shown := self.Ur("mount", "add", self.mountedFolder(name)); strings.Contains(shown, "another computer reaches it") {
		self.t.Errorf("ur says that other computers reach git's server: %s", shown)
	}
}
