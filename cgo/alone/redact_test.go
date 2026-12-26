//go:build sidecar_alone

package alone

// redact_test.go -- what a person does with a secret that stands in a talk with an agent: the question about a new one, in its
// run's card and under Settings > Privacy, and Redact on words that they select. ur has `ur redactions` and `ur redact`.

import (
	"crypto/rand"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// Where a value stands on the person's list.
const (
	secretAsked  = "questions"
	secretGone   = "decided"
	secretStays  = "kept"
	urStateAsked = "  asked"
	urStateGone  = "  redact"
	urStateStays = "  kept by you"
)

var urSecretStates = map[string]string{secretAsked: urStateAsked, secretGone: urStateGone, secretStays: urStateStays}

// A token as a git host makes them, of nobody's.
func newToken() string {
	return "ghp_" + (rand.Text() + rand.Text())[:36]
}

// The app's page names its fields as Go does, and ur.io's as a page does: here MaskedContext is masked_context in both.
func paged(value any) any {
	switch value := value.(type) {
	case []any:
		list := []any{}
		for _, each := range value {
			list = append(list, paged(each))
		}
		return list
	case map[string]any:
		fields := map[string]any{}
		for name, each := range value {
			spelled := strings.Builder{}
			for i, letter := range name {
				if unicode.IsUpper(letter) && 0 < i {
					spelled.WriteByte('_')
				}
				spelled.WriteRune(unicode.ToLower(letter))
			}
			fields[spelled.String()] = paged(each)
		}
		return fields
	}
	return value
}

// The page of all secrets, or the card of one run where agent is given, once it was read.
type privacyPage struct {
	app  *App
	page *View
}

func (self *App) openPrivacy(agent *bot) *privacyPage {
	self.t.Helper()
	if agent == nil {
		return &privacyPage{app: self, page: self.Open("Privacy")}
	}
	return &privacyPage{app: self, page: self.Open("RunPrivacy", agent.runId())}
}

func (self *privacyPage) await(what string, is func(page Snapshot) bool) (page Snapshot) {
	self.app.t.Helper()
	self.page.Await(what, func(read Snapshot) bool {
		page, _ = paged(map[string]any(read)).(map[string]any)
		return !page.Bool("loading") && !page.Bool("busy") && !page.Bool("list_unavailable") && is(page)
	})
	return page
}

// The one value that ends as token does and stands where state says, and the page's version that an answer names.
func (self *privacyPage) row(token string, state string) (row Snapshot, version int64) {
	self.app.t.Helper()
	page := self.await("what is known", func(page Snapshot) bool { return true })
	if page.shows(token) {
		self.app.t.Fatalf("%s shows a secret: %s", self.app.Name, page)
	}
	for _, row := range page.List("entries") {
		if row.Text("section_id") == state && row.Text("tail") == token[len(token)-4:] {
			return row, int64(page.Number("version"))
		}
	}
	return nil, 0
}

// What ur's list says of token, and the id that a command names it by; "" for nothing.
func (self *App) urSecret(token string, state string) (id string, line string) {
	self.t.Helper()
	shown := self.Ur("redactions")
	if strings.Contains(shown, token) {
		self.t.Fatalf("ur shows a secret: %s", shown)
	}
	for _, line := range strings.Split(shown, "\n") {
		if strings.Contains(line, "ends "+token[len(token)-4:]) && strings.Contains(line, urSecretStates[state]) {
			return strings.Fields(line)[0], line
		}
	}
	return "", ""
}

// Waits until token stands on the person's list where state says: in its run's card where agent is given, else on the page of
// all. recommended is whether the app advises to redact it.
func (self *App) AwaitSecret(agent *bot, token string, state string) (recommended bool) {
	self.t.Helper()
	self.Until("told of the secret as "+state, func() bool {
		if self.ur != nil {
			id, line := self.urSecret(token, state)
			recommended = strings.Contains(line, "Redact recommended")
			return id != ""
		}
		opened := self.openPrivacy(agent)
		defer opened.page.Close()
		row, _ := opened.row(token, state)
		recommended = row.Bool("recommended")
		return row != nil
	})
	return recommended
}

// The person's answer about a secret that stands where state says: it stays as it is written, or it goes.
func (self *App) AnswerSecret(agent *bot, token string, state string, stays bool) {
	self.t.Helper()
	self.AwaitSecret(agent, token, state)
	if self.ur != nil {
		id, _ := self.urSecret(token, state)
		answer := "redact"
		if stays {
			answer = "keep"
		}
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "redactions", answer, id); !strings.Contains(shown, "nothing was changed") {
			self.t.Fatalf("ur takes a no for an answer: %s", shown)
		}
		self.AwaitSecret(agent, token, state)
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "redactions", answer, id); !strings.Contains(shown, "1 decided") {
			self.t.Fatalf("ur decides nothing: %s", shown)
		}
		return
	}
	opened := self.openPrivacy(agent)
	defer opened.page.Close()
	row, version := opened.row(token, state)
	if stays && !row.Bool("can_keep") || !stays && !row.Bool("can_redact") {
		self.t.Fatalf("%s offers no such answer: %s", self.Name, row)
	}
	opened.page.Act("Decide", version, int64(row.Number("index")), stays, false)
}

// The person selects text in the talk and wants it gone: the app says where it stands, and then takes their yes or no.
func (self *bot) Redact(text string, confirms bool) {
	app := self.app
	app.t.Helper()
	if app.ur != nil {
		answer, says := "n", "nothing was redacted"
		if confirms {
			answer, says = "y", "Added to the redaction list"
		}
		shown := app.UrAnswering([]typed{{prompt: "String to redact (not shown): ", answer: text}, {prompt: "[y/N] ", answer: answer}}, "redact")
		if strings.Contains(shown, text) || !strings.Contains(shown, "Found in ") || !strings.Contains(shown, says) {
			app.t.Fatalf("ur redact shows %s", shown)
		}
		return
	}
	opened := app.openPrivacy(self)
	defer opened.page.Close()
	version := int64(opened.await("the run's card", func(page Snapshot) bool { return true }).Number("version"))
	if app.Name == "browser" {
		opened.page.Act("PreviewText", version, text)
	} else {
		opened.page.Act("Preview", version, []byte(text))
	}
	found := opened.await("where the words stand", func(page Snapshot) bool { return page.at("preview") != nil })
	if found.shows(text) || found.Number("preview.place_count") == 0 {
		app.t.Fatalf("%s says of words that stand in the talk: %s", app.Name, found)
	}
	opened.page.Act("ConfirmPreview", int64(found.Number("version")), confirms)
	opened.await("the end of it", func(page Snapshot) bool { return page.at("preview") == nil })
}

// Whether the last that the model was given holds text anywhere, in its older messages too.
func (self *bot) modelHolds(text string) bool {
	self.app.t.Helper()
	return self.app.world.ask(self.app.t, "/model/holds", url.Values{"talk": {self.talk}, "text": {text}}) == "true"
}

// The chat shows text nowhere. ur's terminal keeps what it printed, which its page of help says.
func (self *bot) awaitGone(text string) {
	self.app.t.Helper()
	if self.thread == nil {
		return
	}
	self.thread.Await("the chat without it", func(page Snapshot) bool {
		return 0 < len(page.List("texts")) && !slices.ContainsFunc(page.List("texts"), func(each Snapshot) bool { return strings.Contains(each.Text("text"), text) })
	})
}
