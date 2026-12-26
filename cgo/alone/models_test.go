//go:build sidecar_alone

package alone

// models_test.go -- a person's own key at a company, and the way that models are called by, in the app's settings.

import (
	"slices"
	"strings"
)

// The model that a company's service answers with under the person's own key.
const ownKeyModel = "journey-own-1"

// Settings > Models > Leaves from: calls to companies go out by this device's own connection. A browser has none to choose.
func (self *App) CallModelsDirectly() {
	self.t.Helper()
	if self.ur != nil {
		self.Ur("models", "set", "--egress=device")
		return
	}
	page := self.Open("ModelSettings")
	defer page.Close()
	page.Await("the settings", func(page Snapshot) bool { return page.Text("read.state") == "content" && page.Bool("can_change") })
	page.Act("OpenExits", "", "")
	key := ""
	page.Await("this device among the ways out", func(page Snapshot) bool {
		for _, row := range page.List("exits_page.rows") {
			if row.Text("kind") == "device" && row.Bool("can_choose") {
				key = row.Text("key")
			}
		}
		return key != ""
	})
	page.Act("ChooseExit", key)
	page.Await("the choice", func(page Snapshot) bool {
		return page.Text("exits_page.now.kind") == "device" ||
			slices.ContainsFunc(page.List("exits_page.rows"), func(row Snapshot) bool { return row.Text("kind") == "device" && row.Bool("chosen") })
	})
}

// Settings > Models > Provider keys: an address of the person's own with its key, its one model, and a limit for the month.
// What its owner can read is read first. The key shows nowhere after it was typed.
func (self *App) AddOwnKey(name string, address string, key string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering([]typed{
			{prompt: "to go on, or anything else for Not now: ", answer: "I understand"},
			{prompt: "(not shown): ", answer: key},
			{prompt: "in dollars, or none [", answer: "3"},
			{prompt: "[y/N] ", answer: "y"},
		}, "provider-key", "add", "custom", "--name="+name, "--address="+address)
		_, slug, found := strings.Cut(shown, "ur provider-key choose ")
		if !found || strings.Contains(shown, key) {
			self.t.Fatalf("ur adds no key, or shows it: %s", shown)
		}
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "provider-key", "choose", strings.Fields(slug)[0], ownKeyModel)
		return
	}
	page := self.Open("ProviderKeys")
	defer page.Close()
	page.Await("the keys", func(page Snapshot) bool { return page.Text("read.state") == "content" && page.Bool("can_add_address") })
	page.Act("AddAddress")
	for done := ""; ; {
		now := page.Await("the next step after "+done, func(page Snapshot) bool {
			kind := page.Text("step.kind")
			return page.at("step") == nil && done != "" || kind != "" && kind != done && kind != "opening" && kind != "checking" && kind != "saving" || page.Text("step.error_id") != ""
		})
		if id := now.Text("step.error_id"); id != "" {
			self.t.Fatalf("%s adds no key: %s: %s", self.Name, id, now)
		}
		if now.at("step") == nil {
			break
		}
		if strings.Contains(now.String(), key) {
			self.t.Fatalf("%s shows the key", self.Name)
		}
		done = now.Text("step.kind")
		switch done {
		case "address":
			page.Act("SubmitAddress", name, address)
		case "terms":
			if len(now.Texts("step.exposed_lines")) == 0 {
				self.t.Errorf("%s doesn't say what a company reads: %s", self.Name, now)
			}
			page.Act("Proceed", now.Text("step.revision"))
		case "key":
			page.Act("SubmitKey", []byte(key), "")
		case "choices":
			page.Act("SetModel", ownKeyModel, true)
			page.Act("SetModelPrice", ownKeyModel, "1", "2")
			page.Act("SetLimit", "3")
			now = page.Await("choices to save", func(page Snapshot) bool { return page.Bool("step.can_save") && page.Number("step.chosen_count") == 1 })
			page.Act("Proceed", now.Text("step.revision"))
		default:
			self.t.Fatalf("%s asks something else on the way to a key: %s", self.Name, now)
		}
	}
	page.Await("the key", func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("keys"), func(row Snapshot) bool { return row.Text("name") == name && row.Text("state") == "active" })
	})
}

// The name under which the picker and ur know the model of the person's own key.
func (self *App) ownKeyModelName() string {
	self.t.Helper()
	if self.ur != nil {
		for _, field := range strings.Fields(self.Ur("models", "--all")) {
			if strings.HasSuffix(field, "/"+ownKeyModel) {
				return field
			}
		}
	}
	return ownKeyModel
}
