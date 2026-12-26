//go:build sidecar_alone

package alone

// world_rest_test.go -- for the journeys of support, feedback and the account's end: what they look at on our server's side
// (the server's sidecare2e/alone_world_rest_test.go), and the steps of theirs that are no screen's (app/rest.go).

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

type feedbackRow struct {
	Id           string `json:"id"`
	Text         string `json:"text"`
	Stars        int    `json:"stars"`
	LogByteCount int64  `json:"log_byte_count"`
}

// What the account's feedback forms brought to us.
func (self *World) feedback(t *testing.T, networkId string) (rows []feedbackRow) {
	t.Helper()
	self.tell(t, "/feedback", url.Values{"network_id": {networkId}}, &rows)
	return rows
}

type deletedAccount struct {
	Stands  bool             `json:"stands"`
	Queued  bool             `json:"queued"`
	Rows    map[string]int64 `json:"rows"`
	Devices int64            `json:"devices"`
}

// What our server has of the account two days after its deletion.
func (self *World) deleted(t *testing.T, networkId string) (left deletedAccount) {
	t.Helper()
	self.tell(t, "/deleted", url.Values{"network_id": {networkId}}, &left)
	return left
}

type supportEntry struct {
	Id     string `json:"id"`
	Status string `json:"status"`
	Events []struct {
		Attachment string `json:"attachment"`
		ByteCount  int64  `json:"bytes"`
	} `json:"events"`
}

// The messages at support that have these words, as our team reads them.
func (self *World) supportEntries(t *testing.T, words string) (entries []supportEntry) {
	t.Helper()
	self.tell(t, "/support/entries", url.Values{"words": {words}}, &entries)
	return entries
}

func (self *World) awaitSupport(t *testing.T, words string, is func(entries []supportEntry) bool) []supportEntry {
	t.Helper()
	for end := time.Now().Add(waitTimeout); ; time.Sleep(time.Second) {
		entries := self.supportEntries(t, words)
		if is(entries) {
			return entries
		}
		if !time.Now().Before(end) {
			t.Fatalf("support has %+v of %q", entries, words)
		}
	}
}

// Our team answers.
func (self *World) answerSupport(t *testing.T, id string, words string) {
	t.Helper()
	self.ask(t, "/support/answer", url.Values{"id": {id}, "words": {words}})
}

func (self *World) tell(t *testing.T, path string, values url.Values, result any) {
	t.Helper()
	if err := json.Unmarshal([]byte(self.ask(t, path, values)), result); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// A sign-in on our site, with the site's word where it refuses.
type siteAnswer struct {
	siteSignIn
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Whether the account's address and password still sign the person in, in the app's own form.
func (self *App) isTaken() (taken bool) {
	self.t.Helper()
	if self.ur != nil {
		answer := &siteAnswer{}
		self.site("/auth/login-with-password", "", map[string]any{"user_auth": self.Address, "password": self.password, "verify_otp_numeric": true}, answer)
		return answer.Error.Message == "" && answer.Network.ByJwt != ""
	}
	form := map[string]string{"address": self.Address, "password": self.password}
	if err := json.Unmarshal(self.must(&request{Op: "is_taken", Args: []any{form}}), &taken); err != nil {
		self.t.Fatal(err)
	}
	return taken
}

// Delete my account, confirmed. ur's person does it on our site, and then says no once to what ur would erase.
func (self *App) deleteAccount() {
	self.t.Helper()
	if self.ur == nil {
		done := struct {
			Ok      bool   `json:"ok"`
			Code    string `json:"code"`
			Message string `json:"message"`
		}{}
		if err := json.Unmarshal(self.must(&request{Op: "delete_account"}), &done); err != nil || !done.Ok {
			self.t.Fatalf("%s deletes the account and then can't erase what it keeps: %+v (%v)", self.Name, done, err)
		}
		return
	}
	deleted := &siteAnswer{}
	if self.site("/auth/network-delete", self.siteSignIn(), struct{}{}, deleted); deleted.Error.Message != "" {
		self.t.Fatalf("our site doesn't delete the account: %s", deleted.Error.Message)
	}
	if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "erase"); !strings.Contains(shown, "nothing changed") {
		self.t.Fatalf("ur erased on a no: %s", shown)
	}
	if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "erase"); !strings.Contains(shown, "erased") {
		self.t.Fatalf("ur erases nothing: %s", shown)
	}
}

type sentFeedback struct {
	Id   string `json:"id"`
	Logs string `json:"logs"`
}

// The feedback form's Send.
func (self *App) sendFeedback(text string, stars int, logs bool) (sent sentFeedback) {
	self.t.Helper()
	form := map[string]any{"text": text, "stars": stars, "logs": logs}
	if err := json.Unmarshal(self.must(&request{Op: "send_feedback", Args: []any{form}}), &sent); err != nil {
		self.t.Fatal(err)
	}
	return sent
}

// The person quits the app and starts it again only after meanwhile.
func (self *App) away(meanwhile func()) {
	self.t.Helper()
	self.Quit()
	meanwhile()
	self.start()
}
