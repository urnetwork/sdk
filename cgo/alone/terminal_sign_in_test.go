//go:build sidecar_alone

package alone

// terminal_sign_in_test.go -- a person's terminal, and their sign-in there by our site (journey_terminal_sign_in_test.go).

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
)

// Where the person runs ur: their own, or a server of theirs beside the app, which has nothing but ur.
func (self *App) Terminal() *App {
	self.t.Helper()
	if self.ur != nil {
		return self
	}
	terminal := self.Beside("ur")
	terminal.NetworkId, terminal.Address, terminal.password = self.NetworkId, self.Address, self.password
	return terminal
}

// A part of an account's name that nobody else on the server has.
func accountNameSuffix() string {
	return strings.ToLower(rand.Text()[:12])
}

// One command that asks for the person's own sign-in: they press Enter for our site and allow it there, where credential signs them
// in. more is what the command asks after that.
func (self *App) UrOnOurSite(credential string, more []typed, args ...string) (shown string) {
	self.t.Helper()
	answers := append([]typed{{prompt: "\nSign in: "}, self.allowingOnSite(credential)}, more...)
	shown, err := self.ur.enter(self.t.Context(), answers, args...)
	if err != nil {
		self.t.Fatalf("ur %s, allowed on our site: %v: %s", strings.Join(args, " "), err, shown)
	}
	return shown
}

// None of the account's sign-ins is a terminal's once its command is over.
func (self *App) requireNoTerminalSignIn(credential string) {
	self.t.Helper()
	listed := json.RawMessage{}
	self.siteCall(http.MethodGet, "/network/sessions", credential, nil, &listed)
	if strings.Contains(string(listed), `"terminal"`) {
		self.t.Errorf("a terminal's sign-in outlives its command: %s", listed)
	}
}

// The person says no on our site, and the command does nothing.
func (self *App) requireRefusedOnOurSite(credential string, args ...string) {
	self.t.Helper()
	refusing := typed{prompt: "a code for our site", does: func(shown string) bool {
		codes := urSignInPrompt.FindStringSubmatch(shown)
		if codes == nil {
			return false
		}
		self.site("/oauth/device_approve", credential, map[string]any{"user_code": codes[1], "approve": false}, &json.RawMessage{})
		return true
	}}
	if shown, err := self.ur.enter(self.t.Context(), []typed{{prompt: "\nSign in: "}, refusing}, args...); err == nil || strings.Contains(shown, "Signed in to ") {
		self.t.Errorf("ur %s goes on after a no on our site: %s", strings.Join(args, " "), shown)
	}
}
