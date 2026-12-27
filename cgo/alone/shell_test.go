//go:build sidecar_alone

package alone

// shell_test.go -- Sidecar's part of the app, Burner and Bot: everybody has it as soon as they are signed in. And the app as its
// store's test build, which sells what that store sells.

import (
	"encoding/json"
	"net/url"
	"strconv"
	"testing"
)

// Starts the app again as its store's test build, on this device with nothing on it yet.
func (self *App) AsTestBuild() {
	self.t.Helper()
	self.Quit()
	self.testing = true
	self.start()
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

// What the network's apps have asked of compute so far, on whatever device.
func (self *World) computeAsked(t *testing.T, networkId string) (paths []string) {
	t.Helper()
	if err := json.Unmarshal([]byte(self.ask(t, "/compute/asked", url.Values{"network_id": {networkId}})), &paths); err != nil {
		t.Fatal(err)
	}
	return paths
}

// From now on the network's apps get no answer to whether they have Burner and Bot, or get one again. The count is of the
// answers lost until now.
func (self *World) loseShell(t *testing.T, networkId string, lose bool) (count int) {
	t.Helper()
	count, err := strconv.Atoi(self.ask(t, "/shell/lose", url.Values{"network_id": {networkId}, "lose": {strconv.FormatBool(lose)}}))
	if err != nil {
		t.Fatal(err)
	}
	return count
}
