//go:build sidecar_alone

package alone

// journey_provider_keys_test.go -- a key of the person's own at a model's company: one that the company doesn't take, a limit
// that is reached in the middle of a talk and raised, and the end of the key.

import (
	"slices"
	"strings"
	"testing"
)

// Settings > Models > Provider keys > New address, with a key that the company there doesn't know.
func (self *App) requireKeyRefused(name string, address string, key string) {
	self.t.Helper()
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), []typed{
			{prompt: "to go on, or anything else for Not now: ", answer: "I understand"},
			{prompt: "(not shown): ", answer: key},
			{prompt: "in dollars, or none [", answer: "3"},
			{prompt: "[y/N] ", answer: "y"},
		}, "provider-key", "add", "custom", "--name="+name, "--address="+address)
		if err == nil || !strings.Contains(shown, "the key wasn't saved") || strings.Contains(shown, key) {
			self.t.Fatalf("ur keeps a key that nobody takes, or shows it: %v: %s", err, shown)
		}
		if shown := self.Ur("provider-key", "ls"); strings.Contains(shown, name) {
			self.t.Fatalf("ur lists a key that wasn't saved: %s", shown)
		}
		return
	}
	page := self.Open("ProviderKeys")
	defer page.Close()
	page.Await("the keys", func(page Snapshot) bool { return page.Text("read.state") == "content" && page.Bool("can_add_address") })
	page.Act("AddAddress")
	page.Await("the address", func(page Snapshot) bool { return page.Text("step.kind") == "address" })
	page.Act("SubmitAddress", name, address)
	terms := page.Await("who can read it, or the key", func(page Snapshot) bool { return page.Text("step.kind") == "terms" || page.Text("step.kind") == "key" })
	if terms.Text("step.kind") == "terms" {
		page.Act("Proceed", terms.Text("step.revision"))
	}
	page.Await("the key", func(page Snapshot) bool { return page.Text("step.kind") == "key" })
	page.Act("SubmitKey", []byte(key), "")
	refused := page.Await("the company's answer", func(page Snapshot) bool {
		return page.Text("step.error_id") != "" || page.Text("step.kind") == "choices"
	})
	if refused.Text("step.error_id") != "key_refused" || strings.Contains(refused.String(), key) {
		self.t.Fatalf("%s takes a key that nobody does, or shows it: %s", self.Name, refused)
	}
	page.Act("Cancel")
	if left := page.Await("the end of the step", func(page Snapshot) bool { return page.at("step") == nil }); slices.ContainsFunc(left.List("keys"), func(row Snapshot) bool { return row.Text("name") == name }) {
		self.t.Fatalf("%s lists a key that wasn't saved: %s", self.Name, left)
	}
}

// What a key is called on the page and by ur.
func (self *App) ownKeySlug(name string) (slug string) {
	self.t.Helper()
	if self.ur != nil {
		for _, line := range strings.Split(self.Ur("provider-key", "ls"), "\n") {
			if fields := strings.Fields(line); 1 < len(fields) && strings.Contains(fields[0], name) {
				return fields[0]
			}
		}
		self.t.Fatalf("ur lists no key %s", name)
	}
	page := self.Open("ProviderKeys")
	defer page.Close()
	return page.Await("the key "+name, func(page Snapshot) bool { return page.Row("keys", "name", name) != nil }).Row("keys", "name", name).Text("key")
}

// The key's page: the most that it may cost in a month, in dollars.
func (self *App) LimitOwnKey(name string, dollars string) {
	self.t.Helper()
	slug := self.ownKeySlug(name)
	if self.ur != nil {
		// without a price nobody can count what the key costs. The apps ask for it with the models
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "provider-key", "price", slug, ownKeyModel, "1", "2")
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "provider-key", "limit", slug, dollars)
		return
	}
	page := self.Open("ProviderKeys")
	defer page.Close()
	page.Await("the key's choices", func(page Snapshot) bool { return page.Row("keys", "key", slug).Bool("can_choose") })
	page.Act("Choose", slug)
	page.Await("the limit", func(page Snapshot) bool { return page.Text("step.kind") == "choices" })
	page.Act("SetLimit", dollars)
	now := page.Await("a limit to save", func(page Snapshot) bool { return page.Bool("step.can_save") && page.Text("step.limit_text") == dollars })
	page.Act("Proceed", now.Text("step.revision"))
	if end := page.Await("the end of the step", func(page Snapshot) bool { return page.at("step") == nil || page.Text("step.error_id") != "" }); end.at("step") != nil {
		self.t.Fatalf("%s saves no limit of %s: %s", self.Name, dollars, end)
	}
}

func (self *App) RemoveOwnKey(name string) {
	self.t.Helper()
	slug := self.ownKeySlug(name)
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "provider-key", "rm", slug)
		if shown := self.Ur("provider-key", "ls"); strings.Contains(shown, slug) {
			self.t.Fatalf("ur lists a key that was removed: %s", shown)
		}
		if shown := self.Ur("models", "--all"); strings.Contains(shown, ownKeyModel) {
			self.t.Fatalf("ur offers the model of a key that was removed: %s", shown)
		}
		return
	}
	page := self.Open("ProviderKeys")
	defer page.Close()
	page.Await("a key to remove", func(page Snapshot) bool { return page.Row("keys", "key", slug).Bool("can_remove") })
	page.Act("Remove", slug)
	now := page.Await("the question", func(page Snapshot) bool {
		return page.Text("step.kind") == "confirm" && page.Text("step.act") == "remove"
	})
	page.Act("Proceed", now.Text("step.revision"))
	page.Await("a list without the key", func(page Snapshot) bool { return page.at("step") == nil && page.Row("keys", "key", slug) == nil })
	picker := self.Open("ModelPicker", "choice", "", "", "", "")
	defer picker.Close()
	picker.Act("SetShowAll", true)
	picker.Await("a list without the key's model", func(page Snapshot) bool {
		return len(page.List("rows")) != 0 && !slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool {
			return row.Bool("can_pick") && (row.Text("name") == ownKeyModel || slices.Contains(row.Texts("full_names"), ownKeyModel))
		})
	})
}

// T60, DESIGN-THIRD-PASS 56.6. The network has no compute balance here, so nothing but the key could have paid.
func TestJourneyLimitsAKeyOfItsOwn(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		app.AcceptTiers()
		app.CallModelsDirectly()
		key, host := app.world.providerKey(t, app.Address)
		address := "https://" + host + "/v1"
		app.requireKeyRefused("work", address, key+"0")
		app.AddOwnKey("work", address, key)

		app.LimitOwnKey("work", "0.0001")
		bot := app.NewBot(app.ownKeyModelName())
		bot.Script(turn{After: "say", Text: "I am within your limit again."})
		bot.Say("How much may you cost?")
		page, card := (*View)(nil), ""
		if bot.terminal != nil {
			bot.terminal.Await("? Provider key")
			bot.terminal.Await("choose a paid model")
		} else {
			page = app.Open("RunRequests")
			defer page.Close()
			page.Act("SetAgent", bot.agentId)
			page.Await("the card of the key's limit", func(page Snapshot) bool {
				request := page.Row("requests", "purpose", "provider_key")
				card = request.Text("key")
				if card != "" && request.Text("provider_key_stop") != "limit" {
					t.Fatalf("%s says of a key at its limit: %s", app.Name, request)
				}
				return request.Bool("can_answer")
			})
		}
		if asks := bot.Heard().Asks; len(asks) != 0 {
			t.Fatalf("%s spends past the limit of its person: %+v", app.Name, asks)
		}

		app.LimitOwnKey("work", "3")
		if page == nil {
			bot.terminal.Type("retry")
		} else {
			page.answerRequest(card, "retry")
		}
		bot.AwaitReply("I am within your limit again.")
		bot.AwaitIdle()
		if asks := bot.AwaitScriptEnd().Asks; len(asks) != 1 || asks[0].Key != app.Address || asks[0].Model != ownKeyModel {
			t.Errorf("%s asked the company something else than its person did: %+v", app.Name, asks)
		}
		app.requireCharged(0, 0)

		app.RemoveOwnKey("work")
	})
}
