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
			// alone, not with a mentor
			if row.Bool("local") && slices.Equal(row.Texts("full_names"), []string{localModel}) {
				found = row
				return is(row)
			}
		}
		return false
	})
	return found
}

// What ur says of the model's file, and that the model is free: its line in the list of this device's models.
func (self *App) urLocalModel() string {
	self.t.Helper()
	listed := self.Ur("models", "--local")
	lines := strings.Split(listed, "\n")
	for i, line := range lines {
		if !slices.Contains(strings.Fields(line), localModel) {
			continue
		}
		if len(lines) <= i+1 || strings.TrimSpace(lines[i+1]) != "Local · free · on this device" {
			self.t.Fatalf("ur doesn't say that the model of this device is free: %s", listed)
		}
		return line
	}
	self.t.Fatalf("ur doesn't offer the model of this device: %s", listed)
	return ""
}

// The person downloads the model, which is offered with its size.
func (self *App) DownloadLocalModel() {
	self.t.Helper()
	if self.ur != nil {
		if line := self.urLocalModel(); !strings.Contains(line, "not pulled") || strings.Contains(line, "unavailable") {
			self.t.Fatalf("ur doesn't offer the model of this device: %s", line)
		}
		if shown := self.Ur("models", "pull", localModel); !strings.Contains(shown, localModel+" is on this device") {
			self.t.Fatalf("ur doesn't say that the model is here: %s", shown)
		}
		if line := self.urLocalModel(); strings.Contains(line, "not pulled") {
			self.t.Fatalf("ur doesn't have the model after its download: %s", line)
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
		if line := self.urLocalModel(); !strings.Contains(line, "not pulled") {
			self.t.Fatalf("ur still has the model: %s", line)
		}
		return
	}
	picker := self.openLocalModels()
	defer picker.Close()
	row := self.awaitLocalModel(picker, "the model on this device", func(row Snapshot) bool { return row.Text("on_device.state") == "whole" })
	picker.Act("Remove", row.Text("key"))
	self.awaitLocalModel(picker, "a device without the model", func(row Snapshot) bool { return row.Text("on_device.state") == "absent" })
}
