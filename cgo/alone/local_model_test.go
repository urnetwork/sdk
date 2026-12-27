//go:build sidecar_alone

package alone

// local_model_test.go -- a model on the person's own device: its row in the picker, its download and its end. The model is
// small, and what it knows stands in its file alone (engine/), so an answer proves the file that this device fetched.

import (
	_ "embed"
	"slices"
	"strings"
)

// The model that every phone with 6 GB of memory is offered, by its whole name.
const localModel = "local-gemma-4-e2b-off"

// engine/main.go writes it into the model's file: a question and its answer in each line.
//
//go:embed engine/answers.txt
var localAnswers string

// A question that the model's file answers, and its answer.
func (self *App) localQuestion(number int) (question string, answer string) {
	self.t.Helper()
	question, answer, found := strings.Cut(strings.Split(localAnswers, "\n")[number], "|")
	if !found {
		self.t.Fatalf("engine/answers.txt has no question %d", number)
	}
	return question, answer
}

// Opens the picker with every model in it.
func (self *App) openLocalModels() *View {
	self.t.Helper()
	picker := self.Open("ModelPicker", "choice", "", "", "", "")
	picker.Act("SetShowAll", true)
	return picker
}

// The model's row, once is holds for it.
func (self *App) awaitLocalModel(picker *View, what string, is func(row Snapshot) bool) (found Snapshot) {
	self.t.Helper()
	picker.Await(what, func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if row.Bool("local") && slices.Contains(row.Texts("full_names"), localModel) {
				found = row
				return is(row)
			}
		}
		return false
	})
	return found
}

// The person downloads the model, which is offered with its size and can't be picked before.
func (self *App) DownloadLocalModel() {
	self.t.Helper()
	if self.ur != nil {
		if listed := self.Ur("models", "--local"); !strings.Contains(listed, localModel) || !strings.Contains(listed, "not pulled") || !strings.Contains(listed, "Local · free · on this device") {
			self.t.Fatalf("ur doesn't offer the model of this device: %s", listed)
		}
		if shown := self.Ur("models", "pull", localModel); !strings.Contains(shown, localModel+" is on this device") {
			self.t.Fatalf("ur doesn't say that the model is here: %s", shown)
		}
		return
	}
	picker := self.openLocalModels()
	defer picker.Close()
	row := self.awaitLocalModel(picker, "the model to download", func(row Snapshot) bool { return row.Text("on_device.state") == "absent" && row.Text("reason") == "" })
	if row.Number("on_device.byte_count") <= 0 || !row.Bool("free") {
		self.t.Fatalf("%s offers the model without its size or that it is free: %s", self.Name, row)
	}
	picker.Act("Download", row.Text("key"))
	row = self.awaitLocalModel(picker, "the model on this device", func(row Snapshot) bool {
		return row.Text("on_device.state") == "whole" && row.Bool("can_pick") || row.Text("on_device.error_id") != ""
	})
	if id := row.Text("on_device.error_id"); id != "" {
		self.t.Fatalf("%s doesn't get the model: %s: %s", self.Name, id, row)
	}
}

// The person takes the model off the device again.
func (self *App) RemoveLocalModel() {
	self.t.Helper()
	if self.ur != nil {
		self.Ur("models", "remove", localModel)
		if listed := self.Ur("models", "--local"); !strings.Contains(listed, "not pulled") {
			self.t.Fatalf("ur still has the model: %s", listed)
		}
		return
	}
	picker := self.openLocalModels()
	defer picker.Close()
	row := self.awaitLocalModel(picker, "the model on this device", func(row Snapshot) bool { return row.Text("on_device.state") == "whole" })
	picker.Act("Remove", row.Text("key"))
	self.awaitLocalModel(picker, "a device without the model", func(row Snapshot) bool { return row.Text("on_device.state") == "absent" })
}
