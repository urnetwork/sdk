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
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "models", "set", "--egress=device")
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

// Under the session's model > Add a mentor: the model that its agent may ask from its next run on, "none" for no mentor any more.
func (self *bot) SetMentor(model string) {
	app := self.app
	app.t.Helper()
	if app.ur != nil {
		args := []string{"harness", "mentor", model, "--agent=" + self.name}
		if model != "none" {
			// the company that reads along is another than the worker's
			args = append(args, "--acknowledge-label")
		}
		app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, args...)
		return
	}
	page := app.Open("AgentMentor", self.agentId)
	defer page.Close()
	start := page.Await("the agent's mentor", func(page Snapshot) bool { return page.Text("read.state") == "content" && page.Number("revision") != 0 })
	page.Act("Choose", int64(start.Number("revision")), model)
	accepted := map[string]bool{}
	for {
		now := page.Await("the mentor "+model+", or what it asks first", func(page Snapshot) bool {
			return page.Text("mentor") == model || page.Text("review.problem") != "" || page.Bool("review.can_act") ||
				slices.ContainsFunc(page.List("review.asks"), func(ask Snapshot) bool { return ask.at("disclosure") != nil && !accepted[ask.Text("key")] })
		})
		switch {
		case now.Text("mentor") == model:
			return
		case now.Text("review.problem") != "":
			app.t.Fatalf("%s takes no mentor %s: %s", app.Name, model, now)
		case now.Bool("review.can_act"):
			page.Act("Save", int64(now.Number("review.version")))
			page.Await("the mentor "+model, func(page Snapshot) bool { return page.Text("mentor") == model || page.Text("review.problem") != "" })
		}
		for _, ask := range now.List("review.asks") {
			if ask.at("disclosure") != nil && !accepted[ask.Text("key")] {
				accepted[ask.Text("key")] = true
				page.Act("Accept", int64(now.Number("review.version")), ask.Text("key"), true)
			}
		}
	}
}

// The name under which the picker and ur know the model of the person's own key.
func (self *App) ownKeyModelName() string {
	self.t.Helper()
	return self.modelNameOf(ownKeyModel)
}

// The name under which the picker and ur know a model that the person has by a login of their own.
func (self *App) modelNameOf(model string) string {
	self.t.Helper()
	if self.ur != nil {
		for _, field := range strings.Fields(self.Ur("models", "--all")) {
			// the login's name stands before it and an effort behind it
			if strings.Contains(field, "-"+model+"-") {
				return field
			}
		}
	}
	return model
}

// The person can pick model no more.
func (self *App) requireModelGone(model string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("models", "--all"); strings.Contains(shown, model) {
			self.t.Fatalf("ur offers a model that its person has no login for: %s", shown)
		}
		return
	}
	picker := self.Open("ModelPicker", "choice", "", "", "", "")
	defer picker.Close()
	picker.Act("SetShowAll", true)
	picker.Await("a list without "+model, func(page Snapshot) bool {
		return len(page.List("rows")) != 0 && !slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool {
			return row.Bool("can_pick") && (row.Text("name") == model || slices.Contains(row.Texts("full_names"), model))
		})
	})
}
